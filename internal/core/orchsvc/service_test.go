package orchsvc

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/core/events"
	o "dodo/internal/orchestration"
)

type fakeHost struct {
	root      string
	inboxPath string
	closed    atomic.Bool
	trusted   atomic.Bool
	bgClosed  atomic.Bool

	bgCtx    context.Context
	bgCancel context.CancelFunc
	bgWG     sync.WaitGroup

	mu                sync.Mutex
	events            []events.Event
	emitCount         int
	signalCount       int
	completedDelivery [][2]string
	serveStarted      chan struct{}
	serveStopped      chan struct{}
}

func newFakeHost(t *testing.T) *fakeHost {
	t.Helper()
	ctx, cancel := context.WithCancel(context.Background())
	h := &fakeHost{
		root:         t.TempDir(),
		inboxPath:    filepath.Join(t.TempDir(), "inbox", "project.jsonl"),
		bgCtx:        ctx,
		bgCancel:     cancel,
		serveStarted: make(chan struct{}, 1),
		serveStopped: make(chan struct{}, 1),
	}
	h.trusted.Store(true)
	t.Cleanup(func() {
		h.bgClosed.Store(true)
		cancel()
		h.bgWG.Wait()
	})
	return h
}

func (h *fakeHost) Root() string              { return h.root }
func (h *fakeHost) InboxPath() string         { return h.inboxPath }
func (h *fakeHost) IsClosed() bool            { return h.closed.Load() }
func (h *fakeHost) IsRootTrusted(string) bool { return h.trusted.Load() }
func (h *fakeHost) PublishEvent(ev events.Event) {
	h.mu.Lock()
	h.events = append(h.events, ev)
	h.mu.Unlock()
}
func (h *fakeHost) EmitChange()          { h.mu.Lock(); h.emitCount++; h.mu.Unlock() }
func (h *fakeHost) SignalGroupFeedback() { h.mu.Lock(); h.signalCount++; h.mu.Unlock() }
func (h *fakeHost) NewBackgroundContext() (context.Context, context.CancelFunc, bool) {
	if h.bgClosed.Load() {
		return nil, nil, false
	}
	ctx, cancel := context.WithCancel(h.bgCtx)
	return ctx, cancel, true
}
func (h *fakeHost) SpawnBG(fn func(context.Context)) {
	if h.bgClosed.Load() {
		return
	}
	h.bgWG.Add(1)
	go func() {
		defer h.bgWG.Done()
		fn(h.bgCtx)
	}()
}
func (h *fakeHost) ServeGroupFeedback(ctx context.Context, _ *Engine) {
	select {
	case h.serveStarted <- struct{}{}:
	default:
	}
	<-ctx.Done()
	select {
	case h.serveStopped <- struct{}{}:
	default:
	}
}
func (h *fakeHost) MarkRunTargetDeliveriesCompleted(runID, caller string) {
	h.mu.Lock()
	h.completedDelivery = append(h.completedDelivery, [2]string{runID, caller})
	h.mu.Unlock()
}

type fakeWorkers struct {
	mu         sync.Mutex
	launchReqs []WorkerLaunchRequest
	launchLoc  WorkerLocation
	launchErr  error
	inspectRes struct {
		alive, perm bool
		session     string
	}
	stopped   []string
	woken     [][2]string
	wakeOK    bool
	forgotten []string
	intRoot   string
	intErr    error
	intCalls  [][2]string
}

func (w *fakeWorkers) LaunchWorker(_ context.Context, req WorkerLaunchRequest, bind func(WorkerLocation) error) (WorkerLocation, error) {
	w.mu.Lock()
	w.launchReqs = append(w.launchReqs, req)
	loc := w.launchLoc
	err := w.launchErr
	w.mu.Unlock()
	if err != nil {
		return loc, err
	}
	if bind != nil {
		if bErr := bind(loc); bErr != nil {
			return loc, bErr
		}
	}
	return loc, nil
}
func (w *fakeWorkers) InspectWorker(string) (bool, bool, string) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.inspectRes.alive, w.inspectRes.perm, w.inspectRes.session
}
func (w *fakeWorkers) StopWorker(paneUID string) {
	w.mu.Lock()
	w.stopped = append(w.stopped, paneUID)
	w.mu.Unlock()
}
func (w *fakeWorkers) WakeWorker(_ context.Context, paneUID, msg string) bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.woken = append(w.woken, [2]string{paneUID, msg})
	return w.wakeOK
}
func (w *fakeWorkers) ForgetWorkerSession(paneUID string) {
	w.mu.Lock()
	w.forgotten = append(w.forgotten, paneUID)
	w.mu.Unlock()
}
func (w *fakeWorkers) CreateIntegrationWorktree(_ context.Context, name, baseRef string) (string, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.intCalls = append(w.intCalls, [2]string{name, baseRef})
	return w.intRoot, w.intErr
}

func TestServicePoliciesAndNilGuards(t *testing.T) {
	t.Parallel()
	var nilSvc *Service
	if _, err := nilSvc.Orchestrate(context.Background(), o.Request{Op: "run.list"}); err == nil {
		t.Fatal("expected error from nil service")
	}
	if nilSvc.OrchestrationPath() != "" || nilSvc.LoadedEngine() != nil {
		t.Fatal("expected zero values from nil service")
	}
	nilSvc.Resume()
	nilSvc.StopGroupFeedback()

	executed := false
	trusted := false
	svc := NewWithOptions(Options{
		TrustCheck: func(string) bool { return trusted },
		ExecuteFunc: func(context.Context, o.Request) (o.Response, error) {
			executed = true
			return o.Response{RunID: "r1"}, nil
		},
	})

	for _, op := range []string{"workflow.run", "workflow.schedule"} {
		if _, err := svc.Orchestrate(context.Background(), o.Request{Op: op}); err == nil || !strings.Contains(err.Error(), "trust project") {
			t.Fatalf("%s: expected untrusted workflow refusal, got %v", op, err)
		}
	}
	trusted = true
	for _, op := range []string{"workflow.schedule", "workflow.unschedule", "workflow.list"} {
		if _, err := svc.Orchestrate(context.Background(), o.Request{Op: op, Dispatch: "d1"}); err == nil || !strings.Contains(err.Error(), "worker scheduling disabled") {
			t.Fatalf("%s: expected worker scheduling refusal, got %v", op, err)
		}
	}
	if _, err := svc.Orchestrate(context.Background(), o.Request{Op: "run.list"}); err != nil || !executed {
		t.Fatalf("run.list failed: err=%v executed=%v", err, executed)
	}
}

func TestOrchestrationPathResumeAndReadOnlyQuery(t *testing.T) {
	t.Parallel()
	h := newFakeHost(t)
	svc := New(h, &fakeWorkers{})

	gotPath := svc.OrchestrationPath()
	wantSuffix := filepath.Join("orchestration", "project.db")
	if !strings.HasSuffix(gotPath, wantSuffix) {
		t.Fatalf("OrchestrationPath()=%q, want suffix %q", gotPath, wantSuffix)
	}

	// Missing DB: QueryReadOnly reports found=false with no error, Resume is a no-op.
	if _, _, found, err := svc.QueryReadOnly(context.Background(), "run.list", true); err != nil || found {
		t.Fatalf("expected found=false err=nil for absent DB, got found=%v err=%v", found, err)
	}
	svc.Resume()
	time.Sleep(30 * time.Millisecond)
	if svc.LoadedEngine() != nil {
		t.Fatal("Resume opened engine when DB file did not exist")
	}

	// Seed DB on disk without opening Engine -> QueryReadOnly reads it read-only.
	st, err := o.Open(gotPath)
	if err != nil {
		t.Fatal(err)
	}
	created, err := st.Do(context.Background(), o.Request{Op: "run.create", Title: "persisted"})
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	res, _, found, err := svc.QueryReadOnly(context.Background(), "run.list", true)
	if err != nil || !found || len(res.Runs) != 1 || res.Runs[0].ID != created.RunID {
		t.Fatalf("QueryReadOnly mismatch: found=%v err=%v runs=%+v", found, err, res.Runs)
	}
	if svc.LoadedEngine() != nil {
		t.Fatal("QueryReadOnly should not lazily initialize Engine")
	}

	// Now Resume opens Engine in background since DB exists.
	svc.Resume()
	deadline := time.Now().Add(3 * time.Second)
	for svc.LoadedEngine() == nil && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if svc.LoadedEngine() == nil {
		t.Fatal("expected Resume to load existing orchestration DB")
	}
	svc.StopGroupFeedback()
}

func TestEngineLifecycleClosedChecksAndWorkerDoneEvents(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Closed host rejects Engine().
	closedHost := newFakeHost(t)
	closedHost.closed.Store(true)
	if _, err := New(closedHost, nil).Engine(); err == nil || !strings.Contains(err.Error(), "workspace closed") {
		t.Fatalf("expected closed error, got %v", err)
	}

	// bgClosed rejects Engine() and cleans up store.
	bgClosedHost := newFakeHost(t)
	bgClosedHost.bgClosed.Store(true)
	if _, err := New(bgClosedHost, nil).Engine(); err == nil || !strings.Contains(err.Error(), "workspace closed") {
		t.Fatalf("expected bgClosed error, got %v", err)
	}

	// Normal lifecycle: feedback loop starts, worker.done forgets session & marks inbox completed,
	// events/emitChange fire, StopGroupFeedback stops feedback loop cleanly.
	h := newFakeHost(t)
	w := &fakeWorkers{
		launchLoc: WorkerLocation{Pane: "pn_w1", Workspace: "ws_1", Root: h.root, Delivery: "submitted"},
	}
	svc := New(h, w)
	eng, err := svc.Engine()
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-h.serveStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("ServeGroupFeedback did not start")
	}

	runRes, err := svc.Orchestrate(ctx, o.Request{Op: "run.create", Title: "flow"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Do(ctx, o.Request{Op: "task.create", Run: runRes.RunID, ID: "t1", Title: "Task 1", Spec: "do work", Agent: "claude", Worktree: "current"}); err != nil {
		t.Fatal(err)
	}
	show, err := eng.Do(ctx, o.Request{Op: "run.show", ID: runRes.RunID})
	if err != nil {
		t.Fatal(err)
	}
	eng.LaunchTask(ctx, show.Runs[0], show.Runs[0].Tasks[0])
	show, _ = eng.Do(ctx, o.Request{Op: "run.show", ID: runRes.RunID})
	disp := show.Runs[0].Tasks[0].Current()

	if _, err := svc.Orchestrate(ctx, o.Request{
		Op:       "worker.done",
		Dispatch: disp.ID,
		Caller:   "pn_w1",
		Status:   "succeeded",
		Summary:  "all done",
	}); err != nil {
		t.Fatalf("worker.done: %v", err)
	}

	w.mu.Lock()
	forgotten := append([]string(nil), w.forgotten...)
	w.mu.Unlock()
	if len(forgotten) != 1 || forgotten[0] != "pn_w1" {
		t.Fatalf("expected ForgetWorkerSession(pn_w1), got %v", forgotten)
	}

	h.mu.Lock()
	deliveries := append([][2]string(nil), h.completedDelivery...)
	evs := append([]events.Event(nil), h.events...)
	emits := h.emitCount
	signals := h.signalCount
	h.mu.Unlock()

	if len(deliveries) != 1 || deliveries[0] != [2]string{runRes.RunID, "pn_w1"} {
		t.Fatalf("expected completed delivery for (%s, pn_w1), got %v", runRes.RunID, deliveries)
	}
	if len(evs) == 0 || emits == 0 || signals == 0 {
		t.Fatalf("expected events/emitChange/signalGroupFeedback calls, got events=%d emits=%d signals=%d", len(evs), emits, signals)
	}

	// task.show must not emit change or publish task.updated.
	beforeEvs, beforeEmits := len(evs), emits
	if _, err := svc.Orchestrate(ctx, o.Request{Op: "task.show", Run: runRes.RunID, ID: "t1"}); err != nil {
		t.Fatal(err)
	}
	h.mu.Lock()
	afterEvs, afterEmits := len(h.events), h.emitCount
	h.mu.Unlock()
	if afterEvs != beforeEvs || afterEmits != beforeEmits {
		t.Fatalf("task.show should not publish event or emitChange: evs %d->%d emits %d->%d", beforeEvs, afterEvs, beforeEmits, afterEmits)
	}

	svc.StopGroupFeedback()
	select {
	case <-h.serveStopped:
	case <-time.After(2 * time.Second):
		t.Fatal("ServeGroupFeedback did not stop after StopGroupFeedback()")
	}
}

func TestEngineRuntimeAdapter(t *testing.T) {
	t.Parallel()
	ctx := context.Background()

	// Nil worker launcher fails safely.
	nilRT := engineRuntime{}
	if _, err := nilRT.Launch(ctx, &o.Run{}, &o.Task{}, nil); err == nil {
		t.Fatal("expected error from nil launcher")
	}
	if alive, perm, sess := nilRT.Inspect(o.Location{Pane: "pn_1"}); alive || perm || sess != "" {
		t.Fatalf("expected false inspect on nil launcher, got %v %v %q", alive, perm, sess)
	}
	nilRT.Stop(o.Location{Pane: "pn_1"})
	if nilRT.Wake(ctx, "pn_1", "hi") {
		t.Fatal("expected false wake on nil launcher")
	}

	w := &fakeWorkers{
		launchLoc: WorkerLocation{Workspace: "ws_1", Pane: "pn_9", Root: "/tmp/wt", Branch: "feat", Base: "abc", Session: "s1", Delivery: "submitted"},
		wakeOK:    true,
	}
	w.inspectRes.alive = true
	w.inspectRes.perm = true
	w.inspectRes.session = "s1"

	rt := engineRuntime{workers: w}
	run := &o.Run{ID: "run_1", Coordinator: "pn_coord"}
	task := &o.Task{
		ID:       "t1",
		Name:     "feat",
		Title:    "Build feature",
		Spec:     "implement it",
		Agent:    "codex",
		Worktree: "new",
		Attempts: []*o.Dispatch{{ID: "dp_2", Worker: "wk_2", Attempt: 2}},
	}
	var bound o.Location
	loc, err := rt.Launch(ctx, run, task, func(l o.Location) error {
		bound = l
		return nil
	})
	if err != nil {
		t.Fatalf("Launch: %v", err)
	}
	if loc.Pane != "pn_9" || bound.Pane != "pn_9" || loc.Delivery != "submitted" {
		t.Fatalf("unexpected location/bound: loc=%+v bound=%+v", loc, bound)
	}
	if len(w.launchReqs) != 1 || w.launchReqs[0].WorktreeName != "feat-2" || w.launchReqs[0].Agent != "codex" {
		t.Fatalf("unexpected launch request: %+v", w.launchReqs)
	}
	envVal := func(env []string, key string) string {
		prefix := key + "="
		for _, item := range env {
			if strings.HasPrefix(item, prefix) {
				return item[len(prefix):]
			}
		}
		return ""
	}
	if envVal(w.launchReqs[0].ExtraEnv, "DODO_DISPATCH_ID") != "dp_2" ||
		envVal(w.launchReqs[0].ExtraEnv, "DODO_COORDINATOR_ID") != "pn_coord" {
		t.Fatalf("missing dispatch/coordinator env: %v", w.launchReqs[0].ExtraEnv)
	}

	alive, perm, sess := rt.Inspect(loc)
	if !alive || !perm || sess != "s1" {
		t.Fatalf("Inspect mismatch: %v %v %q", alive, perm, sess)
	}
	rt.Stop(loc)
	if len(w.stopped) != 1 || w.stopped[0] != "pn_9" {
		t.Fatalf("Stop mismatch: %v", w.stopped)
	}
	if !rt.Wake(ctx, "pn_9", "ping") || len(w.woken) != 1 || w.woken[0] != [2]string{"pn_9", "ping"} {
		t.Fatalf("Wake mismatch: %v", w.woken)
	}
}
