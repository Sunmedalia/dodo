package tui

import (
	"time"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

// handleActiveMouseDrag processes in-flight pointer drags (sidebar/divider/rail
// resize, scrollbar thumb, top-bar tab reorder/drop, pane drag-drop, PTY mouse
// grab, and text selection drag). Returns (handled, dirty).
func (a *App) handleActiveMouseDrag(x, y int, btns, prevBtns tcell.ButtonMask, mods tcell.ModMask) (bool, bool) {
	// Active sidebar resize drag via the leftmost pane border (clamp within [min, max], or drag past hide threshold to collapse)
	if a.dragSidebar {
		if btns&tcell.Button1 == 0 {
			a.dragSidebar = false
			a.dragClientID = 0
			return true, true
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
				a.modalCtrl.dismissAllModals()
				changed = true
			}
			return true, changed
		}
		maxW := sidebarMaxForScreen(screenW)
		minW := min(sidebarMinWidth, maxW)
		nextW := max(minW, min(maxW, x))
		changed := !a.sidebarOpen || !a.sidebarManual || a.sidebarWidth != nextW
		a.sidebarOpen = true
		a.sidebarManual = true
		a.sidebarWidth = nextW
		return true, changed
	}

	// Active divider drag
	if a.dragDivider != nil {
		if btns&tcell.Button1 == 0 {
			a.dragDivider = nil
			a.dragClientID = 0
			return true, true
		}
		var ratio float64
		hasRatio := false
		if a.dragAxis == core.SplitHorizontal && a.dragBounds.W > 2 {
			ratio = float64(x-a.dragBounds.X) / float64(a.dragBounds.W)
			hasRatio = true
		} else if a.dragAxis == core.SplitVertical && a.dragBounds.H > 2 {
			ratio = float64(y-a.dragBounds.Y) / float64(a.dragBounds.H)
			hasRatio = true
		}
		if !hasRatio {
			return true, false
		}
		if lp := a.layoutPort(); lp != nil {
			return true, lp.SetDividerRatio(a.dragDivider, ratio)
		}
		return true, false
	}

	// Active group right-sidebar resize drag
	if a.dragGroupRailPaneID != 0 {
		if btns&tcell.Button1 == 0 {
			a.dragGroupRailPaneID = 0
			a.dragClientID = 0
			return true, true
		}
		v := a.groupCtrl.views[a.dragGroupRailPaneID]
		if v == nil {
			a.dragGroupRailPaneID = 0
			a.dragClientID = 0
			return true, true
		}
		bounds := a.dragGroupRailBounds
		if v.innerRect.W > 0 {
			bounds = v.innerRect
			a.dragGroupRailBounds = bounds
		}
		maxW := groupRailMaxForPane(bounds.W)
		if maxW < groupRailMinWidth {
			return true, false
		}
		rawW := bounds.X + bounds.W - x
		if rawW <= groupRailHideThreshold {
			changed := v.railOpen || !v.railManual
			v.railOpen = false
			v.railManual = true
			return true, changed
		}
		nextW := max(groupRailMinWidth, min(maxW, rawW))
		changed := !v.railOpen || !v.railManual || v.railWidth != nextW
		v.railOpen = true
		v.railManual = true
		v.railWidth = nextW
		return true, changed
	}

	// Active scrollbar thumb drag
	if a.dragScrollbar != nil {
		if btns&tcell.Button1 == 0 {
			a.dragScrollbar = nil
			return true, true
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
		return true, changed
	}

	// Active top-bar tab drag: horizontal reorder along top bar, or drag down into canvas to split.
	if a.dragTab != nil {
		if btns&tcell.Button1 == 0 {
			dt := a.dragTab
			a.dragTab = nil
			if !dt.dragging {
				a.switchWorkspaceTab(dt.wsID, dt.tabID)
				return true, true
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
			return true, true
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
				return true, true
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
			return true, true
		}
		return true, false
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
			return true, true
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
				return true, true
			}
			prevDrop := a.dragPane.drop
			drop := a.computePaneDropTarget(vsNow, a.dragPane, x, y)
			a.dragPane.drop = drop
			a.dragPane.targetPaneID = drop.paneID
			return true, drop != prevDrop || moved || dx+dy >= 2
		}
		return true, false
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
		return true, false
	}

	// Active local text drag-selection across any pane.
	if a.sel.pending || a.sel.dragging {
		// Allow wheel scrolling mid-drag to extend logical transcript selection.
		if btns&(tcell.WheelUp|tcell.WheelDown) != 0 && a.sel.logical {
			a.handleMouseWheel(x, y, btns, mods)
			if v := a.agentCtrl.views[a.sel.paneID]; v != nil {
				cx, cy := clampToRect(x, y, a.sel.clipRect)
				a.syncLogicalSelectionFocus(v, cx, cy)
			}
			return true, true
		}
		if btns&tcell.Button1 != 0 {
			prevDragging := a.sel.dragging
			prevFX, prevFY := a.sel.focusX, a.sel.focusY
			prevFLine, prevFCol := a.sel.focusLine, a.sel.focusCol
			a.updateDragSelection(x, y)
			return true, a.sel.dragging != prevDragging || a.sel.focusX != prevFX || a.sel.focusY != prevFY || a.sel.focusLine != prevFLine || a.sel.focusCol != prevFCol
		}
		a.finishDragSelection()
		return true, true
	}

	return false, false
}

// handleOverlayMouse processes mouse events when a form modal, list modal, or
// visible floating popup overlay is active. Returns (handled, dirty).
func (a *App) handleOverlayMouse(e *tcell.EventMouse, x, y int, btns, prevBtns tcell.ButtonMask, mods tcell.ModMask, pressed bool) (bool, bool) {
	if a.formModal != nil {
		return true, a.gitCtrl.handleFormModalMouse(e, pressed)
	}
	if m := a.modal; m != nil {
		if btns&tcell.WheelUp != 0 {
			if m.ScrollableBody && len(m.bodyWrapped) > m.bodyViewH && !m.itemRect.Contains(x, y) {
				if m.bodyScroll > 0 {
					m.bodyScroll = max(0, m.bodyScroll-3)
					return true, true
				}
				return true, false
			}
			return true, m.stepSelection(-1)
		}
		if btns&tcell.WheelDown != 0 {
			if m.ScrollableBody && len(m.bodyWrapped) > m.bodyViewH && !m.itemRect.Contains(x, y) {
				maxScroll := len(m.bodyWrapped) - m.bodyViewH
				if m.bodyScroll < maxScroll {
					m.bodyScroll = min(maxScroll, m.bodyScroll+3)
					return true, true
				}
				return true, false
			}
			return true, m.stepSelection(1)
		}
		rightPressed := btns&tcell.ButtonSecondary != 0 && prevBtns&tcell.ButtonSecondary == 0
		if rightPressed && m.mouseSelect && m.itemRect.Contains(x, y) {
			idx := m.firstItem + y - m.itemRect.Y
			if !m.isSelectable(idx) {
				return true, false
			}
			if m.Visible[idx].OnRightClick != nil {
				m.Selected = idx
				m.notifyHighlight()
				prev := m
				fn := m.Visible[idx].OnRightClick
				a.modalCtrl.inAction = true
				fn(core.Rect{X: x, Y: y, W: 1, H: 1})
				a.modalCtrl.inAction = false
				if a.modal != nil && a.modal != prev && !a.modal.NoBack && !prev.Confirm && a.modal.Title != prev.Title {
					a.modalCtrl.stack = append(a.modalCtrl.stack, prev)
				}
				return true, true
			}
		}
		if pressed {
			if !m.rect.Contains(x, y) {
				if m.formOwner != nil {
					a.modalCtrl.closeModalOrBack()
					return true, true
				}
				a.modalCtrl.dismissAllModals()
				return true, true
			}
			if m.mouseSelect && m.itemRect.Contains(x, y) {
				idx := m.firstItem + y - m.itemRect.Y
				if !m.isSelectable(idx) {
					return true, false
				}
				for _, b := range m.Visible[idx].buttons {
					if b.rect.Contains(x, y) {
						return true, a.modalCtrl.activateModalAction(b.action)
					}
				}
				a.modalCtrl.activateModalItem(idx)
				return true, true
			}
		}
		return true, false
	}

	// Tier 1.5: Visible floating popup intercepts mouse scroll & clicks so
	// pointer events never bleed through into underlying BSP panes/dividers.
	vs := a.currentView()
	if vs.WS != nil && vs.Floating != nil && vs.Floating.Visible && vs.Floating.Pane != nil {
		fp := vs.Floating.Pane
		fpDesc := a.paneDesc(fp)
		if btns&tcell.WheelUp != 0 || btns&tcell.WheelDown != 0 {
			if fpDesc.Rect.Contains(x, y) {
				if tab := paneTerminalPort(fp); tab != nil {
					delta := -3
					if btns&tcell.WheelUp != 0 {
						delta = 3
					}
					return true, tab.ScrollBy(delta, false)
				}
			}
			return true, false
		}
		if pressed {
			for i := len(a.popupClicks) - 1; i >= 0; i-- {
				if a.popupClicks[i].rect.Contains(x, y) {
					a.popupClicks[i].run(a)
					return true, true
				}
			}
			if fpDesc.Rect.Contains(x, y) && mods&(tcell.ModCtrl|tcell.ModMeta) != 0 {
				v := a.termUI.termView(fpDesc.ID)
				if tab := paneTerminalPort(fp); tab != nil && v.lastInnerRect.Contains(x, y) {
					col := x - v.lastInnerRect.X
					row := y - v.lastInnerRect.Y
					if linkURL := tab.HyperlinkAt(col, row); linkURL != "" {
						a.termUI.openTerminalURL(linkURL)
						return true, true
					}
				}
			}
		}
		return true, false
	}

	return false, false
}
