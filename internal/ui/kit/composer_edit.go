package kit

import (
	"slices"
	"time"
)

const (
	defaultPasteFoldChars = 300
	maxComposerUndoSteps  = 100
	undoCoalesceWindow    = 600 * time.Millisecond
)

type composerUndoKind uint8

const (
	undoKindOther composerUndoKind = iota
	undoKindInsertChar
	undoKindDeleteChar
)

type composerUndoSnap struct {
	runes  []rune
	cursor int
	pastes []*FoldedPaste
	kind   composerUndoKind
	at     time.Time
}

func cloneFoldedPastes(in []*FoldedPaste) []*FoldedPaste {
	if len(in) == 0 {
		return nil
	}
	out := make([]*FoldedPaste, len(in))
	for i, p := range in {
		if p != nil {
			cp := *p
			out[i] = &cp
		}
	}
	return out
}

func (m *MultilineComposer) nowTime() time.Time {
	if m != nil && m.nowFn != nil {
		return m.nowFn()
	}
	return time.Now()
}

func (m *MultilineComposer) captureUndoSnap(kind composerUndoKind, at time.Time) composerUndoSnap {
	return composerUndoSnap{
		runes:  slices.Clone(m.runes),
		cursor: m.cursor,
		pastes: cloneFoldedPastes(m.pastes),
		kind:   kind,
		at:     at,
	}
}

func (m *MultilineComposer) recordUndo() {
	m.recordUndoKind(undoKindOther)
}

func (m *MultilineComposer) recordUndoKind(kind composerUndoKind) {
	if m == nil {
		return
	}
	now := m.nowTime()
	snap := m.captureUndoSnap(kind, now)
	if n := len(m.undoStack); n > 0 {
		prev := m.undoStack[n-1]
		if prev.cursor == snap.cursor && slices.Equal(prev.runes, snap.runes) && len(prev.pastes) == len(snap.pastes) {
			return
		}
		if (kind == undoKindInsertChar || kind == undoKindDeleteChar) &&
			prev.kind == kind && now.Sub(prev.at) <= undoCoalesceWindow {
			m.undoStack[n-1].at = now
			m.redoStack = nil
			return
		}
	}
	m.undoStack = append(m.undoStack, snap)
	if len(m.undoStack) > maxComposerUndoSteps {
		m.undoStack = m.undoStack[len(m.undoStack)-maxComposerUndoSteps:]
	}
	m.redoStack = nil
}

// ClearUndo resets undo and redo history (e.g. after submitting a prompt).
func (m *MultilineComposer) ClearUndo() {
	if m == nil {
		return
	}
	m.undoStack = nil
	m.redoStack = nil
}

// Undo reverts the last editing operation (Ctrl+Z).
func (m *MultilineComposer) Undo() bool {
	if m == nil || len(m.undoStack) == 0 {
		return false
	}
	m.redoStack = append(m.redoStack, m.captureUndoSnap(undoKindOther, m.nowTime()))
	if len(m.redoStack) > maxComposerUndoSteps {
		m.redoStack = m.redoStack[len(m.redoStack)-maxComposerUndoSteps:]
	}
	prev := m.undoStack[len(m.undoStack)-1]
	m.undoStack = m.undoStack[:len(m.undoStack)-1]
	m.runes = slices.Clone(prev.runes)
	m.cursor = min(max(0, prev.cursor), len(m.runes))
	m.pastes = cloneFoldedPastes(prev.pastes)
	for _, p := range m.pastes {
		if p.ID >= m.nextPasteID {
			m.nextPasteID = p.ID + 1
		}
	}
	m.preferredCol = -1
	m.scrollManual = false
	m.histIdx = len(m.history)
	return true
}

// Redo reapplies the most recently undone editing operation (Ctrl+Y).
func (m *MultilineComposer) Redo() bool {
	if m == nil || len(m.redoStack) == 0 {
		return false
	}
	m.undoStack = append(m.undoStack, m.captureUndoSnap(undoKindOther, m.nowTime()))
	next := m.redoStack[len(m.redoStack)-1]
	m.redoStack = m.redoStack[:len(m.redoStack)-1]
	m.runes = slices.Clone(next.runes)
	m.cursor = min(max(0, next.cursor), len(m.runes))
	m.pastes = cloneFoldedPastes(next.pastes)
	for _, p := range m.pastes {
		if p.ID >= m.nextPasteID {
			m.nextPasteID = p.ID + 1
		}
	}
	m.preferredCol = -1
	m.scrollManual = false
	m.histIdx = len(m.history)
	return true
}

// HistoryEntries returns submitted history strings in oldest-to-newest order.
func (m *MultilineComposer) HistoryEntries() []string {
	if m == nil || len(m.history) == 0 {
		return nil
	}
	out := make([]string, 0, len(m.history))
	for _, h := range m.history {
		if h.fullText != "" {
			out = append(out, h.fullText)
		}
	}
	return out
}

// SetHistory replaces the composer's history ring with persisted entries
// (oldest-to-newest), capping to MaxHistory.
func (m *MultilineComposer) SetHistory(entries []string) {
	if m == nil {
		return
	}
	capN := m.MaxHistory
	if capN <= 0 {
		capN = defaultMaxHistory
	}
	if len(entries) > capN {
		entries = entries[len(entries)-capN:]
	}
	m.history = make([]composerHistoryEntry, 0, len(entries))
	for _, raw := range entries {
		norm := normalizeMultiline(raw)
		if norm == "" {
			continue
		}
		m.history = append(m.history, composerHistoryEntry{
			runes:    []rune(norm),
			fullText: norm,
		})
	}
	m.histIdx = len(m.history)
}
