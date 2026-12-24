package tui

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"

	"dodo/internal/core"
	"dodo/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/gdamore/tcell/v3"
)

type termViewMode uint8

const (
	termModeLive termViewMode = iota
	termModeCopy
	termModeSearch
	termModeHint
)

type termSelMode uint8

const (
	termSelNone termSelMode = iota
	termSelChar
	termSelLine
	termSelBlock
)

type termSearchMatch struct {
	absRow   int
	startCol int
	endCol   int // exclusive
}

type termHintKind uint8

const (
	termHintURL termHintKind = iota
	termHintFile
)

type termHint struct {
	label    string
	kind     termHintKind
	target   string // URL or absolute file path
	display  string
	line     int // 1-based line for files
	col      int
	absRow   int
	startCol int
	endCol   int
}

type termPaneView struct {
	contentRect    core.Rect
	session        *terminal.Session
	feedSeq        uint64
	width          int
	height         int
	scroll         int
	palette        Palette
	sbLen          int
	cells          []termCell
	cursorHidden   bool
	cursorX        int
	cursorY        int
	cursorStyle    tcell.CursorStyle
	cursorExplicit bool
	cursorColor    tcell.Color
	mode           termViewMode
	cursorAbsRow   int
	cursorCol      int
	selMode        termSelMode
	anchorAbsRow   int
	anchorCol      int
	pendingG       bool
	searchQuery    string
	searchBackward bool
	searchRegexErr string
	matches        []termSearchMatch
	matchIdx       int
	hints          []termHint
	hintInput      string
	lastViewW      int
	lastViewH      int
	lastInnerRect  core.Rect
}

func (a *App) termView(paneID int) *termPaneView {
	if a.termViews == nil {
		a.termViews = map[int]*termPaneView{}
	}
	v, ok := a.termViews[paneID]
	if !ok {
		v = &termPaneView{matchIdx: -1}
		a.termViews[paneID] = v
	}
	return v
}

func (v *termPaneView) isActive() bool {
	return v != nil && v.mode != termModeLive
}

func (v *termPaneView) exitToLive(tab *core.TerminalTab) {
	if v == nil {
		return
	}
	v.mode = termModeLive
	v.selMode = termSelNone
	v.pendingG = false
	v.hints = nil
	v.hintInput = ""
	if tab != nil {
		tab.Scroll = 0
	}
}

func (a *App) enterTerminalCopyMode(startSearch, backward, startHints bool) {
	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	var p *core.Pane
	if vs.Floating != nil && vs.Floating.Visible && vs.Floating.Pane != nil {
		p = vs.Floating.Pane
	} else {
		p = vs.ActivePane
	}
	if p == nil || p.Kind != core.PaneTerminal {
		a.Toast("Focus a terminal pane to use Copy Mode")
		return
	}
	tab := p.ActiveTerminal()
	if tab == nil {
		return
	}
	v := a.termView(p.ID)
	tab.VTMu.Lock()
	if tab.Session == nil {
		tab.VTMu.Unlock()
		return
	}
	sbLen := tab.Session.VT.ScrollbackLen()
	vtH := tab.Session.VT.Height()
	vtW := tab.Session.VT.Width()
	cur := tab.Session.VT.CursorPosition()
	tab.VTMu.Unlock()

	if v.mode == termModeLive {
		topAbs := max(0, sbLen-tab.Scroll)
		if tab.Scroll == 0 {
			v.cursorAbsRow = sbLen + cur.Y
			v.cursorCol = cur.X
		} else {
			v.cursorAbsRow = topAbs + vtH/2
			v.cursorCol = 0
		}
		v.selMode = termSelNone
		v.pendingG = false
	}
	v.lastViewW = max(1, vtW)
	v.lastViewH = max(1, vtH)

	switch {
	case startHints:
		a.populateTerminalHints(ws, p, tab, v)
		if len(v.hints) == 0 {
			a.Toast("No URLs or existing file paths found in terminal viewport")
			return
		}
		v.mode = termModeHint
		v.hintInput = ""
	case startSearch:
		v.mode = termModeSearch
		v.searchBackward = backward
		v.searchQuery = ""
		v.searchRegexErr = ""
		v.matches = nil
		v.matchIdx = -1
	default:
		v.mode = termModeCopy
	}
}

func termAbsCellAtLocked(sess *terminal.Session, sbLen, absRow, col int) *uv.Cell {
	if sess == nil || sess.VT == nil || absRow < 0 || col < 0 {
		return nil
	}
	if absRow < sbLen {
		return sess.VT.ScrollbackCellAt(col, absRow)
	}
	row := absRow - sbLen
	if row < 0 || row >= sess.VT.Height() {
		return nil
	}
	return sess.VT.CellAt(col, row)
}

// termRowRunesLocked returns a column-indexed slice of strings (width w) for absRow
// along with trimmed plain text and per-column byte offsets for regex mapping.
func termRowTextLocked(sess *terminal.Session, sbLen, absRow, w int) (text string, colOfByte []int, byteOfCol []int) {
	var b strings.Builder
	byteOfCol = make([]int, w+1)
	lastNonSpace := 0
	for col := 0; col < w; col++ {
		byteOfCol[col] = b.Len()
		cell := termAbsCellAtLocked(sess, sbLen, absRow, col)
		if cell != nil && cell.Width == 0 {
			continue
		}
		ch := " "
		if cell != nil && cell.Content != "" {
			ch = cell.Content
		}
		for range len(ch) {
			colOfByte = append(colOfByte, col)
		}
		b.WriteString(ch)
		if ch != " " {
			lastNonSpace = b.Len()
		}
	}
	byteOfCol[w] = b.Len()
	full := b.String()
	return full[:lastNonSpace], colOfByte, byteOfCol
}

func (v *termPaneView) clampAndFollow(tab *core.TerminalTab, sbLen, vtW, vtH int) {
	totalRows := sbLen + vtH
	if totalRows < 1 {
		totalRows = 1
	}
	if v.cursorAbsRow < 0 {
		v.cursorAbsRow = 0
	} else if v.cursorAbsRow >= totalRows {
		v.cursorAbsRow = totalRows - 1
	}
	if v.cursorCol < 0 {
		v.cursorCol = 0
	} else if vtW > 0 && v.cursorCol >= vtW {
		v.cursorCol = vtW - 1
	}
	topAbs := sbLen - tab.Scroll
	botAbs := topAbs + vtH - 1
	if v.cursorAbsRow < topAbs {
		tab.Scroll = sbLen - v.cursorAbsRow
	} else if v.cursorAbsRow > botAbs {
		tab.Scroll = sbLen - (v.cursorAbsRow - vtH + 1)
	}
	if tab.Scroll < 0 {
		tab.Scroll = 0
	}
	if tab.Scroll > sbLen {
		tab.Scroll = sbLen
	}
}

func (v *termPaneView) isCellSelected(absRow, col int) bool {
	if v.selMode == termSelNone {
		return false
	}
	r0, c0 := v.anchorAbsRow, v.anchorCol
	r1, c1 := v.cursorAbsRow, v.cursorCol
	if r0 > r1 || (r0 == r1 && c0 > c1) {
		r0, c0, r1, c1 = r1, c1, r0, c0
	}
	if absRow < r0 || absRow > r1 {
		return false
	}
	switch v.selMode {
	case termSelLine:
		return true
	case termSelBlock:
		lo, hi := v.anchorCol, v.cursorCol
		if lo > hi {
			lo, hi = hi, lo
		}
		return col >= lo && col <= hi
	default: // termSelChar
		if r0 == r1 {
			return col >= c0 && col <= c1
		}
		if absRow == r0 {
			return col >= c0
		}
		if absRow == r1 {
			return col <= c1
		}
		return true
	}
}

func (v *termPaneView) extractSelectionLocked(sess *terminal.Session, sbLen, w int) string {
	if v.selMode == termSelNone || sess == nil {
		return ""
	}
	r0, c0 := v.anchorAbsRow, v.anchorCol
	r1, c1 := v.cursorAbsRow, v.cursorCol
	if r0 > r1 || (r0 == r1 && c0 > c1) {
		r0, c0, r1, c1 = r1, c1, r0, c0
	}
	blo, bhi := v.anchorCol, v.cursorCol
	if blo > bhi {
		blo, bhi = bhi, blo
	}
	var lines []string
	for r := r0; r <= r1; r++ {
		startC, endC := 0, w-1
		switch v.selMode {
		case termSelLine:
			startC, endC = 0, w-1
		case termSelBlock:
			startC, endC = blo, min(bhi, w-1)
		default:
			if r == r0 {
				startC = c0
			}
			if r == r1 {
				endC = min(c1, w-1)
			}
		}
		var b strings.Builder
		for c := startC; c <= endC; c++ {
			cell := termAbsCellAtLocked(sess, sbLen, r, c)
			if cell != nil && cell.Width == 0 {
				continue
			}
			if cell == nil || cell.Content == "" {
				b.WriteByte(' ')
			} else {
				b.WriteString(cell.Content)
			}
		}
		lines = append(lines, strings.TrimRight(b.String(), " "))
	}
	return strings.Join(lines, "\n")
}

func (v *termPaneView) runRegexSearchLocked(sess *terminal.Session, sbLen, vtW, vtH int, incremental bool) {
	v.matches = nil
	v.matchIdx = -1
	v.searchRegexErr = ""
	q := v.searchQuery
	if q == "" || sess == nil {
		return
	}
	re, err := regexp.Compile("(?i)" + q)
	if err != nil {
		v.searchRegexErr = err.Error()
		re = regexp.MustCompile("(?i)" + regexp.QuoteMeta(q))
	}
	totalRows := sbLen + vtH
	startRow, endRow := 0, totalRows
	// Keep live incremental typing responsive even with 100k-line scrollback by
	// scanning a bounded 5,000-row window around the cursor; Enter scans everything.
	const maxIncrementalRows = 5000
	if incremental && totalRows > maxIncrementalRows {
		startRow = max(0, v.cursorAbsRow-maxIncrementalRows/2)
		endRow = startRow + maxIncrementalRows
		if endRow > totalRows {
			endRow = totalRows
			startRow = max(0, endRow-maxIncrementalRows)
		}
	}
	const maxMatches = 2000
	for r := startRow; r < endRow && len(v.matches) < maxMatches; r++ {
		line, colOfByte, _ := termRowTextLocked(sess, sbLen, r, vtW)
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
			v.matches = append(v.matches, termSearchMatch{
				absRow:   r,
				startCol: sc,
				endCol:   ec,
			})
			if len(v.matches) >= maxMatches {
				break
			}
		}
	}
	if len(v.matches) == 0 {
		return
	}
	// Pick nearest match relative to current cursor in requested direction.
	if v.searchBackward {
		idx := len(v.matches) - 1
		for i := len(v.matches) - 1; i >= 0; i-- {
			m := v.matches[i]
			if m.absRow < v.cursorAbsRow || (m.absRow == v.cursorAbsRow && m.startCol <= v.cursorCol) {
				idx = i
				break
			}
		}
		v.matchIdx = idx
	} else {
		idx := 0
		for i, m := range v.matches {
			if m.absRow > v.cursorAbsRow || (m.absRow == v.cursorAbsRow && m.startCol >= v.cursorCol) {
				idx = i
				break
			}
		}
		v.matchIdx = idx
	}
}

func (v *termPaneView) jumpToMatch(tab *core.TerminalTab, sbLen, vtW, vtH int) {
	if v.matchIdx < 0 || v.matchIdx >= len(v.matches) {
		return
	}
	m := v.matches[v.matchIdx]
	v.cursorAbsRow = m.absRow
	v.cursorCol = m.startCol
	v.clampAndFollow(tab, sbLen, vtW, vtH)
}

func (a *App) handleTerminalCopyModeKey(ws *core.Workspace, p *core.Pane, tab *core.TerminalTab, v *termPaneView, e *tcell.EventKey, name string) {
	switch v.mode {
	case termModeHint:
		a.handleTerminalHintKey(ws, p, tab, v, e, name)
		return
	case termModeSearch:
		a.handleTerminalSearchKey(tab, v, e, name)
		return
	}

	tab.VTMu.Lock()
	if tab.Session == nil {
		tab.VTMu.Unlock()
		return
	}
	sbLen := tab.Session.VT.ScrollbackLen()
	vtW := max(1, tab.Session.VT.Width())
	vtH := max(1, tab.Session.VT.Height())
	promptRows := tab.Session.PromptRows()

	// Preserve case for plain Vi runes (normalizeKey lowercases KeyRune without Ctrl/Alt).
	key := name
	if e.Key() == tcell.KeyRune && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 && e.Str() != "" {
		if e.Str() == " " {
			key = "space"
		} else {
			key = e.Str()
		}
	}

	if v.pendingG {
		v.pendingG = false
		if key == "g" {
			v.cursorAbsRow = 0
			v.cursorCol = 0
			v.clampAndFollow(tab, sbLen, vtW, vtH)
			tab.VTMu.Unlock()
			return
		}
	}

	switch key {
	case "escape", "q", "ctrl+c":
		tab.VTMu.Unlock()
		if v.selMode != termSelNone && name == "escape" {
			v.selMode = termSelNone
			return
		}
		v.exitToLive(tab)
		return
	case "h", "left":
		v.cursorCol--
	case "l", "right":
		v.cursorCol++
	case "k", "up":
		v.cursorAbsRow--
	case "j", "down":
		v.cursorAbsRow++
	case "0", "home":
		v.cursorCol = 0
	case "^":
		line, colOfByte, _ := termRowTextLocked(tab.Session, sbLen, v.cursorAbsRow, vtW)
		v.cursorCol = 0
		for i, r := range line {
			if !unicode.IsSpace(r) && i < len(colOfByte) {
				v.cursorCol = colOfByte[i]
				break
			}
		}
	case "$", "end":
		line, colOfByte, _ := termRowTextLocked(tab.Session, sbLen, v.cursorAbsRow, vtW)
		if len(line) > 0 && len(colOfByte) > 0 {
			v.cursorCol = colOfByte[len(line)-1]
		} else {
			v.cursorCol = 0
		}
	case "w":
		v.moveWordForwardLocked(tab.Session, sbLen, vtW, vtH)
	case "b":
		v.moveWordBackwardLocked(tab.Session, sbLen, vtW)
	case "e":
		v.moveWordEndLocked(tab.Session, sbLen, vtW, vtH)
	case "g":
		v.pendingG = true
		tab.VTMu.Unlock()
		return
	case "G":
		v.cursorAbsRow = sbLen + vtH - 1
	case "H":
		v.cursorAbsRow = max(0, sbLen-tab.Scroll)
	case "M":
		v.cursorAbsRow = max(0, sbLen-tab.Scroll) + vtH/2
	case "L":
		v.cursorAbsRow = max(0, sbLen-tab.Scroll) + vtH - 1
	case "ctrl+u":
		v.cursorAbsRow -= max(1, vtH/2)
	case "ctrl+d":
		v.cursorAbsRow += max(1, vtH/2)
	case "ctrl+b", "pageup", "shift+pageup":
		v.cursorAbsRow -= max(1, vtH-1)
	case "ctrl+f", "pagedown", "shift+pagedown":
		v.cursorAbsRow += max(1, vtH-1)
	case "[":
		// Jump to previous OSC 133 prompt marker.
		for i := len(promptRows) - 1; i >= 0; i-- {
			if promptRows[i] < v.cursorAbsRow {
				v.cursorAbsRow = promptRows[i]
				v.cursorCol = 0
				break
			}
		}
	case "]":
		// Jump to next OSC 133 prompt marker.
		for _, pr := range promptRows {
			if pr > v.cursorAbsRow {
				v.cursorAbsRow = pr
				v.cursorCol = 0
				break
			}
		}
	case "v", "space":
		if v.selMode == termSelChar {
			v.selMode = termSelNone
		} else {
			v.selMode = termSelChar
			v.anchorAbsRow = v.cursorAbsRow
			v.anchorCol = v.cursorCol
		}
	case "V":
		if v.selMode == termSelLine {
			v.selMode = termSelNone
		} else {
			v.selMode = termSelLine
			v.anchorAbsRow = v.cursorAbsRow
			v.anchorCol = v.cursorCol
		}
	case "ctrl+v":
		if v.selMode == termSelBlock {
			v.selMode = termSelNone
		} else {
			v.selMode = termSelBlock
			v.anchorAbsRow = v.cursorAbsRow
			v.anchorCol = v.cursorCol
		}
	case "y", "enter":
		if v.selMode == termSelNone {
			// Yank current line if no explicit selection.
			v.selMode = termSelLine
			v.anchorAbsRow = v.cursorAbsRow
			v.anchorCol = v.cursorCol
		}
		copied := v.extractSelectionLocked(tab.Session, sbLen, vtW)
		tab.VTMu.Unlock()
		if copied != "" {
			a.copyToClipboardWithOSC52(copied, fmt.Sprintf("Copied %d chars", len(copied)))
		}
		v.exitToLive(tab)
		return
	case "/":
		tab.VTMu.Unlock()
		v.mode = termModeSearch
		v.searchBackward = false
		v.searchQuery = ""
		v.searchRegexErr = ""
		return
	case "?":
		tab.VTMu.Unlock()
		v.mode = termModeSearch
		v.searchBackward = true
		v.searchQuery = ""
		v.searchRegexErr = ""
		return
	case "n":
		if len(v.matches) > 0 {
			step := 1
			if v.searchBackward {
				step = -1
			}
			v.matchIdx = (v.matchIdx + step + len(v.matches)) % len(v.matches)
			v.jumpToMatch(tab, sbLen, vtW, vtH)
		}
		tab.VTMu.Unlock()
		return
	case "N":
		if len(v.matches) > 0 {
			step := -1
			if v.searchBackward {
				step = 1
			}
			v.matchIdx = (v.matchIdx + step + len(v.matches)) % len(v.matches)
			v.jumpToMatch(tab, sbLen, vtW, vtH)
		}
		tab.VTMu.Unlock()
		return
	case "o":
		tab.VTMu.Unlock()
		a.enterTerminalCopyMode(false, false, true)
		return
	}

	v.clampAndFollow(tab, sbLen, vtW, vtH)
	tab.VTMu.Unlock()
}

func isWordChar(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.' || r == '/'
}

func (v *termPaneView) moveWordForwardLocked(sess *terminal.Session, sbLen, vtW, vtH int) {
	line, colOfByte, byteOfCol := termRowTextLocked(sess, sbLen, v.cursorAbsRow, vtW)
	pos := 0
	if v.cursorCol < len(byteOfCol) {
		pos = byteOfCol[v.cursorCol]
	}
	runes := []rune(line)
	rIdx := len([]rune(line[:min(pos, len(line))]))
	if rIdx < len(runes) {
		inWord := isWordChar(runes[rIdx])
		for rIdx < len(runes) && isWordChar(runes[rIdx]) == inWord && !unicode.IsSpace(runes[rIdx]) {
			rIdx++
		}
		for rIdx < len(runes) && unicode.IsSpace(runes[rIdx]) {
			rIdx++
		}
		if rIdx < len(runes) {
			bOff := len(string(runes[:rIdx]))
			if bOff < len(colOfByte) {
				v.cursorCol = colOfByte[bOff]
				return
			}
		}
	}
	if v.cursorAbsRow+1 < sbLen+vtH {
		v.cursorAbsRow++
		v.cursorCol = 0
	}
}
