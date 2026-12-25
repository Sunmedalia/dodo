package app

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
)

type menuTargetData struct {
	wsRef   string
	tabRef  string
	paneUID string
	wsID    int
	tabID   int
}

func (m *WorkbenchModel) openMainMenu(anchorX, anchorY int) {
	items := []kit.MenuItem{
		{Header: true, Label: "SPLIT & PANES"},
		{ID: "split_right_terminal", Label: "Split Right (Terminal)", Icon: "◫", Shortcut: "^B v", Tone: kit.ToneSuccess},
		{ID: "split_down_terminal", Label: "Split Down (Terminal)", Icon: "⬓", Shortcut: "^B s", Tone: kit.ToneSuccess},
		{ID: "split_right_agent", Label: "Split Right (Agent)", Icon: "◆", Shortcut: "^B V", Tone: kit.ToneAccent},
		{ID: "pane_files", Label: "Open Files Pane", Icon: "▤", Shortcut: "^B f", Tone: kit.ToneInfo},
		{ID: "pane_diff", Label: "Open Diff Review", Icon: "±", Shortcut: "^B g", Tone: kit.ToneWarning},
		{Divider: true},
		{Header: true, Label: "TABS & WORKSPACES"},
		{ID: "new_tab", Label: "New Tab…", Icon: "+", Shortcut: "^B c", Tone: kit.ToneAccent},
		{ID: "switch_workspace", Label: "Switch Workspace…", Icon: "⇄", Shortcut: "^B w"},
		{ID: "new_workspace", Label: "New Workspace…", Icon: "+", Shortcut: "^B W", Tone: kit.ToneSuccess},
		{Divider: true},
		{Header: true, Label: "WORKBENCH"},
		{ID: "toggle_sidebar", Label: "Toggle Sidebar", Icon: "◧", Shortcut: "^B e"},
		{ID: "toggle_popup", Label: "Toggle Floating Popup", Icon: "❏", Shortcut: "^B u"},
		{ID: "cycle_preset", Label: "Cycle Split Preset", Icon: "⊞", Shortcut: "^B Space"},
		{ID: "cycle_theme", Label: "Cycle Theme", Icon: "◐", Shortcut: "^B m"},
		{ID: "open_palette", Label: "Command Palette…", Icon: ":", Shortcut: "^B :", Tone: kit.ToneAccent},
		{ID: "show_help", Label: "Keybinding Help", Icon: "?", Shortcut: "^B ?"},
		{Divider: true},
		{ID: "detach", Label: "Detach Client", Icon: "⏏", Shortcut: "^B d", Tone: kit.ToneWarning},
		{ID: "quit_modal", Label: "Quit / Stop Daemon…", Icon: "⏻", Shortcut: "^B Q", Tone: kit.ToneError},
	}
	m.contextMenu.Open("Menu", anchorX, anchorY, true, items)
	m.overlay = overlayMenu
}

func (m *WorkbenchModel) openTabContextMenu(ws *appport.WorkspaceInfo, tab appport.TabInfo, anchorX, anchorY int) {
	if ws == nil {
		return
	}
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
	data := menuTargetData{wsRef: wsRef, tabRef: tabRef, wsID: ws.ID, tabID: tab.ID}
	closable := len(ws.Tabs) > 1
	items := []kit.MenuItem{
		{ID: "tab:new", Label: "New Tab…", Icon: "+", Shortcut: "^B c", Tone: kit.ToneAccent, Data: data},
		{ID: "tab:rename", Label: "Rename Tab…", Icon: "✎", Shortcut: "^B ,", Data: data},
		{Divider: true},
		{ID: "split_right_terminal", Label: "Split Right (Terminal)", Icon: "◫", Shortcut: "^B v", Tone: kit.ToneSuccess},
		{ID: "split_down_terminal", Label: "Split Down (Terminal)", Icon: "⬓", Shortcut: "^B s", Tone: kit.ToneSuccess},
		{Divider: true},
		{ID: "tab:close", Label: "Close Tab", Icon: "×", Shortcut: "^B &", Tone: kit.ToneError, Disabled: !closable, Data: data},
	}
	title := tab.Title
	if title == "" {
		title = "Tab"
	}
	m.contextMenu.Open(title, anchorX, anchorY, false, items)
	m.overlay = overlayMenu
}

func (m *WorkbenchModel) openPaneContextMenu(info appport.PaneInfo, anchorX, anchorY int) {
	data := menuTargetData{paneUID: info.UID, wsID: info.WorkspaceID, tabID: info.TabID}
	zoomLbl := "Zoom Pane"
	if m.store.EffectiveZoomPaneUID() == info.UID {
		zoomLbl = "Restore Split"
	}
	items := []kit.MenuItem{
		{Header: true, Label: "SPLIT"},
		{ID: "pane:split_v_term", Label: "Split Right (Terminal)", Icon: "◫", Shortcut: "^B v", Tone: kit.ToneSuccess, Data: data},
		{ID: "pane:split_h_term", Label: "Split Down (Terminal)", Icon: "⬓", Shortcut: "^B s", Tone: kit.ToneSuccess, Data: data},
		{ID: "pane:split_v_agent", Label: "Split Right (Agent)", Icon: "◆", Shortcut: "^B V", Tone: kit.ToneAccent, Data: data},
		{ID: "pane:split_v_files", Label: "Split Right (Files)", Icon: "▤", Shortcut: "^B f", Tone: kit.ToneInfo, Data: data},
		{ID: "pane:split_v_diff", Label: "Split Right (Diff)", Icon: "±", Shortcut: "^B g", Tone: kit.ToneWarning, Data: data},
		{Divider: true},
		{ID: "pane:zoom", Label: zoomLbl, Icon: "⤢", Shortcut: "^B z", Data: data},
		{ID: "balance_layout", Label: "Balance Ratios", Icon: "=", Shortcut: "^B ="},
		{Divider: true},
		{ID: "pane:close", Label: "Close Pane", Icon: "×", Shortcut: "^B x", Tone: kit.ToneError, Data: data},
	}
	title := info.Title
	if title == "" {
		title = defaultTitleForKind(info.Kind)
	}
	m.contextMenu.Open(title, anchorX, anchorY, false, items)
	m.overlay = overlayMenu
}

func (m *WorkbenchModel) openSidebarContextMenu(row sidebarRow, anchorX, anchorY int) {
	switch row.Kind {
	case sidebarRowWorkspace:
		data := menuTargetData{wsID: row.WorkspaceID, wsRef: fmt.Sprintf("w%d", row.WorkspaceID)}
		for _, ws := range m.store.Snapshot.Workspaces {
			if ws.ID == row.WorkspaceID && ws.Ref != "" {
				data.wsRef = ws.Ref
				break
			}
		}
		expandLbl := "Expand Tree"
		if m.isWorkspaceExpanded(row.WorkspaceID) {
			expandLbl = "Collapse Tree"
		}
		items := []kit.MenuItem{
			{ID: "ws:switch", Label: "Switch Workspace", Icon: "→", Data: data},
			{ID: "ws:toggle", Label: expandLbl, Icon: "▾", Data: data},
			{ID: "new_tab", Label: "New Tab…", Icon: "+", Shortcut: "^B c", Tone: kit.ToneAccent},
			{ID: "rename_workspace", Label: "Rename Workspace…", Icon: "✎"},
			{Divider: true},
			{ID: "new_workspace", Label: "New Workspace…", Icon: "+", Shortcut: "^B W", Tone: kit.ToneSuccess},
		}
		m.contextMenu.Open(row.Label, anchorX, anchorY, false, items)
		m.overlay = overlayMenu
	case sidebarRowTab:
		if ws := m.workspaceByID(row.WorkspaceID); ws != nil {
			for _, tab := range ws.Tabs {
				if tab.ID == row.TabID {
					m.openTabContextMenu(ws, tab, anchorX, anchorY)
					return
				}
			}
		}
	case sidebarRowPane:
		if info := m.lookupPaneInfo(row.PaneUID); info != nil {
			m.openPaneContextMenu(*info, anchorX, anchorY)
		}
	}
}

func (m *WorkbenchModel) executeMenuAction(item kit.MenuItem) runtime.Cmd {
	data, _ := item.Data.(menuTargetData)
	switch item.ID {
	case "open_palette":
		m.openCommandPalette()
		return nil
	case "tab:new":
		m.openNewTabPicker()
		return nil
	case "tab:rename":
		if ws := m.workspaceByID(data.wsID); ws != nil {
			for _, tab := range ws.Tabs {
				if tab.ID == data.tabID {
					_ = m.switchToTab(ws, tab)
					break
				}
			}
		}
		m.openPrompt(promptRenameTab)
		return nil
	case "tab:close":
		if data.tabRef != "" {
			return store.CloseTabCmd(m.opts.Client, data.wsRef, data.tabRef, false)
		}
		return m.closeActiveTab()
	case "pane:split_v_term":
		return m.splitPaneUID(data.paneUID, "right", "terminal")
	case "pane:split_h_term":
		return m.splitPaneUID(data.paneUID, "down", "terminal")
	case "pane:split_v_agent":
		return m.splitPaneUID(data.paneUID, "right", "agent")
	case "pane:split_v_files":
		return m.splitPaneUID(data.paneUID, "right", "files")
	case "pane:split_v_diff":
		return m.splitPaneUID(data.paneUID, "right", "diff")
	case "pane:zoom":
		if data.paneUID != "" {
			return m.toggleZoomPane(data.paneUID)
		}
		return m.toggleZoomFocused()
	case "pane:close":
		if data.paneUID != "" {
			return store.ClosePaneCmd(m.opts.Client, data.paneUID)
		}
		return m.closeFocusedPane()
	case "ws:switch":
		if ws := m.workspaceByID(data.wsID); ws != nil {
			return m.switchToWorkspace(*ws)
		}
		return nil
	case "ws:toggle":
		m.toggleWorkspaceExpanded(data.wsID)
		return nil
	default:
		if strings.HasPrefix(item.ID, "split_") || item.ID != "" {
			return m.executePaletteAction(item.ID)
		}
		return nil
	}
}

func (m *WorkbenchModel) workspaceByID(id int) *appport.WorkspaceInfo {
	for i := range m.store.Snapshot.Workspaces {
		if m.store.Snapshot.Workspaces[i].ID == id {
			return &m.store.Snapshot.Workspaces[i]
		}
	}
	return nil
}

func (m *WorkbenchModel) splitPaneUID(uid, direction, kind string) runtime.Cmd {
	target := uid
	if target == "" {
		target = m.focusedPaneTarget()
	}
	focus := true
	return store.SplitPaneCmd(m.opts.Client, appport.SplitRequest{
		Target:    target,
		Direction: direction,
		Kind:      kind,
		Focus:     &focus,
	})
}
