package muxrpc

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

// FilesBackend serves read-only workspace tree, preview, and content search queries.
type FilesBackend interface {
	WorkbenchFilesTree(ctx context.Context, req appport.FilesTreeRequest) (appport.FilesTreeResult, error)
	WorkbenchFilePreview(ctx context.Context, req appport.FilePreviewRequest) (appport.FilePreviewResult, error)
	WorkbenchFilesSearch(ctx context.Context, req appport.FileSearchRequest) (appport.FileSearchResult, error)
}

// GitBackend serves Git repository inspection, staging, commit, branch, log, and worktree ops.
type GitBackend interface {
	WorkbenchGitStatus(ctx context.Context, req appport.GitTargetRequest) (appport.GitStatusResult, error)
	WorkbenchGitDiff(ctx context.Context, req appport.GitDiffRequest) (appport.GitDiffResult, error)
	WorkbenchGitStage(ctx context.Context, req appport.GitStageRequest) (appport.GitActionResult, error)
	WorkbenchGitCommit(ctx context.Context, req appport.GitCommitRequest) (appport.GitActionResult, error)
	WorkbenchGitBranches(ctx context.Context, req appport.GitTargetRequest) (appport.GitBranchesResult, error)
	WorkbenchGitBranchAction(ctx context.Context, req appport.GitBranchActionRequest) (appport.GitActionResult, error)
	WorkbenchGitLog(ctx context.Context, req appport.GitLogRequest) (appport.GitLogResult, error)
	WorkbenchListWorktrees(ctx context.Context, req appport.GitTargetRequest) (appport.WorktreeListResult, error)
	WorkbenchCreateWorktree(ctx context.Context, req appport.WorktreeCreateRequest) (appport.WorkspaceInfo, error)
	WorkbenchRemoveWorktree(ctx context.Context, req appport.WorktreeRemoveRequest) (appport.GitActionResult, error)
}

// ConfigBackend serves redacted settings, themes, model catalog queries, updates, and reloads.
type ConfigBackend interface {
	WorkbenchGetConfig(ctx context.Context) (appport.ConfigSnapshot, error)
	WorkbenchUpdateConfig(ctx context.Context, req appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error)
	WorkbenchReloadConfig(ctx context.Context) (appport.ConfigSnapshot, error)
}

// WorkbenchDomainsBackend bundles Files, Git/Worktree, and Config backends.
type WorkbenchDomainsBackend interface {
	FilesBackend
	GitBackend
	ConfigBackend
}

// RegisterWorkbenchDomainHandlers registers Files, Git/Worktree, and Config RPC handlers on r.
func RegisterWorkbenchDomainHandlers(r *Router, backend WorkbenchDomainsBackend) {
	if r == nil || backend == nil {
		return
	}
	registerFilesHandlers(r, backend)
	registerGitHandlers(r, backend)
	registerConfigHandlers(r, backend)
	if ga, ok := backend.(GitAdvancedBackend); ok {
		registerGitAdvancedHandlers(r, ga)
	}
	if ca, ok := backend.(ConfigAdvancedBackend); ok {
		registerConfigAdvancedHandlers(r, ca)
	}
}

func registerFilesHandlers(r *Router, b FilesBackend) {
	HandleTyped(r, daemon.ActionMuxFilesTree, func(ctx context.Context, req daemon.MuxFilesTreeRequest) (daemon.MuxFilesTreeResponse, error) {
		res, err := b.WorkbenchFilesTree(ctx, appport.FilesTreeRequest{
			Workspace:   req.Workspace,
			WorkspaceID: req.WorkspaceID,
			Filter:      req.Filter,
			Expanded:    req.Expanded,
			Limit:       req.Limit,
		})
		if err != nil {
			return daemon.MuxFilesTreeResponse{}, err
		}
		entries := make([]daemon.MuxFilesTreeEntry, 0, len(res.Entries))
		for _, e := range res.Entries {
			entries = append(entries, daemon.MuxFilesTreeEntry{
				Path:     e.Path,
				RelPath:  e.RelPath,
				Name:     e.Name,
				Depth:    e.Depth,
				Dir:      e.Dir,
				Expanded: e.Expanded,
			})
		}
		return daemon.MuxFilesTreeResponse{
			WorkspaceID:  res.WorkspaceID,
			WorkspaceRef: res.WorkspaceRef,
			Root:         res.Root,
			Entries:      entries,
			Truncated:    res.Truncated,
		}, nil
	})

	HandleTyped(r, daemon.ActionMuxFilesPreview, func(ctx context.Context, req daemon.MuxFilePreviewRequest) (daemon.MuxFilePreviewResponse, error) {
		res, err := b.WorkbenchFilePreview(ctx, appport.FilePreviewRequest{
			Workspace:   req.Workspace,
			WorkspaceID: req.WorkspaceID,
			Path:        req.Path,
			MaxBytes:    req.MaxBytes,
			StartLine:   req.StartLine,
			MaxLines:    req.MaxLines,
		})
		if err != nil {
			return daemon.MuxFilePreviewResponse{}, err
		}
		lines := res.Lines
		if lines == nil {
			lines = []string{}
		}
		return daemon.MuxFilePreviewResponse{
			WorkspaceID: res.WorkspaceID,
			Root:        res.Root,
			Path:        res.Path,
			RelPath:     res.RelPath,
			Lines:       lines,
			TotalLines:  res.TotalLines,
			StartLine:   res.StartLine,
			Size:        res.Size,
			Truncated:   res.Truncated,
			Binary:      res.Binary,
			Language:    res.Language,
		}, nil
	})

	HandleTyped(r, daemon.ActionMuxFilesSearch, func(ctx context.Context, req daemon.MuxFileSearchRequest) (daemon.MuxFileSearchResponse, error) {
		res, err := b.WorkbenchFilesSearch(ctx, appport.FileSearchRequest{
			Workspace:     req.Workspace,
			WorkspaceID:   req.WorkspaceID,
			Query:         req.Query,
			CaseSensitive: req.CaseSensitive,
			Regex:         req.Regex,
			Include:       req.Include,
			Exclude:       req.Exclude,
			Limit:         req.Limit,
		})
		if err != nil {
			return daemon.MuxFileSearchResponse{}, err
		}
		hits := make([]daemon.MuxFileSearchHit, 0, len(res.Hits))
		for _, h := range res.Hits {
			hits = append(hits, daemon.MuxFileSearchHit{
				Path:    h.Path,
				RelPath: h.RelPath,
				Line:    h.Line,
				Column:  h.Column,
				Text:    h.Text,
			})
		}
		return daemon.MuxFileSearchResponse{
			WorkspaceID: res.WorkspaceID,
			Root:        res.Root,
			Query:       res.Query,
			Hits:        hits,
			Truncated:   res.Truncated,
		}, nil
	})
}

func registerGitHandlers(r *Router, b GitBackend) {
	HandleTyped(r, daemon.ActionMuxGitStatus, func(ctx context.Context, req daemon.MuxGitTargetRequest) (daemon.MuxGitStatusResponse, error) {
		res, err := b.WorkbenchGitStatus(ctx, appport.GitTargetRequest{
			Workspace:   req.Workspace,
			WorkspaceID: req.WorkspaceID,
		})
		if err != nil {
			return daemon.MuxGitStatusResponse{}, err
		}
		files := make([]daemon.MuxGitFileStatus, 0, len(res.Files))
		for _, f := range res.Files {
			files = append(files, daemon.MuxGitFileStatus{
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
		return daemon.MuxGitStatusResponse{
			WorkspaceID:     res.WorkspaceID,
			WorkspaceRef:    res.WorkspaceRef,
			Root:            res.Root,
			Branch:          res.Branch,
			Head:            res.Head,
			Upstream:        res.Upstream,
			Ahead:           res.Ahead,
			Behind:          res.Behind,
			Detached:        res.Detached,
			HasCommits:      res.HasCommits,
			MergeInProgress: res.MergeInProgress,
			Files:           files,
		}, nil
	})

	HandleTyped(r, daemon.ActionMuxGitDiff, func(ctx context.Context, req daemon.MuxGitDiffRequest) (daemon.MuxGitDiffResponse, error) {
		res, err := b.WorkbenchGitDiff(ctx, appport.GitDiffRequest{
			Workspace:   req.Workspace,
			WorkspaceID: req.WorkspaceID,
			Path:        req.Path,
			Staged:      req.Staged,
		})
		if err != nil {
			return daemon.MuxGitDiffResponse{}, err
		}
		return daemon.MuxGitDiffResponse{
			WorkspaceID: res.WorkspaceID,
			Path:        res.Path,
			Staged:      res.Staged,
			Diff:        res.Diff,
			Truncated:   res.Truncated,
		}, nil
	})

	HandleTyped(r, daemon.ActionMuxGitStage, func(ctx context.Context, req daemon.MuxGitStageRequest) (daemon.MuxGitActionResponse, error) {
		res, err := b.WorkbenchGitStage(ctx, appport.GitStageRequest{
			Workspace:   req.Workspace,
			WorkspaceID: req.WorkspaceID,
			Op:          req.Op,
			Path:        req.Path,
		})
		if err != nil {
			return daemon.MuxGitActionResponse{}, err
		}
		return gitActionToDaemon(res), nil
	})

	HandleTyped(r, daemon.ActionMuxGitCommit, func(ctx context.Context, req daemon.MuxGitCommitRequest) (daemon.MuxGitActionResponse, error) {
		res, err := b.WorkbenchGitCommit(ctx, appport.GitCommitRequest{
			Workspace:   req.Workspace,
			WorkspaceID: req.WorkspaceID,
			Message:     req.Message,
			Amend:       req.Amend,
		})
		if err != nil {
			return daemon.MuxGitActionResponse{}, err
		}
		return gitActionToDaemon(res), nil
	})

	HandleTyped(r, daemon.ActionMuxGitBranches, func(ctx context.Context, req daemon.MuxGitTargetRequest) (daemon.MuxGitBranchesResponse, error) {
		res, err := b.WorkbenchGitBranches(ctx, appport.GitTargetRequest{
			Workspace:   req.Workspace,
			WorkspaceID: req.WorkspaceID,
		})
		if err != nil {
			return daemon.MuxGitBranchesResponse{}, err
		}
		branches := make([]daemon.MuxGitBranchInfo, 0, len(res.Branches))
		for _, br := range res.Branches {
			branches = append(branches, daemon.MuxGitBranchInfo{
				Name:     br.Name,
				Ref:      br.Ref,
				Upstream: br.Upstream,
				Hash:     br.Hash,
				Subject:  br.Subject,
				Worktree: br.Worktree,
				Current:  br.Current,
				Remote:   br.Remote,
			})
		}
		return daemon.MuxGitBranchesResponse{
			WorkspaceID: res.WorkspaceID,
			Root:        res.Root,
			Branches:    branches,
		}, nil
	})

	HandleTyped(r, daemon.ActionMuxGitBranch, func(ctx context.Context, req daemon.MuxGitBranchActionRequest) (daemon.MuxGitActionResponse, error) {
		res, err := b.WorkbenchGitBranchAction(ctx, appport.GitBranchActionRequest{
			Workspace:   req.Workspace,
			WorkspaceID: req.WorkspaceID,
			Op:          req.Op,
			Name:        req.Name,
			NewName:     req.NewName,
			From:        req.From,
			SwitchTo:    req.SwitchTo,
		})
		if err != nil {
			return daemon.MuxGitActionResponse{}, err
		}
		return gitActionToDaemon(res), nil
	})

	HandleTyped(r, daemon.ActionMuxGitLog, func(ctx context.Context, req daemon.MuxGitLogRequest) (daemon.MuxGitLogResponse, error) {
		res, err := b.WorkbenchGitLog(ctx, appport.GitLogRequest{
			Workspace:   req.Workspace,
			WorkspaceID: req.WorkspaceID,
			Path:        req.Path,
			Limit:       req.Limit,
		})
		if err != nil {
			return daemon.MuxGitLogResponse{}, err
		}
		commits := make([]daemon.MuxGitCommitSummary, 0, len(res.Commits))
		for _, cm := range res.Commits {
			commits = append(commits, daemon.MuxGitCommitSummary{
				Hash:    cm.Hash,
				Author:  cm.Author,
				Age:     cm.Age,
				Date:    cm.Date,
				Refs:    cm.Refs,
				Subject: cm.Subject,
			})
		}
		return daemon.MuxGitLogResponse{
			WorkspaceID: res.WorkspaceID,
			Root:        res.Root,
			Commits:     commits,
		}, nil
	})

	HandleTyped(r, daemon.ActionMuxWorktreeList, func(ctx context.Context, req daemon.MuxGitTargetRequest) (daemon.MuxWorktreeListResponse, error) {
		res, err := b.WorkbenchListWorktrees(ctx, appport.GitTargetRequest{
			Workspace:   req.Workspace,
			WorkspaceID: req.WorkspaceID,
		})
		if err != nil {
			return daemon.MuxWorktreeListResponse{}, err
		}
		wts := make([]daemon.MuxWorktreeInfo, 0, len(res.Worktrees))
		for _, wt := range res.Worktrees {
			wts = append(wts, daemon.MuxWorktreeInfo{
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
		return daemon.MuxWorktreeListResponse{
			Root:      res.Root,
			Worktrees: wts,
		}, nil
	})

	HandleTyped(r, daemon.ActionMuxWorktreeCreate, func(ctx context.Context, req daemon.MuxWorktreeCreateRequest) (daemon.MuxWorktreeCreateResponse, error) {
		ws, err := b.WorkbenchCreateWorktree(ctx, appport.WorktreeCreateRequest{
			Name:        req.Name,
			BaseRef:     req.BaseRef,
			InitialKind: req.InitialKind,
			NoSetup:     req.NoSetup,
		})
		if err != nil {
			return daemon.MuxWorktreeCreateResponse{}, err
		}
		return daemon.MuxWorktreeCreateResponse{
			OK:            true,
			ActivePaneUID: ws.ActivePaneUID,
			Workspace:     appPortWorkspaceToDaemon(ws),
		}, nil
	})

	HandleTyped(r, daemon.ActionMuxWorktreeRemove, func(ctx context.Context, req daemon.MuxWorktreeRemoveRequest) (daemon.MuxGitActionResponse, error) {
		res, err := b.WorkbenchRemoveWorktree(ctx, appport.WorktreeRemoveRequest{
			Target:     req.Target,
			Force:      req.Force,
			NoTeardown: req.NoTeardown,
		})
		if err != nil {
			return daemon.MuxGitActionResponse{}, err
		}
		return gitActionToDaemon(res), nil
	})
}

func registerConfigHandlers(r *Router, b ConfigBackend) {
	HandleTyped(r, daemon.ActionMuxConfigGet, func(ctx context.Context, _ struct{}) (daemon.MuxConfigSnapshot, error) {
		snap, err := b.WorkbenchGetConfig(ctx)
		if err != nil {
			return daemon.MuxConfigSnapshot{}, err
		}
		return configSnapshotToDaemon(snap), nil
	})

	HandleTyped(r, daemon.ActionMuxConfigUpdate, func(ctx context.Context, req daemon.MuxConfigUpdateRequest) (daemon.MuxConfigSnapshot, error) {
		snap, err := b.WorkbenchUpdateConfig(ctx, appport.ConfigUpdateRequest{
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
		})
		if err != nil {
			return daemon.MuxConfigSnapshot{}, err
		}
		return configSnapshotToDaemon(snap), nil
	})

	HandleTyped(r, daemon.ActionMuxConfigReload, func(ctx context.Context, _ struct{}) (daemon.MuxConfigSnapshot, error) {
		snap, err := b.WorkbenchReloadConfig(ctx)
		if err != nil {
			return daemon.MuxConfigSnapshot{}, err
		}
		return configSnapshotToDaemon(snap), nil
	})
}

func gitActionToDaemon(res appport.GitActionResult) daemon.MuxGitActionResponse {
	return daemon.MuxGitActionResponse{
		OK:          res.OK,
		WorkspaceID: res.WorkspaceID,
		Op:          res.Op,
		Branch:      res.Branch,
		Message:     res.Message,
	}
}

func appPortLayoutNodeToDaemon(n *appport.LayoutNodeSpec) *daemon.MuxLayoutNodeSpec {
	if n == nil {
		return nil
	}
	return &daemon.MuxLayoutNodeSpec{
		Axis:   n.Axis,
		Ratio:  n.Ratio,
		PaneID: n.PaneID,
		UID:    n.PaneUID,
		Left:   appPortLayoutNodeToDaemon(n.Left),
		Right:  appPortLayoutNodeToDaemon(n.Right),
	}
}

func appPortWorkspaceToDaemon(ws appport.WorkspaceInfo) daemon.MuxWorkspaceInfo {
	tabs := make([]daemon.MuxTabInfo, 0, len(ws.Tabs))
	for _, t := range ws.Tabs {
		tabs = append(tabs, daemon.MuxTabInfo{
			ID:           t.ID,
			WorkspaceID:  t.WorkspaceID,
			Index:        t.Index,
			Ref:          t.Ref,
			UID:          t.UID,
			Title:        t.Title,
			Active:       t.Active,
			SyncInput:    t.SyncInput,
			ActivePaneID: t.ActivePaneID,
			ZoomedPaneID: t.ZoomedPaneID,
			PaneCount:    t.PaneCount,
			HiddenCount:  t.HiddenCount,
			Layout:       appPortLayoutNodeToDaemon(t.Layout),
		})
	}
	var floating *daemon.MuxFloatingPaneInfo
	if ws.Floating != nil {
		floating = &daemon.MuxFloatingPaneInfo{
			PaneID:  ws.Floating.PaneID,
			PaneUID: ws.Floating.PaneUID,
			Kind:    ws.Floating.Kind,
			Title:   ws.Floating.Title,
			Visible: ws.Floating.Visible,
			Width:   ws.Floating.Width,
			Height:  ws.Floating.Height,
		}
	}
	return daemon.MuxWorkspaceInfo{
		ID:             ws.ID,
		Ref:            ws.Ref,
		UID:            ws.UID,
		Title:          ws.Title,
		WorkRoot:       ws.Root,
		Branch:         ws.Branch,
		Worktree:       ws.IsWorktree,
		Active:         ws.Active,
		ActiveTabID:    ws.ActiveTabID,
		ActivePaneID:   ws.ActivePaneID,
		ZoomedPaneID:   ws.ZoomedPaneID,
		SetupState:     ws.SetupState,
		SetupMessage:   ws.SetupMessage,
		PendingReviews: ws.PendingReviews,
		Floating:       floating,
		Tabs:           tabs,
	}
}

func configSnapshotToDaemon(s appport.ConfigSnapshot) daemon.MuxConfigSnapshot {
	providers := make([]daemon.MuxProviderSummary, 0, len(s.Providers))
	for _, p := range s.Providers {
		providers = append(providers, daemon.MuxProviderSummary{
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
	models := make([]daemon.MuxModelSummary, 0, len(s.Models))
	for _, m := range s.Models {
		models = append(models, daemon.MuxModelSummary{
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
	themes := append([]string(nil), s.AvailableThemes...)
	if themes == nil {
		themes = []string{}
	}
	return daemon.MuxConfigSnapshot{
		ConfigPath:           s.ConfigPath,
		ProjectConfigPath:    s.ProjectConfigPath,
		UserName:             s.UserName,
		DefaultAgent:         s.DefaultAgent,
		DefaultProvider:      s.DefaultProvider,
		DefaultModel:         s.DefaultModel,
		DefaultMode:          s.DefaultMode,
		ReasoningEffort:      s.ReasoningEffort,
		ThemeName:            s.ThemeName,
		ThemeMode:            s.ThemeMode,
		MouseCapture:         s.MouseCapture,
		SidebarShowPanes:     s.SidebarShowPanes,
		ActivityIcons:        s.ActivityIcons,
		DesktopNotifications: s.DesktopNotifications,
		TerminalScrollback:   s.TerminalScrollback,
		SessionRestore:       s.SessionRestore,
		Shell:                s.Shell,
		WorkspaceRoot:        s.WorkspaceRoot,
		WorkspaceTrusted:     s.WorkspaceTrusted,
		AvailableThemes:      themes,
		Providers:            providers,
		Models:               models,
	}
}
