package app

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"github.com/gdamore/tcell/v3"
)

func shortenHomePath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		return p
	}
	cleanHome := filepath.Clean(home)
	cleanP := filepath.Clean(p)
	if cleanP == cleanHome {
		return "~"
	}
	if rel, err := filepath.Rel(cleanHome, cleanP); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
		return "~/" + filepath.ToSlash(rel)
	}
	return p
}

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
	hRule := '─'
	if m.opts.ASCII {
		hRule = '-'
	}

	// Compact filter bar at top of modal.
	if h >= 3 {
		filterRect := layout.Rect{X: rect.X, Y: y, W: rect.W, H: 1}
		fBG := bg
		if m.ops.projFiltering || m.ops.projFilter != "" {
			fBG = th.Surface2
		}
		c.Fill(filterRect, ' ', tcell.StyleDefault.Foreground(th.TextPrimary).Background(fBG))
		if m.ops.projFiltering || m.ops.projFilter != "" {
			bar := "/ " + m.ops.projFilter
			if m.ops.projFiltering {
				bar += m.asciiGlyph("▏", "|")
			}
			c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), bar, tcell.StyleDefault.Foreground(th.Accent).Background(fBG).Bold(true))
		} else {
			c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), "/ Filter projects…", tcell.StyleDefault.Foreground(th.TextMuted).Background(fBG))
		}
		y++
		h--
		c.DrawHLine(rect.X, y, rect.W, hRule, th.RuleStyle().Background(bg))
		y++
		h--
	}

	rows := m.opsProjectRows()
	if len(rows) == 0 {
		msg := "No other projects registered yet."
		if m.ops.projFilter != "" {
			msg = fmt.Sprintf("No projects matching %q.", m.ops.projFilter)
		}
		c.DrawTextEllipsis(rect.X+2, y+1, max(1, rect.W-3), msg, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		return
	}
	if m.ops.sel >= len(rows) {
		m.ops.sel = len(rows) - 1
	}
	if m.ops.sel < 0 {
		m.ops.sel = 0
	}

	hasActionSep := len(rows) >= 2 && rows[len(rows)-1].isOpenAction && h >= 3
	listH := h
	if hasActionSep {
		listH = max(1, h-1)
	}
	start := opsListWindowStart(m.ops.sel, len(rows), listH)
	selGlyph := '▎'
	if m.opts.ASCII {
		selGlyph = '|'
	}

	curY := y
	endY := y + h
	for i := start; i < len(rows) && curY < endY; i++ {
		pr := rows[i]
		if pr.isOpenAction && hasActionSep && curY > y && curY+1 < endY {
			c.DrawHLine(rect.X, curY, rect.W, hRule, th.RuleStyle().Background(bg))
			curY++
		}
		sel := i == m.ops.sel
		rowBG := bg
		if sel {
			rowBG = th.SurfaceAccent
		}
		rowRect := layout.Rect{X: rect.X, Y: curY, W: rect.W, H: 1}
		c.Fill(rowRect, ' ', tcell.StyleDefault.Foreground(th.TextPrimary).Background(rowBG))
		m.addOpsRowHit(hm, rowRect, i)

		if sel {
			c.SetCell(rect.X, curY, selGlyph, tcell.StyleDefault.Foreground(th.Accent).Background(rowBG).Bold(true))
		}

		x := rect.X + 2
		rightX := rect.X + rect.W - 1
		if pr.isOpenAction {
			hint := "o"
			if rightX-len(hint)-2 > x+8 {
				c.DrawText(rightX-len(hint), curY, len(hint), hint, tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG))
				rightX -= len(hint) + 2
			}
			actSt := tcell.StyleDefault.Foreground(th.Accent).Background(rowBG)
			if sel {
				actSt = actSt.Bold(true)
			}
			c.DrawTextEllipsis(x, curY, max(1, rightX-x), pr.displayName, actSt)
			curY++
			continue
		}

		p := pr.entry
		// Right-aligned live attention chips in semantic colors.
		drawChip := func(text string, tone kit.BadgeTone) {
			if text == "" {
				return
			}
			w := render.MeasureWidth(text)
			if rightX-w <= x+6 {
				return
			}
			st := tcell.StyleDefault.Foreground(kit.ToneColor(tone, th)).Background(rowBG).Bold(true)
			c.DrawText(rightX-w, curY, w, text, st)
			rightX -= w + 1
		}
		if p.PendingPermissions > 0 {
			drawChip(fmt.Sprintf("%s%d", m.asciiGlyph("⚠", "!"), p.PendingPermissions), kit.ToneWarning)
		}
		if p.AgentErrors > 0 {
			drawChip(fmt.Sprintf("%s%d", m.asciiGlyph("✗", "x"), p.AgentErrors), kit.ToneError)
		}
		if p.UnreadDone > 0 {
			drawChip(fmt.Sprintf("%s%d", m.asciiGlyph("✓", "+"), p.UnreadDone), kit.ToneSuccess)
		}
		if active := p.ActiveAgents + p.RunningLanes; active > 0 {
			drawChip(fmt.Sprintf("%s%d", m.asciiGlyph("◐", "~"), active), kit.ToneInfo)
		}
		if p.PendingReviews > 0 {
			drawChip(fmt.Sprintf("%s%d", m.asciiGlyph("Δ", "D"), p.PendingReviews), kit.ToneInfo)
		}

		// Status dot (green when running, muted when recent/stopped).
		dot := m.asciiGlyph("○", "o")
		dotFG := th.TextMuted
		if p.Running {
			dot = m.asciiGlyph("●", "*")
			dotFG = th.Success
		}
		if x+2 < rightX {
			c.DrawText(x, curY, 2, dot+" ", tcell.StyleDefault.Foreground(dotFG).Background(rowBG))
			x += 2
		}

		// Project name in primary bold ink.
		name := nonEmptyStr(pr.displayName, p.Root)
		nameSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(rowBG).Bold(p.Active || sel)
		if !p.Running && !sel {
			nameSt = tcell.StyleDefault.Foreground(th.TextSecondary).Background(rowBG)
		}
		if x < rightX {
			lw := c.DrawTextEllipsis(x, curY, rightX-x, name, nameSt)
			x += lw
		}

		// Subtle "current" badge for active project.
		if p.Active && x+9 < rightX {
			tag := " current"
			tw := c.DrawText(x, curY, rightX-x, tag, tcell.StyleDefault.Foreground(th.Accent).Background(rowBG))
			x += tw
		}

		// Shortened path in muted ink.
		if p.Root != "" && x+4 < rightX {
			shortPath := shortenHomePath(p.Root)
			c.DrawTextEllipsis(x+2, curY, rightX-(x+2), shortPath, tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG))
		}
		curY++
	}

	// Quiet helper tip when only one project is known and space permits.
	if len(m.ops.projects) <= 1 && m.ops.projFilter == "" && curY+1 < endY {
		c.DrawTextEllipsis(rect.X+2, curY+1, max(1, rect.W-3), "Tip: run `dodo` in any folder to auto-register it, or press o to open one.", tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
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
