package client

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/daemon"
	"dodo/internal/orchestration"
)

// Options configures a remote RPC client talking to dodo-server / dodo daemon.
type Options struct {
	ClientID string
}

// RPCClient implements every purpose-segregated appport interface over the
// daemon control & event transport without importing internal/core,
// internal/agent, or internal/tui.
type RPCClient struct {
	endpoint string
	clientID string
}

// NewRPCClient constructs a remote WorkbenchClient bound to endpoint (Unix
// socket path, TCP address, or SSH endpoint).
func NewRPCClient(endpoint string, opts Options) appport.WorkbenchClient {
	id := strings.TrimSpace(opts.ClientID)
	if id == "" {
		id = "remote-client"
	}
	c := &RPCClient{endpoint: strings.TrimSpace(endpoint), clientID: id}
	return appport.WorkbenchClient{
		Queries:   c,
		Layout:    c,
		Agent:     c,
		Approvals: c,
		Review:    c,
		Tasks:     c,
		Terminal:  c,
		Events:    c,
	}
}

func mapRPCErr(err error) error {
	if err == nil {
		return nil
	}
	var ce *daemon.ControlError
	if errors.As(err, &ce) && ce != nil {
		switch ce.Code {
		case daemon.CodeControlNotFound:
			return appport.WrapError(appport.CodeNotFound, ce.Message, err)
		case daemon.CodeControlBusy:
			if strings.Contains(strings.ToLower(ce.Message), "stale") {
				return appport.WrapError(appport.CodeStalePrecondition, ce.Message, err)
			}
			return appport.WrapError(appport.CodeBusy, ce.Message, err)
		case daemon.CodeControlTimeout:
			return appport.WrapError(appport.CodeTimeout, ce.Message, err)
		case daemon.CodeControlUnsupported:
			return appport.WrapError(appport.CodeUnsupported, ce.Message, err)
		default:
			return appport.WrapError(appport.CodeInvalidArgument, ce.Message, err)
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return appport.WrapError(appport.CodeTimeout, err.Error(), err)
	}
	return appport.WrapError(appport.CodeUnavailable, err.Error(), err)
}

func (c *RPCClient) ListWorkspaces(ctx context.Context) (appport.WorkspaceSnapshot, error) {
	var raw daemon.MuxListResponse
	if err := daemon.Control(ctx, c.endpoint, daemon.ActionMuxList, daemon.MuxListRequest{}, &raw); err != nil {
		return appport.WorkspaceSnapshot{}, mapRPCErr(err)
	}
	out := appport.WorkspaceSnapshot{
		DaemonID:          raw.DaemonID,
		Version:           raw.EventSeq,
		ActiveWorkspaceID: raw.ActiveWSID,
	}
	for _, ws := range raw.Workspaces {
		wsInfo := appport.WorkspaceInfo{
			ID:           ws.ID,
			Ref:          ws.Ref,
			UID:          ws.UID,
			Title:        ws.Title,
			Root:         ws.WorkRoot,
			Branch:       ws.Branch,
			IsWorktree:   ws.Worktree,
			Active:       ws.Active,
			ActivePaneID: ws.ActivePaneID,
		}
		for _, p := range ws.Panes {
			pi := appport.PaneInfo{
				WorkspaceID:        ws.ID,
				WorkspaceTitle:     ws.Title,
				TabID:              p.TabID,
				PaneID:             p.PaneID,
				Ref:                p.Ref,
				UID:                p.UID,
				Kind:               p.Kind,
				Title:              p.Title,
				Branch:             p.Branch,
				CWD:                p.CWD,
				Focused:            p.Focused,
				Zoomed:             p.Zoomed,
				State:              p.State,
				AgentID:            p.AgentID,
				AgentState:         p.AgentState,
				AgentTurnActive:    p.AgentTurnActive,
				PendingPermissions: p.PendingPermissions,
				Blocked:            p.Blocked,
				BlockSummary:       p.BlockSummary,
			}
			if p.PaneID == ws.ActivePaneID {
				wsInfo.ActivePaneUID = p.UID
				if ws.Active {
					out.ActivePaneUID = p.UID
				}
			}
			out.Panes = append(out.Panes, pi)
		}
		out.Workspaces = append(out.Workspaces, wsInfo)
	}
	return out, nil
}

func (c *RPCClient) NewWorkspace(ctx context.Context, title string) (appport.WorkspaceInfo, error) {
	var resp daemon.MuxNewWorkspaceResponse
	if err := daemon.Control(ctx, c.endpoint, daemon.ActionMuxNewWorkspace, daemon.MuxNewWorkspaceRequest{Title: title}, &resp); err != nil {
		return appport.WorkspaceInfo{}, mapRPCErr(err)
	}
	ws := resp.Workspace
	return appport.WorkspaceInfo{
		ID:           ws.ID,
		Ref:          ws.Ref,
		UID:          ws.UID,
		Title:        ws.Title,
		Root:         ws.WorkRoot,
		Branch:       ws.Branch,
		IsWorktree:   ws.Worktree,
		Active:       ws.Active,
		ActivePaneID: ws.ActivePaneID,
	}, nil
}

func (c *RPCClient) SplitPane(ctx context.Context, req appport.SplitRequest) (appport.PaneInfo, error) {
	axis := "horizontal"
	if strings.EqualFold(req.Direction, "down") || strings.EqualFold(req.Direction, "vertical") {
		axis = "vertical"
	}
	var resp daemon.MuxSplitResponse
	if err := daemon.Control(ctx, c.endpoint, daemon.ActionMuxSplit, daemon.MuxSplitRequest{
		Target: req.Target,
		Axis:   axis,
		Kind:   req.Kind,
	}, &resp); err != nil {
		return appport.PaneInfo{}, mapRPCErr(err)
	}
	p := resp.Pane
	return appport.PaneInfo{
		WorkspaceID: p.WorkspaceID,
		TabID:       p.TabID,
		PaneID:      p.PaneID,
		Ref:         p.Ref,
		UID:         p.UID,
		Kind:        p.Kind,
		Title:       p.Title,
		Focused:     p.Focused,
	}, nil
}

func (c *RPCClient) FocusPane(ctx context.Context, target string) error {
	return mapRPCErr(daemon.Control(ctx, c.endpoint, daemon.ActionMuxFocus, daemon.MuxTargetRequest{Target: target}, nil))
}

func (c *RPCClient) ClosePane(ctx context.Context, target string) error {
	return mapRPCErr(daemon.Control(ctx, c.endpoint, daemon.ActionMuxKillPane, daemon.MuxTargetRequest{Target: target}, nil))
}

func (c *RPCClient) AgentSnapshot(ctx context.Context, target string) (appport.AgentTranscriptSnapshot, error) {
	var resp daemon.MuxAgentSnapshotResponse
	if err := daemon.Control(ctx, c.endpoint, daemon.ActionMuxAgentSnapshot, daemon.MuxAgentSnapshotRequest{Target: target}, &resp); err != nil {
		return appport.AgentTranscriptSnapshot{}, mapRPCErr(err)
	}
	items := make([]appport.TranscriptItem, 0, len(resp.Items))
	for _, it := range resp.Items {
		items = append(items, appport.TranscriptItem{
			ID:         it.ID,
			Kind:       it.Kind,
			Text:       it.Text,
			Title:      it.Title,
			ToolName:   it.ToolName,
			ToolStatus: it.ToolStatus,
			Summary:    it.Summary,
			Detail:     it.Detail,
			Finished:   it.Finished,
			CreatedAt:  it.CreatedAt,
		})
	}
	perms := make([]appport.PermissionItem, 0, len(resp.Permissions))
	for _, p := range resp.Permissions {
		perms = append(perms, toPermissionItem(p))
	}
	return appport.AgentTranscriptSnapshot{
		DaemonID:     resp.DaemonID,
		WorkspaceID:  resp.WorkspaceID,
		PaneID:       resp.PaneID,
		PaneUID:      resp.PaneUID,
		SessionID:    resp.SessionID,
		InstanceID:   resp.InstanceID,
		AgentID:      resp.AgentID,
		ProviderID:   resp.ProviderID,
		Model:        resp.Model,
		Mode:         resp.Mode,
		State:        resp.State,
		TurnActive:   resp.TurnActive,
		LastError:    resp.LastError,
		InputTokens:  resp.InputTokens,
		OutputTokens: resp.OutputTokens,
		CostUSD:      resp.CostUSD,
		Revision:     resp.Revision,
		Items:        items,
		Permissions:  perms,
	}, nil
}

func (c *RPCClient) SendPrompt(ctx context.Context, req appport.PromptRequest) error {
	return mapRPCErr(daemon.Control(ctx, c.endpoint, daemon.ActionMuxPrompt, daemon.MuxPromptRequest{
		Target: req.Target,
		Prompt: req.Prompt,
		Wait:   req.Wait,
	}, nil))
}

func (c *RPCClient) CancelAgent(ctx context.Context, target string) error {
	return mapRPCErr(daemon.Control(ctx, c.endpoint, daemon.ActionMuxAgent, daemon.MuxAgentRequest{Target: target, Op: "cancel"}, nil))
}

func (c *RPCClient) SetAgentMode(ctx context.Context, target, mode string) error {
	return mapRPCErr(daemon.Control(ctx, c.endpoint, daemon.ActionMuxAgent, daemon.MuxAgentRequest{Target: target, Op: "mode", Value: mode}, nil))
}

func (c *RPCClient) ListPermissions(ctx context.Context, target string) ([]appport.PermissionItem, error) {
	var resp daemon.MuxPermissionsResponse
	if err := daemon.Control(ctx, c.endpoint, daemon.ActionMuxPermissions, daemon.MuxPermissionsRequest{Target: target}, &resp); err != nil {
		return nil, mapRPCErr(err)
	}
	out := make([]appport.PermissionItem, 0, len(resp.Permissions))
	for _, p := range resp.Permissions {
		out = append(out, toPermissionItem(p))
	}
	return out, nil
}

func (c *RPCClient) ResolvePermission(ctx context.Context, dec appport.ApprovalDecision) (appport.ApprovalResult, error) {
	clientID := strings.TrimSpace(dec.ClientID)
	if clientID == "" {
		clientID = c.clientID
	}
	var resp daemon.MuxApproveResponse
	if err := daemon.Control(ctx, c.endpoint, daemon.ActionMuxApprove, daemon.MuxApproveRequest{
		Target:       dec.Target,
		PermissionID: dec.PermissionID,
		Decision:     dec.Decision,
		ClientID:     clientID,
	}, &resp); err != nil {
		return appport.ApprovalResult{}, mapRPCErr(err)
	}
	res := appport.ApprovalResult{
		WorkspaceID:     resp.WorkspaceID,
		PaneID:          resp.PaneID,
		PermissionID:    resp.PermissionID,
		InstanceID:      resp.InstanceID,
		Decision:        resp.Decision,
		ResolvedBy:      resp.ResolvedBy,
		Applied:         resp.OK,
		AlreadyResolved: resp.AlreadyResolved,
		Reason:          resp.Reason,
	}
	if resp.AlreadyResolved {
		return res, appport.NewError(appport.CodeAlreadyResolved, "permission already resolved by "+resp.ResolvedBy)
	}
	return res, nil
}

func (c *RPCClient) ListReviewFiles(ctx context.Context, workspaceID int) (appport.ReviewSnapshot, error) {
	var resp daemon.MuxReviewListResponse
	if err := daemon.Control(ctx, c.endpoint, daemon.ActionMuxReviewList, daemon.MuxReviewListRequest{WorkspaceID: workspaceID}, &resp); err != nil {
		return appport.ReviewSnapshot{}, mapRPCErr(err)
	}
	out := appport.ReviewSnapshot{WorkspaceID: resp.WorkspaceID, StateGen: resp.StateGen}
	for _, f := range resp.Files {
		out.Files = append(out.Files, appport.ReviewFileSummary{
			Path:        f.Path,
			RelPath:     f.RelPath,
			Status:      f.Status,
			Added:       f.Added,
			Removed:     f.Removed,
			Revision:    f.Revision,
			ContentHash: f.ContentHash,
			Diff:        f.Diff,
		})
	}
	return out, nil
}

func (c *RPCClient) DecideReviewFile(ctx context.Context, dec appport.ReviewDecision) (appport.ReviewDecisionResult, error) {
	var resp daemon.MuxReviewDecideResponse
	err := daemon.Control(ctx, c.endpoint, daemon.ActionMuxReviewDecide, daemon.MuxReviewDecideRequest{
		WorkspaceID:      dec.WorkspaceID,
		Path:             dec.Path,
		Action:           dec.Action,
		ExpectedRevision: dec.ExpectedRevision,
		ExpectedHash:     dec.ExpectedHash,
	}, &resp)
	if err != nil {
		return appport.ReviewDecisionResult{
			Applied: false,
			Path:    dec.Path,
			Action:  dec.Action,
			Message: err.Error(),
		}, mapRPCErr(err)
	}
	return appport.ReviewDecisionResult{
		Applied: resp.OK,
		Path:    resp.Path,
		Action:  resp.Action,
		Message: resp.Message,
	}, nil
}

func (c *RPCClient) ListRuns(ctx context.Context) ([]appport.RunSummary, error) {
	var resp orchestration.Response
	if err := daemon.Control(ctx, c.endpoint, orchestration.Action, orchestration.Request{Op: "run.list"}, &resp); err != nil {
		return nil, mapRPCErr(err)
	}
	out := make([]appport.RunSummary, 0, len(resp.Runs))
	for _, r := range resp.Runs {
		rs := appport.RunSummary{ID: r.ID, Title: r.Title, Status: r.Status}
		for _, t := range r.Tasks {
			ts := appport.TaskSummary{ID: t.ID, Title: t.Title, Status: t.Status, Agent: t.Agent, Reason: t.Reason}
			if d := t.Current(); d != nil {
				ts.WorkerID = d.Worker
				ts.PaneUID = d.Pane
			}
			for _, g := range t.Gates {
				ts.Gates = append(ts.Gates, appport.GateSummary{
					ID:         g.ID,
					Question:   g.Question,
					Options:    append([]string(nil), g.Options...),
					Resolution: g.Resolution,
				})
			}
			rs.Tasks = append(rs.Tasks, ts)
		}
		out = append(out, rs)
	}
	return out, nil
}

func (c *RPCClient) CreateRun(ctx context.Context, title string) (string, error) {
	var resp orchestration.Response
	if err := daemon.Control(ctx, c.endpoint, orchestration.Action, orchestration.Request{Op: "run.create", Title: title}, &resp); err != nil {
		return "", mapRPCErr(err)
	}
	return resp.RunID, nil
}

func (c *RPCClient) ResolveGate(ctx context.Context, gateID, choice string) error {
	return mapRPCErr(daemon.Control(ctx, c.endpoint, orchestration.Action, orchestration.Request{Op: "gate.resolve", ID: gateID, Choice: choice}, nil))
}

func (c *RPCClient) StopWorker(ctx context.Context, workerID string) error {
	return mapRPCErr(daemon.Control(ctx, c.endpoint, orchestration.Action, orchestration.Request{Op: "worker.stop", ID: workerID}, nil))
}

func (c *RPCClient) RetryTask(ctx context.Context, runID, taskID, agent string) error {
	return mapRPCErr(daemon.Control(ctx, c.endpoint, orchestration.Action, orchestration.Request{Op: "task.retry", Run: runID, ID: taskID, Agent: agent}, nil))
}

func (c *RPCClient) CapturePane(ctx context.Context, target string, lines int) (appport.TerminalCapture, error) {
	var resp daemon.MuxCaptureResponse
	if err := daemon.Control(ctx, c.endpoint, daemon.ActionMuxCapture, daemon.MuxCaptureRequest{Target: target, LastLines: lines}, &resp); err != nil {
		return appport.TerminalCapture{}, mapRPCErr(err)
	}
	return appport.TerminalCapture{
		WorkspaceID: resp.WorkspaceID,
		PaneID:      resp.PaneID,
		PaneUID:     resp.PaneUID,
		Lines:       append([]string(nil), resp.Lines...),
	}, nil
}

func (c *RPCClient) SendTerminalInput(ctx context.Context, target, text string, enter bool) error {
	return mapRPCErr(daemon.Control(ctx, c.endpoint, daemon.ActionMuxSend, daemon.MuxSendRequest{
		Target:  target,
		Args:    []string{text},
		Literal: true,
		Enter:   enter,
	}, nil))
}

func (c *RPCClient) SubscribeEvents(ctx context.Context, req appport.SubscribeRequest) (<-chan appport.EventEnvelope, func(), error) {
	subCtx, cancel := context.WithCancel(ctx)
	ch := make(chan appport.EventEnvelope, 128)
	go func() {
		defer close(ch)
		_ = daemon.Subscribe(subCtx, c.endpoint, daemon.MuxSubscribeRequest{
			Kind:             "events",
			Target:           req.Target,
			Types:            req.Types,
			SinceSeq:         req.SinceSeq,
			ExpectedDaemonID: req.ExpectedDaemonID,
			Replay:           req.Replay || req.SinceSeq > 0,
		}, func(raw json.RawMessage) error {
			var ev daemon.MuxEvent
			if json.Unmarshal(raw, &ev) != nil {
				return nil
			}
			env := appport.EventEnvelope{
				DaemonID:       ev.DaemonID,
				Seq:            ev.Seq,
				Type:           ev.Type,
				TimestampMs:    ev.TimestampMs,
				WorkspaceID:    ev.WorkspaceID,
				TabID:          ev.TabID,
				PaneID:         ev.PaneID,
				PaneRef:        ev.PaneRef,
				PaneUID:        ev.PaneUID,
				Detail:         ev.Detail,
				Text:           ev.Text,
				ResyncRequired: ev.ResyncRequired,
				ResyncReason:   ev.ResyncReason,
			}
			select {
			case ch <- env:
			case <-subCtx.Done():
				return subCtx.Err()
			default:
			}
			return nil
		})
	}()
	return ch, cancel, nil
}

func toPermissionItem(p daemon.MuxPermissionInfo) appport.PermissionItem {
	opts := make([]appport.PermissionOption, 0, len(p.Options))
	for _, o := range p.Options {
		opts = append(opts, appport.PermissionOption{ID: o.ID, Kind: o.Kind, Name: o.Name})
	}
	return appport.PermissionItem{
		ID:          p.ID,
		InstanceID:  p.InstanceID,
		WorkspaceID: p.WorkspaceID,
		PaneID:      p.PaneID,
		AgentName:   p.AgentName,
		ToolName:    p.ToolName,
		Title:       p.Title,
		Detail:      p.Detail,
		Risk:        p.Risk,
		CanAlways:   p.CanAlways,
		Options:     opts,
	}
}
