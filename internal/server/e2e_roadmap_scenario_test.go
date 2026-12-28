package server

import (
	"context"
	"dodo/internal/core"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core/session"
	"dodo/internal/daemon"
	gitservice "dodo/internal/git"
	"dodo/internal/group"
	"dodo/internal/inbox"
	o "dodo/internal/orchestration"
)

// TestE2ETwoProjectMultiWorkerRecoveryAndIntegrationScenario executes the full
// 5-step cross-project acceptance scenario defined at the top of goal.md from
// empty temporary directories using deterministic local doubles.
func TestE2ETwoProjectMultiWorkerRecoveryAndIntegrationScenario(t *testing.T) {
	ctx := context.Background()

	// Prepare two isolated temporary Git repositories (Project A & Project B).
	rootA, baseA := initTempGitRepoForVerify(t)
	rootB, baseB := initTempGitRepoForVerify(t)

	// Seed pre-existing uncommitted & staged user edits in Project A's original workspace.
	// Step 5 asserts these remain byte-for-byte intact through every operation.
	if err := os.WriteFile(filepath.Join(rootA, "keep.txt"), []byte("local-user-draft\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(rootA, "user_staged.txt"), []byte("staged-before-run\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := workerGit(ctx, rootA, "", nil, "add", "user_staged.txt"); err != nil {
		t.Fatalf("stage user file in Project A: %v", err)
	}
	originSnapBefore, err := gitservice.SnapshotWorktreeChanges(ctx, rootA)
	if err != nil {
		t.Fatal(err)
	}

	snapRepoA := session.NewMemoryRepository()
	snapPathA := "/mem/proj-a-session.json"
	orchDBPathA := filepath.Join(t.TempDir(), "proj-a-orch.db")
	orchDBPathB := filepath.Join(t.TempDir(), "proj-b-orch.db")

	cfgA := config.Default()
	cfgA.SessionRestore = "auto"
	mgrA := newTestManager(core.ManagerOptions{
		Root:        rootA,
		Config:      cfgA,
		DaemonID:    "daemon-A-v1",
		SkipTermPTY: true,
		SessionRepo: snapRepoA,
	})
	mgrA.SetSessionSnapshotPath(snapPathA)

	mgrB := newTestManager(core.ManagerOptions{
		Root:        rootB,
		Config:      config.Default(),
		DaemonID:    "daemon-B-v1",
		SkipTermPTY: true,
	})
	defer mgrB.Close()

	// === STEP 1: Group decision in Project A -> 3-task DAG Run + independent task in Project B ===
	grpA, err := mgrA.Groups().CreateGroup("arch", "Interface design", 1, group.GroupPolicy{})
	if err != nil {
		t.Fatalf("step 1 create group A: %v", err)
	}
	decPost, err := mgrA.Groups().PostMessage(group.PostInput{
		GroupRef:    grpA.ID,
		SenderType:  group.SenderHuman,
		SenderAlias: "human",
		Intent:      "decision",
		Body:        "Adopt v2 RPC interface with separate api.go and client.go changes",
	})
	if err != nil {
		t.Fatalf("step 1 post group decision: %v", err)
	}
	decisionCode := decPost.Message.Code

	// Create two worker worktrees off baseA for Project A.
	wtAPI, _, err := mgrA.CreateWorktreeWorkspaceWithOptions(ctx, core.WorktreeCreateOptions{Name: "wt-api", BaseRef: baseA, InitialKind: core.PaneFiles, NoSetup: true})
	if err != nil {
		t.Fatalf("step 1 create wt-api: %v", err)
	}
	wtClient, _, err := mgrA.CreateWorktreeWorkspaceWithOptions(ctx, core.WorktreeCreateOptions{Name: "wt-client", BaseRef: baseA, InitialKind: core.PaneFiles, NoSetup: true})
	if err != nil {
		t.Fatalf("step 1 create wt-client: %v", err)
	}
	wtVerify, _, err := mgrA.CreateWorktreeWorkspaceWithOptions(ctx, core.WorktreeCreateOptions{Name: "wt-verify", BaseRef: baseA, InitialKind: core.PaneFiles, NoSetup: true})
	if err != nil {
		t.Fatalf("step 1 create wt-verify: %v", err)
	}
	wtB, _, err := mgrB.CreateWorktreeWorkspaceWithOptions(ctx, core.WorktreeCreateOptions{Name: "wt-b", BaseRef: baseB, InitialKind: core.PaneFiles, NoSetup: true})
	if err != nil {
		t.Fatalf("step 1 create wt-b: %v", err)
	}

	stA, err := o.Open(orchDBPathA)
	if err != nil {
		t.Fatal(err)
	}
	rtA1 := &verifyBindRuntime{locs: map[string]o.Location{
		"task-api":    {Pane: "pn_api_1", Root: wtAPI.Root, Base: baseA},
		"task-client": {Pane: "pn_client_1", Root: wtClient.Root, Base: baseA},
		"task-verify": {Pane: "pn_verify_1", Root: wtVerify.Root, Base: baseA},
	}}
	engA1 := o.New(stA, rtA1)

	runA, err := engA1.Do(ctx, o.Request{Op: "run.create", Title: "v2-interface-rollout", Coordinator: "pn_coord_a"})
	if err != nil {
		t.Fatal(err)
	}
	for _, req := range []o.Request{
		{Op: "task.create", Run: runA.RunID, ID: "task-api", Title: "Modify Interface", Spec: "update api.go", Agent: "codex", Worktree: "new", SourceGroupID: grpA.ID, SourceGroupRootCode: decisionCode},
		{Op: "task.create", Run: runA.RunID, ID: "task-client", Title: "Modify Client", Spec: "update client.go", Agent: "claude", Worktree: "new", SourceGroupID: grpA.ID, SourceGroupRootCode: decisionCode},
		{Op: "task.create", Run: runA.RunID, ID: "task-verify", Title: "Integration Verify", Spec: "run tests", Agent: "gemini", Worktree: "new", Depends: []string{"task-api", "task-client"}, SourceGroupID: grpA.ID, SourceGroupRootCode: decisionCode},
	} {
		if _, err := engA1.Do(ctx, req); err != nil {
			t.Fatalf("step 1 create %s: %v", req.ID, err)
		}
	}

	// Project B runs an independent task (reusing ID "task-api" to verify zero cross-project bleed).
	stB, err := o.Open(orchDBPathB)
	if err != nil {
		t.Fatal(err)
	}
	defer stB.Close()
	engB := o.New(stB, &verifyBindRuntime{locs: map[string]o.Location{"task-api": {Pane: "pn_b_1", Root: wtB.Root, Base: baseB}}})
	runB, err := engB.Do(ctx, o.Request{Op: "worker.start", ID: "task-api", Title: "Project B Job", Spec: "independent work", Agent: "gemini", Coordinator: "pn_coord_b"})
	if err != nil {
		t.Fatal(err)
	}
	showB, _ := engB.Do(ctx, o.Request{Op: "run.show", ID: runB.RunID})
	engB.LaunchTask(ctx, showB.Runs[0], showB.Runs[0].Tasks[0])

	// === STEP 2: Worker 1 asks human decision Gate; Worker 2 submits completed result ===
	showA, _ := engA1.Do(ctx, o.Request{Op: "run.show", ID: runA.RunID})
	engA1.LaunchTask(ctx, showA.Runs[0], showA.Runs[0].Tasks[0]) // task-api
	engA1.LaunchTask(ctx, showA.Runs[0], showA.Runs[0].Tasks[1]) // task-client

	showA, _ = engA1.Do(ctx, o.Request{Op: "run.show", ID: runA.RunID})
	dispAPI1 := showA.Runs[0].Tasks[0].Current()
	dispClient1 := showA.Runs[0].Tasks[1].Current()

	// Worker 1 asks decision gate.
	gateResp, err := engA1.Do(ctx, o.Request{
		Op:       "task.ask",
		Dispatch: dispAPI1.ID,
		Caller:   dispAPI1.Pane,
		Question: "Expose backward-compatible v1 shim?",
		Options:  []string{"Yes, keep shim", "No, v2 only"},
	})
	if err != nil || len(gateResp.Gates) != 1 {
		t.Fatalf("step 2 task.ask failed: %+v %v", gateResp, err)
	}
	gateID := gateResp.Gates[0].ID

	// Worker 2 writes client.go (and an intentional overlap.go for Step 5) and completes with evidence.
	if err := os.WriteFile(filepath.Join(wtClient.Root, "client.go"), []byte("package demo\nfunc CallV2() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtClient.Root, "overlap.go"), []byte("package demo\nconst Ver = 2\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	exitZero := 0
	if _, err := engA1.Do(ctx, o.Request{
		Op: "worker.done", RequestID: "done-client-1", Dispatch: dispClient1.ID, Caller: dispClient1.Pane,
		Status: "succeeded", Summary: "implemented v2 client", BaseCommit: baseA,
		ChangedPaths: []string{"client.go", "overlap.go"}, ExitCode: &exitZero,
		Evidence: []string{"unit tests passed"}, Artifacts: []string{wtClient.Root},
	}); err != nil {
		t.Fatalf("step 2 task-client done: %v", err)
	}

	// Verify task-verify remains blocked while task-api has an open Gate.
	showA, _ = engA1.Do(ctx, o.Request{Op: "run.show", ID: runA.RunID})
	if got := showA.Runs[0].Tasks[2].Status; got != "blocked" {
		t.Fatalf("step 2 expected task-verify blocked by task-api gate, got %q", got)
	}

	// === STEP 3: Save Project A snapshot, restart Project A daemon, verify recovery + unknown + resync ===
	if _, _, err := mgrA.Sessions().Save("", nil); err != nil {
		t.Fatalf("step 3 save Project A snapshot: %v", err)
	}
	lastSeqBeforeRestart := mgrA.Kernel().Events().CurrentSeq()
	_ = stA.Close()
	mgrA.Close()

	// Restart Project A under a new DaemonID ("daemon-A-v2") where old external worker PTY is gone.
	mgrA2 := newTestManager(core.ManagerOptions{
		Root:        rootA,
		Config:      cfgA,
		DaemonID:    "daemon-A-v2",
		SkipTermPTY: true,
		SessionRepo: snapRepoA,
	})
	defer mgrA2.Close()
	mgrA2.SetSessionSnapshotPath(snapPathA)

	startup := RestoreStartupSession(ctx, mgrA2.WorkspaceManager, cfgA, StartupRestoreOptions{Headless: true})
	if startup.PauseAutoSave || startup.Report.Succeeded == 0 {
		t.Fatalf("step 3 startup restore failed: %+v", startup)
	}

	// Event subscriber resuming with old daemon ID receives daemon_changed resync signal!
	subPayload, _ := json.Marshal(daemon.MuxSubscribeRequest{
		Kind:             "events",
		SinceSeq:         lastSeqBeforeRestart,
		ExpectedDaemonID: "daemon-A-v1",
		NoFollow:         true,
	})
	var resyncEvs []daemon.MuxEvent
	if err := mgrA2.HandleSubscribeRPC(ctx, subPayload, func(raw json.RawMessage) error {
		if raw == nil {
			return nil
		}
		var ev daemon.MuxEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			return err
		}
		resyncEvs = append(resyncEvs, ev)
		return nil
	}); err != nil {
		t.Fatalf("step 3 resync subscribe: %v", err)
	}
	if len(resyncEvs) == 0 || !resyncEvs[0].ResyncRequired || resyncEvs[0].ResyncReason != "daemon_changed" {
		t.Fatalf("step 3 expected daemon_changed resync event, got %+v", resyncEvs)
	}

	// Re-open orchestration store on restarted Project A where pn_api_1 is NOT alive.
	stA2, err := o.Open(orchDBPathA)
	if err != nil {
		t.Fatal(err)
	}
	defer stA2.Close()
	rtA2 := &verifyBindRuntime{locs: map[string]o.Location{
		"task-api":    {Pane: "pn_api_2", Root: wtAPI.Root, Base: baseA},
		"task-verify": {Pane: "pn_verify_2", Root: wtVerify.Root, Base: baseA},
	}}
	// Use a runtime that reports old panes NOT alive during RecoverOnStartup.
	engA2 := o.New(stA2, &restartOfflineInspectRuntime{inner: rtA2, deadPanes: map[string]bool{dispAPI1.Pane: true}})

	decisions, err := engA2.RecoverOnStartup(ctx)
	if err != nil {
		t.Fatalf("step 3 RecoverOnStartup: %v", err)
	}
	var sawAPIUnknown, sawClientImmutable bool
	for _, d := range decisions {
		if d.TaskID == "task-api" && d.Action == o.RecoveryMarkUnknown && d.HasOpenGate {
			sawAPIUnknown = true
		}
		if d.TaskID == "task-client" && d.Action == o.RecoveryKeepTerminal {
			sawClientImmutable = true
		}
	}
	if !sawAPIUnknown || !sawClientImmutable {
		t.Fatalf("step 3 recovery mismatch: %+v", decisions)
	}
	showAfterRestart, _ := engA2.Do(ctx, o.Request{Op: "run.show", ID: runA.RunID})
	if res := showAfterRestart.Runs[0].Tasks[1].Current().Result; res == nil || len(res.Evidence) == 0 || res.Summary != "implemented v2 client" {
		t.Fatalf("step 3 completed task-client lost evidence across restart: %+v", res)
	}
	if showAfterRestart.Runs[0].Tasks[2].Status != "blocked" {
		t.Fatalf("step 3 downstream task-verify must remain blocked: %q", showAfterRestart.Runs[0].Tasks[2].Status)
	}

	// === STEP 4: Answer Gate -> Retry carrying decision -> Idempotent replays + reject stale attempt 1 ===
	if _, err := engA2.Do(ctx, o.Request{Op: "gate.resolve", ID: gateID, Choice: "1"}); err != nil {
		t.Fatalf("step 4 gate.resolve: %v", err)
	}
	if _, err := engA2.Do(ctx, o.Request{Op: "task.retry", Run: runA.RunID, ID: "task-api"}); err != nil {
		t.Fatalf("step 4 task.retry: %v", err)
	}
	showRetry, _ := engA2.Do(ctx, o.Request{Op: "run.show", ID: runA.RunID})
	taskAPI := showRetry.Runs[0].Tasks[0]
	if !strings.Contains(showRetry.Runs[0].Prompt(taskAPI), `Decision "Expose backward-compatible v1 shim?": "Yes, keep shim"`) {
		t.Fatalf("step 4 retried prompt did not carry resolved gate decision:\n%s", showRetry.Runs[0].Prompt(taskAPI))
	}

	// Launch attempt 2 of task-api, write api.go + intentional overlap.go, complete with idempotent RequestID.
	engA2.LaunchTask(ctx, showRetry.Runs[0], taskAPI)
	showRetry, _ = engA2.Do(ctx, o.Request{Op: "run.show", ID: runA.RunID})
	dispAPI2 := showRetry.Runs[0].Tasks[0].Current()

	if err := os.WriteFile(filepath.Join(wtAPI.Root, "api.go"), []byte("package demo\nfunc ServeV2() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wtAPI.Root, "overlap.go"), []byte("package demo\nconst Ver = 1\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	doneAPI2 := o.Request{
		Op: "worker.done", RequestID: "done-api-2", Dispatch: dispAPI2.ID, Caller: dispAPI2.Pane,
		Status: "succeeded", Summary: "implemented v2 api + shim", BaseCommit: baseA,
		ChangedPaths: []string{"api.go", "overlap.go"},
	}
	if _, err := engA2.Do(ctx, doneAPI2); err != nil {
		t.Fatalf("step 4 task-api attempt 2 done: %v", err)
	}
	// Duplicate completion replay & duplicate notification & duplicate inbox ack must be idempotent.
	if _, err := engA2.Do(ctx, doneAPI2); err != nil {
		t.Fatalf("step 4 idempotent completion replay failed: %v", err)
	}
	if err := engA2.NotifyMessage(runA.RunID, "pn_coord_a", "m-dup-1", "worker_done"); err != nil {
		t.Fatal(err)
	}
	if err := engA2.NotifyMessage(runA.RunID, "pn_coord_a", "m-dup-1", "worker_done"); err != nil {
		t.Fatal(err)
	}
	mNotice := mgrA2.Inbox().Post(inbox.Message{From: "codex", To: "dodo", Kind: "done", Title: "api done"})
	if n1, _ := mgrA2.Inbox().SetReadWithEvents(inbox.ReadChange{Reader: "dodo", IDs: []uint64{mNotice.ID}}, true); n1 != 1 {
		t.Fatalf("step 4 first ack changed=%d, want 1", n1)
	}
	if n2, _ := mgrA2.Inbox().SetReadWithEvents(inbox.ReadChange{Reader: "dodo", IDs: []uint64{mNotice.ID}}, true); n2 != 0 {
		t.Fatalf("step 4 repeat ack changed=%d, want 0", n2)
	}

	// Late completion from superseded attempt 1 MUST be rejected AND preserve worker.late_report diagnostic!
	if _, err := engA2.Do(ctx, o.Request{
		Op: "worker.done", RequestID: "late-api-1", Dispatch: dispAPI1.ID, Caller: dispAPI1.Pane,
		Status: "failed", Summary: "old worker crashed late",
	}); err == nil {
		t.Fatal("step 4 expected late attempt 1 completion to be rejected")
	}
	evResp, err := engA2.Do(ctx, o.Request{Op: "run.events", ID: runA.RunID})
	if err != nil {
		t.Fatal(err)
	}
	foundLateDiag := false
	for _, ev := range evResp.Events {
		if ev.Type == "worker.late_report" && strings.Contains(ev.Detail, dispAPI1.ID) {
			foundLateDiag = true
		}
	}
	if !foundLateDiag {
		t.Fatalf("step 4 missing worker.late_report diagnostic in run events: %+v", evResp.Events)
	}

	// Downstream task-verify is now automatically scheduled (only once!) -> launch & complete.
	showStep4, _ := engA2.Do(ctx, o.Request{Op: "run.show", ID: runA.RunID})
	taskVerify := showStep4.Runs[0].Tasks[2]
	if taskVerify.Status != "dispatching" || len(taskVerify.Attempts) != 1 {
		t.Fatalf("step 4 expected task-verify dispatched exactly once, got status=%q attempts=%d", taskVerify.Status, len(taskVerify.Attempts))
	}
	engA2.LaunchTask(ctx, showStep4.Runs[0], taskVerify)
	showStep4, _ = engA2.Do(ctx, o.Request{Op: "run.show", ID: runA.RunID})
	dispVerify := showStep4.Runs[0].Tasks[2].Current()
	if _, err := engA2.Do(ctx, o.Request{
		Op: "worker.done", Dispatch: dispVerify.ID, Caller: dispVerify.Pane,
		Status: "succeeded", Summary: "integration check ready",
	}); err != nil {
		t.Fatalf("step 4 task-verify done: %v", err)
	}

	// === STEP 5: Overlap conflict pauses integration -> resolve -> isolated integrate & verify -> group trace -> origin untouched ===
	if _, err := mgrA2.Orchestration().RunGit(ctx, engA2, reviewedIntegration(t, mgrA2, engA2, runA.RunID)); err == nil || !strings.Contains(err.Error(), "overlap.go") {
		t.Fatalf("step 5 expected integration paused with overlap.go conflict, got %v", err)
	}
	// Resolve overlapping change -> integrate into isolated worktree -> run confirmed project tests.
	if err := os.Remove(filepath.Join(wtClient.Root, "overlap.go")); err != nil {
		t.Fatal(err)
	}
	intResp, err := mgrA2.Orchestration().RunGit(ctx, engA2, reviewedIntegration(t, mgrA2, engA2, runA.RunID))
	if err != nil || intResp.Output == "" {
		t.Fatalf("step 5 integration after resolving overlap failed: resp=%+v err=%v", intResp, err)
	}
	verifyCmd := "test -f api.go && test -f client.go && test -f overlap.go"
	if runtime.GOOS == "windows" {
		verifyCmd = "if not exist api.go exit /b 1 & if not exist client.go exit /b 1 & if not exist overlap.go exit /b 1"
	}
	verifyResp, err := mgrA2.Orchestration().RunGit(ctx, engA2, o.Request{
		Op:          "run.verify",
		ID:          runA.RunID,
		TestCommand: verifyCmd,
		Confirmed:   true,
	})
	if err != nil || verifyResp.Verification == nil || !verifyResp.Verification.Passed || !verifyResp.Verification.WhitespaceOK || verifyResp.Verification.ExitCode != 0 {
		t.Fatalf("step 5 confirmed integration verification failed: resp=%+v err=%v", verifyResp, err)
	}

	// Verify original Project A workspace uncommitted file AND staging area are 100% untouched!
	originSnapAfter, err := gitservice.SnapshotWorktreeChanges(ctx, rootA)
	if err != nil {
		t.Fatal(err)
	}
	if !originSnapBefore.Equal(originSnapAfter) {
		t.Fatalf("step 5 Project A original workspace/staging modified!\nbefore=%+v\nafter=%+v", originSnapBefore, originSnapAfter)
	}

	// Trace back to Project A's originating group discussion & decision!
	finalRun, _ := engA2.Do(ctx, o.Request{Op: "run.show", ID: runA.RunID})
	t0 := finalRun.Runs[0].Tasks[0]
	if t0.SourceGroupID != grpA.ID || t0.SourceGroupRootCode != decisionCode {
		t.Fatalf("step 5 lost group traceability: group=%q decision=%q", t0.SourceGroupID, t0.SourceGroupRootCode)
	}
	decisionsInGroup, err := mgrA2.Groups().ListDecisions(grpA.ID, 0, 10)
	if err != nil || len(decisionsInGroup) == 0 || decisionsInGroup[0].Code != decisionCode {
		t.Fatalf("step 5 cannot trace back to group decision %s: %+v err=%v", decisionCode, decisionsInGroup, err)
	}
}

type restartOfflineInspectRuntime struct {
	inner     *verifyBindRuntime
	deadPanes map[string]bool
}

func (r *restartOfflineInspectRuntime) Launch(ctx context.Context, run *o.Run, t *o.Task, bind func(o.Location) error) (o.Location, error) {
	return r.inner.Launch(ctx, run, t, bind)
}
func (r *restartOfflineInspectRuntime) Inspect(loc o.Location) (bool, bool, string) {
	if r.deadPanes[loc.Pane] {
		return false, false, ""
	}
	return true, false, ""
}
func (r *restartOfflineInspectRuntime) Stop(loc o.Location) { r.inner.Stop(loc) }
func (r *restartOfflineInspectRuntime) Wake(ctx context.Context, pane, msg string) bool {
	return r.inner.Wake(ctx, pane, msg)
}
