package clientapp

import (
	"context"
	"strings"
	"sync"
	"testing"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

// fakeWorkbenchService is a pure in-memory mock implementing appport interfaces
// with zero internal/core, internal/agent, or daemon dependencies.
type fakeWorkbenchService struct {
	mu           sync.Mutex
	daemonID     string
	workspaces   []appport.WorkspaceInfo
	panes        []appport.PaneInfo
	transcript   map[string][]appport.TranscriptItem
	permissions  map[string][]appport.PermissionItem
	resolvedPerm map[string]appport.ApprovalResult
	reviews      map[int][]appport.ReviewFileSummary
	runs         []appport.RunSummary
}

func newFakeWorkbench() *fakeWorkbenchService {
	return &fakeWorkbenchService{
		daemonID: "mock-daemon-1",
		workspaces: []appport.WorkspaceInfo{
			{ID: 1, Ref: "w1", Title: "main", Branch: "main", Active: true, ActivePaneID: 1, ActivePaneUID: "pn_a1"},
			{ID: 2, Ref: "w2", Title: "feature-api", Branch: "feat/api", ActivePaneID: 2, ActivePaneUID: "pn_a2"},
		},
		panes: []appport.PaneInfo{
			{WorkspaceID: 1, PaneID: 1, Ref: "w1:t1:p1", UID: "pn_a1", Kind: "agent", Title: "Agent 1", Focused: true, State: "idle"},
			{WorkspaceID: 2, PaneID: 2, Ref: "w2:t1:p2", UID: "pn_a2", Kind: "agent", Title: "Agent 2", State: "idle"},
		},
		transcript: map[string][]appport.TranscriptItem{
			"pn_a1": {{Kind: "assistant", Text: "Ready on workspace 1"}},
			"pn_a2": {{Kind: "assistant", Text: "Ready on workspace 2"}},
		},
		permissions: map[string][]appport.PermissionItem{
			"pn_a1": {{ID: "inst1:perm-1", InstanceID: "inst1", WorkspaceID: 1, PaneID: 1, ToolName: "Bash", Title: "Run tests", CanAlways: true}},
		},
		resolvedPerm: make(map[string]appport.ApprovalResult),
		reviews: map[int][]appport.ReviewFileSummary{
			1: {{Path: "/repo/app.go", RelPath: "app.go", Status: "pending", Added: 4, Removed: 1, Revision: 1, ContentHash: "hash-v1"}},
		},
		runs: []appport.RunSummary{{ID: "run-1", Title: "Decoupling", Status: "running"}},
	}
}

func (f *fakeWorkbenchService) ListWorkspaces(context.Context) (appport.WorkspaceSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return appport.WorkspaceSnapshot{
		DaemonID:          f.daemonID,
		Version:           1,
		ActiveWorkspaceID: 1,
		ActivePaneUID:     "pn_a1",
		Workspaces:        append([]appport.WorkspaceInfo(nil), f.workspaces...),
		Panes:             append([]appport.PaneInfo(nil), f.panes...),
	}, nil
}

func (f *fakeWorkbenchService) AgentSnapshot(_ context.Context, target string) (appport.AgentTranscriptSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if target == "" || target == "agent" {
		target = "pn_a1"
	}
	return appport.AgentTranscriptSnapshot{
		DaemonID:    f.daemonID,
		PaneUID:     target,
		Model:       "mock-llm",
		Mode:        "auto",
		State:       "ready",
		Items:       append([]appport.TranscriptItem(nil), f.transcript[target]...),
		Permissions: append([]appport.PermissionItem(nil), f.permissions[target]...),
	}, nil
}

func (f *fakeWorkbenchService) SendPrompt(_ context.Context, req appport.PromptRequest) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	target := req.Target
	if target == "" || target == "agent" {
		target = "pn_a1"
	}
	f.transcript[target] = append(f.transcript[target],
		appport.TranscriptItem{Kind: "user", Text: req.Prompt},
		appport.TranscriptItem{Kind: "assistant", Text: "echo:" + req.Prompt},
	)
	return nil
}

func (f *fakeWorkbenchService) CancelAgent(context.Context, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (f *fakeWorkbenchService) SetAgentMode(context.Context, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (f *fakeWorkbenchService) SetAgentModel(context.Context, string, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (f *fakeWorkbenchService) QueuePrompt(context.Context, string, string, bool) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (f *fakeWorkbenchService) ClearAgent(context.Context, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (f *fakeWorkbenchService) CompactAgent(context.Context, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true, Message: "compacted"}, nil
}
func (f *fakeWorkbenchService) ListRewindPoints(context.Context, string) ([]appport.RewindPointInfo, error) {
	return nil, nil
}
func (f *fakeWorkbenchService) RewindAgent(context.Context, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true, Message: "rewound"}, nil
}
func (f *fakeWorkbenchService) ListAgentSessions(context.Context, string) ([]appport.AgentSessionSummary, error) {
	return nil, nil
}
func (f *fakeWorkbenchService) ResumeAgentSession(context.Context, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (f *fakeWorkbenchService) AgentCapabilities(context.Context, string) (appport.AgentCapabilities, error) {
	return appport.AgentCapabilities{Name: "mock", Kind: "mock", SupportsApproval: true, SupportsCompact: true, SupportsRewind: true}, nil
}

func (f *fakeWorkbenchService) ListPermissions(_ context.Context, target string) ([]appport.PermissionItem, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]appport.PermissionItem(nil), f.permissions[target]...), nil
}

func (f *fakeWorkbenchService) ResolvePermission(_ context.Context, dec appport.ApprovalDecision) (appport.ApprovalResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if prev, ok := f.resolvedPerm[dec.PermissionID]; ok {
		prev.Applied = false
		prev.AlreadyResolved = true
		return prev, appport.NewError(appport.CodeAlreadyResolved, "already resolved by "+prev.ResolvedBy)
	}
	target := dec.Target
	if target == "" {
		target = "pn_a1"
	}
	perms := f.permissions[target]
	for i, p := range perms {
		if dec.PermissionID == "" || p.ID == dec.PermissionID {
			f.permissions[target] = append(perms[:i], perms[i+1:]...)
			res := appport.ApprovalResult{
				PermissionID: p.ID,
				InstanceID:   p.InstanceID,
				Decision:     dec.Decision,
				ResolvedBy:   dec.ClientID,
				Applied:      true,
			}
			f.resolvedPerm[p.ID] = res
			return res, nil
		}
	}
	return appport.ApprovalResult{}, appport.NewError(appport.CodeNotFound, "permission not found")
}

func (f *fakeWorkbenchService) ListReviewFiles(_ context.Context, wsID int) (appport.ReviewSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return appport.ReviewSnapshot{
		WorkspaceID: wsID,
		StateGen:    1,
		Files:       append([]appport.ReviewFileSummary(nil), f.reviews[wsID]...),
	}, nil
}

func (f *fakeWorkbenchService) DecideReviewFile(_ context.Context, dec appport.ReviewDecision) (appport.ReviewDecisionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	files := f.reviews[dec.WorkspaceID]
	for i, rf := range files {
		if rf.Path == dec.Path {
			if dec.ExpectedHash != "" && rf.ContentHash != dec.ExpectedHash {
				return appport.ReviewDecisionResult{Applied: false, Path: rf.Path}, appport.NewError(appport.CodeStalePrecondition, "file changed on disk")
			}
			files[i].Status = dec.Action + "ed"
			f.reviews[dec.WorkspaceID] = files
			return appport.ReviewDecisionResult{Applied: true, Path: rf.Path, Action: dec.Action}, nil
		}
	}
	return appport.ReviewDecisionResult{}, appport.NewError(appport.CodeNotFound, "review file not found")
}

func (f *fakeWorkbenchService) ExpandReviewContext(_ context.Context, req appport.ReviewContextRequest) (appport.ReviewHunkContext, error) {
	return appport.ReviewHunkContext{WorkspaceID: req.WorkspaceID, Path: req.Path, HunkIndex: req.HunkIndex, Direction: req.Direction}, nil
}
func (f *fakeWorkbenchService) DecideReviewHunk(ctx context.Context, dec appport.ReviewHunkDecision) (appport.ReviewDecisionResult, error) {
	act := "accept"
	if strings.HasPrefix(dec.Action, "reject") {
		act = "reject"
	}
	return f.DecideReviewFile(ctx, appport.ReviewDecision{
		WorkspaceID:      dec.WorkspaceID,
		Path:             dec.Path,
		Action:           act,
		ExpectedRevision: dec.ExpectedRevision,
		ExpectedHash:     dec.ExpectedHash,
	})
}

func (f *fakeWorkbenchService) ListRuns(context.Context) ([]appport.RunSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]appport.RunSummary(nil), f.runs...), nil
}
func (f *fakeWorkbenchService) CreateRun(context.Context, string) (string, error) {
	return "run-2", nil
}
func (f *fakeWorkbenchService) CreateTask(_ context.Context, req appport.CreateTaskRequest) (appport.RunActionResult, error) {
	return appport.RunActionResult{RunID: req.RunID, TaskID: "t-1"}, nil
}
func (f *fakeWorkbenchService) StartWorker(_ context.Context, req appport.StartWorkerRequest) (appport.RunActionResult, error) {
	return appport.RunActionResult{RunID: req.RunID, TaskID: req.TaskID, WorkerID: "w-1"}, nil
}
func (f *fakeWorkbenchService) RunEvents(context.Context, string, int64) ([]appport.TaskEventSummary, error) {
	return nil, nil
}
func (f *fakeWorkbenchService) DiffRun(_ context.Context, runID string) (appport.RunActionResult, error) {
	return appport.RunActionResult{RunID: runID, TreeHash: "reviewed", Output: "test patch"}, nil
}
func (f *fakeWorkbenchService) IntegrateRun(_ context.Context, runID, confirmedTreeHash string) (appport.RunActionResult, error) {
	return appport.RunActionResult{RunID: runID, Output: "integrated"}, nil
}
func (f *fakeWorkbenchService) VerifyRun(_ context.Context, req appport.VerifyRunRequest) (appport.RunActionResult, error) {
	return appport.RunActionResult{RunID: req.RunID, Output: "verified"}, nil
}
func (f *fakeWorkbenchService) ResolveGate(context.Context, string, string) error       { return nil }
func (f *fakeWorkbenchService) StopWorker(context.Context, string) error                { return nil }
func (f *fakeWorkbenchService) RetryTask(context.Context, string, string, string) error { return nil }

func newMockScreen(t *testing.T, w, h int) tcell.Screen {
	t.Helper()
	scr, err := tcell.NewTerminfoScreenFromTty(vt.NewMockTerm(vt.MockOptSize{X: vt.Col(w), Y: vt.Row(h)}))
	if err != nil {
		t.Fatalf("NewTerminfoScreenFromTty: %v", err)
	}
	if err := scr.Init(); err != nil {
		t.Fatalf("screen.Init: %v", err)
	}
	t.Cleanup(scr.Fini)
	return scr
}

func screenDump(scr tcell.Screen) string {
	w, h := scr.Size()
	var b strings.Builder
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			str, _, _ := scr.Get(x, y)
			if str == "" {
				b.WriteByte(' ')
			} else {
				b.WriteString(str)
			}
		}
		b.WriteByte('\n')
	}
	return b.String()
}

// TestIndependentClientAppWithPureMockService verifies Decoupling.md Section 5:
// an independent TUI client with ZERO Core/Agent deps completes conversation,
// approval deduplication, workspace switching, reconnect resync, and review
// flows using a pure mock application service.
func TestIndependentClientAppWithPureMockService(t *testing.T) {
	ctx := context.Background()
	svc := newFakeWorkbench()
	client := appport.WorkbenchClient{
		Queries:   svc,
		Agent:     svc,
		Approvals: svc,
		Review:    svc,
		Tasks:     svc,
	}

	scrA := newMockScreen(t, 100, 24)
	appA := New(Options{ClientID: "tui-A", Client: client, Screen: scrA})
	appB := New(Options{ClientID: "tui-B", Client: client})

	if err := appA.Refresh(ctx); err != nil {
		t.Fatalf("appA Refresh: %v", err)
	}
	if err := appB.Refresh(ctx); err != nil {
		t.Fatalf("appB Refresh: %v", err)
	}

	// 1. Isolated client view state: distinct drafts, scroll, and workspace focus.
	appA.SetDraft("draft for client A")
	appA.SetScroll(2)
	appB.SetDraft("draft for client B")
	if err := appB.SelectWorkspace(ctx, 2); err != nil {
		t.Fatalf("appB SelectWorkspace: %v", err)
	}
	if appA.ViewState().FocusedWorkspaceID != 1 || appB.ViewState().FocusedWorkspaceID != 2 {
		t.Fatalf("expected isolated focus: A=%+v B=%+v", appA.ViewState(), appB.ViewState())
	}
	if appA.ViewState().DraftText != "draft for client A" || appB.ViewState().DraftText != "draft for client B" {
		t.Fatalf("expected isolated drafts")
	}

	// 2. Conversation send via Client A updates server state and clears only Client A draft.
	if err := appA.SubmitDraft(ctx); err != nil {
		t.Fatalf("SubmitDraft: %v", err)
	}
	if appA.ViewState().DraftText != "" || appB.ViewState().DraftText != "draft for client B" {
		t.Fatalf("submitting draft A must not disturb draft B")
	}

	// 3. Approval on Client A succeeds; late approval on Client B gets CodeAlreadyResolved.
	if err := appB.SelectWorkspace(ctx, 1); err != nil {
		t.Fatalf("appB switch back to ws 1: %v", err)
	}
	resA, err := appA.ResolveTopPermission(ctx, "allow_once")
	if err != nil || !resA.Applied {
		t.Fatalf("expected client A approval applied, got res=%+v err=%v", resA, err)
	}
	// Simulate Client B still holding stale cached permission ID from before refresh.
	appB.agent.mu.Lock()
	appB.agent.snapshot.Permissions = []appport.PermissionItem{{ID: "inst1:perm-1", InstanceID: "inst1"}}
	appB.agent.mu.Unlock()
	resB, errB := appB.ResolveTopPermission(ctx, "allow_once")
	if !appport.IsCode(errB, appport.CodeAlreadyResolved) || resB.Applied || !resB.AlreadyResolved {
		t.Fatalf("expected CodeAlreadyResolved for late client B approval, got res=%+v err=%v", resB, errB)
	}

	// 4. Reconnect / resync event handling updates DaemonID and increments ResyncCount.
	svc.mu.Lock()
	svc.daemonID = "mock-daemon-2"
	svc.mu.Unlock()
	if err := appA.ApplyEvent(ctx, appport.EventEnvelope{
		DaemonID:       "mock-daemon-2",
		Seq:            42,
		Type:           "events.resync_required",
		ResyncRequired: true,
		ResyncReason:   "daemon_changed",
	}); err != nil {
		t.Fatalf("ApplyEvent resync: %v", err)
	}
	if vs := appA.ViewState(); vs.ResyncCount != 1 || vs.DaemonID != "mock-daemon-2" || vs.LastEventSeq != 42 {
		t.Fatalf("unexpected view state after resync: %+v", vs)
	}

	// 5. Review stale precondition check & accept flow.
	svc.mu.Lock()
	svc.reviews[1][0].ContentHash = "hash-v2-changed"
	svc.mu.Unlock()
	if _, err := appA.DecideSelectedReview(ctx, "accept"); !appport.IsCode(err, appport.CodeStalePrecondition) {
		t.Fatalf("expected CodeStalePrecondition on changed file hash, got %v", err)
	}
	if err := appA.RefreshFocused(ctx); err != nil {
		t.Fatal(err)
	}
	if res, err := appA.DecideSelectedReview(ctx, "accept"); err != nil || !res.Applied {
		t.Fatalf("expected review accept after refresh, got res=%+v err=%v", res, err)
	}

	// 6. Render sanity check on mock tcell screen.
	appA.Draw()
	out := screenDump(scrA)
	if !strings.Contains(out, "dodo-tui [tui-A]") || !strings.Contains(out, "feature-api") {
		t.Fatalf("unexpected rendered TUI frame:\n%s", out)
	}
}

func (f *fakeWorkbenchService) CapturePane(_ context.Context, _ string, _ int) (appport.TerminalCapture, error) {
	return appport.TerminalCapture{Lines: []string{"$ echo hello", "hello"}}, nil
}
func (f *fakeWorkbenchService) CapturePaneANSI(ctx context.Context, target string, lines int) (appport.TerminalCapture, error) {
	c, err := f.CapturePane(ctx, target, lines)
	c.ANSI = true
	return c, err
}
func (f *fakeWorkbenchService) SendTerminalInput(context.Context, string, string, bool) error {
	return nil
}
func (f *fakeWorkbenchService) SendTerminalKeys(context.Context, appport.TerminalSendRequest) error {
	return nil
}
func (f *fakeWorkbenchService) ResizeTerminal(context.Context, string, int, int) error { return nil }
func (f *fakeWorkbenchService) FollowPane(context.Context, appport.TerminalFollowRequest) (<-chan appport.EventEnvelope, func(), error) {
	ch := make(chan appport.EventEnvelope)
	return ch, func() { close(ch) }, nil
}

func TestClientAppResyncDownwardSeqEmptyPermAndConcurrentDraw(t *testing.T) {
	ctx := context.Background()
	svc := newFakeWorkbench()
	client := appport.WorkbenchClient{
		Queries:   svc,
		Agent:     svc,
		Approvals: svc,
		Review:    svc,
		Tasks:     svc,
		Terminal:  svc,
	}
	scr := newMockScreen(t, 80, 24)
	app := New(Options{ClientID: "tui-race", Client: client, Screen: scr})
	if err := app.Refresh(ctx); err != nil {
		t.Fatalf("Refresh: %v", err)
	}

	// 1. Daemon restart with LOWER event seq must reset LastEventSeq downward.
	if err := app.ApplyEvent(ctx, appport.EventEnvelope{
		DaemonID: "mock-daemon-1",
		Seq:      50,
		Type:     "agent.turn_end",
	}); err != nil {
		t.Fatalf("ApplyEvent initial seq: %v", err)
	}
	if app.ViewState().LastEventSeq != 50 {
		t.Fatalf("expected seq 50, got %d", app.ViewState().LastEventSeq)
	}
	svc.mu.Lock()
	svc.daemonID = "mock-daemon-restarted"
	svc.mu.Unlock()
	if err := app.ApplyEvent(ctx, appport.EventEnvelope{
		DaemonID:       "mock-daemon-restarted",
		Seq:            3,
		Type:           "events.resync_required",
		ResyncRequired: true,
		ResyncReason:   "daemon_changed",
	}); err != nil {
		t.Fatalf("ApplyEvent restart: %v", err)
	}
	if vs := app.ViewState(); vs.DaemonID != "mock-daemon-restarted" || vs.LastEventSeq != 3 {
		t.Fatalf("expected LastEventSeq reset to 3 after daemon restart, got %+v", vs)
	}

	// 2. Empty permissions must fail locally with CodeNotFound instead of wildcard resolution.
	app.agent.mu.Lock()
	app.agent.snapshot.Permissions = nil
	app.agent.mu.Unlock()
	if _, err := app.ResolveTopPermission(ctx, "allow_once"); !appport.IsCode(err, appport.CodeNotFound) {
		t.Fatalf("expected CodeNotFound when no permission pending, got %v", err)
	}

	// 3. Concurrent RefreshFocused (Terminal view) + Draw must be race-free.
	app.SetView(ViewTerminal)
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 20; i++ {
			_ = app.RefreshFocused(ctx)
		}
	}()
	for i := 0; i < 20; i++ {
		app.Draw()
	}
	wg.Wait()
}

type interruptedSnapshot struct {
	*fakeWorkbenchService
	beforeReturn func()
}

func (s *interruptedSnapshot) AgentSnapshot(ctx context.Context, target string) (appport.AgentTranscriptSnapshot, error) {
	snap, err := s.fakeWorkbenchService.AgentSnapshot(ctx, target)
	if hook := s.beforeReturn; hook != nil {
		s.beforeReturn = nil
		hook()
	}
	return snap, err
}

func TestLateRefreshCannotReplaceFocusedWorkspace(t *testing.T) {
	svc := &interruptedSnapshot{fakeWorkbenchService: newFakeWorkbench()}
	a := New(Options{Client: appport.WorkbenchClient{Queries: svc, Agent: svc, Review: svc, Approvals: svc}})
	ctx := t.Context()
	if err := a.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	svc.beforeReturn = func() {
		if err := a.SelectWorkspace(ctx, 2); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.RefreshFocused(ctx); err != nil {
		t.Fatal(err)
	}
	if state, agent, review := a.ViewState(), a.AgentSnapshot(), a.ReviewSnapshot(); state.FocusedPaneUID != "pn_a2" || agent.PaneUID != state.FocusedPaneUID || review.WorkspaceID != 2 {
		t.Fatalf("focus %s has agent %s and review workspace %d", state.FocusedPaneUID, agent.PaneUID, review.WorkspaceID)
	}
	if _, err := a.ResolveTopPermission(ctx, "allow_once"); !appport.IsCode(err, appport.CodeNotFound) {
		t.Fatalf("old permission was still actionable: %v", err)
	}
}

func TestLateRefreshCannotRestoreResolvedPermission(t *testing.T) {
	svc := &interruptedSnapshot{fakeWorkbenchService: newFakeWorkbench()}
	a := New(Options{Client: appport.WorkbenchClient{Queries: svc, Agent: svc, Approvals: svc}})
	ctx := t.Context()
	if err := a.Refresh(ctx); err != nil {
		t.Fatal(err)
	}
	svc.beforeReturn = func() {
		if _, err := a.ResolveTopPermission(ctx, "deny"); err != nil {
			t.Fatal(err)
		}
	}
	if err := a.RefreshFocused(ctx); err != nil {
		t.Fatal(err)
	}
	if len(a.AgentSnapshot().Permissions) != 0 {
		t.Fatal("late refresh restored a resolved permission")
	}
}
