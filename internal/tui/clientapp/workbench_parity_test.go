package clientapp

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

type parityMockClient struct {
	mu           sync.Mutex
	workspaces   []appport.WorkspaceInfo
	panes        []appport.PaneInfo
	nextPaneID   int
	nextTabID    int
	agentSnaps   map[string]appport.AgentTranscriptSnapshot
	reviews      map[int][]appport.ReviewFileSummary
	runs         []appport.RunSummary
	sentKeys     []appport.TerminalSendRequest
	termLines    []string
	followCh     chan appport.EventEnvelope
	disposedAct  string
	retriedRest  bool
	expandedReqs []appport.ReviewContextRequest
}

func newParityMockClient() *parityMockClient {
	return &parityMockClient{
		nextPaneID: 3,
		nextTabID:  2,
		workspaces: []appport.WorkspaceInfo{
			{
				ID: 1, Ref: "w1", Title: "main", Branch: "main", Active: true,
				ActiveTabID: 1, ActivePaneID: 1, ActivePaneUID: "pn_a1",
				Tabs: []appport.TabInfo{
					{
						ID: 1, WorkspaceID: 1, Index: 1, Ref: "w1:t1", Title: "Code", Active: true,
						ActivePaneID: 1, PaneCount: 2,
						Layout: &appport.LayoutNodeSpec{
							Axis:  "horizontal",
							Ratio: 0.5,
							Left:  &appport.LayoutNodeSpec{PaneID: 1, PaneUID: "pn_a1"},
							Right: &appport.LayoutNodeSpec{PaneID: 2, PaneUID: "pn_t2"},
						},
					},
				},
			},
		},
		panes: []appport.PaneInfo{
			{WorkspaceID: 1, TabID: 1, PaneID: 1, Ref: "w1:t1:p1", UID: "pn_a1", Kind: "agent", Title: "Agent 1", Focused: true, State: "idle"},
			{WorkspaceID: 1, TabID: 1, PaneID: 2, Ref: "w1:t1:p2", UID: "pn_t2", Kind: "terminal", Title: "Shell", State: "idle"},
		},
		agentSnaps: map[string]appport.AgentTranscriptSnapshot{
			"pn_a1": {
				PaneUID: "pn_a1", Model: "gpt-5", Mode: "auto", State: "ready",
				Items: []appport.TranscriptItem{
					{ID: "th1", Kind: "thinking", Text: "reasoning steps"},
					{ID: "tl1", Kind: "tool", ToolName: "Edit", Title: "Edit foo.go", ToolStatus: "done", Summary: "+2 -1", Detail: "+new line\n-old line"},
					{ID: "as1", Kind: "assistant", Text: "Updated foo.go"},
				},
			},
		},
		reviews: map[int][]appport.ReviewFileSummary{
			1: {{
				Path: "/repo/foo.go", RelPath: "foo.go", Status: "pending", Added: 2, Removed: 1, Revision: 1, ContentHash: "h1",
				Hunks: []appport.ReviewHunk{
					{Index: 0, Status: "pending", Header: "@@ -1,3 +1,4 @@", Added: 1, Removed: 0, ContextAbove: 0, ContextBelow: 10,
						Lines: []appport.ReviewDiffLine{{Kind: "add", NewLine: 2, Text: "added line 1"}}},
					{Index: 1, Status: "pending", Header: "@@ -20,3 +21,3 @@", Added: 1, Removed: 1, ContextAbove: 10, ContextBelow: 5,
						Lines: []appport.ReviewDiffLine{{Kind: "del", OldLine: 21, Text: "old"}, {Kind: "add", NewLine: 22, Text: "new"}}},
				},
			}},
		},
		runs: []appport.RunSummary{
			{
				ID: "run-1", Title: "Feature Run", Status: "running",
				Verification: &appport.VerificationSummary{Command: "go test ./...", Passed: true, Stale: true, StaleReason: "worktree modified"},
				Tasks: []appport.TaskSummary{
					{
						ID: "t-1", Title: "Implement API", Status: "blocked", Agent: "dodo", WorkerID: "w-1",
						Result: &appport.TaskResultSummary{Status: "done", Summary: "implemented", TestCommand: "go test ./...", SelfReported: true},
						Gates:  []appport.GateSummary{{ID: "g-1", Question: "Proceed?", Options: []string{"approve", "reject"}}},
					},
				},
			},
		},
		termLines: []string{"\x1b[32m$ echo hi\x1b[0m", "hi"},
		followCh:  make(chan appport.EventEnvelope, 8),
	}
}

func (m *parityMockClient) client() appport.WorkbenchClient {
	return appport.WorkbenchClient{
		Queries:     m,
		Layout:      m,
		Agent:       m,
		Approvals:   m,
		Review:      m,
		Tasks:       m,
		Terminal:    m,
		Diagnostics: m,
		Restore:     m,
	}
}

func (m *parityMockClient) ListWorkspaces(context.Context) (appport.WorkspaceSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return appport.WorkspaceSnapshot{
		DaemonID:          "d-parity",
		Version:           1,
		ActiveWorkspaceID: 1,
		ActivePaneUID:     "pn_a1",
		Workspaces:        append([]appport.WorkspaceInfo(nil), m.workspaces...),
		Panes:             append([]appport.PaneInfo(nil), m.panes...),
	}, nil
}

func (m *parityMockClient) NewWorkspace(_ context.Context, title string) (appport.WorkspaceInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	ws := appport.WorkspaceInfo{ID: len(m.workspaces) + 1, Ref: "w2", Title: title}
	m.workspaces = append(m.workspaces, ws)
	return ws, nil
}
func (m *parityMockClient) SwitchWorkspace(context.Context, string) error         { return nil }
func (m *parityMockClient) KillWorkspace(context.Context, string, bool) error     { return nil }
func (m *parityMockClient) RenameWorkspace(context.Context, string, string) error { return nil }
func (m *parityMockClient) SwitchTab(_ context.Context, _ string, tabSpec string) (appport.TabActionResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.workspaces) == 0 || len(m.workspaces[0].Tabs) == 0 {
		return appport.TabActionResult{OK: true}, nil
	}
	tabs := m.workspaces[0].Tabs
	curIdx := 0
	for i, tb := range tabs {
		if tb.ID == m.workspaces[0].ActiveTabID || tb.Active {
			curIdx = i
			break
		}
	}
	nextIdx := curIdx
	switch tabSpec {
	case "next":
		nextIdx = (curIdx + 1) % len(tabs)
	case "prev":
		nextIdx = (curIdx - 1 + len(tabs)) % len(tabs)
	default:
		for i, tb := range tabs {
			if tb.Ref == tabSpec {
				nextIdx = i
				break
			}
		}
	}
	for i := range tabs {
		tabs[i].Active = i == nextIdx
	}
	m.workspaces[0].Tabs = tabs
	m.workspaces[0].ActiveTabID = tabs[nextIdx].ID
	for _, p := range m.panes {
		if p.TabID == tabs[nextIdx].ID {
			m.workspaces[0].ActivePaneID = p.PaneID
			m.workspaces[0].ActivePaneUID = p.UID
			break
		}
	}
	return appport.TabActionResult{OK: true, TabID: tabs[nextIdx].ID, TabRef: tabs[nextIdx].Ref}, nil
}
func (m *parityMockClient) CloseTab(context.Context, string, string, bool) (appport.TabActionResult, error) {
	return appport.TabActionResult{OK: true}, nil
}
func (m *parityMockClient) RenameTab(context.Context, string, string, string) (appport.TabActionResult, error) {
	return appport.TabActionResult{OK: true}, nil
}
func (m *parityMockClient) FocusPane(context.Context, string) error                     { return nil }
func (m *parityMockClient) ResizePane(context.Context, appport.ResizePaneRequest) error { return nil }
func (m *parityMockClient) SwapPane(context.Context, string, string) error              { return nil }
func (m *parityMockClient) ApplyLayoutPreset(context.Context, string, string, string) error {
	return nil
}
func (m *parityMockClient) BalanceLayout(context.Context, string) error      { return nil }
func (m *parityMockClient) HidePane(context.Context, string) error           { return nil }
func (m *parityMockClient) ShowPane(context.Context, string) error           { return nil }
func (m *parityMockClient) RenamePane(context.Context, string, string) error { return nil }
func (m *parityMockClient) RespawnPane(context.Context, string) error        { return nil }
func (m *parityMockClient) NewTab(_ context.Context, req appport.NewTabRequest) (appport.NewTabResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	tid := m.nextTabID
	m.nextTabID++
	pid := m.nextPaneID
	m.nextPaneID++
	uid := "pn_tab"
	tab := appport.TabInfo{ID: tid, WorkspaceID: 1, Index: tid, Ref: "w1:t2", Title: req.Title, Active: true, ActivePaneID: pid, Layout: &appport.LayoutNodeSpec{PaneID: pid, PaneUID: uid}}
	pane := appport.PaneInfo{WorkspaceID: 1, TabID: tid, PaneID: pid, UID: uid, Kind: req.Kind, Title: req.Title}
	for i := range m.workspaces[0].Tabs {
		m.workspaces[0].Tabs[i].Active = false
	}
	m.workspaces[0].Tabs = append(m.workspaces[0].Tabs, tab)
	m.workspaces[0].ActiveTabID = tid
	m.workspaces[0].ActivePaneID = pid
	m.workspaces[0].ActivePaneUID = uid
	m.panes = append(m.panes, pane)
	return appport.NewTabResult{Tab: tab, Pane: pane}, nil
}
func (m *parityMockClient) SplitPane(_ context.Context, req appport.SplitRequest) (appport.PaneInfo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	pid := m.nextPaneID
	m.nextPaneID++
	p := appport.PaneInfo{WorkspaceID: 1, TabID: 1, PaneID: pid, UID: "pn_split", Kind: req.Kind, Title: "Split"}
	m.panes = append(m.panes, p)
	return p, nil
}
func (m *parityMockClient) ClosePane(_ context.Context, target string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := m.panes[:0]
	for _, p := range m.panes {
		if p.UID != target {
			out = append(out, p)
		}
	}
	m.panes = out
	return nil
}
func (m *parityMockClient) ZoomPane(_ context.Context, _ string, _ string) (appport.ZoomPaneResult, error) {
	return appport.ZoomPaneResult{WorkspaceID: 1, PaneID: 1, Zoomed: true, ZoomedPaneID: 1}, nil
}

func (m *parityMockClient) AgentSnapshot(_ context.Context, target string) (appport.AgentTranscriptSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if s, ok := m.agentSnaps[target]; ok {
		return s, nil
	}
	return m.agentSnaps["pn_a1"], nil
}
func (m *parityMockClient) SendPrompt(context.Context, appport.PromptRequest) error { return nil }
func (m *parityMockClient) CancelAgent(context.Context, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (m *parityMockClient) SetAgentMode(_ context.Context, _, mode string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true, Mode: mode}, nil
}
func (m *parityMockClient) SetAgentModel(_ context.Context, _, _, model string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true, Model: model}, nil
}
func (m *parityMockClient) QueuePrompt(context.Context, string, string, bool) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (m *parityMockClient) ClearAgent(context.Context, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (m *parityMockClient) CompactAgent(context.Context, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true, Message: "compacted"}, nil
}
func (m *parityMockClient) ListRewindPoints(context.Context, string) ([]appport.RewindPointInfo, error) {
	return nil, nil
}
func (m *parityMockClient) RewindAgent(context.Context, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true, Message: "rewound"}, nil
}
func (m *parityMockClient) ListAgentSessions(context.Context, string) ([]appport.AgentSessionSummary, error) {
	return nil, nil
}
func (m *parityMockClient) ResumeAgentSession(context.Context, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (m *parityMockClient) AgentCapabilities(context.Context, string) (appport.AgentCapabilities, error) {
	return appport.AgentCapabilities{Name: "dodo", Kind: "native", SupportsCompact: true, SupportsRewind: true}, nil
}

func (m *parityMockClient) ListPermissions(context.Context, string) ([]appport.PermissionItem, error) {
	return nil, nil
}
func (m *parityMockClient) ResolvePermission(context.Context, appport.ApprovalDecision) (appport.ApprovalResult, error) {
	return appport.ApprovalResult{Applied: true}, nil
}

func (m *parityMockClient) ListReviewFiles(_ context.Context, wsID int) (appport.ReviewSnapshot, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return appport.ReviewSnapshot{WorkspaceID: wsID, StateGen: 1, Files: append([]appport.ReviewFileSummary(nil), m.reviews[wsID]...)}, nil
}
func (m *parityMockClient) DecideReviewFile(_ context.Context, dec appport.ReviewDecision) (appport.ReviewDecisionResult, error) {
	return appport.ReviewDecisionResult{Applied: true, Path: dec.Path, Action: dec.Action}, nil
}
func (m *parityMockClient) ExpandReviewContext(_ context.Context, req appport.ReviewContextRequest) (appport.ReviewHunkContext, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.expandedReqs = append(m.expandedReqs, req)
	return appport.ReviewHunkContext{
		WorkspaceID: req.WorkspaceID, Path: req.Path, HunkIndex: req.HunkIndex, Direction: req.Direction,
		Above:          []appport.ReviewDiffLine{{Kind: "context", OldLine: 19, NewLine: 20, Text: "expanded context line"}},
		RemainingAbove: 9,
		RemainingBelow: 5,
	}, nil
}
func (m *parityMockClient) DecideReviewHunk(_ context.Context, dec appport.ReviewHunkDecision) (appport.ReviewDecisionResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	files := m.reviews[dec.WorkspaceID]
	if len(files) > 0 && dec.Action == "accept_hunk" && len(files[0].Hunks) > 1 {
		files[0].Hunks = files[0].Hunks[1:]
		files[0].CanUndo = true
		files[0].Revision++
		m.reviews[dec.WorkspaceID] = files
	}
	return appport.ReviewDecisionResult{Applied: true, Path: dec.Path, Action: dec.Action}, nil
}

func (m *parityMockClient) ListRuns(context.Context) ([]appport.RunSummary, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]appport.RunSummary(nil), m.runs...), nil
}
func (m *parityMockClient) CreateRun(_ context.Context, title string) (string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.runs = append(m.runs, appport.RunSummary{ID: "run-2", Title: title, Status: "active"})
	return "run-2", nil
}
func (m *parityMockClient) CreateTask(_ context.Context, req appport.CreateTaskRequest) (appport.RunActionResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for i := range m.runs {
		if m.runs[i].ID == req.RunID {
			m.runs[i].Tasks = append(m.runs[i].Tasks, appport.TaskSummary{ID: "t-2", Title: req.Title, Status: "pending", Agent: req.Agent})
		}
	}
	return appport.RunActionResult{RunID: req.RunID, TaskID: "t-2"}, nil
}
func (m *parityMockClient) StartWorker(_ context.Context, req appport.StartWorkerRequest) (appport.RunActionResult, error) {
	return appport.RunActionResult{RunID: req.RunID, TaskID: req.TaskID, WorkerID: "w-2"}, nil
}
func (m *parityMockClient) RunEvents(context.Context, string, int64) ([]appport.TaskEventSummary, error) {
	return nil, nil
}
func (m *parityMockClient) DiffRun(_ context.Context, runID string) (appport.RunActionResult, error) {
	return appport.RunActionResult{RunID: runID, TreeHash: "reviewed", Output: "test patch"}, nil
}
func (m *parityMockClient) IntegrateRun(_ context.Context, runID, confirmedTreeHash string) (appport.RunActionResult, error) {
	return appport.RunActionResult{RunID: runID, Output: "integrated"}, nil
}
func (m *parityMockClient) VerifyRun(_ context.Context, req appport.VerifyRunRequest) (appport.RunActionResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	v := &appport.VerificationSummary{Command: req.TestCommand, Passed: true}
	if len(m.runs) > 0 {
		m.runs[0].Verification = v
	}
	return appport.RunActionResult{RunID: req.RunID, Verification: v}, nil
}
func (m *parityMockClient) ResolveGate(_ context.Context, gateID, choice string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.runs) > 0 && len(m.runs[0].Tasks) > 0 && len(m.runs[0].Tasks[0].Gates) > 0 {
		m.runs[0].Tasks[0].Gates[0].Resolution = choice
	}
	return nil
}
func (m *parityMockClient) StopWorker(context.Context, string) error                { return nil }
func (m *parityMockClient) RetryTask(context.Context, string, string, string) error { return nil }

func (m *parityMockClient) CapturePane(_ context.Context, uid string, _ int) (appport.TerminalCapture, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return appport.TerminalCapture{PaneUID: uid, Lines: append([]string(nil), m.termLines...), CursorX: 2, CursorY: 1, CursorVisible: true}, nil
}
func (m *parityMockClient) CapturePaneANSI(ctx context.Context, uid string, lines int) (appport.TerminalCapture, error) {
	c, err := m.CapturePane(ctx, uid, lines)
	c.ANSI = true
	return c, err
}
func (m *parityMockClient) SendTerminalInput(ctx context.Context, target, text string, enter bool) error {
	return m.SendTerminalKeys(ctx, appport.TerminalSendRequest{Target: target, Args: []string{text}, Literal: true, Enter: enter})
}
func (m *parityMockClient) SendTerminalKeys(_ context.Context, req appport.TerminalSendRequest) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.sentKeys = append(m.sentKeys, req)
	return nil
}
func (m *parityMockClient) ResizeTerminal(context.Context, string, int, int) error { return nil }
func (m *parityMockClient) FollowPane(context.Context, appport.TerminalFollowRequest) (<-chan appport.EventEnvelope, func(), error) {
	return m.followCh, func() {}, nil
}

func (m *parityMockClient) Diagnostics(context.Context) (appport.DiagnosticsSummary, error) {
	return appport.DiagnosticsSummary{Version: "0.1.6", BuildID: "test", DaemonID: "d-parity", ProjectName: "dodo", Workspaces: 1}, nil
}
func (m *parityMockClient) RestoreReport(context.Context) (appport.RestoreStatus, error) {
	return appport.RestoreStatus{Path: "~/.dodo/session.json", PauseAutoSave: true, Report: &appport.RestoreReport{Succeeded: 1, Failed: 1}}, nil
}
func (m *parityMockClient) RetryFailedRestore(context.Context) (appport.RestoreStatus, error) {
	m.mu.Lock()
	m.retriedRest = true
	m.mu.Unlock()
	return appport.RestoreStatus{Path: "~/.dodo/session.json", Report: &appport.RestoreReport{Succeeded: 2, Failed: 0}}, nil
}
func (m *parityMockClient) DisposeSession(_ context.Context, action string) (appport.SessionDisposeResult, error) {
	m.mu.Lock()
	m.disposedAct = action
	m.mu.Unlock()
	return appport.SessionDisposeResult{OK: true, Action: action, Message: "disposed:" + action}, nil
}

func TestClientAppFullWorkbenchParity(t *testing.T) {
	ctx := context.Background()
	mock := newParityMockClient()
	scr := newMockScreen(t, 120, 32)
	app := New(Options{ClientID: "parity-tui", Client: mock.client(), Screen: scr})
	if err := app.Refresh(ctx); err != nil {
		t.Fatalf("Refresh: %v", err)
	}

	// 1. BSP split layout, directional focus navigation, tabs, and pane split/close.
	app.SetView(ViewWorkbench)
	app.Draw()
	out := screenDump(scr)
	if !strings.Contains(out, "Agent 1") || !strings.Contains(out, "Shell") || !strings.Contains(out, "Tabs:") {
		t.Fatalf("expected BSP workbench view with both split panes and tabs:\n%s", out)
	}
	if err := app.FocusDirection(ctx, "right"); err != nil {
		t.Fatalf("FocusDirection right: %v", err)
	}
	if got := app.ViewState().FocusedPaneUID; got != "pn_t2" {
		t.Fatalf("expected directional focus to move to pn_t2, got %q", got)
	}
	if _, err := app.SplitFocused(ctx, "down", "terminal"); err != nil {
		t.Fatalf("SplitFocused: %v", err)
	}
	if err := app.CloseFocusedPane(ctx); err != nil {
		t.Fatalf("CloseFocusedPane: %v", err)
	}
	if _, err := app.NewTab(ctx, "terminal", "Logs"); err != nil {
		t.Fatalf("NewTab: %v", err)
	}

	// 2. Diff hunk navigation, context expansion, and per-hunk accept.
	app.SetView(ViewReview)
	app.NextHunk()
	if app.ViewState().SelectedHunkIdx != 1 {
		t.Fatalf("expected hunk 1 selected, got %d", app.ViewState().SelectedHunkIdx)
	}
	if _, err := app.ExpandSelectedHunkContext(ctx, "up", 5); err != nil {
		t.Fatalf("ExpandSelectedHunkContext: %v", err)
	}
	app.Draw()
	if !strings.Contains(screenDump(scr), "expanded context line") {
		t.Fatalf("expected expanded context line rendered in review viewport:\n%s", screenDump(scr))
	}
	if _, err := app.DecideSelectedHunk(ctx, "accept_hunk"); err != nil {
		t.Fatalf("DecideSelectedHunk: %v", err)
	}
	if len(app.ReviewSnapshot().Files[0].Hunks) != 1 || !app.ReviewSnapshot().Files[0].CanUndo {
		t.Fatalf("expected 1 remaining hunk and CanUndo=true after accept_hunk: %+v", app.ReviewSnapshot().Files[0])
	}

	// 3. Orchestration tasks create, gate resolve, verify, and stale badge rendering.
	app.SetView(ViewTasks)
	app.Draw()
	if !strings.Contains(screenDump(scr), "[STALE]") || !strings.Contains(screenDump(scr), "[self-reported]") {
		t.Fatalf("expected stale verification and self-reported badges:\n%s", screenDump(scr))
	}
	if _, err := app.CreateTask(ctx, "Write tests", "add unit tests", "dodo"); err != nil {
		t.Fatalf("CreateTask: %v", err)
	}
	if err := app.ResolveSelectedGate(ctx, "approve"); err != nil {
		t.Fatalf("ResolveSelectedGate: %v", err)
	}
	if _, err := app.VerifySelectedRun(ctx, "go test ./...", true); err != nil {
		t.Fatalf("VerifySelectedRun: %v", err)
	}
	if err := app.StopSelectedWorker(ctx); err != nil {
		t.Fatalf("StopSelectedWorker: %v", err)
	}
	if err := app.RetrySelectedTask(ctx); err != nil {
		t.Fatalf("RetrySelectedTask: %v", err)
	}

	// 4. Interactive terminal input mode, key forwarding, ANSI draw, and Ctrl+\ exit.
	app.SetView(ViewTerminal)
	app.mu.Lock()
	app.switchFocusedPaneLocked("pn_t2")
	app.mu.Unlock()
	_ = app.RefreshFocused(ctx)
	app.EnterTerminalFocus()
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "l", tcell.ModNone))
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyCtrlC, "", tcell.ModCtrl))
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, `\`, tcell.ModCtrl))
	if app.ViewState().TermFocusMode {
		t.Fatal("expected Ctrl+\\ to exit terminal focus mode")
	}
	mock.mu.Lock()
	sentCount := len(mock.sentKeys)
	mock.mu.Unlock()
	if sentCount != 3 {
		t.Fatalf("expected 3 forwarded terminal key sends (l, Enter, C-c), got %d", sentCount)
	}

	// 5. Fuzzy command palette + Diagnostics overlay + Restore Report overlay.
	cmds := app.filteredPaletteCommands("diag")
	if len(cmds) == 0 || cmds[0].ID != "diagnostics" {
		t.Fatalf("expected fuzzy palette match for 'diag', got %+v", cmds)
	}
	app.OpenDiagnostics(ctx)
	app.Draw()
	if !strings.Contains(screenDump(scr), "Diagnostics Summary") || !strings.Contains(screenDump(scr), "d-parity") {
		t.Fatalf("expected diagnostics overlay rendered:\n%s", screenDump(scr))
	}
	app.OpenRestoreReport(ctx)
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "r", tcell.ModNone))
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "b", tcell.ModNone))
	mock.mu.Lock()
	retried, disposed := mock.retriedRest, mock.disposedAct
	mock.mu.Unlock()
	if !retried || disposed != "backup_and_clear" {
		t.Fatalf("expected restore retry=true and dispose=backup_and_clear, got retried=%v disposed=%q", retried, disposed)
	}

	// 6. Async coalescing worker handles burst events cleanly without blocking UI.
	wCtx, cancelW := context.WithCancel(ctx)
	defer cancelW()
	coalescer := newRefreshCoalescer()
	redrawCh := make(chan struct{}, 4)
	app.startAsyncRefreshWorker(wCtx, coalescer, redrawCh)
	for i := 0; i < 10; i++ {
		coalescer.Request(false)
	}
	select {
	case <-redrawCh:
	case <-time.After(2 * time.Second):
		t.Fatal("expected coalesced async refresh redraw notification")
	}
}

func TestClientAppP0AndP1Regressions(t *testing.T) {
	ctx := context.Background()
	mock := newParityMockClient()
	scr := newMockScreen(t, 120, 32)
	app := New(Options{ClientID: "reg-tui", Client: mock.client(), Screen: scr})
	if err := app.Refresh(ctx); err != nil {
		t.Fatalf("Refresh: %v", err)
	}

	// 1. drawANSILine must never infinite-loop on non-CSI escapes, OSC titles, truncated CSI, or bare trailing ESC.
	trickyLines := []string{
		"\x1b]0;window title\x07hello",
		"\x1b]0;st title\x1b\\world",
		"\x1b(B\x1b[mnormal",
		"\x1bPignored-dcs\x1b\\after",
		"\x1b[32",
		"trailing\x1b",
		"\x1b[38;2;999;-5;128mrgb\x1b[0m",
	}
	for idx, ln := range trickyLines {
		drawANSILine(scr, 0, idx, 80, ln)
	}
	scr.Show()
	dump := screenDump(scr)
	if !strings.Contains(dump, "hello") || !strings.Contains(dump, "world") || !strings.Contains(dump, "normal") || !strings.Contains(dump, "after") {
		t.Fatalf("expected clean text extraction from non-CSI/OSC ANSI lines:\n%s", dump)
	}

	// 2. Terminal focus mode refuses non-terminal panes, exits on KeyFS and KeyGS, and works in BSP Workbench.
	app.SetView(ViewAgent)
	if app.EnterTerminalFocus() || app.ViewState().TermFocusMode {
		t.Fatal("expected EnterTerminalFocus to refuse non-terminal focused pane")
	}
	app.mu.Lock()
	app.switchFocusedPaneLocked("pn_t2")
	app.mu.Unlock()
	app.SetView(ViewWorkbench)
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyRune, "i", tcell.ModNone))
	if !app.ViewState().TermFocusMode {
		t.Fatal("expected 'i' on focused terminal pane in ViewWorkbench to enter terminal focus mode")
	}
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyFS, "", tcell.ModCtrl))
	if app.ViewState().TermFocusMode {
		t.Fatal("expected tcell.KeyFS (Ctrl+\\) to exit terminal focus mode")
	}
	if !app.EnterTerminalFocus() {
		t.Fatal("expected EnterTerminalFocus to succeed on live terminal pane")
	}
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyGS, "", tcell.ModCtrl))
	if app.ViewState().TermFocusMode {
		t.Fatal("expected tcell.KeyGS (Ctrl+]) to exit terminal focus mode")
	}

	// 3. ResolveSelectedGate sends 1-based option index (no implicit choice, label "reject" -> "2").
	app.SetView(ViewTasks)
	if err := app.ResolveSelectedGate(ctx, ""); err != nil {
		t.Fatalf("ResolveSelectedGate prompt: %v", err)
	}
	mock.mu.Lock()
	gotRes := mock.runs[0].Tasks[0].Gates[0].Resolution
	mock.runs[0].Tasks[0].Gates[0].Resolution = ""
	mock.mu.Unlock()
	if gotRes != "" || app.ViewState().Overlay != OverlayPrompt {
		t.Fatalf("expected gate to wait for input, got %q", gotRes)
	}
	app.handleKey(ctx, tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone))
	if err := app.ResolveSelectedGate(ctx, "reject"); err != nil {
		t.Fatalf("ResolveSelectedGate label: %v", err)
	}
	mock.mu.Lock()
	gotRes2 := mock.runs[0].Tasks[0].Gates[0].Resolution
	mock.mu.Unlock()
	if gotRes2 != "2" {
		t.Fatalf("expected label 'reject' mapped to 1-based index '2', got %q", gotRes2)
	}

	// 4. SwitchTab updates FocusedTabID and FocusedPaneUID cleanly.
	if _, err := app.NewTab(ctx, "terminal", "Logs"); err != nil {
		t.Fatalf("NewTab: %v", err)
	}
	if app.ViewState().FocusedTabID != 2 || app.ViewState().FocusedPaneUID != "pn_tab" {
		t.Fatalf("expected tab 2 / pn_tab after NewTab, got %+v", app.ViewState())
	}
	if err := app.SwitchTab(ctx, "prev"); err != nil {
		t.Fatalf("SwitchTab prev: %v", err)
	}
	if app.ViewState().FocusedTabID != 1 || app.ViewState().FocusedPaneUID == "pn_tab" {
		t.Fatalf("expected SwitchTab prev to return to tab 1 and focus tab 1 pane, got %+v", app.ViewState())
	}

	// 5. ExpandSelectedHunkContext("both") on Hunk #0 (ContextAbove==0, ContextBelow==10)
	//    must only query "down" (no redundant "up" request) and advance offset properly.
	app.SetView(ViewReview)
	app.mu.Lock()
	app.view.SelectedReviewIdx = 0
	app.view.SelectedHunkIdx = 0
	mock.expandedReqs = nil
	app.mu.Unlock()
	if _, err := app.ExpandSelectedHunkContext(ctx, "both", 5); err != nil {
		t.Fatalf("ExpandSelectedHunkContext both: %v", err)
	}
	mock.mu.Lock()
	reqs := append([]appport.ReviewContextRequest(nil), mock.expandedReqs...)
	mock.mu.Unlock()
	if len(reqs) != 1 || reqs[0].Direction != "down" || reqs[0].Offset != 0 {
		t.Fatalf("expected single 'down' request with offset=0 for hunk with ContextAbove=0, got %+v", reqs)
	}

	// 6. FindDirectionalNeighbor enforces edge separation (no diagonal jump from full-height left pane on "down").
	asymmetric := []PaneRect{
		{PaneUID: "left", Rect: Rect{X: 0, Y: 0, W: 50, H: 30}},
		{PaneUID: "top-right", Rect: Rect{X: 50, Y: 0, W: 50, H: 15}},
		{PaneUID: "bot-right", Rect: Rect{X: 50, Y: 15, W: 50, H: 15}},
	}
	if n, ok := FindDirectionalNeighbor(asymmetric, "left", "down"); ok {
		t.Fatalf("expected no 'down' neighbor from full-height left pane, got %+v", n)
	}
	if n, ok := FindDirectionalNeighbor(asymmetric, "top-right", "down"); !ok || n.PaneUID != "bot-right" {
		t.Fatalf("expected 'down' from top-right -> bot-right, got %+v ok=%v", n, ok)
	}

	// 7. refreshCoalescer preserves full=true across burst of full=false requests.
	c := newRefreshCoalescer()
	c.Request(true)
	for i := 0; i < 100; i++ {
		c.Request(false)
	}
	full, focused := c.Take()
	if !full || !focused {
		t.Fatalf("expected full=true and focused=true preserved in coalescer, got full=%v focused=%v", full, focused)
	}
}
