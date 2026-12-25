package core

import (
	"context"
	"errors"
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core/events"
	"dodo/internal/core/muxrpc"
	"dodo/internal/core/orchsvc"
	gitservice "dodo/internal/git"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
)

// groupFeedbackCompatState preserves the narrow mutex/channel/map fields
// accessed directly by group_task.go without modifying group_*.go.
type groupFeedbackCompatState struct {
	mu             sync.Mutex
	feedbackKick   chan struct{}
	pendingCreated map[string]int
}

// OrchestrationService embeds *orchsvc.Service and adapts WorkspaceManager to
// orchsvc's narrow HostPort and WorkerLauncherPort interfaces while preserving
// 100% compatibility for internal/core callers.
type OrchestrationService struct {
	*orchsvc.Service
	state    groupFeedbackCompatState
	launcher *managerWorkerLauncher
}

func newOrchestrationService(m *WorkspaceManager) *OrchestrationService {
	svc := &OrchestrationService{
		state: groupFeedbackCompatState{
			feedbackKick: make(chan struct{}, 1),
		},
		launcher: &managerWorkerLauncher{m: m},
	}
	host := &managerOrchHost{m: m, svc: svc}
	svc.Service = orchsvc.New(host, svc.launcher)
	return svc
}

// Orchestration returns the OrchestrationService owned by this WorkspaceManager.
func (m *WorkspaceManager) Orchestration() *OrchestrationService {
	if m == nil {
		return nil
	}
	if m.orchSvc == nil {
		return newOrchestrationService(m)
	}
	return m.orchSvc
}

// ResumeOrchestration triggers lazy orchestration engine recovery if an orchestration DB exists.
func (m *WorkspaceManager) ResumeOrchestration() {
	m.Orchestration().Resume()
}

// WorkerPaneID returns the numeric pane ID for a pane UID, or 0 if not found.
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

// Orchestrate executes an orchestration request and enforces trust/worker policy.
func (s *OrchestrationService) Orchestrate(ctx context.Context, req orchsvc.Request) (orchsvc.Response, error) {
	if s == nil || s.Service == nil {
		return orchsvc.Response{}, errors.New("orchestration service unavailable")
	}
	out, err := s.Service.Orchestrate(ctx, req)
	return out, mapOrchDomainErr(err)
}

// Resume triggers lazy orchestration engine recovery if an orchestration DB exists.
func (s *OrchestrationService) Resume() {
	if s != nil && s.Service != nil {
		s.Service.Resume()
	}
}

func (s *OrchestrationService) stopGroupFeedback() {
	if s != nil && s.Service != nil {
		s.Service.StopGroupFeedback()
	}
}

func (s *OrchestrationService) workerTools(uid string, env []string) []AgentHostTool {
	if s == nil || s.Service == nil {
		return nil
	}
	return s.Service.WorkerTools(uid, env)
}

func (s *OrchestrationService) engine() (*orchsvc.Engine, error) {
	if s == nil || s.Service == nil {
		return nil, errors.New("orchestration service unavailable")
	}
	return s.Service.Engine()
}

func (s *OrchestrationService) orchestrationPath() string {
	if s == nil || s.Service == nil {
		return ""
	}
	return s.Service.OrchestrationPath()
}

func (s *OrchestrationService) runGit(ctx context.Context, e *orchsvc.Engine, q orchsvc.Request) (orchsvc.Response, error) {
	if s == nil || s.Service == nil {
		return orchsvc.Response{}, errors.New("orchestration service unavailable")
	}
	out, err := s.Service.RunGit(ctx, e, q)
	return out, mapOrchDomainErr(err)
}

func (s *OrchestrationService) refreshRunsVerificationStaleness(ctx context.Context, e *orchsvc.Engine, runs []*orchsvc.Run, activeOnly bool) {
	if s == nil || s.Service == nil {
		return
	}
	s.Service.RefreshRunsVerificationStaleness(ctx, e, runs, activeOnly)
}

func mapOrchDomainErr(err error) error {
	if err == nil {
		return nil
	}
	var ae *appport.AppError
	if errors.As(err, &ae) && ae != nil {
		return muxrpc.MapDomainError(err)
	}
	return err
}

func envVarValue(env []string, key string) string {
	return orchsvc.EnvVarValue(env, key)
}

func workerGit(ctx context.Context, root, index string, input []byte, args ...string) ([]byte, error) {
	return orchsvc.WorkerGit(ctx, root, index, input, args...)
}

func snapshotIndex(ctx context.Context, root, base, dir string) (string, error) {
	return orchsvc.SnapshotIndex(ctx, root, base, dir)
}

// WorktreeTreeFingerprint computes a deterministic digest of HEAD plus all
// live uncommitted/untracked file contents in root without mutating the index.
func WorktreeTreeFingerprint(ctx context.Context, root string) (string, error) {
	return orchsvc.WorktreeTreeFingerprint(ctx, root)
}

// VerifyConfirmedWorktree re-snapshots root right before a destructive or
// integration action and returns *WorktreeChangedError when uncommitted state
// drifted from what the user confirmed.
func VerifyConfirmedWorktree(ctx context.Context, root string, confirmed *gitservice.WorktreeSnapshot) error {
	cur, ok, err := orchsvc.CheckConfirmedWorktree(ctx, root, confirmed)
	if err != nil {
		return err
	}
	if !ok {
		return &WorktreeChangedError{Current: cur}
	}
	return nil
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

var (
	_ orchsvc.HostPort           = (*managerOrchHost)(nil)
	_ orchsvc.WorkerLauncherPort = (*managerWorkerLauncher)(nil)
)

type managerOrchHost struct {
	m   *WorkspaceManager
	svc *OrchestrationService
}

func (h *managerOrchHost) Root() string { return h.m.root }

func (h *managerOrchHost) InboxPath() string {
	if inb := h.m.Inbox(); inb != nil {
		return inb.Path()
	}
	return ""
}

func (h *managerOrchHost) IsClosed() bool { return h.m.closed.Load() }

func (h *managerOrchHost) IsRootTrusted(root string) bool {
	h.m.mu.RLock()
	defer h.m.mu.RUnlock()
	return config.IsLocalFolderTrusted(h.m.cfg.TrustedFolders, root)
}

func (h *managerOrchHost) NewBackgroundContext() (context.Context, context.CancelFunc, bool) {
	h.m.bgMu.Lock()
	defer h.m.bgMu.Unlock()
	if h.m.bgClosed {
		return nil, nil, false
	}
	ctx, cancel := context.WithCancel(h.m.bgCtx)
	return ctx, cancel, true
}

func (h *managerOrchHost) SpawnBG(fn func(context.Context)) { h.m.spawnBG(fn) }

func (h *managerOrchHost) PublishEvent(ev events.Event) { h.m.publishEvent(ev) }

func (h *managerOrchHost) EmitChange() { h.m.emitChange() }

func (h *managerOrchHost) SignalGroupFeedback() { h.m.Groups().signalGroupFeedback() }

func (h *managerOrchHost) ServeGroupFeedback(ctx context.Context, eng *orchsvc.Engine) {
	if h.svc != nil {
		h.svc.state.mu.Lock()
		if h.svc.state.feedbackKick == nil {
			h.svc.state.feedbackKick = make(chan struct{}, 1)
		}
		h.svc.state.mu.Unlock()
	}
	h.m.Groups().serveGroupFeedback(ctx, eng)
}

func (h *managerOrchHost) MarkRunTargetDeliveriesCompleted(runID, caller string) {
	if inb := h.m.Inbox(); inb != nil {
		inb.MarkRunTargetDeliveriesCompleted(runID, caller)
	}
}

// Bind the first hook session to the exact PTY launched for a worker.
// A replacement CLI in the same pane must not receive the old worker's mail.
type managedSession struct {
	pty         *terminal.Session
	agent, hook string
}

type managerWorkerLauncher struct {
	m        *WorkspaceManager
	sessions sync.Map
}

func (w *managerWorkerLauncher) LaunchWorker(ctx context.Context, req orchsvc.WorkerLaunchRequest, bind func(orchsvc.WorkerLocation) error) (orchsvc.WorkerLocation, error) {
	m := w.m
	loc := orchsvc.WorkerLocation{Pane: NewEntityUID(UIDPrefixPane)}
	opts := terminalSpawnOpts{
		Title:     req.Title,
		ExtraEnv:  append([]string(nil), req.ExtraEnv...),
		PresetUID: loc.Pane,
	}
	var starts []terminalStart
	kind := PaneAgent
	if req.Agent != "dodo" {
		resolver := m.backend.ToolResolver()
		if resolver == nil {
			return loc, errors.New("tool resolver unavailable")
		}
		if ext, ok := m.AgentBackendFor(req.Agent).(ExternalLaunchBackend); ok {
			spec, lErr := ext.ResolveLaunch(ctx, toolResolverAdapter{r: resolver}, req.Prompt, "", "", nil)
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
			resolved, err := resolver.Resolve(toolpath.ResolveRequest{Primary: toolpath.Candidate{Command: req.Agent}, DisallowBatch: true})
			if err != nil {
				return loc, err
			}
			if !filepath.IsAbs(resolved.Path) {
				return loc, fmt.Errorf("%s executable missing", req.Agent)
			}
			kind = PaneTerminal
			opts.startQueue = &starts
			opts.program = resolved.Path
			opts.programArgs = []string{req.Prompt}
			if req.Agent == "gemini" {
				opts.programArgs = []string{"-i", req.Prompt}
			}
		}
	}
	var ws *Workspace
	var err error
	m.mu.RLock()
	root := m.root
	if req.Coordinator != "" {
		if caller, _, e := m.mux().resolveTargetLocked(req.Coordinator); e == nil {
			ws = caller
			root = caller.Root
		} else if req.WorktreeMode == "current" || req.WorktreeMode == "new-child" {
			err = e
		}
	}
	if req.WorktreeMode == "current" && ws == nil && err == nil {
		ws = m.activeWorkspaceLocked()
	}
	if strings.HasPrefix(req.WorktreeMode, "existing:") {
		ws, err = m.mux().resolveWorkspaceTargetLocked(strings.TrimPrefix(req.WorktreeMode, "existing:"))
	}
	m.mu.RUnlock()
	if err != nil {
		return loc, err
	}
	if req.WorktreeMode == "new" || req.WorktreeMode == "new-child" {
		if req.WorktreeMode == "new" {
			root = m.root
		}
		head, err := m.cmdRunner.Output(ctx, "", "git", "-C", root, "rev-parse", "--verify", "HEAD")
		if err != nil {
			return loc, fmt.Errorf("cannot resolve git HEAD, use --worktree current for non-git projects: %w", err)
		}
		ws, _, err = m.CreateWorktreeWorkspaceWithOptions(ctx, WorktreeCreateOptions{
			Name:        req.WorktreeName,
			BaseRef:     strings.TrimSpace(string(head)),
			InitialKind: PaneDiff,
			WaitSetup:   true,
		})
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
		if err = p.Agent.Send(req.Prompt, nil); err != nil {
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
		w.sessions.Store(loc.Pane, managedSession{pty: sess, agent: req.Agent})
		loc.Delivery = "argv"
	}
	return loc, nil
}

func (w *managerWorkerLauncher) target(uid string) (*AgentController, *terminal.Session, *ExternalAgentStatus) {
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

func (w *managerWorkerLauncher) matchesWorker(uid string, s *terminal.Session, st *ExternalAgentStatus, required bool) bool {
	for {
		v, ok := w.sessions.Load(uid)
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
		if w.sessions.CompareAndSwap(uid, v, expected) {
			return true
		}
	}
}

func (w *managerWorkerLauncher) InspectWorker(paneUID string) (bool, bool, string) {
	a, s, st := w.target(paneUID)
	if a != nil {
		return true, len(a.Summary().Permissions) > 0, a.SessionID()
	}
	if !w.matchesWorker(paneUID, s, st, true) {
		return false, false, ""
	}
	if st == nil {
		return true, false, ""
	}
	return true, st.State == "permission", st.SessionID
}

func (w *managerWorkerLauncher) StopWorker(paneUID string) {
	a, s, st := w.target(paneUID)
	if a != nil {
		a.Cancel()
	} else if w.matchesWorker(paneUID, s, st, true) {
		w.sessions.Delete(paneUID)
		s.Close()
	}
}

func (w *managerWorkerLauncher) WakeWorker(ctx context.Context, uid, msg string) bool {
	a, s, st := w.target(uid)
	if a != nil {
		if a.Summary().TurnActive {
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

func (w *managerWorkerLauncher) ForgetWorkerSession(paneUID string) {
	w.sessions.Delete(paneUID)
}

func (w *managerWorkerLauncher) CreateIntegrationWorktree(ctx context.Context, name, baseRef string) (string, error) {
	ws, _, err := w.m.CreateWorktreeWorkspaceWithOptions(ctx, WorktreeCreateOptions{
		Name:        name,
		BaseRef:     baseRef,
		InitialKind: PaneDiff,
		NoSetup:     true,
	})
	if err != nil {
		return "", err
	}
	return ws.Root, nil
}
