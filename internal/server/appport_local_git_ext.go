package server

import (
	"context"

	"dodo/internal/appport"
)

var _ appport.GitAdvancedPort = (*localAppClient)(nil)

func (c *localAppClient) GitSync(ctx context.Context, req appport.GitSyncRequest) (appport.GitActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GitActionResult{}, err
	}
	res, err := c.disp.wb.WorkbenchGitSync(ctx, req)
	return res, mapControlErr(err)
}

func (c *localAppClient) GitListStashes(ctx context.Context, req appport.GitTargetRequest) (appport.GitStashListResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GitStashListResult{}, err
	}
	res, err := c.disp.wb.WorkbenchGitListStashes(ctx, req)
	return res, mapControlErr(err)
}

func (c *localAppClient) GitStashAction(ctx context.Context, req appport.GitStashRequest) (appport.GitActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GitActionResult{}, err
	}
	res, err := c.disp.wb.WorkbenchGitStashAction(ctx, req)
	return res, mapControlErr(err)
}

func (c *localAppClient) GitCommitFiles(ctx context.Context, req appport.GitCommitFilesRequest) (appport.GitCommitFilesResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GitCommitFilesResult{}, err
	}
	res, err := c.disp.wb.WorkbenchGitCommitFiles(ctx, req)
	return res, mapControlErr(err)
}

func (c *localAppClient) GitCommitFileDiff(ctx context.Context, req appport.GitCommitFileDiffRequest) (appport.GitDiffResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GitDiffResult{}, err
	}
	res, err := c.disp.wb.WorkbenchGitCommitFileDiff(ctx, req)
	return res, mapControlErr(err)
}

func (c *localAppClient) GitStageHunk(ctx context.Context, req appport.GitStageHunkRequest) (appport.GitActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GitActionResult{}, err
	}
	res, err := c.disp.wb.WorkbenchGitStageHunk(ctx, req)
	return res, mapControlErr(err)
}

func (c *localAppClient) GitListPRs(ctx context.Context, req appport.GitPRListRequest) (appport.GitPRListResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GitPRListResult{}, err
	}
	res, err := c.disp.wb.WorkbenchGitListPRs(ctx, req)
	return res, mapControlErr(err)
}

func (c *localAppClient) GitPRAction(ctx context.Context, req appport.GitPRActionRequest) (appport.GitPRActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GitPRActionResult{}, err
	}
	res, err := c.disp.wb.WorkbenchGitPRAction(ctx, req)
	return res, mapControlErr(err)
}

func (c *localAppClient) GitListIssues(ctx context.Context, req appport.GitIssueListRequest) (appport.GitIssueListResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GitIssueListResult{}, err
	}
	res, err := c.disp.wb.WorkbenchGitListIssues(ctx, req)
	return res, mapControlErr(err)
}

func (c *localAppClient) GitIssueAction(ctx context.Context, req appport.GitIssueActionRequest) (appport.GitIssueActionResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.GitIssueActionResult{}, err
	}
	res, err := c.disp.wb.WorkbenchGitIssueAction(ctx, req)
	return res, mapControlErr(err)
}
