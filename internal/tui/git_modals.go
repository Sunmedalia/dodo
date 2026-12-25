package tui

import (
	"strings"
	"time"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

// FormFieldKind selects how one field in a FormModal behaves and renders.
type FormFieldKind uint8

const (
	FormFieldText FormFieldKind = iota
	FormFieldMultiline
	FormFieldToggle
	FormFieldSelect
)

type mlUndoEntry struct {
	text   string
	cursor int
	kind   composerEditKind
	at     time.Time
}

type formModalButton struct {
	Label  string
	Style  tcell.Style
	Action func(*FormModal)
	rect   core.Rect
}

// FormField defines a single editable control inside FormModal.
type FormField struct {
	Key         string
	Label       string
	Placeholder string
	Kind        FormFieldKind
	Required    bool

	// Text / Multiline backing state
	input          TextInput
	mlRunes        []rune
	mlCursor       int
	mlDesiredCol   int // sticky display column across visual-line Up/Down (-1 = unset)
	mlScroll       int
	mlScrollManual bool
	mlWrapW        int
	mlViewH        int
	mlHasSB        bool
	mlUndo         []mlUndoEntry
	mlRedo         []mlUndoEntry

	// Toggle backing state
	BoolVal bool

	// Select backing state
	Options   []string
	SelectIdx int
	picker    bool
	loading   bool

	rect core.Rect
}

// TextValue returns the field's string value (for text, multiline, or select).
func (f *FormField) TextValue() string {
	switch f.Kind {
	case FormFieldText:
		return f.input.Value()
	case FormFieldMultiline:
		return string(f.mlRunes)
	case FormFieldSelect:
		if f.SelectIdx >= 0 && f.SelectIdx < len(f.Options) {
			return f.Options[f.SelectIdx]
		}
		return ""
	default:
		if f.BoolVal {
			return "true"
		}
		return "false"
	}
}

func (f *FormField) mlRecordUndo(kind composerEditKind) {
	now := time.Now()
	cur := string(f.mlRunes)
	if n := len(f.mlUndo); n > 0 {
		last := f.mlUndo[n-1]
		if last.text == cur && last.cursor == f.mlCursor {
			return
		}
		if (kind == editKindInsertChar || kind == editKindDeleteChar) &&
			last.kind == kind &&
			now.Sub(last.at) <= undoCoalesceWindow {
			f.mlUndo[n-1].at = now
			f.mlRedo = nil
			return
		}
	}
	f.mlUndo = append(f.mlUndo, mlUndoEntry{
		text:   cur,
		cursor: f.mlCursor,
		kind:   kind,
		at:     now,
	})
	if len(f.mlUndo) > maxComposerUndoSteps {
		f.mlUndo = f.mlUndo[len(f.mlUndo)-maxComposerUndoSteps:]
	}
	f.mlRedo = nil
}

func (f *FormField) mlDoUndo() bool {
	if len(f.mlUndo) == 0 {
		return false
	}
	f.mlRedo = append(f.mlRedo, mlUndoEntry{
		text:   string(f.mlRunes),
		cursor: f.mlCursor,
	})
	top := f.mlUndo[len(f.mlUndo)-1]
	f.mlUndo = f.mlUndo[:len(f.mlUndo)-1]
	f.mlRunes = []rune(top.text)
	f.mlCursor = max(0, min(len(f.mlRunes), top.cursor))
	f.mlDesiredCol = -1
	f.mlScrollManual = false
	return true
}

func (f *FormField) mlDoRedo() bool {
	if len(f.mlRedo) == 0 {
		return false
	}
	f.mlUndo = append(f.mlUndo, mlUndoEntry{
		text:   string(f.mlRunes),
		cursor: f.mlCursor,
	})
	top := f.mlRedo[len(f.mlRedo)-1]
	f.mlRedo = f.mlRedo[:len(f.mlRedo)-1]
	f.mlRunes = []rune(top.text)
	f.mlCursor = max(0, min(len(f.mlRunes), top.cursor))
	f.mlDesiredCol = -1
	f.mlScrollManual = false
	return true
}

func (f *FormField) mlInsertText(raw string) bool {
	norm := normalizePasteNewlines(raw)
	if norm == "" {
		return false
	}
	f.mlClampCursor()
	f.mlRecordUndo(editKindOther)
	ins := []rune(norm)
	out := make([]rune, 0, len(f.mlRunes)+len(ins))
	out = append(out, f.mlRunes[:f.mlCursor]...)
	out = append(out, ins...)
	out = append(out, f.mlRunes[f.mlCursor:]...)
	f.mlRunes = out
	f.mlCursor += len(ins)
	f.mlDesiredCol = -1
	f.mlScrollManual = false
	return true
}

func (f *FormField) mlClampCursor() {
	if f.mlCursor < 0 {
		f.mlCursor = 0
	}
	if f.mlCursor > len(f.mlRunes) {
		f.mlCursor = len(f.mlRunes)
	}
}

func (f *FormField) mlMoveVisualLine(delta int) bool {
	if len(f.mlRunes) == 0 || delta == 0 {
		return false
	}
	f.mlClampCursor()
	if f.mlWrapW > 0 {
		vlines, curRow, curCol := wrapComposerVisualLines(f.mlRunes, f.mlCursor, f.mlWrapW)
		targetRow := max(0, min(len(vlines)-1, curRow+delta))
		if targetRow == curRow {
			return false
		}
		targetCol := f.mlDesiredCol
		if targetCol < 0 {
			targetCol = curCol
			f.mlDesiredCol = curCol
		}
		tl := vlines[targetRow]
		if len(tl.clusters) == 0 {
			f.mlCursor = tl.startRune
			f.mlScrollManual = false
			return true
		}
		bestRune := tl.endRune
		if targetRow+1 < len(vlines) && tl.endRune == vlines[targetRow+1].startRune {
			bestRune = tl.clusters[len(tl.clusters)-1].startRune
		}
		for _, cl := range tl.clusters {
			if targetCol <= cl.colStart || targetCol < cl.colStart+cl.width {
				bestRune = cl.startRune
				break
			}
		}
		f.mlCursor = snapGraphemeBoundary(f.mlRunes, bestRune)
		f.mlScrollManual = false
		return true
	}
	// Fallback before first Draw(): logical '\n' lines.
	lineStart := composerLineStart(f.mlRunes, f.mlCursor)
	col := f.mlCursor - lineStart
	if delta < 0 {
		if lineStart == 0 {
			return false
		}
		prevEnd := lineStart - 1
		prevStart := composerLineStart(f.mlRunes, prevEnd)
		f.mlCursor = snapGraphemeBoundary(f.mlRunes, min(prevEnd, prevStart+col))
		return true
	}
	lineEnd := composerLineEnd(f.mlRunes, f.mlCursor)
	if lineEnd >= len(f.mlRunes) {
		return false
	}
	nextStart := lineEnd + 1
	nextEnd := composerLineEnd(f.mlRunes, nextStart)
	f.mlCursor = snapGraphemeBoundary(f.mlRunes, min(nextEnd, nextStart+col))
	return true
}

func newTextField(key, label, placeholder, initial string, required bool) FormField {
	f := FormField{
		Key:         key,
		Label:       label,
		Placeholder: placeholder,
		Kind:        FormFieldText,
		Required:    required,
	}
	if initial != "" {
		f.input.SetValue(initial)
	}
	return f
}

func newMultilineField(key, label, placeholder, initial string, required bool) FormField {
	norm := normalizePasteNewlines(initial)
	rs := []rune(norm)
	return FormField{
		Key:          key,
		Label:        label,
		Placeholder:  placeholder,
		Kind:         FormFieldMultiline,
		Required:     required,
		mlRunes:      rs,
		mlCursor:     len(rs),
		mlDesiredCol: -1,
	}
}

func newToggleField(key, label string, initial bool) FormField {
	return FormField{
		Key:     key,
		Label:   label,
		Kind:    FormFieldToggle,
		BoolVal: initial,
	}
}

func newSelectField(key, label string, options []string, initial int) FormField {
	if initial < 0 || initial >= len(options) {
		initial = 0
	}
	return FormField{
		Key:       key,
		Label:     label,
		Kind:      FormFieldSelect,
		Options:   options,
		SelectIdx: initial,
	}
}

// FormModal is a reusable multi-field modal dialog for Git workbench actions
// (Commit, Create PR, Merge PR, Review PR, Comment, Create Issue, Branch, Stash)
// as well as full-screen-friendly long paste editing.
type FormModal struct {
	Title        string
	Subtitle     string
	SubtitleFn   func(*FormModal) string
	SubmitLabel  string
	Hint         string
	Wide         bool
	FillHeight   bool
	ExtraButtons []formModalButton
	Fields       []FormField
	FocusIdx     int
	onChange     func(*FormField)
	firstField   int
	OnSubmit     func(values map[string]string, bools map[string]bool) error
	OnCancel     func()
	errMsg       string

	rect       core.Rect
	submitRect core.Rect
	cancelRect core.Rect
}

func (c *gitController) openFormModal(fm *FormModal) {
	a := c.a
	if fm == nil {
		return
	}
	if fm.SubmitLabel == "" {
		fm.SubmitLabel = "Submit"
	}
	for i := range fm.Fields {
		if fm.Fields[i].Kind == FormFieldMultiline {
			fm.Fields[i].mlClampCursor()
			if fm.Fields[i].mlDesiredCol == 0 && len(fm.Fields[i].mlRunes) == 0 {
				fm.Fields[i].mlDesiredCol = -1
			}
		}
	}
	a.modalCtrl.dismissAllModals()
	a.formModal = fm
}

func (c *gitController) closeFormModal() {
	a := c.a
	if a.formModal != nil && a.formModal.OnCancel != nil {
		a.formModal.OnCancel()
	}
	a.formModal = nil
}

func (c *gitController) submitFormModal() {
	a := c.a
	fm := a.formModal
	if fm == nil {
		return
	}
	values := make(map[string]string, len(fm.Fields))
	bools := make(map[string]bool, len(fm.Fields))
	for i := range fm.Fields {
		f := &fm.Fields[i]
		v := f.TextValue()
		if f.Required && strings.TrimSpace(v) == "" {
			fm.errMsg = f.Label + " is required"
			fm.FocusIdx = i
			return
		}
		values[f.Key] = v
		if f.Kind == FormFieldToggle {
			bools[f.Key] = f.BoolVal
		}
	}
	fm.errMsg = ""
	if fm.OnSubmit != nil {
		if err := fm.OnSubmit(values, bools); err != nil {
			fm.errMsg = err.Error()
			return
		}
	}
	a.formModal = nil
}

func (c *gitController) handleFormModalKey(e *tcell.EventKey, name string) {
	a := c.a
	fm := a.formModal
	if fm == nil {
		return
	}
	switch name {
	case "escape":
		c.closeFormModal()
		return
	case "ctrl+enter", "alt+enter", "ctrl+s":
		c.submitFormModal()
		return
	case "tab":
		if len(fm.Fields) == 1 && fm.FocusIdx == 0 && fm.Fields[0].Kind == FormFieldMultiline {
			if fm.Fields[0].mlInsertText("  ") {
				fm.errMsg = ""
			}
			return
		}
		if len(fm.Fields) > 0 {
			fm.FocusIdx = (fm.FocusIdx + 1) % len(fm.Fields)
		}
		return
	case "backtab", "shift+tab":
		if len(fm.Fields) == 1 && fm.FocusIdx == 0 && fm.Fields[0].Kind == FormFieldMultiline {
			return
		}
		if len(fm.Fields) > 0 {
			fm.FocusIdx = (fm.FocusIdx - 1 + len(fm.Fields)) % len(fm.Fields)
		}
		return
	}
	if fm.FocusIdx < 0 || fm.FocusIdx >= len(fm.Fields) {
		return
	}
	f := &fm.Fields[fm.FocusIdx]
	if f.picker && (name == "enter" || name == "alt+down" || (f.Kind == FormFieldSelect && (name == "space" || name == " "))) {
		a.pickFormOption(fm, f)
		return
	}
	var before string
	if fm.onChange != nil {
		before = f.TextValue()
	}
	defer func() {
		if fm.onChange != nil && f.TextValue() != before {
			fm.onChange(f)
		}
	}()
	switch f.Kind {
	case FormFieldText:
		if len(f.Options) > 0 && (name == "up" || name == "down") {
			step := 1
			if name == "up" {
				step = -1
			}
			f.SelectIdx = (f.SelectIdx + len(f.Options) + step) % len(f.Options)
			f.input.SetValueSelected(f.Options[f.SelectIdx])
			return
		}
		if name == "enter" {
			if fm.FocusIdx == len(fm.Fields)-1 {
				c.submitFormModal()
			} else {
				fm.FocusIdx++
			}
			return
		}
		if handled, changed := f.input.HandleKey(e, name); handled {
			if changed {
				fm.errMsg = ""
			}
		}
	case FormFieldToggle:
		switch name {
		case "space", " ", "left", "right":
			f.BoolVal = !f.BoolVal
		case "enter":
			if fm.FocusIdx == len(fm.Fields)-1 {
				c.submitFormModal()
			} else {
				f.BoolVal = !f.BoolVal
			}
		}
	case FormFieldSelect:
		switch name {
		case "left", "h":
			if len(f.Options) > 0 {
				f.SelectIdx = (f.SelectIdx - 1 + len(f.Options)) % len(f.Options)
			}
		case "right", "l", "space", " ":
			if len(f.Options) > 0 {
				f.SelectIdx = (f.SelectIdx + 1) % len(f.Options)
			}
		case "enter":
			if fm.FocusIdx == len(fm.Fields)-1 {
				c.submitFormModal()
			} else {
				fm.FocusIdx++
			}
		}
	case FormFieldMultiline:
		if name == "ctrl+v" {
			c.pasteClipboardToFormField(fm, fm.FocusIdx)
			return
		}
		if handleMultilineKey(f, e, name) {
			fm.errMsg = ""
		}
	}
}

func (c *gitController) pasteClipboardToFormField(fm *FormModal, fieldIdx int) {
	a := c.a
	if a.activeClientIsSSH() {
		if text := a.clip.Internal(); text != "" {
			if fieldIdx >= 0 && fieldIdx < len(fm.Fields) && fm.Fields[fieldIdx].mlInsertText(text) {
				fm.errMsg = ""
			}
		} else {
			a.Toast("Clipboard is empty")
		}
		return
	}
	go func() {
		if text, _ := a.clip.Read(); text != "" {
			a.Post(func() {
				if a.formModal != fm || fieldIdx < 0 || fieldIdx >= len(fm.Fields) {
					return
				}
				if fm.Fields[fieldIdx].mlInsertText(text) {
					fm.errMsg = ""
				}
			})
			return
		}
		a.Post(func() {
			if a.formModal == fm {
				a.Toast("Clipboard is empty")
			}
		})
	}()
}

func handleMultilineKey(f *FormField, e *tcell.EventKey, name string) bool {
	f.mlClampCursor()
	switch name {
	case "ctrl+z", "ctrl+_":
		return f.mlDoUndo()
	case "ctrl+y", "ctrl+shift+z":
		return f.mlDoRedo()
	case "enter":
		f.mlRecordUndo(editKindOther)
		out := make([]rune, 0, len(f.mlRunes)+1)
		out = append(out, f.mlRunes[:f.mlCursor]...)
		out = append(out, '\n')
		out = append(out, f.mlRunes[f.mlCursor:]...)
		f.mlRunes = out
		f.mlCursor++
		f.mlDesiredCol = -1
		f.mlScrollManual = false
		return true
	case "backspace":
		if f.mlCursor > 0 {
			f.mlRecordUndo(editKindDeleteChar)
			prev := prevGraphemeBoundary(f.mlRunes, f.mlCursor)
			f.mlRunes = append(f.mlRunes[:prev], f.mlRunes[f.mlCursor:]...)
			f.mlCursor = prev
			f.mlDesiredCol = -1
			f.mlScrollManual = false
			return true
		}
		return false
	case "delete", "ctrl+d":
		if f.mlCursor < len(f.mlRunes) {
			f.mlRecordUndo(editKindDeleteChar)
			next := nextGraphemeBoundary(f.mlRunes, f.mlCursor)
			f.mlRunes = append(f.mlRunes[:f.mlCursor], f.mlRunes[next:]...)
			f.mlDesiredCol = -1
			f.mlScrollManual = false
			return true
		}
		return false
	case "ctrl+w", "alt+backspace":
		if f.mlCursor > 0 {
			target := prevWordBoundary(f.mlRunes, f.mlCursor)
			if target < f.mlCursor {
				f.mlRecordUndo(editKindOther)
				f.mlRunes = append(f.mlRunes[:target], f.mlRunes[f.mlCursor:]...)
				f.mlCursor = target
				f.mlDesiredCol = -1
				f.mlScrollManual = false
				return true
			}
		}
		return false
	case "ctrl+u":
		if f.mlCursor > 0 {
			f.mlRecordUndo(editKindOther)
			lineStart := composerLineStart(f.mlRunes, f.mlCursor)
			if f.mlCursor == lineStart {
				f.mlRunes = append([]rune(nil), f.mlRunes[f.mlCursor:]...)
				f.mlCursor = 0
			} else {
				f.mlRunes = append(f.mlRunes[:lineStart], f.mlRunes[f.mlCursor:]...)
				f.mlCursor = lineStart
			}
			f.mlDesiredCol = -1
			f.mlScrollManual = false
			return true
		}
		return false
	case "ctrl+k":
		if f.mlCursor < len(f.mlRunes) {
			f.mlRecordUndo(editKindOther)
			lineEnd := composerLineEnd(f.mlRunes, f.mlCursor)
			if f.mlCursor == lineEnd {
				f.mlRunes = append(f.mlRunes[:f.mlCursor], f.mlRunes[f.mlCursor+1:]...)
			} else {
				f.mlRunes = append(f.mlRunes[:f.mlCursor], f.mlRunes[lineEnd:]...)
			}
			f.mlDesiredCol = -1
			f.mlScrollManual = false
			return true
		}
		return false
	case "left":
		if f.mlCursor > 0 {
			f.mlCursor = prevGraphemeBoundary(f.mlRunes, f.mlCursor)
			f.mlDesiredCol = -1
			f.mlScrollManual = false
		}
		return false
	case "right":
		if f.mlCursor < len(f.mlRunes) {
			f.mlCursor = nextGraphemeBoundary(f.mlRunes, f.mlCursor)
			f.mlDesiredCol = -1
			f.mlScrollManual = false
		}
		return false
	case "ctrl+left", "alt+b":
		if f.mlCursor > 0 {
			f.mlCursor = prevWordBoundary(f.mlRunes, f.mlCursor)
			f.mlDesiredCol = -1
			f.mlScrollManual = false
		}
		return false
	case "ctrl+right", "alt+f":
		if f.mlCursor < len(f.mlRunes) {
			f.mlCursor = nextWordBoundary(f.mlRunes, f.mlCursor)
			f.mlDesiredCol = -1
			f.mlScrollManual = false
		}
		return false
	case "up":
		f.mlMoveVisualLine(-1)
		return false
	case "down":
		f.mlMoveVisualLine(1)
		return false
	case "pageup":
		step := max(3, f.mlViewH-1)
		f.mlMoveVisualLine(-step)
		return false
	case "pagedown":
		step := max(3, f.mlViewH-1)
		f.mlMoveVisualLine(step)
		return false
	case "home", "ctrl+a":
		lineStart := composerLineStart(f.mlRunes, f.mlCursor)
		if f.mlCursor == lineStart {
			f.mlCursor = 0
		} else {
			f.mlCursor = lineStart
		}
		f.mlDesiredCol = -1
		f.mlScrollManual = false
		return false
	case "end", "ctrl+e":
		lineEnd := composerLineEnd(f.mlRunes, f.mlCursor)
		if f.mlCursor == lineEnd {
			f.mlCursor = len(f.mlRunes)
		} else {
			f.mlCursor = lineEnd
		}
		f.mlDesiredCol = -1
		f.mlScrollManual = false
		return false
	default:
		if s := e.Str(); s != "" && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
			kind := editKindInsertChar
			if s == " " {
				kind = editKindOther
			}
			f.mlRecordUndo(kind)
			ins := []rune(s)
			out := make([]rune, 0, len(f.mlRunes)+len(ins))
			out = append(out, f.mlRunes[:f.mlCursor]...)
			out = append(out, ins...)
			out = append(out, f.mlRunes[f.mlCursor:]...)
			f.mlRunes = out
			f.mlCursor += len(ins)
			f.mlDesiredCol = -1
			f.mlScrollManual = false
			return true
		}
	}
	return false
}
