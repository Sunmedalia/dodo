package core

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/events"
	"dodo/internal/inbox"
	o "dodo/internal/orchestration"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
)

type orchestrationState struct {
	integration    sync.Mutex
	mu             sync.Mutex
	engine         *o.Engine
	sessions       sync.Map
	feedbackKick   chan struct{}
	feedbackCancel context.CancelFunc
	feedbackDone   chan struct{}
	pendingCreated map[string]int
}

// stopGroupFeedback stops the group feedback loop before closing the group SQLite DB
// so an in-flight feedback post finishes cleanly while both databases remain open.
func (s *OrchestrationService) stopGroupFeedback() {
	if s == nil {
		return
	}
	s.state.mu.Lock()
	cancel := s.state.feedbackCancel
	done := s.state.feedbackDone
	s.state.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	if done != nil {
		<-done
	}
}

func (s *OrchestrationService) orchestrationPath() string {
	if s == nil || s.mgr == nil {
		return ""
	}
	m := s.mgr
	path := m.Inbox().Path()
	if path == "" {
		path = inbox.DefaultPath("", m.root)
	}
	return filepath.Join(filepath.Dir(filepath.Dir(path)), "orchestration", strings.TrimSuffix(filepath.Base(path), ".jsonl")+".db")
}

func (s *OrchestrationService) resumeEngine() {
	if s == nil || s.mgr == nil {
		return
	}
	if _, err := os.Stat(s.orchestrationPath()); err == nil {
		s.mgr.spawnBG(func(context.Context) { _, _ = s.engine() })
	}
}

func (s *OrchestrationService) engine() (*o.Engine, error) {
	if s == nil || s.mgr == nil {
		return nil, errors.New("orchestration service unavailable")
	}
	m := s.mgr
	s.state.mu.Lock()
	defer s.state.mu.Unlock()
	if m.closed.Load() {
		return nil, errors.New("workspace closed")
	}
	if s.state.engine != nil {
		return s.state.engine, nil
	}
	store, err := o.Open(s.orchestrationPath())
	if err != nil {
		return nil, err
	}
	if s.state.feedbackKick == nil {
		s.state.feedbackKick = make(chan struct{}, 1)
	}
	e := o.New(store, workerRuntime{m})
	e.SetOnChange(m.Groups().signalGroupFeedback)
	s.state.engine = e
	m.bgMu.Lock()
	if m.bgClosed {
		m.bgMu.Unlock()
		s.state.engine = nil
		store.Close()
		return nil, errors.New("workspace closed")
	}
	fbCtx, fbCancel := context.WithCancel(m.bgCtx)
	fbDone := make(chan struct{})
	s.state.feedbackCancel = fbCancel
	s.state.feedbackDone = fbDone
	m.bgMu.Unlock()
	var feedbackWG sync.WaitGroup
	feedbackWG.Add(1)
	m.spawnBG(func(context.Context) {
		defer close(fbDone)
		defer feedbackWG.Done()
		defer fbCancel()
		m.Groups().serveGroupFeedback(fbCtx, e)
	})
	m.spawnBG(func(ctx context.Context) {
		tick := time.NewTicker(15 * time.Second)
		defer tick.Stop()
		for {
			select {
			case <-ctx.Done():
				return
			case now := <-tick.C:
				m.mu.RLock()
				trusted := config.IsLocalFolderTrusted(m.cfg.TrustedFolders, m.root)
				m.mu.RUnlock()
				if trusted {
					_ = e.TickSchedules(ctx, now)
				}
			}
		}
	})
	m.spawnBG(func(ctx context.Context) {
		defer func() {
			feedbackWG.Wait()
			store.Close()
		}()
		e.Serve(ctx)
	})
	return e, nil
}

func (s *OrchestrationService) executeOrchestration(ctx context.Context, q o.Request) (o.Response, error) {
	e, err := s.engine()
	if err != nil {
		return o.Response{}, err
	}
	m := s.mgr
	switch q.Op {
	case "workflow.schedule", "workflow.unschedule", "workflow.list":
		return e.Schedules(ctx, q)
	case "run.artifacts", "run.diff", "run.integrate", "run.verify":
		return s.runGit(ctx, e, q)
	}
	if q.Op == "worker.done" {
		s.collectWorkerDoneEvidence(ctx, e, &q)
	}
	out, err := e.Execute(ctx, q)
	if err == nil && (q.Op == "run.show" || q.Op == "run.list" || q.Op == "run.active") && len(out.Runs) > 0 {
		s.refreshRunsVerificationStaleness(ctx, e, out.Runs, q.Op == "run.list")
	}
	if err == nil && q.Op == "worker.done" {
		s.state.sessions.Delete(q.Caller)
		if q.Status == "succeeded" {
			if inb := m.Inbox(); inb != nil && out.RunID != "" {
				inb.MarkRunTargetDeliveriesCompleted(out.RunID, q.Caller)
			}
		}
	}
	if err == nil && out.RunID != "" && q.Op != "task.show" {
		m.publishEvent(events.Event{Type: "task.updated", Detail: q.Op + ":" + out.RunID})
		m.emitChange()
	}
	return out, err
}

type toolResolverAdapter struct{ r *toolpath.Resolver }

func (a toolResolverAdapter) ResolveCommand(command string) (string, error) {
	res, err := a.r.Resolve(toolpath.ResolveRequest{
		Primary:       toolpath.Candidate{Command: command},
		DisallowBatch: true,
	})
	if err != nil {
		return "", err
	}
	return res.Path, nil
}

type workerRuntime struct{ m *WorkspaceManager }

func (w workerRuntime) Launch(ctx context.Context, r *o.Run, t *o.Task, bind func(o.Location) error) (o.Location, error) {
	m := w.m
	d := t.Current()
	loc := o.Location{Pane: NewEntityUID(UIDPrefixPane)}
	prompt := r.Prompt(t)
	env := []string{"DODO_RUN_ID=" + r.ID, "DODO_TASK_ID=" + t.ID, "DODO_DISPATCH_ID=" + d.ID, "DODO_WORKER_ID=" + d.Worker, "DODO_COORDINATOR_ID=" + r.Coordinator}
	opts := terminalSpawnOpts{Title: t.Title, ExtraEnv: env, PresetUID: loc.Pane}
	var starts []terminalStart
	kind := PaneAgent
	if t.Agent != "dodo" {
		resolver := m.backend.ToolResolver()
		if resolver == nil {
			return loc, errors.New("tool resolver unavailable")
		}
		if ext, ok := m.AgentBackendFor(t.Agent).(ExternalLaunchBackend); ok {
			spec, lErr := ext.ResolveLaunch(ctx, toolResolverAdapter{r: resolver}, prompt, "", "", nil)
			if lErr != nil {
				return loc, lErr
			}
			kind = PaneTerminal
			opts.startQueue = &starts
			opts.program = spec.Binary
			opts.programArgs = spec.Args
			if len(spec.Env) > 0 {
				opts.ExtraEnv = append(opts.ExtraEnv, spec.Env...)
			}
		} else {
			resolved, err := resolver.Resolve(toolpath.ResolveRequest{Primary: toolpath.Candidate{Command: t.Agent}, DisallowBatch: true})
			if err != nil {
				return loc, err
			}
			if !filepath.IsAbs(resolved.Path) {
				return loc, fmt.Errorf("%s executable missing", t.Agent)
			}
			kind = PaneTerminal
			opts.startQueue = &starts
			opts.program = resolved.Path
			opts.programArgs = []string{prompt}
			if t.Agent == "gemini" {
				opts.programArgs = []string{"-i", prompt}
			}
		}
	}
	var ws *Workspace
	var err error
	m.mu.RLock()
	root := m.root
	if r.Coordinator != "" {
		if caller, _, e := m.mux().resolveTargetLocked(r.Coordinator); e == nil {
			ws = caller
			root = caller.Root
		} else if t.Worktree == "current" || t.Worktree == "new-child" {
			err = e
		}
	}
	if t.Worktree == "current" && ws == nil && err == nil {
		ws = m.activeWorkspaceLocked()
	}
	if strings.HasPrefix(t.Worktree, "existing:") {
		ws, err = m.mux().resolveWorkspaceTargetLocked(strings.TrimPrefix(t.Worktree, "existing:"))
	}
	m.mu.RUnlock()
	if err != nil {
		return loc, err
	}
	if t.Worktree == "new" || t.Worktree == "new-child" {
		if t.Worktree == "new" {
			root = m.root
		}
		head, err := m.cmdRunner.Output(ctx, "", "git", "-C", root, "rev-parse", "--verify", "HEAD")
		if err != nil {
			return loc, fmt.Errorf("cannot resolve git HEAD, use --worktree current for non-git projects: %w", err)
		}
		name := t.Name
		if name == "" {
			name = d.Worker
		} else if d.Attempt > 1 {
			name += fmt.Sprintf("-%d", d.Attempt)
		}
		ws, _, err = m.CreateWorktreeWorkspaceWithOptions(ctx, WorktreeCreateOptions{Name: name, BaseRef: strings.TrimSpace(string(head)), InitialKind: PaneDiff, WaitSetup: true})
		if err != nil {
			return loc, err
		}
		if st := ws.SetupStatus(); st != nil && st.State == "skipped_untrusted" {
			return loc, errors.New(st.Message)
		}
	}
	if ws == nil {
		return loc, errors.New("workspace unavailable")
	}
	m.mu.RLock()
	loc.Workspace, loc.Root, loc.Branch, loc.Base = ws.UID, ws.Root, ws.Branch, ws.BaseRef
	m.mu.RUnlock()
	if err = bind(loc); err != nil {
		return loc, err
	}
	if ctx.Err() != nil {
		return loc, ctx.Err()
	}
	p, _ := m.Layouts().newTabIn(ws.ID, kind, false, opts)
	if p == nil {
		return loc, errors.New("worker tab creation failed")
	}
	if kind == PaneAgent {
		if err = p.Agent.Send(prompt, nil); err != nil {
			return loc, err
		}
		loc.Delivery = "submitted"
		loc.Session = p.Agent.SessionID()
	} else {
		// Run the deferred start on this dispatch goroutine in both UI modes.
		if len(starts) != 1 {
			return loc, errors.New("expected one worker PTY start")
		}
		start := starts[0]
		start.run(ctx)
		start.tab.VTMu.Lock()
		sess, startErr := start.tab.Session, start.tab.ExitErr
		start.tab.VTMu.Unlock()
		if sess == nil {
			if startErr != nil {
				return loc, fmt.Errorf("agent PTY: %w", startErr)
			}
			loc.Delivery = "unknown"
			return loc, errors.New("worker pane closed during startup")
		}
		m.Orchestration().state.sessions.Store(loc.Pane, managedSession{pty: sess, agent: t.Agent})
		loc.Delivery = "argv"
	}
	return loc, nil
}

func (w workerRuntime) target(uid string) (*AgentController, *terminal.Session, *ExternalAgentStatus) {
	if !ValidEntityUID(uid, UIDPrefixPane) {
		return nil, nil, nil
	}
	m := w.m
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, p, err := m.mux().resolveTargetLocked(uid)
	if err != nil {
		return nil, nil, nil
	}
	if p.Agent != nil {
		return p.Agent, nil, nil
	}
	tab := p.ActiveTerminal()
	if tab.IsExited() {
		return nil, nil, nil
	}
	return nil, tab.ActiveSession(), p.ExternalAgentStatus()
}

// Bind the first hook session to the exact PTY launched for a worker.
// A replacement CLI in the same pane must not receive the old worker's mail.
type managedSession struct {
	pty         *terminal.Session
	agent, hook string
}

func (w workerRuntime) matchesWorker(uid string, s *terminal.Session, st *ExternalAgentStatus, required bool) bool {
	sessions := &w.m.Orchestration().state.sessions
	for {
		v, ok := sessions.Load(uid)
		if !ok {
			return !required
		}
		expected := v.(managedSession)
		if s == nil || s != expected.pty {
			return false
		}
		if st == nil {
			return true
		}
		if st.Agent != expected.agent {
			return false
		}
		if expected.hook != "" {
			return st.SessionID == expected.hook
		}
		if st.SessionID == "" {
			return true
		}
		expected.hook = st.SessionID
		if sessions.CompareAndSwap(uid, v, expected) {
			return true
		}
	}
}

func (w workerRuntime) Inspect(l o.Location) (bool, bool, string) {
	a, s, st := w.target(l.Pane)
	if a != nil {
		return true, len(a.summary().Permissions) > 0, a.SessionID()
	}
	if !w.matchesWorker(l.Pane, s, st, true) {
		return false, false, ""
	}
	if st == nil {
		return true, false, ""
	}
	return true, st.State == "permission", st.SessionID
}

func (w workerRuntime) Stop(l o.Location) {
	a, s, st := w.target(l.Pane)
	if a != nil {
		a.Cancel()
	} else if w.matchesWorker(l.Pane, s, st, true) {
		w.m.Orchestration().state.sessions.Delete(l.Pane)
		s.Close()
	}
}

func (w workerRuntime) Wake(ctx context.Context, uid, msg string) bool {
	a, s, st := w.target(uid)
	if a != nil {
		if a.summary().TurnActive {
			return a.Queue(msg, nil, true) == nil
		}
		return a.Send(msg, nil) == nil
	}
	if s == nil || st == nil || (st.State != "completed" && st.State != "idle") || time.Since(st.UpdatedAt) < time.Second || s.HasPendingPromptInput() || s.LastSubmitAt().After(st.UpdatedAt) || !s.BracketedPasteEnabled() {
		return false
	}
	if ctx.Err() != nil || st.Agent == "" || !w.matchesWorker(uid, s, st, false) {
		return false
	}
	// Capture mutable VT state under the same lock as terminal rendering.
	m := w.m
	m.mu.RLock()
	_, p, err := m.mux().resolveTargetLocked(uid)
	if err != nil || p.ActiveTerminal() == nil {
		m.mu.RUnlock()
		return false
	}
	tab := p.ActiveTerminal()
	tab.VTMu.Lock()
	if tab.Session != s || tab.Exited {
		tab.VTMu.Unlock()
		m.mu.RUnlock()
		return false
	}
	meta := s.SnapshotMetadata("")
	tab.VTMu.Unlock()
	m.mu.RUnlock()
	if terminal.InspectSnapshot(meta).Agent != st.Agent {
		return false
	}
	_, current, latest := w.target(uid)
	if current != s || latest != st || s.HasPendingPromptInput() || s.LastSubmitAt().After(st.UpdatedAt) || !s.BracketedPasteEnabled() {
		return false
	}
	return s.SendInput(msg, terminal.InputOptions{Sanitize: true, Submit: true}) == nil
}

func (m *WorkspaceManager) WorkerPaneID(uid string) int {
	if !ValidEntityUID(uid, UIDPrefixPane) {
		return 0
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	_, p, err := m.mux().resolveTargetLocked(uid)
	if err != nil {
		return 0
	}
	return p.ID
}
