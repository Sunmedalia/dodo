package kit

import (
	"fmt"
	"slices"
	"strings"
	"unicode"
)

// FoldedPaste stores a large multi-line paste represented by a compact pill
// inside the composer while preserving its full text upon submission.
type FoldedPaste struct {
	ID       int
	Text     string
	Lines    int
	Expanded bool
}

// ComposerTrigger describes an active '@' file/mention or '/' command trigger
// immediately preceding the cursor for caller completion popups.
type ComposerTrigger struct {
	Kind      rune   // '@' or '/'
	Query     string // query characters following Kind up to cursor
	StartRune int    // rune index of Kind in the buffer
	EndRune   int    // rune index of cursor
}

func isPasteSentinel(r rune) (int, bool) {
	if r >= pasteSentinelBase && r < pasteSentinelBase+pasteSentinelLimit {
		return int(r - pasteSentinelBase), true
	}
	return 0, false
}

func (m *MultilineComposer) pasteByID(id int) *FoldedPaste {
	for _, p := range m.pastes {
		if p.ID == id {
			return p
		}
	}
	return nil
}

func (m *MultilineComposer) pruneUnusedPastes() {
	if len(m.pastes) == 0 {
		return
	}
	used := make(map[int]bool, len(m.pastes))
	for _, r := range m.runes {
		if id, ok := isPasteSentinel(r); ok {
			used[id] = true
		}
	}
	kept := m.pastes[:0]
	for _, p := range m.pastes {
		if used[p.ID] {
			kept = append(kept, p)
		}
	}
	m.pastes = kept
}

func (m *MultilineComposer) activePasteSentinel(r rune) (*FoldedPaste, bool) {
	if id, ok := isPasteSentinel(r); ok {
		if p := m.pasteByID(id); p != nil {
			return p, true
		}
	}
	return nil, false
}

// DisplayText returns the human-visible text with collapsed paste pills formatted
// as "[Pasted N lines]" and expanded pastes shown inline.
func (m *MultilineComposer) DisplayText() string {
	if m == nil || len(m.runes) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, r := range m.runes {
		if p, ok := m.activePasteSentinel(r); ok {
			if p.Expanded {
				sb.WriteString(p.Text)
			} else {
				sb.WriteString(fmt.Sprintf("[Pasted %d lines]", p.Lines))
			}
			continue
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

// FullText returns the complete text with every folded paste expanded verbatim.
func (m *MultilineComposer) FullText() string {
	if m == nil || len(m.runes) == 0 {
		return ""
	}
	var sb strings.Builder
	for _, r := range m.runes {
		if p, ok := m.activePasteSentinel(r); ok {
			sb.WriteString(p.Text)
			continue
		}
		sb.WriteRune(r)
	}
	return sb.String()
}

// Pastes returns a snapshot of currently active folded pastes in buffer order.
func (m *MultilineComposer) Pastes() []FoldedPaste {
	if m == nil || len(m.pastes) == 0 {
		return nil
	}
	out := make([]FoldedPaste, 0, len(m.pastes))
	for _, r := range m.runes {
		if id, ok := isPasteSentinel(r); ok {
			if p := m.pasteByID(id); p != nil {
				out = append(out, *p)
			}
		}
	}
	return out
}

// TogglePaste expands or collapses the folded paste with id.
func (m *MultilineComposer) TogglePaste(id int) bool {
	if m == nil {
		return false
	}
	p := m.pasteByID(id)
	if p == nil {
		return false
	}
	p.Expanded = !p.Expanded
	return true
}

// ExpandPasteInline replaces the folded paste pill with editable plain text.
func (m *MultilineComposer) ExpandPasteInline(id int) bool {
	if m == nil {
		return false
	}
	p := m.pasteByID(id)
	if p == nil {
		return false
	}
	target := pasteSentinelBase + rune(id)
	idx := slices.Index(m.runes, target)
	if idx < 0 {
		return false
	}
	ins := []rune(p.Text)
	out := make([]rune, 0, len(m.runes)-1+len(ins))
	out = append(out, m.runes[:idx]...)
	out = append(out, ins...)
	out = append(out, m.runes[idx+1:]...)
	m.runes = out
	if m.cursor > idx {
		m.cursor += len(ins) - 1
	}
	m.pruneUnusedPastes()
	m.preferredCol = -1
	return true
}

// HandlePaste inserts pasted text at the cursor, folding pastes with more than
// PasteFoldLines (default 6) lines into a compact expandable pill while
// preserving the full verbatim text for submission.
func (m *MultilineComposer) HandlePaste(text string) ComposerAction {
	if m == nil {
		return ComposerAction{}
	}
	clean := normalizeMultiline(text)
	if clean == "" {
		return ComposerAction{}
	}
	threshold := m.PasteFoldLines
	if threshold <= 0 {
		threshold = defaultPasteFoldLines
	}
	lineCount := countPasteLines(clean)
	if lineCount > threshold && m.nextPasteID < pasteSentinelLimit {
		id := m.nextPasteID
		m.nextPasteID++
		m.pastes = append(m.pastes, &FoldedPaste{
			ID:    id,
			Text:  clean,
			Lines: lineCount,
		})
		sent := pasteSentinelBase + rune(id)
		out := make([]rune, 0, len(m.runes)+1)
		out = append(out, m.runes[:m.cursor]...)
		out = append(out, sent)
		out = append(out, m.runes[m.cursor:]...)
		m.runes = out
		m.cursor++
		m.preferredCol = -1
		m.histIdx = len(m.history)
		return ComposerAction{Handled: true, Changed: true}
	}
	changed := m.Insert(clean)
	return ComposerAction{Handled: changed, Changed: changed}
}

func countPasteLines(clean string) int {
	if clean == "" {
		return 0
	}
	trimmed := strings.TrimSuffix(clean, "\n")
	return strings.Count(trimmed, "\n") + 1
}

// AddAttachment appends path to Attachments if non-empty and not already present.
func (m *MultilineComposer) AddAttachment(path string) bool {
	if m == nil {
		return false
	}
	path = strings.TrimSpace(strings.TrimPrefix(path, "@"))
	if path == "" || slices.Contains(m.Attachments, path) {
		return false
	}
	m.Attachments = append(m.Attachments, path)
	return true
}

// RemoveAttachment removes path from Attachments.
func (m *MultilineComposer) RemoveAttachment(path string) bool {
	if m == nil {
		return false
	}
	path = strings.TrimSpace(strings.TrimPrefix(path, "@"))
	idx := slices.Index(m.Attachments, path)
	if idx < 0 {
		return false
	}
	m.Attachments = slices.Delete(m.Attachments, idx, idx+1)
	return true
}

// ClearAttachments removes all attached file pills.
func (m *MultilineComposer) ClearAttachments() {
	if m == nil {
		return
	}
	m.Attachments = nil
}

// InlineAttachments extracts all unique @path tokens appearing in the buffer text.
func (m *MultilineComposer) InlineAttachments() []string {
	if m == nil || len(m.runes) == 0 {
		return nil
	}
	var out []string
	n := len(m.runes)
	for i := 0; i < n; i++ {
		if m.runes[i] != '@' {
			continue
		}
		if i > 0 && !unicode.IsSpace(m.runes[i-1]) {
			continue
		}
		j := i + 1
		for j < n && !unicode.IsSpace(m.runes[j]) {
			if _, isSent := m.activePasteSentinel(m.runes[j]); isSent {
				break
			}
			j++
		}
		if j > i+1 {
			tok := string(m.runes[i+1 : j])
			if !slices.Contains(out, tok) {
				out = append(out, tok)
			}
		}
		i = j
	}
	return out
}

// ActiveTrigger returns an active '@' or '/' trigger query immediately before the cursor.
// '/' only triggers at rune index 0; '@' triggers at index 0 or after whitespace.
func (m *MultilineComposer) ActiveTrigger() (ComposerTrigger, bool) {
	if m == nil || m.cursor <= 0 || m.cursor > len(m.runes) {
		return ComposerTrigger{}, false
	}
	start := m.cursor
	for start > 0 {
		r := m.runes[start-1]
		if unicode.IsSpace(r) {
			break
		}
		if _, isSent := isPasteSentinel(r); isSent {
			return ComposerTrigger{}, false
		}
		start--
	}
	if start >= m.cursor {
		return ComposerTrigger{}, false
	}
	lead := m.runes[start]
	if lead == '/' && start == 0 {
		return ComposerTrigger{
			Kind:      '/',
			Query:     string(m.runes[start+1 : m.cursor]),
			StartRune: start,
			EndRune:   m.cursor,
		}, true
	}
	if lead == '@' && (start == 0 || unicode.IsSpace(m.runes[start-1])) {
		return ComposerTrigger{
			Kind:      '@',
			Query:     string(m.runes[start+1 : m.cursor]),
			StartRune: start,
			EndRune:   m.cursor,
		}, true
	}
	return ComposerTrigger{}, false
}

// ApplyTrigger replaces the currently active '@' or '/' trigger token with replacement.
func (m *MultilineComposer) ApplyTrigger(replacement string) bool {
	tr, ok := m.ActiveTrigger()
	if !ok {
		return false
	}
	ins := []rune(normalizeMultiline(replacement))
	out := make([]rune, 0, len(m.runes)-(tr.EndRune-tr.StartRune)+len(ins))
	out = append(out, m.runes[:tr.StartRune]...)
	out = append(out, ins...)
	out = append(out, m.runes[tr.EndRune:]...)
	m.runes = out
	m.cursor = tr.StartRune + len(ins)
	m.preferredCol = -1
	return true
}

// PushHistory records an entry into the input history, deduplicating consecutive matches.
func (m *MultilineComposer) PushHistory(entry string) {
	if m == nil {
		return
	}
	entry = normalizeMultiline(entry)
	if strings.TrimSpace(entry) == "" {
		return
	}
	if n := len(m.history); n > 0 && m.history[n-1] == entry {
		m.histIdx = len(m.history)
		return
	}
	m.history = append(m.history, entry)
	limit := m.MaxHistory
	if limit <= 0 {
		limit = defaultMaxHistory
	}
	if len(m.history) > limit {
		m.history = m.history[len(m.history)-limit:]
	}
	m.histIdx = len(m.history)
}

// History returns a copy of stored history entries (oldest first).
func (m *MultilineComposer) History() []string {
	if m == nil || len(m.history) == 0 {
		return nil
	}
	return slices.Clone(m.history)
}

// HistoryPrev recalls the previous history entry, saving the current unsent draft.
func (m *MultilineComposer) HistoryPrev() bool {
	if m == nil || len(m.history) == 0 || m.histIdx <= 0 {
		return false
	}
	if m.histIdx == len(m.history) {
		m.draft = m.FullText()
	}
	m.histIdx--
	m.loadHistoryText(m.history[m.histIdx])
	return true
}

// HistoryNext advances forward in history, restoring the saved draft at the end.
func (m *MultilineComposer) HistoryNext() bool {
	if m == nil || len(m.history) == 0 || m.histIdx >= len(m.history) {
		return false
	}
	m.histIdx++
	if m.histIdx == len(m.history) {
		m.loadHistoryText(m.draft)
	} else {
		m.loadHistoryText(m.history[m.histIdx])
	}
	return true
}

func (m *MultilineComposer) loadHistoryText(text string) {
	m.runes = []rune(normalizeMultiline(text))
	m.cursor = len(m.runes)
	m.pastes = nil
	m.preferredCol = -1
	m.scrollY = 0
}
