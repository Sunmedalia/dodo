package app

import (
	"fmt"

	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"

	"github.com/gdamore/tcell/v3"
)

func (m *WorkbenchModel) renderGroupSidebarList(
	c *render.Canvas,
	hm *render.HitMap,
	rect layout.Rect,
	rows []sidebarRow,
	curY, listH, contentW int,
) (visibleRows int, hasSB bool) {
	visibleRows, hasSB = m.renderGroupSidebarListInto(c, hm, rect, rows, curY, listH, contentW, &m.sidebarScroll, m.sidebarFocused)
	if hasSB {
		contentW = max(1, rect.W-1)
	}
	m.sidebarListRect = layout.Rect{X: rect.X, Y: curY, W: contentW, H: listH}
	return visibleRows, hasSB
}

func (m *WorkbenchModel) renderGroupSidebarListInto(
	c *render.Canvas,
	hm *render.HitMap,
	rect layout.Rect,
	rows []sidebarRow,
	curY, listH, contentW int,
	scroll *int,
	kbdActive bool,
) (visibleRows int, hasSB bool) {
	rowH := 2
	if listH < 2 {
		rowH = 1
	}
	visibleRows = max(1, listH/rowH)
	hasSB = len(rows) > visibleRows && rect.W >= 12
	if hasSB {
		contentW = max(1, rect.W-1)
	}

	maxScroll := max(0, len(rows)-visibleRows)
	if *scroll > maxScroll {
		*scroll = maxScroll
	}
	if *scroll < 0 {
		*scroll = 0
	}

	for vi := 0; vi < visibleRows && *scroll+vi < len(rows); vi++ {
		idx := *scroll + vi
		row := rows[idx]
		y := curY + vi*rowH
		if y >= curY+listH {
			break
		}
		h := min(rowH, curY+listH-y)
		rowRect := layout.Rect{X: rect.X, Y: y, W: contentW, H: h}
		kbdSelected := kbdActive && idx == m.sidebarIdx
		hovered := m.isSidebarRowHovered(row)
		m.renderGroupSidebarRow(c, hm, rowRect, row, idx, kbdSelected, hovered)
	}
	return visibleRows, hasSB
}

func (m *WorkbenchModel) renderGroupSidebarRow(
	c *render.Canvas,
	hm *render.HitMap,
	rect layout.Rect,
	row sidebarRow,
	idx int,
	kbdSelected, hovered bool,
) {
	th := m.theme
	bg := th.Surface0
	rowSt := th.BaseStyle().Foreground(th.TextPrimary)
	if row.Hidden {
		rowSt = tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
	}
	switch {
	case kbdSelected || row.Active:
		bg = th.SurfaceAccent
		rowSt = th.SelectionStyle()
	case hovered:
		bg = th.Surface2
		rowSt = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
	}
	c.Fill(rect, ' ', rowSt)

	// Left selection bar across both lines (ASCII-aware).
	selGlyph := '▎'
	if m.opts.ASCII {
		selGlyph = '|'
	}
	for y := rect.Y; y < rect.Y+rect.H; y++ {
		if kbdSelected || row.Active {
			c.SetCell(rect.X, y, selGlyph, tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
		} else {
			c.SetCell(rect.X, y, ' ', rowSt)
		}
	}

	x := rect.X + 3
	rightX := rect.X + rect.W - 1
	drawChip := func(text string, tone kit.BadgeTone) {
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

	switch {
	case row.Permissions > 0:
		lbl := m.asciiGlyph("⚠", "!")
		if row.Permissions > 1 {
			lbl = fmt.Sprintf("%s%d", lbl, row.Permissions)
		}
		drawChip(lbl, kit.ToneWarning)
	case row.HasError:
		drawChip(m.asciiGlyph("✗", "x"), kit.ToneError)
	case row.Running > 0:
		drawChip(fmt.Sprintf("%s%d", m.asciiGlyph("●", "*"), row.Running), kit.ToneInfo)
	case row.Hidden:
		drawChip("arch", kit.ToneNeutral)
	}
	if x < rightX {
		c.DrawTextEllipsis(x, rect.Y, rightX-x, row.Label, rowSt.Bold(!row.Hidden))
	}
	if rect.H >= 2 && row.Sublabel != "" && rect.W > 5 {
		subSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
		if row.Permissions > 0 {
			subSt = tcell.StyleDefault.Foreground(th.Warning).Background(bg)
		}
		c.DrawTextEllipsis(rect.X+3, rect.Y+1, max(1, rect.W-4), row.Sublabel, subSt)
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

// Sidebar interaction handlers (scrollSidebar, handleSidebarClick, handleSidebarKey)
// live in sidebar_input.go.
