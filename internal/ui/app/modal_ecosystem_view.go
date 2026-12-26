package app

import (
	"fmt"
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"github.com/gdamore/tcell/v3"
)

func opsListWindowStart(sel, total, viewH int) int {
	if viewH <= 0 || total <= viewH || sel < viewH {
		return 0
	}
	start := sel - viewH + 1
	if maxStart := total - viewH; start > maxStart {
		start = maxStart
	}
	return max(0, start)
}

func (m *WorkbenchModel) renderOpsProjectsBody(c *render.Canvas, rect layout.Rect) {
	th := m.theme
	bg := th.PopupBG()
	if len(m.ops.projects) == 0 {
		c.DrawTextEllipsis(rect.X+1, rect.Y+1, max(1, rect.W-2), "No other projects registered yet.", tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		return
	}
	start := opsListWindowStart(m.ops.sel, len(m.ops.projects), rect.H)
	for row := 0; row < rect.H && start+row < len(m.ops.projects); row++ {
		idx := start + row
		p := m.ops.projects[idx]
		st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		if idx == m.ops.sel {
			st = th.SelectionStyle()
		}
		y := rect.Y + row
		c.Fill(layout.Rect{X: rect.X, Y: y, W: rect.W, H: 1}, ' ', st)
		dot := "○"
		if p.Running {
			dot = "●"
		}
		badge := ""
		if p.Active {
			badge += " [current]"
		}
		if p.PendingPermissions > 0 {
			badge += fmt.Sprintf(" ⚠%d", p.PendingPermissions)
		}
		if p.AgentErrors > 0 {
			badge += fmt.Sprintf(" ✗%d", p.AgentErrors)
		}
		if p.UnreadDone > 0 {
			badge += fmt.Sprintf(" ✓%d", p.UnreadDone)
		}
		if active := p.ActiveAgents + p.RunningLanes; active > 0 {
			badge += fmt.Sprintf(" ◐%d", active)
		}
		if p.PendingReviews > 0 {
			badge += fmt.Sprintf(" Δ%d", p.PendingReviews)
		}
		line := fmt.Sprintf("%s %s%s  %s", dot, nonEmptyStr(p.Name, p.Root), badge, p.Root)
		c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), line, st)
	}
}

func (m *WorkbenchModel) renderOpsWorktreesBody(c *render.Canvas, rect layout.Rect) {
	th := m.theme
	bg := th.PopupBG()
	if len(m.ops.worktrees) == 0 {
		c.DrawTextEllipsis(rect.X+1, rect.Y+1, max(1, rect.W-2), "No Git worktrees found. Press 'n' to create one.", tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		return
	}
	row := 0
	wtViewH := rect.H
	if len(m.ops.wtPorts) > 0 && rect.H > 5 {
		wtViewH = max(2, rect.H-min(len(m.ops.wtPorts)+2, rect.H/2))
	}
	start := opsListWindowStart(m.ops.sel, len(m.ops.worktrees), wtViewH)
	for i := start; i < len(m.ops.worktrees) && row < wtViewH; i++ {
		wt := m.ops.worktrees[i]
		st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		if i == m.ops.sel {
			st = th.SelectionStyle()
		}
		y := rect.Y + row
		c.Fill(layout.Rect{X: rect.X, Y: y, W: rect.W, H: 1}, ' ', st)
		flags := ""
		if wt.IsMain {
			flags += " [main]"
		}
		if wt.WorkspaceID > 0 {
			flags += fmt.Sprintf(" [w%d]", wt.WorkspaceID)
		}
		line := fmt.Sprintf("⎇ %-20s%s  %s", nonEmptyStr(wt.Branch, "(detached)"), flags, wt.Path)
		c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), line, st)
		row++
	}
	if len(m.ops.wtPorts) > 0 && row+2 < rect.H {
		row++
		c.DrawTextEllipsis(rect.X+1, rect.Y+row, max(1, rect.W-2), "Listening Ports:", tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
		row++
		for _, pt := range m.ops.wtPorts {
			if row >= rect.H {
				break
			}
			line := fmt.Sprintf("  :%d  %s  %s", pt.Port, pt.Process, pt.URL)
			c.DrawTextEllipsis(rect.X+1, rect.Y+row, max(1, rect.W-2), line, tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg))
			row++
		}
	}
}

func (m *WorkbenchModel) renderOpsTodosBody(c *render.Canvas, rect layout.Rect) {
	th := m.theme
	bg := th.PopupBG()
	if len(m.ops.todos) == 0 {
		c.DrawTextEllipsis(rect.X+1, rect.Y+1, max(1, rect.W-2), "All clear — no pending approvals, reviews, or open tasks.", tcell.StyleDefault.Foreground(th.Success).Background(bg))
		return
	}
	start := opsListWindowStart(m.ops.sel, len(m.ops.todos), rect.H)
	for row := 0; row < rect.H && start+row < len(m.ops.todos); row++ {
		idx := start + row
		td := m.ops.todos[idx]
		st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		if idx == m.ops.sel {
			st = th.SelectionStyle()
		}
		y := rect.Y + row
		c.Fill(layout.Rect{X: rect.X, Y: y, W: rect.W, H: 1}, ' ', st)
		line := fmt.Sprintf("[%-8s] %s", td.Category, td.Title)
		if td.Detail != "" {
			line += " · " + td.Detail
		}
		c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), line, st)
	}
}

func (m *WorkbenchModel) renderOpsToastsBody(c *render.Canvas, rect layout.Rect) {
	th := m.theme
	bg := th.PopupBG()
	y := rect.Y
	h := rect.H
	if (m.ops.toastFiltering || m.ops.toastFilter != "") && h >= 2 {
		bar := "/ " + m.ops.toastFilter
		if m.ops.toastFiltering {
			bar += "▏"
		}
		c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), bar, tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
		y++
		h--
	}
	recs := m.filteredToastRecords()
	if len(recs) == 0 {
		msg := "No notifications recorded in this session."
		if m.ops.toastFilter != "" {
			msg = fmt.Sprintf("No notifications matching %q.", m.ops.toastFilter)
		}
		c.DrawTextEllipsis(rect.X+1, y+1, max(1, rect.W-2), msg, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		return
	}
	if m.ops.sel >= len(recs) {
		m.ops.sel = len(recs) - 1
	}
	if m.ops.sel < 0 {
		m.ops.sel = 0
	}
	start := opsListWindowStart(m.ops.sel, len(recs), h)
	for row := 0; row < h && start+row < len(recs); row++ {
		idx := start + row
		r := recs[idx]
		st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		if idx == m.ops.sel {
			st = th.SelectionStyle()
		}
		ry := y + row
		c.Fill(layout.Rect{X: rect.X, Y: ry, W: rect.W, H: 1}, ' ', st)
		lvlTag := strings.ToUpper(toastLevelLabel(r.Level))
		line := fmt.Sprintf("[%s] [%-4s] %s", r.At.Format("15:04:05"), lvlTag, r.Message)
		if r.Title != "" && r.Message != "" {
			line = fmt.Sprintf("[%s] [%-4s] %s: %s", r.At.Format("15:04:05"), lvlTag, r.Title, r.Message)
		} else if r.Title != "" {
			line = fmt.Sprintf("[%s] [%-4s] %s", r.At.Format("15:04:05"), lvlTag, r.Title)
		}
		c.DrawTextEllipsis(rect.X+1, ry, max(1, rect.W-2), line, st)
	}
}
