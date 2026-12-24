package core

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
)

// DefaultTerminalDrainBytes bounds each coalesced PTY drain slice so bursty
// terminal output cannot starve UI input or rendering.
const DefaultTerminalDrainBytes = 64 * 1024

// TerminalTab represents one live PTY session inside a Terminal pane.
type TerminalTab struct {
	ID            int
	Title         string
	CustomTitle   bool
	Dir           string
	VTMu          sync.Mutex
	Session       *terminal.Session
	Exited        bool
	ExitCode      int
	ExitErr       error
	Scroll        int // lines scrolled up into scrollback (0 = live bottom)
	UnreadAlert   atomic.Bool
	startingAt    time.Time // protected by VTMu
	pendingInput  []startupInput
	pendingBytes  int
	inputOverflow bool

	wsID    int
	wsTabID int
	paneID  int
}

type startupInput struct {
	key   terminal.Key
	paste string
}

func (i startupInput) send(s *terminal.Session) {
	if i.paste != "" {
		s.Paste(i.paste)
	} else {
		s.Key(i.key)
	}
}

// StartingAtLocked returns zero unless the shell is starting. Caller holds VTMu.
func (t *TerminalTab) StartingAtLocked() time.Time { return t.startingAt }

// SendInputLocked preserves ordering across startup. Discard the entire pending
// batch on overflow so Enter cannot submit a partially buffered command.
// Caller holds VTMu. A non-empty paste takes precedence over key.
func (t *TerminalTab) SendInputLocked(key terminal.Key, paste string) bool {
	if t.Exited {
		return false
	}
	in := startupInput{key, paste}
	if t.Session != nil {
		in.send(t.Session)
		return true
	}
	if t.startingAt.IsZero() || t.inputOverflow {
		return false
	}
	if len(t.pendingInput) >= 128 || t.pendingBytes+len(paste)+len(key.Text) > 1<<20 {
		t.pendingInput = nil
		t.inputOverflow = true
		return false
	}
	t.pendingBytes += len(paste) + len(key.Text)
	t.pendingInput = append(t.pendingInput, in)
	return true
}

// ActiveSession returns a thread-safe snapshot of the tab's terminal session.
func (t *TerminalTab) ActiveSession() *terminal.Session {
	if t == nil {
		return nil
	}
	t.VTMu.Lock()
	sess := t.Session
	t.VTMu.Unlock()
	return sess
}

// IsExited reports whether the terminal tab's process has exited.
func (t *TerminalTab) IsExited() bool {
	if t == nil {
		return true
	}
	t.VTMu.Lock()
	exited := t.Exited
	t.VTMu.Unlock()
	return exited
}

// ExitStatus returns a thread-safe snapshot of the tab's exit state.
func (t *TerminalTab) ExitStatus() (exited bool, code int, err error) {
	if t == nil {
		return true, 0, nil
	}
	t.VTMu.Lock()
	exited, code, err = t.Exited, t.ExitCode, t.ExitErr
	t.VTMu.Unlock()
	return exited, code, err
}

// SetExited records process exit state under VTMu.
func (t *TerminalTab) SetExited(code int, err error) {
	if t == nil {
		return
	}
	t.VTMu.Lock()
	t.Exited = true
	t.ExitCode = code
	t.ExitErr = err
	t.VTMu.Unlock()
}

// TitleSnapshot returns a thread-safe snapshot of the tab's title and whether
// it is a user-assigned custom title.
func (t *TerminalTab) TitleSnapshot() (title string, custom bool) {
	if t == nil {
		return "", false
	}
	t.VTMu.Lock()
	title, custom = t.Title, t.CustomTitle
	t.VTMu.Unlock()
	return title, custom
}

// SetTitleState updates the tab's title and CustomTitle flag under VTMu.
func (t *TerminalTab) SetTitleState(title string, custom bool) {
	if t == nil {
		return
	}
	t.VTMu.Lock()
	t.Title = title
	t.CustomTitle = custom
	t.VTMu.Unlock()
}

type terminalStart struct {
	ws   *Workspace
	pane *Pane
	tab  *TerminalTab
	run  func(context.Context)
}

type terminalSpawnOpts struct {
	program        string
	programArgs    []string
	cleanupProgram func()
	interactive    bool
	startQueue     *[]terminalStart
	Dir            string
	Title          string
	Cmd            string
	DirectCmd      bool
	ExtraEnv       []string
	PresetPaneID   int
	PresetUID      string
}

func shellDirectCommandArgs(shell, cmd string) []string {
	base := strings.ToLower(strings.TrimSuffix(filepath.Base(strings.TrimSpace(shell)), ".exe"))
	base = strings.TrimPrefix(base, "-")
	switch base {
	case "cmd":
		return []string{"/C", cmd}
	case "pwsh", "powershell":
		return []string{"-NoLogo", "-Command", cmd}
	case "fish":
		return []string{"-l", "-c", cmd}
	case "zsh", "bash":
		return []string{"-lc", cmd}
	default:
		return []string{"-c", cmd}
	}
}

func staleAgentHook(ext *ExternalAgentStatus, insp terminal.Inspection, before time.Time) bool {
	if insp.Agent == "" || ext.UpdatedAt.After(before) {
		return false
	}
	switch ext.State {
	case "completed", "idle", "error":
		id, err := config.NormalizeHookAgentID(ext.Agent)
		return err == nil && id != insp.Agent
	}
	return false
}

// DetectedTerminalAgent holds the latest background-inspected foreground
// process and AI CLI agent metadata for a PaneTerminal.
type DetectedTerminalAgent struct {
	CompletedAt   time.Time                  // inferred end of a hookless Codex turn
	Agent         string                     // canonical agent id, e.g. "claude", "codex", "agy", "opencode", "pi", "omp", "grok"
	AgentName     string                     // human display name, e.g. "Claude", "codex", "agy"
	Foreground    string                     // foreground command binary name when non-idle
	Running       bool                       // true when actively executing (streaming output / progress / non-agent cmd)
	CommandActive bool                       // true when a foreground child process is alive (!shellIdle)
	ScreenState   *terminal.ScreenAgentState // heuristic approval/confirmation prompt detected from viewport bottom lines
	UpdatedAt     time.Time                  // time of last inspection
}

// CodexRunning is a display fallback when no lifecycle hook has arrived.
func (d *DetectedTerminalAgent) CodexRunning() bool {
	return d != nil && d.Agent == "codex" && d.CommandActive && d.Running && !d.IsScreenBlocked()
}

// Keep inferred completion separate from hook events and clear it on new activity.
func (d *DetectedTerminalAgent) trackCodexCompletion(prev *DetectedTerminalAgent, interrupt, lastActivity time.Time) {
	if d.Agent != "codex" || !d.CommandActive || d.Running || d.IsScreenBlocked() || prev == nil || prev.Agent != d.Agent || !prev.CommandActive || interrupt.After(prev.UpdatedAt) {
		return
	}
	if prev.CodexRunning() {
		if !interrupt.IsZero() && !lastActivity.After(interrupt) {
			return
		}
		d.CompletedAt = d.UpdatedAt
	} else {
		d.CompletedAt = prev.CompletedAt
	}
}

func (d *DetectedTerminalAgent) CodexDone() bool {
	return d != nil && d.Agent == "codex" && d.CommandActive && !d.Running && !d.IsScreenBlocked() && !d.CompletedAt.IsZero()
}

// IsScreenBlocked reports whether the detected terminal state indicates an
// active screen-classified interactive approval/confirmation prompt.
func (d *DetectedTerminalAgent) IsScreenBlocked() bool {
	return d != nil && d.ScreenState != nil && d.ScreenState.State == "blocked"
}

// paneBlockStatus returns the unified blocked/approval state for any pane,
// strictly prioritizing Native > Hook > Screen signals.
func paneBlockStatus(p *Pane) (blocked bool, source, kind, summary, agentName, permID string) {
	if p == nil {
		return false, "", "", "", "", ""
	}
	if p.Agent != nil {
		snap := p.Agent.summary()
		if len(snap.Permissions) > 0 {
			perm := snap.Permissions[0]
			return true, "native", "permission", perm.Title, snap.AgentName, perm.ID
		}
	}
	if ext := p.ExternalAgentStatus(); ext != nil && ext.State == "permission" {
		msg := strings.TrimSpace(ext.Message)
		if msg == "" {
			msg = ext.Agent + " waiting for approval"
		}
		return true, "hook", "permission", msg, ext.Agent, fmt.Sprintf("ext-perm-%d", p.ID)
	}
	if det := p.DetectedAgentStatus(); det.IsScreenBlocked() {
		ss := det.ScreenState
		ag := det.AgentName
		if ag == "" {
			ag = det.Agent
		}
		if ag == "" {
			ag = det.Foreground
		}
		if ag == "" {
			ag = "terminal"
		}
		msg := strings.TrimSpace(ss.PromptLine)
		if msg == "" {
			msg = ag + " waiting for confirmation"
		}
		k := ss.Kind
		if k == "" {
			k = "permission"
		}
		return true, "screen", k, msg, ag, fmt.Sprintf("screen-block-%d", p.ID)
	}
	return false, "", "", "", "", ""
}

func (m *WorkspaceManager) startTerminalInspector() {
	go func() {
		defer close(m.termInspectDone)
		ticker := time.NewTicker(500 * time.Millisecond)
		defer ticker.Stop()
		ticks := 0
		for {
			select {
			case <-m.termInspectStop:
				return
			case <-ticker.C:
				m.RefreshTerminalStates()
				ticks++
				if ticks%2 == 0 {
					m.RefreshWorkspaceBranches()
				}
			}
		}
	}()
}

// RefreshTerminalStates inspects live terminal panes outside m.mu to detect
// running CLI agents (Claude, Codex, AGY, OpenCode, Pi, OMP, Grok, etc.),
// update accurate running/idle state, and clear stale external-hook or OSC 9;4
// progress indicators after Ctrl+C interrupts or process exits.
func (m *WorkspaceManager) RefreshTerminalStates() bool {
	type termProbe struct {
		wsID             int
		tabID            int
		pane             *Pane
		session          *terminal.Session
		meta             terminal.MetadataSnapshot
		bottomLines      []string
		cmdRunning       bool
		shellIdle        bool
		lastOutputAt     time.Time
		lastAutoOutputAt time.Time
		lastInterrupt    time.Time
		prog             terminal.ProgressInfo
		progUpdatedAt    time.Time
	}

	nowSnap := time.Now()
	m.mu.RLock()
	var probes []termProbe
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			if p == nil || p.Kind != PaneTerminal {
				continue
			}
			tab := p.ActiveTerminal()
			if tab == nil {
				continue
			}
			tabID := 0
			if p.tab != nil {
				tabID = p.tab.ID
			}
			tab.VTMu.Lock()
			sess := tab.Session
			exited := tab.Exited
			shell := m.cfg.Shell
			if shell == "" {
				shell = tab.Title
			}
			var meta terminal.MetadataSnapshot
			var bottomLines []string
			var cmdRunning bool
			var lastOutputAt time.Time
			if sess != nil && !exited {
				meta = sess.SnapshotMetadata(shell)
				cmdRunning = sess.IsCommandRunning()
				lastOutputAt = sess.LastOutputAt()
				if cmdRunning && (lastOutputAt.IsZero() || nowSnap.Sub(lastOutputAt) >= terminal.DefaultScreenBlockQuietDuration) {
					bottomLines = sess.CaptureBottomLines(16)
				}
			}
			tab.VTMu.Unlock()
			if sess == nil || exited {
				continue
			}
			probes = append(probes, termProbe{
				wsID:             ws.ID,
				tabID:            tabID,
				pane:             p,
				session:          sess,
				meta:             meta,
				bottomLines:      bottomLines,
				cmdRunning:       cmdRunning,
				shellIdle:        sess.IsShellIdle(),
				lastOutputAt:     lastOutputAt,
				lastAutoOutputAt: sess.LastAutonomousOutputAt(),
				lastInterrupt:    sess.LastInterruptAt(),
				prog:             sess.ProgressState(),
				progUpdatedAt:    sess.ProgressUpdatedAt(),
			})
		}
	}
	m.mu.RUnlock()

	now := time.Now()
	changed := false

	for _, pr := range probes {
		ext := pr.pane.ExternalAgentStatus()
		prevDet := pr.pane.DetectedAgentStatus()
		prevBlocked := prevDet.IsScreenBlocked()

		if !pr.cmdRunning {
			// Shell is idle at prompt: clear any stuck OSC 9;4 progress and stale
			// running/permission external agent status (e.g. after exiting Claude).
			if pr.prog.State != terminal.ProgressHidden {
				pr.session.ClearProgress()
				changed = true
			}
			if !pr.lastAutoOutputAt.IsZero() {
				pr.session.ResetAutonomousOutput()
			}
			if ext != nil && pr.shellIdle {
				staleAfterExit := ext.State == "running" || ext.State == "permission" || ext.State == "idle"
				interrupted := !pr.lastInterrupt.IsZero() && pr.lastInterrupt.After(ext.UpdatedAt)
				if staleAfterExit && (interrupted || now.Sub(ext.UpdatedAt) >= 800*time.Millisecond) {
					if pr.pane.CompareAndSetExternalAgent(ext, nil) {
						changed = true
					}
				}
			}
			if prevDet != nil {
				pr.pane.SetDetectedAgent(nil)
				changed = true
				if prevBlocked {
					m.publishEvent(daemon.MuxEvent{
						Type:        "agent.resumed",
						WorkspaceID: pr.wsID,
						TabID:       pr.tabID,
						PaneID:      pr.pane.ID,
						PaneUID:     pr.pane.UID,
						Detail:      "shell idle",
					})
				}
			}
			continue
		}

		// Foreground child process is running: inspect process group / OSC title.
		insp := terminal.InspectSnapshot(pr.meta)

		// A completed hook can outlive its CLI when the same pane is reused.
		// Keep live approvals and concurrent updates intact.
		if ext != nil && staleAgentHook(ext, insp, nowSnap) && pr.pane.CompareAndSetExternalAgent(ext, nil) {
			ext = nil
			changed = true
		}

		lastActivityAt := pr.lastAutoOutputAt
		if pr.progUpdatedAt.After(lastActivityAt) {
			lastActivityAt = pr.progUpdatedAt
		}

		// Handle Ctrl+C / Esc interrupt while an interactive CLI agent (like Claude)
		// stays open at its prompt without emitting a Stop hook or OSC 9;4;0.
		if !pr.lastInterrupt.IsZero() && now.Sub(pr.lastInterrupt) >= 1200*time.Millisecond {
			outputQuiet := pr.lastOutputAt.IsZero() || now.Sub(pr.lastOutputAt) >= 1000*time.Millisecond
			if outputQuiet {
				if pr.prog.State == terminal.ProgressIndeterminate && !pr.progUpdatedAt.After(pr.lastInterrupt) {
					pr.session.ClearProgress()
					pr.prog = terminal.ProgressInfo{}
					changed = true
				}
				if !pr.lastAutoOutputAt.IsZero() && !pr.lastAutoOutputAt.After(pr.lastInterrupt) {
					pr.session.ResetAutonomousOutput()
					pr.lastAutoOutputAt = time.Time{}
				}
				if ext != nil && ext.State == "running" && !ext.UpdatedAt.After(pr.lastInterrupt) {
					nextExt := *ext
					nextExt.State = "idle"
					nextExt.Tool = ""
					nextExt.UpdatedAt = now
					if pr.pane.CompareAndSetExternalAgent(ext, &nextExt) {
						ext = &nextExt
						changed = true
					} else {
						ext = pr.pane.ExternalAgentStatus()
					}
				}
			}
		}

		// Re-read external agent status atomically in case a concurrent muxHook
		// updated this pane while we were inspecting the process table.
		ext = pr.pane.ExternalAgentStatus()

		// Heuristic screen-based approval detection (Hook permission/error takes precedence).
		var screenState *terminal.ScreenAgentState
		if len(pr.bottomLines) > 0 && (ext == nil || (ext.State != "permission" && ext.State != "error")) {
			quietFor := terminal.DefaultScreenBlockQuietDuration
			if !pr.lastOutputAt.IsZero() {
				quietFor = now.Sub(pr.lastOutputAt)
			}
			classified := terminal.ClassifyScreenState(pr.bottomLines, terminal.ScreenClassifyOptions{
				Agent:         insp.Agent,
				QuietFor:      quietFor,
				CommandActive: true,
			})
			if classified.State == "blocked" {
				stCopy := classified
				screenState = &stCopy
			}
		}

		// Determine whether the foreground process is actively busy/running vs
		// an open interactive CLI agent sitting quietly at its own prompt.
		progActive := pr.prog.State == terminal.ProgressIndeterminate || pr.prog.State == terminal.ProgressNormal
		recentAutonomous := !pr.lastAutoOutputAt.IsZero() && now.Sub(pr.lastAutoOutputAt) < 2*time.Second
		running := true
		if screenState != nil {
			running = false
		} else if insp.Agent != "" {
			if ext != nil {
				running = ext.State == "running"
			} else {
				running = progActive || recentAutonomous
			}
		}

		nextDet := &DetectedTerminalAgent{
			Agent:         insp.Agent,
			AgentName:     insp.AgentName,
			Foreground:    insp.Foreground,
			Running:       running,
			CommandActive: true,
			ScreenState:   screenState,
			UpdatedAt:     now,
		}
		if ext == nil {
			nextDet.trackCodexCompletion(prevDet, pr.lastInterrupt, lastActivityAt)
		}
		nextBlocked := nextDet.IsScreenBlocked()
		prevPrompt := ""
		if prevDet != nil && prevDet.ScreenState != nil {
			prevPrompt = prevDet.ScreenState.PromptLine
		}
		nextPrompt := ""
		if nextDet.ScreenState != nil {
			nextPrompt = nextDet.ScreenState.PromptLine
		}
		if prevDet == nil ||
			prevDet.Agent != nextDet.Agent ||
			prevDet.AgentName != nextDet.AgentName ||
			prevDet.Foreground != nextDet.Foreground ||
			prevDet.Running != nextDet.Running ||
			!prevDet.CompletedAt.Equal(nextDet.CompletedAt) ||
			prevDet.CommandActive != nextDet.CommandActive ||
			prevBlocked != nextBlocked ||
			prevPrompt != nextPrompt {
			pr.pane.SetDetectedAgent(nextDet)
			changed = true
			if !prevBlocked && nextBlocked {
				m.publishEvent(daemon.MuxEvent{
					Type:        "agent.blocked",
					WorkspaceID: pr.wsID,
					TabID:       pr.tabID,
					PaneID:      pr.pane.ID,
					PaneUID:     pr.pane.UID,
					Detail:      nextPrompt,
				})
			} else if prevBlocked && !nextBlocked {
				m.publishEvent(daemon.MuxEvent{
					Type:        "agent.resumed",
					WorkspaceID: pr.wsID,
					TabID:       pr.tabID,
					PaneID:      pr.pane.ID,
					PaneUID:     pr.pane.UID,
					Detail:      "screen prompt cleared",
				})
			}
		}
	}

	if changed {
		m.emitChange()
	}
	return changed
}

func (m *WorkspaceManager) signalTerminalDataReady() {
	if m.closed.Load() {
		return
	}
	m.cbMu.RLock()
	fn := m.onTermDataReady
	m.cbMu.RUnlock()
	if fn != nil {
		fn(nil)
		return
	}
	m.ensureHeadlessDrainer()
	select {
	case m.termDrainCh <- struct{}{}:
	default:
	}
}

func (m *WorkspaceManager) ensureHeadlessDrainer() {
	m.termDrainOnce.Do(func() {
		go func() {
			defer close(m.termDrainDone)
			for {
				select {
				case <-m.termDrainStop:
					return
				case <-m.termDrainCh:
					for !m.closed.Load() {
						// If an external UI loop took ownership, stop draining in background.
						m.cbMu.RLock()
						hasExternal := m.onTermDataReady != nil
						m.cbMu.RUnlock()
						if hasExternal {
							break
						}
						if !m.DrainAllTerminals(DefaultTerminalDrainBytes) {
							break
						}
					}
				}
			}
		}()
	})
}

func (m *WorkspaceManager) hasPendingTerminalOutput() bool {
	m.mu.RLock()
	var tabs []*TerminalTab
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			tabs = append(tabs, p.Terms...)
		}
	}
	m.mu.RUnlock()
	for _, tab := range tabs {
		tab.VTMu.Lock()
		sess := tab.Session
		tab.VTMu.Unlock()
		if sess != nil && sess.HasPendingOutput() {
			return true
		}
	}
	return false
}

// maxRPCPreReadDrainBatches bounds synchronous RPC pre-read draining (2 * 64 KiB
// = 128 KiB max per pane) so high-throughput PTY floods cannot starve m.mu or
// stutter TUI rendering.
const maxRPCPreReadDrainBatches = 2

// drainTerminalTabVTMuLocked drains up to maxBytes of buffered PTY output from
// tab while the caller already holds tab.VTMu. It returns whether any bytes
// were fed into the VT emulator and whether more buffered bytes remain.
func (m *WorkspaceManager) drainTerminalTabVTMuLocked(tab *TerminalTab, maxBytes int) (drained bool, more bool) {
	if tab == nil || tab.Session == nil {
		return false, false
	}
	chunk, more := tab.Session.DrainOutput(maxBytes)
	if len(chunk) > 0 {
		tab.Session.Feed(chunk)
		return true, more
	}
	return false, more
}

// drainTerminalTabSimple drains up to maxBytes of coalesced PTY output from tab into
// its VT emulator and emits pane.output / UI change notifications.
func (m *WorkspaceManager) drainTerminalTabSimple(tab *TerminalTab, maxBytes int) (drained bool, more bool) {
	if tab == nil {
		return false, false
	}
	if maxBytes <= 0 {
		maxBytes = DefaultTerminalDrainBytes
	}
	tab.VTMu.Lock()
	drained, more = m.drainTerminalTabVTMuLocked(tab, maxBytes)
	tab.VTMu.Unlock()
	if drained {
		m.publishEvent(daemon.MuxEvent{
			Type:        "pane.output",
			WorkspaceID: tab.wsID,
			TabID:       tab.wsTabID,
			PaneID:      tab.paneID,
		})
		m.emitChange()
	}
	return drained, more
}

// FlushTerminalTab drains all currently buffered PTY output for tab.
func (m *WorkspaceManager) FlushTerminalTab(tab *TerminalTab) {
	if tab == nil {
		return
	}
	for {
		_, more := m.drainTerminalTabSimple(tab, DefaultTerminalDrainBytes)
		if !more {
			return
		}
	}
}

// DrainAllTerminals drains up to maxBytesPerTab of coalesced PTY output across
// every live terminal tab and reports whether any tab still has buffered bytes.
func (m *WorkspaceManager) DrainAllTerminals(maxBytesPerTab int) bool {
	if maxBytesPerTab <= 0 {
		maxBytesPerTab = DefaultTerminalDrainBytes
	}
	m.mu.RLock()
	var tabs []*TerminalTab
	for _, ws := range m.workspaces {
		for _, p := range ws.Panes {
			tabs = append(tabs, p.Terms...)
		}
	}
	m.mu.RUnlock()

	anyMore := false
	for _, tab := range tabs {
		_, more := m.drainTerminalTabSimple(tab, maxBytesPerTab)
		if more {
			anyMore = true
		}
	}
	return anyMore
}
