package core

import (
	"context"
	"encoding/json"
	"sync"

	"dodo/internal/appport"
	"dodo/internal/core/muxrpc"
)

// muxService is the cohesive mux control coordinator owned by WorkspaceManager.
// It owns target resolution, control RPC routing, pane/workspace/capture/list/
// send/wait/exec/prompt/ps/scripts/events/layout/ports/review/agent/hook RPC
// domains, directly backing internal/core/muxrpc handlers without thin adapters.
type muxService struct {
	m          *WorkspaceManager
	routerOnce sync.Once
	router     *muxrpc.Router
	psCache    psCacheState
}

func (m *WorkspaceManager) mux() *muxService {
	if m == nil {
		return nil
	}
	if m.muxSvc == nil {
		return &muxService{m: m}
	}
	return m.muxSvc
}

func (mx *muxService) buildRPCRouter() *muxrpc.Router {
	r := muxrpc.NewRouter(muxrpc.RecoverMiddleware())
	muxrpc.RegisterPaneHandlers(r, mx)
	muxrpc.RegisterWorkspaceHandlers(r, mx)
	muxrpc.RegisterPSHandlers(r, mx)
	muxrpc.RegisterPortsHandlers(r, mx)
	muxrpc.RegisterIOHandlers(r, mx)
	muxrpc.RegisterScriptsHandlers(r, mx)
	muxrpc.RegisterLayoutHandlers(r, mx)
	muxrpc.RegisterSessionHandlers(r, mx.m.Sessions())
	muxrpc.RegisterAgentHandlers(r, mx)
	muxrpc.RegisterHookHandlers(r, mx)
	muxrpc.RegisterReviewHandlers(r, mx)
	muxrpc.RegisterInboxHandlers(r, mx.m.Inbox())
	muxrpc.RegisterGroupHandlers(r, mx.m.Groups())
	muxrpc.RegisterOrchestrationHandlers(r, mx.m.Orchestration())
	muxrpc.RegisterDiagnosticsHandlers(r, mx.m.Diagnostics())
	muxrpc.RegisterWorkbenchDomainHandlers(r, mx.m.workbenchDomains())
	return r
}

func (mx *muxService) ensureRPCRouter() *muxrpc.Router {
	mx.routerOnce.Do(func() {
		mx.router = mx.buildRPCRouter()
	})
	return mx.router
}

// HandleControlRPC dispatches all `dodo mux` control actions through muxService.
func (mx *muxService) HandleControlRPC(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	return mx.ensureRPCRouter().Dispatch(ctx, action, payload)
}

// HandleControlRPC implements ControlServer.SetControlHandler for all `dodo mux` actions.
func (m *WorkspaceManager) HandleControlRPC(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	return m.mux().HandleControlRPC(ctx, action, payload)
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

func staleControl(msg string) error {
	return muxrpc.StaleControl(msg)
}

func isNotFoundErr(err error) bool {
	if err == nil {
		return false
	}
	return appport.IsCode(appport.MapControlError(err, appport.CodeInternal), appport.CodeNotFound)
}
