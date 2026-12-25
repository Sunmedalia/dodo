package app

import (
	"fmt"
	"sort"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

type sidebarModeKind uint8

const (
	sidebarModeSpaces sidebarModeKind = iota
	sidebarModeAgents
)

type sidebarRowKind uint8

const (
	sidebarRowWorkspace sidebarRowKind = iota
	sidebarRowTab
	sidebarRowPane
)

type sidebarRow struct {
	Kind        sidebarRowKind
	ID          string
	Label       string
	Sublabel    string
	TreePrefix  string
	Expandable  bool
	Expanded    bool
	Active      bool
	WorkspaceID int
	TabID       int
	PaneUID     string
	Running     int
	Permissions int
	Reviews     int
	PaneKind    string
	PaneState   string
	Zoomed      bool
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
	// Avoid redundant expansion when a workspace only has 1 tab and 1 pane.
	return len(ws.Tabs) > 1 || m.workspaceVisiblePaneCount(wsID) > 1
}

func (m *WorkbenchModel) toggleWorkspaceExpanded(wsID int) {
	m.sidebarExpanded[wsID] = !m.isWorkspaceExpanded(wsID)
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
	rows := m.sidebarRows[:0]
	if m.sidebarMode == sidebarModeAgents {
		return m.buildAgentSidebarRows(rows)
	}
	return m.buildSpacesSidebarRows(rows)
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
	panesByWSTab := make(map[[2]int][]appport.PaneInfo)
	panesByWS := make(map[int][]appport.PaneInfo)

	for _, p := range m.store.Snapshot.Panes {
		if p.Collapsed {
			continue
		}
		if p.PendingPermissions > 0 {
			permsByWS[p.WorkspaceID] += p.PendingPermissions
		}
		if p.AgentTurnActive || strings.EqualFold(p.AgentState, "running") {
			runningByWS[p.WorkspaceID]++
		}
		panesByWS[p.WorkspaceID] = append(panesByWS[p.WorkspaceID], p)
		panesByWSTab[[2]int{p.WorkspaceID, p.TabID}] = append(panesByWSTab[[2]int{p.WorkspaceID, p.TabID}], p)
	}

	for _, ws := range m.store.Snapshot.Workspaces {
		title := ws.Title
		if title == "" {
			title = ws.Ref
		}
		if title == "" {
			title = fmt.Sprintf("workspace-%d", ws.ID)
		}
		wsPanes := panesByWS[ws.ID]
		expandable := len(ws.Tabs) > 1 || len(wsPanes) > 1
		expanded := expandable && m.isWorkspaceExpanded(ws.ID)

		sub := ""
		if ws.Branch != "" && ws.Branch != title {
			sub = ws.Branch
		}
		rows = append(rows, sidebarRow{
			Kind:        sidebarRowWorkspace,
			ID:          fmt.Sprintf("sidebar:ws:%d", ws.ID),
			Label:       title,
			Sublabel:    sub,
			Expandable:  expandable,
			Expanded:    expanded,
			Active:      ws.ID == activeWSID,
			WorkspaceID: ws.ID,
			Running:     runningByWS[ws.ID],
			Permissions: permsByWS[ws.ID],
			Reviews:     ws.PendingReviews,
		})

		if !expanded {
			continue
		}

		if len(ws.Tabs) > 1 {
			for ti, tab := range ws.Tabs {
				isLastTab := ti == len(ws.Tabs)-1
				tabPrefix := " ├─ "
				paneLead := " │ "
				if isLastTab {
					tabPrefix = " └─ "
					paneLead = "   "
				}
				tTitle := tab.Title
				if tTitle == "" {
					tTitle = fmt.Sprintf("Tab %d", ti+1)
				}
				rows = append(rows, sidebarRow{
					Kind:        sidebarRowTab,
					ID:          fmt.Sprintf("sidebar:tab:%d:%d", ws.ID, tab.ID),
					Label:       fmt.Sprintf("%d:%s", ti+1, tTitle),
					TreePrefix:  tabPrefix,
					Active:      ws.ID == activeWSID && tab.ID == activeTabID,
					WorkspaceID: ws.ID,
					TabID:       tab.ID,
				})

				tabPanes := panesByWSTab[[2]int{ws.ID, tab.ID}]
				if len(tabPanes) > 1 {
					for pi, p := range tabPanes {
						pPrefix := paneLead + "├─ "
						if pi == len(tabPanes)-1 {
							pPrefix = paneLead + "└─ "
						}
						rows = append(rows, m.paneSidebarRow(p, pPrefix, focusedUID, zoomUID))
					}
				}
			}
		} else if len(wsPanes) > 1 {
			for pi, p := range wsPanes {
				pPrefix := " ├─ "
				if pi == len(wsPanes)-1 {
					pPrefix = " └─ "
				}
				rows = append(rows, m.paneSidebarRow(p, pPrefix, focusedUID, zoomUID))
			}
		}
	}

	m.sidebarRows = rows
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
		if !p.Collapsed && strings.EqualFold(p.Kind, "agent") {
			agents = append(agents, p)
		}
	}
	sort.SliceStable(agents, func(i, j int) bool {
		return agentAttentionRank(agents[i]) < agentAttentionRank(agents[j])
	})

	for _, p := range agents {
		row := m.paneSidebarRow(p, " ", focusedUID, zoomUID)
		row.Sublabel = wsTitles[p.WorkspaceID]
		rows = append(rows, row)
	}

	m.sidebarRows = rows
	return rows
}

func agentAttentionRank(p appport.PaneInfo) int {
	switch {
	case p.PendingPermissions > 0:
		return 0
	case p.AgentTurnActive || strings.EqualFold(p.AgentState, "running"):
		return 1
	case strings.EqualFold(p.AgentState, "error"):
		return 2
	default:
		return 3
	}
}

func (m *WorkbenchModel) paneSidebarRow(p appport.PaneInfo, prefix, focusedUID, zoomUID string) sidebarRow {
	title := displayPaneTitle(p, m.panes[p.UID])
	state := p.AgentState
	if p.AgentTurnActive && state == "" {
		state = "running"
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
		Permissions: p.PendingPermissions,
		Zoomed:      zoomUID != "" && p.UID == zoomUID,
	}
}

func (m *WorkbenchModel) renderSidebar(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	if c == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	th := m.theme
	c.Fill(rect, ' ', th.PanelStyle())

	curY := rect.Y
	remH := rect.H

	// Row 0: Mode switcher ("Spaces" | "Agents") + right-aligned "+" new workspace button.
	m.renderSidebarHeader(c, hm, layout.Rect{X: rect.X, Y: curY, W: rect.W, H: 1})
	curY++
	remH--
	if remH <= 0 {
		m.sidebarListRect = layout.Rect{}
		return
	}

	// Row 1: subtle hairline separator.
	if remH >= 3 {
		c.DrawHLine(rect.X, curY, rect.W, '─', th.RuleStyle())
		curY++
		remH--
	}

	// Optional bottom "+ New Workspace" footer button when vertical space permits.
	showFooter := remH >= 4
	footerH := 0
	if showFooter {
		footerH = 2
	}
	listH := max(1, remH-footerH)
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

	if len(rows) == 0 {
		empty := "No workspaces"
		if m.sidebarMode == sidebarModeAgents {
			empty = "No active agents"
		}
		c.DrawTextEllipsis(rect.X+2, curY, max(1, contentW-3), empty, th.MutedStyle())
	} else {
		for vi := 0; vi < listH && m.sidebarScroll+vi < len(rows); vi++ {
			idx := m.sidebarScroll + vi
			row := rows[idx]
			rowRect := layout.Rect{X: rect.X, Y: curY + vi, W: contentW, H: 1}
			kbdSelected := m.sidebarFocused && idx == m.sidebarIdx
			hovered := m.hoverHitID != "" && m.hoverHitID == row.ID
			m.renderSidebarRow(c, hm, rowRect, row, idx, kbdSelected, hovered)
		}
	}

	if hasSB {
		m.renderSidebarScrollbar(c, layout.Rect{X: rect.X + rect.W - 1, Y: curY, W: 1, H: listH}, len(rows), m.sidebarScroll, listH)
	}

	if showFooter {
		ruleY := curY + listH
		footY := ruleY + 1
		c.DrawHLine(rect.X, ruleY, rect.W, '─', th.RuleStyle())
		kit.DrawButton(c, hm, rect.X+1, footY, max(1, rect.W-2), kit.ButtonSpec{
			ID:      "sidebar:new_ws",
			Label:   "+ New Workspace",
			Tone:    kit.ToneNeutral,
			Hovered: m.hoverHitID == "sidebar:new_ws",
			ZIndex:  6,
		}, th)
	}
}

func (m *WorkbenchModel) renderSidebarHeader(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	th := m.theme
	x := rect.X
	endX := rect.X + rect.W

	// Right-aligned "+" create workspace button (compact when narrow so "Spaces Agents +" fits untruncated).
	plusW := compactIconWidth("+")
	if rect.W >= 20 && endX-plusW-1 > x+8 {
		px := endX - plusW - 1
		m.drawCompactIconButton(c, hm, px, rect.Y, "sidebar:new_ws_top", "+", kit.ToneNeutral, false, 6)
		endX = px
	} else if endX-plusW > x+8 {
		px := endX - plusW
		m.drawCompactIconButton(c, hm, px, rect.Y, "sidebar:new_ws_top", "+", kit.ToneNeutral, false, 6)
		endX = px
	}

	x += kit.DrawButton(c, hm, x, rect.Y, endX-x, kit.ButtonSpec{
		ID:      "sidebar:mode:spaces",
		Label:   "Spaces",
		Tone:    kit.ToneNeutral,
		Hovered: m.hoverHitID == "sidebar:mode:spaces",
		Active:  m.sidebarMode == sidebarModeSpaces,
		ZIndex:  6,
	}, th)
	if x < endX {
		kit.DrawButton(c, hm, x, rect.Y, endX-x, kit.ButtonSpec{
			ID:      "sidebar:mode:agents",
			Label:   "Agents",
			Tone:    kit.ToneNeutral,
			Hovered: m.hoverHitID == "sidebar:mode:agents",
			Active:  m.sidebarMode == sidebarModeAgents,
			ZIndex:  6,
		}, th)
	}
}

func (m *WorkbenchModel) renderSidebarRow(c *render.Canvas, hm *render.HitMap, rect layout.Rect, row sidebarRow, idx int, kbdSelected, hovered bool) {
	th := m.theme
	bg := th.Surface0
	rowSt := th.BaseStyle().Foreground(th.TextSecondary)
	switch {
	case kbdSelected || row.Active:
		bg = th.SurfaceAccent
		rowSt = th.SelectionStyle()
	case hovered:
		bg = th.Surface2
		rowSt = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
	}
	c.Fill(rect, ' ', rowSt)

	x := rect.X
	endX := rect.X + rect.W
	if kbdSelected || row.Active {
		c.SetCell(x, rect.Y, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
	} else {
		c.SetCell(x, rect.Y, ' ', rowSt)
	}
	x++

	// Right-aligned live status chips.
	rightX := endX - 1
	drawRightChip := func(text string, tone kit.BadgeTone) {
		if text == "" || rightX <= x+4 {
			return
		}
		w := render.MeasureWidth(text)
		if rightX-w <= x+2 {
			return
		}
		st := tcell.StyleDefault.Foreground(kit.ToneColor(tone, th)).Background(bg).Bold(true)
		c.DrawText(rightX-w, rect.Y, w, text, st)
		rightX -= w + 1
	}

	switch row.Kind {
	case sidebarRowWorkspace:
		if row.Permissions > 0 {
			drawRightChip(fmt.Sprintf("⚠%d", row.Permissions), kit.ToneWarning)
		}
		if row.Reviews > 0 {
			drawRightChip(fmt.Sprintf("Δ%d", row.Reviews), kit.ToneInfo)
		}
		if row.Running > 0 {
			drawRightChip(fmt.Sprintf("●%d", row.Running), kit.ToneSuccess)
		}
		if row.Expandable && x+2 < rightX {
			chev := "▸"
			if row.Expanded {
				chev = "▾"
			}
			chevID := fmt.Sprintf("sidebar:toggle:%d", row.WorkspaceID)
			chevSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
			if m.hoverHitID == chevID {
				chevSt = tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
			}
			c.DrawText(x, rect.Y, 2, chev+" ", chevSt)
			if hm != nil {
				hm.Add(render.HitTarget{
					Rect:   layout.Rect{X: x, Y: rect.Y, W: 2, H: 1},
					Kind:   render.HitButton,
					ID:     chevID,
					Index:  row.WorkspaceID,
					ZIndex: 7,
				})
			}
			x += 2
		} else if x < rightX {
			x++
		}
		label := row.Label
		if row.Sublabel != "" && rightX-x > render.MeasureWidth(label)+5 {
			lw := c.DrawTextEllipsis(x, rect.Y, rightX-x, label, rowSt)
			x += lw
			if x+2 < rightX {
				c.DrawTextEllipsis(x, rect.Y, rightX-x, " · "+row.Sublabel, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
			}
		} else if x < rightX {
			c.DrawTextEllipsis(x, rect.Y, rightX-x, label, rowSt)
		}

	case sidebarRowTab:
		if row.TreePrefix != "" && x < rightX {
			x += c.DrawTextEllipsis(x, rect.Y, rightX-x, row.TreePrefix, tcell.StyleDefault.Foreground(th.BorderUnfocused).Background(bg))
		}
		if x < rightX {
			c.DrawTextEllipsis(x, rect.Y, rightX-x, row.Label, rowSt)
		}

	case sidebarRowPane:
		if row.Zoomed {
			drawRightChip("⤢", kit.ToneNeutral)
		}
		if row.Permissions > 0 {
			drawRightChip(fmt.Sprintf("⚠%d", row.Permissions), kit.ToneWarning)
		} else if strings.EqualFold(row.PaneState, "running") {
			drawRightChip("●", kit.ToneSuccess)
		}
		if row.TreePrefix != "" && x < rightX {
			x += c.DrawTextEllipsis(x, rect.Y, rightX-x, row.TreePrefix, tcell.StyleDefault.Foreground(th.BorderUnfocused).Background(bg))
		}
		icon := paneKindGlyph(row.PaneKind)
		icFG := th.TextMuted
		if kbdSelected || row.Active {
			icFG = th.TextSecondary
		}
		icSt := tcell.StyleDefault.Foreground(icFG).Background(bg)
		if x+2 < rightX {
			c.DrawText(x, rect.Y, 2, icon+" ", icSt)
			x += 2
		}
		if x < rightX {
			lw := c.DrawTextEllipsis(x, rect.Y, rightX-x, row.Label, rowSt)
			x += lw
			if row.Sublabel != "" && x+3 < rightX {
				c.DrawTextEllipsis(x, rect.Y, rightX-x, " · "+row.Sublabel, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
			}
		}
	}

	if hm != nil {
		hm.Add(render.HitTarget{
			Rect:   rect,
			Kind:   render.HitSidebarItem,
			ID:     row.ID,
			Index:  idx,
			Data:   row,
			ZIndex: 5,
		})
	}
}

func (m *WorkbenchModel) renderSidebarScrollbar(c *render.Canvas, rect layout.Rect, total, scroll, visible int) {
	if rect.H <= 0 || total <= visible {
		return
	}
	th := m.theme
	trackSt := tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0)
	thumbSt := tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface0)
	thumbH := max(1, rect.H*visible/total)
	maxOff := max(1, total-visible)
	thumbY := rect.Y + (rect.H-thumbH)*scroll/maxOff
	for y := rect.Y; y < rect.Y+rect.H; y++ {
		if y >= thumbY && y < thumbY+thumbH {
			c.SetCell(rect.X, y, '┃', thumbSt)
		} else {
			c.SetCell(rect.X, y, '│', trackSt)
		}
	}
}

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
		return m.focusPaneByUID(row.PaneUID)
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
	case "tab":
		if m.sidebarMode == sidebarModeSpaces {
			m.sidebarMode = sidebarModeAgents
		} else {
			m.sidebarMode = sidebarModeSpaces
		}
		m.sidebarIdx = 0
		m.sidebarScroll = 0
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
	case "space", "right", "l", "left", "h":
		if m.sidebarIdx >= 0 && m.sidebarIdx < len(rows) {
			row := rows[m.sidebarIdx]
			if row.Kind == sidebarRowWorkspace && row.Expandable {
				m.toggleWorkspaceExpanded(row.WorkspaceID)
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
		m.openPrompt(promptNewWorkspace)
		return nil
	case "r":
		m.sidebarFocused = false
		if m.sidebarIdx >= 0 && m.sidebarIdx < len(rows) {
			row := rows[m.sidebarIdx]
			switch row.Kind {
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
