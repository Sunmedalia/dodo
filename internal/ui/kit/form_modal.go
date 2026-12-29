package kit

import (
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/inputbuf"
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
	FieldSection
)

// FormField defines a single editable row inside a FormModal.
type FormField struct {
	ID          string
	Label       string
	Section     string
	Kind        FormFieldKind
	Placeholder string
	Value       string
	BoolValue   bool
	Options     []string
	OptionIdx   int
	Dropdown    bool
	Required    bool
	Secret      bool
	Advanced    bool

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
	ShowAdvanced            bool
	AdvancedLabel           string
	OnChange                func(fieldID string, fm *FormModal)
	Validate                func(values map[string]string, bools map[string]bool) string

	scrollY          int
	maxScroll        int
	lastFocusIdx     int
	focusDirty       bool
	advRevealDirty   bool
	lastMouseBtns    tcell.ButtonMask
	dropdownOpen     bool
	dropdownFieldIdx int
	dropdownSel      int
	dropdownAnchor   layout.Rect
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
	fm.Error = ""
	fm.Status = ""
	fm.StatusTone = ToneNeutral
	fm.ExtraActions = nil
	fm.ShowAdvanced = false
	fm.AdvancedLabel = ""
	fm.OnChange = nil
	fm.Validate = nil
	fm.Data = data
	fm.FocusIdx = fm.firstFocusableField()
	fm.scrollY = 0
	fm.maxScroll = 0
	fm.lastFocusIdx = fm.FocusIdx
	fm.focusDirty = true
	fm.advRevealDirty = false
	fm.lastMouseBtns = 0
	fm.WaitRelease = false
	fm.closeDropdown()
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
		if fm.dropdownOpen && fm.dropdownFieldIdx == i {
			if len(f.Options) == 0 {
				fm.closeDropdown()
			} else {
				fm.dropdownSel = max(0, min(f.OptionIdx, len(f.Options)-1))
			}
		}
		return
	}
}

func (fm *FormModal) notifyChange(fieldID string) {
	if fm != nil && fm.OnChange != nil && fieldID != "" {
		fm.OnChange(fieldID, fm)
	}
}

func (fm *FormModal) isFocusableField(idx int) bool {
	if fm == nil || idx < 0 || idx >= len(fm.Fields) {
		return false
	}
	f := fm.Fields[idx]
	return f.Kind != FieldSection && (!f.Advanced || fm.ShowAdvanced)
}

func (fm *FormModal) firstFocusableField() int {
	if fm == nil {
		return -1
	}
	for i := range fm.Fields {
		if fm.isFocusableField(i) {
			return i
		}
	}
	return -1
}

func (fm *FormModal) hasAdvancedFields() bool {
	if fm == nil {
		return false
	}
	for i := range fm.Fields {
		if fm.Fields[i].Advanced && fm.Fields[i].Kind != FieldSection {
			return true
		}
	}
	return false
}

func (fm *FormModal) advancedCount() int {
	n := 0
	for i := range fm.Fields {
		if fm.Fields[i].Advanced && fm.Fields[i].Kind != FieldSection {
			n++
		}
	}
	return n
}

func (fm *FormModal) stepFocus(delta int) {
	if fm == nil || len(fm.Fields) == 0 || delta == 0 {
		return
	}
	fm.closeDropdown()
	n := len(fm.Fields)
	if !fm.isFocusableField(fm.FocusIdx) {
		if first := fm.firstFocusableField(); first >= 0 {
			fm.FocusIdx = first
			fm.focusDirty = true
		}
		return
	}
	cur := fm.FocusIdx
	for step := 1; step <= n; step++ {
		cand := (cur + delta*step + n*step) % n
		if fm.isFocusableField(cand) {
			fm.FocusIdx = cand
			fm.focusDirty = true
			return
		}
	}
}

func (fm *FormModal) toggleAdvanced(focusFirst bool) {
	if !fm.hasAdvancedFields() {
		return
	}
	fm.ShowAdvanced = !fm.ShowAdvanced
	if fm.ShowAdvanced {
		if focusFirst {
			for i := range fm.Fields {
				if fm.Fields[i].Advanced && fm.Fields[i].Kind != FieldSection {
					fm.FocusIdx = i
					fm.focusDirty = true
					return
				}
			}
		}
		// Clicking the Advanced toggle expands in place without snapping scrollY
		// back to FocusIdx; nudge only enough to show the newly revealed fields.
		fm.advRevealDirty = true
		return
	}
	fm.advRevealDirty = false
	if fm.FocusIdx >= 0 && fm.FocusIdx < len(fm.Fields) && fm.Fields[fm.FocusIdx].Advanced {
		for i := len(fm.Fields) - 1; i >= 0; i-- {
			if fm.isFocusableField(i) {
				fm.FocusIdx = i
				fm.focusDirty = true
				return
			}
		}
		fm.FocusIdx = -1
	}
}

type formHitData struct {
	modalID string
	action  string // "field" | "submit" | "cancel" | "toggle_advanced" | "extra:<id>"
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
			if f.Advanced {
				fm.ShowAdvanced = true
			}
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
	if res, handled := fm.handleDropdownKey(name); handled {
		return res
	}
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
	case "ctrl+o":
		if fm.hasAdvancedFields() {
			fm.toggleAdvanced(true)
			return FormResult{Handled: true}
		}
	case "tab":
		fm.stepFocus(1)
		return FormResult{Handled: true}
	case "shift+tab":
		fm.stepFocus(-1)
		return FormResult{Handled: true}
	}

	if len(fm.Fields) == 0 {
		if name == "enter" {
			return fm.trySubmit()
		}
		return FormResult{Handled: true}
	}
	if !fm.isFocusableField(fm.FocusIdx) {
		fm.FocusIdx = fm.firstFocusableField()
	}
	if !fm.isFocusableField(fm.FocusIdx) {
		if name == "enter" {
			return fm.trySubmit()
		}
		return FormResult{Handled: true}
	}
	f := &fm.Fields[fm.FocusIdx]
	switch f.Kind {
	case FieldToggle:
		switch name {
		case "space", "left", "right":
			f.BoolValue = !f.BoolValue
			fm.notifyChange(f.ID)
			return FormResult{Handled: true}
		case "up":
			fm.stepFocus(-1)
			return FormResult{Handled: true}
		case "down":
			fm.stepFocus(1)
			return FormResult{Handled: true}
		case "enter":
			return fm.trySubmit()
		}
	case FieldSelect:
		if f.Dropdown {
			switch name {
			case "enter", "space":
				if len(f.Options) > 0 {
					fm.openDropdown(fm.FocusIdx)
					return FormResult{Handled: true}
				}
				if name == "enter" {
					return fm.trySubmit()
				}
				return FormResult{Handled: true}
			case "left", "h":
				if len(f.Options) > 0 {
					f.OptionIdx = (f.OptionIdx - 1 + len(f.Options)) % len(f.Options)
					f.Value = f.Options[f.OptionIdx]
					fm.notifyChange(f.ID)
				}
				return FormResult{Handled: true}
			case "right", "l":
				if len(f.Options) > 0 {
					f.OptionIdx = (f.OptionIdx + 1) % len(f.Options)
					f.Value = f.Options[f.OptionIdx]
					fm.notifyChange(f.ID)
				}
				return FormResult{Handled: true}
			case "up":
				fm.stepFocus(-1)
				return FormResult{Handled: true}
			case "down":
				fm.stepFocus(1)
				return FormResult{Handled: true}
			}
			return FormResult{Handled: true}
		}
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
			fm.stepFocus(-1)
			return FormResult{Handled: true}
		case "down":
			fm.stepFocus(1)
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
			fm.stepFocus(-1)
			return FormResult{Handled: true}
		case "down":
			fm.stepFocus(1)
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
			fm.stepFocus(-1)
			return FormResult{Handled: true}
		case "down":
			fm.stepFocus(1)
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
