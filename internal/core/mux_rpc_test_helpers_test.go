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

func (m *WorkspaceManager) muxSplit(req daemon.MuxSplitRequest) (daemon.MuxSplitResponse, error) {
	return muxrpc.NewPaneHandler(m).Split(req)
}

func (m *WorkspaceManager) muxFocus(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m).Focus(req)
}

func (m *WorkspaceManager) muxZoom(req daemon.MuxZoomRequest) (daemon.MuxZoomResponse, error) {
	return muxrpc.NewPaneHandler(m).Zoom(req)
}

func (m *WorkspaceManager) muxResize(req daemon.MuxResizeRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m).Resize(req)
}

func (m *WorkspaceManager) muxLayout(req daemon.MuxLayoutRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m).Layout(req)
}

func (m *WorkspaceManager) muxBalanceLayout(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m).BalanceLayout(req)
}

func (m *WorkspaceManager) muxKillPane(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m).KillPane(req)
}

func (m *WorkspaceManager) muxHide(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m).Hide(req)
}

func (m *WorkspaceManager) muxShow(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m).Show(req)
}

func (m *WorkspaceManager) muxToggle(req daemon.MuxToggleRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m).Toggle(req)
}

func (m *WorkspaceManager) muxRenamePane(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m).RenamePane(req)
}

func (m *WorkspaceManager) muxRespawnPane(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m).RespawnPane(req)
}

func (m *WorkspaceManager) muxSwapPane(req daemon.MuxSwapPaneRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m).SwapPane(req)
}

func (m *WorkspaceManager) muxBreakPane(req daemon.MuxBreakPaneRequest) (daemon.MuxBreakPaneResponse, error) {
	return muxrpc.NewPaneHandler(m).BreakPane(req)
}

func (m *WorkspaceManager) muxJoinPane(req daemon.MuxJoinPaneRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m).JoinPane(req)
}

func (m *WorkspaceManager) muxSyncInput(req daemon.MuxSyncInputRequest) (daemon.MuxSyncInputResponse, error) {
	return muxrpc.NewPaneHandler(m).SyncInput(req)
}

func (m *WorkspaceManager) muxPopup(req daemon.MuxPopupRequest) (daemon.MuxPopupResponse, error) {
	return muxrpc.NewPaneHandler(m).Popup(req)
}

func (m *WorkspaceManager) muxOpen(ctx context.Context, req daemon.MuxOpenRequest) (daemon.MuxOpenResponse, error) {
	return muxrpc.NewPaneHandler(m).Open(ctx, req)
}

func (m *WorkspaceManager) muxList(req daemon.MuxListRequest) daemon.MuxListResponse {
	return muxrpc.NewWorkspaceHandler(m).List(req)
}

func (m *WorkspaceManager) muxNewWorkspace(ctx context.Context, req daemon.MuxNewWorkspaceRequest) (daemon.MuxNewWorkspaceResponse, error) {
	return muxrpc.NewWorkspaceHandler(m).NewWorkspace(ctx, req)
}

func (m *WorkspaceManager) muxKillWorkspace(ctx context.Context, req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewWorkspaceHandler(m).KillWorkspace(ctx, req)
}

func (m *WorkspaceManager) muxRenameWorkspace(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewWorkspaceHandler(m).RenameWorkspace(req)
}

func (m *WorkspaceManager) muxNewTab(req daemon.MuxNewTabRequest) (daemon.MuxNewTabResponse, error) {
	return muxrpc.NewWorkspaceHandler(m).NewTab(req)
}

func (m *WorkspaceManager) muxListTabs(req daemon.MuxListTabsRequest) (daemon.MuxListTabsResponse, error) {
	return muxrpc.NewWorkspaceHandler(m).ListTabs(req)
}

func (m *WorkspaceManager) muxSwitchTab(req daemon.MuxSwitchTabRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewWorkspaceHandler(m).SwitchTab(req)
}

func (m *WorkspaceManager) muxRenameTab(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewWorkspaceHandler(m).RenameTab(req)
}

func (m *WorkspaceManager) muxKillTab(req daemon.MuxKillTabRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewWorkspaceHandler(m).KillTab(req)
}

func (m *WorkspaceManager) muxPS(ctx context.Context, req daemon.MuxPSRequest) (daemon.MuxPSResponse, error) {
	return muxrpc.NewPSHandler(m).PS(ctx, req)
}

func (m *WorkspaceManager) muxCapture(req daemon.MuxCaptureRequest) (daemon.MuxCaptureResponse, error) {
	return muxrpc.NewIOHandler(m).Capture(req)
}

func (m *WorkspaceManager) muxSend(ctx context.Context, req daemon.MuxSendRequest) (daemon.MuxSendResponse, error) {
	return muxrpc.NewIOHandler(m).Send(ctx, req)
}

func (m *WorkspaceManager) muxWait(ctx context.Context, req daemon.MuxWaitRequest) (daemon.MuxWaitResponse, error) {
	return muxrpc.NewIOHandler(m).Wait(ctx, req)
}

func (m *WorkspaceManager) muxExec(ctx context.Context, req daemon.MuxExecRequest) (daemon.MuxExecResponse, error) {
	return muxrpc.NewIOHandler(m).Exec(ctx, req)
}

func (m *WorkspaceManager) muxPrompt(ctx context.Context, req daemon.MuxPromptRequest) (daemon.MuxPromptResponse, error) {
	return muxrpc.NewIOHandler(m).Prompt(ctx, req)
}

func (m *WorkspaceManager) muxScripts(req daemon.MuxScriptsRequest) (daemon.MuxScriptsResponse, error) {
	return muxrpc.NewScriptsHandler(m).Scripts(req)
}

func (m *WorkspaceManager) muxRunScript(ctx context.Context, req daemon.MuxRunScriptRequest) (daemon.MuxRunScriptResponse, error) {
	return muxrpc.NewScriptsHandler(m).RunScript(ctx, req)
}

func (m *WorkspaceManager) DumpLayout(req daemon.MuxTargetRequest) (daemon.MuxLayoutSpec, error) {
	return muxrpc.NewLayoutHandler(m).DumpLayout(req)
}

func (m *WorkspaceManager) ApplyLayout(ctx context.Context, req daemon.MuxApplyLayoutRequest) (daemon.MuxApplyLayoutResponse, error) {
	return muxrpc.NewLayoutHandler(m).ApplyLayout(ctx, req)
}

func (m *WorkspaceManager) muxBatch(ctx context.Context, req daemon.MuxBatchRequest) (daemon.MuxBatchResponse, error) {
	payload, err := muxrpc.MarshalControl(req)
	if err != nil {
		return daemon.MuxBatchResponse{}, err
	}
	raw, err := m.HandleControlRPC(ctx, daemon.ActionMuxBatch, payload)
	if err != nil {
		return daemon.MuxBatchResponse{}, err
	}
	var resp daemon.MuxBatchResponse
	if err := muxrpc.DecodeOptionalJSON(raw, &resp); err != nil {
		return daemon.MuxBatchResponse{}, err
	}
	return resp, nil
}
