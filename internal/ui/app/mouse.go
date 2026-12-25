package app

import (
	"fmt"
	"math"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

func (m *WorkbenchModel) handleMouse(msg runtime.MouseMsg) runtime.Cmd {
	ev := msg.EventMouse
	if ev == nil {
		return nil
	}

	// 1. Clicking a floating toast dismisses it immediately.
	if m.toasts.HandleMouse(ev, m.hits) {
		return nil
	}

	// 2. Active modal overlays capture mouse events exclusively.
	if m.overlay != overlayNone {
		return m.handleOverlayMouse(ev)
	}

	x, y := ev.Position()
	btns := ev.Buttons()
	primary := btns&tcell.ButtonPrimary != 0
	anyClick := btns&(tcell.ButtonPrimary|tcell.ButtonMiddle|tcell.ButtonSecondary) != 0

	// 3. Continue active sidebar right-edge resize drag.
	if m.draggingSidebar {
		if !primary {
			m.draggingSidebar = false
			return m.syncPaneGeometries(false)
		}
		m.store.SetSidebarWidth(x)
		return m.syncPaneGeometries(false)
	}

	// 4. Continue active BSP split divider live drag.
	if m.splitView.DraggingDivider != "" {
		res := m.splitView.HandleMouse(ev, m.hits)
		if m.splitView.DraggingDivider == "" {
			ratioCmd := m.emitSplitRatioIfChanged(m.dragDividerSnapshot, true)
			m.dragDividerSnapshot = nil
			m.lastSentSplitDivID = ""
			return runtime.Batch(ratioCmd, m.syncPaneGeometries(false))
		}
		if res.Resized {
			return runtime.Batch(m.emitSplitRatioIfChanged(m.dragDividerSnapshot, false), m.syncPaneGeometries(false))
		}
		return nil
	}

	// 5. Continue active pane mouse capture (drag selection, release, SGR mouse tracking).
	if m.mouseCapturePaneUID != "" {
		uid := m.mouseCapturePaneUID
		if !anyClick {
			m.mouseCapturePaneUID = ""
			return m.forwardToPaneUID(uid, msg)
		}
		target, ok := m.hits.Hit(x, y)
		if ok && m.isShellOwnedHit(target) && !m.paneRects[uid].Contains(x, y) {
			m.mouseCapturePaneUID = ""
		} else {
			return m.forwardToPaneUID(uid, msg)
		}
	}

	// 6. Mouse wheel events route to the pane under the cursor.
	if btns&(tcell.WheelUp|tcell.WheelDown|tcell.WheelLeft|tcell.WheelRight) != 0 {
		if uid := m.paneUIDAtPoint(x, y); uid != "" {
			return m.forwardToPaneUID(uid, msg)
		}
		return nil
	}

	// 7. Buttonless motion updates divider & sidebar-edge hover highlights and
	// forwards hover motion to the pane under cursor when not on shell chrome.
	if !anyClick {
		target, ok := m.hits.Hit(x, y)
		m.hoverSidebarEdge = ok && target.Kind == render.HitSidebarEdge
		m.splitView.HandleMouse(ev, m.hits)
		if ok && m.isShellOwnedHit(target) {
			return nil
		}
		if uid := m.paneUIDAtPoint(x, y); uid != "" {
			return m.forwardToPaneUID(uid, msg)
		}
		return nil
	}

	// 8. Click dispatch: TopBar tabs & shell-owned chrome first, then panes.
	if primary && m.topBarRect.Contains(x, y) {
		if tabRes := m.activeTabBar.HandleMouse(ev, m.hits); tabRes.Handled {
			return m.handleTopBarTabClick(tabRes)
		}
	}

	target, ok := m.hits.Hit(x, y)
	if ok && primary && m.isShellOwnedHit(target) {
		switch target.Kind {
		case render.HitSidebarEdge:
			m.draggingSidebar = true
			m.hoverSidebarEdge = true
			return nil
		case render.HitStatusPill:
			return m.handleStatusPillClick(target.ID)
		case render.HitButton:
			return m.handleButtonClick(target.ID)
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
			res := m.splitView.HandleMouse(ev, m.hits)
			if res.Resized {
				return runtime.Batch(m.emitSplitRatioIfChanged(m.dragDividerSnapshot, false), m.syncPaneGeometries(false))
			}
			return nil
		}
	}

	// Route any pane click (including clicks on pane-internal buttons, list rows,
	// composer inputs, diff controls, or terminal cells) to the owning pane.
	if uid := m.paneUIDAtPoint(x, y); uid != "" {
		m.mouseCapturePaneUID = uid
		var cmds []runtime.Cmd
		if cmd := m.focusPaneByUID(uid); cmd != nil {
			cmds = append(cmds, cmd)
		}
		if cmd := m.forwardToPaneUID(uid, msg); cmd != nil {
			cmds = append(cmds, cmd)
		}
		return runtime.Batch(cmds...)
	}

	return nil
}

func (m *WorkbenchModel) isShellOwnedHit(target render.HitTarget) bool {
	switch target.Kind {
	case render.HitSidebarEdge, render.HitDivider:
		return true
	case render.HitTab:
		return strings.HasPrefix(target.ID, "topbar:") || strings.HasPrefix(target.ID, "tab:")
	case render.HitStatusPill:
		return target.ID == "topbar:workspace" || target.ID == "topbar:theme" ||
			target.ID == "status:palette" || target.ID == "status:help"
	case render.HitButton:
		return target.ID == "popup:close" ||
			strings.HasPrefix(target.ID, "pane:zoom:") ||
			strings.HasPrefix(target.ID, "pane:close:")
	case render.HitSidebarItem:
		if _, isShellRow := target.Data.(sidebarRow); isShellRow {
			return true
		}
		return strings.HasPrefix(target.ID, "sidebar:")
	default:
		return false
	}
}

func (m *WorkbenchModel) handleTopBarTabClick(res kit.TabClickResult) runtime.Cmd {
	ws := m.store.ActiveWorkspace()
	if ws == nil || res.Index < 0 || res.Index >= len(ws.Tabs) {
		return nil
	}
	tab := ws.Tabs[res.Index]
	if res.Close {
		wsRef := m.activeWorkspaceRef()
		tabRef := tab.Ref
		if tabRef == "" {
			if tab.Index > 0 {
				tabRef = fmt.Sprintf("t%d", tab.Index)
			} else {
				tabRef = fmt.Sprintf("t%d", tab.ID)
			}
		}
		return store.CloseTabCmd(m.opts.Client, wsRef, tabRef, false)
	}
	return m.switchToTab(ws, tab)
}

func (m *WorkbenchModel) handleStatusPillClick(id string) runtime.Cmd {
	switch id {
	case "topbar:workspace":
		m.openWorkspaceSwitcher()
	case "topbar:theme":
		return m.cycleTheme()
	case "status:palette":
		m.openCommandPalette()
	case "status:help":
		m.openHelpModal()
	}
	return nil
}

func (m *WorkbenchModel) handleButtonClick(id string) runtime.Cmd {
	switch {
	case id == "popup:close":
		return m.closePopup()
	case strings.HasPrefix(id, "pane:zoom:"):
		uid := strings.TrimPrefix(id, "pane:zoom:")
		return m.toggleZoomPane(uid)
	case strings.HasPrefix(id, "pane:close:"):
		uid := strings.TrimPrefix(id, "pane:close:")
		return store.ClosePaneCmd(m.opts.Client, uid)
	}
	return nil
}

func (m *WorkbenchModel) paneUIDFromHit(target render.HitTarget) string {
	if s, ok := target.Data.(string); ok && s != "" {
		return s
	}
	if paneID, ok := target.Data.(int); ok && paneID > 0 {
		if p := m.store.PaneByID(paneID); p != nil {
			return p.UID
		}
	}
	if target.Index > 0 {
		if p := m.store.PaneByID(target.Index); p != nil {
			return p.UID
		}
	}
	return ""
}

func (m *WorkbenchModel) paneUIDAtPoint(x, y int) string {
	if ws := m.store.ActiveWorkspace(); ws != nil && ws.Floating != nil && ws.Floating.Visible && m.floatingBoxRect.Contains(x, y) {
		return ws.Floating.PaneUID
	}
	if target, ok := m.hits.Hit(x, y); ok && target.Kind == render.HitPane {
		if uid := m.paneUIDFromHit(target); uid != "" {
			return uid
		}
	}
	for uid, rect := range m.paneRects {
		if rect.Contains(x, y) {
			return uid
		}
	}
	for id, rect := range m.splitView.LastLayout().Leaves {
		if rect.Contains(x, y) {
			if p := m.store.PaneByID(id); p != nil && p.UID != "" {
				return p.UID
			}
		}
	}
	return ""
}

func (m *WorkbenchModel) emitSplitRatioIfChanged(div *kit.SplitDivider, forceFinal bool) runtime.Cmd {
	if div == nil || div.Node == nil {
		return nil
	}
	ratio := layout.ClampRatio(div.Node.Ratio)
	if !forceFinal && div.ID == m.lastSentSplitDivID && math.Abs(ratio-m.lastSentSplitRatio) < 1e-4 {
		return nil
	}
	if forceFinal && div.ID == m.lastSentSplitDivID && math.Abs(ratio-m.lastSentSplitRatio) < 1e-6 {
		return nil
	}
	req, ok := buildSetSplitRatioReq(m.store.ActiveWorkspace(), m.store.ActiveTab(), div)
	if !ok {
		return nil
	}
	m.lastSentSplitDivID = div.ID
	m.lastSentSplitRatio = ratio
	if m.opts.Client.Surface == nil {
		return nil
	}
	return store.SetSplitRatioCmd(m.opts.Client, req)
}

func buildSetSplitRatioReq(ws *appport.WorkspaceInfo, tab *appport.TabInfo, div *kit.SplitDivider) (appport.SetSplitRatioRequest, bool) {
	if div == nil || div.Node == nil {
		return appport.SetSplitRatioRequest{}, false
	}
	leftIDs := div.Node.Left.LeafIDs()
	rightIDs := div.Node.Right.LeafIDs()
	if len(leftIDs) == 0 || len(rightIDs) == 0 {
		return appport.SetSplitRatioRequest{}, false
	}
	axis := "horizontal"
	if div.Axis == layout.SplitVertical {
		axis = "vertical"
	}
	req := appport.SetSplitRatioRequest{
		Axis:        axis,
		Ratio:       layout.ClampRatio(div.Node.Ratio),
		LeftPaneID:  leftIDs[0],
		RightPaneID: rightIDs[0],
	}
	if ws != nil {
		if ws.Ref != "" {
			req.Workspace = ws.Ref
		} else if ws.ID > 0 {
			req.Workspace = fmt.Sprintf("w%d", ws.ID)
		}
	}
	if tab != nil {
		if tab.Ref != "" {
			req.Tab = tab.Ref
		} else if tab.Index > 0 {
			req.Tab = fmt.Sprintf("t%d", tab.Index)
		}
	}
	return req, true
}
