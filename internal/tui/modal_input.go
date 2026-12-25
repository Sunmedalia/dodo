package tui

import (
	"fmt"
	"strings"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

// drawDropdown renders a compact menu anchored directly below (or above) m.Anchor
// so clicking controls like branch, split, mode, effort, and model stays contextual.
func (c *modalController) drawDropdown(screenW, screenH int, m *Modal) {
	a := c.a
	anchor := *m.Anchor

	maxDropdownRows := 12
	if m.MaxRows > 0 {
		maxDropdownRows = m.MaxRows
	}
	spaceBelow := max(0, screenH-1-(anchor.Y+anchor.H))
	spaceAbove := max(0, anchor.Y-1)
	maxSideH := min(screenH-2, max(spaceBelow, spaceAbove))
	maxRowsNoFilter := min(maxDropdownRows, max(1, maxSideH-2))

	maxRowW := displayWidth(m.Title) + 6
	maxLabelW := 0
	maxBadgeW := 0
	for _, it := range m.Items {
		lw := displayWidth(a.cleanASCII(it.Label))
		if it.Section {
			if lw+4 > maxRowW {
				maxRowW = lw + 4
			}
			continue
		}
		bw := displayWidth(a.cleanASCII(it.Badge))
		if lw > maxLabelW {
			maxLabelW = lw
		}
		if bw > maxBadgeW {
			maxBadgeW = bw
		}
		rw := lw
		if it.Detail != "" {
			rw += 5 + min(30, displayWidth(a.cleanASCII(it.Detail)))
		}
		if bw > 0 {
			rw += bw + 3
		}
		if rw > maxRowW {
			maxRowW = rw
		}
	}
	tableW := maxLabelW + maxBadgeW + 2
	if maxBadgeW > 0 {
		tableW = max(tableW, 2*maxBadgeW)
	}
	if len(m.Items) > maxRowsNoFilter {
		tableW++
	}
	if tableW > maxRowW {
		maxRowW = tableW
	}
	if m.Filterable && m.Placeholder != "" {
		if pw := displayWidth(m.Placeholder) + 4; pw > maxRowW {
			maxRowW = pw
		}
	}
	w := max(16, min(64, screenW-2, maxRowW+4))

	filterRows := 0
	if m.Filterable && (m.Input != "" || len(m.Items) > maxRowsNoFilter) {
		filterRows = 1
	}
	visibleCount := len(m.Visible)
	wantRows := max(1, min(maxDropdownRows, visibleCount))
	wantH := wantRows + 2 + filterRows

	openBelow := spaceBelow >= wantH || (spaceAbove < wantH && spaceBelow >= spaceAbove)

	var availH int
	if openBelow {
		availH = max(3+filterRows, spaceBelow)
	} else {
		availH = max(3+filterRows, spaceAbove)
	}
	h := min(wantH, availH)
	if h > screenH-2 {
		h = max(3, screenH-2)
	}
	if h < 4 {
		filterRows = 0
	}
	listH := max(1, h-2-filterRows)

	var y int
	if openBelow {
		y = anchor.Y + anchor.H
		if y+h > screenH-1 {
			y = max(1, screenH-1-h)
		}
	} else {
		y = anchor.Y - h
		if y < 1 {
			y = 1
		}
	}

	x := anchor.X
	if x+w > screenW-1 {
		x = anchor.X + anchor.W - w
	}
	if x+w > screenW {
		x = screenW - w
	}
	if x < 0 {
		x = 0
	}

	m.rect = core.Rect{X: x, Y: y, W: w, H: h}
	m.itemRect = core.Rect{}

	a.fill(m.rect, a.styles.Raised)
	badge := ""
	badgeSt := a.styles.Muted
	switch {
	case m.Loading:
		badge = spinnerGlyph(a.animFrame, a.ascii) + " loading"
		badgeSt = a.styles.Accent.Bold(true)
	case visibleCount != len(m.Items) && len(m.Items) > 0:
		if visibleCount == 0 {
			badge = fmt.Sprintf("0/%d", len(m.Items))
		} else {
			badge = fmt.Sprintf("%d/%d (%d)", m.Selected+1, visibleCount, len(m.Items))
		}
	case visibleCount > listH:
		badge = fmt.Sprintf("%d/%d", m.Selected+1, visibleCount)
	case m.Filterable && m.Input == "" && filterRows == 0:
		badge = "type to filter"
	}
	inner := a.drawPaneFrame(m.rect, m.Title, badge, badgeSt, true, 0)
	if m.Hint != "" && m.rect.W >= 18 {
		avail := m.rect.W - 6
		hint := a.cleanASCII(m.Hint)
		for displayWidth(hint) > avail {
			idx := max(strings.LastIndex(hint, " · "), strings.LastIndex(hint, " | "))
			if idx < 0 {
				hint = ""
				break
			}
			hint = hint[:idx]
		}
		if hint != "" {
			padded := " " + hint + " "
			a.put(m.rect.X+2, m.rect.Y+m.rect.H-1, displayWidth(padded), padded, a.styles.Raised.Foreground(a.palette.Muted))
		}
	}
	if inner.W <= 0 || inner.H <= 0 {
		return
	}

	listY := inner.Y
	if filterRows == 1 {
		inR := core.Rect{X: inner.X, Y: inner.Y, W: inner.W, H: 1}
		a.fill(inR, a.styles.Surface)
		prefix := "⌕ "
		if a.ascii {
			prefix = "/ "
		}
		prefixW := a.put(inR.X+1, inR.Y, max(0, inR.W-2), prefix, a.styles.Surface.Foreground(a.palette.Accent))
		textX := inR.X + 1 + prefixW
		textAvail := max(0, inR.X+inR.W-1-textX)
		ph := m.Placeholder
		if ph == "" {
			ph = "Search" + a.ellipsis()
		}
		m.textInput.SyncFrom(m.Input)
		cx := m.textInput.Render(
			a,
			textX, inR.Y, textAvail,
			a.styles.Surface.Foreground(a.palette.FG),
			a.styles.Surface.Foreground(a.palette.Muted),
			a.cleanASCII(ph),
			m.Secret,
		)
		if a.screen != nil {
			a.screen.ShowCursor(cx, inR.Y)
		}
		listY++
	}

	if m.Loading && len(m.Items) == 0 {
		a.put(inner.X+1, listY, max(0, inner.W-2), spinnerGlyph(a.animFrame, a.ascii)+" Loading"+a.ellipsis(), a.styles.Accent)
		return
	}
	if visibleCount == 0 {
		a.put(inner.X+1, listY, max(0, inner.W-2), "No matches", a.styles.Muted)
		return
	}
	start := 0
	if m.Selected >= listH {
		start = m.Selected - listH + 1
	}
	if listH > 1 && start > 0 && start == m.Selected && m.Visible[start-1].Section {
		start--
	}
	rows := min(listH, visibleCount-start)
	hasSB := visibleCount > listH && inner.W > 12
	contentW := inner.W
	if hasSB {
		contentW--
	}
	m.itemRect = core.Rect{X: inner.X, Y: listY, W: contentW, H: rows}
	m.firstItem = start
	a.drawModalList(m)
	if hasSB {
		a.drawScrollbar(inner.X+inner.W-1, listY, listH, visibleCount, start, listH)
	}
}

func (c *modalController) activateModalItem(idx int) bool {
	a := c.a
	prev := a.modal
	if prev == nil || !prev.isSelectable(idx) || prev.Visible[idx].Action == nil {
		return false
	}
	return c.activateModalAction(prev.Visible[idx].Action)
}

func (c *modalController) activateModalAction(action func()) bool {
	a := c.a
	prev := a.modal
	a.modal = nil
	a.inModalAction = true
	action()
	a.inModalAction = false
	if a.modal != nil && a.modal != prev && !a.modal.NoBack && !prev.Confirm && a.modal.Title != prev.Title {
		a.modalStack = append(a.modalStack, prev)
	} else if a.modal == nil {
		a.modalStack = nil
	}
	return true
}

func (c *modalController) handleModalKey(e *tcell.EventKey, name string) {
	a := c.a
	m := a.modal
	if m == nil {
		return
	}
	if m.OnKey != nil && m.OnKey(e, name) {
		return
	}
	if m.ScrollableBody {
		maxScroll := max(0, len(m.bodyWrapped)-max(1, m.bodyViewH))
		switch name {
		case "tab":
			if len(m.Visible) > 0 {
				m.Selected = (m.Selected + 1) % len(m.Visible)
				m.notifyHighlight()
			}
			return
		case "backtab", "shift+tab":
			if len(m.Visible) > 0 {
				m.Selected = (m.Selected - 1 + len(m.Visible)) % len(m.Visible)
				m.notifyHighlight()
			}
			return
		case "pageup":
			m.bodyScroll = max(0, m.bodyScroll-max(1, m.bodyViewH-2))
			return
		case "pagedown":
			m.bodyScroll = min(maxScroll, m.bodyScroll+max(1, m.bodyViewH-2))
			return
		case "home":
			m.bodyScroll = 0
			return
		case "end":
			m.bodyScroll = maxScroll
			return
		case "up", "ctrl+p", "k":
			if maxScroll > 0 {
				m.bodyScroll = max(0, m.bodyScroll-1)
				return
			}
		case "down", "ctrl+n", "j":
			if maxScroll > 0 {
				m.bodyScroll = min(maxScroll, m.bodyScroll+1)
				return
			}
		}
		if e.Str() == "g" {
			m.bodyScroll = 0
			return
		}
		if e.Str() == "G" {
			m.bodyScroll = maxScroll
			return
		}
	}
	if m.Confirm {
		switch name {
		case "y":
			c.activateModalItem(0)
			return
		case "n":
			c.closeModalOrBack()
			return
		}
	}
	switch name {
	case "escape":
		if m.Dropdown && m.Filterable && m.Input != "" {
			m.textInput.Clear()
			m.Input = ""
			m.Selected = 0
			m.refilter()
			m.notifyHighlight()
			return
		}
		c.closeModalOrBack()
	case "up", "ctrl+p":
		m.stepSelection(-1)
	case "down", "ctrl+n":
		m.stepSelection(1)
	case "pageup":
		m.stepSelection(-8)
	case "pagedown":
		m.stepSelection(8)
	case "enter":
		if m.Confirm {
			c.activateModalItem(m.Selected)
			return
		}
		if c.activateModalItem(m.Selected) {
			return
		}
		if m.OnSubmit != nil {
			prev := m
			inp := m.Input
			cb := m.OnSubmit
			a.modal = nil
			a.inModalAction = true
			cb(inp)
			a.inModalAction = false
			if a.modal != nil && a.modal != prev && !a.modal.NoBack && a.modal.Title != prev.Title {
				a.modalStack = append(a.modalStack, prev)
			} else if a.modal == nil {
				a.modalStack = nil
			}
		}
	default:
		editable := !m.Confirm && (m.Filterable || m.OnSubmit != nil)
		if !editable && !m.Confirm {
			switch name {
			case "j":
				m.stepSelection(1)
				return
			case "k":
				m.stepSelection(-1)
				return
			}
		}
		if editable {
			m.textInput.SyncFrom(m.Input)
			if handled, changed := m.textInput.HandleKey(e, name); handled {
				if changed {
					m.applyTextChange()
					m.notifyHighlight()
				}
			}
		}
	}
}

func (c *modalController) openCommandPalette() {
	a := c.a
	items := []ModalItem{
		{Label: "Toggle Terminal", Detail: "Open / focus / hide (kept alive) the terminal pane", Badge: a.shortcutBadge("pane.terminal", ""), Action: func() {
			a.togglePane(core.PaneTerminal)
		}},
		{Label: "Toggle Terminal Lock (Passthrough)", Detail: "Lock / unlock terminal passthrough so all keys go straight to PTY", Badge: a.shortcutBadge("workbench.toggle_lock", "Ctrl+Space g"), Action: a.toggleTerminalLock},
		{Label: "Toggle Diff Review", Detail: "Open / focus / hide multi-file Agent & Git diff review", Badge: a.shortcutBadge("pane.diff", ""), Action: func() {
			a.togglePane(core.PaneDiff)
		}},
		{Label: "Toggle Files (Read-Only)", Detail: "Open / focus / hide read-only file browser & viewer", Badge: a.shortcutBadge("pane.files", ""), Action: func() {
			a.togglePane(core.PaneFiles)
		}},
		{Label: "Git: Local Branches…", Detail: "List local branches and switch this workspace's checkout", Badge: a.shortcutBadge("git.branches", ""), Action: a.gitCtrl.openBranchModal},
		{Label: "Git: History & Branches", Detail: "Browse commits, commit diffs, branches, and stashes", Badge: a.shortcutBadge("git.history", ""), Action: a.gitCtrl.openHistoryView},
		{Label: "Git: Pull Requests", Detail: "Browse Open/Merged/Closed PRs, PR diffs, reviews, and actions (gh)", Badge: a.shortcutBadge("git.pr", ""), Action: a.gitCtrl.openPRView},
		{Label: "Git: Issues", Detail: "Browse Open/Closed GitHub issues, comments, and send to Agent (gh)", Badge: a.shortcutBadge("git.issues", ""), Action: a.gitCtrl.openIssuesView},
		{Label: "Git: Commit Staged Changes…", Detail: "Commit staged changes (with optional amend)", Badge: a.shortcutBadge("git.commit", ""), Action: func() { a.gitCtrl.openCommitModal(a.currentWorkspace()) }},
		{Label: "Git: Fetch", Detail: "Fetch latest refs from remote (`git fetch --prune`)", Badge: a.shortcutBadge("git.fetch", ""), Action: func() { a.gitCtrl.runGitSyncOp(a.currentWorkspace(), "fetch") }},
		{Label: "Git: Pull", Detail: "Fast-forward pull from upstream (`git pull --ff-only`)", Badge: a.shortcutBadge("git.pull", ""), Action: func() { a.gitCtrl.runGitSyncOp(a.currentWorkspace(), "pull") }},
		{Label: "Git: Push", Detail: "Push current branch to remote", Badge: a.shortcutBadge("git.push", ""), Action: func() { a.gitCtrl.runGitSyncOp(a.currentWorkspace(), "push") }},
		{Label: "Git: Stash Changes…", Detail: "Save tracked local changes onto the stash stack", Badge: a.shortcutBadge("git.stash", ""), Action: func() { a.gitCtrl.openStashPushModal(a.currentWorkspace()) }},
		{Label: "Git: Create Pull Request…", Detail: "Open a new pull request from the current branch (gh)", Badge: a.shortcutBadge("git.pr_create", ""), Action: func() { a.gitCtrl.openCreatePRModal(a.currentWorkspace()) }},
		{Label: "Git: Create Issue…", Detail: "Open a new GitHub issue in this repository (gh)", Badge: a.shortcutBadge("git.issue_create", ""), Action: func() { a.gitCtrl.openCreateIssueModal(a.currentWorkspace()) }},
		{Label: "Hide Pane", Detail: "Hide the focused pane but keep it running", Badge: a.shortcutBadge("pane.hide", ""), Action: a.hideActivePane},
		{Label: "Restore Hidden Pane…", Detail: "Bring back a hidden pane of this tab", Action: c.openHiddenPanesModal},
		{Label: "Close Pane", warning: true, Detail: "Destroy the focused pane (stops its shell / agent)", Badge: a.shortcutBadge("pane.close", ""), Action: a.closeActivePane},
		{Label: "Quick Open File", Detail: "Fuzzy open a file into Read-Only preview", Badge: a.shortcutBadge("app.quickOpen", ""), Action: func() {
			c.openQuickOpenModal()
		}},
		{Label: "Run Project Script…", Detail: "Run a configured (.dodo/config.jsonc) or discovered (package.json / Makefile) project script", Action: c.openProjectScriptsModal},
		{Label: "Workspaces & Worktrees Overview…", Detail: "Cross-worktree dashboard: Git status, Agent/blocked state, Diffs & listening ports", Action: c.openWorktreeDashboardModal},
		{Label: "New Tab (Choose Pane…)", Detail: "Open a new tab with Terminal / Files / Diff / Agent / Settings", Badge: a.shortcutBadge("tab.new", ""), Action: c.openNewTabPickerModal},
		{Label: "Next Tab", Detail: "Switch to the next tab of this workspace", Badge: a.shortcutBadge("tab.next", ""), Action: func() { a.cycleWorkspaceTab(1) }},
		{Label: "Previous Tab", Detail: "Switch to the previous tab of this workspace", Badge: a.shortcutBadge("tab.prev", ""), Action: func() { a.cycleWorkspaceTab(-1) }},
		{Label: "Switch Tab…", Detail: "Choose a tab in this workspace", Action: c.openWorkspaceTabsModal},
		{Label: "Jump to Agent…", Detail: "Find a running, blocked, or completed agent across workspaces", Action: func() { a.agentCtrl.openAgentSwitcher("") }},
		{Label: "Jump to Pane…", Detail: "Locate & focus any pane by title or ref (e.g. w1:t1:p2)", Action: c.openJumpPaneModal},
		{Label: "Rename Tab", Detail: "Name the current tab (empty restores auto name)", Action: c.openRenameTabModal},
		{Label: "Rename Pane", Detail: "Name the focused pane (empty restores auto name)", Action: func() {
			if p := a.currentPane(); p != nil {
				c.openRenamePaneModal(p.ID)
			}
		}},
		{Label: "Close Tab", warning: true, Detail: "Close the current tab and all of its panes", Badge: a.shortcutBadge("tab.close", ""), Action: a.closeActiveTab},
		{Label: "New Workspace", Detail: "Start an isolated workspace in a shared root or Git worktree", Badge: a.shortcutBadge("workspace.new", ""), Action: func() {
			c.openNewWorkspaceModal()
		}},
		{Label: "Rename Workspace", Detail: "Name the current workspace (empty restores auto name)", Action: func() {
			if ws := a.currentWorkspace(); ws != nil {
				c.openRenameWorkspaceModal(ws.ID)
			}
		}},
		{Label: "Close Workspace", warning: true, Detail: "Close the current workspace and all of its tabs", Action: func() {
			if ws := a.currentWorkspace(); ws != nil {
				a.closeWorkspace(ws.ID)
			}
		}},
		{Label: "New Terminal Session", Detail: "Add a shell session inside the terminal pane", Action: func() {
			a.addTerminalTab()
			a.SyncFocusWithActivePane()
		}},
		{Label: "Settings…", Detail: "Open unified Settings (general, model, mode, safety, hooks, MCP, skills & theme)", Badge: a.shortcutBadge("app.settings", "/settings"), Action: a.settingsCtrl.openConfigPane},
		{Label: "Set User Name…", Detail: "Choose your display name for groups and notifications", Action: func() { a.openUserNamePromptModal(false) }},
		{Label: "Settings: Hooks…", Detail: "Detect installed harnesses (Claude/Gemini/codex/Cursor/OpenCode/pi/agy) & manage hooks", Badge: a.shortcutBadge("app.hooks", "/hooks"), Action: a.settingsCtrl.openHooksConfigPane},
		{Label: "Open Agent Inbox…", Detail: "Open shared hook alerts & cross-harness messages in a tab", Badge: a.shortcutBadge("pane.inbox", ""), Action: a.inboxCtrl.openInboxPane},
		{Label: "Open Agent Group…", Detail: "Multi-agent @mention chat room (attach panes or launch CLIs)", Badge: a.shortcutBadge("pane.group", "Alt+G"), Action: a.groupCtrl.openGroupPane},
		{Label: "New Agent Group…", Detail: "Create a new multi-agent chat channel", Action: func() { c.openGroupCreateModal(0) }},
		{Label: "Send Message to Agent Inbox…", Detail: "Post a broadcast or direct @agent message to all harnesses", Badge: "/inbox", Action: c.openSendInboxModal},
		{Label: "Notification & Toast History…", Detail: "Review recent status, warning, and error toasts", Action: a.openToastHistoryModal},
		{Label: "Switch Model", Detail: "Switch active configured LLM model (saved to config.json)", Badge: "/model", Action: func() {
			c.openModelPickerModal()
		}},
		{Label: "Add LLM Provider…", Detail: "Set protocol, endpoint and credentials", Action: a.settingsCtrl.openNewProviderConfigPane},
		{Label: "Add LLM Model…", Detail: "Bind a model to a configured provider (live /models, or custom ID)", Action: func() {
			a.settingsCtrl.openAddModelConfigPane("")
		}},
		{Label: "Set Reasoning Effort…", Detail: "Configure off / low / medium / high / max reasoning budget", Badge: "/effort", Action: c.openEffortPickerModal},
		{Label: "Set Thinking Display…", Detail: "stream_collapse / expanded / collapsed / hidden", Badge: "/thinking", Action: c.openThinkingDisplayModal},
		{Label: "Toggle Latest Thinking Block", Detail: "Expand or collapse the most recent thinking chain", Badge: a.shortcutBadge("agent.toggleThinking", "Ctrl+O"), Action: func() {
			if ag := c.activeAgent(); ag != nil {
				ag.ToggleLatestThinking()
			}
		}},
		{Label: "Set Provider API Key", Detail: "Save or clear API key in 0600 .agent-secrets.json", Action: func() {
			c.openAPIKeyModal()
		}},
		{Label: "Resume Saved Session…", Detail: "Continue a previous Native Agent conversation in this workspace", Badge: "/resume", Action: c.openSessionsModal},
		{Label: "Search Agent Sessions (Full-Text)…", Detail: "Full-text search across saved Agent session transcripts & tool outputs", Action: c.openSessionSearchModal},
		{Label: "Reload Config", Detail: "Reload config.json & secrets and hot-apply to live sessions", Badge: a.shortcutBadge("app.reloadConfig", ""), Action: func() {
			a.reloadConfig(true)
		}},
		{Label: "Switch Theme", Detail: "Preview colors · Auto · Terminal Default", Badge: a.activeThemeBadge(), Action: func() {
			c.openThemePickerModal()
		}},
	}
	items = append(items, c.paletteScriptItems()...)
	items = append(items, a.settingsCtrl.paletteSettingItems()...)
	items = append(items,
		ModalItem{Label: "Jump to Pending Permission", Detail: "Focus the agent waiting for approval", Badge: a.shortcutBadge("agent.jumpPermission", ""), Action: func() {
			a.jumpToPermission()
		}},
		ModalItem{Label: "Split Right (Choose Pane…)", Detail: "Split horizontally with Terminal / Files / Diff / Agent / Settings", Badge: a.shortcutBadge("pane.splitRight", ""), Action: func() {
			c.openSplitPickerModal(core.SplitHorizontal)
		}},
		ModalItem{Label: "Split Down (Choose Pane…)", Detail: "Split vertically with Terminal / Files / Diff / Agent / Settings", Badge: a.shortcutBadge("pane.splitDown", ""), Action: func() {
			c.openSplitPickerModal(core.SplitVertical)
		}},
		ModalItem{Label: "Tasks", Detail: "Inspect runs, workers and decisions", Action: c.openTasks},
		ModalItem{Label: "Cross-Project Todos", Detail: "Approvals, unknown workers, failed runs & pending reviews across projects", Action: func() { c.openCrossProjectTodos(TodoFilter{}) }},
		ModalItem{Label: "Toggle Zen Mode", Detail: "Show only the focused pane in this client", Action: func() { a.zen = !a.zen; a.SyncFocusWithActivePane() }},
		ModalItem{Label: "Toggle Pane Fullscreen", Detail: "Fullscreen (zoom) or restore active pane", Badge: a.shortcutBadge("view.toggleZoom", ""), Action: a.toggleZoom},
		ModalItem{Label: "Toggle Workspace Sidebar", Detail: "Show or hide the left workspace list", Badge: a.shortcutBadge("view.toggleSidebar", ""), Action: a.toggleSidebar},
	)
	if ag := c.activeAgent(); ag != nil {
		items = append(items,
			ModalItem{Label: "Agent: Session Details", Detail: "Context, cache, tokens, cost and reasoning effort", Action: func() { a.agentCtrl.openUsage(ag.Snapshot()) }},
			ModalItem{Label: "Agent: Clear Conversation", Detail: "Reset current Agent session", Action: func() {
				if err := ag.Clear(); err != nil {
					a.Toast(err.Error())
					return
				}
				a.Toast("Conversation cleared")
			}},
			ModalItem{Label: "Agent: Rewind Turn / Checkpoint…", Detail: "Select a turn or checkpoint to restore conversation & files", Badge: "Esc Esc · /rewind", Action: func() {
				c.openRewindModal(ag)
			}},
		)
	}
	items = append(items,
		ModalItem{Label: "Layout: Presets (Main-Left / Even-H / Even-V / Grid)", Detail: "Rearrange visible panes with built-in layout presets", Badge: "Ctrl+Space M", Action: func() {
			a.openLayoutPresetsModal()
		}},
		ModalItem{Label: "Layout: Balance Split Ratios", Detail: "Equalize current split ratios without altering topology", Badge: "Ctrl+Space =", Action: func() {
			wsID, tabID := a.viewScope()
			if a.layoutPort().BalanceLayoutIn(wsID, tabID) {
				a.Toast("Balanced split ratios")
			}
		}},
		ModalItem{Label: "Pane: Swap with Next Pane", Detail: "Swap active pane with next visible pane", Badge: "Ctrl+Space }", Action: func() {
			wsID, tabID := a.viewScope()
			if a.layoutPort().SwapActivePaneCycleIn(wsID, tabID, 1) {
				a.Toast("Swapped pane with next")
			}
		}},
		ModalItem{Label: "Pane: Swap with Previous Pane", Detail: "Swap active pane with previous visible pane", Badge: "Ctrl+Space {", Action: func() {
			wsID, tabID := a.viewScope()
			if a.layoutPort().SwapActivePaneCycleIn(wsID, tabID, -1) {
				a.Toast("Swapped pane with previous")
			}
		}},
		ModalItem{Label: "Pane: Break Pane to New Tab", Detail: "Move active pane into its own tab (keep-alive)", Badge: "Ctrl+Space !", Action: func() {
			if p := a.currentPane(); p != nil {
				if _, err := a.breakPane(p.ID, ""); err != nil {
					a.Toast(err.Error())
				} else {
					a.SyncFocusWithActivePane()
					a.Toast("Moved pane to new tab")
				}
			}
		}},
		ModalItem{Label: "Pane: Join Pane into Another Tab/Pane…", Detail: "Move active pane into another pane's split", Action: func() {
			a.openJoinPaneModal()
		}},
		ModalItem{Label: "Terminal: Toggle Synchronize Panes (Broadcast)", Detail: "Broadcast keyboard input to all visible terminals in tab", Badge: "Ctrl+Space S", Action: func() {
			wsID, tabID := a.viewScope()
			if a.layoutPort().ToggleSyncInputIn(wsID, tabID) {
				a.Toast("Synchronize-panes ON")
			} else {
				a.Toast("Synchronize-panes OFF")
			}
		}},
		ModalItem{Label: "Popup: Toggle Floating Scratchpad Terminal", Detail: "Overlay terminal without disturbing BSP splits", Badge: "Alt+Space", Action: func() {
			a.toggleFloatingPopup()
		}},
		ModalItem{Label: "Popup: Run Command in Floating Window…", Detail: "Launch lazygit/htop/command in temporary popup", Action: func() {
			a.openRunPopupPrompt()
		}},
		ModalItem{Label: "Multi-Client: Toggle Window Size Policy", Detail: fmt.Sprintf("Switch smallest / latest (current: %s)", a.cfg.WindowSizePolicy), Action: func() {
			a.toggleWindowSizePolicy()
		}},
		ModalItem{Label: "Multi-Client: Toggle Independent Views (Grouped Session)", Detail: fmt.Sprintf("Switch mirror / independent per-client workspaces (current: %s)", a.cfg.MultiClientMode), Action: func() {
			a.toggleMultiClientMode()
		}},
		ModalItem{Label: "Terminal: Enter Copy Mode", Detail: "Vi scrollback navigation, visual selection & copy", Badge: "Ctrl+Space [", Action: func() {
			a.termUI.enterTerminalCopyMode(false, false, false)
		}},
		ModalItem{Label: "Terminal: Search Scrollback (Regex)", Detail: "Regex search across full terminal scrollback", Badge: "Ctrl+Space /", Action: func() {
			a.termUI.enterTerminalCopyMode(true, false, false)
		}},
		ModalItem{Label: "Terminal: Quick-Hint URLs & Files", Detail: "Jump to file:line in Files pane or open URL", Badge: "Ctrl+Space u", Action: func() {
			a.termUI.enterTerminalCopyMode(false, false, true)
		}},
		ModalItem{Label: "Session: Save Workbench Snapshot", Detail: "Persist workspaces, tabs, hidden panes, CWDs & Agent sessions", Action: func() {
			a.saveSessionSnapshotNow()
		}},
		ModalItem{Label: "Session: Restore Last Snapshot", Detail: "Reconstruct saved workspaces, tabs & Agent sessions", Action: func() {
			a.restoreSessionSnapshotNow()
		}},
		ModalItem{Label: "Session: View Restore Report & Retry Failed Items", Detail: "Inspect restored boundaries, retry failed items, or handle protected snapshots", Action: func() {
			c.openCurrentRestoreReportModal()
		}},
		ModalItem{Label: "Diagnostics: Show Local Health Summary", Detail: "Inspect redacted session, event, inbox retry, and orchestration health", Action: func() {
			c.openDiagnosticsModal()
		}},
	)
	if a.sessionSaver != nil && a.sessionSaver.IsPaused() {
		items = append(items, ModalItem{
			Label:  "Session: Resume Auto-Save (Discard Saved Snapshot)",
			Detail: "Start auto-saving the current workspace instead of keeping the un-restored snapshot",
			Action: func() {
				if sp := a.sessionPort(); sp != nil {
					_, _, _ = sp.Dispose("resume_autosave")
				}
				a.resumeSessionAutoSave()
				if a.sessionSaver != nil {
					a.sessionSaver.MarkDirty()
				}
				a.Toast("Session auto-save resumed")
			},
		})
	}
	if a.projectsCtrl.projectClient() != nil {
		items = append(items,
			ModalItem{Label: switchProjects, Detail: "Search running and recent projects", Badge: a.shortcutBadge("project.switch", ""), Action: func() { a.projectsCtrl.projectPicker(switchProjects) }},
			ModalItem{Label: "Open Project…", Detail: "Open a directory in this terminal", Action: a.projectsCtrl.openProject},
			ModalItem{Label: stopProjects, Detail: "Stop a project and its terminals", Action: func() { a.projectsCtrl.projectPicker(stopProjects) }},
			ModalItem{Label: forgetProjects, Detail: "Forget a project without stopping it", Action: func() { a.projectsCtrl.projectPicker(forgetProjects) }},
		)
	}
	if a.daemon != nil {
		items = append(items,
			ModalItem{Label: "Detach from Daemon", Detail: "Leave workspaces running in background", Badge: a.shortcutBadge("app.quit", ""), Action: func() {
				a.detachReq = true
			}},
			ModalItem{Label: "Shutdown Daemon", Detail: "Stop background daemon and all panes", Action: func() {
				a.RequestQuit()
			}},
		)
	} else {
		items = append(items, ModalItem{Label: "Quit dodo", Detail: "Exit workbench", Badge: a.shortcutBadge("app.quit", ""), Action: func() {
			a.RequestQuit()
		}})
	}

	c.openModal(&Modal{
		Title:       "Command Palette",
		Placeholder: "Type a command…",
		Hint:        "↑/↓ navigate · Enter run · Esc close",
		Filterable:  true,
		mouseSelect: true,
		Items:       items,
	})
}
