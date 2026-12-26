package core

import (
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core/agentctrl"
	"dodo/internal/core/events"
	"dodo/internal/core/reviewctrl"
	"dodo/internal/core/session"
	"dodo/internal/core/termctrl"
	"dodo/internal/toolpath"
	"dodo/internal/workspace"
)

// Lock Hierarchy Invariant (strictly enforced by Kernel; never invert):
//
//  1. WorkspaceManager.mu (RWMutex) — outermost structural lock guarding
//     workspaces, tabs, layout trees, panes, active/last focus, and config.
//  2. AgentController.mu / TerminalTab.VTMu / ReviewController.mu /
//     FilesController.mu — per-pane and per-controller inner locks; may be
//     acquired while holding WorkspaceManager.mu, NEVER vice versa.
//  3. Events bus (events.Bus.mu) — leaf synchronization lock; may be invoked
//     under WorkspaceManager.mu or without it, never acquires WorkspaceManager.mu.
//  4. Callbacks (OnChange, OnTermOutput), OS process inspection, Git/filesystem
//     backend I/O, PTY/agent close, and blocking waits MUST execute AFTER
//     releasing WorkspaceManager.mu.
//
// Kernel encapsulates WorkspaceManager.mu completely so higher layers (such as
// internal/server) never acquire internal locks directly or hold raw mutable
// workspace/tab slices across lock boundaries.

const (
	// MaxPreviewFileBytes is the maximum file size read for workbench file previews.
	MaxPreviewFileBytes = reviewctrl.MaxPreviewFileBytes
	// MaxTermFlushChunks caps on-demand synchronous terminal VT flushes.
	MaxTermFlushChunks = termctrl.MaxFlushChunks
)

// Kernel is the lock-safe facade over WorkspaceManager for inbound server
// adapters, control RPC routers, local appport clients, and diagnostics.
// It adds zero fields to WorkspaceManager and never exposes WorkspaceManager.mu
// or raw unsynchronized mutable slices.
type Kernel struct {
	m *WorkspaceManager
}

// Kernel returns a lock-safe Kernel facade bound to m (or nil if m is nil).
func (m *WorkspaceManager) Kernel() *Kernel {
	if m == nil {
		return nil
	}
	return &Kernel{m: m}
}

func (k *Kernel) requireManager() error {
	if k == nil || k.m == nil {
		return appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	return nil
}

// KernelDiagnosticsMeta is an atomic read-only snapshot of manager identity,
// workspace count, and event bus counters for redacted diagnostics reporting.
type KernelDiagnosticsMeta struct {
	Version           string
	BuildID           string
	DaemonID          string
	Root              string
	Workspaces        int
	CurrentEventSeq   uint64
	EventSeqGapCount  uint64
	DaemonChangeCount uint64
}

// KernelWorkspaceRef is an immutable summary of a workspace's identity and root.
type KernelWorkspaceRef struct {
	ID         int
	Ref        string
	UID        string
	Title      string
	Root       string
	Branch     string
	IsWorktree bool
}

// NewSessionAutoSaverWithCallback constructs a SessionAutoSaver that invokes
// saveFn with the latest optional WorkbenchUIState on debounced and periodic
// ticks. Passing non-positive debounce or periodic durations uses core defaults.
func NewSessionAutoSaverWithCallback(saveFn func(ui *WorkbenchUIState) error, uiFn func() *WorkbenchUIState, onSaveErr func(error), debounce, periodic time.Duration) *SessionAutoSaver {
	if saveFn == nil {
		return &SessionAutoSaver{}
	}
	if debounce <= 0 {
		debounce = defaultSessionDebounce
	}
	if periodic <= 0 {
		periodic = defaultSessionPeriodic
	}
	return &SessionAutoSaver{
		inner: session.NewAutoSaver(func() error {
			var ui *WorkbenchUIState
			if uiFn != nil {
				ui = uiFn()
			}
			return saveFn(ui)
		}, session.AutoSaverOptions{
			Debounce:    debounce,
			Periodic:    periodic,
			OnSaveError: onSaveErr,
		}),
	}
}

// PermissionToAppPort converts a pending native agent permission into the
// transport-free appport representation.
func PermissionToAppPort(wsID, paneID int, p *PendingPermission) appport.PermissionItem {
	return agentctrl.PermissionToAppPort(wsID, paneID, p)
}

// --- Identity, Metadata, Counters, Config, Backend ---

// Root returns the main repository root path of the workbench.
func (k *Kernel) Root() string {
	if k == nil || k.m == nil {
		return ""
	}
	return k.m.root
}

// DaemonID returns the daemon identifier associated with the workbench.
func (k *Kernel) DaemonID() string {
	if k == nil || k.m == nil {
		return ""
	}
	k.m.mu.RLock()
	id := k.m.daemonID
	k.m.mu.RUnlock()
	return id
}

// Version returns the workbench version string.
func (k *Kernel) Version() string {
	if k == nil || k.m == nil {
		return ""
	}
	k.m.mu.RLock()
	v := k.m.version
	k.m.mu.RUnlock()
	return v
}

// BuildID returns the workbench binary build identifier.
func (k *Kernel) BuildID() string {
	if k == nil || k.m == nil {
		return ""
	}
	k.m.mu.RLock()
	b := k.m.buildID
	k.m.mu.RUnlock()
	return b
}

// ActiveWorkspaceID returns the currently focused workspace ID.
func (k *Kernel) ActiveWorkspaceID() int {
	if k == nil || k.m == nil {
		return 0
	}
	k.m.mu.RLock()
	id := k.m.activeWSID
	k.m.mu.RUnlock()
	return id
}

// LastPaneID returns the previously focused pane ID (or 0 if none).
func (k *Kernel) LastPaneID() int {
	if k == nil || k.m == nil {
		return 0
	}
	k.m.mu.RLock()
	id := k.m.lastPaneID
	k.m.mu.RUnlock()
	return id
}

// WorkspaceCount returns the current number of open workspaces.
func (k *Kernel) WorkspaceCount() int {
	if k == nil || k.m == nil {
		return 0
	}
	k.m.mu.RLock()
	n := len(k.m.workspaces)
	k.m.mu.RUnlock()
	return n
}

// StructuralRevision returns the monotonic structural revision counter.
func (k *Kernel) StructuralRevision() uint64 {
	if k == nil || k.m == nil {
		return 0
	}
	return k.m.structuralRev.Load()
}

// DiagnosticsMeta captures identity, workspace count, and event counters atomically.
func (k *Kernel) DiagnosticsMeta() KernelDiagnosticsMeta {
	if k == nil || k.m == nil {
		return KernelDiagnosticsMeta{}
	}
	m := k.m
	m.mu.RLock()
	out := KernelDiagnosticsMeta{
		Version:    m.version,
		BuildID:    m.buildID,
		DaemonID:   m.daemonID,
		Root:       m.root,
		Workspaces: len(m.workspaces),
	}
	m.mu.RUnlock()
	if m.events != nil {
		out.CurrentEventSeq = m.events.CurrentSeq()
	}
	out.EventSeqGapCount = m.eventSeqGapCount.Load()
	out.DaemonChangeCount = m.eventDaemonChangeCnt.Load()
	return out
}

// Config returns a copy of the active layered configuration.
func (k *Kernel) Config() config.Config {
	if k == nil || k.m == nil {
		return config.Config{}
	}
	return k.m.Config()
}

// ConfigWatchError returns the most recent config watch/reload error, or "".
func (k *Kernel) ConfigWatchError() string {
	if k == nil || k.m == nil {
		return ""
	}
	k.m.mu.RLock()
	errMsg := k.m.configWatchError
	k.m.mu.RUnlock()
	return errMsg
}

// SetConfigWatchError records (or clears when empty) the latest config watch/reload error
// and notifies connected clients so the UI can surface or dismiss the warning banner.
func (k *Kernel) SetConfigWatchError(errMsg string) {
	if k == nil || k.m == nil {
		return
	}
	errMsg = strings.TrimSpace(errMsg)
	k.m.mu.Lock()
	changed := k.m.configWatchError != errMsg
	k.m.configWatchError = errMsg
	k.m.mu.Unlock()
	if changed {
		k.m.emitChange()
		k.m.publishEvent(events.Event{Type: "config.updated", Detail: "watch_error"})
	}
}

// ExtraPaths returns a defensive copy of the configured extra PATH entries.
func (k *Kernel) ExtraPaths() []string {
	if k == nil || k.m == nil {
		return nil
	}
	k.m.mu.RLock()
	out := append([]string(nil), k.m.cfg.ExtraPaths...)
	k.m.mu.RUnlock()
	return out
}

// DefaultShell returns the configured shell binary path (may be empty).
func (k *Kernel) DefaultShell() string {
	if k == nil || k.m == nil {
		return ""
	}
	k.m.mu.RLock()
	sh := k.m.cfg.Shell
	k.m.mu.RUnlock()
	return sh
}

// UpdateConfig applies updated configuration across workspaces, agents, and terminals.
func (k *Kernel) UpdateConfig(cfg config.Config) {
	if k == nil || k.m == nil {
		return
	}
	k.m.UpdateConfig(cfg)
}

// ReloadConfig reloads configuration across workspaces and reconciles MCP servers.
func (k *Kernel) ReloadConfig(cfg config.Config) {
	if k == nil || k.m == nil {
		return
	}
	k.m.ReloadConfig(cfg)
}

// Backend returns the workspace filesystem/git/tool backend.
func (k *Kernel) Backend() workspace.Backend {
	if k == nil || k.m == nil {
		return nil
	}
	return k.m.backend
}

// ToolResolver returns the backend's toolpath resolver, or nil if unavailable.
func (k *Kernel) ToolResolver() *toolpath.Resolver {
	if k == nil || k.m == nil || k.m.backend == nil {
		return nil
	}
	return k.m.backend.ToolResolver()
}

// --- Event Bus, Counters, Change Notification ---

// Events returns the thread-safe domain event bus for subscriptions.
func (k *Kernel) Events() *events.Bus {
	if k == nil || k.m == nil {
		return nil
	}
	return k.m.events
}

// CurrentEventSeq returns the latest event sequence number published on the bus.
func (k *Kernel) CurrentEventSeq() uint64 {
	if k == nil || k.m == nil || k.m.events == nil {
		return 0
	}
	return k.m.events.CurrentSeq()
}

// PublishEvent stamps canonical refs and publishes ev onto the event bus,
// triggering inbox/group lifecycle hooks safely.
func (k *Kernel) PublishEvent(ev events.Event) {
	if k == nil || k.m == nil {
		return
	}
	k.m.publishEvent(ev)
}

// EmitChange bumps StructuralRevision, nudges background terminal drain, and
// invokes the registered OnChange observer. Must not be called with m.mu held.
func (k *Kernel) EmitChange() {
	if k == nil || k.m == nil {
		return
	}
	k.m.emitChange()
}

// EventSeqGapCount returns the cumulative number of event stream sequence gaps.
func (k *Kernel) EventSeqGapCount() uint64 {
	if k == nil || k.m == nil {
		return 0
	}
	return k.m.eventSeqGapCount.Load()
}

// RecordEventSeqGap increments and returns the event sequence gap counter.
func (k *Kernel) RecordEventSeqGap() uint64 {
	if k == nil || k.m == nil {
		return 0
	}
	return k.m.eventSeqGapCount.Add(1)
}

// EventDaemonChangeCount returns the cumulative number of daemon-changed resyncs.
func (k *Kernel) EventDaemonChangeCount() uint64 {
	if k == nil || k.m == nil {
		return 0
	}
	return k.m.eventDaemonChangeCnt.Load()
}

// RecordEventDaemonChange increments and returns the daemon-changed resync counter.
func (k *Kernel) RecordEventDaemonChange() uint64 {
	if k == nil || k.m == nil {
		return 0
	}
	return k.m.eventDaemonChangeCnt.Add(1)
}

// --- Narrow Core Service Accessors ---

func (k *Kernel) Sessions() *SessionService {
	if k == nil || k.m == nil {
		return nil
	}
	return k.m.Sessions()
}

func (k *Kernel) Inbox() *InboxService {
	if k == nil || k.m == nil {
		return nil
	}
	return k.m.Inbox()
}

func (k *Kernel) Groups() *GroupService {
	if k == nil || k.m == nil {
		return nil
	}
	return k.m.Groups()
}

func (k *Kernel) Orchestration() *OrchestrationService {
	if k == nil || k.m == nil {
		return nil
	}
	return k.m.Orchestration()
}

func (k *Kernel) Git() *GitWorkbenchService {
	if k == nil || k.m == nil {
		return nil
	}
	return k.m.Git()
}

func (k *Kernel) Layouts() *LayoutCommandService {
	if k == nil || k.m == nil {
		return nil
	}
	return k.m.Layouts()
}

func (k *Kernel) Queries() *WorkspaceQueryService {
	if k == nil || k.m == nil {
		return nil
	}
	return k.m.Queries()
}
