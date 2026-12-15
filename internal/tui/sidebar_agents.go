package tui

import (
	"dodo/internal/core"
	"fmt"
)

func (a *App) setSidebarAgents(agents bool) {
	if a.sidebarAgents == agents {
		return
	}
	a.sidebarAgents = agents
	a.sidebarAnchor = sidebarSelection{}
	a.sidebarIdx = 0
	a.selectCurrentSidebarEntry()
}

func (a *App) drawSidebarTabs(r core.Rect) {
	for i, label := range []string{"Spaces", "Agents"} {
		left, right := r.X+i*r.W/2, r.X+(i+1)*r.W/2
		tab := core.Rect{X: left, Y: r.Y, W: right - left, H: 1}
		agents := i == 1
		st := a.styles.Surface.Foreground(a.palette.Muted)
		if agents == a.sidebarAgents {
			st = a.styles.Raised.Foreground(a.palette.Accent).Bold(true)
			if a.palette.NoColor {
				st = a.styles.AccentPill
			}
		}
		a.fill(tab, st)
		if tab.W < len(label) {
			label = label[:1]
		}
		a.put(left+(tab.W-len(label))/2, tab.Y, len(label), label, st)
		a.registerClick(tab, func() { a.setSidebarAgents(agents) })
	}
}

func (a *App) drawAgentRow(r core.Rect, e sidebarEntry, idx int, focused bool) {
	current := e.ws.Active && e.tab.Active && e.pane.Active
	st := a.styles.Surface.Foreground(a.palette.FG)
	if current {
		st = a.styles.Raised.Foreground(a.palette.FG).Bold(true)
	}
	if focused && idx == a.sidebarIdx {
		st = a.styles.Selection.Bold(true)
	}
	a.fill(r, st)
	if current {
		mark := a.glyphs().focusV
		if a.ascii {
			mark = ">"
		}
		a.put(r.X, r.Y, 1, mark, st.Foreground(a.palette.Accent))
	}
	glyph, badge := a.paneStatusBadge(e.pane.State, st)
	if glyph == "" {
		glyph = "?"
		badge = st.Foreground(a.palette.Muted)
	}
	a.put(r.X+1, r.Y, 2, glyph, badge)
	x, w := r.X+4, r.W-5
	label := agentPaneLabel(e.pane)
	status, _ := agentStateLabel(e.pane.State)
	if e.pane.State == "running" && e.pane.Tool != "" {
		status = e.pane.Tool
	}
	detailW := w
	sw := displayWidth(status)
	if sw+1+displayWidth(label) <= w {
		a.put(x+w-sw, r.Y, sw, status, badge.Bold(false))
		w -= sw + 1
	} else if r.H > 1 && sw+6 <= w && (e.pane.State == "permission" || e.pane.State == "error") {
		a.put(x+w-sw, r.Y+1, sw, status, badge.Bold(false))
		detailW -= sw + 1
	}
	a.put(x, r.Y, w, a.fit(label, w), st)
	if r.H > 1 {
		detail := e.ws.Title
		if len(e.ws.Tabs) > 1 {
			detail = fmt.Sprintf("%d · %s", e.tab.Index, detail)
		}
		if e.pane.Hidden {
			detail = "hidden · " + detail
		}
		a.put(x, r.Y+1, detailW, a.fit(a.cleanASCII(detail), detailW), st.Bold(false).Foreground(a.palette.Muted))
	}
	a.registerClick(r, func() { a.sidebarIdx = idx; a.focusAgentPane(e.paneID) })
	a.registerRightClick(r, func() { a.openPaneContextMenu(r, e.wsID, e.tabID, e.paneID, e.pane.Hidden) })
}
