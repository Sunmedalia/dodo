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
		hints = append(hints, kit.KeyHint{Key: "a", Label: "Add"}, kit.KeyHint{Key: "f", Label: "Fetch /models"}, kit.KeyHint{Key: "d", Label: "Delete"})
	case agentCfgModels:
		hints = append(hints, kit.KeyHint{Key: "a", Label: "Add"}, kit.KeyHint{Key: "e", Label: "Edit"}, kit.KeyHint{Key: "f", Label: "Fetch"}, kit.KeyHint{Key: "d", Label: "Delete"})
	case agentCfgAPIKeys:
		hints = append(hints, kit.KeyHint{Key: "d", Label: "Clear Key"})
	case agentCfgMCP:
		hints = append(hints, kit.KeyHint{Key: "a", Label: "Add"}, kit.KeyHint{Key: "e", Label: "Edit"}, kit.KeyHint{Key: "r", Label: "Reconnect"}, kit.KeyHint{Key: "d", Label: "Delete"})
	case agentCfgSkills:
		hints = append(hints, kit.KeyHint{Key: "a", Label: "Add Dir"}, kit.KeyHint{Key: "d", Label: "Remove Dir"})
	}
	hints = append(hints, kit.KeyHint{Key: "Esc", Label: "Close"})
	m.cfgOverlay.modal.FooterHints = hints

	bg := th.PopupBG()
	bodyZ := m.cfgOverlay.modal.BodyZIndex()
	parentHits := hits
	if m.cfgOverlay.remote != nil || m.cfgOverlay.form != nil {
		parentHits = nil
	}

	m.cfgOverlay.modal.Render(canvas, parentHits, th, func(body *render.Canvas, hm *render.HitMap, rect layout.Rect) {
		if rect.W <= 0 || rect.H <= 0 {
			return
		}
		y := rect.Y
		// Tab strip row.
		tx := rect.X + 1
		endX := rect.X + rect.W - 1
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
	if m.cfgOverlay.remote != nil {
		if m.cfgOverlay.remote.modal != nil {
			m.cfgOverlay.remote.modal.ZIndex = childZ
		}
		m.renderRemoteModelPicker(canvas, hits, th)
	}
	if m.cfgOverlay.form != nil {
		if m.cfgOverlay.form.Modal != nil {
			m.cfgOverlay.form.Modal.ZIndex = childZ
		}
		m.cfgOverlay.form.Render(canvas, hits, th)
	}
	if m.cfgOverlay.confirm != nil {
		if m.cfgOverlay.confirm.Modal != nil {
			m.cfgOverlay.confirm.Modal.ZIndex = childZ + 10
		}
		m.cfgOverlay.confirm.Render(canvas, hits, th)
	}
}

func (m *Model) renderRemoteModelPicker(canvas *render.Canvas, hits *render.HitMap, th theme.Theme) {
	rp := m.cfgOverlay.remote
	if rp == nil || rp.modal == nil {
		return
	}
	filtered := m.filteredRemoteModels(rp)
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
			lbl := "Filter: "
			body.DrawText(fx, rect.Y, len(lbl), lbl, tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface2).Bold(true))
			fx += len(lbl)
			avail = max(1, avail-len(lbl))
			q := ""
			if rp.filter != nil {
				q = rp.filter.Value()
			}
			if q == "" {
				body.DrawTextEllipsis(fx, rect.Y, avail, fmt.Sprintf("Type to filter %d models…", len(rp.models)), tcell.StyleDefault.Foreground(th.TextMuted).Background(th.Surface2))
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
			body.DrawTextEllipsis(listRect.X+1, listRect.Y, max(1, listRect.W-2), "No matching remote models", tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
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
			if mod.ContextWindow > 0 {
				line += fmt.Sprintf(" (%dk)", mod.ContextWindow/1000)
			}
			if q != "" {
				if _, indices, matched := kit.FuzzyMatch(q, line, false); matched {
					kit.DrawFuzzyHighlightedText(body, listRect.X+1, ry, max(1, listRect.W-2), line, indices, st, tcell.StyleDefault.Foreground(th.Accent).Background(rowBG).Bold(true))
				} else {
					body.DrawTextEllipsis(listRect.X+1, ry, max(1, listRect.W-2), line, st)
				}
			} else {
				body.DrawTextEllipsis(listRect.X+1, ry, max(1, listRect.W-2), line, st)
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
