package app

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
)

func (m *WorkbenchModel) handleTopBarTabClick(res kit.TabClickResult, x, y int) runtime.Cmd {
	if res.Overflow {
		m.openTabOverflowMenu(x, y+1)
		return nil
	}
	if res.NewTab {
		return m.openNewTabDropdown(x, y+1)
	}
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
		return m.requestCloseTab(wsRef, tabRef, ws.ID, tab.ID)
	}
	activeTab := m.store.ActiveTab()
	isSameActive := activeTab != nil && activeTab.ID == tab.ID
	isDouble := m.isDoubleClick(res.ID)
	if isSameActive && isDouble {
		m.openPrompt(promptRenameTab)
		return nil
	}
	if len(ws.Tabs) > 1 {
		m.dragTab = tabDragState{
			active:          true,
			wsID:            ws.ID,
			tabID:           tab.ID,
			startX:          x,
			lastX:           x,
			origIndex:       res.Index,
			curIndex:        res.Index,
			switchOnRelease: !isSameActive,
		}
		// Defer switching inactive tabs until release (when not dragged onto the canvas)
		// so dragging an inactive tab onto the active tab's canvas merges it cleanly.
		if !isSameActive {
			return nil
		}
	}
	return m.switchToTab(ws, tab)
}

func (m *WorkbenchModel) updateTabDrag(x int) {
	stepDX := x - m.dragTab.lastX
	m.dragTab.lastX = x
	if !m.dragTab.dragging {
		dx := x - m.dragTab.startX
		if dx < 0 {
			dx = -dx
		}
		if dx < 2 {
			return
		}
		m.dragTab.dragging = true
		m.lastClickID = ""
		m.lastClickAt = time.Time{}
	}
	rects := m.activeTabBar.ItemRects()
	if len(rects) < 2 {
		return
	}
	lo := m.activeTabBar.WindowOffset()
	curIdx := m.dragTab.curIndex
	targetIdx := -1
	for i, r := range rects {
		if x >= r.X && x < r.X+r.W {
			targetIdx = lo + i
			break
		}
	}
	if targetIdx < 0 {
		if x < rects[0].X {
			targetIdx = lo
		} else if last := rects[len(rects)-1]; x >= last.X+last.W {
			targetIdx = lo + len(rects) - 1
		}
	}
	if targetIdx < 0 || targetIdx == curIdx {
		return
	}
	// Directional gating prevents narrow-vs-wide tab ping-pong oscillation.
	if (targetIdx > curIdx && stepDX <= 0) || (targetIdx < curIdx && stepDX >= 0) {
		return
	}
	if m.store.MoveLocalTab(m.dragTab.wsID, m.dragTab.tabID, targetIdx) {
		m.dragTab.curIndex = targetIdx
	}
}

func (m *WorkbenchModel) emitMoveTab(dt tabDragState) runtime.Cmd {
	if m.opts.Client.Surface == nil || dt.tabID <= 0 {
		return nil
	}
	return store.MoveTabCmd(m.opts.Client, appport.MoveTabRequest{
		Workspace:   m.activeWorkspaceRef(),
		WorkspaceID: dt.wsID,
		TabID:       dt.tabID,
		NewIndex:    dt.curIndex,
	})
}

func (m *WorkbenchModel) applyOptimisticSplitRatio(div *kit.SplitDivider) {
	if div == nil || div.Node == nil {
		return
	}
	leftIDs := div.Node.Left.LeafIDs()
	rightIDs := div.Node.Right.LeafIDs()
	if len(leftIDs) == 0 || len(rightIDs) == 0 {
		return
	}
	m.store.SetLocalSplitRatio(leftIDs[0], rightIDs[0], layout.ClampRatio(div.Node.Ratio))
}

func (m *WorkbenchModel) handleStatusPillClick(target render.HitTarget, x, y int) runtime.Cmd {
	ax := target.Rect.X
	if ax <= 0 {
		ax = x
	}
	ay := target.Rect.Y
	if ay <= 0 {
		ay = y
	}
	switch target.ID {
	case "status:menu":
		m.openMainMenu(ax, ay)
	case "status:unzoom":
		if zUID := m.store.EffectiveZoomPaneUID(); zUID != "" {
			return m.toggleZoomPane(zUID)
		}
	case "status:sync_input":
		return m.toggleSyncInput()
	case "status:lock":
		return m.toggleTermLock()
	case "status:return":
		return m.returnFromNotification()
	case "status:config_err":
		return m.openOrFocusTabKind("config", "Settings")
	case "status:done":
		return m.openAttentionDropdown("done", ax, ay, true, false)
	case "status:recent_done", "topbar:recent_done":
		if recent := m.activeRecentDone(); recent != nil && recent.paneUID != "" {
			uid := recent.paneUID
			m.attention.recentDone = nil
			return m.jumpFromNotification(uid)
		}
	case "status:toast":
		return m.openToastsModal()
	case "status:palette":
		m.openCommandPalette()
	case "status:help":
		m.openHelpModal()
	case "status:reviews":
		return m.focusOrSplitKind("diff")
	case "status:inbox", "topbar:inbox":
		return m.openOrToggleInboxTab()
	case "status:approvals":
		return m.openAttentionDropdown("perms", ax, ay, true, false)
	case "status:running", "status:working":
		return m.openAttentionDropdown("running", ax, ay, true, false)
	case "status:branch":
		return m.openBranchDropdown(ax, ay)
	case "topbar:perms":
		return m.openAttentionDropdown("perms", ax, ay+1, false, false)
	case "topbar:working":
		return m.openAttentionDropdown("running", ax, ay+1, false, false)
	case "topbar:done":
		return m.openAttentionDropdown("done", ax, ay+1, false, false)
	case "topbar:workspace":
		m.openWorkspaceDropdown(ax, ay+1)
	case "topbar:theme":
		m.openThemeDropdown(ax, ay+1)
	}
	return nil
}

func (m *WorkbenchModel) handleButtonClick(target render.HitTarget) runtime.Cmd {
	id := target.ID
	ax, ay := target.Rect.X, target.Rect.Y
	switch {
	case id == "popup:close":
		return m.closePopup()
	case id == "topbar:reconnect", id == "banner:reconnect":
		return m.reconnectNow()
	case id == "topbar:sidebar":
		if m.ops.zenMode {
			m.exitZenMode()
		}
		m.store.ToggleSidebar()
		m.persistSidebarState()
		if !m.store.SidebarOpen {
			m.sidebarFocused = false
		}
		return m.syncPaneGeometries(false)
	case id == "topbar:hide_pane":
		return m.hidePaneWithGroupSupport(m.focusedPaneTarget())
	case id == "topbar:pane_drag":
		if fp := m.store.FocusedPane(); fp != nil {
			if m.isDoubleClick(id) {
				m.openPromptRenamePane(fp.UID, displayPaneTitle(*fp, m.panes[fp.UID]))
				return nil
			}
			m.startPaneDrag(fp.UID, m.hoverX, m.hoverY)
		}
		return nil
	case id == "topbar:workspace":
		m.openWorkspaceDropdown(ax, ay+1)
	case id == "topbar:projects":
		return m.openProjectsModal()
	case id == "topbar:theme":
		m.openThemeDropdown(ax, ay+1)
	case id == "topbar:tab:new":
		return m.openNewTabDropdown(ax, ay+1)
	case id == "topbar:unzoom":
		if zUID := m.store.EffectiveZoomPaneUID(); zUID != "" {
			return m.toggleZoomPane(zUID)
		}
	case id == "topbar:split_right":
		return m.openSplitDropdown("", "right", ax, ay+1)
	case id == "topbar:split_down":
		return m.openSplitDropdown("", "down", ax, ay+1)
	case id == "sidebar:mode:dropdown":
		m.openSidebarModeDropdown(ax, ay+1)
	case id == "sidebar:mode:spaces":
		return m.selectSidebarMode(sidebarModeSpaces)
	case id == "sidebar:mode:bots":
		return m.selectSidebarMode(sidebarModeBots)
	case id == "sidebar:mode:agents":
		return m.selectSidebarMode(sidebarModeAgents)
	case id == "sidebar:mode:groups":
		return m.selectSidebarMode(sidebarModeGroups)
	case id == "sidebar:inbox":
		return m.openOrToggleInboxTab()
	case id == "sidebar:new_group":
		return m.openCreateGroupForm()
	case id == "sidebar:scroll:up", id == "sidebar:scroll:down",
		strings.HasPrefix(id, "sidebar:scroll:up:"), strings.HasPrefix(id, "sidebar:scroll:down:"),
		strings.HasPrefix(id, "sidebar:section:toggle:"), strings.HasPrefix(id, "sidebar:section:new:"),
		strings.HasPrefix(id, "sidebar:agent:close:pane:"),
		id == "sidebar:new_tab", id == "sidebar:settings",
		id == "sidebar:find_agent", id == "sidebar:switch_group", id == "sidebar:group_policy",
		strings.HasPrefix(id, "sidebar:toggle:tab:"), strings.HasPrefix(id, "sidebar:close:"):
		if cmd, ok := m.handleSidebarButtonClick(id, target.Index, ax, ay); ok {
			return cmd
		}
	case id == "sidebar:new_ws", id == "sidebar:new_ws_top":
		if m.sidebarMode == sidebarModeBots {
			m.openBotProfileForm(nil)
			return nil
		}
		if m.sidebarMode == sidebarModeGroups {
			return m.openCreateGroupForm()
		}
		if m.sidebarMode == sidebarModeAgents {
			return m.openNewAgentDropdown(ax, ay+1)
		}
		m.openNewWorkspaceForm(false)
	case strings.HasPrefix(id, "sidebar:toggle:"):
		m.toggleWorkspaceExpanded(target.Index)
	case strings.HasPrefix(id, "pane:split_v:"):
		uid := strings.TrimPrefix(id, "pane:split_v:")
		return m.openSplitDropdown(uid, "right", ax, ay+1)
	case strings.HasPrefix(id, "pane:split_h:"):
		uid := strings.TrimPrefix(id, "pane:split_h:")
		return m.openSplitDropdown(uid, "down", ax, ay+1)
	case strings.HasPrefix(id, "pane:zoom:"):
		uid := strings.TrimPrefix(id, "pane:zoom:")
		return m.toggleZoomPane(uid)
	case strings.HasPrefix(id, "pane:hide:"):
		uid := strings.TrimPrefix(id, "pane:hide:")
		return m.hidePaneWithGroupSupport(uid)
	case strings.HasPrefix(id, "pane:close:"):
		uid := strings.TrimPrefix(id, "pane:close:")
		return m.requestClosePane(uid)
	case strings.HasPrefix(id, "pane:header:"):
		uid := strings.TrimPrefix(id, "pane:header:")
		m.sidebarFocused = false
		if m.isDoubleClick(id) {
			title := ""
			if info := m.lookupPaneInfo(uid); info != nil {
				title = displayPaneTitle(*info, m.panes[uid])
			}
			m.openPromptRenamePane(uid, title)
			return nil
		}
		m.startPaneDrag(uid, m.hoverX, m.hoverY)
		return m.focusPaneByUID(uid)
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
