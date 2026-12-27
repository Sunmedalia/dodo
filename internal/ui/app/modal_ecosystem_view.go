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

func (m *WorkbenchModel) renderOpsProjectsBody(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	th := m.theme
	bg := th.PopupBG()
	y := rect.Y
	h := rect.H
	if (m.ops.projFiltering || m.ops.projFilter != "") && h >= 2 {
		bar := "/ " + m.ops.projFilter
		if m.ops.projFiltering {
			bar += "▏"
		}
		c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), bar, tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
		y++
		h--
	}
	rows := m.opsProjectRows()
	if len(rows) == 0 {
		msg := "No other projects registered yet."
		if m.ops.projFilter != "" {
			msg = fmt.Sprintf("No projects matching %q.", m.ops.projFilter)
		}
		c.DrawTextEllipsis(rect.X+1, y+1, max(1, rect.W-2), msg, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		return
	}
	if m.ops.sel >= len(rows) {
		m.ops.sel = len(rows) - 1
	}
	if m.ops.sel < 0 {
		m.ops.sel = 0
	}
	start := opsListWindowStart(m.ops.sel, len(rows), h)
	for row := 0; row < h && start+row < len(rows); row++ {
		idx := start + row
		pr := rows[idx]
		st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		if idx == m.ops.sel {
			st = th.SelectionStyle()
		}
		ry := y + row
		rowRect := layout.Rect{X: rect.X, Y: ry, W: rect.W, H: 1}
		c.Fill(rowRect, ' ', st)
		m.addOpsRowHit(hm, rowRect, idx)
		if pr.isOpenAction {
			c.DrawTextEllipsis(rect.X+1, ry, max(1, rect.W-2), pr.displayName, st.Bold(true))
			continue
		}
		p := pr.entry
		dot := m.asciiGlyph("○", "o")
		if p.Running {
			dot = m.asciiGlyph("●", "*")
		}
		badge := ""
		if p.Active {
			badge += " [current]"
		}
		if p.PendingPermissions > 0 {
			badge += fmt.Sprintf(" %s%d", m.asciiGlyph("⚠", "!"), p.PendingPermissions)
		}
		if p.AgentErrors > 0 {
			badge += fmt.Sprintf(" %s%d", m.asciiGlyph("✗", "x"), p.AgentErrors)
		}
		if p.UnreadDone > 0 {
			badge += fmt.Sprintf(" %s%d", m.asciiGlyph("✓", "+"), p.UnreadDone)
		}
		if active := p.ActiveAgents + p.RunningLanes; active > 0 {
			badge += fmt.Sprintf(" %s%d", m.asciiGlyph("◐", "~"), active)
		}
		if p.PendingReviews > 0 {
			badge += fmt.Sprintf(" %s%d", m.asciiGlyph("Δ", "D"), p.PendingReviews)
		}
		line := fmt.Sprintf("%s %s%s  %s", dot, nonEmptyStr(pr.displayName, p.Root), badge, p.Root)
		c.DrawTextEllipsis(rect.X+1, ry, max(1, rect.W-2), line, st)
	}
}

func (m *WorkbenchModel) renderOpsToastsBody(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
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
		rowRect := layout.Rect{X: rect.X, Y: ry, W: rect.W, H: 1}
		c.Fill(rowRect, ' ', st)
		m.addOpsRowHit(hm, rowRect, idx)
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
