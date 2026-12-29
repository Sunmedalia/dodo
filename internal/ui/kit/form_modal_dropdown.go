package kit

import (
	"fmt"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"

	"github.com/gdamore/tcell/v3"
)

func (fm *FormModal) closeDropdown() {
	if fm == nil {
		return
	}
	fm.dropdownOpen = false
	fm.dropdownFieldIdx = -1
	fm.dropdownSel = 0
}

func (fm *FormModal) openDropdown(idx int) {
	if fm == nil || idx < 0 || idx >= len(fm.Fields) {
		return
	}
	f := &fm.Fields[idx]
	if f.Kind != FieldSelect || !f.Dropdown || len(f.Options) == 0 {
		return
	}
	fm.dropdownOpen = true
	fm.dropdownFieldIdx = idx
	sel := f.OptionIdx
	if sel < 0 || sel >= len(f.Options) {
		sel = 0
	}
	fm.dropdownSel = sel
}

func (fm *FormModal) applyDropdownSelection(idx int) {
	if fm == nil || fm.dropdownFieldIdx < 0 || fm.dropdownFieldIdx >= len(fm.Fields) {
		fm.closeDropdown()
		return
	}
	f := &fm.Fields[fm.dropdownFieldIdx]
	if idx >= 0 && idx < len(f.Options) {
		f.OptionIdx = idx
		f.Value = f.Options[idx]
		fm.Error = ""
		id := f.ID
		fm.closeDropdown()
		fm.notifyChange(id)
		return
	}
	fm.closeDropdown()
}

func (fm *FormModal) handleDropdownKey(name string) (FormResult, bool) {
	if fm == nil {
		return FormResult{}, false
	}
	if fm.dropdownOpen {
		if fm.dropdownFieldIdx < 0 || fm.dropdownFieldIdx >= len(fm.Fields) {
			fm.closeDropdown()
			return FormResult{Handled: true}, true
		}
		f := &fm.Fields[fm.dropdownFieldIdx]
		n := len(f.Options)
		if n == 0 {
			fm.closeDropdown()
			return FormResult{Handled: true}, true
		}
		switch name {
		case "escape":
			fm.closeDropdown()
			return FormResult{Handled: true}, true
		case "up", "k", "ctrl+p":
			fm.dropdownSel = (fm.dropdownSel - 1 + n) % n
			return FormResult{Handled: true}, true
		case "down", "j", "ctrl+n":
			fm.dropdownSel = (fm.dropdownSel + 1) % n
			return FormResult{Handled: true}, true
		case "home":
			fm.dropdownSel = 0
			return FormResult{Handled: true}, true
		case "end":
			fm.dropdownSel = n - 1
			return FormResult{Handled: true}, true
		case "enter", "space":
			fm.applyDropdownSelection(fm.dropdownSel)
			return FormResult{Handled: true}, true
		case "tab":
			fm.closeDropdown()
			fm.stepFocus(1)
			return FormResult{Handled: true}, true
		case "shift+tab":
			fm.closeDropdown()
			fm.stepFocus(-1)
			return FormResult{Handled: true}, true
		default:
			return FormResult{Handled: true}, true
		}
	}
	return FormResult{}, false
}

func (fm *FormModal) handleDropdownMouse(fh formHitData) (FormResult, bool) {
	switch fh.action {
	case "dropdown_toggle":
		if fm.dropdownOpen && fm.dropdownFieldIdx == fh.index {
			fm.closeDropdown()
			return FormResult{Handled: true}, true
		}
		if fm.isFocusableField(fh.index) {
			fm.FocusIdx = fh.index
			fm.focusDirty = true
			fm.openDropdown(fh.index)
		}
		return FormResult{Handled: true}, true
	case "dropdown_pick":
		fm.applyDropdownSelection(fh.index)
		return FormResult{Handled: true}, true
	case "dropdown_close":
		fm.closeDropdown()
		return FormResult{Handled: true}, true
	case "dropdown_frame":
		return FormResult{Handled: true}, true
	}
	return FormResult{}, false
}

func (fm *FormModal) renderDropdownField(
	body *render.Canvas,
	hm *render.HitMap,
	modalID string,
	x, sy, w, bodyZ, idx int,
	f *FormField,
	label string,
	focused bool,
	lblSt tcell.Style,
	th theme.Theme,
) {
	cur := ""
	if f.OptionIdx >= 0 && f.OptionIdx < len(f.Options) {
		cur = f.Options[f.OptionIdx]
	} else if f.Value != "" {
		cur = f.Value
	}
	prefix := label + ": "
	pw := render.MeasureWidth(prefix)
	if pw > max(4, w-10) {
		pw = max(4, w-10)
	}
	drawnPrefix := body.DrawTextEllipsis(x, sy, pw, prefix, lblSt)
	boxX := x + drawnPrefix
	boxW := max(6, w-drawnPrefix)

	isOpen := fm.dropdownOpen && fm.dropdownFieldIdx == idx
	if isOpen {
		fm.dropdownAnchor = layout.Rect{X: boxX, Y: sy, W: boxW, H: 1}
	}

	boxBG := th.Surface2
	if focused || isOpen {
		boxBG = th.SurfaceAccent
	}
	boxFG := th.TextPrimary
	boxSt := tcell.StyleDefault.Foreground(boxFG).Background(boxBG)
	if focused || isOpen {
		boxSt = boxSt.Bold(true)
	}
	body.Fill(layout.Rect{X: boxX, Y: sy, W: boxW, H: 1}, ' ', boxSt)

	arrow := "▾"
	if isOpen {
		arrow = "▴"
	}
	arrowW := 2 // arrow + trailing space
	valMaxW := max(1, boxW-arrowW-1)
	if cur != "" {
		body.DrawTextEllipsis(boxX+1, sy, valMaxW, cur, boxSt)
	}
	if boxW >= arrowW+1 {
		body.DrawText(boxX+boxW-arrowW, sy, arrowW, arrow+" ", tcell.StyleDefault.Foreground(th.Accent).Background(boxBG).Bold(true))
	}

	if hm != nil {
		hm.Add(render.HitTarget{
			Rect:   layout.Rect{X: boxX, Y: sy, W: boxW, H: 1},
			Kind:   render.HitButton,
			ID:     modalID + ":dropdown:" + f.ID,
			Index:  idx,
			Data:   formHitData{modalID: modalID, action: "dropdown_toggle", index: idx},
			ZIndex: bodyZ + 2,
		})
	}
}

func (fm *FormModal) renderOpenDropdown(body *render.Canvas, hm *render.HitMap, rect layout.Rect, bodyZ int, th theme.Theme) {
	if !fm.dropdownOpen || fm.dropdownFieldIdx < 0 || fm.dropdownFieldIdx >= len(fm.Fields) {
		return
	}
	f := &fm.Fields[fm.dropdownFieldIdx]
	if len(f.Options) == 0 || fm.dropdownAnchor.W <= 0 {
		return
	}
	modalID := ""
	if fm.Modal != nil {
		modalID = fm.Modal.ID
	}

	maxOptW := 0
	for _, opt := range f.Options {
		if w := render.MeasureWidth(opt); w > maxOptW {
			maxOptW = w
		}
	}
	popW := max(fm.dropdownAnchor.W, maxOptW+6)
	popW = min(popW, max(8, rect.W))
	popX := min(fm.dropdownAnchor.X, rect.X+rect.W-popW)
	if popX < rect.X {
		popX = rect.X
	}

	belowH := (rect.Y + rect.H) - (fm.dropdownAnchor.Y + 1)
	aboveH := fm.dropdownAnchor.Y - rect.Y
	wantH := min(len(f.Options)+2, 10)
	var popY, boxH int
	if belowH >= min(len(f.Options)+2, 5) || belowH >= aboveH {
		popY = fm.dropdownAnchor.Y + 1
		boxH = min(wantH, max(3, belowH))
	} else {
		boxH = min(wantH, max(3, aboveH))
		popY = max(rect.Y, fm.dropdownAnchor.Y-boxH)
	}
	popRect := layout.Rect{X: popX, Y: popY, W: popW, H: boxH}

	if hm != nil {
		hm.Add(render.HitTarget{
			Rect:   rect,
			Kind:   render.HitModal,
			ID:     modalID + ":dropdown_backdrop",
			Data:   formHitData{modalID: modalID, action: "dropdown_close"},
			ZIndex: bodyZ + 18,
		})
	}

	bg := th.PopupBG()
	fillSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	borderSt := tcell.StyleDefault.Foreground(th.Accent).Background(bg)
	inner := body.DrawBox(popRect, render.BoxOptions{
		Border:       render.BorderRounded,
		Focused:      true,
		BorderStyle:  borderSt,
		FocusedStyle: borderSt,
		Fill:         true,
		FillStyle:    fillSt,
	})
	if hm != nil {
		hm.Add(render.HitTarget{
			Rect:   popRect,
			Kind:   render.HitModal,
			ID:     modalID + ":dropdown_frame",
			Data:   formHitData{modalID: modalID, action: "dropdown_frame"},
			ZIndex: bodyZ + 19,
		})
	}
	if inner.W <= 0 || inner.H <= 0 {
		return
	}

	fm.dropdownSel = max(0, min(fm.dropdownSel, len(f.Options)-1))
	start := 0
	if fm.dropdownSel >= inner.H {
		start = fm.dropdownSel - inner.H + 1
	}
	if maxStart := max(0, len(f.Options)-inner.H); start > maxStart {
		start = maxStart
	}

	for r := 0; r < inner.H && start+r < len(f.Options); r++ {
		optIdx := start + r
		opt := f.Options[optIdx]
		rowRect := layout.Rect{X: inner.X, Y: inner.Y + r, W: inner.W, H: 1}
		st := fillSt
		if optIdx == fm.dropdownSel {
			st = th.SelectionStyle()
		}
		body.Fill(rowRect, ' ', st)
		prefix := "  "
		if optIdx == f.OptionIdx {
			prefix = "✓ "
		}
		body.DrawTextEllipsis(inner.X+1, inner.Y+r, max(1, inner.W-2), prefix+opt, st)
		if hm != nil {
			hm.Add(render.HitTarget{
				Rect:   rowRect,
				Kind:   render.HitButton,
				ID:     fmt.Sprintf("%s:dropdown_pick:%s:%d", modalID, f.ID, optIdx),
				Index:  optIdx,
				Data:   formHitData{modalID: modalID, action: "dropdown_pick", index: optIdx},
				ZIndex: bodyZ + 20,
			})
		}
	}
}
