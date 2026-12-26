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

func (m *WorkbenchModel) scrollSidebar(delta int) {
	rows := m.buildSidebarRows()
	listH := max(1, m.sidebarListRect.H)
	maxScroll := max(0, len(rows)-listH)
	m.sidebarScroll = max(0, min(maxScroll, m.sidebarScroll+delta))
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
					return m.switchToTab(ws, tab)
				}
			}
		}
	case sidebarRowPane:
		if row.Hidden {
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
	switch name {
	case "escape":
		m.sidebarFocused = false
		return nil
	case "tab", "shift+tab":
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
			}
		}
		return nil
	case "left", "h":
		if m.sidebarIdx >= 0 && m.sidebarIdx < len(rows) {
			row := rows[m.sidebarIdx]
			if row.Kind == sidebarRowWorkspace && row.Expanded {
				m.sidebarExpanded[row.WorkspaceID] = false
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
			m.openCreateGroupForm()
			return nil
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
		m.openNewTabPickerFor(wsRef)
		return nil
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
		m.openPrompt(promptRenameWorkspace)
		return nil
	}
	return nil
}

func (m *WorkbenchModel) keepSidebarSelectionVisible() {
	listH := max(1, m.sidebarListRect.H)
	if m.sidebarIdx < m.sidebarScroll {
		m.sidebarScroll = m.sidebarIdx
	} else if m.sidebarIdx >= m.sidebarScroll+listH {
		m.sidebarScroll = m.sidebarIdx - listH + 1
	}
}
