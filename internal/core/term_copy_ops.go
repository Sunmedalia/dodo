package core

import (
	"regexp"
	"unicode"

	"dodo/internal/terminal"
)

// TermCopyState snapshots terminal geometry, scroll offset, and OSC 133 prompt
// row markers under VTMu for Copy Mode navigation.
type TermCopyState struct {
	SBLen      int
	Width      int
	Height     int
	CursorX    int
	CursorY    int
	Scroll     int
	PromptRows []int
}

// TermCopyWordMotion identifies a Vi-style line/word cursor motion inside Copy Mode.
type TermCopyWordMotion uint8

const (
	TermCopyLineFirstNonBlank TermCopyWordMotion = iota // ^
	TermCopyLineEnd                                     // $
	TermCopyWordForward                                 // w
	TermCopyWordBackward                                // b
	TermCopyWordEnd                                     // e
)

// TermSearchMatch identifies one regex match span in absolute terminal rows.
type TermSearchMatch struct {
	AbsRow   int
	StartCol int
	EndCol   int
}

// TermCopySearchResult holds the outcome of a Copy Mode regex search performed
// atomically under VTMu.
type TermCopySearchResult struct {
	HasSession   bool
	Matches      []TermSearchMatch
	MatchIdx     int
	RegexErr     string
	CursorAbsRow int
	CursorCol    int
	Scroll       int
}

// TermHintsSnapshot holds visible rows, OSC 8 links, and resolved CWD captured
// for Quick-Hint URL/file scanning outside VTMu.
type TermHintsSnapshot struct {
	CWD  string
	Rows []terminal.HintSnapshotRow
}

// CopyModeState snapshots scrollback geometry, scroll offset, cursor, and OSC
// 133 prompt rows under VTMu.
func (t *TerminalTab) CopyModeState() (TermCopyState, bool) {
	if t == nil {
		return TermCopyState{}, false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Session == nil {
		return TermCopyState{}, false
	}
	sbLen, vtW, vtH, curX, curY := t.Session.VTGeometry()
	return TermCopyState{
		SBLen:      sbLen,
		Width:      vtW,
		Height:     vtH,
		CursorX:    curX,
		CursorY:    curY,
		Scroll:     t.Scroll,
		PromptRows: t.Session.PromptRows(),
	}, true
}

func clampCopyCursorLocked(t *TerminalTab, sbLen, vtW, vtH, absRow, col int) (int, int, int) {
	totalRows := max(1, sbLen+vtH)
	if absRow < 0 {
		absRow = 0
	} else if absRow >= totalRows {
		absRow = totalRows - 1
	}
	if col < 0 {
		col = 0
	} else if vtW > 0 && col >= vtW {
		col = vtW - 1
	}
	topAbs := sbLen - t.Scroll
	botAbs := topAbs + vtH - 1
	if absRow < topAbs {
		t.Scroll = sbLen - absRow
	} else if absRow > botAbs {
		t.Scroll = sbLen - (absRow - vtH + 1)
	}
	if t.Scroll < 0 {
		t.Scroll = 0
	}
	if t.Scroll > sbLen {
		t.Scroll = sbLen
	}
	return absRow, col, t.Scroll
}

// ClampCopyCursor clamps a Copy Mode cursor position to current VT bounds and
// updates tab scrollback so the cursor stays visible.
func (t *TerminalTab) ClampCopyCursor(absRow, col int) (nextRow, nextCol, scroll int, ok bool) {
	if t == nil {
		return absRow, col, 0, false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Session == nil {
		return absRow, col, 0, false
	}
	sbLen, vtW, vtH, _, _ := t.Session.VTGeometry()
	vtW = max(1, vtW)
	vtH = max(1, vtH)
	nextRow, nextCol, scroll = clampCopyCursorLocked(t, sbLen, vtW, vtH, absRow, col)
	return nextRow, nextCol, scroll, true
}

func isCopyWordChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.' || r == '/'
}

// CopyWordMotion executes a Vi-style line/word motion (^, $, w, b, e) under
// VTMu and clamps/follows the tab scroll offset.
func (t *TerminalTab) CopyWordMotion(motion TermCopyWordMotion, absRow, col int) (nextRow, nextCol, scroll int, ok bool) {
	if t == nil {
		return absRow, col, 0, false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Session == nil {
		return absRow, col, 0, false
	}
	sbLen, vtW, vtH, _, _ := t.Session.VTGeometry()
	vtW = max(1, vtW)
	vtH = max(1, vtH)

	switch motion {
	case TermCopyLineFirstNonBlank:
		line, colOfByte, _ := t.Session.RowText(sbLen, absRow, vtW)
		col = 0
		for i, r := range line {
			if !unicode.IsSpace(r) && i < len(colOfByte) {
				col = colOfByte[i]
				break
			}
		}
	case TermCopyLineEnd:
		line, colOfByte, _ := t.Session.RowText(sbLen, absRow, vtW)
		if len(line) > 0 && len(colOfByte) > 0 {
			col = colOfByte[len(line)-1]
		} else {
			col = 0
		}
	case TermCopyWordForward:
		line, colOfByte, byteOfCol := t.Session.RowText(sbLen, absRow, vtW)
		pos := 0
		if col >= 0 && col < len(byteOfCol) {
			pos = byteOfCol[col]
		}
		runes := []rune(line)
		rIdx := len([]rune(line[:min(pos, len(line))]))
		moved := false
		if rIdx < len(runes) {
			inWord := isCopyWordChar(runes[rIdx])
			for rIdx < len(runes) && isCopyWordChar(runes[rIdx]) == inWord && !unicode.IsSpace(runes[rIdx]) {
				rIdx++
			}
			for rIdx < len(runes) && unicode.IsSpace(runes[rIdx]) {
				rIdx++
			}
			if rIdx < len(runes) {
				bOff := len(string(runes[:rIdx]))
				if bOff < len(colOfByte) {
					col = colOfByte[bOff]
					moved = true
				}
			}
		}
		if !moved && absRow+1 < sbLen+vtH {
			absRow++
			col = 0
		}
	case TermCopyWordBackward:
		line, colOfByte, byteOfCol := t.Session.RowText(sbLen, absRow, vtW)
		pos := 0
		if col >= 0 && col < len(byteOfCol) {
			pos = byteOfCol[col]
		}
		runes := []rune(line)
		rIdx := len([]rune(line[:min(pos, len(line))]))
		moved := false
		if rIdx > 0 {
			rIdx--
			for rIdx > 0 && unicode.IsSpace(runes[rIdx]) {
				rIdx--
			}
			inWord := isCopyWordChar(runes[rIdx])
			for rIdx > 0 && isCopyWordChar(runes[rIdx-1]) == inWord && !unicode.IsSpace(runes[rIdx-1]) {
				rIdx--
			}
			bOff := len(string(runes[:rIdx]))
			if bOff < len(colOfByte) {
				col = colOfByte[bOff]
				moved = true
			}
		}
		if !moved && absRow > 0 {
			absRow--
			prevLine, prevCol, _ := t.Session.RowText(sbLen, absRow, vtW)
			if len(prevLine) > 0 && len(prevCol) > 0 {
				col = prevCol[len(prevLine)-1]
			} else {
				col = 0
			}
		}
	case TermCopyWordEnd:
		line, colOfByte, byteOfCol := t.Session.RowText(sbLen, absRow, vtW)
		pos := 0
		if col >= 0 && col < len(byteOfCol) {
			pos = byteOfCol[col]
		}
		runes := []rune(line)
		rIdx := len([]rune(line[:min(pos, len(line))]))
		moved := false
		if rIdx+1 < len(runes) {
			rIdx++
			for rIdx < len(runes) && unicode.IsSpace(runes[rIdx]) {
				rIdx++
			}
			if rIdx < len(runes) {
				inWord := isCopyWordChar(runes[rIdx])
				for rIdx+1 < len(runes) && isCopyWordChar(runes[rIdx+1]) == inWord && !unicode.IsSpace(runes[rIdx+1]) {
					rIdx++
				}
				bOff := len(string(runes[:rIdx]))
				if bOff < len(colOfByte) {
					col = colOfByte[bOff]
					moved = true
				}
			}
		}
		if !moved && absRow+1 < sbLen+vtH {
			absRow++
			col = 0
		}
	}

	nextRow, nextCol, scroll = clampCopyCursorLocked(t, sbLen, vtW, vtH, absRow, col)
	return nextRow, nextCol, scroll, true
}

// ExtractCopySelection extracts plain text for a Copy Mode selection under VTMu.
func (t *TerminalTab) ExtractCopySelection(mode terminal.CopySelectionMode, anchorAbsRow, anchorCol, cursorAbsRow, cursorCol int) string {
	if t == nil {
		return ""
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Session == nil {
		return ""
	}
	sbLen, vtW, _, _, _ := t.Session.VTGeometry()
	return t.Session.ExtractCopySelection(mode, sbLen, max(1, vtW), anchorAbsRow, anchorCol, cursorAbsRow, cursorCol)
}

// SearchCopyMode runs a regex search over scrollback + viewport under VTMu,
// jumps to the nearest match in the requested direction, and updates scrollback.
func (t *TerminalTab) SearchCopyMode(query string, cursorAbsRow, cursorCol int, backward, incremental bool) TermCopySearchResult {
	res := TermCopySearchResult{
		MatchIdx:     -1,
		CursorAbsRow: cursorAbsRow,
		CursorCol:    cursorCol,
	}
	if t == nil {
		return res
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	if t.Session == nil {
		return res
	}
	res.HasSession = true
	res.Scroll = t.Scroll
	if query == "" {
		return res
	}

	re, err := regexp.Compile("(?i)" + query)
	if err != nil {
		res.RegexErr = err.Error()
		re = regexp.MustCompile("(?i)" + regexp.QuoteMeta(query))
	}

	sbLen, vtW, vtH, _, _ := t.Session.VTGeometry()
	vtW = max(1, vtW)
	vtH = max(1, vtH)
	totalRows := sbLen + vtH
	startRow, endRow := 0, totalRows
	const maxIncrementalRows = 5000
	if incremental && totalRows > maxIncrementalRows {
		startRow = max(0, cursorAbsRow-maxIncrementalRows/2)
		endRow = startRow + maxIncrementalRows
		if endRow > totalRows {
			endRow = totalRows
			startRow = max(0, endRow-maxIncrementalRows)
		}
	}

	const maxMatches = 2000
	for r := startRow; r < endRow && len(res.Matches) < maxMatches; r++ {
		line, colOfByte, _ := t.Session.RowText(sbLen, r, vtW)
		if line == "" {
			continue
		}
		locs := re.FindAllStringIndex(line, -1)
		for _, loc := range locs {
			if loc[0] >= len(colOfByte) || loc[1] <= loc[0] {
				continue
			}
			sc := colOfByte[loc[0]]
			ec := colOfByte[min(loc[1]-1, len(colOfByte)-1)] + 1
			res.Matches = append(res.Matches, TermSearchMatch{
				AbsRow:   r,
				StartCol: sc,
				EndCol:   ec,
			})
			if len(res.Matches) >= maxMatches {
				break
			}
		}
	}
	if len(res.Matches) == 0 {
		return res
	}

	if backward {
		idx := len(res.Matches) - 1
		for i := len(res.Matches) - 1; i >= 0; i-- {
			m := res.Matches[i]
			if m.AbsRow < cursorAbsRow || (m.AbsRow == cursorAbsRow && m.StartCol <= cursorCol) {
				idx = i
				break
			}
		}
		res.MatchIdx = idx
	} else {
		idx := 0
		for i, m := range res.Matches {
			if m.AbsRow > cursorAbsRow || (m.AbsRow == cursorAbsRow && m.StartCol >= cursorCol) {
				idx = i
				break
			}
		}
		res.MatchIdx = idx
	}

	m := res.Matches[res.MatchIdx]
	res.CursorAbsRow, res.CursorCol, res.Scroll = clampCopyCursorLocked(t, sbLen, vtW, vtH, m.AbsRow, m.StartCol)
	return res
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

	cwd := sess.EffectiveCWD()
	if cwd == "" {
		cwd = dir
	}
	if cwd == "" {
		cwd = wsRoot
	}
	return TermHintsSnapshot{
		CWD:  cwd,
		Rows: rows,
	}, true
}
