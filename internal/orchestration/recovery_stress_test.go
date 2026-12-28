package orchestration

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

type recoveryFakeRuntime struct {
	mu       sync.Mutex
	alive    map[string]bool
	launches int
	wakes    []string
	failWake bool
	bindOnly bool // simulates crash after pane bind before worker.started receipt
}

func (f *recoveryFakeRuntime) Launch(_ context.Context, _ *Run, t *Task, bind func(Location) error) (Location, error) {
	f.mu.Lock()
	f.launches++
	n := f.launches
	bindOnly := f.bindOnly
	f.mu.Unlock()
	loc := Location{Pane: fmt.Sprintf("pn_w%d_%s", n, t.ID), Root: "/tmp/wt", Base: "abc123"}
	if err := bind(loc); err != nil {
		return loc, err
	}
	if bindOnly {
		loc.Delivery = "unknown"
		return loc, fmt.Errorf("process crashed after pane bind")
	}
	f.mu.Lock()
	if f.alive == nil {
		f.alive = map[string]bool{}
	}
	f.alive[loc.Pane] = true
	f.mu.Unlock()
	return loc, nil
}

func (f *recoveryFakeRuntime) Inspect(loc Location) (alive, permission bool, session string) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.alive[loc.Pane], false, ""
}

func (f *recoveryFakeRuntime) Stop(loc Location) {
	f.mu.Lock()
	delete(f.alive, loc.Pane)
	f.mu.Unlock()
}

func (f *recoveryFakeRuntime) Wake(_ context.Context, pane, msg string) bool {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.failWake {
		return false
	}
	f.wakes = append(f.wakes, pane+"|"+msg)
	return true
}

func TestRecoveryTransitionTableAllStates(t *testing.T) {
	t.Parallel()

	openGate := []*Gate{{ID: "g1", Question: "Approve schema?"}}
	cases := []struct {
		name      string
		task      *Task
		disp      *Dispatch
		alive     bool
		wantAct   RecoveryAction
		wantTo    string
		wantOGate bool
	}{
		{"terminal_succeeded", &Task{ID: "t1", Status: "succeeded"}, &Dispatch{ID: "d1", Status: "succeeded"}, false, RecoveryKeepTerminal, "succeeded", false},
		{"terminal_failed", &Task{ID: "t2", Status: "failed"}, &Dispatch{ID: "d2", Status: "failed"}, false, RecoveryKeepTerminal, "failed", false},
		{"terminal_cancelled", &Task{ID: "t3", Status: "cancelled"}, &Dispatch{ID: "d3", Status: "cancelled"}, false, RecoveryKeepTerminal, "cancelled", false},
		{"unknown_preserved", &Task{ID: "t4", Status: "unknown"}, &Dispatch{ID: "d4", Status: "unknown"}, false, RecoveryKeepUnknown, "unknown", false},
		{"dispatching_unbound_requeue", &Task{ID: "t5", Status: "dispatching"}, &Dispatch{ID: "d5", Status: "dispatching"}, false, RecoveryRequeue, "dispatching", false},
		{"dispatching_bound_unknown", &Task{ID: "t6", Status: "dispatching"}, &Dispatch{ID: "d6", Status: "dispatching", Location: Location{Pane: "pn_1"}}, false, RecoveryMarkUnknown, "unknown", false},
		{"running_alive_kept", &Task{ID: "t7", Status: "running"}, &Dispatch{ID: "d7", Status: "running", Location: Location{Pane: "pn_2"}}, true, RecoveryKeepRunning, "running", false},
		{"running_dead_unknown", &Task{ID: "t8", Status: "running"}, &Dispatch{ID: "d8", Status: "running", Location: Location{Pane: "pn_3"}}, false, RecoveryMarkUnknown, "unknown", false},
		{"blocked_gate_alive_kept", &Task{ID: "t9", Status: "blocked", Gates: openGate}, &Dispatch{ID: "d9", Status: "blocked", Location: Location{Pane: "pn_4"}}, true, RecoveryKeepBlocked, "blocked", true},
		{"blocked_gate_dead_unknown_keeps_gate", &Task{ID: "t10", Status: "blocked", Gates: openGate}, &Dispatch{ID: "d10", Status: "blocked", Location: Location{Pane: "pn_5"}}, false, RecoveryMarkUnknown, "unknown", true},
		{"retried_pending_with_prior_failed_attempt", &Task{ID: "t11", Status: "pending"}, &Dispatch{ID: "d11", Status: "failed"}, false, RecoveryRequeue, "pending", false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ClassifyRecovery("run-1", tc.task, tc.disp, tc.alive)
			if got.Action != tc.wantAct || got.ToStatus != tc.wantTo || got.HasOpenGate != tc.wantOGate {
				t.Fatalf("ClassifyRecovery(%s) = %+v, want action=%s to=%s openGate=%v", tc.name, got, tc.wantAct, tc.wantTo, tc.wantOGate)
			}
		})
	}
}

func TestFaultInjectionRestartPreservesGateAndCarriesDecisionOnRetry(t *testing.T) {
	t.Parallel()

	dbPath := filepath.Join(t.TempDir(), "orch.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	rt := &recoveryFakeRuntime{alive: map[string]bool{}}
	eng := New(st, rt)
	ctx := context.Background()

	// Create a run with task A -> dependent task B.
	created, err := eng.Do(ctx, Request{Op: "run.create", Title: "fault-test", Coordinator: "pn_coord"})
	if err != nil {
		t.Fatal(err)
	}
	tA, err := eng.Do(ctx, Request{Op: "task.create", Run: created.RunID, ID: "tA", Title: "API", Spec: "implement API", Agent: "codex"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Do(ctx, Request{Op: "task.create", Run: created.RunID, ID: "tB", Title: "Integration", Spec: "verify API", Agent: "claude", Depends: []string{"tA"}}); err != nil {
		t.Fatal(err)
	}

	// Launch task A normally.
	show, _ := eng.Do(ctx, Request{Op: "run.show", ID: created.RunID})
	eng.launch(ctx, show.Runs[0], show.Runs[0].Task("tA"))
	show, _ = eng.Do(ctx, Request{Op: "run.show", ID: created.RunID})
	dispA := show.Runs[0].Task("tA").Current()

	// Worker A asks a decision gate -> task A blocked, task B stays blocked on dependency.
	asked, err := eng.Do(ctx, Request{
		Op:       "task.ask",
		Dispatch: dispA.ID,
		Caller:   dispA.Pane,
		Question: "Choose protocol",
		Options:  []string{"REST", "gRPC"},
	})
	if err != nil || len(asked.Gates) != 1 {
		t.Fatalf("task.ask failed: %+v %v", asked, err)
	}
	gateID := asked.Gates[0].ID

	// Simulate daemon crash & restart where worker A's PTY did not survive.
	_ = st.Close()
	st2, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st2.Close()
	rt2 := &recoveryFakeRuntime{alive: map[string]bool{}} // dispA.Pane is NOT alive
	eng2 := New(st2, rt2)

	decisions, err := eng2.RecoverOnStartup(ctx)
	if err != nil {
		t.Fatalf("RecoverOnStartup: %v", err)
	}
	var sawUnknownWithGate bool
	for _, d := range decisions {
		if d.TaskID == "tA" && d.Action == RecoveryMarkUnknown && d.HasOpenGate {
			sawUnknownWithGate = true
		}
	}
	if !sawUnknownWithGate {
		t.Fatalf("expected tA marked unknown with open gate preserved, got %+v", decisions)
	}

	// Retrying before answering gate must be REFUSED.
	if _, err := eng2.Do(ctx, Request{Op: "task.retry", Run: created.RunID, ID: "tA"}); err == nil {
		t.Fatal("retry must refuse while gate is open")
	}

	// Answering gate while worker is unknown resolves the gate but keeps status "unknown" for verification.
	if _, err := eng2.Do(ctx, Request{Op: "gate.resolve", ID: gateID, Choice: "2"}); err != nil {
		t.Fatalf("gate.resolve: %v", err)
	}
	show2, _ := eng2.Do(ctx, Request{Op: "run.show", ID: created.RunID})
	if got := show2.Runs[0].Task("tA").Status; got != "unknown" {
		t.Fatalf("after resolving gate on lost worker, status = %q, want unknown", got)
	}

	// Operator retries task A -> new dispatch prompt MUST carry the confirmed decision "gRPC"!
	if _, err := eng2.Do(ctx, Request{Op: "task.retry", Run: created.RunID, ID: "tA"}); err != nil {
		t.Fatalf("task.retry after gate resolution: %v", err)
	}
	show3, _ := eng2.Do(ctx, Request{Op: "run.show", ID: created.RunID})
	prompt := show3.Runs[0].Prompt(show3.Runs[0].Task("tA"))
	if !strings.Contains(prompt, `Decision "Choose protocol": "gRPC"`) {
		t.Fatalf("retried prompt missing resolved gate decision:\n%s", prompt)
	}
	_ = tA
}

func TestOrchestration100xIdempotencyOutOfOrderAndRestart(t *testing.T) {
	t.Parallel()

	dbPath := filepath.Join(t.TempDir(), "stress100.db")
	st, err := Open(dbPath)
	if err != nil {
		t.Fatal(err)
	}
	defer st.Close()
	rt := &recoveryFakeRuntime{alive: map[string]bool{}}
	eng := New(st, rt)
	ctx := context.Background()

	dupWorkers := 0
	overwrittenCompleted := 0
	skippedOpenGates := 0

	for iter := 0; iter < 100; iter++ {
		reqKey := fmt.Sprintf("req-create-%d", iter)
		qCreate := Request{
			Op:          "worker.start",
			RequestID:   reqKey,
			Title:       fmt.Sprintf("run-%d", iter),
			Spec:        "work",
			Agent:       "codex",
			Coordinator: "pn_coord",
		}
		first, err := eng.Do(ctx, qCreate)
		if err != nil {
			t.Fatalf("iter %d create: %v", iter, err)
		}
		// Duplicate request with identical RequestID must return same RunID/DispatchID without creating a second worker.
		dup, err := eng.Do(ctx, qCreate)
		if err != nil {
			t.Fatalf("iter %d dup create: %v", iter, err)
		}
		if dup.RunID != first.RunID || dup.DispatchID != first.DispatchID {
			dupWorkers++
		}

		// Launch attempt 1.
		show, _ := eng.Do(ctx, Request{Op: "run.show", ID: first.RunID})
		eng.launch(ctx, show.Runs[0], show.Runs[0].Tasks[0])
		show, _ = eng.Do(ctx, Request{Op: "run.show", ID: first.RunID})
		d1 := show.Runs[0].Tasks[0].Current()

		// Open a gate -> attempt 1 tries to succeed before gate resolved -> MUST fail!
		ask, err := eng.Do(ctx, Request{Op: "task.ask", Dispatch: d1.ID, Caller: d1.Pane, Question: "ok?", Options: []string{"yes"}})
		if err != nil {
			t.Fatalf("iter %d ask: %v", iter, err)
		}
		if _, err := eng.Do(ctx, Request{Op: "worker.done", Dispatch: d1.ID, Caller: d1.Pane, Status: "succeeded", Summary: "bypass"}); err == nil {
			skippedOpenGates++
		}

		// Resolve gate, complete attempt 1 with idempotent RequestID, then replay duplicate AND stale conflicting done!
		if _, err := eng.Do(ctx, Request{Op: "gate.resolve", ID: ask.Gates[0].ID, Choice: "1"}); err != nil {
			t.Fatalf("iter %d gate.resolve: %v", iter, err)
		}
		doneReq := Request{Op: "worker.done", RequestID: fmt.Sprintf("done-%d", iter), Dispatch: d1.ID, Caller: d1.Pane, Status: "succeeded", Summary: "clean-v1"}
		if _, err := eng.Do(ctx, doneReq); err != nil {
			t.Fatalf("iter %d done: %v", iter, err)
		}
		// Exact replay returns cached receipt.
		if _, err := eng.Do(ctx, doneReq); err != nil {
			t.Fatalf("iter %d replay done: %v", iter, err)
		}
		// Out-of-order / late failure report from old instance MUST be rejected and NEVER overwrite completed result.
		if _, err := eng.Do(ctx, Request{Op: "worker.done", RequestID: fmt.Sprintf("late-%d", iter), Dispatch: d1.ID, Caller: d1.Pane, Status: "failed", Summary: "late-crash"}); err == nil {
			overwrittenCompleted++
		}
		// Simulated restart recovery must leave succeeded task immutable.
		if _, err := eng.RecoverOnStartup(ctx); err != nil {
			t.Fatalf("iter %d recover: %v", iter, err)
		}
		// Idempotent NotifyMessage repeated twice must insert at most 1 row.
		if err := eng.NotifyMessage(first.RunID, "pn_coord", fmt.Sprintf("msg-%d", iter), "reply"); err != nil {
			t.Fatalf("iter %d notify 1: %v", iter, err)
		}
		if err := eng.NotifyMessage(first.RunID, "pn_coord", fmt.Sprintf("msg-%d", iter), "reply"); err != nil {
			t.Fatalf("iter %d notify 2: %v", iter, err)
		}

		after, _ := eng.Do(ctx, Request{Op: "run.show", ID: first.RunID})
		t0 := after.Runs[0].Tasks[0]
		if len(t0.Attempts) != 1 {
			dupWorkers++
		}
		if t0.Status != "succeeded" || t0.Current().Result == nil || t0.Current().Result.Summary != "clean-v1" {
			overwrittenCompleted++
		}
	}

	if dupWorkers != 0 || overwrittenCompleted != 0 || skippedOpenGates != 0 {
		t.Fatalf("100x stress invariants violated: dupWorkers=%d overwrittenCompleted=%d skippedOpenGates=%d",
			dupWorkers, overwrittenCompleted, skippedOpenGates)
	}

	// Verify late-report diagnostics were recorded in events table.
	var lateCount int
	if err := st.db.QueryRow("SELECT COUNT(*) FROM events WHERE kind='worker.late_report'").Scan(&lateCount); err != nil {
		t.Fatal(err)
	}
	if lateCount != 100 {
		t.Fatalf("recorded worker.late_report events = %d, want 100", lateCount)
	}
	// Verify NotifyMessage idempotency: exactly 100 inbox notices (not 200).
	var noticeCount int
	if err := st.db.QueryRow("SELECT COUNT(*) FROM notices WHERE body LIKE 'Inbox reply msg-%'").Scan(&noticeCount); err != nil {
		t.Fatal(err)
	}
	if noticeCount != 100 {
		t.Fatalf("idempotent NotifyMessage rows = %d, want 100", noticeCount)
	}
}
