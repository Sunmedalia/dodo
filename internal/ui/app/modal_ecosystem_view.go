package app

import (
	"fmt"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"github.com/gdamore/tcell/v3"
)

func (m *WorkbenchModel) renderOpsProjectsBody(c *render.Canvas, rect layout.Rect) {
	th := m.theme
	bg := th.PopupBG()
	if len(m.ops.projects) == 0 {
		c.DrawTextEllipsis(rect.X+1, rect.Y+1, max(1, rect.W-2), "No other projects registered yet.", tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		return
	}
	for row := 0; row < rect.H && row < len(m.ops.projects); row++ {
		p := m.ops.projects[row]
		st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		if row == m.ops.sel {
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
	for i, wt := range m.ops.worktrees {
		if row >= rect.H {
			break
		}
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
	for row := 0; row < rect.H && row < len(m.ops.todos); row++ {
		td := m.ops.todos[row]
		st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		if row == m.ops.sel {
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
	if len(m.ops.toastLog) == 0 {
		m.renderOpsLinesBody(c, rect, []string{"No notifications recorded in this session."})
		return
	}
	lines := make([]string, 0, len(m.ops.toastLog))
	for i := len(m.ops.toastLog) - 1; i >= 0; i-- {
		r := m.ops.toastLog[i]
		lines = append(lines, fmt.Sprintf("[%s] %s: %s", r.At.Format("15:04:05"), r.Title, r.Message))
	}
	m.renderOpsLinesBody(c, rect, lines)
}
