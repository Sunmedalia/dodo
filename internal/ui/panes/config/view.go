package config

import (
	"fmt"
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// View renders the Settings/Config pane (toolbar, optional search/notice bars,
// section navigation rail, interactive settings list, and edit modal).
func (m *Model) View(canvas *render.Canvas, hits *render.HitMap, ctx pane.Context) {
	if m == nil || canvas == nil {
		return
	}
	bounds := canvas.Bounds()
	if bounds.W <= 0 || bounds.H <= 0 {
		return
	}
	m.lastWidth = bounds.W
	m.lastHeight = bounds.H

	th := ctx.Theme
	if th.Name == "" {
		th = theme.DarkTheme()
	}

	m.hits.Clear()
	defer func() {
		if hits == nil {
			return
		}
		for _, t := range m.hits.Targets() {
			hits.Add(t)
		}
	}()

	canvas.Fill(bounds, ' ', th.BaseStyle())

	y := bounds.Y
	remH := bounds.H

	m.renderHeader(canvas, layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: 1}, th, ctx)
	y++
	remH--
	if remH <= 0 {
		return
	}
	if remH >= 4 {
		canvas.DrawHLine(bounds.X, y, bounds.W, '─', th.RuleStyle())
		y++
		remH--
	}

	if (m.searchEdit || m.searchQuery != "") && remH >= 2 {
		m.renderSearchBar(canvas, layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: 1}, th, ctx.Focused)
		y++
		remH--
	}
	if m.snap.ConfigWatchError != "" && remH >= 2 {
		bg := th.PopupBG()
		canvas.Fill(layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: 1}, ' ', tcell.StyleDefault.Background(bg))
		kit.DrawStatusChip(canvas, bounds.X+1, y, max(1, bounds.W-2), "⚠", "Config error: "+m.snap.ConfigWatchError, kit.ToneError, th)
		y++
		remH--
	}
	if m.noticeText != "" && remH >= 2 {
		bg := th.PopupBG()
		canvas.Fill(layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: 1}, ' ', tcell.StyleDefault.Background(bg))
		kit.DrawStatusChip(canvas, bounds.X+1, y, max(1, bounds.W-2), "●", m.noticeText, m.noticeTone, th)
		y++
		remH--
	}

	body := layout.Rect{X: bounds.X, Y: y, W: bounds.W, H: remH}
	if body.W >= responsiveSplitMin {
		railW := 18
		railRect := layout.Rect{X: body.X, Y: body.Y, W: railW, H: body.H}
		divX := body.X + railW
		listRect := layout.Rect{X: divX + 1, Y: body.Y, W: body.W - railW - 1, H: body.H}
		m.renderSectionRail(canvas, railRect, th, ctx)
		canvas.DrawVLine(divX, body.Y, body.H, '│', th.DividerStyle(false))
		m.renderRows(canvas, listRect, th, ctx)
	} else {
		m.renderRows(canvas, body, th, ctx)
	}

	if m.editForm != nil {
		m.editForm.Render(canvas, m.hits, th)
	}
	if m.confirmModal != nil {
		m.confirmModal.Render(canvas, m.hits, th)
	}
}

func (m *Model) renderHeader(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	lx := rect.X + 1
	rx := rect.X + rect.W - 1
	if rx <= lx {
		return
	}

	rx = m.drawBtn(c, rx, lx, rect.Y, "r:Reload", kit.ToneInfo, false, m.btnID("reload"), th, ctx)
	modLbl := fmt.Sprintf("m:Modified (%d)", m.modifiedCount())
	rx = m.drawBtn(c, rx-1, lx, rect.Y, modLbl, kit.ToneWarning, m.modifiedOnly, m.btnID("modified"), th, ctx)

	title := "Settings"
	if m.loading && !m.hasLoaded {
		title = "Settings · loading…"
	} else if m.snap.ConfigPath != "" {
		title = "Settings · " + m.snap.ConfigPath
	}
	if rx-lx > 4 {
		c.DrawTextEllipsis(lx, rect.Y, rx-lx-1, title, th.PanelStyle().Bold(true))
	}
}

func (m *Model) renderSearchBar(c *render.Canvas, rect layout.Rect, th theme.Theme, focused bool) {
	bg := th.PopupBG()
	st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	c.Fill(rect, ' ', st)
	x := rect.X + 1
	endX := rect.X + rect.W - 1
	if endX <= x {
		return
	}
	x += kit.DrawStatusChip(c, x, rect.Y, endX-x, "/", "FILTER", kit.ToneAccent, th) + 1
	val := m.searchQuery
	if m.searchEdit {
		val = string(m.searchRunes)
	}
	avail := endX - x
	if avail <= 0 {
		return
	}
	if val == "" {
		c.DrawTextEllipsis(x, rect.Y, avail, "Search all settings…", st.Foreground(th.TextMuted))
		if m.searchEdit && focused {
			c.SetIMEAnchor(x, rect.Y)
		}
		return
	}
	c.DrawTextEllipsis(x, rect.Y, avail, val, st)
	if m.searchEdit && focused {
		curCol := render.MeasureWidth(string(m.searchRunes[:m.searchCursor]))
		c.SetIMEAnchor(x+min(curCol, avail-1), rect.Y)
	}
}

func (m *Model) renderSectionRail(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.PanelStyle())
	for i, sec := range sections {
		ry := rect.Y + i
		if ry >= rect.Y+rect.H {
			break
		}
		rowRect := layout.Rect{X: rect.X, Y: ry, W: rect.W, H: 1}
		active := m.section == sec.kind && m.searchQuery == ""
		hovered := ctx.HasHover && rowRect.Contains(ctx.HoverX, ctx.HoverY)
		st := th.PanelStyle()
		bg := th.Surface0
		if active {
			st = th.SelectionStyle().Bold(true)
			bg = th.SurfaceAccent
		} else if hovered {
			st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
			bg = th.Surface2
		}
		c.Fill(rowRect, ' ', st)
		if active {
			c.SetCell(rect.X, ry, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
		}
		label := fmt.Sprintf("%d %s", i+1, sec.label)
		c.DrawTextEllipsis(rect.X+2, ry, max(1, rect.W-3), label, st)
		m.hits.Add(render.HitTarget{
			Rect: rowRect,
			Kind: render.HitButton,
			ID:   fmt.Sprintf("%s:sec:%d", m.paneUID, sec.kind),
			Data: sec.kind,
		})
	}
}

func (m *Model) renderRows(c *render.Canvas, rect layout.Rect, th theme.Theme, ctx pane.Context) {
	c.Fill(rect, ' ', th.BaseStyle())
	if len(m.rows) == 0 {
		msg := "No settings match filter"
		if m.loading && !m.hasLoaded {
			msg = "Loading configuration…"
		}
		c.DrawTextEllipsis(rect.X+2, rect.Y+1, max(1, rect.W-4), msg, th.MutedStyle())
		return
	}
	m.list.Render(c, m.hits, rect, th, func(rc *render.Canvas, itemRect layout.Rect, idx int, selected bool) {
		if idx < 0 || idx >= len(m.rows) {
			return
		}
		hovered := ctx.HasHover && itemRect.Contains(ctx.HoverX, ctx.HoverY)
		m.renderSettingRow(rc, itemRect, m.rows[idx], selected && !m.focusSection, hovered, th)
	})
}

func (m *Model) renderSettingRow(c *render.Canvas, rect layout.Rect, row settingRow, selected, hovered bool, th theme.Theme) {
	bg := th.Surface0
	st := th.BaseStyle()
	if selected {
		bg = th.SurfaceAccent
		st = th.SelectionStyle()
	} else if hovered {
		bg = th.Surface2
		st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2)
	}
	c.Fill(rect, ' ', st)

	x := rect.X
	endX := rect.X + rect.W
	if selected {
		c.SetCell(x, rect.Y, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true))
	}
	x += 2

	// Right-aligned value chip/text + optional provenance/source badge.
	if val := strings.TrimSpace(row.value); val != "" && endX-x > render.MeasureWidth(val)+8 {
		vw := render.MeasureWidth(val)
		vx := endX - vw - 1
		valSt := tcell.StyleDefault.Foreground(th.Accent).Background(bg)
		switch row.kind {
		case rowBool:
			if row.boolVal {
				valSt = tcell.StyleDefault.Foreground(th.Success).Background(bg).Bold(true)
			} else {
				valSt = tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
			}
		case rowTheme:
			if row.boolVal {
				valSt = tcell.StyleDefault.Foreground(th.Success).Background(bg).Bold(true)
			}
		case rowReadOnly:
			valSt = tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg)
		}
		c.DrawText(vx, rect.Y, vw, val, valSt)
		endX = vx - 2
	}
	if b := strings.TrimSpace(row.badge); b != "" && endX-x > render.MeasureWidth(b)+10 {
		bw := render.MeasureWidth(b)
		bx := endX - bw
		c.DrawText(bx, rect.Y, bw, b, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		endX = bx - 2
	}

	if x >= endX {
		return
	}
	lblSt := st.Bold(row.modified || selected)
	used := c.DrawTextEllipsis(x, rect.Y, endX-x, row.label, lblSt)
	x += used
	if row.description != "" && endX-x > 6 {
		x += 2
		c.DrawTextEllipsis(x, rect.Y, endX-x, row.description, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
	}
}

func (m *Model) drawBtn(c *render.Canvas, rightEdge, minX, y int, label string, tone kit.BadgeTone, active bool, id string, th theme.Theme, ctx pane.Context) int {
	w := kit.MeasureButton(label)
	if w <= 0 || rightEdge-w < minX {
		return rightEdge
	}
	x := rightEdge - w
	btnRect := layout.Rect{X: x, Y: y, W: w, H: 1}
	hovered := ctx.HasHover && btnRect.Contains(ctx.HoverX, ctx.HoverY)
	kit.DrawButton(c, m.hits, x, y, w, kit.ButtonSpec{
		ID:      id,
		Label:   label,
		Tone:    tone,
		Hovered: hovered,
		Active:  active,
	}, th)
	return x
}
