package tui

import (
	"fmt"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func (a *App) toggleSidebar() {
	a.zen = false
	vs := a.currentView()
	if vs.ZoomedPaneID > 0 && vs.Layout != nil && vs.Layout.FindLeaf(vs.ZoomedPaneID) != nil {
		wsID, tabID := a.viewScope()
		a.layoutPort().ToggleZoomIn(wsID, tabID)
		a.sidebarOpen = true
		a.sidebarManual = true
		if a.sidebarWidth > 0 && a.sidebarWidth < sidebarMinWidth {
			a.sidebarWidth = sidebarDefaultWidth
		}
		return
	}
	a.sidebarOpen = a.sidebarRect.W == 0
	a.sidebarManual = true
	if a.sidebarOpen && a.sidebarWidth > 0 && a.sidebarWidth < sidebarMinWidth {
		a.sidebarWidth = sidebarDefaultWidth
	}
	if !a.sidebarOpen {
		if a.focus == FocusSidebar {
			a.SyncFocusWithActivePane()
		}
		if a.modal != nil && a.modal.Dropdown && a.modal.projectMode == switchProjects {
			a.modalCtrl.dismissAllModals()
		}
	}
}

func (a *App) frameGlobalStats() core.GlobalStats {
	if a.inDrawFrame && a.frameStatsValid {
		return a.frameStats
	}
	q := a.workspaceQueryPort()
	if q == nil {
		return core.GlobalStats{}
	}
	stats := q.GlobalStats()
	if a.inDrawFrame {
		a.frameStats = stats
		a.frameStatsValid = true
	}
	return stats
}

func (a *App) frameWorkspaceStatuses() []core.WorkspaceStatus {
	if a.inDrawFrame && a.frameStatusesValid {
		return a.frameStatuses
	}
	q := a.workspaceQueryPort()
	if q == nil {
		return nil
	}
	statuses := q.WorkspaceStatuses()
	if a.inDrawFrame {
		a.frameStatuses = statuses
		a.frameStatusesValid = true
	}
	return statuses
}

type paneBarStatus struct {
	title             string
	text              string
	style             tcell.Style
	keepAgentBadge    bool
	groupWorkingCount int
	onClick           func(core.Rect)
	onRightClick      func(core.Rect)
}

// Count layout leaves, not rendered rectangles: a narrow viewport may
// temporarily show just the active pane of a multi-pane tab.
func (a *App) singlePaneTab() bool {
	return a.topBarRect.H > 0 && len(a.curView.LeafIDs) == 1 && !a.inPopupRender
}

// drawTopBar renders the single-row top tab bar: sidebar toggle on the left,
// workspace tabs and compact "+" button as the primary content, and global
// status pills anchored on the right.
func (a *App) drawTopBar() {
	r := a.topBarRect
	a.fill(r, a.styles.Chrome)
	stats := a.frameGlobalStats()

	x := r.X + 1
	muted := a.styles.Chrome.Foreground(a.palette.Muted)
	sidebarLabel := " ◧ "
	if a.ascii {
		sidebarLabel = " [|] "
	}
	sw := a.drawPill(x, r.Y, sidebarLabel, muted)
	a.registerClick(core.Rect{X: x, Y: r.Y, W: sw, H: 1}, a.toggleSidebar)
	x += sw + 1
	if a.sidebarRect.W > 0 {
		if a.projectsCtrl.projectClient() != nil && a.canvasRect.X > x+4 {
			a.projectsCtrl.drawTopBarProjectButton(x, r.Y, a.canvasRect.X-x-1)
		} else if a.canvasRect.X > x+4 {
			a.put(x, r.Y, 4, "dodo", a.styles.Chrome.Bold(true))
		}
		// The first tab's padding sits directly above the pane's left border.
		x = a.canvasRect.X
	}

	workspaceID, tabs := a.currentWorkspaceTabs()
	rx := r.X + r.W - 1
	if a.singlePaneTab() {
		rx -= 2 * paneButtonWidth
		id := a.curView.LeafIDs[0]
		a.drawSplitButtons(rx, r.Y, id, a.styles.Chrome.Foreground(a.palette.FG))
		if len(tabs) > 1 {
			// Reuse pane-header drag and double-click behavior without
			// taking over the tab label's reorder gesture.
			grip := "⠿"
			if a.ascii {
				grip = ":"
			}
			if rx-x >= 15 { // leave 12 cells for the compact tab strip
				grip = " " + grip + " "
			}
			w := displayWidth(grip)
			rx -= w
			a.drawPill(rx, r.Y, grip, a.styles.Chrome.Foreground(a.palette.FG))
			a.paneHeaders = append(a.paneHeaders, paneHeaderHit{
				rect: core.Rect{X: rx, Y: r.Y, W: w, H: 1},
				wsID: a.curView.WSID, tabID: a.curView.TabID,
				paneID: id, label: a.tabPaneStatus.title,
			})
		}
		if gid := a.groupSessionHideTarget(id); gid != "" && rx-x >= 19 {
			rx--
			const hideLbl = " Hide "
			rx -= len(hideLbl)
			a.drawPill(rx, r.Y, hideLbl, a.styles.AccentPill)
			targetID, targetGID := id, gid
			a.registerClick(core.Rect{X: rx, Y: r.Y, W: len(hideLbl), H: 1}, func() {
				a.hideOrReturnGroupSession(targetID, targetGID)
			})
		}
		rx--
	}
	statusMinX := x + min(24, max(12, (r.W-x)/2))

	// Status pills are anchored on the right and yield to the tab strip first.
	pill := func(label string, st tcell.Style, onClick func(core.Rect), onRightClick func(core.Rect)) {
		w := displayWidth(label)
		if rx-w < statusMinX {
			return
		}
		rx -= w
		a.drawPill(rx, r.Y, label, st)
		pillRect := core.Rect{X: rx, Y: r.Y, W: w, H: 1}
		if onClick != nil {
			a.registerClick(pillRect, func() { onClick(pillRect) })
		}
		if onRightClick != nil {
			a.registerRightClick(pillRect, func() { onRightClick(pillRect) })
		}
		rx--
	}
	if stats.PendingPermissions > 0 {
		mark := "⚠"
		if a.ascii {
			mark = "!"
		}
		pill(
			fmt.Sprintf(" %s %d perm ", mark, stats.PendingPermissions),
			a.styles.WarningPill,
			func(rect core.Rect) { a.agentCtrl.openAgentStatusDropdown("permission", &rect, false) },
			func(rect core.Rect) { a.agentCtrl.openAgentStatusDropdown("permission", &rect, true) },
		)
	}
	showPaneStatus := a.tabPaneStatus.text != "" && rx-statusMinX >= 5
	if showPaneStatus {
		status := a.tabPaneStatus
		st := status.style
		if !st.HasReverse() && st.GetBackground() == a.palette.BG {
			st = st.Background(a.styles.Chrome.GetBackground())
		}
		clickFn := status.onClick
		rightClickFn := status.onRightClick
		if clickFn == nil && stats.RunningAgents > 0 && a.curView.ActivePane != nil {
			if stName, _, _, _ := paneLiveState(a.curView.ActivePane); stName == "running" {
				clickFn = func(rect core.Rect) { a.agentCtrl.openAgentStatusDropdown("running", &rect, false) }
				rightClickFn = func(rect core.Rect) { a.agentCtrl.openAgentStatusDropdown("running", &rect, true) }
			}
		}
		pill(" "+a.fit(status.text, min(36, rx-statusMinX-2))+" ", st, clickFn, rightClickFn)
	}
	if stats.RunningAgents > 0 {
		soleActiveRunning := false
		if showPaneStatus && stats.RunningAgents == 1 && a.curView.ActivePane != nil {
			if stName, _, _, _ := paneLiveState(a.curView.ActivePane); stName == "running" {
				soleActiveRunning = true
			}
		}
		coveredByGroup := showPaneStatus && a.tabPaneStatus.groupWorkingCount > 0 && a.tabPaneStatus.groupWorkingCount >= stats.RunningAgents
		if !soleActiveRunning && !coveredByGroup {
			pill(
				fmt.Sprintf(" %s %d working ", spinnerGlyph(a.animFrame, a.ascii), stats.RunningAgents),
				a.styles.Chrome.Foreground(a.palette.Info).Bold(true),
				func(rect core.Rect) { a.agentCtrl.openAgentStatusDropdown("running", &rect, false) },
				func(rect core.Rect) { a.agentCtrl.openAgentStatusDropdown("running", &rect, true) },
			)
		}
	}
	if doneLabel, donePaneID, isUnread := a.topBarDoneNotice(); doneLabel != "" {
		targetID := donePaneID
		unread := isUnread
		pill(
			doneLabel,
			a.styles.SuccessPill,
			func(rect core.Rect) {
				if unread {
					if len(a.attention.unreadDone) > 1 {
						a.agentCtrl.openAgentStatusDropdown("done", &rect, false)
					} else {
						a.jumpToCompletedAgent(targetID)
					}
				} else {
					a.dismissRecentDoneNotice()
				}
			},
			func(rect core.Rect) {
				if unread {
					a.agentCtrl.openAgentStatusDropdown("done", &rect, true)
				}
			},
		)
	}
	if stats.UnreadInbox > 0 {
		mark := "✉"
		if a.ascii {
			mark = "M"
		}
		pill(fmt.Sprintf(" %s %d ", mark, stats.UnreadInbox), a.styles.Chrome, func(core.Rect) { a.inboxCtrl.openInboxPane() }, nil)
	}
	if n := a.attachedClientCount(); n > 1 {
		label := fmt.Sprintf(" ⧉ %d clients ", n)
		if a.ascii {
			label = fmt.Sprintf(" %d clients ", n)
		}
		pill(label, a.styles.Chrome.Foreground(a.palette.Info), nil, nil)
	}

	if tabsW := rx - x + 1; tabsW > 0 {
		a.drawWorkspaceTabs(core.Rect{X: x, Y: r.Y, W: tabsW, H: 1}, workspaceID, tabs, showPaneStatus)
	}
}

func (a *App) toggleInboxFromMenu() {
	vs := a.currentView()
	switch a.paneState(core.PaneInbox) {
	case core.PaneVisible:
		if len(vs.LeafIDs) > 1 {
			a.togglePaneVisibility(core.PaneInbox)
			return
		}
		if vs.ActivePaneID > 0 {
			if iv := a.inboxCtrl.views[vs.ActivePaneID]; iv != nil && iv.returnTabID > 0 && iv.returnTabID != vs.TabID {
				a.switchWorkspaceTab(vs.WSID, iv.returnTabID)
			}
		}
		if a.currentView().TabID == vs.TabID {
			if _, tabs := a.currentWorkspaceTabs(); len(tabs) > 1 {
				a.cycleWorkspaceTab(-1)
			}
		}
	case core.PaneHidden:
		a.togglePaneVisibility(core.PaneInbox)
	default:
		a.inboxCtrl.openInboxPane()
	}
}

func (a *App) toggleGroupFromMenu() {
	vs := a.currentView()
	switch a.paneState(core.PaneGroup) {
	case core.PaneVisible:
		if len(vs.LeafIDs) > 1 {
			a.togglePaneVisibility(core.PaneGroup)
			return
		}
		if vs.ActivePaneID > 0 {
			if gv := a.groupCtrl.views[vs.ActivePaneID]; gv != nil && gv.returnTabID > 0 && gv.returnTabID != vs.TabID {
				a.switchWorkspaceTab(vs.WSID, gv.returnTabID)
			}
		}
		if a.currentView().TabID == vs.TabID {
			if _, tabs := a.currentWorkspaceTabs(); len(tabs) > 1 {
				a.cycleWorkspaceTab(-1)
			}
		}
	case core.PaneHidden:
		a.togglePaneVisibility(core.PaneGroup)
	default:
		a.groupCtrl.openGroupPane()
	}
}

// openTopActionsDropdown opens the unified sectioned Menu dropdown containing
// pane toggles, creation actions, and workbench/project controls.
func (a *App) openTopActionsDropdown(anchor core.Rect, ws *core.Workspace, pendingReviews, unreadInbox int) {
	hiddenMark := "•"
	diffMark := "Δ"
	inboxMark := "✉"
	if a.ascii {
		hiddenMark = "*"
		diffMark = "D"
		inboxMark = "M"
	}
	paneItem := func(kind core.PaneKind, label, cmdID, fallbackShortcut string, onClick func()) ModalItem {
		lbl := label
		badge := a.shortcutBadge(cmdID, fallbackShortcut)
		tone := toneDefault
		active := false
		switch a.paneState(kind) {
		case core.PaneVisible:
			lbl = "* " + lbl
			badge = "open"
			active = true
		case core.PaneHidden:
			lbl += hiddenMark
			badge = "hidden"
			tone = toneMuted
		default:
			if kind == core.PaneDiff && pendingReviews > 0 {
				badge = fmt.Sprintf("%s%d", diffMark, pendingReviews)
				tone = toneInfo
			}
		}
		if kind == core.PaneInbox && unreadInbox > 0 {
			badge = fmt.Sprintf("%s %d", inboxMark, unreadInbox)
			tone = toneInfo
		}
		return ModalItem{
			Label:     lbl,
			Badge:     badge,
			BadgeTone: tone,
			Active:    active,
			Action:    onClick,
		}
	}
	toggleKind := func(kind core.PaneKind) func() {
		return func() { a.togglePaneVisibility(kind) }
	}
	items := []ModalItem{
		{Label: "Panes", Section: true},
		paneItem(core.PaneAgent, "Agent", "pane.agent", "Alt+A", toggleKind(core.PaneAgent)),
		paneItem(core.PaneFiles, "Files", "pane.files", "Alt+F", toggleKind(core.PaneFiles)),
		paneItem(core.PaneDiff, "Diff", "pane.diff", "Alt+D", toggleKind(core.PaneDiff)),
		paneItem(core.PaneTerminal, "Term", "pane.terminal", "Alt+T", toggleKind(core.PaneTerminal)),
		paneItem(core.PaneInbox, "Inbox", "pane.inbox", "Alt+I", a.toggleInboxFromMenu),
		paneItem(core.PaneGroup, "Groups", "pane.group", "Alt+G", a.toggleGroupFromMenu),
		paneItem(core.PaneConfig, "Settings", "app.settings", "/settings", toggleKind(core.PaneConfig)),
	}
	if hidden := a.hiddenPanes(); len(hidden) > 0 {
		items = append(items, ModalItem{
			Label:     "Restore Hidden",
			Badge:     fmt.Sprintf("%d hidden", len(hidden)),
			BadgeTone: toneMuted,
			Action:    a.modalCtrl.openHiddenPanesModal,
		})
	}
	floatLabel := "Floating Term"
	floatBadge := a.shortcutBadge("pane.toggle_floating", "Alt+Space")
	floatActive := false
	if a.hasVisibleFloatingPopup() {
		floatLabel = "* Floating Term"
		floatBadge = "open"
		floatActive = true
	}
	items = append(items, ModalItem{
		Label:  floatLabel,
		Badge:  floatBadge,
		Active: floatActive,
		Action: a.toggleFloatingPopup,
	})

	items = append(items,
		ModalItem{Label: "Create", Section: true},
		ModalItem{
			Label:  "+ Space",
			Badge:  a.shortcutBadge("workspace.new", "Alt+N"),
			Action: a.modalCtrl.openNewWorkspaceModal,
		},
	)
	if ws != nil {
		items = append(items, ModalItem{
			Label:  "+ Tab",
			Badge:  a.shortcutBadge("tab.new", "Alt+Shift+N"),
			Action: a.modalCtrl.openNewTabPickerModal,
		})
	}
	if a.projectsCtrl.projectClient() != nil {
		items = append(items, ModalItem{
			Label:  "+ Project",
			Action: a.projectsCtrl.openProject,
		})
	}

	items = append(items, ModalItem{Label: "Workbench", Section: true})
	if a.projectsCtrl.projectClient() != nil {
		projBadge := a.shortcutBadge("project.switch", "")
		projTone := toneDefault
		if attnText, attnTone := a.projectsCtrl.otherProjectsAttention(); attnText != "" {
			projBadge = attnText
			projTone = attnTone
		}
		items = append(items, ModalItem{
			Label:     "Switch Project",
			Badge:     projBadge,
			BadgeTone: projTone,
			Action:    func() { a.projectsCtrl.projectPicker(switchProjects) },
		})
	}
	items = append(items,
		ModalItem{
			Label:  "Tasks",
			Action: a.modalCtrl.openTasks,
		},
		ModalItem{
			Label:  "Layout Presets",
			Badge:  a.shortcutBadge("pane.layout_presets", "Ctrl+Space M"),
			Action: a.openLayoutPresetsModal,
		},
		ModalItem{
			Label:  "Switch Theme",
			Badge:  a.activeThemeBadge(),
			Action: a.modalCtrl.openThemePickerModal,
		},
		ModalItem{
			Label:  "Commands",
			Badge:  a.shortcutBadge("app.commands", "Ctrl+K"),
			Action: a.modalCtrl.openCommandPalette,
		},
	)
	if a.daemon != nil {
		items = append(items,
			ModalItem{
				Label:  "Detach",
				Badge:  a.shortcutBadge("app.quit", ""),
				Action: func() { a.detachReq = true },
			},
			ModalItem{
				Label:   "Shutdown Daemon",
				warning: true,
				Action:  a.RequestQuit,
			},
		)
	} else {
		items = append(items, ModalItem{
			Label:   "Quit dodo",
			warning: true,
			Badge:   a.shortcutBadge("app.quit", ""),
			Action:  a.RequestQuit,
		})
	}

	anchorCopy := anchor
	a.modalCtrl.openModal(&Modal{
		Title:       "Menu",
		Hint:        "Enter / click runs action" + a.dotSep() + "Esc closes",
		Items:       items,
		Dropdown:    true,
		Anchor:      &anchorCopy,
		MaxRows:     24,
		mouseSelect: true,
	})
}

func (a *App) newWorkspaceTab() {
	a.newWorkspaceTabWithKind(core.PaneAgent)
}

func (a *App) newWorkspaceTabWithKind(kind core.PaneKind) {
	wsID, _ := a.viewScope()
	p, newTabID := a.wsOpsPort().NewWorkspaceTabIn(wsID, kind, !a.viewOverride)
	if a.viewOverride && newTabID > 0 {
		a.viewTabID = newTabID
	}
	a.settingsCtrl.initConfigPane(p)
	a.SyncFocusWithActivePane()
}

func (a *App) switchWorkspaceTab(workspaceID, tabID int) {
	if a.viewOverride {
		if a.workspaceQueryPort() == nil {
			return
		}
		vs := a.workspaceQueryPort().ViewSnapshotFor(workspaceID, tabID)
		if vs.WS != nil {
			a.viewWSID = vs.WSID
			a.viewTabID = vs.TabID
			a.SyncFocusWithActivePane()
		}
		return
	}
	if a.wsOpsPort() != nil && a.wsOpsPort().SwitchWorkspaceTab(workspaceID, tabID) {
		a.SyncFocusWithActivePane()
	}
}

const tabLabelMax = 16

// drawWorkspaceTabs renders the workspace tab strip and compact "+" button inside r.
func (a *App) drawWorkspaceTabs(r core.Rect, workspaceID int, tabs []core.WorkspaceTabStatus, showPaneStatus bool) {
	if r.W <= 0 || r.H <= 0 || len(tabs) == 0 {
		return
	}
	newLabel := " + "
	moreLabel := " Tabs "
	newW := displayWidth(newLabel)
	moreW := displayWidth(moreLabel)
	x := r.X
	end := r.X + r.W - newW
	if end <= x {
		a.tabStripEndX = x
		if r.W >= newW {
			w := a.drawPill(x, r.Y, newLabel, a.styles.Chrome.Foreground(a.palette.Accent).Bold(true))
			plusRect := core.Rect{X: x, Y: r.Y, W: w, H: 1}
			a.registerClick(plusRect, func() { a.modalCtrl.openNewTabDropdown(plusRect) })
		}
		return
	}

	closable := len(tabs) > 1
	labelMax := make([]int, len(tabs))
	widths := make([]int, len(tabs))
	badges := make([]string, len(tabs))
	active := 0
	for i, tab := range tabs {
		labelMax[i] = tabLabelMax
		// Keep aggregate indicators for hidden panes, but don't repeat
		// the sole pane's live status beside its tab label.
		var bStr string
		if !tab.Active || !showPaneStatus || a.tabPaneStatus.keepAgentBadge || tab.Hidden > 0 {
			bStr, _ = a.tabBadge(tab, a.styles.Chrome)
		}
		badges[i] = bStr
		bw := 0
		if bStr != "" {
			bw = displayWidth(bStr) + 1
		}
		widths[i] = displayWidth(a.fit(tab.Label(), tabLabelMax)) + 2 + bw + 1 // pill + badge + gap
		if tab.Active {
			active = i
			if closable {
				widths[i] += 2 // close button
			}
		}
	}
	fits := func(lo, hi int) bool {
		sum := 0
		for i := lo; i <= hi; i++ {
			sum += widths[i]
		}
		limit := end - x
		if lo > 0 || hi < len(tabs)-1 {
			limit -= moreW + 1
		}
		return sum <= limit
	}
	// Grow a window around the active tab, preferring tabs to its right.
	lo, hi := active, active
	if !fits(lo, hi) {
		// Squeeze the active tab's label so it and its close button stay reachable.
		overflowW := 0
		if lo > 0 || hi < len(tabs)-1 {
			overflowW = moreW + 1
		}
		closeW := 0
		if closable {
			closeW = 2
		}
		badgeW := 0
		if badges[active] != "" {
			badgeW = displayWidth(badges[active]) + 1
		}
		// Protect the active tab and "+" even when the overflow menu can't fit.
		available := end - x - 2 - closeW - 1
		if overflowW > 0 && available-badgeW-overflowW < 2 {
			moreLabel = a.caretDown()
			moreW = displayWidth(moreLabel)
			overflowW = moreW + 1
		}
		if available-badgeW < 2 {
			badges[active] = ""
			badgeW = 0
		}
		if available-badgeW-overflowW < 2 {
			overflowW = 0
		}
		room := available - overflowW - badgeW
		labelMax[active] = max(2, room)
		widths[active] = displayWidth(a.fit(tabs[active].Label(), labelMax[active])) + 2 + closeW + badgeW + 1
	}
	for grew := true; grew; {
		grew = false
		if hi+1 < len(tabs) && fits(lo, hi+1) {
			hi++
			grew = true
		}
		if lo > 0 && hi >= lo && fits(lo-1, hi) {
			lo--
			grew = true
		}
	}

	for i := lo; i <= hi; i++ {
		x += a.drawWorkspaceTab(x, r.Y, workspaceID, tabs[i], labelMax[i], closable, badges[i]) + 1
	}
	if (lo > 0 || hi < len(tabs)-1) && x+moreW+1 <= end {
		w := a.drawPill(x, r.Y, moreLabel, a.styles.Raised)
		moreRect := core.Rect{X: x, Y: r.Y, W: w, H: 1}
		a.registerClick(moreRect, func() { a.modalCtrl.openWorkspaceTabsDropdown(moreRect) })
		x += w + 1
	}
	a.tabStripEndX = x
	if x+newW <= r.X+r.W {
		w := a.drawPill(x, r.Y, newLabel, a.styles.Chrome.Foreground(a.palette.Accent).Bold(true))
		plusRect := core.Rect{X: x, Y: r.Y, W: w, H: 1}
		a.registerClick(plusRect, func() { a.modalCtrl.openNewTabDropdown(plusRect) })
	}
}
