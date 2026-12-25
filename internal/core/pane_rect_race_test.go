package core

import (
	"sync"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core/muxrpc"
)

func TestPaneRectAndTerminalTabSnapshotsConcurrentRaceFree(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ws := mgr.ActiveWorkspace()
	if ws == nil {
		t.Fatal("expected active workspace")
	}
	termPane, err := mgr.SplitActiveIn(ws.ID, 0, SplitVertical, PaneTerminal)
	if err != nil || termPane == nil {
		t.Fatalf("SplitActiveIn(PaneTerminal) = (%v, %v)", termPane, err)
	}

	var wg sync.WaitGroup
	wg.Add(4)
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			mgr.Layouts().SetPaneRect(ws.ID, termPane.ID, Rect{X: i % 10, Y: 0, W: 80 + i%20, H: 24})
			mgr.Layouts().SetPaneBodyRect(ws.ID, termPane.ID, Rect{X: i % 10, Y: 1, W: 80 + i%20, H: 23})
		}
	}()
	go func() {
		defer wg.Done()
		vis := map[int]Rect{termPane.ID: {W: 80, H: 24}}
		for i := 0; i < 200; i++ {
			mgr.Layouts().ClearHiddenPaneRects(ws.ID, vis)
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 200; i++ {
			_ = mgr.mux().ListWorkspacesDomain(muxrpc.ListRequest{})
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 100; i++ {
			tabs, _ := mgr.Queries().PaneTerminalTabsSnapshot(ws.ID, termPane.ID)
			if len(tabs) == 0 {
				t.Errorf("expected at least 1 terminal tab")
				return
			}
		}
	}()
	wg.Wait()
}
