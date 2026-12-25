package core

import (
	"dodo/internal/core/termctrl"
	"dodo/internal/terminal"
)

// Re-export terminal Copy Mode and Quick-Hint DTOs from internal/core/termctrl.
type (
	TermCopyState        = termctrl.CopyState
	TermCopyWordMotion   = termctrl.CopyWordMotion
	TermSearchMatch      = termctrl.SearchMatch
	TermCopySearchResult = termctrl.CopySearchResult
	TermHintsSnapshot    = termctrl.HintsSnapshot
)

const (
	TermCopyLineFirstNonBlank = termctrl.CopyLineFirstNonBlank
	TermCopyLineEnd           = termctrl.CopyLineEnd
	TermCopyWordForward       = termctrl.CopyWordForward
	TermCopyWordBackward      = termctrl.CopyWordBackward
	TermCopyWordEnd           = termctrl.CopyWordEnd
)

// CopyModeState snapshots scrollback geometry, scroll offset, cursor, and OSC
// 133 prompt rows under VTMu.
func (t *TerminalTab) CopyModeState() (TermCopyState, bool) {
	if t == nil {
		return TermCopyState{}, false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	return termctrl.CopyModeStateLocked(t.Session, t.Scroll)
}

// ClampCopyCursor clamps a Copy Mode cursor position to current VT bounds and
// updates tab scrollback so the cursor stays visible.
func (t *TerminalTab) ClampCopyCursor(absRow, col int) (nextRow, nextCol, scroll int, ok bool) {
	if t == nil {
		return absRow, col, 0, false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	return termctrl.ClampCopyCursorLocked(t.Session, &t.Scroll, absRow, col)
}

// CopyWordMotion executes a Vi-style line/word motion (^, $, w, b, e) under
// VTMu and clamps/follows the tab scroll offset.
func (t *TerminalTab) CopyWordMotion(motion TermCopyWordMotion, absRow, col int) (nextRow, nextCol, scroll int, ok bool) {
	if t == nil {
		return absRow, col, 0, false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	return termctrl.CopyWordMotionLocked(t.Session, &t.Scroll, motion, absRow, col)
}

// ExtractCopySelection extracts plain text for a Copy Mode selection under VTMu.
func (t *TerminalTab) ExtractCopySelection(mode terminal.CopySelectionMode, anchorAbsRow, anchorCol, cursorAbsRow, cursorCol int) string {
	if t == nil {
		return ""
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	return termctrl.ExtractCopySelectionLocked(t.Session, mode, anchorAbsRow, anchorCol, cursorAbsRow, cursorCol)
}

// SearchCopyMode runs a regex search over scrollback + viewport under VTMu,
// jumps to the nearest match in the requested direction, and updates scrollback.
func (t *TerminalTab) SearchCopyMode(query string, cursorAbsRow, cursorCol int, backward, incremental bool) TermCopySearchResult {
	if t == nil {
		return TermCopySearchResult{
			MatchIdx:     -1,
			CursorAbsRow: cursorAbsRow,
			CursorCol:    cursorCol,
		}
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	return termctrl.SearchCopyModeLocked(t.Session, &t.Scroll, query, cursorAbsRow, cursorCol, backward, incremental)
}

// SnapshotHints captures visible rows and OSC 8 links under VTMu, then resolves
// EffectiveCWD outside VTMu so hint scanning never holds the terminal lock.
func (t *TerminalTab) SnapshotHints(wsRoot string) (TermHintsSnapshot, bool) {
	if t == nil {
		return TermHintsSnapshot{}, false
	}
	t.VTMu.Lock()
	if t.Session == nil {
		t.VTMu.Unlock()
		return TermHintsSnapshot{}, false
	}
	sess := t.Session
	dir := t.Dir
	rows := sess.SnapshotHintRows(t.Scroll)
	t.VTMu.Unlock()

	return TermHintsSnapshot{
		CWD:  termctrl.ResolveHintsCWD(sess, dir, wsRoot),
		Rows: rows,
	}, true
}
