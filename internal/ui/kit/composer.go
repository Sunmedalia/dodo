package kit

import (
	"slices"
	"strings"
	"time"
	"unicode"

	"dodo/internal/core/layout"
	"dodo/internal/ui/inputbuf"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

const (
	defaultPasteFoldLines = 6
	defaultMaxHistory     = 200
	// Supplemental PUA-B avoids Nerd Font / Devicons / Codicons in BMP PUA (U+E000..U+F8FF).
	pasteSentinelBase  = rune(0x10F000)
	pasteSentinelLimit = 0x0EFF
)

// ComposerAction reports the result of processing a key or paste event.
type ComposerAction struct {
	Handled   bool
	Changed   bool
	Submitted bool
	Text      string // full expanded text when Submitted == true
}

type composerHistoryEntry struct {
	runes    []rune
	pastes   []*FoldedPaste
	fullText string
}

// MultilineComposer is an IME-safe multiline prompt editor supporting grapheme-
// safe editing, wide CJK wrapping, exact Canvas.SetIMEAnchor cursor reporting,
// large-paste folding pills, input history, attachment pills, and @ / trigger
// query extraction.
type MultilineComposer struct {
	ID               string
	Prompt           string
	Placeholder      string
	Focused          bool
	PasteFoldLines   int
	PasteFoldChars   int
	MaxHistory       int
	AllowEmptySubmit bool
	ShowScrollbar    bool
	ZIndex           int
	Attachments      []string

	runes          []rune
	cursor         int
	preferredCol   int
	scrollY        int
	scrollManual   bool
	lastTextW      int
	lastViewH      int
	lastEditorRect layout.Rect
	lastTotalLines int

	pastes      []*FoldedPaste
	nextPasteID int

	history        []composerHistoryEntry
	histIdx        int
	draft          composerHistoryEntry
	undoStack      []composerUndoSnap
	redoStack      []composerUndoSnap
	nowFn          func() time.Time
	lastPasteBoxes []pastePillBox
}

// NewMultilineComposer creates a MultilineComposer with default settings.
func NewMultilineComposer(id string) *MultilineComposer {
	return &MultilineComposer{
		ID:             id,
		Prompt:         "❯ ",
		Focused:        true,
		PasteFoldLines: defaultPasteFoldLines,
		PasteFoldChars: defaultPasteFoldChars,
		MaxHistory:     defaultMaxHistory,
		ShowScrollbar:  true,
		preferredCol:   -1,
		nextPasteID:    1,
	}
}

// Empty reports whether the buffer has no text (ignoring attachments).
func (m *MultilineComposer) Empty() bool {
	return m == nil || len(m.runes) == 0
}

// Cursor returns the current rune offset in the internal buffer.
func (m *MultilineComposer) Cursor() int {
	if m == nil {
		return 0
	}
	return m.cursor
}

// SetCursor moves the cursor clamped to [0, len(runes)].
func (m *MultilineComposer) SetCursor(pos int) {
	if m == nil {
		return
	}
	if pos < 0 {
		pos = 0
	}
	if pos > len(m.runes) {
		pos = len(m.runes)
	}
	m.cursor = pos
	m.preferredCol = -1
	m.scrollManual = false
}

// SetValue replaces the buffer contents with plain text and places the cursor at the end.
func (m *MultilineComposer) SetValue(text string) {
	if m == nil {
		return
	}
	m.recordUndo()
	norm := normalizeMultiline(text)
	m.runes = []rune(norm)
	m.cursor = len(m.runes)
	m.preferredCol = -1
	m.scrollY = 0
	m.scrollManual = false
	m.pastes = nil
	m.histIdx = len(m.history)
}

// Clear resets text, cursor, and folded pastes (keeping history and attachments).
func (m *MultilineComposer) Clear() {
	if m == nil {
		return
	}
	if len(m.runes) > 0 || len(m.pastes) > 0 {
		m.recordUndo()
	}
	m.runes = nil
	m.cursor = 0
	m.preferredCol = -1
	m.scrollY = 0
	m.scrollManual = false
	m.pastes = nil
	m.histIdx = len(m.history)
}

// Insert inserts plain text at the cursor, preserving newlines and tabs.
func (m *MultilineComposer) Insert(text string) bool {
	if m == nil {
		return false
	}
	clean := normalizeMultiline(text)
	if clean == "" {
		return false
	}
	ins := []rune(clean)
	if len(ins) == 1 && ins[0] != '\n' {
		m.recordUndoKind(undoKindInsertChar)
	} else {
		m.recordUndo()
	}
	out := make([]rune, 0, len(m.runes)+len(ins))
	out = append(out, m.runes[:m.cursor]...)
	out = append(out, ins...)
	out = append(out, m.runes[m.cursor:]...)
	m.runes = out
	m.cursor += len(ins)
	m.preferredCol = -1
	m.scrollManual = false
	m.histIdx = len(m.history)
	return true
}

func normalizeMultiline(s string) string {
	if strings.ContainsRune(s, '\r') {
		s = strings.ReplaceAll(s, "\r\n", "\n")
		s = strings.ReplaceAll(s, "\r", "\n")
	}
	var sb strings.Builder
	sb.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\t' {
			sb.WriteRune(r)
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		if r >= pasteSentinelBase && r < pasteSentinelBase+pasteSentinelLimit {
			continue
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

// Backspace removes one grapheme cluster (or one folded paste pill) before cursor.
func (m *MultilineComposer) Backspace() bool {
	if m == nil || m.cursor <= 0 || len(m.runes) == 0 {
		return false
	}
	prev := inputbuf.PrevGraphemeBoundary(m.runes, m.cursor)
	if m.cursor-prev == 1 {
		m.recordUndoKind(undoKindDeleteChar)
	} else {
		m.recordUndo()
	}
	m.runes = append(m.runes[:prev], m.runes[m.cursor:]...)
	m.cursor = prev
	m.preferredCol = -1
	m.scrollManual = false
	m.pruneUnusedPastes()
	return true
}

// Delete removes one grapheme cluster (or one folded paste pill) at cursor.
func (m *MultilineComposer) Delete() bool {
	if m == nil || m.cursor >= len(m.runes) {
		return false
	}
	next := inputbuf.NextGraphemeBoundary(m.runes, m.cursor)
	if next-m.cursor == 1 {
		m.recordUndoKind(undoKindDeleteChar)
	} else {
		m.recordUndo()
	}
	m.runes = append(m.runes[:m.cursor], m.runes[next:]...)
	m.preferredCol = -1
	m.scrollManual = false
	m.pruneUnusedPastes()
	return true
}

// DeleteWordBackward deletes backward to the previous word boundary across lines.
func (m *MultilineComposer) DeleteWordBackward() bool {
	if m == nil || m.cursor <= 0 {
		return false
	}
	target := inputbuf.PrevWordBoundary(m.runes, m.cursor)
	if target >= m.cursor {
		return false
	}
	m.recordUndo()
	m.runes = append(m.runes[:target], m.runes[m.cursor:]...)
	m.cursor = target
	m.preferredCol = -1
	m.scrollManual = false
	m.pruneUnusedPastes()
	return true
}

// KillToLineStart deletes from cursor back to the start of the current logical line,
// or deletes preceding lines when already at column 0 of line 2+.
func (m *MultilineComposer) KillToLineStart() bool {
	if m == nil || m.cursor <= 0 {
		return false
	}
	start := m.currentLineStart()
	m.recordUndo()
	if m.cursor == start {
		m.runes = append([]rune(nil), m.runes[m.cursor:]...)
		m.cursor = 0
	} else {
		m.runes = append(m.runes[:start], m.runes[m.cursor:]...)
		m.cursor = start
	}
	m.preferredCol = -1
	m.scrollManual = false
	m.pruneUnusedPastes()
	return true
}

// KillToLineEnd deletes from cursor to the end of the current logical line.
func (m *MultilineComposer) KillToLineEnd() bool {
	if m == nil || m.cursor >= len(m.runes) {
		return false
	}
	end := m.currentLineEnd()
	if end <= m.cursor {
		return m.Delete()
	}
	m.recordUndo()
	m.runes = append(m.runes[:m.cursor], m.runes[end:]...)
	m.preferredCol = -1
	m.scrollManual = false
	m.pruneUnusedPastes()
	return true
}

func (m *MultilineComposer) currentLineStart() int {
	i := m.cursor
	for i > 0 && m.runes[i-1] != '\n' {
		i--
	}
	return i
}

func (m *MultilineComposer) currentLineEnd() int {
	i := m.cursor
	for i < len(m.runes) && m.runes[i] != '\n' {
		i++
	}
	return i
}

// MoveLeft moves one grapheme cluster left.
func (m *MultilineComposer) MoveLeft() bool {
	if m == nil || m.cursor <= 0 {
		return false
	}
	m.cursor = inputbuf.PrevGraphemeBoundary(m.runes, m.cursor)
	m.preferredCol = -1
	m.scrollManual = false
	return true
}

// MoveRight moves one grapheme cluster right.
func (m *MultilineComposer) MoveRight() bool {
	if m == nil || m.cursor >= len(m.runes) {
		return false
	}
	m.cursor = inputbuf.NextGraphemeBoundary(m.runes, m.cursor)
	m.preferredCol = -1
	m.scrollManual = false
	return true
}

// MoveWordLeft moves to the previous word boundary.
func (m *MultilineComposer) MoveWordLeft() bool {
	if m == nil || m.cursor <= 0 {
		return false
	}
	m.cursor = inputbuf.PrevWordBoundary(m.runes, m.cursor)
	m.preferredCol = -1
	m.scrollManual = false
	return true
}

// MoveWordRight moves to the next word boundary.
func (m *MultilineComposer) MoveWordRight() bool {
	if m == nil || m.cursor >= len(m.runes) {
		return false
	}
	m.cursor = inputbuf.NextWordBoundary(m.runes, m.cursor)
	m.preferredCol = -1
	m.scrollManual = false
	return true
}

// MoveHome moves cursor to the start of the current logical line, or to buffer
// start when already at the line start.
func (m *MultilineComposer) MoveHome() bool {
	if m == nil {
		return false
	}
	start := m.currentLineStart()
	target := start
	if m.cursor == start {
		target = 0
	}
	changed := m.cursor != target
	m.cursor = target
	m.preferredCol = -1
	m.scrollManual = false
	return changed
}

// MoveEnd moves cursor to the end of the current logical line, or to buffer end
// when already at the line end.
func (m *MultilineComposer) MoveEnd() bool {
	if m == nil {
		return false
	}
	end := m.currentLineEnd()
	target := end
	if m.cursor == end {
		target = len(m.runes)
	}
	changed := m.cursor != target
	m.cursor = target
	m.preferredCol = -1
	m.scrollManual = false
	return changed
}

// MoveUp moves cursor up one visual line, or navigates to previous history when
// already on the first line.
func (m *MultilineComposer) MoveUp() bool {
	if m == nil {
		return false
	}
	m.scrollManual = false
	vl := m.buildVisualLayout(m.effectiveWrapWidth(), theme.Theme{})
	if vl.cursorRow <= 0 {
		return m.HistoryPrev()
	}
	if m.preferredCol < 0 {
		m.preferredCol = vl.cursorCol
	}
	for row := vl.cursorRow - 1; row >= 0; row-- {
		next := closestRuneForCol(vl.lines[row], m.preferredCol)
		if next != m.cursor {
			m.cursor = next
			return true
		}
	}
	return m.HistoryPrev()
}

// MoveDown moves cursor down one visual line, or navigates to next history when
// already on the last line.
func (m *MultilineComposer) MoveDown() bool {
	if m == nil {
		return false
	}
	m.scrollManual = false
	vl := m.buildVisualLayout(m.effectiveWrapWidth(), theme.Theme{})
	if vl.cursorRow >= len(vl.lines)-1 {
		return m.HistoryNext()
	}
	if m.preferredCol < 0 {
		m.preferredCol = vl.cursorCol
	}
	for row := vl.cursorRow + 1; row < len(vl.lines); row++ {
		next := closestRuneForCol(vl.lines[row], m.preferredCol)
		if next != m.cursor {
			m.cursor = next
			return true
		}
	}
	return m.HistoryNext()
}

func (m *MultilineComposer) effectiveWrapWidth() int {
	if m.lastTextW > 0 {
		return m.lastTextW
	}
	return 1 << 20
}

// ComposerDraft captures buffer text, cursor, pastes, attachments, and undo stack
// so callers can validate or recover drafts after failed async submissions.
type ComposerDraft struct {
	runes       []rune
	cursor      int
	pastes      []*FoldedPaste
	attachments []string
	undoStack   []composerUndoSnap
	redoStack   []composerUndoSnap
}

// CaptureDraft snapshots the current composer buffer and undo state without clearing it.
func (m *MultilineComposer) CaptureDraft() ComposerDraft {
	if m == nil {
		return ComposerDraft{}
	}
	return ComposerDraft{
		runes:       slices.Clone(m.runes),
		cursor:      m.cursor,
		pastes:      cloneFoldedPastes(m.pastes),
		attachments: slices.Clone(m.Attachments),
		undoStack:   slices.Clone(m.undoStack),
		redoStack:   slices.Clone(m.redoStack),
	}
}

// RestoreDraft restores a previously captured ComposerDraft.
func (m *MultilineComposer) RestoreDraft(d ComposerDraft) {
	if m == nil {
		return
	}
	m.runes = slices.Clone(d.runes)
	m.cursor = min(max(0, d.cursor), len(m.runes))
	m.pastes = cloneFoldedPastes(d.pastes)
	for _, p := range m.pastes {
		if p != nil && p.ID >= m.nextPasteID {
			m.nextPasteID = p.ID + 1
		}
	}
	m.Attachments = slices.Clone(d.attachments)
	m.undoStack = slices.Clone(d.undoStack)
	m.redoStack = slices.Clone(d.redoStack)
	m.preferredCol = -1
	m.scrollManual = false
	m.histIdx = len(m.history)
}

// PrependText prepends text to the start of the composer buffer (preserving any
// existing user typing and recording an undo snapshot).
func (m *MultilineComposer) PrependText(text string) bool {
	if m == nil {
		return false
	}
	clean := normalizeMultiline(text)
	if clean == "" {
		return false
	}
	m.recordUndo()
	if len(m.runes) > 0 && !strings.HasSuffix(clean, "\n") {
		clean += "\n"
	}
	ins := []rune(clean)
	out := make([]rune, 0, len(ins)+len(m.runes))
	out = append(out, ins...)
	out = append(out, m.runes...)
	m.runes = out
	m.cursor += len(ins)
	m.preferredCol = -1
	m.scrollManual = false
	m.histIdx = len(m.history)
	return true
}

// PeekSubmit returns the expanded submission text without modifying the buffer,
// allowing callers to validate before committing.
func (m *MultilineComposer) PeekSubmit() (string, bool) {
	if m == nil {
		return "", false
	}
	full := m.FullText()
	if !m.AllowEmptySubmit && strings.TrimSpace(full) == "" && len(m.Attachments) == 0 {
		return "", false
	}
	return full, true
}

// CommitSubmit records history and clears the buffer and undo stack after an
// accepted submission.
func (m *MultilineComposer) CommitSubmit() {
	if m == nil {
		return
	}
	full := m.FullText()
	if strings.TrimSpace(full) != "" {
		m.pushHistoryEntry(m.snapshotEntry())
	}
	m.Clear()
	m.ClearUndo()
}

// Submit expands folded pastes, records history (preserving folded paste pills),
// clears the buffer, and returns the submitted full text.
func (m *MultilineComposer) Submit() (string, bool) {
	full, ok := m.PeekSubmit()
	if !ok {
		return "", false
	}
	m.CommitSubmit()
	return full, true
}

// HandleKey processes multiline editing, navigation, history, newline, and submit keys.
func (m *MultilineComposer) HandleKey(ev *tcell.EventKey) ComposerAction {
	if m == nil || ev == nil {
		return ComposerAction{}
	}
	name := NormalizeKey(ev)
	switch name {
	case "enter":
		text, ok := m.Submit()
		if ok {
			return ComposerAction{Handled: true, Changed: true, Submitted: true, Text: text}
		}
		return ComposerAction{Handled: true}
	case "shift+enter", "alt+enter", "ctrl+j":
		return ComposerAction{Handled: true, Changed: m.Insert("\n")}
	case "backspace":
		return ComposerAction{Handled: true, Changed: m.Backspace()}
	case "delete", "ctrl+d":
		return ComposerAction{Handled: true, Changed: m.Delete()}
	case "ctrl+w", "alt+backspace":
		return ComposerAction{Handled: true, Changed: m.DeleteWordBackward()}
	case "ctrl+u":
		return ComposerAction{Handled: true, Changed: m.KillToLineStart()}
	case "ctrl+k":
		return ComposerAction{Handled: true, Changed: m.KillToLineEnd()}
	case "ctrl+z", "ctrl+_":
		return ComposerAction{Handled: true, Changed: m.Undo()}
	case "ctrl+y", "ctrl+shift+z":
		return ComposerAction{Handled: true, Changed: m.Redo()}
	case "left":
		m.MoveLeft()
		return ComposerAction{Handled: true}
	case "right":
		m.MoveRight()
		return ComposerAction{Handled: true}
	case "up":
		prev := m.FullText()
		m.MoveUp()
		return ComposerAction{Handled: true, Changed: m.FullText() != prev}
	case "down":
		prev := m.FullText()
		m.MoveDown()
		return ComposerAction{Handled: true, Changed: m.FullText() != prev}
	case "ctrl+left", "alt+b":
		m.MoveWordLeft()
		return ComposerAction{Handled: true}
	case "ctrl+right", "alt+f":
		m.MoveWordRight()
		return ComposerAction{Handled: true}
	case "home", "ctrl+a":
		m.MoveHome()
		return ComposerAction{Handled: true}
	case "end", "ctrl+e":
		m.MoveEnd()
		return ComposerAction{Handled: true}
	case "tab":
		return ComposerAction{Handled: true, Changed: m.Insert("  ")}
	default:
		if s := ev.Str(); s != "" && ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
			return ComposerAction{Handled: true, Changed: m.Insert(s)}
		}
	}
	return ComposerAction{}
}

// HandleMouse toggles folded paste pills, removes attachment pills, or scrolls
// the composer viewport via wheel or scrollbar clicks.
func (m *MultilineComposer) HandleMouse(ev *tcell.EventMouse, hm *render.HitMap) bool {
	if m == nil || ev == nil {
		return false
	}
	x, y := ev.Position()
	btns := ev.Buttons()
	if btns&tcell.WheelUp != 0 && m.lastEditorRect.Contains(x, y) && m.lastTotalLines > m.lastViewH {
		if m.scrollY > 0 {
			m.scrollY = max(0, m.scrollY-2)
			m.scrollManual = true
			return true
		}
		return false
	}
	if btns&tcell.WheelDown != 0 && m.lastEditorRect.Contains(x, y) && m.lastTotalLines > m.lastViewH {
		maxScroll := max(0, m.lastTotalLines-max(1, m.lastViewH))
		if m.scrollY < maxScroll {
			m.scrollY = min(maxScroll, m.scrollY+2)
			m.scrollManual = true
			return true
		}
		return false
	}
	if hm == nil || btns&tcell.ButtonPrimary == 0 {
		return false
	}
	target, ok := hm.Hit(x, y)
	if !ok {
		return false
	}
	if target.Kind == render.HitScrollTrack && target.ID == m.ID+":scroll" && target.Rect.H > 0 {
		maxScroll := max(0, m.lastTotalLines-max(1, m.lastViewH))
		if maxScroll == 0 || target.Rect.H == 1 {
			m.scrollY = 0
		} else {
			relY := y - target.Rect.Y
			m.scrollY = (relY*maxScroll + (target.Rect.H-1)/2) / (target.Rect.H - 1)
		}
		if m.scrollY < 0 {
			m.scrollY = 0
		}
		if m.scrollY > maxScroll {
			m.scrollY = maxScroll
		}
		m.scrollManual = true
		return true
	}
	if target.Kind != render.HitButton {
		return false
	}
	if pasteID, ok := target.Data.(pastePillHit); ok && pasteID.composerID == m.ID {
		return m.TogglePaste(pasteID.pasteID)
	}
	if att, ok := target.Data.(attachmentPillHit); ok && att.composerID == m.ID {
		return m.RemoveAttachment(att.path)
	}
	return false
}
