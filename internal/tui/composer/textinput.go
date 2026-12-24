package composer

import (
	"strings"
	"unicode"

	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// TextInput is a reusable single-line, grapheme-cluster-safe text input widget
// backed by rivo/uniseg. It supports cursor navigation, word deletion, safe
// paste insertion, secret masking, and cursor-following horizontal scrolling.
type TextInput struct {
	runes       []rune
	cursor      int
	scrollX     int
	selectedAll bool
}

// Runes exposes the raw rune slice for rendering adapters.
func (ti *TextInput) Runes() []rune { return ti.runes }

// ScrollX returns the current horizontal display-column scroll offset.
func (ti *TextInput) ScrollX() int { return ti.scrollX }

// SetScrollX updates the horizontal display-column scroll offset.
func (ti *TextInput) SetScrollX(x int) { ti.scrollX = x }

// SelectedAll reports whether the entire value is currently selected.
func (ti *TextInput) SelectedAll() bool { return ti.selectedAll }

func (ti *TextInput) Value() string { return string(ti.runes) }
func (ti *TextInput) Empty() bool   { return len(ti.runes) == 0 }
func (ti *TextInput) Cursor() int   { return ti.cursor }

func (ti *TextInput) SetValue(s string) {
	ti.runes = []rune(s)
	ti.cursor = len(ti.runes)
	ti.scrollX = 0
	ti.selectedAll = false
}

// SetCursor updates cursor clamped to [0, len(runes)].
func (ti *TextInput) SetCursor(pos int) {
	if pos < 0 {
		pos = 0
	}
	if pos > len(ti.runes) {
		pos = len(ti.runes)
	}
	ti.cursor = pos
}

// SetValueSelected pre-fills the input with s selected so typing replaces it
// immediately while arrow/navigation keys deselect to allow editing in place.
func (ti *TextInput) SetValueSelected(s string) {
	ti.runes = []rune(s)
	ti.cursor = len(ti.runes)
	ti.scrollX = 0
	ti.selectedAll = len(ti.runes) > 0
}

// SyncFrom keeps TextInput aligned when callers mutate a mirrored string field.
func (ti *TextInput) SyncFrom(s string) {
	if string(ti.runes) != s {
		ti.SetValue(s)
	} else if ti.cursor > len(ti.runes) {
		ti.cursor = len(ti.runes)
	} else if ti.cursor < 0 {
		ti.cursor = 0
	}
}

func (ti *TextInput) Clear() bool {
	if len(ti.runes) == 0 {
		ti.selectedAll = false
		return false
	}
	ti.runes = nil
	ti.cursor = 0
	ti.scrollX = 0
	ti.selectedAll = false
	return true
}

func (ti *TextInput) Insert(s string) bool {
	clean := SanitizeSingleLine(s)
	if clean == "" {
		return false
	}
	if ti.selectedAll {
		ti.runes = nil
		ti.cursor = 0
		ti.scrollX = 0
		ti.selectedAll = false
	}
	ins := []rune(clean)
	out := make([]rune, 0, len(ti.runes)+len(ins))
	out = append(out, ti.runes[:ti.cursor]...)
	out = append(out, ins...)
	out = append(out, ti.runes[ti.cursor:]...)
	ti.runes = out
	ti.cursor += len(ins)
	return true
}

func (ti *TextInput) Backspace() bool {
	if ti.selectedAll {
		return ti.Clear()
	}
	if ti.cursor <= 0 || len(ti.runes) == 0 {
		return false
	}
	prev := PrevGraphemeBoundary(ti.runes, ti.cursor)
	ti.runes = append(ti.runes[:prev], ti.runes[ti.cursor:]...)
	ti.cursor = prev
	return true
}

func (ti *TextInput) Delete() bool {
	if ti.selectedAll {
		return ti.Clear()
	}
	if ti.cursor >= len(ti.runes) {
		return false
	}
	next := NextGraphemeBoundary(ti.runes, ti.cursor)
	ti.runes = append(ti.runes[:ti.cursor], ti.runes[next:]...)
	return true
}

func (ti *TextInput) KillToStart() bool {
	ti.selectedAll = false
	if ti.cursor <= 0 {
		return false
	}
	ti.runes = append([]rune(nil), ti.runes[ti.cursor:]...)
	ti.cursor = 0
	ti.scrollX = 0
	return true
}

func (ti *TextInput) KillToEnd() bool {
	ti.selectedAll = false
	if ti.cursor >= len(ti.runes) {
		return false
	}
	ti.runes = append([]rune(nil), ti.runes[:ti.cursor]...)
	return true
}

func (ti *TextInput) DeleteWordBackward() bool {
	ti.selectedAll = false
	if ti.cursor <= 0 {
		return false
	}
	target := PrevWordBoundary(ti.runes, ti.cursor)
	if target >= ti.cursor {
		return false
	}
	ti.runes = append(ti.runes[:target], ti.runes[ti.cursor:]...)
	ti.cursor = target
	return true
}

func (ti *TextInput) MoveLeft() bool {
	ti.selectedAll = false
	if ti.cursor <= 0 {
		return false
	}
	ti.cursor = PrevGraphemeBoundary(ti.runes, ti.cursor)
	return true
}

func (ti *TextInput) MoveRight() bool {
	ti.selectedAll = false
	if ti.cursor >= len(ti.runes) {
		return false
	}
	ti.cursor = NextGraphemeBoundary(ti.runes, ti.cursor)
	return true
}

func (ti *TextInput) MoveWordLeft() bool {
	ti.selectedAll = false
	if ti.cursor <= 0 {
		return false
	}
	ti.cursor = PrevWordBoundary(ti.runes, ti.cursor)
	return true
}

func (ti *TextInput) MoveWordRight() bool {
	ti.selectedAll = false
	if ti.cursor >= len(ti.runes) {
		return false
	}
	ti.cursor = NextWordBoundary(ti.runes, ti.cursor)
	return true
}

func (ti *TextInput) MoveHome() bool {
	ti.selectedAll = false
	if ti.cursor == 0 {
		return false
	}
	ti.cursor = 0
	return true
}

func (ti *TextInput) MoveEnd() bool {
	ti.selectedAll = false
	if ti.cursor == len(ti.runes) {
		return false
	}
	ti.cursor = len(ti.runes)
	return true
}

// HandleKey processes standard single-line text editing keys.
func (ti *TextInput) HandleKey(e *tcell.EventKey, name string) (handled bool, changed bool) {
	switch name {
	case "backspace":
		return true, ti.Backspace()
	case "delete", "ctrl+d":
		return true, ti.Delete()
	case "ctrl+w", "alt+backspace":
		return true, ti.DeleteWordBackward()
	case "ctrl+u":
		return true, ti.KillToStart()
	case "ctrl+k":
		return true, ti.KillToEnd()
	case "left":
		ti.MoveLeft()
		return true, false
	case "right":
		ti.MoveRight()
		return true, false
	case "ctrl+left", "alt+b":
		ti.MoveWordLeft()
		return true, false
	case "ctrl+right":
		ti.MoveWordRight()
		return true, false
	case "home", "ctrl+a":
		ti.MoveHome()
		return true, false
	case "end", "ctrl+e":
		ti.MoveEnd()
		return true, false
	default:
		if s := e.Str(); s != "" && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
			return true, ti.Insert(s)
		}
	}
	return false, false
}

// SanitizeSingleLine normalizes CRLF/CR to LF, replaces LF/tabs with a single
// space, and strips remaining control runes.
func SanitizeSingleLine(s string) string {
	if strings.ContainsRune(s, '\r') {
		s = strings.ReplaceAll(s, "\r\n", "\n")
		s = strings.ReplaceAll(s, "\r", "\n")
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\t' {
			b.WriteByte(' ')
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}

// PrevGraphemeBoundary returns the rune offset of the previous grapheme cluster.
func PrevGraphemeBoundary(runes []rune, cursor int) int {
	if cursor <= 0 {
		return 0
	}
	if cursor > len(runes) {
		cursor = len(runes)
	}
	g := uniseg.NewGraphemes(string(runes))
	pos := 0
	prev := 0
	for g.Next() {
		next := pos + len([]rune(g.Str()))
		if next >= cursor {
			return pos
		}
		prev = next
		pos = next
	}
	return prev
}

// NextGraphemeBoundary returns the rune offset of the next grapheme cluster.
func NextGraphemeBoundary(runes []rune, cursor int) int {
	if cursor < 0 {
		cursor = 0
	}
	if cursor >= len(runes) {
		return len(runes)
	}
	g := uniseg.NewGraphemes(string(runes))
	pos := 0
	for g.Next() {
		next := pos + len([]rune(g.Str()))
		if next > cursor {
			return next
		}
		pos = next
	}
	return len(runes)
}

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_'
}

// PrevWordBoundary returns the rune offset of the previous word boundary.
func PrevWordBoundary(runes []rune, cursor int) int {
	if cursor <= 0 {
		return 0
	}
	if cursor > len(runes) {
		cursor = len(runes)
	}
	i := cursor
	clusterLead := func(end int) (int, rune) {
		prev := PrevGraphemeBoundary(runes, end)
		return prev, runes[prev]
	}
	for i > 0 {
		prev, lead := clusterLead(i)
		if !unicode.IsSpace(lead) {
			break
		}
		i = prev
	}
	if i == 0 {
		return 0
	}
	prev, lead := clusterLead(i)
	if isWordRune(lead) {
		i = prev
		for i > 0 {
			p, r := clusterLead(i)
			if !isWordRune(r) {
				break
			}
			i = p
		}
	} else {
		i = prev
		for i > 0 {
			p, r := clusterLead(i)
			if unicode.IsSpace(r) || isWordRune(r) {
				break
			}
			i = p
		}
	}
	return i
}

// NextWordBoundary returns the rune offset of the next word boundary.
func NextWordBoundary(runes []rune, cursor int) int {
	n := len(runes)
	if cursor >= n {
		return n
	}
	if cursor < 0 {
		cursor = 0
	}
	i := cursor
	if isWordRune(runes[i]) {
		for i < n && isWordRune(runes[i]) {
			i = NextGraphemeBoundary(runes, i)
		}
	} else if !unicode.IsSpace(runes[i]) {
		for i < n && !unicode.IsSpace(runes[i]) && !isWordRune(runes[i]) {
			i = NextGraphemeBoundary(runes, i)
		}
	}
	for i < n && unicode.IsSpace(runes[i]) {
		i = NextGraphemeBoundary(runes, i)
	}
	return i
}
