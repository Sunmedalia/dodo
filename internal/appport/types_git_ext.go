package appport

import "context"

// GitSyncRequest performs remote sync or merge operations in a workspace.
type GitSyncRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Op          string `json:"op"` // "fetch" | "pull" | "push" | "merge" | "abort_merge"
	Ref         string `json:"ref,omitempty"`
	SetUpstream bool   `json:"setUpstream,omitempty"`
}

// GitStashEntry describes one saved git stash.
type GitStashEntry struct {
	Ref     string `json:"ref"`
	Message string `json:"message"`
}

// GitStashListResult returns the workspace's stash entries.
type GitStashListResult struct {
	WorkspaceID int             `json:"workspaceId"`
	Entries     []GitStashEntry `json:"entries"`
}

// GitStashRequest executes a stash mutation ("push" | "pop" | "apply" | "drop").
type GitStashRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Op          string `json:"op"` // "push" | "pop" | "apply" | "drop"
	Ref         string `json:"ref,omitempty"`
	Message     string `json:"message,omitempty"`
}

// GitCommitFileInfo describes one file changed in a commit.
type GitCommitFileInfo struct {
	Path    string `json:"path"`
	OldPath string `json:"oldPath,omitempty"`
	Status  string `json:"status"`
}

// GitCommitFilesRequest lists changed files in Hash.
type GitCommitFilesRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Hash        string `json:"hash"`
}

// GitCommitFilesResult returns files changed in Hash.
type GitCommitFilesResult struct {
	WorkspaceID int                 `json:"workspaceId"`
	Hash        string              `json:"hash"`
	Files       []GitCommitFileInfo `json:"files"`
}

// GitCommitFileDiffRequest fetches the unified diff for one file in Hash.
type GitCommitFileDiffRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Hash        string `json:"hash"`
	Path        string `json:"path"`
	OldPath     string `json:"oldPath,omitempty"`
	Status      string `json:"status,omitempty"`
}

// GitStageHunkRequest stages or unstages a single diff hunk by 0-based index.
type GitStageHunkRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Path        string `json:"path"`
	Staged      bool   `json:"staged,omitempty"` // true = unstage hunk from index; false = stage hunk from worktree
	HunkIndex   int    `json:"hunkIndex"`
}

// GitPRSummary summarizes one GitHub pull request.
type GitPRSummary struct {
	Number         int    `json:"number"`
	Title          string `json:"title"`
	State          string `json:"state"`
	BaseRef        string `json:"baseRef,omitempty"`
	HeadRef        string `json:"headRef,omitempty"`
	Author         string `json:"author,omitempty"`
	ReviewDecision string `json:"reviewDecision,omitempty"`
	UpdatedAt      string `json:"updatedAt,omitempty"`
	IsDraft        bool   `json:"isDraft,omitempty"`
	Additions      int    `json:"additions,omitempty"`
	Deletions      int    `json:"deletions,omitempty"`
	ChangedFiles   int    `json:"changedFiles,omitempty"`
}

// GitPRCheck summarizes one CI check or status context on a pull request.
type GitPRCheck struct {
	Name       string `json:"name"`
	Status     string `json:"status,omitempty"`
	Conclusion string `json:"conclusion,omitempty"`
	State      string `json:"state,omitempty"` // "pass" | "fail" | "skip" | "pending"
}

// GitPRReview summarizes one pull request review.
type GitPRReview struct {
	Author      string `json:"author,omitempty"`
	State       string `json:"state,omitempty"`
	Body        string `json:"body,omitempty"`
	SubmittedAt string `json:"submittedAt,omitempty"`
}

// GitPRComment summarizes one issue comment in a pull request conversation.
type GitPRComment struct {
	Author    string `json:"author,omitempty"`
	Body      string `json:"body,omitempty"`
	CreatedAt string `json:"createdAt,omitempty"`
	URL       string `json:"url,omitempty"`
}

// GitPRFile summarizes one changed file in a pull request.
type GitPRFile struct {
	Path      string `json:"path"`
	Additions int    `json:"additions,omitempty"`
	Deletions int    `json:"deletions,omitempty"`
}

// GitPRDetail contains full pull request metadata, checks, reviews, comments, and optional diff.
type GitPRDetail struct {
	GitPRSummary
	URL         string         `json:"url,omitempty"`
	Mergeable   string         `json:"mergeable,omitempty"`
	Body        string         `json:"body,omitempty"`
	Diff        string         `json:"diff,omitempty"`
	CreatedAt   string         `json:"createdAt,omitempty"`
	MergedAt    string         `json:"mergedAt,omitempty"`
	ClosedAt    string         `json:"closedAt,omitempty"`
	Labels      []string       `json:"labels,omitempty"`
	Assignees   []string       `json:"assignees,omitempty"`
	Checks      []GitPRCheck   `json:"checks,omitempty"`
	Reviews     []GitPRReview  `json:"reviews,omitempty"`
	CommentList []GitPRComment `json:"commentList,omitempty"`
	Files       []GitPRFile    `json:"files,omitempty"`
	Comments    int            `json:"comments,omitempty"`
}

// GitPRListRequest queries pull requests for a workspace repository.
type GitPRListRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	State       string `json:"state,omitempty"` // "open" | "closed" | "merged" | "all"
	Search      string `json:"search,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

// GitPRListResult lists pull requests for a workspace repository.
type GitPRListResult struct {
	WorkspaceID int            `json:"workspaceId"`
	PRs         []GitPRSummary `json:"prs"`
}

// GitPRActionRequest inspects or mutates a GitHub pull request.
type GitPRActionRequest struct {
	Workspace    string `json:"workspace,omitempty"`
	WorkspaceID  int    `json:"workspaceId,omitempty"`
	Op           string `json:"op"` // "view" | "diff" | "create" | "checkout" | "merge" | "comment" | "review" | "close" | "reopen" | "open"
	Number       int    `json:"number,omitempty"`
	Title        string `json:"title,omitempty"`
	Body         string `json:"body,omitempty"`
	Base         string `json:"base,omitempty"`
	Draft        bool   `json:"draft,omitempty"`
	MergeMethod  string `json:"mergeMethod,omitempty"` // "merge" | "squash" | "rebase"
	DeleteBranch bool   `json:"deleteBranch,omitempty"`
	ReviewAction string `json:"reviewAction,omitempty"` // "approve" | "request-changes" | "comment"
}

// GitPRActionResult reports the outcome of a pull request inspection or action.
type GitPRActionResult struct {
	OK      bool         `json:"ok"`
	Op      string       `json:"op,omitempty"`
	Message string       `json:"message,omitempty"`
	URL     string       `json:"url,omitempty"`
	Diff    string       `json:"diff,omitempty"`
	PR      *GitPRDetail `json:"pr,omitempty"`
}

// GitIssueSummary summarizes one GitHub issue.
type GitIssueSummary struct {
	Number    int      `json:"number"`
	Title     string   `json:"title"`
	State     string   `json:"state"`
	Author    string   `json:"author,omitempty"`
	UpdatedAt string   `json:"updatedAt,omitempty"`
	Labels    []string `json:"labels,omitempty"`
	Comments  int      `json:"comments,omitempty"`
}

// GitIssueComment summarizes one comment in a GitHub issue thread.
type GitIssueComment struct {
	Author    string `json:"author,omitempty"`
	Body      string `json:"body,omitempty"`
	CreatedAt string `json:"createdAt,omitempty"`
	URL       string `json:"url,omitempty"`
}

// GitIssueDetail contains full issue metadata and markdown body.
type GitIssueDetail struct {
	GitIssueSummary
	URL         string            `json:"url,omitempty"`
	Body        string            `json:"body,omitempty"`
	StateReason string            `json:"stateReason,omitempty"`
	Milestone   string            `json:"milestone,omitempty"`
	CreatedAt   string            `json:"createdAt,omitempty"`
	Assignees   []string          `json:"assignees,omitempty"`
	CommentList []GitIssueComment `json:"commentList,omitempty"`
}

// GitIssueListRequest queries repository issues.
type GitIssueListRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	State       string `json:"state,omitempty"` // "open" | "closed" | "all"
	Search      string `json:"search,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

// GitIssueListResult lists repository issues.
type GitIssueListResult struct {
	WorkspaceID int               `json:"workspaceId"`
	Issues      []GitIssueSummary `json:"issues"`
}

// GitIssueActionRequest inspects or mutates a GitHub issue.
type GitIssueActionRequest struct {
	Workspace   string   `json:"workspace,omitempty"`
	WorkspaceID int      `json:"workspaceId,omitempty"`
	Op          string   `json:"op"` // "view" | "create" | "comment" | "close" | "reopen" | "open"
	Number      int      `json:"number,omitempty"`
	Title       string   `json:"title,omitempty"`
	Body        string   `json:"body,omitempty"`
	Labels      []string `json:"labels,omitempty"`
}

// GitIssueActionResult reports the outcome of an issue inspection or mutation.
type GitIssueActionResult struct {
	OK      bool            `json:"ok"`
	Op      string          `json:"op,omitempty"`
	Message string          `json:"message,omitempty"`
	URL     string          `json:"url,omitempty"`
	Issue   *GitIssueDetail `json:"issue,omitempty"`
}

// GitAdvancedPort is an optional segregated extension of GitPort implemented
// identically by local and remote WorkbenchClient.Git adapters for Wave D
// remote sync, stash, commit diff, hunk staging, and GitHub PRs/Issues.
type GitAdvancedPort interface {
	GitSync(ctx context.Context, req GitSyncRequest) (GitActionResult, error)
	GitListStashes(ctx context.Context, req GitTargetRequest) (GitStashListResult, error)
	GitStashAction(ctx context.Context, req GitStashRequest) (GitActionResult, error)
	GitCommitFiles(ctx context.Context, req GitCommitFilesRequest) (GitCommitFilesResult, error)
	GitCommitFileDiff(ctx context.Context, req GitCommitFileDiffRequest) (GitDiffResult, error)
	GitStageHunk(ctx context.Context, req GitStageHunkRequest) (GitActionResult, error)
	GitListPRs(ctx context.Context, req GitPRListRequest) (GitPRListResult, error)
	GitPRAction(ctx context.Context, req GitPRActionRequest) (GitPRActionResult, error)
	GitListIssues(ctx context.Context, req GitIssueListRequest) (GitIssueListResult, error)
	GitIssueAction(ctx context.Context, req GitIssueActionRequest) (GitIssueActionResult, error)
}
