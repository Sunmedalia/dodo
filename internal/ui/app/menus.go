package app

import (
	"context"
	"fmt"
	"strings"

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
	branchName string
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
	for _, p := range m.store.VisiblePanes() {
		visibleKinds[canonicalKind(p.Kind)] = true
	}
	paneEntry := func(id, label, icon, kind, shortcut string, tone kit.BadgeTone) kit.MenuItem {
		det := ""
		checked := visibleKinds[kind]
		if checked {
			det = "open"
		}
		return kit.MenuItem{ID: id, Label: label, Detail: det, Icon: icon, Shortcut: shortcut, Tone: tone, Checked: checked}
	}
	items := []kit.MenuItem{
		{Header: true, Label: "PANES"},
		paneEntry("pane_agent", "Agent", "◆", "agent", "^B a", kit.ToneAccent),
		paneEntry("pane_terminal", "Terminal", "▸", "terminal", "^B t", kit.ToneSuccess),
		paneEntry("pane_files", "Files", "▤", "files", "^B f", kit.ToneInfo),
		paneEntry("pane_diff", "Diff Review", "±", "diff", "^B g", kit.ToneWarning),
		{ID: "toggle_popup", Label: "Floating Popup", Icon: "❏", Shortcut: "^B u"},
		{Divider: true},
		{Header: true, Label: "CREATE"},
		{ID: "split_right_terminal", Label: "Split Right (Terminal)", Icon: "◫", Shortcut: "^B v", Tone: kit.ToneSuccess},
		{ID: "split_down_terminal", Label: "Split Down (Terminal)", Icon: "⬓", Shortcut: "^B s", Tone: kit.ToneSuccess},
		{ID: "new_tab", Label: "New Tab…", Icon: "+", Shortcut: "^B c", Tone: kit.ToneAccent},
		{ID: "new_workspace", Label: "New Workspace…", Icon: "+", Shortcut: "^B W", Tone: kit.ToneSuccess},
		{Divider: true},
		{Header: true, Label: "WORKBENCH"},
		{ID: "toggle_sidebar", Label: "Toggle Sidebar", Icon: "◧", Shortcut: "^B e"},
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

// openSplitDropdown opens an anchored dropdown directly under a split button (◫ / ⬓)
// so clicking Split lets the user choose Terminal / Agent / Files / Diff.
func (m *WorkbenchModel) openSplitDropdown(targetUID, direction string, anchorX, anchorY int) {
	title := "Split Right"
	if direction == "down" {
		title = "Split Down"
	}
	mk := func(kind string) menuTargetData {
		return menuTargetData{paneUID: targetUID, direction: direction, kind: kind}
	}
	items := []kit.MenuItem{
		{ID: "drop:split", Label: "Terminal", Detail: "shell", Icon: "▸", Shortcut: "^B v", Tone: kit.ToneSuccess, Data: mk("terminal")},
		{ID: "drop:split", Label: "Agent", Detail: "AI chat", Icon: "◆", Shortcut: "^B V", Tone: kit.ToneAccent, Data: mk("agent")},
		{ID: "drop:split", Label: "Files", Detail: "explorer", Icon: "▤", Shortcut: "^B f", Tone: kit.ToneInfo, Data: mk("files")},
		{ID: "drop:split", Label: "Diff Review", Detail: "changes", Icon: "±", Shortcut: "^B g", Tone: kit.ToneWarning, Data: mk("diff")},
	}
	if direction == "down" {
		items[0].Shortcut = "^B s"
		items[1].Shortcut = "^B S"
	}
	m.contextMenu.Open(title, anchorX, anchorY, false, items)
	m.overlay = overlayMenu
}

// openNewTabDropdown opens an anchored dropdown right under the TopBar "+" button.
func (m *WorkbenchModel) openNewTabDropdown(anchorX, anchorY int) {
	mk := func(kind string) menuTargetData {
		return menuTargetData{kind: kind}
	}
	items := []kit.MenuItem{
		{ID: "drop:newtab", Label: "Terminal Tab", Detail: "shell", Icon: "▸", Tone: kit.ToneSuccess, Data: mk("terminal")},
		{ID: "drop:newtab", Label: "Agent Tab", Detail: "AI chat", Icon: "◆", Tone: kit.ToneAccent, Data: mk("agent")},
		{ID: "drop:newtab", Label: "Files Tab", Detail: "explorer", Icon: "▤", Tone: kit.ToneInfo, Data: mk("files")},
		{ID: "drop:newtab", Label: "Diff Review Tab", Detail: "changes", Icon: "±", Tone: kit.ToneWarning, Data: mk("diff")},
	}
	m.contextMenu.Open("New Tab", anchorX, anchorY, false, items)
	m.overlay = overlayMenu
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
		items = append(items, kit.MenuItem{
			ID:      fmt.Sprintf("ws:switch:%d", ws.ID),
			Label:   title,
			Detail:  ws.Branch,
			Checked: ws.ID == activeID,
			Data:    menuTargetData{wsID: ws.ID},
		})
	}
	items = append(items,
		kit.MenuItem{Divider: true},
		kit.MenuItem{ID: "new_workspace", Label: "New Workspace…", Icon: "+", Shortcut: "^B W", Tone: kit.ToneSuccess},
		kit.MenuItem{ID: "rename_workspace", Label: "Rename Workspace…", Icon: "✎"},
	)
	m.contextMenu.Open("Workspaces", anchorX, anchorY, false, items)
	m.overlay = overlayMenu
}

// openThemeDropdown opens an anchored dropdown under the TopBar theme icon.
func (m *WorkbenchModel) openThemeDropdown(anchorX, anchorY int) {
	items := []kit.MenuItem{
		{ID: "theme_auto", Label: "Auto (Terminal)", Detail: m.theme.Name, Checked: m.themeName == "auto"},
		{ID: "theme_dark", Label: "Dark", Checked: m.themeName == "dark"},
		{ID: "theme_light", Label: "Light", Checked: m.themeName == "light"},
		{ID: "theme_hc", Label: "High Contrast", Checked: m.themeName == "high-contrast"},
	}
	m.contextMenu.Open("Theme", anchorX, anchorY, false, items)
	m.overlay = overlayMenu
}

// openBranchDropdown opens an upward anchored Git branch dropdown above "⎇ branch ▴"
// and asynchronously loads real branches from GitPort.
func (m *WorkbenchModel) openBranchDropdown(anchorX, anchorY int) runtime.Cmd {
	ws := m.store.ActiveWorkspace()
	curBranch := ""
	wsID := 0
	wsRef := m.activeWorkspaceRef()
	if ws != nil {
		curBranch = ws.Branch
		wsID = ws.ID
	}
	items := []kit.MenuItem{}
	if curBranch != "" {
		items = append(items, kit.MenuItem{
			ID:       "git:noop",
			Label:    curBranch,
			Detail:   "current",
			Checked:  true,
			Disabled: true,
		})
	}
	if m.opts.Client.Git != nil {
		items = append(items, kit.MenuItem{ID: "git:loading", Label: "Loading branches…", Disabled: true})
	}
	items = append(items,
		kit.MenuItem{Divider: true},
		kit.MenuItem{ID: "git:new_branch", Label: "New Branch…", Icon: "+", Tone: kit.ToneSuccess},
	)
	m.contextMenu.Open("Git Branch", anchorX, anchorY, true, items)
	m.overlay = overlayMenu

	if m.opts.Client.Git == nil {
		return nil
	}
	port := m.opts.Client.Git
	return func(ctx context.Context) runtime.Msg {
		res, err := port.GitBranches(ctx, appport.GitTargetRequest{
			Workspace:   wsRef,
			WorkspaceID: wsID,
		})
		return gitBranchesLoadedMsg{wsID: wsID, result: res, err: err}
	}
}

func (m *WorkbenchModel) handleGitBranchesLoaded(msg gitBranchesLoadedMsg) {
	if m.overlay != overlayMenu || m.contextMenu.Title != "Git Branch" {
		return
	}
	if msg.err != nil {
		m.contextMenu.SetItems([]kit.MenuItem{
			{ID: "git:err", Label: "Git unavailable", Detail: msg.err.Error(), Disabled: true},
			{Divider: true},
			{ID: "switch_workspace", Label: "Switch Workspace…", Icon: "⇄", Shortcut: "^B w"},
		})
		return
	}
	items := make([]kit.MenuItem, 0, len(msg.result.Branches)+3)
	for _, b := range msg.result.Branches {
		if b.Remote {
			continue
		}
		det := b.Hash
		if len(det) > 7 {
			det = det[:7]
		}
		items = append(items, kit.MenuItem{
			ID:      "git:switch:" + b.Name,
			Label:   b.Name,
			Detail:  det,
			Checked: b.Current,
			Data:    menuTargetData{wsID: msg.wsID, branchName: b.Name},
		})
	}
	items = append(items,
		kit.MenuItem{Divider: true},
		kit.MenuItem{ID: "git:new_branch", Label: "New Branch…", Icon: "+", Tone: kit.ToneSuccess},
	)
	m.contextMenu.SetItems(items)
}

// openAgentsDropdown opens an upward anchored dropdown listing active / blocked agents.
func (m *WorkbenchModel) openAgentsDropdown(onlyPerms bool, anchorX, anchorY int) {
	title := "Agents"
	if onlyPerms {
		title = "Pending Approvals"
	}
	var items []kit.MenuItem
	for _, p := range m.store.Snapshot.Panes {
		if p.Collapsed || !strings.EqualFold(p.Kind, "agent") {
			continue
		}
		if onlyPerms && p.PendingPermissions <= 0 {
			continue
		}
		icon := "●"
		tone := kit.ToneSuccess
		det := "idle"
		if p.PendingPermissions > 0 {
			icon = "⚠"
			tone = kit.ToneWarning
			det = fmt.Sprintf("%d approval", p.PendingPermissions)
		} else if p.AgentTurnActive || strings.EqualFold(p.AgentState, "running") {
			icon = "◐"
			tone = kit.ToneInfo
			det = "running"
		}
		lbl := p.Title
		if lbl == "" {
			lbl = "Agent"
		}
		items = append(items, kit.MenuItem{
			ID:      "agent:jump:" + p.UID,
			Label:   lbl,
			Detail:  det,
			Icon:    icon,
			Tone:    tone,
			Checked: p.UID == m.store.FocusedPaneUID,
			Data:    menuTargetData{paneUID: p.UID},
		})
	}
	if len(items) == 0 {
		items = append(items, kit.MenuItem{ID: "pane_agent", Label: "Open Agent Pane", Icon: "◆", Tone: kit.ToneAccent})
	}
	m.contextMenu.Open(title, anchorX, anchorY, true, items)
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
	switch {
	case item.ID == "open_palette":
		m.openCommandPalette()
		return nil
	case item.ID == "drop:split":
		return m.splitPaneUID(data.paneUID, data.direction, data.kind)
	case item.ID == "drop:newtab":
		focus := true
		return store.NewTabCmd(m.opts.Client, appport.NewTabRequest{
			Workspace: m.activeWorkspaceRef(),
			Kind:      data.kind,
			Focus:     &focus,
		})
	case item.ID == "tab:new":
		m.openNewTabPicker()
		return nil
	case item.ID == "tab:rename":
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
	case item.ID == "tab:close":
		if data.tabRef != "" {
			return store.CloseTabCmd(m.opts.Client, data.wsRef, data.tabRef, false)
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
	case item.ID == "pane:zoom":
		if data.paneUID != "" {
			return m.toggleZoomPane(data.paneUID)
		}
		return m.toggleZoomFocused()
	case item.ID == "pane:close":
		if data.paneUID != "" {
			return store.ClosePaneCmd(m.opts.Client, data.paneUID)
		}
		return m.closeFocusedPane()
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
			return m.focusPaneByUID(data.paneUID)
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
	wsRef := m.activeWorkspaceRef()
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
