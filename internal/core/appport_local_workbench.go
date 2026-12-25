package core

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/group"
)

// --- FilesPort ---

func (c *localAppClient) ListFilesTree(ctx context.Context, req appport.FilesTreeRequest) (appport.FilesTreeResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.FilesTreeResult{}, err
	}
	res, err := c.m.workbenchDomains().WorkbenchFilesTree(ctx, req)
	if err != nil {
		return appport.FilesTreeResult{}, mapControlErr(err)
	}
	return res, nil
}

func (c *localAppClient) ReadFilePreview(ctx context.Context, req appport.FilePreviewRequest) (appport.FilePreviewResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.FilePreviewResult{}, err
	}
	res, err := c.m.workbenchDomains().WorkbenchFilePreview(ctx, req)
	if err != nil {
		return appport.FilePreviewResult{}, mapControlErr(err)
	}
	return res, nil
}

func (c *localAppClient) SearchFiles(ctx context.Context, req appport.FileSearchRequest) (appport.FileSearchResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.FileSearchResult{}, err
	}
	res, err := c.m.workbenchDomains().WorkbenchFilesSearch(ctx, req)
	if err != nil {
		return appport.FileSearchResult{}, mapControlErr(err)
	}
	return res, nil
}

// --- GitPort ---

func (c *localAppClient) GitStatus(ctx context.Context, req appport.GitTargetRequest) (appport.GitStatusResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GitStatusResult{}, err
	}
	res, err := c.m.workbenchDomains().WorkbenchGitStatus(ctx, req)
	if err != nil {
		return appport.GitStatusResult{}, mapControlErr(err)
	}
	return res, nil
}

func (c *localAppClient) GitDiff(ctx context.Context, req appport.GitDiffRequest) (appport.GitDiffResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GitDiffResult{}, err
	}
	res, err := c.m.workbenchDomains().WorkbenchGitDiff(ctx, req)
	if err != nil {
		return appport.GitDiffResult{}, mapControlErr(err)
	}
	return res, nil
}

func (c *localAppClient) GitStage(ctx context.Context, req appport.GitStageRequest) (appport.GitActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GitActionResult{}, err
	}
	res, err := c.m.workbenchDomains().WorkbenchGitStage(ctx, req)
	if err != nil {
		return appport.GitActionResult{}, mapControlErr(err)
	}
	return res, nil
}

func (c *localAppClient) GitCommit(ctx context.Context, req appport.GitCommitRequest) (appport.GitActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GitActionResult{}, err
	}
	res, err := c.m.workbenchDomains().WorkbenchGitCommit(ctx, req)
	if err != nil {
		return appport.GitActionResult{}, mapControlErr(err)
	}
	return res, nil
}

func (c *localAppClient) GitBranches(ctx context.Context, req appport.GitTargetRequest) (appport.GitBranchesResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GitBranchesResult{}, err
	}
	res, err := c.m.workbenchDomains().WorkbenchGitBranches(ctx, req)
	if err != nil {
		return appport.GitBranchesResult{}, mapControlErr(err)
	}
	return res, nil
}

func (c *localAppClient) GitBranchAction(ctx context.Context, req appport.GitBranchActionRequest) (appport.GitActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GitActionResult{}, err
	}
	res, err := c.m.workbenchDomains().WorkbenchGitBranchAction(ctx, req)
	if err != nil {
		return appport.GitActionResult{}, mapControlErr(err)
	}
	return res, nil
}

func (c *localAppClient) GitLog(ctx context.Context, req appport.GitLogRequest) (appport.GitLogResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GitLogResult{}, err
	}
	res, err := c.m.workbenchDomains().WorkbenchGitLog(ctx, req)
	if err != nil {
		return appport.GitLogResult{}, mapControlErr(err)
	}
	return res, nil
}

func (c *localAppClient) ListWorktrees(ctx context.Context, req appport.GitTargetRequest) (appport.WorktreeListResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.WorktreeListResult{}, err
	}
	res, err := c.m.workbenchDomains().WorkbenchListWorktrees(ctx, req)
	if err != nil {
		return appport.WorktreeListResult{}, mapControlErr(err)
	}
	return res, nil
}

func (c *localAppClient) CreateWorktree(ctx context.Context, req appport.WorktreeCreateRequest) (appport.WorkspaceInfo, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.WorkspaceInfo{}, err
	}
	res, err := c.m.workbenchDomains().WorkbenchCreateWorktree(ctx, req)
	if err != nil {
		return appport.WorkspaceInfo{}, mapControlErr(err)
	}
	return res, nil
}

func (c *localAppClient) RemoveWorktree(ctx context.Context, req appport.WorktreeRemoveRequest) (appport.GitActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GitActionResult{}, err
	}
	res, err := c.m.workbenchDomains().WorkbenchRemoveWorktree(ctx, req)
	if err != nil {
		return appport.GitActionResult{}, mapControlErr(err)
	}
	return res, nil
}

// --- ConfigPort ---

func (c *localAppClient) GetConfig(ctx context.Context) (appport.ConfigSnapshot, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.ConfigSnapshot{}, err
	}
	res, err := c.m.workbenchDomains().WorkbenchGetConfig(ctx)
	if err != nil {
		return appport.ConfigSnapshot{}, mapControlErr(err)
	}
	return res, nil
}

func (c *localAppClient) UpdateConfig(ctx context.Context, req appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.ConfigSnapshot{}, err
	}
	res, err := c.m.workbenchDomains().WorkbenchUpdateConfig(ctx, req)
	if err != nil {
		return appport.ConfigSnapshot{}, mapControlErr(err)
	}
	return res, nil
}

func (c *localAppClient) ReloadConfig(ctx context.Context) (appport.ConfigSnapshot, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.ConfigSnapshot{}, err
	}
	res, err := c.m.workbenchDomains().WorkbenchReloadConfig(ctx)
	if err != nil {
		return appport.ConfigSnapshot{}, mapControlErr(err)
	}
	return res, nil
}

// --- GroupMemberPort ---

func (c *localAppClient) ListGroupCandidates(ctx context.Context, groupRef string) ([]appport.GroupCandidate, error) {
	if err := c.requireReady(ctx); err != nil {
		return nil, err
	}
	resp, err := c.m.Groups().Group(ctx, group.Request{Op: "group.candidates", Group: groupRef})
	if err != nil {
		return nil, mapControlErr(err)
	}
	out := make([]appport.GroupCandidate, 0, len(resp.Candidates))
	for _, cand := range resp.Candidates {
		out = append(out, appport.GroupCandidate{
			Kind:           cand.Kind,
			AgentID:        cand.AgentID,
			DisplayName:    cand.DisplayName,
			SuggestedAlias: cand.SuggestedAlias,
			PaneUID:        cand.PaneUID,
			PaneRef:        cand.PaneRef,
			WorkspaceRef:   cand.WorkspaceRef,
			WorkspaceTitle: cand.WorkspaceTitle,
			Branch:         cand.Branch,
			State:          cand.State,
			Unavailable:    cand.Unavailable,
			AlreadyInGroup: cand.AlreadyInGroup,
			SupportsHook:   cand.SupportsHook,
			Hooked:         cand.Hooked,
		})
	}
	return out, nil
}

func (c *localAppClient) AddGroupMember(ctx context.Context, req appport.GroupAddMemberRequest) (appport.GroupMemberSummary, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GroupMemberSummary{}, err
	}
	var adminPtr, skipPtr *bool
	if req.Admin {
		v := true
		adminPtr = &v
	}
	if req.SkipHistory {
		v := true
		skipPtr = &v
	}
	resp, err := c.m.Groups().Group(ctx, group.Request{
		Op:               "group.add_member",
		Group:            req.Group,
		AgentID:          req.AgentID,
		Pane:             req.Pane,
		Alias:            req.Alias,
		Role:             req.Role,
		Source:           req.Source,
		WorktreeMode:     req.WorktreeMode,
		ManagedHidden:    req.ManagedHidden,
		ProviderOverride: req.ProviderOverride,
		ModelOverride:    req.ModelOverride,
		ReasoningEffort:  req.ReasoningEffort,
		PrivilegeMode:    req.PrivilegeMode,
		Admin:            adminPtr,
		SkipHistory:      skipPtr,
		AutoSuffixAlias:  req.AutoSuffixAlias,
	})
	if err != nil {
		return appport.GroupMemberSummary{}, mapControlErr(err)
	}
	if resp.Member == nil {
		return appport.GroupMemberSummary{}, nil
	}
	return groupMemberToAppPort(*resp.Member), nil
}

func (c *localAppClient) RemoveGroupMember(ctx context.Context, req appport.GroupRemoveMemberRequest) (appport.GroupMemberSummary, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GroupMemberSummary{}, err
	}
	resp, err := c.m.Groups().Group(ctx, group.Request{
		Op:        "group.remove_member",
		Group:     req.Group,
		Alias:     req.Alias,
		ClosePane: req.ClosePane,
	})
	if err != nil {
		return appport.GroupMemberSummary{}, mapControlErr(err)
	}
	if resp.Member == nil {
		return appport.GroupMemberSummary{}, nil
	}
	return groupMemberToAppPort(*resp.Member), nil
}

func (c *localAppClient) UpdateGroupTopic(ctx context.Context, groupRef, topic string) (appport.GroupSummary, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GroupSummary{}, err
	}
	resp, err := c.m.Groups().Group(ctx, group.Request{Op: "group.topic", Group: groupRef, Topic: topic})
	if err != nil {
		return appport.GroupSummary{}, mapControlErr(err)
	}
	if resp.Group == nil {
		return appport.GroupSummary{}, nil
	}
	return groupToAppPort(*resp.Group), nil
}

func (c *localAppClient) ArchiveGroup(ctx context.Context, groupRef string, archive bool) (appport.GroupSummary, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GroupSummary{}, err
	}
	op := "group.unarchive"
	if archive {
		op = "group.archive"
	}
	resp, err := c.m.Groups().Group(ctx, group.Request{Op: op, Group: groupRef})
	if err != nil {
		return appport.GroupSummary{}, mapControlErr(err)
	}
	if resp.Group == nil {
		return appport.GroupSummary{}, nil
	}
	return groupToAppPort(*resp.Group), nil
}

func (c *localAppClient) DeleteGroup(ctx context.Context, groupRef string) (appport.GroupSummary, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GroupSummary{}, err
	}
	resp, err := c.m.Groups().Group(ctx, group.Request{Op: "group.delete", Group: groupRef})
	if err != nil {
		return appport.GroupSummary{}, mapControlErr(err)
	}
	if resp.Group == nil {
		return appport.GroupSummary{}, nil
	}
	return groupToAppPort(*resp.Group), nil
}

func (c *localAppClient) WakeGroupMembers(ctx context.Context, groupRef string, aliases []string) (appport.GroupWakeResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GroupWakeResult{}, err
	}
	resp, err := c.m.Groups().Group(ctx, group.Request{
		Op:      "group.wake",
		Group:   groupRef,
		Targets: append([]string(nil), aliases...),
	})
	if err != nil {
		return appport.GroupWakeResult{}, mapControlErr(err)
	}
	out := appport.GroupWakeResult{GroupID: groupRef}
	if resp.WakeResult != nil {
		wr := resp.WakeResult
		out.GroupID = wr.GroupID
		out.ResumedCount = wr.ResumedCount
		out.AlreadyOnline = wr.AlreadyOnline
		out.AlreadyWaking = wr.AlreadyWaking
		for _, m := range wr.Woken {
			out.Woken = append(out.Woken, groupMemberToAppPort(m))
		}
		for _, f := range wr.Failed {
			out.Failed = append(out.Failed, appport.GroupMemberFailure{MemberID: f.MemberID, Alias: f.Alias, Error: f.Error})
		}
	}
	return out, nil
}

func (c *localAppClient) HideGroupMembers(ctx context.Context, groupRef string, aliases []string) (appport.GroupHideResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GroupHideResult{}, err
	}
	resp, err := c.m.Groups().Group(ctx, group.Request{
		Op:      "group.hide",
		Group:   groupRef,
		Targets: append([]string(nil), aliases...),
	})
	if err != nil {
		return appport.GroupHideResult{}, mapControlErr(err)
	}
	out := appport.GroupHideResult{GroupID: groupRef}
	if resp.HideResult != nil {
		hr := resp.HideResult
		out.GroupID = hr.GroupID
		out.Hidden = append([]string(nil), hr.Hidden...)
		out.AlreadyHidden = hr.AlreadyHidden
		out.Offline = hr.Offline
		for _, f := range hr.Failed {
			out.Failed = append(out.Failed, appport.GroupMemberFailure{MemberID: f.MemberID, Alias: f.Alias, Error: f.Error})
		}
	}
	return out, nil
}
