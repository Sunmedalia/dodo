package kit

import (
	"strings"

	"dodo/internal/ui/render"
	"github.com/gdamore/tcell/v3"
)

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

// HandlePaste inserts pasted text into the focused text/multiline field.
func (fm *FormModal) HandlePaste(text string) bool {
	if fm == nil || text == "" || !fm.isFocusableField(fm.FocusIdx) {
		return false
	}
	f := &fm.Fields[fm.FocusIdx]
	if f.Kind == FieldText || f.Kind == FieldCombo {
		single := strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(text)
		if f.Kind == FieldCombo && !f.customEdit && f.OptionIdx == 0 && strings.EqualFold(strings.TrimSpace(f.input.Value()), "Default") {
			f.input.SetValue("")
		}
		if f.input.Insert(single) {
			if f.Kind == FieldCombo {
				f.Value = f.input.Value()
				f.OptionIdx = -1
				f.customEdit = true
				fm.notifyChange(f.ID)
			}
			fm.Error = ""
			return true
		}
		return false
	}
	if f.Kind == FieldMultiline && f.multi != nil {
		if f.multi.Insert(text) {
			fm.Error = ""
			return true
		}
		return false
	}
	return false
}

// HandleMouse focuses fields, toggles checkboxes/selects, scrolls, and handles Submit/Cancel.
func (fm *FormModal) HandleMouse(ev *tcell.EventMouse, hm *render.HitMap) FormResult {
	if fm == nil || ev == nil || hm == nil {
		return FormResult{}
	}
	x, y := ev.Position()
	btns := ev.Buttons()
	prevBtns := fm.lastMouseBtns
	fm.lastMouseBtns = btns
	if fm.WaitRelease {
		if btns&tcell.ButtonPrimary == 0 {
			fm.WaitRelease = false
		}
		return FormResult{Handled: true}
	}
	if btns&tcell.WheelUp != 0 {
		if fm.dropdownOpen && fm.dropdownFieldIdx >= 0 && fm.dropdownFieldIdx < len(fm.Fields) {
			if n := len(fm.Fields[fm.dropdownFieldIdx].Options); n > 0 {
				fm.dropdownSel = max(0, fm.dropdownSel-1)
				return FormResult{Handled: true}
			}
		}
		fm.scrollY = max(0, fm.scrollY-2)
		return FormResult{Handled: true}
	}
	if btns&tcell.WheelDown != 0 {
		if fm.dropdownOpen && fm.dropdownFieldIdx >= 0 && fm.dropdownFieldIdx < len(fm.Fields) {
			if n := len(fm.Fields[fm.dropdownFieldIdx].Options); n > 0 {
				fm.dropdownSel = min(n-1, fm.dropdownSel+1)
				return FormResult{Handled: true}
			}
		}
		fm.scrollY = min(fm.maxScroll, fm.scrollY+2)
		return FormResult{Handled: true}
	}
	target, ok := hm.Hit(x, y)
	if btns == tcell.ButtonNone {
		if ok {
			fm.HoverID = target.ID
		} else {
			fm.HoverID = ""
		}
		return FormResult{}
	}
	primaryPressed := btns&tcell.ButtonPrimary != 0 && prevBtns&tcell.ButtonPrimary == 0
	if !primaryPressed {
		return FormResult{Handled: true}
	}
	if !ok {
		return FormResult{Handled: true}
	}
	modalID := ""
	if fm.Modal != nil {
		modalID = fm.Modal.ID
	}
	if fh, isForm := target.Data.(formHitData); isForm && fh.modalID == modalID {
		if res, handled := fm.handleDropdownMouse(fh); handled {
			return res
		}
		switch fh.action {
		case "submit":
			return fm.trySubmit()
		case "cancel":
			return FormResult{Handled: true, Canceled: true}
		case "toggle_advanced":
			fm.toggleAdvanced(false)
			return FormResult{Handled: true}
		default:
			if strings.HasPrefix(fh.action, "extra:") {
				return FormResult{
					Handled:  true,
					ActionID: strings.TrimPrefix(fh.action, "extra:"),
					Values:   fm.Values(),
					Bools:    fm.Bools(),
				}
			}
		case "combo_prev", "combo_next":
			if fm.isFocusableField(fh.index) {
				fm.FocusIdx = fh.index
				fm.focusDirty = true
				f := &fm.Fields[fh.index]
				if f.Kind == FieldCombo && len(f.Options) > 0 {
					step := 1
					if fh.action == "combo_prev" {
						step = -1
					}
					if f.OptionIdx < 0 || f.OptionIdx >= len(f.Options) {
						if step < 0 {
							f.OptionIdx = len(f.Options) - 1
						} else {
							f.OptionIdx = 0
						}
					} else {
						f.OptionIdx = (f.OptionIdx + step + len(f.Options)) % len(f.Options)
					}
					f.Value = f.Options[f.OptionIdx]
					f.input.SetValue(f.Value)
					f.customEdit = false
					fm.Error = ""
					fm.notifyChange(f.ID)
				}
			}
			return FormResult{Handled: true}
		case "field":
			if fm.isFocusableField(fh.index) {
				fm.FocusIdx = fh.index
				fm.focusDirty = true
				f := &fm.Fields[fh.index]
				if f.Kind == FieldToggle {
					f.BoolValue = !f.BoolValue
					fm.notifyChange(f.ID)
				} else if f.Kind == FieldSelect && len(f.Options) > 0 {
					if f.Dropdown {
						if fm.dropdownOpen && fm.dropdownFieldIdx == fh.index {
							fm.closeDropdown()
						} else {
							fm.openDropdown(fh.index)
						}
					} else {
						f.OptionIdx = (f.OptionIdx + 1) % len(f.Options)
						f.Value = f.Options[f.OptionIdx]
						fm.notifyChange(f.ID)
					}
				}
			}
			return FormResult{Handled: true}
		}
	}
	if fm.dropdownOpen {
		fm.closeDropdown()
		return FormResult{Handled: true}
	}
	if fm.Modal != nil && fm.Modal.HandleMouse(ev, hm) {
		return FormResult{Handled: true, Canceled: true}
	}
	return FormResult{Handled: true}
}
