package core

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	gitservice "dodo/internal/git"
	o "dodo/internal/orchestration"
)

func initTempGitRepoForVerify(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init")
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".worktrees/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "base.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("original\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "initial")
	return dir, run("rev-parse", "HEAD")
}

func TestIntegrationOverlapConflictConfirmedTestStaleDetectionAndCleanOrigin(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	root, base := initTempGitRepoForVerify(t)
	// Leave BOTH an uncommitted unstaged edit AND a staged change in the user's original workspace!
	if err := os.WriteFile(filepath.Join(root, "keep.txt"), []byte("user-unstaged-draft\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "staged.txt"), []byte("user-staged-work\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := workerGit(ctx, root, "", nil, "add", "staged.txt"); err != nil {
		t.Fatalf("stage user file: %v", err)
	}
	origSnapBefore, err := gitservice.SnapshotWorktreeChanges(ctx, root)
	if err != nil {
		t.Fatalf("SnapshotWorktreeChanges before: %v", err)
	}

	mgr := NewWorkspaceManager(ManagerOptions{Root: root, SkipTermPTY: true})
	defer mgr.Close()

	// Create two isolated worker worktrees off base.
	wt1, _, err := mgr.CreateWorktreeWorkspaceWithOptions(ctx, WorktreeCreateOptions{Name: "w-api", BaseRef: base, InitialKind: PaneFiles, NoSetup: true})
	if err != nil {
		t.Fatalf("create wt1: %v", err)
	}
	wt2, _, err := mgr.CreateWorktreeWorkspaceWithOptions(ctx, WorktreeCreateOptions{Name: "w-client", BaseRef: base, InitialKind: PaneFiles, NoSetup: true})
	if err != nil {
		t.Fatalf("create wt2: %v", err)
	}

	// Both workers modify shared.txt -> overlapping conflict!
	if err := os.WriteFile(filepath.Join(wt1.Root, "shared.txt"), []byte("api change\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt2.Root, "shared.txt"), []byte("client conflicting change\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	eng, err := o.Open(filepath.Join(t.TempDir(), "orch.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer eng.Close()
	engine := o.New(eng, nil)

	// Seed a run with two succeeded tasks bound to wt1 and wt2.
	runResp, err := engine.Do(ctx, o.Request{Op: "run.create", Title: "deliver"})
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id, wtRoot, pane string
	}{
		{"t1", wt1.Root, "pn_w1"},
		{"t2", wt2.Root, "pn_w2"},
	} {
		tResp, err := engine.Do(ctx, o.Request{Op: "task.create", Run: runResp.RunID, ID: tc.id, Title: tc.id, Spec: tc.id, Agent: "codex", Worktree: "new"})
		if err != nil {
			t.Fatal(err)
		}
		// Mark bound & succeeded via engine update + worker.done.
		if _, err := engine.Do(ctx, o.Request{Op: "run.show", ID: runResp.RunID}); err != nil {
			t.Fatal(err)
		}
		// Directly set location & finish through store helper using fake launch runtime.
		_ = tResp
	}

	// Re-open with a tiny runtime to bind locations cleanly through official engine.launch.
	bindRT := &verifyBindRuntime{locs: map[string]o.Location{
		"t1": {Pane: "pn_w1", Root: wt1.Root, Base: base},
		"t2": {Pane: "pn_w2", Root: wt2.Root, Base: base},
	}}
	engine2 := o.New(eng, bindRT)
	show, _ := engine2.Do(ctx, o.Request{Op: "run.show", ID: runResp.RunID})
	for _, tk := range show.Runs[0].Tasks {
		// Launch binds and marks running via the real Engine launch path.
		if tk.Current() == nil {
			t.Fatalf("expected dispatch for %s", tk.ID)
		}
		engine2.LaunchTask(ctx, show.Runs[0], tk)
		if _, err := engine2.Do(ctx, o.Request{
			Op: "worker.done", Dispatch: tk.Current().ID, Caller: bindRT.locs[tk.ID].Pane,
			Status: "succeeded", Summary: "done " + tk.ID, BaseCommit: base,
		}); err != nil {
			t.Fatalf("done %s: %v", tk.ID, err)
		}
	}

	// 1. Overlapping change pauses integration and lists the conflicting path.
	if _, err := mgr.Orchestration().runGit(ctx, engine2, reviewedIntegration(t, mgr, engine2, runResp.RunID)); err == nil || !strings.Contains(err.Error(), "shared.txt") {
		t.Fatalf("expected overlapping conflict on shared.txt, got %v", err)
	}

	// 2. Resolve overlap (wt2 touches client.txt instead of shared.txt) -> integration succeeds in isolated worktree.
	_ = os.Remove(filepath.Join(wt2.Root, "shared.txt"))
	if err := os.WriteFile(filepath.Join(wt2.Root, "client.txt"), []byte("client change\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	intResp, err := mgr.Orchestration().runGit(ctx, engine2, reviewedIntegration(t, mgr, engine2, runResp.RunID))
	if err != nil || intResp.Output == "" {
		t.Fatalf("expected clean integration after resolving overlap, got resp=%+v err=%v", intResp, err)
	}
	intRoot := intResp.Output

	// 3. Unconfirmed test command is refused.
	if _, err := mgr.Orchestration().runGit(ctx, engine2, o.Request{Op: "run.verify", ID: runResp.RunID, TestCommand: "true", Confirmed: false}); err == nil || !strings.Contains(err.Error(), "confirmation") {
		t.Fatalf("expected unconfirmed test command refusal, got %v", err)
	}

	// 4. Confirmed failing test records Passed=false, ExitCode=7, WhitespaceOK=true.
	failCmd := "echo boom; exit 7"
	passCmd := "test -f shared.txt && test -f client.txt"
	if runtime.GOOS == "windows" {
		failCmd = "echo boom & exit /b 7"
		passCmd = "if not exist shared.txt exit /b 1 & if not exist client.txt exit /b 1"
	}
	failResp, failErr := mgr.Orchestration().runGit(ctx, engine2, o.Request{Op: "run.verify", ID: runResp.RunID, TestCommand: failCmd, Confirmed: true})
	if failErr == nil || failResp.Verification == nil || failResp.Verification.Passed || failResp.Verification.ExitCode != 7 || !failResp.Verification.WhitespaceOK {
		t.Fatalf("expected structured test failure, got resp=%+v err=%v", failResp, failErr)
	}

	// 5. Confirmed passing test records Passed=true, ExitCode=0, VerifiedTreeHash.
	passResp, passErr := mgr.Orchestration().runGit(ctx, engine2, o.Request{Op: "run.verify", ID: runResp.RunID, TestCommand: passCmd, Confirmed: true})
	if passErr != nil || passResp.Verification == nil || !passResp.Verification.Passed || passResp.Verification.ExitCode != 0 || passResp.Verification.VerifiedTreeHash == "" {
		t.Fatalf("expected passing verification, got resp=%+v err=%v", passResp, passErr)
	}

	// 6. Code change after verification marks old verification STALE and trips VerifyConfirmedWorktree!
	confirmedSnap, err := gitservice.SnapshotWorktreeChanges(ctx, intRoot)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(intRoot, "post_review_edit.txt"), []byte("late edit\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	newHash, err := WorktreeTreeFingerprint(ctx, intRoot)
	if err != nil {
		t.Fatal(err)
	}
	if !o.MarkVerificationStale(passResp.Verification, newHash, "edited after verification") || !passResp.Verification.Stale {
		t.Fatalf("expected verification marked stale after code change: %+v", passResp.Verification)
	}
	var changedErr *WorktreeChangedError
	if err := VerifyConfirmedWorktree(ctx, intRoot, &confirmedSnap); !errors.As(err, &changedErr) {
		t.Fatalf("expected WorktreeChangedError on drifted snapshot, got %v", err)
	}

	// 7. Original workspace uncommitted edits & staging area are 100% untouched!
	origSnapAfter, err := gitservice.SnapshotWorktreeChanges(ctx, root)
	if err != nil {
		t.Fatal(err)
	}
	if !origSnapBefore.Equal(origSnapAfter) {
		t.Fatalf("original workspace or staging area was modified!\nbefore=%+v\nafter=%+v", origSnapBefore, origSnapAfter)
	}
}

type verifyBindRuntime struct {
	locs map[string]o.Location
}

func (r *verifyBindRuntime) Launch(_ context.Context, _ *o.Run, t *o.Task, bind func(o.Location) error) (o.Location, error) {
	loc := r.locs[t.ID]
	return loc, bind(loc)
}
func (r *verifyBindRuntime) Inspect(o.Location) (bool, bool, string) { return true, false, "" }
func (r *verifyBindRuntime) Stop(o.Location)                         {}
func (r *verifyBindRuntime) Wake(context.Context, string, string) bool {
	return true
}

func reviewedIntegration(t *testing.T, mgr *WorkspaceManager, e *o.Engine, id string) o.Request {
	t.Helper()
	diff, err := mgr.Orchestration().runGit(t.Context(), e, o.Request{Op: "run.diff", ID: id})
	if err != nil || diff.TreeHash == "" {
		t.Fatalf("review integration: %v", err)
	}
	return o.Request{Op: "run.integrate", ID: id, ConfirmedTreeHash: diff.TreeHash}
}
