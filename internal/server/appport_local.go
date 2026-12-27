package server

import (
	"context"
	"slices"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core"
	"dodo/internal/server/muxrpc"
)

var _ appport.AgentParityPort = (*localAppClient)(nil)

type localAppClient struct {
	m    *core.WorkspaceManager
	disp *ControlDispatcher
}

// NewLocalAppClient returns a purpose-segregated appport.WorkbenchClient backed
// directly in-process by WorkspaceManager through ControlDispatcher, sharing
// identical semantics and error codes with the remote RPC client.
func NewLocalAppClient(m *core.WorkspaceManager) appport.WorkbenchClient {
	var disp *ControlDispatcher
	if m != nil {
		disp = NewControlDispatcher(m)
	}
	ad := &localAppClient{m: m, disp: disp}
	return appport.WorkbenchClient{
		Queries:        ad,
		Layout:         ad,
		Agent:          ad,
		Approvals:      ad,
		Review:         ad,
		Tasks:          ad,
		Terminal:       ad,
		Events:         ad,
		Diagnostics:    ad,
		Restore:        ad,
		Inbox:          ad,
		Groups:         ad,
		GroupMembers:   ad,
		Scripts:        ad,
		Files:          ad,
		Git:            ad,
		Config:         ad,
		TerminalStream: ad,
		AgentStream:    ad,
		Surface:        ad,
	}
}

func (c *localAppClient) requireManager() error {
	if c == nil || c.m == nil || c.disp == nil {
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
	return appport.MapControlError(err, appport.CodeInternal)
}

func mapOrchLocalErr(err error) error {
	return appport.MapControlError(err, appport.CodeInvalidArgument)
}

func (c *localAppClient) AgentSnapshot(ctx context.Context, target string) (appport.AgentTranscriptSnapshot, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.AgentTranscriptSnapshot{}, err
	}
	snap, err := c.disp.AgentTranscriptSnapshot(target)
	if err != nil {
		return appport.AgentTranscriptSnapshot{}, mapControlErr(err)
	}
	return snap, nil
}

func (c *localAppClient) SendPrompt(ctx context.Context, req appport.PromptRequest) error {
	if err := c.requireReady(ctx); err != nil {
		return err
	}
	resp, err := c.disp.PromptPaneDomain(ctx, muxrpc.PromptRequest{
		Target:      req.Target,
		Prompt:      req.Prompt,
		FocusPaths:  append([]string(nil), req.FocusPaths...),
		Attachments: append([]appport.PromptAttachment(nil), req.Attachments...),
		Wait:        req.Wait,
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

func agentOpResultToAppPort(resp muxrpc.AgentOpResult) appport.AgentActionResult {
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

func (c *localAppClient) agentAction(ctx context.Context, req muxrpc.AgentOpRequest) (appport.AgentActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.AgentActionResult{}, err
	}
	resp, err := c.disp.ExecuteAgentOp(ctx, req)
	if err != nil {
		return appport.AgentActionResult{}, mapControlErr(err)
	}
	return agentOpResultToAppPort(resp), nil
}

func (c *localAppClient) CancelAgent(ctx context.Context, target string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, muxrpc.AgentOpRequest{Target: target, Op: "cancel"})
}

func (c *localAppClient) SetAgentMode(ctx context.Context, target, mode string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, muxrpc.AgentOpRequest{Target: target, Op: "mode", Value: mode})
}

func (c *localAppClient) SetAgentModel(ctx context.Context, target, providerID, model string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, muxrpc.AgentOpRequest{Target: target, Op: "model", ProviderID: providerID, Value: model})
}

func (c *localAppClient) QueuePrompt(ctx context.Context, target, prompt string, followUp bool) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, muxrpc.AgentOpRequest{Target: target, Op: "queue", Value: prompt, FollowUp: followUp})
}

func (c *localAppClient) QueuePromptWithFocus(ctx context.Context, target, prompt string, focusPaths []string, followUp bool) (appport.AgentActionResult, error) {
	req := muxrpc.AgentOpRequest{Target: target, Op: "queue", Value: prompt, FollowUp: followUp}
	if len(focusPaths) > 0 {
		req.RunMode = &appport.AgentRunModeRequest{FocusPaths: slices.Clone(focusPaths)}
	}
	return c.agentAction(ctx, req)
}

func (c *localAppClient) TakeDraft(ctx context.Context, target string) (string, error) {
	res, err := c.agentAction(ctx, muxrpc.AgentOpRequest{Target: target, Op: "take_draft"})
	if err != nil {
		return "", err
	}
	return res.Message, nil
}

func (c *localAppClient) SetThinkingDisplay(ctx context.Context, target, mode string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, muxrpc.AgentOpRequest{Target: target, Op: "thinking_display", Value: mode})
}

func (c *localAppClient) ToggleLatestThinking(ctx context.Context, target string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, muxrpc.AgentOpRequest{Target: target, Op: "toggle_latest_thinking"})
}

func (c *localAppClient) ClearAgent(ctx context.Context, target string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, muxrpc.AgentOpRequest{Target: target, Op: "clear"})
}

func (c *localAppClient) CompactAgent(ctx context.Context, target, focus string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, muxrpc.AgentOpRequest{Target: target, Op: "compact", Value: focus})
}

func (c *localAppClient) ListRewindPoints(ctx context.Context, target string) ([]appport.RewindPointInfo, error) {
	if err := c.requireReady(ctx); err != nil {
		return nil, err
	}
	resp, err := c.disp.ExecuteAgentOp(ctx, muxrpc.AgentOpRequest{Target: target, Op: "list_rewinds"})
	if err != nil {
		return nil, mapControlErr(err)
	}
	if resp.RewindPoints == nil {
		return []appport.RewindPointInfo{}, nil
	}
	return resp.RewindPoints, nil
}

func (c *localAppClient) RewindAgent(ctx context.Context, target, checkpointID string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, muxrpc.AgentOpRequest{Target: target, Op: "rewind", Value: checkpointID})
}

func (c *localAppClient) ListAgentSessions(ctx context.Context, target string) ([]appport.AgentSessionSummary, error) {
	if err := c.requireReady(ctx); err != nil {
		return nil, err
	}
	resp, err := c.disp.ExecuteAgentOp(ctx, muxrpc.AgentOpRequest{Target: target, Op: "list_sessions"})
	if err != nil {
		return nil, mapControlErr(err)
	}
	if resp.Sessions == nil {
		return []appport.AgentSessionSummary{}, nil
	}
	return resp.Sessions, nil
}

func (c *localAppClient) ResumeAgentSession(ctx context.Context, target, sessionID string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, muxrpc.AgentOpRequest{Target: target, Op: "resume", Value: sessionID})
}

func (c *localAppClient) AgentCapabilities(ctx context.Context, target string) (appport.AgentCapabilities, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.AgentCapabilities{}, err
	}
	resp, err := c.disp.ExecuteAgentOp(ctx, muxrpc.AgentOpRequest{Target: target, Op: "capabilities"})
	if err != nil {
		return appport.AgentCapabilities{}, mapControlErr(err)
	}
	if resp.Capabilities == nil {
		return appport.AgentCapabilities{}, nil
	}
	return *resp.Capabilities, nil
}

func (c *localAppClient) ListPermissions(ctx context.Context, target string) ([]appport.PermissionItem, error) {
	if err := c.requireReady(ctx); err != nil {
		return nil, err
	}
	perms, err := c.disp.ListPermissions(target)
	if err != nil {
		return nil, mapControlErr(err)
	}
	if perms == nil {
		return []appport.PermissionItem{}, nil
	}
	return perms, nil
}

func (c *localAppClient) ResolvePermission(ctx context.Context, dec appport.ApprovalDecision) (appport.ApprovalResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.ApprovalResult{}, err
	}
	clientID := strings.TrimSpace(dec.ClientID)
	if clientID == "" {
		clientID = "local-client"
	}
	res, err := c.disp.ResolveApproval(appport.ApprovalDecision{
		Target:       dec.Target,
		PermissionID: dec.PermissionID,
		Decision:     dec.Decision,
		ClientID:     clientID,
	})
	if err != nil {
		return appport.ApprovalResult{}, mapControlErr(err)
	}
	if res.AlreadyResolved {
		msg := "permission already resolved"
		if res.ResolvedBy != "" {
			msg += " by " + res.ResolvedBy
		}
		return res, appport.NewError(appport.CodeAlreadyResolved, msg)
	}
	return res, nil
}

func (c *localAppClient) SubscribeEvents(ctx context.Context, req appport.SubscribeRequest) (<-chan appport.EventEnvelope, func(), error) {
	if err := c.requireManager(); err != nil {
		return nil, func() {}, err
	}
	return c.subscribeStream(ctx, muxrpc.SubscribeRequest{
		Kind:             "events",
		Target:           req.Target,
		Types:            req.Types,
		SinceSeq:         req.SinceSeq,
		ExpectedDaemonID: req.ExpectedDaemonID,
		Replay:           req.Replay || req.SinceSeq > 0,
	})
}

func (c *localAppClient) subscribeStream(ctx context.Context, subReq muxrpc.SubscribeRequest) (<-chan appport.EventEnvelope, func(), error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if err := ctx.Err(); err != nil {
		return nil, func() {}, mapControlErr(err)
	}
	subCtx, cancel := context.WithCancel(ctx)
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
		err := c.disp.SubscribeStream(subCtx, 0, subReq, func() error {
			if !readySent {
				readySent = true
				ready <- nil
			}
			return nil
		}, func(ev muxrpc.StreamEvent) error {
			if !readySent {
				readySent = true
				ready <- nil
			}
			return pushEv(streamEventToAppPort(ev))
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

func streamEventToAppPort(ev muxrpc.StreamEvent) appport.EventEnvelope {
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
		InboxFrom:      ev.InboxFrom,
		InboxTo:        ev.InboxTo,
		InboxKind:      ev.InboxKind,
		InboxRecipient: ev.InboxRecipient,
		InboxRef:       ev.InboxRef,
		InboxID:        ev.InboxID,
		GroupID:        ev.GroupID,
		GroupAlias:     ev.GroupAlias,
		ResyncRequired: ev.ResyncRequired,
		ResyncReason:   ev.ResyncReason,
	}
}
