package kit

import (
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/tui/composer"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// FormFieldKind selects the input widget for a FormField.
type FormFieldKind uint8

const (
	FieldText FormFieldKind = iota
	FieldMultiline
	FieldToggle
	FieldSelect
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
	input        composer.TextInput
	multi        *MultilineComposer
}

// FormResult describes the outcome of handling an event in FormModal.
type FormResult struct {
	Handled   bool
	Submitted bool
	Canceled  bool
	Values    map[string]string
	Bools     map[string]bool
}

// FormModal renders a centered multi-field form dialog supporting text,
// multiline text, boolean toggle, and cycle-select fields with validation.
type FormModal struct {
	Modal       *Modal
	Fields      []FormField
	FocusIdx    int
	SubmitLabel string
	CancelLabel string
	Error       string
	HoverID     string
	Data        any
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
		}
		fm.Fields[i] = f
	}
	fm.FocusIdx = 0
	fm.Error = ""
	fm.Data = data
}

// Values returns the current string values keyed by field ID.
func (fm *FormModal) Values() map[string]string {
	out := make(map[string]string, len(fm.Fields))
	for i := range fm.Fields {
		f := &fm.Fields[i]
		switch f.Kind {
		case FieldText:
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

type formHitData struct {
	modalID string
	action  string // "field" | "submit" | "cancel"
	index   int
}

// Render paints all form fields, validation banner, and Submit/Cancel buttons.
func (fm *FormModal) Render(c *render.Canvas, hm *render.HitMap, th theme.Theme) {
	if fm == nil || fm.Modal == nil || c == nil {
		return
	}
	if len(fm.Fields) > 0 {
		fm.FocusIdx = max(0, min(fm.FocusIdx, len(fm.Fields)-1))
	}

	// Auto-size height to fit fields comfortably.
	rows := 4 // spacing + buttons
	for _, f := range fm.Fields {
		switch f.Kind {
		case FieldMultiline:
			rows += 5
		case FieldText:
			rows += 3
		default:
			rows += 2
		}
	}
	if fm.Error != "" {
		rows += 2
	}
	fm.Modal.Height = min(max(10, rows+4), 28)

	bodyZ := fm.Modal.BodyZIndex()
	bg := th.PopupBG()
	fm.Modal.Render(c, hm, th, func(body *render.Canvas, hm *render.HitMap, rect layout.Rect) {
		if rect.W <= 0 || rect.H <= 0 {
			return
		}
		x := rect.X + 1
		w := max(1, rect.W-2)
		y := rect.Y
		btnRowY := rect.Y + rect.H - 1
		limitY := btnRowY - 1
		if fm.Error != "" {
			limitY--
		}

		for i := range fm.Fields {
			if y >= limitY {
				break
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
			startY := y
			switch f.Kind {
			case FieldToggle:
				check := "[ ]"
				valSt := tcell.StyleDefault.Foreground(th.TextSecondary).Background(bg)
				if f.BoolValue {
					check = "[✓]"
					valSt = tcell.StyleDefault.Foreground(th.Success).Background(bg).Bold(true)
				}
				if focused {
					body.Fill(layout.Rect{X: x, Y: y, W: w, H: 1}, ' ', th.SelectionStyle())
					valSt = th.SelectionStyle()
				}
				body.DrawTextEllipsis(x, y, w, check+" "+label, valSt)
				y += 2

			case FieldSelect:
				cur := ""
				if f.OptionIdx >= 0 && f.OptionIdx < len(f.Options) {
					cur = f.Options[f.OptionIdx]
				}
				line := label + ": ◂ " + cur + " ▸"
				st := lblSt
				if focused {
					body.Fill(layout.Rect{X: x, Y: y, W: w, H: 1}, ' ', th.SelectionStyle())
					st = th.SelectionStyle()
				}
				body.DrawTextEllipsis(x, y, w, line, st)
				y += 2

			case FieldText, FieldMultiline:
				body.DrawTextEllipsis(x, y, w, label, lblSt)
				y++
				if y >= limitY {
					break
				}
				fieldH := 1
				if f.Kind == FieldMultiline {
					fieldH = min(3, max(1, limitY-y))
				}
				inBG := th.Surface2
				if focused {
					inBG = th.SurfaceAccent
				}
				inSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(inBG)
				body.Fill(layout.Rect{X: x, Y: y, W: w, H: fieldH}, ' ', inSt)

				if f.Kind == FieldMultiline && f.multi != nil {
					f.multi.Focused = focused
					f.multi.Render(body.Sub(layout.Rect{X: x + 1, Y: y, W: max(1, w-2), H: fieldH}), hm, layout.Rect{X: x + 1, Y: y, W: max(1, w-2), H: fieldH}, th)
				} else {
					val := f.input.Value()
					if val == "" && f.Placeholder != "" {
						body.DrawTextEllipsis(x+1, y, max(1, w-2), f.Placeholder, tcell.StyleDefault.Foreground(th.TextMuted).Background(inBG))
						if focused {
							body.SetIMEAnchor(x+1, y)
						}
					} else {
						displayVal := val
						if f.Secret && !f.revealSecret {
							displayVal = strings.Repeat("•", len(f.input.Runes()))
						}
						body.DrawTextEllipsis(x+1, y, max(1, w-2), displayVal, inSt)
						if focused {
							col := f.input.Cursor()
							if !f.Secret || f.revealSecret {
								col = render.MeasureWidth(string(f.input.Runes()[:f.input.Cursor()]))
							}
							body.SetIMEAnchor(x+1+min(max(0, w-2), col), y)
						}
					}
				}
				y += fieldH + 1
			}

			if hm != nil && y > startY {
				hm.Add(render.HitTarget{
					Rect:   layout.Rect{X: x, Y: startY, W: w, H: max(1, y-startY-1)},
					Kind:   render.HitButton,
					ID:     fm.Modal.ID + ":field:" + f.ID,
					Index:  i,
					Data:   formHitData{modalID: fm.Modal.ID, action: "field", index: i},
					ZIndex: bodyZ + 1,
				})
			}
		}

		if fm.Error != "" && btnRowY-1 >= rect.Y {
			errSt := tcell.StyleDefault.Foreground(th.Error).Background(bg).Bold(true)
			body.DrawTextEllipsis(x, btnRowY-1, w, "✗ "+fm.Error, errSt)
		}

		subID := fm.Modal.ID + ":submit"
		canID := fm.Modal.ID + ":cancel"
		bx := x
		bx += DrawButton(body, hm, bx, btnRowY, w, ButtonSpec{
			ID:      subID,
			Label:   fm.SubmitLabel,
			Tone:    ToneAccent,
			Hovered: fm.HoverID == subID,
			Primary: true,
			ZIndex:  bodyZ + 2,
			Data:    formHitData{modalID: fm.Modal.ID, action: "submit"},
		}, th) + 1
		if bx < rect.X+rect.W-1 {
			DrawButton(body, hm, bx, btnRowY, rect.X+rect.W-1-bx, ButtonSpec{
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
		if (f.Kind == FieldText || f.Kind == FieldMultiline) && strings.TrimSpace(val) == "" {
			fm.Error = f.Label + " is required"
			fm.FocusIdx = i
			return FormResult{Handled: true}
		}
	}
	fm.Error = ""
	return FormResult{
		Handled:   true,
		Submitted: true,
		Values:    fm.Values(),
		Bools:     fm.Bools(),
	}
}

// HandleKey processes field navigation, editing, toggling, validation, and submission.
func (fm *FormModal) HandleKey(ev *tcell.EventKey) FormResult {
	if fm == nil || ev == nil {
		return FormResult{}
	}
	name := NormalizeKey(ev)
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
			}
			return FormResult{Handled: true}
		case "right", "l", "space":
			if len(f.Options) > 0 {
				f.OptionIdx = (f.OptionIdx + 1) % len(f.Options)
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
	if f.Kind == FieldText {
		single := strings.NewReplacer("\r\n", " ", "\r", " ", "\n", " ").Replace(text)
		if f.input.Insert(single) {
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

// HandleMouse focuses fields, toggles checkboxes/selects, and handles Submit/Cancel.
func (fm *FormModal) HandleMouse(ev *tcell.EventMouse, hm *render.HitMap) FormResult {
	if fm == nil || ev == nil || hm == nil {
		return FormResult{}
	}
	x, y := ev.Position()
	btns := ev.Buttons()
	target, ok := hm.Hit(x, y)
	if btns == tcell.ButtonNone {
		if ok {
			fm.HoverID = target.ID
		} else {
			fm.HoverID = ""
		}
		return FormResult{}
	}
	if btns&tcell.ButtonPrimary == 0 {
		return FormResult{}
	}
	if !ok {
		return FormResult{}
	}
	if fh, isForm := target.Data.(formHitData); isForm && fh.modalID == fm.Modal.ID {
		switch fh.action {
		case "submit":
			return fm.trySubmit()
		case "cancel":
			return FormResult{Handled: true, Canceled: true}
		case "field":
			if fh.index >= 0 && fh.index < len(fm.Fields) {
				fm.FocusIdx = fh.index
				f := &fm.Fields[fh.index]
				if f.Kind == FieldToggle {
					f.BoolValue = !f.BoolValue
				} else if f.Kind == FieldSelect && len(f.Options) > 0 {
					f.OptionIdx = (f.OptionIdx + 1) % len(f.Options)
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
