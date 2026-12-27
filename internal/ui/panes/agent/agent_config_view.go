package agent

import (
	"fmt"
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/inputbuf"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

const (
	agentCfgRailBreakW = 80
	agentCfgRailW      = 20
)

func (m *Model) renderAgentConfigOverlay(canvas *render.Canvas, hits *render.HitMap, th theme.Theme) {
	if !m.cfgOverlay.open || m.cfgOverlay.modal == nil {
		return
	}
	m.cfgOverlay.modal.Title = "Agent Configuration"
	m.cfgOverlay.modal.FooterHints = m.agentCfgFooterHints()

	bodyZ := m.cfgOverlay.modal.BodyZIndex()
	parentHits := hits
	if m.cfgOverlay.confirm != nil {
		parentHits = nil
	}

	m.cfgOverlay.modal.Render(canvas, parentHits, th, func(body *render.Canvas, hm *render.HitMap, rect layout.Rect) {
		if rect.W <= 0 || rect.H <= 0 {
			return
		}
		switch {
		case m.cfgOverlay.remote != nil:
			m.renderRemoteModelPickerInRect(body, hm, rect, bodyZ, th)
		case m.cfgOverlay.form != nil:
			m.renderAgentCfgFormInRect(body, hm, rect, bodyZ, th)
		case m.cfgOverlay.presetPicker != nil:
			m.renderAgentCfgPresetInRect(body, hm, rect, bodyZ, th)
		case m.cfgOverlay.mcpSecrets != nil:
			m.renderMCPSecretsInRect(body, hm, rect, bodyZ, th)
		case m.cfgOverlay.mcpDetail != nil:
			m.renderMCPDetailInRect(body, hm, rect, bodyZ, th)
		default:
			m.renderAgentCfgRoot(body, hm, rect, bodyZ, th)
		}
	})

	if m.cfgOverlay.confirm != nil {
		if m.cfgOverlay.confirm.Modal != nil {
			m.cfgOverlay.confirm.Modal.ZIndex = bodyZ + 20
		}
		m.cfgOverlay.confirm.Render(canvas, hits, th)
	}
}

func (m *Model) renderAgentCfgRoot(body *render.Canvas, hm *render.HitMap, rect layout.Rect, bodyZ int, th theme.Theme) {
	if rect.W >= agentCfgRailBreakW {
		railRect := layout.Rect{X: rect.X, Y: rect.Y, W: agentCfgRailW, H: rect.H}
		divX := rect.X + agentCfgRailW
		rightRect := layout.Rect{X: divX + 1, Y: rect.Y, W: rect.W - agentCfgRailW - 1, H: rect.H}
		m.renderAgentCfgRail(body, hm, railRect, bodyZ, th)
		body.DrawVLine(divX, rect.Y, rect.H, '│', th.DividerStyle(false))
		m.renderAgentCfgContent(body, hm, rightRect, bodyZ, th)
		return
	}

	bg := th.PopupBG()
	y := rect.Y
	body.Fill(layout.Rect{X: rect.X, Y: y, W: rect.W, H: 1}, ' ', tcell.StyleDefault.Background(bg))
	tx := rect.X + 1
	endX := rect.X + rect.W - 1
	for i, t := range agentCfgTabs {
		if tx >= endX {
			break
		}
		tabID := fmt.Sprintf("agent:cfg:tab:%d", t.tab)
		lbl := fmt.Sprintf("%d:%s", i+1, t.shortLabel)
		w := drawCfgBtn(body, hm, tx, y, max(0, endX-tx), kit.ButtonSpec{
			ID:      tabID,
			Label:   lbl,
			Tone:    kit.ToneAccent,
			Active:  m.cfgOverlay.tab == t.tab,
			Hovered: m.cfgOverlay.hoverID == tabID,
			ZIndex:  bodyZ + 2,
			Data:    agentCfgTabHit{tab: t.tab},
		}, th)
		tx += w
	}
	y++
	if y >= rect.Y+rect.H {
		return
	}
	body.DrawHLine(rect.X, y, rect.W, '─', th.RuleStyle())
	y++
	if y < rect.Y+rect.H {
		m.renderAgentCfgContent(body, hm, layout.Rect{X: rect.X, Y: y, W: rect.W, H: rect.Y + rect.H - y}, bodyZ, th)
	}
}

func (m *Model) renderAgentCfgRail(body *render.Canvas, hm *render.HitMap, rect layout.Rect, bodyZ int, th theme.Theme) {
	bg := th.PopupBG()
	body.Fill(rect, ' ', tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg))
	for i, t := range agentCfgTabs {
		ry := rect.Y + i
		if ry >= rect.Y+rect.H {
			break
		}
		rowRect := layout.Rect{X: rect.X, Y: ry, W: rect.W, H: 1}
		tabID := fmt.Sprintf("agent:cfg:tab:%d", t.tab)
		active := m.cfgOverlay.tab == t.tab
		hovered := m.cfgOverlay.hoverID == tabID
		rowBG := bg
		st := tcell.StyleDefault.Foreground(th.TextSecondary).Background(rowBG)
		if active {
			rowBG = th.SurfaceAccent
			st = th.SelectionStyle().Bold(true)
		} else if hovered {
			rowBG = th.Surface2
			st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(rowBG)
		}
		body.Fill(rowRect, ' ', st)
		if active {
			body.SetCell(rect.X, ry, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(rowBG).Bold(true))
		}
		rightEnd := rect.X + rect.W - 1
		if badge, bTone := m.cfgTabBadge(t.tab); badge != "" {
			bw := render.MeasureWidth(badge)
			if rightEnd-bw > rect.X+8 {
				fg := th.TextMuted
				if bTone != kit.ToneNeutral {
					fg = kit.ToneColor(bTone, th)
				}
				body.DrawText(rightEnd-bw, ry, bw, badge, tcell.StyleDefault.Foreground(fg).Background(rowBG).Bold(bTone != kit.ToneNeutral))
				rightEnd -= bw + 1
			}
		}
		lbl := fmt.Sprintf("%d %s", i+1, t.label)
		body.DrawTextEllipsis(rect.X+2, ry, max(1, rightEnd-(rect.X+2)), lbl, st)
		if hm != nil {
			hm.Add(render.HitTarget{
				Rect:   rowRect,
				Kind:   render.HitButton,
				ID:     tabID,
				Index:  i,
				Data:   agentCfgTabHit{tab: t.tab},
				ZIndex: bodyZ + 2,
			})
		}
	}
}

func (m *Model) renderAgentCfgContent(body *render.Canvas, hm *render.HitMap, rect layout.Rect, bodyZ int, th theme.Theme) {
	if rect.W <= 0 || rect.H <= 0 {
		return
	}
	bg := th.PopupBG()
	y := rect.Y
	bottomY := rect.Y + rect.H

	body.Fill(layout.Rect{X: rect.X, Y: y, W: rect.W, H: 1}, ' ', tcell.StyleDefault.Background(bg))
	actions := m.agentCfgToolbarButtons()
	lx := rect.X + 2
	endX := rect.X + rect.W - 1
	if len(actions) > 0 && rect.W > 34 {
		ax := endX
		for i := len(actions) - 1; i >= 0; i-- {
			b := actions[i]
			bw := kit.MeasureButton(b.label)
			if ax-bw <= lx+10 {
				break
			}
			ax -= bw
			drawCfgBtn(body, hm, ax, y, bw, kit.ButtonSpec{
				ID:      b.id,
				Label:   b.label,
				Tone:    b.tone,
				Hovered: m.cfgOverlay.hoverID == b.id,
				Active:  b.active,
				Primary: b.primary,
				ZIndex:  bodyZ + 2,
				Data:    b.data,
			}, th)
			ax--
		}
		endX = ax
	}

	secTitle := m.cfgTabLabel(m.cfgOverlay.tab)
	used := body.DrawTextEllipsis(lx, y, max(1, endX-lx), secTitle, tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg).Bold(true))
	lx += used
	if m.cfgOverlay.loading && m.cfgOverlay.loadingText != "" && endX-lx > 4 {
		lx += 2
		body.DrawTextEllipsis(lx, y, endX-lx, "⟳ "+m.cfgOverlay.loadingText, tcell.StyleDefault.Foreground(th.Info).Background(bg))
	} else if m.cfgOverlay.statusText != "" && endX-lx > 4 {
		lx += 2
		fg := th.TextSecondary
		if m.cfgOverlay.statusTone != kit.ToneNeutral {
			fg = kit.ToneColor(m.cfgOverlay.statusTone, th)
		}
		body.DrawTextEllipsis(lx, y, endX-lx, m.cfgOverlay.statusText, tcell.StyleDefault.Foreground(fg).Background(bg).Bold(m.cfgOverlay.statusTone == kit.ToneError || m.cfgOverlay.statusTone == kit.ToneSuccess))
	}
	y++
	if y >= bottomY {
		return
	}

	if m.cfgOverlay.tab == agentCfgModels {
		chips := m.modelProviderChips()
		if len(chips) > 1 && y+2 < bottomY {
			body.Fill(layout.Rect{X: rect.X, Y: y, W: rect.W, H: 1}, ' ', tcell.StyleDefault.Background(bg))
			cx := rect.X + 2
			cEnd := rect.X + rect.W - 1
			for _, ch := range chips {
				if cx >= cEnd {
					break
				}
				cid := "agent:cfg:provchip:" + ch.id
				lbl := fmt.Sprintf("%s (%d)", ch.label, ch.count)
				active := strings.EqualFold(m.cfgOverlay.modelProvFilter, ch.id)
				w := drawCfgBtn(body, hm, cx, y, max(0, cEnd-cx), kit.ButtonSpec{
					ID:      cid,
					Label:   lbl,
					Tone:    kit.ToneNeutral,
					Active:  active,
					Hovered: m.cfgOverlay.hoverID == cid,
					ZIndex:  bodyZ + 2,
					Data:    agentCfgProvFilterHit{providerID: ch.id},
				}, th)
				cx += w + 1
			}
			y++
		}
	}

	showModelFilter := m.cfgOverlay.tab == agentCfgModels && (m.cfgOverlay.modelFilterActive || (m.cfgOverlay.modelFilter != nil && m.cfgOverlay.modelFilter.Value() != ""))
	showSafetyFilter := m.cfgOverlay.tab == agentCfgSafety && (m.cfgOverlay.safetyFilterActive || (m.cfgOverlay.safetyFilter != nil && m.cfgOverlay.safetyFilter.Value() != ""))
	if (showModelFilter || showSafetyFilter) && y+2 < bottomY {
		active := m.cfgOverlay.modelFilterActive
		q := ""
		ph := "type to filter models (Esc to clear)…"
		if showModelFilter && m.cfgOverlay.modelFilter != nil {
			q = m.cfgOverlay.modelFilter.Value()
		}
		if showSafetyFilter {
			active = m.cfgOverlay.safetyFilterActive
			ph = "type to filter settings (Esc to clear)…"
			if m.cfgOverlay.safetyFilter != nil {
				q = m.cfgOverlay.safetyFilter.Value()
			}
		}
		fRect := layout.Rect{X: rect.X, Y: y, W: rect.W, H: 1}
		fBG := th.Surface2
		if active {
			fBG = th.SurfaceAccent
		}
		body.Fill(fRect, ' ', tcell.StyleDefault.Foreground(th.TextPrimary).Background(fBG))
		fx := rect.X + 2
		lbl := "/ Filter: "
		body.DrawText(fx, y, len(lbl), lbl, tcell.StyleDefault.Foreground(th.Accent).Background(fBG).Bold(true))
		fx += len(lbl)
		avail := max(1, rect.X+rect.W-2-fx)
		if q == "" {
			body.DrawTextEllipsis(fx, y, avail, ph, tcell.StyleDefault.Foreground(th.TextMuted).Background(fBG))
			if active {
				body.SetIMEAnchor(fx, y)
			}
		} else {
			curOff := render.MeasureWidth(q)
			var activeFilter *inputbuf.TextInput
			if showSafetyFilter {
				activeFilter = m.cfgOverlay.safetyFilter
			} else if showModelFilter {
				activeFilter = m.cfgOverlay.modelFilter
			}
			if activeFilter != nil {
				rs := activeFilter.Runes()
				cur := max(0, min(activeFilter.Cursor(), len(rs)))
				curOff = render.MeasureWidth(string(rs[:cur]))
			}
			body.DrawTextEllipsis(fx, y, avail, q, tcell.StyleDefault.Foreground(th.TextPrimary).Background(fBG))
			if active {
				body.SetIMEAnchor(fx+min(curOff, avail-1), y)
			}
		}
		y++
	}

	if y >= bottomY {
		return
	}
	body.DrawHLine(rect.X, y, rect.W, '─', th.RuleStyle())
	y++
	if y >= bottomY {
		return
	}

	inspectorH := 0
	if bottomY-y >= 8 && len(m.cfgOverlay.rows) > 0 {
		inspectorH = 3
	}
	listH := max(1, bottomY-y-inspectorH)
	m.cfgOverlay.lastListH = listH

	rows := m.cfgOverlay.rows
	if len(rows) == 0 {
		body.DrawTextEllipsis(rect.X+2, y, max(1, rect.W-4), "Loading…", th.MutedStyle())
		return
	}

	type cfgVisLine struct {
		isHeader bool
		header   string
		rowIdx   int
	}
	vis := make([]cfgVisLine, 0, len(rows)+6)
	selVis := 0
	for i, r := range rows {
		if r.group != "" && (i == 0 || rows[i-1].group != r.group) {
			vis = append(vis, cfgVisLine{isHeader: true, header: r.group, rowIdx: -1})
		}
		if i == m.cfgOverlay.selected {
			selVis = len(vis)
		}
		vis = append(vis, cfgVisLine{rowIdx: i})
	}

	if selVis > 0 && vis[selVis-1].isHeader && selVis-1 < m.cfgOverlay.scroll {
		m.cfgOverlay.scroll = selVis - 1
	} else if selVis < m.cfgOverlay.scroll {
		m.cfgOverlay.scroll = selVis
	}
	if selVis >= m.cfgOverlay.scroll+listH {
		m.cfgOverlay.scroll = selVis - listH + 1
	}
	m.cfgOverlay.scroll = max(0, min(m.cfgOverlay.scroll, max(0, len(vis)-listH)))

	hasScroll := len(vis) > listH && rect.W > 4
	contentW := rect.W
	if hasScroll {
		contentW--
	}

	for vi := 0; vi < listH && m.cfgOverlay.scroll+vi < len(vis); vi++ {
		item := vis[m.cfgOverlay.scroll+vi]
		ry := y + vi
		if item.isHeader {
			hdrRect := layout.Rect{X: rect.X, Y: ry, W: contentW, H: 1}
			body.Fill(hdrRect, ' ', tcell.StyleDefault.Background(bg))
			title := strings.ToUpper(item.header) + " "
			used := body.DrawTextEllipsis(rect.X+2, ry, max(1, contentW-3), title, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg).Bold(true))
			if rect.X+2+used+1 < rect.X+contentW-1 {
				body.DrawHLine(rect.X+2+used, ry, rect.X+contentW-1-(rect.X+2+used), '─', tcell.StyleDefault.Foreground(th.BorderSubtle).Background(bg))
			}
			continue
		}

		idx := item.rowIdx
		row := rows[idx]
		rowRect := layout.Rect{X: rect.X, Y: ry, W: contentW, H: 1}
		sel := idx == m.cfgOverlay.selected
		hov := !sel && idx == m.cfgOverlay.hoverRow
		rowBG := bg
		st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(rowBG)
		if sel {
			rowBG = th.SurfaceAccent
			st = th.SelectionStyle()
		} else if hov {
			rowBG = th.Surface2
			st = tcell.StyleDefault.Foreground(th.TextPrimary).Background(rowBG)
		}
		body.Fill(rowRect, ' ', st)
		if sel {
			body.SetCell(rect.X, ry, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(rowBG).Bold(true))
		}

		lx := rect.X + 2
		rx := rect.X + contentW - 1
		if row.statusDot != 0 && lx+2 < rx {
			dotFG := th.TextMuted
			if row.statusTone != kit.ToneNeutral {
				dotFG = kit.ToneColor(row.statusTone, th)
			}
			body.SetCell(lx, ry, row.statusDot, tcell.StyleDefault.Foreground(dotFG).Background(rowBG).Bold(row.statusTone != kit.ToneNeutral))
			lx += 2
		}
		if row.value != "" && rx-lx > render.MeasureWidth(row.value)+8 {
			vw := render.MeasureWidth(row.value)
			vx := rx - vw
			valFG := th.TextSecondary
			if row.tone != kit.ToneNeutral {
				valFG = kit.ToneColor(row.tone, th)
			}
			body.DrawText(vx, ry, vw, row.value, tcell.StyleDefault.Foreground(valFG).Background(rowBG).Bold(sel || row.tone == kit.ToneSuccess || row.tone == kit.ToneWarning || row.tone == kit.ToneError))
			rx = vx - 2
		}
		if row.badge != "" && rx-lx > render.MeasureWidth(row.badge)+8 {
			bw := render.MeasureWidth(row.badge)
			bx := rx - bw
			body.DrawText(bx, ry, bw, row.badge, tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG))
			rx = bx - 2
		}
		if lx < rx {
			used := body.DrawTextEllipsis(lx, ry, rx-lx, row.label, st.Bold(sel))
			lx += used
		}
		if row.description != "" && rx-lx > 4 {
			lx += 2
			body.DrawTextEllipsis(lx, ry, rx-lx, row.description, tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG))
		}
		if hm != nil {
			hm.Add(render.HitTarget{
				Rect:   rowRect,
				Kind:   render.HitButton,
				ID:     fmt.Sprintf("agent:cfg:row:%d", idx),
				Index:  idx,
				Data:   agentCfgRowHit{index: idx},
				ZIndex: bodyZ + 1,
			})
		}
	}

	if hasScroll {
		sbRect := layout.Rect{X: rect.X + rect.W - 1, Y: y, W: 1, H: listH}
		body.DrawScrollbar(sbRect, len(vis), listH, m.cfgOverlay.scroll,
			tcell.StyleDefault.Foreground(th.BorderSubtle).Background(bg),
			tcell.StyleDefault.Foreground(th.Accent).Background(bg),
		)
	}

	if inspectorH == 3 && m.cfgOverlay.selected >= 0 && m.cfgOverlay.selected < len(rows) {
		iy := y + listH
		body.DrawHLine(rect.X, iy, rect.W, '─', th.RuleStyle())
		selRow := rows[m.cfgOverlay.selected]
		det := nonEmpty(selRow.detail, selRow.description)
		if det == "" {
			det = selRow.label
		}
		body.Fill(layout.Rect{X: rect.X, Y: iy + 1, W: rect.W, H: 2}, ' ', tcell.StyleDefault.Background(bg))
		body.DrawTextEllipsis(rect.X+2, iy+1, max(1, rect.W-3), det, tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg))
		body.DrawTextEllipsis(rect.X+2, iy+2, max(1, rect.W-3), m.inspectorActionHint(selRow), tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
	}
}

func (m *Model) renderAgentCfgFormInRect(body *render.Canvas, hm *render.HitMap, rect layout.Rect, bodyZ int, th theme.Theme) {
	fm := m.cfgOverlay.form
	if fm == nil {
		return
	}
	title := ""
	if fm.Modal != nil {
		title = fm.Modal.Title
	}
	crumbs := []string{m.cfgTabLabel(m.cfgOverlay.tab), nonEmpty(title, "Edit")}
	if m.cfgOverlay.formKind == agentCfgFormMCPSecret && m.cfgOverlay.mcpSecrets != nil {
		crumbs = []string{"MCP", "Bound Secrets · " + m.cfgOverlay.mcpSecrets.serverID, nonEmpty(title, "Edit Secret")}
	}
	contentRect := m.renderAgentCfgBreadcrumb(body, hm, rect, bodyZ, th, m.cfgOverlay.hoverID, crumbs, nil)
	if contentRect.W <= 0 || contentRect.H <= 0 {
		return
	}
	fm.RenderBody(body, hm, contentRect, bodyZ+1, th)
}

func (m *Model) renderAgentCfgPresetInRect(body *render.Canvas, hm *render.HitMap, rect layout.Rect, bodyZ int, th theme.Theme) {
	contentRect := m.renderAgentCfgBreadcrumb(body, hm, rect, bodyZ, th, m.cfgOverlay.hoverID, []string{"Providers", "Add Provider (Choose Preset)"}, nil)
	if contentRect.W <= 0 || contentRect.H <= 0 {
		return
	}
	m.renderProviderPresetPickerInRect(body, hm, contentRect, th, bodyZ+1)
}
