package server

import (
	"context"
	"encoding/json"
	"sync"
	"sync/atomic"

	"dodo/internal/appport"
	"dodo/internal/core"
	"dodo/internal/server/muxrpc"
)

// Compile-time assertions confirming core services and server coordinators
// satisfy every muxrpc transport backend contract.
var (
	_ muxrpc.SessionBackend              = (*core.SessionService)(nil)
	_ muxrpc.InboxBackend                = (*core.InboxService)(nil)
	_ muxrpc.GroupControlService         = (*core.GroupService)(nil)
	_ muxrpc.OrchestrationControlService = (*core.OrchestrationService)(nil)
	_ muxrpc.DiagnosticsBackend          = (*DiagnosticsService)(nil)
	_ muxrpc.WorkbenchDomainsBackend     = (*WorkbenchDomainService)(nil)
	_ muxrpc.TerminalStreamBackend       = (*ControlDispatcher)(nil)
	_ muxrpc.TerminalStreamOpsBackend    = (*ControlDispatcher)(nil)
	_ muxrpc.BotBackend                  = (*BotService)(nil)
)

// ControlDispatcher is the inbound control-plane coordinator sitting above
// internal/core. It routes all `dodo mux` control RPCs and streaming event
// subscriptions exclusively through WorkspaceManager.Kernel() and exported
// core domain services, never touching WorkspaceManager internal locks.
type ControlDispatcher struct {
	m               *core.WorkspaceManager
	k               *core.Kernel
	diag            *DiagnosticsService
	wb              *WorkbenchDomainService
	bot             *BotService
	routerOnce      sync.Once
	router          *muxrpc.Router
	psCache         psCacheState
	activeEventSubs atomic.Int32
	extraClientsMu  sync.RWMutex
	extraClientsFn  func() int
}

// SetAttachedClientsProvider registers an optional callback returning legacy
// in-process attached client count (excluding event-stream subscribers).
func (d *ControlDispatcher) SetAttachedClientsProvider(fn func() int) {
	if d == nil {
		return
	}
	d.extraClientsMu.Lock()
	d.extraClientsFn = fn
	d.extraClientsMu.Unlock()
}

// AttachedClients returns total connected workbench clients (event-stream
// subscribers plus any optional legacy UI clients).
func (d *ControlDispatcher) AttachedClients() int {
	if d == nil {
		return 0
	}
	total := int(d.activeEventSubs.Load())
	if total < 0 {
		total = 0
	}
	d.extraClientsMu.RLock()
	fn := d.extraClientsFn
	d.extraClientsMu.RUnlock()
	if fn != nil {
		if n := fn(); n > 0 {
			total += n
		}
	}
	return total
}

// NewControlDispatcher constructs a ControlDispatcher bound to mgr.
func NewControlDispatcher(mgr *core.WorkspaceManager) *ControlDispatcher {
	if mgr == nil {
		return &ControlDispatcher{}
	}
	d := &ControlDispatcher{
		m:    mgr,
		k:    mgr.Kernel(),
		diag: NewDiagnosticsService(mgr),
		wb:   NewWorkbenchDomainService(mgr),
	}
	d.bot = NewBotService(d)
	return d
}

// Bot returns the Dodo Operator Bot service owned by d.
func (d *ControlDispatcher) Bot() *BotService {
	if d == nil {
		return nil
	}
	return d.bot
}

// SetBotService replaces the Bot service (intended for server tests).
func (d *ControlDispatcher) SetBotService(svc *BotService) {
	if d == nil {
		return
	}
	if d.bot != nil {
		d.bot.Close()
	}
	d.bot = svc
}

// Close releases background services owned by the dispatcher (such as active Dodo Bot turns).
func (d *ControlDispatcher) Close() {
	if d == nil {
		return
	}
	if d.bot != nil {
		d.bot.Close()
	}
}

func (d *ControlDispatcher) requireReady() error {
	if d == nil || d.m == nil || d.k == nil {
		return appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	return nil
}

func (d *ControlDispatcher) buildRPCRouter() *muxrpc.Router {
	r := muxrpc.NewRouter(muxrpc.RecoverMiddleware())
	muxrpc.RegisterPaneHandlers(r, d)
	muxrpc.RegisterWorkspaceHandlers(r, d)
	muxrpc.RegisterPSHandlers(r, d)
	muxrpc.RegisterPortsHandlers(r, d)
	muxrpc.RegisterIOHandlers(r, d)
	muxrpc.RegisterScriptsHandlers(r, d)
	muxrpc.RegisterLayoutHandlers(r, d)
	muxrpc.RegisterSessionHandlers(r, d.m.Sessions())
	muxrpc.RegisterBotHandlers(r, d.bot)
	muxrpc.RegisterHookHandlers(r, d)
	muxrpc.RegisterReviewHandlers(r, d)
	muxrpc.RegisterInboxHandlers(r, d.m.Inbox())
	muxrpc.RegisterGroupHandlers(r, d.m.Groups())
	muxrpc.RegisterOrchestrationHandlers(r, d.m.Orchestration())
	muxrpc.RegisterDiagnosticsHandlers(r, d.diag)
	muxrpc.RegisterWorkbenchDomainHandlers(r, d.wb)
	muxrpc.RegisterStreamHandlers(r, d)
	return r
}

func (d *ControlDispatcher) ensureRPCRouter() *muxrpc.Router {
	d.routerOnce.Do(func() {
		d.router = d.buildRPCRouter()
	})
	return d.router
}

// HandleControlRPC dispatches all `dodo mux` control actions through muxrpc.
func (d *ControlDispatcher) HandleControlRPC(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	if err := d.requireReady(); err != nil {
		return nil, muxrpc.MapDomainError(err)
	}
	return d.ensureRPCRouter().Dispatch(ctx, action, payload)
}

// HandleSubscribeRPC implements ControlServer.SetSubscribeHandler for
// `dodo mux events` and `dodo mux follow`.
func (d *ControlDispatcher) HandleSubscribeRPC(ctx context.Context, payload json.RawMessage, emit func(json.RawMessage) error) error {
	if err := d.requireReady(); err != nil {
		return muxrpc.MapDomainError(err)
	}
	return muxrpc.NewSubscribeHandler(d).HandleSubscribeRPC(ctx, payload, emit)
}

// Diagnostics returns the DiagnosticsService owned by d.
func (d *ControlDispatcher) Diagnostics() *DiagnosticsService {
	if d == nil {
		return nil
	}
	return d.diag
}

// WorkbenchDomains returns the WorkbenchDomainService owned by d.
func (d *ControlDispatcher) WorkbenchDomains() *WorkbenchDomainService {
	if d == nil {
		return nil
	}
	return d.wb
}

// WorkspacePSOverview provides wire-compatible cross-worktree status summaries
// for legacy TUI consumers.
func (d *ControlDispatcher) WorkspacePSOverview(ctx context.Context, req muxrpc.PSRequestDTO) (muxrpc.PSResponseDTO, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.PSResponseDTO{}, muxrpc.MapDomainError(err)
	}
	return muxrpc.NewPSHandler(d).PS(ctx, req)
}

// ListProjectScripts provides wire-compatible script listings for legacy TUI consumers.
func (d *ControlDispatcher) ListProjectScripts(wsTarget string, includeDiscovered bool) (muxrpc.ScriptsResponseDTO, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.ScriptsResponseDTO{}, muxrpc.MapDomainError(err)
	}
	return muxrpc.NewScriptsHandler(d).ListWithDiscovered(wsTarget, includeDiscovered)
}

// RunProjectScript provides wire-compatible project script execution for legacy TUI consumers.
func (d *ControlDispatcher) RunProjectScript(ctx context.Context, req muxrpc.RunScriptRequestDTO) (muxrpc.RunScriptResponseDTO, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.RunScriptResponseDTO{}, muxrpc.MapDomainError(err)
	}
	return muxrpc.NewScriptsHandler(d).RunScript(ctx, req)
}

func invalidControl(msg string) error {
	return muxrpc.InvalidControl(msg)
}

func notFoundControl(msg string) error {
	return muxrpc.NotFoundControl(msg)
}

func busyControl(msg string) error {
	return muxrpc.BusyControl(msg)
}

func isNotFoundErr(err error) bool {
	if err == nil {
		return false
	}
	return appport.IsCode(appport.MapControlError(err, appport.CodeInternal), appport.CodeNotFound)
}
