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
