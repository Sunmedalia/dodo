package orchsvc

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dodo/internal/core/events"
	"dodo/internal/inbox"
	o "dodo/internal/orchestration"
)

// Options customizes Service construction (primarily for isolated unit tests).
type Options struct {
	Host        HostPort
	Workers     WorkerLauncherPort
	Root        string
	TrustCheck  func(root string) bool
	ExecuteFunc func(ctx context.Context, req o.Request) (o.Response, error)
	ResumeFunc  func()
}

// Service owns workflow orchestration engine lifecycle, trust/worker policies,
// git verification/integration, worker tool generation, and schedule ticking
// behind narrow HostPort and WorkerLauncherPort contracts.
type Service struct {
	host        HostPort
	workers     WorkerLauncherPort
	root        string
	mu          sync.Mutex
	integration sync.Mutex
	engine      *o.Engine
	fbCancel    context.CancelFunc
	fbDone      chan struct{}
	trustCheck  func(root string) bool
	executeFunc func(ctx context.Context, req o.Request) (o.Response, error)
	resumeFunc  func()
}

// New constructs a Service backed by host and workers.
func New(host HostPort, workers WorkerLauncherPort) *Service {
	return NewWithOptions(Options{
		Host:    host,
		Workers: workers,
	})
}

// NewWithOptions constructs a Service with optional overrides for unit testing.
func NewWithOptions(opts Options) *Service {
	svc := &Service{
		host:        opts.Host,
		workers:     opts.Workers,
		root:        opts.Root,
		trustCheck:  opts.TrustCheck,
		executeFunc: opts.ExecuteFunc,
		resumeFunc:  opts.ResumeFunc,
	}
	if svc.trustCheck == nil && opts.Host != nil {
		svc.trustCheck = opts.Host.IsRootTrusted
	}
	if svc.executeFunc == nil {
		svc.executeFunc = svc.executeOrchestration
	}
	if svc.resumeFunc == nil {
		svc.resumeFunc = svc.resumeEngine
	}
	return svc
}

func (s *Service) rootDir() string {
	if s == nil {
		return ""
	}
	if s.root != "" {
		return s.root
	}
	if s.host != nil {
		return s.host.Root()
	}
	return ""
}

// Orchestrate executes an orchestration request and enforces trust/worker policy.
func (s *Service) Orchestrate(ctx context.Context, req o.Request) (o.Response, error) {
	if s == nil {
		return o.Response{}, errors.New("orchestration service unavailable")
	}
	if req.Op == "workflow.run" || req.Op == "workflow.schedule" {
		if s.trustCheck == nil || !s.trustCheck(s.rootDir()) {
			return o.Response{}, errors.New("trust project in Settings before running workflows")
		}
	}
	if (req.Op == "workflow.schedule" || req.Op == "workflow.unschedule" || req.Op == "workflow.list") && req.Dispatch != "" {
		return o.Response{}, errors.New("worker scheduling disabled")
	}
	if s.executeFunc == nil {
		return o.Response{}, errors.New("orchestration engine unavailable")
	}
	return s.executeFunc(ctx, req)
}

// Resume triggers lazy orchestration engine recovery if an orchestration DB exists.
func (s *Service) Resume() {
	if s != nil && s.resumeFunc != nil {
		s.resumeFunc()
	}
}

// StopGroupFeedback stops the group feedback loop before closing the group SQLite DB
// so an in-flight feedback post finishes cleanly while both databases remain open.
func (s *Service) StopGroupFeedback() {
	if s == nil {
		return
	}
	s.mu.Lock()
	cancel := s.fbCancel
	done := s.fbDone
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

// OrchestrationPath returns the SQLite database path derived from the host inbox path.
func (s *Service) OrchestrationPath() string {
	if s == nil || s.host == nil {
		return ""
	}
	path := s.host.InboxPath()
	if path == "" {
		path = inbox.DefaultPath("", s.rootDir())
	}
	return filepath.Join(filepath.Dir(filepath.Dir(path)), "orchestration", strings.TrimSuffix(filepath.Base(path), ".jsonl")+".db")
}

// LoadedEngine returns the currently opened engine, or nil without lazily opening SQLite.
func (s *Service) LoadedEngine() *o.Engine {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.engine
}

// SetEngine injects an orchestration engine directly (primarily for tests).
func (s *Service) SetEngine(e *o.Engine) {
	if s == nil {
		return
	}
	s.mu.Lock()
	s.engine = e
	s.mu.Unlock()
}

// QueryReadOnly runs a read-only orchestration query against the loaded engine
// when available, or opens the SQLite store read-only if the database file exists.
// Returns found=false, err=nil when no orchestration store exists yet.
func (s *Service) QueryReadOnly(ctx context.Context, op string, checkNotices bool) (o.Response, bool, bool, error) {
	if s == nil {
		return o.Response{}, false, false, nil
	}
	if eng := s.LoadedEngine(); eng != nil {
		var pending bool
		if checkNotices {
			pending = eng.HasPendingNotices(ctx)
		}
		res, err := eng.Do(ctx, o.Request{Op: op})
		return res, pending, true, err
	}
	path := s.OrchestrationPath()
	if path == "" {
		return o.Response{}, false, false, nil
	}
	if _, statErr := os.Stat(path); statErr != nil {
		if os.IsNotExist(statErr) {
			return o.Response{}, false, false, nil
		}
		return o.Response{}, false, false, statErr
	}
	st, openErr := o.OpenReadOnly(path)
	if openErr != nil {
		return o.Response{}, false, false, openErr
	}
	defer st.Close()
	var pending bool
	if checkNotices {
		pending = st.HasPendingNotices(ctx)
	}
	res, err := st.Do(ctx, o.Request{Op: op})
	return res, pending, true, err
}

func (s *Service) resumeEngine() {
	if s == nil || s.host == nil {
		return
	}
	if _, err := os.Stat(s.OrchestrationPath()); err == nil {
		s.host.SpawnBG(func(context.Context) { _, _ = s.Engine() })
	}
}

// Engine lazily opens and starts the orchestration engine and its background loops.
func (s *Service) Engine() (*o.Engine, error) {
	if s == nil || s.host == nil {
		return nil, errors.New("orchestration service unavailable")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.host.IsClosed() {
		return nil, errors.New("workspace closed")
	}
	if s.engine != nil {
		return s.engine, nil
	}
	store, err := o.Open(s.OrchestrationPath())
	if err != nil {
		return nil, err
	}
	e := o.New(store, engineRuntime{workers: s.workers})
	e.SetOnChange(s.host.SignalGroupFeedback)
	s.engine = e
	fbCtx, fbCancel, ok := s.host.NewBackgroundContext()
	if !ok {
		s.engine = nil
		store.Close()
		return nil, errors.New("workspace closed")
	}
	fbDone := make(chan struct{})
	s.fbCancel = fbCancel
	s.fbDone = fbDone
	var feedbackWG sync.WaitGroup
	feedbackWG.Add(1)
	s.host.SpawnBG(func(context.Context) {
		defer close(fbDone)
		defer feedbackWG.Done()
		defer fbCancel()
		s.host.ServeGroupFeedback(fbCtx, e)
	})
	s.host.SpawnBG(func(ctx context.Context) {
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				if s.host.IsRootTrusted(s.rootDir()) {
					_ = e.TickSchedules(ctx, now)
				}
			}
		}
	})
	s.host.SpawnBG(func(ctx context.Context) {
		defer func() {
			feedbackWG.Wait()
			store.Close()
		}()
		e.Serve(ctx)
	})
	return e, nil
}

func (s *Service) executeOrchestration(ctx context.Context, q o.Request) (o.Response, error) {
	e, err := s.Engine()
	if err != nil {
		return o.Response{}, err
	}
	switch q.Op {
	case "workflow.schedule", "workflow.unschedule", "workflow.list":
		return e.Schedules(ctx, q)
	case "run.artifacts", "run.diff", "run.integrate", "run.verify":
		return s.RunGit(ctx, e, q)
	}
	if q.Op == "worker.done" {
		s.collectWorkerDoneEvidence(ctx, e, &q)
	}
	out, err := e.Execute(ctx, q)
	if err == nil && (q.Op == "run.show" || q.Op == "run.list" || q.Op == "run.active") && len(out.Runs) > 0 {
		s.RefreshRunsVerificationStaleness(ctx, e, out.Runs, q.Op == "run.list")
	}
	if err == nil && q.Op == "worker.done" {
		if s.workers != nil {
			s.workers.ForgetWorkerSession(q.Caller)
		}
		if q.Status == "succeeded" && out.RunID != "" && s.host != nil {
			s.host.MarkRunTargetDeliveriesCompleted(out.RunID, q.Caller)
		}
	}
	if err == nil && out.RunID != "" && q.Op != "task.show" && s.host != nil {
		s.host.PublishEvent(events.Event{Type: "task.updated", Detail: q.Op + ":" + out.RunID})
		s.host.EmitChange()
	}
	return out, err
}

type engineRuntime struct {
	workers WorkerLauncherPort
}

func (rt engineRuntime) Launch(ctx context.Context, r *o.Run, t *o.Task, bind func(o.Location) error) (o.Location, error) {
	if rt.workers == nil {
		return o.Location{}, errors.New("worker launcher unavailable")
	}
	d := t.Current()
	worktreeName := ""
	if t.Worktree == "new" || t.Worktree == "new-child" {
		worktreeName = t.Name
		if worktreeName == "" {
			worktreeName = d.Worker
		} else if d.Attempt > 1 {
			worktreeName += fmt.Sprintf("-%d", d.Attempt)
		}
	}
	req := WorkerLaunchRequest{
		Agent:        t.Agent,
		Title:        t.Title,
		Prompt:       r.Prompt(t),
		Coordinator:  r.Coordinator,
		WorktreeMode: t.Worktree,
		WorktreeName: worktreeName,
		ExtraEnv: []string{
			"DODO_RUN_ID=" + r.ID,
			"DODO_TASK_ID=" + t.ID,
			"DODO_DISPATCH_ID=" + d.ID,
			"DODO_WORKER_ID=" + d.Worker,
			"DODO_COORDINATOR_ID=" + r.Coordinator,
		},
	}
	loc, err := rt.workers.LaunchWorker(ctx, req, func(wl WorkerLocation) error {
		return bind(toOrchLocation(wl))
	})
	return toOrchLocation(loc), err
}

func (rt engineRuntime) Inspect(l o.Location) (bool, bool, string) {
	if rt.workers == nil {
		return false, false, ""
	}
	return rt.workers.InspectWorker(l.Pane)
}

func (rt engineRuntime) Stop(l o.Location) {
	if rt.workers == nil {
		return
	}
	rt.workers.StopWorker(l.Pane)
}

func (rt engineRuntime) Wake(ctx context.Context, uid, msg string) bool {
	if rt.workers == nil {
		return false
	}
	return rt.workers.WakeWorker(ctx, uid, msg)
}

func toOrchLocation(wl WorkerLocation) o.Location {
	return o.Location{
		Workspace: wl.Workspace,
		Pane:      wl.Pane,
		Root:      wl.Root,
		Branch:    wl.Branch,
		Base:      wl.Base,
		Session:   wl.Session,
		Delivery:  wl.Delivery,
	}
}
