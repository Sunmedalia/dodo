package terminal

import (
	"regexp"
	"strings"
	"unicode"

	"dodo/internal/ui/pane"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

type searchMatch struct {
	absRow   int
	startCol int
	endCol   int
}

func (m *Model) enterCopyMode(startSearch bool) runtime.Cmd {
	_, viewH := m.viewportSize()
	if viewH < 1 {
		viewH = 1
	}
	if m.mode == modeLive {
		if m.scrollOffset == 0 {
			m.copyRow = m.buf.sbLen + m.cursorY
			m.copyCol = m.cursorX
		} else {
			m.copyRow = m.topAbsRow(viewH) + viewH/2
			m.copyCol = 0
		}
		m.copySel = selNone
		m.pendingG = false
		m.dragActive = false
		m.dragMoved = false
		m.forwardedMouseHeld = false
	}

	if startSearch {
		m.mode = modeSearch
		m.searchBackward = false
		m.searchQuery = ""
		m.searchRegexErr = ""
		m.searchMatches = nil
		m.searchMatchIdx = -1
	} else {
		m.mode = modeCopy
	}
	m.clampCopyCursor()

	if m.stream == nil || m.modes.AltScreen {
		return nil
	}
	if startSearch {
		total := min(m.buf.sbLen+viewH, 16384)
		const chunkSize = 4096
		limit := min(max(total, 200), chunkSize)
		if m.buf.sbLen+viewH > chunkSize {
			m.searchFetchNextOff = chunkSize
			m.searchFetchEnd = total
		} else {
			m.searchFetchNextOff = 0
			m.searchFetchEnd = 0
		}
		return m.fetchScrollbackCmd(0, limit)
	}
	const initialWindow = 512
	offset := 0
	if m.buf.sbLen > initialWindow {
		offset = m.buf.sbLen - initialWindow
	}
	limit := max(viewH+initialWindow, 200)
	if limit > 4096 {
		limit = 4096
	}
	return m.fetchScrollbackCmd(offset, limit)
}

func (m *Model) clampCopyCursor() {
	viewW, viewH := m.viewportSize()
	if viewW < 1 {
		viewW = max(1, m.buf.width)
	}
	if viewH < 1 {
		viewH = max(1, m.buf.height)
	}
	totalRows := m.buf.totalRowCount(viewH)
	m.copyRow = clampInt(m.copyRow, 0, totalRows-1)
	m.copyCol = clampInt(m.copyCol, 0, max(0, viewW-1))

	if m.modes.AltScreen {
		m.scrollOffset = 0
		return
	}
	sbLen := m.buf.sbLen
	topAbs := sbLen - m.scrollOffset
	botAbs := topAbs + viewH - 1
	if m.copyRow < topAbs {
		m.scrollOffset = sbLen - m.copyRow
	} else if m.copyRow > botAbs {
		m.scrollOffset = sbLen - (m.copyRow - viewH + 1)
	}
	m.scrollOffset = clampInt(m.scrollOffset, 0, sbLen)
}

func (m *Model) keepCopyCursorVisible(viewH int) {
	if viewH < 1 {
		return
	}
	topAbs := m.topAbsRow(viewH)
	botAbs := topAbs + viewH - 1
	if m.copyRow < topAbs {
		m.copyRow = topAbs
	} else if m.copyRow > botAbs {
		m.copyRow = botAbs
	}
}

func copyModeKeyName(ev *tcell.EventKey) string {
	if ev == nil {
		return ""
	}
	k := ev.Key()
	mod := ev.Modifiers()
	switch {
	case k == tcell.KeyEsc:
		return "escape"
	case k == tcell.KeyEnter && (k != tcell.KeyCtrlM || mod&tcell.ModCtrl == 0):
		return "enter"
	case k == tcell.KeyBackspace2, (k == tcell.KeyBackspace && (k != tcell.KeyCtrlH || mod&tcell.ModCtrl == 0)):
		return "backspace"
	case k == tcell.KeyUp:
		return "up"
	case k == tcell.KeyDown:
		return "down"
	case k == tcell.KeyLeft:
		return "left"
	case k == tcell.KeyRight:
		return "right"
	case k == tcell.KeyHome:
		return "home"
	case k == tcell.KeyEnd:
		return "end"
	case k == tcell.KeyPgUp:
		return "pageup"
	case k == tcell.KeyPgDn:
		return "pagedown"
	case k >= tcell.KeyCtrlA && k <= tcell.KeyCtrlZ:
		return "ctrl+" + string(rune('a'+(k-tcell.KeyCtrlA)))
	case k == tcell.KeyRune:
		s := ev.Str()
		if s == "" {
			return ""
		}
		if mod&tcell.ModCtrl != 0 && len(s) == 1 {
			r := rune(s[0])
			if r >= 'A' && r <= 'Z' {
				r = r - 'A' + 'a'
			}
			return "ctrl+" + string(r)
		}
		if s == " " {
			return "space"
		}
		return s
	}
	return ""
}

func (m *Model) handleCopyModeKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	key := copyModeKeyName(ev)
	if key == "" {
		return nil
	}
	viewW, viewH := m.viewportSize()
	if viewH < 1 {
		viewH = 1
	}

	if m.pendingG {
		m.pendingG = false
		if key == "g" {
			m.copyRow = 0
			m.copyCol = 0
			m.clampCopyCursor()
			return m.maybeFetchScrollbackCmd()
		}
	}

	switch key {
	case "escape":
		if m.copySel != selNone {
			m.copySel = selNone
			return nil
		}
		m.exitOverlayToLive()
		return nil

	case "q", "ctrl+c":
		m.exitOverlayToLive()
		return nil

	case "h", "left":
		m.copyCol--
	case "l", "right":
		m.copyCol++
	case "k", "up":
		m.copyRow--
	case "j", "down":
		m.copyRow++

	case "0", "home":
		m.copyCol = 0
	case "^":
		m.moveFirstNonBlank(viewW)
	case "$", "end":
		m.moveLineEnd(viewW)
	case "w":
		m.moveWordForward(viewW, viewH)
	case "b":
		m.moveWordBackward(viewW, viewH)
	case "e":
		m.moveWordEnd(viewW, viewH)

	case "g":
		m.pendingG = true
		return nil
	case "G":
		m.copyRow = m.buf.totalRowCount(viewH) - 1
		m.copyCol = 0
	case "H":
		m.copyRow = m.topAbsRow(viewH)
	case "M":
		m.copyRow = m.topAbsRow(viewH) + viewH/2
	case "[":
		m.jumpPromptLine(-1, viewH)
	case "]":
		m.jumpPromptLine(1, viewH)
	case "L":
		m.copyRow = m.topAbsRow(viewH) + viewH - 1

	case "ctrl+u":
		m.copyRow -= max(1, viewH/2)
	case "ctrl+d":
		m.copyRow += max(1, viewH/2)
	case "ctrl+b", "pageup":
		m.copyRow -= max(1, viewH-1)
	case "ctrl+f", "pagedown":
		m.copyRow += max(1, viewH-1)

	case "v", "space":
		if m.copySel == selChar {
			m.copySel = selNone
		} else {
			m.copySel = selChar
			m.copyAnchorRow = m.copyRow
			m.copyAnchorCol = m.copyCol
		}
	case "V":
		if m.copySel == selLine {
			m.copySel = selNone
		} else {
			m.copySel = selLine
			m.copyAnchorRow = m.copyRow
			m.copyAnchorCol = m.copyCol
		}
	case "ctrl+v":
		if m.copySel == selBlock {
			m.copySel = selNone
		} else {
			m.copySel = selBlock
			m.copyAnchorRow = m.copyRow
			m.copyAnchorCol = m.copyCol
		}

	case "y", "enter":
		mode := m.copySel
		ar, ac := m.copyAnchorRow, m.copyAnchorCol
		if mode == selNone {
			mode = selLine
			ar, ac = m.copyRow, m.copyCol
		}
		copied := m.buf.extractSelection(mode, ar, ac, m.copyRow, m.copyCol, viewW)
		if copied != "" && ctx.CopyText != nil {
			ctx.CopyText(copied)
		}
		m.exitOverlayToLive()
		return nil

	case "/":
		m.mode = modeSearch
		m.searchBackward = false
		m.searchQuery = ""
		m.searchRegexErr = ""
		return m.fetchFullSearchScrollbackCmd()
	case "?":
		m.mode = modeSearch
		m.searchBackward = true
		m.searchQuery = ""
		m.searchRegexErr = ""
		return m.fetchFullSearchScrollbackCmd()

	case "n":
		if len(m.searchMatches) > 0 {
			step := 1
			if m.searchBackward {
				step = -1
			}
			m.searchMatchIdx = (m.searchMatchIdx + step + len(m.searchMatches)) % len(m.searchMatches)
			m.jumpToSearchMatch()
			return m.maybeFetchScrollbackCmd()
		}
		return nil
	case "N":
		if len(m.searchMatches) > 0 {
			step := -1
			if m.searchBackward {
				step = 1
			}
			m.searchMatchIdx = (m.searchMatchIdx + step + len(m.searchMatches)) % len(m.searchMatches)
			m.jumpToSearchMatch()
			return m.maybeFetchScrollbackCmd()
		}
		return nil

	case "o":
		m.enterQuickHints(ctx)
		return nil

	default:
		return nil
	}

	m.clampCopyCursor()
	return m.maybeFetchScrollbackCmd()
}

func (m *Model) handleSearchKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	key := copyModeKeyName(ev)
	switch key {
	case "escape":
		m.mode = modeCopy
		return nil
	case "ctrl+c":
		m.exitOverlayToLive()
		return nil
	case "enter":
		m.recomputeSearchMatches(true)
		m.mode = modeCopy
		if len(m.searchMatches) == 0 && m.searchQuery != "" && ctx.Notify != nil {
			ctx.Notify("info", "Pattern not found: "+m.searchQuery)
		}
		return m.maybeFetchScrollbackCmd()
	case "backspace":
		runes := []rune(m.searchQuery)
		if len(runes) > 0 {
			m.searchQuery = string(runes[:len(runes)-1])
			m.recomputeSearchMatches(true)
		}
		return nil
	default:
		if ev.Key() == tcell.KeyRune && ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 && ev.Str() != "" {
			m.searchQuery += ev.Str()
			m.recomputeSearchMatches(true)
			return m.maybeFetchScrollbackCmd()
		}
	}
	return nil
}

func (m *Model) recomputeSearchMatches(jumpNearest bool) {
	m.searchMatches = nil
	m.searchMatchIdx = -1
	m.searchRegexErr = ""
	if m.searchQuery == "" {
		return
	}

	re, err := regexp.Compile("(?i)" + m.searchQuery)
	if err != nil {
		m.searchRegexErr = err.Error()
		re = regexp.MustCompile("(?i)" + regexp.QuoteMeta(m.searchQuery))
	}

	viewW, viewH := m.viewportSize()
	totalRows := m.buf.totalRowCount(viewH)
	const maxMatches = 2000

	for r := 0; r < totalRows && len(m.searchMatches) < maxMatches; r++ {
		line, colOfByte, _ := m.buf.rowPlainText(r, viewW)
		if line == "" {
			continue
		}
		for _, loc := range re.FindAllStringIndex(line, -1) {
			if loc[0] >= len(colOfByte) || loc[1] <= loc[0] {
				continue
			}
			sc := colOfByte[loc[0]]
			ec := colOfByte[min(loc[1]-1, len(colOfByte)-1)] + 1
			m.searchMatches = append(m.searchMatches, searchMatch{
				absRow:   r,
				startCol: sc,
				endCol:   ec,
			})
			if len(m.searchMatches) >= maxMatches {
				break
			}
		}
	}

	if len(m.searchMatches) == 0 {
		return
	}

	if m.searchBackward {
		idx := len(m.searchMatches) - 1
		for i := len(m.searchMatches) - 1; i >= 0; i-- {
			sm := m.searchMatches[i]
			if sm.absRow < m.copyRow || (sm.absRow == m.copyRow && sm.startCol <= m.copyCol) {
				idx = i
				break
			}
		}
		m.searchMatchIdx = idx
	} else {
		idx := 0
		for i, sm := range m.searchMatches {
			if sm.absRow > m.copyRow || (sm.absRow == m.copyRow && sm.startCol >= m.copyCol) {
				idx = i
				break
			}
		}
		m.searchMatchIdx = idx
	}

	if jumpNearest {
		m.jumpToSearchMatch()
	}
}

func (m *Model) jumpToSearchMatch() {
	if m.searchMatchIdx < 0 || m.searchMatchIdx >= len(m.searchMatches) {
		return
	}
	sm := m.searchMatches[m.searchMatchIdx]
	m.copyRow = sm.absRow
	m.copyCol = sm.startCol
	m.clampCopyCursor()
}

// --- Vi Word & Line Motions ---

func isWordRune(r rune) bool {
	return unicode.IsLetter(r) || unicode.IsDigit(r) || r == '_' || r == '-' || r == '.' || r == '/'
}

func (m *Model) moveFirstNonBlank(viewW int) {
	line, colOfByte, _ := m.buf.rowPlainText(m.copyRow, viewW)
	m.copyCol = 0
	for i, r := range line {
		if !unicode.IsSpace(r) && i < len(colOfByte) {
			m.copyCol = colOfByte[i]
			return
		}
	}
}

func (m *Model) moveLineEnd(viewW int) {
	line, colOfByte, _ := m.buf.rowPlainText(m.copyRow, viewW)
	if len(line) > 0 && len(colOfByte) > 0 {
		m.copyCol = colOfByte[len(line)-1]
	} else {
		m.copyCol = 0
	}
}

func (m *Model) moveWordForward(viewW, viewH int) {
	line, colOfByte, byteOfCol := m.buf.rowPlainText(m.copyRow, viewW)
	pos := 0
	if m.copyCol >= 0 && m.copyCol < len(byteOfCol) {
		pos = byteOfCol[m.copyCol]
	}
	runes := []rune(line)
	rIdx := byteOffsetToRuneIndex(line, pos)
	if rIdx < len(runes) {
		inWord := isWordRune(runes[rIdx])
		for rIdx < len(runes) && isWordRune(runes[rIdx]) == inWord && !unicode.IsSpace(runes[rIdx]) {
			rIdx++
		}
		for rIdx < len(runes) && unicode.IsSpace(runes[rIdx]) {
			rIdx++
		}
		if rIdx < len(runes) {
			bOff := runeCountToByteOffset(line, rIdx)
			if bOff < len(colOfByte) {
				m.copyCol = colOfByte[bOff]
				return
			}
		}
	}
	if m.copyRow+1 < m.buf.totalRowCount(viewH) {
		m.copyRow++
		m.moveFirstNonBlank(viewW)
	}
}

func (m *Model) moveWordBackward(viewW, viewH int) {
	line, colOfByte, byteOfCol := m.buf.rowPlainText(m.copyRow, viewW)
	pos := 0
	if m.copyCol >= 0 && m.copyCol < len(byteOfCol) {
		pos = byteOfCol[m.copyCol]
	}
	runes := []rune(line)
	rIdx := byteOffsetToRuneIndex(line, pos)
	if rIdx > 0 {
		rIdx--
		for rIdx > 0 && unicode.IsSpace(runes[rIdx]) {
			rIdx--
		}
		inWord := isWordRune(runes[rIdx])
		for rIdx > 0 && isWordRune(runes[rIdx-1]) == inWord && !unicode.IsSpace(runes[rIdx-1]) {
			rIdx--
		}
		bOff := runeCountToByteOffset(line, rIdx)
		if bOff < len(colOfByte) {
			m.copyCol = colOfByte[bOff]
			return
		}
	}
	if m.copyRow > 0 {
		m.copyRow--
		m.moveLineEnd(viewW)
	}
}

func (m *Model) moveWordEnd(viewW, viewH int) {
	line, colOfByte, byteOfCol := m.buf.rowPlainText(m.copyRow, viewW)
	pos := 0
	if m.copyCol >= 0 && m.copyCol < len(byteOfCol) {
		pos = byteOfCol[m.copyCol]
	}
	runes := []rune(line)
	rIdx := byteOffsetToRuneIndex(line, pos)
	if rIdx+1 < len(runes) {
		rIdx++
		for rIdx < len(runes) && unicode.IsSpace(runes[rIdx]) {
			rIdx++
		}
		if rIdx < len(runes) {
			inWord := isWordRune(runes[rIdx])
			for rIdx+1 < len(runes) && isWordRune(runes[rIdx+1]) == inWord && !unicode.IsSpace(runes[rIdx+1]) {
				rIdx++
			}
			bOff := runeCountToByteOffset(line, rIdx)
			if bOff < len(colOfByte) {
				m.copyCol = colOfByte[bOff]
				return
			}
		}
	}
	if m.copyRow+1 < m.buf.totalRowCount(viewH) {
		m.copyRow++
		m.copyCol = 0
	}
}

func (m *Model) isCellInSelection(absRow, col int) bool {
	if m.mode == modeCopy || m.mode == modeSearch {
		return cellInRange(m.copySel, m.copyAnchorRow, m.copyAnchorCol, m.copyRow, m.copyCol, absRow, col)
	}
	if m.dragActive && m.dragMoved {
		return cellInRange(selChar, m.dragAnchorRow, m.dragAnchorCol, m.dragCurRow, m.dragCurCol, absRow, col)
	}
	return false
}

func cellInRange(mode selMode, ar, ac, cr, cc, absRow, col int) bool {
	if mode == selNone {
		return false
	}
	r0, c0, r1, c1 := ar, ac, cr, cc
	if r0 > r1 || (r0 == r1 && c0 > c1) {
		r0, c0, r1, c1 = r1, c1, r0, c0
	}
	if absRow < r0 || absRow > r1 {
		return false
	}
	switch mode {
	case selLine:
		return true
	case selBlock:
		lo, hi := ac, cc
		if lo > hi {
			lo, hi = hi, lo
		}
		return col >= lo && col <= hi
	default: // selChar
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

func (m *Model) jumpPromptLine(dir, viewH int) {
	total := m.buf.totalRowCount(viewH)
	if total <= 1 || dir == 0 {
		return
	}
	if len(m.buf.promptRows) > 0 {
		if dir < 0 {
			best := -1
			for _, pr := range m.buf.promptRows {
				if pr >= 0 && pr < m.copyRow && pr > best {
					best = pr
				}
			}
			if best >= 0 {
				m.copyRow = best
				m.copyCol = 0
				return
			}
		} else {
			best := -1
			for _, pr := range m.buf.promptRows {
				if pr > m.copyRow && pr < total && (best < 0 || pr < best) {
					best = pr
				}
			}
			if best >= 0 {
				m.copyRow = best
				m.copyCol = 0
				return
			}
		}
	}
	w := max(1, m.buf.width)
	for r := m.copyRow + dir; r >= 0 && r < total; r += dir {
		line, _, _ := m.buf.rowPlainText(r, w)
		if looksLikeShellPrompt(line) {
			m.copyRow = r
			m.copyCol = 0
			return
		}
	}
}

func (m *Model) fetchFullSearchScrollbackCmd() runtime.Cmd {
	if m.stream == nil || m.modes.AltScreen || m.buf.sbLen <= 0 {
		return nil
	}
	_, viewH := m.viewportSize()
	total := min(m.buf.sbLen+viewH, 16384)
	const chunkSize = 4096
	limit := min(max(total, 200), chunkSize)
	if total > chunkSize {
		m.searchFetchNextOff = chunkSize
		m.searchFetchEnd = total
	} else {
		m.searchFetchNextOff = 0
		m.searchFetchEnd = 0
	}
	return m.fetchScrollbackCmd(0, limit)
}

func looksLikeShellPrompt(line string) bool {
	if line == "" {
		return false
	}
	// Trim leading spaces and inspect common shell prompt markers / bare idle prompts.
	s := strings.TrimSpace(line)
	if s == "" {
		return false
	}
	switch s {
	case "❯", "➜", "λ", "$", "#", "%", ">":
		return true
	}
	for _, marker := range []string{"❯ ", "➜ ", "λ ", "$ ", "# ", "% ", "> "} {
		if strings.HasPrefix(s, marker) {
			return true
		}
	}
	for _, suf := range []string{" ❯", " ➜", " $", " #", " %"} {
		if strings.HasSuffix(s, suf) {
			return true
		}
	}
	// Also detect `user@host ... $ ` / `dir % ` / `dir ❯ ` style prompts.
	for _, tok := range []string{" ❯ ", " ➜ ", " $ ", " # ", " % "} {
		if strings.Contains(s, tok) {
			return true
		}
	}
	return false
}
