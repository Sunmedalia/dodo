package tui

import (
	"dodo/internal/core"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/gdamore/tcell/v3"
)

func (a *App) clientTermLocked() bool {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			return c.termLocked
		}
	}
	return a.termLocked
}

func (a *App) setClientTermLocked(locked bool) {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			c.termLocked = locked
			return
		}
	}
	a.termLocked = locked
}

func (a *App) activeTermLocked() bool {
	if a.mirror != nil {
		return a.mirror.activeTermLocked()
	}
	return a.termLocked
}

func (a *App) clientLockedPending() []*tcell.EventKey {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			return c.lockedPending
		}
	}
	return a.termUI.lockedPending
}

func (a *App) setClientLockedPending(keys []*tcell.EventKey) {
	if a.mirror != nil && a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); c != nil {
			c.lockedPending = keys
			return
		}
	}
	a.termUI.lockedPending = keys
}

func (a *App) unlockAllTerminalLocks() {
	if a.mirror != nil {
		for _, c := range a.mirror.clients {
			c.termLocked = false
			c.prefix = ""
			c.lockedPending = nil
		}
	}
	a.termLocked = false
	a.prefix = ""
	a.termUI.lockedPending = nil
	a.Toast("Terminal unlocked")
}

func (a *App) toggleTerminalLock() {
	locked := !a.clientTermLocked()
	a.setClientTermLocked(locked)
	a.setClientPrefix("")
	a.setClientLockedPending(nil)
	if locked {
		a.Toast("Terminal LOCKED — keys pass straight to PTY (Ctrl+Space g to unlock)")
	} else {
		a.Toast("Terminal unlocked")
	}
}

func (a *App) sendLiteralPrefixToTerminal() bool {
	p := a.currentPane()
	if p == nil || a.paneDesc(p).Kind != core.PaneTerminal {
		return false
	}
	tab := paneTerminalPort(p)
	if tab == nil || tab.IsExited() {
		return false
	}
	return tab.SendKey(uv.Key{Code: ' ', Mod: uv.ModCtrl})
}

func (a *App) executeKeyAction(action string) bool {
	switch canonicalKeyAction(action) {
	case "app.prefix":
		a.setClientPrefix("ctrl+space")
		return true
	case "app.settings":
		a.settingsCtrl.openConfigPane()
		return true
	case "app.hooks":
		a.settingsCtrl.openHooksConfigPane()
		return true
	case "app.reload_config":
		a.reloadConfig(true)
		return true
	case "app.switch_theme":
		a.modalCtrl.openThemePickerModal()
		return true
	case "pane.hide":
		a.hideActivePane()
		return true
	case "pane.toggle_floating":
		a.toggleFloatingPopup()
		return true
	case "pane.toggle_sync_input":
		wsID, tabID := a.viewScope()
		on := a.layoutPort().ToggleSyncInputIn(wsID, tabID)
		if on {
			a.Toast("Synchronize-panes ON (broadcasting to visible terminals)")
		} else {
			a.Toast("Synchronize-panes OFF")
		}
		return true
	case "pane.layout_presets":
		a.openLayoutPresetsModal()
		return true
	case "pane.balance_layout":
		wsID, tabID := a.viewScope()
		if a.layoutPort().BalanceLayoutIn(wsID, tabID) {
			a.Toast("Balanced split ratios")
		}
		return true
	case "pane.swap_prev":
		wsID, tabID := a.viewScope()
		if a.layoutPort().SwapActivePaneCycleIn(wsID, tabID, -1) {
			a.Toast("Swapped pane with previous")
		}
		return true
	case "pane.swap_next":
		wsID, tabID := a.viewScope()
		if a.layoutPort().SwapActivePaneCycleIn(wsID, tabID, 1) {
			a.Toast("Swapped pane with next")
		}
		return true
	case "pane.break":
		if vs := a.currentView(); vs.ActivePaneID > 0 {
			if _, err := a.breakPane(vs.ActivePaneID, ""); err != nil {
				a.Toast(err.Error())
			} else {
				a.SyncFocusWithActivePane()
				a.Toast("Moved pane to new tab")
			}
		}
		return true
	case "terminal.copy_mode":
		a.termUI.enterTerminalCopyMode(false, false, false)
		return true
	case "terminal.copy_search":
		a.termUI.enterTerminalCopyMode(true, false, false)
		return true
	case "terminal.quick_hints":
		a.termUI.enterTerminalCopyMode(false, false, true)
		return true
	case "agent.toggle_thinking":
		if ag := a.modalCtrl.activeAgent(); ag != nil {
			ag.ToggleLatestThinking()
		}
		return true
	case "git.branches":
		a.gitCtrl.openBranchModal()
		return true
	case "git.pr":
		a.gitCtrl.openPRView()
		return true
	case "git.issues":
		a.gitCtrl.openIssuesView()
		return true
	case "git.history":
		a.gitCtrl.openHistoryView()
		return true
	case "git.commit":
		a.gitCtrl.openCommitModal(a.currentWorkspace())
		return true
	case "git.fetch":
		a.gitCtrl.runGitSyncOp(a.currentWorkspace(), "fetch")
		return true
	case "git.pull":
		a.gitCtrl.runGitSyncOp(a.currentWorkspace(), "pull")
		return true
	case "git.push":
		a.gitCtrl.runGitSyncOp(a.currentWorkspace(), "push")
		return true
	case "git.stash":
		a.gitCtrl.openStashPushModal(a.currentWorkspace())
		return true
	case "git.pr_create":
		a.gitCtrl.openCreatePRModal(a.currentWorkspace())
		return true
	case "git.issue_create":
		a.gitCtrl.openCreateIssueModal(a.currentWorkspace())
		return true
	case "workbench.quit":
		if a.daemon != nil {
			a.detachReq = true
		} else {
			a.RequestQuit()
		}
		return true
	case "workbench.command_palette":
		a.modalCtrl.openCommandPalette()
		return true
	case "workbench.quick_open":
		a.modalCtrl.openQuickOpenModal()
		return true
	case "workbench.toggle_sidebar":
		a.toggleSidebar()
		return true
	case "workbench.toggle_lock":
		a.toggleTerminalLock()
		return true
	case "workbench.send_prefix":
		if !a.sendLiteralPrefixToTerminal() {
			a.Toast("Ctrl+Space sent only when a live terminal is focused")
		}
		return true
	case "pane.focus_agent":
		a.focusKind(core.PaneAgent)
		a.focus = FocusAgentInput
		return true
	case "pane.toggle_terminal":
		a.togglePane(core.PaneTerminal)
		return true
	case "pane.toggle_diff":
		a.togglePane(core.PaneDiff)
		return true
	case "pane.toggle_files":
		a.togglePane(core.PaneFiles)
		return true
	case "workbench.new_workspace":
		a.modalCtrl.openNewWorkspaceModal()
		return true
	case "workbench.new_tab":
		a.modalCtrl.openNewTabPickerModal()
		return true
	case "workbench.prev_tab":
		a.cycleWorkspaceTab(-1)
		return true
	case "workbench.next_tab":
		a.cycleWorkspaceTab(1)
		return true
	case "workbench.close_tab":
		a.closeActiveTab()
		return true
	case "workbench.rename_tab":
		a.modalCtrl.openRenameTabModal()
		return true
	case "workbench.rename_workspace":
		if wsID := a.currentView().WSID; wsID > 0 {
			a.modalCtrl.openRenameWorkspaceModal(wsID)
		}
		return true
	case "pane.close":
		a.closeActivePane()
		return true
	case "pane.zoom":
		a.toggleZoom()
		return true
	case "project.switch":
		if a.projectsCtrl.projectClient() == nil {
			return false
		}
		a.projectsCtrl.projectPicker(switchProjects)
		return true
	case "project.prev":
		return a.projectsCtrl.cycleProject(-1)
	case "project.next":
		return a.projectsCtrl.cycleProject(1)
	case "workbench.jump_back":
		a.returnFromNotification()
		return true
	case "workbench.jump_permission":
		a.jumpToPermission()
		return true
	case "workbench.open_inbox":
		a.inboxCtrl.openInboxPane()
		return true
	case "workbench.open_group":
		a.groupCtrl.openGroupPane()
		return true
	case "pane.split_right":
		a.modalCtrl.openSplitPickerModal(core.SplitHorizontal)
		return true
	case "pane.split_down":
		a.modalCtrl.openSplitPickerModal(core.SplitVertical)
		return true
	case "pane.nav_left":
		wsID, tabID := a.viewScope()
		if !a.layoutPort().NavigateIn(wsID, tabID, core.DirLeft, a.canvasRect) && a.sidebarRect.W > 0 {
			a.focusSidebar()
		} else {
			a.SyncFocusWithActivePane()
		}
		return true
	case "pane.nav_right":
		wsID, tabID := a.viewScope()
		if a.focus == FocusSidebar {
			a.SyncFocusWithActivePane()
		} else if a.layoutPort().NavigateIn(wsID, tabID, core.DirRight, a.canvasRect) {
			a.SyncFocusWithActivePane()
		}
		return true
	case "pane.nav_up":
		wsID, tabID := a.viewScope()
		if a.layoutPort().NavigateIn(wsID, tabID, core.DirUp, a.canvasRect) {
			a.SyncFocusWithActivePane()
		}
		return true
	case "pane.nav_down":
		wsID, tabID := a.viewScope()
		if a.layoutPort().NavigateIn(wsID, tabID, core.DirDown, a.canvasRect) {
			a.SyncFocusWithActivePane()
		}
		return true
	case "pane.resize_left":
		wsID, tabID := a.viewScope()
		a.layoutPort().ResizeActiveIn(wsID, tabID, core.DirLeft, 0.05)
		return true
	case "pane.resize_right":
		wsID, tabID := a.viewScope()
		a.layoutPort().ResizeActiveIn(wsID, tabID, core.DirRight, 0.05)
		return true
	case "pane.resize_up":
		wsID, tabID := a.viewScope()
		a.layoutPort().ResizeActiveIn(wsID, tabID, core.DirUp, 0.05)
		return true
	case "pane.resize_down":
		wsID, tabID := a.viewScope()
		a.layoutPort().ResizeActiveIn(wsID, tabID, core.DirDown, 0.05)
		return true
	case "workbench.workspace_1", "workbench.workspace_2", "workbench.workspace_3",
		"workbench.workspace_4", "workbench.workspace_5", "workbench.workspace_6",
		"workbench.workspace_7", "workbench.workspace_8", "workbench.workspace_9":
		slot := int(action[len(action)-1] - '0')
		if a.switchWorkspaceByIndex(slot) {
			a.sidebarIdx = slot - 1
			a.sidebarFollowCursor = true
			a.selectCurrentSidebarEntry()
		}
		return true
	}
	return false
}
