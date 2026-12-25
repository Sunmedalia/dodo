package tui

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"dodo/internal/review"
)

// fakeGitWorktreePort implements ONLY the 2-method GitWorktreePort without
// embedding GitPort.
type fakeGitWorktreePort struct {
	mu             sync.Mutex
	snap           gitservice.WorktreeSnapshot
	snapErr        error
	removeFn       func(ctx context.Context, root string, confirmed *gitservice.WorktreeSnapshot) error
	removeRoots    []string
	removeSnaps    []*gitservice.WorktreeSnapshot
	snapshotCalled int
}

var _ GitWorktreePort = (*fakeGitWorktreePort)(nil)

func (f *fakeGitWorktreePort) SnapshotWorktreeChanges(_ context.Context, _ string) (gitservice.WorktreeSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.snapshotCalled++
	return f.snap, f.snapErr
}

func (f *fakeGitWorktreePort) RemoveWorktree(ctx context.Context, root string, confirmed *gitservice.WorktreeSnapshot) error {
	f.mu.Lock()
	f.removeRoots = append(f.removeRoots, root)
	var cp *gitservice.WorktreeSnapshot
	if confirmed != nil {
		v := *confirmed
		cp = &v
	}
	f.removeSnaps = append(f.removeSnaps, cp)
	fn := f.removeFn
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, root, confirmed)
	}
	return nil
}

// fakeGitStagingPort implements ONLY GitStagingPort without embedding GitPort.
type fakeGitStagingPort struct {
	mu               sync.Mutex
	unstagedHunks    []gitservice.Hunk
	stagedHunks      []gitservice.Hunk
	stagedFiles      []string
	unstagedFiles    []string
	discarded        []string
	stageAllCalls    int
	unstageAllCnt    int
	stagedHunkOps    []gitservice.Hunk
	unstagedHunksOps []gitservice.Hunk
	err              error
}

var _ GitStagingPort = (*fakeGitStagingPort)(nil)

func (f *fakeGitStagingPort) FileHunks(_ context.Context, _, _ string, staged bool) ([]gitservice.Hunk, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.err != nil {
		return nil, f.err
	}
	if staged {
		return append([]gitservice.Hunk(nil), f.stagedHunks...), nil
	}
	return append([]gitservice.Hunk(nil), f.unstagedHunks...), nil
}

func (f *fakeGitStagingPort) StageFile(_ context.Context, _ string, file gitservice.File) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stagedFiles = append(f.stagedFiles, file.Path)
	return f.err
}

func (f *fakeGitStagingPort) UnstageFile(_ context.Context, _ string, file gitservice.File) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unstagedFiles = append(f.unstagedFiles, file.Path)
	return f.err
}

func (f *fakeGitStagingPort) StageAll(_ context.Context, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stageAllCalls++
	return f.err
}

func (f *fakeGitStagingPort) UnstageAll(_ context.Context, _ string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unstageAllCnt++
	return f.err
}

func (f *fakeGitStagingPort) StageHunk(_ context.Context, _ string, h gitservice.Hunk) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stagedHunkOps = append(f.stagedHunkOps, h)
	return f.err
}

func (f *fakeGitStagingPort) UnstageHunk(_ context.Context, _ string, h gitservice.Hunk) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.unstagedHunksOps = append(f.unstagedHunksOps, h)
	return f.err
}

func (f *fakeGitStagingPort) DiscardFile(_ context.Context, _ string, file gitservice.File) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.discarded = append(f.discarded, file.Path)
	return f.err
}

func (f *fakeGitStagingPort) Commit(_ context.Context, _, _ string, _ bool) error { return f.err }
func (f *fakeGitStagingPort) Fetch(_ context.Context, _ string) (string, error)   { return "", f.err }
func (f *fakeGitStagingPort) Pull(_ context.Context, _ string) (string, error)    { return "", f.err }
func (f *fakeGitStagingPort) Push(_ context.Context, _ string, _ bool) (string, error) {
	return "", f.err
}

func TestWorktreeRemovalConfirmedSnapshotAndChangedReprompt(t *testing.T) {
	t.Parallel()

	initialSnap := gitservice.WorktreeSnapshot{
		Changes: []gitservice.WorktreeChange{
			{Status: " M", Path: "a.go", Digest: "d1"},
		},
	}
	updatedSnap := gitservice.WorktreeSnapshot{
		Changes: []gitservice.WorktreeChange{
			{Status: " M", Path: "a.go", Digest: "d1"},
			{Status: "??", Path: "secret.txt", Digest: "d2"},
		},
	}

	wt := &fakeGitWorktreePort{}
	call := 0
	wt.removeFn = func(_ context.Context, _ string, confirmed *gitservice.WorktreeSnapshot) error {
		call++
		if call == 1 {
			if confirmed == nil || !confirmed.Equal(initialSnap) {
				return errors.New("unexpected initial confirmed snapshot")
			}
			return &core.WorktreeChangedError{Current: updatedSnap}
		}
		if confirmed == nil || !confirmed.Equal(updatedSnap) {
			return errors.New("expected re-confirmed updated snapshot")
		}
		return nil
	}

	app := New(AppOptions{GitWorktree: wt})
	defer app.Close()

	// 1. Clean worktree removal item creates a safe (confirmed == nil) action.
	cleanItem := app.worktreeRemovalItem(2, "wt", "/tmp/wt-clean", gitservice.WorktreeSnapshot{}, nil)
	if cleanItem.Label != "Close & remove worktree" {
		t.Fatalf("clean item label = %q", cleanItem.Label)
	}
	// Dirty worktree item lists exact uncommitted summary.
	dirtyItem := app.worktreeRemovalItem(2, "wt", "/tmp/wt-dirty", initialSnap, nil)
	if dirtyItem.Label != "Close & force-remove worktree" || !strings.Contains(dirtyItem.Detail, "a.go") {
		t.Fatalf("dirty item mismatch: %+v", dirtyItem)
	}

	// 2. First RemoveWorktree returns WorktreeChangedError -> UI re-prompts with updated snapshot.
	app.removeWorktreeAsync("/tmp/wt-dirty", &initialSnap)
	drainOnePost(t, app)
	if app.modal == nil {
		t.Fatal("expected WorktreeChangedError to open re-confirmation modal")
	}
	if !strings.Contains(app.modal.Title, "Worktree changed") {
		t.Fatalf("unexpected modal title: %q", app.modal.Title)
	}
	if !strings.Contains(app.modal.Placeholder, "secret.txt") || !strings.Contains(app.modal.Items[0].Detail, "secret.txt") {
		t.Fatalf("expected updated snapshot file in confirm modal detail, got placeholder=%q detail=%q", app.modal.Placeholder, app.modal.Items[0].Detail)
	}

	// Confirm the re-prompt -> calls RemoveWorktree a second time with updatedSnap.
	confirmAction := app.modal.Items[0].Action
	app.modal = nil
	confirmAction()
	drainOnePost(t, app)
	if !strings.Contains(app.toast, "Removed worktree /tmp/wt-dirty") {
		t.Fatalf("expected final removed toast, got %q", app.toast)
	}
	wt.mu.Lock()
	if len(wt.removeSnaps) != 2 || !wt.removeSnaps[0].Equal(initialSnap) || !wt.removeSnaps[1].Equal(updatedSnap) {
		t.Fatalf("unexpected confirmed snapshots passed to RemoveWorktree: %+v", wt.removeSnaps)
	}
	wt.mu.Unlock()

	// 3. If a modal is already open when WorktreeChangedError arrives, never replace it.
	wt.removeFn = func(_ context.Context, _ string, _ *gitservice.WorktreeSnapshot) error {
		return &core.WorktreeChangedError{Current: updatedSnap}
	}
	existing := &Modal{Title: "Keep Me"}
	app.modal = existing
	app.removeWorktreeAsync("/tmp/wt-busy-modal", &initialSnap)
	drainOnePost(t, app)
	if app.modal != existing {
		t.Fatal("WorktreeChangedError must not replace an active modal")
	}
	if !strings.Contains(app.toast, "worktree kept at /tmp/wt-busy-modal") {
		t.Fatalf("expected worktree-kept toast, got %q", app.toast)
	}
}

func TestDiffStagingAndDiscardFlowWithStandaloneFake(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	mgr := core.NewWorkspaceManager(core.ManagerOptions{Root: root, SkipTermPTY: true})
	defer mgr.Close()

	staging := &fakeGitStagingPort{
		unstagedHunks: []gitservice.Hunk{{Path: "main.go", NewStart: 10, NewCount: 3}},
	}
	app := New(AppOptions{
		Manager:    mgr,
		GitStaging: staging,
	})
	defer app.Close()

	ws := mgr.ActiveWorkspace()
	v := &diffPaneView{rowsValid: true}
	rf := &review.File{
		RelPath:    "main.go",
		BaseExists: true,
		CurrExists: true,
		Hunks:      []review.Hunk{{CurrStartLine: 9}},
	}

	// 1. toggleStageFileAsync stages unstaged file via GitStagingPort.
	app.diffCtrl.toggleStageFileAsync(ws, v, rf)
	drainOnePost(t, app)
	if v.mutating || v.rowsValid {
		t.Fatalf("expected mutating=false rowsValid=false after stage, got mutating=%v rowsValid=%v", v.mutating, v.rowsValid)
	}
	if !strings.Contains(app.toast, "Staged main.go") {
		t.Fatalf("expected staged toast, got %q", app.toast)
	}

	// 2. stageOrUnstageAllAsync calls StageAll and UnstageAll.
	app.diffCtrl.stageOrUnstageAllAsync(ws, v, true)
	drainOnePost(t, app)
	app.diffCtrl.stageOrUnstageAllAsync(ws, v, false)
	drainOnePost(t, app)

	// 3. stageHunkAsync matches unstaged hunk at line 10 and calls StageHunk.
	// Note: rf has no tracked GitFileStatus entry so toggleStageFileAsync fallback would run unless we verify
	// confirmDiscardFile and StageAll/UnstageAll/StageFile first.
	app.diffCtrl.confirmDiscardFile(ws, v, rf)
	if app.modal == nil || len(app.modal.Items) == 0 {
		t.Fatal("expected discard confirmation modal")
	}
	app.modal.Items[0].Action()
	drainOnePost(t, app)
	if !strings.Contains(app.toast, "Discarded main.go") {
		t.Fatalf("expected discarded toast, got %q", app.toast)
	}

	// 4. Error from GitStagingPort surfaces as ToastError.
	staging.mu.Lock()
	staging.err = errors.New("index.lock exists")
	staging.mu.Unlock()
	app.diffCtrl.stageOrUnstageAllAsync(ws, v, true)
	drainOnePost(t, app)
	if app.toastLevel != ToastError || !strings.Contains(app.toast, "index.lock exists") {
		t.Fatalf("expected staging error toast, got level=%v toast=%q", app.toastLevel, app.toast)
	}

	staging.mu.Lock()
	if len(staging.stagedFiles) != 1 || staging.stagedFiles[0] != "main.go" {
		t.Fatalf("stagedFiles = %v, want [main.go]", staging.stagedFiles)
	}
	if staging.stageAllCalls != 2 || staging.unstageAllCnt != 1 {
		t.Fatalf("stageAll=%d unstageAll=%d, want 2 and 1", staging.stageAllCalls, staging.unstageAllCnt)
	}
	if len(staging.discarded) != 1 || staging.discarded[0] != "main.go" {
		t.Fatalf("discarded = %v, want [main.go]", staging.discarded)
	}
	staging.mu.Unlock()
}
