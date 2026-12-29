package app

import (
	"fmt"
	"sort"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
)

type sidebarLayoutKind uint8

const (
	sidebarLayoutStacked sidebarLayoutKind = iota
	sidebarLayoutTabs
)

func parseSidebarLayout(raw string) sidebarLayoutKind {
	if strings.EqualFold(strings.TrimSpace(raw), "tabs") {
		return sidebarLayoutTabs
	}
	return sidebarLayoutStacked
}

func (k sidebarLayoutKind) String() string {
	if k == sidebarLayoutTabs {
		return "tabs"
	}
	return "stacked"
}

type sidebarModeKind uint8

const (
	sidebarModeSpaces sidebarModeKind = iota
	sidebarModeBots
	sidebarModeAgents
	sidebarModeGroups
)

var stackedSidebarSections = [4]sidebarModeKind{
	sidebarModeSpaces,
	sidebarModeBots,
	sidebarModeAgents,
	sidebarModeGroups,
}

type sidebarRowKind uint8

const (
	sidebarRowWorkspace sidebarRowKind = iota
	sidebarRowTab
	sidebarRowPane
	sidebarRowBot
	sidebarRowGroup
)

type sidebarRow struct {
	Kind          sidebarRowKind
	ID            string
	Label         string
	Sublabel      string
	TreePrefix    string
	Slot          int
	Expandable    bool
	Expanded      bool
	Active        bool
	WorkspaceID   int
	TabID         int
	PaneUID       string
	Running       int
	Permissions   int
	HasError      bool
	UnreadDone    int
	Reviews       int
	PaneKind      string
	PaneState     string
	Zoomed        bool
	Hidden        bool
	IsWorktree    bool
	GroupID       string
	BotID         string
	BotDriver     string
	BotHarness    string
	BotPermMode   string
	BotBusy       bool
	BotBackingUID string
	BotError      bool
}

func (m *WorkbenchModel) isWorkspaceExpanded(wsID int) bool {
	if v, ok := m.sidebarExpanded[wsID]; ok {
		return v
	}
	ws := m.workspaceByID(wsID)
	if ws == nil {
		return false
	}
	activeWS := m.store.ActiveWorkspace()
	if activeWS == nil || activeWS.ID != wsID {
		return false
	}
	// Avoid redundant expansion when a workspace only has 1 tab and 1 pane (or panes hidden).
	return len(ws.Tabs) > 1 || (m.sidebarShowPanes && m.workspaceVisiblePaneCount(wsID) > 1)
}

func (m *WorkbenchModel) toggleWorkspaceExpanded(wsID int) {
	m.sidebarExpanded[wsID] = !m.isWorkspaceExpanded(wsID)
}

func (m *WorkbenchModel) isTabExpanded(wsID, tabID int) bool {
	if v, ok := m.sidebarTabExpanded[[2]int{wsID, tabID}]; ok {
		return v
	}
	return m.sidebarShowPanes
}

func (m *WorkbenchModel) toggleTabExpanded(wsID, tabID int) {
	key := [2]int{wsID, tabID}
	m.sidebarTabExpanded[key] = !m.isTabExpanded(wsID, tabID)
}

func (m *WorkbenchModel) workspaceVisiblePaneCount(wsID int) int {
	n := 0
	for _, p := range m.store.Snapshot.Panes {
		if !p.Collapsed && p.WorkspaceID == wsID {
			n++
		}
	}
	return n
}

func (m *WorkbenchModel) buildSidebarRows() []sidebarRow {
	rows := m.buildSidebarRowsForMode(m.sidebarMode, m.sidebarRows[:0])
	m.sidebarRows = rows
	return rows
}

func (m *WorkbenchModel) buildSidebarRowsForMode(mode sidebarModeKind, rows []sidebarRow) []sidebarRow {
	switch mode {
	case sidebarModeBots:
		return m.buildBotSidebarRows(rows)
	case sidebarModeAgents:
		return m.buildAgentSidebarRows(rows)
	case sidebarModeGroups:
		return m.buildGroupSidebarRows(rows)
	default:
		return m.buildSpacesSidebarRows(rows)
	}
}

func (m *WorkbenchModel) buildSpacesSidebarRows(rows []sidebarRow) []sidebarRow {
	activeWS := m.store.ActiveWorkspace()
	activeWSID := 0
	if activeWS != nil {
		activeWSID = activeWS.ID
	}
	activeTab := m.store.ActiveTab()
	activeTabID := 0
	if activeTab != nil {
		activeTabID = activeTab.ID
	}
	focusedUID := m.store.FocusedPaneUID
	zoomUID := m.store.EffectiveZoomPaneUID()

	runningByWS := make(map[int]int, len(m.store.Snapshot.Workspaces))
	permsByWS := make(map[int]int, len(m.store.Snapshot.Workspaces))
	errByWS := make(map[int]bool, len(m.store.Snapshot.Workspaces))
	doneByWS := make(map[int]int, len(m.store.Snapshot.Workspaces))
	panesByWSTab := make(map[[2]int][]appport.PaneInfo)
	panesByWS := make(map[int][]appport.PaneInfo)

	for _, p := range m.store.Snapshot.Panes {
		if perms := paneApprovalCount(p); perms > 0 {
			permsByWS[p.WorkspaceID] += perms
		}
		if isPaneRunning(p) {
			runningByWS[p.WorkspaceID]++
		}
		if isPaneError(p) {
			errByWS[p.WorkspaceID] = true
		}
		if m.unreadDone[p.UID] != "" && p.OwnerBotID == "" {
			doneByWS[p.WorkspaceID]++
		}
		if p.Collapsed && p.OwnerBotID != "" {
			continue
		}
		panesByWS[p.WorkspaceID] = append(panesByWS[p.WorkspaceID], p)
		panesByWSTab[[2]int{p.WorkspaceID, p.TabID}] = append(panesByWSTab[[2]int{p.WorkspaceID, p.TabID}], p)
	}

	branchMid := m.asciiGlyph("  ├─ ", "  +- ")
	branchEnd := m.asciiGlyph("  └─ ", "  '- ")
	branchPipe := m.asciiGlyph("  │  ", "  |  ")
	paneMid := m.asciiGlyph("├─ ", "+- ")
	paneEnd := m.asciiGlyph("└─ ", "'- ")

	for wi, ws := range m.store.Snapshot.Workspaces {
		title := ws.Title
		if title == "" {
			title = ws.Ref
		}
		if title == "" {
			title = fmt.Sprintf("workspace-%d", ws.ID)
		}
		wsPanes := panesByWS[ws.ID]
		expandable := len(ws.Tabs) > 1 || (m.sidebarShowPanes && len(wsPanes) > 1)
		expanded := expandable && m.isWorkspaceExpanded(ws.ID)

		sub := ""
		if ws.Branch != "" && ws.Branch != title {
			sub = ws.Branch
		}
		slot := 0
		if wi < 9 {
			slot = wi + 1
		}
		rows = append(rows, sidebarRow{
			Kind:        sidebarRowWorkspace,
			ID:          fmt.Sprintf("sidebar:ws:%d", ws.ID),
			Label:       title,
			Sublabel:    sub,
			Slot:        slot,
			Expandable:  expandable,
			Expanded:    expanded,
			Active:      ws.ID == activeWSID,
			WorkspaceID: ws.ID,
			Running:     runningByWS[ws.ID],
			Permissions: permsByWS[ws.ID],
			HasError:    errByWS[ws.ID],
			UnreadDone:  doneByWS[ws.ID],
			Reviews:     ws.PendingReviews,
			IsWorktree:  ws.IsWorktree,
		})

		if !expanded {
			continue
		}

		if len(ws.Tabs) > 1 {
			for ti, tab := range ws.Tabs {
				isLastTab := ti == len(ws.Tabs)-1
				tabPrefix := branchMid
				paneLead := branchPipe
				if isLastTab {
					tabPrefix = branchEnd
					paneLead = "     "
				}
				tTitle := tab.Title
				if tTitle == "" {
					tTitle = fmt.Sprintf("Tab %d", ti+1)
				}
				tabPanes := panesByWSTab[[2]int{ws.ID, tab.ID}]
				tabExpandable := len(tabPanes) > 1
				tabExpanded := tabExpandable && m.isTabExpanded(ws.ID, tab.ID)
				rows = append(rows, sidebarRow{
					Kind:        sidebarRowTab,
					ID:          fmt.Sprintf("sidebar:tab:%d:%d", ws.ID, tab.ID),
					Label:       fmt.Sprintf("%d:%s", ti+1, tTitle),
					TreePrefix:  tabPrefix,
					Expandable:  tabExpandable,
					Expanded:    tabExpanded,
					Active:      ws.ID == activeWSID && tab.ID == activeTabID,
					WorkspaceID: ws.ID,
					TabID:       tab.ID,
				})

				if tabExpanded {
					for pi, p := range tabPanes {
						pPrefix := paneLead + paneMid
						if pi == len(tabPanes)-1 {
							pPrefix = paneLead + paneEnd
						}
						rows = append(rows, m.paneSidebarRow(p, pPrefix, focusedUID, zoomUID))
					}
				}
			}
		} else if m.sidebarShowPanes && len(wsPanes) > 1 {
			for pi, p := range wsPanes {
				pPrefix := branchMid
				if pi == len(wsPanes)-1 {
					pPrefix = branchEnd
				}
				rows = append(rows, m.paneSidebarRow(p, pPrefix, focusedUID, zoomUID))
			}
		}
	}

	return rows
}

func (m *WorkbenchModel) buildAgentSidebarRows(rows []sidebarRow) []sidebarRow {
	focusedUID := m.store.FocusedPaneUID
	zoomUID := m.store.EffectiveZoomPaneUID()

	wsTitles := make(map[int]string, len(m.store.Snapshot.Workspaces))
	for _, ws := range m.store.Snapshot.Workspaces {
		t := ws.Title
		if t == "" {
			t = ws.Ref
		}
		wsTitles[ws.ID] = t
	}

	var agents []appport.PaneInfo
	for _, p := range m.store.Snapshot.Panes {
		if isAgentOrExternalAgentPane(p) {
			agents = append(agents, p)
		}
	}
	sort.SliceStable(agents, func(i, j int) bool {
		return m.agentAttentionRankLive(agents[i]) < m.agentAttentionRankLive(agents[j])
	})

	for _, p := range agents {
		row := m.paneSidebarRow(p, "  ", focusedUID, zoomUID)
		row.ID = "sidebar:agent:pane:" + p.UID
		row.Sublabel = wsTitles[p.WorkspaceID]
		rows = append(rows, row)
	}

	return rows
}

func agentAttentionRank(p appport.PaneInfo) int {
	switch {
	case p.PendingPermissions > 0:
		return 0
	case isPaneRunning(p):
		return 1
	case isPaneError(p):
		return 2
	default:
		return 3
	}
}

func (m *WorkbenchModel) paneSidebarRow(p appport.PaneInfo, prefix, focusedUID, zoomUID string) sidebarRow {
	title := displayPaneTitle(p, m.panes[p.UID])
	state := ""
	switch {
	case p.Exited:
		state = "exited"
	case isPaneError(p):
		state = "error"
	case isPaneRunning(p):
		state = "running"
	default:
		state = p.ExternalState
	}
	if p.Collapsed {
		title += " (hidden)"
	}
	return sidebarRow{
		Kind:        sidebarRowPane,
		ID:          "sidebar:pane:" + p.UID,
		Label:       title,
		TreePrefix:  prefix,
		PaneKind:    p.Kind,
		PaneUID:     p.UID,
		PaneState:   state,
		WorkspaceID: p.WorkspaceID,
		TabID:       p.TabID,
		Active:      p.UID == focusedUID,
		Permissions: paneApprovalCount(p),
		Zoomed:      zoomUID != "" && p.UID == zoomUID,
		Hidden:      p.Collapsed,
	}
}

// Short terminals use tabs even when the configured layout is stacked.
// Input and rendering must use the same scroll and selection state.
func (m *WorkbenchModel) usesStackedSidebar() bool {
	return m.sidebarLayout == sidebarLayoutStacked && m.sidebarRect.H >= 8
}

func (m *WorkbenchModel) renderSidebar(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	if c == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	m.sidebarSectionListRects = [4]layout.Rect{}
	m.sidebarSectionBandRects = [4]layout.Rect{}
	m.sidebarSectionSBRects = [4]layout.Rect{}
	m.sidebarSectionSBTotal = [4]int{}
	m.sidebarSectionSBVisible = [4]int{}
	m.ops.sidebarScrollRect = layout.Rect{}

	if m.usesStackedSidebar() {
		m.renderSidebarStacked(c, hm, rect)
		return
	}
	m.renderSidebarTabbed(c, hm, rect)
}

func (m *WorkbenchModel) renderSidebarTabbed(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	th := m.theme
	c.Fill(rect, ' ', th.PanelStyle())

	curY := rect.Y
	remH := rect.H

	// Row 0: Mode switcher ("Spaces" | "Agents" | "Groups") + right-aligned "+" button.
	m.renderSidebarHeader(c, hm, layout.Rect{X: rect.X, Y: curY, W: rect.W, H: 1})
	curY++
	remH--
	if remH <= 0 {
		m.sidebarListRect = layout.Rect{}
		return
	}

	// Row 1: subtle hairline separator.
	hRuleGlyph := '─'
	if m.opts.ASCII {
		hRuleGlyph = '-'
	}
	if remH >= 3 {
		c.DrawHLine(rect.X, curY, rect.W, hRuleGlyph, th.RuleStyle())
		curY++
		remH--
	}

	listH := max(1, remH)
	rows := m.buildSidebarRows()

	if len(rows) == 0 {
		m.sidebarIdx = 0
		m.sidebarScroll = 0
	} else {
		if m.sidebarIdx < 0 {
			m.sidebarIdx = 0
		}
		if m.sidebarIdx >= len(rows) {
			m.sidebarIdx = len(rows) - 1
		}
	}

	hasSB := len(rows) > listH && rect.W >= 12
	contentW := rect.W
	if hasSB {
		contentW--
	}
	m.sidebarListRect = layout.Rect{X: rect.X, Y: curY, W: contentW, H: listH}

	maxScroll := max(0, len(rows)-listH)
	if m.sidebarScroll > maxScroll {
		m.sidebarScroll = maxScroll
	}
	if m.sidebarScroll < 0 {
		m.sidebarScroll = 0
	}

	visibleRows := listH
	if len(rows) == 0 {
		empty := "No workspaces"
		if m.sidebarMode == sidebarModeBots {
			empty = "No bots (+ to create)"
		} else if m.sidebarMode == sidebarModeAgents {
			empty = "No active agents"
		} else if m.sidebarMode == sidebarModeGroups {
			empty = "No groups (+ to create)"
		}
		c.DrawTextEllipsis(rect.X+3, curY, max(1, contentW-4), empty, th.MutedStyle())
	} else if m.sidebarMode == sidebarModeGroups {
		visibleRows, hasSB = m.renderGroupSidebarList(c, hm, rect, rows, curY, listH, contentW)
	} else {
		for vi := 0; vi < listH && m.sidebarScroll+vi < len(rows); vi++ {
			idx := m.sidebarScroll + vi
			row := rows[idx]
			rowRect := layout.Rect{X: rect.X, Y: curY + vi, W: contentW, H: 1}
			kbdSelected := m.sidebarFocused && idx == m.sidebarIdx
			hovered := m.isSidebarRowHovered(row)
			m.renderSidebarRow(c, hm, rowRect, row, idx, kbdSelected, hovered)
		}
	}

	if hasSB {
		sbRect := layout.Rect{X: rect.X + rect.W - 1, Y: curY, W: 1, H: listH}
		m.ops.sidebarScrollRect = sbRect
		m.ops.sidebarScrollTotal = len(rows)
		m.ops.sidebarScrollVisible = visibleRows
		m.renderSidebarScrollbar(c, hm, sbRect, len(rows), m.sidebarScroll, visibleRows)
	}
}

func (m *WorkbenchModel) renderSidebarStacked(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	th := m.theme
	c.Fill(rect, ' ', th.PanelStyle())

	hRuleGlyph := '─'
	if m.opts.ASCII {
		hRuleGlyph = '-'
	}

	divH := 0
	if rect.H >= 10 {
		divH = 1
	}
	listBudget := max(0, rect.H-len(stackedSidebarSections)-(len(stackedSidebarSections)-1)*divH)

	expandedCount := 0
	for i := range stackedSidebarSections {
		if !m.sidebarSectionCollapsed[i] {
			expandedCount++
		}
	}

	var secListH [4]int
	if expandedCount > 0 {
		base := listBudget / expandedCount
		rem := listBudget % expandedCount
		for i := range stackedSidebarSections {
			if m.sidebarSectionCollapsed[i] {
				continue
			}
			secListH[i] = base
			if rem > 0 {
				secListH[i]++
				rem--
			}
		}
	}

	curY := rect.Y
	for secIdx, mode := range stackedSidebarSections {
		if secIdx > 0 && divH > 0 && curY < rect.Y+rect.H {
			c.DrawHLine(rect.X, curY, rect.W, hRuleGlyph, th.RuleStyle())
			curY++
		}
		if curY >= rect.Y+rect.H {
			break
		}

		bandStartY := curY
		secRows := m.buildSidebarRowsForMode(mode, nil)
		hdrRect := layout.Rect{X: rect.X, Y: curY, W: rect.W, H: 1}
		m.renderSidebarSectionHeader(c, hm, secIdx, mode, len(secRows), hdrRect)
		curY++

		lh := min(secListH[secIdx], max(0, rect.Y+rect.H-curY))
		if mode == m.sidebarMode {
			m.sidebarRows = append(m.sidebarRows[:0], secRows...)
			if len(secRows) == 0 {
				m.sidebarIdx = 0
			} else {
				if m.sidebarIdx < 0 {
					m.sidebarIdx = 0
				}
				if m.sidebarIdx >= len(secRows) {
					m.sidebarIdx = len(secRows) - 1
				}
			}
		}

		if lh > 0 {
			contentW := rect.W
			visibleRows := lh
			hasSB := false

			if len(secRows) == 0 {
				m.sidebarSectionScroll[secIdx] = 0
				empty := "No workspaces"
				switch mode {
				case sidebarModeBots:
					empty = "No bots (+ to create)"
				case sidebarModeAgents:
					empty = "No active agents"
				case sidebarModeGroups:
					empty = "No groups"
				}
				c.DrawTextEllipsis(rect.X+3, curY, max(1, contentW-4), empty, th.MutedStyle())
			} else if mode == sidebarModeGroups {
				kbdActive := m.sidebarFocused && m.sidebarMode == mode
				visibleRows, hasSB = m.renderGroupSidebarListInto(c, hm, rect, secRows, curY, lh, contentW, &m.sidebarSectionScroll[secIdx], kbdActive)
				if hasSB {
					contentW = max(1, rect.W-1)
				}
			} else {
				hasSB = len(secRows) > lh && rect.W >= 12
				if hasSB {
					contentW--
				}
				maxScroll := max(0, len(secRows)-lh)
				if m.sidebarSectionScroll[secIdx] > maxScroll {
					m.sidebarSectionScroll[secIdx] = maxScroll
				}
				if m.sidebarSectionScroll[secIdx] < 0 {
					m.sidebarSectionScroll[secIdx] = 0
				}
				scroll := m.sidebarSectionScroll[secIdx]
				for vi := 0; vi < lh && scroll+vi < len(secRows); vi++ {
					idx := scroll + vi
					row := secRows[idx]
					rowRect := layout.Rect{X: rect.X, Y: curY + vi, W: contentW, H: 1}
					kbdSelected := m.sidebarFocused && m.sidebarMode == mode && idx == m.sidebarIdx
					hovered := m.isSidebarRowHovered(row)
					m.renderSidebarRow(c, hm, rowRect, row, idx, kbdSelected, hovered)
				}
			}

			listRect := layout.Rect{X: rect.X, Y: curY, W: contentW, H: lh}
			m.sidebarSectionListRects[secIdx] = listRect
			if mode == m.sidebarMode {
				m.sidebarListRect = listRect
			}

			if hasSB {
				sbRect := layout.Rect{X: rect.X + rect.W - 1, Y: curY, W: 1, H: lh}
				m.sidebarSectionSBRects[secIdx] = sbRect
				m.sidebarSectionSBTotal[secIdx] = len(secRows)
				m.sidebarSectionSBVisible[secIdx] = visibleRows
				m.renderSidebarScrollbarFor(c, hm, sbRect, len(secRows), m.sidebarSectionScroll[secIdx], visibleRows, secIdx)
			}
			curY += lh
		} else if mode == m.sidebarMode {
			m.sidebarListRect = layout.Rect{}
		}

		m.sidebarSectionBandRects[secIdx] = layout.Rect{X: rect.X, Y: bandStartY, W: rect.W, H: max(1, curY-bandStartY)}
	}
}
