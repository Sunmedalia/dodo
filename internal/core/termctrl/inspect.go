package termctrl

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/events"
	"dodo/internal/terminal"
)

// DetectedAgent holds the latest background-inspected foreground process and
// AI CLI agent metadata for a terminal pane.
type DetectedAgent struct {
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
func (d *DetectedAgent) CodexRunning() bool {
	return d != nil && d.Agent == "codex" && d.CommandActive && d.Running && !d.IsScreenBlocked()
}

// TrackCodexCompletion infers completion of a hookless Codex turn from a
// running->quiet transition while keeping it separate from hook events and
// clearing it on new activity or interrupts.
func (d *DetectedAgent) TrackCodexCompletion(prev *DetectedAgent, interrupt, lastActivity time.Time) {
	if d == nil || d.Agent != "codex" || !d.CommandActive || d.Running || d.IsScreenBlocked() ||
		prev == nil || prev.Agent != d.Agent || !prev.CommandActive || interrupt.After(prev.UpdatedAt) {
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

// CodexDone reports whether a hookless Codex turn has an inferred completion.
func (d *DetectedAgent) CodexDone() bool {
	return d != nil && d.Agent == "codex" && d.CommandActive && !d.Running && !d.IsScreenBlocked() && !d.CompletedAt.IsZero()
}

// IsScreenBlocked reports whether the detected terminal state indicates an
// active screen-classified interactive approval/confirmation prompt.
func (d *DetectedAgent) IsScreenBlocked() bool {
	return d != nil && d.ScreenState != nil && d.ScreenState.State == "blocked"
}

// IsStaleAgentHook reports whether a completed/idle/error external hook from a
// different CLI agent predates the current foreground inspection snapshot.
func IsStaleAgentHook(extAgent, extState string, extUpdatedAt time.Time, insp terminal.Inspection, before time.Time) bool {
	if insp.Agent == "" || extUpdatedAt.After(before) {
		return false
	}
	switch extState {
	case "completed", "idle", "error":
		id, err := config.NormalizeHookAgentID(extAgent)
		return err == nil && id != insp.Agent
	}
	return false
}

// NativePermissionSignal carries a pending native agent permission prompt.
type NativePermissionSignal struct {
	ID        string
	Title     string
	AgentName string
}

// ExternalBlockSignal carries an external-hook status for block-state resolution.
type ExternalBlockSignal struct {
	Agent   string
	State   string
	Message string
}

// BlockStatus represents the unified blocked/approval state for a pane.
type BlockStatus struct {
	Blocked   bool
	Source    string
	Kind      string
	Summary   string
	AgentName string
	PermID    string
}

// ResolveBlockStatus resolves the unified blocked/approval state for a pane,
// strictly prioritizing Native > Hook > Screen signals.
func ResolveBlockStatus(paneID int, nativePerm *NativePermissionSignal, ext *ExternalBlockSignal, det *DetectedAgent) BlockStatus {
	if nativePerm != nil {
		return BlockStatus{
			Blocked:   true,
			Source:    "native",
			Kind:      "permission",
			Summary:   nativePerm.Title,
			AgentName: nativePerm.AgentName,
			PermID:    nativePerm.ID,
		}
	}
	if ext != nil && ext.State == "permission" {
		msg := strings.TrimSpace(ext.Message)
		if msg == "" {
			msg = ext.Agent + " waiting for approval"
		}
		return BlockStatus{
			Blocked:   true,
			Source:    "hook",
			Kind:      "permission",
			Summary:   msg,
			AgentName: ext.Agent,
			PermID:    fmt.Sprintf("ext-perm-%d", paneID),
		}
	}
	if det.IsScreenBlocked() {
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
		return BlockStatus{
			Blocked:   true,
			Source:    "screen",
			Kind:      k,
			Summary:   msg,
			AgentName: ag,
			PermID:    fmt.Sprintf("screen-block-%d", paneID),
		}
	}
	return BlockStatus{}
}

// ExternalAgentSnapshot is the read-only projection of an external hook status
// needed during foreground terminal state evaluation.
type ExternalAgentSnapshot struct {
	Agent     string
	State     string
	Tool      string
	UpdatedAt time.Time
}

// ProbeInput holds the lock-free snapshot collected for one terminal pane
// before foreground inspection and state evaluation.
type ProbeInput struct {
	SnapshotAt       time.Time
	Meta             terminal.MetadataSnapshot
	BottomLines      []string
	CmdRunning       bool
	ShellIdle        bool
	LastOutputAt     time.Time
	LastAutoOutputAt time.Time
	LastInterrupt    time.Time
	Progress         terminal.ProgressInfo
	ProgressAt       time.Time
	External         *ExternalAgentSnapshot
	PrevDetected     *DetectedAgent
}

// ProbeCallbacks performs atomic session/pane mutations during EvaluateProbe
// without coupling termctrl to WorkspaceManager or Pane types.
type ProbeCallbacks struct {
	ClearProgress   func()
	ResetAutoOutput func()
	ClearExternal   func() bool
	SetExternalIdle func(now time.Time) (*ExternalAgentSnapshot, bool)
	ReadExternal    func() *ExternalAgentSnapshot
}

// ProbeOutcome describes state updates and lifecycle events produced by EvaluateProbe.
type ProbeOutcome struct {
	Changed         bool
	SetDetected     bool
	Detected        *DetectedAgent
	EmitBlocked     bool
	BlockedDetail   string
	EmitResumed     bool
	ResumedDetail   string
}

// EvaluateProbe classifies one terminal pane's live foreground agent/command
// state, clearing stale progress/hook indicators and emitting screen-blocked /
// resumed transition decisions.
func EvaluateProbe(in ProbeInput, now time.Time, cb ProbeCallbacks) ProbeOutcome {
	var out ProbeOutcome
	ext := in.External
	prevDet := in.PrevDetected
	prevBlocked := prevDet.IsScreenBlocked()

	if !in.CmdRunning {
		// Shell is idle at prompt: clear any stuck OSC 9;4 progress and stale
		// running/permission external agent status (e.g. after exiting Claude).
		if in.Progress.State != terminal.ProgressHidden {
			if cb.ClearProgress != nil {
				cb.ClearProgress()
			}
			out.Changed = true
		}
		if !in.LastAutoOutputAt.IsZero() && cb.ResetAutoOutput != nil {
			cb.ResetAutoOutput()
		}
		if ext != nil && in.ShellIdle {
			staleAfterExit := ext.State == "running" || ext.State == "permission" || ext.State == "idle"
			interrupted := !in.LastInterrupt.IsZero() && in.LastInterrupt.After(ext.UpdatedAt)
			if staleAfterExit && (interrupted || now.Sub(ext.UpdatedAt) >= 800*time.Millisecond) {
				if cb.ClearExternal != nil && cb.ClearExternal() {
					out.Changed = true
				}
			}
		}
		if prevDet != nil {
			out.SetDetected = true
			out.Detected = nil
			out.Changed = true
			if prevBlocked {
				out.EmitResumed = true
				out.ResumedDetail = "shell idle"
			}
		}
		return out
	}

	// Foreground child process is running: inspect process group / OSC title.
	insp := terminal.InspectSnapshot(in.Meta)

	// A completed hook can outlive its CLI when the same pane is reused.
	// Keep live approvals and concurrent updates intact.
	if ext != nil && IsStaleAgentHook(ext.Agent, ext.State, ext.UpdatedAt, insp, in.SnapshotAt) {
		if cb.ClearExternal != nil && cb.ClearExternal() {
			ext = nil
			out.Changed = true
		}
	}

	lastActivityAt := in.LastAutoOutputAt
	if in.ProgressAt.After(lastActivityAt) {
		lastActivityAt = in.ProgressAt
	}

	prog := in.Progress
	lastAutoOutputAt := in.LastAutoOutputAt

	// Handle Ctrl+C / Esc interrupt while an interactive CLI agent (like Claude)
	// stays open at its prompt without emitting a Stop hook or OSC 9;4;0.
	if !in.LastInterrupt.IsZero() && now.Sub(in.LastInterrupt) >= 1200*time.Millisecond {
		outputQuiet := in.LastOutputAt.IsZero() || now.Sub(in.LastOutputAt) >= 1000*time.Millisecond
		if outputQuiet {
			if prog.State == terminal.ProgressIndeterminate && !in.ProgressAt.After(in.LastInterrupt) {
				if cb.ClearProgress != nil {
					cb.ClearProgress()
				}
				prog = terminal.ProgressInfo{}
				out.Changed = true
			}
			if !lastAutoOutputAt.IsZero() && !lastAutoOutputAt.After(in.LastInterrupt) {
				if cb.ResetAutoOutput != nil {
					cb.ResetAutoOutput()
				}
				lastAutoOutputAt = time.Time{}
			}
			if ext != nil && ext.State == "running" && !ext.UpdatedAt.After(in.LastInterrupt) && cb.SetExternalIdle != nil {
				nextExt, swapped := cb.SetExternalIdle(now)
				ext = nextExt
				if swapped {
					out.Changed = true
				}
			}
		}
	}

	// Re-read external agent status atomically in case a concurrent muxHook
	// updated this pane while we were inspecting the process table.
	if cb.ReadExternal != nil {
		ext = cb.ReadExternal()
	}

	// Heuristic screen-based approval detection (Hook permission/error takes precedence).
	var screenState *terminal.ScreenAgentState
	if len(in.BottomLines) > 0 && (ext == nil || (ext.State != "permission" && ext.State != "error")) {
		quietFor := terminal.DefaultScreenBlockQuietDuration
		if !in.LastOutputAt.IsZero() {
			quietFor = now.Sub(in.LastOutputAt)
		}
		classified := terminal.ClassifyScreenState(in.BottomLines, terminal.ScreenClassifyOptions{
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
	progActive := prog.State == terminal.ProgressIndeterminate || prog.State == terminal.ProgressNormal
	recentAutonomous := !lastAutoOutputAt.IsZero() && now.Sub(lastAutoOutputAt) < 2*time.Second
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

	nextDet := &DetectedAgent{
		Agent:         insp.Agent,
		AgentName:     insp.AgentName,
		Foreground:    insp.Foreground,
		Running:       running,
		CommandActive: true,
		ScreenState:   screenState,
		UpdatedAt:     now,
	}
	if ext == nil {
		nextDet.TrackCodexCompletion(prevDet, in.LastInterrupt, lastActivityAt)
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
		out.SetDetected = true
		out.Detected = nextDet
		out.Changed = true
		if !prevBlocked && nextBlocked {
			out.EmitBlocked = true
			out.BlockedDetail = nextPrompt
		} else if prevBlocked && !nextBlocked {
			out.EmitResumed = true
			out.ResumedDetail = "screen prompt cleared"
		}
	}
	return out
}

// AgentBlockedEvent constructs an agent.blocked domain event.
func AgentBlockedEvent(wsID, tabID, paneID int, paneUID, detail string) events.Event {
	return events.Event{
		Type:        "agent.blocked",
		WorkspaceID: wsID,
		TabID:       tabID,
		PaneID:      paneID,
		PaneUID:     paneUID,
		Detail:      detail,
	}
}

// AgentResumedEvent constructs an agent.resumed domain event.
func AgentResumedEvent(wsID, tabID, paneID int, paneUID, detail string) events.Event {
	return events.Event{
		Type:        "agent.resumed",
		WorkspaceID: wsID,
		TabID:       tabID,
		PaneID:      paneID,
		PaneUID:     paneUID,
		Detail:      detail,
	}
}
