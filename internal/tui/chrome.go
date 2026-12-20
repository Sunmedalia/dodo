package tui

import (
	"fmt"

	"strings"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func (a *App) toggleSidebar() {
	a.zen = false
	vs := a.currentView()
	if vs.ZoomedPaneID > 0 && vs.Layout != nil && vs.Layout.FindLeaf(vs.ZoomedPaneID) != nil {
		wsID, tabID := a.viewScope()
		a.mgr.ToggleZoomIn(wsID, tabID)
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
	if !a.sidebarOpen && a.focus == FocusSidebar {
		a.SyncFocusWithActivePane()
	}
}

func (a *App) frameGlobalStats() core.GlobalStats {
	if a.inDrawFrame && a.frameStatsValid {
		return a.frameStats
	}
	stats := a.mgr.GlobalStats()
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
	statuses := a.mgr.WorkspaceStatuses()
	if a.inDrawFrame {
		a.frameStatuses = statuses
		a.frameStatusesValid = true
	}
	return statuses
}

type paneBarStatus struct {
	title          string
	text           string
	style          tcell.Style
	keepAgentBadge bool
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
		if a.projectClient() != nil && a.canvasRect.X > x+4 {
			a.drawTopBarProjectButton(x, r.Y, a.canvasRect.X-x-1, true)
		} else if a.canvasRect.X > x+4 {
			a.put(x, r.Y, 4, "dodo", a.styles.Chrome.Bold(true))
		}
		// The first tab's padding sits directly above the pane's left border.
		x = a.canvasRect.X
	} else if a.projectClient() != nil && r.W >= 48 {
		maxW := min(22, max(10, (r.W-x)/4))
		if pw := a.drawTopBarProjectButton(x, r.Y, maxW, false); pw > 0 {
			x += pw + 1
		}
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
		rx--
	}
	statusMinX := x + min(24, max(12, (r.W-x)/2))

	// Status pills are anchored on the right and yield to the tab strip first.
	pill := func(label string, st tcell.Style, onClick func()) {
		w := displayWidth(label)
		if rx-w < statusMinX {
			return
		}
		rx -= w
		a.drawPill(rx, r.Y, label, st)
		if onClick != nil {
			a.registerClick(core.Rect{X: rx, Y: r.Y, W: w, H: 1}, onClick)
		}
		rx--
	}
	if stats.PendingPermissions > 0 {
		mark := "⚠"
		if a.ascii {
			mark = "!"
		}
		pill(fmt.Sprintf(" %s %d perm ", mark, stats.PendingPermissions), a.styles.WarningPill, a.jumpToPermission)
	}
	showPaneStatus := a.tabPaneStatus.text != "" && rx-statusMinX >= 5
	if showPaneStatus {
		status := a.tabPaneStatus
		st := status.style
		if !st.HasReverse() && st.GetBackground() == a.palette.BG {
			st = st.Background(a.styles.Chrome.GetBackground())
		}
		pill(" "+a.fit(status.text, min(36, rx-statusMinX-2))+" ", st, nil)
	}
	if doneLabel, donePaneID, isUnread := a.topBarDoneNotice(); doneLabel != "" {
		targetID := donePaneID
		unread := isUnread
		pill(doneLabel, a.styles.SuccessPill, func() {
			if unread {
				a.jumpToCompletedAgent(targetID)
			} else {
				a.dismissRecentDoneNotice()
			}
		})
	}
	if stats.UnreadInbox > 0 {
		mark := "✉"
		if a.ascii {
			mark = "M"
		}
		pill(fmt.Sprintf(" %s %d ", mark, stats.UnreadInbox), a.styles.Chrome, a.openInboxPane)
	}
	if n := a.attachedClientCount(); n > 1 {
		label := fmt.Sprintf(" ⧉ %d clients ", n)
		if a.ascii {
			label = fmt.Sprintf(" %d clients ", n)
		}
		pill(label, a.styles.Chrome.Foreground(a.palette.Info), nil)
	}

	if tabsW := rx - x + 1; tabsW > 0 {
		a.drawWorkspaceTabs(core.Rect{X: x, Y: r.Y, W: tabsW, H: 1}, workspaceID, tabs, showPaneStatus)
	}
}

// openTopActionsDropdown opens the unified Menu dropdown containing
// pane toggles (Files, Diff, Term, Settings), Inbox, Commands, and + Tab.
func (a *App) openTopActionsDropdown(anchor core.Rect, ws *core.Workspace, pendingReviews, unreadInbox int) {
	hiddenMark := "•"
	diffMark := "Δ"
	inboxMark := "✉"
	if a.ascii {
		hiddenMark = "*"
		diffMark = "D"
		inboxMark = "M"
	}
	paneItem := func(kind core.PaneKind, label, shortcut string) ModalItem {
		lbl := label
		badge := shortcut
		switch a.paneState(kind) {
		case core.PaneVisible:
			lbl = "* " + lbl
			badge = "open"
		case core.PaneHidden:
			lbl += hiddenMark
			badge = "hidden"
		default:
			if kind == core.PaneDiff && pendingReviews > 0 {
				badge = fmt.Sprintf("%s%d", diffMark, pendingReviews)
			}
		}
		return ModalItem{
			Label:  lbl,
			Badge:  badge,
			Action: func() { a.togglePaneVisibility(kind) },
		}
	}
	inboxLabel := "Inbox"
	inboxBadge := "Alt+I"
	if unreadInbox > 0 {
		inboxBadge = fmt.Sprintf("%s %d", inboxMark, unreadInbox)
	}
	if a.paneState(core.PaneInbox) == core.PaneVisible {
		inboxLabel = "* Inbox"
		if unreadInbox == 0 {
			inboxBadge = "open"
		}
	}
	items := []ModalItem{
		paneItem(core.PaneFiles, "Files", "Alt+F"),
		paneItem(core.PaneDiff, "Diff", "Alt+D"),
		paneItem(core.PaneTerminal, "Term", "Alt+T"),
		{
			Label:  inboxLabel,
			Badge:  inboxBadge,
			Action: a.openInboxPane,
		},
		paneItem(core.PaneGroup, "Groups", "Alt+G"),
		paneItem(core.PaneConfig, "Settings", "/settings"),
		{
			Label:  "Commands",
			Badge:  "Ctrl+K",
			Action: a.openCommandPalette,
		},
	}
	if a.projectClient() != nil {
		items = append(items, ModalItem{Label: "+ Project", Action: a.openProject})
	}
	if ws != nil {
		items = append(items, ModalItem{
			Label:  "+ Tab",
			Badge:  "Alt+Shift+N",
			Action: a.openNewTabPickerModal,
		})
	}
	anchorCopy := anchor
	a.openModal(&Modal{
		Title:       "Menu",
		Hint:        "Enter / click runs action" + a.dotSep() + "Esc closes",
		Items:       items,
		Dropdown:    true,
		Anchor:      &anchorCopy,
		mouseSelect: true,
	})
}

func (a *App) newWorkspaceTab() {
	a.newWorkspaceTabWithKind(core.PaneAgent)
}

func (a *App) newWorkspaceTabWithKind(kind core.PaneKind) {
	wsID, _ := a.viewScope()
	p, newTabID := a.mgr.NewWorkspaceTabIn(wsID, kind, !a.viewOverride)
	if a.viewOverride && newTabID > 0 {
		a.viewTabID = newTabID
	}
	a.initConfigPane(p)
	a.SyncFocusWithActivePane()
}

func (a *App) switchWorkspaceTab(workspaceID, tabID int) {
	if a.viewOverride {
		vs := a.mgr.ViewSnapshotFor(workspaceID, tabID)
		if vs.WS != nil {
			a.viewWSID = vs.WSID
			a.viewTabID = vs.TabID
			a.SyncFocusWithActivePane()
		}
		return
	}
	if a.mgr.SwitchWorkspaceTab(workspaceID, tabID) {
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
			a.registerClick(plusRect, func() { a.openNewTabDropdown(plusRect) })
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
		a.registerClick(moreRect, func() { a.openWorkspaceTabsDropdown(moreRect) })
		x += w + 1
	}
	a.tabStripEndX = x
	if x+newW <= r.X+r.W {
		w := a.drawPill(x, r.Y, newLabel, a.styles.Chrome.Foreground(a.palette.Accent).Bold(true))
		plusRect := core.Rect{X: x, Y: r.Y, W: w, H: 1}
		a.registerClick(plusRect, func() { a.openNewTabDropdown(plusRect) })
	}
}

func (a *App) drawWorkspaceTab(x, y, workspaceID int, tab core.WorkspaceTabStatus, labelMax int, closable bool, badge string) int {
	st := a.styles.Chrome.Foreground(a.palette.Muted)
	if tab.Active {
		st = a.styles.ActiveTab
	}
	if a.dragTab != nil && a.dragTab.dragging && a.dragVisibleForDraw(a.dragTab.clientID) && a.dragTab.wsID == workspaceID && a.dragTab.tabID == tab.ID {
		st = a.styles.AccentPill.Bold(true)
	}
	label := " " + a.fit(tab.Label(), labelMax) + " "
	w := a.drawPill(x, y, label, st)
	// The divider runs through the center of its cell. Paint only the
	// right half of the leading padding without shifting the text or hitbox.
	if tab.Active && a.sidebarRect.W > 0 && x == a.canvasRect.X {
		edge := a.styles.Chrome
		glyph := " "
		if !a.ascii {
			fill := st.GetBackground()
			if st.HasReverse() {
				fill = st.GetForeground()
			}
			edge = edge.Foreground(fill)
			glyph = "▐"
		}
		a.put(x, y, 1, glyph, edge)
	}
	if badge != "" {
		_, bSt := a.tabBadge(tab, st)
		w += a.drawPill(x+w, y, badge+" ", bSt)
	}
	tabRect := core.Rect{X: x, Y: y, W: w, H: 1}
	tabID := tab.ID
	tabActive := tab.Active
	a.tabHits = append(a.tabHits, tabDragHit{
		rect:   tabRect,
		wsID:   workspaceID,
		tabID:  tabID,
		index:  max(0, tab.Index-1),
		label:  tab.Label(),
		active: tabActive,
	})
	a.registerClick(tabRect, func() {
		a.switchWorkspaceTab(workspaceID, tabID)
	})
	if tabActive {
		a.registerDoubleClick(tabRect, func() {
			a.openRenameTabModalFor(workspaceID, tabID)
		})
	}
	a.registerRightClick(tabRect, func() {
		a.openTabContextMenu(tabRect, workspaceID, tabID)
	})
	if tab.Active && closable {
		glyph := "×"
		if a.ascii {
			glyph = "x"
		}
		closeX := x + w
		width := a.drawPill(closeX, y, glyph+" ", st)
		a.registerClick(core.Rect{X: closeX, Y: y, W: width, H: 1}, func() {
			a.closeWorkspaceTab(workspaceID, tab.ID)
		})
		w += width
	}
	return w
}

type sidebarSelection struct{ idx, ws, tab, pane int }

type sidebarEntry struct {
	isTab                         bool
	isLastTab                     bool
	isPane                        bool
	isLastPane                    bool
	parentHasTabs                 bool
	groupID, groupName, groupInfo string
	groupActive                   bool
	wsSlot                        int // 1-based workspace display index
	wsID                          int
	tabID                         int
	paneID                        int
	ws                            core.WorkspaceStatus
	tab                           core.WorkspaceTabStatus
	pane                          core.PaneStatus
}

func (a *App) sidebarEntries() []sidebarEntry {
	if a.sidebarMode == sidebarGroups {
		return a.groupSidebarEntries()
	}
	statuses := a.frameWorkspaceStatuses()
	var viewWSID, viewTabID, viewPaneID int
	if a.viewOverride {
		vs := a.currentView()
		viewWSID, viewTabID, viewPaneID = vs.WSID, vs.TabID, vs.ActivePaneID
	}
	entries := make([]sidebarEntry, 0, len(statuses)*2)
	for i, st := range statuses {
		if a.viewOverride {
			st.Active = st.WorkspaceID == viewWSID
			tabsCopy := make([]core.WorkspaceTabStatus, len(st.Tabs))
			copy(tabsCopy, st.Tabs)
			if st.Active {
				for ti := range tabsCopy {
					tabsCopy[ti].Active = tabsCopy[ti].ID == viewTabID
					if tabsCopy[ti].Active && len(tabsCopy[ti].Panes) > 0 {
						panesCopy := make([]core.PaneStatus, len(tabsCopy[ti].Panes))
						copy(panesCopy, tabsCopy[ti].Panes)
						for pi := range panesCopy {
							panesCopy[pi].Active = panesCopy[pi].ID == viewPaneID
						}
						tabsCopy[ti].Panes = panesCopy
					}
				}
			}
			st.Tabs = tabsCopy
		}
		if a.sidebarMode == sidebarAgents {
			for _, tab := range st.Tabs {
				for _, p := range tab.Panes {
					if isAgentPane(p) {
						entries = append(entries, sidebarEntry{isPane: true, wsSlot: i + 1, wsID: st.WorkspaceID, tabID: tab.ID, paneID: p.ID, ws: st, tab: tab, pane: p})
					}
				}
			}
			continue
		}
		entries = append(entries, sidebarEntry{wsSlot: i + 1, wsID: st.WorkspaceID, ws: st})
		if !a.sidebarExpanded[st.WorkspaceID] {
			continue
		}
		if len(st.Tabs) > 1 {
			for j, tab := range st.Tabs {
				isLastTab := j == len(st.Tabs)-1
				entries = append(entries, sidebarEntry{
					isTab:     true,
					isLastTab: isLastTab,
					wsSlot:    i + 1,
					wsID:      st.WorkspaceID,
					tabID:     tab.ID,
					ws:        st,
					tab:       tab,
				})
				if len(tab.Panes) > 1 && a.sidebarTabExpanded[sidebarTabKey{wsID: st.WorkspaceID, tabID: tab.ID}] {
					for k, pane := range tab.Panes {
						entries = append(entries, sidebarEntry{
							isPane:        true,
							isLastPane:    k == len(tab.Panes)-1,
							isLastTab:     isLastTab,
							parentHasTabs: true,
							wsSlot:        i + 1,
							wsID:          st.WorkspaceID,
							tabID:         tab.ID,
							paneID:        pane.ID,
							ws:            st,
							tab:           tab,
							pane:          pane,
						})
					}
				}
			}
		} else if len(st.Tabs) == 1 && len(st.Tabs[0].Panes) > 1 {
			onlyTab := st.Tabs[0]
			for k, pane := range onlyTab.Panes {
				entries = append(entries, sidebarEntry{
					isPane:     true,
					isLastPane: k == len(onlyTab.Panes)-1,
					wsSlot:     i + 1,
					wsID:       st.WorkspaceID,
					tabID:      onlyTab.ID,
					paneID:     pane.ID,
					ws:         st,
					tab:        onlyTab,
					pane:       pane,
				})
			}
		}
	}
	return entries
}

func (a *App) paneStatusBadge(state string, rowSt tcell.Style) (string, tcell.Style) {
	pick := func(uni, ascii string) string {
		if a.ascii {
			return ascii
		}
		return uni
	}
	switch state {
	case "open", "detected":
		return pick("◇", "-"), rowSt.Foreground(a.palette.Muted)
	case "active":
		return pick("◆", "+"), rowSt.Foreground(a.palette.Info)
	case "permission", "blocked":
		return pick("⚠", "!"), rowSt.Foreground(a.palette.Warning).Bold(true)
	case "running":
		return pick("●", "*"), rowSt.Foreground(a.palette.Info).Bold(true)
	case "error":
		return pick("✕", "x"), rowSt.Foreground(a.palette.Danger)
	case "done":
		return pick("✓", "ok"), rowSt.Foreground(a.palette.Success).Bold(true)
	case "idle":
		return pick("○", "."), rowSt.Foreground(a.palette.Muted)
	default:
		return "", rowSt
	}
}

// statusChip keeps native and hooked agent headers on the same icon and
// color scheme, without changing the text of mode or permission prompts.
func (a *App) statusChip(state, label string) (string, tcell.Style) {
	icon, st := a.paneStatusBadge(state, a.styles.Base)
	if state == "running" {
		icon = spinnerGlyph(a.animFrame, a.ascii)
	}
	if icon == "" {
		return label, st
	}
	return icon + " " + label, st.Bold(state != "idle")
}

// drawSidebar renders the left workspace, tab, and optional pane/agent tree.
func (a *App) drawSidebar() {
	r := a.sidebarRect
	a.fill(r, a.styles.Surface)
	if r.W < 8 || r.H < 4 {
		return
	}

	focused := a.focus == FocusSidebar && a.modal == nil && a.formModal == nil && !a.hasVisibleFloatingPopup()
	a.drawSidebarTabs(r)
	entries := a.sidebarEntries()
	if prev := a.sidebarAnchor; focused && prev.ws != 0 && prev.idx == a.sidebarIdx {
		for i, e := range entries {
			if e.wsID == prev.ws && e.tabID == prev.tab && e.paneID == prev.pane {
				a.sidebarIdx = i
				break
			}
		}
	}
	if a.sidebarIdx >= len(entries) {
		a.sidebarIdx = max(0, len(entries)-1)
	}

	if a.sidebarIdx >= 0 && a.sidebarIdx < len(entries) {
		e := entries[a.sidebarIdx]
		a.sidebarAnchor = sidebarSelection{a.sidebarIdx, e.wsID, e.tabID, e.paneID}
	}
	y := r.Y + 2
	maxY := r.Y + r.H - 2
	availRows := max(1, maxY-y)

	// Estimate row heights so the selected entry stays scrolled into view.
	if a.sidebarMode == sidebarGroups && len(entries) == 0 {
		msg := "No groups yet"
		if a.groupList.err != nil {
			msg = a.groupList.err.Error()
		}
		a.put(r.X+2, y, r.W-3, a.fit(msg, r.W-3), a.styles.Muted)
	}
	if a.sidebarMode == sidebarAgents && len(entries) == 0 {
		a.put(r.X+2, y, r.W-3, a.fit("No agents", r.W-3), a.styles.Surface.Foreground(a.palette.Muted))
	}
	entryRows := func(e sidebarEntry) int {
		if a.sidebarMode != sidebarSpaces {
			return 2
		}
		if !e.isTab && !e.isPane {
			rows := 1
			if e.ws.Branch != "" && e.ws.Branch != e.ws.Title {
				rows++
			}
			return rows
		}
		return 1
	}
	startIdx := 0
	if a.sidebarIdx > 0 {
		used := 0
		for i := a.sidebarIdx; i >= 0; i-- {
			h := entryRows(entries[i])
			if used+h > availRows && i < a.sidebarIdx {
				startIdx = i + 1
				break
			}
			used += h
		}
	}

	for idx := startIdx; idx < len(entries); idx++ {
		if y >= maxY {
			break
		}
		e := entries[idx]
		if a.sidebarMode != sidebarSpaces {
			if y+2 > maxY && idx != a.sidebarIdx {
				break
			}
			rr := core.Rect{X: r.X, Y: y, W: r.W, H: min(2, maxY-y)}
			if a.sidebarMode == sidebarGroups {
				a.drawGroupRow(rr, e, idx, focused)
			} else {
				a.drawAgentRow(rr, e, idx, focused)
			}
			y += 2
			continue
		}
		rowR := core.Rect{X: r.X, Y: y, W: r.W, H: 1}
		if !e.isTab && !e.isPane {
			st := e.ws
			rowSt := a.styles.Surface.Foreground(a.palette.Muted)
			hasCurrentChild := false
			if st.Active {
				for _, child := range entries[idx+1:] {
					if child.wsID != e.wsID {
						break
					}
					if child.tab.Active && (child.isTab || child.pane.Active) {
						hasCurrentChild = true
						break
					}
				}
			}
			if hasCurrentChild {
				rowSt = a.styles.Surface.Foreground(a.palette.FG).Bold(true)
			} else if st.Active {
				rowSt = a.styles.Raised.Foreground(a.palette.FG).Bold(true)
				a.fill(rowR, rowSt)
				if !a.sidebarExpanded[st.WorkspaceID] {
					mark := "┃"
					if a.ascii {
						mark = ">"
					}
					a.put(r.X, y, 1, mark, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
				}
			}
			if focused && idx == a.sidebarIdx {
				rowSt = a.styles.Selection
				a.fill(rowR, rowSt)
			}

			badge, badgeSt := a.workspaceBadge(st, rowSt)
			tabPill := ""
			tabPillW := 0
			if st.TabCount > 1 {
				expMark := a.caretRight()
				if a.sidebarExpanded[st.WorkspaceID] {
					expMark = a.caretDown()
				}
				tabPill = fmt.Sprintf("%s%dt", expMark, st.TabCount)
				tabPillW = displayWidth(tabPill)
			} else if len(st.Tabs) == 1 && len(st.Tabs[0].Panes) > 1 {
				expMark := a.caretRight()
				if a.sidebarExpanded[st.WorkspaceID] {
					expMark = a.caretDown()
				}
				tabPill = fmt.Sprintf("%s%dp", expMark, len(st.Tabs[0].Panes))
				tabPillW = displayWidth(tabPill)
			}
			bw := displayWidth(badge)
			rightUsed := 0
			wsID := e.wsID
			entryIdx := idx
			if r.W >= 14 && focused && idx == a.sidebarIdx {
				closeGlyph := "×"
				if a.ascii {
					closeGlyph = "x"
				}
				closeX := r.X + r.W - 2
				closeSt := rowSt.Foreground(a.palette.Muted)
				a.put(closeX, y, 1, closeGlyph, closeSt)
				a.registerClick(core.Rect{X: closeX, Y: y, W: 2, H: 1}, func() {
					a.closeWorkspace(wsID)
				})
				rightUsed += 2
			}
			if bw > 0 && r.W > rightUsed+bw+6 {
				a.put(r.X+r.W-rightUsed-bw-1, y, bw, badge, badgeSt)
				rightUsed += bw + 1
			}
			if tabPillW > 0 && r.W > rightUsed+tabPillW+7 {
				pad := 1
				if rightUsed == 0 {
					pad = 2
				}
				tx := r.X + r.W - pad - rightUsed - tabPillW
				a.put(tx, y, tabPillW, tabPill, rowSt.Foreground(a.palette.Muted))
				a.registerClick(core.Rect{X: tx, Y: y, W: tabPillW, H: 1}, func() {
					if a.sidebarExpanded == nil {
						a.sidebarExpanded = map[int]bool{}
					}
					a.sidebarExpanded[wsID] = !a.sidebarExpanded[wsID]
				})
				rightUsed += tabPillW + pad
			}

			label := fmt.Sprintf("%d %s", e.wsSlot, st.Title)
			avail := max(2, r.W-rightUsed-4)
			a.put(r.X+2, y, avail, a.fit(label, avail), rowSt)

			clickW := max(1, r.W-rightUsed)
			wsClickR := core.Rect{X: r.X, Y: y, W: clickW, H: 1}
			a.registerClick(wsClickR, func() {
				a.sidebarIdx = entryIdx
				a.switchWorkspaceByID(wsID)
			})
			if st.Active {
				a.registerDoubleClick(wsClickR, func() {
					a.sidebarIdx = entryIdx
					a.openRenameWorkspaceModal(wsID)
				})
			}
			a.registerRightClick(rowR, func() {
				a.openWorkspaceContextMenu(rowR, wsID)
			})
			y++

			if st.Branch != "" && st.Branch != st.Title && y < maxY {
				sub := "⎇ " + strings.TrimPrefix(st.Branch, "dodo/")
				if a.ascii {
					sub = "git:" + strings.TrimPrefix(st.Branch, "dodo/")
				}
				a.put(r.X+4, y, max(0, r.W-5), a.fit(sub, max(0, r.W-5)), a.styles.Surface.Foreground(a.palette.Disabled))
				branchRowRect := core.Rect{X: r.X, Y: y, W: r.W, H: 1}
				a.registerClick(branchRowRect, func() {
					a.sidebarIdx = entryIdx
					a.switchWorkspaceByID(wsID)
					a.openBranchDropdown(branchRowRect)
				})
				y++
			}

			continue
		}

		if e.isPane {
			isCurrentPane := e.ws.Active && e.tab.Active && e.pane.Active && !e.pane.Hidden
			rowSt := a.styles.Surface.Foreground(a.palette.Muted)
			treeSt := a.styles.Surface.Foreground(a.palette.Disabled)
			if e.pane.Hidden {
				rowSt = a.styles.Surface.Foreground(a.palette.Disabled)
			} else if isCurrentPane {
				rowSt = a.styles.Raised.Foreground(a.palette.FG).Bold(true)
				treeSt = a.styles.Raised.Foreground(a.palette.Accent)
				a.fill(rowR, rowSt)
				mark := "┃"
				if a.ascii {
					mark = ">"
				}
				a.put(r.X, y, 1, mark, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
			} else if e.pane.AgentName != "" {
				rowSt = a.styles.Surface.Foreground(a.palette.FG)
			}
			if focused && idx == a.sidebarIdx {
				rowSt = a.styles.Selection.Bold(true)
				treeSt = a.styles.Selection.Foreground(a.palette.Accent)
				a.fill(rowR, rowSt)
			}

			var branchGlyph string
			if e.parentHasTabs {
				lead := "│ "
				if e.isLastTab {
					lead = "  "
				}
				conn := "├─ "
				if e.isLastPane {
					conn = "└─ "
				}
				if a.ascii {
					if e.isLastTab {
						lead = "  "
					} else {
						lead = "| "
					}
					conn = "|- "
					if e.isLastPane {
						conn = `\- `
					}
				}
				branchGlyph = lead + conn
			} else {
				branchGlyph = "├─ "
				if e.isLastPane {
					branchGlyph = "└─ "
				}
				if a.ascii {
					branchGlyph = "|- "
					if e.isLastPane {
						branchGlyph = `\- `
					}
				}
			}

			prefixX := r.X + 2
			pw := a.put(prefixX, y, max(0, r.W-3), branchGlyph, treeSt)

			rightW := 0
			pBadge, pBadgeSt := a.paneStatusBadge(e.pane.State, rowSt)
			if pBadge != "" && r.W > displayWidth(pBadge)+pw+5 {
				bw := displayWidth(pBadge)
				a.put(r.X+r.W-bw-1, y, bw, pBadge, pBadgeSt)
				rightW = bw + 1
			}
			wsID, tabID, paneID, hidden := e.wsID, e.tabID, e.paneID, e.pane.Hidden
			entryIdx := idx
			closeW := 0
			if a.sidebarExpanded[e.wsID] && r.W >= 16 && a.mgr.CanClosePane(paneID) {
				closeGlyph := "×"
				if a.ascii {
					closeGlyph = "x"
				}
				closeX := r.X + r.W - 2 - rightW
				if closeX > prefixX+pw+3 {
					closeSt := rowSt.Foreground(a.palette.Disabled)
					if isCurrentPane || (focused && idx == a.sidebarIdx) {
						closeSt = rowSt.Foreground(a.palette.Muted)
					}
					a.put(closeX, y, 1, closeGlyph, closeSt)
					closeW = 2
					a.registerClick(core.Rect{X: closeX, Y: y, W: 2, H: 1}, func() {
						a.closePane(paneID)
					})
				}
			}

			paneLabel := e.pane.Title
			if !e.pane.CustomTitle && e.pane.AgentName != "" {
				paneLabel = e.pane.AgentName
				if e.pane.Tool != "" && e.pane.State == "running" {
					paneLabel += a.dotSep() + e.pane.Tool
				}
			}
			if e.pane.Hidden {
				paneLabel += " (hidden)"
			}
			labelX := prefixX + pw
			avail := max(1, r.X+r.W-1-rightW-closeW-labelX)
			a.put(labelX, y, avail, a.fit(paneLabel, avail), rowSt)

			clickW := max(1, r.W-closeW-rightW)
			a.registerClick(core.Rect{X: r.X, Y: y, W: clickW, H: 1}, func() {
				a.sidebarIdx = entryIdx
				a.switchWorkspaceTab(wsID, tabID)
				if hidden {
					a.restorePane(paneID)
				} else {
					a.focusPane(paneID)
				}
				a.SyncFocusWithActivePane()
			})
			a.registerRightClick(rowR, func() {
				a.openPaneContextMenu(rowR, wsID, tabID, paneID, hidden)
			})
			y++
			continue
		}

		// Child tab row under its workspace.
		isCurrentTab := e.ws.Active && e.tab.Active
		rowSt := a.styles.Surface.Foreground(a.palette.Muted)
		treeSt := a.styles.Surface.Foreground(a.palette.Disabled)
		if isCurrentTab {
			rowSt = a.styles.Raised.Foreground(a.palette.FG).Bold(true)
			treeSt = a.styles.Raised.Foreground(a.palette.Accent)
			a.fill(rowR, rowSt)
			if !(len(e.tab.Panes) > 1 && a.sidebarTabExpanded[sidebarTabKey{wsID: e.wsID, tabID: e.tabID}]) {
				mark := "┃"
				if a.ascii {
					mark = ">"
				}
				a.put(r.X, y, 1, mark, a.styles.Raised.Foreground(a.palette.Accent).Bold(true))
			}
		} else if e.tab.Active {
			// Active tab of an inactive workspace: subtle distinction.
			rowSt = a.styles.Surface.Foreground(a.palette.FG)
		}
		if focused && idx == a.sidebarIdx {
			rowSt = a.styles.Selection.Bold(true)
			treeSt = a.styles.Selection.Foreground(a.palette.Accent)
			a.fill(rowR, rowSt)
		}

		branchGlyph := "├─ "
		if e.isLastTab {
			branchGlyph = "└─ "
		}
		if a.ascii {
			branchGlyph = "|- "
			if e.isLastTab {
				branchGlyph = `\- `
			}
		}
		prefixX := r.X + 2
		pw := a.put(prefixX, y, max(0, r.W-3), branchGlyph, treeSt)

		// Right-side status badge or clickable close glyph.
		rightW := 0
		tabBadge, tabBadgeSt := a.tabBadge(e.tab, rowSt)
		if tabBadge != "" && r.W > displayWidth(tabBadge)+pw+5 {
			bw := displayWidth(tabBadge)
			a.put(r.X+r.W-bw-1, y, bw, tabBadge, tabBadgeSt)
			rightW = bw + 1
		}
		wsID, tabID := e.wsID, e.tabID
		entryIdx := idx
		closeW := 0
		if r.W >= 14 {
			closeGlyph := "×"
			if a.ascii {
				closeGlyph = "x"
			}
			closeX := r.X + r.W - 2 - rightW
			if closeX > prefixX+pw+3 {
				closeSt := rowSt.Foreground(a.palette.Disabled)
				if isCurrentTab || (focused && idx == a.sidebarIdx) {
					closeSt = rowSt.Foreground(a.palette.Muted)
				}
				a.put(closeX, y, 1, closeGlyph, closeSt)
				closeW = 2
				a.registerClick(core.Rect{X: closeX, Y: y, W: 2, H: 1}, func() {
					a.closeWorkspaceTab(wsID, tabID)
				})
			}
		}

		panePill := ""
		panePillW := 0
		if len(e.tab.Panes) > 1 {
			expMark := a.caretRight()
			if a.sidebarTabExpanded[sidebarTabKey{wsID: wsID, tabID: tabID}] {
				expMark = a.caretDown()
			}
			panePill = fmt.Sprintf("%s%dp", expMark, len(e.tab.Panes))
			panePillW = displayWidth(panePill)
		}
		if panePillW > 0 && r.X+r.W-1-rightW-closeW-panePillW > prefixX+pw+4 {
			px := r.X + r.W - 1 - rightW - closeW - panePillW
			a.put(px, y, panePillW, panePill, rowSt.Foreground(a.palette.Muted))
			a.registerClick(core.Rect{X: px, Y: y, W: panePillW, H: 1}, func() {
				if a.sidebarTabExpanded == nil {
					a.sidebarTabExpanded = map[sidebarTabKey]bool{}
				}
				k := sidebarTabKey{wsID: wsID, tabID: tabID}
				a.sidebarTabExpanded[k] = !a.sidebarTabExpanded[k]
			})
			rightW += panePillW + 1
		}

		labelX := prefixX + pw
		avail := max(1, r.X+r.W-1-rightW-closeW-labelX)
		a.put(labelX, y, avail, a.fit(e.tab.Label(), avail), rowSt)

		clickW := max(1, r.W-closeW-rightW)
		tabClickR := core.Rect{X: r.X, Y: y, W: clickW, H: 1}
		a.registerClick(tabClickR, func() {
			a.sidebarIdx = entryIdx
			a.switchWorkspaceTab(wsID, tabID)
		})
		if isCurrentTab {
			a.registerDoubleClick(tabClickR, func() {
				a.sidebarIdx = entryIdx
				a.openRenameTabModalFor(wsID, tabID)
			})
		}
		a.registerRightClick(rowR, func() {
			a.openTabContextMenu(rowR, wsID, tabID)
		})
		y++
	}

	btnY := r.Y + r.H - 1
	btnR := core.Rect{X: r.X + 1, Y: btnY, W: max(0, r.W-2), H: 1}
	a.fill(btnR, a.styles.Raised)
	lbl := "+ Space"
	action := a.openNewWorkspaceModal
	if a.sidebarMode == sidebarAgents {
		lbl = "Find agent"
		action = func() { a.openAgentSwitcher("") }
	}
	if a.sidebarMode == sidebarGroups {
		lbl = "+ Group"
		action = func() { a.openGroupCreateModal(0) }
	}
	lbl = a.fit(lbl, btnR.W)
	labelW := displayWidth(lbl)
	a.put(btnR.X+(btnR.W-labelW)/2, btnY, labelW, lbl, a.styles.Raised.Foreground(a.palette.Accent))
	a.registerClick(btnR, action)
}

func (a *App) tabBadge(tab core.WorkspaceTabStatus, rowSt tcell.Style) (string, tcell.Style) {
	pick := func(uni, ascii string) string {
		if a.ascii {
			return ascii
		}
		return uni
	}
	switch {
	case tab.PermCount > 0:
		return fmt.Sprintf("%s%d", pick("⚠", "!"), tab.PermCount), rowSt.Foreground(a.palette.Warning).Bold(true)
	case tab.HasError:
		return pick("✕", "x"), rowSt.Foreground(a.palette.Danger)
	case tab.RunningCount > 0:
		return fmt.Sprintf("%s%d", pick("●", "*"), tab.RunningCount), rowSt.Foreground(a.palette.Info).Bold(true)
	case a.tabHasUnreadDone(tab):
		return pick("✓", "ok"), rowSt.Foreground(a.palette.Success).Bold(true)
	default:
		return "", rowSt
	}
}

// workspaceBadge picks the single most important live status glyph for a workspace row.
func (a *App) workspaceBadge(st core.WorkspaceStatus, rowSt tcell.Style) (string, tcell.Style) {
	pick := func(uni, ascii string) string {
		if a.ascii {
			return ascii
		}
		return uni
	}
	switch {
	case st.PermCount > 0:
		return fmt.Sprintf("%s%d", pick("⚠", "!"), st.PermCount), rowSt.Foreground(a.palette.Warning).Bold(true)
	case st.HasError:
		return pick("✕", "x"), rowSt.Foreground(a.palette.Danger)
	case st.RunningCount > 0:
		return fmt.Sprintf("%s%d", pick("●", "*"), st.RunningCount), rowSt.Foreground(a.palette.Info).Bold(true)
	case a.workspaceHasUnreadDone(st):
		return pick("✓", "ok"), rowSt.Foreground(a.palette.Success).Bold(true)
	case st.ReviewFiles > 0:
		return fmt.Sprintf("%s%d", pick("Δ", "D"), st.ReviewFiles), rowSt.Foreground(a.palette.Info)
	default:
		return "", rowSt
	}
}

// drawBottomBar renders Menu and active focus on the left, transient prefix/toast
// notifications in the middle when active, and branch + tab pickers on the right.
func (a *App) drawBottomBar() {
	r := a.bottomBarRect
	a.fill(r, a.styles.Chrome)
	if r.W < 16 {
		return
	}

	vs := a.currentView()
	ws := vs.WS
	stats := a.frameGlobalStats()
	// Both Diff controls open the current client's workspace.
	pendingReviews := 0
	for _, status := range a.frameWorkspaceStatuses() {
		if status.WorkspaceID == vs.WSID {
			pendingReviews = status.ReviewFiles
			break
		}
	}
	muted := a.styles.Chrome.Foreground(a.palette.Muted)

	// Left block: unified Menu button and active focus pill.
	menuLabel := " Menu ▴ "
	if a.ascii {
		menuLabel = " Menu ^ "
	}
	if r.W < 42 {
		menuLabel = " ☰ "
		if a.ascii {
			menuLabel = " = "
		}
	}
	x := r.X
	mw := a.drawPill(x, r.Y, menuLabel, muted)
	menuRect := core.Rect{X: x, Y: r.Y, W: mw, H: 1}
	a.registerClick(menuRect, func() {
		a.openTopActionsDropdown(menuRect, ws, pendingReviews, stats.UnreadInbox)
	})
	x += mw

	if a.paneReturn.from > 0 || a.paneReturn.groupID != "" {
		label := fmt.Sprintf(" Back to p%d ", a.paneReturn.from)
		if r.W < 42 {
			label = " Back "
		}
		if a.paneReturn.groupID != "" {
			label = " Hide & return to group "
			if r.W < 60 {
				label = " Hide "
			}
		}
		bw := a.drawPill(x, r.Y, label, a.styles.Chrome.Foreground(a.palette.Info).Bold(true))
		a.registerClick(core.Rect{X: x, Y: r.Y, W: bw, H: 1}, a.returnFromNotification)
		x += bw + 1
	}
	if (a.paneReturn.from == 0 && a.paneReturn.groupID == "") || r.W >= 42 {
		fw := a.drawPill(x, r.Y, " "+a.focus.Label()+" ", a.styles.Chrome.Foreground(a.palette.Accent).Bold(true))
		x += fw + 1
	}
	if vs.SyncInput {
		sw := a.drawPill(x, r.Y, " SYNC ", a.styles.WarningPill)
		x += sw + 1
	}

	if a.activeTermLocked() {
		lockLabel := " LOCKED · Ctrl+Space g "
		if a.ascii {
			lockLabel = " LOCKED (Ctrl+Space g) "
		}
		lw := a.drawPill(x, r.Y, lockLabel, a.styles.WarningPill)
		a.registerClick(core.Rect{X: x, Y: r.Y, W: lw, H: 1}, a.unlockAllTerminalLocks)
		x += lw + 1
	}

	// Right block: branch switcher (tabs live cleanly in the Top Bar without triple-duplication).
	rx := r.X + r.W
	minMiddle := 1
	activePfx := a.activePrefix()
	if activePfx != "" || a.toast != "" {
		minMiddle = 20
	}
	if ws != nil {
		if branch := a.mgr.WorkspaceBranch(ws); branch != "" {
			brMark := "⎇ "
			caret := " ▴"
			if a.ascii {
				brMark = "git:"
				caret = " ^"
			}
			syncSuffix := ""
			if ws.Review != nil {
				if gst := ws.Review.GitStatus(); gst.Ahead > 0 || gst.Behind > 0 {
					if a.ascii {
						if gst.Ahead > 0 {
							syncSuffix += fmt.Sprintf(" +%d", gst.Ahead)
						}
						if gst.Behind > 0 {
							syncSuffix += fmt.Sprintf(" -%d", gst.Behind)
						}
					} else {
						if gst.Ahead > 0 {
							syncSuffix += fmt.Sprintf(" ↑%d", gst.Ahead)
						}
						if gst.Behind > 0 {
							syncSuffix += fmt.Sprintf(" ↓%d", gst.Behind)
						}
					}
				}
			}
			maxBrW := min(34, rx-x-minMiddle-2)
			brFixedW := displayWidth(brMark) + displayWidth(syncSuffix) + displayWidth(caret)
			if maxBrW >= brFixedW+2 {
				brLabel := " " + brMark + a.fit(branch, maxBrW-brFixedW) + syncSuffix + caret + " "
				bw := displayWidth(brLabel)
				if rx-bw >= x+minMiddle {
					rx -= bw
					a.drawPill(rx, r.Y, brLabel, a.styles.Chrome.Foreground(a.palette.Info).Bold(true))
					branchRect := core.Rect{X: rx, Y: r.Y, W: bw, H: 1}
					a.registerClick(branchRect, func() { a.openBranchDropdown(branchRect) })
				}
			}
		}
	}

	avail := max(0, rx-x-1)
	if activePfx != "" {
		var msg string
		if a.activeTermLocked() {
			msg = fmt.Sprintf("Locked Prefix (%s): g Unlock · Ctrl+Space Send ^@ · Esc Cancel", activePfx)
		} else if activePfx == "ctrl+space" {
			msg = "Prefix: g Lock · Ctrl+Space Send ^@ · m Projects · a Agent · t Term · d Diff · f Files · z Zoom · , . Tab · + New Tab · & Close Tab · c New Workspace · x Close · hjkl Nav · 1-9 Workspace"
		} else {
			msg = fmt.Sprintf("Prefix (%s): Esc Cancel", activePfx)
		}
		a.put(x, r.Y, avail, a.fit(a.cleanASCII(msg), avail), a.styles.Chrome.Foreground(a.palette.Warning).Bold(true))
		return
	}
	if a.toast != "" && avail > 0 {
		toastSt := a.styles.Chrome.Foreground(a.palette.Info).Bold(true)
		icon := ""
		switch a.toastLevel {
		case ToastError:
			toastSt = a.styles.Chrome.Foreground(a.palette.Danger).Bold(true)
			icon = a.crossGlyph() + " "
		case ToastWarn:
			toastSt = a.styles.Chrome.Foreground(a.palette.Warning).Bold(true)
			icon = a.warnGlyph() + " "
		case ToastSuccess:
			toastSt = a.styles.Chrome.Foreground(a.palette.Success).Bold(true)
			icon = a.checkGlyph() + " "
		}
		txt := a.cleanASCII(a.toast)
		if icon != "" && !strings.HasPrefix(txt, icon) && !strings.HasPrefix(txt, "!") && !strings.HasPrefix(txt, "x ") && !strings.HasPrefix(txt, "ok ") && !strings.HasPrefix(txt, "⚠") && !strings.HasPrefix(txt, "✕") && !strings.HasPrefix(txt, "✓") {
			txt = icon + txt
		}
		drawn := a.fit(txt, avail)
		dw := a.put(x, r.Y, avail, drawn, toastSt)
		if dw > 0 {
			a.registerClick(core.Rect{X: x, Y: r.Y, W: dw, H: 1}, a.openToastHistoryModal)
		}
		return
	}
	if a.configWatchErr != "" && avail > 0 {
		msg := a.warnGlyph() + " Config error: " + a.cleanASCII(a.configWatchErr)
		w := a.put(x, r.Y, avail, a.fit(msg, avail), a.styles.Chrome.Foreground(a.palette.Danger).Bold(true))
		if w > 0 {
			a.registerClick(core.Rect{X: x, Y: r.Y, W: w, H: 1}, func() { a.openConfigPane() })
		}
	}

	if a.configWatchErr != "" {
		return
	}
	summary := func(label string, st tcell.Style, fn func()) {
		width := displayWidth(label)
		if width > avail {
			return
		}
		a.put(x, r.Y, width, label, st)
		if fn != nil {
			a.registerClick(core.Rect{X: x, Y: r.Y, W: width, H: 1}, fn)
		}
		x += width + 2
		avail -= width + 2
	}
	if pendingReviews > 0 {
		mark := "Δ"
		if a.ascii {
			mark = "D"
		}
		label := fmt.Sprintf("%s%d change", mark, pendingReviews)
		if pendingReviews > 1 {
			label += "s"
		}
		summary(label, a.styles.Chrome.Foreground(a.palette.Info), func() { a.focusKind(core.PaneDiff); a.SyncFocusWithActivePane() })
	}
	if stats.PendingPermissions > 0 {
		summary(fmt.Sprintf("%d blocked", stats.PendingPermissions), a.styles.Chrome.Foreground(a.palette.Warning), a.jumpToPermission)
	}
	if n := len(a.attention.unreadDone); n > 0 {
		summary(fmt.Sprintf("%d done", n), a.styles.Chrome.Foreground(a.palette.Success), func() { a.openAgentSwitcher("done") })
	}
	if stats.RunningAgents > 0 {
		summary(fmt.Sprintf("%d active", stats.RunningAgents), a.styles.Chrome.Foreground(a.palette.Info), func() { a.openAgentSwitcher("running") })
	}
}
