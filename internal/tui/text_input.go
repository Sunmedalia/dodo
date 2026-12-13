package tui

import (
	"strings"
	"unicode"

	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// singleLineInputState tracks cursor and horizontal scroll viewport state for
// any single-line editable or filter field. It syncs seamlessly with an external
// string value so callers/tests that mutate the string directly remain valid.
type singleLineInputState struct {
	lastVal string
	cursor  int // rune offset in []rune(val)
	scrollX int // horizontal display-cell offset
	inited  bool
}

func (s *singleLineInputState) sync(val string) []rune {
	runes := []rune(val)
	if !s.inited || val != s.lastVal {
		s.lastVal = val
		s.cursor = len(runes)
		s.inited = true
	}
	if s.cursor < 0 {
		s.cursor = 0
	}
	if s.cursor > len(runes) {
		s.cursor = len(runes)
	}
	return runes
}

func (s *singleLineInputState) commit(val *string, runes []rune, cursor int) {
	if cursor < 0 {
		cursor = 0
	}
	if cursor > len(runes) {
		cursor = len(runes)
	}
	next := string(runes)
	*val = next
	s.lastVal = next
	s.cursor = cursor
	s.inited = true
}

// handleKey processes standard single-line editing & cursor-motion keys on *val.
// Returns handled=true if the key was consumed, and changed=true if *val changed.
func (s *singleLineInputState) handleKey(val *string, e *tcell.EventKey, name string) (handled bool, changed bool) {
	runes := s.sync(*val)
	switch name {
	case "left":
		if s.cursor > 0 {
			s.cursor = prevGraphemeBoundary(runes, s.cursor)
		}
		return true, false
	case "right":
		if s.cursor < len(runes) {
			s.cursor = nextGraphemeBoundary(runes, s.cursor)
		}
		return true, false
	case "home", "ctrl+a":
		s.cursor = 0
		return true, false
	case "end", "ctrl+e":
		s.cursor = len(runes)
		return true, false
	case "backspace":
		if s.cursor > 0 {
			prev := prevGraphemeBoundary(runes, s.cursor)
			next := make([]rune, 0, len(runes)-(s.cursor-prev))
			next = append(next, runes[:prev]...)
			next = append(next, runes[s.cursor:]...)
			s.commit(val, next, prev)
			return true, true
		}
		return true, false
	case "delete":
		if s.cursor < len(runes) {
			after := nextGraphemeBoundary(runes, s.cursor)
			next := make([]rune, 0, len(runes)-(after-s.cursor))
			next = append(next, runes[:s.cursor]...)
			next = append(next, runes[after:]...)
			s.commit(val, next, s.cursor)
			return true, true
		}
		return true, false
	case "ctrl+u":
		if s.cursor > 0 {
			next := append([]rune(nil), runes[s.cursor:]...)
			s.commit(val, next, 0)
			return true, true
		}
		if len(runes) > 0 {
			s.commit(val, nil, 0)
			return true, true
		}
		return true, false
	case "ctrl+k":
		if s.cursor < len(runes) {
			next := append([]rune(nil), runes[:s.cursor]...)
			s.commit(val, next, s.cursor)
			return true, true
		}
		return true, false
	case "ctrl+w":
		if s.cursor > 0 {
			p := s.cursor
			for p > 0 && unicode.IsSpace(runes[p-1]) {
				p--
			}
			for p > 0 && !unicode.IsSpace(runes[p-1]) {
				p--
			}
			next := make([]rune, 0, len(runes)-(s.cursor-p))
			next = append(next, runes[:p]...)
			next = append(next, runes[s.cursor:]...)
			s.commit(val, next, p)
			return true, true
		}
		return true, false
	default:
		if str := e.Str(); str != "" && e.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 {
			ins := []rune(str)
			next := make([]rune, 0, len(runes)+len(ins))
			next = append(next, runes[:s.cursor]...)
			next = append(next, ins...)
			next = append(next, runes[s.cursor:]...)
			s.commit(val, next, s.cursor+len(ins))
			return true, true
		}
	}
	return false, false
}

// drawSingleLineInput renders a single-line editable field at (x, y) within maxW
// cells, panning horizontally so the cursor (and newly typed characters) always
// stay visible instead of right-truncating with an ellipsis.
func (a *App) drawSingleLineInput(x, y, maxW int, val string, state *singleLineInputState, secret bool, st tcell.Style, placeholder string, phSt tcell.Style, showCursor bool) {
	if maxW <= 0 {
		return
	}
	if state == nil {
		tmp := singleLineInputState{}
		state = &tmp
	}
	runes := state.sync(val)
	if len(runes) == 0 {
		state.scrollX = 0
		if placeholder != "" {
			a.put(x, y, maxW, a.fit(placeholder, maxW), phSt)
		}
		if showCursor && a.screen != nil {
			a.screen.ShowCursor(x, y)
		}
		return
	}

	// Build display clusters and exact visual cursor column.
	type inputCluster struct {
		str   string
		width int
		col   int
	}
	var clusters []inputCluster
	curCol := 0
	totalW := 0
	if secret {
		mask := a.secretMask()
		mw := max(1, displayWidth(mask))
		clusters = make([]inputCluster, len(runes))
		for i := range runes {
			if i == state.cursor {
				curCol = totalW
			}
			clusters[i] = inputCluster{str: mask, width: mw, col: totalW}
			totalW += mw
		}
		if state.cursor >= len(runes) {
			curCol = totalW
		}
	} else {
		g := uniseg.NewGraphemes(val)
		runeIdx := 0
		foundCur := false
		for g.Next() {
			gs := g.Str()
			rc := len([]rune(gs))
			disp := gs
			if disp == "\t" {
				disp = " "
			}
			for _, r := range disp {
				if r < 32 || r == 127 {
					disp = " "
					break
				}
			}
			w := max(1, displayWidth(disp))
			if !foundCur && state.cursor >= runeIdx && state.cursor < runeIdx+rc {
				curCol = totalW
				foundCur = true
			}
			clusters = append(clusters, inputCluster{str: disp, width: w, col: totalW})
			totalW += w
			runeIdx += rc
		}
		if !foundCur {
			curCol = totalW
		}
	}

	// Keep cursor inside [scrollX, scrollX+maxW-1], leaving room for the cursor
	// cell at the end of the text and collapsing excess scroll when text shrinks.
	if state.scrollX < 0 {
		state.scrollX = 0
	}
	maxScroll := max(0, totalW-maxW+1)
	if !showCursor {
		maxScroll = max(0, totalW-maxW)
	}
	if state.scrollX > maxScroll {
		state.scrollX = maxScroll
	}
	// Reserve 1 cell margin on left/right overflow when wide enough so typing at
	// the edge stays legible next to overflow indicators.
	margin := 0
	if maxW >= 6 {
		margin = 1
	}
	if curCol < state.scrollX+margin {
		state.scrollX = max(0, curCol-margin)
	}
	rightEdge := state.scrollX + maxW - 1
	if showCursor {
		if curCol > rightEdge {
			state.scrollX = curCol - (maxW - 1)
		}
	} else if curCol >= state.scrollX+maxW {
		state.scrollX = curCol - maxW + 1
	}
	if state.scrollX < 0 {
		state.scrollX = 0
	}

	// Draw visible viewport slice [scrollX, scrollX+maxW), tracking wide-char
	// cell boundaries so overflow indicators never split a 2-cell glyph in half.
	drawn := 0
	leftWide := false  // true if cell 0 starts a 2-cell grapheme occupying [0,1]
	rightWide := false // true if cell maxW-1 is the trailing half of a 2-cell grapheme at [maxW-2,maxW-1]
	for _, cl := range clusters {
		endCol := cl.col + cl.width
		if endCol <= state.scrollX {
			continue
		}
		if cl.col >= state.scrollX+maxW {
			break
		}
		if cl.col < state.scrollX {
			// Wide grapheme partially off the left edge.
			pad := min(endCol-state.scrollX, maxW-drawn)
			for i := 0; i < pad; i++ {
				if a.screen != nil {
					a.screen.Put(x+drawn, y, " ", st)
				}
				drawn++
			}
			continue
		}
		if drawn+cl.width > maxW {
			break
		}
		if cl.width > 1 {
			if drawn == 0 {
				leftWide = true
			}
			if drawn+cl.width == maxW {
				rightWide = true
			}
		}
		if a.screen != nil {
			a.screen.Put(x+drawn, y, cl.str, st)
		}
		drawn += cl.width
	}

	// Subtle horizontal overflow indicators (without covering the active cursor cell
	// or leaving orphaned halves of 2-cell wide characters).
	curScreenOff := curCol - state.scrollX
	if a.screen != nil && maxW >= 4 {
		leftMark, rightMark := "‹", "›"
		if a.ascii {
			leftMark, rightMark = "<", ">"
		}
		indSt := st.Foreground(a.palette.Muted)
		if state.scrollX > 0 && (!showCursor || curScreenOff > 0) {
			if leftWide && (!showCursor || curScreenOff != 1) {
				a.screen.Put(x+1, y, " ", st)
			}
			a.screen.Put(x, y, leftMark, indSt)
		}
		if totalW > state.scrollX+maxW && (!showCursor || curScreenOff < maxW-1) {
			if rightWide && showCursor && curScreenOff == maxW-2 {
				// Cursor sits on a 2-cell wide character occupying [maxW-2, maxW-1];
				// skip drawing the right overflow marker so we never split the glyph under cursor.
			} else {
				if rightWide {
					a.screen.Put(x+maxW-2, y, " ", st)
				}
				a.screen.Put(x+maxW-1, y, rightMark, indSt)
			}
		}
	}

	if showCursor && a.screen != nil {
		cx := x + max(0, min(maxW-1, curScreenOff))
		a.screen.ShowCursor(cx, y)
	}
}

// renderSingleLinePreview returns the visible text slice for tests or non-screen uses.
func singleLineVisibleSlice(val string, cursor, maxW int, ascii bool) (shown string, curOff int) {
	if maxW <= 0 || val == "" {
		return "", 0
	}
	var st singleLineInputState
	st.inited = true
	st.lastVal = val
	st.cursor = cursor
	runes := st.sync(val)
	var b strings.Builder
	totalW := 0
	curCol := 0
	for i, r := range runes {
		if i == st.cursor {
			curCol = totalW
		}
		totalW += max(1, displayWidth(string(r)))
	}
	if st.cursor >= len(runes) {
		curCol = totalW
	}
	scrollX := max(0, curCol-(maxW-1))
	col := 0
	for _, r := range runes {
		rs := string(r)
		w := max(1, displayWidth(rs))
		if col+w > scrollX && col < scrollX+maxW {
			b.WriteString(rs)
		}
		col += w
	}
	_ = ascii
	return b.String(), max(0, min(maxW-1, curCol-scrollX))
}
