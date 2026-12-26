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
		Delivery: resp.Delivery,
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
		Delivery: resp.Delivery,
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
					Delivery: errResp.Delivery,
				}, mapRPCErr(err)
			}
		}
		return appport.InboxDeliveryResult{Path: resp.Path, Delivery: resp.Delivery}, mapRPCErr(err)
	}
	return appport.InboxDeliveryResult{
		Path:     resp.Path,
		Delivery: resp.Delivery,
		Affected: resp.Affected,
	}, nil
}

func (c *RPCClient) PendingInboxRetries(ctx context.Context) (appport.InboxPendingRetriesResult, error) {
	var resp daemon.MuxInboxResponse
	if err := c.control(ctx, daemon.ActionMuxInbox, daemon.MuxInboxRequest{Action: "pending_retries"}, &resp); err != nil {
		return appport.InboxPendingRetriesResult{}, mapRPCErr(err)
	}
	deliveries := resp.Deliveries
	if deliveries == nil {
		deliveries = []appport.InboxDeliveryRecord{}
	}
	return appport.InboxPendingRetriesResult{Path: resp.Path, Deliveries: deliveries}, nil
}

// --- GroupPort (pure JSON wire DTOs; zero internal/group or SQLite imports) ---

type rpcGroupRequest struct {
	Op                string                    `json:"op"`
	Group             string                    `json:"group,omitempty"`
	Name              string                    `json:"name,omitempty"`
	Topic             string                    `json:"topic,omitempty"`
	Preset            string                    `json:"preset,omitempty"`
	WorkspaceID       int                       `json:"workspaceId,omitempty"`
	Policy            *appport.GroupPolicy      `json:"policy,omitempty"`
	PolicyPatch       *appport.GroupPolicyPatch `json:"policyPatch,omitempty"`
	IncludeArchived   bool                      `json:"includeArchived,omitempty"`
	ArchivedOnly      bool                      `json:"archivedOnly,omitempty"`
	RoundRef          string                    `json:"round,omitempty"`
	AgentID           string                    `json:"agentId,omitempty"`
	Pane              string                    `json:"pane,omitempty"`
	PaneID            int                       `json:"paneId,omitempty"`
	Title             string                    `json:"title,omitempty"`
	Alias             string                    `json:"alias,omitempty"`
	NewAlias          string                    `json:"newAlias,omitempty"`
	Role              string                    `json:"role,omitempty"`
	ClearRole         bool                      `json:"clearRole,omitempty"`
	WorktreeMode      string                    `json:"worktreeMode,omitempty"`
	ManagedHidden     *bool                     `json:"managedHidden,omitempty"`
	ProviderOverride  string                    `json:"providerOverride,omitempty"`
	ModelOverride     string                    `json:"modelOverride,omitempty"`
	ClearModel        bool                      `json:"clearModel,omitempty"`
	PrivilegeMode     string                    `json:"privilegeMode,omitempty"`
	ReasoningEffort   string                    `json:"reasoningEffort,omitempty"`
	ClearEffort       bool                      `json:"clearEffort,omitempty"`
	Admin             *bool                     `json:"admin,omitempty"`
	SkipHistory       *bool                     `json:"skipHistory,omitempty"`
	Restart           bool                      `json:"restart,omitempty"`
	DispatchID        string                    `json:"dispatchId,omitempty"`
	ReplyTo           string                    `json:"replyTo,omitempty"`
	Discuss           bool                      `json:"discuss,omitempty"`
	Any               bool                      `json:"any,omitempty"`
	Body              string                    `json:"body,omitempty"`
	SinceSeq          int64                     `json:"sinceSeq,omitempty"`
	BeforeSeq         int64                     `json:"beforeSeq,omitempty"`
	FirstSeq          int64                     `json:"firstSeq,omitempty"`
	LastSeq           int64                     `json:"lastSeq,omitempty"`
	ActiveOnly        bool                      `json:"activeOnly,omitempty"`
	Query             string                    `json:"query,omitempty"`
	Limit             int                       `json:"limit,omitempty"`
	ExtraHops         int                       `json:"extraHops,omitempty"`
	Targets           []string                  `json:"targets,omitempty"`
	Reviewers         []string                  `json:"reviewers,omitempty"`
	Chair             string                    `json:"chair,omitempty"`
	Anonymous         *bool                     `json:"anonymous,omitempty"`
	HandoffTo         []string                  `json:"handoffTo,omitempty"`
	HandoffExplicit   bool                      `json:"handoffExplicit,omitempty"`
	ReportBack        *bool                     `json:"reportBack,omitempty"`
	GoalCoordinator   string                    `json:"goalCoordinator,omitempty"`
	MaxWaves          int                       `json:"maxWaves,omitempty"`
	SupersedeRefs     []string                  `json:"supersedeRefs,omitempty"`
	IncludeSuperseded bool                      `json:"includeSuperseded,omitempty"`
	RequestID         string                    `json:"requestId,omitempty"`
	IncludeCatalog    bool                      `json:"includeCatalog,omitempty"`
	BinaryPath        string                    `json:"binaryPath,omitempty"`
}

type rpcGroupResponse struct {
	OK               bool                             `json:"ok"`
	Group            *appport.GroupSummary            `json:"group,omitempty"`
	Groups           []appport.GroupSummary           `json:"groups,omitempty"`
	Member           *appport.GroupMemberSummary      `json:"member,omitempty"`
	Members          []appport.GroupMemberSummary     `json:"members,omitempty"`
	Message          *appport.GroupMessageSummary     `json:"message,omitempty"`
	NoticeMessage    *appport.GroupMessageSummary     `json:"noticeMessage,omitempty"`
	Messages         []appport.GroupMessageSummary    `json:"messages,omitempty"`
	HasMore          bool                             `json:"hasMore,omitempty"`
	Dispatch         *appport.GroupDispatch           `json:"dispatch,omitempty"`
	Dispatches       []appport.GroupDispatch          `json:"dispatches,omitempty"`
	Round            *appport.GroupRound              `json:"round,omitempty"`
	RecentRounds     []appport.GroupRoundSummary      `json:"recentRounds,omitempty"`
	LiveStates       []appport.GroupDispatchLive      `json:"liveStates,omitempty"`
	Presets          []appport.GroupPresetInfo        `json:"presets,omitempty"`
	PresetResult     *appport.GroupPresetCreateResult `json:"presetResult,omitempty"`
	Council          *appport.GroupCouncilStatus      `json:"council,omitempty"`
	Goal             *appport.GroupGoal               `json:"goal,omitempty"`
	HideResult       *appport.GroupHideResult         `json:"hideResult,omitempty"`
	WakeResult       *appport.GroupWakeResult         `json:"wakeResult,omitempty"`
	SupersededCodes  []string                         `json:"supersededCodes,omitempty"`
	LoopPaused       bool                             `json:"loopPaused,omitempty"`
	PauseReason      string                           `json:"pauseReason,omitempty"`
	Warning          string                           `json:"warning,omitempty"`
	UnknownMentions  []string                         `json:"unknownMentions,omitempty"`
	Cancelled        int                              `json:"cancelled,omitempty"`
	ResetMembers     int                              `json:"resetMembers,omitempty"`
	CompactedMembers int                              `json:"compactedMembers,omitempty"`
	Markdown         string                           `json:"markdown,omitempty"`
	Models           []string                         `json:"models,omitempty"`
	ModelLevels      map[string][]string              `json:"modelLevels,omitempty"`
	BatchID          string                           `json:"batchId,omitempty"`
	Wave             int                              `json:"wave,omitempty"`
	RunID            string                           `json:"runId,omitempty"`
	TaskID           string                           `json:"taskId,omitempty"`
	PaneID           int                              `json:"paneId,omitempty"`
	PaneUID          string                           `json:"paneUid,omitempty"`
}

func (c *RPCClient) ListGroups(ctx context.Context, includeArchived bool) (appport.GroupListResult, error) {
	return c.ListGroupsFiltered(ctx, includeArchived, false)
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
	out.Dispatches = showResp.Dispatches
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
		Preset:      req.Preset,
		WorkspaceID: req.WorkspaceID,
		Policy:      req.Policy,
		PolicyPatch: req.PolicyPatch,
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
		Op:              "group.send",
		Group:           req.Group,
		Body:            req.Body,
		ReplyTo:         req.ReplyTo,
		Targets:         append([]string(nil), req.Targets...),
		Discuss:         req.Discuss,
		Any:             req.Any,
		HandoffTo:       append([]string(nil), req.HandoffTo...),
		HandoffExplicit: req.HandoffExplicit,
		ReportBack:      req.ReportBack,
	}, &resp); err != nil {
		return appport.GroupPostResult{}, mapRPCErr(err)
	}
	return groupPostResultFromRPC(resp), nil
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

func (c *RPCClient) ListScripts(ctx context.Context, workspace string) (appport.ScriptsListResult, error) {
	var resp daemon.MuxScriptsResponse
	if err := c.control(ctx, daemon.ActionMuxScripts, daemon.MuxScriptsRequest{Workspace: workspace}, &resp); err != nil {
		return appport.ScriptsListResult{}, mapRPCErr(err)
	}
	if resp.Scripts == nil {
		resp.Scripts = []appport.ScriptInfo{}
	}
	return resp, nil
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
	return resp, nil
}

func (c *RPCClient) ListPorts(ctx context.Context, workspace string) (appport.PortsListResult, error) {
	var resp daemon.MuxPortsResponse
	if err := c.control(ctx, daemon.ActionMuxPorts, daemon.MuxPortsRequest{Workspace: workspace}, &resp); err != nil {
		return appport.PortsListResult{}, mapRPCErr(err)
	}
	if resp.Ports == nil {
		resp.Ports = []appport.PortInfo{}
	}
	return resp, nil
}
