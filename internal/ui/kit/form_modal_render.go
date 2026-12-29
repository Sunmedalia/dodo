package kit

import (
	"fmt"
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// Render paints all form fields, validation banner, and Submit/Cancel buttons
// inside the FormModal's own floating Modal frame.
func (fm *FormModal) Render(c *render.Canvas, hm *render.HitMap, th theme.Theme) {
	if fm == nil || fm.Modal == nil || c == nil {
		return
	}
	if len(fm.Fields) > 0 && fm.FocusIdx >= 0 && !fm.isFocusableField(fm.FocusIdx) {
		fm.FocusIdx = fm.firstFocusableField()
	}

	// Auto-size height to fit visible fields comfortably.
	rows := 4 // spacing + buttons
	advRowCounted := false
	for _, f := range fm.Fields {
		if f.Advanced {
			if !advRowCounted {
				rows += 2
				advRowCounted = true
			}
			if !fm.ShowAdvanced {
				continue
			}
		}
		if f.Section != "" {
			rows++
		}
		switch f.Kind {
		case FieldMultiline:
			rows += 5
		case FieldText, FieldCombo:
			rows += 3
		default:
			rows += 2
		}
	}
	if fm.Error != "" || fm.Status != "" {
		rows += 2
	}
	fm.Modal.Height = min(max(10, rows+4), 28)

	bodyZ := fm.Modal.BodyZIndex()
	fm.Modal.Render(c, hm, th, func(body *render.Canvas, hm *render.HitMap, rect layout.Rect) {
		fm.RenderBody(body, hm, rect, bodyZ, th)
	})
}

// RenderBody paints the scrollable form fields (with optional section headers
// and collapsible advanced group), validation/status banner, and action buttons
// directly into rect. Callers can embed FormModal in-frame inside another modal
// without stacking nested modal borders.
func (fm *FormModal) RenderBody(body *render.Canvas, hm *render.HitMap, rect layout.Rect, bodyZ int, th theme.Theme) {
	if fm == nil || body == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	modalID := ""
	if fm.Modal != nil {
		modalID = fm.Modal.ID
	}
	if len(fm.Fields) > 0 && fm.FocusIdx >= 0 && !fm.isFocusableField(fm.FocusIdx) {
		fm.FocusIdx = fm.firstFocusableField()
	}

	bg := th.PopupBG()
	hasBanner := fm.Error != "" || fm.Status != ""
	btnRowY := rect.Y + rect.H - 1
	limitY := btnRowY - 1
	if hasBanner {
		limitY--
	}
	viewH := max(0, limitY-rect.Y)

	type fieldLayout struct {
		visible  bool
		hasSec   bool
		secY     int
		startY   int
		contentH int
		stepH    int
		fieldH   int
	}
	layouts := make([]fieldLayout, len(fm.Fields))
	advToggleY := -1
	firstAdvIdx := -1
	totalRows := 0
	for i, f := range fm.Fields {
		if f.Advanced {
			if advToggleY < 0 {
				advToggleY = totalRows
				totalRows += 2
			}
			if !fm.ShowAdvanced {
				continue
			}
			if firstAdvIdx < 0 && f.Kind != FieldSection {
				firstAdvIdx = i
			}
		}
		fl := fieldLayout{visible: true}
		if f.Section != "" {
			fl.hasSec = true
			fl.secY = totalRows
			totalRows++
		}
		fl.startY = totalRows
		switch f.Kind {
		case FieldMultiline:
			fh := 3
			if viewH > 0 && viewH < 4 {
				fh = max(1, viewH-1)
			}
			fl.fieldH = fh
			fl.contentH = 1 + fh
			fl.stepH = fl.contentH + 1
		case FieldText, FieldCombo:
			fl.fieldH = 1
			fl.contentH = 2
			fl.stepH = 3
		default:
			fl.contentH = 1
			fl.stepH = 2
		}
		layouts[i] = fl
		totalRows += fl.stepH
	}
	if totalRows > 0 {
		totalRows-- // trim trailing gap after last visible item
	}
	fm.maxScroll = max(0, totalRows-viewH)

	if len(layouts) > 0 && (fm.focusDirty || fm.FocusIdx != fm.lastFocusIdx) {
		if fm.FocusIdx >= 0 && fm.FocusIdx < len(layouts) && layouts[fm.FocusIdx].visible {
			fl := layouts[fm.FocusIdx]
			topY := fl.startY
			if fl.hasSec {
				topY = fl.secY
			} else if fm.FocusIdx > 0 && fm.Fields[fm.FocusIdx-1].Kind == FieldSection && layouts[fm.FocusIdx-1].visible {
				secTop := layouts[fm.FocusIdx-1].startY
				if viewH <= 0 || fl.startY+fl.contentH-secTop <= viewH {
					topY = secTop
				}
			}
			if topY < fm.scrollY {
				fm.scrollY = topY
			} else if viewH > 0 && fl.startY+fl.contentH > fm.scrollY+viewH {
				fm.scrollY = fl.startY + fl.contentH - viewH
			}
		}
		fm.lastFocusIdx = fm.FocusIdx
		fm.focusDirty = false
	} else if fm.advRevealDirty {
		if fm.ShowAdvanced && firstAdvIdx >= 0 && viewH > 0 {
			advFl := layouts[firstAdvIdx]
			advEnd := advFl.startY + advFl.contentH
			if advEnd > fm.scrollY+viewH {
				want := advEnd - viewH
				if advToggleY >= 0 && want > advToggleY {
					want = advToggleY
				}
				if want > fm.scrollY {
					fm.scrollY = want
				}
			}
		}
		fm.advRevealDirty = false
	}
	fm.scrollY = max(0, min(fm.scrollY, fm.maxScroll))

	x := rect.X
	w := rect.W
	if rect.W > 2 {
		x = rect.X + 1
		w = rect.W - 2
	}
	hasScroll := fm.maxScroll > 0 && rect.W > 4 && viewH > 0
	if hasScroll {
		w = max(1, rect.W-3)
	}

	// Render collapsible Advanced Options toggle row if present.
	if advToggleY >= 0 {
		ay := rect.Y + advToggleY - fm.scrollY
		if ay >= rect.Y && ay < limitY {
			advID := modalID + ":toggle_advanced"
			hovered := fm.HoverID == advID
			lbl := fm.AdvancedLabel
			if lbl == "" {
				lbl = "Advanced Options"
			}
			arrow := "▸"
			detail := fmt.Sprintf("(%d hidden · Ctrl+O)", fm.advancedCount())
			if fm.ShowAdvanced {
				arrow = "▾"
				detail = "(Ctrl+O to collapse)"
			}
			rowBG := bg
			fg := th.Accent
			if hovered {
				rowBG = th.Surface2
				fg = th.TextPrimary
			}
			body.Fill(layout.Rect{X: x, Y: ay, W: w, H: 1}, ' ', tcell.StyleDefault.Background(rowBG))
			title := arrow + " " + lbl + " "
			used := body.DrawTextEllipsis(x, ay, w, title, tcell.StyleDefault.Foreground(fg).Background(rowBG).Bold(true))
			if used < w {
				used += body.DrawTextEllipsis(x+used, ay, w-used, detail, tcell.StyleDefault.Foreground(th.TextMuted).Background(rowBG))
			}
			if used+2 < w {
				body.DrawHLine(x+used+1, ay, w-used-1, '─', tcell.StyleDefault.Foreground(th.BorderSubtle).Background(rowBG))
			}
			if hm != nil {
				hm.Add(render.HitTarget{
					Rect:   layout.Rect{X: x, Y: ay, W: w, H: 1},
					Kind:   render.HitButton,
					ID:     advID,
					Data:   formHitData{modalID: modalID, action: "toggle_advanced"},
					ZIndex: bodyZ + 1,
				})
			}
		}
	}

	fm.dropdownAnchor = layout.Rect{}
	for i := range fm.Fields {
		fl := layouts[i]
		if !fl.visible {
			continue
		}
		if fl.hasSec {
			secY := rect.Y + fl.secY - fm.scrollY
			if secY >= rect.Y && secY < limitY {
				secTxt := strings.ToUpper(strings.TrimSpace(fm.Fields[i].Section)) + " "
				used := body.DrawTextEllipsis(x, secY, w, secTxt, tcell.StyleDefault.Foreground(th.TextMuted).Background(bg).Bold(true))
				if used+1 < w {
					body.DrawHLine(x+used, secY, w-used, '─', tcell.StyleDefault.Foreground(th.BorderSubtle).Background(bg))
				}
			}
		}
		sy := rect.Y + fl.startY - fm.scrollY
		if sy+fl.contentH <= rect.Y || sy >= limitY {
			continue
		}
		f := &fm.Fields[i]
		focused := i == fm.FocusIdx
		lblSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg)
		if focused {
			lblSt = tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
		}
		label := f.Label
		if f.Required {
			label += " *"
		}
		switch f.Kind {
		case FieldSection:
			if sy >= rect.Y && sy < limitY {
				secSt := tcell.StyleDefault.Foreground(th.Accent).Background(bg).Bold(true)
				prefix := "── " + f.Label
				pw := body.DrawTextEllipsis(x, sy, w, prefix, secSt)
				if pw+1 < w {
					body.DrawHLine(x+pw+1, sy, w-pw-1, '─', tcell.StyleDefault.Foreground(th.BorderSubtle).Background(bg))
				}
			}

		case FieldToggle:
			if sy >= rect.Y && sy < limitY {
				check := "[ ]"
				valSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg)
				if f.BoolValue {
					check = "[✓]"
					valSt = tcell.StyleDefault.Foreground(th.Success).Background(bg).Bold(true)
				}
				if focused {
					body.Fill(layout.Rect{X: x, Y: sy, W: w, H: 1}, ' ', th.SelectionStyle())
					valSt = th.SelectionStyle()
				}
				body.DrawTextEllipsis(x, sy, w, check+" "+label, valSt)
			}

		case FieldSelect:
			if sy >= rect.Y && sy < limitY {
				if f.Dropdown {
					fm.renderDropdownField(body, hm, modalID, x, sy, w, bodyZ, i, f, label, focused, lblSt, th)
				} else {
					cur := ""
					if f.OptionIdx >= 0 && f.OptionIdx < len(f.Options) {
						cur = f.Options[f.OptionIdx]
					}
					line := label + ": ◂ " + cur + " ▸"
					st := lblSt
					if focused {
						body.Fill(layout.Rect{X: x, Y: sy, W: w, H: 1}, ' ', th.SelectionStyle())
						st = th.SelectionStyle()
					}
					body.DrawTextEllipsis(x, sy, w, line, st)
				}
			}

		case FieldCombo:
			if sy >= rect.Y && sy < limitY {
				hdr := label
				if len(f.Options) > 1 {
					hdr += " (◂/▸ or type custom)"
				}
				body.DrawTextEllipsis(x, sy, w, hdr, lblSt)
			}
			inputY := sy + 1
			if inputY >= rect.Y && inputY < limitY {
				inBG := th.Surface2
				if focused {
					inBG = th.SurfaceAccent
				}
				inSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(inBG)
				body.Fill(layout.Rect{X: x, Y: inputY, W: w, H: 1}, ' ', inSt)
				textX := x + 1
				textW := max(1, w-2)
				if len(f.Options) > 1 && w >= 10 {
					arrSt := tcell.StyleDefault.Foreground(th.Accent).Background(inBG).Bold(true)
					body.DrawText(x, inputY, 3, " ◂ ", arrSt)
					body.DrawText(x+w-3, inputY, 3, " ▸ ", arrSt)
					if hm != nil {
						hm.Add(render.HitTarget{
							Rect:   layout.Rect{X: x, Y: inputY, W: 3, H: 1},
							Kind:   render.HitButton,
							ID:     modalID + ":combo_prev:" + f.ID,
							Index:  i,
							Data:   formHitData{modalID: modalID, action: "combo_prev", index: i},
							ZIndex: bodyZ + 2,
						})
						hm.Add(render.HitTarget{
							Rect:   layout.Rect{X: x + w - 3, Y: inputY, W: 3, H: 1},
							Kind:   render.HitButton,
							ID:     modalID + ":combo_next:" + f.ID,
							Index:  i,
							Data:   formHitData{modalID: modalID, action: "combo_next", index: i},
							ZIndex: bodyZ + 2,
						})
					}
					textX = x + 3
					textW = max(1, w-6)
				}
				val := f.input.Value()
				if val == "" && f.Placeholder != "" {
					body.DrawTextEllipsis(textX, inputY, textW, f.Placeholder, tcell.StyleDefault.Foreground(th.TextMuted).Background(inBG))
					if focused {
						body.SetIMEAnchor(textX, inputY)
					}
				} else {
					body.DrawTextEllipsis(textX, inputY, textW, val, inSt)
					if focused {
						col := render.MeasureWidth(string(f.input.Runes()[:f.input.Cursor()]))
						body.SetIMEAnchor(textX+min(max(0, textW-1), col), inputY)
					}
				}
			}

		case FieldText, FieldMultiline:
			if sy >= rect.Y && sy < limitY {
				body.DrawTextEllipsis(x, sy, w, label, lblSt)
			}
			inputY := sy + 1
			visTop := max(rect.Y, inputY)
			visBot := min(limitY, inputY+fl.fieldH)
			if visBot > visTop {
				inBG := th.Surface2
				if focused {
					inBG = th.SurfaceAccent
				}
				inSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(inBG)
				body.Fill(layout.Rect{X: x, Y: visTop, W: w, H: visBot - visTop}, ' ', inSt)

				if f.Kind == FieldMultiline && f.multi != nil {
					if inputY >= rect.Y {
						f.multi.Focused = focused
						mRect := layout.Rect{X: x + 1, Y: inputY, W: max(1, w-2), H: visBot - inputY}
						f.multi.Render(body.Sub(mRect), hm, mRect, th)
					}
				} else if inputY >= rect.Y && inputY < limitY {
					val := f.input.Value()
					if val == "" && f.Placeholder != "" {
						body.DrawTextEllipsis(x+1, inputY, max(1, w-2), f.Placeholder, tcell.StyleDefault.Foreground(th.TextMuted).Background(inBG))
						if focused {
							body.SetIMEAnchor(x+1, inputY)
						}
					} else {
						displayVal := val
						if f.Secret && !f.revealSecret {
							displayVal = strings.Repeat("•", len(f.input.Runes()))
						}
						body.DrawTextEllipsis(x+1, inputY, max(1, w-2), displayVal, inSt)
						if focused {
							col := f.input.Cursor()
							if !f.Secret || f.revealSecret {
								col = render.MeasureWidth(string(f.input.Runes()[:f.input.Cursor()]))
							}
							body.SetIMEAnchor(x+1+min(max(0, w-2), col), inputY)
						}
					}
				}
			}
		}

		hitTop := max(rect.Y, sy)
		hitBot := min(limitY, sy+fl.contentH)
		if hm != nil && hitBot > hitTop && f.Kind != FieldSection {
			hm.Add(render.HitTarget{
				Rect:   layout.Rect{X: x, Y: hitTop, W: w, H: hitBot - hitTop},
				Kind:   render.HitButton,
				ID:     modalID + ":field:" + f.ID,
				Index:  i,
				Data:   formHitData{modalID: modalID, action: "field", index: i},
				ZIndex: bodyZ + 1,
			})
		}
	}

	if hasScroll {
		sbRect := layout.Rect{X: rect.X + rect.W - 1, Y: rect.Y, W: 1, H: viewH}
		body.DrawScrollbar(sbRect, totalRows, viewH, fm.scrollY,
			tcell.StyleDefault.Foreground(th.BorderSubtle).Background(bg),
			tcell.StyleDefault.Foreground(th.Accent).Background(bg),
		)
	}

	bannerW := max(1, rect.X+rect.W-x)
	if rect.W > 2 {
		bannerW = rect.W - 2
	}
	if fm.Error != "" && btnRowY-1 >= rect.Y {
		errSt := tcell.StyleDefault.Foreground(th.Error).Background(bg).Bold(true)
		body.DrawTextEllipsis(x, btnRowY-1, bannerW, "✗ "+fm.Error, errSt)
	} else if fm.Status != "" && btnRowY-1 >= rect.Y {
		stColor := th.TextSecondary
		if fm.StatusTone != ToneNeutral {
			stColor = ToneColor(fm.StatusTone, th)
		}
		stStyle := tcell.StyleDefault.Foreground(stColor).Background(bg).Bold(fm.StatusTone == ToneSuccess || fm.StatusTone == ToneError)
		body.DrawTextEllipsis(x, btnRowY-1, bannerW, fm.Status, stStyle)
	}

	subID := modalID + ":submit"
	canID := modalID + ":cancel"
	bx := x
	endBtnX := rect.X + rect.W
	if rect.W > 2 {
		endBtnX = rect.X + rect.W - 1
	}
	if bx < endBtnX {
		bx += DrawButton(body, hm, bx, btnRowY, endBtnX-bx, ButtonSpec{
			ID:      subID,
			Label:   fm.SubmitLabel,
			Tone:    ToneAccent,
			Hovered: fm.HoverID == subID,
			Primary: true,
			ZIndex:  bodyZ + 2,
			Data:    formHitData{modalID: modalID, action: "submit"},
		}, th) + 1
	}
	for _, act := range fm.ExtraActions {
		if bx >= endBtnX {
			break
		}
		actID := modalID + ":extra:" + act.ID
		tone := act.Tone
		if tone == ToneNeutral {
			tone = ToneInfo
		}
		bx += DrawButton(body, hm, bx, btnRowY, endBtnX-bx, ButtonSpec{
			ID:      actID,
			Label:   act.Label,
			Tone:    tone,
			Hovered: fm.HoverID == actID,
			ZIndex:  bodyZ + 2,
			Data:    formHitData{modalID: modalID, action: "extra:" + act.ID},
		}, th) + 1
	}
	if bx < endBtnX {
		DrawButton(body, hm, bx, btnRowY, endBtnX-bx, ButtonSpec{
			ID:      canID,
			Label:   fm.CancelLabel,
			Tone:    ToneNeutral,
			Hovered: fm.HoverID == canID,
			ZIndex:  bodyZ + 2,
			Data:    formHitData{modalID: modalID, action: "cancel"},
		}, th)
	}
	if fm.dropdownOpen {
		fm.renderOpenDropdown(body, hm, rect, bodyZ, th)
	}
}
