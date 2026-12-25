package termctrl

import (
	"regexp"
	"unicode"

	"dodo/internal/terminal"
)

// CopyState snapshots terminal geometry, scroll offset, and OSC 133 prompt
// row markers under VTMu for Copy Mode navigation.
type CopyState struct {
	SBLen      int
	Width      int
	Height     int
	CursorX    int
	CursorY    int
	Scroll     int
	PromptRows []int
}

// CopyWordMotion identifies a Vi-style line/word cursor motion inside Copy Mode.
type CopyWordMotion uint8

const (
	CopyLineFirstNonBlank CopyWordMotion = iota // ^
	CopyLineEnd                                 // $
	CopyWordForward                             // w
	CopyWordBackward                            // b
	CopyWordEnd                                 // e
)

// SearchMatch identifies one regex match span in absolute terminal rows.
type SearchMatch struct {
	AbsRow   int
	StartCol int
	EndCol   int
}

// CopySearchResult holds the outcome of a Copy Mode regex search performed
// atomically under VTMu.
type CopySearchResult struct {
	HasSession   bool
	Matches      []SearchMatch
	MatchIdx     int
	RegexErr     string
	CursorAbsRow int
	CursorCol    int
	Scroll       int
}

// HintsSnapshot holds visible rows, OSC 8 links, and resolved CWD captured
// for Quick-Hint URL/file scanning outside VTMu.
type HintsSnapshot struct {
	CWD  string
	Rows []terminal.HintSnapshotRow
}

// CopyModeStateLocked snapshots scrollback geometry, scroll offset, cursor,
// and OSC 133 prompt rows. Caller holds VTMu.
func CopyModeStateLocked(sess *terminal.Session, scroll int) (CopyState, bool) {
	if sess == nil {
		return CopyState{}, false
	}
	sbLen, vtW, vtH, curX, curY := sess.VTGeometry()
	return CopyState{
		SBLen:      sbLen,
		Width:      vtW,
		Height:     vtH,
		CursorX:    curX,
		CursorY:    curY,
		Scroll:     scroll,
		PromptRows: sess.PromptRows(),
	}, true
}

func clampCopyCursor(scroll *int, sbLen, vtW, vtH, absRow, col int) (int, int, int) {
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
	topAbs := sbLen - *scroll
	botAbs := topAbs + vtH - 1
	if absRow < topAbs {
		*scroll = sbLen - absRow
	} else if absRow > botAbs {
		*scroll = sbLen - (absRow - vtH + 1)
	}
	if *scroll < 0 {
		*scroll = 0
	}
	if *scroll > sbLen {
		*scroll = sbLen
	}
	return absRow, col, *scroll
}

// ClampCopyCursorLocked clamps a Copy Mode cursor position to current VT bounds
// and updates *scroll so the cursor stays visible. Caller holds VTMu.
func ClampCopyCursorLocked(sess *terminal.Session, scroll *int, absRow, col int) (nextRow, nextCol, nextScroll int, ok bool) {
	if sess == nil {
		return absRow, col, 0, false
	}
	sbLen, vtW, vtH, _, _ := sess.VTGeometry()
	vtW = max(1, vtW)
	vtH = max(1, vtH)
	nextRow, nextCol, nextScroll = clampCopyCursor(scroll, sbLen, vtW, vtH, absRow, col)
	return nextRow, nextCol, nextScroll, true
}

func isCopyWordChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.' || r == '/'
}

// CopyWordMotionLocked executes a Vi-style line/word motion (^, $, w, b, e)
// and clamps/follows *scroll. Caller holds VTMu.
func CopyWordMotionLocked(sess *terminal.Session, scroll *int, motion CopyWordMotion, absRow, col int) (nextRow, nextCol, nextScroll int, ok bool) {
	if sess == nil {
		return absRow, col, 0, false
	}
	sbLen, vtW, vtH, _, _ := sess.VTGeometry()
	vtW = max(1, vtW)
	vtH = max(1, vtH)

	switch motion {
	case CopyLineFirstNonBlank:
		line, colOfByte, _ := sess.RowText(sbLen, absRow, vtW)
		col = 0
		for i, r := range line {
			if !unicode.IsSpace(r) && i < len(colOfByte) {
				col = colOfByte[i]
				break
			}
		}
	case CopyLineEnd:
		line, colOfByte, _ := sess.RowText(sbLen, absRow, vtW)
		if len(line) > 0 && len(colOfByte) > 0 {
			col = colOfByte[len(line)-1]
		} else {
			col = 0
		}
	case CopyWordForward:
		line, colOfByte, byteOfCol := sess.RowText(sbLen, absRow, vtW)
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
	case CopyWordBackward:
		line, colOfByte, byteOfCol := sess.RowText(sbLen, absRow, vtW)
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
			prevLine, prevCol, _ := sess.RowText(sbLen, absRow, vtW)
			if len(prevLine) > 0 && len(prevCol) > 0 {
				col = prevCol[len(prevLine)-1]
			} else {
				col = 0
			}
		}
	case CopyWordEnd:
		line, colOfByte, byteOfCol := sess.RowText(sbLen, absRow, vtW)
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

	nextRow, nextCol, nextScroll = clampCopyCursor(scroll, sbLen, vtW, vtH, absRow, col)
	return nextRow, nextCol, nextScroll, true
}

// ExtractCopySelectionLocked extracts plain text for a Copy Mode selection.
// Caller holds VTMu.
func ExtractCopySelectionLocked(
	sess *terminal.Session,
	mode terminal.CopySelectionMode,
	anchorAbsRow, anchorCol, cursorAbsRow, cursorCol int,
) string {
	if sess == nil {
		return ""
	}
	sbLen, vtW, _, _, _ := sess.VTGeometry()
	return sess.ExtractCopySelection(mode, sbLen, max(1, vtW), anchorAbsRow, anchorCol, cursorAbsRow, cursorCol)
}

// SearchCopyModeLocked runs a regex search over scrollback + viewport, jumps to
// the nearest match in the requested direction, and updates *scroll. Caller holds VTMu.
func SearchCopyModeLocked(
	sess *terminal.Session,
	scroll *int,
	query string,
	cursorAbsRow, cursorCol int,
	backward, incremental bool,
) CopySearchResult {
	res := CopySearchResult{
		MatchIdx:     -1,
		CursorAbsRow: cursorAbsRow,
		CursorCol:    cursorCol,
	}
	if sess == nil {
		return res
	}
	res.HasSession = true
	res.Scroll = *scroll
	if query == "" {
		return res
	}

	re, err := regexp.Compile("(?i)" + query)
	if err != nil {
		res.RegexErr = err.Error()
		re = regexp.MustCompile("(?i)" + regexp.QuoteMeta(query))
	}

	sbLen, vtW, vtH, _, _ := sess.VTGeometry()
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
		line, colOfByte, _ := sess.RowText(sbLen, r, vtW)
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
			res.Matches = append(res.Matches, SearchMatch{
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
	res.CursorAbsRow, res.CursorCol, res.Scroll = clampCopyCursor(scroll, sbLen, vtW, vtH, m.AbsRow, m.StartCol)
	return res
}

// ResolveHintsCWD resolves the best working directory for Quick-Hint path
// resolution outside VTMu.
func ResolveHintsCWD(sess *terminal.Session, dir, wsRoot string) string {
	var cwd string
	if sess != nil {
		cwd = sess.EffectiveCWD()
	}
	if cwd == "" {
		cwd = dir
	}
	if cwd == "" {
		cwd = wsRoot
	}
	return cwd
}

// CopyModeState snapshots scrollback geometry, scroll offset, cursor, and OSC
// 133 prompt rows under VTMu.
func (t *Tab) CopyModeState() (CopyState, bool) {
	if t == nil {
		return CopyState{}, false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	return CopyModeStateLocked(t.Session, t.Scroll)
}

// ClampCopyCursor clamps a Copy Mode cursor position to current VT bounds and
// updates tab scrollback so the cursor stays visible.
func (t *Tab) ClampCopyCursor(absRow, col int) (nextRow, nextCol, scroll int, ok bool) {
	if t == nil {
		return absRow, col, 0, false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	return ClampCopyCursorLocked(t.Session, &t.Scroll, absRow, col)
}

// CopyWordMotion executes a Vi-style line/word motion (^, $, w, b, e) under
// VTMu and clamps/follows the tab scroll offset.
func (t *Tab) CopyWordMotion(motion CopyWordMotion, absRow, col int) (nextRow, nextCol, scroll int, ok bool) {
	if t == nil {
		return absRow, col, 0, false
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	return CopyWordMotionLocked(t.Session, &t.Scroll, motion, absRow, col)
}

// ExtractCopySelection extracts plain text for a Copy Mode selection under VTMu.
func (t *Tab) ExtractCopySelection(mode terminal.CopySelectionMode, anchorAbsRow, anchorCol, cursorAbsRow, cursorCol int) string {
	if t == nil {
		return ""
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	return ExtractCopySelectionLocked(t.Session, mode, anchorAbsRow, anchorCol, cursorAbsRow, cursorCol)
}

// SearchCopyMode runs a regex search over scrollback + viewport under VTMu,
// jumps to the nearest match in the requested direction, and updates scrollback.
func (t *Tab) SearchCopyMode(query string, cursorAbsRow, cursorCol int, backward, incremental bool) CopySearchResult {
	if t == nil {
		return CopySearchResult{
			MatchIdx:     -1,
			CursorAbsRow: cursorAbsRow,
			CursorCol:    cursorCol,
		}
	}
	t.VTMu.Lock()
	defer t.VTMu.Unlock()
	return SearchCopyModeLocked(t.Session, &t.Scroll, query, cursorAbsRow, cursorCol, backward, incremental)
}

// SnapshotHints captures visible rows and OSC 8 links under VTMu, then resolves
// EffectiveCWD outside VTMu so hint scanning never holds the terminal lock.
func (t *Tab) SnapshotHints(wsRoot string) (HintsSnapshot, bool) {
	if t == nil {
		return HintsSnapshot{}, false
	}
	t.VTMu.Lock()
	if t.Session == nil {
		t.VTMu.Unlock()
		return HintsSnapshot{}, false
	}
	sess := t.Session
	dir := t.Dir
	rows := sess.SnapshotHintRows(t.Scroll)
	t.VTMu.Unlock()

	return HintsSnapshot{
		CWD:  ResolveHintsCWD(sess, dir, wsRoot),
		Rows: rows,
	}, true
}
