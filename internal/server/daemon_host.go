package server

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/signal"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/core/ports"
	"dodo/internal/core/session"
)

// ManagedWorkbench is the narrow workbench port required by DaemonHost.
type ManagedWorkbench interface {
	Root() string
	GlobalStats() core.GlobalStats
	StructuralRevision() uint64
	ResumeOrchestration()
	SetSessionRestoredHandler(func())
	HandleControlRPC(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error)
	HandleSubscribeRPC(ctx context.Context, payload json.RawMessage, emit func(json.RawMessage) error) error
	ReloadConfig(cfg config.Config)
	SessionSnapshotPath() string
	SaveWorkbenchSnapshot(path string, ui *core.WorkbenchUIState) (string, session.WorkbenchSnapshot, error)
	ClearSessionSnapshot() error
}

// managerWorkbenchAdapter binds a *core.WorkspaceManager with its
// *ControlDispatcher so DaemonHost wires RPC handlers automatically without
// placing RPC methods on core.WorkspaceManager.
type managerWorkbenchAdapter struct {
	*core.WorkspaceManager
	disp *ControlDispatcher
}

func (a *managerWorkbenchAdapter) HandleControlRPC(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	return a.disp.HandleControlRPC(ctx, action, payload)
}

func (a *managerWorkbenchAdapter) HandleSubscribeRPC(ctx context.Context, payload json.RawMessage, emit func(json.RawMessage) error) error {
	return a.disp.HandleSubscribeRPC(ctx, payload, emit)
}

func (a *managerWorkbenchAdapter) CloseDispatcher() {
	if a != nil && a.disp != nil {
		a.disp.Close()
	}
}

var _ ManagedWorkbench = (*managerWorkbenchAdapter)(nil)

// ConfigReloader abstracts loading and watching layered configuration files.
type ConfigReloader interface {
	Load(globalPath, workspaceRoot string) (config.Config, error)
	Watch(globalPath, workspaceRoot string) (*config.ConfigWatcher, error)
}

type defaultConfigReloader struct{}

func (defaultConfigReloader) Load(globalPath, workspaceRoot string) (config.Config, error) {
	config.InvalidateExternalThemeCache()
	return config.LoadWithOptions(config.LoadOptions{
		GlobalPath:    globalPath,
		WorkspaceRoot: workspaceRoot,
	})
}

func (defaultConfigReloader) Watch(globalPath, workspaceRoot string) (*config.ConfigWatcher, error) {
	return config.NewConfigWatcher(config.LoadOptions{
		GlobalPath:    globalPath,
		WorkspaceRoot: workspaceRoot,
	})
}

// Re-export startup restore option/result types from internal/core/session.
type (
	StartupRestoreOptions = session.StartupRestoreOptions
	StartupRestoreResult  = session.StartupRestoreResult
)

// RestoreStartupSession loads and restores the saved workbench snapshot (backing
// up corrupt files) and applies an optional --resume native agent session ID.
func RestoreStartupSession(ctx context.Context, mgr *core.WorkspaceManager, cfg config.Config, opts StartupRestoreOptions) StartupRestoreResult {
	if mgr == nil {
		return StartupRestoreResult{}
	}
	return mgr.Sessions().RestoreStartup(ctx, cfg, opts)
}

// ApplyStartupResume resumes a saved Native Agent session by ID or "latest".
func ApplyStartupResume(mgr *core.WorkspaceManager, resumeID string) string {
	if mgr == nil {
		return ""
	}
	return mgr.Sessions().ApplyStartupResume(resumeID)
}

// DaemonUIHooks bridges optional TUI presentation state into DaemonHost.
// Every field may be nil when running a pure headless server daemon.
type DaemonUIHooks struct {
	AttachedClients    func() int
	SyncAttention      func(attachedClients int) (agentErrors, unreadDone int)
	UIStateSnapshot    func() *core.WorkbenchUIState
	OnBeforeFlushSave  func()
	OnSessionSaveError func(err error)
	OnSessionExitError func(err *core.SessionExitError)
	OnRequestShutdown  func(keepSession bool)
	OnConfigLoaded     func(fresh config.Config, announce bool)
	OnConfigWatchError func(changedPath string, err error)
}

// DaemonHostOptions configures a DaemonHost wrapping a workbench and control server.
type DaemonHostOptions struct {
	Manager                   *core.WorkspaceManager
	Workbench                 ManagedWorkbench
	Dispatcher                *ControlDispatcher
	Server                    ports.ControlServer
	Config                    config.Config
	ConfigLoader              ConfigReloader
	SessionAutoSave           bool
	PauseAutoSaveUntilRestore bool
	AutoSaveDebounce          time.Duration
	AutoSavePeriodic          time.Duration
	TermSignals               <-chan os.Signal
	UI                        DaemonUIHooks
}

// DaemonHost owns the headless daemon lifecycle for a ManagedWorkbench:
// control/subscribe/shutdown RPC registration, state snapshots, config
// reload/watching, and session snapshot auto-saving. It has zero UI/tcell
// dependencies and can run standalone via RunHeadless or cooperate with a TUI.
type DaemonHost struct {
	wb        ManagedWorkbench
	srv       ports.ControlServer
	cfgLoader ConfigReloader

	cfgMu sync.RWMutex
	cfg   config.Config

	sessionAutoSave  bool
	pauseAutoSave    bool
	autoSaveDebounce time.Duration
	autoSavePeriodic time.Duration
	saverMu          sync.Mutex
	sessionSaver     *core.SessionAutoSaver

	clearSnapshotOnExit    atomic.Bool
	preserveSnapshotOnExit atomic.Bool
	activeEventSubs        atomic.Int64
	finishOnce             sync.Once
	finishErr              error
	lastExitErr            atomic.Pointer[core.SessionExitError]

	notifyCh    chan struct{}
	quitCh      chan struct{}
	termSignals <-chan os.Signal
	quitOnce    sync.Once
	installOnce sync.Once

	uiMu sync.RWMutex
	ui   DaemonUIHooks
}

// SetUIHooks updates the optional TUI presentation callbacks used by DaemonHost.
// Safe to call concurrently or right after constructing DaemonHost.
func (h *DaemonHost) SetUIHooks(ui DaemonUIHooks) {
	if h == nil {
		return
	}
	h.uiMu.Lock()
	h.ui = ui
	h.uiMu.Unlock()
}

func (h *DaemonHost) getUI() DaemonUIHooks {
	if h == nil {
		return DaemonUIHooks{}
	}
	h.uiMu.RLock()
	ui := h.ui
	h.uiMu.RUnlock()
	return ui
}

// NewDaemonHost constructs a DaemonHost bound to opts.Workbench (or opts.Manager
// wrapped automatically with a ControlDispatcher) and opts.Server.
func NewDaemonHost(opts DaemonHostOptions) *DaemonHost {
	wb := opts.Workbench
	if wb == nil && opts.Manager != nil {
		disp := opts.Dispatcher
		if disp == nil {
			disp = NewControlDispatcher(opts.Manager)
		}
		if opts.UI.AttachedClients != nil {
			disp.SetAttachedClientsProvider(opts.UI.AttachedClients)
		}
		wb = &managerWorkbenchAdapter{
			WorkspaceManager: opts.Manager,
			disp:             disp,
		}
	}
	cfgLoader := opts.ConfigLoader
	if cfgLoader == nil {
		cfgLoader = defaultConfigReloader{}
	}
	return &DaemonHost{
		wb:               wb,
		srv:              opts.Server,
		cfgLoader:        cfgLoader,
		cfg:              opts.Config,
		sessionAutoSave:  opts.SessionAutoSave,
		pauseAutoSave:    opts.PauseAutoSaveUntilRestore,
		autoSaveDebounce: opts.AutoSaveDebounce,
		autoSavePeriodic: opts.AutoSavePeriodic,
		notifyCh:         make(chan struct{}, 1),
		quitCh:           make(chan struct{}),
		termSignals:      opts.TermSignals,
		ui:               opts.UI,
	}
}

// Close cancels background control-plane services (such as Dodo Bot turns) owned by h.
func (h *DaemonHost) Close() {
	if h == nil || h.wb == nil {
		return
	}
	if closer, ok := h.wb.(interface{ CloseDispatcher() }); ok {
		closer.CloseDispatcher()
	}
}

// InstallHandlers binds control, subscribe, and shutdown RPC handlers plus
// initial daemon state onto the underlying ControlServer. Safe to invoke before
// daemon.Server.Start so clients waking from SignalReady never race setup.
func (h *DaemonHost) InstallHandlers() {
	if h == nil || h.srv == nil || h.wb == nil {
		return
	}
	h.installOnce.Do(h.installHandlers)
}

func (h *DaemonHost) installHandlers() {
	h.wb.SetSessionRestoredHandler(h.resumeAfterRestore)
	if sp, ok := h.wb.(interface{ SetSessionPausedHandler(func()) }); ok {
		sp.SetSessionPausedHandler(h.pauseSessionAutoSave)
	}
	h.wb.ResumeOrchestration()
	h.srv.SetControlHandler(h.wb.HandleControlRPC)
	h.srv.SetSubscribeHandler(func(ctx context.Context, payload json.RawMessage, emit func(json.RawMessage) error) error {
		trackClient := isWorkbenchEventSubscribe(payload)
		if trackClient {
			h.activeEventSubs.Add(1)
			if h.getUI().SyncAttention == nil {
				h.UpdateState(0)
			}
			defer func() {
				h.activeEventSubs.Add(-1)
				if h.getUI().SyncAttention == nil {
					h.UpdateState(0)
				}
			}()
		}
		return h.wb.HandleSubscribeRPC(ctx, payload, emit)
	})
	ports.SetShutdownHandler(h.srv, func(opts ports.ShutdownRequest) error {
		stats := h.wb.GlobalStats()
		if opts.IdleOnly && !opts.Force {
			attached := 0
			if ui := h.getUI(); ui.AttachedClients != nil {
				attached = ui.AttachedClients()
			}
			attached = h.effectiveAttachedClients(attached)
			if attached > 1 {
				return &ports.ShutdownRefusedError{
					Message: fmt.Sprintf("cannot stop active daemon for %s: %d client terminals are currently attached", h.wb.Root(), attached),
				}
			}
			if attached == 1 {
				return &ports.ShutdownRefusedError{
					Message: fmt.Sprintf("cannot stop active daemon for %s: client terminal is currently attached", h.wb.Root()),
				}
			}
			if stats.RunningAgents > 0 || stats.Terminals > 0 {
				return &ports.ShutdownRefusedError{Message: "daemon has active agents or terminals"}
			}
		}
		h.RequestShutdown(opts.KeepSession)
		return nil
	})
	h.UpdateState(0)
}

func (h *DaemonHost) sessionSnapshotProtected() bool {
	if h == nil {
		return false
	}
	h.saverMu.Lock()
	defer h.saverMu.Unlock()
	return !h.sessionAutoSave || h.pauseAutoSave || (h.sessionSaver != nil && h.sessionSaver.IsPaused())
}

func (h *DaemonHost) effectiveAttachedClients(explicit int) int {
	total := max(0, explicit)
	if subs := int(h.activeEventSubs.Load()); subs > 0 {
		total += subs
	}
	return total
}

func isWorkbenchEventSubscribe(payload json.RawMessage) bool {
	var peek struct {
		Kind     string   `json:"kind"`
		NoFollow bool     `json:"noFollow"`
		Topics   []string `json:"topics"`
	}
	if len(payload) == 0 {
		return true
	}
	if err := json.Unmarshal(payload, &peek); err != nil {
		return false
	}
	if peek.NoFollow || len(peek.Topics) > 0 {
		return false
	}
	k := strings.ToLower(strings.TrimSpace(peek.Kind))
	return k == "" || k == "events"
}

// UpdateState pushes live workspace/agent/attention counters to ControlServer.
func (h *DaemonHost) UpdateState(attachedClients int) {
	if h == nil || h.srv == nil || h.wb == nil {
		return
	}
	attachedClients = h.effectiveAttachedClients(attachedClients)
	g := h.wb.GlobalStats()
	agentErrors := 0
	unreadDone := 0
	if ui := h.getUI(); ui.SyncAttention != nil {
		agentErrors, unreadDone = ui.SyncAttention(attachedClients)
	}
	ports.UpdateControlState(h.srv, ports.DaemonState{
		AgentErrors:        agentErrors,
		UnreadDone:         unreadDone,
		Root:               h.wb.Root(),
		Attached:           attachedClients > 0,
		AttachedClients:    attachedClients,
		Terminals:          g.Terminals,
		ActiveAgents:       g.ActiveAgents,
		PendingPermissions: g.PendingPermissions,
		PendingReviews:     g.PendingReviews,
		WorkspaceMode:      "ade",
		ActiveLanes:        g.Workspaces,
		RunningLanes:       g.RunningAgents,
		SessionProtected:   h.sessionSnapshotProtected(),
	})
}

// RequestShutdown triggers shutdown and records whether the saved session
// snapshot should be preserved (keepSession=true) or cleared on exit.
func (h *DaemonHost) RequestShutdown(keepSession bool) {
	if h == nil {
		return
	}
	if keepSession {
		h.SetPreserveSnapshotOnExit()
	} else {
		h.SetClearSnapshotOnExit()
	}
	if ui := h.getUI(); ui.OnRequestShutdown != nil {
		ui.OnRequestShutdown(keepSession)
		return
	}
	h.quitOnce.Do(func() { close(h.quitCh) })
}

// SetClearSnapshotOnExit marks the saved snapshot for removal on exit unless
// SetPreserveSnapshotOnExit has already been requested.
func (h *DaemonHost) SetClearSnapshotOnExit() {
	if h == nil {
		return
	}
	if !h.preserveSnapshotOnExit.Load() {
		h.clearSnapshotOnExit.Store(true)
	}
}

// SetPreserveSnapshotOnExit ensures the saved snapshot is flushed and kept on exit.
func (h *DaemonHost) SetPreserveSnapshotOnExit() {
	if h == nil {
		return
	}
	h.preserveSnapshotOnExit.Store(true)
	h.clearSnapshotOnExit.Store(false)
}

// A restore can arrive between SignalReady and StartSessionAutoSave.
// Record the transition even when the saver has not started yet.
func (h *DaemonHost) resumeAfterRestore() {
	h.saverMu.Lock()
	h.pauseAutoSave = false
	if h.sessionSaver != nil {
		h.sessionSaver.SetPaused(false)
		h.sessionSaver.MarkDirty()
	}
	h.saverMu.Unlock()
	h.UpdateState(0)
}

func (h *DaemonHost) pauseSessionAutoSave() {
	h.saverMu.Lock()
	h.pauseAutoSave = true
	if h.sessionSaver != nil {
		h.sessionSaver.SetPaused(true)
	}
	h.saverMu.Unlock()
	h.UpdateState(0)
}

// StartSessionAutoSave creates and starts the SessionAutoSaver when enabled.
func (h *DaemonHost) StartSessionAutoSave() *core.SessionAutoSaver {
	if h == nil || !h.sessionAutoSave || h.wb == nil {
		return nil
	}
	h.saverMu.Lock()
	defer h.saverMu.Unlock()
	if h.sessionSaver != nil {
		return h.sessionSaver
	}
	wb := h.wb
	saver := core.NewSessionAutoSaverWithCallback(
		func(ui *core.WorkbenchUIState) error {
			_, _, err := wb.SaveWorkbenchSnapshot("", ui)
			return err
		},
		func() *core.WorkbenchUIState {
			if ui := h.getUI(); ui.UIStateSnapshot != nil {
				return ui.UIStateSnapshot()
			}
			return nil
		},
		func(err error) {
			if ui := h.getUI(); ui.OnSessionSaveError != nil {
				ui.OnSessionSaveError(err)
			}
		},
		h.autoSaveDebounce,
		h.autoSavePeriodic,
	)
	if h.pauseAutoSave {
		saver.SetPaused(true)
	}
	saver.Start()
	h.sessionSaver = saver
	return saver
}

// SessionAutoSaver returns the active SessionAutoSaver, if any.
func (h *DaemonHost) SessionAutoSaver() *core.SessionAutoSaver {
	if h == nil {
		return nil
	}
	h.saverMu.Lock()
	defer h.saverMu.Unlock()
	return h.sessionSaver
}

// MarkSessionDirty schedules a debounced session snapshot write.
func (h *DaemonHost) MarkSessionDirty() {
	if saver := h.SessionAutoSaver(); saver != nil {
		saver.MarkDirty()
	}
}

// HandleStructuralNotify checks whether StructuralRevision advanced and marks
// the session snapshot dirty when it did.
func (h *DaemonHost) HandleStructuralNotify(lastStructuralRev *uint64) bool {
	if h == nil || h.wb == nil {
		return false
	}
	cur := h.wb.StructuralRevision()
	if lastStructuralRev != nil && cur == *lastStructuralRev {
		return false
	}
	if lastStructuralRev != nil {
		*lastStructuralRev = cur
	}
	if ui := h.getUI(); ui.OnBeforeFlushSave != nil {
		ui.OnBeforeFlushSave()
	}
	h.MarkSessionDirty()
	return true
}

// LastSessionExitError returns any final save or clear error recorded when
// FinishSessionAutoSave ran on shutdown, preserving path and recovery hint.
func (h *DaemonHost) LastSessionExitError() *core.SessionExitError {
	if h == nil {
		return nil
	}
	return h.lastExitErr.Load()
}

// FinishSessionAutoSave stops the auto-saver and either clears or flushes the
// session snapshot according to how shutdown was requested. Idempotent: final
// failures are wrapped with path/hint and reported at most once.
func (h *DaemonHost) FinishSessionAutoSave() error {
	if h == nil {
		return nil
	}
	h.finishOnce.Do(func() {
		saver := h.SessionAutoSaver()
		snapPath := ""
		if h.wb != nil {
			snapPath = h.wb.SessionSnapshotPath()
		}
		if h.clearSnapshotOnExit.Load() && !h.preserveSnapshotOnExit.Load() {
			h.saverMu.Lock()
			paused := h.pauseAutoSave || (saver != nil && saver.IsPaused())
			autoSaveEnabled := h.sessionAutoSave
			h.saverMu.Unlock()
			if saver != nil {
				saver.StopWithoutFlush()
			}
			// Never delete a pre-existing or protected snapshot when session
			// auto-save is disabled (--no-session / off) or paused (prompt mode,
			// future version, unsupported layout, or unreadable/corrupt protection).
			if h.wb != nil && autoSaveEnabled && !paused {
				if err := h.wb.ClearSessionSnapshot(); err != nil {
					exitErr := &core.SessionExitError{
						Operation: "clear",
						Path:      snapPath,
						Hint:      "remove the stale snapshot file manually or start next time with --no-session",
						Err:       err,
					}
					h.lastExitErr.Store(exitErr)
					h.finishErr = exitErr
					if ui := h.getUI(); ui.OnSessionExitError != nil {
						ui.OnSessionExitError(exitErr)
					}
				}
			}
			return
		}
		if saver != nil {
			if ui := h.getUI(); ui.OnBeforeFlushSave != nil {
				ui.OnBeforeFlushSave()
			}
			if err := saver.StopAndFlush(); err != nil {
				exitErr := &core.SessionExitError{
					Operation: "save",
					Path:      snapPath,
					Hint:      "check directory permissions and free disk space; any previously committed snapshot remains intact",
					Err:       err,
				}
				h.lastExitErr.Store(exitErr)
				h.finishErr = exitErr
				if ui := h.getUI(); ui.OnSessionExitError != nil {
					ui.OnSessionExitError(exitErr)
				}
			}
		}
	})
	return h.finishErr
}

// StartConfigWatcher creates a ConfigWatcher for the configured global config
// file scoped to workspaceRoot (or wb.Root() when empty).
func (h *DaemonHost) StartConfigWatcher(workspaceRoot string) *config.ConfigWatcher {
	if h == nil {
		return nil
	}
	h.cfgMu.RLock()
	cfgPath := h.cfg.FilePath
	h.cfgMu.RUnlock()
	if cfgPath == "" {
		return nil
	}
	if strings.TrimSpace(workspaceRoot) == "" && h.wb != nil {
		workspaceRoot = h.wb.Root()
	}
	w, err := h.cfgLoader.Watch(cfgPath, workspaceRoot)
	if err != nil {
		return nil
	}
	return w
}

// ReloadConfig reloads layered config from disk and applies it to the workbench
// (or forwards to UI.OnConfigLoaded when a TUI is attached).
func (h *DaemonHost) ReloadConfig(workspaceRoot string, announce bool) {
	if h == nil {
		return
	}
	h.cfgMu.RLock()
	cfgPath := h.cfg.FilePath
	h.cfgMu.RUnlock()
	if cfgPath == "" {
		return
	}
	if strings.TrimSpace(workspaceRoot) == "" && h.wb != nil {
		workspaceRoot = h.wb.Root()
	}
	fresh, err := h.cfgLoader.Load(cfgPath, workspaceRoot)
	if err != nil {
		if kp, ok := h.wb.(interface{ Kernel() *core.Kernel }); ok && kp.Kernel() != nil {
			kp.Kernel().SetConfigWatchError(err.Error())
		}
		if ui := h.getUI(); ui.OnConfigWatchError != nil {
			ui.OnConfigWatchError(cfgPath, err)
		}
		return
	}
	h.applyLoadedConfig(fresh, announce)
}

func (h *DaemonHost) applyLoadedConfig(fresh config.Config, announce bool) {
	h.cfgMu.Lock()
	h.cfg = fresh
	h.cfgMu.Unlock()
	if ui := h.getUI(); ui.OnConfigLoaded != nil {
		ui.OnConfigLoaded(fresh, announce)
		return
	}
	if h.wb != nil {
		h.wb.ReloadConfig(fresh)
	}
}

// Notify signals the RunHeadless event loop that manager state may have changed.
func (h *DaemonHost) Notify() {
	if h == nil {
		return
	}
	select {
	case h.notifyCh <- struct{}{}:
	default:
	}
}

// RunHeadless runs a pure server daemon loop with zero TUI or tcell dependencies.
// Final session save/clear failures during shutdown are returned to the caller.
func (h *DaemonHost) RunHeadless(ctx context.Context) (retErr error) {
	if h == nil || h.srv == nil || h.wb == nil {
		return nil
	}
	h.InstallHandlers()
	h.StartSessionAutoSave()
	defer func() {
		if closer, ok := h.wb.(interface{ CloseDispatcher() }); ok {
			closer.CloseDispatcher()
		}
		if bs, ok := h.srv.(interface{ BeginShutdown() }); ok {
			bs.BeginShutdown()
		}
		if err := h.FinishSessionAutoSave(); err != nil && retErr == nil {
			retErr = err
		}
	}()

	reloadSigCh := make(chan os.Signal, 1)
	if sigs := daemonReloadSignals(); len(sigs) > 0 {
		signal.Notify(reloadSigCh, sigs...)
		defer signal.Stop(reloadSigCh)
	}
	termSigCh := h.termSignals
	if termSigCh == nil {
		sigCh := make(chan os.Signal, 2)
		signal.Notify(sigCh, syscall.SIGTERM, os.Interrupt)
		defer signal.Stop(sigCh)
		termSigCh = sigCh
	}

	cfgWatcher := h.StartConfigWatcher(h.wb.Root())
	var watchCh <-chan config.WatchEvent
	if cfgWatcher != nil {
		defer cfgWatcher.Close()
		watchCh = cfgWatcher.Events()
	}

	lastStructuralRev := h.wb.StructuralRevision()
	tick := time.NewTicker(3 * time.Second)
	defer tick.Stop()

	for {
		select {
		case <-ctx.Done():
			return nil
		case <-termSigCh:
			h.RequestShutdown(true)
			return nil
		case <-h.srv.ShutdownCh():
			return nil
		case <-h.quitCh:
			return nil
		case <-tick.C:
			h.UpdateState(0)
		case <-h.srv.ReloadCh():
			h.ReloadConfig(h.wb.Root(), false)
		case <-reloadSigCh:
			h.ReloadConfig(h.wb.Root(), true)
		case wev, ok := <-watchCh:
			if !ok {
				watchCh = nil
				continue
			}
			if wev.Err != nil {
				if kp, ok := h.wb.(interface{ Kernel() *core.Kernel }); ok && kp.Kernel() != nil {
					kp.Kernel().SetConfigWatchError(wev.Err.Error())
				}
				if ui := h.getUI(); ui.OnConfigWatchError != nil {
					ui.OnConfigWatchError(wev.ChangedPath, wev.Err)
				}
				continue
			}
			h.applyLoadedConfig(wev.Config, false)
		case <-h.notifyCh:
			if h.HandleStructuralNotify(&lastStructuralRev) {
				h.UpdateState(0)
			}
		}
	}
}
