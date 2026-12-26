package client

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

// --- FilesPort ---

func (c *RPCClient) ListFilesTree(ctx context.Context, req appport.FilesTreeRequest) (appport.FilesTreeResult, error) {
	var resp daemon.MuxFilesTreeResponse
	if err := c.control(ctx, daemon.ActionMuxFilesTree, req, &resp); err != nil {
		return appport.FilesTreeResult{}, mapRPCErr(err)
	}
	if resp.Entries == nil {
		resp.Entries = []appport.FilesTreeEntry{}
	}
	return resp, nil
}

func (c *RPCClient) ReadFilePreview(ctx context.Context, req appport.FilePreviewRequest) (appport.FilePreviewResult, error) {
	var resp daemon.MuxFilePreviewResponse
	if err := c.control(ctx, daemon.ActionMuxFilesPreview, req, &resp); err != nil {
		return appport.FilePreviewResult{}, mapRPCErr(err)
	}
	if resp.Lines == nil {
		resp.Lines = []string{}
	}
	return resp, nil
}

func (c *RPCClient) SearchFiles(ctx context.Context, req appport.FileSearchRequest) (appport.FileSearchResult, error) {
	var resp daemon.MuxFileSearchResponse
	if err := c.control(ctx, daemon.ActionMuxFilesSearch, req, &resp); err != nil {
		return appport.FileSearchResult{}, mapRPCErr(err)
	}
	if resp.Hits == nil {
		resp.Hits = []appport.FileSearchHit{}
	}
	return resp, nil
}

// --- GitPort ---

func (c *RPCClient) GitStatus(ctx context.Context, req appport.GitTargetRequest) (appport.GitStatusResult, error) {
	var resp daemon.MuxGitStatusResponse
	if err := c.control(ctx, daemon.ActionMuxGitStatus, req, &resp); err != nil {
		return appport.GitStatusResult{}, mapRPCErr(err)
	}
	if resp.Files == nil {
		resp.Files = []appport.GitFileStatus{}
	}
	return resp, nil
}

func (c *RPCClient) GitDiff(ctx context.Context, req appport.GitDiffRequest) (appport.GitDiffResult, error) {
	var resp daemon.MuxGitDiffResponse
	if err := c.control(ctx, daemon.ActionMuxGitDiff, req, &resp); err != nil {
		return appport.GitDiffResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) GitStage(ctx context.Context, req appport.GitStageRequest) (appport.GitActionResult, error) {
	var resp daemon.MuxGitActionResponse
	if err := c.control(ctx, daemon.ActionMuxGitStage, req, &resp); err != nil {
		return appport.GitActionResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) GitCommit(ctx context.Context, req appport.GitCommitRequest) (appport.GitActionResult, error) {
	var resp daemon.MuxGitActionResponse
	if err := c.control(ctx, daemon.ActionMuxGitCommit, req, &resp); err != nil {
		return appport.GitActionResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) GitBranches(ctx context.Context, req appport.GitTargetRequest) (appport.GitBranchesResult, error) {
	var resp daemon.MuxGitBranchesResponse
	if err := c.control(ctx, daemon.ActionMuxGitBranches, req, &resp); err != nil {
		return appport.GitBranchesResult{}, mapRPCErr(err)
	}
	if resp.Branches == nil {
		resp.Branches = []appport.GitBranchInfo{}
	}
	return resp, nil
}

func (c *RPCClient) GitBranchAction(ctx context.Context, req appport.GitBranchActionRequest) (appport.GitActionResult, error) {
	var resp daemon.MuxGitActionResponse
	if err := c.control(ctx, daemon.ActionMuxGitBranch, req, &resp); err != nil {
		return appport.GitActionResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) GitLog(ctx context.Context, req appport.GitLogRequest) (appport.GitLogResult, error) {
	var resp daemon.MuxGitLogResponse
	if err := c.control(ctx, daemon.ActionMuxGitLog, req, &resp); err != nil {
		return appport.GitLogResult{}, mapRPCErr(err)
	}
	if resp.Commits == nil {
		resp.Commits = []appport.GitCommitSummary{}
	}
	return resp, nil
}

func (c *RPCClient) ListWorktrees(ctx context.Context, req appport.GitTargetRequest) (appport.WorktreeListResult, error) {
	var resp daemon.MuxWorktreeListResponse
	if err := c.control(ctx, daemon.ActionMuxWorktreeList, req, &resp); err != nil {
		return appport.WorktreeListResult{}, mapRPCErr(err)
	}
	if resp.Worktrees == nil {
		resp.Worktrees = []appport.WorktreeInfo{}
	}
	return resp, nil
}

func (c *RPCClient) CreateWorktree(ctx context.Context, req appport.WorktreeCreateRequest) (appport.WorkspaceInfo, error) {
	var resp daemon.MuxWorktreeCreateResponse
	if err := c.control(ctx, daemon.ActionMuxWorktreeCreate, req, &resp); err != nil {
		return appport.WorkspaceInfo{}, mapRPCErr(err)
	}
	info := toWorkspaceInfo(resp.Workspace)
	if info.ActivePaneUID == "" && resp.ActivePaneUID != "" {
		info.ActivePaneUID = resp.ActivePaneUID
	}
	return info, nil
}

func (c *RPCClient) RemoveWorktree(ctx context.Context, req appport.WorktreeRemoveRequest) (appport.GitActionResult, error) {
	var resp daemon.MuxGitActionResponse
	if err := c.control(ctx, daemon.ActionMuxWorktreeRemove, req, &resp); err != nil {
		if wce, ok := decodeWorktreeChangedErr(err); ok {
			return appport.GitActionResult{}, wce
		}
		return appport.GitActionResult{}, mapRPCErr(err)
	}
	return resp, nil
}

// --- ConfigPort ---

func normalizeConfigSnapshot(resp appport.ConfigSnapshot) appport.ConfigSnapshot {
	if resp.AvailableThemes == nil {
		resp.AvailableThemes = []string{}
	}
	if resp.Providers == nil {
		resp.Providers = []appport.ProviderSummary{}
	}
	if resp.Models == nil {
		resp.Models = []appport.ModelSummary{}
	}
	return resp
}

func (c *RPCClient) GetConfig(ctx context.Context) (appport.ConfigSnapshot, error) {
	var resp daemon.MuxConfigSnapshot
	if err := c.control(ctx, daemon.ActionMuxConfigGet, struct{}{}, &resp); err != nil {
		return appport.ConfigSnapshot{}, mapRPCErr(err)
	}
	return normalizeConfigSnapshot(resp), nil
}

func (c *RPCClient) UpdateConfig(ctx context.Context, req appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error) {
	var resp daemon.MuxConfigSnapshot
	if err := c.control(ctx, daemon.ActionMuxConfigUpdate, req, &resp); err != nil {
		return appport.ConfigSnapshot{}, mapRPCErr(err)
	}
	return normalizeConfigSnapshot(resp), nil
}

func (c *RPCClient) ReloadConfig(ctx context.Context) (appport.ConfigSnapshot, error) {
	var resp daemon.MuxConfigSnapshot
	if err := c.control(ctx, daemon.ActionMuxConfigReload, struct{}{}, &resp); err != nil {
		return appport.ConfigSnapshot{}, mapRPCErr(err)
	}
	return normalizeConfigSnapshot(resp), nil
}

// --- GroupMemberPort (pure JSON over daemon.ActionMuxGroup; zero SQLite/group imports) ---

type rpcGroupMemberRequest struct {
	Op               string   `json:"op"`
	Group            string   `json:"group,omitempty"`
	Topic            string   `json:"topic,omitempty"`
	AgentID          string   `json:"agentId,omitempty"`
	Pane             string   `json:"pane,omitempty"`
	Alias            string   `json:"alias,omitempty"`
	Role             string   `json:"role,omitempty"`
	Source           string   `json:"source,omitempty"`
	WorktreeMode     string   `json:"worktreeMode,omitempty"`
	ManagedHidden    *bool    `json:"managedHidden,omitempty"`
	ProviderOverride string   `json:"providerOverride,omitempty"`
	ModelOverride    string   `json:"modelOverride,omitempty"`
	ReasoningEffort  string   `json:"reasoningEffort,omitempty"`
	PrivilegeMode    string   `json:"privilegeMode,omitempty"`
	Admin            *bool    `json:"admin,omitempty"`
	SkipHistory      *bool    `json:"skipHistory,omitempty"`
	AutoSuffixAlias  bool     `json:"autoSuffixAlias,omitempty"`
	ClosePane        bool     `json:"closePane,omitempty"`
	Targets          []string `json:"targets,omitempty"`
}

type rpcGroupMemberResponse struct {
	OK         bool                        `json:"ok"`
	Group      *appport.GroupSummary       `json:"group,omitempty"`
	Member     *appport.GroupMemberSummary `json:"member,omitempty"`
	Candidates []appport.GroupCandidate    `json:"candidates,omitempty"`
	WakeResult *appport.GroupWakeResult    `json:"wakeResult,omitempty"`
	HideResult *appport.GroupHideResult    `json:"hideResult,omitempty"`
}

func (c *RPCClient) ListGroupCandidates(ctx context.Context, groupRef string) ([]appport.GroupCandidate, error) {
	var resp rpcGroupMemberResponse
	if err := c.control(ctx, daemon.ActionMuxGroup, rpcGroupMemberRequest{
		Op:    "group.candidates",
		Group: groupRef,
	}, &resp); err != nil {
		return nil, mapRPCErr(err)
	}
	if resp.Candidates == nil {
		return []appport.GroupCandidate{}, nil
	}
	return resp.Candidates, nil
}

func (c *RPCClient) AddGroupMember(ctx context.Context, req appport.GroupAddMemberRequest) (appport.GroupMemberSummary, error) {
	var adminPtr, skipPtr *bool
	if req.Admin {
		v := true
		adminPtr = &v
	}
	if req.SkipHistory {
		v := true
		skipPtr = &v
	}
	var resp rpcGroupMemberResponse
	if err := c.control(ctx, daemon.ActionMuxGroup, rpcGroupMemberRequest{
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
	}, &resp); err != nil {
		return appport.GroupMemberSummary{}, mapRPCErr(err)
	}
	if resp.Member == nil {
		return appport.GroupMemberSummary{}, nil
	}
	return *resp.Member, nil
}

func (c *RPCClient) RemoveGroupMember(ctx context.Context, req appport.GroupRemoveMemberRequest) (appport.GroupMemberSummary, error) {
	var resp rpcGroupMemberResponse
	if err := c.control(ctx, daemon.ActionMuxGroup, rpcGroupMemberRequest{
		Op:        "group.remove_member",
		Group:     req.Group,
		Alias:     req.Alias,
		ClosePane: req.ClosePane,
	}, &resp); err != nil {
		return appport.GroupMemberSummary{}, mapRPCErr(err)
	}
	if resp.Member == nil {
		return appport.GroupMemberSummary{}, nil
	}
	return *resp.Member, nil
}

func (c *RPCClient) UpdateGroupTopic(ctx context.Context, groupRef, topic string) (appport.GroupSummary, error) {
	var resp rpcGroupMemberResponse
	if err := c.control(ctx, daemon.ActionMuxGroup, rpcGroupMemberRequest{
		Op:    "group.topic",
		Group: groupRef,
		Topic: topic,
	}, &resp); err != nil {
		return appport.GroupSummary{}, mapRPCErr(err)
	}
	if resp.Group == nil {
		return appport.GroupSummary{}, nil
	}
	return *resp.Group, nil
}

func (c *RPCClient) ArchiveGroup(ctx context.Context, groupRef string, archive bool) (appport.GroupSummary, error) {
	op := "group.unarchive"
	if archive {
		op = "group.archive"
	}
	var resp rpcGroupMemberResponse
	if err := c.control(ctx, daemon.ActionMuxGroup, rpcGroupMemberRequest{
		Op:    op,
		Group: groupRef,
	}, &resp); err != nil {
		return appport.GroupSummary{}, mapRPCErr(err)
	}
	if resp.Group == nil {
		return appport.GroupSummary{}, nil
	}
	return *resp.Group, nil
}

func (c *RPCClient) DeleteGroup(ctx context.Context, groupRef string) (appport.GroupSummary, error) {
	var resp rpcGroupMemberResponse
	if err := c.control(ctx, daemon.ActionMuxGroup, rpcGroupMemberRequest{
		Op:    "group.delete",
		Group: groupRef,
	}, &resp); err != nil {
		return appport.GroupSummary{}, mapRPCErr(err)
	}
	if resp.Group == nil {
		return appport.GroupSummary{}, nil
	}
	return *resp.Group, nil
}

func (c *RPCClient) WakeGroupMembers(ctx context.Context, groupRef string, aliases []string) (appport.GroupWakeResult, error) {
	var resp rpcGroupMemberResponse
	if err := c.control(ctx, daemon.ActionMuxGroup, rpcGroupMemberRequest{
		Op:      "group.wake",
		Group:   groupRef,
		Targets: append([]string(nil), aliases...),
	}, &resp); err != nil {
		return appport.GroupWakeResult{}, mapRPCErr(err)
	}
	if resp.WakeResult == nil {
		return appport.GroupWakeResult{GroupID: groupRef}, nil
	}
	return *resp.WakeResult, nil
}

func (c *RPCClient) HideGroupMembers(ctx context.Context, groupRef string, aliases []string) (appport.GroupHideResult, error) {
	var resp rpcGroupMemberResponse
	if err := c.control(ctx, daemon.ActionMuxGroup, rpcGroupMemberRequest{
		Op:      "group.hide",
		Group:   groupRef,
		Targets: append([]string(nil), aliases...),
	}, &resp); err != nil {
		return appport.GroupHideResult{}, mapRPCErr(err)
	}
	if resp.HideResult == nil {
		return appport.GroupHideResult{GroupID: groupRef}, nil
	}
	return *resp.HideResult, nil
}
