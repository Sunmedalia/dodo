package core

import (
	"context"
	"encoding/json"

	"dodo/internal/core/muxrpc"
	"dodo/internal/daemon"
	"dodo/internal/group"
	"dodo/internal/orchestration"
)

type managerRPCAdapter struct {
	m *WorkspaceManager
}

func (a managerRPCAdapter) Split(req daemon.MuxSplitRequest) (daemon.MuxSplitResponse, error) {
	return a.m.muxSplit(req)
}
func (a managerRPCAdapter) Focus(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return a.m.muxFocus(req)
}
func (a managerRPCAdapter) Zoom(req daemon.MuxZoomRequest) (daemon.MuxZoomResponse, error) {
	return a.m.muxZoom(req)
}
func (a managerRPCAdapter) Resize(req daemon.MuxResizeRequest) (daemon.MuxOKResponse, error) {
	return a.m.muxResize(req)
}
func (a managerRPCAdapter) Layout(req daemon.MuxLayoutRequest) (daemon.MuxOKResponse, error) {
	return a.m.muxLayout(req)
}
func (a managerRPCAdapter) BalanceLayout(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return a.m.muxBalanceLayout(req)
}
func (a managerRPCAdapter) KillPane(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return a.m.muxKillPane(req)
}
func (a managerRPCAdapter) Hide(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return a.m.muxHide(req)
}
func (a managerRPCAdapter) Show(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return a.m.muxShow(req)
}
func (a managerRPCAdapter) Toggle(req daemon.MuxToggleRequest) (daemon.MuxOKResponse, error) {
	return a.m.muxToggle(req)
}
func (a managerRPCAdapter) RenamePane(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
	return a.m.muxRenamePane(req)
}
func (a managerRPCAdapter) RespawnPane(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return a.m.muxRespawnPane(req)
}
func (a managerRPCAdapter) SwapPane(req daemon.MuxSwapPaneRequest) (daemon.MuxOKResponse, error) {
	return a.m.muxSwapPane(req)
}
func (a managerRPCAdapter) BreakPane(req daemon.MuxBreakPaneRequest) (daemon.MuxBreakPaneResponse, error) {
	return a.m.muxBreakPane(req)
}
func (a managerRPCAdapter) JoinPane(req daemon.MuxJoinPaneRequest) (daemon.MuxOKResponse, error) {
	return a.m.muxJoinPane(req)
}
func (a managerRPCAdapter) SyncInput(req daemon.MuxSyncInputRequest) (daemon.MuxSyncInputResponse, error) {
	return a.m.muxSyncInput(req)
}
func (a managerRPCAdapter) Popup(req daemon.MuxPopupRequest) (daemon.MuxPopupResponse, error) {
	return a.m.muxPopup(req)
}
func (a managerRPCAdapter) Open(ctx context.Context, req daemon.MuxOpenRequest) (daemon.MuxOpenResponse, error) {
	return a.m.muxOpen(ctx, req)
}
func (a managerRPCAdapter) List(req daemon.MuxListRequest) daemon.MuxListResponse {
	return a.m.muxList(req)
}
func (a managerRPCAdapter) NewWorkspace(ctx context.Context, req daemon.MuxNewWorkspaceRequest) (daemon.MuxNewWorkspaceResponse, error) {
	return a.m.muxNewWorkspace(ctx, req)
}
func (a managerRPCAdapter) KillWorkspace(ctx context.Context, req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return a.m.muxKillWorkspace(ctx, req)
}
func (a managerRPCAdapter) RenameWorkspace(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
	return a.m.muxRenameWorkspace(req)
}
func (a managerRPCAdapter) NewTab(req daemon.MuxNewTabRequest) (daemon.MuxNewTabResponse, error) {
	return a.m.muxNewTab(req)
}
func (a managerRPCAdapter) ListTabs(req daemon.MuxListTabsRequest) (daemon.MuxListTabsResponse, error) {
	return a.m.muxListTabs(req)
}
func (a managerRPCAdapter) SwitchTab(req daemon.MuxSwitchTabRequest) (daemon.MuxOKResponse, error) {
	return a.m.muxSwitchTab(req)
}
func (a managerRPCAdapter) RenameTab(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
	return a.m.muxRenameTab(req)
}
func (a managerRPCAdapter) KillTab(req daemon.MuxKillTabRequest) (daemon.MuxOKResponse, error) {
	return a.m.muxKillTab(req)
}
func (a managerRPCAdapter) Ports(req daemon.MuxPortsRequest) (daemon.MuxPortsResponse, error) {
	return a.m.muxPorts(req)
}
func (a managerRPCAdapter) PS(ctx context.Context, req daemon.MuxPSRequest) (daemon.MuxPSResponse, error) {
	return a.m.muxPS(ctx, req)
}
func (a managerRPCAdapter) Capture(req daemon.MuxCaptureRequest) (daemon.MuxCaptureResponse, error) {
	return a.m.muxCapture(req)
}
func (a managerRPCAdapter) Send(ctx context.Context, req daemon.MuxSendRequest) (daemon.MuxSendResponse, error) {
	return a.m.muxSend(ctx, req)
}
func (a managerRPCAdapter) Wait(ctx context.Context, req daemon.MuxWaitRequest) (daemon.MuxWaitResponse, error) {
	return a.m.muxWait(ctx, req)
}
func (a managerRPCAdapter) Exec(ctx context.Context, req daemon.MuxExecRequest) (daemon.MuxExecResponse, error) {
	return a.m.muxExec(ctx, req)
}
func (a managerRPCAdapter) Prompt(ctx context.Context, req daemon.MuxPromptRequest) (daemon.MuxPromptResponse, error) {
	return a.m.muxPrompt(ctx, req)
}
func (a managerRPCAdapter) Scripts(req daemon.MuxScriptsRequest) (daemon.MuxScriptsResponse, error) {
	return a.m.muxScripts(req)
}
func (a managerRPCAdapter) RunScript(ctx context.Context, req daemon.MuxRunScriptRequest) (daemon.MuxRunScriptResponse, error) {
	return a.m.muxRunScript(ctx, req)
}
func (a managerRPCAdapter) DumpLayout(req daemon.MuxTargetRequest) (daemon.MuxLayoutSpec, error) {
	return a.m.muxDumpLayout(req)
}
func (a managerRPCAdapter) ApplyLayout(ctx context.Context, req daemon.MuxApplyLayoutRequest) (daemon.MuxApplyLayoutResponse, error) {
	return a.m.muxApplyLayout(ctx, req)
}
func (a managerRPCAdapter) SaveSession(req daemon.MuxSessionSnapshotRequest) (daemon.MuxSessionSnapshotResponse, error) {
	return a.m.muxSaveSession(req)
}
func (a managerRPCAdapter) RestoreSession(ctx context.Context, req daemon.MuxSessionSnapshotRequest) (daemon.MuxSessionSnapshotResponse, error) {
	return a.m.muxRestoreSession(ctx, req)
}
func (a managerRPCAdapter) Permissions(req daemon.MuxPermissionsRequest) (daemon.MuxPermissionsResponse, error) {
	return a.m.muxPermissions(req)
}
func (a managerRPCAdapter) Approve(req daemon.MuxApproveRequest) (daemon.MuxApproveResponse, error) {
	return a.m.muxApprove(req)
}
func (a managerRPCAdapter) Agent(ctx context.Context, req daemon.MuxAgentRequest) (daemon.MuxAgentResponse, error) {
	return a.m.muxAgent(ctx, req)
}
func (a managerRPCAdapter) Hook(ctx context.Context, req daemon.MuxHookRequest) (daemon.MuxHookResponse, error) {
	return a.m.muxHook(ctx, req)
}
func (a managerRPCAdapter) Inbox(req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, error) {
	return a.m.muxInbox(req)
}
func (a managerRPCAdapter) Group(ctx context.Context, req group.Request) (group.Response, error) {
	return a.m.muxGroup(ctx, req)
}
func (a managerRPCAdapter) Orchestrate(ctx context.Context, req orchestration.Request) (orchestration.Response, error) {
	return a.m.Orchestrate(ctx, req)
}

func (m *WorkspaceManager) buildRPCRouter() *muxrpc.Router {
	r := muxrpc.NewRouter(muxrpc.RecoverMiddleware())
	ad := managerRPCAdapter{m: m}
	muxrpc.RegisterPaneHandlers(r, ad)
	muxrpc.RegisterWorkspaceHandlers(r, ad)
	muxrpc.RegisterIOHandlers(r, ad)
	muxrpc.RegisterSessionHandlers(r, ad)
	muxrpc.RegisterAgentHandlers(r, ad)
	muxrpc.RegisterInboxHandlers(r, m.Inbox())
	muxrpc.RegisterGroupHandlers(r, m.Groups())
	muxrpc.RegisterOrchestrationHandlers(r, m.Orchestration())
	return r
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
	if err := decodeOptionalJSON(raw, &resp); err != nil {
		return daemon.MuxBatchResponse{}, err
	}
	return resp, nil
}

func (m *WorkspaceManager) ensureRPCRouter() *muxrpc.Router {
	m.rpcRouterOnce.Do(func() {
		m.rpcRouter = m.buildRPCRouter()
	})
	return m.rpcRouter
}

// HandleControlRPC implements daemon.Server.SetControlHandler for all `dodo mux` actions.
func (m *WorkspaceManager) HandleControlRPC(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	return m.ensureRPCRouter().Dispatch(ctx, action, payload)
}

func decodeOptionalJSON(raw json.RawMessage, dst any) error {
	return muxrpc.DecodeOptionalJSON(raw, dst)
}

func invalidControl(msg string) error {
	return muxrpc.InvalidControl(msg)
}

func notFoundControl(msg string) error {
	return &daemon.ControlError{Code: daemon.CodeControlNotFound, Message: msg}
}

func busyControl(msg string) error {
	return &daemon.ControlError{Code: daemon.CodeControlBusy, Message: msg}
}
