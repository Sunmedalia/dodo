package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dodo/internal/daemon"
	"dodo/internal/group"
	"dodo/internal/terminal"
)

const groupApprovalTimeout = 30 * time.Second

var (
	manualSubmitIdleGrace   = 3 * time.Second
	manualSubmitOutputQuiet = 1500 * time.Millisecond
)

// Deliberately process-local. Restoring a terminal pane UID restores a shell,
// not the original agent process. It must be explicitly reattached.
type groupTerminalBinding struct {
	// Edits without --restart must not change the running process's policy.
	approvalTimeout   time.Duration
	launchWarning     string
	uid               string
	session           *terminal.Session
	processID         int
	sessionID         string
	groupSubmit       time.Time
	repliedSubmit     time.Time
	deferredAckSubmit time.Time
	deferredAckAfter  time.Time
}

func (d *groupDispatcher) bindTerminal(id string, b groupTerminalBinding) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if b.session == nil {
		delete(d.terminals, id)
		delete(d.sessions, id)
		return
	}
	if prev, ok := d.terminals[id]; !ok || prev.session != b.session || prev.uid != b.uid {
		delete(d.sessions, id)
	}
	d.terminals[id] = b
}

func (d *groupDispatcher) terminalMatches(member group.Member, s *terminal.Session, ready bool) bool {
	d.mu.Lock()
	b := d.terminals[member.ID]
	d.mu.Unlock()
	if s == nil || b.session != s || !s.BracketedPasteEnabled() {
		return false
	}
	insp := s.InspectForeground()
	if !sameNormalizedHookAgent(insp.Agent, member.AgentID) || insp.Agent == "" || insp.InputProcessID() <= 0 || b.processID != 0 && b.processID != insp.InputProcessID() {
		return false
	}

	m := d.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	if member.PaneUID == "" {
		return false
	}
	_, p, err := m.resolveTargetLocked(member.PaneUID)
	if err != nil || p == nil || p.ActiveTerminal().IsExited() || p.ActiveTerminal().ActiveSession() != s {
		return false
	}
	ext := p.ExternalAgentStatus()
	if ext != nil && (!sameNormalizedHookAgent(ext.Agent, member.AgentID) || ext.State == "permission" || ext.State == "error") {
		return false
	}
	if b.sessionID != "" && (ext == nil || ext.SessionID != b.sessionID) {
		return false
	}
	det := p.DetectedAgentStatus()
	if det != nil && (det.IsScreenBlocked() || ready && ext == nil && det.Running) {
		return false
	}
	if ready {
		var cachedLines []string
		var screenCaptured bool
		captureScreen := func() []string {
			if !screenCaptured {
				tab := p.ActiveTerminal()
				tab.VTMu.Lock()
				cachedLines = s.CaptureBottomLines(0)
				tab.VTMu.Unlock()
				screenCaptured = true
			}
			return cachedLines
		}
		// SessionStart can precede the composer, and an extension can keep
		// redrawing a startup spinner. Check the live screen before pasting.
		if member.AgentID == "codex" || b.approvalTimeout > 0 {
			lines := captureScreen()
			if member.AgentID == "codex" {
				if ready, _ := codexComposerState(lines); !ready || groupLoginPrompt(lines) {
					return false
				}
			} else if groupStartupBlock(member.AgentID, lines) != "" {
				return false
			}
		}
		if ext != nil {
			if ext.State != "idle" && ext.State != "completed" {
				return false
			}
			lastSubmit := s.LastSubmitAt()
			if !lastSubmit.After(ext.UpdatedAt) {
				return true
			}
			// Some installations emit only SessionStart (or handle local slash
			// commands like /new without a turn-end hook). An exact marked/settled
			// answer or deferred ack after stop/timeout/failure/clear/compact
			// acknowledges just our own submit, never a later manual edit.
			replied := lastSubmit.Equal(b.repliedSubmit)
			deferred := lastSubmit.Equal(b.deferredAckSubmit) && !time.Now().Before(b.deferredAckAfter)
			if !replied && !deferred {
				return d.manualSubmitSettledIdle(member, b, s, det, lastSubmit, captureScreen)
			}
		}
		return !s.LastOutputAt().IsZero() && time.Since(s.LastOutputAt()) >= 400*time.Millisecond
	}
	return true
}

// manualSubmitSettledIdle recovers from manual local slash commands (such as
// /model) that advance LastSubmitAt without emitting a turn-end hook event,
// while keeping active turns, drafts, approval/login prompts, and group/compact
// submits blocked.
func (d *groupDispatcher) manualSubmitSettledIdle(member group.Member, b groupTerminalBinding, s *terminal.Session, det *DetectedTerminalAgent, lastSubmit time.Time, captureScreen func() []string) bool {
	if lastSubmit.Equal(b.groupSubmit) || lastSubmit.Equal(b.deferredAckSubmit) {
		return false
	}
	if s.HasPendingPromptInput() {
		return false
	}
	if det != nil && (det.Running || det.IsScreenBlocked()) {
		return false
	}
	if prog := s.ProgressState(); prog.State == terminal.ProgressIndeterminate || prog.State == terminal.ProgressNormal {
		return false
	}
	now := time.Now()
	if now.Sub(lastSubmit) < manualSubmitIdleGrace {
		return false
	}
	lastOut := s.LastOutputAt()
	if lastOut.IsZero() || now.Sub(lastOut) < manualSubmitOutputQuiet {
		return false
	}
	if autoAt := s.LastAutonomousOutputAt(); !autoAt.IsZero() && now.Sub(autoAt) < manualSubmitIdleGrace {
		return false
	}
	lines := captureScreen()
	if groupStartupBlock(member.AgentID, lines) != "" || screenShowsBusySpinner(lines) {
		return false
	}
	return true
}

func screenShowsBusySpinner(lines []string) bool {
	checked := 0
	for i := len(lines) - 1; i >= 0 && checked < 8; i-- {
		low := strings.ToLower(strings.TrimSpace(lines[i]))
		if low == "" {
			continue
		}
		checked++
		if strings.Contains(low, "esc to interrupt") ||
			strings.Contains(low, "ctrl+c to interrupt") ||
			strings.Contains(low, "ctrl+c to cancel") ||
			strings.Contains(low, "working (") ||
			strings.Contains(low, "thinking…") ||
			strings.Contains(low, "thinking...") {
			return true
		}
	}
	return false
}

// A selected menu item can have the same leading glyph as the composer.
// Never paste into approval prompts or submit a menu selection.
func codexComposerState(lines []string) (ready, blocked bool) {
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	lines = lines[max(0, len(lines)-10):]
	if terminal.ClassifyScreenState(lines, terminal.ScreenClassifyOptions{Agent: "codex", CommandActive: true, BypassQuiet: true}).State == "blocked" {
		return false, true
	}
	for i, stop := len(lines)-1, 0; i >= stop; i-- {
		line := strings.ToLower(strings.TrimSpace(lines[i]))
		if strings.Contains(line, "enter to confirm") || strings.Contains(line, "enter to select") || strings.Contains(line, "esc to cancel") {
			return false, true
		}
		if strings.Contains(line, "esc to interrupt") || strings.Contains(line, "starting mcp") || strings.Contains(line, "running startup hooks") || strings.Contains(line, "loading hooks") {
			return false, false
		}
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "›") || strings.HasPrefix(line, "❯") || strings.HasPrefix(line, ">") {
			text := strings.TrimSpace(strings.TrimLeft(line, "›❯>"))
			if len(text) > 2 && text[0] >= '0' && text[0] <= '9' && (text[1] == '.' || text[1] == ')') {
				return false, true
			}
			if ready {
				break
			}
			ready = true
			// Don't scan the full transcript for old activity messages.
			stop = max(0, i-3)
		}
	}
	return ready, false
}

func (d *groupDispatcher) recordGroupSubmit(memberID string, s *terminal.Session, submitted time.Time) {
	if submitted.IsZero() {
		return
	}
	d.mu.Lock()
	if binding := d.terminals[memberID]; binding.session == s {
		binding.groupSubmit = submitted
		d.terminals[memberID] = binding
	}
	d.mu.Unlock()
}

func (d *groupDispatcher) recordCodexGroupSubmit(memberID string, s *terminal.Session, submitted time.Time) {
	d.recordGroupSubmit(memberID, s, submitted)
}

func (d *groupDispatcher) ackGroupSubmit(memberID string, s *terminal.Session, submitted time.Time) {
	if submitted.IsZero() {
		return
	}
	d.mu.Lock()
	if binding := d.terminals[memberID]; binding.session == s {
		binding.repliedSubmit = submitted
		d.terminals[memberID] = binding
	}
	d.mu.Unlock()
}

func (d *groupDispatcher) ackCodexSubmit(memberID string, s *terminal.Session, submitted time.Time) {
	d.ackGroupSubmit(memberID, s, submitted)
}

func (d *groupDispatcher) deferAckGroupSubmit(memberID string, s *terminal.Session, submitted time.Time, delay time.Duration) {
	if submitted.IsZero() {
		return
	}
	d.mu.Lock()
	if binding := d.terminals[memberID]; binding.session == s {
		binding.deferredAckSubmit = submitted
		binding.deferredAckAfter = time.Now().Add(delay)
		d.terminals[memberID] = binding
	}
	d.mu.Unlock()
}

func (d *groupDispatcher) deferAckCodexSubmit(memberID string, s *terminal.Session, submitted time.Time, delay time.Duration) {
	d.deferAckGroupSubmit(memberID, s, submitted, delay)
}

// submitGroupCommand checks full readiness before paste, then revalidates
// binding/safety before Enter so terminal echo or slash-menu redraw during
// the submit delay never blocks Enter or leaves promptPending stuck.
func (d *groupDispatcher) submitGroupCommand(ctx context.Context, member group.Member, s *terminal.Session, cmd string) error {
	beforePaste := true
	return s.SubmitGuardedContext(ctx, cmd, func() bool {
		if ctx.Err() != nil || !d.terminalMatches(member, s, beforePaste) {
			return false
		}
		beforePaste = false
		return true
	})
}

// Evaluate only the live viewport, never the command history. Login choices
// (notably AGY) may otherwise look like an idle composer to a PTY.
func groupLoginPrompt(lines []string) bool {
	// A heading quoted in a previous reply can stay visible above an idle
	// composer. Only recognize it in the active prompt or a trailing menu.
	for len(lines) > 0 && strings.TrimSpace(lines[len(lines)-1]) == "" {
		lines = lines[:len(lines)-1]
	}
	choice := false
	for i := len(lines) - 1; i >= max(0, len(lines)-10); i-- {
		line := strings.ToLower(strings.TrimSpace(lines[i]))
		switch line {
		case "select login method:", "select login method", "sign in to chatgpt", "please sign in to continue", "choose login method:":
			return i == len(lines)-1 || choice
		case "":
			continue
		}
		if strings.Contains(line, "enter") && (strings.Contains(line, "select") || strings.Contains(line, "navigate")) {
			continue
		}
		option := strings.TrimLeft(line, "›❯> ")
		if len(option) < 3 || option[0] < '0' || option[0] > '9' || (option[1] != '.' && option[1] != ')') {
			return false
		}
		choice = true
	}
	return false
}

func groupStartupBlock(agent string, lines []string) string {
	if groupLoginPrompt(lines) {
		return "authentication required"
	}
	if agent == "codex" {
		if _, menu := codexComposerState(lines); menu {
			return "startup approval required"
		}
	} else if terminal.ClassifyScreenState(lines, terminal.ScreenClassifyOptions{Agent: agent, CommandActive: true, BypassQuiet: true}).State == "blocked" {
		return "startup approval or input required"
	}
	return ""
}

func (d *groupDispatcher) waitForTerminalReady(ctx context.Context, member group.Member, s *terminal.Session, id string, timeout, approvalTimeout time.Duration) error {
	d.mu.Lock()
	bound := d.terminals[member.ID].session == s
	d.mu.Unlock()
	if s == nil || !bound {
		return errors.New("terminal changed; reattach the agent")
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	last := time.Now()
	var blockedSince time.Time
	for timeout > 0 && ctx.Err() == nil {
		if d.terminalMatches(member, s, true) {
			if !blockedSince.IsZero() {
				if _, ok, err := d.engine.MarkDispatchStatus(id, group.DispatchDelivering, ""); err != nil || !ok {
					return errors.New("dispatch no longer active")
				}
			}
			return nil
		}
		if member.AgentID == "codex" || approvalTimeout > 0 {
			cap, err := d.mgr.muxCapture(daemon.MuxCaptureRequest{Target: member.PaneUID})
			if err != nil || cap.Exited {
				return errors.New("agent terminal exited or unavailable during startup")
			}
			reason := groupStartupBlock(member.AgentID, cap.Lines)
			if reason == "" && (cap.Blocked || cap.ExternalAgentState == "permission") {
				reason = "startup permission required"
			}
			if reason != "" && !blockedSince.IsZero() && approvalTimeout > 0 && time.Since(blockedSince) >= approvalTimeout {
				return fmt.Errorf("%s: %s after %s; open the member pane and retry", member.AgentID, reason, approvalTimeout)
			}
			waiting, blocked := reason != "", !blockedSince.IsZero()
			if waiting != blocked {
				status, detail := group.DispatchDelivering, ""
				if waiting {
					blockedSince = time.Now()
					status, detail = group.DispatchPermission, member.AgentID+": "+reason+"; open the member pane"
				} else {
					blockedSince = time.Time{}
					if member.AgentID == "codex" {
						d.ackCodexSubmit(member.ID, s, s.LastSubmitAt())
					}
				}
				if _, ok, err := d.engine.MarkDispatchStatus(id, status, detail); err != nil || !ok {
					return errors.New("dispatch no longer active")
				}
			}
		}
		select {
		case <-ctx.Done():
			return ctx.Err()
		case now := <-ticker.C:
			if blockedSince.IsZero() {
				timeout -= now.Sub(last)
			}
			last = now
		}
	}
	return fmt.Errorf("%s input not ready; check startup, login or approval prompts in the member pane and retry", member.AgentID)
}

func (d *groupDispatcher) sendGroupInput(ctx context.Context, member group.Member, s *terminal.Session, id, text string) error {
	// Check readiness on the writer just before paste. Once pasted, the
	// agent may redraw, so only revalidate the binding before Enter.
	beforePaste := true
	return s.SubmitGuardedContext(ctx, text, func() bool {
		if ctx.Err() != nil || !d.terminalMatches(member, s, beforePaste) {
			return false
		}
		beforePaste = false
		cur, err := d.engine.Store().GetDispatch(id)
		return ctx.Err() == nil && err == nil && !group.IsTerminalDispatchStatus(cur.Status)
	})
}
