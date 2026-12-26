package app

import (
	"bytes"
	"context"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

func TestCustomKeybindingsOverridesUnbindAndPrefix(t *testing.T) {
	fb := newFakeBackend()
	m, h, _ := newTestWorkbench(t, fb, func(o *Options) {
		o.Keybindings = map[string]string{
			"prefix":       "ctrl+a",
			"ctrl+a>n":     "new_tab",
			"ctrl+a>x":     "unbind",
			"ctrl+\\":      "toggle_sidebar",
			"ctrl+space>v": "pane.split_right",
		}
	})
	ctx := context.Background()

	// Custom prefix Ctrl+A followed by remapped 'n' opens New Tab picker; Enter creates tab.
	h.SendKey(tcell.KeyCtrlA, 0, tcell.ModCtrl)
	if !m.prefixArmed {
		t.Fatal("expected custom prefix ctrl+a to arm prefix mode")
	}
	h.SendKey(tcell.KeyRune, 'n', tcell.ModNone)
	if m.ActiveOverlay() != "new_tab" {
		t.Fatalf("expected custom ^A n to open new_tab picker, got overlay=%q", m.ActiveOverlay())
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	if len(fb.newTabs) != 1 {
		t.Fatalf("expected confirming new_tab picker to create a new tab, got %+v", fb.newTabs)
	}

	// Old prefix Ctrl+B must NOT arm prefix when overridden to Ctrl+A.
	h.SendKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	if m.prefixArmed {
		t.Fatal("old prefix ctrl+b should not arm prefix after override to ctrl+a")
	}

	// Unbound pane.close (^A x) must NOT close pane.
	h.SendKey(tcell.KeyCtrlA, 0, tcell.ModCtrl)
	h.SendKey(tcell.KeyRune, 'x', tcell.ModNone)
	h.DrainCmds(ctx)
	if len(fb.closes) != 0 {
		t.Fatalf("unbound close_pane should not close pane, got %+v", fb.closes)
	}

	// Direct non-prefix override ctrl+\ toggles sidebar.
	wasOpen := m.store.SidebarOpen
	h.SendKey(tcell.KeyFS, 0, tcell.ModCtrl)
	if m.store.SidebarOpen == wasOpen {
		t.Fatalf("expected direct binding ctrl+\\ to toggle sidebar (was %v)", wasOpen)
	}

	// Regression: literal '>' chord ("ctrl+b>>" -> next_term_tab) must parse and resolve cleanly.
	defKM := newKeybindingMap(nil)
	if got := defKM.shortcutFor("next_term_tab", ""); got != "^B >" {
		t.Fatalf("expected default next_term_tab display '^B >', got %q", got)
	}
	if match, _, _ := defKM.step(tcell.NewEventKey(tcell.KeyCtrlB, "", tcell.ModCtrl)); match != chordPending {
		t.Fatalf("expected ctrl+b pending, got %v", match)
	}
	if match, act, _ := defKM.step(tcell.NewEventKey(tcell.KeyRune, ">", tcell.ModNone)); match != chordMatched || act != "next_term_tab" {
		t.Fatalf("expected ctrl+b > to match next_term_tab, got match=%v act=%q", match, act)
	}
}

func TestTerminalLockBlocksChordsAndEscCancelsTabDrag(t *testing.T) {
	fb := newFakeBackend()
	m, h, _ := newTestWorkbench(t, fb, nil)
	ctx := context.Background()

	// Focus terminal pane (pn_term).
	sendPrefix(h, tcell.KeyRune, 'l', tcell.ModNone)
	h.DrainCmds(ctx)

	// Engage Terminal Lock via ^B G.
	sendPrefix(h, tcell.KeyRune, 'G', tcell.ModShift)
	if !m.termLocked {
		t.Fatal("expected ^B G to enable Terminal Lock")
	}
	h.Draw()
	if !strings.Contains(h.ViewText(), "LOCKED") {
		t.Fatalf("expected LOCKED indicator in status bar:\n%s", h.ViewText())
	}

	// While locked, ^B c must NOT create a tab (passes straight through).
	sendPrefix(h, tcell.KeyRune, 'c', tcell.ModNone)
	h.DrainCmds(ctx)
	if len(fb.newTabs) != 0 {
		t.Fatalf("expected Terminal Lock to suppress ^B c new tab, got %+v", fb.newTabs)
	}

	// ^B G unlocks Terminal Lock.
	sendPrefix(h, tcell.KeyRune, 'G', tcell.ModShift)
	if m.termLocked {
		t.Fatal("expected second ^B G to unlock Terminal Lock")
	}

	// Esc while tab drag is active cancels drag cleanly without committing MoveTab.
	m.dragTab = tabDragState{
		active:    true,
		dragging:  true,
		wsID:      1,
		tabID:     10,
		origIndex: 0,
		curIndex:  1,
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if m.dragTab.active || m.dragTab.dragging {
		t.Fatal("expected Esc to cancel active tab drag")
	}
	// Releasing mouse after Esc must NOT commit a tab move.
	h.SendMouse(10, 0, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	if len(fb.movedTabs) != 0 {
		t.Fatalf("cancelled tab drag must not commit MoveTab, got %+v", fb.movedTabs)
	}
}

func TestFloatingPopupBackdropBlocksClickAndBusyCloseConfirmModal(t *testing.T) {
	fb := newFakeBackend()
	fb.snap.Workspaces[0].Floating = &appport.FloatingPaneInfo{
		PaneID:  99,
		PaneUID: "pn_popup",
		Kind:    "terminal",
		Title:   "Scratchpad",
		Visible: true,
		Width:   40,
		Height:  10,
	}
	fb.snap.Panes = append(fb.snap.Panes, appport.PaneInfo{
		WorkspaceID:     1,
		TabID:           10,
		PaneID:          1,
		UID:             "pn_agent",
		Kind:            "agent",
		AgentTurnActive: true,
	})
	// Mark existing pn_agent as busy.
	for i := range fb.snap.Panes {
		if fb.snap.Panes[i].UID == "pn_agent" {
			fb.snap.Panes[i].AgentTurnActive = true
		}
	}

	m, h, _ := newTestWorkbench(t, fb, nil)
	h.Draw()

	// Verify popup:backdrop target exists at full screen bounds so clicks outside popup don't leak.
	hasBackdrop := false
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "popup:backdrop" {
			hasBackdrop = true
			break
		}
	}
	if !hasBackdrop {
		t.Fatal("expected popup:backdrop hit target while floating popup is visible")
	}

	// Hide floating popup, then press ^B x on busy agent pane -> opens ConfirmModal (not immediate close).
	fb.snap.Workspaces[0].Floating.Visible = false
	h.Send(store.WorkspaceSnapshotMsg{Snapshot: fb.snap})
	m.store.FocusedPaneUID = "pn_agent"
	sendPrefix(h, tcell.KeyRune, 'x', tcell.ModNone)
	if m.ActiveOverlay() != "confirm" || m.confirmModal == nil {
		t.Fatalf("expected busy pane close to open ConfirmModal, got overlay=%q", m.ActiveOverlay())
	}
	if len(fb.closes) != 0 {
		t.Fatal("busy pane must not close before confirmation")
	}

	// Esc dismisses ConfirmModal cleanly without closing pane.
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if m.ActiveOverlay() != "" || len(fb.closes) != 0 {
		t.Fatalf("expected Esc to cancel confirm modal without closing, overlay=%q closes=%v", m.ActiveOverlay(), fb.closes)
	}
}

func TestDesktopNotificationEncodingAndAttentionTracker(t *testing.T) {
	var oscBuf bytes.Buffer
	fb := newFakeBackend()
	m, h, _ := newTestWorkbench(t, fb, func(o *Options) {
		o.DesktopNotifications = "always"
		o.OSC52Writer = &oscBuf
	})

	// Start with agent running on unfocused pane pn_agent while pn_term is focused.
	m.store.FocusPane("pn_term")
	snap1 := fb.snap
	snap1.Version = 2
	snap1.ActivePaneUID = "pn_term"
	snap1.Workspaces = append([]appport.WorkspaceInfo(nil), fb.snap.Workspaces...)
	snap1.Workspaces[0].ActivePaneUID = "pn_term"
	snap1.Workspaces[0].ActivePaneID = 2
	snap1.Panes = append([]appport.PaneInfo(nil), fb.snap.Panes...)
	for i := range snap1.Panes {
		if snap1.Panes[i].UID == "pn_agent" {
			snap1.Panes[i].AgentTurnActive = true
			snap1.Panes[i].AgentState = "running"
			snap1.Panes[i].PendingPermissions = 0
		}
	}
	h.Send(store.WorkspaceSnapshotMsg{Snapshot: snap1})

	// Transition pn_agent from running -> idle (turn done!) while unfocused.
	snap2 := snap1
	snap2.Version++
	snap2.Panes = append([]appport.PaneInfo(nil), snap1.Panes...)
	for i := range snap2.Panes {
		if snap2.Panes[i].UID == "pn_agent" {
			snap2.Panes[i].AgentTurnActive = false
			snap2.Panes[i].AgentState = "idle"
			snap2.Panes[i].PendingPermissions = 0
		}
	}
	h.Send(store.WorkspaceSnapshotMsg{Snapshot: snap2})

	if _, ok := m.unreadDone["pn_agent"]; !ok {
		t.Fatal("expected unfocused agent finishing turn to record unreadDone")
	}
	_, _, done, _ := m.globalLiveCounts()
	if done != 1 {
		t.Fatalf("expected globalLiveCounts done=1, got %d", done)
	}
	if oscBuf.Len() == 0 {
		t.Fatal("expected desktop notification OSC sequence written on turn completion")
	}

	// Sidebar 'r' on a pane row opens rename-pane prompt (NOT rename-workspace).
	m.store.SidebarOpen = true
	m.sidebarFocused = true
	rows := m.buildSidebarRows()
	paneRowIdx := -1
	for i, it := range rows {
		if it.Kind == sidebarRowPane {
			paneRowIdx = i
			break
		}
	}
	if paneRowIdx < 0 {
		t.Fatal("expected a pane row in sidebar tree")
	}
	m.sidebarIdx = paneRowIdx
	h.SendKey(tcell.KeyRune, 'r', tcell.ModNone)
	if m.ActiveOverlay() != "prompt" || m.promptKind != promptRenamePane {
		t.Fatalf("expected 'r' on sidebar pane row to open promptRenamePane, got overlay=%q kind=%v", m.ActiveOverlay(), m.promptKind)
	}
	_ = pane.InsertTextMsg{}
	_ = kit.ToneInfo
	_ = runtime.QuitMsg{}
}
