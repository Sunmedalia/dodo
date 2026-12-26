package muxrpc

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

// GitAdvancedBackend is an optional extension of GitBackend for remote sync,
// stash, commit file diffs, hunk staging, and GitHub PRs/Issues.
type GitAdvancedBackend interface {
	WorkbenchGitSync(ctx context.Context, req appport.GitSyncRequest) (appport.GitActionResult, error)
	WorkbenchGitListStashes(ctx context.Context, req appport.GitTargetRequest) (appport.GitStashListResult, error)
	WorkbenchGitStashAction(ctx context.Context, req appport.GitStashRequest) (appport.GitActionResult, error)
	WorkbenchGitCommitFiles(ctx context.Context, req appport.GitCommitFilesRequest) (appport.GitCommitFilesResult, error)
	WorkbenchGitCommitFileDiff(ctx context.Context, req appport.GitCommitFileDiffRequest) (appport.GitDiffResult, error)
	WorkbenchGitStageHunk(ctx context.Context, req appport.GitStageHunkRequest) (appport.GitActionResult, error)
	WorkbenchGitListPRs(ctx context.Context, req appport.GitPRListRequest) (appport.GitPRListResult, error)
	WorkbenchGitPRAction(ctx context.Context, req appport.GitPRActionRequest) (appport.GitPRActionResult, error)
	WorkbenchGitListIssues(ctx context.Context, req appport.GitIssueListRequest) (appport.GitIssueListResult, error)
	WorkbenchGitIssueAction(ctx context.Context, req appport.GitIssueActionRequest) (appport.GitIssueActionResult, error)
}

func registerGitAdvancedHandlers(r *Router, b GitAdvancedBackend) {
	HandleTyped(r, daemon.ActionMuxGitSync, func(ctx context.Context, req daemon.MuxGitSyncRequest) (daemon.MuxGitActionResponse, error) {
		res, err := b.WorkbenchGitSync(ctx, req)
		if err != nil {
			return daemon.MuxGitActionResponse{}, err
		}
		return gitActionToDaemon(res), nil
	})
	HandleTyped(r, daemon.ActionMuxGitStashes, func(ctx context.Context, req daemon.MuxGitTargetRequest) (daemon.MuxGitStashListResult, error) {
		return b.WorkbenchGitListStashes(ctx, appport.GitTargetRequest{Workspace: req.Workspace, WorkspaceID: req.WorkspaceID})
	})
	HandleTyped(r, daemon.ActionMuxGitStashAction, func(ctx context.Context, req daemon.MuxGitStashRequest) (daemon.MuxGitActionResponse, error) {
		res, err := b.WorkbenchGitStashAction(ctx, req)
		if err != nil {
			return daemon.MuxGitActionResponse{}, err
		}
		return gitActionToDaemon(res), nil
	})
	HandleTyped(r, daemon.ActionMuxGitCommitFiles, func(ctx context.Context, req daemon.MuxGitCommitFilesRequest) (daemon.MuxGitCommitFilesResult, error) {
		return b.WorkbenchGitCommitFiles(ctx, req)
	})
	HandleTyped(r, daemon.ActionMuxGitCommitFileDiff, func(ctx context.Context, req daemon.MuxGitCommitFileDiffRequest) (daemon.MuxGitDiffResponse, error) {
		res, err := b.WorkbenchGitCommitFileDiff(ctx, req)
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
	HandleTyped(r, daemon.ActionMuxGitStageHunk, func(ctx context.Context, req daemon.MuxGitStageHunkRequest) (daemon.MuxGitActionResponse, error) {
		res, err := b.WorkbenchGitStageHunk(ctx, req)
		if err != nil {
			return daemon.MuxGitActionResponse{}, err
		}
		return gitActionToDaemon(res), nil
	})
	HandleTyped(r, daemon.ActionMuxGitPRs, func(ctx context.Context, req daemon.MuxGitPRListRequest) (daemon.MuxGitPRListResult, error) {
		return b.WorkbenchGitListPRs(ctx, req)
	})
	HandleTyped(r, daemon.ActionMuxGitPRAction, func(ctx context.Context, req daemon.MuxGitPRActionRequest) (daemon.MuxGitPRActionResult, error) {
		return b.WorkbenchGitPRAction(ctx, req)
	})
	HandleTyped(r, daemon.ActionMuxGitIssues, func(ctx context.Context, req daemon.MuxGitIssueListRequest) (daemon.MuxGitIssueListResult, error) {
		return b.WorkbenchGitListIssues(ctx, req)
	})
	HandleTyped(r, daemon.ActionMuxGitIssueAction, func(ctx context.Context, req daemon.MuxGitIssueActionRequest) (daemon.MuxGitIssueActionResult, error) {
		return b.WorkbenchGitIssueAction(ctx, req)
	})
}

// WorktreeSafetyBackend exposes worktree change snapshotting and tree fingerprinting.
type WorktreeSafetyBackend interface {
	WorkbenchSnapshotWorktreeChanges(ctx context.Context, req appport.GitTargetRequest) (appport.WorktreeSnapshotResult, error)
	WorkbenchTreeFingerprint(ctx context.Context, target string) (string, error)
}

func registerWorktreeSafetyHandlers(r *Router, b WorktreeSafetyBackend) {
	HandleTyped(r, daemon.ActionMuxWorktreeSnapshot, func(ctx context.Context, req daemon.MuxGitTargetRequest) (daemon.MuxWorktreeSnapshotResult, error) {
		return b.WorkbenchSnapshotWorktreeChanges(ctx, appport.GitTargetRequest{Workspace: req.Workspace, WorkspaceID: req.WorkspaceID})
	})
	HandleTyped(r, daemon.ActionMuxTasksFingerprint, func(ctx context.Context, req daemon.MuxTasksFingerprintRequest) (daemon.MuxTasksFingerprintResponse, error) {
		hash, err := b.WorkbenchTreeFingerprint(ctx, req.Target)
		if err != nil {
			return daemon.MuxTasksFingerprintResponse{}, err
		}
		return daemon.MuxTasksFingerprintResponse{TreeHash: hash}, nil
	})
}
