package client

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

// --- FilesPort ---

func (c *RPCClient) ListFilesTree(ctx context.Context, req appport.FilesTreeRequest) (appport.FilesTreeResult, error) {
	var resp daemon.MuxFilesTreeResponse
	if err := c.control(ctx, daemon.ActionMuxFilesTree, daemon.MuxFilesTreeRequest{
		Workspace:   req.Workspace,
		WorkspaceID: req.WorkspaceID,
		Filter:      req.Filter,
		Expanded:    append([]string(nil), req.Expanded...),
		Limit:       req.Limit,
	}, &resp); err != nil {
		return appport.FilesTreeResult{}, mapRPCErr(err)
	}
	entries := make([]appport.FilesTreeEntry, 0, len(resp.Entries))
	for _, e := range resp.Entries {
		entries = append(entries, appport.FilesTreeEntry{
			Path:     e.Path,
			RelPath:  e.RelPath,
			Name:     e.Name,
			Depth:    e.Depth,
			Dir:      e.Dir,
			Expanded: e.Expanded,
		})
	}
	return appport.FilesTreeResult{
		WorkspaceID:  resp.WorkspaceID,
		WorkspaceRef: resp.WorkspaceRef,
		Root:         resp.Root,
		Entries:      entries,
		Truncated:    resp.Truncated,
	}, nil
}

func (c *RPCClient) ReadFilePreview(ctx context.Context, req appport.FilePreviewRequest) (appport.FilePreviewResult, error) {
	var resp daemon.MuxFilePreviewResponse
	if err := c.control(ctx, daemon.ActionMuxFilesPreview, daemon.MuxFilePreviewRequest{
		Workspace:   req.Workspace,
		WorkspaceID: req.WorkspaceID,
		Path:        req.Path,
		MaxBytes:    req.MaxBytes,
		StartLine:   req.StartLine,
		MaxLines:    req.MaxLines,
	}, &resp); err != nil {
		return appport.FilePreviewResult{}, mapRPCErr(err)
	}
	lines := resp.Lines
	if lines == nil {
		lines = []string{}
	}
	return appport.FilePreviewResult{
		WorkspaceID: resp.WorkspaceID,
		Root:        resp.Root,
		Path:        resp.Path,
		RelPath:     resp.RelPath,
		Lines:       lines,
		TotalLines:  resp.TotalLines,
		StartLine:   resp.StartLine,
		Size:        resp.Size,
		Truncated:   resp.Truncated,
		Binary:      resp.Binary,
		Language:    resp.Language,
	}, nil
}

func (c *RPCClient) SearchFiles(ctx context.Context, req appport.FileSearchRequest) (appport.FileSearchResult, error) {
	var resp daemon.MuxFileSearchResponse
	if err := c.control(ctx, daemon.ActionMuxFilesSearch, daemon.MuxFileSearchRequest{
		Workspace:     req.Workspace,
		WorkspaceID:   req.WorkspaceID,
		Query:         req.Query,
		CaseSensitive: req.CaseSensitive,
		Regex:         req.Regex,
		Include:       req.Include,
		Exclude:       req.Exclude,
		Limit:         req.Limit,
	}, &resp); err != nil {
		return appport.FileSearchResult{}, mapRPCErr(err)
	}
	hits := make([]appport.FileSearchHit, 0, len(resp.Hits))
	for _, h := range resp.Hits {
		hits = append(hits, appport.FileSearchHit{
			Path:    h.Path,
			RelPath: h.RelPath,
			Line:    h.Line,
			Column:  h.Column,
			Text:    h.Text,
		})
	}
	return appport.FileSearchResult{
		WorkspaceID: resp.WorkspaceID,
		Root:        resp.Root,
		Query:       resp.Query,
		Hits:        hits,
		Truncated:   resp.Truncated,
	}, nil
}

// --- GitPort ---

func toAppPortGitAction(resp daemon.MuxGitActionResponse) appport.GitActionResult {
	return appport.GitActionResult{
		OK:          resp.OK,
		WorkspaceID: resp.WorkspaceID,
		Op:          resp.Op,
		Branch:      resp.Branch,
		Message:     resp.Message,
	}
}

func (c *RPCClient) GitStatus(ctx context.Context, req appport.GitTargetRequest) (appport.GitStatusResult, error) {
	var resp daemon.MuxGitStatusResponse
	if err := c.control(ctx, daemon.ActionMuxGitStatus, daemon.MuxGitTargetRequest{
		Workspace:   req.Workspace,
		WorkspaceID: req.WorkspaceID,
	}, &resp); err != nil {
		return appport.GitStatusResult{}, mapRPCErr(err)
	}
	files := make([]appport.GitFileStatus, 0, len(resp.Files))
	for _, f := range resp.Files {
		files = append(files, appport.GitFileStatus{
			Path:       f.Path,
			OldPath:    f.OldPath,
			Index:      f.Index,
			Worktree:   f.Worktree,
			Staged:     f.Staged,
			Changed:    f.Changed,
			Untracked:  f.Untracked,
			Conflicted: f.Conflicted,
		})
	}
	return appport.GitStatusResult{
		WorkspaceID:     resp.WorkspaceID,
		WorkspaceRef:    resp.WorkspaceRef,
		Root:            resp.Root,
		Branch:          resp.Branch,
		Head:            resp.Head,
		Upstream:        resp.Upstream,
		Ahead:           resp.Ahead,
		Behind:          resp.Behind,
		Detached:        resp.Detached,
		HasCommits:      resp.HasCommits,
		MergeInProgress: resp.MergeInProgress,
		Files:           files,
	}, nil
}

func (c *RPCClient) GitDiff(ctx context.Context, req appport.GitDiffRequest) (appport.GitDiffResult, error) {
	var resp daemon.MuxGitDiffResponse
	if err := c.control(ctx, daemon.ActionMuxGitDiff, daemon.MuxGitDiffRequest{
		Workspace:   req.Workspace,
		WorkspaceID: req.WorkspaceID,
		Path:        req.Path,
		Staged:      req.Staged,
	}, &resp); err != nil {
		return appport.GitDiffResult{}, mapRPCErr(err)
	}
	return appport.GitDiffResult{
		WorkspaceID: resp.WorkspaceID,
		Path:        resp.Path,
		Staged:      resp.Staged,
		Diff:        resp.Diff,
		Truncated:   resp.Truncated,
	}, nil
}

func (c *RPCClient) GitStage(ctx context.Context, req appport.GitStageRequest) (appport.GitActionResult, error) {
	var resp daemon.MuxGitActionResponse
	if err := c.control(ctx, daemon.ActionMuxGitStage, daemon.MuxGitStageRequest{
		Workspace:   req.Workspace,
		WorkspaceID: req.WorkspaceID,
		Op:          req.Op,
		Path:        req.Path,
	}, &resp); err != nil {
		return appport.GitActionResult{}, mapRPCErr(err)
	}
	return toAppPortGitAction(resp), nil
}

func (c *RPCClient) GitCommit(ctx context.Context, req appport.GitCommitRequest) (appport.GitActionResult, error) {
	var resp daemon.MuxGitActionResponse
	if err := c.control(ctx, daemon.ActionMuxGitCommit, daemon.MuxGitCommitRequest{
		Workspace:   req.Workspace,
		WorkspaceID: req.WorkspaceID,
		Message:     req.Message,
		Amend:       req.Amend,
	}, &resp); err != nil {
		return appport.GitActionResult{}, mapRPCErr(err)
	}
	return toAppPortGitAction(resp), nil
}

func (c *RPCClient) GitBranches(ctx context.Context, req appport.GitTargetRequest) (appport.GitBranchesResult, error) {
	var resp daemon.MuxGitBranchesResponse
	if err := c.control(ctx, daemon.ActionMuxGitBranches, daemon.MuxGitTargetRequest{
		Workspace:   req.Workspace,
		WorkspaceID: req.WorkspaceID,
	}, &resp); err != nil {
		return appport.GitBranchesResult{}, mapRPCErr(err)
	}
	branches := make([]appport.GitBranchInfo, 0, len(resp.Branches))
	for _, b := range resp.Branches {
		branches = append(branches, appport.GitBranchInfo{
			Name:     b.Name,
			Ref:      b.Ref,
			Upstream: b.Upstream,
			Hash:     b.Hash,
			Subject:  b.Subject,
			Worktree: b.Worktree,
			Current:  b.Current,
			Remote:   b.Remote,
		})
	}
	return appport.GitBranchesResult{
		WorkspaceID: resp.WorkspaceID,
		Root:        resp.Root,
		Branches:    branches,
	}, nil
}

func (c *RPCClient) GitBranchAction(ctx context.Context, req appport.GitBranchActionRequest) (appport.GitActionResult, error) {
	var resp daemon.MuxGitActionResponse
	if err := c.control(ctx, daemon.ActionMuxGitBranch, daemon.MuxGitBranchActionRequest{
		Workspace:   req.Workspace,
		WorkspaceID: req.WorkspaceID,
		Op:          req.Op,
		Name:        req.Name,
		NewName:     req.NewName,
		From:        req.From,
		SwitchTo:    req.SwitchTo,
	}, &resp); err != nil {
		return appport.GitActionResult{}, mapRPCErr(err)
	}
	return toAppPortGitAction(resp), nil
}

func (c *RPCClient) GitLog(ctx context.Context, req appport.GitLogRequest) (appport.GitLogResult, error) {
	var resp daemon.MuxGitLogResponse
	if err := c.control(ctx, daemon.ActionMuxGitLog, daemon.MuxGitLogRequest{
		Workspace:   req.Workspace,
		WorkspaceID: req.WorkspaceID,
		Path:        req.Path,
		Limit:       req.Limit,
	}, &resp); err != nil {
		return appport.GitLogResult{}, mapRPCErr(err)
	}
	commits := make([]appport.GitCommitSummary, 0, len(resp.Commits))
	for _, cm := range resp.Commits {
		commits = append(commits, appport.GitCommitSummary{
			Hash:    cm.Hash,
			Author:  cm.Author,
			Age:     cm.Age,
			Date:    cm.Date,
			Refs:    cm.Refs,
			Subject: cm.Subject,
		})
	}
	return appport.GitLogResult{
		WorkspaceID: resp.WorkspaceID,
		Root:        resp.Root,
		Commits:     commits,
	}, nil
}

func (c *RPCClient) ListWorktrees(ctx context.Context, req appport.GitTargetRequest) (appport.WorktreeListResult, error) {
	var resp daemon.MuxWorktreeListResponse
	if err := c.control(ctx, daemon.ActionMuxWorktreeList, daemon.MuxGitTargetRequest{
		Workspace:   req.Workspace,
		WorkspaceID: req.WorkspaceID,
	}, &resp); err != nil {
		return appport.WorktreeListResult{}, mapRPCErr(err)
	}
	wts := make([]appport.WorktreeInfo, 0, len(resp.Worktrees))
	for _, wt := range resp.Worktrees {
		wts = append(wts, appport.WorktreeInfo{
			Path:         wt.Path,
			HEAD:         wt.HEAD,
			Branch:       wt.Branch,
			Bare:         wt.Bare,
			Detached:     wt.Detached,
			Locked:       wt.Locked,
			Prunable:     wt.Prunable,
			IsMain:       wt.IsMain,
			WorkspaceID:  wt.WorkspaceID,
			WorkspaceRef: wt.WorkspaceRef,
		})
	}
	return appport.WorktreeListResult{Root: resp.Root, Worktrees: wts}, nil
}

func (c *RPCClient) CreateWorktree(ctx context.Context, req appport.WorktreeCreateRequest) (appport.WorkspaceInfo, error) {
	var resp daemon.MuxWorktreeCreateResponse
	if err := c.control(ctx, daemon.ActionMuxWorktreeCreate, daemon.MuxWorktreeCreateRequest{
		Name:        req.Name,
		BaseRef:     req.BaseRef,
		InitialKind: req.InitialKind,
		NoSetup:     req.NoSetup,
	}, &resp); err != nil {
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
	if err := c.control(ctx, daemon.ActionMuxWorktreeRemove, daemon.MuxWorktreeRemoveRequest{
		Target:     req.Target,
		Force:      req.Force,
		NoTeardown: req.NoTeardown,
	}, &resp); err != nil {
		return appport.GitActionResult{}, mapRPCErr(err)
	}
	return toAppPortGitAction(resp), nil
}

// --- ConfigPort ---

func toAppPortConfigSnapshot(resp daemon.MuxConfigSnapshot) appport.ConfigSnapshot {
	providers := make([]appport.ProviderSummary, 0, len(resp.Providers))
	for _, p := range resp.Providers {
		providers = append(providers, appport.ProviderSummary{
			ID:         p.ID,
			Name:       p.Name,
			Kind:       p.Kind,
			BaseURL:    p.BaseURL,
			APIKeyEnv:  p.APIKeyEnv,
			HasAPIKey:  p.HasAPIKey,
			Disabled:   p.Disabled,
			ModelCount: p.ModelCount,
		})
	}
	models := make([]appport.ModelSummary, 0, len(resp.Models))
	for _, m := range resp.Models {
		models = append(models, appport.ModelSummary{
			ProviderID:       m.ProviderID,
			ModelID:          m.ModelID,
			Name:             m.Name,
			ContextWindow:    m.ContextWindow,
			MaxOutputTokens:  m.MaxOutputTokens,
			SupportsThinking: m.SupportsThinking,
			SupportsTools:    m.SupportsTools,
			Disabled:         m.Disabled,
			IsDefault:        m.IsDefault,
		})
	}
	themes := append([]string(nil), resp.AvailableThemes...)
	if themes == nil {
		themes = []string{}
	}
	return appport.ConfigSnapshot{
		ConfigPath:           resp.ConfigPath,
		ProjectConfigPath:    resp.ProjectConfigPath,
		UserName:             resp.UserName,
		DefaultAgent:         resp.DefaultAgent,
		DefaultProvider:      resp.DefaultProvider,
		DefaultModel:         resp.DefaultModel,
		DefaultMode:          resp.DefaultMode,
		ReasoningEffort:      resp.ReasoningEffort,
		ThemeName:            resp.ThemeName,
		ThemeMode:            resp.ThemeMode,
		MouseCapture:         resp.MouseCapture,
		SidebarShowPanes:     resp.SidebarShowPanes,
		ActivityIcons:        resp.ActivityIcons,
		DesktopNotifications: resp.DesktopNotifications,
		TerminalScrollback:   resp.TerminalScrollback,
		SessionRestore:       resp.SessionRestore,
		Shell:                resp.Shell,
		WorkspaceRoot:        resp.WorkspaceRoot,
		WorkspaceTrusted:     resp.WorkspaceTrusted,
		AvailableThemes:      themes,
		Providers:            providers,
		Models:               models,
	}
}

func (c *RPCClient) GetConfig(ctx context.Context) (appport.ConfigSnapshot, error) {
	var resp daemon.MuxConfigSnapshot
	if err := c.control(ctx, daemon.ActionMuxConfigGet, struct{}{}, &resp); err != nil {
		return appport.ConfigSnapshot{}, mapRPCErr(err)
	}
	return toAppPortConfigSnapshot(resp), nil
}

func (c *RPCClient) UpdateConfig(ctx context.Context, req appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error) {
	var resp daemon.MuxConfigSnapshot
	if err := c.control(ctx, daemon.ActionMuxConfigUpdate, daemon.MuxConfigUpdateRequest{
		UserName:             req.UserName,
		ThemeName:            req.ThemeName,
		ThemeMode:            req.ThemeMode,
		MouseCapture:         req.MouseCapture,
		SidebarShowPanes:     req.SidebarShowPanes,
		ActivityIcons:        req.ActivityIcons,
		DesktopNotifications: req.DesktopNotifications,
		TerminalScrollback:   req.TerminalScrollback,
		DefaultProvider:      req.DefaultProvider,
		DefaultModel:         req.DefaultModel,
		DefaultMode:          req.DefaultMode,
		ReasoningEffort:      req.ReasoningEffort,
		TrustWorkspace:       req.TrustWorkspace,
		Persist:              req.Persist,
	}, &resp); err != nil {
		return appport.ConfigSnapshot{}, mapRPCErr(err)
	}
	return toAppPortConfigSnapshot(resp), nil
}

func (c *RPCClient) ReloadConfig(ctx context.Context) (appport.ConfigSnapshot, error) {
	var resp daemon.MuxConfigSnapshot
	if err := c.control(ctx, daemon.ActionMuxConfigReload, struct{}{}, &resp); err != nil {
		return appport.ConfigSnapshot{}, mapRPCErr(err)
	}
	return toAppPortConfigSnapshot(resp), nil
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
