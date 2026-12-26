package client

import (
	"context"
	"encoding/json"
	"strings"
	"sync"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

// Options configures a remote RPC client talking to dodo-server / dodo daemon.
type Options struct {
	ClientID string
	// Root and ConfigPath allow rediscovering a restarted local daemon socket
	// for the same project root when dodo mux restart replaces the daemon ID.
	Root       string
	ConfigPath string
	// ResolveEndpoint optionally overrides daemon socket rediscovery.
	ResolveEndpoint func(ctx context.Context) (string, error)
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
	mu              sync.RWMutex
	endpoint        string
	clientID        string
	root            string
	configPath      string
	resolveEndpoint func(ctx context.Context) (string, error)
	controlFn       func(ctx context.Context, sockPath, action string, req, resp any) error
	subscribeFn     func(ctx context.Context, sockPath string, req daemon.MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error
}

// NewRPCClient constructs a remote WorkbenchClient bound to endpoint (Unix
// domain socket, Windows Named Pipe, or ssh:// endpoint).
func NewRPCClient(endpoint string, opts Options) appport.WorkbenchClient {
	id := strings.TrimSpace(opts.ClientID)
	if id == "" {
		id = "remote-client"
	}
	c := &RPCClient{
		endpoint:        strings.TrimSpace(endpoint),
		clientID:        id,
		root:            strings.TrimSpace(opts.Root),
		configPath:      strings.TrimSpace(opts.ConfigPath),
		resolveEndpoint: opts.ResolveEndpoint,
		controlFn:       opts.Control,
		subscribeFn:     opts.Subscribe,
	}
	return appport.WorkbenchClient{
		Queries:        c,
		Layout:         c,
		Agent:          c,
		Approvals:      c,
		Review:         c,
		Tasks:          c,
		Terminal:       c,
		Events:         c,
		Diagnostics:    c,
		Restore:        c,
		Inbox:          c,
		Groups:         c,
		GroupMembers:   c,
		Scripts:        c,
		Files:          c,
		Git:            c,
		Config:         c,
		TerminalStream: c,
		AgentStream:    c,
		Surface:        c,
	}
}

func (c *RPCClient) currentEndpoint() string {
	c.mu.RLock()
	ep := c.endpoint
	c.mu.RUnlock()
	return ep
}

// CurrentEndpoint returns the socket currently used by the workbench, including
// a replacement selected after daemon restart. Other transports use fallback.
func CurrentEndpoint(wb appport.WorkbenchClient, fallback string) string {
	if c, ok := wb.Queries.(*RPCClient); ok && c != nil {
		return c.currentEndpoint()
	}
	return fallback
}

// The initial target may be a subdirectory served by an ancestor daemon.
// Pin its real root so a new, more specific daemon cannot take over on restart.
func (c *RPCClient) rememberRoot(root string) {
	if root == "" {
		return
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.root != "" && c.root != root && daemon.IsPathWithin(root, c.root) {
		c.root = root
	}
}

func (c *RPCClient) rediscoverEndpoint(ctx context.Context, failed string) bool {
	if c == nil {
		return false
	}
	c.mu.RLock()
	cur, root := c.endpoint, c.root
	c.mu.RUnlock()
	if cur != failed {
		return true
	}
	var next string
	if c.resolveEndpoint != nil {
		resolved, err := c.resolveEndpoint(ctx)
		if err != nil {
			return false
		}
		next = strings.TrimSpace(resolved)
	} else if root != "" && !strings.HasPrefix(cur, "ssh://") {
		dir, err := daemon.RuntimeDir(c.configPath)
		if err != nil {
			return false
		}
		list, err := daemon.ListInDir(dir)
		if err != nil {
			return false
		}
		match, ok := daemon.FindBestMatch(list, root)
		if ok && match.SocketPath != "" && daemon.CanonicalPath(match.Root) == daemon.CanonicalPath(root) {
			next = strings.TrimSpace(match.SocketPath)
		}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.endpoint != failed {
		return true
	}
	if next == "" || next == cur || c.root != root {
		return false
	}
	c.endpoint = next
	return true
}

func (c *RPCClient) control(ctx context.Context, action string, req, resp any) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	call := func(ep string) error {
		if c.controlFn != nil {
			return c.controlFn(ctx, ep, action, req, resp)
		}
		return daemon.Control(ctx, ep, action, req, resp)
	}
	ep := c.currentEndpoint()
	err := call(ep)
	if err != nil && appport.IsCode(mapRPCErr(err), appport.CodeUnavailable) && c.rediscoverEndpoint(ctx, ep) {
		// A lost response does not imply the daemon failed to apply the
		// request. Only replay the read-only workspace refresh.
		if action == daemon.ActionMuxList {
			return call(c.currentEndpoint())
		}
	}
	return err
}

func (c *RPCClient) subscribe(
	ctx context.Context,
	req daemon.MuxSubscribeRequest,
	onReady func(),
	onEvent func(json.RawMessage) error,
) error {
	if ctx != nil && ctx.Err() != nil {
		return ctx.Err()
	}
	ep := c.currentEndpoint()
	var err error
	if c.subscribeFn != nil {
		err = c.subscribeFn(ctx, ep, req, onReady, onEvent)
	} else {
		err = daemon.SubscribeWithReady(ctx, ep, req, onReady, onEvent)
	}
	if err != nil && appport.IsCode(mapRPCErr(err), appport.CodeUnavailable) && c.rediscoverEndpoint(ctx, ep) {
		ep = c.currentEndpoint()
		if c.subscribeFn != nil {
			return c.subscribeFn(ctx, ep, req, onReady, onEvent)
		}
		return daemon.SubscribeWithReady(ctx, ep, req, onReady, onEvent)
	}
	return err
}

func mapRPCErr(err error) error {
	return appport.MapControlError(err, appport.CodeUnavailable)
}

func (c *RPCClient) AgentSnapshot(ctx context.Context, target string) (appport.AgentTranscriptSnapshot, error) {
	var resp daemon.MuxAgentSnapshotResponse
	if err := c.control(ctx, daemon.ActionMuxAgentSnapshot, daemon.MuxAgentSnapshotRequest{Target: target}, &resp); err != nil {
		return appport.AgentTranscriptSnapshot{}, mapRPCErr(err)
	}
	if resp.Items == nil {
		resp.Items = []appport.TranscriptItem{}
	}
	resp.Permissions = normalizePermissionItems(resp.Permissions)
	return resp, nil
}

func (c *RPCClient) SendPrompt(ctx context.Context, req appport.PromptRequest) error {
	var resp daemon.MuxPromptResponse
	if err := c.control(ctx, daemon.ActionMuxPrompt, daemon.MuxPromptRequest{
		Target:      req.Target,
		Prompt:      req.Prompt,
		FocusPaths:  append([]string(nil), req.FocusPaths...),
		Attachments: append([]appport.PromptAttachment(nil), req.Attachments...),
		Wait:        req.Wait,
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
	if resp.RewindPoints == nil {
		return []appport.RewindPointInfo{}, nil
	}
	return resp.RewindPoints, nil
}

func (c *RPCClient) RewindAgent(ctx context.Context, target, checkpointID string) (appport.AgentActionResult, error) {
	return c.agentAction(ctx, daemon.MuxAgentRequest{Target: target, Op: "rewind", Value: checkpointID})
}

func (c *RPCClient) ListAgentSessions(ctx context.Context, target string) ([]appport.AgentSessionSummary, error) {
	var resp daemon.MuxAgentResponse
	if err := c.control(ctx, daemon.ActionMuxAgent, daemon.MuxAgentRequest{Target: target, Op: "list_sessions"}, &resp); err != nil {
		return nil, mapRPCErr(err)
	}
	if resp.Sessions == nil {
		return []appport.AgentSessionSummary{}, nil
	}
	return resp.Sessions, nil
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
	return *resp.Capabilities, nil
}

func (c *RPCClient) ListPermissions(ctx context.Context, target string) ([]appport.PermissionItem, error) {
	var resp daemon.MuxPermissionsResponse
	if err := c.control(ctx, daemon.ActionMuxPermissions, daemon.MuxPermissionsRequest{Target: target}, &resp); err != nil {
		return nil, mapRPCErr(err)
	}
	return normalizePermissionItems(resp.Permissions), nil
}

func (c *RPCClient) ResolvePermission(ctx context.Context, dec appport.ApprovalDecision) (appport.ApprovalResult, error) {
	if strings.TrimSpace(dec.ClientID) == "" {
		dec.ClientID = c.clientID
	}
	var resp daemon.MuxApproveResponse
	if err := c.control(ctx, daemon.ActionMuxApprove, dec, &resp); err != nil {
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
				env.ResyncReason = appport.ResyncReasonBufferOverflow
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
		var readyOnce sync.Once
		signalReady := func(err error) bool {
			sent := false
			readyOnce.Do(func() {
				sent = true
				ready <- err
			})
			return sent
		}
		err := c.subscribe(subCtx, subReq, func() {
			signalReady(nil)
		}, func(raw json.RawMessage) error {
			signalReady(nil)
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
			})
		})
		if signalReady(mapRPCErr(err)) {
			return
		}
		if err != nil && subCtx.Err() == nil {
			_ = pushEv(appport.EventEnvelope{
				Type:           appport.EventTypeResyncRequired,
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

func normalizePermissionItems(perms []appport.PermissionItem) []appport.PermissionItem {
	if perms == nil {
		return []appport.PermissionItem{}
	}
	for i := range perms {
		if perms[i].Options == nil {
			perms[i].Options = []appport.PermissionOption{}
		}
	}
	return perms
}
