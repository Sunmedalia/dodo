package core

import (
	"context"
	"testing"

	gitservice "dodo/internal/git"
	"dodo/internal/workspace"
)

type fakeGitBackend struct {
	workspace.GitBackend
	branches []gitservice.Branch
	commit   string
	merging  bool
}

func (f *fakeGitBackend) GitBranches(context.Context, string) ([]gitservice.Branch, error) {
	return f.branches, nil
}
func (f *fakeGitBackend) GitMergeInProgress(context.Context, string) bool { return f.merging }
func (f *fakeGitBackend) GitCommit(_ context.Context, _ string, msg string, _ bool) error {
	f.commit = msg
	return nil
}

func TestGitWorkbenchServiceDelegatesAndSnapshots(t *testing.T) {
	t.Parallel()
	fb := &fakeGitBackend{
		branches: []gitservice.Branch{{Name: "main", Current: true}},
		merging:  true,
	}
	svc := &GitWorkbenchService{
		backend: fb,
		snapshot: func(context.Context, string) (gitservice.WorktreeSnapshot, error) {
			return gitservice.WorktreeSnapshot{}, nil
		},
	}

	branches, err := svc.Branches(context.Background(), "/repo")
	if err != nil || len(branches) != 1 || branches[0].Name != "main" {
		t.Fatalf("Branches = (%+v, %v)", branches, err)
	}
	if !svc.MergeInProgress(context.Background(), "/repo") {
		t.Fatal("expected MergeInProgress true")
	}
	if err := svc.Commit(context.Background(), "/repo", "feat: ok", false); err != nil || fb.commit != "feat: ok" {
		t.Fatalf("Commit failed: err=%v msg=%q", err, fb.commit)
	}
	if _, err := svc.SnapshotWorktreeChanges(context.Background(), "/repo"); err != nil {
		t.Fatalf("SnapshotWorktreeChanges: %v", err)
	}

	var nilSvc GitWorkbenchService
	if _, err := nilSvc.Branches(context.Background(), "/repo"); err == nil {
		t.Fatal("expected error when backend is nil")
	}
}
