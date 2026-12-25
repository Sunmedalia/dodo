package app

import (
	"context"
	"strings"
	"testing"

	"dodo/internal/appport"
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

	// 1b. Click TopBar workspace pill "main-app ▾" opens anchored Workspaces dropdown.
	h.Draw()
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "topbar:workspace" {
			h.SendMouse(tgt.Rect.X+1, tgt.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
			break
		}
	}
	if m.ActiveOverlay() != "menu" || m.contextMenu.Title != "Workspaces" {
		t.Fatalf("clicking workspace pill should open Workspaces dropdown, got overlay=%q title=%q", m.ActiveOverlay(), m.contextMenu.Title)
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 1c. Click StatusBar "⎇ feat/u2 ▴" opens anchored Git Branch dropdown and loads branches asynchronously.
	h.Draw()
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "status:branch" {
			h.SendMouse(tgt.Rect.X+1, tgt.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
			break
		}
	}
	h.DrainCmds(ctx)
	h.Draw()
	if m.ActiveOverlay() != "menu" || m.contextMenu.Title != "Git Branch" || !strings.Contains(h.ViewText(), "main") {
		t.Fatalf("clicking branch pill should open Git Branch dropdown with branches, overlay=%q title=%q", m.ActiveOverlay(), m.contextMenu.Title)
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
	if m.Store().SidebarOpen {
		t.Fatal("clicking ◧ should toggle sidebar closed")
	}
	_ = runtime.QuitMsg{}
	_ = appport.PaneInfo{}
}
