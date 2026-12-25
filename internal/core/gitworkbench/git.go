package gitworkbench

import (
	"context"
	"errors"

	gitservice "dodo/internal/git"
	"dodo/internal/workspace"
)

// WorktreeRemover is the narrow outbound port used by GitWorkbenchService to
// tear down confirmed worktrees without coupling to WorkspaceManager.
type WorktreeRemover interface {
	RemoveWorktree(ctx context.Context, root string, confirmed *gitservice.WorktreeSnapshot) error
}

// GitOptions configures a GitWorkbenchService with narrow git/worktree ports.
type GitOptions struct {
	Branches  workspace.GitBranchBackend
	Staging   workspace.GitStagingBackend
	History   workspace.GitHistoryBackend
	PRs       workspace.GitPRBackend
	Issues    workspace.GitIssueBackend
	Worktrees WorktreeRemover
	Snapshot  func(ctx context.Context, root string) (gitservice.WorktreeSnapshot, error)
}

// GitWorkbenchService exposes Git, Diff, History, Stash, Pull Request, Issue,
// and Worktree operations behind a cohesive application service so TUI adapters
// never bypass core to reach workspace.GitBackend or gitservice directly.
type GitWorkbenchService struct {
	worktrees WorktreeRemover
	branches  workspace.GitBranchBackend
	staging   workspace.GitStagingBackend
	history   workspace.GitHistoryBackend
	prs       workspace.GitPRBackend
	issues    workspace.GitIssueBackend
	snapshot  func(ctx context.Context, root string) (gitservice.WorktreeSnapshot, error)
}

// NewGitWorkbenchService constructs a GitWorkbenchService wired with opts.
func NewGitWorkbenchService(opts GitOptions) *GitWorkbenchService {
	snapFn := opts.Snapshot
	if snapFn == nil {
		snapFn = gitservice.SnapshotWorktreeChanges
	}
	return &GitWorkbenchService{
		worktrees: opts.Worktrees,
		branches:  opts.Branches,
		staging:   opts.Staging,
		history:   opts.History,
		prs:       opts.PRs,
		issues:    opts.Issues,
		snapshot:  snapFn,
	}
}

func (s *GitWorkbenchService) requireBranchBackend() (workspace.GitBranchBackend, error) {
	if s == nil || s.branches == nil {
		return nil, errors.New("git backend unavailable")
	}
	return s.branches, nil
}

func (s *GitWorkbenchService) requireStagingBackend() (workspace.GitStagingBackend, error) {
	if s == nil || s.staging == nil {
		return nil, errors.New("git backend unavailable")
	}
	return s.staging, nil
}

func (s *GitWorkbenchService) requireHistoryBackend() (workspace.GitHistoryBackend, error) {
	if s == nil || s.history == nil {
		return nil, errors.New("git backend unavailable")
	}
	return s.history, nil
}

func (s *GitWorkbenchService) requirePRBackend() (workspace.GitPRBackend, error) {
	if s == nil || s.prs == nil {
		return nil, errors.New("git backend unavailable")
	}
	return s.prs, nil
}

func (s *GitWorkbenchService) requireIssueBackend() (workspace.GitIssueBackend, error) {
	if s == nil || s.issues == nil {
		return nil, errors.New("git backend unavailable")
	}
	return s.issues, nil
}

func (s *GitWorkbenchService) Branches(ctx context.Context, root string) ([]gitservice.Branch, error) {
	b, err := s.requireBranchBackend()
	if err != nil {
		return nil, err
	}
	return b.GitBranches(ctx, root)
}

func (s *GitWorkbenchService) CreateBranch(ctx context.Context, root, name, from string, switchTo, track bool) error {
	b, err := s.requireBranchBackend()
	if err != nil {
		return err
	}
	return b.GitCreateBranch(ctx, root, name, from, switchTo, track)
}

func (s *GitWorkbenchService) RenameBranch(ctx context.Context, root, oldName, newName string) error {
	b, err := s.requireBranchBackend()
	if err != nil {
		return err
	}
	return b.GitRenameBranch(ctx, root, oldName, newName)
}

func (s *GitWorkbenchService) DeleteBranch(ctx context.Context, root, name string) error {
	b, err := s.requireBranchBackend()
	if err != nil {
		return err
	}
	return b.GitDeleteBranch(ctx, root, name)
}

func (s *GitWorkbenchService) MergeBranch(ctx context.Context, root, ref string) error {
	b, err := s.requireBranchBackend()
	if err != nil {
		return err
	}
	return b.GitMergeBranch(ctx, root, ref)
}

func (s *GitWorkbenchService) AbortMerge(ctx context.Context, root string) error {
	b, err := s.requireBranchBackend()
	if err != nil {
		return err
	}
	return b.GitAbortMerge(ctx, root)
}

func (s *GitWorkbenchService) MergeInProgress(ctx context.Context, root string) bool {
	if s == nil || s.branches == nil {
		return false
	}
	return s.branches.GitMergeInProgress(ctx, root)
}

func (s *GitWorkbenchService) FileHunks(ctx context.Context, root, path string, staged bool) ([]gitservice.Hunk, error) {
	b, err := s.requireStagingBackend()
	if err != nil {
		return nil, err
	}
	return b.GitFileHunks(ctx, root, path, staged)
}

func (s *GitWorkbenchService) StageFile(ctx context.Context, root string, f gitservice.File) error {
	b, err := s.requireStagingBackend()
	if err != nil {
		return err
	}
	return b.GitStageFile(ctx, root, f)
}

func (s *GitWorkbenchService) UnstageFile(ctx context.Context, root string, f gitservice.File) error {
	b, err := s.requireStagingBackend()
	if err != nil {
		return err
	}
	return b.GitUnstageFile(ctx, root, f)
}

func (s *GitWorkbenchService) StageAll(ctx context.Context, root string) error {
	b, err := s.requireStagingBackend()
	if err != nil {
		return err
	}
	return b.GitStageAll(ctx, root)
}

func (s *GitWorkbenchService) UnstageAll(ctx context.Context, root string) error {
	b, err := s.requireStagingBackend()
	if err != nil {
		return err
	}
	return b.GitUnstageAll(ctx, root)
}

func (s *GitWorkbenchService) StageHunk(ctx context.Context, root string, h gitservice.Hunk) error {
	b, err := s.requireStagingBackend()
	if err != nil {
		return err
	}
	return b.GitStageHunk(ctx, root, h)
}

func (s *GitWorkbenchService) UnstageHunk(ctx context.Context, root string, h gitservice.Hunk) error {
	b, err := s.requireStagingBackend()
	if err != nil {
		return err
	}
	return b.GitUnstageHunk(ctx, root, h)
}

func (s *GitWorkbenchService) DiscardFile(ctx context.Context, root string, f gitservice.File) error {
	b, err := s.requireStagingBackend()
	if err != nil {
		return err
	}
	return b.GitDiscardFile(ctx, root, f)
}

func (s *GitWorkbenchService) Commit(ctx context.Context, root, message string, amend bool) error {
	b, err := s.requireStagingBackend()
	if err != nil {
		return err
	}
	return b.GitCommit(ctx, root, message, amend)
}

func (s *GitWorkbenchService) Fetch(ctx context.Context, root string) (string, error) {
	b, err := s.requireStagingBackend()
	if err != nil {
		return "", err
	}
	return b.GitFetch(ctx, root)
}

func (s *GitWorkbenchService) Pull(ctx context.Context, root string) (string, error) {
	b, err := s.requireStagingBackend()
	if err != nil {
		return "", err
	}
	return b.GitPull(ctx, root)
}

func (s *GitWorkbenchService) Push(ctx context.Context, root string, setUpstream bool) (string, error) {
	b, err := s.requireStagingBackend()
	if err != nil {
		return "", err
	}
	return b.GitPush(ctx, root, setUpstream)
}

func (s *GitWorkbenchService) Log(ctx context.Context, root, path string, limit int) ([]gitservice.Revision, error) {
	b, err := s.requireHistoryBackend()
	if err != nil {
		return nil, err
	}
	return b.GitLog(ctx, root, path, limit)
}

func (s *GitWorkbenchService) CommitFiles(ctx context.Context, root, hash string) ([]gitservice.CommitFile, error) {
	b, err := s.requireHistoryBackend()
	if err != nil {
		return nil, err
	}
	return b.GitCommitFiles(ctx, root, hash)
}

func (s *GitWorkbenchService) CompareRevision(ctx context.Context, root, hash string, file gitservice.CommitFile) (gitservice.Comparison, error) {
	b, err := s.requireHistoryBackend()
	if err != nil {
		return gitservice.Comparison{}, err
	}
	return b.GitCompareRevision(ctx, root, hash, file)
}

func (s *GitWorkbenchService) ListStashes(ctx context.Context, root string) ([]gitservice.StashEntry, error) {
	b, err := s.requireHistoryBackend()
	if err != nil {
		return nil, err
	}
	return b.GitListStashes(ctx, root)
}

func (s *GitWorkbenchService) StashPush(ctx context.Context, root, message string) error {
	b, err := s.requireHistoryBackend()
	if err != nil {
		return err
	}
	return b.GitStashPush(ctx, root, message)
}

func (s *GitWorkbenchService) StashPop(ctx context.Context, root, ref string) error {
	b, err := s.requireHistoryBackend()
	if err != nil {
		return err
	}
	return b.GitStashPop(ctx, root, ref)
}

func (s *GitWorkbenchService) StashApply(ctx context.Context, root, ref string) error {
	b, err := s.requireHistoryBackend()
	if err != nil {
		return err
	}
	return b.GitStashApply(ctx, root, ref)
}

func (s *GitWorkbenchService) StashDrop(ctx context.Context, root, ref string) error {
	b, err := s.requireHistoryBackend()
	if err != nil {
		return err
	}
	return b.GitStashDrop(ctx, root, ref)
}

func (s *GitWorkbenchService) ListPullRequestsWithOptions(ctx context.Context, root string, opts gitservice.PRListOptions) ([]gitservice.PRSummary, error) {
	b, err := s.requirePRBackend()
	if err != nil {
		return nil, err
	}
	return b.GitListPullRequestsWithOptions(ctx, root, opts)
}

func (s *GitWorkbenchService) ViewPullRequest(ctx context.Context, root string, number int) (*gitservice.PullRequest, error) {
	b, err := s.requirePRBackend()
	if err != nil {
		return nil, err
	}
	return b.GitViewPullRequest(ctx, root, number)
}

func (s *GitWorkbenchService) PullRequestDiff(ctx context.Context, root string, number int) (string, error) {
	b, err := s.requirePRBackend()
	if err != nil {
		return "", err
	}
	return b.GitPullRequestDiff(ctx, root, number)
}

func (s *GitWorkbenchService) CreatePullRequest(ctx context.Context, root string, opts gitservice.CreatePROptions) (string, error) {
	b, err := s.requirePRBackend()
	if err != nil {
		return "", err
	}
	return b.GitCreatePullRequest(ctx, root, opts)
}

func (s *GitWorkbenchService) CheckoutPullRequest(ctx context.Context, root string, number int) error {
	b, err := s.requirePRBackend()
	if err != nil {
		return err
	}
	return b.GitCheckoutPullRequest(ctx, root, number)
}

func (s *GitWorkbenchService) MergePullRequest(ctx context.Context, root string, number int, method gitservice.PRMergeMethod, deleteBranch bool) error {
	b, err := s.requirePRBackend()
	if err != nil {
		return err
	}
	return b.GitMergePullRequest(ctx, root, number, method, deleteBranch)
}

func (s *GitWorkbenchService) CommentPullRequest(ctx context.Context, root string, number int, body string) error {
	b, err := s.requirePRBackend()
	if err != nil {
		return err
	}
	return b.GitCommentPullRequest(ctx, root, number, body)
}

func (s *GitWorkbenchService) ReviewPullRequest(ctx context.Context, root string, number int, action gitservice.PRReviewAction, body string) error {
	b, err := s.requirePRBackend()
	if err != nil {
		return err
	}
	return b.GitReviewPullRequest(ctx, root, number, action, body)
}

func (s *GitWorkbenchService) ClosePullRequest(ctx context.Context, root string, number int) error {
	b, err := s.requirePRBackend()
	if err != nil {
		return err
	}
	return b.GitClosePullRequest(ctx, root, number)
}

func (s *GitWorkbenchService) ReopenPullRequest(ctx context.Context, root string, number int) error {
	b, err := s.requirePRBackend()
	if err != nil {
		return err
	}
	return b.GitReopenPullRequest(ctx, root, number)
}

func (s *GitWorkbenchService) OpenPullRequest(ctx context.Context, root string, number int) error {
	b, err := s.requirePRBackend()
	if err != nil {
		return err
	}
	return b.GitOpenPullRequest(ctx, root, number)
}

func (s *GitWorkbenchService) ListIssues(ctx context.Context, root string, opts gitservice.IssueListOptions) ([]gitservice.IssueSummary, error) {
	b, err := s.requireIssueBackend()
	if err != nil {
		return nil, err
	}
	return b.GitListIssues(ctx, root, opts)
}

func (s *GitWorkbenchService) ViewIssue(ctx context.Context, root string, number int) (*gitservice.Issue, error) {
	b, err := s.requireIssueBackend()
	if err != nil {
		return nil, err
	}
	return b.GitViewIssue(ctx, root, number)
}

func (s *GitWorkbenchService) CreateIssue(ctx context.Context, root string, opts gitservice.CreateIssueOptions) (string, error) {
	b, err := s.requireIssueBackend()
	if err != nil {
		return "", err
	}
	return b.GitCreateIssue(ctx, root, opts)
}

func (s *GitWorkbenchService) CommentIssue(ctx context.Context, root string, number int, body string) error {
	b, err := s.requireIssueBackend()
	if err != nil {
		return err
	}
	return b.GitCommentIssue(ctx, root, number, body)
}

func (s *GitWorkbenchService) CloseIssue(ctx context.Context, root string, number int) error {
	b, err := s.requireIssueBackend()
	if err != nil {
		return err
	}
	return b.GitCloseIssue(ctx, root, number)
}

func (s *GitWorkbenchService) ReopenIssue(ctx context.Context, root string, number int) error {
	b, err := s.requireIssueBackend()
	if err != nil {
		return err
	}
	return b.GitReopenIssue(ctx, root, number)
}

func (s *GitWorkbenchService) OpenIssue(ctx context.Context, root string, number int) error {
	b, err := s.requireIssueBackend()
	if err != nil {
		return err
	}
	return b.GitOpenIssue(ctx, root, number)
}

func (s *GitWorkbenchService) SnapshotWorktreeChanges(ctx context.Context, root string) (gitservice.WorktreeSnapshot, error) {
	fn := gitservice.SnapshotWorktreeChanges
	if s != nil && s.snapshot != nil {
		fn = s.snapshot
	}
	return fn(ctx, root)
}

func (s *GitWorkbenchService) RemoveWorktree(ctx context.Context, root string, confirmed *gitservice.WorktreeSnapshot) error {
	if s == nil || s.worktrees == nil {
		return errors.New("workspace manager unavailable")
	}
	return s.worktrees.RemoveWorktree(ctx, root, confirmed)
}
