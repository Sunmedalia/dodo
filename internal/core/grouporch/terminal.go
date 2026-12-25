package grouporch

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dodo/internal/group"
	"dodo/internal/terminal"
)

const groupApprovalTimeout = 30 * time.Second

var (
	// ManualSubmitIdleGrace controls how long after a manual submit an external CLI
	// must remain quiet before being treated as settled idle.
	ManualSubmitIdleGrace = 3 * time.Second
	// ManualSubmitOutputQuiet controls the output quiet window for manual submit recovery.
	ManualSubmitOutputQuiet = 1500 * time.Millisecond
)

// TerminalBinding tracks a process-local binding between a group member and a
// live terminal PTY session. Restoring a terminal pane UID restores a shell,
// not the original agent process, so it must be explicitly reattached.
type TerminalBinding struct {
	// Edits without --restart must not change the running process's policy.
	ApprovalTimeout   time.Duration
	LaunchWarning     string
	UID               string
	Session           *terminal.Session
	ProcessID         int
	SessionID         string
	groupSubmit       time.Time
	repliedSubmit     time.Time
	deferredAckSubmit time.Time
	deferredAckAfter  time.Time
}

// BindTerminal binds (or clears when b.Session == nil) a member's live terminal session.
func (d *Dispatcher) BindTerminal(id string, b TerminalBinding) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if b.Session == nil {
		delete(d.terminals, id)
		delete(d.sessions, id)
		return
	}
	if prev, ok := d.terminals[id]; !ok || prev.Session != b.Session || prev.UID != b.UID {
		delete(d.sessions, id)
	}
	d.terminals[id] = b
}

// TerminalMatches verifies that member's live terminal session still matches its
// bound foreground agent process and (when ready is true) is ready for input.
func (d *Dispatcher) TerminalMatches(member group.Member, s *terminal.Session, ready bool) bool {
	d.mu.Lock()
	b := d.terminals[member.ID]
	d.mu.Unlock()
	if s == nil || b.Session != s || !s.BracketedPasteEnabled() {
		return false
	}
	insp := s.InspectForeground()
	if !sameNormalizedHookAgent(insp.Agent, member.AgentID) || insp.Agent == "" || insp.InputProcessID() <= 0 || b.ProcessID != 0 && b.ProcessID != insp.InputProcessID() {
		return false
	}

	if member.PaneUID == "" || d.svc == nil || d.svc.panes == nil {
		return false
	}
	info, ok := d.svc.panes.ResolvePane(member.PaneUID)
	if !ok || info.TerminalExited || info.TerminalSession != s {
		return false
	}
	ext := info.External
	if ext != nil && (!sameNormalizedHookAgent(ext.Agent, member.AgentID) || ext.State == "permission" || ext.State == "error") {
		return false
	}
	if b.SessionID != "" && (ext == nil || ext.SessionID != b.SessionID) {
		return false
	}
	det := info.Detected
	if det != nil && (det.ScreenBlocked || ready && ext == nil && det.Running) {
		return false
	}
	if ready {
		var cachedLines []string
		var screenCaptured bool
		captureScreen := func() []string {
			if !screenCaptured && d.svc.termIO != nil {
				cachedLines, _ = d.svc.termIO.CaptureTerminalScreen(member.PaneUID, s)
				screenCaptured = true
			}
			return cachedLines
		}
		// SessionStart can precede the composer, and an extension can keep
		// redrawing a startup spinner. Check the live screen before pasting.
		if member.AgentID == "codex" || b.ApprovalTimeout > 0 {
			lines := captureScreen()
			if member.AgentID == "codex" {
				if isReady, _ := CodexComposerState(lines); !isReady || GroupLoginPrompt(lines) {
					return false
				}
			} else if GroupStartupBlock(member.AgentID, lines) != "" {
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
func (d *Dispatcher) manualSubmitSettledIdle(member group.Member, b TerminalBinding, s *terminal.Session, det *DetectedAgentInfo, lastSubmit time.Time, captureScreen func() []string) bool {
	if lastSubmit.Equal(b.groupSubmit) || lastSubmit.Equal(b.deferredAckSubmit) {
		return false
	}
	if s.HasPendingPromptInput() {
		return false
	}
	if det != nil && (det.Running || det.ScreenBlocked) {
		return false
	}
	if prog := s.ProgressState(); prog.State == terminal.ProgressIndeterminate || prog.State == terminal.ProgressNormal {
		return false
	}
	now := time.Now()
	if now.Sub(lastSubmit) < ManualSubmitIdleGrace {
		return false
	}
	lastOut := s.LastOutputAt()
	if lastOut.IsZero() || now.Sub(lastOut) < ManualSubmitOutputQuiet {
		return false
	}
	if autoAt := s.LastAutonomousOutputAt(); !autoAt.IsZero() && now.Sub(autoAt) < ManualSubmitIdleGrace {
		return false
	}
	lines := captureScreen()
	if GroupStartupBlock(member.AgentID, lines) != "" || screenShowsBusySpinner(lines) {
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

// CodexComposerState inspects trailing terminal viewport lines to distinguish
// an idle Codex composer from approval prompts or interactive menus.
func CodexComposerState(lines []string) (ready, blocked bool) {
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

func (d *Dispatcher) recordGroupSubmit(memberID string, s *terminal.Session, submitted time.Time) {
	if submitted.IsZero() {
		return
	}
	d.mu.Lock()
	if binding := d.terminals[memberID]; binding.Session == s {
		binding.groupSubmit = submitted
		d.terminals[memberID] = binding
	}
	d.mu.Unlock()
}

func (d *Dispatcher) ackGroupSubmit(memberID string, s *terminal.Session, submitted time.Time) {
	if submitted.IsZero() {
		return
	}
	d.mu.Lock()
	if binding := d.terminals[memberID]; binding.Session == s {
		binding.repliedSubmit = submitted
		d.terminals[memberID] = binding
	}
	d.mu.Unlock()
}

func (d *Dispatcher) ackCodexSubmit(memberID string, s *terminal.Session, submitted time.Time) {
	d.ackGroupSubmit(memberID, s, submitted)
}

func (d *Dispatcher) deferAckGroupSubmit(memberID string, s *terminal.Session, submitted time.Time, delay time.Duration) {
	if submitted.IsZero() {
		return
	}
	d.mu.Lock()
	if binding := d.terminals[memberID]; binding.Session == s {
		binding.deferredAckSubmit = submitted
		binding.deferredAckAfter = time.Now().Add(delay)
		d.terminals[memberID] = binding
	}
	d.mu.Unlock()
}

// submitGroupCommand checks full readiness before paste, then revalidates
// binding/safety before Enter so terminal echo or slash-menu redraw during
// the submit delay never blocks Enter or leaves promptPending stuck.
func (d *Dispatcher) submitGroupCommand(ctx context.Context, member group.Member, s *terminal.Session, cmd string) error {
	beforePaste := true
	return s.SubmitGuardedContext(ctx, cmd, func() bool {
		if ctx.Err() != nil || !d.TerminalMatches(member, s, beforePaste) {
			return false
		}
		beforePaste = false
		return true
	})
}

// GroupLoginPrompt evaluates the live viewport for login/auth selection menus.
func GroupLoginPrompt(lines []string) bool {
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

// GroupStartupBlock reports a startup login or approval blocker message, or "" when clear.
func GroupStartupBlock(agent string, lines []string) string {
	if GroupLoginPrompt(lines) {
		return "authentication required"
	}
	if agent == "codex" {
		if _, menu := CodexComposerState(lines); menu {
			return "startup approval required"
		}
	} else if terminal.ClassifyScreenState(lines, terminal.ScreenClassifyOptions{Agent: agent, CommandActive: true, BypassQuiet: true}).State == "blocked" {
		return "startup approval or input required"
	}
	return ""
}

func (d *Dispatcher) waitForTerminalReady(ctx context.Context, member group.Member, s *terminal.Session, id string, timeout, approvalTimeout time.Duration) error {
	d.mu.Lock()
	bound := d.terminals[member.ID].Session == s
	d.mu.Unlock()
	if s == nil || !bound {
		return errors.New("terminal changed; reattach the agent")
	}
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	last := time.Now()
	var blockedSince time.Time
	for timeout > 0 && ctx.Err() == nil {
		if d.TerminalMatches(member, s, true) {
			if !blockedSince.IsZero() {
				if _, ok, err := d.engine.MarkDispatchStatus(id, group.DispatchDelivering, ""); err != nil || !ok {
					return errors.New("dispatch no longer active")
				}
			}
			return nil
		}
		if (member.AgentID == "codex" || approvalTimeout > 0) && d.svc != nil && d.svc.termIO != nil {
			capRes, err := d.svc.termIO.CapturePane(PaneCaptureRequest{Target: member.PaneUID})
			if err != nil || capRes.Exited {
				return errors.New("agent terminal exited or unavailable during startup")
			}
			reason := GroupStartupBlock(member.AgentID, capRes.Lines)
			if reason == "" && (capRes.Blocked || capRes.ExternalAgentState == "permission") {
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

func (d *Dispatcher) sendGroupInput(ctx context.Context, member group.Member, s *terminal.Session, id, text string) error {
	// Check readiness on the writer just before paste. Once pasted, the
	// agent may redraw, so only revalidate the binding before Enter.
	beforePaste := true
	return s.SubmitGuardedContext(ctx, text, func() bool {
		if ctx.Err() != nil || !d.TerminalMatches(member, s, beforePaste) {
			return false
		}
		beforePaste = false
		cur, err := d.engine.Store().GetDispatch(id)
		return ctx.Err() == nil && err == nil && !group.IsTerminalDispatchStatus(cur.Status)
	})
}
