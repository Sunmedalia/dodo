package tui

import (
	"time"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func (a *App) handleMouse(e *tcell.EventMouse) bool {
	x, y := e.Position()
	btns := e.Buttons()
	mods := e.Modifiers()
	prevBtns := a.clientMouseBtns()
	a.setClientMouseBtns(btns)
	pressed := btns&tcell.Button1 != 0 && prevBtns&tcell.Button1 == 0
	anyPressed := btns&ptyClickButtonsMask != 0 && prevBtns&ptyClickButtonsMask == 0
	shiftHeld := mods&tcell.ModShift != 0

	// Prevent another attached terminal from disrupting an active drag or selection.
	if (a.dragSidebar || a.dragDivider != nil || a.dragGroupRailPaneID != 0) && a.dragClientID != a.activeClientID {
		return false
	}
	if a.dragScrollbar != nil && a.dragScrollbar.clientID != a.activeClientID {
		return false
	}
	if a.dragTab != nil && a.dragTab.clientID != a.activeClientID {
		return false
	}
	if a.dragPane != nil && a.dragPane.clientID != a.activeClientID {
		return false
	}
	if a.ptyMousePaneID != 0 && a.ptyMouseClientID != a.activeClientID {
		return false
	}
	if (a.sel.pending || a.sel.dragging) && a.sel.clientID != a.activeClientID {
		return false
	}

	if handled, dirty := a.handleActiveMouseDrag(x, y, btns, prevBtns, mods); handled {
		return dirty
	}

	// Ignore clicks/scrolls in the dim margin outside the shared viewport.
	if a.screen != nil {
		vw, vh := a.screen.Size()
		if x < 0 || y < 0 || x >= vw || y >= vh {
			return false
		}
	}

	if handled, dirty := a.handleOverlayMouse(e, x, y, btns, prevBtns, mods, pressed); handled {
		return dirty
	}

	// Mouse wheel scrolling (supports PTY mouse forwarding + AltScroll ?1007 + Shift override)
	if btns&(tcell.WheelUp|tcell.WheelDown|tcell.WheelLeft|tcell.WheelRight) != 0 {
		a.clearSelection()
		a.handleMouseWheel(x, y, btns, mods)
		return true
	}

	vs := a.currentView()
	// Pure hover motion (no button held before or now) inside a mouse-reporting terminal pane
	// (e.g. DEC ?1003 any-event). Guarding both cur and prev buttons prevents cross-pane drag
	// releases from injecting ghost mouse releases into a terminal.
	ws := vs.WS
	if !anyPressed {
		hoverDirty := a.composerCtrl.handleAgentPasteHover(x, y)
		if !shiftHeld && btns&ptyClickButtonsMask == 0 && prevBtns&ptyClickButtonsMask == 0 && ws != nil {
			for _, id := range vs.LeafIDs {
				p := a.workspaceQueryPort().WorkspacePane(ws, id)
				if p == nil || a.paneDesc(p).Kind != core.PaneTerminal {
					continue
				}
				if a.paneContentRect(p).Contains(x, y) {
					a.forwardPTYMouseToPane(p, x, y, btns, prevBtns, mods)
					return hoverDirty
				}
			}
		}
		return hoverDirty
	}

	// Clear any previous highlight when starting a new click.
	hadSel := a.sel.active
	a.clearSelection()

	// Right/middle clicks: check chrome context menus first, then forward to mouse-reporting terminal PTY.
	if !pressed {
		rightPressed := btns&tcell.ButtonSecondary != 0 && prevBtns&tcell.ButtonSecondary == 0
		if rightPressed {
			for i := len(a.rightClicks) - 1; i >= 0; i-- {
				if a.rightClicks[i].rect.Contains(x, y) {
					a.rightClicks[i].fn()
					return true
				}
			}
		}
		if !shiftHeld && ws != nil {
			for _, id := range vs.LeafIDs {
				p := a.workspaceQueryPort().WorkspacePane(ws, id)
				if p == nil || a.paneDesc(p).Kind != core.PaneTerminal {
					continue
				}
				if a.paneContentRect(p).Contains(x, y) {
					a.focusPane(id)
					a.SyncFocusWithActivePane()
					if a.forwardPTYMouseToPane(p, x, y, btns, prevBtns, mods) {
						if btns&ptyClickButtonsMask != 0 {
							a.ptyMousePaneID = id
							a.ptyMouseClientID = a.activeClientID
						}
					}
					return true
				}
			}
		}
		return hadSel
	}

	// 1. Check sidebar resize drag start on the leftmost pane border
	if pressed && a.sidebarDivider.Contains(x, y) {
		a.dragSidebar = true
		a.dragClientID = a.activeClientID
		return true
	}

	// 2. Check split seam drag start (2-cell border seam between adjacent panes).
	// On vertical-split seams, let header action buttons (split/close on bottom pane's top border)
	// win over seam dragging if clicked directly.
	if pressed {
		for _, d := range a.dividers {
			if !d.Rect.Contains(x, y) {
				continue
			}
			if d.Axis == core.SplitVertical {
				hitHeader := false
				for i := len(a.clicks) - 1; i >= 0; i-- {
					if a.clicks[i].rect.Contains(x, y) {
						hitHeader = true
						break
					}
				}
				if !hitHeader {
					for i := len(a.paneHeaders) - 1; i >= 0; i-- {
						if a.paneHeaders[i].rect.Contains(x, y) {
							hitHeader = true
							break
						}
					}
				}
				if hitHeader {
					break
				}
			}
			a.dragDivider = d.Node
			a.dragAxis = d.Axis
			a.dragBounds = d.Bounds
			a.dragClientID = a.activeClientID
			return true
		}
		for _, d := range a.groupCtrl.railDividers {
			if d.rect.Contains(x, y) {
				a.dragGroupRailPaneID = d.paneID
				a.dragGroupRailBounds = d.bounds
				a.dragClientID = a.activeClientID
				return true
			}
		}
	}

	// 2.5 Check interactive scrollbar press / drag start before pane selection.
	if pressed {
		for i := len(a.scrollbars) - 1; i >= 0; i-- {
			sb := a.scrollbars[i]
			if !sb.rect.Contains(x, y) {
				continue
			}
			thumbY, thumbH := scrollbarGeometry(sb.rect.H, sb.total, sb.offset, sb.visible)
			relY := y - sb.rect.Y
			grabOffset := thumbH / 2
			if relY >= thumbY && relY < thumbY+thumbH {
				grabOffset = relY - thumbY
			} else {
				// Clicked on track outside thumb: jump immediately to that position.
				trackSpan := max(1, sb.rect.H-thumbH)
				maxOff := max(0, sb.total-sb.visible)
				rel := max(0, min(trackSpan, relY-grabOffset))
				newOff := 0
				if maxOff > 0 {
					newOff = (rel*maxOff + trackSpan/2) / trackSpan
				}
				sb.offset = newOff
				sb.onScroll(newOff)
			}
			a.dragScrollbar = &scrollbarDragState{
				target:     sb,
				grabOffset: grabOffset,
				clientID:   a.activeClientID,
			}
			return true
		}
	}

	// 3. Find pane under pointer (if any) and check whether click landed in its content area.
	var hitPane *core.Pane
	var hitPaneID int
	var hitPaneKind core.PaneKind
	var hitContent core.Rect
	if ws != nil {
		pq := paneQueryPort(a)
		for _, id := range vs.LeafIDs {
			if p := pq.WorkspacePane(ws, id); p != nil && a.paneRect(p).Contains(x, y) {
				hitPane = p
				hitPaneID = id
				if sum, ok := pq.PaneSummary(id); ok {
					hitPaneKind = sum.Kind
				}
				hitContent = a.paneContentRect(p)
				break
			}
		}
	}

	// 3.5 Ctrl/Meta+Click opens an OSC 8 hyperlink embedded at the clicked terminal cell.
	if hitPane != nil && hitPaneKind == core.PaneTerminal && mods&(tcell.ModCtrl|tcell.ModMeta) != 0 {
		v := a.termUI.termView(hitPaneID)
		if tab := paneTerminalPort(hitPane); tab != nil && v.lastInnerRect.Contains(x, y) {
			col := x - v.lastInnerRect.X
			row := y - v.lastInnerRect.Y
			if linkURL := tab.HyperlinkAt(col, row); linkURL != "" {
				a.focusPane(hitPaneID)
				a.SyncFocusWithActivePane()
				a.termUI.openTerminalURL(linkURL)
				return true
			}
		}
	}

	// 4. PTY mouse forwarding for Terminal content clicks (Shift bypasses to local drag-select).
	if hitPane != nil && hitPaneKind == core.PaneTerminal && hitContent.Contains(x, y) && !shiftHeld {
		a.focusPane(hitPaneID)
		a.SyncFocusWithActivePane()
		if a.forwardPTYMouseToPane(hitPane, x, y, btns, prevBtns, mods) {
			a.ptyMousePaneID = hitPaneID
			a.ptyMouseClientID = a.activeClientID
			return true
		}
	}

	// 4.5 Check press on a pane's title name: double-click renames the pane,
	// single-click focuses it & arms pane drag-to-swap.
	for i := len(a.paneHeaders) - 1; i >= 0; i-- {
		ph := a.paneHeaders[i]
		if !ph.rect.Contains(x, y) {
			continue
		}
		now := time.Now()
		dx := x - a.lastChromeX
		if dx < 0 {
			dx = -dx
		}
		if a.lastPaneHeaderID == ph.paneID && now.Sub(a.lastChromeAt) <= doubleClickWindow && dx <= 1 && y == a.lastChromeY {
			a.lastChromeAt = time.Time{}
			a.lastPaneHeaderID = 0
			a.focusPane(ph.paneID)
			a.SyncFocusWithActivePane()
			a.modalCtrl.openRenamePaneModal(ph.paneID)
			return true
		}
		a.lastChromeAt = now
		a.lastChromeX = x
		a.lastChromeY = y
		a.lastPaneHeaderID = ph.paneID
		a.focusPane(ph.paneID)
		a.SyncFocusWithActivePane()
		if vs.ZoomedPaneID == 0 && (len(vs.LeafIDs) > 1 || a.currentWorkspaceTabCount() > 1) {
			a.dragPane = &paneDragState{
				wsID:         ph.wsID,
				tabID:        ph.tabID,
				paneID:       ph.paneID,
				label:        ph.label,
				startX:       x,
				startY:       y,
				curX:         x,
				curY:         y,
				targetPaneID: ph.paneID,
				clientID:     a.activeClientID,
			}
		}
		return true
	}

	// 5. Check registered button/tab/row clicks (in reverse so topmost wins).
	var matchedClick clickTarget
	hasMatchedClick := false
	for i := len(a.clicks) - 1; i >= 0; i-- {
		if a.clicks[i].rect.Contains(x, y) {
			matchedClick = a.clicks[i]
			hasMatchedClick = true
			break
		}
	}

	// Chrome, pane border buttons, terminal tab bar, or Shift-free non-content clicks execute immediately.
	if hasMatchedClick && (hitPane == nil || !hitContent.Contains(x, y)) {
		now := time.Now()
		var dblFn func()
		dx := x - a.lastChromeX
		if dx < 0 {
			dx = -dx
		}
		if now.Sub(a.lastChromeAt) <= doubleClickWindow && dx <= 1 && y == a.lastChromeY {
			for i := len(a.doubleClicks) - 1; i >= 0; i-- {
				if a.doubleClicks[i].rect.Contains(x, y) {
					dblFn = a.doubleClicks[i].fn
					break
				}
			}
		}
		if dblFn != nil {
			a.lastChromeAt = time.Time{}
			dblFn()
			return true
		}
		a.lastChromeAt = now
		a.lastChromeX = x
		a.lastChromeY = y
		// If the press landed on a top-bar tab title pill, arm drag (horizontal
		// reorder or drag-down-to-split) and defer tab switch until release so
		// the current canvas stays visible for tab-to-canvas splitting.
		for i := len(a.tabHits) - 1; i >= 0; i-- {
			th := a.tabHits[i]
			if th.rect.Contains(x, y) {
				a.dragTab = &tabDragState{
					wsID:      th.wsID,
					tabID:     th.tabID,
					label:     th.label,
					origIndex: th.index,
					startX:    x,
					startY:    y,
					curX:      x,
					curY:      y,
					clientID:  a.activeClientID,
				}
				return true
			}
		}
		matchedClick.run(a)
		return true
	}

	// Inside a pane's content area: focus it and start a pending drag-selection
	// (if the user releases without moving, matchedClick executes cleanly; if they
	// drag, text is selected and copied on release without toggling underlying rows).
	if hitPane != nil {
		a.focusPane(hitPaneID)
		a.SyncFocusWithActivePane()
		if hasMatchedClick {
			if hitPaneKind == core.PaneAgent {
				if av := a.agentCtrl.views[hitPaneID]; av != nil && av.pastePreviewRect.Contains(x, y) {
					matchedClick.run(a)
					return true
				}
			} else if hitPaneKind == core.PaneGroup {
				if gv := a.groupCtrl.views[hitPaneID]; gv != nil && gv.pastePreviewRect.Contains(x, y) {
					matchedClick.run(a)
					return true
				}
			}
		}
		if hitContent.Contains(x, y) {
			var selClick func()
			if hasMatchedClick {
				mc := matchedClick
				selClick = func() { mc.run(a) }
			}
			a.beginPendingSelection(x, y, hitPaneID, hitPaneKind, hitContent, selClick)
			return true
		}
		return true
	}
	if a.sidebarRect.Contains(x, y) {
		a.focusSidebar()
		return true
	}
	return hadSel
}
