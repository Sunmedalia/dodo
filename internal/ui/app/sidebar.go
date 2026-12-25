package app

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

type sidebarRowKind uint8

const (
	sidebarRowHeader sidebarRowKind = iota
	sidebarRowWorkspace
	sidebarRowTab
	sidebarRowPane
)

type sidebarRow struct {
	Kind        sidebarRowKind
	Label       string
	Sublabel    string
	Badge       string
	BadgeTone   kit.BadgeTone
	Active      bool
	WorkspaceID int
	TabID       int
	PaneUID     string
	Running     int
	Permissions int
	Reviews     int
	PaneKind    string
	Zoomed      bool
}

func (m *WorkbenchModel) buildSidebarRows() []sidebarRow {
	rows := m.sidebarRows[:0]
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

	// Aggregate running & permission counts per workspace from Snapshot.Panes.
	runningByWS := make(map[int]int, len(m.store.Snapshot.Workspaces))
	permsByWS := make(map[int]int, len(m.store.Snapshot.Workspaces))
	for _, p := range m.store.Snapshot.Panes {
		if p.PendingPermissions > 0 {
			permsByWS[p.WorkspaceID] += p.PendingPermissions
		}
		if p.AgentTurnActive || strings.EqualFold(p.AgentState, "running") || strings.EqualFold(p.State, "running") {
			runningByWS[p.WorkspaceID]++
		}
	}

	// Section 1: Workspaces
	rows = append(rows, sidebarRow{
		Kind:  sidebarRowHeader,
		Label: fmt.Sprintf("WORKSPACES (%d)", len(m.store.Snapshot.Workspaces)),
	})
	for _, ws := range m.store.Snapshot.Workspaces {
		title := ws.Title
		if title == "" {
			title = ws.Ref
		}
		if title == "" {
			title = fmt.Sprintf("workspace-%d", ws.ID)
		}
		rows = append(rows, sidebarRow{
			Kind:        sidebarRowWorkspace,
			Label:       title,
			Sublabel:    ws.Branch,
			Active:      ws.ID == activeWSID,
			WorkspaceID: ws.ID,
			Running:     runningByWS[ws.ID],
			Permissions: permsByWS[ws.ID],
			Reviews:     ws.PendingReviews,
		})
	}

	// Section 2: Tabs under active workspace
	if activeWS != nil {
		rows = append(rows, sidebarRow{
			Kind:  sidebarRowHeader,
			Label: fmt.Sprintf("TABS (%d)", len(activeWS.Tabs)),
		})
		for i, tab := range activeWS.Tabs {
			title := tab.Title
			if title == "" {
				title = fmt.Sprintf("Tab %d", i+1)
			}
			badge := ""
			if tab.PaneCount > 1 {
				badge = fmt.Sprintf("%d", tab.PaneCount)
			}
			rows = append(rows, sidebarRow{
				Kind:        sidebarRowTab,
				Label:       fmt.Sprintf("%d %s", i+1, title),
				Badge:       badge,
				BadgeTone:   kit.ToneNeutral,
				Active:      tab.ID == activeTabID,
				WorkspaceID: activeWS.ID,
				TabID:       tab.ID,
			})
		}
	}

	// Section 3: Panes quick-jump list (active tab panes + visible floating popup)
	var activePanes []appport.PaneInfo
	if activeWS != nil {
		for _, p := range m.store.Snapshot.Panes {
			if p.Collapsed || p.WorkspaceID != activeWS.ID {
				continue
			}
			if activeTabID > 0 && p.TabID > 0 && p.TabID != activeTabID {
				continue
			}
			activePanes = append(activePanes, p)
		}
		if activeWS.Floating != nil && activeWS.Floating.Visible {
			already := false
			for _, p := range activePanes {
				if p.UID == activeWS.Floating.PaneUID {
					already = true
					break
				}
			}
			if !already {
				activePanes = append(activePanes, appport.PaneInfo{
					WorkspaceID: activeWS.ID,
					PaneID:      activeWS.Floating.PaneID,
					UID:         activeWS.Floating.PaneUID,
					Kind:        activeWS.Floating.Kind,
					Title:       activeWS.Floating.Title,
				})
			}
		}
	}
	rows = append(rows, sidebarRow{
		Kind:  sidebarRowHeader,
		Label: fmt.Sprintf("PANES (%d)", len(activePanes)),
	})
	for _, p := range activePanes {
		title := p.Title
		if title == "" {
			title = defaultTitleForKind(p.Kind)
		}
		rows = append(rows, sidebarRow{
			Kind:        sidebarRowPane,
			Label:       title,
			PaneKind:    p.Kind,
			PaneUID:     p.UID,
			Active:      p.UID == focusedUID,
			Permissions: p.PendingPermissions,
			Zoomed:      zoomUID != "" && p.UID == zoomUID,
		})
	}

	m.sidebarRows = rows
	return rows
}

func (m *WorkbenchModel) renderSidebar(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	if c == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	th := m.theme
	panelSt := th.PanelStyle()
	c.Fill(rect, ' ', panelSt)

	rows := m.buildSidebarRows()
	headerSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(th.Surface1).Bold(true)
	y := rect.Y

	for i, row := range rows {
		if y >= rect.Y+rect.H {
			break
		}
		rowRect := layout.Rect{X: rect.X, Y: y, W: rect.W, H: 1}
		switch row.Kind {
		case sidebarRowHeader:
			if i > 0 && y < rect.Y+rect.H-1 {
				c.DrawHLine(rect.X, y, rect.W, '─', tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface1))
				y++
				if y >= rect.Y+rect.H {
					break
				}
			}
			c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), row.Label, headerSt)
			y++

		case sidebarRowWorkspace:
			m.renderSidebarWorkspaceRow(c, rowRect, row)
			if hm != nil {
				hm.Add(render.HitTarget{
					Rect:   rowRect,
					Kind:   render.HitSidebarItem,
					ID:     fmt.Sprintf("sidebar:ws:%d", row.WorkspaceID),
					Index:  i,
					Data:   row,
					ZIndex: 5,
				})
			}
			y++

		case sidebarRowTab:
			m.renderSidebarTabRow(c, rowRect, row)
			if hm != nil {
				hm.Add(render.HitTarget{
					Rect:   rowRect,
					Kind:   render.HitSidebarItem,
					ID:     fmt.Sprintf("sidebar:tab:%d", row.TabID),
					Index:  i,
					Data:   row,
					ZIndex: 5,
				})
			}
			y++

		case sidebarRowPane:
			m.renderSidebarPaneRow(c, rowRect, row)
			if hm != nil {
				hm.Add(render.HitTarget{
					Rect:   rowRect,
					Kind:   render.HitSidebarItem,
					ID:     "sidebar:pane:" + row.PaneUID,
					Index:  i,
					Data:   row,
					ZIndex: 5,
				})
			}
			y++
		}
	}
}

func (m *WorkbenchModel) renderSidebarWorkspaceRow(c *render.Canvas, rect layout.Rect, row sidebarRow) {
	th := m.theme
	rowSt := th.PanelStyle().Foreground(th.TextSecondary)
	bg := th.Surface1
	if row.Active {
		rowSt = th.SelectionStyle()
		bg = th.SurfaceAccent
	}
	c.Fill(rect, ' ', rowSt)
	x := rect.X
	endX := rect.X + rect.W
	if row.Active {
		c.SetCell(x, rect.Y, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
	}
	x += 2

	// Right-aligned badges: permissions (!N), running (●N), pending reviews (±N).
	rightX := endX - 1
	drawRightPill := func(text string, tone kit.BadgeTone) {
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
	if row.Permissions > 0 {
		drawRightPill(fmt.Sprintf("!%d", row.Permissions), kit.ToneError)
	}
	if row.Reviews > 0 {
		drawRightPill(fmt.Sprintf("±%d", row.Reviews), kit.ToneInfo)
	}
	if row.Running > 0 {
		drawRightPill(fmt.Sprintf("●%d", row.Running), kit.ToneSuccess)
	}

	label := row.Label
	if row.Sublabel != "" && rightX-x > len(label)+4 {
		label = label + " (" + row.Sublabel + ")"
	}
	if rightX > x {
		c.DrawTextEllipsis(x, rect.Y, rightX-x, label, rowSt)
	}
}

func (m *WorkbenchModel) renderSidebarTabRow(c *render.Canvas, rect layout.Rect, row sidebarRow) {
	th := m.theme
	rowSt := th.PanelStyle().Foreground(th.TextSecondary)
	bg := th.Surface1
	if row.Active {
		rowSt = th.SelectionStyle()
		bg = th.SurfaceAccent
	}
	c.Fill(rect, ' ', rowSt)
	x := rect.X
	endX := rect.X + rect.W
	if row.Active {
		c.SetCell(x, rect.Y, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
	}
	x += 2
	rightX := endX - 1
	if row.Badge != "" && rightX-len(row.Badge) > x+3 {
		st := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
		c.DrawText(rightX-len(row.Badge), rect.Y, len(row.Badge), row.Badge, st)
		rightX -= len(row.Badge) + 1
	}
	if rightX > x {
		c.DrawTextEllipsis(x, rect.Y, rightX-x, row.Label, rowSt)
	}
}

func (m *WorkbenchModel) renderSidebarPaneRow(c *render.Canvas, rect layout.Rect, row sidebarRow) {
	th := m.theme
	rowSt := th.PanelStyle().Foreground(th.TextSecondary)
	bg := th.Surface1
	if row.Active {
		rowSt = th.SelectionStyle()
		bg = th.SurfaceAccent
	}
	c.Fill(rect, ' ', rowSt)
	x := rect.X
	endX := rect.X + rect.W
	if row.Active {
		c.SetCell(x, rect.Y, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
	}
	x += 2

	icon := paneKindIcon(row.PaneKind)
	iconSt := tcell.StyleDefault.Foreground(kit.ToneColor(paneKindTone(row.PaneKind), th)).Background(bg).Bold(true)
	if x+2 < endX {
		c.DrawText(x, rect.Y, 2, icon, iconSt)
		x += 2
	}

	rightX := endX - 1
	if row.Zoomed && rightX-3 > x+2 {
		c.DrawText(rightX-3, rect.Y, 3, "[Z]", tcell.StyleDefault.Foreground(th.Warning).Background(bg).Bold(true))
		rightX -= 4
	}
	if row.Permissions > 0 && rightX-2 > x+2 {
		perm := fmt.Sprintf("!%d", row.Permissions)
		c.DrawText(rightX-len(perm), rect.Y, len(perm), perm, tcell.StyleDefault.Foreground(th.Error).Background(bg).Bold(true))
		rightX -= len(perm) + 1
	}
	if rightX > x {
		c.DrawTextEllipsis(x, rect.Y, rightX-x, row.Label, rowSt)
	}
}

func paneKindIcon(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "agent":
		return "A"
	case "terminal":
		return "T"
	case "files":
		return "F"
	case "diff", "review":
		return "D"
	default:
		return "P"
	}
}

func (m *WorkbenchModel) handleSidebarClick(target render.HitTarget) runtime.Cmd {
	row, ok := target.Data.(sidebarRow)
	if !ok {
		return nil
	}
	switch row.Kind {
	case sidebarRowWorkspace:
		for _, ws := range m.store.Snapshot.Workspaces {
			if ws.ID == row.WorkspaceID {
				return m.switchToWorkspace(ws)
			}
		}
	case sidebarRowTab:
		if ws := m.store.ActiveWorkspace(); ws != nil {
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
