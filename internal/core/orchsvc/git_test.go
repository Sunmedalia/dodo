package orchsvc

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"dodo/internal/appport"
	gitservice "dodo/internal/git"
	o "dodo/internal/orchestration"
)

func initTempGitRepo(t *testing.T) (string, string) {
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
	if err := os.WriteFile(filepath.Join(dir, "base.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "initial")
	return dir, run("rev-parse", "HEAD")
}

func addGitWorktree(t *testing.T, repo, name, base string) string {
	t.Helper()
	wt := filepath.Join(t.TempDir(), name)
	cmd := exec.Command("git", "-C", repo, "worktree", "add", "-b", "test-"+name, wt, base)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("git worktree add %s: %v\n%s", name, err, out)
	}
	t.Cleanup(func() {
		_ = exec.Command("git", "-C", repo, "worktree", "remove", "--force", wt).Run()
	})
	return wt
}

func TestWorktreeFingerprintAndConfirmedCheck(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, _ := initTempGitRepo(t)

	h1, err := WorktreeTreeFingerprint(ctx, repo)
	if err != nil || h1 == "" {
		t.Fatalf("fingerprint 1: %q err=%v", h1, err)
	}
	snap, err := gitservice.SnapshotWorktreeChanges(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := CheckConfirmedWorktree(ctx, repo, &snap); err != nil || !ok {
		t.Fatalf("expected matching snapshot, ok=%v err=%v", ok, err)
	}

	if err := os.WriteFile(filepath.Join(repo, "drift.txt"), []byte("changed\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	h2, err := WorktreeTreeFingerprint(ctx, repo)
	if err != nil || h2 == h1 {
		t.Fatalf("expected fingerprint to change after edit: h1=%q h2=%q err=%v", h1, h2, err)
	}
	if _, ok, err := CheckConfirmedWorktree(ctx, repo, &snap); err != nil || ok {
		t.Fatalf("expected drifted snapshot, ok=%v err=%v", ok, err)
	}
}

func TestRunGitDiffIntegrateConflictVerifyAndStaleness(t *testing.T) {
	t.Parallel()
	ctx := context.Background()
	repo, base := initTempGitRepo(t)
	wt1 := addGitWorktree(t, repo, "w1", base)
	wt2 := addGitWorktree(t, repo, "w2", base)
	intDir := addGitWorktree(t, repo, "int", base)

	if err := os.WriteFile(filepath.Join(wt1, "shared.txt"), []byte("from-w1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wt2, "shared.txt"), []byte("from-w2\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	st, err := o.Open(filepath.Join(t.TempDir(), "orch.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()

	locs := map[string]WorkerLocation{
		"t1": {Pane: "pn_w1", Root: wt1, Base: base},
		"t2": {Pane: "pn_w2", Root: wt2, Base: base},
	}
	h := newFakeHost(t)
	w := &fakeWorkers{intRoot: intDir}
	svc := New(h, w)
	eng := o.New(st, &mapLaunchRuntime{locs: locs})
	svc.SetEngine(eng)

	runRes, err := eng.Do(ctx, o.Request{Op: "run.create", Title: "git-flow"})
	if err != nil {
		t.Fatal(err)
	}
	for _, id := range []string{"t1", "t2"} {
		if _, err := eng.Do(ctx, o.Request{Op: "task.create", Run: runRes.RunID, ID: id, Title: id, Spec: id, Agent: "claude", Worktree: "new"}); err != nil {
			t.Fatal(err)
		}
	}
	show, err := eng.Do(ctx, o.Request{Op: "run.show", ID: runRes.RunID})
	if err != nil {
		t.Fatal(err)
	}
	for _, tk := range show.Runs[0].Tasks {
		eng.LaunchTask(ctx, show.Runs[0], tk)
		if _, err := svc.Orchestrate(ctx, o.Request{
			Op:       "worker.done",
			Dispatch: tk.Current().ID,
			Caller:   locs[tk.ID].Pane,
			Status:   "succeeded",
			Summary:  "done " + tk.ID,
		}); err != nil {
			t.Fatalf("worker.done %s: %v", tk.ID, err)
		}
	}

	// worker.done must auto-collect BaseCommit and ChangedPaths.
	afterDone, err := eng.Do(ctx, o.Request{Op: "run.show", ID: runRes.RunID})
	if err != nil {
		t.Fatal(err)
	}
	gotRes := afterDone.Runs[0].Tasks[0].Current().Result
	if gotRes == nil || gotRes.BaseCommit != base || len(gotRes.ChangedPaths) != 1 || gotRes.ChangedPaths[0] != "shared.txt" {
		t.Fatalf("unexpected auto-collected evidence: %+v", gotRes)
	}

	// Missing ConfirmedTreeHash returns appport.CodeInvalidArgument.
	if _, err := svc.RunGit(ctx, eng, o.Request{Op: "run.integrate", ID: runRes.RunID}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("expected CodeInvalidArgument for missing treeHash, got %v", err)
	}

	// Stale ConfirmedTreeHash returns appport.CodeStalePrecondition.
	if _, err := svc.RunGit(ctx, eng, o.Request{Op: "run.integrate", ID: runRes.RunID, ConfirmedTreeHash: "deadbeef"}); !appport.IsCode(err, appport.CodeStalePrecondition) {
		t.Fatalf("expected CodeStalePrecondition for stale treeHash, got %v", err)
	}

	// Overlapping changes fail and list shared.txt.
	diff, err := svc.RunGit(ctx, eng, o.Request{Op: "run.diff", ID: runRes.RunID})
	if err != nil || diff.TreeHash == "" {
		t.Fatalf("run.diff: %+v err=%v", diff, err)
	}
	if _, err := svc.RunGit(ctx, eng, o.Request{Op: "run.integrate", ID: runRes.RunID, ConfirmedTreeHash: diff.TreeHash}); err == nil || !strings.Contains(err.Error(), "shared.txt") {
		t.Fatalf("expected overlap conflict on shared.txt, got %v", err)
	}

	// Resolve overlap -> clean integration applies both patches and calls EmitChange.
	_ = os.Remove(filepath.Join(wt2, "shared.txt"))
	if err := os.WriteFile(filepath.Join(wt2, "other.txt"), []byte("from-w2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	diff2, err := svc.RunGit(ctx, eng, o.Request{Op: "run.diff", ID: runRes.RunID})
	if err != nil || diff2.TreeHash == diff.TreeHash {
		t.Fatalf("expected refreshed TreeHash, got %+v err=%v", diff2, err)
	}
	intResp, err := svc.RunGit(ctx, eng, o.Request{Op: "run.integrate", ID: runRes.RunID, ConfirmedTreeHash: diff2.TreeHash})
	if err != nil || intResp.Output != intDir {
		t.Fatalf("run.integrate failed: resp=%+v err=%v", intResp, err)
	}

	// Unconfirmed test refused.
	if _, err := svc.RunGit(ctx, eng, o.Request{Op: "run.verify", ID: runRes.RunID, TestCommand: "true", Confirmed: false}); err == nil || !strings.Contains(err.Error(), "confirmation") {
		t.Fatalf("expected unconfirmed test refusal, got %v", err)
	}

	// Confirmed passing test records Passed=true and VerifiedTreeHash.
	passCmd := "test -f shared.txt && test -f other.txt"
	if runtime.GOOS == "windows" {
		passCmd = "if not exist shared.txt exit /b 1 & if not exist other.txt exit /b 1"
	}
	passResp, err := svc.RunGit(ctx, eng, o.Request{Op: "run.verify", ID: runRes.RunID, TestCommand: passCmd, Confirmed: true})
	if err != nil || passResp.Verification == nil || !passResp.Verification.Passed || passResp.Verification.VerifiedTreeHash == "" {
		t.Fatalf("expected passing run.verify, got resp=%+v err=%v", passResp, err)
	}

	// Stale ConfirmedTreeHash on run.verify returns appport.CodeStalePrecondition.
	if _, err := svc.RunGit(ctx, eng, o.Request{Op: "run.verify", ID: runRes.RunID, ConfirmedTreeHash: "wrong"}); !appport.IsCode(err, appport.CodeStalePrecondition) {
		t.Fatalf("expected CodeStalePrecondition on run.verify hash drift, got %v", err)
	}

	// Editing integration worktree makes RefreshRunsVerificationStaleness mark it stale.
	if err := os.WriteFile(filepath.Join(intDir, "late.txt"), []byte("late\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	afterShow, err := svc.Orchestrate(ctx, o.Request{Op: "run.show", ID: runRes.RunID})
	if err != nil || len(afterShow.Runs) != 1 || afterShow.Runs[0].Verification == nil || !afterShow.Runs[0].Verification.Stale {
		t.Fatalf("expected Verification.Stale=true after drift, got %+v err=%v", afterShow, err)
	}
}

type mapLaunchRuntime struct {
	locs map[string]WorkerLocation
}

func (r *mapLaunchRuntime) Launch(_ context.Context, _ *o.Run, t *o.Task, bind func(o.Location) error) (o.Location, error) {
	loc := toOrchLocation(r.locs[t.ID])
	return loc, bind(loc)
}
func (r *mapLaunchRuntime) Inspect(o.Location) (bool, bool, string) { return true, false, "" }
func (r *mapLaunchRuntime) Stop(o.Location)                         {}
func (r *mapLaunchRuntime) Wake(context.Context, string, string) bool {
	return true
}
