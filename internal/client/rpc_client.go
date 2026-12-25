package client

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"sync"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

// Options configures a remote RPC client talking to dodo-server / dodo daemon.
type Options struct {
	ClientID string
	// Control optionally overrides the underlying daemon.Control transport
	// (used by CLI DI tests and custom transports).
	Control func(ctx context.Context, sockPath, action string, req, resp any) error
	// Subscribe optionally overrides the underlying daemon.SubscribeWithReady
	// streaming transport (used by CLI DI tests and custom transports).
	Subscribe func(ctx context.Context, sockPath string, req daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error
}

// RPCClient implements every purpose-segregated appport interface over the
// daemon control & event transport without importing internal/core,
// internal/agent, internal/orchestration, SQLite, or internal/tui.
type RPCClient struct {
	endpoint    string
	clientID    string
	controlFn   func(ctx context.Context, sockPath, action string, req, resp any) error
	subscribeFn func(ctx context.Context, sockPath string, req daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error
}

// NewRPCClient constructs a remote WorkbenchClient bound to endpoint (Unix
// domain socket, Windows Named Pipe, or ssh:// endpoint).
func NewRPCClient(endpoint string, opts Options) appport.WorkbenchClient {
	id := strings.TrimSpace(opts.ClientID)
	if id == "" {
		id = "remote-client"
	}
	c := &RPCClient{
		endpoint:    strings.TrimSpace(endpoint),
		clientID:    id,
		controlFn:   opts.Control,
		subscribeFn: opts.Subscribe,
	}
	return appport.WorkbenchClient{
		Queries:      c,
		Layout:       c,
		Agent:        c,
		Approvals:    c,
		Review:       c,
		Tasks:        c,
		Terminal:     c,
		Events:       c,
		Diagnostics:  c,
		Restore:      c,
		Inbox:        c,
		Groups:       c,
		GroupMembers: c,
		Scripts:      c,
		Files:        c,
		Git:          c,
		Config:       c,
	}
}

func (c *RPCClient) control(ctx context.Context, action string, req, resp any) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	if c.controlFn != nil {
		return c.controlFn(ctx, c.endpoint, action, req, resp)
	}
	return daemon.Control(ctx, c.endpoint, action, req, resp)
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
	return appport.WrapError(appport.CodeUnavailable, err.Error(), err)
}

func (c *RPCClient) AgentSnapshot(ctx context.Context, target string) (appport.AgentTranscriptSnapshot, error) {
	var resp daemon.MuxAgentSnapshotResponse
	if err := c.control(ctx, daemon.ActionMuxAgentSnapshot, daemon.MuxAgentSnapshotRequest{Target: target}, &resp); err != nil {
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
	var resp daemon.MuxPromptResponse
	if err := c.control(ctx, daemon.ActionMuxPrompt, daemon.MuxPromptRequest{
		Target:     req.Target,
		Prompt:     req.Prompt,
		FocusPaths: append([]string(nil), req.FocusPaths...),
		Wait:       req.Wait,
	}, &resp); err != nil {
		return mapRPCErr(err)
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

func toAgentActionResult(resp daemon.MuxAgentResponse) appport.AgentActionResult {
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

func (c *RPCClient) agentAction(ctx context.Context, req daemon.MuxAgentRequest) (appport.AgentActionResult, error) {
	var resp daemon.MuxAgentResponse
	if err := c.control(ctx, daemon.ActionMuxAgent, req, &resp); err != nil {
		return appport.AgentActionResult{}, mapRPCErr(err)
	}
	return toAgentActionResult(resp), nil
}

func (c *RPCClient) CancelAgent(ctx context.Context, target string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "cancel"})
}

func (c *RPCClient) SetAgentMode(ctx context.Context, target, mode string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "mode", Value: mode})
}

func (c *RPCClient) SetAgentModel(ctx context.Context, target, providerID, model string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "model", ProviderID: providerID, Value: model})
}

func (c *RPCClient) QueuePrompt(ctx context.Context, target, prompt string, followUp bool) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "queue", Value: prompt, FollowUp: followUp})
}

func (c *RPCClient) ClearAgent(ctx context.Context, target string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "clear"})
}

func (c *RPCClient) CompactAgent(ctx context.Context, target, focus string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "compact", Value: focus})
}

func (c *RPCClient) ListRewindPoints(ctx context.Context, target string) ([]appport.RewindPointInfo, error) {
	var resp daemon.MuxAgentResponse
	if err := c.control(ctx, daemon.ActionMuxAgent, daemon.MuxAgentRequest{Target: target, Op: "list_rewinds"}, &resp); err != nil {
		return nil, mapRPCErr(err)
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

func (c *RPCClient) RewindAgent(ctx context.Context, target, checkpointID string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "rewind", Value: checkpointID})
}

func (c *RPCClient) ListAgentSessions(ctx context.Context, target string) ([]appport.AgentSessionSummary, error) {
	var resp daemon.MuxAgentResponse
	if err := c.control(ctx, daemon.ActionMuxAgent, daemon.MuxAgentRequest{Target: target, Op: "list_sessions"}, &resp); err != nil {
		return nil, mapRPCErr(err)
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

func (c *RPCClient) ResumeAgentSession(ctx context.Context, target, sessionID string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "resume", Value: sessionID})
}

func (c *RPCClient) AgentCapabilities(ctx context.Context, target string) (appport.AgentCapabilities, error) {
	var resp daemon.MuxAgentResponse
	if err := c.control(ctx, daemon.ActionMuxAgent, daemon.MuxAgentRequest{Target: target, Op: "capabilities"}, &resp); err != nil {
		return appport.AgentCapabilities{}, mapRPCErr(err)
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

func (c *RPCClient) ListPermissions(ctx context.Context, target string) ([]appport.PermissionItem, error) {
	var resp daemon.MuxPermissionsResponse
	if err := c.control(ctx, daemon.ActionMuxPermissions, daemon.MuxPermissionsRequest{Target: target}, &resp); err != nil {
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
	if err := c.control(ctx, daemon.ActionMuxApprove, daemon.MuxApproveRequest{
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
		msg := "permission already resolved"
		if resp.ResolvedBy != "" {
			msg += " by " + resp.ResolvedBy
		}
		return res, appport.NewError(appport.CodeAlreadyResolved, msg)
	}
	return res, nil
}

func (c *RPCClient) SubscribeEvents(ctx context.Context, req appport.SubscribeRequest) (<-chan appport.EventEnvelope, func(), error) {
	return c.subscribeStream(ctx, daemon.MuxSubscribeRequest{
		Kind:             "events",
		Target:           req.Target,
		Types:            req.Types,
		SinceSeq:         req.SinceSeq,
		ExpectedDaemonID: req.ExpectedDaemonID,
		Replay:           req.Replay || req.SinceSeq > 0,
	})
}

func (c *RPCClient) subscribeStream(ctx context.Context, subReq daemon.MuxSubscribeRequest) (<-chan appport.EventEnvelope, func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, func() {}, mapRPCErr(err)
	}
	subCtx, cancel := context.WithCancel(ctx)
	ch := make(chan appport.EventEnvelope, 128)
	ready := make(chan error, 1)
	pushEv := func(env appport.EventEnvelope) error {
		select {
		case ch <- env:
			return nil
		case <-subCtx.Done():
			return subCtx.Err()
		default:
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
		subFn := c.subscribeFn
		if subFn == nil {
			subFn = daemon.SubscribeWithReady
		}
		var readyOnce sync.Once
		signalReady := func(err error) bool {
			sent := false
			readyOnce.Do(func() {
				sent = true
				ready <- err
			})
			return sent
		}
		err := subFn(subCtx, c.endpoint, subReq, func() {
			signalReady(nil)
		}, func(raw json.RawMessage) error {
			var ev daemon.MuxEvent
			if json.Unmarshal(raw, &ev) != nil {
				return nil
			}
			var exitCode *int
			if ev.ExitCode != nil {
				v := *ev.ExitCode
				exitCode = &v
			}
			return pushEv(appport.EventEnvelope{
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
			})
		})
		if signalReady(mapRPCErr(err)) {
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
