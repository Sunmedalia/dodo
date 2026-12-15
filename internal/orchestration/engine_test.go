package orchestration

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"
)

func testStore(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "project.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func do(t *testing.T, s *Store, q Request) Response {
	t.Helper()
	out, err := s.Do(t.Context(), q)
	if err != nil {
		t.Fatalf("%s: %v", q.Op, err)
	}
	return out
}

func TestConcurrentStartAndRecover(t *testing.T) {
	s := testStore(t)
	q := Request{Op: "worker.start", Agent: "codex", Spec: "work", RequestID: "same"}
	var wg sync.WaitGroup
	for range 12 {
		wg.Go(func() {
			if _, err := s.Do(t.Context(), q); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	out := do(t, s, q)
	if len(do(t, s, Request{Op: "worker.list"}).Workers) != 1 {
		t.Fatal("duplicate worker")
	}
	q.Spec = "different"
	if _, err := s.Do(t.Context(), q); err == nil {
		t.Fatal("expected conflict")
	}
	s.Close()
	s2, err := Open(s.path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	if err = s2.Recover(); err != nil {
		t.Fatal(err)
	}
	task := do(t, s2, Request{Op: "task.show", ID: out.TaskID}).Tasks[0]
	if task.Status != "unknown" {
		t.Fatal(task)
	}
	retry := do(t, s2, Request{Op: "task.retry", ID: out.TaskID, Agent: "claude"})
	if retry.DispatchID == out.DispatchID || len(retry.Tasks[0].Attempts) != 2 {
		t.Fatal(retry)
	}
	if _, err = s2.Do(t.Context(), Request{Op: "worker.done", Dispatch: out.DispatchID, Status: "succeeded"}); err == nil {
		t.Fatal("stale report accepted")
	}
	events := do(t, s2, Request{Op: "run.events", ID: out.RunID, Since: 1}).Events
	if len(events) != 2 || events[0].Seq != 2 {
		t.Fatal(events)
	}
}

func TestWorkflowValidation(t *testing.T) {
	for _, input := range []string{"a: {prompt: test, depends_on: [b]}", "a: {prompt: test, depends_on: [a]}", "a: {prompt: test, bad: true}"} {
		if _, err := ParseWorkflow([]byte("name: example\ntasks:\n  " + input)); err == nil {
			t.Fatal(input)
		}
	}
}

type fakeRuntime struct {
	started chan Request
	wake    chan string
}

func (f fakeRuntime) Launch(_ context.Context, r *Run, t *Task, bind func(Location) error) (Location, error) {
	d := t.Current()
	l := Location{Pane: "pane-" + d.ID}
	if err := bind(l); err != nil {
		return l, err
	}
	f.started <- Request{Caller: l.Pane, Dispatch: d.ID, Op: "worker.done", Status: "succeeded", Summary: t.ID}
	return l, nil
}

func (f fakeRuntime) Inspect(Location) (bool, bool, string) { return true, false, "" }
func (f fakeRuntime) Stop(Location)                         {}

func (f fakeRuntime) Wake(_ context.Context, pane, msg string) bool {
	f.wake <- pane + " " + msg
	return true
}

func receive[T any](t *testing.T, c chan T) T {
	t.Helper()
	select {
	case v := <-c:
		return v
	case <-time.After(5 * time.Second):
		t.Fatal("timeout")
		var z T
		return z
	}
}

func TestSupervisedWorkers(t *testing.T) {
	s := testStore(t)
	f := fakeRuntime{make(chan Request, 8), make(chan string, 8)}
	e := New(s, f)
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { defer close(done); e.Serve(ctx) }()
	defer func() { cancel(); <-done }()
	w, err := ParseWorkflow([]byte(`name: example
max_parallel: 2
tasks:
  a: {agent: codex, prompt: backend}
  b: {agent: claude, prompt: frontend}
  c: {agent: dodo, prompt: verify, depends_on: [a,b]}
`))
	if err != nil {
		t.Fatal(err)
	}
	execute := func(q Request) Response {
		t.Helper()
		out, err := e.Execute(ctx, q)
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	run := execute(Request{Op: "workflow.run", Workflow: w, Caller: "coordinator"})
	a, b := receive(t, f.started), receive(t, f.started)
	if a.Summary == "c" || b.Summary == "c" {
		t.Fatal("premature launch")
	}
	if got, err := s.Resolve(ctx, "task:"+a.Summary); err != nil || got != a.Caller {
		t.Fatal(got, err)
	}
	ask := a
	ask.Op = "task.ask"
	ask.Question = "schema"
	ask.Options = []string{"new", "old"}
	gate := execute(ask).Gates[0]
	if _, err = e.Execute(ctx, a); err == nil {
		t.Fatal("blocked task succeeded")
	}
	execute(Request{Op: "gate.resolve", ID: gate.ID, Choice: "2"})
	execute(a)
	if got := execute(Request{Op: "task.show", ID: "c"}).Tasks[0].Status; got != "pending" {
		t.Fatal(got)
	}
	execute(b)
	c := receive(t, f.started)
	if c.Summary != "c" {
		t.Fatal(c)
	}
	execute(c)
	if got := execute(Request{Op: "run.show", ID: run.RunID}).Runs[0].Status; got != "succeeded" {
		t.Fatal(got)
	}
	for {
		if msg := receive(t, f.wake); strings.Contains(msg, "c succeeded") {
			break
		}
	}
}

func TestFailureBlocksAndRetry(t *testing.T) {
	s := testStore(t)
	r := do(t, s, Request{Op: "run.create", Limit: 1})
	a := do(t, s, Request{Op: "task.create", ID: "a", Run: r.RunID, Spec: "a"})
	do(t, s, Request{Op: "task.create", ID: "b", Run: r.RunID, Spec: "b", Depends: []string{"a"}})
	do(t, s, Request{Op: "worker.stop", ID: a.WorkerID})
	if got := do(t, s, Request{Op: "task.show", ID: "b"}).Tasks[0].Status; got != "blocked" {
		t.Fatal(got)
	}
	do(t, s, Request{Op: "task.retry", ID: "a"})
	if got := do(t, s, Request{Op: "task.show", ID: "b"}).Tasks[0].Status; got != "pending" {
		t.Fatal(got)
	}
}

func TestScheduleSnapshot(t *testing.T) {
	s := testStore(t)
	e := New(s, nil)
	w, err := ParseWorkflow([]byte("name: sample\ntasks:\n  check: {prompt: test}"))
	if err != nil {
		t.Fatal(err)
	}
	out, err := s.Schedules(t.Context(), Request{Op: "workflow.schedule", Every: time.Hour, Workflow: w})
	if err != nil {
		t.Fatal(err)
	}
	rec := out.Schedules[0]
	for range 2 {
		if err = e.TickSchedules(t.Context(), rec.Next); err != nil {
			t.Fatal(err)
		}
	}
	if got := len(do(t, s, Request{Op: "run.list"}).Runs); got != 1 {
		t.Fatal(got)
	}
	if _, err = s.Schedules(t.Context(), Request{Op: "workflow.unschedule", ID: rec.ID}); err != nil {
		t.Fatal(err)
	}
}
