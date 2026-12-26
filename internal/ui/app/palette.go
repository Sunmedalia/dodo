package app

import (
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
)

func (m *WorkbenchModel) commandPaletteItems() []kit.PickerItem {
	items := []kit.PickerItem{
		{ID: "split_right_terminal", Title: "Split Right (Terminal)", Category: "Split", CategoryTone: kit.ToneSuccess, Shortcut: "^B %", Keywords: "horizontal vertical pane shell"},
		{ID: "split_right_agent", Title: "Split Right (Agent)", Category: "Split", CategoryTone: kit.ToneAccent, Shortcut: "^B V", Keywords: "ai chat pane"},
		{ID: "split_down_terminal", Title: "Split Down (Terminal)", Category: "Split", CategoryTone: kit.ToneSuccess, Shortcut: "^B \"", Keywords: "horizontal shell pane"},
		{ID: "split_down_agent", Title: "Split Down (Agent)", Category: "Split", CategoryTone: kit.ToneAccent, Shortcut: "^B S", Keywords: "ai chat pane"},
		{ID: "pane_agent", Title: "Focus or Split Agent Pane", Category: "Pane", CategoryTone: kit.ToneAccent, Shortcut: "^B a", Keywords: "new agent ai"},
		{ID: "pane_terminal", Title: "Focus or Split Terminal Pane", Category: "Pane", CategoryTone: kit.ToneSuccess, Shortcut: "^B t", Keywords: "new terminal shell"},
		{ID: "pane_files", Title: "Focus or Split Files Pane", Category: "Pane", CategoryTone: kit.ToneInfo, Shortcut: "^B f", Keywords: "new files tree viewer"},
		{ID: "pane_diff", Title: "Focus or Split Diff & Git Review Pane", Category: "Pane", CategoryTone: kit.ToneWarning, Shortcut: "^B g", Keywords: "new review diff git"},
		{ID: "git.branches", Title: "Git: Local Branches…", Category: "Git", CategoryTone: kit.ToneInfo, Keywords: "git branch switch checkout"},
		{ID: "git.history", Title: "Git: History & Branches", Category: "Git", CategoryTone: kit.ToneInfo, Keywords: "git log commits branches stashes"},
		{ID: "git.pr", Title: "Git: Pull Requests", Category: "Git", CategoryTone: kit.ToneAccent, Keywords: "git github pr review"},
		{ID: "git.issues", Title: "Git: Issues", Category: "Git", CategoryTone: kit.ToneAccent, Keywords: "git github issues"},
		{ID: "git.commit", Title: "Git: Commit Staged Changes…", Category: "Git", CategoryTone: kit.ToneSuccess, Keywords: "git commit staged"},
		{ID: "git.fetch", Title: "Git: Fetch", Category: "Git", CategoryTone: kit.ToneNeutral, Keywords: "git remote fetch"},
		{ID: "git.pull", Title: "Git: Pull", Category: "Git", CategoryTone: kit.ToneInfo, Keywords: "git remote pull"},
		{ID: "git.push", Title: "Git: Push", Category: "Git", CategoryTone: kit.ToneWarning, Keywords: "git remote push"},
		{ID: "git.stash", Title: "Git: Stash Changes…", Category: "Git", CategoryTone: kit.ToneNeutral, Keywords: "git stash wip"},
		{ID: "git.pr_create", Title: "Git: Create Pull Request…", Category: "Git", CategoryTone: kit.ToneSuccess, Keywords: "git github pr new create"},
		{ID: "git.issue_create", Title: "Git: Create Issue…", Category: "Git", CategoryTone: kit.ToneSuccess, Keywords: "git github issue new create"},
		{ID: "pane_inbox", Title: "Focus or Split Inbox Pane", Category: "Pane", CategoryTone: kit.ToneInfo, Shortcut: "^B i", Keywords: "messages handoff inbox"},
		{ID: "pane_group", Title: "Focus or Split Group Chat Pane", Category: "Pane", CategoryTone: kit.ToneAccent, Shortcut: "^B M", Keywords: "group room discuss"},
		{ID: "pane_config", Title: "Focus or Split Settings / Config Pane", Category: "Pane", CategoryTone: kit.ToneNeutral, Shortcut: "^B C", Keywords: "settings config preferences theme"},
		{ID: "inbox_send", Title: "Send Inbox Message", Category: "Inbox", CategoryTone: kit.ToneInfo, Keywords: "inbox notify handoff"},
		{ID: "new_group", Title: "Create New Group Channel", Category: "Group", CategoryTone: kit.ToneAccent, Keywords: "group room create"},
		{ID: "open_tasks", Title: "Orchestration Runs & Tasks", Category: "Ops", CategoryTone: kit.ToneAccent, Shortcut: "^B O", Keywords: "runs tasks workers gates verify"},
		{ID: "open_scripts", Title: "Workspace Scripts & Ports", Category: "Ops", CategoryTone: kit.ToneSuccess, Shortcut: "^B B", Keywords: "scripts ports run makefile package"},
		{ID: "open_diagnostics", Title: "Workbench & Daemon Diagnostics", Category: "Ops", CategoryTone: kit.ToneInfo, Shortcut: "^B D", Keywords: "health doctor diagnostics"},
		{ID: "open_restore", Title: "Session Restore Report", Category: "Ops", CategoryTone: kit.ToneWarning, Keywords: "restore recovery snapshot"},
		{ID: "switch_project", Title: "Switch Project (Multi-Project)", Category: "Workspace", CategoryTone: kit.ToneAccent, Shortcut: "^B E", Keywords: "project repo daemon switch"},
		{ID: "open_worktrees", Title: "Worktrees & Ports Dashboard", Category: "Workspace", CategoryTone: kit.ToneSuccess, Keywords: "worktrees branches ports git"},
		{ID: "open_todos", Title: "Workbench Todos & Attention", Category: "Ops", CategoryTone: kit.ToneWarning, Shortcut: "^B Y", Keywords: "todos attention approvals reviews tasks"},
		{ID: "open_toasts", Title: "Notification History", Category: "Ops", CategoryTone: kit.ToneNeutral, Keywords: "toasts notifications alerts log"},
		{ID: "toggle_zen", Title: "Toggle Zen Mode (Hide Chrome)", Category: "View", CategoryTone: kit.ToneAccent, Shortcut: "^B Z", Keywords: "zen focus distraction fullscreen"},
		{ID: "toggle_zoom", Title: "Toggle Zoom Active Pane", Category: "Pane", CategoryTone: kit.ToneInfo, Shortcut: "^B z", Keywords: "maximize fullscreen"},
		{ID: "hide_pane", Title: "Hide Active Pane (Keep Running)", Category: "Pane", CategoryTone: kit.ToneNeutral, Shortcut: "^B I", Keywords: "collapse background"},
		{ID: "restore_hidden", Title: "Restore Hidden Pane", Category: "Pane", CategoryTone: kit.ToneInfo, Shortcut: "^B R", Keywords: "unhide show collapsed"},
		{ID: "rename_pane", Title: "Rename Active Pane", Category: "Pane", CategoryTone: kit.ToneNeutral, Shortcut: "^B r", Keywords: "title label"},
		{ID: "jump_pane", Title: "Jump to Pane", Category: "Pane", CategoryTone: kit.ToneInfo, Shortcut: "^B N", Keywords: "focus find pane"},
		{ID: "close_pane", Title: "Close Active Pane", Category: "Pane", CategoryTone: kit.ToneError, Shortcut: "^B x", Keywords: "kill pane"},
		{ID: "swap_prev", Title: "Swap Pane Previous", Category: "Layout", CategoryTone: kit.ToneNeutral, Shortcut: "^B {", Keywords: "reorder move"},
		{ID: "swap_next", Title: "Swap Pane Next", Category: "Layout", CategoryTone: kit.ToneNeutral, Shortcut: "^B }", Keywords: "reorder move"},
		{ID: "balance_layout", Title: "Balance Layout Ratios", Category: "Layout", CategoryTone: kit.ToneInfo, Shortcut: "^B =", Keywords: "equalize bsp"},
		{ID: "cycle_preset", Title: "Cycle Layout Preset", Category: "Layout", CategoryTone: kit.ToneInfo, Shortcut: "^B Space", Keywords: "main-left even-h even-v grid"},
		{ID: "preset_main_left", Title: "Apply Preset: Main Left", Category: "Layout", CategoryTone: kit.ToneNeutral, Keywords: "preset"},
		{ID: "preset_even_h", Title: "Apply Preset: Even Horizontal", Category: "Layout", CategoryTone: kit.ToneNeutral, Keywords: "preset columns"},
		{ID: "preset_even_v", Title: "Apply Preset: Even Vertical", Category: "Layout", CategoryTone: kit.ToneNeutral, Keywords: "preset rows"},
		{ID: "preset_grid", Title: "Apply Preset: Grid", Category: "Layout", CategoryTone: kit.ToneNeutral, Keywords: "preset tiles"},
		{ID: "toggle_sidebar", Title: "Toggle Sidebar", Category: "View", CategoryTone: kit.ToneInfo, Shortcut: "^B e", Keywords: "explorer workspaces panel"},
		{ID: "quick_open", Title: "Quick Open File", Category: "Files", CategoryTone: kit.ToneInfo, Shortcut: "^P", Keywords: "find file mru fuzzy"},
		{ID: "agent_switcher", Title: "Switch Agent (All Workspaces)", Category: "Agent", CategoryTone: kit.ToneAccent, Shortcut: "^B A", Keywords: "claude codex dodo external"},
		{ID: "jump_permission", Title: "Jump to Pending Approval", Category: "Agent", CategoryTone: kit.ToneWarning, Shortcut: "^B P", Keywords: "permission blocked"},
		{ID: "jump_back", Title: "Return to Previous Pane (After Notification Jump)", Category: "Nav", CategoryTone: kit.ToneAccent, Shortcut: "^B -", Keywords: "back return jump notification"},
		{ID: "toggle_popup", Title: "Toggle Floating Popup", Category: "View", CategoryTone: kit.ToneInfo, Shortcut: "^B u", Keywords: "scratchpad modal overlay"},
		{ID: "run_popup_cmd", Title: "Run Command in Floating Popup", Category: "View", CategoryTone: kit.ToneInfo, Shortcut: "^B U", Keywords: "lazygit htop popup"},
		{ID: "toggle_term_lock", Title: "Toggle Terminal Lock (Passthrough)", Category: "Mode", CategoryTone: kit.ToneWarning, Shortcut: "^B G", Keywords: "lock unlock passthrough"},
		{ID: "new_tab", Title: "New Tab", Category: "Tab", CategoryTone: kit.ToneSuccess, Shortcut: "^B c", Keywords: "create tab"},
		{ID: "next_tab", Title: "Next Tab", Category: "Tab", CategoryTone: kit.ToneNeutral, Shortcut: "^B n", Keywords: "switch tab"},
		{ID: "prev_tab", Title: "Previous Tab", Category: "Tab", CategoryTone: kit.ToneNeutral, Shortcut: "^B p", Keywords: "switch tab"},
		{ID: "rename_tab", Title: "Rename Active Tab", Category: "Tab", CategoryTone: kit.ToneNeutral, Shortcut: "^B ,", Keywords: "title"},
		{ID: "close_tab", Title: "Close Active Tab", Category: "Tab", CategoryTone: kit.ToneError, Shortcut: "^B &", Keywords: "kill tab"},
		{ID: "switch_workspace", Title: "Switch Workspace", Category: "Workspace", CategoryTone: kit.ToneAccent, Shortcut: "^B w", Keywords: "project worktree"},
		{ID: "new_workspace", Title: "New Workspace / Git Worktree", Category: "Workspace", CategoryTone: kit.ToneSuccess, Shortcut: "^B W", Keywords: "create workspace worktree"},
		{ID: "new_worktree", Title: "New Git Worktree Workspace", Category: "Workspace", CategoryTone: kit.ToneSuccess, Keywords: "worktree branch isolated"},
		{ID: "rename_workspace", Title: "Rename Active Workspace", Category: "Workspace", CategoryTone: kit.ToneNeutral, Shortcut: "^B $", Keywords: "title workspace"},
		{ID: "close_workspace", Title: "Close Active Workspace", Category: "Workspace", CategoryTone: kit.ToneError, Keywords: "kill delete remove worktree"},
		{ID: "open_theme_picker", Title: "Theme: Switch Theme (Live Preview · 47+ Presets)…", Category: "Theme", CategoryTone: kit.ToneInfo, Keywords: "color appearance preset tokyo catppuccin dracula nord"},
		{ID: "toggle_theme_transparent", Title: "Theme: Toggle Transparent Background", Category: "Theme", CategoryTone: kit.ToneInfo, Keywords: "glass opaque transparent canvas"},
		{ID: "cycle_theme", Title: "Cycle Theme (dark/light/high-contrast/auto)", Category: "Theme", CategoryTone: kit.ToneInfo, Shortcut: "^B m", Keywords: "color appearance"},
		{ID: "theme_dark", Title: "Theme: Dark", Category: "Theme", CategoryTone: kit.ToneNeutral, Keywords: "color mode"},
		{ID: "theme_light", Title: "Theme: Light", Category: "Theme", CategoryTone: kit.ToneNeutral, Keywords: "color mode"},
		{ID: "theme_hc", Title: "Theme: High Contrast", Category: "Theme", CategoryTone: kit.ToneNeutral, Keywords: "color mode accessible"},
		{ID: "theme_auto", Title: "Theme: Auto (Terminal OSC 2031)", Category: "Theme", CategoryTone: kit.ToneNeutral, Keywords: "color mode sync"},
		{ID: "copy_mode", Title: "Enter Copy Mode", Category: "Pane", CategoryTone: kit.ToneInfo, Shortcut: "^B [", Keywords: "scrollback select yank"},
		{ID: "pane_search", Title: "Search in Focused Pane", Category: "Pane", CategoryTone: kit.ToneInfo, Shortcut: "^B /", Keywords: "find grep"},
		{ID: "quick_hints", Title: "Quick Hints (URLs / Paths)", Category: "Pane", CategoryTone: kit.ToneInfo, Shortcut: "^B y", Keywords: "links jump copy"},
		{ID: "new_term_tab", Title: "New Terminal Sub-Tab", Category: "Pane", CategoryTone: kit.ToneSuccess, Shortcut: "^B T", Keywords: "shell subtab"},
		{ID: "prev_term_tab", Title: "Previous Terminal Sub-Tab", Category: "Pane", CategoryTone: kit.ToneNeutral, Shortcut: "^B <", Keywords: "shell subtab"},
		{ID: "next_term_tab", Title: "Next Terminal Sub-Tab", Category: "Pane", CategoryTone: kit.ToneNeutral, Shortcut: "^B >", Keywords: "shell subtab"},
		{ID: "close_term_tab", Title: "Close Terminal Sub-Tab", Category: "Pane", CategoryTone: kit.ToneError, Shortcut: "^B X", Keywords: "shell subtab"},
		{ID: "restart_term_tab", Title: "Restart Terminal Sub-Tab", Category: "Pane", CategoryTone: kit.ToneWarning, Shortcut: "^B ^R", Keywords: "respawn shell"},
		{ID: "toggle_sync_input", Title: "Toggle Sync Input Broadcast", Category: "Pane", CategoryTone: kit.ToneWarning, Shortcut: "^B *", Keywords: "synchronize panes broadcast"},
		{ID: "refresh_snapshot", Title: "Refresh Workbench Snapshot", Category: "Session", CategoryTone: kit.ToneNeutral, Keywords: "sync reload"},
		{ID: "show_help", Title: "Show Keybinding Help", Category: "View", CategoryTone: kit.ToneInfo, Shortcut: "^B ?", Keywords: "shortcuts cheatsheet"},
		{ID: "detach", Title: "Detach Client", Category: "Session", CategoryTone: kit.ToneWarning, Shortcut: "^B d", Keywords: "leave disconnect"},
		{ID: "quit_modal", Title: "Quit / Shutdown Daemon", Category: "Session", CategoryTone: kit.ToneError, Shortcut: "^B Q", Keywords: "exit stop"},
	}
	for i := range items {
		if items[i].Shortcut != "" {
			items[i].Shortcut = m.shortcut(items[i].ID, items[i].Shortcut)
		}
	}
	return items
}

func (m *WorkbenchModel) executePaletteAction(id string) runtime.Cmd {
	switch id {
	case "split_right_terminal":
		return m.splitFocused("right", "terminal")
	case "split_right_agent":
		return m.splitFocused("right", "agent")
	case "split_down_terminal":
		return m.splitFocused("down", "terminal")
	case "split_down_agent":
		return m.splitFocused("down", "agent")
	case "pane_agent":
		return m.focusOrSplitKind("agent")
	case "pane_terminal":
		return m.focusOrSplitKind("terminal")
	case "pane_files":
		return m.focusOrSplitKind("files")
	case "pane_diff":
		return m.focusOrSplitKind("diff")
	case "pane_inbox":
		return m.openOrToggleInboxTab()
	case "pane_group":
		return m.focusOrSplitKind("group")
	case "pane_config":
		return m.focusOrSplitKind("config")
	case "inbox_send":
		m.openInboxQuickSend()
		return nil
	case "new_group":
		m.openCreateGroupForm()
		return nil
	case "open_tasks":
		return m.openTasksModal()
	case "open_scripts":
		return m.openScriptsModal()
	case "open_diagnostics":
		return m.openDiagnosticsModal()
	case "open_restore":
		return m.openRestoreModal()
	case "switch_project":
		return m.openProjectsModal()
	case "open_worktrees":
		return m.openWorktreesModal()
	case "open_todos":
		return m.openTodosModal()
	case "open_toasts":
		return m.openToastsModal()
	case "toggle_zen":
		return m.toggleZenMode()
	case "toggle_zoom":
		return m.toggleZoomFocused()
	case "hide_pane":
		return m.hideFocusedPane()
	case "restore_hidden":
		return m.openHiddenPanesPicker()
	case "rename_pane":
		m.openPrompt(promptRenamePane)
		return nil
	case "jump_pane":
		m.openJumpPanePicker()
		return nil
	case "close_pane":
		return m.closeFocusedPane()
	case "swap_prev":
		return m.swapFocusedPane(-1)
	case "swap_next":
		return m.swapFocusedPane(1)
	case "balance_layout":
		return m.balanceLayout()
	case "cycle_preset":
		return m.cycleLayoutPreset()
	case "preset_main_left":
		return m.applyPreset("main-left")
	case "preset_even_h":
		return m.applyPreset("even-h")
	case "preset_even_v":
		return m.applyPreset("even-v")
	case "preset_grid":
		return m.applyPreset("grid")
	case "toggle_sidebar":
		m.store.ToggleSidebar()
		if !m.store.SidebarOpen {
			m.sidebarFocused = false
		}
		return m.syncPaneGeometries(false)
	case "quick_open":
		return m.openQuickOpen()
	case "agent_switcher":
		m.openAgentSwitcher()
		return nil
	case "jump_permission":
		return m.jumpToPendingPermission()
	case "jump_back":
		return m.returnFromNotification()
	case "toggle_popup":
		return m.togglePopup()
	case "run_popup_cmd":
		m.openRunPopupForm()
		return nil
	case "toggle_term_lock":
		return m.toggleTermLock()
	case "new_tab":
		return m.openNewTabPicker()
	case "next_tab":
		return m.switchTabOffset(1)
	case "prev_tab":
		return m.switchTabOffset(-1)
	case "rename_tab":
		m.openPrompt(promptRenameTab)
		return nil
	case "close_tab":
		return m.closeActiveTab()
	case "switch_workspace":
		m.openWorkspaceSwitcher()
		return nil
	case "new_workspace":
		m.openNewWorkspaceForm(false)
		return nil
	case "new_worktree":
		m.openNewWorkspaceForm(true)
		return nil
	case "rename_workspace":
		m.openPrompt(promptRenameWorkspace)
		return nil
	case "close_workspace":
		if ws := m.store.ActiveWorkspace(); ws != nil {
			return m.requestCloseWorkspace(*ws)
		}
		return nil
	case "open_theme_picker":
		m.openThemePicker()
		return nil
	case "toggle_theme_transparent":
		return m.toggleThemeTransparent()
	case "cycle_theme":
		return m.cycleTheme()
	case "theme_dark":
		return m.setAndPersistTheme("dark")
	case "theme_light":
		return m.setAndPersistTheme("light")
	case "theme_hc":
		return m.setAndPersistTheme("high-contrast")
	case "theme_auto":
		return m.setAndPersistTheme("auto")
	case "copy_mode":
		return m.dispatchFocusAction(pane.FocusActionMsg{Action: "copy_mode"})
	case "pane_search":
		return m.dispatchFocusAction(pane.FocusActionMsg{Action: "search"})
	case "quick_hints":
		return m.dispatchFocusAction(pane.FocusActionMsg{Action: "quick_hints"})
	case "new_term_tab":
		return m.dispatchFocusAction(pane.FocusActionMsg{Action: "new_term_tab"})
	case "prev_term_tab":
		return m.dispatchFocusAction(pane.FocusActionMsg{Action: "prev_term_tab"})
	case "next_term_tab":
		return m.dispatchFocusAction(pane.FocusActionMsg{Action: "next_term_tab"})
	case "close_term_tab":
		return m.dispatchFocusAction(pane.FocusActionMsg{Action: "close_term_tab"})
	case "restart_term_tab":
		return m.dispatchFocusAction(pane.FocusActionMsg{Action: "restart_term_tab"})
	case "toggle_sync_input":
		return m.toggleSyncInput()
	case "refresh_snapshot":
		return store.RefreshCmd(m.opts.Client, m.store.NextRefreshSeq())
	case "show_help":
		m.openHelpModal()
		return nil
	case "detach":
		return runtime.Quit("detach")
	case "git.branches", "git.history", "git.pr", "git.issues", "git.commit", "git.fetch", "git.pull", "git.push", "git.stash", "git.pr_create", "git.issue_create":
		return m.dispatchGitFocusAction(id)
	case "quit_modal":
		m.openQuitModal()
		return nil
	default:
		return nil
	}
}
