package core

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
	"dodo/internal/group"
)

func daemonInboxMsgToAppPort(m daemon.MuxInboxMessage) appport.InboxMessage {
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

func daemonInboxDeliveryToAppPort(d *daemon.MuxInboxDeliveryRecord) *appport.InboxDeliveryRecord {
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

func (c *localAppClient) ListInbox(ctx context.Context, req appport.InboxListRequest) (appport.InboxListResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.InboxListResult{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return appport.InboxListResult{}, mapControlErr(ctx.Err())
	}
	resp, err := c.m.muxInbox(daemon.MuxInboxRequest{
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
	})
	if err != nil {
		return appport.InboxListResult{}, mapControlErr(err)
	}
	msgs := make([]appport.InboxMessage, 0, len(resp.Messages))
	for _, m := range resp.Messages {
		msgs = append(msgs, daemonInboxMsgToAppPort(m))
	}
	return appport.InboxListResult{
		Path:      resp.Path,
		Messages:  msgs,
		Total:     resp.Total,
		Truncated: resp.Truncated,
		Unread:    resp.Unread,
	}, nil
}

func (c *localAppClient) GetInboxMessage(ctx context.Context, id uint64, ref string) (appport.InboxMessageResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.InboxMessageResult{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return appport.InboxMessageResult{}, mapControlErr(ctx.Err())
	}
	resp, err := c.m.muxInbox(daemon.MuxInboxRequest{Action: "get", MessageID: id, MessageRef: ref})
	if err != nil {
		return appport.InboxMessageResult{}, mapControlErr(err)
	}
	var msg *appport.InboxMessage
	if resp.Message != nil {
		m := daemonInboxMsgToAppPort(*resp.Message)
		msg = &m
	}
	return appport.InboxMessageResult{
		Path:     resp.Path,
		Message:  msg,
		Delivery: daemonInboxDeliveryToAppPort(resp.Delivery),
		Warning:  resp.Warning,
	}, nil
}

func (c *localAppClient) SendInboxMessage(ctx context.Context, req appport.InboxSendRequest) (appport.InboxMessageResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.InboxMessageResult{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return appport.InboxMessageResult{}, mapControlErr(ctx.Err())
	}
	resp, err := c.m.muxInbox(daemon.MuxInboxRequest{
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
	})
	if err != nil {
		return appport.InboxMessageResult{}, mapControlErr(err)
	}
	var msg *appport.InboxMessage
	if resp.Message != nil {
		m := daemonInboxMsgToAppPort(*resp.Message)
		msg = &m
	}
	return appport.InboxMessageResult{
		Path:     resp.Path,
		Message:  msg,
		Delivery: daemonInboxDeliveryToAppPort(resp.Delivery),
		Warning:  resp.Warning,
	}, nil
}

func (c *localAppClient) AckInbox(ctx context.Context, req appport.InboxAckRequest) (appport.InboxMutationResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.InboxMutationResult{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return appport.InboxMutationResult{}, mapControlErr(ctx.Err())
	}
	action := "ack"
	if req.Unread {
		action = "unack"
	}
	resp, err := c.m.muxInbox(daemon.MuxInboxRequest{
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
	})
	if err != nil {
		return appport.InboxMutationResult{}, mapControlErr(err)
	}
	return appport.InboxMutationResult{
		Path:     resp.Path,
		Identity: resp.Identity,
		Affected: resp.Affected,
		Unread:   resp.Unread,
		Skipped:  append([]string(nil), resp.Skipped...),
	}, nil
}

func (c *localAppClient) DeleteInbox(ctx context.Context, req appport.InboxDeleteRequest) (appport.InboxMutationResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.InboxMutationResult{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return appport.InboxMutationResult{}, mapControlErr(ctx.Err())
	}
	resp, err := c.m.muxInbox(daemon.MuxInboxRequest{
		Action:      "delete",
		SkipInvalid: req.SkipInvalid,
		IDs:         append([]uint64(nil), req.IDs...),
		MessageRefs: append([]string(nil), req.MessageRefs...),
	})
	if err != nil {
		return appport.InboxMutationResult{}, mapControlErr(err)
	}
	return appport.InboxMutationResult{
		Path:     resp.Path,
		Affected: resp.Affected,
		Skipped:  append([]string(nil), resp.Skipped...),
	}, nil
}

func (c *localAppClient) ClearInbox(ctx context.Context, workspaceID int, allWorkspaces bool) (appport.InboxMutationResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.InboxMutationResult{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return appport.InboxMutationResult{}, mapControlErr(ctx.Err())
	}
	resp, err := c.m.muxInbox(daemon.MuxInboxRequest{
		Action:        "clear",
		WorkspaceID:   workspaceID,
		AllWorkspaces: allWorkspaces,
	})
	if err != nil {
		return appport.InboxMutationResult{}, mapControlErr(err)
	}
	return appport.InboxMutationResult{Path: resp.Path, Affected: resp.Affected}, nil
}

func (c *localAppClient) InboxPath(ctx context.Context) (string, error) {
	if err := c.requireManager(); err != nil {
		return "", err
	}
	if ctx != nil && ctx.Err() != nil {
		return "", mapControlErr(ctx.Err())
	}
	resp, err := c.m.muxInbox(daemon.MuxInboxRequest{Action: "path"})
	if err != nil {
		return "", mapControlErr(err)
	}
	return resp.Path, nil
}

func (c *localAppClient) InboxDelivery(ctx context.Context, id uint64, ref string) (appport.InboxDeliveryResult, error) {
	return c.inboxDeliveryAction(ctx, "delivery", id, ref)
}

func (c *localAppClient) RetryInboxSchedule(ctx context.Context, id uint64, ref string) (appport.InboxDeliveryResult, error) {
	return c.inboxDeliveryAction(ctx, "retry_schedule", id, ref)
}

func (c *localAppClient) CompleteInboxDelivery(ctx context.Context, id uint64, ref string) (appport.InboxDeliveryResult, error) {
	return c.inboxDeliveryAction(ctx, "complete", id, ref)
}

func (c *localAppClient) inboxDeliveryAction(ctx context.Context, action string, id uint64, ref string) (appport.InboxDeliveryResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.InboxDeliveryResult{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return appport.InboxDeliveryResult{}, mapControlErr(ctx.Err())
	}
	resp, err := c.m.muxInbox(daemon.MuxInboxRequest{Action: action, MessageID: id, MessageRef: ref})
	if err != nil {
		return appport.InboxDeliveryResult{Path: resp.Path, Delivery: daemonInboxDeliveryToAppPort(resp.Delivery)}, mapControlErr(err)
	}
	return appport.InboxDeliveryResult{
		Path:     resp.Path,
		Delivery: daemonInboxDeliveryToAppPort(resp.Delivery),
		Affected: resp.Affected,
	}, nil
}

func (c *localAppClient) PendingInboxRetries(ctx context.Context) (appport.InboxPendingRetriesResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.InboxPendingRetriesResult{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return appport.InboxPendingRetriesResult{}, mapControlErr(ctx.Err())
	}
	resp, err := c.m.muxInbox(daemon.MuxInboxRequest{Action: "pending_retries"})
	if err != nil {
		return appport.InboxPendingRetriesResult{}, mapControlErr(err)
	}
	out := make([]appport.InboxDeliveryRecord, 0, len(resp.Deliveries))
	for i := range resp.Deliveries {
		out = append(out, *daemonInboxDeliveryToAppPort(&resp.Deliveries[i]))
	}
	return appport.InboxPendingRetriesResult{Path: resp.Path, Deliveries: out}, nil
}

// --- GroupPort ---

func groupToAppPort(g group.Group) appport.GroupSummary {
	return appport.GroupSummary{
		ID:          g.ID,
		Name:        g.Name,
		Topic:       g.Topic,
		WorkspaceID: g.WorkspaceID,
		Archived:    g.Archived,
		MemberCount: g.MemberCount,
		MsgCount:    g.MsgCount,
		CreatedAt:   g.CreatedAt,
		UpdatedAt:   g.UpdatedAt,
	}
}

func groupMemberToAppPort(m group.Member) appport.GroupMemberSummary {
	return appport.GroupMemberSummary{
		ID:          m.ID,
		GroupID:     m.GroupID,
		Alias:       m.Alias,
		AgentID:     m.AgentID,
		DisplayName: m.DisplayName,
		Role:        m.Role,
		Source:      m.Source,
		PaneUID:     m.PaneUID,
		PaneRef:     m.PaneRef,
		Status:      m.Status,
		Tool:        m.Tool,
		Admin:       m.Admin,
	}
}

func groupMessageToAppPort(m group.Message) appport.GroupMessageSummary {
	return appport.GroupMessageSummary{
		Seq:           m.Seq,
		GroupSeq:      m.GroupSeq,
		RoundSeq:      m.RoundSeq,
		Code:          m.Code,
		GroupID:       m.GroupID,
		Intent:        m.Intent,
		SenderType:    m.SenderType,
		SenderAlias:   m.SenderAlias,
		SenderAgentID: m.SenderAgentID,
		ReplyToCode:   m.ReplyToCode,
		Mentions:      append([]string(nil), m.Mentions...),
		Body:          m.Body,
		CreatedAt:     m.CreatedAt,
	}
}

func (c *localAppClient) ListGroups(ctx context.Context, includeArchived bool) (appport.GroupListResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.GroupListResult{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return appport.GroupListResult{}, mapControlErr(ctx.Err())
	}
	resp, err := c.m.Groups().Group(ctx, group.Request{Op: "group.list", IncludeArchived: includeArchived})
	if err != nil {
		return appport.GroupListResult{}, mapControlErr(err)
	}
	out := make([]appport.GroupSummary, 0, len(resp.Groups))
	for _, g := range resp.Groups {
		out = append(out, groupToAppPort(g))
	}
	return appport.GroupListResult{Groups: out}, nil
}

func (c *localAppClient) GetGroup(ctx context.Context, groupRef string, limit int) (appport.GroupDetailResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.GroupDetailResult{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return appport.GroupDetailResult{}, mapControlErr(ctx.Err())
	}
	showResp, err := c.m.Groups().Group(ctx, group.Request{Op: "group.show", Group: groupRef})
	if err != nil {
		return appport.GroupDetailResult{}, mapControlErr(err)
	}
	var out appport.GroupDetailResult
	if showResp.Group != nil {
		out.Group = groupToAppPort(*showResp.Group)
	}
	for _, m := range showResp.Members {
		out.Members = append(out.Members, groupMemberToAppPort(m))
	}
	if limit <= 0 {
		limit = 50
	}
	if ctx != nil && ctx.Err() != nil {
		return appport.GroupDetailResult{}, mapControlErr(ctx.Err())
	}
	histTarget := groupRef
	if out.Group.ID != "" {
		histTarget = out.Group.ID
	}
	readResp, err := c.m.Groups().Group(ctx, group.Request{Op: "group.history", Group: histTarget, Limit: limit})
	if err != nil {
		return appport.GroupDetailResult{}, mapControlErr(err)
	}
	out.HasMore = readResp.HasMore
	for _, m := range readResp.Messages {
		out.Messages = append(out.Messages, groupMessageToAppPort(m))
	}
	return out, nil
}

func (c *localAppClient) CreateGroup(ctx context.Context, req appport.GroupCreateRequest) (appport.GroupSummary, error) {
	if err := c.requireManager(); err != nil {
		return appport.GroupSummary{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return appport.GroupSummary{}, mapControlErr(ctx.Err())
	}
	resp, err := c.m.Groups().Group(ctx, group.Request{
		Op:          "group.create",
		Name:        req.Name,
		Topic:       req.Topic,
		WorkspaceID: req.WorkspaceID,
	})
	if err != nil {
		return appport.GroupSummary{}, mapControlErr(err)
	}
	if resp.Group == nil {
		return appport.GroupSummary{}, nil
	}
	return groupToAppPort(*resp.Group), nil
}

func (c *localAppClient) PostGroupMessage(ctx context.Context, req appport.GroupPostRequest) (appport.GroupPostResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.GroupPostResult{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return appport.GroupPostResult{}, mapControlErr(ctx.Err())
	}
	resp, err := c.m.Groups().Group(ctx, group.Request{
		Op:      "group.send",
		Group:   req.Group,
		Body:    req.Body,
		ReplyTo: req.ReplyTo,
		Targets: append([]string(nil), req.Targets...),
		Discuss: req.Discuss,
	})
	if err != nil {
		return appport.GroupPostResult{}, mapControlErr(err)
	}
	var msg *appport.GroupMessageSummary
	if resp.Message != nil {
		m := groupMessageToAppPort(*resp.Message)
		msg = &m
	}
	return appport.GroupPostResult{
		Message:         msg,
		Warning:         resp.Warning,
		UnknownMentions: append([]string(nil), resp.UnknownMentions...),
	}, nil
}

func (c *localAppClient) StopGroup(ctx context.Context, groupRef string) (int, error) {
	if err := c.requireManager(); err != nil {
		return 0, err
	}
	if ctx != nil && ctx.Err() != nil {
		return 0, mapControlErr(ctx.Err())
	}
	resp, err := c.m.Groups().Group(ctx, group.Request{Op: "group.stop", Group: groupRef})
	if err != nil {
		return 0, mapControlErr(err)
	}
	return resp.Cancelled, nil
}

func (c *localAppClient) ClearGroup(ctx context.Context, groupRef string) (int, error) {
	if err := c.requireManager(); err != nil {
		return 0, err
	}
	if ctx != nil && ctx.Err() != nil {
		return 0, mapControlErr(ctx.Err())
	}
	resp, err := c.m.Groups().Group(ctx, group.Request{Op: "group.clear", Group: groupRef})
	if err != nil {
		return 0, mapControlErr(err)
	}
	return resp.ResetMembers, nil
}

// --- ScriptsPort ---

func daemonScriptToAppPort(s daemon.MuxScriptInfo) appport.ScriptInfo {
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

func (c *localAppClient) ListScripts(ctx context.Context, workspace string) (appport.ScriptsListResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.ScriptsListResult{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return appport.ScriptsListResult{}, mapControlErr(ctx.Err())
	}
	resp, err := c.m.muxScripts(daemon.MuxScriptsRequest{Workspace: workspace})
	if err != nil {
		return appport.ScriptsListResult{}, mapControlErr(err)
	}
	scripts := make([]appport.ScriptInfo, 0, len(resp.Scripts))
	for _, s := range resp.Scripts {
		scripts = append(scripts, daemonScriptToAppPort(s))
	}
	return appport.ScriptsListResult{
		WorkspaceRef:     resp.WorkspaceRef,
		WorkspaceID:      resp.WorkspaceID,
		WorkspaceRoot:    resp.WorkspaceRoot,
		WorkspaceTrusted: resp.WorkspaceTrusted,
		Scripts:          scripts,
	}, nil
}

func (c *localAppClient) RunScript(ctx context.Context, req appport.RunScriptRequest) (appport.RunScriptResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.RunScriptResult{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return appport.RunScriptResult{}, mapControlErr(ctx.Err())
	}
	resp, err := c.m.muxRunScript(ctx, daemon.MuxRunScriptRequest{
		Workspace:         req.Workspace,
		Name:              req.Name,
		Restart:           req.Restart,
		Popup:             req.Popup,
		InPane:            req.InPane,
		Wait:              req.Wait,
		TimeoutMs:         req.TimeoutMs,
		AllowUntrustedRun: req.AllowUntrustedRun,
	})
	if err != nil {
		return appport.RunScriptResult{}, mapControlErr(err)
	}
	return appport.RunScriptResult{
		OK:           resp.OK,
		WorkspaceRef: resp.WorkspaceRef,
		WorkspaceID:  resp.WorkspaceID,
		PaneRef:      resp.PaneRef,
		PaneUID:      resp.PaneUID,
		PaneID:       resp.PaneID,
		Script:       daemonScriptToAppPort(resp.Script),
		Reused:       resp.Reused,
		Popup:        resp.Popup,
		ExitCode:     resp.ExitCode,
		Output:       resp.Output,
		ElapsedMs:    resp.ElapsedMs,
	}, nil
}

func (c *localAppClient) ListPorts(ctx context.Context, workspace string) (appport.PortsListResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.PortsListResult{}, err
	}
	if ctx != nil && ctx.Err() != nil {
		return appport.PortsListResult{}, mapControlErr(ctx.Err())
	}
	resp, err := c.m.muxPorts(daemon.MuxPortsRequest{Workspace: workspace})
	if err != nil {
		return appport.PortsListResult{}, mapControlErr(err)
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
