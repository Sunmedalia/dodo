package core

import (
	"context"

	"dodo/internal/core/muxrpc"
	"dodo/internal/daemon"
)

// Test-only helpers routing legacy internal/core integration test calls through
// the real internal/core/muxrpc transport adapters while keeping production
// *WorkspaceManager free of daemon-wire RPC wrapper methods.

func (m *WorkspaceManager) muxInbox(req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, error) {
	return muxrpc.NewInboxHandler(m.Inbox()).Inbox(context.Background(), req)
}

func (m *WorkspaceManager) muxHook(ctx context.Context, req daemon.MuxHookRequest) (daemon.MuxHookResponse, error) {
	return muxrpc.NewHookHandler(m).Hook(ctx, req)
}

func (m *WorkspaceManager) muxPermissions(req daemon.MuxPermissionsRequest) (daemon.MuxPermissionsResponse, error) {
	return muxrpc.NewAgentHandler(m).Permissions(req)
}

func (m *WorkspaceManager) muxApprove(req daemon.MuxApproveRequest) (daemon.MuxApproveResponse, error) {
	return muxrpc.NewAgentHandler(m).Approve(req)
}

func (m *WorkspaceManager) muxAgent(ctx context.Context, req daemon.MuxAgentRequest) (daemon.MuxAgentResponse, error) {
	return muxrpc.NewAgentHandler(m).Agent(ctx, req)
}
