package client

import (
	"context"
	"encoding/json"
	"errors"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

func toAppPortInboxMsg(m daemon.MuxInboxMessage) appport.InboxMessage {
	return appport.InboxMessage{
		ID:               m.ID,
		Code:             m.Code,
		Timestamp:        m.Timestamp,
		WorkspaceID:      m.WorkspaceID,
		Workspace:        m.Workspace,
		PaneID:           m.PaneID,
		PaneRef:          m.PaneRef,
		PaneTag:          m.PaneTag,
		ReplyTo:          m.ReplyTo,
		ReplyToCode:      m.ReplyToCode,
		Supersedes:       m.Supersedes,
		SupersedesCode:   m.SupersedesCode,
		SupersededBy:     m.SupersededBy,
		SupersededByCode: m.SupersededByCode,
		From:             m.From,
		To:               m.To,
		Kind:             m.Kind,
		Event:            m.Event,
		Title:            m.Title,
		Body:             m.Body,
		FilePath:         m.FilePath,
		RecipientName:    m.RecipientName,
		RecipientRef:     m.RecipientRef,
		Expired:          m.Expired,
		ExpiredReason:    m.ExpiredReason,
		ReadBy:           m.ReadBy,
	}
}

func toAppPortInboxDelivery(d *daemon.MuxInboxDeliveryRecord) *appport.InboxDeliveryRecord {
	if d == nil {
		return nil
	}
	return &appport.InboxDeliveryRecord{
		MessageID: d.MessageID,
		DisplayID: d.DisplayID,
		State:     d.State,
		RunID:     d.RunID,
		Target:    d.Target,
		Kind:      d.Kind,
		LastError: d.LastError,
		Attempts:  d.Attempts,
		UpdatedAt: d.UpdatedAt,
	}
}

func (c *RPCClient) ListInbox(ctx context.Context, req appport.InboxListRequest) (appport.InboxListResult, error) {
	var resp daemon.MuxInboxResponse
	if err := c.control(ctx, daemon.ActionMuxInbox, daemon.MuxInboxRequest{
		Action:            "list",
		Target:            req.Target,
		WorkspaceID:       req.WorkspaceID,
		AllWorkspaces:     req.AllWorkspaces,
		From:              req.From,
		To:                req.To,
		DirectOnly:        req.DirectOnly,
		Kind:              req.Kind,
		Reader:            req.Reader,
		UnreadOnly:        req.UnreadOnly,
		IncludeSuperseded: req.IncludeSuperseded,
		SinceID:           req.SinceID,
		SinceRef:          req.SinceRef,
		Limit:             req.Limit,
	}, &resp); err != nil {
		return appport.InboxListResult{}, mapRPCErr(err)
	}
	msgs := make([]appport.InboxMessage, 0, len(resp.Messages))
	for _, m := range resp.Messages {
		msgs = append(msgs, toAppPortInboxMsg(m))
	}
	return appport.InboxListResult{
		Path:      resp.Path,
		Messages:  msgs,
		Total:     resp.Total,
		Truncated: resp.Truncated,
		Unread:    resp.Unread,
	}, nil
}

func (c *RPCClient) GetInboxMessage(ctx context.Context, id uint64, ref string) (appport.InboxMessageResult, error) {
	var resp daemon.MuxInboxResponse
	if err := c.control(ctx, daemon.ActionMuxInbox, daemon.MuxInboxRequest{
		Action:     "get",
		MessageID:  id,
		MessageRef: ref,
	}, &resp); err != nil {
		return appport.InboxMessageResult{}, mapRPCErr(err)
	}
	var msg *appport.InboxMessage
	if resp.Message != nil {
		m := toAppPortInboxMsg(*resp.Message)
		msg = &m
	}
	return appport.InboxMessageResult{
		Path:     resp.Path,
		Message:  msg,
		Delivery: toAppPortInboxDelivery(resp.Delivery),
		Warning:  resp.Warning,
	}, nil
}

func (c *RPCClient) SendInboxMessage(ctx context.Context, req appport.InboxSendRequest) (appport.InboxMessageResult, error) {
	var resp daemon.MuxInboxResponse
	if err := c.control(ctx, daemon.ActionMuxInbox, daemon.MuxInboxRequest{
		Action:        "send",
		SenderPane:    req.SenderPane,
		Target:        req.Target,
		WorkspaceID:   req.WorkspaceID,
		From:          req.From,
		To:            req.To,
		Kind:          req.Kind,
		Event:         req.Event,
		Title:         req.Title,
		Body:          req.Body,
		FilePath:      req.FilePath,
		ReplyTo:       req.ReplyTo,
		ReplyToRef:    req.ReplyToRef,
		Supersedes:    req.Supersedes,
		SupersedesRef: req.SupersedesRef,
	}, &resp); err != nil {
		return appport.InboxMessageResult{}, mapRPCErr(err)
	}
	var msg *appport.InboxMessage
	if resp.Message != nil {
		m := toAppPortInboxMsg(*resp.Message)
		msg = &m
	}
	return appport.InboxMessageResult{
		Path:     resp.Path,
		Message:  msg,
		Delivery: toAppPortInboxDelivery(resp.Delivery),
		Warning:  resp.Warning,
	}, nil
}

func (c *RPCClient) AckInbox(ctx context.Context, req appport.InboxAckRequest) (appport.InboxMutationResult, error) {
	action := "ack"
	if req.Unread {
		action = "unack"
	}
	var resp daemon.MuxInboxResponse
	if err := c.control(ctx, daemon.ActionMuxInbox, daemon.MuxInboxRequest{
		Action:      action,
		AllMessages: req.AllMessages,
		SenderPane:  req.SenderPane,
		Target:      req.Target,
		WorkspaceID: req.WorkspaceID,
		Reader:      req.Reader,
		UpToID:      req.UpToID,
		UpToRef:     req.UpToRef,
		IDs:         append([]uint64(nil), req.IDs...),
		MessageRefs: append([]string(nil), req.MessageRefs...),
	}, &resp); err != nil {
		return appport.InboxMutationResult{}, mapRPCErr(err)
	}
	return appport.InboxMutationResult{
		Path:     resp.Path,
		Identity: resp.Identity,
		Affected: resp.Affected,
		Unread:   resp.Unread,
		Skipped:  append([]string(nil), resp.Skipped...),
	}, nil
}

func (c *RPCClient) DeleteInbox(ctx context.Context, req appport.InboxDeleteRequest) (appport.InboxMutationResult, error) {
	var resp daemon.MuxInboxResponse
	if err := c.control(ctx, daemon.ActionMuxInbox, daemon.MuxInboxRequest{
		Action:      "delete",
		SkipInvalid: req.SkipInvalid,
		IDs:         append([]uint64(nil), req.IDs...),
		MessageRefs: append([]string(nil), req.MessageRefs...),
	}, &resp); err != nil {
		return appport.InboxMutationResult{}, mapRPCErr(err)
	}
	return appport.InboxMutationResult{
		Path:     resp.Path,
		Affected: resp.Affected,
		Skipped:  append([]string(nil), resp.Skipped...),
	}, nil
}

func (c *RPCClient) ClearInbox(ctx context.Context, workspaceID int, allWorkspaces bool) (appport.InboxMutationResult, error) {
	var resp daemon.MuxInboxResponse
	if err := c.control(ctx, daemon.ActionMuxInbox, daemon.MuxInboxRequest{
		Action:        "clear",
		WorkspaceID:   workspaceID,
		AllWorkspaces: allWorkspaces,
	}, &resp); err != nil {
		return appport.InboxMutationResult{}, mapRPCErr(err)
	}
	return appport.InboxMutationResult{Path: resp.Path, Affected: resp.Affected}, nil
}

func (c *RPCClient) InboxPath(ctx context.Context) (string, error) {
	var resp daemon.MuxInboxResponse
	if err := c.control(ctx, daemon.ActionMuxInbox, daemon.MuxInboxRequest{Action: "path"}, &resp); err != nil {
		return "", mapRPCErr(err)
	}
	return resp.Path, nil
}

func (c *RPCClient) InboxDelivery(ctx context.Context, id uint64, ref string) (appport.InboxDeliveryResult, error) {
	return c.inboxDeliveryAction(ctx, "delivery", id, ref)
}

func (c *RPCClient) RetryInboxSchedule(ctx context.Context, id uint64, ref string) (appport.InboxDeliveryResult, error) {
	return c.inboxDeliveryAction(ctx, "retry_schedule", id, ref)
}

func (c *RPCClient) CompleteInboxDelivery(ctx context.Context, id uint64, ref string) (appport.InboxDeliveryResult, error) {
	return c.inboxDeliveryAction(ctx, "complete", id, ref)
}

func (c *RPCClient) inboxDeliveryAction(ctx context.Context, action string, id uint64, ref string) (appport.InboxDeliveryResult, error) {
	var resp daemon.MuxInboxResponse
	if err := c.control(ctx, daemon.ActionMuxInbox, daemon.MuxInboxRequest{
		Action:     action,
		MessageID:  id,
		MessageRef: ref,
	}, &resp); err != nil {
		var ce *daemon.ControlError
		if errors.As(err, &ce) && ce != nil && len(ce.Payload) > 0 {
			var errResp daemon.MuxInboxResponse
			if json.Unmarshal(ce.Payload, &errResp) == nil {
				return appport.InboxDeliveryResult{
					Path:     errResp.Path,
					Delivery: toAppPortInboxDelivery(errResp.Delivery),
				}, mapRPCErr(err)
			}
		}
		return appport.InboxDeliveryResult{Path: resp.Path, Delivery: toAppPortInboxDelivery(resp.Delivery)}, mapRPCErr(err)
	}
	return appport.InboxDeliveryResult{
		Path:     resp.Path,
		Delivery: toAppPortInboxDelivery(resp.Delivery),
		Affected: resp.Affected,
	}, nil
}

func (c *RPCClient) PendingInboxRetries(ctx context.Context) (appport.InboxPendingRetriesResult, error) {
	var resp daemon.MuxInboxResponse
	if err := c.control(ctx, daemon.ActionMuxInbox, daemon.MuxInboxRequest{Action: "pending_retries"}, &resp); err != nil {
		return appport.InboxPendingRetriesResult{}, mapRPCErr(err)
	}
	out := make([]appport.InboxDeliveryRecord, 0, len(resp.Deliveries))
	for i := range resp.Deliveries {
		out = append(out, *toAppPortInboxDelivery(&resp.Deliveries[i]))
	}
	return appport.InboxPendingRetriesResult{Path: resp.Path, Deliveries: out}, nil
}

// --- GroupPort (pure JSON wire DTOs; zero internal/group or SQLite imports) ---

type rpcGroupRequest struct {
	Op              string   `json:"op"`
	Group           string   `json:"group,omitempty"`
	Name            string   `json:"name,omitempty"`
	Topic           string   `json:"topic,omitempty"`
	WorkspaceID     int      `json:"workspaceId,omitempty"`
	IncludeArchived bool     `json:"includeArchived,omitempty"`
	Body            string   `json:"body,omitempty"`
	ReplyTo         string   `json:"replyTo,omitempty"`
	Targets         []string `json:"targets,omitempty"`
	Discuss         bool     `json:"discuss,omitempty"`
	Limit           int      `json:"limit,omitempty"`
}

type rpcGroupResponse struct {
	OK              bool                          `json:"ok"`
	Group           *appport.GroupSummary         `json:"group,omitempty"`
	Groups          []appport.GroupSummary        `json:"groups,omitempty"`
	Members         []appport.GroupMemberSummary  `json:"members,omitempty"`
	Message         *appport.GroupMessageSummary  `json:"message,omitempty"`
	Messages        []appport.GroupMessageSummary `json:"messages,omitempty"`
	HasMore         bool                          `json:"hasMore,omitempty"`
	Warning         string                        `json:"warning,omitempty"`
	UnknownMentions []string                      `json:"unknownMentions,omitempty"`
	Cancelled       int                           `json:"cancelled,omitempty"`
	ResetMembers    int                           `json:"resetMembers,omitempty"`
}

func (c *RPCClient) ListGroups(ctx context.Context, includeArchived bool) (appport.GroupListResult, error) {
	var resp rpcGroupResponse
	if err := c.control(ctx, daemon.ActionMuxGroup, rpcGroupRequest{Op: "group.list", IncludeArchived: includeArchived}, &resp); err != nil {
		return appport.GroupListResult{}, mapRPCErr(err)
	}
	groups := resp.Groups
	if groups == nil {
		groups = []appport.GroupSummary{}
	}
	return appport.GroupListResult{Groups: groups}, nil
}

func (c *RPCClient) GetGroup(ctx context.Context, groupRef string, limit int) (appport.GroupDetailResult, error) {
	var showResp rpcGroupResponse
	if err := c.control(ctx, daemon.ActionMuxGroup, rpcGroupRequest{Op: "group.show", Group: groupRef}, &showResp); err != nil {
		return appport.GroupDetailResult{}, mapRPCErr(err)
	}
	var out appport.GroupDetailResult
	if showResp.Group != nil {
		out.Group = *showResp.Group
	}
	out.Members = showResp.Members
	if limit <= 0 {
		limit = 50
	}
	histTarget := groupRef
	if out.Group.ID != "" {
		histTarget = out.Group.ID
	}
	var readResp rpcGroupResponse
	if err := c.control(ctx, daemon.ActionMuxGroup, rpcGroupRequest{Op: "group.history", Group: histTarget, Limit: limit}, &readResp); err != nil {
		return appport.GroupDetailResult{}, mapRPCErr(err)
	}
	out.HasMore = readResp.HasMore
	out.Messages = readResp.Messages
	return out, nil
}

func (c *RPCClient) CreateGroup(ctx context.Context, req appport.GroupCreateRequest) (appport.GroupSummary, error) {
	var resp rpcGroupResponse
	if err := c.control(ctx, daemon.ActionMuxGroup, rpcGroupRequest{
		Op:          "group.create",
		Name:        req.Name,
		Topic:       req.Topic,
		WorkspaceID: req.WorkspaceID,
	}, &resp); err != nil {
		return appport.GroupSummary{}, mapRPCErr(err)
	}
	if resp.Group == nil {
		return appport.GroupSummary{}, nil
	}
	return *resp.Group, nil
}

func (c *RPCClient) PostGroupMessage(ctx context.Context, req appport.GroupPostRequest) (appport.GroupPostResult, error) {
	var resp rpcGroupResponse
	if err := c.control(ctx, daemon.ActionMuxGroup, rpcGroupRequest{
		Op:      "group.send",
		Group:   req.Group,
		Body:    req.Body,
		ReplyTo: req.ReplyTo,
		Targets: append([]string(nil), req.Targets...),
		Discuss: req.Discuss,
	}, &resp); err != nil {
		return appport.GroupPostResult{}, mapRPCErr(err)
	}
	return appport.GroupPostResult{
		Message:         resp.Message,
		Warning:         resp.Warning,
		UnknownMentions: resp.UnknownMentions,
	}, nil
}

func (c *RPCClient) StopGroup(ctx context.Context, groupRef string) (int, error) {
	var resp rpcGroupResponse
	if err := c.control(ctx, daemon.ActionMuxGroup, rpcGroupRequest{Op: "group.stop", Group: groupRef}, &resp); err != nil {
		return 0, mapRPCErr(err)
	}
	return resp.Cancelled, nil
}

func (c *RPCClient) ClearGroup(ctx context.Context, groupRef string) (int, error) {
	var resp rpcGroupResponse
	if err := c.control(ctx, daemon.ActionMuxGroup, rpcGroupRequest{Op: "group.clear", Group: groupRef}, &resp); err != nil {
		return 0, mapRPCErr(err)
	}
	return resp.ResetMembers, nil
}

// --- ScriptsPort ---

func toAppPortScript(s daemon.MuxScriptInfo) appport.ScriptInfo {
	return appport.ScriptInfo{
		Name:        s.Name,
		Cmd:         s.Cmd,
		CWD:         s.CWD,
		Env:         s.Env,
		Mode:        s.Mode,
		Title:       s.Title,
		Description: s.Description,
		Source:      s.Source,
		Trusted:     s.Trusted,
	}
}

func (c *RPCClient) ListScripts(ctx context.Context, workspace string) (appport.ScriptsListResult, error) {
	var resp daemon.MuxScriptsResponse
	if err := c.control(ctx, daemon.ActionMuxScripts, daemon.MuxScriptsRequest{Workspace: workspace}, &resp); err != nil {
		return appport.ScriptsListResult{}, mapRPCErr(err)
	}
	scripts := make([]appport.ScriptInfo, 0, len(resp.Scripts))
	for _, s := range resp.Scripts {
		scripts = append(scripts, toAppPortScript(s))
	}
	return appport.ScriptsListResult{
		WorkspaceRef:     resp.WorkspaceRef,
		WorkspaceID:      resp.WorkspaceID,
		WorkspaceRoot:    resp.WorkspaceRoot,
		WorkspaceTrusted: resp.WorkspaceTrusted,
		Scripts:          scripts,
	}, nil
}

func (c *RPCClient) RunScript(ctx context.Context, req appport.RunScriptRequest) (appport.RunScriptResult, error) {
	var resp daemon.MuxRunScriptResponse
	if err := c.control(ctx, daemon.ActionMuxRunScript, daemon.MuxRunScriptRequest{
		Workspace:         req.Workspace,
		Name:              req.Name,
		Restart:           req.Restart,
		Popup:             req.Popup,
		InPane:            req.InPane,
		Wait:              req.Wait,
		TimeoutMs:         req.TimeoutMs,
		AllowUntrustedRun: req.AllowUntrustedRun,
	}, &resp); err != nil {
		return appport.RunScriptResult{}, mapRPCErr(err)
	}
	return appport.RunScriptResult{
		OK:           resp.OK,
		WorkspaceRef: resp.WorkspaceRef,
		WorkspaceID:  resp.WorkspaceID,
		PaneRef:      resp.PaneRef,
		PaneUID:      resp.PaneUID,
		PaneID:       resp.PaneID,
		Script:       toAppPortScript(resp.Script),
		Reused:       resp.Reused,
		Popup:        resp.Popup,
		ExitCode:     resp.ExitCode,
		Output:       resp.Output,
		ElapsedMs:    resp.ElapsedMs,
	}, nil
}

func (c *RPCClient) ListPorts(ctx context.Context, workspace string) (appport.PortsListResult, error) {
	var resp daemon.MuxPortsResponse
	if err := c.control(ctx, daemon.ActionMuxPorts, daemon.MuxPortsRequest{Workspace: workspace}, &resp); err != nil {
		return appport.PortsListResult{}, mapRPCErr(err)
	}
	ports := make([]appport.PortInfo, 0, len(resp.Ports))
	for _, p := range resp.Ports {
		ports = append(ports, appport.PortInfo{
			WorkspaceRef:   p.WorkspaceRef,
			WorkspaceID:    p.WorkspaceID,
			WorkspaceTitle: p.WorkspaceTitle,
			PaneRef:        p.PaneRef,
			PaneUID:        p.PaneUID,
			PaneID:         p.PaneID,
			PaneTitle:      p.PaneTitle,
			Proto:          p.Proto,
			Address:        p.Address,
			Port:           p.Port,
			PID:            p.PID,
			Process:        p.Process,
			URL:            p.URL,
		})
	}
	return appport.PortsListResult{
		DaemonID: resp.DaemonID,
		Root:     resp.Root,
		Ports:    ports,
	}, nil
}
