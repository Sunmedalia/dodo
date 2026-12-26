package client

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

var (
	_ appport.GroupAdvancedPort = (*RPCClient)(nil)
	_ appport.GroupCollabPort   = (*RPCClient)(nil)
)

func (c *RPCClient) doGroupRPC(ctx context.Context, req rpcGroupRequest) (rpcGroupResponse, error) {
	var resp rpcGroupResponse
	if err := c.control(ctx, daemon.ActionMuxGroup, req, &resp); err != nil {
		return rpcGroupResponse{}, mapRPCErr(err)
	}
	return resp, nil
}

func groupPostResultFromRPC(resp rpcGroupResponse) appport.GroupPostResult {
	dispatches := resp.Dispatches
	if dispatches == nil {
		dispatches = []appport.GroupDispatch{}
	}
	return appport.GroupPostResult{
		Group:           resp.Group,
		Message:         resp.Message,
		NoticeMessage:   resp.NoticeMessage,
		Dispatches:      dispatches,
		LoopPaused:      resp.LoopPaused,
		PauseReason:     resp.PauseReason,
		Warning:         resp.Warning,
		UnknownMentions: resp.UnknownMentions,
		BatchID:         resp.BatchID,
		Wave:            resp.Wave,
	}
}

// --- GroupAdvancedPort ---

func (c *RPCClient) ListGroupsFiltered(ctx context.Context, includeArchived, archivedOnly bool) (appport.GroupListResult, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{
		Op:              "group.list",
		IncludeArchived: includeArchived,
		ArchivedOnly:    archivedOnly,
	})
	if err != nil {
		return appport.GroupListResult{}, err
	}
	groups := resp.Groups
	if groups == nil {
		groups = []appport.GroupSummary{}
	}
	return appport.GroupListResult{Groups: groups}, nil
}

func (c *RPCClient) ListGroupPresets(ctx context.Context) ([]appport.GroupPresetInfo, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{Op: "group.presets"})
	if err != nil {
		return nil, err
	}
	if resp.Presets == nil {
		return []appport.GroupPresetInfo{}, nil
	}
	return resp.Presets, nil
}

func (c *RPCClient) CreateGroupFromPreset(ctx context.Context, req appport.GroupCreateRequest) (appport.GroupPresetCreateResult, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{
		Op:          "group.create",
		Name:        req.Name,
		Topic:       req.Topic,
		Preset:      req.Preset,
		WorkspaceID: req.WorkspaceID,
		Policy:      req.Policy,
		PolicyPatch: req.PolicyPatch,
	})
	if err != nil {
		return appport.GroupPresetCreateResult{}, err
	}
	if resp.PresetResult != nil {
		return *resp.PresetResult, nil
	}
	var out appport.GroupPresetCreateResult
	out.PresetID = req.Preset
	if resp.Group != nil {
		out.Group = *resp.Group
	}
	out.Added = resp.Members
	return out, nil
}

func (c *RPCClient) UpdateGroupPolicy(ctx context.Context, groupRef string, patch appport.GroupPolicyPatch) (appport.GroupSummary, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{
		Op:          "group.policy",
		Group:       groupRef,
		PolicyPatch: &patch,
	})
	if err != nil {
		return appport.GroupSummary{}, err
	}
	if resp.Group == nil {
		return appport.GroupSummary{}, nil
	}
	return *resp.Group, nil
}

func (c *RPCClient) GetGroupHistory(ctx context.Context, req appport.GroupHistoryRequest) (appport.GroupHistoryResult, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{
		Op:        "group.history",
		Group:     req.Group,
		BeforeSeq: req.BeforeSeq,
		SinceSeq:  req.SinceSeq,
		Limit:     req.Limit,
	})
	if err != nil {
		return appport.GroupHistoryResult{}, err
	}
	msgs := resp.Messages
	if msgs == nil {
		msgs = []appport.GroupMessageSummary{}
	}
	return appport.GroupHistoryResult{Messages: msgs, HasMore: resp.HasMore}, nil
}

func (c *RPCClient) GetGroupRound(ctx context.Context, groupRef, roundRef string) (appport.GroupRound, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{Op: "group.round", Group: groupRef, RoundRef: roundRef})
	if err != nil {
		return appport.GroupRound{}, err
	}
	if resp.Round == nil {
		return appport.GroupRound{}, nil
	}
	return *resp.Round, nil
}

func (c *RPCClient) ListRecentRounds(ctx context.Context, groupRef string, limit int) ([]appport.GroupRoundSummary, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{Op: "group.recent_rounds", Group: groupRef, Limit: limit})
	if err != nil {
		return nil, err
	}
	if resp.RecentRounds == nil {
		return []appport.GroupRoundSummary{}, nil
	}
	return resp.RecentRounds, nil
}

func (c *RPCClient) SearchGroupMessages(ctx context.Context, groupRef, query string, limit int) ([]appport.GroupMessageSummary, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{Op: "group.search", Group: groupRef, Query: query, Limit: limit})
	if err != nil {
		return nil, err
	}
	if resp.Messages == nil {
		return []appport.GroupMessageSummary{}, nil
	}
	return resp.Messages, nil
}

func (c *RPCClient) ListGroupDecisions(ctx context.Context, groupRef, roundRef string, limit int, includeSuperseded bool) ([]appport.GroupMessageSummary, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{
		Op:                "group.decisions",
		Group:             groupRef,
		RoundRef:          roundRef,
		Limit:             limit,
		IncludeSuperseded: includeSuperseded,
	})
	if err != nil {
		return nil, err
	}
	if resp.Messages == nil {
		return []appport.GroupMessageSummary{}, nil
	}
	return resp.Messages, nil
}

func (c *RPCClient) PostGroupDecision(ctx context.Context, req appport.GroupDecisionRequest) (appport.GroupDecisionResult, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{
		Op:            "group.decision",
		Group:         req.Group,
		RoundRef:      req.RoundRef,
		Body:          req.Body,
		SupersedeRefs: append([]string(nil), req.SupersedeRefs...),
	})
	if err != nil {
		return appport.GroupDecisionResult{}, err
	}
	var out appport.GroupDecisionResult
	if resp.Group != nil {
		out.Group = *resp.Group
	}
	out.Message = resp.Message
	out.SupersededCodes = resp.SupersededCodes
	return out, nil
}

func (c *RPCClient) ListGroupDispatches(ctx context.Context, req appport.GroupDispatchesRequest) ([]appport.GroupDispatch, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{
		Op:         "group.dispatches",
		Group:      req.Group,
		FirstSeq:   req.FirstSeq,
		LastSeq:    req.LastSeq,
		ActiveOnly: req.ActiveOnly,
	})
	if err != nil {
		return nil, err
	}
	if resp.Dispatches == nil {
		return []appport.GroupDispatch{}, nil
	}
	return resp.Dispatches, nil
}

func (c *RPCClient) GetGroupLiveState(ctx context.Context, req appport.GroupLiveStateRequest) ([]appport.GroupDispatchLive, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{
		Op:         "group.live_state",
		Group:      req.Group,
		DispatchID: req.DispatchID,
		Targets:    append([]string(nil), req.Targets...),
	})
	if err != nil {
		return nil, err
	}
	if resp.LiveStates == nil {
		return []appport.GroupDispatchLive{}, nil
	}
	return resp.LiveStates, nil
}

func (c *RPCClient) ExportGroupMarkdown(ctx context.Context, groupRef string) (string, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{Op: "group.export", Group: groupRef})
	if err != nil {
		return "", err
	}
	return resp.Markdown, nil
}

func (c *RPCClient) BindGroupPane(ctx context.Context, paneID int, paneRef, groupID, title string) (appport.GroupBindResult, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{
		Op:     "group.bind_pane",
		PaneID: paneID,
		Pane:   paneRef,
		Group:  groupID,
		Title:  title,
	})
	if err != nil {
		return appport.GroupBindResult{}, err
	}
	var out appport.GroupBindResult
	if resp.Group != nil {
		out.Group = *resp.Group
	}
	out.PaneID = resp.PaneID
	out.PaneUID = resp.PaneUID
	return out, nil
}

// --- GroupCollabPort ---

func (c *RPCClient) SummarizeGroupRound(ctx context.Context, groupRef, roundRef, alias string) (appport.GroupPostResult, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{Op: "group.summarize", Group: groupRef, RoundRef: roundRef, Alias: alias})
	if err != nil {
		return appport.GroupPostResult{}, err
	}
	return groupPostResultFromRPC(resp), nil
}

func (c *RPCClient) CritiqueGroupRound(ctx context.Context, req appport.GroupCritiqueRequest) (appport.GroupPostResult, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{
		Op:        "group.critique",
		Group:     req.Group,
		RoundRef:  req.RoundRef,
		Targets:   append([]string(nil), req.Targets...),
		Anonymous: req.Anonymous,
	})
	if err != nil {
		return appport.GroupPostResult{}, err
	}
	return groupPostResultFromRPC(resp), nil
}

func (c *RPCClient) StartGroupCouncil(ctx context.Context, req appport.GroupCouncilRequest) (appport.GroupCouncilResult, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{
		Op:        "group.council",
		Group:     req.Group,
		Reviewers: append([]string(nil), req.Reviewers...),
		Chair:     req.Chair,
		Body:      req.Body,
		Anonymous: req.Anonymous,
	})
	if err != nil {
		return appport.GroupCouncilResult{}, err
	}
	return appport.GroupCouncilResult{
		Group:      resp.Group,
		Message:    resp.Message,
		Dispatches: resp.Dispatches,
		Council:    resp.Council,
	}, nil
}

func (c *RPCClient) StartGroupGoal(ctx context.Context, req appport.GroupGoalRequest) (appport.GroupGoalResult, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{
		Op:              "group.goal",
		Group:           req.Group,
		GoalCoordinator: req.Coordinator,
		Body:            req.Objective,
		MaxWaves:        req.MaxWaves,
		PolicyPatch:     req.PolicyPatch,
	})
	if err != nil {
		return appport.GroupGoalResult{}, err
	}
	return appport.GroupGoalResult{
		Group:      resp.Group,
		Goal:       resp.Goal,
		Message:    resp.Message,
		Dispatches: resp.Dispatches,
	}, nil
}

func (c *RPCClient) StartGroupTask(ctx context.Context, req appport.GroupStartTaskRequest) (appport.GroupStartTaskResult, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{
		Op:        "group.start_task",
		Group:     req.Group,
		ReplyTo:   req.ReplyTo,
		RoundRef:  req.RoundRef,
		AgentID:   req.AgentID,
		Title:     req.Title,
		Body:      req.Spec,
		RequestID: req.RequestID,
	})
	if err != nil {
		return appport.GroupStartTaskResult{}, err
	}
	return appport.GroupStartTaskResult{RunID: resp.RunID, TaskID: resp.TaskID}, nil
}

func (c *RPCClient) ContinueGroupRound(ctx context.Context, groupRef, roundRef string, extraHops int) (appport.GroupPostResult, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{Op: "group.continue", Group: groupRef, RoundRef: roundRef, ExtraHops: extraHops})
	if err != nil {
		return appport.GroupPostResult{}, err
	}
	return groupPostResultFromRPC(resp), nil
}

func (c *RPCClient) StopGroupDispatches(ctx context.Context, groupRef, roundRef, alias string) ([]appport.GroupDispatch, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{Op: "group.stop", Group: groupRef, RoundRef: roundRef, Alias: alias})
	if err != nil {
		return nil, err
	}
	if resp.Dispatches == nil {
		return []appport.GroupDispatch{}, nil
	}
	return resp.Dispatches, nil
}

func (c *RPCClient) RetryGroupDispatch(ctx context.Context, dispatchID string) (appport.GroupPostResult, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{Op: "group.retry", DispatchID: dispatchID})
	if err != nil {
		return appport.GroupPostResult{}, err
	}
	return groupPostResultFromRPC(resp), nil
}

func (c *RPCClient) UpdateGroupMember(ctx context.Context, req appport.GroupUpdateMemberRequest) (appport.GroupMemberSummary, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{
		Op:               "group.update_member",
		Group:            req.Group,
		Alias:            req.Member,
		NewAlias:         req.NewAlias,
		Role:             req.Role,
		ClearRole:        req.ClearRole,
		ProviderOverride: req.ProviderOverride,
		ModelOverride:    req.ModelOverride,
		ClearModel:       req.ClearModel,
		PrivilegeMode:    req.PrivilegeMode,
		ReasoningEffort:  req.ReasoningEffort,
		ClearEffort:      req.ClearEffort,
		WorktreeMode:     req.WorktreeMode,
		Admin:            req.Admin,
		SkipHistory:      req.SkipHistory,
		Restart:          req.Restart,
	})
	if err != nil {
		return appport.GroupMemberSummary{}, err
	}
	if resp.Member == nil {
		return appport.GroupMemberSummary{}, nil
	}
	return *resp.Member, nil
}

func (c *RPCClient) ReopenGroupMember(ctx context.Context, groupRef, alias string, hidden *bool) (appport.GroupMemberSummary, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{
		Op:            "group.reopen_member",
		Group:         groupRef,
		Alias:         alias,
		ManagedHidden: hidden,
	})
	if err != nil {
		return appport.GroupMemberSummary{}, err
	}
	if resp.Member == nil {
		return appport.GroupMemberSummary{}, nil
	}
	return *resp.Member, nil
}

func (c *RPCClient) WakeGroupMembersWithOpts(ctx context.Context, groupRef string, aliases []string, hidden *bool) (appport.GroupWakeResult, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{
		Op:            "group.wake",
		Group:         groupRef,
		Targets:       append([]string(nil), aliases...),
		ManagedHidden: hidden,
	})
	if err != nil {
		return appport.GroupWakeResult{}, err
	}
	if resp.WakeResult == nil {
		return appport.GroupWakeResult{GroupID: groupRef}, nil
	}
	return *resp.WakeResult, nil
}

func (c *RPCClient) HideGroupPane(ctx context.Context, groupRef, paneRef string) (appport.GroupHideResult, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{Op: "group.hide", Group: groupRef, Pane: paneRef})
	if err != nil {
		return appport.GroupHideResult{}, err
	}
	if resp.HideResult == nil {
		return appport.GroupHideResult{GroupID: groupRef}, nil
	}
	return *resp.HideResult, nil
}

func (c *RPCClient) CompactGroupMembers(ctx context.Context, groupRef, alias string) (int, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{Op: "group.compact", Group: groupRef, Alias: alias})
	if err != nil {
		return 0, err
	}
	return resp.CompactedMembers, nil
}

func (c *RPCClient) GetGroupMemberModels(ctx context.Context, groupRef, agentID, binaryPath string) (appport.GroupMemberModelsResult, error) {
	resp, err := c.doGroupRPC(ctx, rpcGroupRequest{
		Op:             "group.member_models",
		Group:          groupRef,
		AgentID:        agentID,
		BinaryPath:     binaryPath,
		IncludeCatalog: true,
	})
	if err != nil {
		return appport.GroupMemberModelsResult{}, err
	}
	return appport.GroupMemberModelsResult{
		Models:      resp.Models,
		ModelLevels: resp.ModelLevels,
		Warning:     resp.Warning,
	}, nil
}
