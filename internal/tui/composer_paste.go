package tui

import (
	"fmt"
	"strings"
	"unicode/utf8"

	"dodo/internal/core"
)

const (
	pasteCollapseMinLines = 6
	pasteCollapseMinRunes = 300
)

type pastedTextChunk struct {
	ID        int
	Token     string
	Content   string
	LineCount int
}

type pasteTokenHit struct {
	chunkID int
	rect    core.Rect
}

func shouldCollapsePaste(text string) bool {
	if text == "" {
		return false
	}
	lines := strings.Count(text, "\n") + 1
	if lines >= pasteCollapseMinLines {
		return true
	}
	return utf8.RuneCountInString(text) >= pasteCollapseMinRunes
}

func formatPastedToken(id int, text string) (token string, lineCount int) {
	lineCount = strings.Count(text, "\n") + 1
	if lineCount > 1 {
		return fmt.Sprintf("[Pasted text #%d +%d lines]", id, lineCount-1), lineCount
	}
	return fmt.Sprintf("[Pasted text #%d +%d chars]", id, utf8.RuneCountInString(text)), lineCount
}

func clonePastedChunks(in []pastedTextChunk) []pastedTextChunk {
	if len(in) == 0 {
		return nil
	}
	out := make([]pastedTextChunk, len(in))
	copy(out, in)
	return out
}

// insertPastedText inserts pasted text into the composer, collapsing long or
// multi-line pastes into a compact `[Pasted text #N +M lines]` token whose
// full content is expanded on submit and previewed upward on cursor/hover.
func (v *composerBuffer) insertPastedText(text string) (collapsed bool, chunk pastedTextChunk) {
	norm := normalizePasteNewlines(text)
	if norm == "" {
		return false, pastedTextChunk{}
	}
	if !shouldCollapsePaste(norm) {
		v.insertText(norm)
		return false, pastedTextChunk{}
	}
	if v.nextPasteID <= 0 {
		v.nextPasteID = 1
	}
	for _, existing := range v.pastedChunks {
		if existing.ID >= v.nextPasteID {
			v.nextPasteID = existing.ID + 1
		}
	}
	id := v.nextPasteID
	v.nextPasteID++
	token, lineCount := formatPastedToken(id, norm)
	chunk = pastedTextChunk{
		ID:        id,
		Token:     token,
		Content:   norm,
		LineCount: lineCount,
	}
	v.pastedChunks = append(v.pastedChunks, chunk)
	v.insertText(token)
	return true, chunk
}

// findPastedTokenSpan locates the rune range [start, end) of chunk.Token in v.input.
func (v *composerBuffer) findPastedTokenSpan(token string) (start, end int, ok bool) {
	if token == "" || len(v.input) == 0 {
		return 0, 0, false
	}
	tokRunes := []rune(token)
	if len(tokRunes) > len(v.input) {
		return 0, 0, false
	}
	for i := 0; i <= len(v.input)-len(tokRunes); i++ {
		match := true
		for j := range tokRunes {
			if v.input[i+j] != tokRunes[j] {
				match = false
				break
			}
		}
		if match {
			return i, i + len(tokRunes), true
		}
	}
	return 0, 0, false
}

// pruneOrphanedPastedChunks drops chunks whose placeholder token was removed
// from v.input by editing or history replacement.
func (v *composerBuffer) pruneOrphanedPastedChunks() {
	if len(v.pastedChunks) == 0 {
		v.pastePreviewID = 0
		v.pastePreviewHoverID = 0
		v.pastePreviewDismissedID = 0
		v.pastePreviewRect = core.Rect{}
		v.pastePreviewScroll = 0
		return
	}
	kept := v.pastedChunks[:0]
	for _, ch := range v.pastedChunks {
		if _, _, ok := v.findPastedTokenSpan(ch.Token); ok {
			kept = append(kept, ch)
		}
	}
	v.pastedChunks = kept
	if len(v.pastedChunks) == 0 {
		v.pastePreviewID = 0
		v.pastePreviewHoverID = 0
		v.pastePreviewDismissedID = 0
		v.pastePreviewRect = core.Rect{}
		v.pastePreviewScroll = 0
		return
	}
	if v.pastePreviewID != 0 && v.pastedChunkByID(v.pastePreviewID) == nil {
		v.pastePreviewID = 0
		v.pastePreviewRect = core.Rect{}
		v.pastePreviewScroll = 0
	}
	if v.pastePreviewHoverID != 0 && v.pastedChunkByID(v.pastePreviewHoverID) == nil {
		v.pastePreviewHoverID = 0
	}
	if v.pastePreviewDismissedID != 0 && v.pastedChunkByID(v.pastePreviewDismissedID) == nil {
		v.pastePreviewDismissedID = 0
	}
}

func (v *composerBuffer) pastedChunkByID(id int) *pastedTextChunk {
	if id <= 0 {
		return nil
	}
	for i := range v.pastedChunks {
		if v.pastedChunks[i].ID == id {
			return &v.pastedChunks[i]
		}
	}
	return nil
}

// pastedChunkAtCursor returns the collapsed paste chunk whose token currently
// contains v.cursor (strictly inside [start, end), so moving onto the token
// opens its upward preview without popping up right after pasting).
func (v *composerBuffer) pastedChunkAtCursor() *pastedTextChunk {
	if len(v.pastedChunks) == 0 {
		return nil
	}
	for i := range v.pastedChunks {
		start, end, ok := v.findPastedTokenSpan(v.pastedChunks[i].Token)
		if ok && v.cursor >= start && v.cursor < end {
			return &v.pastedChunks[i]
		}
	}
	return nil
}

// removePastedChunk removes chunk id's token from v.input (undoable) and closes its preview.
func (v *composerBuffer) removePastedChunk(id int) bool {
	for i, ch := range v.pastedChunks {
		if ch.ID != id {
			continue
		}
		v.recordUndo(editKindOther)
		if start, end, ok := v.findPastedTokenSpan(ch.Token); ok {
			v.input = append(v.input[:start], v.input[end:]...)
			if v.cursor > end {
				v.cursor -= end - start
			} else if v.cursor > start {
				v.cursor = start
			}
		}
		v.pastedChunks = append(v.pastedChunks[:i], v.pastedChunks[i+1:]...)
		if v.pastePreviewID == id {
			v.pastePreviewID = 0
			v.pastePreviewScroll = 0
		}
		if v.pastePreviewHoverID == id {
			v.pastePreviewHoverID = 0
		}
		if v.pastePreviewDismissedID == id {
			v.pastePreviewDismissedID = 0
		}
		v.pastePreviewRect = core.Rect{}
		v.inputScrollManual = false
		return true
	}
	return false
}

// updatePastedChunk replaces chunk id's content (undoable) and refreshes its
// `[Pasted text #N ...]` placeholder token in v.input while preserving cursor
// position. Empty newContent removes the chunk entirely.
func (v *composerBuffer) updatePastedChunk(id int, newContent string) (updated, removed bool) {
	idx := -1
	for i := range v.pastedChunks {
		if v.pastedChunks[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, false
	}
	norm := normalizePasteNewlines(newContent)
	if norm == "" {
		return v.removePastedChunk(id), true
	}
	old := v.pastedChunks[idx]
	if norm == old.Content {
		return false, false
	}
	v.recordUndo(editKindOther)
	newToken, newLineCount := formatPastedToken(id, norm)
	if newToken != old.Token {
		if start, end, ok := v.findPastedTokenSpan(old.Token); ok {
			tokRunes := []rune(newToken)
			oldLen := end - start
			next := make([]rune, 0, len(v.input)-oldLen+len(tokRunes))
			next = append(next, v.input[:start]...)
			next = append(next, tokRunes...)
			next = append(next, v.input[end:]...)
			v.input = next
			if v.cursor >= end {
				v.cursor += len(tokRunes) - oldLen
			} else if v.cursor > start {
				v.cursor = min(v.cursor, start+len(tokRunes))
			}
		}
	}
	v.pastedChunks[idx].Token = newToken
	v.pastedChunks[idx].Content = norm
	v.pastedChunks[idx].LineCount = newLineCount
	v.pastePreviewScroll = 0
	v.inputScrollManual = false
	return true, false
}

// unwrapPastedChunk expands chunk id's placeholder token inline into v.input
// (undoable), removing the collapsed chunk metadata and closing its preview.
func (v *composerBuffer) unwrapPastedChunk(id int) bool {
	ch := v.pastedChunkByID(id)
	if ch == nil {
		return false
	}
	unwrapped, _ := v.unwrapPastedChunkWithContent(id, ch.Content)
	return unwrapped
}

// unwrapPastedChunkWithContent expands chunk id's placeholder token inline
// using content (normalized, undoable). Empty content removes the chunk.
func (v *composerBuffer) unwrapPastedChunkWithContent(id int, content string) (unwrapped, removed bool) {
	idx := -1
	for i := range v.pastedChunks {
		if v.pastedChunks[i].ID == id {
			idx = i
			break
		}
	}
	if idx < 0 {
		return false, false
	}
	norm := normalizePasteNewlines(content)
	if norm == "" {
		return v.removePastedChunk(id), true
	}
	ch := v.pastedChunks[idx]
	v.recordUndo(editKindOther)
	if start, end, ok := v.findPastedTokenSpan(ch.Token); ok {
		ins := []rune(norm)
		next := make([]rune, 0, len(v.input)-(end-start)+len(ins))
		next = append(next, v.input[:start]...)
		next = append(next, ins...)
		next = append(next, v.input[end:]...)
		v.input = next
		v.cursor = start + len(ins)
	}
	v.pastedChunks = append(v.pastedChunks[:idx], v.pastedChunks[idx+1:]...)
	if v.pastePreviewID == id {
		v.pastePreviewID = 0
		v.pastePreviewScroll = 0
	}
	if v.pastePreviewHoverID == id {
		v.pastePreviewHoverID = 0
	}
	if v.pastePreviewDismissedID == id {
		v.pastePreviewDismissedID = 0
	}
	v.pastePreviewRect = core.Rect{}
	v.inputScrollManual = false
	return true, false
}

// deletePastedTokenBackward deletes an entire collapsed token if cursor is
// inside it or immediately at its closing bracket.
func (v *composerBuffer) deletePastedTokenBackward() bool {
	if len(v.pastedChunks) == 0 || v.cursor <= 0 {
		return false
	}
	for _, ch := range v.pastedChunks {
		start, end, ok := v.findPastedTokenSpan(ch.Token)
		if ok && v.cursor > start && v.cursor <= end {
			return v.removePastedChunk(ch.ID)
		}
	}
	return false
}

// deletePastedTokenForward deletes an entire collapsed token if cursor is at
// its opening bracket or inside it.
func (v *composerBuffer) deletePastedTokenForward() bool {
	if len(v.pastedChunks) == 0 || v.cursor >= len(v.input) {
		return false
	}
	for _, ch := range v.pastedChunks {
		start, end, ok := v.findPastedTokenSpan(ch.Token)
		if ok && v.cursor >= start && v.cursor < end {
			return v.removePastedChunk(ch.ID)
		}
	}
	return false
}

// expandPastedTokens replaces every `[Pasted text #N ...]` placeholder token
// in raw with its full original pasted text in a single pass so one chunk's
// content cannot accidentally match another chunk's placeholder token.
func (v *composerBuffer) expandPastedTokens(raw string) string {
	if len(v.pastedChunks) == 0 || raw == "" {
		return raw
	}
	pairs := make([]string, 0, len(v.pastedChunks)*2)
	for _, ch := range v.pastedChunks {
		if ch.Token != "" {
			pairs = append(pairs, ch.Token, ch.Content)
		}
	}
	if len(pairs) == 0 {
		return raw
	}
	return strings.NewReplacer(pairs...).Replace(raw)
}

// activePastePreview resolves which pasted chunk (if any) should be previewed
// in the upward popover above the composer right now.
func (v *composerBuffer) activePastePreview(focused bool) *pastedTextChunk {
	v.pruneOrphanedPastedChunks()
	if len(v.pastedChunks) == 0 {
		return nil
	}
	// Mouse hover takes immediate effect unless explicitly dismissed while hovering.
	if v.pastePreviewHoverID > 0 {
		if ch := v.pastedChunkByID(v.pastePreviewHoverID); ch != nil {
			if v.pastePreviewDismissedID != ch.ID {
				if v.pastePreviewID != ch.ID {
					v.pastePreviewID = ch.ID
					v.pastePreviewScroll = 0
				}
				return ch
			}
		} else {
			v.pastePreviewHoverID = 0
		}
	}
	if !focused {
		return nil
	}
	ch := v.pastedChunkAtCursor()
	if ch == nil {
		// Cursor left the token: only clear dismissal if the pointer is not still
		// hovering the dismissed token.
		if v.pastePreviewHoverID == 0 || v.pastePreviewHoverID != v.pastePreviewDismissedID {
			v.pastePreviewDismissedID = 0
		}
		if v.pastePreviewHoverID == 0 {
			v.pastePreviewID = 0
		}
		return nil
	}
	if v.pastePreviewDismissedID == ch.ID {
		return nil
	}
	if v.pastePreviewID != ch.ID {
		v.pastePreviewID = ch.ID
		v.pastePreviewScroll = 0
	}
	return ch
}

// dismissPastePreview hides the currently open paste preview popover without
// deleting the pasted content.
func (v *composerBuffer) dismissPastePreview() bool {
	id := v.pastePreviewID
	if id == 0 {
		id = v.pastePreviewHoverID
	}
	if id == 0 {
		if ch := v.pastedChunkAtCursor(); ch != nil {
			id = ch.ID
		}
	}
	if id == 0 {
		return false
	}
	v.pastePreviewDismissedID = id
	v.pastePreviewID = 0
	v.pastePreviewRect = core.Rect{}
	return true
}
