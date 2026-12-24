package tui

import (
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

// fakeWorkspaceQueryPort implements ONLY WorkspaceQueryPort with zero WorkspaceManager.
type fakeWorkspaceQueryPort struct {
	root        string
	statuses    []core.WorkspaceStatus
	tabs        []core.WorkspaceTabStatus
	view        core.ViewSnapshot
	branch      string
	stats       core.GlobalStats
	paneSummary core.PaneDisplaySummary
	branchSum   core.BranchDisplaySummary
	workerPanes map[string]int
}

var _ WorkspaceQueryPort = (*fakeWorkspaceQueryPort)(nil)

func (f *fakeWorkspaceQueryPort) Root() string                              { return f.root }
func (f *fakeWorkspaceQueryPort) WorkspaceStatuses() []core.WorkspaceStatus { return f.statuses }
func (f *fakeWorkspaceQueryPort) WorkspaceTabs() (int, []core.WorkspaceTabStatus) {
	return 1, f.tabs
}
func (f *fakeWorkspaceQueryPort) WorkspaceTabsFor(_, _ int) (int, []core.WorkspaceTabStatus) {
	return 1, f.tabs
}
func (f *fakeWorkspaceQueryPort) ActiveWorkspaceTabID() (int, int)           { return 1, 1 }
func (f *fakeWorkspaceQueryPort) WorkspaceBranch(*core.Workspace) string     { return f.branch }
func (f *fakeWorkspaceQueryPort) ViewSnapshotFor(_, _ int) core.ViewSnapshot { return f.view }
func (f *fakeWorkspaceQueryPort) WorkspacePane(*core.Workspace, int) *core.Pane {
	return f.view.ActivePane
}
func (f *fakeWorkspaceQueryPort) ActiveWorkspace() *core.Workspace { return f.view.WS }
func (f *fakeWorkspaceQueryPort) Workspaces() []*core.Workspace {
	if f.view.WS != nil {
		return []*core.Workspace{f.view.WS}
	}
	return nil
}
func (f *fakeWorkspaceQueryPort) WorkerPaneID(uid string) int { return f.workerPanes[uid] }
func (f *fakeWorkspaceQueryPort) PaneRefByID(int) string      { return "w1:t1:p1" }
func (f *fakeWorkspaceQueryPort) PaneCustomTitle(int) string  { return f.paneSummary.CustomTitle }
func (f *fakeWorkspaceQueryPort) PaneReferences() map[int]*core.Pane {
	return nil
}
func (f *fakeWorkspaceQueryPort) WorkspacePaneReferences(*core.Workspace) map[int]*core.Pane {
	return nil
}
func (f *fakeWorkspaceQueryPort) CanClosePane(int) bool              { return f.paneSummary.CanClose }
func (f *fakeWorkspaceQueryPort) CanHidePane(int) bool               { return f.paneSummary.CanHide }
func (f *fakeWorkspaceQueryPort) CanCloseWorkspaceTab(_, _ int) bool { return len(f.tabs) > 1 }
func (f *fakeWorkspaceQueryPort) PaneBusy(int) bool                  { return f.paneSummary.Busy }
func (f *fakeWorkspaceQueryPort) TabActivity(_, _ int) bool          { return false }
func (f *fakeWorkspaceQueryPort) GlobalStats() core.GlobalStats      { return f.stats }
func (f *fakeWorkspaceQueryPort) StructuralRevision() uint64         { return 1 }
func (f *fakeWorkspaceQueryPort) WorkspaceActivity(int) bool         { return false }
func (f *fakeWorkspaceQueryPort) ActiveViewContext() (int, int)      { return 1, 1 }
func (f *fakeWorkspaceQueryPort) WorkspaceIDAtSlot(int) int          { return 1 }
func (f *fakeWorkspaceQueryPort) LivePaneIDs() map[int]struct{}      { return nil }
func (f *fakeWorkspaceQueryPort) PaneDisplayTitle(int) string        { return f.paneSummary.CustomTitle }
func (f *fakeWorkspaceQueryPort) PaneStateFor(_, _ int, _ core.PaneKind) core.PaneVisibility {
	return 0
}
func (f *fakeWorkspaceQueryPort) HiddenPanesFor(_, _ int) []core.HiddenPane { return nil }
func (f *fakeWorkspaceQueryPort) PaneSummary(int) (core.PaneDisplaySummary, bool) {
	return f.paneSummary, f.paneSummary.PaneID > 0
}
func (f *fakeWorkspaceQueryPort) BranchSummary(int) core.BranchDisplaySummary { return f.branchSum }

func TestWorkspaceQueryPortReadonlyFlowsWithoutManager(t *testing.T) {
	t.Parallel()

	// 1. Empty state returns empty statuses/tabs without panicking when mgr == nil.
	emptyQ := &fakeWorkspaceQueryPort{root: "/proj/empty"}
	emptyApp := New(AppOptions{Config: config.Default(), WorkspaceQuery: emptyQ})
	defer emptyApp.Close()
	if emptyApp.mgr != nil {
		t.Fatal("expected nil WorkspaceManager")
	}
	if got := emptyApp.frameWorkspaceStatuses(); len(got) != 0 {
		t.Fatalf("empty statuses = %+v, want empty", got)
	}
	if root := emptyApp.activeWorkspaceRoot(); root != "/proj/empty" {
		t.Fatalf("activeWorkspaceRoot = %q, want /proj/empty", root)
	}

	// 2. Populated readonly workspace list, active pane detail, and branch status flows.
	ws := &core.Workspace{ID: 1, Title: "main", Root: "/proj/app", Branch: "feat/isp"}
	pane := &core.Pane{ID: 7, UID: "pn_7", Kind: core.PaneTerminal, CustomTitle: "tests"}
	q := &fakeWorkspaceQueryPort{
		root:   "/proj/app",
		branch: "feat/isp",
		statuses: []core.WorkspaceStatus{
			{WorkspaceID: 1, Title: "main", Branch: "feat/isp", Active: true},
			{WorkspaceID: 2, Title: "wt-api", Branch: "feat/api", IsWorktree: true},
		},
		tabs: []core.WorkspaceTabStatus{
			{ID: 1, Title: "shell", Active: true},
			{ID: 2, Title: "diff"},
		},
		view: core.ViewSnapshot{
			WS:           ws,
			ActivePane:   pane,
			ActivePaneID: 7,
		},
		stats: core.GlobalStats{Workspaces: 2, Terminals: 1},
		paneSummary: core.PaneDisplaySummary{
			WorkspaceID: 1, WorkspaceTitle: "main", Branch: "feat/isp",
			PaneID: 7, PaneUID: "pn_7", PaneRef: "w1:t1:p7", Kind: core.PaneTerminal,
			CustomTitle: "tests", CanClose: true, CanHide: true,
		},
		branchSum: core.BranchDisplaySummary{WorkspaceID: 1, Title: "main", Root: "/proj/app", Branch: "feat/isp"},
	}

	app := New(AppOptions{Config: config.Default(), WorkspaceQuery: q})
	defer app.Close()

	// Flow 1: Workspace list & tab list & refresh.
	if statuses := app.frameWorkspaceStatuses(); len(statuses) != 2 || statuses[1].Branch != "feat/api" {
		t.Fatalf("statuses = %+v", statuses)
	}
	if _, tabs := app.currentWorkspaceTabs(); len(tabs) != 2 || tabs[0].Title != "shell" {
		t.Fatalf("tabs = %+v", tabs)
	}
	if stats := app.frameGlobalStats(); stats.Workspaces != 2 || stats.Terminals != 1 {
		t.Fatalf("stats = %+v", stats)
	}

	// Flow 2: Active pane details.
	if cur := app.currentPane(); cur == nil || cur.ID != 7 || cur.CustomTitle != "tests" {
		t.Fatalf("currentPane = %+v", cur)
	}
	if sum, ok := app.workspaceQueryPort().PaneSummary(7); !ok || sum.PaneRef != "w1:t1:p7" || !sum.CanClose {
		t.Fatalf("PaneSummary = (%+v, %v)", sum, ok)
	}

	// Flow 3: Branch status.
	if br := app.workspaceQueryPort().WorkspaceBranch(ws); br != "feat/isp" {
		t.Fatalf("WorkspaceBranch = %q, want feat/isp", br)
	}
	if bsum := app.workspaceQueryPort().BranchSummary(1); bsum.Branch != "feat/isp" || bsum.Root != "/proj/app" {
		t.Fatalf("BranchSummary = %+v", bsum)
	}
}

func TestMultiClientIndependentViewStateIsolation(t *testing.T) {
	t.Parallel()

	mgr := core.NewWorkspaceManager(core.ManagerOptions{Root: t.TempDir(), SkipTermPTY: true})
	defer mgr.Close()
	// Create a second tab so client A and client B can hold independent active tabs & modal filters.
	if mgr.NewWorkspaceTabWithKind(core.PaneFiles) == nil {
		t.Fatal("failed to create second tab")
	}
	wsID, tabs := mgr.WorkspaceTabs()
	if len(tabs) < 2 {
		t.Fatalf("expected 2 tabs, got %d", len(tabs))
	}

	cfg := config.Default()
	cfg.MultiClientMode = "independent"
	cfg.WindowSizePolicy = "independent"
	app := New(AppOptions{Manager: mgr, Config: cfg})
	defer app.Close()

	newScr := func(w, h int) tcell.Screen {
		mt := vt.NewMockTerm(vt.MockOptSize{X: vt.Col(w), Y: vt.Row(h)})
		s, err := tcell.NewTerminfoScreenFromTty(mt)
		if err != nil {
			t.Fatal(err)
		}
		if err := s.Init(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { s.Fini() })
		return s
	}
	scrA := newScr(120, 40)
	scrB := newScr(100, 30)
	app.mirror = newMirrorScreen()
	clientA := &attachedClient{id: 1, screen: scrA}
	clientB := &attachedClient{id: 2, screen: scrB}
	app.mirror.add(clientA)
	app.mirror.add(clientB)
	app.ensureClientView(clientA)
	app.ensureClientView(clientB)

	// Client A stays on tab 0 with modal filter "alpha" and scroll offset 12.
	app.withClientView(clientA, func() {
		app.viewWSID = wsID
		app.viewTabID = tabs[0].ID
		app.modal = &Modal{Title: "Todos", Input: "alpha", Selected: 1}
		app.sidebarScroll = 12
	})
	// Client B switches to tab 1 with modal filter "beta" and scroll offset 4.
	app.withClientView(clientB, func() {
		app.viewWSID = wsID
		app.viewTabID = tabs[1].ID
		app.modal = &Modal{Title: "Todos", Input: "beta", Selected: 0}
		app.sidebarScroll = 4
	})

	// Switching back to client A preserves A's exact tab, filter, and scroll without B stealing focus.
	app.withClientView(clientA, func() {
		if app.viewTabID != tabs[0].ID || app.modal == nil || app.modal.Input != "alpha" || app.sidebarScroll != 12 {
			t.Fatalf("client A state clobbered: tab=%d modal=%+v scroll=%d", app.viewTabID, app.modal, app.sidebarScroll)
		}
	})
	app.withClientView(clientB, func() {
		if app.viewTabID != tabs[1].ID || app.modal == nil || app.modal.Input != "beta" || app.sidebarScroll != 4 {
			t.Fatalf("client B state clobbered: tab=%d modal=%+v scroll=%d", app.viewTabID, app.modal, app.sidebarScroll)
		}
	})
}
