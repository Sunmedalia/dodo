package client_test

import (
	"context"
	"encoding/json"
	"errors"
	"reflect"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/client"
	"dodo/internal/daemon"
)

type recordedCall struct {
	action string
	reqRaw json.RawMessage
}

type fakeControlTransport struct {
	calls   []recordedCall
	handler func(ctx context.Context, action string, reqRaw json.RawMessage) (any, error)
}

func (f *fakeControlTransport) control(ctx context.Context, _ string, action string, req, resp any) error {
	var reqRaw json.RawMessage
	if req != nil {
		b, err := json.Marshal(req)
		if err != nil {
			return err
		}
		reqRaw = b
	}
	f.calls = append(f.calls, recordedCall{action: action, reqRaw: reqRaw})
	out, err := f.handler(ctx, action, reqRaw)
	if err != nil {
		return err
	}
	if resp != nil && out != nil {
		b, err := json.Marshal(out)
		if err != nil {
			return err
		}
		return json.Unmarshal(b, resp)
	}
	return nil
}

func (f *fakeControlTransport) lastCall(t *testing.T) recordedCall {
	t.Helper()
	if len(f.calls) == 0 {
		t.Fatal("expected at least one recorded RPC call")
	}
	return f.calls[len(f.calls)-1]
}

func decodeJSONMap(t *testing.T, raw json.RawMessage) map[string]any {
	t.Helper()
	var m map[string]any
	if err := json.Unmarshal(raw, &m); err != nil {
		t.Fatalf("unmarshal req JSON %q: %v", string(raw), err)
	}
	return m
}

func TestRPCClientWorkbenchCompleteness(t *testing.T) {
	t.Parallel()
	wb := client.NewRPCClient("inmem", client.Options{})
	if !wb.Complete() {
		t.Fatalf("NewRPCClient must populate all 17 ports, missing: %v", wb.MissingPorts())
	}
}

func TestRPCClientErrorCodeMappingMatrix(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	cases := []struct {
		name     string
		wireErr  error
		wantCode appport.ErrorCode
	}{
		{"not_found", &daemon.ControlError{Code: daemon.CodeControlNotFound, Message: "missing pane"}, appport.CodeNotFound},
		{"invalid", &daemon.ControlError{Code: daemon.CodeControlInvalid, Message: "bad target"}, appport.CodeInvalidArgument},
		{"busy", &daemon.ControlError{Code: daemon.CodeControlBusy, Message: "agent busy"}, appport.CodeBusy},
		{"busy_stale_msg", &daemon.ControlError{Code: daemon.CodeControlBusy, Message: "permission is stale"}, appport.CodeStalePrecondition},
		{"stale", &daemon.ControlError{Code: daemon.CodeControlStale, Message: "revision mismatch"}, appport.CodeStalePrecondition},
		{"timeout", &daemon.ControlError{Code: daemon.CodeControlTimeout, Message: "deadline"}, appport.CodeTimeout},
		{"unavailable", &daemon.ControlError{Code: daemon.CodeControlUnavailable, Message: "service offline"}, appport.CodeUnavailable},
		{"internal", &daemon.ControlError{Code: daemon.CodeControlInternal, Message: "panic recovered"}, appport.CodeInternal},
		{"cancelled", &daemon.ControlError{Code: daemon.CodeControlCancelled, Message: "aborted"}, appport.CodeCancelled},
		{"unsupported", &daemon.ControlError{Code: daemon.CodeControlUnsupported, Message: "not supported"}, appport.CodeUnsupported},
		{"conflict", &daemon.ControlError{Code: daemon.CodeControlConflict, Message: "duplicate"}, appport.CodeConflict},
		{"already_resolved", &daemon.ControlError{Code: daemon.CodeControlAlreadyResolved, Message: "resolved"}, appport.CodeAlreadyResolved},
		{"unauthorized", &daemon.ControlError{Code: daemon.CodeControlUnauthorized, Message: "denied"}, appport.CodeUnauthorized},
		{"ctx_deadline", context.DeadlineExceeded, appport.CodeTimeout},
		{"ctx_canceled", context.Canceled, appport.CodeCancelled},
		{"transport_unclassified", errors.New("connection reset by peer"), appport.CodeUnavailable},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			wb := client.NewRPCClient("inmem", client.Options{
				Control: func(context.Context, string, string, any, any) error {
					return tc.wireErr
				},
			})
			_, err := wb.Queries.ListWorkspaces(ctx)
			if !appport.IsCode(err, tc.wantCode) {
				t.Fatalf("ListWorkspaces(%v): got code=%q err=%v, want %q", tc.wireErr, appport.CodeOf(err), err, tc.wantCode)
			}
		})
	}

	// Pre-canceled context short-circuits before hitting transport.
	called := false
	wb := client.NewRPCClient("inmem", client.Options{
		Control: func(context.Context, string, string, any, any) error {
			called = true
			return nil
		},
	})
	canceledCtx, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := wb.Queries.ListWorkspaces(canceledCtx); !appport.IsCode(err, appport.CodeCancelled) {
		t.Fatalf("pre-canceled ctx: got %v (%q), want CodeCancelled", err, appport.CodeOf(err))
	}
	if called {
		t.Fatal("Control transport must not be called when ctx is already canceled")
	}
}

func TestRPCClientQueriesLayoutAndTerminalWireFidelity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	ft := &fakeControlTransport{
		handler: func(_ context.Context, action string, reqRaw json.RawMessage) (any, error) {
			switch action {
			case daemon.ActionMuxList:
				return daemon.MuxListResponse{
					DaemonID:           "dmn-1",
					ActiveWSID:         2,
					EventSeq:           10,
					StructuralRevision: 42,
					Workspaces: []daemon.MuxWorkspaceInfo{{
						ID: 2, Ref: "w2", UID: "ws_2", Title: "feat", WorkRoot: "/repo/wt", Branch: "feat", Worktree: true,
						Active: true, ActiveTabID: 3, ActivePaneID: 7, ZoomedPaneID: 7, SetupState: "ok", PendingReviews: 2,
						Tabs: []daemon.MuxTabInfo{{
							ID: 3, WorkspaceID: 2, Index: 1, Ref: "w2:t1", UID: "tb_3", Title: "dev", Active: true,
							ActivePaneID: 7, ZoomedPaneID: 7, PaneCount: 2, HiddenCount: 1,
							Layout: &daemon.MuxLayoutNodeSpec{
								Axis: "horizontal", Ratio: 0.6,
								Left:  &daemon.MuxLayoutNodeSpec{PaneID: 6, UID: "pn_6"},
								Right: &daemon.MuxLayoutNodeSpec{PaneID: 7, UID: "pn_7"},
							},
						}},
						Panes: []daemon.MuxPaneInfo{{
							PaneID: 7, Ref: "w2:t1:p7", UID: "pn_7", Kind: "agent", Title: "dodo",
							Focused: true, ExternalAgent: "codex", ExternalAgentState: "idle", Blocked: true, BlockSummary: "perm",
						}},
					}},
				}, nil
			case daemon.ActionMuxNewWorkspace:
				return daemon.MuxNewWorkspaceResponse{
					Workspace: daemon.MuxWorkspaceInfo{
						ID: 3, Ref: "w3", Title: "docs", WorkRoot: "/repo", ActivePaneID: 9,
						Panes: []daemon.MuxPaneInfo{{PaneID: 9, UID: "pn_9"}},
					},
				}, nil
			case daemon.ActionMuxNewTab:
				return daemon.MuxNewTabResponse{
					Tab:  daemon.MuxTabInfo{ID: 4, WorkspaceID: 2, Index: 2, Title: "tests"},
					Pane: daemon.MuxPaneInfo{WorkspaceID: 2, PaneID: 11, Ref: "w2:t2:p11", UID: "pn_11", Kind: "terminal", Title: "tests"},
				}, nil
			case daemon.ActionMuxSwitchTab, daemon.ActionMuxKillTab, daemon.ActionMuxRenameTab:
				return daemon.MuxOKResponse{OK: true, WorkspaceRef: "w2", TabRef: "w2:t2", PaneRef: "w2:t2:p11", PaneUID: "pn_11", WorkspaceID: 2, TabID: 4, PaneID: 11}, nil
			case daemon.ActionMuxSplit:
				return daemon.MuxSplitResponse{
					Pane: daemon.MuxPaneInfo{WorkspaceID: 2, PaneID: 12, Ref: "w2:t2:p12", UID: "pn_12", Kind: "terminal", Title: "split"},
				}, nil
			case daemon.ActionMuxZoom:
				return daemon.MuxZoomResponse{WorkspaceID: 2, PaneID: 12, Zoomed: true, ZoomedPaneID: 12}, nil
			case daemon.ActionMuxCapture:
				return daemon.MuxCaptureResponse{
					WorkspaceID: 2, PaneID: 12, PaneUID: "pn_12", Width: 100, Height: 30,
					Cursor:    &daemon.MuxCursorInfo{X: 4, Y: 2, Visible: true},
					AltScreen: true, Exited: false, FeedSeq: 77, Foreground: "zsh",
					Text: "\x1b[32mok\x1b[0m", Lines: []string{"\x1b[32mok\x1b[0m"},
				}, nil
			case daemon.ActionMuxFocus, daemon.ActionMuxKillWorkspace, daemon.ActionMuxRenameWorkspace,
				daemon.ActionMuxKillPane, daemon.ActionMuxResize, daemon.ActionMuxSwapPane,
				daemon.ActionMuxLayout, daemon.ActionMuxBalanceLayout, daemon.ActionMuxHide,
				daemon.ActionMuxShow, daemon.ActionMuxRenamePane, daemon.ActionMuxRespawnPane, daemon.ActionMuxSend:
				return daemon.MuxOKResponse{OK: true}, nil
			default:
				return nil, &daemon.ControlError{Code: daemon.CodeControlUnsupported, Message: "unexpected action " + action}
			}
		},
	}

	wb := client.NewRPCClient("inmem", client.Options{ClientID: "wire-test", Control: ft.control})

	// Queries
	snap, err := wb.Queries.ListWorkspaces(ctx)
	if err != nil {
		t.Fatalf("ListWorkspaces: %v", err)
	}
	if ft.lastCall(t).action != daemon.ActionMuxList || snap.Version != 42 || snap.ActivePaneUID != "pn_7" ||
		len(snap.Workspaces) != 1 || snap.Workspaces[0].Root != "/repo/wt" || !snap.Workspaces[0].IsWorktree ||
		snap.Workspaces[0].ActivePaneUID != "pn_7" || len(snap.Panes) != 1 || snap.Panes[0].WorkspaceID != 2 ||
		snap.Panes[0].WorkspaceTitle != "feat" || snap.Panes[0].ExternalState != "idle" ||
		snap.Workspaces[0].Tabs[0].Layout == nil || snap.Workspaces[0].Tabs[0].Layout.Right.PaneUID != "pn_7" {
		t.Fatalf("ListWorkspaces mismatch: %+v", snap)
	}

	// Workspace commands
	ws, err := wb.Layout.NewWorkspace(ctx, "docs")
	if err != nil || ws.ID != 3 || ws.ActivePaneUID != "pn_9" || ft.lastCall(t).action != daemon.ActionMuxNewWorkspace {
		t.Fatalf("NewWorkspace: ws=%+v err=%v", ws, err)
	}
	if err := wb.Layout.SwitchWorkspace(ctx, "w3"); err != nil || ft.lastCall(t).action != daemon.ActionMuxFocus {
		t.Fatalf("SwitchWorkspace: %v", err)
	}
	if err := wb.Layout.KillWorkspace(ctx, "w3", true); err != nil || ft.lastCall(t).action != daemon.ActionMuxKillWorkspace {
		t.Fatalf("KillWorkspace: %v", err)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["target"] != "w3" || m["removeWorktree"] != true {
		t.Fatalf("KillWorkspace req payload: %v", m)
	}
	if err := wb.Layout.RenameWorkspace(ctx, "w2", "renamed"); err != nil || ft.lastCall(t).action != daemon.ActionMuxRenameWorkspace {
		t.Fatalf("RenameWorkspace: %v", err)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["workspace"] != "w2" || m["title"] != "renamed" {
		t.Fatalf("RenameWorkspace req payload: %v", m)
	}

	// Tab commands
	focus := true
	tabRes, err := wb.Layout.NewTab(ctx, appport.NewTabRequest{Workspace: "w2", Kind: "terminal", Title: "tests", Agent: "dodo", Focus: &focus})
	if err != nil || tabRes.Tab.ID != 4 || tabRes.Pane.PaneID != 11 || ft.lastCall(t).action != daemon.ActionMuxNewTab {
		t.Fatalf("NewTab: %+v err=%v", tabRes, err)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["workspace"] != "w2" || m["focus"] != true {
		t.Fatalf("NewTab req payload: %v", m)
	}
	if res, err := wb.Layout.SwitchTab(ctx, "w2", "t2"); err != nil || !res.OK || res.TabID != 4 || ft.lastCall(t).action != daemon.ActionMuxSwitchTab {
		t.Fatalf("SwitchTab: %+v err=%v", res, err)
	}
	if res, err := wb.Layout.CloseTab(ctx, "w2", "t2", true); err != nil || !res.OK || ft.lastCall(t).action != daemon.ActionMuxKillTab {
		t.Fatalf("CloseTab: %+v err=%v", res, err)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["force"] != true {
		t.Fatalf("CloseTab req payload: %v", m)
	}
	if res, err := wb.Layout.RenameTab(ctx, "w2", "t2", "newtitle"); err != nil || !res.OK || ft.lastCall(t).action != daemon.ActionMuxRenameTab {
		t.Fatalf("RenameTab: %+v err=%v", res, err)
	}

	// Pane layout commands
	pane, err := wb.Layout.SplitPane(ctx, appport.SplitRequest{Target: "w2:t2:p11", Direction: "down", Kind: "terminal", Ratio: 0.4, Before: true, Focus: &focus})
	if err != nil || pane.PaneID != 12 || ft.lastCall(t).action != daemon.ActionMuxSplit {
		t.Fatalf("SplitPane: %+v err=%v", pane, err)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["axis"] != "vertical" || m["before"] != true {
		t.Fatalf("SplitPane(down) req payload: %v", m)
	}
	if _, err := wb.Layout.SplitPane(ctx, appport.SplitRequest{Target: "w2:t2:p11", Direction: "right"}); err != nil {
		t.Fatalf("SplitPane(right): %v", err)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["axis"] != "horizontal" {
		t.Fatalf("SplitPane(right) req payload: %v", m)
	}
	if err := wb.Layout.FocusPane(ctx, "pn_12"); err != nil || ft.lastCall(t).action != daemon.ActionMuxFocus {
		t.Fatalf("FocusPane: %v", err)
	}
	if err := wb.Layout.ClosePane(ctx, "pn_12"); err != nil || ft.lastCall(t).action != daemon.ActionMuxKillPane {
		t.Fatalf("ClosePane: %v", err)
	}
	if err := wb.Layout.ResizePane(ctx, appport.ResizePaneRequest{Target: "pn_12", Direction: "left", Step: 0.05}); err != nil || ft.lastCall(t).action != daemon.ActionMuxResize {
		t.Fatalf("ResizePane: %v", err)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["dir"] != "left" {
		t.Fatalf("ResizePane req payload: %v", m)
	}
	if z, err := wb.Layout.ZoomPane(ctx, "pn_12", "toggle"); err != nil || !z.Zoomed || z.ZoomedPaneID != 12 || ft.lastCall(t).action != daemon.ActionMuxZoom {
		t.Fatalf("ZoomPane: %+v err=%v", z, err)
	}
	if err := wb.Layout.SwapPane(ctx, "pn_11", "pn_12"); err != nil || ft.lastCall(t).action != daemon.ActionMuxSwapPane {
		t.Fatalf("SwapPane: %v", err)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["source"] != "pn_11" || m["target"] != "pn_12" {
		t.Fatalf("SwapPane req payload: %v", m)
	}
	if err := wb.Layout.ApplyLayoutPreset(ctx, "w2", "t2", "grid"); err != nil || ft.lastCall(t).action != daemon.ActionMuxLayout {
		t.Fatalf("ApplyLayoutPreset: %v", err)
	}
	if err := wb.Layout.BalanceLayout(ctx, "w2:t2"); err != nil || ft.lastCall(t).action != daemon.ActionMuxBalanceLayout {
		t.Fatalf("BalanceLayout: %v", err)
	}
	if err := wb.Layout.HidePane(ctx, "pn_12"); err != nil || ft.lastCall(t).action != daemon.ActionMuxHide {
		t.Fatalf("HidePane: %v", err)
	}
	if err := wb.Layout.ShowPane(ctx, "pn_12"); err != nil || ft.lastCall(t).action != daemon.ActionMuxShow {
		t.Fatalf("ShowPane: %v", err)
	}
	if err := wb.Layout.RenamePane(ctx, "pn_12", "shell"); err != nil || ft.lastCall(t).action != daemon.ActionMuxRenamePane {
		t.Fatalf("RenamePane: %v", err)
	}
	if err := wb.Layout.RespawnPane(ctx, "pn_12"); err != nil || ft.lastCall(t).action != daemon.ActionMuxRespawnPane {
		t.Fatalf("RespawnPane: %v", err)
	}

	// Terminal capture / input / keys / resize
	capPlain, err := wb.Terminal.CapturePane(ctx, "pn_12", 50)
	if err != nil || capPlain.ANSI || capPlain.CursorX != 4 || capPlain.CursorY != 2 || !capPlain.CursorVisible || ft.lastCall(t).action != daemon.ActionMuxCapture {
		t.Fatalf("CapturePane: %+v err=%v", capPlain, err)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["lastLines"] != float64(50) || m["ansi"] != nil {
		t.Fatalf("CapturePane req payload: %v", m)
	}
	capANSI, err := wb.Terminal.CapturePaneANSI(ctx, "pn_12", 80)
	if err != nil || !capANSI.ANSI || capANSI.FeedSeq != 77 {
		t.Fatalf("CapturePaneANSI: %+v err=%v", capANSI, err)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["ansi"] != true || m["lastLines"] != float64(80) {
		t.Fatalf("CapturePaneANSI req payload: %v", m)
	}
	if err := wb.Terminal.SendTerminalInput(ctx, "pn_12", "echo hi", true); err != nil || ft.lastCall(t).action != daemon.ActionMuxSend {
		t.Fatalf("SendTerminalInput: %v", err)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["literal"] != true || m["enter"] != true {
		t.Fatalf("SendTerminalInput req payload: %v", m)
	}
	if err := wb.Terminal.SendTerminalKeys(ctx, appport.TerminalSendRequest{Target: "pn_12", Args: []string{"C-c"}, Paste: true}); err != nil {
		t.Fatalf("SendTerminalKeys: %v", err)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["paste"] != true {
		t.Fatalf("SendTerminalKeys req payload: %v", m)
	}
	if err := wb.Terminal.ResizeTerminal(ctx, "pn_12", 120, 40); err != nil || ft.lastCall(t).action != daemon.ActionMuxResize {
		t.Fatalf("ResizeTerminal: %v", err)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["cols"] != float64(120) || m["rows"] != float64(40) {
		t.Fatalf("ResizeTerminal req payload: %v", m)
	}
}

func TestRPCClientAgentApprovalsReviewTasksAndSystemWireFidelity(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	ts := time.Date(2026, 12, 25, 12, 0, 0, 0, time.UTC)

	promptMode := "ok"
	approveAlready := false
	reviewStaleErr := false
	reviewPageCalls := 0
	orchFailPayload := false

	ft := &fakeControlTransport{
		handler: func(_ context.Context, action string, reqRaw json.RawMessage) (any, error) {
			switch action {
			case daemon.ActionMuxAgentSnapshot:
				return daemon.MuxAgentSnapshotResponse{
					DaemonID: "dmn-1", WorkspaceID: 1, PaneID: 2, PaneUID: "pn_2",
					SessionID: "sess_1", Model: "gpt-5", Revision: 7,
					Items: []daemon.MuxTranscriptItem{{ID: "i1", Kind: "assistant", Text: "hello", CreatedAt: ts}},
					Permissions: []daemon.MuxPermissionInfo{{
						ID: "perm_1", WorkspaceID: 1, PaneID: 2, Title: "Run tests", Options: nil,
					}},
				}, nil
			case daemon.ActionMuxPrompt:
				switch promptMode {
				case "timeout":
					return daemon.MuxPromptResponse{OK: false, State: "timeout"}, nil
				case "busy":
					return daemon.MuxPromptResponse{OK: false, State: "blocked", ErrorMessage: "awaiting permission"}, nil
				default:
					return daemon.MuxPromptResponse{OK: true, State: "completed"}, nil
				}
			case daemon.ActionMuxAgent:
				m := decodeJSONMap(t, reqRaw)
				op, _ := m["op"].(string)
				switch op {
				case "list_rewinds":
					return daemon.MuxAgentResponse{
						OK: true, Op: op,
						RewindPoints: []daemon.MuxAgentRewindPoint{{ID: "rp1", CheckpointID: "cp1", Prompt: "fix", FilesCount: 1, Files: []string{"a.go"}}},
					}, nil
				case "list_sessions":
					return daemon.MuxAgentResponse{
						OK: true, Op: op,
						Sessions: []daemon.MuxAgentSessionSummary{{ID: "s1", Title: "Session 1", Model: "gpt-5", MessageCount: 4}},
					}, nil
				case "capabilities":
					return daemon.MuxAgentResponse{
						OK: true, Op: op,
						Capabilities: &daemon.MuxAgentCapabilities{Name: "dodo", Kind: "native", SupportsResume: true, SupportsRewind: true},
					}, nil
				default:
					return daemon.MuxAgentResponse{OK: true, WorkspaceID: 1, PaneID: 2, Op: op, Mode: "plan", Model: "gpt-5", AgentID: "dodo", Message: "ok-" + op}, nil
				}
			case daemon.ActionMuxPermissions:
				return daemon.MuxPermissionsResponse{
					Permissions: []daemon.MuxPermissionInfo{{ID: "perm_1", WorkspaceID: 1, PaneID: 2, Title: "Confirm"}},
				}, nil
			case daemon.ActionMuxApprove:
				if approveAlready {
					return daemon.MuxApproveResponse{OK: false, PermissionID: "perm_1", AlreadyResolved: true, ResolvedBy: "cli"}, nil
				}
				return daemon.MuxApproveResponse{OK: true, WorkspaceID: 1, PaneID: 2, PermissionID: "perm_1", Decision: "allow_once", ResolvedBy: "wire-client"}, nil
			case daemon.ActionMuxReviewList:
				reviewPageCalls++
				var req daemon.MuxReviewListRequest
				_ = json.Unmarshal(reqRaw, &req)
				if req.FileOffset == 0 {
					return daemon.MuxReviewListResponse{
						WorkspaceID: 1, StateGen: 9, NextFile: 1,
						Files: []daemon.MuxReviewFile{{Path: "/repo/a.go", RelPath: "a.go", Status: "pending", Revision: 2, Hunks: nil}},
					}, nil
				}
				return daemon.MuxReviewListResponse{
					WorkspaceID: 1, StateGen: 9,
					Files: []daemon.MuxReviewFile{{
						Path: "/repo/b.go", RelPath: "b.go", Status: "pending", Revision: 3,
						Hunks: []daemon.MuxReviewHunk{{Index: 0, Status: "pending", Header: "@@ -1 +1 @@", Lines: []daemon.MuxReviewDiffLine{{Kind: "add", NewLine: 1, Text: "ok"}}}},
					}},
				}, nil
			case daemon.ActionMuxReviewContext:
				return daemon.MuxReviewContextResponse{
					WorkspaceID: 1, Path: "/repo/b.go", HunkIndex: 0, Direction: "up",
					Above: []daemon.MuxReviewDiffLine{{Kind: "context", OldLine: 1, NewLine: 1, Text: "package main"}}, RemainingAbove: 2,
				}, nil
			case daemon.ActionMuxReviewDecide:
				if reviewStaleErr {
					payload, _ := json.Marshal(daemon.MuxReviewDecideResponse{OK: false, Path: "/repo/a.go", Action: "accept", Stale: true, Message: "file changed on disk"})
					return nil, &daemon.ControlError{Code: daemon.CodeControlBusy, Message: "conflict", Payload: payload}
				}
				return daemon.MuxReviewDecideResponse{OK: true, Path: "/repo/a.go", Action: "accept_hunk", Message: "applied"}, nil
			case daemon.ActionOrchestrate:
				var req daemon.MuxOrchestrationRequest
				_ = json.Unmarshal(reqRaw, &req)
				if orchFailPayload {
					payload, _ := json.Marshal(daemon.MuxOrchestrationResponse{
						RunID: req.Run, TreeHash: "tree_conflict", Output: "conflict on a.go",
						Verification: &daemon.MuxOrchestrationVerification{Command: "go test", ExitCode: 1, Passed: false, VerifiedAt: ts},
					})
					return nil, &daemon.ControlError{Code: daemon.CodeControlBusy, Message: "needs confirmation", Payload: payload}
				}
				switch req.Op {
				case "run.list":
					ec := 0
					return daemon.MuxOrchestrationResponse{
						Runs: []daemon.MuxOrchestrationRun{{
							ID: "run_1", Title: "wave4", Status: "running",
							Verification: &daemon.MuxOrchestrationVerification{Command: "go test", Passed: true, VerifiedAt: ts},
							Tasks: []daemon.MuxOrchestrationTask{{
								ID: "t1", Title: "task1", Status: "done", Agent: "codex",
								Attempts: []daemon.MuxOrchestrationDispatch{{
									ID: "d1", Worker: "w1", Pane: "pn_w1",
									Result: &daemon.MuxOrchestrationResult{Status: "done", Summary: "ok", ExitCode: &ec, ChangedPaths: []string{"a.go"}},
								}},
								Gates: []daemon.MuxOrchestrationGate{{ID: "g1", Question: "merge?", Options: []string{"yes", "no"}}},
							}},
						}},
					}, nil
				case "run.create":
					return daemon.MuxOrchestrationResponse{RunID: "run_2"}, nil
				case "run.events":
					return daemon.MuxOrchestrationResponse{
						Events: []daemon.MuxOrchestrationEvent{{Seq: 5, Run: "run_1", Type: "task.done", Detail: "ok", Time: ts}},
					}, nil
				default:
					return daemon.MuxOrchestrationResponse{
						RunID: "run_1", TaskID: "t1", DispatchID: "d1", WorkerID: "w1", TreeHash: "th_abc", Output: "ok",
						Verification: &daemon.MuxOrchestrationVerification{Command: req.TestCommand, Passed: true, VerifiedAt: ts},
					}, nil
				}
			case daemon.ActionMuxDiagnostics:
				return daemon.MuxDiagnosticsResponse{
					CapturedAt: ts, Version: "0.2.0", DaemonID: "dmn-1", Workspaces: 1,
					Events: daemon.MuxEventDiagnostics{CurrentSeq: 33, SeqGapCount: 1},
				}, nil
			case daemon.ActionMuxRestoreReport, daemon.ActionMuxRetryRestore:
				return daemon.MuxRestoreStatusResponse{
					Path: "/tmp/session.json", PauseAutoSave: true, DisposalOptions: []string{"keep"},
					Report: &daemon.MuxRestoreReport{Succeeded: 2, Failed: 1},
				}, nil
			case daemon.ActionMuxSessionDispose:
				return daemon.MuxSessionDisposeResponse{OK: true, Action: "backup_and_clear", BackupPath: "/tmp/bak"}, nil
			default:
				return nil, &daemon.ControlError{Code: daemon.CodeControlUnsupported, Message: "unexpected " + action}
			}
		},
	}

	wb := client.NewRPCClient("inmem", client.Options{ClientID: "wire-client", Control: ft.control})

	// Agent (all 13 methods)
	snap, err := wb.Agent.AgentSnapshot(ctx, "pn_2")
	if err != nil || snap.Revision != 7 || len(snap.Items) != 1 || len(snap.Permissions) != 1 || snap.Permissions[0].Options == nil {
		t.Fatalf("AgentSnapshot: %+v err=%v", snap, err)
	}
	if err := wb.Agent.SendPrompt(ctx, appport.PromptRequest{Target: "pn_2", Prompt: "hi", FocusPaths: []string{"a.go"}, Wait: true}); err != nil {
		t.Fatalf("SendPrompt ok: %v", err)
	}
	promptMode = "timeout"
	if err := wb.Agent.SendPrompt(ctx, appport.PromptRequest{Target: "pn_2", Prompt: "hi", Wait: true}); !appport.IsCode(err, appport.CodeTimeout) {
		t.Fatalf("SendPrompt timeout: got %v (%q)", err, appport.CodeOf(err))
	}
	promptMode = "busy"
	if err := wb.Agent.SendPrompt(ctx, appport.PromptRequest{Target: "pn_2", Prompt: "hi", Wait: true}); !appport.IsCode(err, appport.CodeBusy) {
		t.Fatalf("SendPrompt busy: got %v (%q)", err, appport.CodeOf(err))
	}
	promptMode = "ok"

	if res, err := wb.Agent.CancelAgent(ctx, "pn_2"); err != nil || res.Op != "cancel" {
		t.Fatalf("CancelAgent: %+v err=%v", res, err)
	}
	if res, err := wb.Agent.SetAgentMode(ctx, "pn_2", "plan"); err != nil || res.Op != "mode" {
		t.Fatalf("SetAgentMode: %+v err=%v", res, err)
	}
	if res, err := wb.Agent.SetAgentModel(ctx, "pn_2", "openai", "gpt-5"); err != nil || res.Op != "model" {
		t.Fatalf("SetAgentModel: %+v err=%v", res, err)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["providerId"] != "openai" || m["value"] != "gpt-5" {
		t.Fatalf("SetAgentModel req payload: %v", m)
	}
	if res, err := wb.Agent.QueuePrompt(ctx, "pn_2", "next", true); err != nil || res.Op != "queue" {
		t.Fatalf("QueuePrompt: %+v err=%v", res, err)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["followUp"] != true {
		t.Fatalf("QueuePrompt req payload: %v", m)
	}
	if res, err := wb.Agent.ClearAgent(ctx, "pn_2"); err != nil || res.Op != "clear" {
		t.Fatalf("ClearAgent: %+v err=%v", res, err)
	}
	if res, err := wb.Agent.CompactAgent(ctx, "pn_2", "focus"); err != nil || res.Op != "compact" {
		t.Fatalf("CompactAgent: %+v err=%v", res, err)
	}
	if pts, err := wb.Agent.ListRewindPoints(ctx, "pn_2"); err != nil || len(pts) != 1 || pts[0].CheckpointID != "cp1" {
		t.Fatalf("ListRewindPoints: %+v err=%v", pts, err)
	}
	if res, err := wb.Agent.RewindAgent(ctx, "pn_2", "cp1"); err != nil || res.Op != "rewind" {
		t.Fatalf("RewindAgent: %+v err=%v", res, err)
	}
	if sess, err := wb.Agent.ListAgentSessions(ctx, "pn_2"); err != nil || len(sess) != 1 || sess[0].ID != "s1" {
		t.Fatalf("ListAgentSessions: %+v err=%v", sess, err)
	}
	if res, err := wb.Agent.ResumeAgentSession(ctx, "pn_2", "s1"); err != nil || res.Op != "resume" {
		t.Fatalf("ResumeAgentSession: %+v err=%v", res, err)
	}
	if caps, err := wb.Agent.AgentCapabilities(ctx, "pn_2"); err != nil || !caps.SupportsRewind || caps.Kind != "native" {
		t.Fatalf("AgentCapabilities: %+v err=%v", caps, err)
	}

	// Approvals (all 2 methods + default ClientID + AlreadyResolved)
	if perms, err := wb.Approvals.ListPermissions(ctx, "pn_2"); err != nil || len(perms) != 1 || perms[0].Options == nil {
		t.Fatalf("ListPermissions: %+v err=%v", perms, err)
	}
	if res, err := wb.Approvals.ResolvePermission(ctx, appport.ApprovalDecision{Target: "pn_2", PermissionID: "perm_1", Decision: "allow_once"}); err != nil || !res.Applied {
		t.Fatalf("ResolvePermission: %+v err=%v", res, err)
	}
	if m := decodeJSONMap(t, ft.lastCall(t).reqRaw); m["clientId"] != "wire-client" {
		t.Fatalf("ResolvePermission default clientId payload: %v", m)
	}
	approveAlready = true
	if res, err := wb.Approvals.ResolvePermission(ctx, appport.ApprovalDecision{PermissionID: "perm_1", Decision: "reject"}); !res.AlreadyResolved || !appport.IsCode(err, appport.CodeAlreadyResolved) {
		t.Fatalf("ResolvePermission alreadyResolved: res=%+v err=%v", res, err)
	}

	// Review (all 4 methods + pagination + stale payload)
	rev, err := wb.Review.ListReviewFiles(ctx, 1)
	if err != nil || reviewPageCalls != 2 || len(rev.Files) != 2 || rev.Files[0].Hunks == nil || len(rev.Files[1].Hunks) != 1 {
		t.Fatalf("ListReviewFiles paginated: calls=%d rev=%+v err=%v", reviewPageCalls, rev, err)
	}
	if ctxRes, err := wb.Review.ExpandReviewContext(ctx, appport.ReviewContextRequest{WorkspaceID: 1, Path: "/repo/b.go", HunkIndex: 0, Direction: "up", Lines: 5}); err != nil || len(ctxRes.Above) != 1 || ctxRes.RemainingAbove != 2 {
		t.Fatalf("ExpandReviewContext: %+v err=%v", ctxRes, err)
	}
	if decRes, err := wb.Review.DecideReviewHunk(ctx, appport.ReviewHunkDecision{WorkspaceID: 1, Path: "/repo/a.go", HunkIndex: 0, Action: "accept_hunk", ExpectedRevision: 2}); err != nil || !decRes.Applied {
		t.Fatalf("DecideReviewHunk: %+v err=%v", decRes, err)
	}
	reviewStaleErr = true
	if decRes, err := wb.Review.DecideReviewFile(ctx, appport.ReviewDecision{WorkspaceID: 1, Path: "/repo/a.go", Action: "accept", ExpectedRevision: 1}); decRes.Applied || decRes.Message != "file changed on disk" || !appport.IsCode(err, appport.CodeStalePrecondition) {
		t.Fatalf("DecideReviewFile stale payload: res=%+v err=%v (%q)", decRes, err, appport.CodeOf(err))
	}

	// Tasks (all 11 methods + error payload propagation)
	runs, err := wb.Tasks.ListRuns(ctx)
	if err != nil || len(runs) != 1 || len(runs[0].Tasks) != 1 || runs[0].Tasks[0].WorkerID != "w1" ||
		runs[0].Tasks[0].Result == nil || runs[0].Tasks[0].Result.Summary != "ok" || len(runs[0].Tasks[0].Gates) != 1 {
		t.Fatalf("ListRuns: %+v err=%v", runs, err)
	}
	if runID, err := wb.Tasks.CreateRun(ctx, "wave4"); err != nil || runID != "run_2" {
		t.Fatalf("CreateRun: id=%q err=%v", runID, err)
	}
	if res, err := wb.Tasks.CreateTask(ctx, appport.CreateTaskRequest{RunID: "run_1", Title: "t1", Spec: "s", Depends: []string{"t0"}}); err != nil || res.TaskID != "t1" {
		t.Fatalf("CreateTask: %+v err=%v", res, err)
	}
	if res, err := wb.Tasks.StartWorker(ctx, appport.StartWorkerRequest{RunID: "run_1", TaskID: "t1", Agent: "codex"}); err != nil || res.WorkerID != "w1" {
		t.Fatalf("StartWorker: %+v err=%v", res, err)
	}
	if evs, err := wb.Tasks.RunEvents(ctx, "run_1", 2); err != nil || len(evs) != 1 || evs[0].Seq != 5 || evs[0].RunID != "run_1" {
		t.Fatalf("RunEvents: %+v err=%v", evs, err)
	}
	if res, err := wb.Tasks.DiffRun(ctx, "run_1"); err != nil || res.TreeHash != "th_abc" {
		t.Fatalf("DiffRun: %+v err=%v", res, err)
	}
	if res, err := wb.Tasks.IntegrateRun(ctx, "run_1", "th_abc"); err != nil || res.TreeHash != "th_abc" {
		t.Fatalf("IntegrateRun: %+v err=%v", res, err)
	}
	if res, err := wb.Tasks.VerifyRun(ctx, appport.VerifyRunRequest{RunID: "run_1", TestCommand: "go test ./...", Confirmed: true, ConfirmedTreeHash: "th_abc"}); err != nil || res.Verification == nil || !res.Verification.Passed {
		t.Fatalf("VerifyRun: %+v err=%v", res, err)
	}
	orchFailPayload = true
	if res, err := wb.Tasks.IntegrateRun(ctx, "run_1", "old"); !appport.IsCode(err, appport.CodeBusy) || res.TreeHash != "tree_conflict" || res.Verification == nil {
		t.Fatalf("IntegrateRun err payload: res=%+v err=%v", res, err)
	}
	orchFailPayload = false
	if err := wb.Tasks.ResolveGate(ctx, "g1", "yes"); err != nil {
		t.Fatalf("ResolveGate: %v", err)
	}
	if err := wb.Tasks.StopWorker(ctx, "w1"); err != nil {
		t.Fatalf("StopWorker: %v", err)
	}
	if err := wb.Tasks.RetryTask(ctx, "run_1", "t1", "codex"); err != nil {
		t.Fatalf("RetryTask: %v", err)
	}

	// Diagnostics & Restore (all 4 methods)
	diag, err := wb.Diagnostics.Diagnostics(ctx)
	if err != nil || diag.DaemonID != "dmn-1" || diag.Events.CurrentSeq != 33 || diag.Orchestration.BlockedTasks == nil {
		t.Fatalf("Diagnostics: %+v err=%v", diag, err)
	}
	if st, err := wb.Restore.RestoreReport(ctx); err != nil || st.Report == nil || st.Report.Succeeded != 2 || !reflect.DeepEqual(st.DisposalOptions, []string{"keep"}) {
		t.Fatalf("RestoreReport: %+v err=%v", st, err)
	}
	if st, err := wb.Restore.RetryFailedRestore(ctx); err != nil || st.Report == nil || st.Report.Failed != 1 {
		t.Fatalf("RetryFailedRestore: %+v err=%v", st, err)
	}
	if disp, err := wb.Restore.DisposeSession(ctx, "backup_and_clear"); err != nil || !disp.OK || disp.BackupPath != "/tmp/bak" {
		t.Fatalf("DisposeSession: %+v err=%v", disp, err)
	}
}
