package core

import (
	"context"
	"time"

	"dodo/internal/core/termctrl"
	"dodo/internal/terminal"
)

// DefaultTerminalDrainBytes bounds each coalesced PTY drain slice so bursty
// terminal output cannot starve UI input or rendering.
const DefaultTerminalDrainBytes = termctrl.DefaultDrainBytes

// DetectedTerminalAgent aliases termctrl.DetectedAgent for internal/core compatibility.
type DetectedTerminalAgent = termctrl.DetectedAgent

// TerminalTab aliases termctrl.Tab as the single source of truth for live PTY
// sessions inside Terminal panes.
type TerminalTab = termctrl.Tab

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
