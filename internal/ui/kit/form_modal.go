package kit

import (
	"strings"

	"dodo/internal/ui/inputbuf"
	"dodo/internal/ui/render"
	"github.com/gdamore/tcell/v3"
)

// FormFieldKind selects the input widget for a FormField.
type FormFieldKind uint8

const (
	FieldText FormFieldKind = iota
	FieldMultiline
	FieldToggle
	FieldSelect
	FieldCombo
)

// FormField defines a single editable row inside a FormModal.
type FormField struct {
	ID          string
	Label       string
	Kind        FormFieldKind
	Placeholder string
	Value       string
	BoolValue   bool
	Options     []string
	OptionIdx   int
	Required    bool
	Secret      bool

	revealSecret bool
	customEdit   bool
	input        inputbuf.TextInput
	multi        *MultilineComposer
}

// FormAction defines an optional secondary action button rendered beside
// Submit/Cancel inside a FormModal (for example "Test (Ctrl+E)" or "Fetch (Ctrl+F)").
type FormAction struct {
	ID    string
	Label string
	Key   string // normalized key name, e.g. "ctrl+e", "ctrl+f", "ctrl+l"
	Tone  BadgeTone
}

// FormResult describes the outcome of handling an event in FormModal.
type FormResult struct {
	Handled   bool
	Submitted bool
	Canceled  bool
	ActionID  string
	Values    map[string]string
	Bools     map[string]bool
}

// FormModal renders a centered multi-field form dialog supporting text,
// multiline text, boolean toggle, and cycle-select fields with validation.
type FormModal struct {
	Modal                   *Modal
	Fields                  []FormField
	FocusIdx                int
	SubmitLabel             string
	CancelLabel             string
	ExtraActions            []FormAction
	Error                   string
	Status                  string
	StatusTone              BadgeTone
	HoverID                 string
	Data                    any
	WaitRelease             bool
	MultilineNewlineOnEnter bool
	OnChange                func(fieldID string, fm *FormModal)
	Validate                func(values map[string]string, bools map[string]bool) string

	scrollY       int
	maxScroll     int
	lastFocusIdx  int
	focusDirty    bool
	lastMouseBtns tcell.ButtonMask
}

// NewFormModal constructs a centered FormModal with standard keyboard hints.
func NewFormModal(id, title string) *FormModal {
	m := NewModal(id, title)
	m.WidthPct = 62
	m.HeightPct = 60
	m.MinWidth = 44
	m.MaxWidth = 84
	m.MinHeight = 10
	m.MaxHeight = 28
	m.FooterHints = []KeyHint{
		{Key: "Tab", Label: "Next Field"},
		{Key: "Enter", Label: "Submit"},
		{Key: "Esc", Label: "Cancel"},
	}
	return &FormModal{
		Modal:       m,
		SubmitLabel: "Submit",
		CancelLabel: "Cancel",
	}
}

// Open initializes fields, syncs text input buffers, and resets focus/error.
func (fm *FormModal) Open(title, submitLabel string, fields []FormField, data any) {
	if fm == nil {
		return
	}
	modalID := ""
	if fm.Modal != nil {
		fm.Modal.Title = title
		modalID = fm.Modal.ID
	}
	if submitLabel != "" {
		fm.SubmitLabel = submitLabel
	} else {
		fm.SubmitLabel = "Submit"
	}
	fm.Fields = make([]FormField, len(fields))
	for i, f := range fields {
		switch f.Kind {
		case FieldText:
			f.input.SetValue(f.Value)
		case FieldMultiline:
			mc := NewMultilineComposer(modalID + ":multi:" + f.ID)
			mc.Prompt = ""
			mc.Placeholder = f.Placeholder
			mc.SetValue(f.Value)
			f.multi = mc
		case FieldSelect:
			if len(f.Options) > 0 {
				if f.Value != "" {
					for idx, opt := range f.Options {
						if opt == f.Value {
							f.OptionIdx = idx
							break
						}
					}
				}
				if f.OptionIdx < 0 || f.OptionIdx >= len(f.Options) {
					f.OptionIdx = 0
				}
				f.Value = f.Options[f.OptionIdx]
			}
		case FieldCombo:
			f.OptionIdx = -1
			f.customEdit = false
			if f.Value == "" && len(f.Options) > 0 {
				f.OptionIdx = 0
				f.Value = f.Options[0]
			} else if f.Value != "" {
				matched := false
				for idx, opt := range f.Options {
					if opt == f.Value {
						f.OptionIdx = idx
						matched = true
						break
					}
				}
				if !matched {
					f.customEdit = true
				}
			}
			f.input.SetValue(f.Value)
		}
		fm.Fields[i] = f
	}
	fm.FocusIdx = 0
	fm.Error = ""
	fm.Status = ""
	fm.StatusTone = ToneNeutral
	fm.ExtraActions = nil
	fm.OnChange = nil
	fm.Validate = nil
	fm.Data = data
	fm.scrollY = 0
	fm.maxScroll = 0
	fm.lastFocusIdx = 0
	fm.focusDirty = true
	fm.lastMouseBtns = 0
	fm.WaitRelease = false
}

// Values returns the current string values keyed by field ID.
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

// FieldValue returns the current string value of fieldID.
func (fm *FormModal) FieldValue(fieldID string) string {
	if fm == nil {
		return ""
	}
	return fm.Values()[fieldID]
}

// SetFieldValue updates a field's value in place (for FieldText, FieldMultiline, FieldSelect).
func (fm *FormModal) SetFieldValue(fieldID, value string) {
	if fm == nil {
		return
	}
	for i := range fm.Fields {
		f := &fm.Fields[i]
		if f.ID != fieldID {
			continue
		}
		f.Value = value
		switch f.Kind {
		case FieldText:
			f.input.SetValue(value)
		case FieldMultiline:
			if f.multi != nil {
				f.multi.SetValue(value)
			}
		case FieldSelect:
			for idx, opt := range f.Options {
				if opt == value {
					f.OptionIdx = idx
					break
				}
			}
		case FieldCombo:
			f.input.SetValue(value)
			f.OptionIdx = -1
			f.customEdit = value != ""
			for idx, opt := range f.Options {
				if opt == value {
					f.OptionIdx = idx
					f.customEdit = false
					break
				}
			}
		}
		return
	}
}

// SetFieldPlaceholder updates a text/multiline field's placeholder hint in place.
func (fm *FormModal) SetFieldPlaceholder(fieldID, placeholder string) {
	if fm == nil {
		return
	}
	for i := range fm.Fields {
		f := &fm.Fields[i]
		if f.ID != fieldID {
			continue
		}
		f.Placeholder = placeholder
		if f.Kind == FieldMultiline && f.multi != nil {
			f.multi.Placeholder = placeholder
		}
		return
	}
}

// SetStatus sets an inline status banner message (cleared automatically on Error).
func (fm *FormModal) SetStatus(msg string, tone BadgeTone) {
	if fm == nil {
		return
	}
	fm.Status = msg
	fm.StatusTone = tone
}

// SetFieldOptions updates a FieldSelect or FieldCombo option list in place, preserving the current selection or typed value when present.
func (fm *FormModal) SetFieldOptions(fieldID string, options []string, preserveValue bool) {
	if fm == nil {
		return
	}
	for i := range fm.Fields {
		f := &fm.Fields[i]
		if f.ID != fieldID {
			continue
		}
		if f.Kind == FieldCombo {
			prev := ""
			if preserveValue {
				prev = f.input.Value()
			}
			f.Options = append([]string(nil), options...)
			f.OptionIdx = -1
			if prev == "" && len(f.Options) > 0 {
				f.OptionIdx = 0
				f.Value = f.Options[0]
				f.input.SetValue(f.Value)
				f.customEdit = false
				return
			}
			matched := false
			for idx, opt := range f.Options {
				if opt == prev {
					f.OptionIdx = idx
					f.customEdit = false
					matched = true
					break
				}
			}
			f.Value = prev
			if !matched && prev != "" {
				f.customEdit = true
			}
			return
		}
		prev := ""
		if preserveValue && f.OptionIdx >= 0 && f.OptionIdx < len(f.Options) {
			prev = f.Options[f.OptionIdx]
		} else if preserveValue {
			prev = f.Value
		}
		f.Options = append([]string(nil), options...)
		f.OptionIdx = 0
		if len(f.Options) > 0 {
			for idx, opt := range f.Options {
				if opt == prev {
					f.OptionIdx = idx
					break
				}
			}
			f.Value = f.Options[f.OptionIdx]
		} else {
			f.Value = ""
		}
		return
	}
}

func (fm *FormModal) notifyChange(fieldID string) {
	if fm != nil && fm.OnChange != nil && fieldID != "" {
		fm.OnChange(fieldID, fm)
	}
}

type formHitData struct {
	modalID string
	action  string // "field" | "submit" | "cancel"
	index   int
}

func (fm *FormModal) trySubmit() FormResult {
	for i := range fm.Fields {
		f := &fm.Fields[i]
		if !f.Required {
			continue
		}
		val := f.input.Value()
		if f.Kind == FieldMultiline && f.multi != nil {
			val = f.multi.FullText()
		}
		if (f.Kind == FieldText || f.Kind == FieldMultiline || f.Kind == FieldCombo) && strings.TrimSpace(val) == "" {
			fm.Error = f.Label + " is required"
			fm.FocusIdx = i
			fm.focusDirty = true
			return FormResult{Handled: true}
		}
	}
	vals := fm.Values()
	bools := fm.Bools()
	if fm.Validate != nil {
		if errMsg := strings.TrimSpace(fm.Validate(vals, bools)); errMsg != "" {
			fm.Error = errMsg
			return FormResult{Handled: true}
		}
	}
	fm.Error = ""
	return FormResult{
		Handled:   true,
		Submitted: true,
		Values:    vals,
		Bools:     bools,
	}
}

// HandleKey processes field navigation, editing, toggling, validation, and submission.
func (fm *FormModal) HandleKey(ev *tcell.EventKey) FormResult {
	if fm == nil || ev == nil {
		return FormResult{}
	}
	name := NormalizeKey(ev)
	for _, act := range fm.ExtraActions {
		if act.Key != "" && strings.EqualFold(act.Key, name) {
			return FormResult{
				Handled:  true,
				ActionID: act.ID,
				Values:   fm.Values(),
				Bools:    fm.Bools(),
			}
		}
	}
	switch name {
	case "escape":
		return FormResult{Handled: true, Canceled: true}
	case "ctrl+s":
		return fm.trySubmit()
	case "tab":
		if len(fm.Fields) > 0 {
			fm.FocusIdx = (fm.FocusIdx + 1) % len(fm.Fields)
		}
		return FormResult{Handled: true}
	case "shift+tab":
		if len(fm.Fields) > 0 {
			fm.FocusIdx = (fm.FocusIdx - 1 + len(fm.Fields)) % len(fm.Fields)
		}
		return FormResult{Handled: true}
	}

	if len(fm.Fields) == 0 {
		if name == "enter" {
			return fm.trySubmit()
		}
		return FormResult{Handled: true}
	}
	f := &fm.Fields[max(0, min(fm.FocusIdx, len(fm.Fields)-1))]
	switch f.Kind {
	case FieldToggle:
		switch name {
		case "space", "left", "right":
			f.BoolValue = !f.BoolValue
			fm.notifyChange(f.ID)
			return FormResult{Handled: true}
		case "up":
			fm.FocusIdx = (fm.FocusIdx - 1 + len(fm.Fields)) % len(fm.Fields)
			return FormResult{Handled: true}
		case "down":
			fm.FocusIdx = (fm.FocusIdx + 1) % len(fm.Fields)
			return FormResult{Handled: true}
		case "enter":
			return fm.trySubmit()
		}
	case FieldSelect:
		switch name {
		case "left", "h":
			if len(f.Options) > 0 {
				f.OptionIdx = (f.OptionIdx - 1 + len(f.Options)) % len(f.Options)
				f.Value = f.Options[f.OptionIdx]
				fm.notifyChange(f.ID)
			}
			return FormResult{Handled: true}
		case "right", "l", "space":
			if len(f.Options) > 0 {
				f.OptionIdx = (f.OptionIdx + 1) % len(f.Options)
				f.Value = f.Options[f.OptionIdx]
				fm.notifyChange(f.ID)
			}
			return FormResult{Handled: true}
		case "up":
			fm.FocusIdx = (fm.FocusIdx - 1 + len(fm.Fields)) % len(fm.Fields)
			return FormResult{Handled: true}
		case "down":
			fm.FocusIdx = (fm.FocusIdx + 1) % len(fm.Fields)
			return FormResult{Handled: true}
		case "enter":
			return fm.trySubmit()
		}
	case FieldCombo:
		cycleCombo := func(step int) {
			if len(f.Options) == 0 {
				return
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
		switch name {
		case "enter":
			return fm.trySubmit()
		case "up":
			fm.FocusIdx = (fm.FocusIdx - 1 + len(fm.Fields)) % len(fm.Fields)
			return FormResult{Handled: true}
		case "down":
			fm.FocusIdx = (fm.FocusIdx + 1) % len(fm.Fields)
			return FormResult{Handled: true}
		case "ctrl+p", "alt+left":
			cycleCombo(-1)
			return FormResult{Handled: true}
		case "ctrl+n", "alt+right":
			cycleCombo(1)
			return FormResult{Handled: true}
		case "left":
			if !f.customEdit && len(f.Options) > 1 {
				cycleCombo(-1)
				return FormResult{Handled: true}
			}
			f.input.HandleKey(ev, name)
			return FormResult{Handled: true}
		case "right":
			if !f.customEdit && len(f.Options) > 1 {
				cycleCombo(1)
				return FormResult{Handled: true}
			}
			f.input.HandleKey(ev, name)
			return FormResult{Handled: true}
		default:
			isPrintable := ev.Key() == tcell.KeyRune && ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 && ev.Str() != ""
			if isPrintable && !f.customEdit && f.OptionIdx == 0 && strings.EqualFold(strings.TrimSpace(f.input.Value()), "Default") {
				f.input.SetValue("")
			}
			if _, changed := f.input.HandleKey(ev, name); changed {
				f.Value = f.input.Value()
				f.OptionIdx = -1
				f.customEdit = true
				for idx, opt := range f.Options {
					if opt == f.Value {
						f.OptionIdx = idx
						break
					}
				}
				fm.Error = ""
				fm.notifyChange(f.ID)
			}
			return FormResult{Handled: true}
		}
	case FieldText:
		switch name {
		case "enter":
			return fm.trySubmit()
		case "ctrl+t":
			if f.Secret {
				f.revealSecret = !f.revealSecret
			}
			return FormResult{Handled: true}
		case "up":
			fm.FocusIdx = (fm.FocusIdx - 1 + len(fm.Fields)) % len(fm.Fields)
			return FormResult{Handled: true}
		case "down":
			fm.FocusIdx = (fm.FocusIdx + 1) % len(fm.Fields)
			return FormResult{Handled: true}
		default:
			if _, changed := f.input.HandleKey(ev, name); changed {
				fm.Error = ""
				fm.notifyChange(f.ID)
			}
			return FormResult{Handled: true}
		}
	case FieldMultiline:
		if f.multi == nil {
			return FormResult{Handled: true}
		}
		// Intercept bare Enter BEFORE f.multi.HandleKey so MultilineComposer.Submit()
		// does not Clear() the field buffer before fm.trySubmit() reads FullText().
		if name == "enter" {
			if fm.MultilineNewlineOnEnter {
				if f.multi.Insert("\n") {
					fm.Error = ""
				}
				return FormResult{Handled: true}
			}
			return fm.trySubmit()
		}
		act := f.multi.HandleKey(ev)
		if act.Submitted {
			return fm.trySubmit()
		}
		if act.Changed {
			fm.Error = ""
		}
		return FormResult{Handled: true}
	}
	return FormResult{Handled: true}
}

// HandlePaste inserts pasted text into the focused text/multiline field.
func (fm *FormModal) HandlePaste(text string) bool {
	if fm == nil || text == "" || len(fm.Fields) == 0 {
		return false
	}
	f := &fm.Fields[max(0, min(fm.FocusIdx, len(fm.Fields)-1))]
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
		fm.scrollY = max(0, fm.scrollY-2)
		return FormResult{Handled: true}
	}
	if btns&tcell.WheelDown != 0 {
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
	if fh, isForm := target.Data.(formHitData); isForm && fh.modalID == fm.Modal.ID {
		switch fh.action {
		case "submit":
			return fm.trySubmit()
		case "cancel":
			return FormResult{Handled: true, Canceled: true}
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
			if fh.index >= 0 && fh.index < len(fm.Fields) {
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
			if fh.index >= 0 && fh.index < len(fm.Fields) {
				fm.FocusIdx = fh.index
				fm.focusDirty = true
				f := &fm.Fields[fh.index]
				if f.Kind == FieldToggle {
					f.BoolValue = !f.BoolValue
					fm.notifyChange(f.ID)
				} else if f.Kind == FieldSelect && len(f.Options) > 0 {
					f.OptionIdx = (f.OptionIdx + 1) % len(f.Options)
					f.Value = f.Options[f.OptionIdx]
					fm.notifyChange(f.ID)
				}
			}
			return FormResult{Handled: true}
		}
	}
	if fm.Modal != nil && fm.Modal.HandleMouse(ev, hm) {
		return FormResult{Handled: true, Canceled: true}
	}
	return FormResult{Handled: true}
}
