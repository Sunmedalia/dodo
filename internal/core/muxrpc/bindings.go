package muxrpc

import (
	"context"
	"encoding/json"
	"errors"

	"dodo/internal/daemon"
	"dodo/internal/group"
	"dodo/internal/orchestration"
)

// PaneControlService handles pane layout, visibility, and lifecycle RPC actions.
type PaneControlService interface {
	Split(req daemon.MuxSplitRequest) (daemon.MuxSplitResponse, error)
	Focus(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error)
	Zoom(req daemon.MuxZoomRequest) (daemon.MuxZoomResponse, error)
	Resize(req daemon.MuxResizeRequest) (daemon.MuxOKResponse, error)
	Layout(req daemon.MuxLayoutRequest) (daemon.MuxOKResponse, error)
	BalanceLayout(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error)
	KillPane(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error)
	Hide(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error)
	Show(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error)
	Toggle(req daemon.MuxToggleRequest) (daemon.MuxOKResponse, error)
	RenamePane(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error)
	RespawnPane(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error)
	SwapPane(req daemon.MuxSwapPaneRequest) (daemon.MuxOKResponse, error)
	BreakPane(req daemon.MuxBreakPaneRequest) (daemon.MuxBreakPaneResponse, error)
	JoinPane(req daemon.MuxJoinPaneRequest) (daemon.MuxOKResponse, error)
	SyncInput(req daemon.MuxSyncInputRequest) (daemon.MuxSyncInputResponse, error)
	Popup(req daemon.MuxPopupRequest) (daemon.MuxPopupResponse, error)
	Open(ctx context.Context, req daemon.MuxOpenRequest) (daemon.MuxOpenResponse, error)
}

// WorkspaceControlService handles workspace/tab inspection and lifecycle RPC actions.
type WorkspaceControlService interface {
	List(req daemon.MuxListRequest) daemon.MuxListResponse
	NewWorkspace(ctx context.Context, req daemon.MuxNewWorkspaceRequest) (daemon.MuxNewWorkspaceResponse, error)
	KillWorkspace(ctx context.Context, req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error)
	RenameWorkspace(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error)
	NewTab(req daemon.MuxNewTabRequest) (daemon.MuxNewTabResponse, error)
	ListTabs(req daemon.MuxListTabsRequest) (daemon.MuxListTabsResponse, error)
	SwitchTab(req daemon.MuxSwitchTabRequest) (daemon.MuxOKResponse, error)
	RenameTab(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error)
	KillTab(req daemon.MuxKillTabRequest) (daemon.MuxOKResponse, error)
	Ports(req daemon.MuxPortsRequest) (daemon.MuxPortsResponse, error)
	PS(ctx context.Context, req daemon.MuxPSRequest) (daemon.MuxPSResponse, error)
}

// IOControlService handles capture, input, exec, prompt, and project script RPC actions.
type IOControlService interface {
	Capture(req daemon.MuxCaptureRequest) (daemon.MuxCaptureResponse, error)
	Send(ctx context.Context, req daemon.MuxSendRequest) (daemon.MuxSendResponse, error)
	Wait(ctx context.Context, req daemon.MuxWaitRequest) (daemon.MuxWaitResponse, error)
	Exec(ctx context.Context, req daemon.MuxExecRequest) (daemon.MuxExecResponse, error)
	Prompt(ctx context.Context, req daemon.MuxPromptRequest) (daemon.MuxPromptResponse, error)
	Scripts(req daemon.MuxScriptsRequest) (daemon.MuxScriptsResponse, error)
	RunScript(ctx context.Context, req daemon.MuxRunScriptRequest) (daemon.MuxRunScriptResponse, error)
}

// LayoutControlService manages live workspace layouts.
type LayoutControlService interface {
	DumpLayout(req daemon.MuxTargetRequest) (daemon.MuxLayoutSpec, error)
	ApplyLayout(ctx context.Context, req daemon.MuxApplyLayoutRequest) (daemon.MuxApplyLayoutResponse, error)
}

// SessionControlService manages persisted workbench snapshots.
type SessionControlService interface {
	SaveSession(req daemon.MuxSessionSnapshotRequest) (daemon.MuxSessionSnapshotResponse, error)
	RestoreSession(ctx context.Context, req daemon.MuxSessionSnapshotRequest) (daemon.MuxSessionSnapshotResponse, error)
	RestoreReport() (daemon.MuxRestoreStatusResponse, error)
	RetryRestore(ctx context.Context) (daemon.MuxRestoreStatusResponse, error)
	DisposeSession(req daemon.MuxSessionDisposeRequest) (daemon.MuxSessionDisposeResponse, error)
}

// AgentControlService handles agent permissions, snapshots, actions, and external hooks.
type AgentControlService interface {
	Permissions(req daemon.MuxPermissionsRequest) (daemon.MuxPermissionsResponse, error)
	Approve(req daemon.MuxApproveRequest) (daemon.MuxApproveResponse, error)
	Agent(ctx context.Context, req daemon.MuxAgentRequest) (daemon.MuxAgentResponse, error)
	AgentSnapshot(req daemon.MuxAgentSnapshotRequest) (daemon.MuxAgentSnapshotResponse, error)
	Hook(ctx context.Context, req daemon.MuxHookRequest) (daemon.MuxHookResponse, error)
}

// ReviewControlService handles structured workspace diff review inspection and decisions.
type ReviewControlService interface {
	ReviewList(req daemon.MuxReviewListRequest) (daemon.MuxReviewListResponse, error)
	ReviewDecide(req daemon.MuxReviewDecideRequest) (daemon.MuxReviewDecideResponse, error)
	ReviewContext(req daemon.MuxReviewContextRequest) (daemon.MuxReviewContextResponse, error)
}

// InboxControlService handles shared inbox RPC actions.
type InboxControlService interface {
	Inbox(req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, error)
}

// GroupControlService handles multi-agent group RPC actions.
type GroupControlService interface {
	Group(ctx context.Context, req group.Request) (group.Response, error)
}

// OrchestrationControlService handles orchestration workflow RPC actions.
type OrchestrationControlService interface {
	Orchestrate(ctx context.Context, req orchestration.Request) (orchestration.Response, error)
}

// DiagnosticsControlService handles redacted local diagnostics RPC actions.
type DiagnosticsControlService interface {
	Diagnostics(ctx context.Context, req daemon.MuxDiagnosticsRequest) (daemon.MuxDiagnosticsResponse, error)
}

// RegisterPaneHandlers registers pane control actions on r.
func RegisterPaneHandlers(r *Router, svc PaneControlService) {
	HandleTyped(r, daemon.ActionMuxSplit, func(_ context.Context, req daemon.MuxSplitRequest) (daemon.MuxSplitResponse, error) {
		return svc.Split(req)
	})
	HandleTyped(r, daemon.ActionMuxFocus, func(_ context.Context, req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
		return svc.Focus(req)
	})
	HandleTyped(r, daemon.ActionMuxZoom, func(_ context.Context, req daemon.MuxZoomRequest) (daemon.MuxZoomResponse, error) {
		return svc.Zoom(req)
	})
	HandleTyped(r, daemon.ActionMuxResize, func(_ context.Context, req daemon.MuxResizeRequest) (daemon.MuxOKResponse, error) {
		return svc.Resize(req)
	})
	HandleTyped(r, daemon.ActionMuxLayout, func(_ context.Context, req daemon.MuxLayoutRequest) (daemon.MuxOKResponse, error) {
		return svc.Layout(req)
	})
	HandleTyped(r, daemon.ActionMuxBalanceLayout, func(_ context.Context, req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
		return svc.BalanceLayout(req)
	})
	HandleTyped(r, daemon.ActionMuxKillPane, func(_ context.Context, req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
		return svc.KillPane(req)
	})
	HandleTyped(r, daemon.ActionMuxHide, func(_ context.Context, req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
		return svc.Hide(req)
	})
	HandleTyped(r, daemon.ActionMuxShow, func(_ context.Context, req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
		return svc.Show(req)
	})
	HandleTyped(r, daemon.ActionMuxToggle, func(_ context.Context, req daemon.MuxToggleRequest) (daemon.MuxOKResponse, error) {
		return svc.Toggle(req)
	})
	HandleTyped(r, daemon.ActionMuxRenamePane, func(_ context.Context, req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
		return svc.RenamePane(req)
	})
	HandleTyped(r, daemon.ActionMuxRespawnPane, func(_ context.Context, req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
		return svc.RespawnPane(req)
	})
	HandleTyped(r, daemon.ActionMuxSwapPane, func(_ context.Context, req daemon.MuxSwapPaneRequest) (daemon.MuxOKResponse, error) {
		return svc.SwapPane(req)
	})
	HandleTyped(r, daemon.ActionMuxBreakPane, func(_ context.Context, req daemon.MuxBreakPaneRequest) (daemon.MuxBreakPaneResponse, error) {
		return svc.BreakPane(req)
	})
	HandleTyped(r, daemon.ActionMuxJoinPane, func(_ context.Context, req daemon.MuxJoinPaneRequest) (daemon.MuxOKResponse, error) {
		return svc.JoinPane(req)
	})
	HandleTyped(r, daemon.ActionMuxSyncInput, func(_ context.Context, req daemon.MuxSyncInputRequest) (daemon.MuxSyncInputResponse, error) {
		return svc.SyncInput(req)
	})
	HandleTyped(r, daemon.ActionMuxPopup, func(_ context.Context, req daemon.MuxPopupRequest) (daemon.MuxPopupResponse, error) {
		return svc.Popup(req)
	})
	HandleTyped(r, daemon.ActionMuxOpen, svc.Open)
}

// RegisterWorkspaceHandlers registers workspace and tab actions on r.
func RegisterWorkspaceHandlers(r *Router, svc WorkspaceControlService) {
	// Older clients can send incompatible filter types. Keep the fields
	// that decoded successfully, as the original mux.list handler did.
	r.Handle(daemon.ActionMuxList, func(_ context.Context, payload json.RawMessage) (json.RawMessage, error) {
		var req daemon.MuxListRequest
		_ = DecodeOptionalJSON(payload, &req)
		return MarshalControl(svc.List(req))
	})
	HandleTyped(r, daemon.ActionMuxNewWorkspace, svc.NewWorkspace)
	HandleTyped(r, daemon.ActionMuxKillWorkspace, svc.KillWorkspace)
	HandleTyped(r, daemon.ActionMuxRenameWorkspace, func(_ context.Context, req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
		return svc.RenameWorkspace(req)
	})
	HandleTyped(r, daemon.ActionMuxNewTab, func(_ context.Context, req daemon.MuxNewTabRequest) (daemon.MuxNewTabResponse, error) {
		return svc.NewTab(req)
	})
	HandleTyped(r, daemon.ActionMuxListTabs, func(_ context.Context, req daemon.MuxListTabsRequest) (daemon.MuxListTabsResponse, error) {
		return svc.ListTabs(req)
	})
	HandleTyped(r, daemon.ActionMuxSwitchTab, func(_ context.Context, req daemon.MuxSwitchTabRequest) (daemon.MuxOKResponse, error) {
		return svc.SwitchTab(req)
	})
	HandleTyped(r, daemon.ActionMuxRenameTab, func(_ context.Context, req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
		return svc.RenameTab(req)
	})
	HandleTyped(r, daemon.ActionMuxKillTab, func(_ context.Context, req daemon.MuxKillTabRequest) (daemon.MuxOKResponse, error) {
		return svc.KillTab(req)
	})
	HandleTyped(r, daemon.ActionMuxPorts, func(_ context.Context, req daemon.MuxPortsRequest) (daemon.MuxPortsResponse, error) {
		return svc.Ports(req)
	})
	HandleTyped(r, daemon.ActionMuxPS, svc.PS)
}

// RegisterIOHandlers registers screen capture, send, wait, exec, prompt, and scripts actions on r.
func RegisterIOHandlers(r *Router, svc IOControlService) {
	HandleTyped(r, daemon.ActionMuxCapture, func(_ context.Context, req daemon.MuxCaptureRequest) (daemon.MuxCaptureResponse, error) {
		return svc.Capture(req)
	})
	HandleTyped(r, daemon.ActionMuxSend, svc.Send)
	HandleTyped(r, daemon.ActionMuxWait, svc.Wait)
	HandleTyped(r, daemon.ActionMuxExec, svc.Exec)
	HandleTyped(r, daemon.ActionMuxPrompt, svc.Prompt)
	HandleTyped(r, daemon.ActionMuxScripts, func(_ context.Context, req daemon.MuxScriptsRequest) (daemon.MuxScriptsResponse, error) {
		return svc.Scripts(req)
	})
	HandleTyped(r, daemon.ActionMuxRunScript, svc.RunScript)
}

// RegisterLayoutHandlers registers live layout operations on r.
func RegisterLayoutHandlers(r *Router, svc LayoutControlService) {
	HandleTyped(r, daemon.ActionMuxDumpLayout, func(_ context.Context, req daemon.MuxTargetRequest) (daemon.MuxLayoutSpec, error) {
		return svc.DumpLayout(req)
	})
	HandleTyped(r, daemon.ActionMuxApplyLayout, svc.ApplyLayout)
}

// RegisterSessionHandlers registers session snapshot actions on r.
func RegisterSessionHandlers(r *Router, svc SessionControlService) {
	HandleTyped(r, daemon.ActionMuxSaveSession, func(_ context.Context, req daemon.MuxSessionSnapshotRequest) (daemon.MuxSessionSnapshotResponse, error) {
		return svc.SaveSession(req)
	})
	HandleTyped(r, daemon.ActionMuxRestoreSession, svc.RestoreSession)
	HandleTyped(r, daemon.ActionMuxRestoreReport, func(_ context.Context, _ struct{}) (daemon.MuxRestoreStatusResponse, error) {
		return svc.RestoreReport()
	})
	HandleTyped(r, daemon.ActionMuxRetryRestore, func(ctx context.Context, _ struct{}) (daemon.MuxRestoreStatusResponse, error) {
		return svc.RetryRestore(ctx)
	})
	HandleTyped(r, daemon.ActionMuxSessionDispose, func(_ context.Context, req daemon.MuxSessionDisposeRequest) (daemon.MuxSessionDisposeResponse, error) {
		return svc.DisposeSession(req)
	})
}

// RegisterAgentHandlers registers agent control and hook actions on r.
func RegisterAgentHandlers(r *Router, svc AgentControlService) {
	HandleTyped(r, daemon.ActionMuxPermissions, func(_ context.Context, req daemon.MuxPermissionsRequest) (daemon.MuxPermissionsResponse, error) {
		return svc.Permissions(req)
	})
	HandleTyped(r, daemon.ActionMuxApprove, func(_ context.Context, req daemon.MuxApproveRequest) (daemon.MuxApproveResponse, error) {
		return svc.Approve(req)
	})
	HandleTyped(r, daemon.ActionMuxAgent, svc.Agent)
	HandleTyped(r, daemon.ActionMuxAgentSnapshot, func(_ context.Context, req daemon.MuxAgentSnapshotRequest) (daemon.MuxAgentSnapshotResponse, error) {
		return svc.AgentSnapshot(req)
	})
	HandleTyped(r, daemon.ActionMuxHook, svc.Hook)
}

// RegisterReviewHandlers registers structured file review RPC actions on r.
func RegisterReviewHandlers(r *Router, svc ReviewControlService) {
	HandleTyped(r, daemon.ActionMuxReviewList, func(_ context.Context, req daemon.MuxReviewListRequest) (daemon.MuxReviewListResponse, error) {
		return svc.ReviewList(req)
	})
	HandleTyped(r, daemon.ActionMuxReviewDecide, func(_ context.Context, req daemon.MuxReviewDecideRequest) (daemon.MuxReviewDecideResponse, error) {
		return svc.ReviewDecide(req)
	})
	HandleTyped(r, daemon.ActionMuxReviewContext, func(_ context.Context, req daemon.MuxReviewContextRequest) (daemon.MuxReviewContextResponse, error) {
		return svc.ReviewContext(req)
	})
}

// RegisterInboxHandlers registers shared inbox actions on r.
func RegisterInboxHandlers(r *Router, svc InboxControlService) {
	HandleTyped(r, daemon.ActionMuxInbox, func(_ context.Context, req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, error) {
		return svc.Inbox(req)
	})
}

// RegisterGroupHandlers registers multi-agent group actions on r.
func RegisterGroupHandlers(r *Router, svc GroupControlService) {
	HandleTyped(r, daemon.ActionMuxGroup, svc.Group)
}

// RegisterOrchestrationHandlers registers workflow orchestration actions on r.
func RegisterOrchestrationHandlers(r *Router, svc OrchestrationControlService) {
	// Unlike optional mux payloads, orchestration requires a JSON value.
	r.Handle(orchestration.Action, func(ctx context.Context, payload json.RawMessage) (json.RawMessage, error) {
		var req orchestration.Request
		if err := json.Unmarshal(payload, &req); err != nil {
			return nil, InvalidControl(err.Error())
		}
		res, err := svc.Orchestrate(ctx, req)
		if err != nil {
			var ce *daemon.ControlError
			if !errors.As(err, &ce) || ce == nil {
				code := daemon.CodeControlInvalid
				if errors.Is(err, context.DeadlineExceeded) {
					code = daemon.CodeControlTimeout
				} else if errors.Is(err, context.Canceled) {
					code = daemon.CodeControlCancelled
				}
				ce = &daemon.ControlError{Code: code, Message: err.Error()}
			}
			if ce.Payload == nil && (res.Verification != nil || res.RunID != "" || res.Output != "" || res.TreeHash != "") {
				if raw, mErr := json.Marshal(res); mErr == nil {
					ce.Payload = raw
				}
			}
			return nil, ce
		}
		return MarshalControl(res)
	})
}

// RegisterDiagnosticsHandlers registers local redacted diagnostics queries on r.
func RegisterDiagnosticsHandlers(r *Router, svc DiagnosticsControlService) {
	HandleTyped(r, daemon.ActionMuxDiagnostics, svc.Diagnostics)
}
