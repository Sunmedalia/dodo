package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

func TestMinimalistLayoutSinglePaneBorderlessAndMultiPaneNoTripleBorders(t *testing.T) {
	fb := newFakeBackend()
	// Start on Tab 2 (single pane: pn_diff) to verify borderless edge-to-edge single-pane mode.
	fb.snap.Workspaces[0].ActiveTabID = 11
	fb.snap.Workspaces[0].ActivePaneID = 4
	fb.snap.Workspaces[0].ActivePaneUID = "pn_diff"
	fb.snap.Workspaces[0].Tabs[0].Active = false
	fb.snap.Workspaces[0].Tabs[1].Active = true
	fb.snap.ActivePaneUID = "pn_diff"

	m, h, _ := newTestWorkbench(t, fb, nil)
	ctx := context.Background()
	h.Draw()

	// 1. Single-pane mode fills mainRect edge-to-edge right below the 1-row TopBar (no top hairline row)
	// and surfaces symmetric TopBar split icons.
	if m.topRuleY != -1 || m.mainRect.Y != 1 {
		t.Fatalf("expected compact 1-row TopBar with no top hairline row, got topRuleY=%d mainRect=%+v", m.topRuleY, m.mainRect)
	}
	if m.paneRects["pn_diff"] != m.mainRect {
		t.Fatalf("single-pane mode should fill mainRect edge-to-edge: pane=%+v main=%+v", m.paneRects["pn_diff"], m.mainRect)
	}
	topRow := h.RowText(0)
	if !strings.Contains(topRow, "◧") || !strings.Contains(topRow, "+") || !strings.Contains(topRow, "◫") || !strings.Contains(topRow, "⊟") {
		t.Fatalf("expected TopBar discoverability controls (◧, +, ◫, ⊟) in single-pane mode, got %q", topRow)
	}
	if strings.Contains(h.RowText(1), "───") {
		t.Fatalf("single-pane mode must not draw a top horizontal border line: %q", h.RowText(1))
	}

	// Verify transparent native canvas background (ColorDefault) on base cells.
	if cell, ok := h.Surface().CellAt(m.mainRect.X+1, m.mainRect.Y+1); !ok || cell.Style.GetBackground() != tcell.ColorDefault {
		t.Fatalf("expected transparent ColorDefault background on main canvas, got %v", cell.Style.GetBackground())
	}

	// 2. Click TopBar "+" opens anchored New Tab dropdown right under "+"!
	var plusHitX, plusHitY int
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "topbar:tab:new" {
			plusHitX, plusHitY = tgt.Rect.X+1, tgt.Rect.Y
			break
		}
	}
	if plusHitX == 0 {
		t.Fatal("expected topbar:tab:new hit target")
	}
	h.SendMouse(plusHitX, plusHitY, tcell.ButtonPrimary, tcell.ModNone)
	if m.ActiveOverlay() != "menu" || m.contextMenu.Title != "New Tab" {
		t.Fatalf("clicking '+' should open anchored New Tab dropdown, got overlay=%q title=%q", m.ActiveOverlay(), m.contextMenu.Title)
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 3. Click TopBar "◫" opens anchored Split Right dropdown, Enter dispatches split right terminal!
	var splitRX, splitRY int
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "topbar:split_right" {
			splitRX, splitRY = tgt.Rect.X+1, tgt.Rect.Y
			break
		}
	}
	h.SendMouse(splitRX, splitRY, tcell.ButtonPrimary, tcell.ModNone)
	if m.ActiveOverlay() != "menu" || m.contextMenu.Title != "Split Right" {
		t.Fatalf("clicking TopBar ◫ should open Split Right dropdown, got overlay=%q title=%q", m.ActiveOverlay(), m.contextMenu.Title)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	if len(fb.splits) != 1 || fb.splits[0].Direction != "right" || fb.splits[0].Kind != "terminal" {
		t.Fatalf("confirming Split Right dropdown should split right terminal, got %+v", fb.splits)
	}

	// 4. Switch to Tab 1 (3-pane split): verify shared 1-cell dividers with ZERO '│││' triple borders!
	sendPrefix(h, tcell.KeyRune, '1', tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()
	view := h.ViewText()
	if strings.Contains(view, "│││") || strings.Contains(view, "││") {
		t.Fatalf("multi-pane split must use shared 1-cell dividers without double/triple borders:\n%s", view)
	}
	if !strings.Contains(view, "◫") || !strings.Contains(view, "⊟") || !strings.Contains(view, "□") || !strings.Contains(view, "×") {
		t.Fatalf("multi-pane headers should expose symmetric split/zoom/close icon buttons (◫, ⊟, □, ×):\n%s", view)
	}
	if strings.Contains(view, "⬓") || strings.Contains(view, "⤢") {
		t.Fatalf("multi-pane headers should not use asymmetrical glyphs (⬓/⤢):\n%s", view)
	}
}

func TestContextMenusSidebarTreeAndKeyboardNavigation(t *testing.T) {
	fb := newFakeBackend()
	m, h, _ := newTestWorkbench(t, fb, nil)
	ctx := context.Background()
	h.Draw()

	// 1. Click bottom "Menu ▴" opens upward ContextMenu; selecting Agent focuses/opens Agent.
	var menuX, menuY int
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "status:menu" {
			menuX, menuY = tgt.Rect.X+1, tgt.Rect.Y
			break
		}
	}
	if menuX == 0 && menuY == 0 {
		t.Fatal("expected status:menu hit target")
	}
	h.SendMouse(menuX, menuY, tcell.ButtonPrimary, tcell.ModNone)
	if m.ActiveOverlay() != "menu" || m.contextMenu.Title != "Menu" {
		t.Fatalf("clicking Menu ▴ should open Menu dropdown, got overlay=%q title=%q", m.ActiveOverlay(), m.contextMenu.Title)
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 1b. Open sidebar TopBar must NOT duplicate a redundant workspace dropdown beside the project header.
	h.Draw()
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "topbar:workspace" {
			t.Fatal("open sidebar TopBar must not duplicate topbar:workspace dropdown above the Spaces sidebar")
		}
	}

	// 1c. Click StatusBar "⎇ feat/u2 ▴" opens anchored Branch dropdown and loads branches asynchronously.
	h.Draw()
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "status:branch" {
			h.SendMouse(tgt.Rect.X+1, tgt.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
			break
		}
	}
	h.DrainCmds(ctx)
	h.Draw()
	if m.ActiveOverlay() != "branch_picker" || !strings.Contains(h.ViewText(), "main") {
		t.Fatalf("clicking branch pill should open Branch picker with branches, overlay=%q\n%s", m.ActiveOverlay(), h.ViewText())
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 1d. TopBar must NOT show the theme icon (theme switching lives in Settings / Menu).
	h.Draw()
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "topbar:theme" {
			t.Fatal("TopBar must not render topbar:theme button; theme switching lives in Settings")
		}
	}

	// 2. Right-click pane header opens Pane Context Menu.
	h.Draw()
	var hdrX, hdrY int
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "pane:header:pn_agent" {
			hdrX, hdrY = tgt.Rect.X+3, tgt.Rect.Y
			break
		}
	}
	if hdrX == 0 {
		t.Fatal("expected pane:header:pn_agent hit target")
	}
	h.SendMouse(hdrX, hdrY, tcell.ButtonSecondary, tcell.ModNone)
	if m.ActiveOverlay() != "menu" {
		t.Fatalf("right-click on pane header should open context menu, got %q", m.ActiveOverlay())
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 3. Sidebar stacked mode shows Agents immediately, and tabs mode "Agents" tab lists Agent panes across workspaces.
	h.Draw()
	if !strings.Contains(h.ViewText(), "Dodo Agent") {
		t.Fatalf("expected stacked Agents sidebar section to list Dodo Agent")
	}
	m.sidebarLayout = sidebarLayoutTabs
	h.Draw()
	var agentsX, agentsY int
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "sidebar:mode:agents" {
			agentsX, agentsY = tgt.Rect.X+1, tgt.Rect.Y
			break
		}
	}
	h.SendMouse(agentsX, agentsY, tcell.ButtonPrimary, tcell.ModNone)
	h.Draw()
	if !strings.Contains(h.ViewText(), "Dodo Agent") {
		t.Fatalf("expected Agents sidebar view to list Dodo Agent")
	}

	// 4. ^B 0 focuses sidebar for keyboard navigation and Esc returns focus cleanly.
	sendPrefix(h, tcell.KeyRune, '0', tcell.ModNone)
	if !m.sidebarFocused {
		t.Fatal("expected ^B 0 to focus sidebar")
	}
	h.SendKey(tcell.KeyTab, 0, tcell.ModNone) // Agents -> Groups
	if m.sidebarMode != sidebarModeGroups {
		t.Fatalf("expected Tab in focused sidebar to switch Agents -> Groups mode")
	}
	h.SendKey(tcell.KeyTab, 0, tcell.ModNone) // Groups -> Spaces
	if m.sidebarMode != sidebarModeSpaces {
		t.Fatalf("expected second Tab in focused sidebar to cycle back to Spaces mode")
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if m.sidebarFocused {
		t.Fatal("expected Esc to return focus from sidebar")
	}

	// 5. Hover over TopBar button updates hoverHitID cleanly without crashing.
	h.Draw()
	var sbBtnX, sbBtnY int
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "topbar:sidebar" {
			sbBtnX, sbBtnY = tgt.Rect.X+1, tgt.Rect.Y
			break
		}
	}
	h.SendMouse(sbBtnX, sbBtnY, tcell.ButtonNone, tcell.ModNone)
	if m.hoverHitID != "topbar:sidebar" {
		t.Fatalf("hoverHitID = %q, want topbar:sidebar", m.hoverHitID)
	}
	// Clicking topbar:sidebar toggles sidebar closed.
	h.SendMouse(sbBtnX, sbBtnY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(sbBtnX, sbBtnY, tcell.ButtonNone, tcell.ModNone)
	if m.Store().SidebarOpen {
		t.Fatal("clicking ◧ should toggle sidebar closed")
	}
	_ = runtime.QuitMsg{}
	_ = appport.PaneInfo{}
}

func TestDividerDragNoRPCFloodAndNoSnapBack(t *testing.T) {
	fb := newFakeBackend()
	m, h, _ := newTestWorkbench(t, fb, nil)
	ctx := context.Background()
	h.Draw()

	divs := m.splitView.LastLayout().Dividers
	if len(divs) < 1 {
		t.Fatal("expected at least 1 divider")
	}
	vDiv := divs[0]
	h.SendMouse(vDiv.Rect.X, vDiv.Rect.Y+2, tcell.ButtonPrimary, tcell.ModNone)
	// Rapid 10-step drag motion must NOT flood SetSplitRatio RPCs mid-drag.
	for step := 1; step <= 10; step++ {
		h.SendMouse(vDiv.Rect.X+step, vDiv.Rect.Y+2, tcell.ButtonPrimary, tcell.ModNone)
	}
	h.DrainCmds(ctx)
	if len(fb.splitRatios) != 0 {
		t.Fatalf("expected 0 mid-drag SetSplitRatio RPCs, got %d", len(fb.splitRatios))
	}
	draggedRatio := m.splitView.Root.Ratio
	if draggedRatio <= 0.52 {
		t.Fatalf("expected live local ratio to move > 0.52 while dragging, got %v", draggedRatio)
	}

	// Releasing emits ONE final SetSplitRatio RPC and does NOT snap back on immediate View().
	h.SendMouse(vDiv.Rect.X+10, vDiv.Rect.Y+2, tcell.ButtonNone, tcell.ModNone)
	h.Draw()
	if m.splitView.Root.Ratio != draggedRatio {
		t.Fatalf("divider snapped back after release: got %v, want %v", m.splitView.Root.Ratio, draggedRatio)
	}
	h.DrainCmds(ctx)
	if len(fb.splitRatios) != 1 {
		t.Fatalf("expected exactly 1 final SetSplitRatio RPC on release, got %d", len(fb.splitRatios))
	}
}

func TestTabDragReorderWithoutCloseOrFreeze(t *testing.T) {
	fb := newFakeBackend()
	m, h, _ := newTestWorkbench(t, fb, nil)
	ctx := context.Background()
	h.Draw()

	rects := m.activeTabBar.ItemRects()
	if len(rects) < 2 {
		t.Fatalf("expected at least 2 tab rects, got %d", len(rects))
	}
	t0 := rects[0]
	t1 := rects[1]

	// Press tab 1 and drag rightward across tab 1's close icon and onto tab 2.
	h.SendMouse(t0.X+2, t0.Y, tcell.ButtonPrimary, tcell.ModNone)
	for x := t0.X + 3; x <= t1.X+t1.W/2; x++ {
		h.SendMouse(x, t0.Y, tcell.ButtonPrimary, tcell.ModNone)
		h.Draw()
	}
	if m.ActiveOverlay() != "" {
		t.Fatalf("dragging tab must not open rename modal or any overlay, got %q", m.ActiveOverlay())
	}
	if len(fb.closeTabs) != 0 {
		t.Fatalf("dragging tab over × must NEVER close tab, got %+v", fb.closeTabs)
	}
	// Release commits exactly ONE MoveTab RPC and keeps both tabs intact in reordered sequence.
	h.SendMouse(t1.X+t1.W/2, t0.Y, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	ws := m.Store().ActiveWorkspace()
	if len(ws.Tabs) != 2 || ws.Tabs[0].ID != 11 || ws.Tabs[1].ID != 10 {
		t.Fatalf("expected tabs reordered to [11, 10], got %+v", ws.Tabs)
	}
	if len(fb.movedTabs) != 1 || fb.movedTabs[0].TabID != 10 || fb.movedTabs[0].NewIndex != 1 {
		t.Fatalf("expected 1 MoveTab RPC (tab 10 -> index 1), got %+v", fb.movedTabs)
	}
}

func TestPaneZoomAndMouseUnzoomButtons(t *testing.T) {
	fb := newFakeBackend()
	m, h, _ := newTestWorkbench(t, fb, nil)
	ctx := context.Background()
	h.Draw()

	// 1. Click pane header zoom button [⤢] on pn_agent.
	var zoomX, zoomY int
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "pane:zoom:pn_agent" {
			zoomX, zoomY = tgt.Rect.X+1, tgt.Rect.Y
			break
		}
	}
	if zoomX == 0 {
		t.Fatal("expected pane:zoom:pn_agent hit target")
	}
	h.SendMouse(zoomX, zoomY, tcell.ButtonPrimary, tcell.ModNone)
	// Micro-drag while pressed must NOT double-toggle zoom!
	h.SendMouse(zoomX, zoomY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(zoomX, zoomY, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()

	if m.Store().EffectiveZoomPaneUID() != "pn_agent" {
		t.Fatalf("expected pn_agent zoomed, got %q", m.Store().EffectiveZoomPaneUID())
	}

	// 2. While zoomed, both TopBar [⤢] (topbar:unzoom) and bottom StatusBar "⤢ Zoomed" (status:unzoom) exist!
	var topUnzoomX, topUnzoomY int
	hasStatusUnzoom := false
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "topbar:unzoom" {
			topUnzoomX, topUnzoomY = tgt.Rect.X+1, tgt.Rect.Y
		}
		if tgt.ID == "status:unzoom" {
			hasStatusUnzoom = true
		}
	}
	if topUnzoomX == 0 || !hasStatusUnzoom {
		t.Fatalf("expected both topbar:unzoom (%d) and status:unzoom (%v) when zoomed", topUnzoomX, hasStatusUnzoom)
	}

	// 3. Clicking topbar:unzoom cleanly restores multi-pane split.
	h.SendMouse(topUnzoomX, topUnzoomY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(topUnzoomX, topUnzoomY, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()
	if m.Store().EffectiveZoomPaneUID() != "" {
		t.Fatalf("clicking topbar:unzoom should clear zoom, got %q", m.Store().EffectiveZoomPaneUID())
	}
	if len(m.splitView.LastLayout().Dividers) == 0 {
		t.Fatal("expected multi-pane dividers restored after unzoom")
	}
}

func TestMinimalBottomBarAndBottomToastNotifications(t *testing.T) {
	fb := newFakeBackend()
	m, h, _ := newTestWorkbench(t, fb, nil)
	h.Draw()

	botRow := h.RowText(m.statusBarRect.Y)
	if !strings.Contains(botRow, "Menu ▴") || !strings.Contains(botRow, "feat/u2") {
		t.Fatalf("expected Menu ▴ and branch in bottom row, got %q", botRow)
	}
	for _, noisy := range []string{"Palette", "Help", "Split Right"} {
		if strings.Contains(botRow, noisy) {
			t.Fatalf("bottom bar at rest should not show distracting %q: %q", noisy, botRow)
		}
	}

	// Pushing a toast renders it in the bottom StatusBar row, NOT as a floating top-right box.
	// Keep the test clock fixed while rendering the short-lived toast.
	now := time.Now()
	m.nowFn = func() time.Time { return now }
	m.pushToast(kit.ToastSuccess, "", "Saved cleanly")
	h.Draw()
	if !strings.Contains(h.RowText(m.statusBarRect.Y), "Saved cleanly") {
		t.Fatalf("expected toast message in bottom StatusBar row, got %q", h.RowText(m.statusBarRect.Y))
	}
	if strings.Contains(h.RowText(2), "Saved cleanly") || strings.Contains(h.RowText(3), "Saved cleanly") {
		t.Fatal("toast must not float at the top-right of the body")
	}
}

func TestAppShellReviewRegressions(t *testing.T) {
	// 1. defaultTitleForKind must not panic on empty or non-ASCII kind.
	if got := defaultTitleForKind(""); got != "Pane" {
		t.Fatalf("defaultTitleForKind(\"\") = %q, want Pane", got)
	}
	if got := defaultTitleForKind("自定义"); got == "" {
		t.Fatal("defaultTitleForKind non-ASCII returned empty")
	}

	// 2. Cross-workspace focus & tab switch when both workspaces share Tab.ID == 1.
	fb := newFakeBackend()
	fb.snap = appport.WorkspaceSnapshot{
		Version:           1,
		ActiveWorkspaceID: 1,
		ActivePaneUID:     "pn-w1",
		Workspaces: []appport.WorkspaceInfo{
			{
				ID: 1, Ref: "w1", Title: "WS1", Active: true, ActiveTabID: 1, ActivePaneID: 1,
				Tabs: []appport.TabInfo{
					{ID: 1, WorkspaceID: 1, Index: 1, Ref: "w1:t1", Title: "T1", Active: true, ActivePaneID: 1,
						Layout: &appport.LayoutNodeSpec{PaneID: 1, PaneUID: "pn-w1"}},
				},
			},
			{
				ID: 2, Ref: "w2", Title: "WS2", Active: false, ActiveTabID: 1, ActivePaneID: 2,
				Tabs: []appport.TabInfo{
					{ID: 1, WorkspaceID: 2, Index: 1, Ref: "w2:t1", Title: "T1-W2", Active: true, ActivePaneID: 2,
						Layout: &appport.LayoutNodeSpec{PaneID: 2, PaneUID: "pn-w2"}},
				},
			},
		},
		Panes: []appport.PaneInfo{
			{WorkspaceID: 1, TabID: 1, PaneID: 1, UID: "pn-w1", Kind: "terminal", Title: "Term1"},
			{WorkspaceID: 2, TabID: 1, PaneID: 2, UID: "pn-w2", Kind: "terminal", Title: "Term2"},
		},
	}
	m, h, _ := newTestWorkbench(t, fb, nil)
	ctx := context.Background()
	h.Draw()

	// Cross-workspace focusPaneByUID must update splitView.Root to WS2's pane 2.
	m.focusPaneByUID("pn-w2")
	if m.Store().FocusedWorkspaceID != 2 || m.splitView.Root == nil || m.splitView.Root.PaneID != 2 {
		t.Fatalf("cross-workspace focus left stale split tree: ws=%d root=%+v", m.Store().FocusedWorkspaceID, m.splitView.Root)
	}

	// switchToTab back to WS1's Tab 1 must switch to WS1 (not stay on WS2's Tab 1).
	ws1 := fb.snap.Workspaces[0]
	m.switchToTab(&ws1, ws1.Tabs[0])
	if m.Store().FocusedWorkspaceID != 1 || m.splitView.Root == nil || m.splitView.Root.PaneID != 1 {
		t.Fatalf("cross-workspace switchToTab targeted wrong workspace: ws=%d root=%+v", m.Store().FocusedWorkspaceID, m.splitView.Root)
	}

	// 3. Double-clicking already-active TopBar tab opens promptRenameTab.
	h.Draw()
	var tabX, tabY int
	for _, tgt := range h.HitMap().Targets() {
		if tgt.Kind == render.HitTab && strings.HasPrefix(tgt.ID, "tab:") {
			tabX, tabY = tgt.Rect.X+1, tgt.Rect.Y
			break
		}
	}
	if tabX == 0 && tabY == 0 {
		t.Fatal("expected active tab hit target")
	}
	h.SendMouse(tabX, tabY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(tabX, tabY, tcell.ButtonNone, tcell.ModNone)
	h.SendMouse(tabX, tabY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(tabX, tabY, tcell.ButtonNone, tcell.ModNone)
	if m.ActiveOverlay() != "prompt" || m.promptKind != promptRenameTab {
		t.Fatalf("double-clicking active tab should open rename prompt, got overlay=%q kind=%v", m.ActiveOverlay(), m.promptKind)
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 4. SyncInput broadcasts keys to all visible tiled terminal panes and shows SYNC pill.
	fb2 := newFakeBackend()
	fb2.snap = appport.WorkspaceSnapshot{
		Version:           1,
		ActiveWorkspaceID: 1,
		ActivePaneUID:     "pn-t1",
		Workspaces: []appport.WorkspaceInfo{
			{
				ID: 1, Ref: "w1", Title: "WS1", Active: true, ActiveTabID: 1, ActivePaneID: 1,
				Tabs: []appport.TabInfo{
					{
						ID: 1, WorkspaceID: 1, Index: 1, Ref: "w1:t1", Title: "T1", Active: true, SyncInput: true, ActivePaneID: 1,
						Layout: &appport.LayoutNodeSpec{
							Axis: "horizontal", Ratio: 0.5,
							Left:  &appport.LayoutNodeSpec{PaneID: 1, PaneUID: "pn-t1"},
							Right: &appport.LayoutNodeSpec{PaneID: 2, PaneUID: "pn-t2"},
						},
					},
				},
			},
		},
		Panes: []appport.PaneInfo{
			{WorkspaceID: 1, TabID: 1, PaneID: 1, UID: "pn-t1", Kind: "terminal", Title: "T1"},
			{WorkspaceID: 1, TabID: 1, PaneID: 2, UID: "pn-t2", Kind: "terminal", Title: "T2"},
		},
	}
	m2, h2, panes2 := newTestWorkbench(t, fb2, nil)
	h2.Draw()
	if !strings.Contains(h2.RowText(m2.statusBarRect.Y), "SYNC") {
		t.Fatalf("expected SYNC indicator in StatusBar when tab.SyncInput=true, got %q", h2.RowText(m2.statusBarRect.Y))
	}
	h2.SendKey(tcell.KeyRune, 'x', tcell.ModNone)
	h2.DrainCmds(ctx)
	if len(panes2["pn-t1"].keys) == 0 || len(panes2["pn-t2"].keys) == 0 {
		t.Fatalf("expected SyncInput key broadcast to both terminals, got t1=%v t2=%v", panes2["pn-t1"].keys, panes2["pn-t2"].keys)
	}
}

func TestHeaderPolishIdleLightCleanTitlesAndQuietControls(t *testing.T) {
	fb := newFakeBackend()
	fb.snap = appport.WorkspaceSnapshot{
		Version:           1,
		ActiveWorkspaceID: 1,
		ActivePaneUID:     "pn_term",
		Workspaces: []appport.WorkspaceInfo{
			{
				ID: 1, Ref: "w1", Title: "main", Active: true, ActiveTabID: 10, ActivePaneID: 3, ActivePaneUID: "pn_term",
				Tabs: []appport.TabInfo{
					{
						ID: 10, WorkspaceID: 1, Index: 1, Ref: "w1:t1", Title: "dodo", Active: true, ActivePaneID: 3, PaneCount: 2,
						Layout: &appport.LayoutNodeSpec{
							Axis: "horizontal", Ratio: 0.5,
							Left:  &appport.LayoutNodeSpec{PaneID: 1, PaneUID: "pn_agent"},
							Right: &appport.LayoutNodeSpec{PaneID: 3, PaneUID: "pn_term"},
						},
					},
					{
						ID: 11, WorkspaceID: 1, Index: 2, Ref: "w1:t2", Title: "Term", ActivePaneID: 4, PaneCount: 1,
						Layout: &appport.LayoutNodeSpec{PaneID: 4, PaneUID: "pn_term2"},
					},
				},
			},
		},
		Panes: []appport.PaneInfo{
			{WorkspaceID: 1, TabID: 10, PaneID: 1, Ref: "w1:t1:p1", UID: "pn_agent", Kind: "agent", Title: "dodo", AgentState: "idle"},
			{
				WorkspaceID: 1, TabID: 10, PaneID: 3, Ref: "w1:t1:p3", UID: "pn_term", Kind: "terminal",
				Title: "Term w1:t1:p3", Foreground: "/bin/zsh",
				TermTabs: []appport.TerminalTabInfo{{ID: 1, Index: 0, Title: "zsh", Active: true}},
			},
			{WorkspaceID: 1, TabID: 11, PaneID: 4, Ref: "w1:t2:p4", UID: "pn_term2", Kind: "terminal", Title: "Term w1:t2:p4"},
		},
	}

	ip := &integratedPorts{
		agentSnap: appport.AgentTranscriptSnapshot{
			PaneUID:  "pn_agent",
			Revision: 1,
			AgentID:  "dodo",
			State:    "idle",
		},
		termTabs: []appport.TerminalTabInfo{{ID: 1, Index: 0, Title: "zsh", Active: true}},
	}
	client := fb.client()
	client.Agent = ip
	client.Terminal = ip
	client.TerminalStream = ip

	m := New(Options{
		Client:      client,
		PaneFactory: DefaultPaneFactory(),
		ThemeName:   "dark",
	})
	m.store.SetSidebarWidth(18) // Narrow sidebar collapses mode tabs into a dropdown cleanly.
	h := runtime.NewTestHarness(m, 120, 28)
	ctx := context.Background()
	for range 3 {
		h.DrainCmds(ctx)
	}
	h.Send(store.ReconnectStateMsg{State: store.ConnConnected})
	h.Draw()

	topRow := h.RowText(0)
	if strings.Contains(topRow, "connected") {
		t.Fatalf("healthy TopBar must not show redundant 'connected' label: %q", topRow)
	}
	if strings.Contains(topRow, "☾") {
		t.Fatalf("TopBar must not display theme icon: %q", topRow)
	}

	hdrRow := h.RowText(1)
	bodyFirstRow := h.RowText(2)
	view := h.ViewText()

	// 1. Stacked sidebar renders clean section header ("Spaces" + "+"); tabs layout collapses narrow tabs into "Spaces ▾".
	if !strings.Contains(hdrRow, "Spaces") || !strings.Contains(hdrRow, "+") {
		t.Fatalf("stacked narrow sidebar header should show Spaces + '+': %q", hdrRow)
	}
	m.sidebarLayout = sidebarLayoutTabs
	h.Draw()
	if !strings.Contains(h.RowText(1), "Spaces ▾") {
		t.Fatalf("narrow tabbed sidebar header should collapse mode tabs into 'Spaces ▾' dropdown: %q", h.RowText(1))
	}
	m.sidebarLayout = sidebarLayoutStacked
	h.Draw()

	// 2. Agent pane uses green indicator light "● dodo" with NO "idle" text and NO duplicate inner header row.
	if !strings.Contains(hdrRow, "● dodo") {
		t.Fatalf("expected agent header to show status light '● dodo', got %q", hdrRow)
	}
	if strings.Contains(view, "idle") {
		t.Fatalf("view should replace 'idle' text with status light:\n%s", view)
	}
	if strings.Contains(bodyFirstRow, "●") {
		t.Fatalf("multi-pane agent must not render a duplicate second header row: %q", bodyFirstRow)
	}

	// 3. Terminal pane replaces raw "Term w1:t1:p3" with clean "zsh" in both header and sidebar.
	if strings.Contains(view, "w1:t1:p3") || strings.Contains(view, "Term w1") {
		t.Fatalf("UI should never expose raw internal mux ref 'Term w1:t1:p3':\n%s", view)
	}
	if !strings.Contains(hdrRow, "▸ zsh") {
		t.Fatalf("expected clean terminal pane header '▸ zsh', got %q", hdrRow)
	}

	// 4. Unfocused agent pane hides action buttons at rest; focused terminal pane shows compact icons.
	hasHit := func(id string) bool {
		for _, tgt := range h.HitMap().Targets() {
			if tgt.ID == id {
				return true
			}
		}
		return false
	}
	if hasHit("pane:close:pn_agent") || hasHit("pane:zoom:pn_agent") || hasHit("pane:split_v:pn_agent") {
		t.Fatal("unfocused pane should hide action buttons until hovered")
	}
	if !hasHit("pane:close:pn_term") || !hasHit("pane:zoom:pn_term") || !hasHit("pane:split_v:pn_term") || !hasHit("pane:split_h:pn_term") {
		t.Fatal("focused pane should expose compact action buttons")
	}

	// 5. Hovering the unfocused agent pane header reveals its action buttons cleanly.
	var agentHdr render.HitTarget
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "pane:header:pn_agent" {
			agentHdr = tgt
			break
		}
	}
	if agentHdr.Rect.W == 0 {
		t.Fatal("expected pane:header:pn_agent hit target")
	}
	h.SendMouse(agentHdr.Rect.X+2, agentHdr.Rect.Y, tcell.ButtonNone, tcell.ModNone)
	h.Draw()
	if !hasHit("pane:close:pn_agent") || !hasHit("pane:zoom:pn_agent") {
		t.Fatal("hovering unfocused pane header should reveal its action buttons")
	}

	// 6. Fallback title when terminal has no shell/tab/foreground name is concise "Term" (never "Term w1:t2:p4").
	if got := displayPaneTitle(fb.snap.Panes[2], nil); got != "Term" {
		t.Fatalf("displayPaneTitle(Term w1:t2:p4) = %q, want Term", got)
	}
}

func TestMultiPaneFocusHighlightAndRoundedBorders(t *testing.T) {
	fb := newFakeBackend()
	m, h, _ := newTestWorkbench(t, fb, nil)
	h.Draw()

	// Tab 1 has 3 panes: Left (pn_agent=1) | TopRight (pn_term=2) / BottomRight (pn_files=3).
	sl := m.splitView.LastLayout()
	leftR := sl.Leaves[1]
	topRightR := sl.Leaves[2]
	botRightR := sl.Leaves[3]
	if leftR.Y != 1 || topRightR.Y != 1 {
		t.Fatalf("expected top panes directly below 1-row TopBar (Y=1), got left=%+v topRight=%+v", leftR, topRightR)
	}
	if topRightR.Y+topRightR.H != botRightR.Y {
		t.Fatalf("expected vertical split to share lower pane header without a duplicate divider row: top=%+v bot=%+v", topRightR, botRightR)
	}

	cellAt := func(x, y int) (rune, tcell.Color) {
		c, ok := h.Surface().CellAt(x, y)
		if !ok {
			return 0, tcell.ColorDefault
		}
		return c.Main, c.Style.GetForeground()
	}
	focusFG := m.Theme().BorderFocused

	// 1. Left pane (pn_agent) focused with sidebar open:
	//    ╭ on sidebar edge (leftR.X-1, 1), ╮ on middle vertical divider (leftR.X+leftR.W, 1),
	//    vertical borders highlighted in BorderFocused.
	m.focusPaneByUID("pn_agent")
	h.Draw()
	if ch, fg := cellAt(leftR.X-1, leftR.Y); ch != '╭' || fg != focusFG {
		t.Fatalf("left focused TL = (%q, %v), want ('╭', %v)", ch, fg, focusFG)
	}
	if ch, fg := cellAt(leftR.X+leftR.W, leftR.Y); ch != '╮' || fg != focusFG {
		t.Fatalf("left focused TR = (%q, %v), want ('╮', %v)", ch, fg, focusFG)
	}
	if ch, fg := cellAt(leftR.X+leftR.W, leftR.Y+leftR.H-1); ch != '│' || fg != focusFG {
		t.Fatalf("left focused bottom-right edge = (%q, %v), want ('│', %v)", ch, fg, focusFG)
	}

	// 2. Top-right pane (pn_term) focused:
	//    ╭ at (topRightR.X-1, 1), ╮ at right edge, ╰ and ╯ on shared bottom divider row (botRightR.Y).
	m.focusPaneByUID("pn_term")
	h.Draw()
	if ch, fg := cellAt(topRightR.X-1, topRightR.Y); ch != '╭' || fg != focusFG {
		t.Fatalf("topRight focused TL = (%q, %v), want ('╭', %v)", ch, fg, focusFG)
	}
	if ch, fg := cellAt(topRightR.X+topRightR.W-1, topRightR.Y); ch != '╮' || fg != focusFG {
		t.Fatalf("topRight focused TR = (%q, %v), want ('╮', %v)", ch, fg, focusFG)
	}
	if ch, fg := cellAt(topRightR.X-1, botRightR.Y); ch != '╰' || fg != focusFG {
		t.Fatalf("topRight focused BL = (%q, %v), want ('╰', %v)", ch, fg, focusFG)
	}
	if ch, fg := cellAt(topRightR.X+topRightR.W-1, botRightR.Y); ch != '╯' || fg != focusFG {
		t.Fatalf("topRight focused BR = (%q, %v), want ('╯', %v)", ch, fg, focusFG)
	}
	// Shared bottom row keeps lower pane's title intact while highlighting border segments.
	if !strings.Contains(h.RowText(botRightR.Y), "Files") {
		t.Fatalf("topRight focus outline must preserve lower pane title on row %d: %q", botRightR.Y, h.RowText(botRightR.Y))
	}

	// 3. Bottom-right pane (pn_files) focused:
	//    ╭ and ╮ on botRightR.Y, highlighted left edge down to bottom.
	m.focusPaneByUID("pn_files")
	h.Draw()
	if ch, fg := cellAt(botRightR.X-1, botRightR.Y); ch != '╭' || fg != focusFG {
		t.Fatalf("botRight focused TL = (%q, %v), want ('╭', %v)", ch, fg, focusFG)
	}
	if ch, fg := cellAt(botRightR.X+botRightR.W-1, botRightR.Y); ch != '╮' || fg != focusFG {
		t.Fatalf("botRight focused TR = (%q, %v), want ('╮', %v)", ch, fg, focusFG)
	}
	if ch, fg := cellAt(botRightR.X-1, botRightR.Y+botRightR.H-1); ch != '│' || fg != focusFG {
		t.Fatalf("botRight focused left edge = (%q, %v), want ('│', %v)", ch, fg, focusFG)
	}

	// 4. ASCII mode renders '+' corners and '|'/'-' borders cleanly.
	m.opts.ASCII = true
	m.splitView.ASCII = true
	h.Draw()
	if ch, fg := cellAt(botRightR.X-1, botRightR.Y); ch != '+' || fg != focusFG {
		t.Fatalf("ASCII botRight focused TL = (%q, %v), want ('+', %v)", ch, fg, focusFG)
	}
}

func TestTopBarTabAlignmentAndCollapsedSidebarChrome(t *testing.T) {
	t.Setenv("NO_COLOR", "")
	fb := newFakeBackend()
	m, h, _ := newTestWorkbench(t, fb, nil)
	h.Draw()

	// 1. Sidebar open: first tab aligns directly over sidebarEdgeRect.X (the vertical border column).
	if m.sidebarRect.W <= 0 {
		t.Fatal("expected sidebar open by default")
	}
	tabRects := m.activeTabBar.ItemRects()
	if len(tabRects) == 0 {
		t.Fatal("expected rendered TopBar tabs")
	}
	if tabRects[0].X != m.sidebarEdgeRect.X {
		t.Fatalf("first tab X=%d, want sidebar border X=%d", tabRects[0].X, m.sidebarEdgeRect.X)
	}
	if edgeCell, ok := h.Surface().CellAt(m.sidebarEdgeRect.X, 0); !ok || edgeCell.Main != '▐' {
		t.Fatalf("first tab leading cell at sidebar border = %q, want right half-block '▐' aligned with vertical divider center", edgeCell.Main)
	}
	openTopRow := h.RowText(0)
	if !strings.Contains(openTopRow, "main-app") {
		t.Fatalf("expected active project name when sidebar is open, got %q", openTopRow)
	}
	if strings.Contains(openTopRow, "DODO") {
		t.Fatalf("open TopBar should show project name cleanly without redundant DODO prefix, got %q", openTopRow)
	}

	// 2. Sidebar collapsed: hide project name, leaving only the expand toggle before the tabs.
	m.store.ToggleSidebar()
	h.Draw()
	if m.sidebarRect.W != 0 {
		t.Fatalf("expected sidebar collapsed, got W=%d", m.sidebarRect.W)
	}
	closedTopRow := h.RowText(0)
	if strings.Contains(closedTopRow, "DODO") || strings.Contains(closedTopRow, "main-app") {
		t.Fatalf("collapsed TopBar must hide DODO and workspace name, got %q", closedTopRow)
	}
	if !strings.Contains(closedTopRow, "◧") {
		t.Fatalf("collapsed TopBar must keep sidebar expand toggle ◧, got %q", closedTopRow)
	}
	closedTabs := m.activeTabBar.ItemRects()
	if len(closedTabs) == 0 || closedTabs[0].X != 4 {
		t.Fatalf("collapsed first tab should sit directly after expand button (X=4), got %+v", closedTabs)
	}
}

func TestSidebarCollapseHidesBottomMenuAndBranchAndReclaimsHeight(t *testing.T) {
	fb := newFakeBackend()
	m, h, recs := newTestWorkbench(t, fb, nil)
	ctx := context.Background()
	h.Draw()

	// 1. Expanded state: persistent StatusBar shows Menu ▴ and git branch.
	if !m.Store().SidebarOpen || m.statusBarRect.H != 1 {
		t.Fatalf("expected expanded sidebar with 1-row StatusBar, open=%v statusBar=%+v", m.Store().SidebarOpen, m.statusBarRect)
	}
	openMainH := m.mainRect.H
	openBotRow := h.RowText(m.statusBarRect.Y)
	if !strings.Contains(openBotRow, "Menu ▴") || !strings.Contains(openBotRow, "feat/u2") {
		t.Fatalf("expected Menu ▴ and branch in expanded bottom bar, got %q", openBotRow)
	}
	hasHit := func(id string) bool {
		for _, tgt := range h.HitMap().Targets() {
			if tgt.ID == id {
				return true
			}
		}
		return false
	}
	if !hasHit("status:menu") || !hasHit("status:branch") {
		t.Fatal("expected status:menu and status:branch hit targets when sidebar is expanded")
	}

	// Find top-left collapse button (◧).
	var sbBtnX, sbBtnY int
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "topbar:sidebar" {
			sbBtnX, sbBtnY = tgt.Rect.X+1, tgt.Rect.Y
			break
		}
	}
	if sbBtnX == 0 && sbBtnY == 0 {
		t.Fatal("expected topbar:sidebar hit target")
	}

	// 2. Click top-left ◧: collapses sidebar AND bottom Menu ▴ / branch, reclaiming 1 row for mainRect.
	openAgentH := m.paneSizes["pn_agent"][1]
	prevResizeCount := len(recs["pn_agent"].resizes)
	h.SendMouse(sbBtnX, sbBtnY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(sbBtnX, sbBtnY, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()

	if m.Store().SidebarOpen {
		t.Fatal("clicking topbar:sidebar should collapse sidebar")
	}
	if m.sidebarRect.W != 0 {
		t.Fatalf("expected sidebarRect.W == 0 when collapsed, got %d", m.sidebarRect.W)
	}
	if m.statusBarRect.H != 0 {
		t.Fatalf("expected persistent statusBarRect.H == 0 when collapsed, got %+v", m.statusBarRect)
	}
	if m.mainRect.H != openMainH+1 {
		t.Fatalf("expected mainRect.H to reclaim bottom row (%d), got %d", openMainH+1, m.mainRect.H)
	}
	if len(recs["pn_agent"].resizes) <= prevResizeCount {
		t.Fatal("expected active pane to receive ResizeMsg after sidebar/status bar collapse")
	}
	if gotH := recs["pn_agent"].resizes[len(recs["pn_agent"].resizes)-1][1]; gotH != openAgentH+1 {
		t.Fatalf("expected active pane ResizeMsg height=%d, got %d", openAgentH+1, gotH)
	}
	collapsedView := h.ViewText()
	if strings.Contains(collapsedView, "Menu ▴") || strings.Contains(collapsedView, "⎇ feat/u2") {
		t.Fatalf("collapsed view must hide bottom Menu ▴ and git branch:\n%s", collapsedView)
	}
	if hasHit("status:menu") || hasHit("status:branch") {
		t.Fatal("collapsed HitMap must not expose status:menu or status:branch")
	}

	// 3. Collapsed transient overlay: Ctrl+B shows prefix hints without Menu ▴ / branch and without resizing panes.
	resizesBeforeTransient := len(recs["pn_agent"].resizes)
	h.SendKey(tcell.KeyCtrlB, 0, tcell.ModCtrl)
	h.Draw()
	surfW, surfH := h.Surface().Size()
	botY := surfH - 1
	prefixRow := h.RowText(botY)
	if !strings.Contains(prefixRow, "^B PREFIX") {
		t.Fatalf("expected transient ^B PREFIX overlay when collapsed, got %q", prefixRow)
	}
	if strings.Contains(prefixRow, "Menu ▴") || strings.Contains(prefixRow, "feat/u2") {
		t.Fatalf("transient prefix overlay must not show Menu ▴ or branch, got %q", prefixRow)
	}
	if m.mainRect.H != openMainH+1 || m.statusBarRect.H != 0 || len(recs["pn_agent"].resizes) != resizesBeforeTransient {
		t.Fatalf("transient overlay must not shrink mainRect or resize panes: mainH=%d want=%d statusBar=%+v resizes=%d/%d",
			m.mainRect.H, openMainH+1, m.statusBarRect, len(recs["pn_agent"].resizes), resizesBeforeTransient)
	}
	// Esc cancels prefix cleanly without spawning a toast; bottom row returns immediately to pane content.
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	h.Draw()
	if strings.Contains(h.RowText(botY), "^B PREFIX") || strings.Contains(h.RowText(botY), "Menu ▴") {
		t.Fatalf("expected bottom row to return to pane content after prefix dismissed, got %q", h.RowText(botY))
	}

	// 4. Collapsed transient toast: shields left/right/middle clicks and wheel on row H-1,
	// beats pane-local overlays, stays clickable, and disappears cleanly upon expiry.
	now := time.Now()
	m.nowFn = func() time.Time { return now }
	m.pushToast(kit.ToastSuccess, "", "Saved cleanly")
	h.Draw()
	toastRow := h.RowText(botY)
	if !strings.Contains(toastRow, "Saved cleanly") {
		t.Fatalf("expected transient toast in collapsed bottom overlay, got %q", toastRow)
	}
	if strings.Contains(toastRow, "Menu ▴") || strings.Contains(toastRow, "feat/u2") {
		t.Fatalf("transient toast overlay must not show Menu ▴ or branch, got %q", toastRow)
	}
	var toastHit render.HitTarget
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "status:toast" {
			toastHit = tgt
			break
		}
	}
	if toastHit.Rect.W == 0 || toastHit.ZIndex < 140 {
		t.Fatalf("expected status:toast hit target with ZIndex>=140 above pane-local overlays, got %+v", toastHit)
	}
	// Right-click, middle-click, and wheel over transient bar (both pill and blank bg) must NOT bleed into underlying panes.
	bgX := m.paneRects["pn_agent"].X + m.paneRects["pn_agent"].W - 2
	if bgX <= toastHit.Rect.X+toastHit.Rect.W {
		bgX = m.mainRect.X + m.mainRect.W - 2
	}
	miceBeforeShield := recs["pn_agent"].mice + recs["pn_term"].mice + recs["pn_files"].mice
	for _, bx := range []int{toastHit.Rect.X + 1, bgX} {
		h.SendMouse(bx, botY, tcell.ButtonSecondary, tcell.ModNone)
		h.SendMouse(bx, botY, tcell.ButtonNone, tcell.ModNone)
		h.SendMouse(bx, botY, tcell.ButtonMiddle, tcell.ModNone)
		h.SendMouse(bx, botY, tcell.ButtonNone, tcell.ModNone)
		h.SendMouse(bx, botY, tcell.WheelDown, tcell.ModNone)
		h.SendMouse(bx, botY, tcell.WheelUp, tcell.ModNone)
	}
	// Primary click on blank bg area must also be shielded from reaching the pane underneath.
	h.SendMouse(bgX, botY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(bgX, botY, tcell.ButtonNone, tcell.ModNone)
	if got := recs["pn_agent"].mice + recs["pn_term"].mice + recs["pn_files"].mice; got != miceBeforeShield {
		t.Fatalf("expected transient bottom bar to shield all clicks/wheels from underlying panes, mice %d -> %d", miceBeforeShield, got)
	}
	// Primary click on status:toast opens Notification History modal, and shell modal suppresses transient hits.
	h.SendMouse(toastHit.Rect.X+1, toastHit.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(toastHit.Rect.X+1, toastHit.Rect.Y, tcell.ButtonNone, tcell.ModNone)
	if m.ActiveOverlay() != "ops" || m.ops.kind != opsToasts {
		t.Fatalf("clicking transient status:toast should open Notification History, got overlay=%q kind=%v", m.ActiveOverlay(), m.ops.kind)
	}
	h.Draw()
	if hasHit("status:bar_bg") || hasHit("status:toast") {
		t.Fatal("open shell modal must not be shadowed by transient bottom hit targets")
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	// Toast expiry clears the transient overlay automatically so row H-1 is live pane space again.
	now = now.Add(10 * time.Second)
	h.Send(toastExpireMsg{Now: now})
	h.Draw()
	if strings.Contains(h.RowText(botY), "Saved cleanly") || hasHit("status:bar_bg") {
		t.Fatalf("expected expired toast overlay to clear cleanly, botRow=%q", h.RowText(botY))
	}
	agentBotX := m.paneRects["pn_agent"].X + 1
	agentMiceBefore := recs["pn_agent"].mice
	h.SendMouse(agentBotX, botY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(agentBotX, botY, tcell.ButtonNone, tcell.ModNone)
	if recs["pn_agent"].mice <= agentMiceBefore {
		t.Fatal("expected row H-1 click to reach underlying pane once transient overlay expires")
	}

	// 5. Indefinite mode pills (LOCKED / SYNC / Config error / Return) move to TopBar when collapsed
	// so they never obscure bottom-row terminal/agent input.
	m.themeState.configErr = "bad config"
	m.termLocked = true // inactive while pn_agent is focused
	h.Draw()
	topCollapsed := h.RowText(0)
	if !strings.Contains(topCollapsed, "Config error") {
		t.Fatalf("expected Config error pill in TopBar when collapsed, got %q", topCollapsed)
	}
	if strings.Contains(topCollapsed, "LOCKED") {
		t.Fatalf("LOCKED pill must stay hidden when focused pane is not a terminal, got %q", topCollapsed)
	}
	if strings.Contains(h.RowText(botY), "Config error") || strings.Contains(h.RowText(botY), "LOCKED") {
		t.Fatalf("indefinite mode pills must not paint over bottom input row when collapsed: %q", h.RowText(botY))
	}
	// Focusing pn_term activates LOCKED in TopBar (still keeping bottom row clear).
	m.store.FocusedPaneUID = "pn_term"
	h.Draw()
	if !strings.Contains(h.RowText(0), "LOCKED") {
		t.Fatalf("expected active terminal LOCKED pill in TopBar when collapsed, got %q", h.RowText(0))
	}
	if strings.Contains(h.RowText(botY), "LOCKED") {
		t.Fatalf("LOCKED pill must not obscure terminal bottom row when collapsed, got %q", h.RowText(botY))
	}
	// Clicking TopBar status:lock unlocks cleanly.
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "status:lock" {
			h.SendMouse(tgt.Rect.X+1, tgt.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
			h.SendMouse(tgt.Rect.X+1, tgt.Rect.Y, tcell.ButtonNone, tcell.ModNone)
			break
		}
	}
	if m.termLocked {
		t.Fatal("clicking TopBar status:lock pill should unlock terminal")
	}
	m.themeState.configErr = ""
	m.store.FocusedPaneUID = "pn_agent"

	// 6. Zen Mode toggle ON then fast OFF while collapsed keeps bottom bar collapsed and dismisses stale Zen toast.
	sendPrefix(h, tcell.KeyRune, 'Z', tcell.ModShift)
	h.Draw()
	if !m.ops.zenMode || m.topBarRect.H != 0 || m.statusBarRect.H != 0 {
		t.Fatalf("expected Zen Mode active: zen=%v top=%+v status=%+v", m.ops.zenMode, m.topBarRect, m.statusBarRect)
	}
	sendPrefix(h, tcell.KeyRune, 'Z', tcell.ModShift)
	h.Draw()
	if m.ops.zenMode || m.Store().SidebarOpen || m.statusBarRect.H != 0 || strings.Contains(h.RowText(botY), "Zen Mode") {
		t.Fatalf("exiting Zen Mode while collapsed should keep bottom bar collapsed without stale toast, bot=%q", h.RowText(botY))
	}

	// 7. Click top-left ◧ again: restores sidebar AND bottom Menu ▴ / branch.
	h.Draw()
	h.SendMouse(sbBtnX, sbBtnY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(sbBtnX, sbBtnY, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()
	if !m.Store().SidebarOpen || m.statusBarRect.H != 1 || m.mainRect.H != openMainH {
		t.Fatalf("expected sidebar and StatusBar restored on second click: open=%v statusBar=%+v mainH=%d want=%d",
			m.Store().SidebarOpen, m.statusBarRect, m.mainRect.H, openMainH)
	}
	reopenedBot := h.RowText(m.statusBarRect.Y)
	if !strings.Contains(reopenedBot, "Menu ▴") || !strings.Contains(reopenedBot, "feat/u2") {
		t.Fatalf("expected Menu ▴ and branch restored in bottom bar, got %q", reopenedBot)
	}
	if !hasHit("status:menu") || !hasHit("status:branch") {
		t.Fatal("expected status:menu and status:branch hit targets restored")
	}

	// 8. Sidebar right-edge drag collapse WITH mid-drag Draw still delivers ResizeMsg on release.
	edgeX := m.sidebarEdgeRect.X
	edgeY := m.sidebarEdgeRect.Y + 2
	resizesBeforeDrag := len(recs["pn_agent"].resizes)
	h.SendMouse(edgeX, edgeY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(8, edgeY, tcell.ButtonPrimary, tcell.ModNone) // crosses x<=10 -> SidebarOpen=false
	h.Draw()                                                  // overwrites m.paneSizes mid-drag
	h.SendMouse(8, edgeY, tcell.ButtonNone, tcell.ModNone)    // release must still force-notify ResizeMsg
	h.DrainCmds(ctx)
	if m.Store().SidebarOpen {
		t.Fatal("expected sidebar edge drag to x<=10 to collapse sidebar")
	}
	if len(recs["pn_agent"].resizes) <= resizesBeforeDrag {
		t.Fatal("expected sidebar edge drag release to deliver ResizeMsg even after mid-drag View()")
	}
	if gotH := recs["pn_agent"].resizes[len(recs["pn_agent"].resizes)-1][1]; gotH != openAgentH+1 {
		t.Fatalf("expected edge-drag collapsed pane ResizeMsg height=%d, got %d", openAgentH+1, gotH)
	}

	// 9. Resizing terminal to H==2 while collapsed computes bodyRect.H==1 (not raw H==2).
	resizesBeforeTiny := len(recs["pn_agent"].resizes)
	h.Resize(surfW, 2)
	h.Send(runtime.ResizeMsg{Width: surfW, Height: 2})
	if len(recs["pn_agent"].resizes) <= resizesBeforeTiny {
		t.Fatal("expected collapsed H==2 ResizeMsg to route through syncPaneGeometries")
	}
	if gotH := recs["pn_agent"].resizes[len(recs["pn_agent"].resizes)-1][1]; gotH != 1 {
		t.Fatalf("expected collapsed H==2 pane ResizeMsg height=1, got %d", gotH)
	}
	h.Draw()
	if m.mainRect.H != 1 {
		t.Fatalf("expected collapsed H==2 terminal to yield mainRect.H==1, got %+v", m.mainRect)
	}
	h.Resize(surfW, surfH)
	h.Send(runtime.ResizeMsg{Width: surfW, Height: surfH})
	h.Draw()

	// 10. Keyboard shortcut ^B e stays in sync with topbar:sidebar click.
	sendPrefix(h, tcell.KeyRune, 'e', tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()
	if !m.Store().SidebarOpen || m.statusBarRect.H != 1 || m.mainRect.H != openMainH {
		t.Fatalf("expected ^B e to restore both sidebar and bottom bar: open=%v statusBar=%+v mainH=%d",
			m.Store().SidebarOpen, m.statusBarRect, m.mainRect.H)
	}
	sendPrefix(h, tcell.KeyRune, 'e', tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()
	if m.Store().SidebarOpen || m.statusBarRect.H != 0 || m.mainRect.H != openMainH+1 {
		t.Fatalf("expected second ^B e to collapse both sidebar and bottom bar: open=%v statusBar=%+v mainH=%d",
			m.Store().SidebarOpen, m.statusBarRect, m.mainRect.H)
	}

	// 11. Transient bottom overlay hides visible hardware cursor on row H-1 while preserving IME coordinates.
	canvas := render.NewCanvas(h.Surface())
	canvas.SetIMEAnchor(5, botY)
	m.pushToast(kit.ToastInfo, "", "Cursor covered")
	m.renderTransientStatusBar(canvas.Sub(layout.Rect{X: 0, Y: botY, W: surfW, H: 1}), nil, layout.Rect{X: 0, Y: botY, W: surfW, H: 1}, 140)
	if _, _, vis := canvas.IMEAnchor(); vis {
		t.Fatal("expected transient overlay covering row H-1 to hide visible hardware cursor")
	}
	if ax, ay, set, hidden, _ := canvas.IMEAnchorFull(); !set || !hidden || ax != 5 || ay != botY {
		t.Fatalf("expected hidden IME anchor preserved at (5,%d), got (%d,%d,set=%v,hidden=%v)", botY, ax, ay, set, hidden)
	}
	m.toasts.Clear()

	// 12. Ultra-constrained collapsed TopBar (18 cols + multiple attached clients + alerts)
	// still reserves space for active SYNC warning ahead of informational indicators.
	m.ops.inboxUnread = 9
	m.unreadDone["pn_files"] = "Files"
	m.themeState.configErr = "bad config"
	m.attention.paneReturn = &paneReturnState{fromUID: "pn_files", fromLabel: "VeryLongReturnDestinationName"}
	snapSync := m.Store().Snapshot
	snapSync.AttachedClients = 2
	snapSync.Workspaces = append([]appport.WorkspaceInfo(nil), snapSync.Workspaces...)
	snapSync.Workspaces[0].Tabs = append([]appport.TabInfo(nil), snapSync.Workspaces[0].Tabs...)
	snapSync.Workspaces[0].Tabs[0].SyncInput = true
	snapSync.Version++
	h.Send(store.WorkspaceSnapshotMsg{Snapshot: snapSync})
	h.Resize(18, surfH)
	h.Send(runtime.ResizeMsg{Width: 18, Height: surfH})
	h.Draw()
	if !strings.Contains(h.RowText(0), "SYNC") {
		t.Fatalf("expected 18-col collapsed TopBar with 2 attached clients to preserve active SYNC warning, got %q", h.RowText(0))
	}
	h.Resize(surfW, surfH)
	h.Send(runtime.ResizeMsg{Width: surfW, Height: surfH})
	snapSync.AttachedClients = 1
	snapSync.Workspaces[0].Tabs[0].SyncInput = false
	snapSync.Version++
	h.Send(store.WorkspaceSnapshotMsg{Snapshot: snapSync})
	m.ops.inboxUnread = 0
	m.themeState.configErr = ""
	m.attention.paneReturn = nil
	delete(m.unreadDone, "pn_files")

	// 13. Reconnect banner appearing & disappearing (both via ReconnectStateMsg and manual Ctrl+R)
	// immediately resyncs pane sizes.
	m.opts.ModeLabel = "v2/client"
	resizesBeforeReconn := len(recs["pn_agent"].resizes)
	h.Send(store.ReconnectStateMsg{State: store.ConnReconnecting, Attempt: 1})
	h.Draw()
	if len(recs["pn_agent"].resizes) <= resizesBeforeReconn {
		t.Fatal("expected ReconnectStateMsg showing banner to sync pane geometries")
	}
	reconnH := recs["pn_agent"].resizes[len(recs["pn_agent"].resizes)-1][1]
	resizesBeforeRecov := len(recs["pn_agent"].resizes)
	h.Send(store.ReconnectStateMsg{State: store.ConnConnected})
	h.Draw()
	if len(recs["pn_agent"].resizes) <= resizesBeforeRecov {
		t.Fatal("expected ReconnectStateMsg hiding banner to resync pane geometries")
	}
	if recovH := recs["pn_agent"].resizes[len(recs["pn_agent"].resizes)-1][1]; recovH != reconnH+1 {
		t.Fatalf("expected recovery ResizeMsg height=%d (reconnH+1), got %d", reconnH+1, recovH)
	}
	// Manual reconnect via Ctrl+R while banner is visible also immediately restores pane height.
	h.Send(store.ReconnectStateMsg{State: store.ConnReconnecting, Attempt: 1})
	h.Draw()
	resizesBeforeManual := len(recs["pn_agent"].resizes)
	h.SendKey(tcell.KeyCtrlR, 0, tcell.ModCtrl)
	if len(recs["pn_agent"].resizes) <= resizesBeforeManual {
		t.Fatal("expected manual Ctrl+R reconnect hiding banner to resync pane geometries")
	}
	if manualH := recs["pn_agent"].resizes[len(recs["pn_agent"].resizes)-1][1]; manualH != reconnH+1 {
		t.Fatalf("expected manual reconnect ResizeMsg height=%d (reconnH+1), got %d", reconnH+1, manualH)
	}
}
