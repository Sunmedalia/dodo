package tui

import (
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

func TestGroupedIndependentMultiClientViewsAndSameTabNegotiation(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "main.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	newMock := func(w, h int) tcell.Screen {
		mt := vt.NewMockTerm(vt.MockOptSize{X: vt.Col(w), Y: vt.Row(h)})
		scr, err := tcell.NewTerminfoScreenFromTty(mt)
		if err != nil {
			t.Fatal(err)
		}
		if err := scr.Init(); err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { scr.Fini() })
		return scr
	}

	scrA := newMock(140, 40)
	scrB := newMock(95, 28)

	cfg := config.Default()
	cfg.MultiClientMode = "independent"
	cfg.WindowSizePolicy = "smallest"
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        dir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	t.Cleanup(func() { mgr.Close() })

	ws1 := mgr.Workspaces()[0]
	ws2, _ := mgr.CreateSharedWorkspace("backend-service", core.PaneTerminal)
	ws2.ActivePane().ActiveTerminal().Title = "backend-term"
	ws2.ActivePane().ActiveTerminal().CustomTitle = true

	// Reset manager active workspace to ws1 before attaching clients.
	mgr.SwitchWorkspaceByID(ws1.ID)

	app := New(AppOptions{Manager: mgr, Config: cfg, Version: "test"})
	app.ascii = false
	app.mirror = newMirrorScreen()
	clientA := &attachedClient{id: 1, screen: scrA, width: 140, height: 40}
	clientB := &attachedClient{id: 2, screen: scrB, width: 95, height: 28}
	app.mirror.add(clientA)
	app.mirror.add(clientB)
	app.screen = app.mirror
	app.setAttachedClientCount(2)

	// Point Client A at ws1 and Client B at ws2 independently.
	viewA := app.ensureClientView(clientA)
	viewB := app.ensureClientView(clientB)
	viewA.wsID = ws1.ID
	viewA.tabByWS[ws1.ID] = ws1.WorkspaceTab.ID
	viewB.wsID = ws2.ID
	viewB.tabByWS[ws2.ID] = ws2.WorkspaceTab.ID

	// Disjoint workspaces -> each client gets its full native viewport!
	vwA, vhA, gA := app.computeGroupViewport(clientA)
	vwB, vhB, gB := app.computeGroupViewport(clientB)
	if vwA != 140 || vhA != 40 || gA != 1 {
		t.Fatalf("expected Client A full native 140x40 group=1, got %dx%d group=%d", vwA, vhA, gA)
	}
	if vwB != 95 || vhB != 28 || gB != 1 {
		t.Fatalf("expected Client B full native 95x28 group=1, got %dx%d group=%d", vwB, vhB, gB)
	}

	app.drawIndependentClients()

	// Client A renders ws1 (Agent pane), Client B renders ws2 ("backend-term" terminal pane)!
	textA := screenText(scrA)
	textB := screenText(scrB)
	if strings.Contains(textA, "backend-term") {
		t.Fatalf("Client A (viewing ws1) should not render ws2's backend-term pane")
	}
	if !strings.Contains(textB, "backend-term") {
		t.Fatalf("Client B (viewing ws2) must render backend-term pane; got:\n%s", textB)
	}
	// Larger Client A must have NO smallest-client margin border while on a disjoint workspace!
	if strings.Contains(textA, "(smallest)") {
		t.Fatalf("disjoint Client A must not display (smallest) margin border")
	}

	// Now move Client B onto the SAME (ws1, tab1) as Client A -> must negotiate shared 95x28 viewport!
	viewB.wsID = ws1.ID
	viewB.tabByWS[ws1.ID] = ws1.WorkspaceTab.ID
	vwA2, vhA2, gA2 := app.computeGroupViewport(clientA)
	if vwA2 != 95 || vhA2 != 28 || gA2 != 2 {
		t.Fatalf("expected shared-tab group viewport 95x28 group=2 to prevent PTY SIGWINCH thrashing, got %dx%d group=%d", vwA2, vhA2, gA2)
	}

	// Regression test for P1-6: Client B switching workspaces/tabs & rendering
	// concurrently with snapshot/active queries MUST NOT mutate mgr.ActiveWorkspace().
	app.withClientView(clientB, func() {
		app.handleKey(tcell.NewEventKey(tcell.KeyRune, "2", tcell.ModAlt))
	})
	if viewB.wsID != ws2.ID {
		t.Fatalf("expected Client B Alt+2 to switch Client B view to ws2 (%d), got %d", ws2.ID, viewB.wsID)
	}
	if got := mgr.ActiveWorkspace().ID; got != ws1.ID {
		t.Fatalf("independent Client B navigation must not mutate manager activeWSID: got %d want %d", got, ws1.ID)
	}

	var wg sync.WaitGroup
	stopCh := make(chan struct{})
	var drifted bool
	var driftMu sync.Mutex
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-stopCh:
				return
			default:
				if mgr.ActiveWorkspace().ID != ws1.ID {
					driftMu.Lock()
					drifted = true
					driftMu.Unlock()
				}
				_ = mgr.DumpWorkbenchSnapshot(nil)
			}
		}
	}()
	for i := 0; i < 40; i++ {
		app.drawIndependentClients()
	}
	close(stopCh)
	wg.Wait()
	if drifted {
		t.Fatal("drawIndependentClients mutated shared manager activeWSID during concurrent reads")
	}
}
