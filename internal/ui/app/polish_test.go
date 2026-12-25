package app

import (
	"context"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/runtime"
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

	// 1. Single-pane mode fills mainRect edge-to-edge with zero outer box and surfaces TopBar split icons.
	if m.paneRects["pn_diff"] != m.mainRect {
		t.Fatalf("single-pane mode should fill mainRect edge-to-edge: pane=%+v main=%+v", m.paneRects["pn_diff"], m.mainRect)
	}
	topRow := h.RowText(0)
	if !strings.Contains(topRow, "◧") || !strings.Contains(topRow, "+") || !strings.Contains(topRow, "◫") || !strings.Contains(topRow, "⬓") {
		t.Fatalf("expected TopBar discoverability controls (◧, +, ◫, ⬓) in single-pane mode, got %q", topRow)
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
	if !strings.Contains(view, "◫") || !strings.Contains(view, "⬓") || !strings.Contains(view, "⤢") {
		t.Fatalf("multi-pane headers should expose split/zoom icon buttons:\n%s", view)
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

	// 1b. Click TopBar workspace pill "main-app ▾" opens anchored Spaces dropdown.
	h.Draw()
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "topbar:workspace" {
			h.SendMouse(tgt.Rect.X+1, tgt.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
			break
		}
	}
	if m.ActiveOverlay() != "menu" || m.contextMenu.Title != "Spaces" {
		t.Fatalf("clicking workspace pill should open Spaces dropdown, got overlay=%q title=%q", m.ActiveOverlay(), m.contextMenu.Title)
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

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
	if m.ActiveOverlay() != "menu" || m.contextMenu.Title != "Branch" || !strings.Contains(h.ViewText(), "main") {
		t.Fatalf("clicking branch pill should open Branch dropdown with branches, overlay=%q title=%q", m.ActiveOverlay(), m.contextMenu.Title)
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 1d. Click TopBar theme button opens anchored Theme dropdown.
	h.Draw()
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "topbar:theme" {
			h.SendMouse(tgt.Rect.X+1, tgt.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
			break
		}
	}
	if m.ActiveOverlay() != "menu" || m.contextMenu.Title != "Theme" {
		t.Fatalf("clicking theme button should open Theme dropdown, got overlay=%q title=%q", m.ActiveOverlay(), m.contextMenu.Title)
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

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

	// 3. Sidebar "Agents" tab lists Agent panes across workspaces.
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
	h.SendKey(tcell.KeyTab, 0, tcell.ModNone) // Switch back to Spaces mode
	if m.sidebarMode != sidebarModeSpaces {
		t.Fatalf("expected Tab in focused sidebar to toggle back to Spaces mode")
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
	m.pushToast(kit.ToastSuccess, "", "Saved cleanly")
	h.Draw()
	if !strings.Contains(h.RowText(m.statusBarRect.Y), "Saved cleanly") {
		t.Fatalf("expected toast message in bottom StatusBar row, got %q", h.RowText(m.statusBarRect.Y))
	}
	if strings.Contains(h.RowText(2), "Saved cleanly") || strings.Contains(h.RowText(3), "Saved cleanly") {
		t.Fatal("toast must not float at the top-right of the body")
	}
}
