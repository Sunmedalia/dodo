package app

import (
	"strings"
	"time"

	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"

	"github.com/gdamore/tcell/v3"
)

const doubleClickWindow = 400 * time.Millisecond

func (m *WorkbenchModel) isDragActive() bool {
	return m.draggingSidebar || m.ops.draggingSidebarScroll || m.dragTab.active || m.paneDrag.active || m.sel.dragging || m.splitView.DraggingDivider != ""
}

func (m *WorkbenchModel) cancelActiveDrags() runtime.Cmd {
	var cmds []runtime.Cmd
	if m.draggingSidebar {
		m.draggingSidebar = false
		m.hoverSidebarEdge = false
		cmds = append(cmds, m.syncPaneGeometries(true))
	}
	m.ops.draggingSidebarScroll = false
	m.sidebarDragScrollSec = -1
	if m.splitView.DraggingDivider != "" {
		if m.dragDividerSnapshot != nil && m.dragDividerSnapshot.Node != nil {
			m.dragDividerSnapshot.Node.Ratio = m.lastSentSplitRatio
		}
		m.splitView.DraggingDivider = ""
		m.dragDividerSnapshot = nil
		m.lastSentSplitDivID = ""
	}
	if m.dragTab.active {
		dt := m.dragTab
		m.dragTab = tabDragState{}
		m.tabDrop = dropTarget{}
		if dt.dragging && dt.curIndex != dt.origIndex {
			m.store.MoveLocalTab(dt.wsID, dt.tabID, dt.origIndex)
		}
	}
	m.paneDrag = paneDragState{}
	m.clearShellSelection()
	m.mouseCapturePaneUID = ""
	return runtime.Batch(cmds...)
}

func (m *WorkbenchModel) finishActiveDrags() runtime.Cmd {
	var cmds []runtime.Cmd
	if m.draggingSidebar {
		m.draggingSidebar = false
		m.hoverSidebarEdge = false
		m.persistSidebarState()
		cmds = append(cmds, m.syncPaneGeometries(true))
	}
	m.ops.draggingSidebarScroll = false
	m.sidebarDragScrollSec = -1
	if m.splitView.DraggingDivider != "" {
		m.splitView.DraggingDivider = ""
		m.applyOptimisticSplitRatio(m.dragDividerSnapshot)
		cmds = append(cmds, m.emitSplitRatioIfChanged(m.dragDividerSnapshot, true), m.syncPaneGeometries(true))
		m.dragDividerSnapshot = nil
		m.lastSentSplitDivID = ""
	}
	if m.dragTab.active {
		dt := m.dragTab
		m.dragTab = tabDragState{}
		if m.tabDrop.kind == dropMergeTab {
			cmds = append(cmds, m.finishTabCanvasDrop(dt))
		} else if dt.dragging && dt.curIndex != dt.origIndex {
			cmds = append(cmds, m.emitMoveTab(dt))
		}
	}
	if m.paneDrag.active {
		cmds = append(cmds, m.finishPaneDrag())
	}
	if m.sel.dragging || m.sel.armed {
		cmds = append(cmds, m.finishShellSelection())
	}
	m.mouseCapturePaneUID = ""
	return runtime.Batch(cmds...)
}

func (m *WorkbenchModel) handleMouse(msg runtime.MouseMsg) runtime.Cmd {
	ev := msg.EventMouse
	if ev == nil {
		return nil
	}

	x, y := ev.Position()
	m.hoverX = x
	m.hoverY = y
	m.hasHover = true

	btns := ev.Buttons()
	primary := btns&tcell.ButtonPrimary != 0
	secondary := btns&tcell.ButtonSecondary != 0
	anyClick := btns&(tcell.ButtonPrimary|tcell.ButtonMiddle|tcell.ButtonSecondary) != 0
	wasPrimary := m.primaryDown
	m.primaryDown = primary
	justPressed := primary && !wasPrimary
	if anyClick {
		m.prefixArmed = false
	}

	// 1. Active modal overlays or context menus capture mouse events exclusively.
	if m.overlay != overlayNone {
		return m.handleOverlayMouse(ev, justPressed)
	}

	// 2. Continue active sidebar right-edge resize drag (drag past x<=10 collapses sidebar; sync PTYs once on release).
	if m.draggingSidebar {
		if !primary {
			m.draggingSidebar = false
			m.hoverSidebarEdge = false
			m.persistSidebarState()
			return m.syncPaneGeometries(true)
		}
		if x <= 10 {
			m.store.SidebarOpen = false
			m.sidebarFocused = false
		} else {
			m.store.SidebarOpen = true
			m.store.SetSidebarWidth(x)
		}
		return nil
	}

	// 2b. Continue active sidebar scrollbar thumb drag.
	if m.ops.draggingSidebarScroll {
		if !primary {
			m.ops.draggingSidebarScroll = false
			m.sidebarDragScrollSec = -1
			return nil
		}
		if m.sidebarDragScrollSec >= 0 {
			m.scrollSidebarSectionToTrackY(m.sidebarDragScrollSec, y)
		} else {
			m.scrollSidebarToTrackY(y)
		}
		return nil
	}

	// 3. Continue active BSP split divider live drag (local 60fps updates; commit once on release).
	if m.splitView.DraggingDivider != "" {
		m.splitView.HandleMouse(ev, m.hits)
		if m.splitView.DraggingDivider == "" {
			m.applyOptimisticSplitRatio(m.dragDividerSnapshot)
			ratioCmd := m.emitSplitRatioIfChanged(m.dragDividerSnapshot, true)
			m.dragDividerSnapshot = nil
			m.lastSentSplitDivID = ""
			return runtime.Batch(ratioCmd, m.syncPaneGeometries(true))
		}
		return nil
	}

	// 4. Continue active TopBar tab drag-to-reorder or tab-to-canvas merge.
	if m.dragTab.active {
		if !primary {
			dt := m.dragTab
			m.dragTab = tabDragState{}
			if m.tabDrop.kind == dropMergeTab {
				return m.finishTabCanvasDrop(dt)
			}
			if dt.dragging && dt.curIndex != dt.origIndex {
				return m.emitMoveTab(dt)
			}
			if dt.switchOnRelease {
				if ws := m.workspaceByID(dt.wsID); ws != nil {
					for _, tab := range ws.Tabs {
						if tab.ID == dt.tabID {
							return m.switchToTab(ws, tab)
						}
					}
				}
			}
			return nil
		}
		m.updateTabCanvasDrop(x, y)
		if m.tabDrop.kind == dropNone {
			m.updateTabDrag(x)
		}
		return nil
	}

	// 4b. Continue active Pane Header drag-and-drop (split/swap/root/break/join).
	if m.paneDrag.active {
		if !primary {
			return m.finishPaneDrag()
		}
		m.updatePaneDrag(x, y)
		return nil
	}

	// 4c. Continue unified shell text selection drag (release copies to clipboard;
	// simple click without drag replays deferred press + release to the owning pane).
	if m.sel.armed || m.sel.dragging {
		if !primary {
			wasDrag := m.sel.dragging
			deferredEv := m.sel.pendingPress
			deferredUID := m.sel.pendingPressUID
			selCmd := m.finishShellSelection()
			if wasDrag {
				var releaseCmd runtime.Cmd
				if capUID := m.mouseCapturePaneUID; capUID != "" {
					m.mouseCapturePaneUID = ""
					releaseCmd = m.forwardToPaneUID(capUID, runtime.MouseMsg{
						EventMouse: tcell.NewEventMouse(x, y, tcell.ButtonNone, tcell.ModNone),
					})
				}
				return runtime.Batch(releaseCmd, selCmd)
			}
			if deferredEv != nil && deferredUID != "" {
				pressCmd := m.forwardToPaneUID(deferredUID, runtime.MouseMsg{EventMouse: deferredEv})
				relCmd := m.forwardToPaneUID(deferredUID, msg)
				return runtime.Batch(pressCmd, relCmd)
			}
		} else {
			wasDrag := m.sel.dragging
			scrollCmd := m.updateShellSelectionDrag(x, y)
			if m.sel.dragging {
				var releaseCmd runtime.Cmd
				if !wasDrag && m.mouseCapturePaneUID != "" {
					capUID := m.mouseCapturePaneUID
					m.mouseCapturePaneUID = ""
					releaseCmd = m.forwardToPaneUID(capUID, runtime.MouseMsg{
						EventMouse: tcell.NewEventMouse(x, y, tcell.ButtonNone, tcell.ModNone),
					})
				}
				return runtime.Batch(releaseCmd, scrollCmd)
			}
			if m.sel.pendingPress != nil {
				return nil
			}
		}
	}

	// 5. Continue active pane mouse capture (drag selection, release, SGR mouse tracking)
	// until button release even if the pointer crosses onto shell chrome.
	if m.mouseCapturePaneUID != "" {
		uid := m.mouseCapturePaneUID
		if !anyClick {
			m.mouseCapturePaneUID = ""
		}
		return m.forwardToPaneUID(uid, msg)
	}

	// 6. Mouse wheel events: swallow when floating popup covers outside clicks,
	// sidebar scrolls independently, otherwise route to pane under cursor.
	if btns&(tcell.WheelUp|tcell.WheelDown|tcell.WheelLeft|tcell.WheelRight) != 0 {
		if m.floatingBoxRect.W > 0 && !m.floatingBoxRect.Contains(x, y) {
			return nil
		}
		if m.sidebarRect.W > 0 && m.sidebarRect.Contains(x, y) {
			delta := 0
			if btns&tcell.WheelUp != 0 {
				delta = -3
			} else if btns&tcell.WheelDown != 0 {
				delta = 3
			}
			if delta != 0 {
				if m.usesStackedSidebar() {
					if sec := m.sidebarSectionAtY(y); sec >= 0 {
						m.scrollSidebarSection(sec, delta)
					}
				} else {
					m.scrollSidebar(delta)
				}
			}
			return nil
		}
		if target, ok := m.hits.Hit(x, y); ok && m.isShellOwnedHit(target) {
			return nil
		}
		if uid := m.paneUIDAtPoint(x, y); uid != "" {
			return m.forwardToPaneUID(uid, msg)
		}
		return nil
	}

	// 7. Buttonless motion updates hover highlight across chrome, dividers, sidebar & panes.
	if !anyClick {
		target, ok := m.hits.Hit(x, y)
		if ok {
			m.hoverHitID = target.ID
		} else {
			m.hoverHitID = ""
		}
		m.hoverSidebarEdge = ok && target.Kind == render.HitSidebarEdge
		m.splitView.HandleMouse(ev, m.hits)
		if ok && m.isShellOwnedHit(target) {
			return nil
		}
		if target, ok := m.hits.Hit(x, y); ok && m.isShellOwnedHit(target) {
			return nil
		}
		if uid := m.paneUIDAtPoint(x, y); uid != "" {
			return m.forwardToPaneUID(uid, msg)
		}
		return nil
	}

	// 8. Right-click contextual menus on TopBar tabs, Pane headers, Sidebar items, and TopBar split buttons.
	target, ok := m.hits.Hit(x, y)
	if ok && target.Kind == render.HitBackdrop && target.ID == "popup:backdrop" {
		if justPressed {
			// Hide running floating popup instead of killing it; close only if already exited.
			if ws := m.store.ActiveWorkspace(); ws != nil && ws.Floating != nil {
				if pm := m.panes[ws.Floating.PaneUID]; pm != nil && strings.Contains(strings.ToUpper(pm.Badge()), "EXITED") {
					return m.closePopup()
				}
			}
			return m.togglePopup()
		}
		return nil
	}
	if secondary && ok {
		if m.handleRightClick(target, x, y) {
			m.ignoreBackdropUntilRelease = true
			return nil
		}
	}

	// Ignore held-primary drag motion that didn't originate from an active drag or pane capture.
	if primary && !justPressed {
		return nil
	}

	// 9. TopBar tab selection, close, "+" new-tab dropdown, double-click rename, and drag-to-reorder start.
	if justPressed && m.topBarRect.Contains(x, y) {
		m.clearShellSelection()
		if tabRes := m.activeTabBar.HandleMouse(ev, m.hits); tabRes.Handled {
			cmd := m.handleTopBarTabClick(tabRes, x, y)
			if m.overlay != overlayNone {
				m.ignoreBackdropUntilRelease = true
			}
			return cmd
		}
	}

	// 10. Shell-owned chrome hits (sidebar edge, chrome pills, pane header buttons, dividers).
	// Consume non-primary clicks as well so right/middle clicks on shell chrome
	// (including the collapsed transient status bar) never bleed into underlying panes.
	if ok && m.isShellOwnedHit(target) {
		if !justPressed {
			return nil
		}
		m.clearShellSelection()
		switch target.Kind {
		case render.HitSidebarEdge:
			m.draggingSidebar = true
			m.hoverSidebarEdge = true
			return nil
		case render.HitScrollTrack:
			if target.ID == "sidebar:scrollbar" {
				m.ops.draggingSidebarScroll = true
				m.sidebarDragScrollSec = -1
				m.scrollSidebarToTrackY(y)
				return nil
			}
			if strings.HasPrefix(target.ID, "sidebar:scrollbar:") && target.Index >= 0 && target.Index < len(stackedSidebarSections) {
				m.ops.draggingSidebarScroll = true
				m.sidebarDragScrollSec = target.Index
				m.scrollSidebarSectionToTrackY(target.Index, y)
				return nil
			}
		case render.HitStatusPill:
			cmd := m.handleStatusPillClick(target, x, y)
			if m.overlay != overlayNone {
				m.ignoreBackdropUntilRelease = true
			}
			return cmd
		case render.HitButton:
			cmd := m.handleButtonClick(target)
			if m.overlay != overlayNone {
				m.ignoreBackdropUntilRelease = true
			}
			return cmd
		case render.HitSidebarItem:
			return m.handleSidebarClick(target)
		case render.HitDivider:
			div, isDiv := target.Data.(kit.SplitDivider)
			if !isDiv || div.Node == nil {
				return nil
			}
			divCopy := div
			m.dragDividerSnapshot = &divCopy
			m.lastSentSplitDivID = divCopy.ID
			m.lastSentSplitRatio = divCopy.Node.Ratio
			m.splitView.HandleMouse(ev, m.hits)
			return nil
		}
	}

	// 11. Route fresh pane clicks (including child widgets & right/middle clicks in terminal) to the owning pane.
	if (justPressed || !primary) && anyClick {
		if uid := m.paneUIDAtPoint(x, y); uid != "" {
			m.sidebarFocused = false
			var cmds []runtime.Cmd
			if cmd := m.focusPaneByUID(uid); cmd != nil {
				cmds = append(cmds, cmd)
			}
			if justPressed {
				if selCmd := m.beginShellSelectionPress(uid, x, y, ev.Modifiers()); selCmd != nil {
					cmds = append(cmds, selCmd)
				}
				if ev.Modifiers()&tcell.ModShift != 0 {
					return runtime.Batch(cmds...)
				}
				if m.sel.armed {
					// Defer forwarding primary press to non-terminal panes until release
					// so starting a drag selection doesn't trigger a click/toggle.
					m.sel.pendingPress = ev
					m.sel.pendingPressUID = uid
					return runtime.Batch(cmds...)
				}
				if m.sel.active {
					// Double/triple click already copied word/line.
					return runtime.Batch(cmds...)
				}
			}
			m.mouseCapturePaneUID = uid
			if cmd := m.forwardToPaneUID(uid, msg); cmd != nil {
				cmds = append(cmds, cmd)
			}
			return runtime.Batch(cmds...)
		}
	}

	return nil
}

func (m *WorkbenchModel) isDoubleClick(id string) bool {
	now := m.now()
	isDouble := id != "" && id == m.lastClickID && now.Sub(m.lastClickAt) <= doubleClickWindow
	if isDouble {
		m.lastClickID = ""
		m.lastClickAt = time.Time{}
		return true
	}
	m.lastClickID = id
	m.lastClickAt = now
	return false
}

func (m *WorkbenchModel) handleRightClick(target render.HitTarget, x, y int) bool {
	switch {
	case target.Kind == render.HitTab && strings.HasPrefix(target.ID, "tab:"):
		if ws := m.store.ActiveWorkspace(); ws != nil && target.Index >= 0 && target.Index < len(ws.Tabs) {
			m.openTabContextMenu(ws, ws.Tabs[target.Index], x, y+1)
			return true
		}
	case strings.HasPrefix(target.ID, "pane:header:"):
		uid := strings.TrimPrefix(target.ID, "pane:header:")
		if info := m.lookupPaneInfo(uid); info != nil {
			m.openPaneContextMenu(*info, x, y+1)
			return true
		}
	case target.Kind == render.HitSidebarItem:
		if row, ok := target.Data.(sidebarRow); ok {
			m.openSidebarContextMenu(row, x, y)
			return true
		}
	case target.ID == "topbar:projects":
		m.openProjectContextMenu(x, y+1)
		return true
	case target.ID == "topbar:split_right" || target.ID == "topbar:split_down":
		if fp := m.store.FocusedPane(); fp != nil {
			m.openPaneContextMenu(*fp, x, y+1)
			return true
		}
	case target.ID == "topbar:perms" || target.ID == "status:approvals":
		_ = m.openAttentionDropdown("perms", x, y+boolInt(target.ID == "topbar:perms"), target.ID == "status:approvals", true)
		return true
	case target.ID == "topbar:working" || target.ID == "status:working" || target.ID == "status:running":
		_ = m.openAttentionDropdown("running", x, y+boolInt(target.ID == "topbar:working"), target.ID != "topbar:working", true)
		return true
	case target.ID == "topbar:done" || target.ID == "status:done":
		_ = m.openAttentionDropdown("done", x, y+boolInt(target.ID == "topbar:done"), target.ID == "status:done", true)
		return true
	}
	return false
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func (m *WorkbenchModel) isShellOwnedHit(target render.HitTarget) bool {
	switch target.Kind {
	case render.HitSidebarEdge, render.HitDivider:
		return true
	case render.HitTab:
		return strings.HasPrefix(target.ID, "topbar:") || strings.HasPrefix(target.ID, "tab:")
	case render.HitStatusPill:
		return strings.HasPrefix(target.ID, "topbar:") || strings.HasPrefix(target.ID, "status:")
	case render.HitScrollTrack:
		return target.ID == "sidebar:scrollbar" || strings.HasPrefix(target.ID, "sidebar:scrollbar:")
	case render.HitButton:
		return target.ID == "popup:close" ||
			strings.HasPrefix(target.ID, "topbar:") ||
			strings.HasPrefix(target.ID, "sidebar:") ||
			strings.HasPrefix(target.ID, "pane:zoom:") ||
			strings.HasPrefix(target.ID, "pane:hide:") ||
			strings.HasPrefix(target.ID, "pane:close:") ||
			strings.HasPrefix(target.ID, "pane:split_v:") ||
			strings.HasPrefix(target.ID, "pane:split_h:") ||
			strings.HasPrefix(target.ID, "pane:header:")
	case render.HitSidebarItem:
		if _, isShellRow := target.Data.(sidebarRow); isShellRow {
			return true
		}
		return strings.HasPrefix(target.ID, "sidebar:")
	default:
		return false
	}
}
