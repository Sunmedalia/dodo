package client

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

var _ appport.GitAdvancedPort = (*RPCClient)(nil)

func (c *RPCClient) GitSync(ctx context.Context, req appport.GitSyncRequest) (appport.GitActionResult, error) {
	var resp daemon.MuxGitActionResponse
	if err := c.control(ctx, daemon.ActionMuxGitSync, daemon.MuxGitSyncRequest(req), &resp); err != nil {
		return appport.GitActionResult{}, mapRPCErr(err)
	}
	return appport.GitActionResult{OK: resp.OK, WorkspaceID: resp.WorkspaceID, Op: resp.Op, Branch: resp.Branch, Message: resp.Message}, nil
}

func (c *RPCClient) GitListStashes(ctx context.Context, req appport.GitTargetRequest) (appport.GitStashListResult, error) {
	var resp daemon.MuxGitStashListResult
	if err := c.control(ctx, daemon.ActionMuxGitStashes, daemon.MuxGitTargetRequest{Workspace: req.Workspace, WorkspaceID: req.WorkspaceID}, &resp); err != nil {
		return appport.GitStashListResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) GitStashAction(ctx context.Context, req appport.GitStashRequest) (appport.GitActionResult, error) {
	var resp daemon.MuxGitActionResponse
	if err := c.control(ctx, daemon.ActionMuxGitStashAction, daemon.MuxGitStashRequest(req), &resp); err != nil {
		return appport.GitActionResult{}, mapRPCErr(err)
	}
	return appport.GitActionResult{OK: resp.OK, WorkspaceID: resp.WorkspaceID, Op: resp.Op, Message: resp.Message}, nil
}

func (c *RPCClient) GitCommitFiles(ctx context.Context, req appport.GitCommitFilesRequest) (appport.GitCommitFilesResult, error) {
	var resp daemon.MuxGitCommitFilesResult
	if err := c.control(ctx, daemon.ActionMuxGitCommitFiles, daemon.MuxGitCommitFilesRequest(req), &resp); err != nil {
		return appport.GitCommitFilesResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) GitCommitFileDiff(ctx context.Context, req appport.GitCommitFileDiffRequest) (appport.GitDiffResult, error) {
	var resp daemon.MuxGitDiffResponse
	if err := c.control(ctx, daemon.ActionMuxGitCommitFileDiff, daemon.MuxGitCommitFileDiffRequest(req), &resp); err != nil {
		return appport.GitDiffResult{}, mapRPCErr(err)
	}
	return appport.GitDiffResult{WorkspaceID: resp.WorkspaceID, Path: resp.Path, Staged: resp.Staged, Diff: resp.Diff, Truncated: resp.Truncated, Binary: resp.Binary}, nil
}

func (c *RPCClient) GitStageHunk(ctx context.Context, req appport.GitStageHunkRequest) (appport.GitActionResult, error) {
	var resp daemon.MuxGitActionResponse
	if err := c.control(ctx, daemon.ActionMuxGitStageHunk, daemon.MuxGitStageHunkRequest(req), &resp); err != nil {
		return appport.GitActionResult{}, mapRPCErr(err)
	}
	return appport.GitActionResult{OK: resp.OK, WorkspaceID: resp.WorkspaceID, Op: resp.Op, Message: resp.Message}, nil
}

func (c *RPCClient) GitListPRs(ctx context.Context, req appport.GitPRListRequest) (appport.GitPRListResult, error) {
	var resp daemon.MuxGitPRListResult
	if err := c.control(ctx, daemon.ActionMuxGitPRs, daemon.MuxGitPRListRequest(req), &resp); err != nil {
		return appport.GitPRListResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) GitPRAction(ctx context.Context, req appport.GitPRActionRequest) (appport.GitPRActionResult, error) {
	var resp daemon.MuxGitPRActionResult
	if err := c.control(ctx, daemon.ActionMuxGitPRAction, daemon.MuxGitPRActionRequest(req), &resp); err != nil {
		return appport.GitPRActionResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) GitListIssues(ctx context.Context, req appport.GitIssueListRequest) (appport.GitIssueListResult, error) {
	var resp daemon.MuxGitIssueListResult
	if err := c.control(ctx, daemon.ActionMuxGitIssues, daemon.MuxGitIssueListRequest(req), &resp); err != nil {
		return appport.GitIssueListResult{}, mapRPCErr(err)
	}
	return resp, nil
}

func (c *RPCClient) GitIssueAction(ctx context.Context, req appport.GitIssueActionRequest) (appport.GitIssueActionResult, error) {
	var resp daemon.MuxGitIssueActionResult
	if err := c.control(ctx, daemon.ActionMuxGitIssueAction, daemon.MuxGitIssueActionRequest(req), &resp); err != nil {
		return appport.GitIssueActionResult{}, mapRPCErr(err)
	}
	return resp, nil
}
