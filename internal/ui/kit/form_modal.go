package kit

import (
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/ui/inputbuf"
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
		}
		fm.Fields[i] = f
	}
	fm.FocusIdx = 0
	fm.Error = ""
	fm.Status = ""
	fm.StatusTone = ToneNeutral
	fm.ExtraActions = nil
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

// SetFieldOptions updates a FieldSelect's option list in place, preserving the current selection when present.
func (fm *FormModal) SetFieldOptions(fieldID string, options []string, preserveValue bool) {
	if fm == nil {
		return
	}
	for i := range fm.Fields {
		f := &fm.Fields[i]
		if f.ID != fieldID {
			continue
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
			case FieldText:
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
			if fl.startY < fm.scrollY {
				fm.scrollY = fl.startY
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
			if hm != nil && hitBot > hitTop {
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
			fm.focusDirty = true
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
