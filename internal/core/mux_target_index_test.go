package core

import (
	"strconv"
	"testing"

	"dodo/internal/config"
)

// TestFindTabNumericTargetUsesIndexNotID guards the ambiguity between a tab's
// global ID and its 1-based index. `list-tabs` prints both (`@id` and `index`)
// and the docs say a bare number is the 1-based index, but tab IDs are
// per-workspace counters that never get reused, so they drift away from the
// index as tabs open and close. Resolving ID first silently retargeted
// `switch-tab 3` / `kill-tab 3` onto a different tab than the one the user
// picked from the INDEX column.
func TestFindTabNumericTargetUsesIndexNotID(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		DaemonID:    "d-tabtarget",
		DaemonSock:  "/tmp/d-tabtarget.sock",
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ws := mgr.ActiveWorkspace()
	if ws == nil {
		t.Fatal("expected active workspace")
	}
	firstID := ws.WorkspaceTab.ID

	// Open three more tabs, then close the first one so the surviving tabs have
	// IDs 2,3,4 while their indexes are 1,2,3 — ID 3 is index 2, index 3 is ID 4.
	for i := 0; i < 3; i++ {
		mgr.NewWorkspaceTabWithKind(PaneTerminal)
	}
	if err := mgr.CloseWorkspaceTab(ws.ID, firstID); err != nil {
		t.Fatalf("CloseWorkspaceTab failed: %v", err)
	}

	mgr.mu.RLock()
	defer mgr.mu.RUnlock()
	if len(ws.tabs) != 3 {
		t.Fatalf("expected 3 tabs after closing the first, got %d", len(ws.tabs))
	}
	ids := make([]int, len(ws.tabs))
	for i, tab := range ws.tabs {
		ids[i] = tab.ID
	}
	if ids[0] == 1 || ids[0] == ids[1] {
		t.Fatalf("expected drifted, distinct tab IDs, got %v", ids)
	}

	// A bare number means the 1-based index.
	for _, idx := range []int{1, 2, 3} {
		got := mgr.findTabInWorkspaceLocked(ws, strconv.Itoa(idx))
		if got == nil || got != ws.tabs[idx-1] {
			t.Fatalf("bare %d should resolve to index %d (tab ID %d), got %+v",
				idx, idx, ws.tabs[idx-1].ID, got)
		}
	}

	// `@ID` stays the exact-ID form.
	for _, tab := range ws.tabs {
		got := mgr.findTabInWorkspaceLocked(ws, "@"+strconv.Itoa(tab.ID))
		if got != tab {
			t.Fatalf("@%d should resolve to the tab with that exact ID, got %+v", tab.ID, got)
		}
	}

	// An out-of-range number still falls back to the ID, so `switch-tab <id>`
	// keeps working when the ID is larger than the tab count.
	lastID := ws.tabs[len(ws.tabs)-1].ID
	if lastID > len(ws.tabs) {
		if got := mgr.findTabInWorkspaceLocked(ws, strconv.Itoa(lastID)); got != ws.tabs[len(ws.tabs)-1] {
			t.Fatalf("out-of-range %d should fall back to tab ID %d, got %+v", lastID, lastID, got)
		}
	}

	// Unknown numbers and titles resolve to nothing rather than guessing.
	if got := mgr.findTabInWorkspaceLocked(ws, "99"); got != nil {
		t.Fatalf("expected no tab for 99, got %+v", got)
	}
	if got := mgr.findTabInWorkspaceLocked(ws, "no-such-title"); got != nil {
		t.Fatalf("expected no tab for an unknown title, got %+v", got)
	}
}
