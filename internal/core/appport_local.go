package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/daemon"
	"dodo/internal/orchestration"
)

type localAppClient struct {
	m *WorkspaceManager
}

// NewLocalAppClient returns a purpose-segregated appport.WorkbenchClient backed
// directly in-process by WorkspaceManager, sharing identical semantics and error
// codes with the remote RPC client.
func NewLocalAppClient(m *WorkspaceManager) appport.WorkbenchClient {
	ad := &localAppClient{m: m}
	return appport.WorkbenchClient{
		Queries:   ad,
		Layout:    ad,
		Agent:     ad,
		Approvals: ad,
		Review:    ad,
		Tasks:     ad,
		Terminal:  ad,
		Events:    ad,
	}
}

func (c *localAppClient) requireManager() error {
	if c == nil || c.m == nil {
		return appport.NewError(appport.CodeUnavailable, "workbench unavailable")
	}
	return nil
}

func mapControlErr(err error) error {
	if err == nil {
		return nil
	}
	var ce *daemon.ControlError
	if errors.As(err, &ce) && ce != nil {
		switch ce.Code {
		case daemon.CodeControlNotFound:
			return appport.WrapError(appport.CodeNotFound, ce.Message, err)
		case daemon.CodeControlStale:
			return appport.WrapError(appport.CodeStalePrecondition, ce.Message, err)
		case daemon.CodeControlBusy:
			if strings.Contains(strings.ToLower(ce.Message), "stale") {
				return appport.WrapError(appport.CodeStalePrecondition, ce.Message, err)
			}
			return appport.WrapError(appport.CodeBusy, ce.Message, err)
		case daemon.CodeControlTimeout:
			return appport.WrapError(appport.CodeTimeout, ce.Message, err)
		case daemon.CodeControlUnsupported:
			return appport.WrapError(appport.CodeUnsupported, ce.Message, err)
		case daemon.CodeControlInternal:
			return appport.WrapError(appport.CodeInternal, ce.Message, err)
		default:
			return appport.WrapError(appport.CodeInvalidArgument, ce.Message, err)
		}
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return appport.WrapError(appport.CodeTimeout, err.Error(), err)
	}
	if errors.Is(err, context.Canceled) {
		return appport.WrapError(appport.CodeCancelled, err.Error(), err)
	}
	return appport.WrapError(appport.CodeInternal, err.Error(), err)
}

func mapOrchLocalErr(err error) error {
	if err == nil {
		return nil
	}
	var ce *daemon.ControlError
	if errors.As(err, &ce) {
		return mapControlErr(err)
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return mapControlErr(err)
	}
	// Match muxrpc.RegisterOrchestrationHandlers which wraps orchestration
	// validation/domain errors with CodeControlInvalid.
	return appport.WrapError(appport.CodeInvalidArgument, err.Error(), err)
}

func (c *localAppClient) ListWorkspaces(_ context.Context) (appport.WorkspaceSnapshot, error) {
	if err := c.requireManager(); err != nil {
		return appport.WorkspaceSnapshot{}, err
	}
	raw := c.m.muxList(daemon.MuxListRequest{})
	out := appport.WorkspaceSnapshot{
		DaemonID:          raw.DaemonID,
		Version:           raw.StructuralRevision,
		ActiveWorkspaceID: raw.ActiveWSID,
	}
	for _, ws := range raw.Workspaces {
		wsInfo := appport.WorkspaceInfo{
			ID:             ws.ID,
			Ref:            ws.Ref,
			UID:            ws.UID,
			Title:          ws.Title,
			Root:           ws.WorkRoot,
			Branch:         ws.Branch,
			IsWorktree:     ws.Worktree,
			Active:         ws.Active,
			ActivePaneID:   ws.ActivePaneID,
			PendingReviews: ws.PendingReviews,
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

func (c *localAppClient) NewWorkspace(ctx context.Context, title string) (appport.WorkspaceInfo, error) {
	if err := c.requireManager(); err != nil {
		return appport.WorkspaceInfo{}, err
	}
	resp, err := c.m.muxNewWorkspace(ctx, daemon.MuxNewWorkspaceRequest{Title: title})
	if err != nil {
		return appport.WorkspaceInfo{}, mapControlErr(err)
	}
	ws := resp.Workspace
	return appport.WorkspaceInfo{
		ID:             ws.ID,
		Ref:            ws.Ref,
		UID:            ws.UID,
		Title:          ws.Title,
		Root:           ws.WorkRoot,
		Branch:         ws.Branch,
		IsWorktree:     ws.Worktree,
		Active:         ws.Active,
		ActivePaneID:   ws.ActivePaneID,
		PendingReviews: ws.PendingReviews,
	}, nil
}

func (c *localAppClient) SplitPane(_ context.Context, req appport.SplitRequest) (appport.PaneInfo, error) {
	if err := c.requireManager(); err != nil {
		return appport.PaneInfo{}, err
	}
	axis := "horizontal"
	if strings.EqualFold(req.Direction, "down") || strings.EqualFold(req.Direction, "vertical") {
		axis = "vertical"
	}
	resp, err := c.m.muxSplit(daemon.MuxSplitRequest{
		Target: req.Target,
		Axis:   axis,
		Kind:   req.Kind,
	})
	if err != nil {
		return appport.PaneInfo{}, mapControlErr(err)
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

func (c *localAppClient) FocusPane(_ context.Context, target string) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxFocus(daemon.MuxTargetRequest{Target: target})
	return mapControlErr(err)
}

func (c *localAppClient) ClosePane(_ context.Context, target string) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxKillPane(daemon.MuxTargetRequest{Target: target})
	return mapControlErr(err)
}

func (c *localAppClient) AgentSnapshot(_ context.Context, target string) (appport.AgentTranscriptSnapshot, error) {
	if err := c.requireManager(); err != nil {
		return appport.AgentTranscriptSnapshot{}, err
	}
	resp, err := c.m.muxAgentSnapshot(daemon.MuxAgentSnapshotRequest{Target: target})
	if err != nil {
		return appport.AgentTranscriptSnapshot{}, mapControlErr(err)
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
		perms = append(perms, daemonPermToAppPort(p))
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

func (c *localAppClient) SendPrompt(ctx context.Context, req appport.PromptRequest) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	resp, err := c.m.muxPrompt(ctx, daemon.MuxPromptRequest{
		Target: req.Target,
		Prompt: req.Prompt,
		Wait:   req.Wait,
	})
	if err != nil {
		return mapControlErr(err)
	}
	if req.Wait && !resp.OK {
		if resp.State == "timeout" {
			return appport.NewError(appport.CodeTimeout, "prompt wait timed out")
		}
		msg := strings.TrimSpace(resp.ErrorMessage)
		if msg == "" {
			msg = "prompt ended in state " + resp.State
		}
		return appport.NewError(appport.CodeBusy, msg)
	}
	return nil
}

func (c *localAppClient) CancelAgent(ctx context.Context, target string) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxAgent(ctx, daemon.MuxAgentRequest{Target: target, Op: "cancel"})
	return mapControlErr(err)
}

func (c *localAppClient) SetAgentMode(ctx context.Context, target, mode string) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxAgent(ctx, daemon.MuxAgentRequest{Target: target, Op: "mode", Value: mode})
	return mapControlErr(err)
}

func (c *localAppClient) ListPermissions(_ context.Context, target string) ([]appport.PermissionItem, error) {
	if err := c.requireManager(); err != nil {
		return nil, err
	}
	resp, err := c.m.muxPermissions(daemon.MuxPermissionsRequest{Target: target})
	if err != nil {
		return nil, mapControlErr(err)
	}
	out := make([]appport.PermissionItem, 0, len(resp.Permissions))
	for _, p := range resp.Permissions {
		out = append(out, daemonPermToAppPort(p))
	}
	return out, nil
}

func (c *localAppClient) ResolvePermission(_ context.Context, dec appport.ApprovalDecision) (appport.ApprovalResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.ApprovalResult{}, err
	}
	clientID := strings.TrimSpace(dec.ClientID)
	if clientID == "" {
		clientID = "local-client"
	}
	resp, err := c.m.muxApprove(daemon.MuxApproveRequest{
		Target:       dec.Target,
		PermissionID: dec.PermissionID,
		Decision:     dec.Decision,
		ClientID:     clientID,
	})
	if err != nil {
		return appport.ApprovalResult{}, mapControlErr(err)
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
		msg := "permission already resolved"
		if resp.ResolvedBy != "" {
			msg += " by " + resp.ResolvedBy
		}
		return res, appport.NewError(appport.CodeAlreadyResolved, msg)
	}
	return res, nil
}

func (c *localAppClient) ListReviewFiles(_ context.Context, workspaceID int) (appport.ReviewSnapshot, error) {
	if err := c.requireManager(); err != nil {
		return appport.ReviewSnapshot{}, err
	}
	resp, err := c.m.muxReviewList(daemon.MuxReviewListRequest{WorkspaceID: workspaceID})
	if err != nil {
		return appport.ReviewSnapshot{}, mapControlErr(err)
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

func (c *localAppClient) DecideReviewFile(_ context.Context, dec appport.ReviewDecision) (appport.ReviewDecisionResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.ReviewDecisionResult{}, err
	}
	resp, err := c.m.muxReviewDecide(daemon.MuxReviewDecideRequest{
		WorkspaceID:      dec.WorkspaceID,
		Path:             dec.Path,
		Action:           dec.Action,
		ExpectedRevision: dec.ExpectedRevision,
		ExpectedHash:     dec.ExpectedHash,
	})
	if err != nil {
		if resp.Stale {
			return appport.ReviewDecisionResult{
				Applied: false,
				Path:    resp.Path,
				Action:  resp.Action,
				Message: resp.Message,
			}, appport.WrapError(appport.CodeStalePrecondition, resp.Message, err)
		}
		return appport.ReviewDecisionResult{
			Applied: false,
			Path:    dec.Path,
			Action:  dec.Action,
			Message: err.Error(),
		}, mapControlErr(err)
	}
	return appport.ReviewDecisionResult{
		Applied: resp.OK,
		Path:    resp.Path,
		Action:  resp.Action,
		Message: resp.Message,
	}, nil
}

func (c *localAppClient) ListRuns(ctx context.Context) ([]appport.RunSummary, error) {
	if err := c.requireManager(); err != nil {
		return nil, err
	}
	resp, err := c.m.Orchestration().Orchestrate(ctx, orchestration.Request{Op: "run.list"})
	if err != nil {
		return nil, mapOrchLocalErr(err)
	}
	return convertOrchRuns(resp.Runs), nil
}

func (c *localAppClient) CreateRun(ctx context.Context, title string) (string, error) {
	if err := c.requireManager(); err != nil {
		return "", err
	}
	resp, err := c.m.Orchestration().Orchestrate(ctx, orchestration.Request{Op: "run.create", Title: title})
	if err != nil {
		return "", mapOrchLocalErr(err)
	}
	return resp.RunID, nil
}

func (c *localAppClient) ResolveGate(ctx context.Context, gateID, choice string) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.Orchestration().Orchestrate(ctx, orchestration.Request{Op: "gate.resolve", ID: gateID, Choice: choice})
	return mapOrchLocalErr(err)
}

func (c *localAppClient) StopWorker(ctx context.Context, workerID string) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.Orchestration().Orchestrate(ctx, orchestration.Request{Op: "worker.stop", ID: workerID})
	return mapOrchLocalErr(err)
}

func (c *localAppClient) RetryTask(ctx context.Context, runID, taskID, agent string) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.Orchestration().Orchestrate(ctx, orchestration.Request{Op: "task.retry", Run: runID, ID: taskID, Agent: agent})
	return mapOrchLocalErr(err)
}

func (c *localAppClient) CapturePane(_ context.Context, target string, lines int) (appport.TerminalCapture, error) {
	if err := c.requireManager(); err != nil {
		return appport.TerminalCapture{}, err
	}
	resp, err := c.m.muxCapture(daemon.MuxCaptureRequest{Target: target, LastLines: lines})
	if err != nil {
		return appport.TerminalCapture{}, mapControlErr(err)
	}
	return appport.TerminalCapture{
		WorkspaceID: resp.WorkspaceID,
		PaneID:      resp.PaneID,
		PaneUID:     resp.PaneUID,
		Lines:       append([]string(nil), resp.Lines...),
	}, nil
}

func (c *localAppClient) SendTerminalInput(ctx context.Context, target, text string, enter bool) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	_, err := c.m.muxSend(ctx, daemon.MuxSendRequest{
		Target:  target,
		Args:    []string{text},
		Literal: true,
		Enter:   enter,
	})
	return mapControlErr(err)
}

func (c *localAppClient) SubscribeEvents(ctx context.Context, req appport.SubscribeRequest) (<-chan appport.EventEnvelope, func(), error) {
	if err := c.requireManager(); err != nil {
		return nil, func() {}, err
	}
	subCtx, cancel := context.WithCancel(ctx)
	payload, _ := json.Marshal(daemon.MuxSubscribeRequest{
		Kind:             "events",
		Target:           req.Target,
		Types:            req.Types,
		SinceSeq:         req.SinceSeq,
		ExpectedDaemonID: req.ExpectedDaemonID,
		Replay:           req.Replay || req.SinceSeq > 0,
	})
	ch := make(chan appport.EventEnvelope, 128)
	ready := make(chan error, 1)
	readySent := false
	droppedSinceLast := false
	go func() {
		defer close(ch)
		err := c.m.HandleSubscribeRPC(subCtx, payload, func(raw json.RawMessage) error {
			if !readySent {
				readySent = true
				ready <- nil
			}
			if len(raw) == 0 {
				return nil
			}
			var ev daemon.MuxEvent
			if json.Unmarshal(raw, &ev) != nil {
				return nil
			}
			env := daemonEventToAppPort(ev)
			if droppedSinceLast {
				env.ResyncRequired = true
				if env.ResyncReason == "" {
					env.ResyncReason = "client_buffer_overflow"
				}
			}
			select {
			case ch <- env:
				droppedSinceLast = false
			case <-subCtx.Done():
				return subCtx.Err()
			default:
				droppedSinceLast = true
			}
			return nil
		})
		if !readySent {
			ready <- mapControlErr(err)
		}
	}()
	if err := <-ready; err != nil {
		cancel()
		return nil, func() {}, err
	}
	return ch, cancel, nil
}

func daemonPermToAppPort(p daemon.MuxPermissionInfo) appport.PermissionItem {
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

func daemonEventToAppPort(ev daemon.MuxEvent) appport.EventEnvelope {
	return appport.EventEnvelope{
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
}

func convertOrchRuns(runs []*orchestration.Run) []appport.RunSummary {
	out := make([]appport.RunSummary, 0, len(runs))
	for _, r := range runs {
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
	return out
}
