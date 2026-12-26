package server

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/group"
)

var (
	_ appport.GroupAdvancedPort = (*localAppClient)(nil)
	_ appport.GroupCollabPort   = (*localAppClient)(nil)
)

func (c *localAppClient) doGroupReq(ctx context.Context, req group.Request) (group.Response, error) {
	if err := c.requireReady(ctx); err != nil {
		return group.Response{}, err
	}
	resp, err := c.m.Groups().Group(ctx, req)
	if err != nil {
		return group.Response{}, mapControlErr(err)
	}
	return resp, nil
}

// --- GroupAdvancedPort ---

func (c *localAppClient) ListGroupsFiltered(ctx context.Context, includeArchived, archivedOnly bool) (appport.GroupListResult, error) {
	resp, err := c.doGroupReq(ctx, group.Request{
		Op:              "group.list",
		IncludeArchived: includeArchived,
		ArchivedOnly:    archivedOnly,
	})
	if err != nil {
		return appport.GroupListResult{}, err
	}
	out := make([]appport.GroupSummary, 0, len(resp.Groups))
	for _, g := range resp.Groups {
		out = append(out, groupToAppPort(g))
	}
	return appport.GroupListResult{Groups: out}, nil
}

func (c *localAppClient) ListGroupPresets(ctx context.Context) ([]appport.GroupPresetInfo, error) {
	resp, err := c.doGroupReq(ctx, group.Request{Op: "group.presets"})
	if err != nil {
		return nil, err
	}
	out := make([]appport.GroupPresetInfo, 0, len(resp.Presets))
	for _, p := range resp.Presets {
		mems := make([]appport.GroupPresetMemberInfo, 0, len(p.Members))
		for _, m := range p.Members {
			mems = append(mems, appport.GroupPresetMemberInfo{
				Agent:         m.Agent,
				Alias:         m.Alias,
				Role:          m.Role,
				Provider:      m.Provider,
				Model:         m.Model,
				PrivilegeMode: m.PrivilegeMode,
				Effort:        m.Effort,
				Worktree:      m.Worktree,
				Hidden:        m.Hidden,
				Admin:         m.Admin,
			})
		}
		out = append(out, appport.GroupPresetInfo{
			ID:          p.ID,
			Description: p.Description,
			Topic:       p.Topic,
			Policy:      groupPolicyPatchToAppPort(p.Policy),
			Members:     mems,
			Source:      p.Source,
		})
	}
	return out, nil
}

func (c *localAppClient) CreateGroupFromPreset(ctx context.Context, req appport.GroupCreateRequest) (appport.GroupPresetCreateResult, error) {
	resp, err := c.doGroupReq(ctx, group.Request{
		Op:          "group.create",
		Name:        req.Name,
		Topic:       req.Topic,
		Preset:      req.Preset,
		WorkspaceID: req.WorkspaceID,
		Policy:      groupPolicyFromAppPortPtr(req.Policy),
		PolicyPatch: groupPolicyPatchFromAppPort(req.PolicyPatch),
	})
	if err != nil {
		return appport.GroupPresetCreateResult{}, err
	}
	var out appport.GroupPresetCreateResult
	out.PresetID = req.Preset
	if resp.Group != nil {
		out.Group = groupToAppPort(*resp.Group)
	}
	if pr := resp.PresetResult; pr != nil {
		out.PresetID = pr.PresetID
		out.Group = groupToAppPort(pr.Group)
		for _, m := range pr.Added {
			out.Added = append(out.Added, groupMemberToAppPort(m))
		}
		for _, r := range pr.Results {
			out.Results = append(out.Results, appport.GroupPresetMemberResult{
				Alias: r.Alias, AgentID: r.AgentID, Status: r.Status, PaneRef: r.PaneRef, Error: r.Error,
			})
		}
		for _, r := range pr.Skipped {
			out.Skipped = append(out.Skipped, appport.GroupPresetMemberResult{
				Alias: r.Alias, AgentID: r.AgentID, Status: r.Status, PaneRef: r.PaneRef, Error: r.Error,
			})
		}
	}
	return out, nil
}

func (c *localAppClient) UpdateGroupPolicy(ctx context.Context, groupRef string, patch appport.GroupPolicyPatch) (appport.GroupSummary, error) {
	resp, err := c.doGroupReq(ctx, group.Request{
		Op:          "group.policy",
		Group:       groupRef,
		PolicyPatch: groupPolicyPatchFromAppPort(&patch),
	})
	if err != nil {
		return appport.GroupSummary{}, err
	}
	if resp.Group == nil {
		return appport.GroupSummary{}, nil
	}
	return groupToAppPort(*resp.Group), nil
}

func (c *localAppClient) GetGroupHistory(ctx context.Context, req appport.GroupHistoryRequest) (appport.GroupHistoryResult, error) {
	resp, err := c.doGroupReq(ctx, group.Request{
		Op:        "group.history",
		Group:     req.Group,
		BeforeSeq: req.BeforeSeq,
		SinceSeq:  req.SinceSeq,
		Limit:     req.Limit,
	})
	if err != nil {
		return appport.GroupHistoryResult{}, err
	}
	msgs := make([]appport.GroupMessageSummary, 0, len(resp.Messages))
	for _, m := range resp.Messages {
		msgs = append(msgs, groupMessageToAppPort(m))
	}
	return appport.GroupHistoryResult{Messages: msgs, HasMore: resp.HasMore}, nil
}

func (c *localAppClient) GetGroupRound(ctx context.Context, groupRef, roundRef string) (appport.GroupRound, error) {
	resp, err := c.doGroupReq(ctx, group.Request{Op: "group.round", Group: groupRef, RoundRef: roundRef})
	if err != nil {
		return appport.GroupRound{}, err
	}
	if resp.Round == nil {
		return appport.GroupRound{}, nil
	}
	r := resp.Round
	msgs := make([]appport.GroupMessageSummary, 0, len(r.Messages))
	for _, m := range r.Messages {
		msgs = append(msgs, groupMessageToAppPort(m))
	}
	dispatches := make([]appport.GroupDispatch, 0, len(r.Dispatches))
	for _, d := range r.Dispatches {
		dispatches = append(dispatches, groupDispatchToAppPort(d))
	}
	return appport.GroupRound{
		Mode:       r.Mode,
		LoopGuard:  groupLoopGuardToAppPort(r.LoopGuard),
		Root:       r.Root,
		Goal:       groupGoalToAppPort(r.Goal),
		Messages:   msgs,
		Dispatches: dispatches,
		Budget:     r.Budget,
		Replied:    r.Replied,
		Skipped:    r.Skipped,
		Active:     r.Active,
		Failed:     r.Failed,
		Deadline:   r.Deadline,
	}, nil
}

func (c *localAppClient) ListRecentRounds(ctx context.Context, groupRef string, limit int) ([]appport.GroupRoundSummary, error) {
	resp, err := c.doGroupReq(ctx, group.Request{Op: "group.recent_rounds", Group: groupRef, Limit: limit})
	if err != nil {
		return nil, err
	}
	out := make([]appport.GroupRoundSummary, 0, len(resp.RecentRounds))
	for _, r := range resp.RecentRounds {
		out = append(out, appport.GroupRoundSummary{
			RootSeq:       r.RootSeq,
			RootCode:      r.RootCode,
			Intent:        r.Intent,
			SenderType:    r.SenderType,
			SenderAlias:   r.SenderAlias,
			Body:          r.Body,
			CreatedAt:     r.CreatedAt,
			MessageCount:  r.MessageCount,
			DecisionCount: r.DecisionCount,
			Replied:       r.Replied,
			Active:        r.Active,
			Failed:        r.Failed,
		})
	}
	return out, nil
}

func (c *localAppClient) SearchGroupMessages(ctx context.Context, groupRef, query string, limit int) ([]appport.GroupMessageSummary, error) {
	resp, err := c.doGroupReq(ctx, group.Request{Op: "group.search", Group: groupRef, Query: query, Limit: limit})
	if err != nil {
		return nil, err
	}
	out := make([]appport.GroupMessageSummary, 0, len(resp.Messages))
	for _, m := range resp.Messages {
		out = append(out, groupMessageToAppPort(m))
	}
	return out, nil
}

func (c *localAppClient) ListGroupDecisions(ctx context.Context, groupRef, roundRef string, limit int, includeSuperseded bool) ([]appport.GroupMessageSummary, error) {
	resp, err := c.doGroupReq(ctx, group.Request{
		Op:                "group.decisions",
		Group:             groupRef,
		RoundRef:          roundRef,
		Limit:             limit,
		IncludeSuperseded: includeSuperseded,
	})
	if err != nil {
		return nil, err
	}
	out := make([]appport.GroupMessageSummary, 0, len(resp.Messages))
	for _, m := range resp.Messages {
		out = append(out, groupMessageToAppPort(m))
	}
	return out, nil
}

func (c *localAppClient) PostGroupDecision(ctx context.Context, req appport.GroupDecisionRequest) (appport.GroupDecisionResult, error) {
	resp, err := c.doGroupReq(ctx, group.Request{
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
		out.Group = groupToAppPort(*resp.Group)
	}
	if resp.Message != nil {
		m := groupMessageToAppPort(*resp.Message)
		out.Message = &m
	}
	out.SupersededCodes = append([]string(nil), resp.SupersededCodes...)
	return out, nil
}

func (c *localAppClient) ListGroupDispatches(ctx context.Context, req appport.GroupDispatchesRequest) ([]appport.GroupDispatch, error) {
	resp, err := c.doGroupReq(ctx, group.Request{
		Op:         "group.dispatches",
		Group:      req.Group,
		FirstSeq:   req.FirstSeq,
		LastSeq:    req.LastSeq,
		ActiveOnly: req.ActiveOnly,
	})
	if err != nil {
		return nil, err
	}
	out := make([]appport.GroupDispatch, 0, len(resp.Dispatches))
	for _, d := range resp.Dispatches {
		out = append(out, groupDispatchToAppPort(d))
	}
	return out, nil
}

func (c *localAppClient) GetGroupLiveState(ctx context.Context, req appport.GroupLiveStateRequest) ([]appport.GroupDispatchLive, error) {
	resp, err := c.doGroupReq(ctx, group.Request{
		Op:         "group.live_state",
		Group:      req.Group,
		DispatchID: req.DispatchID,
		Targets:    append([]string(nil), req.Targets...),
	})
	if err != nil {
		return nil, err
	}
	out := make([]appport.GroupDispatchLive, 0, len(resp.LiveStates))
	for _, ls := range resp.LiveStates {
		out = append(out, appport.GroupDispatchLive{
			DispatchID:      ls.DispatchID,
			MemberID:        ls.MemberID,
			MemberAlias:     ls.MemberAlias,
			AgentID:         ls.AgentID,
			PaneUID:         ls.PaneUID,
			TriggerMsgCode:  ls.TriggerMsgCode,
			Status:          ls.Status,
			Phase:           ls.Phase,
			PhaseLabel:      ls.PhaseLabel,
			ThinkingPreview: ls.ThinkingPreview,
			ToolSummary:     ls.ToolSummary,
			ReplyPreview:    ls.ReplyPreview,
			PermissionText:  ls.PermissionText,
			StartedAt:       ls.StartedAt,
		})
	}
	return out, nil
}

func (c *localAppClient) ExportGroupMarkdown(ctx context.Context, groupRef string) (string, error) {
	resp, err := c.doGroupReq(ctx, group.Request{Op: "group.export", Group: groupRef})
	if err != nil {
		return "", err
	}
	return resp.Markdown, nil
}

func (c *localAppClient) BindGroupPane(ctx context.Context, paneID int, paneRef, groupID, title string) (appport.GroupBindResult, error) {
	resp, err := c.doGroupReq(ctx, group.Request{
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
		out.Group = groupToAppPort(*resp.Group)
	}
	out.PaneID = resp.PaneID
	out.PaneUID = resp.PaneUID
	return out, nil
}

// --- GroupCollabPort ---

func (c *localAppClient) SummarizeGroupRound(ctx context.Context, groupRef, roundRef, alias string) (appport.GroupPostResult, error) {
	resp, err := c.doGroupReq(ctx, group.Request{Op: "group.summarize", Group: groupRef, RoundRef: roundRef, Alias: alias})
	if err != nil {
		return appport.GroupPostResult{}, err
	}
	return groupPostResultToAppPort(resp), nil
}

func (c *localAppClient) CritiqueGroupRound(ctx context.Context, req appport.GroupCritiqueRequest) (appport.GroupPostResult, error) {
	resp, err := c.doGroupReq(ctx, group.Request{
		Op:        "group.critique",
		Group:     req.Group,
		RoundRef:  req.RoundRef,
		Targets:   append([]string(nil), req.Targets...),
		Anonymous: req.Anonymous,
	})
	if err != nil {
		return appport.GroupPostResult{}, err
	}
	return groupPostResultToAppPort(resp), nil
}

func (c *localAppClient) StartGroupCouncil(ctx context.Context, req appport.GroupCouncilRequest) (appport.GroupCouncilResult, error) {
	resp, err := c.doGroupReq(ctx, group.Request{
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
	post := groupPostResultToAppPort(resp)
	var council *appport.GroupCouncilStatus
	if resp.Council != nil {
		council = &appport.GroupCouncilStatus{
			RoundSeq:    resp.Council.RoundSeq,
			RootCode:    resp.Council.RootCode,
			Stage:       resp.Council.Stage,
			Anonymous:   resp.Council.Anonymous,
			Reviewers:   append([]string(nil), resp.Council.Reviewers...),
			Chair:       resp.Council.Chair,
			Aborted:     resp.Council.Aborted,
			AbortReason: resp.Council.AbortReason,
		}
	}
	return appport.GroupCouncilResult{
		Group:      post.Group,
		Message:    post.Message,
		Dispatches: post.Dispatches,
		Council:    council,
	}, nil
}

func (c *localAppClient) StartGroupGoal(ctx context.Context, req appport.GroupGoalRequest) (appport.GroupGoalResult, error) {
	resp, err := c.doGroupReq(ctx, group.Request{
		Op:              "group.goal",
		Group:           req.Group,
		GoalCoordinator: req.Coordinator,
		Body:            req.Objective,
		MaxWaves:        req.MaxWaves,
		PolicyPatch:     groupPolicyPatchFromAppPort(req.PolicyPatch),
	})
	if err != nil {
		return appport.GroupGoalResult{}, err
	}
	post := groupPostResultToAppPort(resp)
	return appport.GroupGoalResult{
		Group:      post.Group,
		Goal:       groupGoalToAppPort(resp.Goal),
		Message:    post.Message,
		Dispatches: post.Dispatches,
	}, nil
}

func (c *localAppClient) StartGroupTask(ctx context.Context, req appport.GroupStartTaskRequest) (appport.GroupStartTaskResult, error) {
	resp, err := c.doGroupReq(ctx, group.Request{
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

func (c *localAppClient) ContinueGroupRound(ctx context.Context, groupRef, roundRef string, extraHops int) (appport.GroupPostResult, error) {
	resp, err := c.doGroupReq(ctx, group.Request{Op: "group.continue", Group: groupRef, RoundRef: roundRef, ExtraHops: extraHops})
	if err != nil {
		return appport.GroupPostResult{}, err
	}
	return groupPostResultToAppPort(resp), nil
}

func (c *localAppClient) StopGroupDispatches(ctx context.Context, groupRef, roundRef, alias string) ([]appport.GroupDispatch, error) {
	resp, err := c.doGroupReq(ctx, group.Request{Op: "group.stop", Group: groupRef, RoundRef: roundRef, Alias: alias})
	if err != nil {
		return nil, err
	}
	out := make([]appport.GroupDispatch, 0, len(resp.Dispatches))
	for _, d := range resp.Dispatches {
		out = append(out, groupDispatchToAppPort(d))
	}
	return out, nil
}

func (c *localAppClient) RetryGroupDispatch(ctx context.Context, dispatchID string) (appport.GroupPostResult, error) {
	resp, err := c.doGroupReq(ctx, group.Request{Op: "group.retry", DispatchID: dispatchID})
	if err != nil {
		return appport.GroupPostResult{}, err
	}
	return groupPostResultToAppPort(resp), nil
}

func (c *localAppClient) UpdateGroupMember(ctx context.Context, req appport.GroupUpdateMemberRequest) (appport.GroupMemberSummary, error) {
	resp, err := c.doGroupReq(ctx, group.Request{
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
	return groupMemberToAppPort(*resp.Member), nil
}

func (c *localAppClient) ReopenGroupMember(ctx context.Context, groupRef, alias string, hidden *bool) (appport.GroupMemberSummary, error) {
	resp, err := c.doGroupReq(ctx, group.Request{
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
	return groupMemberToAppPort(*resp.Member), nil
}

func (c *localAppClient) WakeGroupMembersWithOpts(ctx context.Context, groupRef string, aliases []string, hidden *bool) (appport.GroupWakeResult, error) {
	resp, err := c.doGroupReq(ctx, group.Request{
		Op:            "group.wake",
		Group:         groupRef,
		Targets:       append([]string(nil), aliases...),
		ManagedHidden: hidden,
	})
	if err != nil {
		return appport.GroupWakeResult{}, err
	}
	return groupWakeResultToAppPort(groupRef, resp), nil
}

func (c *localAppClient) HideGroupPane(ctx context.Context, groupRef, paneRef string) (appport.GroupHideResult, error) {
	resp, err := c.doGroupReq(ctx, group.Request{Op: "group.hide", Group: groupRef, Pane: paneRef})
	if err != nil {
		return appport.GroupHideResult{}, err
	}
	return groupHideResultToAppPort(groupRef, resp), nil
}

func (c *localAppClient) CompactGroupMembers(ctx context.Context, groupRef, alias string) (int, error) {
	resp, err := c.doGroupReq(ctx, group.Request{Op: "group.compact", Group: groupRef, Alias: alias})
	if err != nil {
		return 0, err
	}
	return resp.CompactedMembers, nil
}

func (c *localAppClient) GetGroupMemberModels(ctx context.Context, groupRef, agentID, binaryPath string) (appport.GroupMemberModelsResult, error) {
	resp, err := c.doGroupReq(ctx, group.Request{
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
		Models:      append([]string(nil), resp.Models...),
		ModelLevels: resp.ModelLevels,
		Warning:     resp.Warning,
	}, nil
}
