package core

import (
	"context"
	"encoding/json"
	"errors"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/daemon"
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
		Queries:     ad,
		Layout:      ad,
		Agent:       ad,
		Approvals:   ad,
		Review:      ad,
		Tasks:       ad,
		Terminal:    ad,
		Events:      ad,
		Diagnostics: ad,
		Restore:     ad,
		Inbox:       ad,
		Groups:      ad,
		Scripts:     ad,
	}
}

func (c *localAppClient) requireManager() error {
	if c == nil || c.m == nil {
		return appport.NewError(appport.CodeUnavailable, "workbench unavailable")
	}
	return nil
}

func (c *localAppClient) requireReady(ctx context.Context) error {
	if err := c.requireManager(); err != nil {
		return err
	}
	if ctx != nil && ctx.Err() != nil {
		return mapControlErr(ctx.Err())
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
		case daemon.CodeControlCancelled:
			return appport.WrapError(appport.CodeCancelled, ce.Message, err)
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
	return appport.WrapError(appport.CodeInvalidArgument, err.Error(), err)
}

func (c *localAppClient) AgentSnapshot(ctx context.Context, target string) (appport.AgentTranscriptSnapshot, error) {
	if err := c.requireReady(ctx); err != nil {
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
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	resp, err := c.m.muxPrompt(ctx, daemon.MuxPromptRequest{
		Target:     req.Target,
		Prompt:     req.Prompt,
		FocusPaths: append([]string(nil), req.FocusPaths...),
		Wait:       req.Wait,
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

func daemonAgentActionToAppPort(resp daemon.MuxAgentResponse) appport.AgentActionResult {
	return appport.AgentActionResult{
		OK:          resp.OK,
		WorkspaceID: resp.WorkspaceID,
		PaneID:      resp.PaneID,
		Op:          resp.Op,
		Mode:        resp.Mode,
		Model:       resp.Model,
		AgentID:     resp.AgentID,
		Message:     resp.Message,
	}
}

func (c *localAppClient) agentAction(ctx context.Context, req daemon.MuxAgentRequest) (appport.AgentActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.AgentActionResult{}, err
	}
	resp, err := c.m.muxAgent(ctx, req)
	if err != nil {
		return appport.AgentActionResult{}, mapControlErr(err)
	}
	return daemonAgentActionToAppPort(resp), nil
}

func (c *localAppClient) CancelAgent(ctx context.Context, target string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "cancel"})
}

func (c *localAppClient) SetAgentMode(ctx context.Context, target, mode string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "mode", Value: mode})
}

func (c *localAppClient) SetAgentModel(ctx context.Context, target, providerID, model string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "model", ProviderID: providerID, Value: model})
}

func (c *localAppClient) QueuePrompt(ctx context.Context, target, prompt string, followUp bool) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "queue", Value: prompt, FollowUp: followUp})
}

func (c *localAppClient) ClearAgent(ctx context.Context, target string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "clear"})
}

func (c *localAppClient) CompactAgent(ctx context.Context, target, focus string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "compact", Value: focus})
}

func (c *localAppClient) ListRewindPoints(ctx context.Context, target string) ([]appport.RewindPointInfo, error) {
	if err := c.requireReady(ctx); err != nil {
		return nil, err
	}
	resp, err := c.m.muxAgent(ctx, daemon.MuxAgentRequest{Target: target, Op: "list_rewinds"})
	if err != nil {
		return nil, mapControlErr(err)
	}
	out := make([]appport.RewindPointInfo, 0, len(resp.RewindPoints))
	for _, pt := range resp.RewindPoints {
		out = append(out, appport.RewindPointInfo{
			ID:           pt.ID,
			CheckpointID: pt.CheckpointID,
			BeforeNodeID: pt.BeforeNodeID,
			Prompt:       pt.Prompt,
			CreatedAt:    pt.CreatedAt,
			FilesCount:   pt.FilesCount,
			Files:        append([]string(nil), pt.Files...),
		})
	}
	return out, nil
}

func (c *localAppClient) RewindAgent(ctx context.Context, target, checkpointID string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "rewind", Value: checkpointID})
}

func (c *localAppClient) ListAgentSessions(ctx context.Context, target string) ([]appport.AgentSessionSummary, error) {
	if err := c.requireReady(ctx); err != nil {
		return nil, err
	}
	resp, err := c.m.muxAgent(ctx, daemon.MuxAgentRequest{Target: target, Op: "list_sessions"})
	if err != nil {
		return nil, mapControlErr(err)
	}
	out := make([]appport.AgentSessionSummary, 0, len(resp.Sessions))
	for _, s := range resp.Sessions {
		out = append(out, appport.AgentSessionSummary{
			ID:           s.ID,
			Title:        s.Title,
			ProviderID:   s.ProviderID,
			Model:        s.Model,
			MessageCount: s.MessageCount,
			UpdatedAt:    s.UpdatedAt,
		})
	}
	return out, nil
}

func (c *localAppClient) ResumeAgentSession(ctx context.Context, target, sessionID string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "resume", Value: sessionID})
}

func (c *localAppClient) AgentCapabilities(ctx context.Context, target string) (appport.AgentCapabilities, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.AgentCapabilities{}, err
	}
	resp, err := c.m.muxAgent(ctx, daemon.MuxAgentRequest{Target: target, Op: "capabilities"})
	if err != nil {
		return appport.AgentCapabilities{}, mapControlErr(err)
	}
	if resp.Capabilities == nil {
		return appport.AgentCapabilities{}, nil
	}
	cp := resp.Capabilities
	return appport.AgentCapabilities{
		Name:                    cp.Name,
		Kind:                    cp.Kind,
		SupportsResume:          cp.SupportsResume,
		SupportsApproval:        cp.SupportsApproval,
		SupportsRewind:          cp.SupportsRewind,
		SupportsCompact:         cp.SupportsCompact,
		SupportsGoal:            cp.SupportsGoal,
		SupportsLoop:            cp.SupportsLoop,
		SupportsStreamingEvents: cp.SupportsStreamingEvents,
		HostInbox:               cp.HostInbox,
		HostGroup:               cp.HostGroup,
		HostOrchestration:       cp.HostOrchestration,
	}, nil
}

func (c *localAppClient) ListPermissions(ctx context.Context, target string) ([]appport.PermissionItem, error) {
	if err := c.requireReady(ctx); err != nil {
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

func (c *localAppClient) ResolvePermission(ctx context.Context, dec appport.ApprovalDecision) (appport.ApprovalResult, error) {
	if err := c.requireReady(ctx); err != nil {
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

func (c *localAppClient) SubscribeEvents(ctx context.Context, req appport.SubscribeRequest) (<-chan appport.EventEnvelope, func(), error) {
	if err := c.requireManager(); err != nil {
		return nil, func() {}, err
	}
	return c.subscribeStream(ctx, daemon.MuxSubscribeRequest{
		Kind:             "events",
		Target:           req.Target,
		Types:            req.Types,
		SinceSeq:         req.SinceSeq,
		ExpectedDaemonID: req.ExpectedDaemonID,
		Replay:           req.Replay || req.SinceSeq > 0,
	})
}

func (c *localAppClient) subscribeStream(ctx context.Context, subReq daemon.MuxSubscribeRequest) (<-chan appport.EventEnvelope, func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, func() {}, mapControlErr(err)
	}
	subCtx, cancel := context.WithCancel(ctx)
	payload, _ := json.Marshal(subReq)
	ch := make(chan appport.EventEnvelope, 128)
	ready := make(chan error, 1)
	readySent := false
	pushEv := func(env appport.EventEnvelope) error {
		select {
		case ch <- env:
			return nil
		case <-subCtx.Done():
			return subCtx.Err()
		default:
			// Evict oldest buffered event so tail events (e.g. turn_end, pane.exited)
			// and ResyncRequired hints are never silently lost.
			select {
			case <-ch:
			default:
			}
			env.ResyncRequired = true
			if env.ResyncReason == "" {
				env.ResyncReason = "client_buffer_overflow"
			}
			select {
			case ch <- env:
			case <-subCtx.Done():
				return subCtx.Err()
			default:
			}
			return nil
		}
	}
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
			return pushEv(daemonEventToAppPort(ev))
		})
		if !readySent {
			ready <- mapControlErr(err)
			return
		}
		if err != nil && subCtx.Err() == nil {
			_ = pushEv(appport.EventEnvelope{
				Type:           "events.resync_required",
				ResyncRequired: true,
				ResyncReason:   "stream_error: " + err.Error(),
			})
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
	var exitCode *int
	if ev.ExitCode != nil {
		v := *ev.ExitCode
		exitCode = &v
	}
	return appport.EventEnvelope{
		DaemonID:       ev.DaemonID,
		Seq:            ev.Seq,
		Type:           ev.Type,
		TimestampMs:    ev.TimestampMs,
		WorkspaceID:    ev.WorkspaceID,
		WorkspaceRef:   ev.WorkspaceRef,
		TabID:          ev.TabID,
		PaneID:         ev.PaneID,
		PaneRef:        ev.PaneRef,
		PaneUID:        ev.PaneUID,
		ExitCode:       exitCode,
		Detail:         ev.Detail,
		Text:           ev.Text,
		ResyncRequired: ev.ResyncRequired,
		ResyncReason:   ev.ResyncReason,
	}
}
