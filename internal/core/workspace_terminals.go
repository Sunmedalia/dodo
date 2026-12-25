package core

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/core/termctrl"
	"dodo/internal/terminal"
)

// DefaultTerminalDrainBytes bounds each coalesced PTY drain slice so bursty
// terminal output cannot starve UI input or rendering.
const DefaultTerminalDrainBytes = termctrl.DefaultDrainBytes

// DetectedTerminalAgent aliases termctrl.DetectedAgent for internal/core compatibility.
type DetectedTerminalAgent = termctrl.DetectedAgent

// TerminalTab represents one live PTY session inside a Terminal pane.
// Note: TerminalTab mirrors termctrl.Tab and delegates all runtime operations
// (drain, view, copy, theme) to internal/core/termctrl. Its struct definition
// remains here solely so untouched package-internal callers (workspace_spawn.go)
// can continue setting unexported startup/scope fields until a follow-up wave
// migrates them to termctrl.Tab's exported methods.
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
	termctrl.SendStartupInput(s, i.key, i.paste)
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
	if len(t.pendingInput) >= termctrl.MaxStartupPendingInputs || t.pendingBytes+len(paste)+len(key.Text) > termctrl.MaxStartupPendingBytes {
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
	return termctrl.ShellDirectCommandArgs(shell, cmd)
}

func staleAgentHook(ext *ExternalAgentStatus, insp terminal.Inspection, before time.Time) bool {
	if ext == nil {
		return false
	}
	return termctrl.IsStaleAgentHook(ext.Agent, ext.State, ext.UpdatedAt, insp, before)
}

// paneBlockStatus returns the unified blocked/approval state for any pane,
// strictly prioritizing Native > Hook > Screen signals.
func paneBlockStatus(p *Pane) (blocked bool, source, kind, summary, agentName, permID string) {
	if p == nil {
		return false, "", "", "", "", ""
	}
	var nativePerm *termctrl.NativePermissionSignal
	if p.Agent != nil {
		snap := p.Agent.Summary()
		if len(snap.Permissions) > 0 {
			perm := snap.Permissions[0]
			nativePerm = &termctrl.NativePermissionSignal{
				ID:        perm.ID,
				Title:     perm.Title,
				AgentName: snap.AgentName,
			}
		}
	}
	var extSig *termctrl.ExternalBlockSignal
	if ext := p.ExternalAgentStatus(); ext != nil {
		extSig = &termctrl.ExternalBlockSignal{
			Agent:   ext.Agent,
			State:   ext.State,
			Message: ext.Message,
		}
	}
	st := termctrl.ResolveBlockStatus(p.ID, nativePerm, extSig, p.DetectedAgentStatus())
	return st.Blocked, st.Source, st.Kind, st.Summary, st.AgentName, st.PermID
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
	toExtSnap := func(e *ExternalAgentStatus) *termctrl.ExternalAgentSnapshot {
		if e == nil {
			return nil
		}
		return &termctrl.ExternalAgentSnapshot{
			Agent:     e.Agent,
			State:     e.State,
			Tool:      e.Tool,
			UpdatedAt: e.UpdatedAt,
		}
	}

	for _, pr := range probes {
		ext := pr.pane.ExternalAgentStatus()
		out := termctrl.EvaluateProbe(termctrl.ProbeInput{
			SnapshotAt:       nowSnap,
			Meta:             pr.meta,
			BottomLines:      pr.bottomLines,
			CmdRunning:       pr.cmdRunning,
			ShellIdle:        pr.shellIdle,
			LastOutputAt:     pr.lastOutputAt,
			LastAutoOutputAt: pr.lastAutoOutputAt,
			LastInterrupt:    pr.lastInterrupt,
			Progress:         pr.prog,
			ProgressAt:       pr.progUpdatedAt,
			External:         toExtSnap(ext),
			PrevDetected:     pr.pane.DetectedAgentStatus(),
		}, now, termctrl.ProbeCallbacks{
			ClearProgress:   pr.session.ClearProgress,
			ResetAutoOutput: pr.session.ResetAutonomousOutput,
			ClearExternal: func() bool {
				if pr.pane.CompareAndSetExternalAgent(ext, nil) {
					ext = nil
					return true
				}
				return false
			},
			SetExternalIdle: func(ts time.Time) (*termctrl.ExternalAgentSnapshot, bool) {
				if ext == nil {
					return nil, false
				}
				nextExt := *ext
				nextExt.State = "idle"
				nextExt.Tool = ""
				nextExt.UpdatedAt = ts
				if pr.pane.CompareAndSetExternalAgent(ext, &nextExt) {
					ext = &nextExt
					return toExtSnap(ext), true
				}
				ext = pr.pane.ExternalAgentStatus()
				return toExtSnap(ext), false
			},
			ReadExternal: func() *termctrl.ExternalAgentSnapshot {
				ext = pr.pane.ExternalAgentStatus()
				return toExtSnap(ext)
			},
		})
		if out.SetDetected {
			pr.pane.SetDetectedAgent(out.Detected)
		}
		if out.Changed {
			changed = true
		}
		if out.EmitBlocked {
			m.publishEvent(termctrl.AgentBlockedEvent(pr.wsID, pr.tabID, pr.pane.ID, pr.pane.UID, out.BlockedDetail))
		} else if out.EmitResumed {
			m.publishEvent(termctrl.AgentResumedEvent(pr.wsID, pr.tabID, pr.pane.ID, pr.pane.UID, out.ResumedDetail))
		}
	}

	if changed {
		m.emitChange()
	}
	return changed
}
