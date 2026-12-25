package tui

import (
	"fmt"

	"dodo/internal/core"
	"dodo/internal/terminal"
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
	sessionToken   any
	feedSeq        uint64
	width          int
	height         int
	scroll         int
	palette        Palette
	sbLen          int
	cells          []termCell
	snapCells      []terminal.SnapshotCell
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
	matches        []core.TermSearchMatch
	matchIdx       int
	hints          []termHint
	hintInput      string
	lastViewW      int
	lastViewH      int
	lastInnerRect  core.Rect
}

func (c *termController) termView(paneID int) *termPaneView {
	if c.views == nil {
		c.views = map[int]*termPaneView{}
	}
	v, ok := c.views[paneID]
	if !ok {
		v = &termPaneView{matchIdx: -1}
		c.views[paneID] = v
	}
	return v
}

func (v *termPaneView) isActive() bool {
	return v != nil && v.mode != termModeLive
}

func (v *termPaneView) exitToLive(tab TerminalTabPort) {
	if v == nil {
		return
	}
	v.mode = termModeLive
	v.selMode = termSelNone
	v.pendingG = false
	v.hints = nil
	v.hintInput = ""
	if tab != nil {
		tab.ResetScroll()
	}
}

func (v *termPaneView) selModeToTerminal() terminal.CopySelectionMode {
	switch v.selMode {
	case termSelChar:
		return terminal.CopySelectChar
	case termSelLine:
		return terminal.CopySelectLine
	case termSelBlock:
		return terminal.CopySelectBlock
	default:
		return terminal.CopySelectNone
	}
}

func (v *termPaneView) applySearchResult(res core.TermCopySearchResult) {
	v.matches = res.Matches
	v.matchIdx = res.MatchIdx
	v.searchRegexErr = res.RegexErr
	if len(res.Matches) > 0 && res.MatchIdx >= 0 {
		v.cursorAbsRow = res.CursorAbsRow
		v.cursorCol = res.CursorCol
	}
}

func (c *termController) enterTerminalCopyMode(startSearch, backward, startHints bool) {
	a := c.a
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
	pDesc := a.paneDesc(p)
	if p == nil || pDesc.Kind != core.PaneTerminal {
		a.Toast("Focus a terminal pane to use Copy Mode")
		return
	}
	tab := paneTerminalPort(p)
	if tab == nil {
		return
	}
	v := c.termView(pDesc.ID)
	st, ok := tab.CopyModeState()
	if !ok {
		return
	}

	if v.mode == termModeLive {
		topAbs := max(0, st.SBLen-st.Scroll)
		if st.Scroll == 0 {
			v.cursorAbsRow = st.SBLen + st.CursorY
			v.cursorCol = st.CursorX
		} else {
			v.cursorAbsRow = topAbs + st.Height/2
			v.cursorCol = 0
		}
		v.selMode = termSelNone
		v.pendingG = false
	}
	v.lastViewW = max(1, st.Width)
	v.lastViewH = max(1, st.Height)

	switch {
	case startHints:
		c.populateTerminalHints(ws, p, tab, v)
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

func (v *termPaneView) jumpToMatch(tab TerminalTabPort) {
	if v.matchIdx < 0 || v.matchIdx >= len(v.matches) {
		return
	}
	m := v.matches[v.matchIdx]
	v.cursorAbsRow, v.cursorCol, _, _ = tab.ClampCopyCursor(m.AbsRow, m.StartCol)
}

func (c *termController) handleTerminalCopyModeKey(ws *core.Workspace, p *core.Pane, tab TerminalTabPort, v *termPaneView, e *tcell.EventKey, name string) {
	switch v.mode {
	case termModeHint:
		c.handleTerminalHintKey(ws, p, tab, v, e, name)
		return
	case termModeSearch:
		c.handleTerminalSearchKey(tab, v, e, name)
		return
	}

	st, ok := tab.CopyModeState()
	if !ok {
		return
	}
	sbLen := st.SBLen
	vtH := max(1, st.Height)
	promptRows := st.PromptRows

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
			v.cursorAbsRow, v.cursorCol, _, _ = tab.ClampCopyCursor(0, 0)
			return
		}
	}

	switch key {
	case "escape", "q", "ctrl+c":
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
		v.cursorAbsRow, v.cursorCol, _, _ = tab.CopyWordMotion(core.TermCopyLineFirstNonBlank, v.cursorAbsRow, v.cursorCol)
		return
	case "$", "end":
		v.cursorAbsRow, v.cursorCol, _, _ = tab.CopyWordMotion(core.TermCopyLineEnd, v.cursorAbsRow, v.cursorCol)
		return
	case "w":
		v.cursorAbsRow, v.cursorCol, _, _ = tab.CopyWordMotion(core.TermCopyWordForward, v.cursorAbsRow, v.cursorCol)
		return
	case "b":
		v.cursorAbsRow, v.cursorCol, _, _ = tab.CopyWordMotion(core.TermCopyWordBackward, v.cursorAbsRow, v.cursorCol)
		return
	case "e":
		v.cursorAbsRow, v.cursorCol, _, _ = tab.CopyWordMotion(core.TermCopyWordEnd, v.cursorAbsRow, v.cursorCol)
		return
	case "g":
		v.pendingG = true
		return
	case "G":
		v.cursorAbsRow = sbLen + vtH - 1
	case "H":
		v.cursorAbsRow = max(0, sbLen-st.Scroll)
	case "M":
		v.cursorAbsRow = max(0, sbLen-st.Scroll) + vtH/2
	case "L":
		v.cursorAbsRow = max(0, sbLen-st.Scroll) + vtH - 1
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
		copied := tab.ExtractCopySelection(v.selModeToTerminal(), v.anchorAbsRow, v.anchorCol, v.cursorAbsRow, v.cursorCol)
		if copied != "" {
			c.copyToClipboardWithOSC52(copied, fmt.Sprintf("Copied %d chars", len(copied)))
		}
		v.exitToLive(tab)
		return
	case "/":
		v.mode = termModeSearch
		v.searchBackward = false
		v.searchQuery = ""
		v.searchRegexErr = ""
		return
	case "?":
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
			v.jumpToMatch(tab)
		}
		return
	case "N":
		if len(v.matches) > 0 {
			step := -1
			if v.searchBackward {
				step = 1
			}
			v.matchIdx = (v.matchIdx + step + len(v.matches)) % len(v.matches)
			v.jumpToMatch(tab)
		}
		return
	case "o":
		c.enterTerminalCopyMode(false, false, true)
		return
	}

	v.cursorAbsRow, v.cursorCol, _, _ = tab.ClampCopyCursor(v.cursorAbsRow, v.cursorCol)
}
