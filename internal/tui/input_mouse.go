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

	// Active sidebar resize drag via the leftmost pane border (clamp within [min, max], or drag past hide threshold to collapse)
	if a.dragSidebar {
		if btns&tcell.Button1 == 0 {
			a.dragSidebar = false
			a.dragClientID = 0
			return true
		}
		screenW := a.topBarRect.W
		if screenW <= 0 && a.screen != nil {
			screenW, _ = a.screen.Size()
		}
		if x <= sidebarHideThreshold {
			changed := a.sidebarOpen || !a.sidebarManual || a.focus == FocusSidebar
			a.sidebarOpen = false
			a.sidebarManual = true
			if a.focus == FocusSidebar {
				a.SyncFocusWithActivePane()
			}
			if a.modal != nil && a.modal.Dropdown && a.modal.projectMode == switchProjects {
				a.dismissAllModals()
				changed = true
			}
			return changed
		}
		maxW := sidebarMaxForScreen(screenW)
		minW := min(sidebarMinWidth, maxW)
		nextW := max(minW, min(maxW, x))
		changed := !a.sidebarOpen || !a.sidebarManual || a.sidebarWidth != nextW
		a.sidebarOpen = true
		a.sidebarManual = true
		a.sidebarWidth = nextW
		return changed
	}

	// Active divider drag
	if a.dragDivider != nil {
		if btns&tcell.Button1 == 0 {
			a.dragDivider = nil
			a.dragClientID = 0
			return true
		}
		prevRatio := a.dragDivider.Ratio
		if a.dragAxis == core.SplitHorizontal && a.dragBounds.W > 2 {
			ratio := float64(x-a.dragBounds.X) / float64(a.dragBounds.W)
			if ratio < 0.15 {
				ratio = 0.15
			}
			if ratio > 0.85 {
				ratio = 0.85
			}
			a.dragDivider.Ratio = ratio
		} else if a.dragAxis == core.SplitVertical && a.dragBounds.H > 2 {
			ratio := float64(y-a.dragBounds.Y) / float64(a.dragBounds.H)
			if ratio < 0.15 {
				ratio = 0.15
			}
			if ratio > 0.85 {
				ratio = 0.85
			}
			a.dragDivider.Ratio = ratio
		}
		return a.dragDivider.Ratio != prevRatio
	}

	// Active group right-sidebar resize drag
	if a.dragGroupRailPaneID != 0 {
		if btns&tcell.Button1 == 0 {
			a.dragGroupRailPaneID = 0
			a.dragClientID = 0
			return true
		}
		v := a.groupViews[a.dragGroupRailPaneID]
		if v == nil {
			a.dragGroupRailPaneID = 0
			a.dragClientID = 0
			return true
		}
		bounds := a.dragGroupRailBounds
		if v.innerRect.W > 0 {
			bounds = v.innerRect
			a.dragGroupRailBounds = bounds
		}
		maxW := groupRailMaxForPane(bounds.W)
		if maxW < groupRailMinWidth {
			return false
		}
		rawW := bounds.X + bounds.W - x
		if rawW <= groupRailHideThreshold {
			changed := v.railOpen || !v.railManual
			v.railOpen = false
			v.railManual = true
			return changed
		}
		nextW := max(groupRailMinWidth, min(maxW, rawW))
		changed := !v.railOpen || !v.railManual || v.railWidth != nextW
		v.railOpen = true
		v.railManual = true
		v.railWidth = nextW
		return changed
	}

	// Active scrollbar thumb drag
	if a.dragScrollbar != nil {
		if btns&tcell.Button1 == 0 {
			a.dragScrollbar = nil
			return true
		}
		sb := a.dragScrollbar.target
		_, thumbH := scrollbarGeometry(sb.rect.H, sb.total, sb.offset, sb.visible)
		trackSpan := max(1, sb.rect.H-thumbH)
		maxOff := max(0, sb.total-sb.visible)
		rel := max(0, min(trackSpan, y-sb.rect.Y-a.dragScrollbar.grabOffset))
		newOff := 0
		if maxOff > 0 {
			newOff = (rel*maxOff + trackSpan/2) / trackSpan
		}
		changed := newOff != sb.offset
		a.dragScrollbar.target.offset = newOff
		sb.onScroll(newOff)
		return changed
	}

	// Active top-bar tab drag: horizontal reorder along top bar, or drag down into canvas to split.
	if a.dragTab != nil {
		if btns&tcell.Button1 == 0 {
			dt := a.dragTab
			a.dragTab = nil
			if !dt.dragging {
				a.switchWorkspaceTab(dt.wsID, dt.tabID)
				return true
			}
			vsNow := a.currentView()
			drop := dt.drop
			if y >= a.canvasRect.Y {
				if vsNow.WS != nil && vsNow.WSID == dt.wsID && vsNow.TabID != dt.tabID && vsNow.ZoomedPaneID == 0 {
					drop = a.computeCanvasDropTarget(vsNow, 0, x, y, false)
				} else {
					drop = paneDropTarget{}
				}
			} else if y < a.canvasRect.Y {
				drop = paneDropTarget{}
			}
			if drop.kind != dropNone {
				a.executeTabDrop(vsNow, dt, drop)
			}
			return true
		}
		dxStart := x - a.dragTab.startX
		if dxStart < 0 {
			dxStart = -dxStart
		}
		dyStart := y - a.dragTab.startY
		if dyStart < 0 {
			dyStart = -dyStart
		}
		if !a.dragTab.dragging && dxStart+dyStart >= 2 {
			a.dragTab.dragging = true
			a.lastChromeAt = time.Time{}
			a.lastPaneHeaderID = 0
		}
		stepDX := x - a.dragTab.curX
		a.dragTab.curX = x
		a.dragTab.curY = y
		if a.dragTab.dragging {
			if y >= a.canvasRect.Y {
				vsNow := a.currentView()
				if vsNow.WS != nil && vsNow.WSID == a.dragTab.wsID && vsNow.TabID != a.dragTab.tabID && vsNow.ZoomedPaneID == 0 {
					a.dragTab.drop = a.computeCanvasDropTarget(vsNow, 0, x, y, false)
				} else {
					a.dragTab.drop = paneDropTarget{}
				}
				return true
			}
			a.dragTab.drop = paneDropTarget{}
			curIdx := -1
			targetIdx := -1
			var firstHit, lastHit *tabDragHit
			for i := range a.tabHits {
				h := &a.tabHits[i]
				if h.wsID != a.dragTab.wsID {
					continue
				}
				if h.tabID == a.dragTab.tabID {
					curIdx = h.index
				}
				if firstHit == nil {
					firstHit = h
				}
				lastHit = h
				if x >= h.rect.X && x < h.rect.X+h.rect.W && h.tabID != a.dragTab.tabID {
					targetIdx = h.index
				}
			}
			if targetIdx < 0 && firstHit != nil && lastHit != nil {
				if x < firstHit.rect.X && firstHit.tabID != a.dragTab.tabID {
					targetIdx = firstHit.index
				} else if x >= lastHit.rect.X+lastHit.rect.W && lastHit.tabID != a.dragTab.tabID {
					targetIdx = lastHit.index
				}
			}
			// Directional gating prevents narrow-vs-wide tab ping-pong oscillation
			// (including vertical pointer jitter with stepDX == 0).
			if targetIdx >= 0 && curIdx >= 0 {
				if (targetIdx > curIdx && stepDX <= 0) || (targetIdx < curIdx && stepDX >= 0) {
					targetIdx = -1
				}
			}
			if targetIdx >= 0 {
				if a.wsOpsPort().MoveWorkspaceTab(a.dragTab.wsID, a.dragTab.tabID, targetIdx) {
					a.dragTab.reordered = true
				}
			}
			return true
		}
		return false
	}

	// Active pane title drag: swap (center), split (L/R/T/B edges & 3+ pane root edges),
	// or break/join on top bar.
	if a.dragPane != nil {
		if btns&tcell.Button1 == 0 {
			dp := a.dragPane
			a.dragPane = nil
			if dp.dragging {
				vsNow := a.currentView()
				drop := a.computePaneDropTarget(vsNow, dp, x, y)
				a.executePaneDrop(vsNow, dp, drop)
			}
			return true
		}
		dx := x - a.dragPane.startX
		if dx < 0 {
			dx = -dx
		}
		dy := y - a.dragPane.startY
		if dy < 0 {
			dy = -dy
		}
		if !a.dragPane.dragging && dx+dy >= 2 {
			a.dragPane.dragging = true
			a.lastChromeAt = time.Time{}
			a.lastPaneHeaderID = 0
		}
		moved := x != a.dragPane.curX || y != a.dragPane.curY
		a.dragPane.curX = x
		a.dragPane.curY = y
		if a.dragPane.dragging {
			vsNow := a.currentView()
			if vsNow.WS == nil || vsNow.WSID != a.dragPane.wsID || vsNow.TabID != a.dragPane.tabID || vsNow.ZoomedPaneID != 0 {
				a.dragPane = nil
				return true
			}
			prevDrop := a.dragPane.drop
			drop := a.computePaneDropTarget(vsNow, a.dragPane, x, y)
			a.dragPane.drop = drop
			a.dragPane.targetPaneID = drop.paneID
			return drop != prevDrop || moved || dx+dy >= 2
		}
		return false
	}

	// Active PTY mouse grab: deliver drag & release clamped to pane even if pointer leaves bounds.
	if a.ptyMousePaneID != 0 {
		if ws := a.currentWorkspace(); ws != nil {
			if p := a.workspaceQueryPort().WorkspacePane(ws, a.ptyMousePaneID); p != nil {
				a.forwardPTYMouseToPane(p, x, y, btns, prevBtns, mods)
			}
		}
		if btns&ptyClickButtonsMask == 0 {
			a.ptyMousePaneID = 0
			a.ptyMouseClientID = 0
		}
		return false
	}

	// Active local text drag-selection across any pane.
	if a.sel.pending || a.sel.dragging {
		// Allow wheel scrolling mid-drag to extend logical transcript selection.
		if btns&(tcell.WheelUp|tcell.WheelDown) != 0 && a.sel.logical {
			a.handleMouseWheel(x, y, btns, mods)
			if v := a.agentViews[a.sel.paneID]; v != nil {
				cx, cy := clampToRect(x, y, a.sel.clipRect)
				a.syncLogicalSelectionFocus(v, cx, cy)
			}
			return true
		}
		if btns&tcell.Button1 != 0 {
			prevDragging := a.sel.dragging
			prevFX, prevFY := a.sel.focusX, a.sel.focusY
			prevFLine, prevFCol := a.sel.focusLine, a.sel.focusCol
			a.updateDragSelection(x, y)
			return a.sel.dragging != prevDragging || a.sel.focusX != prevFX || a.sel.focusY != prevFY || a.sel.focusLine != prevFLine || a.sel.focusCol != prevFCol
		}
		a.finishDragSelection()
		return true
	}

	// Ignore clicks/scrolls in the dim margin outside the shared viewport.
	if a.screen != nil {
		vw, vh := a.screen.Size()
		if x < 0 || y < 0 || x >= vw || y >= vh {
			return false
		}
	}

	if a.formModal != nil {
		return a.handleFormModalMouse(e, pressed)
	}
	if m := a.modal; m != nil {
		if btns&tcell.WheelUp != 0 {
			if m.ScrollableBody && len(m.bodyWrapped) > m.bodyViewH && !m.itemRect.Contains(x, y) {
				if m.bodyScroll > 0 {
					m.bodyScroll = max(0, m.bodyScroll-3)
					return true
				}
				return false
			}
			return m.stepSelection(-1)
		}
		if btns&tcell.WheelDown != 0 {
			if m.ScrollableBody && len(m.bodyWrapped) > m.bodyViewH && !m.itemRect.Contains(x, y) {
				maxScroll := len(m.bodyWrapped) - m.bodyViewH
				if m.bodyScroll < maxScroll {
					m.bodyScroll = min(maxScroll, m.bodyScroll+3)
					return true
				}
				return false
			}
			return m.stepSelection(1)
		}
		rightPressed := btns&tcell.ButtonSecondary != 0 && prevBtns&tcell.ButtonSecondary == 0
		if rightPressed && m.mouseSelect && m.itemRect.Contains(x, y) {
			idx := m.firstItem + y - m.itemRect.Y
			if !m.isSelectable(idx) {
				return false
			}
			if m.Visible[idx].OnRightClick != nil {
				m.Selected = idx
				m.notifyHighlight()
				prev := m
				fn := m.Visible[idx].OnRightClick
				a.inModalAction = true
				fn(core.Rect{X: x, Y: y, W: 1, H: 1})
				a.inModalAction = false
				if a.modal != nil && a.modal != prev && !a.modal.NoBack && !prev.Confirm && a.modal.Title != prev.Title {
					a.modalStack = append(a.modalStack, prev)
				}
				return true
			}
		}
		if pressed {
			if !m.rect.Contains(x, y) {
				if m.formOwner != nil {
					a.closeModalOrBack()
					return true
				}
				a.dismissAllModals()
				return true
			}
			if m.mouseSelect && m.itemRect.Contains(x, y) {
				idx := m.firstItem + y - m.itemRect.Y
				if !m.isSelectable(idx) {
					return false
				}
				for _, b := range m.Visible[idx].buttons {
					if b.rect.Contains(x, y) {
						return a.activateModalAction(b.action)
					}
				}
				a.activateModalItem(idx)
				return true
			}
		}
		return false
	}

	// Tier 1.5: Visible floating popup intercepts mouse scroll & clicks so
	// pointer events never bleed through into underlying BSP panes/dividers.
	vs := a.currentView()
	if vs.WS != nil && vs.Floating != nil && vs.Floating.Visible && vs.Floating.Pane != nil {
		fp := vs.Floating.Pane
		if btns&tcell.WheelUp != 0 || btns&tcell.WheelDown != 0 {
			if fp.Rect.Contains(x, y) {
				if tab := fp.ActiveTerminal(); tab != nil {
					tab.VTMu.Lock()
					if tab.Session == nil {
						tab.VTMu.Unlock()
						return false
					}
					sbLen := tab.Session.VT.ScrollbackLen()
					if btns&tcell.WheelUp != 0 {
						tab.Scroll = min(sbLen, tab.Scroll+3)
					} else {
						tab.Scroll = max(0, tab.Scroll-3)
					}
					tab.VTMu.Unlock()
					return true
				}
			}
			return false
		}
		if pressed {
			for i := len(a.popupClicks) - 1; i >= 0; i-- {
				if a.popupClicks[i].rect.Contains(x, y) {
					a.popupClicks[i].run(a)
					return true
				}
			}
			if fp.Rect.Contains(x, y) && mods&(tcell.ModCtrl|tcell.ModMeta) != 0 {
				v := a.termView(fp.ID)
				if tab := fp.ActiveTerminal(); tab != nil && v.lastInnerRect.Contains(x, y) {
					col := x - v.lastInnerRect.X
					row := y - v.lastInnerRect.Y
					tab.VTMu.Lock()
					if tab.Session == nil {
						tab.VTMu.Unlock()
						return false
					}
					sbLen := tab.Session.VT.ScrollbackLen()
					cell := termAbsCellAtLocked(tab.Session, sbLen, sbLen-tab.Scroll+row, col)
					linkURL := ""
					if cell != nil {
						linkURL = cell.Link.URL
					}
					tab.VTMu.Unlock()
					if linkURL != "" {
						a.openTerminalURL(linkURL)
						return true
					}
				}
			}
		}
		return false
	}

	// Mouse wheel scrolling (supports PTY mouse forwarding + AltScroll ?1007 + Shift override)
	if btns&(tcell.WheelUp|tcell.WheelDown|tcell.WheelLeft|tcell.WheelRight) != 0 {
		a.clearSelection()
		a.handleMouseWheel(x, y, btns, mods)
		return true
	}

	// Pure hover motion (no button held before or now) inside a mouse-reporting terminal pane
	// (e.g. DEC ?1003 any-event). Guarding both cur and prev buttons prevents cross-pane drag
	// releases from injecting ghost mouse releases into a terminal.
	ws := vs.WS
	if !anyPressed {
		hoverDirty := a.handleAgentPasteHover(x, y)
		if !shiftHeld && btns&ptyClickButtonsMask == 0 && prevBtns&ptyClickButtonsMask == 0 && ws != nil {
			for _, id := range vs.LeafIDs {
				p := a.workspaceQueryPort().WorkspacePane(ws, id)
				if p == nil || p.Kind != core.PaneTerminal {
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
				if p == nil || p.Kind != core.PaneTerminal {
					continue
				}
				if a.paneContentRect(p).Contains(x, y) {
					a.focusPane(p.ID)
					a.SyncFocusWithActivePane()
					if a.forwardPTYMouseToPane(p, x, y, btns, prevBtns, mods) {
						if btns&ptyClickButtonsMask != 0 {
							a.ptyMousePaneID = p.ID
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
		for _, d := range a.groupRailDividers {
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
	var hitContent core.Rect
	if ws != nil {
		for _, id := range vs.LeafIDs {
			if p := a.workspaceQueryPort().WorkspacePane(ws, id); p != nil && a.paneRect(p).Contains(x, y) {
				hitPane = p
				hitContent = a.paneContentRect(p)
				break
			}
		}
	}

	// 3.5 Ctrl/Meta+Click opens an OSC 8 hyperlink embedded at the clicked terminal cell.
	if hitPane != nil && hitPane.Kind == core.PaneTerminal && mods&(tcell.ModCtrl|tcell.ModMeta) != 0 {
		v := a.termView(hitPane.ID)
		if tab := hitPane.ActiveTerminal(); tab != nil && v.lastInnerRect.Contains(x, y) {
			col := x - v.lastInnerRect.X
			row := y - v.lastInnerRect.Y
			tab.VTMu.Lock()
			if tab.Session == nil {
				tab.VTMu.Unlock()
				return false
			}
			sbLen := tab.Session.VT.ScrollbackLen()
			cell := termAbsCellAtLocked(tab.Session, sbLen, sbLen-tab.Scroll+row, col)
			linkURL := ""
			if cell != nil {
				linkURL = cell.Link.URL
			}
			tab.VTMu.Unlock()
			if linkURL != "" {
				a.focusPane(hitPane.ID)
				a.SyncFocusWithActivePane()
				a.openTerminalURL(linkURL)
				return true
			}
		}
	}

	// 4. PTY mouse forwarding for Terminal content clicks (Shift bypasses to local drag-select).
	if hitPane != nil && hitPane.Kind == core.PaneTerminal && hitContent.Contains(x, y) && !shiftHeld {
		a.focusPane(hitPane.ID)
		a.SyncFocusWithActivePane()
		if a.forwardPTYMouseToPane(hitPane, x, y, btns, prevBtns, mods) {
			a.ptyMousePaneID = hitPane.ID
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
			a.openRenamePaneModal(ph.paneID)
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
		a.focusPane(hitPane.ID)
		a.SyncFocusWithActivePane()
		if hasMatchedClick {
			if hitPane.Kind == core.PaneAgent {
				if av := a.agentViews[hitPane.ID]; av != nil && av.pastePreviewRect.Contains(x, y) {
					matchedClick.run(a)
					return true
				}
			} else if hitPane.Kind == core.PaneGroup {
				if gv := a.groupViews[hitPane.ID]; gv != nil && gv.pastePreviewRect.Contains(x, y) {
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
			a.beginPendingSelection(x, y, hitPane, hitContent, selClick)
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
