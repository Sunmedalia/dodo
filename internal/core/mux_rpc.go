package core

import (
	"context"
	"encoding/json"

	"dodo/internal/appport"
	"dodo/internal/core/muxrpc"
)

func (m *WorkspaceManager) buildRPCRouter() *muxrpc.Router {
	r := muxrpc.NewRouter(muxrpc.RecoverMiddleware())
	muxrpc.RegisterPaneHandlers(r, m)
	muxrpc.RegisterWorkspaceHandlers(r, m)
	muxrpc.RegisterPSHandlers(r, m)
	muxrpc.RegisterPortsHandlers(r, m)
	muxrpc.RegisterIOHandlers(r, m)
	muxrpc.RegisterScriptsHandlers(r, m)
	muxrpc.RegisterLayoutHandlers(r, m)
	muxrpc.RegisterSessionHandlers(r, m.Sessions())
	muxrpc.RegisterAgentHandlers(r, m)
	muxrpc.RegisterHookHandlers(r, m)
	muxrpc.RegisterReviewHandlers(r, m)
	muxrpc.RegisterInboxHandlers(r, m.Inbox())
	muxrpc.RegisterGroupHandlers(r, m.Groups())
	muxrpc.RegisterOrchestrationHandlers(r, m.Orchestration())
	muxrpc.RegisterDiagnosticsHandlers(r, m.Diagnostics())
	muxrpc.RegisterWorkbenchDomainHandlers(r, m)
	return r
}

func (m *WorkspaceManager) ensureRPCRouter() *muxrpc.Router {
	m.rpcRouterOnce.Do(func() {
		m.rpcRouter = m.buildRPCRouter()
	})
	return m.rpcRouter
}

// HandleControlRPC implements ControlServer.SetControlHandler for all `dodo mux` actions.
func (m *WorkspaceManager) HandleControlRPC(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	return m.ensureRPCRouter().Dispatch(ctx, action, payload)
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
