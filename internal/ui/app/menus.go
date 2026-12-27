package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
)

type menuTargetData struct {
	wsRef      string
	tabRef     string
	paneUID    string
	wsID       int
	tabID      int
	direction  string
	kind       string
	agent      string
	title      string
	branchName string
	listedAt   time.Time
}

type gitBranchesLoadedMsg struct {
	wsID   int
	result appport.GitBranchesResult
	err    error
}

type gitBranchActionDoneMsg struct {
	op     string
	branch string
	res    appport.GitActionResult
	err    error
}

func (m *WorkbenchModel) openMainMenu(anchorX, anchorY int) {
	visibleKinds := map[string]bool{}
	for _, p := range m.activeTabAllPanes() {
		visibleKinds[canonicalKind(p.Kind)] = true
	}
	hiddenKinds := map[string]bool{}
	ws := m.store.ActiveWorkspace()
	for _, p := range m.store.Snapshot.Panes {
		if p.Collapsed && (ws == nil || p.WorkspaceID == ws.ID) {
			hiddenKinds[canonicalKind(p.Kind)] = true
		}
	}
	paneEntry := func(id, label, icon, kind, shortcut string) kit.MenuItem {
		det := ""
		checked := visibleKinds[kind]
		if checked {
			det = "open"
		} else if hiddenKinds[kind] {
			det = "hidden"
		}
		return kit.MenuItem{
			ID:       "menu:toggle_pane:" + kind,
			Label:    label,
			Detail:   det,
			Icon:     icon,
			Shortcut: m.shortcut(id, shortcut),
			Checked:  checked,
			Data:     menuTargetData{kind: kind},
		}
	}
	inboxDet := ""
	inboxChecked := visibleKinds["inbox"]
	if m.isDedicatedInboxTab() && m.ops.inboxReturnTabID > 0 {
		inboxDet = "back"
	} else if m.ops.inboxUnread > 0 {
		inboxDet = fmt.Sprintf("%s %d", m.asciiGlyph("✉", "@"), m.ops.inboxUnread)
	} else if inboxChecked {
		inboxDet = "open"
	}
	inboxEntry := kit.MenuItem{
		ID:       "pane_inbox",
		Label:    "Inbox",
		Detail:   inboxDet,
		Icon:     m.asciiGlyph("✉", "@"),
		Shortcut: m.shortcut("pane_inbox", "^B i"),
		Checked:  inboxChecked,
	}
	items := []kit.MenuItem{
		{Header: true, Label: "PANES"},
		paneEntry("pane_agent", "Agent", "◆", "agent", "^B a"),
		paneEntry("pane_files", "Files", "▤", "files", "^B f"),
		paneEntry("pane_diff", "Diff & Git", "±", "diff", "^B g"),
		paneEntry("pane_terminal", "Term", "▸", "terminal", "^B t"),
		inboxEntry,
		paneEntry("pane_group", "Group Chat", "#", "group", "^B M"),
		paneEntry("pane_config", "Settings", "⚙", "config", "^B C"),
		{ID: "toggle_popup", Label: "Floating Term", Icon: "❏", Shortcut: "^B u"},
		{ID: "run_popup_cmd", Label: "Run in Popup…", Icon: "▸", Shortcut: "^B U"},
		{ID: "restore_hidden", Label: "Restore Hidden", Icon: "↺", Shortcut: "^B R"},
		{Divider: true},
		{Header: true, Label: "CREATE"},
		{ID: "new_workspace", Label: "+ Space / Worktree", Shortcut: "^B W"},
		{ID: "new_tab", Label: "+ Tab", Shortcut: "^B c"},
		{ID: "split_right_terminal", Label: "Split Right", Icon: "◫", Shortcut: "^B v"},
		{ID: "split_down_terminal", Label: "Split Down", Icon: "⊟", Shortcut: "^B s"},
		{Divider: true},
		{Header: true, Label: "WORKBENCH"},
		{ID: "quick_open", Label: "Quick Open File", Icon: "/", Shortcut: "^P"},
		{ID: "agent_switcher", Label: "Switch Agent", Icon: "◆", Shortcut: "^B A"},
		{ID: "open_tasks", Label: "Tasks & Runs", Icon: "◈", Shortcut: "^B O"},
		{ID: "open_scripts", Label: "Scripts & Ports", Icon: "▸", Shortcut: "^B B"},
		{ID: "open_worktrees", Label: "Worktrees & Ports", Icon: "⎇"},
		{ID: "open_todos", Label: "Todos & Attention", Icon: "✓", Shortcut: "^B Y"},
		{ID: "open_toasts", Label: "Notifications", Icon: "·"},
		{ID: "open_diagnostics", Label: "Diagnostics", Icon: "✚", Shortcut: "^B D"},
		{ID: "open_restore", Label: "Session Restore", Icon: "↺"},
		{ID: "switch_project", Label: "Switch Project…", Icon: "⇄", Shortcut: "^B E"},
		{ID: "inbox_send", Label: "Send Inbox Message…", Icon: "✉"},
		{ID: "toggle_sidebar", Label: "Sidebar", Icon: "◧", Shortcut: "^B e"},
		{ID: "toggle_zen", Label: "Zen Mode", Icon: "□", Shortcut: "^B Z"},
		{ID: "toggle_term_lock", Label: "Terminal Lock", Icon: "⚿", Shortcut: "^B G"},
		{ID: "cycle_preset", Label: "Layout", Icon: "⊞", Shortcut: "^B Space"},
		{ID: "open_theme_picker", Label: "Theme Picker…", Icon: "◐"},
		{ID: "cycle_theme", Label: "Cycle Theme", Icon: "◐", Shortcut: "^B m"},
		{ID: "open_palette", Label: "Commands", Icon: ":", Shortcut: "^B :"},
		{ID: "show_help", Label: "Help", Icon: "?", Shortcut: "^B ?"},
		{Divider: true},
		{ID: "detach", Label: "Detach", Icon: "⏏", Shortcut: "^B d"},
		{ID: "quit_modal", Label: "Quit dodo", Icon: "⏻", Shortcut: "^B Q", Tone: kit.ToneError},
	}
	for i := range items {
		if items[i].ID != "" && !strings.HasPrefix(items[i].ID, "menu:") {
			items[i].Shortcut = m.shortcut(items[i].ID, items[i].Shortcut)
		}
	}
	m.contextMenu.Open("Menu", anchorX, anchorY, true, items)
	m.overlay = overlayMenu
}

func (m *WorkbenchModel) openProjectContextMenu(anchorX, anchorY int) {
	root := m.activeWorkspaceRoot()
	name := m.activeProjectDisplayName()
	items := []kit.MenuItem{
		{ID: "project:open_dir", Label: "Open Project…", Icon: "+"},
		{ID: "switch_project", Label: "Switch Project…", Icon: "⇄", Shortcut: m.shortcut("switch_project", "^B E")},
		{ID: "project:copy_path", Label: "Copy Path", Icon: "⎘", Disabled: root == ""},
		{Divider: true},
		{ID: "quit_modal", Label: "Stop Current Project…", Icon: "⏻", Tone: kit.ToneError},
	}
	m.contextMenu.Open(nonEmptyStr(name, "Project"), anchorX, anchorY, false, items)
	m.overlay = overlayMenu
}

func (m *WorkbenchModel) splitDropdownItems(targetUID, direction string) []kit.MenuItem {
	mk := func(kind string) menuTargetData {
		return menuTargetData{paneUID: targetUID, direction: direction, kind: kind}
	}
	termKey, agentKey := "^B v", "^B V"
	if direction == "down" {
		termKey, agentKey = "^B s", "^B S"
	}
	items := []kit.MenuItem{
		{ID: "drop:split", Label: "Terminal", Icon: "▸", Shortcut: termKey, Data: mk("terminal")},
		{ID: "drop:split", Label: "Files", Icon: "▤", Shortcut: "^B f", Data: mk("files")},
		{ID: "drop:split", Label: "Diff", Icon: "±", Shortcut: "^B g", Data: mk("diff")},
		{ID: "drop:split", Label: "dodo", Icon: "◆", Shortcut: agentKey, Data: mk("agent")},
		{ID: "drop:split", Label: "Inbox", Icon: "✉", Shortcut: "^B i", Data: mk("inbox")},
		{ID: "drop:split", Label: "Group", Icon: "#", Shortcut: "^B M", Data: mk("group")},
		{ID: "drop:split", Label: "Settings", Icon: "⚙", Shortcut: "^B C", Data: mk("config")},
	}
	if hooked := m.hookedLaunchTools(); len(hooked) > 0 {
		items = append(items, kit.MenuItem{Divider: true})
		for _, tool := range hooked {
			items = append(items, kit.MenuItem{
				ID:    "drop:split",
				Label: tool.Label,
				Icon:  "◆",
				Data:  menuTargetData{paneUID: targetUID, direction: direction, kind: "terminal", agent: tool.ID, title: tool.Label},
			})
		}
	}
	return items
}

// openSplitDropdown opens an anchored dropdown directly under a split button (◫ / ⊟)
// matching Legacy Dodo's concise pane type picker.
func (m *WorkbenchModel) openSplitDropdown(targetUID, direction string, anchorX, anchorY int) runtime.Cmd {
	title := "Split Right"
	if direction == "down" {
		title = "Split Down"
	}
	m.ops.launchTools.menuKind = "split"
	m.ops.launchTools.menuUID = targetUID
	m.ops.launchTools.menuDir = direction
	m.contextMenu.Open(title, anchorX, anchorY, false, m.splitDropdownItems(targetUID, direction))
	m.overlay = overlayMenu
	return m.refreshLaunchToolsCmd()
}

func (m *WorkbenchModel) newTabDropdownItems() []kit.MenuItem {
	mk := func(kind string) menuTargetData {
		return menuTargetData{kind: kind}
	}
	items := []kit.MenuItem{
		{ID: "drop:newtab", Label: "Terminal", Icon: "▸", Data: mk("terminal")},
		{ID: "drop:newtab", Label: "Files", Icon: "▤", Data: mk("files")},
		{ID: "drop:newtab", Label: "Diff", Icon: "±", Data: mk("diff")},
		{ID: "drop:newtab", Label: "dodo", Icon: "◆", Data: mk("agent")},
		{ID: "drop:newtab", Label: "Group", Icon: "#", Data: mk("group")},
	}
	if hooked := m.hookedLaunchTools(); len(hooked) > 0 {
		items = append(items, kit.MenuItem{Divider: true})
		for _, tool := range hooked {
			items = append(items, kit.MenuItem{
				ID:    "drop:newtab",
				Label: tool.Label,
				Icon:  "◆",
				Data:  menuTargetData{kind: "terminal", agent: tool.ID, title: tool.Label},
			})
		}
	}
	return items
}

// openNewTabDropdown opens an anchored dropdown right under the TopBar "+" button.
func (m *WorkbenchModel) openNewTabDropdown(anchorX, anchorY int) runtime.Cmd {
	m.ops.launchTools.menuKind = "newtab"
	m.ops.launchTools.menuUID = ""
	m.ops.launchTools.menuDir = ""
	m.contextMenu.Open("New Tab", anchorX, anchorY, false, m.newTabDropdownItems())
	m.overlay = overlayMenu
	return m.refreshLaunchToolsCmd()
}

func (m *WorkbenchModel) newAgentDropdownItems() []kit.MenuItem {
	items := []kit.MenuItem{
		{ID: "drop:newtab", Label: "dodo", Icon: "◆", Data: menuTargetData{kind: "agent"}},
	}
	for _, tool := range m.hookedLaunchTools() {
		items = append(items, kit.MenuItem{
			ID:    "drop:newtab",
			Label: tool.Label,
			Icon:  "◆",
			Data:  menuTargetData{kind: "terminal", agent: tool.ID, title: tool.Label},
		})
	}
	return items
}

// openNewAgentDropdown opens an anchored dropdown listing only built-in and
// detected external CLI agents for the sidebar Agents "+" button.
func (m *WorkbenchModel) openNewAgentDropdown(anchorX, anchorY int) runtime.Cmd {
	m.ops.launchTools.menuKind = "newagent"
	m.ops.launchTools.menuUID = ""
	m.ops.launchTools.menuDir = ""
	m.contextMenu.Open("New Agent", anchorX, anchorY, false, m.newAgentDropdownItems())
	m.overlay = overlayMenu
	return m.refreshLaunchToolsCmd()
}

// openWorkspaceDropdown opens an anchored dropdown under the TopBar workspace pill.
func (m *WorkbenchModel) openWorkspaceDropdown(anchorX, anchorY int) {
	activeWS := m.store.ActiveWorkspace()
	activeID := 0
	if activeWS != nil {
		activeID = activeWS.ID
	}
	items := make([]kit.MenuItem, 0, len(m.store.Snapshot.Workspaces)+4)
	for _, ws := range m.store.Snapshot.Workspaces {
		title := ws.Title
		if title == "" {
			title = ws.Ref
		}
		det := ""
		if ws.Branch != "" && ws.Branch != title {
			det = ws.Branch
		}
		items = append(items, kit.MenuItem{
			ID:      fmt.Sprintf("ws:switch:%d", ws.ID),
			Label:   title,
			Detail:  det,
			Checked: ws.ID == activeID,
			Data:    menuTargetData{wsID: ws.ID},
		})
	}
	items = append(items,
		kit.MenuItem{Divider: true},
		kit.MenuItem{ID: "new_workspace", Label: "+ Space", Shortcut: "^B W"},
		kit.MenuItem{ID: "rename_workspace", Label: "Rename", Icon: "✎"},
	)
	m.contextMenu.Open("Spaces", anchorX, anchorY, false, items)
	m.overlay = overlayMenu
}

// openBranchDropdown opens a fuzzy-searchable Git branch picker.
func (m *WorkbenchModel) openBranchDropdown(anchorX, anchorY int) runtime.Cmd {
	return m.openBranchPicker(anchorX, anchorY)
}

func (m *WorkbenchModel) handleGitBranchesLoaded(msg gitBranchesLoadedMsg) {
	m.populateBranchPicker(msg)
}

// openAgentsDropdown opens an upward anchored dropdown listing active / blocked agents.
func (m *WorkbenchModel) openAgentsDropdown(onlyPerms bool, anchorX, anchorY int, upward bool) {
	title := "Agents"
	if onlyPerms {
		title = "Approvals"
	}
	var items []kit.MenuItem
	for _, p := range m.store.Snapshot.Panes {
		if !isAgentOrExternalAgentPane(p) {
			continue
		}
		if onlyPerms && p.PendingPermissions <= 0 {
			continue
		}
		icon := "●"
		det := ""
		if isPaneWaitingApproval(p) {
			icon = "⚠"
			n := p.PendingPermissions
			if n < 1 {
				n = 1
			}
			det = fmt.Sprintf("%d pending", n)
		} else if isPaneRunning(p) {
			icon = "◐"
			det = "running"
		} else if m.unreadDone[p.UID] != "" {
			icon = "✓"
			det = "done"
		}
		lbl := displayPaneTitle(p, m.panes[p.UID])
		items = append(items, kit.MenuItem{
			ID:      "agent:jump:" + p.UID,
			Label:   lbl,
			Detail:  det,
			Icon:    icon,
			Checked: p.UID == m.store.FocusedPaneUID,
			Data:    menuTargetData{paneUID: p.UID},
		})
	}
	if len(items) == 0 {
		items = append(items, kit.MenuItem{ID: "pane_agent", Label: "Open Agent", Icon: "◆"})
	}
	m.contextMenu.Open(title, anchorX, anchorY, upward, items)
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
		{ID: "tab:rename", Label: "Rename", Icon: "✎", Shortcut: "^B ,", Data: data},
		{ID: "tab:new", Label: "+ Tab", Shortcut: "^B c", Data: data},
		{Divider: true},
		{ID: "tab:split_right", Label: "Split Right", Icon: "◫", Shortcut: "^B v", Data: data},
		{ID: "tab:split_down", Label: "Split Down", Icon: "⊟", Shortcut: "^B s", Data: data},
		{Divider: true},
		{ID: "tab:close", Label: "Close", Icon: "×", Shortcut: "^B &", Tone: kit.ToneError, Disabled: !closable, Data: data},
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
	zoomLbl := "Zoom"
	if m.store.EffectiveZoomPaneUID() == info.UID {
		zoomLbl = "Unzoom"
	}
	items := []kit.MenuItem{
		{Header: true, Label: "SPLIT"},
		{ID: "pane:split_v_term", Label: "Right · Term", Icon: "◫", Shortcut: "^B v", Data: data},
		{ID: "pane:split_h_term", Label: "Down · Term", Icon: "⊟", Shortcut: "^B s", Data: data},
		{ID: "pane:split_v_agent", Label: "Right · dodo", Icon: "◆", Shortcut: "^B V", Data: data},
		{ID: "pane:split_v_files", Label: "Right · Files", Icon: "▤", Shortcut: "^B f", Data: data},
		{ID: "pane:split_v_diff", Label: "Right · Diff", Icon: "±", Shortcut: "^B g", Data: data},
		{ID: "pane:split_v_group", Label: "Right · Group", Icon: "#", Data: data},
		{Divider: true},
		{ID: "pane:zoom", Label: zoomLbl, Icon: "□", Shortcut: "^B z", Data: data},
		{ID: "pane:hide", Label: "Hide (Keep Alive)", Icon: "◌", Shortcut: "^B I", Data: data},
		{ID: "pane:rename", Label: "Rename", Icon: "✎", Shortcut: "^B r", Data: data},
		{ID: "break_pane", Label: "Break to New Tab", Icon: "↗", Shortcut: m.shortcut("break_pane", "^B !")},
		{ID: "join_pane", Label: "Join into Tab…", Icon: "⇥"},
		{ID: "balance_layout", Label: "Balance", Icon: "=", Shortcut: "^B ="},
		{Divider: true},
		{ID: "pane:close", Label: "Close", Icon: "×", Shortcut: "^B x", Tone: kit.ToneError, Data: data},
	}
	title := displayPaneTitle(info, m.panes[info.UID])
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
		expandLbl := "Expand"
		if m.isWorkspaceExpanded(row.WorkspaceID) {
			expandLbl = "Collapse"
		}
		items := []kit.MenuItem{
			{ID: "ws:switch", Label: "Switch", Icon: "→", Data: data},
			{ID: "ws:toggle", Label: expandLbl, Icon: "▾", Data: data},
			{ID: "ws:new_tab", Label: "+ Tab", Shortcut: "^B c", Data: data},
			{ID: "ws:rename", Label: "Rename", Icon: "✎", Data: data},
			{Divider: true},
			{ID: "new_workspace", Label: "+ Space / Worktree", Shortcut: "^B W"},
			{ID: "ws:close", Label: "Close Space", Icon: "×", Tone: kit.ToneError, Data: data},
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
	case sidebarRowGroup:
		m.openGroupSidebarContextMenu(row, anchorX, anchorY)
	}
}

func (m *WorkbenchModel) executeMenuAction(item kit.MenuItem) runtime.Cmd {
	if cmd, handled := m.executeGroupSidebarMenuAction(item); handled {
		return cmd
	}
	data, _ := item.Data.(menuTargetData)
	switch {
	case strings.HasPrefix(item.ID, "menu:toggle_pane:"):
		kind := strings.TrimPrefix(item.ID, "menu:toggle_pane:")
		return m.togglePaneVisibility(kind)
	case item.ID == "project:open_dir":
		m.openProjectDirForm()
		return nil
	case item.ID == "project:copy_path":
		if root := m.activeWorkspaceRoot(); root != "" {
			return m.copyText(root)
		}
		return nil
	case item.ID == "sidebar:mode:spaces":
		m.sidebarMode = sidebarModeSpaces
		m.sidebarIdx = 0
		m.sidebarScroll = 0
		return nil
	case item.ID == "sidebar:mode:agents":
		m.sidebarMode = sidebarModeAgents
		m.sidebarIdx = 0
		m.sidebarScroll = 0
		return nil
	case item.ID == "sidebar:mode:groups":
		m.sidebarMode = sidebarModeGroups
		m.sidebarIdx = 0
		m.sidebarScroll = 0
		return m.loadSidebarGroupsCmd()
	case item.ID == "open_palette":
		m.openCommandPalette()
		return nil
	case item.ID == "open_theme_picker":
		m.openThemePicker()
		return nil
	case item.ID == "toggle_theme_transparent":
		return m.toggleThemeTransparent()
	case strings.HasPrefix(item.ID, "theme:preset:"):
		name := strings.TrimPrefix(item.ID, "theme:preset:")
		return m.setAndPersistTheme(name)
	case item.ID == "drop:split":
		return m.splitPaneWithAgent(data.paneUID, data.direction, data.kind, data.agent, data.title)
	case item.ID == "drop:newtab":
		focus := true
		return store.NewTabCmd(m.opts.Client, appport.NewTabRequest{
			Workspace: m.activeWorkspaceRef(),
			Kind:      data.kind,
			Agent:     data.agent,
			Title:     data.title,
			Focus:     &focus,
		})
	case item.ID == "tab:new" || item.ID == "ws:new_tab":
		return m.openNewTabPickerFor(data.wsRef)
	case item.ID == "ws:rename":
		title := ""
		if ws := m.workspaceByID(data.wsID); ws != nil {
			title = ws.Title
		}
		m.openPromptFor(promptRenameWorkspace, data.wsRef, "", title)
		return nil
	case item.ID == "tab:rename":
		title := ""
		if ws := m.workspaceByID(data.wsID); ws != nil {
			for _, tab := range ws.Tabs {
				if tab.ID == data.tabID {
					title = tab.Title
					break
				}
			}
		}
		m.openPromptFor(promptRenameTab, data.wsRef, data.tabRef, title)
		return nil
	case item.ID == "tab:split_right" || item.ID == "tab:split_down":
		dir := "right"
		if item.ID == "tab:split_down" {
			dir = "down"
		}
		target := ""
		if ws := m.workspaceByID(data.wsID); ws != nil {
			for _, tab := range ws.Tabs {
				if tab.ID == data.tabID && tab.ActivePaneID > 0 {
					if p := m.store.PaneByID(tab.ActivePaneID); p != nil {
						target = p.UID
					}
					break
				}
			}
		}
		if target == "" {
			return m.splitFocused(dir, "terminal")
		}
		return m.splitPaneUID(target, dir, "terminal")
	case item.ID == "tab:close":
		if data.tabRef != "" {
			return m.requestCloseTab(data.wsRef, data.tabRef, data.wsID, data.tabID)
		}
		return m.closeActiveTab()
	case item.ID == "pane:split_v_term":
		return m.splitPaneUID(data.paneUID, "right", "terminal")
	case item.ID == "pane:split_h_term":
		return m.splitPaneUID(data.paneUID, "down", "terminal")
	case item.ID == "pane:split_v_agent":
		return m.splitPaneUID(data.paneUID, "right", "agent")
	case item.ID == "pane:split_v_files":
		return m.splitPaneUID(data.paneUID, "right", "files")
	case item.ID == "pane:split_v_diff":
		return m.splitPaneUID(data.paneUID, "right", "diff")
	case item.ID == "pane:split_v_group":
		return m.splitPaneUID(data.paneUID, "right", "group")
	case item.ID == "pane:zoom":
		if data.paneUID != "" {
			return m.toggleZoomPane(data.paneUID)
		}
		return m.toggleZoomFocused()
	case item.ID == "pane:hide":
		if data.paneUID != "" {
			return m.hidePaneWithGroupSupport(data.paneUID)
		}
		return m.hideFocusedPane()
	case item.ID == "pane:rename":
		if data.paneUID != "" {
			title := ""
			if info := m.lookupPaneInfo(data.paneUID); info != nil {
				title = displayPaneTitle(*info, m.panes[data.paneUID])
			}
			m.openPromptRenamePane(data.paneUID, title)
			return nil
		}
		m.openPrompt(promptRenamePane)
		return nil
	case item.ID == "pane:close":
		if data.paneUID != "" {
			return m.requestClosePane(data.paneUID)
		}
		return m.closeFocusedPane()
	case item.ID == "ws:close":
		if ws := m.workspaceByID(data.wsID); ws != nil {
			return m.requestCloseWorkspace(*ws)
		}
		return nil
	case strings.HasPrefix(item.ID, "tab:switch:"):
		if ws := m.workspaceByID(data.wsID); ws != nil {
			for _, tab := range ws.Tabs {
				if tab.ID == data.tabID {
					return m.switchToTab(ws, tab)
				}
			}
		}
		return nil
	case strings.HasPrefix(item.ID, "done:jump:"):
		if data.paneUID != "" {
			m.ackListedCompletion(data.paneUID, data.listedAt)
			return m.jumpFromNotification(data.paneUID)
		}
		return nil
	case item.ID == "done:clear_all":
		m.clearAllUnreadDone()
		return nil
	case item.ID == "ws:switch" || strings.HasPrefix(item.ID, "ws:switch:"):
		if ws := m.workspaceByID(data.wsID); ws != nil {
			return m.switchToWorkspace(*ws)
		}
		return nil
	case item.ID == "ws:toggle":
		m.toggleWorkspaceExpanded(data.wsID)
		return nil
	case strings.HasPrefix(item.ID, "agent:jump:"):
		if data.paneUID != "" {
			return m.jumpFromNotification(data.paneUID)
		}
		return nil
	case item.ID == "git:new_branch":
		m.openPrompt(promptNewBranch)
		return nil
	case strings.HasPrefix(item.ID, "git:switch:"):
		return m.switchGitBranchCmd(data.wsID, data.branchName)
	default:
		if item.ID != "" {
			return m.executePaletteAction(item.ID)
		}
		return nil
	}
}

func (m *WorkbenchModel) switchGitBranchCmd(wsID int, branch string) runtime.Cmd {
	if m.opts.Client.Git == nil || strings.TrimSpace(branch) == "" {
		return nil
	}
	port := m.opts.Client.Git
	wsRef := ""
	if ws := m.workspaceByID(wsID); ws != nil {
		if ws.Ref != "" {
			wsRef = ws.Ref
		} else if ws.ID > 0 {
			wsRef = fmt.Sprintf("w%d", ws.ID)
		}
	}
	if wsRef == "" {
		wsRef = m.activeWorkspaceRef()
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.GitBranchAction(ctx, appport.GitBranchActionRequest{
			Workspace:   wsRef,
			WorkspaceID: wsID,
			Op:          "switch",
			Name:        branch,
		})
		return gitBranchActionDoneMsg{op: "switch", branch: branch, res: res, err: err}
	}
}

func (m *WorkbenchModel) createGitBranchCmd(branch string) runtime.Cmd {
	if m.opts.Client.Git == nil || strings.TrimSpace(branch) == "" {
		return nil
	}
	port := m.opts.Client.Git
	wsRef := m.activeWorkspaceRef()
	wsID := 0
	if ws := m.store.ActiveWorkspace(); ws != nil {
		wsID = ws.ID
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.GitBranchAction(ctx, appport.GitBranchActionRequest{
			Workspace:   wsRef,
			WorkspaceID: wsID,
			Op:          "create",
			Name:        branch,
			SwitchTo:    true,
		})
		return gitBranchActionDoneMsg{op: "create", branch: branch, res: res, err: err}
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
	return m.splitPaneWithAgent(uid, direction, kind, "", "")
}

func (m *WorkbenchModel) splitPaneWithAgent(uid, direction, kind, agent, title string) runtime.Cmd {
	target := uid
	if target == "" {
		target = m.focusedPaneTarget()
	}
	focus := true
	return store.SplitPaneCmd(m.opts.Client, appport.SplitRequest{
		Target:    target,
		Direction: direction,
		Kind:      kind,
		Agent:     agent,
		Title:     title,
		Focus:     &focus,
	})
}
