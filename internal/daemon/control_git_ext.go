package daemon

import "dodo/internal/appport"

// Control actions backing GitAdvancedPort over daemon RPC.
const (
	ActionMuxGitSync           = "mux.git.sync"
	ActionMuxGitStashes        = "mux.git.stashes"
	ActionMuxGitStashAction    = "mux.git.stash_action"
	ActionMuxGitCommitFiles    = "mux.git.commit_files"
	ActionMuxGitCommitFileDiff = "mux.git.commit_file_diff"
	ActionMuxGitStageHunk      = "mux.git.stage_hunk"
	ActionMuxGitPRs            = "mux.git.prs"
	ActionMuxGitPRAction       = "mux.git.pr_action"
	ActionMuxGitIssues         = "mux.git.issues"
	ActionMuxGitIssueAction    = "mux.git.issue_action"
)

type (
	MuxGitSyncRequest           = appport.GitSyncRequest
	MuxGitStashListResult       = appport.GitStashListResult
	MuxGitStashRequest          = appport.GitStashRequest
	MuxGitCommitFilesRequest    = appport.GitCommitFilesRequest
	MuxGitCommitFilesResult     = appport.GitCommitFilesResult
	MuxGitCommitFileDiffRequest = appport.GitCommitFileDiffRequest
	MuxGitStageHunkRequest      = appport.GitStageHunkRequest
	MuxGitPRListRequest         = appport.GitPRListRequest
	MuxGitPRListResult          = appport.GitPRListResult
	MuxGitPRActionRequest       = appport.GitPRActionRequest
	MuxGitPRActionResult        = appport.GitPRActionResult
	MuxGitIssueListRequest      = appport.GitIssueListRequest
	MuxGitIssueListResult       = appport.GitIssueListResult
	MuxGitIssueActionRequest    = appport.GitIssueActionRequest
	MuxGitIssueActionResult     = appport.GitIssueActionResult
)
