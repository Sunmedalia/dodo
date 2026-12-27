package kit

import (
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func (fm *FormModal) isFocusableField(idx int) bool {
	if fm == nil || idx < 0 || idx >= len(fm.Fields) {
		return false
	}
	return fm.Fields[idx].Kind != FieldSection
}

// Values returns the current string values keyed by field ID (excluding FieldSection).
func (fm *FormModal) Values() map[string]string {
	out := make(map[string]string, len(fm.Fields))
	for i := range fm.Fields {
		f := &fm.Fields[i]
		switch f.Kind {
		case FieldText, FieldCombo:
			out[f.ID] = f.input.Value()
		case FieldMultiline:
			if f.multi != nil {
				out[f.ID] = f.multi.FullText()
			} else {
				out[f.ID] = f.Value
			}
		case FieldSelect:
			if f.OptionIdx >= 0 && f.OptionIdx < len(f.Options) {
				out[f.ID] = f.Options[f.OptionIdx]
			} else {
				out[f.ID] = f.Value
			}
		case FieldToggle:
			if f.BoolValue {
				out[f.ID] = "true"
			} else {
				out[f.ID] = "false"
			}
		}
	}
	return out
}

// Bools returns the current boolean values of toggle fields keyed by field ID.
func (fm *FormModal) Bools() map[string]bool {
	out := make(map[string]bool)
	for i := range fm.Fields {
		if fm.Fields[i].Kind == FieldToggle {
			out[fm.Fields[i].ID] = fm.Fields[i].BoolValue
		}
	}
	return out
}

func (fm *FormModal) firstFocusableField() int {
	if fm == nil {
		return 0
	}
	for i := range fm.Fields {
		if fm.Fields[i].Kind != FieldSection {
			return i
		}
	}
	return 0
}

func (fm *FormModal) stepFocus(delta int) {
	if fm == nil || len(fm.Fields) == 0 || delta == 0 {
		return
	}
	n := len(fm.Fields)
	cur := fm.FocusIdx
	if cur < 0 || cur >= n {
		cur = fm.firstFocusableField()
	}
	for step := 1; step <= n; step++ {
		cand := (cur + delta*step + n*step) % n
		if fm.Fields[cand].Kind != FieldSection {
			fm.FocusIdx = cand
			fm.focusDirty = true
			return
		}
	}
}

// Render paints all form fields, validation banner, and Submit/Cancel buttons.
func (fm *FormModal) Render(c *render.Canvas, hm *render.HitMap, th theme.Theme) {
	if fm == nil || fm.Modal == nil || c == nil {
		return
	}
	if len(fm.Fields) > 0 {
		fm.FocusIdx = max(0, min(fm.FocusIdx, len(fm.Fields)-1))
		if !fm.isFocusableField(fm.FocusIdx) {
			fm.FocusIdx = fm.firstFocusableField()
		}
	}

	// Auto-size height to fit fields comfortably.
	rows := 4 // spacing + buttons
	for _, f := range fm.Fields {
		switch f.Kind {
		case FieldMultiline:
			rows += 5
		case FieldText, FieldCombo:
			rows += 3
		default:
			rows += 2
		}
	}
	hasBanner := fm.Error != "" || fm.Status != ""
	if hasBanner {
		rows += 2
	}
	fm.Modal.Height = min(max(10, rows+4), 28)

	bodyZ := fm.Modal.BodyZIndex()
	bg := th.PopupBG()
	fm.Modal.Render(c, hm, th, func(body *render.Canvas, hm *render.HitMap, rect layout.Rect) {
		if rect.W <= 0 || rect.H <= 0 {
			return
		}
		btnRowY := rect.Y + rect.H - 1
		limitY := btnRowY - 1
		if hasBanner {
			limitY--
		}
		viewH := max(0, limitY-rect.Y)

		type fieldLayout struct {
			startY   int
			contentH int
			stepH    int
			fieldH   int
		}
		layouts := make([]fieldLayout, len(fm.Fields))
		totalRows := 0
		for i, f := range fm.Fields {
			fl := fieldLayout{startY: totalRows}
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
			totalRows-- // trim trailing gap after last field
		}
		fm.maxScroll = max(0, totalRows-viewH)

		if len(layouts) > 0 && (fm.focusDirty || fm.FocusIdx != fm.lastFocusIdx) {
			fl := layouts[fm.FocusIdx]
			targetTop := fl.startY
			if fm.FocusIdx > 0 && fm.Fields[fm.FocusIdx-1].Kind == FieldSection {
				secTop := layouts[fm.FocusIdx-1].startY
				if viewH <= 0 || fl.startY+fl.contentH-secTop <= viewH {
					targetTop = secTop
				}
			}
			if targetTop < fm.scrollY {
				fm.scrollY = targetTop
			} else if viewH > 0 && fl.startY+fl.contentH > fm.scrollY+viewH {
				fm.scrollY = fl.startY + fl.contentH - viewH
			}
			fm.lastFocusIdx = fm.FocusIdx
			fm.focusDirty = false
		}
		fm.scrollY = max(0, min(fm.scrollY, fm.maxScroll))

		x := rect.X + 1
		hasScroll := fm.maxScroll > 0 && rect.W > 4 && viewH > 0
		w := max(1, rect.W-2)
		if hasScroll {
			w = max(1, rect.W-3)
		}

		for i := range fm.Fields {
			fl := layouts[i]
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
								ID:     fm.Modal.ID + ":combo_prev:" + f.ID,
								Index:  i,
								Data:   formHitData{modalID: fm.Modal.ID, action: "combo_prev", index: i},
								ZIndex: bodyZ + 2,
							})
							hm.Add(render.HitTarget{
								Rect:   layout.Rect{X: x + w - 3, Y: inputY, W: 3, H: 1},
								Kind:   render.HitButton,
								ID:     fm.Modal.ID + ":combo_next:" + f.ID,
								Index:  i,
								Data:   formHitData{modalID: fm.Modal.ID, action: "combo_next", index: i},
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
					ID:     fm.Modal.ID + ":field:" + f.ID,
					Index:  i,
					Data:   formHitData{modalID: fm.Modal.ID, action: "field", index: i},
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

		if fm.Error != "" && btnRowY-1 >= rect.Y {
			errSt := tcell.StyleDefault.Foreground(th.Error).Background(bg).Bold(true)
			body.DrawTextEllipsis(x, btnRowY-1, max(1, rect.W-2), "✗ "+fm.Error, errSt)
		} else if fm.Status != "" && btnRowY-1 >= rect.Y {
			stColor := th.TextSecondary
			if fm.StatusTone != ToneNeutral {
				stColor = ToneColor(fm.StatusTone, th)
			}
			stStyle := tcell.StyleDefault.Foreground(stColor).Background(bg).Bold(fm.StatusTone == ToneSuccess || fm.StatusTone == ToneError)
			body.DrawTextEllipsis(x, btnRowY-1, max(1, rect.W-2), fm.Status, stStyle)
		}

		subID := fm.Modal.ID + ":submit"
		canID := fm.Modal.ID + ":cancel"
		bx := x
		endBtnX := rect.X + rect.W - 1
		bx += DrawButton(body, hm, bx, btnRowY, max(1, endBtnX-bx), ButtonSpec{
			ID:      subID,
			Label:   fm.SubmitLabel,
			Tone:    ToneAccent,
			Hovered: fm.HoverID == subID,
			Primary: true,
			ZIndex:  bodyZ + 2,
			Data:    formHitData{modalID: fm.Modal.ID, action: "submit"},
		}, th) + 1
		for _, act := range fm.ExtraActions {
			if bx >= endBtnX {
				break
			}
			actID := fm.Modal.ID + ":extra:" + act.ID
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
				Data:    formHitData{modalID: fm.Modal.ID, action: "extra:" + act.ID},
			}, th) + 1
		}
		if bx < endBtnX {
			DrawButton(body, hm, bx, btnRowY, endBtnX-bx, ButtonSpec{
				ID:      canID,
				Label:   fm.CancelLabel,
				Tone:    ToneNeutral,
				Hovered: fm.HoverID == canID,
				ZIndex:  bodyZ + 2,
				Data:    formHitData{modalID: fm.Modal.ID, action: "cancel"},
			}, th)
		}
	})
}
