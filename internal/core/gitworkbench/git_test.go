package gitworkbench

import (
	"context"
	"testing"

	gitservice "dodo/internal/git"
	"dodo/internal/workspace"
)

type fakeGitBranchBackend struct {
	workspace.GitBranchBackend
	branches []gitservice.Branch
	merging  bool
}

func (f *fakeGitBranchBackend) GitBranches(context.Context, string) ([]gitservice.Branch, error) {
	return f.branches, nil
}
func (f *fakeGitBranchBackend) GitMergeInProgress(context.Context, string) bool { return f.merging }

type fakeGitStagingBackend struct {
	workspace.GitStagingBackend
	commit string
}

func (f *fakeGitStagingBackend) GitCommit(_ context.Context, _ string, msg string, _ bool) error {
	f.commit = msg
	return nil
}

type fakeWorktreeRemover struct {
	removedRoot string
}

func (f *fakeWorktreeRemover) RemoveWorktree(_ context.Context, root string, _ *gitservice.WorktreeSnapshot) error {
	f.removedRoot = root
	return nil
}

func TestGitWorkbenchServiceDelegatesAndSnapshots(t *testing.T) {
	t.Parallel()
	fb := &fakeGitBranchBackend{
		branches: []gitservice.Branch{{Name: "main", Current: true}},
		merging:  true,
	}
	fs := &fakeGitStagingBackend{}
	fw := &fakeWorktreeRemover{}
	svc := NewGitWorkbenchService(GitOptions{
		Branches:  fb,
		Staging:   fs,
		Worktrees: fw,
		Snapshot: func(context.Context, string) (gitservice.WorktreeSnapshot, error) {
			return gitservice.WorktreeSnapshot{}, nil
		},
	})

	branches, err := svc.Branches(context.Background(), "/repo")
	if err != nil || len(branches) != 1 || branches[0].Name != "main" {
		t.Fatalf("Branches = (%+v, %v)", branches, err)
	}
	if !svc.MergeInProgress(context.Background(), "/repo") {
		t.Fatal("expected MergeInProgress true")
	}
	if err := svc.Commit(context.Background(), "/repo", "feat: ok", false); err != nil || fs.commit != "feat: ok" {
		t.Fatalf("Commit failed: err=%v msg=%q", err, fs.commit)
	}
	if _, err := svc.SnapshotWorktreeChanges(context.Background(), "/repo"); err != nil {
		t.Fatalf("SnapshotWorktreeChanges: %v", err)
	}
	if err := svc.RemoveWorktree(context.Background(), "/repo-wt", nil); err != nil || fw.removedRoot != "/repo-wt" {
		t.Fatalf("RemoveWorktree failed: err=%v root=%q", err, fw.removedRoot)
	}

	var nilSvc GitWorkbenchService
	if _, err := nilSvc.Branches(context.Background(), "/repo"); err == nil {
		t.Fatal("expected error when backend is nil")
	}
	if err := nilSvc.RemoveWorktree(context.Background(), "/repo-wt", nil); err == nil {
		t.Fatal("expected error when worktree remover is nil")
	}
}
