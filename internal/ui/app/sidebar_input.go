package app

import (
	"fmt"
	"strings"

	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

func (m *WorkbenchModel) sidebarAgentsTabLabel() string {
	if perms, _, done, _ := m.globalLiveCounts(); perms > 0 {
		return fmt.Sprintf("Agents·%d", perms)
	} else if done > 0 {
		return fmt.Sprintf("Agents·%d", done)
	}
	return "Agents"
}

func (m *WorkbenchModel) sidebarModeDropdownLabel(agLabel string) string {
	chev := m.asciiGlyph("▾", "v")
	switch m.sidebarMode {
	case sidebarModeAgents:
		return agLabel + " " + chev
	case sidebarModeGroups:
		return m.sidebarGroupsTabLabel() + " " + chev
	default:
		return "Spaces " + chev
	}
}

func (m *WorkbenchModel) openSidebarModeDropdown(anchorX, anchorY int) {
	agDet := ""
	if perms, running, done, _ := m.globalLiveCounts(); perms > 0 {
		agDet = fmt.Sprintf("⚠ %d", perms)
	} else if running > 0 {
		agDet = fmt.Sprintf("● %d", running)
	} else if done > 0 {
		agDet = fmt.Sprintf("✓ %d", done)
	}
	grpDet := ""
	if paused := m.sidebarGroupsPausedCount(); paused > 0 {
		grpDet = fmt.Sprintf("%s %d paused", m.asciiGlyph("⚠", "!"), paused)
	}
	items := []kit.MenuItem{
		{ID: "sidebar:mode:spaces", Label: "Spaces", Checked: m.sidebarMode == sidebarModeSpaces},
		{ID: "sidebar:mode:agents", Label: "Agents", Detail: agDet, Checked: m.sidebarMode == sidebarModeAgents},
		{ID: "sidebar:mode:groups", Label: "Groups", Detail: grpDet, Checked: m.sidebarMode == sidebarModeGroups},
	}
	m.contextMenu.Open("View", anchorX, anchorY, false, items)
	m.overlay = overlayMenu
}

func (m *WorkbenchModel) isSidebarRowHovered(row sidebarRow) bool {
	if m.hoverHitID == "" {
		return false
	}
	if m.hoverHitID == row.ID {
		return true
	}
	switch row.Kind {
	case sidebarRowWorkspace:
		return m.hoverHitID == fmt.Sprintf("sidebar:toggle:%d", row.WorkspaceID) ||
			m.hoverHitID == fmt.Sprintf("sidebar:close:ws:%d", row.WorkspaceID)
	case sidebarRowTab:
		return m.hoverHitID == fmt.Sprintf("sidebar:close:tab:%d:%d", row.WorkspaceID, row.TabID) ||
			m.hoverHitID == fmt.Sprintf("sidebar:toggle:tab:%d:%d", row.WorkspaceID, row.TabID)
	case sidebarRowPane:
		return row.PaneUID != "" && m.hoverHitID == "sidebar:close:pane:"+row.PaneUID
	}
	return false
}

func (m *WorkbenchModel) handleSidebarButtonClick(id string, index int) (runtime.Cmd, bool) {
	if rest, ok := strings.CutPrefix(id, "sidebar:close:ws:"); ok {
		var wsID int
		if _, err := fmt.Sscanf(rest, "%d", &wsID); err == nil {
			if ws := m.workspaceByID(wsID); ws != nil {
				return m.requestCloseWorkspace(*ws), true
			}
		} else if ws := m.workspaceByID(index); ws != nil {
			return m.requestCloseWorkspace(*ws), true
		}
		return nil, true
	}
	if id == "sidebar:scroll:up" {
		m.scrollSidebar(-3)
		return nil, true
	}
	if id == "sidebar:scroll:down" {
		m.scrollSidebar(3)
		return nil, true
	}
	if id == "sidebar:new_tab" {
		return m.openNewTabPicker(), true
	}
	if id == "sidebar:settings" {
		return m.focusOrSplitKind("config"), true
	}
	if id == "sidebar:find_agent" {
		m.openAgentSwitcher()
		return nil, true
	}
	if id == "sidebar:switch_group" {
		return m.openGroupPaneWithAction("", "switch"), true
	}
	if id == "sidebar:group_policy" {
		gid := m.activeGroupIDForSidebar()
		if gid == "" && len(m.ops.sidebarGroups) > 0 {
			gid = m.ops.sidebarGroups[0].ID
		}
		return m.openGroupPaneWithAction(gid, "policy"), true
	}
	if rest, ok := strings.CutPrefix(id, "sidebar:toggle:tab:"); ok {
		var wsID, tabID int
		if _, err := fmt.Sscanf(rest, "%d:%d", &wsID, &tabID); err == nil {
			m.toggleTabExpanded(wsID, tabID)
			return nil, true
		}
		if ws := m.store.ActiveWorkspace(); ws != nil {
			m.toggleTabExpanded(ws.ID, index)
		}
		return nil, true
	}
	if uid, ok := strings.CutPrefix(id, "sidebar:close:pane:"); ok && uid != "" {
		return m.requestClosePane(uid), true
	}
	if rest, ok := strings.CutPrefix(id, "sidebar:close:tab:"); ok {
		var wsID, tabID int
		if _, err := fmt.Sscanf(rest, "%d:%d", &wsID, &tabID); err == nil {
			if ws := m.workspaceByID(wsID); ws != nil {
				for _, tab := range ws.Tabs {
					if tab.ID == tabID {
						wsRef := ws.Ref
						if wsRef == "" {
							wsRef = fmt.Sprintf("w%d", ws.ID)
						}
						tabRef := tab.Ref
						if tabRef == "" {
							tabRef = fmt.Sprintf("t%d", tab.ID)
						}
						return m.requestCloseTab(wsRef, tabRef, ws.ID, tab.ID), true
					}
				}
			}
		}
		return nil, true
	}
	return nil, false
}

func (m *WorkbenchModel) scrollSidebar(delta int) {
	rows := m.buildSidebarRows()
	listH := max(1, m.sidebarListRect.H)
	if m.sidebarMode == sidebarModeGroups && listH >= 2 {
		listH = max(1, listH/2)
	}
	maxScroll := max(0, len(rows)-listH)
	m.sidebarScroll = max(0, min(maxScroll, m.sidebarScroll+delta))
}

func (m *WorkbenchModel) scrollSidebarToTrackY(y int) {
	r := m.ops.sidebarScrollRect
	total := m.ops.sidebarScrollTotal
	visible := m.ops.sidebarScrollVisible
	if r.H <= 0 || total <= visible {
		return
	}
	trackY := r.Y
	trackH := r.H
	if r.H >= 3 {
		trackY++
		trackH -= 2
	}
	maxOff := max(0, total-visible)
	if trackH <= 1 {
		m.sidebarScroll = 0
		return
	}
	rel := min(max(0, y-trackY), trackH-1)
	m.sidebarScroll = min(maxOff, max(0, rel*maxOff/(trackH-1)))
}

func (m *WorkbenchModel) handleSidebarClick(target render.HitTarget) runtime.Cmd {
	row, ok := target.Data.(sidebarRow)
	if !ok {
		return nil
	}
	m.sidebarFocused = false
	switch row.Kind {
	case sidebarRowWorkspace:
		if ws := m.workspaceByID(row.WorkspaceID); ws != nil {
			if m.isDoubleClick(row.ID) {
				wsRef := ws.Ref
				if wsRef == "" && ws.ID > 0 {
					wsRef = fmt.Sprintf("w%d", ws.ID)
				}
				m.openPromptFor(promptRenameWorkspace, wsRef, "", ws.Title)
				return nil
			}
			if active := m.store.ActiveWorkspace(); active != nil && active.ID == ws.ID && row.Expandable {
				m.toggleWorkspaceExpanded(ws.ID)
				return nil
			}
			return m.switchToWorkspace(*ws)
		}
	case sidebarRowTab:
		if ws := m.workspaceByID(row.WorkspaceID); ws != nil {
			for _, tab := range ws.Tabs {
				if tab.ID == row.TabID {
					if m.isDoubleClick(row.ID) {
						wsRef := ws.Ref
						if wsRef == "" && ws.ID > 0 {
							wsRef = fmt.Sprintf("w%d", ws.ID)
						}
						tabRef := tab.Ref
						if tabRef == "" {
							if tab.Index > 0 {
								tabRef = fmt.Sprintf("t%d", tab.Index)
							} else {
								tabRef = fmt.Sprintf("t%d", tab.ID)
							}
						}
						m.openPromptFor(promptRenameTab, wsRef, tabRef, tab.Title)
						return nil
					}
					return m.switchToTab(ws, tab)
				}
			}
		}
	case sidebarRowPane:
		if row.Hidden {
			m.pendingFocusUID = row.PaneUID
			return store.ShowPaneCmd(m.opts.Client, row.PaneUID)
		}
		return m.focusPaneByUID(row.PaneUID)
	case sidebarRowGroup:
		return m.openGroupPaneWithID(row.GroupID)
	}
	return nil
}

func (m *WorkbenchModel) handleSidebarKey(ev *tcell.EventKey) runtime.Cmd {
	rows := m.buildSidebarRows()
	name := kit.NormalizeKey(ev)
	if cmd, handled := m.handleGroupSidebarKey(name, rows); handled {
		return cmd
	}
	switch name {
	case "escape":
		m.sidebarFocused = false
		return nil
	case "tab":
		switch m.sidebarMode {
		case sidebarModeSpaces:
			m.sidebarMode = sidebarModeAgents
		case sidebarModeAgents:
			m.sidebarMode = sidebarModeGroups
		default:
			m.sidebarMode = sidebarModeSpaces
		}
		m.sidebarIdx = 0
		m.sidebarScroll = 0
		if m.sidebarMode == sidebarModeGroups {
			return m.loadSidebarGroupsCmd()
		}
		return nil
	case "shift+tab":
		switch m.sidebarMode {
		case sidebarModeSpaces:
			m.sidebarMode = sidebarModeGroups
		case sidebarModeGroups:
			m.sidebarMode = sidebarModeAgents
		default:
			m.sidebarMode = sidebarModeSpaces
		}
		m.sidebarIdx = 0
		m.sidebarScroll = 0
		if m.sidebarMode == sidebarModeGroups {
			return m.loadSidebarGroupsCmd()
		}
		return nil
	case "j", "down":
		if len(rows) > 0 && m.sidebarIdx < len(rows)-1 {
			m.sidebarIdx++
			m.keepSidebarSelectionVisible()
		}
		return nil
	case "k", "up":
		if m.sidebarIdx > 0 {
			m.sidebarIdx--
			m.keepSidebarSelectionVisible()
		}
		return nil
	case "g", "home":
		m.sidebarIdx = 0
		m.keepSidebarSelectionVisible()
		return nil
	case "shift+g", "end":
		if len(rows) > 0 {
			m.sidebarIdx = len(rows) - 1
			m.keepSidebarSelectionVisible()
		}
		return nil
	case "pageup":
		m.sidebarIdx = max(0, m.sidebarIdx-max(1, m.sidebarListRect.H/2))
		m.keepSidebarSelectionVisible()
		return nil
	case "pagedown":
		if len(rows) > 0 {
			m.sidebarIdx = min(len(rows)-1, m.sidebarIdx+max(1, m.sidebarListRect.H/2))
			m.keepSidebarSelectionVisible()
		}
		return nil
	case "p":
		m.sidebarShowPanes = !m.sidebarShowPanes
		return nil
	case "space":
		if m.sidebarIdx >= 0 && m.sidebarIdx < len(rows) {
			row := rows[m.sidebarIdx]
			if row.Kind == sidebarRowWorkspace && row.Expandable {
				m.toggleWorkspaceExpanded(row.WorkspaceID)
			} else if row.Kind == sidebarRowTab && row.Expandable {
				m.toggleTabExpanded(row.WorkspaceID, row.TabID)
			}
		}
		return nil
	case "/":
		m.sidebarFocused = false
		switch m.sidebarMode {
		case sidebarModeAgents:
			m.openAgentSwitcher()
		case sidebarModeGroups:
			return m.openGroupPaneWithAction("", "switch")
		default:
			m.openJumpPanePicker()
		}
		return nil
	case "left", "h":
		if m.sidebarMode == sidebarModeAgents {
			m.sidebarMode = sidebarModeSpaces
			m.sidebarIdx = 0
			m.sidebarScroll = 0
			return nil
		}
		if m.sidebarIdx >= 0 && m.sidebarIdx < len(rows) {
			row := rows[m.sidebarIdx]
			if row.Kind == sidebarRowWorkspace && row.Expanded {
				m.sidebarExpanded[row.WorkspaceID] = false
			} else if row.Kind == sidebarRowTab && row.Expanded {
				m.sidebarTabExpanded[[2]int{row.WorkspaceID, row.TabID}] = false
			} else if row.Kind == sidebarRowPane && row.TabID > 0 {
				jumped := false
				for i := m.sidebarIdx - 1; i >= 0; i-- {
					if rows[i].Kind == sidebarRowTab && rows[i].WorkspaceID == row.WorkspaceID && rows[i].TabID == row.TabID {
						m.sidebarIdx = i
						m.keepSidebarSelectionVisible()
						jumped = true
						break
					}
					if rows[i].Kind == sidebarRowWorkspace && rows[i].WorkspaceID == row.WorkspaceID {
						m.sidebarIdx = i
						m.keepSidebarSelectionVisible()
						jumped = true
						break
					}
				}
				if !jumped {
					for i := m.sidebarIdx - 1; i >= 0; i-- {
						if rows[i].Kind == sidebarRowWorkspace && rows[i].WorkspaceID == row.WorkspaceID {
							m.sidebarIdx = i
							m.keepSidebarSelectionVisible()
							break
						}
					}
				}
			} else if row.Kind != sidebarRowWorkspace {
				for i := m.sidebarIdx - 1; i >= 0; i-- {
					if rows[i].Kind == sidebarRowWorkspace && rows[i].WorkspaceID == row.WorkspaceID {
						m.sidebarIdx = i
						m.keepSidebarSelectionVisible()
						break
					}
				}
			}
		}
		return nil
	case "right", "l":
		if m.sidebarIdx >= 0 && m.sidebarIdx < len(rows) {
			row := rows[m.sidebarIdx]
			if row.Kind == sidebarRowWorkspace && row.Expandable && !row.Expanded {
				m.sidebarExpanded[row.WorkspaceID] = true
			} else if row.Kind == sidebarRowTab && row.Expandable && !row.Expanded {
				m.sidebarTabExpanded[[2]int{row.WorkspaceID, row.TabID}] = true
			} else {
				m.sidebarFocused = false
			}
		}
		return nil
	case "enter":
		if m.sidebarIdx >= 0 && m.sidebarIdx < len(rows) {
			return m.handleSidebarClick(render.HitTarget{Data: rows[m.sidebarIdx]})
		}
		return nil
	case "n":
		m.sidebarFocused = false
		if m.sidebarMode == sidebarModeGroups {
			return m.openCreateGroupForm()
		}
		if m.sidebarMode == sidebarModeAgents {
			return m.openNewTabPicker()
		}
		m.openNewWorkspaceForm(false)
		return nil
	case "t":
		m.sidebarFocused = false
		wsRef := m.activeWorkspaceRef()
		if m.sidebarIdx >= 0 && m.sidebarIdx < len(rows) {
			if ws := m.workspaceByID(rows[m.sidebarIdx].WorkspaceID); ws != nil && ws.Ref != "" {
				wsRef = ws.Ref
			}
		}
		return m.openNewTabPickerFor(wsRef)
	case "x", "delete":
		m.sidebarFocused = false
		if m.sidebarIdx >= 0 && m.sidebarIdx < len(rows) {
			row := rows[m.sidebarIdx]
			switch row.Kind {
			case sidebarRowWorkspace:
				if ws := m.workspaceByID(row.WorkspaceID); ws != nil {
					return m.requestCloseWorkspace(*ws)
				}
			case sidebarRowTab:
				if ws := m.workspaceByID(row.WorkspaceID); ws != nil {
					wsRef := ws.Ref
					if wsRef == "" {
						wsRef = fmt.Sprintf("w%d", ws.ID)
					}
					for _, tab := range ws.Tabs {
						if tab.ID == row.TabID {
							tabRef := tab.Ref
							if tabRef == "" {
								tabRef = fmt.Sprintf("t%d", tab.ID)
							}
							return m.requestCloseTab(wsRef, tabRef, ws.ID, tab.ID)
						}
					}
				}
			case sidebarRowPane:
				return m.requestClosePane(row.PaneUID)
			}
		}
		return nil
	case "r":
		m.sidebarFocused = false
		if m.sidebarIdx >= 0 && m.sidebarIdx < len(rows) {
			row := rows[m.sidebarIdx]
			switch row.Kind {
			case sidebarRowGroup:
				return m.openGroupPaneWithID(row.GroupID)
			case sidebarRowPane:
				m.openPromptRenamePane(row.PaneUID, strings.TrimSuffix(row.Label, " (hidden)"))
				return nil
			case sidebarRowWorkspace:
				if ws := m.workspaceByID(row.WorkspaceID); ws != nil {
					wsRef := ws.Ref
					if wsRef == "" && ws.ID > 0 {
						wsRef = fmt.Sprintf("w%d", ws.ID)
					}
					m.openPromptFor(promptRenameWorkspace, wsRef, "", ws.Title)
					return nil
				}
			case sidebarRowTab:
				if ws := m.workspaceByID(row.WorkspaceID); ws != nil {
					wsRef := ws.Ref
					if wsRef == "" && ws.ID > 0 {
						wsRef = fmt.Sprintf("w%d", ws.ID)
					}
					for _, tab := range ws.Tabs {
						if tab.ID == row.TabID {
							tabRef := tab.Ref
							if tabRef == "" {
								if tab.Index > 0 {
									tabRef = fmt.Sprintf("t%d", tab.Index)
								} else {
									tabRef = fmt.Sprintf("t%d", tab.ID)
								}
							}
							m.openPromptFor(promptRenameTab, wsRef, tabRef, tab.Title)
							return nil
						}
					}
				}
			}
		}
		if m.sidebarMode == sidebarModeGroups {
			return m.loadSidebarGroupsCmd()
		}
		if m.sidebarMode == sidebarModeSpaces {
			m.openPrompt(promptRenameWorkspace)
		}
		return nil
	}
	return nil
}

func (m *WorkbenchModel) keepSidebarSelectionVisible() {
	listH := max(1, m.sidebarListRect.H)
	if m.sidebarMode == sidebarModeGroups && listH >= 2 {
		listH = max(1, listH/2)
	}
	if m.sidebarIdx < m.sidebarScroll {
		m.sidebarScroll = m.sidebarIdx
	} else if m.sidebarIdx >= m.sidebarScroll+listH {
		m.sidebarScroll = m.sidebarIdx - listH + 1
	}
}
