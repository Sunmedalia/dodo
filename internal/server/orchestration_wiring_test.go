package server

import (
	"context"
	"dodo/internal/core"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/daemon"
	o "dodo/internal/orchestration"
)

func TestOrchestrationVerificationPayloadStaleAutoCollectAndActionParity(t *testing.T) {
	t.Parallel()

	// 1. Verify ActionOrchestrate wire parity with orchestration.Action and JSON DTOs.
	if daemon.ActionOrchestrate != o.Action {
		t.Fatalf("ActionOrchestrate=%q != orchestration.Action=%q", daemon.ActionOrchestrate, o.Action)
	}
	sampleResp := o.Response{
		RunID: "run_1",
		Runs: []*o.Run{{
			ID:          "run_1",
			Title:       "demo",
			Status:      "running",
			Integration: "/tmp/int",
			Verification: &o.VerificationRecord{
				Command:      "go test",
				ExitCode:     0,
				Passed:       true,
				WhitespaceOK: true,
			},
			Tasks: []*o.Task{{
				ID:     "t_1",
				Title:  "task",
				Status: "blocked",
				Agent:  "codex",
				Attempts: []*o.Dispatch{{
					ID:       "disp_1",
					Worker:   "wk_1",
					Location: o.Location{Pane: "pn_1"},
				}},
				Gates: []*o.Gate{{ID: "gate_1", Question: "ship?", Options: []string{"yes"}}},
			}},
		}},
	}
	rawSample, err := json.Marshal(sampleResp)
	if err != nil {
		t.Fatalf("marshal sampleResp: %v", err)
	}
	var wireResp daemon.MuxOrchestrationResponse
	if err := json.Unmarshal(rawSample, &wireResp); err != nil {
		t.Fatalf("unmarshal into MuxOrchestrationResponse: %v", err)
	}
	if len(wireResp.Runs) != 1 || wireResp.Runs[0].ID != "run_1" || len(wireResp.Runs[0].Tasks) != 1 ||
		wireResp.Runs[0].Tasks[0].ID != "t_1" || wireResp.Runs[0].Tasks[0].Attempts[0].Worker != "wk_1" ||
		wireResp.Runs[0].Tasks[0].Attempts[0].Pane != "pn_1" || wireResp.Runs[0].Tasks[0].Gates[0].ID != "gate_1" {
		t.Fatalf("wire DTO parity mismatch: %+v", wireResp)
	}

	// 2. End-to-end git repo test: worker.done auto-collects ChangedPaths/BaseCommit,
	//    run.integrate creates integration worktree,
	//    run.verify failure preserves Verification in ControlError.Payload,
	//    editing integration worktree makes run.show mark Verification.Stale=true.
	repo, base := initTempGitRepoForVerify(t)
	mgr := newTestManager(core.ManagerOptions{
		Root:        repo,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()
	ctx := context.Background()

	wt1, _, err := mgr.CreateWorktreeWorkspaceWithOptions(ctx, core.WorktreeCreateOptions{Name: "w-feat", BaseRef: base, InitialKind: core.PaneFiles, NoSetup: true})
	if err != nil {
		t.Fatalf("create wt1: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt1.Root, "feature.txt"), []byte("hello\n"), 0o600); err != nil {
		t.Fatalf("write feature.txt: %v", err)
	}

	store, err := o.Open(filepath.Join(t.TempDir(), "orch.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	bindRT := &verifyBindRuntime{locs: map[string]o.Location{
		"t1": {Pane: "pn_w1", Root: wt1.Root, Base: base},
	}}
	eng := o.New(store, bindRT)
	mgr.Orchestration().SetEngine(eng)

	runRes, err := mgr.Orchestration().Orchestrate(ctx, o.Request{Op: "run.create", Title: "verify-closure"})
	if err != nil {
		t.Fatalf("run.create: %v", err)
	}
	if _, err := eng.Do(ctx, o.Request{Op: "task.create", Run: runRes.RunID, ID: "t1", Title: "Add feature", Spec: "add feature", Agent: "codex", Worktree: "new"}); err != nil {
		t.Fatalf("task.create: %v", err)
	}
	show, err := eng.Do(ctx, o.Request{Op: "run.show", ID: runRes.RunID})
	if err != nil || len(show.Runs) != 1 || len(show.Runs[0].Tasks) != 1 {
		t.Fatalf("run.show: %+v err=%v", show, err)
	}
	tk := show.Runs[0].Tasks[0]
	eng.LaunchTask(ctx, show.Runs[0], tk)
	dispID := tk.Current().ID

	// worker.done without --base-commit / --changed-path must auto-collect both from wt1.Root.
	if _, err := mgr.Orchestration().Orchestrate(ctx, o.Request{
		Op:       "worker.done",
		Dispatch: dispID,
		Caller:   "pn_w1",
		Status:   "succeeded",
		Summary:  "done",
	}); err != nil {
		t.Fatalf("worker.done: %v", err)
	}
	afterDone, err := mgr.Orchestration().Orchestrate(ctx, o.Request{Op: "run.show", ID: runRes.RunID})
	if err != nil || len(afterDone.Runs) != 1 || len(afterDone.Runs[0].Tasks) != 1 {
		t.Fatalf("run.show after worker.done: %+v err=%v", afterDone, err)
	}
	doneRes := afterDone.Runs[0].Tasks[0].Current().Result
	if doneRes == nil || doneRes.BaseCommit != base || len(doneRes.ChangedPaths) != 1 || doneRes.ChangedPaths[0] != "feature.txt" {
		t.Fatalf("expected auto-collected BaseCommit=%q ChangedPaths=[feature.txt], got %+v", base, doneRes)
	}

	// An old (or absent) review must not authorize different worker patches.
	tasks := NewLocalAppClient(mgr.WorkspaceManager).Tasks
	diff, err := tasks.DiffRun(ctx, runRes.RunID)
	if err != nil || diff.TreeHash == "" || !strings.Contains(diff.Output, "hello") {
		t.Fatal(diff, err)
	}
	if _, err = tasks.IntegrateRun(ctx, runRes.RunID, ""); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("missing review: %v", err)
	}
	if err = os.WriteFile(filepath.Join(wt1.Root, "feature.txt"), []byte("changed\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err = tasks.IntegrateRun(ctx, runRes.RunID, diff.TreeHash); !appport.IsCode(err, appport.CodeStalePrecondition) {
		t.Fatalf("expected stale review: %v", err)
	}
	fresh, err := tasks.DiffRun(ctx, runRes.RunID)
	if err != nil || fresh.TreeHash == diff.TreeHash || !strings.Contains(fresh.Output, "changed") {
		t.Fatal(fresh, err)
	}
	if _, err := tasks.IntegrateRun(ctx, runRes.RunID, fresh.TreeHash); err != nil {
		t.Fatalf("run.integrate: %v", err)
	}
	integratedShow, err := mgr.Orchestration().Orchestrate(ctx, o.Request{Op: "run.show", ID: runRes.RunID})
	if err != nil || len(integratedShow.Runs) != 1 || integratedShow.Runs[0].Integration == "" {
		t.Fatalf("expected integration worktree recorded, got %+v err=%v", integratedShow, err)
	}
	intDir := integratedShow.Runs[0].Integration

	// Failing project test through HandleControlRPC MUST preserve out.Verification in ControlError.Payload.
	reqPayload, _ := json.Marshal(o.Request{
		Op:          "run.verify",
		ID:          runRes.RunID,
		TestCommand: "echo test-boom && exit 3",
		Confirmed:   true,
	})
	_, rpcErr := mgr.HandleControlRPC(ctx, o.Action, reqPayload)
	var ce *daemon.ControlError
	if !errors.As(rpcErr, &ce) || len(ce.Payload) == 0 {
		t.Fatalf("expected ControlError with verification payload, got %v", rpcErr)
	}
	var errOut o.Response
	if err := json.Unmarshal(ce.Payload, &errOut); err != nil {
		t.Fatalf("unmarshal error payload: %v", err)
	}
	if errOut.Verification == nil || errOut.Verification.Passed || errOut.Verification.ExitCode != 3 {
		t.Fatalf("expected exit=3 failed verification in error payload, got %+v", errOut.Verification)
	}

	// Passing verification then mismatched ConfirmedTreeHash must return CodeControlStale.
	passOut, err := mgr.Orchestration().Orchestrate(ctx, o.Request{
		Op:          "run.verify",
		ID:          runRes.RunID,
		TestCommand: "echo ok",
		Confirmed:   true,
	})
	if err != nil || passOut.Verification == nil || !passOut.Verification.Passed {
		t.Fatalf("expected passing run.verify, got out=%+v err=%v", passOut, err)
	}
	_, staleErr := mgr.Orchestration().Orchestrate(ctx, o.Request{
		Op:                "run.verify",
		ID:                runRes.RunID,
		ConfirmedTreeHash: "deadbeef",
	})
	if !appport.IsCode(staleErr, appport.CodeStalePrecondition) {
		t.Fatalf("expected appport.CodeStalePrecondition on hash drift from domain service, got %v", staleErr)
	}
	stalePayload, _ := json.Marshal(o.Request{
		Op:                "run.verify",
		ID:                runRes.RunID,
		ConfirmedTreeHash: "deadbeef",
	})
	_, staleRPCErr := mgr.HandleControlRPC(ctx, o.Action, stalePayload)
	var staleCE *daemon.ControlError
	if !errors.As(staleRPCErr, &staleCE) || staleCE.Code != daemon.CodeControlStale {
		t.Fatalf("expected CodeControlStale on hash drift via RPC, got %v", staleRPCErr)
	}

	// Edit integration worktree -> run.show must automatically mark Verification.Stale = true.
	if err := os.WriteFile(filepath.Join(intDir, "drift.txt"), []byte("changed\n"), 0o600); err != nil {
		t.Fatalf("write drift.txt: %v", err)
	}
	afterEdit, err := mgr.Orchestration().Orchestrate(ctx, o.Request{Op: "run.show", ID: runRes.RunID})
	if err != nil || len(afterEdit.Runs) != 1 || afterEdit.Runs[0].Verification == nil {
		t.Fatalf("run.show after edit: %+v err=%v", afterEdit, err)
	}
	if !afterEdit.Runs[0].Verification.Stale {
		t.Fatalf("expected Verification.Stale=true after editing integration worktree, got %+v", afterEdit.Runs[0].Verification)
	}
}

func TestWorkerDoneIdempotencyRetryAfterWorktreeModification(t *testing.T) {
	t.Parallel()

	repo, base := initTempGitRepoForVerify(t)
	mgr := newTestManager(core.ManagerOptions{
		Root:        repo,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()
	ctx := context.Background()

	wt1, _, err := mgr.CreateWorktreeWorkspaceWithOptions(ctx, core.WorktreeCreateOptions{Name: "w-idem", BaseRef: base, InitialKind: core.PaneFiles, NoSetup: true})
	if err != nil {
		t.Fatalf("create wt1: %v", err)
	}
	if err := os.WriteFile(filepath.Join(wt1.Root, "first.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatalf("write first.txt: %v", err)
	}

	store, err := o.Open(filepath.Join(t.TempDir(), "orch.db"))
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	defer store.Close()
	bindRT := &verifyBindRuntime{locs: map[string]o.Location{
		"t1": {Pane: "pn_w1", Root: wt1.Root, Base: base},
	}}
	eng := o.New(store, bindRT)
	mgr.Orchestration().SetEngine(eng)

	runRes, err := mgr.Orchestration().Orchestrate(ctx, o.Request{Op: "run.create", Title: "idem-run"})
	if err != nil {
		t.Fatalf("run.create: %v", err)
	}
	if _, err := eng.Do(ctx, o.Request{Op: "task.create", Run: runRes.RunID, ID: "t1", Title: "Task 1", Spec: "do it", Agent: "codex", Worktree: "new"}); err != nil {
		t.Fatalf("task.create: %v", err)
	}
	show, err := eng.Do(ctx, o.Request{Op: "run.show", ID: runRes.RunID})
	if err != nil {
		t.Fatalf("run.show: %v", err)
	}
	tk := show.Runs[0].Tasks[0]
	eng.LaunchTask(ctx, show.Runs[0], tk)
	dispID := tk.Current().ID

	req := o.Request{
		Op:        "worker.done",
		Dispatch:  dispID,
		Caller:    "pn_w1",
		Status:    "succeeded",
		Summary:   "finished cleanly",
		RequestID: "req-idem-1",
	}
	if _, err := mgr.Orchestration().Orchestrate(ctx, req); err != nil {
		t.Fatalf("initial worker.done: %v", err)
	}
	// Mutate worktree AFTER initial worker.done; retrying the same RequestID
	// must NOT fail with "request ID conflict" due to auto-collected evidence mutation.
	if err := os.WriteFile(filepath.Join(wt1.Root, "later.txt"), []byte("v2\n"), 0o600); err != nil {
		t.Fatalf("write later.txt: %v", err)
	}
	if _, err := mgr.Orchestration().Orchestrate(ctx, req); err != nil {
		t.Fatalf("idempotent retry of worker.done failed: %v", err)
	}
}

func TestVerificationRefreshDoesNotInvalidateNewerResults(t *testing.T) {
	repo, _ := initTempGitRepoForVerify(t)
	m := newTestManager(core.ManagerOptions{Root: repo, Config: config.Default(), SkipTermPTY: true})
	defer m.Close()
	st, err := o.Open(filepath.Join(t.TempDir(), "o.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	e := o.New(st, &verifyBindRuntime{})
	ctx := t.Context()
	r, err := e.Do(ctx, o.Request{Op: "run.create", Title: "check"})
	if err != nil {
		t.Fatal(err)
	}
	if err = e.RecordIntegration(r.RunID, repo, ""); err != nil {
		t.Fatal(err)
	}
	show := func() []*o.Run {
		t.Helper()
		out, err := e.Do(ctx, o.Request{Op: "run.show", ID: r.RunID})
		if err != nil || len(out.Runs) != 1 {
			t.Fatalf("run.show: %v", err)
		}
		return out.Runs
	}
	if err = e.RecordVerification(r.RunID, "", o.VerificationRecord{VerifiedTreeHash: "old"}); err != nil {
		t.Fatal(err)
	}
	previous := show()
	h, err := core.WorktreeTreeFingerprint(ctx, repo)
	if err != nil {
		t.Fatal(err)
	}
	latest := o.VerificationRecord{VerifiedTreeHash: h, Passed: true}
	if err = e.RecordVerification(r.RunID, "", latest); err != nil {
		t.Fatal(err)
	}
	m.Orchestration().RefreshRunsVerificationStaleness(ctx, e, previous, false)
	if got := show()[0].Verification; got == nil || *got != latest {
		t.Fatalf("late refresh overwrote verification: %+v", got)
	}
	expired, cancel := context.WithCancel(ctx)
	cancel()
	m.Orchestration().RefreshRunsVerificationStaleness(expired, e, show(), false)
	if got := show()[0].Verification; got == nil || *got != latest {
		t.Fatalf("cancelled query changed verification: %+v", got)
	}
}
