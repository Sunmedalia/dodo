package agent

import (
	"fmt"
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func (m *Model) renderAgentConfigOverlay(canvas *render.Canvas, hits *render.HitMap, th theme.Theme) {
	if !m.cfgOverlay.open || m.cfgOverlay.modal == nil {
		return
	}
	hints := []kit.KeyHint{
		{Key: "1-6/Tab", Label: "Section"},
		{Key: "Enter", Label: "Edit/Toggle"},
	}
	switch m.cfgOverlay.tab {
	case agentCfgProviders:
		hints = append(hints,
			kit.KeyHint{Key: "a", Label: "Add"},
			kit.KeyHint{Key: "f", Label: "Fetch"},
			kit.KeyHint{Key: "t", Label: "Test"},
			kit.KeyHint{Key: "x", Label: "Toggle"},
			kit.KeyHint{Key: "d", Label: "Delete"},
		)
	case agentCfgModels:
		hints = append(hints,
			kit.KeyHint{Key: "/", Label: "Filter"},
			kit.KeyHint{Key: "a", Label: "Add"},
			kit.KeyHint{Key: "e", Label: "Edit"},
			kit.KeyHint{Key: "f", Label: "Fetch"},
			kit.KeyHint{Key: "s", Label: "Sync"},
			kit.KeyHint{Key: "d", Label: "Delete"},
		)
	case agentCfgAPIKeys:
		hints = append(hints, kit.KeyHint{Key: "d", Label: "Clear Key"})
	case agentCfgMCP:
		hints = append(hints, kit.KeyHint{Key: "a", Label: "Add"}, kit.KeyHint{Key: "e", Label: "Edit"}, kit.KeyHint{Key: "b", Label: "Secrets"}, kit.KeyHint{Key: "r", Label: "Reconnect"}, kit.KeyHint{Key: "d", Label: "Delete"})
	case agentCfgSkills:
		hints = append(hints, kit.KeyHint{Key: "a", Label: "Add Dir"}, kit.KeyHint{Key: "d", Label: "Remove Dir"})
	case agentCfgSafety:
		hints = append(hints, kit.KeyHint{Key: "R", Label: "Reset"})
	}
	hints = append(hints, kit.KeyHint{Key: "Esc", Label: "Close"})
	m.cfgOverlay.modal.FooterHints = hints

	bg := th.PopupBG()
	bodyZ := m.cfgOverlay.modal.BodyZIndex()
	parentHits := hits
	if m.cfgOverlay.remote != nil || m.cfgOverlay.form != nil || m.cfgOverlay.presetPicker != nil || m.cfgOverlay.confirm != nil || m.cfgOverlay.mcpSecrets != nil || m.cfgOverlay.mcpDetail != nil {
		parentHits = nil
	}

	m.cfgOverlay.modal.Render(canvas, parentHits, th, func(body *render.Canvas, hm *render.HitMap, rect layout.Rect) {
		if rect.W <= 0 || rect.H <= 0 {
			return
		}
		y := rect.Y
		// Right-aligned quick action buttons on the tab strip row.
		type quickBtn struct {
			action string
			label  string
			tone   kit.BadgeTone
		}
		var actions []quickBtn
		switch m.cfgOverlay.tab {
		case agentCfgProviders:
			actions = []quickBtn{
				{action: "test", label: "Test", tone: kit.ToneNeutral},
				{action: "fetch", label: "↻ Fetch", tone: kit.ToneInfo},
				{action: "add", label: "+ Add", tone: kit.ToneAccent},
			}
		case agentCfgModels:
			actions = []quickBtn{
				{action: "sync", label: "↻ Sync", tone: kit.ToneNeutral},
				{action: "fetch", label: "Fetch", tone: kit.ToneInfo},
				{action: "add", label: "+ Add", tone: kit.ToneAccent},
			}
		case agentCfgMCP:
			actions = []quickBtn{
				{action: "secrets", label: "Secrets", tone: kit.ToneInfo},
				{action: "add", label: "+ Add", tone: kit.ToneAccent},
			}
		case agentCfgSkills:
			actions = []quickBtn{{action: "add", label: "+ Dir", tone: kit.ToneAccent}}
		}
		endX := rect.X + rect.W - 1
		if len(actions) > 0 && rect.W > 46 {
			ax := endX
			for i := len(actions) - 1; i >= 0; i-- {
				bw := render.MeasureWidth(actions[i].label) + 2
				if ax-bw <= rect.X+28 {
					break
				}
				ax -= bw
				kit.DrawButton(body, hm, ax, y, bw, kit.ButtonSpec{
					ID:     "agent:cfg:act:" + actions[i].action,
					Label:  actions[i].label,
					Tone:   actions[i].tone,
					ZIndex: bodyZ + 2,
					Data:   agentCfgActionHit{action: actions[i].action},
				}, th)
				ax--
			}
			endX = ax
		}

		// Tab strip row.
		tx := rect.X + 1
		for i, t := range agentCfgTabs {
			lbl := fmt.Sprintf("%d:%s", i+1, t.label)
			active := m.cfgOverlay.tab == t.tab
			w := kit.DrawButton(body, hm, tx, y, max(0, endX-tx), kit.ButtonSpec{
				ID:     fmt.Sprintf("agent:cfg:tab:%d", t.tab),
				Label:  lbl,
				Tone:   kit.ToneAccent,
				Active: active,
				ZIndex: bodyZ + 2,
				Data:   agentCfgTabHit{tab: t.tab},
			}, th)
			tx += w
			if tx >= endX {
				break
			}
		}
		y++
		if y >= rect.Y+rect.H {
			return
		}
		body.DrawHLine(rect.X, y, rect.W, '─', th.RuleStyle())
		y++
		if y >= rect.Y+rect.H {
			return
		}

		// Inline filter bar on Models tab when active or non-empty.
		if m.cfgOverlay.tab == agentCfgModels && (m.cfgOverlay.modelFilterActive || (m.cfgOverlay.modelFilter != nil && m.cfgOverlay.modelFilter.Value() != "")) && y+1 < rect.Y+rect.H {
			fRect := layout.Rect{X: rect.X, Y: y, W: rect.W, H: 1}
			fBG := th.Surface2
			if m.cfgOverlay.modelFilterActive {
				fBG = th.SurfaceAccent
			}
			body.Fill(fRect, ' ', tcell.StyleDefault.Foreground(th.TextPrimary).Background(fBG))
			fx := rect.X + 2
			lbl := "/ Filter: "
			body.DrawText(fx, y, len(lbl), lbl, tcell.StyleDefault.Foreground(th.Accent).Background(fBG).Bold(true))
			fx += len(lbl)
			avail := max(1, rect.X+rect.W-2-fx)
			q := ""
			if m.cfgOverlay.modelFilter != nil {
				q = m.cfgOverlay.modelFilter.Value()
			}
			if q == "" {
				body.DrawTextEllipsis(fx, y, avail, "type to filter models (Esc to clear)…", tcell.StyleDefault.Foreground(th.TextMuted).Background(fBG))
				if m.cfgOverlay.modelFilterActive {
					body.SetIMEAnchor(fx, y)
				}
			} else {
				body.DrawTextEllipsis(fx, y, avail, q, tcell.StyleDefault.Foreground(th.TextPrimary).Background(fBG))
				if m.cfgOverlay.modelFilterActive {
					body.SetIMEAnchor(fx+min(render.MeasureWidth(q), avail-1), y)
				}
			}
			y++
		}

		// Scrollable list of rows.
		listH := max(1, rect.Y+rect.H-y)
		rows := m.cfgOverlay.rows
		if m.cfgOverlay.selected < m.cfgOverlay.scroll {
			m.cfgOverlay.scroll = m.cfgOverlay.selected
		}
		if m.cfgOverlay.selected >= m.cfgOverlay.scroll+listH {
			m.cfgOverlay.scroll = m.cfgOverlay.selected - listH + 1
		}
		if m.cfgOverlay.scroll < 0 {
			m.cfgOverlay.scroll = 0
		}

		if len(rows) == 0 {
			body.DrawTextEllipsis(rect.X+2, y, max(1, rect.W-4), "Loading…", th.MutedStyle())
			return
		}

		for vi := 0; vi < listH && m.cfgOverlay.scroll+vi < len(rows); vi++ {
			idx := m.cfgOverlay.scroll + vi
			row := rows[idx]
			ry := y + vi
			rowRect := layout.Rect{X: rect.X, Y: ry, W: rect.W, H: 1}
			sel := idx == m.cfgOverlay.selected
			rowBG := bg
			st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(rowBG)
			if sel {
				rowBG = th.SurfaceAccent
				st = th.SelectionStyle()
			}
			body.Fill(rowRect, ' ', st)
			if sel {
				body.SetCell(rect.X, ry, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(rowBG).Bold(true))
			}

			lx := rect.X + 2
			rx := rect.X + rect.W - 1
			if row.value != "" && rx-lx > len(row.value)+8 {
				vw := render.MeasureWidth(row.value)
				vx := rx - vw
				valFG := th.TextSecondary
				if row.tone != kit.ToneNeutral {
					valFG = kit.ToneColor(row.tone, th)
				}
				body.DrawText(vx, ry, vw, row.value, tcell.StyleDefault.Foreground(valFG).Background(rowBG).Bold(sel))
				rx = vx - 2
			}
			if row.badge != "" && rx-lx > len(row.badge)+8 {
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
	})

	childZ := bodyZ + 10
	if m.cfgOverlay.presetPicker != nil {
		m.renderProviderPresetPicker(canvas, hits, th, childZ)
	}
	if m.cfgOverlay.mcpDetail != nil {
		if m.cfgOverlay.mcpDetail.modal != nil {
			m.cfgOverlay.mcpDetail.modal.ZIndex = childZ + 2
		}
		m.renderMCPDetailModal(canvas, hits, th)
	}
	if m.cfgOverlay.mcpSecrets != nil {
		secHits := hits
		if m.cfgOverlay.form != nil || m.cfgOverlay.confirm != nil {
			secHits = nil
		}
		if m.cfgOverlay.mcpSecrets.modal != nil {
			m.cfgOverlay.mcpSecrets.modal.ZIndex = childZ + 3
		}
		m.renderMCPSecretsModal(canvas, secHits, th)
	}
	if m.cfgOverlay.form != nil {
		formHits := hits
		if m.cfgOverlay.remote != nil || m.cfgOverlay.confirm != nil {
			formHits = nil
		}
		if m.cfgOverlay.form.Modal != nil {
			m.cfgOverlay.form.Modal.ZIndex = childZ + 5
		}
		m.cfgOverlay.form.Render(canvas, formHits, th)
	}
	if m.cfgOverlay.remote != nil {
		if m.cfgOverlay.remote.modal != nil {
			m.cfgOverlay.remote.modal.ZIndex = childZ + 12
		}
		m.renderRemoteModelPicker(canvas, hits, th)
	}
	if m.cfgOverlay.confirm != nil {
		if m.cfgOverlay.confirm.Modal != nil {
			m.cfgOverlay.confirm.Modal.ZIndex = childZ + 20
		}
		m.cfgOverlay.confirm.Render(canvas, hits, th)
	}
}

func (m *Model) renderMCPSecretsModal(canvas *render.Canvas, hits *render.HitMap, th theme.Theme) {
	st := m.cfgOverlay.mcpSecrets
	if st == nil || st.modal == nil {
		return
	}
	bg := th.PopupBG()
	bodyZ := st.modal.BodyZIndex()
	st.modal.Render(canvas, hits, th, func(body *render.Canvas, hm *render.HitMap, rect layout.Rect) {
		if rect.W <= 0 || rect.H <= 0 {
			return
		}
		y := rect.Y
		if st.target != "" && rect.H >= 3 {
			hdr := fmt.Sprintf("Source: %s · Target: %s", nonEmpty(st.source, "global"), st.target)
			body.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), hdr, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
			y++
			body.DrawHLine(rect.X, y, rect.W, '─', th.RuleStyle())
			y++
		}
		listH := max(1, rect.Y+rect.H-y)
		if st.selected < st.scroll {
			st.scroll = st.selected
		}
		if st.selected >= st.scroll+listH {
			st.scroll = st.selected - listH + 1
		}
		if st.scroll < 0 {
			st.scroll = 0
		}
		for vi := 0; vi < listH && st.scroll+vi < len(st.rows); vi++ {
			idx := st.scroll + vi
			row := st.rows[idx]
			ry := y + vi
			rowRect := layout.Rect{X: rect.X, Y: ry, W: rect.W, H: 1}
			sel := idx == st.selected
			rowBG := bg
			rSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(rowBG)
			if sel {
				rowBG = th.SurfaceAccent
				rSt = th.SelectionStyle()
			}
			body.Fill(rowRect, ' ', rSt)
			if sel {
				body.SetCell(rect.X, ry, '▎', tcell.StyleDefault.Foreground(th.Accent).Background(rowBG).Bold(true))
			}
			lx := rect.X + 2
			rx := rect.X + rect.W - 1
			if row.badge != "" && rx-lx > render.MeasureWidth(row.badge)+6 {
				bw := render.MeasureWidth(row.badge)
				bx := rx - bw
				fg := th.TextSecondary
				if row.tone != kit.ToneNeutral {
					fg = kit.ToneColor(row.tone, th)
				}
				body.DrawText(bx, ry, bw, row.badge, tcell.StyleDefault.Foreground(fg).Background(rowBG).Bold(sel))
				rx = bx - 2
			}
			if lx < rx {
				used := body.DrawTextEllipsis(lx, ry, rx-lx, row.label, rSt.Bold(sel))
				lx += used
			}
			if row.detail != "" && rx-lx > 4 {
				lx += 2
				body.DrawTextEllipsis(lx, ry, rx-lx, row.detail, tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG))
			}
			if hm != nil {
				hm.Add(render.HitTarget{
					Rect:   rowRect,
					Kind:   render.HitButton,
					ID:     fmt.Sprintf("agent:mcpsec:row:%d", idx),
					Index:  idx,
					Data:   mcpSecretRowHit{index: idx},
					ZIndex: bodyZ + 1,
				})
			}
		}
	})
}

func (m *Model) renderMCPDetailModal(canvas *render.Canvas, hits *render.HitMap, th theme.Theme) {
	dt := m.cfgOverlay.mcpDetail
	if dt == nil || dt.modal == nil {
		return
	}
	bg := th.PopupBG()
	dt.modal.Render(canvas, hits, th, func(body *render.Canvas, _ *render.HitMap, rect layout.Rect) {
		if rect.W <= 0 || rect.H <= 0 {
			return
		}
		bodyW := max(1, rect.W-3)
		var wrapped []string
		for _, ln := range dt.lines {
			if ln == "" {
				wrapped = append(wrapped, "")
				continue
			}
			wrapped = append(wrapped, render.WrapText(ln, bodyW)...)
		}
		maxOff := max(0, len(wrapped)-rect.H)
		if dt.scroll > maxOff {
			dt.scroll = maxOff
		}
		if dt.scroll < 0 {
			dt.scroll = 0
		}
		st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		for row := 0; row < rect.H && dt.scroll+row < len(wrapped); row++ {
			body.DrawTextEllipsis(rect.X+1, rect.Y+row, bodyW, wrapped[dt.scroll+row], st)
		}
		if len(wrapped) > rect.H && rect.W > 2 {
			sbRect := layout.Rect{X: rect.X + rect.W - 1, Y: rect.Y, W: 1, H: rect.H}
			body.DrawScrollbar(sbRect, len(wrapped), rect.H, dt.scroll, tcell.StyleDefault.Foreground(th.BorderSubtle).Background(bg), tcell.StyleDefault.Foreground(th.Accent).Background(bg))
		}
	})
}

func (m *Model) renderRemoteModelPicker(canvas *render.Canvas, hits *render.HitMap, th theme.Theme) {
	rp := m.cfgOverlay.remote
	if rp == nil || rp.modal == nil {
		return
	}
	filtered := m.filteredRemoteModels(rp)
	selCount := 0
	for _, on := range rp.checked {
		if on {
			selCount++
		}
	}
	bg := th.PopupBG()
	bodyZ := rp.modal.BodyZIndex()
	rp.modal.Render(canvas, hits, th, func(body *render.Canvas, hm *render.HitMap, rect layout.Rect) {
		if rect.W <= 0 || rect.H <= 0 {
			return
		}
		listRect := rect
		if rect.H >= 3 {
			filterRect := layout.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: 1}
			body.Fill(filterRect, ' ', tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2))
			fx := rect.X + 1
			avail := max(1, rect.W-2)

			var metaParts []string
			if rp.onlyNew {
				metaParts = append(metaParts, "[NEW ONLY]")
			}
			metaParts = append(metaParts, fmt.Sprintf("%d sel", selCount))
			if rp.latencyMs > 0 {
				metaParts = append(metaParts, fmt.Sprintf("%dms", rp.latencyMs))
			}
			if rp.enrichedFrom != "" {
				metaParts = append(metaParts, rp.enrichedFrom)
			}
			metaStr := strings.Join(metaParts, " · ")
			metaW := render.MeasureWidth(metaStr)
			if metaW+16 < avail {
				body.DrawText(rect.X+rect.W-1-metaW, rect.Y, metaW, metaStr, tcell.StyleDefault.Foreground(th.TextMuted).Background(th.Surface2))
				avail -= metaW + 2
			}

			lbl := "Filter: "
			body.DrawText(fx, rect.Y, len(lbl), lbl, tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface2).Bold(true))
			fx += len(lbl)
			avail = max(1, avail-len(lbl))
			q := ""
			if rp.filter != nil {
				q = rp.filter.Value()
			}
			if q == "" {
				body.DrawTextEllipsis(fx, rect.Y, avail, fmt.Sprintf("Type to filter %d/%d models…", len(filtered), len(rp.models)), tcell.StyleDefault.Foreground(th.TextMuted).Background(th.Surface2))
				body.SetIMEAnchor(fx, rect.Y)
			} else {
				curOff := 0
				if rp.filter != nil {
					curOff = render.MeasureWidth(rp.filter.Value())
				}
				body.DrawTextEllipsis(fx, rect.Y, avail, q, tcell.StyleDefault.Foreground(th.TextPrimary).Background(th.Surface2))
				body.SetIMEAnchor(fx+min(curOff, avail-1), rect.Y)
			}
			body.DrawHLine(rect.X, rect.Y+1, rect.W, '─', th.RuleStyle())
			listRect = layout.Rect{X: rect.X, Y: rect.Y + 2, W: rect.W, H: rect.H - 2}
		}
		if len(filtered) == 0 {
			emptyMsg := "No matching remote models"
			if rp.onlyNew {
				emptyMsg = "All remote models are already added (press Tab to show all)"
			}
			body.DrawTextEllipsis(listRect.X+1, listRect.Y, max(1, listRect.W-2), emptyMsg, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
			return
		}
		if rp.selected >= len(filtered) {
			rp.selected = len(filtered) - 1
		}
		if rp.selected < 0 {
			rp.selected = 0
		}
		if rp.selected < rp.scroll {
			rp.scroll = rp.selected
		}
		if rp.selected >= rp.scroll+listRect.H {
			rp.scroll = rp.selected - listRect.H + 1
		}
		q := ""
		if rp.filter != nil {
			q = strings.TrimSpace(rp.filter.Value())
		}
		for vi := 0; vi < listRect.H && rp.scroll+vi < len(filtered); vi++ {
			idx := rp.scroll + vi
			mod := filtered[idx]
			ry := listRect.Y + vi
			rowRect := layout.Rect{X: listRect.X, Y: ry, W: listRect.W, H: 1}
			sel := idx == rp.selected
			rowBG := bg
			st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(rowBG)
			if sel {
				rowBG = th.SurfaceAccent
				st = th.SelectionStyle()
			}
			body.Fill(rowRect, ' ', st)
			mark := "[ ]"
			if rp.checked[mod.ID] {
				mark = "[✓]"
			}
			line := fmt.Sprintf("%s %s", mark, mod.ID)
			if mod.Name != "" && !strings.EqualFold(mod.Name, mod.ID) {
				line += " · " + mod.Name
			}
			if rp.existing != nil && rp.existing[strings.ToLower(mod.ID)] {
				line += " [added]"
			}
			think := mod.SupportsThinking != nil && *mod.SupportsThinking
			caps := formatModelCapsSummary(mod.ContextWindow, mod.MaxInputTokens, mod.MaxOutputTokens, think, mod.InputPricePerMTok, mod.OutputPricePerMTok, true, true)
			rightEnd := listRect.X + listRect.W - 1
			leftX := listRect.X + 1
			if caps != "" && rightEnd-leftX > render.MeasureWidth(caps)+16 {
				cw := render.MeasureWidth(caps)
				cx := rightEnd - cw
				body.DrawText(cx, ry, cw, caps, tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG))
				rightEnd = cx - 2
			}
			availW := max(1, rightEnd-leftX)
			if q != "" {
				if _, indices, matched := kit.FuzzyMatch(q, line, false); matched {
					kit.DrawFuzzyHighlightedText(body, leftX, ry, availW, line, indices, st, tcell.StyleDefault.Foreground(th.Accent).Background(rowBG).Bold(true))
				} else {
					body.DrawTextEllipsis(leftX, ry, availW, line, st)
				}
			} else {
				body.DrawTextEllipsis(leftX, ry, availW, line, st)
			}
			if hm != nil {
				hm.Add(render.HitTarget{
					Rect:   rowRect,
					Kind:   render.HitButton,
					ID:     fmt.Sprintf("agent:remote:row:%d", idx),
					Index:  idx,
					Data:   remoteModelRowHit{index: idx},
					ZIndex: bodyZ + 1,
				})
			}
		}
	})
}
