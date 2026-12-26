package kit

import (
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/syntax"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// RawSource returns the raw unexpanded source string currently loaded.
func (cv *CodeView) RawSource() string {
	if cv == nil {
		return ""
	}
	return cv.rawSource
}

// ToggleWrap toggles soft line wrapping in CodeView and returns the new state.
func (cv *CodeView) ToggleWrap() bool {
	if cv == nil {
		return false
	}
	cv.WrapLines = !cv.WrapLines
	if cv.WrapLines {
		cv.ScrollX = 0
	}
	cv.clampScroll(cv.effectiveViewH())
	return cv.WrapLines
}

// ToggleVisualSelect toggles line-range visual selection anchored at CursorLine.
func (cv *CodeView) ToggleVisualSelect() bool {
	if cv == nil || len(cv.lines) == 0 {
		return false
	}
	if cv.SelectActive {
		cv.SelectActive = false
		return false
	}
	cv.clampCursor()
	cv.SelectActive = true
	cv.SelectAnchor = cv.CursorLine
	return true
}

// ClearSelection clears active visual line selection.
func (cv *CodeView) ClearSelection() {
	if cv == nil {
		return
	}
	cv.SelectActive = false
}

func (cv *CodeView) clampCursor() {
	if len(cv.lines) == 0 {
		cv.CursorLine = 0
		cv.SelectActive = false
		return
	}
	if cv.CursorLine < 0 {
		cv.CursorLine = 0
	}
	if cv.CursorLine >= len(cv.lines) {
		cv.CursorLine = len(cv.lines) - 1
	}
	if cv.SelectAnchor < 0 {
		cv.SelectAnchor = 0
	}
	if cv.SelectAnchor >= len(cv.lines) {
		cv.SelectAnchor = len(cv.lines) - 1
	}
}

// SetCursorLine moves CursorLine to 0-based idx and scrolls it into view.
func (cv *CodeView) SetCursorLine(idx int) {
	if cv == nil || len(cv.lines) == 0 {
		return
	}
	cv.CursorLine = idx
	cv.clampCursor()
	cv.ensureCursorVisible()
}

// MoveCursor shifts CursorLine by delta lines and keeps it visible.
func (cv *CodeView) MoveCursor(delta int) bool {
	if cv == nil || len(cv.lines) == 0 || delta == 0 {
		return false
	}
	prev := cv.CursorLine
	cv.CursorLine += delta
	cv.clampCursor()
	cv.ensureCursorVisible()
	return cv.CursorLine != prev
}

type codeWrapCache struct {
	valid           bool
	contentRev      uint64
	startLine       int
	showLineNumbers bool
	showScrollbar   bool
	availW          int
	viewH           int
	gutterW         int
	codeW           int
	hasScrollbar    bool
	rows            []wrappedVisualRow
	lineStarts      []int
}

func (cv *CodeView) ensureCursorVisible() {
	viewH := cv.effectiveViewH()
	startRow, endRow := cv.visualRowRangeForLine(cv.CursorLine)
	if endRow-startRow+1 >= viewH {
		// Single wrapped line is taller than the viewport: anchor cleanly at
		// startRow unless the viewport is already scrolled inside this line.
		if cv.ScrollY < startRow || cv.ScrollY+viewH-1 > endRow {
			cv.ScrollY = startRow
		}
	} else if startRow < cv.ScrollY {
		cv.ScrollY = startRow
	} else if endRow >= cv.ScrollY+viewH {
		cv.ScrollY = endRow - viewH + 1
	}
	cv.clampScroll(viewH)
}

func (cv *CodeView) ensureWrappedLayout(availW, viewH int) *codeWrapCache {
	if availW <= 0 {
		availW = 80
	}
	if viewH <= 0 {
		viewH = 1
	}
	baseLine := max(1, cv.StartLine)
	c := &cv.wrapCache
	if c.valid &&
		c.contentRev == cv.contentRev &&
		c.startLine == baseLine &&
		c.showLineNumbers == cv.ShowLineNumbers &&
		c.showScrollbar == cv.ShowScrollbar &&
		c.availW == availW &&
		c.viewH == viewH {
		return c
	}
	gutterW, codeW, rows, lineStarts := cv.buildWrappedLayout(availW)
	hasSB := cv.ShowScrollbar && len(rows) > viewH && availW > 1
	if hasSB {
		gutterW, codeW, rows, lineStarts = cv.buildWrappedLayout(availW - 1)
	}
	c.valid = true
	c.contentRev = cv.contentRev
	c.startLine = baseLine
	c.showLineNumbers = cv.ShowLineNumbers
	c.showScrollbar = cv.ShowScrollbar
	c.availW = availW
	c.viewH = viewH
	c.gutterW = gutterW
	c.codeW = codeW
	c.hasScrollbar = hasSB
	c.rows = rows
	c.lineStarts = lineStarts
	return c
}

func (cv *CodeView) buildWrappedLayout(availW int) (gutterW, codeW int, rows []wrappedVisualRow, lineStarts []int) {
	baseLine := max(1, cv.StartLine)
	numDigits := len(strconv.Itoa(max(1, baseLine+len(cv.lines)-1)))
	if cv.ShowLineNumbers && availW > numDigits+3 {
		gutterW = numDigits + 3
	}
	codeW = max(1, availW-gutterW)
	rows = make([]wrappedVisualRow, 0, len(cv.lines))
	lineStarts = make([]int, len(cv.lines))
	for i, line := range cv.lines {
		lineStarts[i] = len(rows)
		starts := wrapLineCols(line, codeW)
		for segIdx, sc := range starts {
			rows = append(rows, wrappedVisualRow{
				lineIdx:  i,
				startCol: sc,
				isFirst:  segIdx == 0,
			})
		}
	}
	return gutterW, codeW, rows, lineStarts
}

func (cv *CodeView) visualRowCount() int {
	if cv == nil || len(cv.lines) == 0 {
		return 0
	}
	if !cv.WrapLines {
		return len(cv.lines)
	}
	return len(cv.ensureWrappedLayout(cv.lastRect.W, cv.effectiveViewH()).rows)
}

func (cv *CodeView) visualRowForLine(line int) int {
	start, _ := cv.visualRowRangeForLine(line)
	return start
}

func (cv *CodeView) visualRowRangeForLine(line int) (start, end int) {
	if cv == nil || len(cv.lines) == 0 {
		return 0, 0
	}
	if line < 0 {
		line = 0
	}
	if line >= len(cv.lines) {
		line = len(cv.lines) - 1
	}
	if !cv.WrapLines {
		return line, line
	}
	c := cv.ensureWrappedLayout(cv.lastRect.W, cv.effectiveViewH())
	start = c.lineStarts[line]
	end = len(c.rows) - 1
	if line+1 < len(c.lineStarts) {
		end = max(start, c.lineStarts[line+1]-1)
	}
	return start, end
}

func (cv *CodeView) visualRowForLineByte(line, startByte int) int {
	start, end := cv.visualRowRangeForLine(line)
	if !cv.WrapLines || start >= end || startByte <= 0 || line < 0 || line >= len(cv.lines) {
		return start
	}
	txt := cv.lines[line]
	if startByte > len(txt) {
		startByte = len(txt)
	}
	col := render.MeasureWidth(txt[:startByte])
	c := cv.ensureWrappedLayout(cv.lastRect.W, cv.effectiveViewH())
	res := start
	for vr := start; vr <= end && vr < len(c.rows); vr++ {
		if c.rows[vr].startCol <= col {
			res = vr
		} else {
			break
		}
	}
	return res
}

func (cv *CodeView) scrollToMatch(m SearchMatch) {
	if cv == nil || len(cv.lines) == 0 {
		return
	}
	line := max(0, min(m.Line, len(cv.lines)-1))
	if cv.ShowCursor {
		cv.CursorLine = line
	}
	targetRow := cv.visualRowForLineByte(line, m.StartByte)
	viewH := cv.effectiveViewH()
	if targetRow < cv.ScrollY || targetRow >= cv.ScrollY+viewH {
		cv.ScrollY = max(0, targetRow-viewH/3)
	}
	cv.clampScroll(viewH)
}

// SelectedRange returns the inclusive 1-based file line range when visual line
// selection is active.
func (cv *CodeView) SelectedRange() (startLine, endLine int, ok bool) {
	if cv == nil || !cv.SelectActive || len(cv.lines) == 0 {
		return 0, 0, false
	}
	cv.clampCursor()
	lo := min(cv.SelectAnchor, cv.CursorLine)
	hi := max(cv.SelectAnchor, cv.CursorLine)
	base := max(1, cv.StartLine)
	return base + lo, base + hi, true
}

// SelectedText returns the lines currently covered by visual line selection.
func (cv *CodeView) SelectedText() string {
	if cv == nil || !cv.SelectActive || len(cv.lines) == 0 {
		return ""
	}
	cv.clampCursor()
	lo := min(cv.SelectAnchor, cv.CursorLine)
	hi := max(cv.SelectAnchor, cv.CursorLine)
	return strings.Join(cv.lines[lo:hi+1], "\n")
}

func (cv *CodeView) isLineSelected(lineIdx int) bool {
	if !cv.SelectActive || len(cv.lines) == 0 {
		return false
	}
	lo := min(cv.SelectAnchor, cv.CursorLine)
	hi := max(cv.SelectAnchor, cv.CursorLine)
	return lineIdx >= lo && lineIdx <= hi
}

type wrappedVisualRow struct {
	lineIdx  int
	startCol int
	isFirst  bool
}

func wrapLineCols(line string, codeW int) []int {
	if codeW <= 0 || line == "" {
		return []int{0}
	}
	starts := []int{0}
	col := 0
	rowCol := 0
	g := uniseg.NewGraphemes(line)
	for g.Next() {
		gw := render.GraphemeWidth(g.Str())
		if gw <= 0 {
			continue
		}
		if rowCol > 0 && rowCol+gw > codeW {
			starts = append(starts, col)
			rowCol = 0
		}
		col += gw
		rowCol += gw
	}
	return starts
}

func (cv *CodeView) renderWrapped(c *render.Canvas, hm *render.HitMap, rect layout.Rect, th theme.Theme) {
	baseSt := th.BaseStyle()
	c.Fill(rect, ' ', baseSt)

	if len(cv.lines) == 0 {
		return
	}

	baseLine := max(1, cv.StartLine)
	numDigits := len(strconv.Itoa(max(1, baseLine+len(cv.lines)-1)))

	contentRect := rect
	wl := cv.ensureWrappedLayout(rect.W, rect.H)
	gutterW, codeW, vrows := wl.gutterW, wl.codeW, wl.rows
	hasScrollbar := wl.hasScrollbar
	if hasScrollbar {
		contentRect.W--
	}

	maxScroll := max(0, len(vrows)-rect.H)
	if cv.ScrollY < 0 {
		cv.ScrollY = 0
	}
	if cv.ScrollY > maxScroll {
		cv.ScrollY = maxScroll
	}

	if hasScrollbar {
		sbRect := layout.Rect{X: rect.X + contentRect.W, Y: rect.Y, W: 1, H: rect.H}
		trackSt := tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0)
		thumbSt := tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface0)
		c.DrawScrollbar(sbRect, len(vrows), rect.H, cv.ScrollY, trackSt, thumbSt)
		if hm != nil {
			hm.Add(render.HitTarget{
				Rect:   sbRect,
				Kind:   render.HitScrollTrack,
				ID:     cv.ID,
				ZIndex: cv.ZIndex,
			})
		}
	}

	codeX := contentRect.X + gutterW
	numSt := th.MutedStyle()
	cursorNumSt := tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface0).Bold(true)
	sepSt := tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0)
	cursorSepSt := tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface0).Bold(true)
	selBg := th.SurfaceAccent
	selBaseSt := tcell.StyleDefault.Foreground(th.TextPrimary).Background(selBg)
	selNumSt := tcell.StyleDefault.Foreground(th.Accent).Background(selBg).Bold(true)
	selSepSt := tcell.StyleDefault.Foreground(th.Accent).Background(selBg)
	matchSt := th.BadgeStyle(th.AccentSoft)
	activeMatchSt := th.BadgeStyle(th.Warning)

	for row := 0; row < contentRect.H; row++ {
		vrIdx := cv.ScrollY + row
		if vrIdx >= len(vrows) {
			break
		}
		vr := vrows[vrIdx]
		lineIdx := vr.lineIdx
		sy := contentRect.Y + row
		selected := cv.isLineSelected(lineIdx)
		isCursor := cv.ShowCursor && lineIdx == cv.CursorLine

		lineBG := th.Surface0
		lineBase := baseSt
		gNumSt := numSt
		gSepSt := sepSt
		if selected {
			lineBG = selBg
			lineBase = selBaseSt
			gNumSt = selNumSt
			gSepSt = selSepSt
			c.Fill(layout.Rect{X: contentRect.X, Y: sy, W: contentRect.W, H: 1}, ' ', selBaseSt)
		} else if isCursor {
			gNumSt = cursorNumSt
			gSepSt = cursorSepSt
		}

		if gutterW > 0 {
			if vr.isFirst {
				numStr := fmt.Sprintf("%*d ", numDigits, baseLine+lineIdx)
				c.DrawText(contentRect.X, sy, numDigits+1, numStr, gNumSt)
			} else {
				c.DrawText(contentRect.X, sy, numDigits+1, strings.Repeat(" ", numDigits+1), gNumSt)
			}
			c.SetCell(contentRect.X+numDigits+1, sy, '│', gSepSt)
			c.SetCell(contentRect.X+numDigits+2, sy, ' ', lineBase)
		}
		if codeW <= 0 {
			continue
		}
		var spans []syntax.Span
		if lineIdx < len(cv.lineSpans) {
			spans = cv.lineSpans[lineIdx]
		}
		drawSyntaxClippedLine(
			c, codeX, sy, codeW, vr.startCol,
			cv.lines[lineIdx], spans,
			cv.matchesForLine(lineIdx),
			lineBase, matchSt, activeMatchSt,
			func(tok syntax.TokenKind) tcell.Style {
				return SyntaxStyle(th, tok, lineBG)
			},
		)
		cv.addLineHit(hm, contentRect, sy, lineIdx)
	}
}

// MaxScrollX returns the largest valid horizontal column offset for the current viewport width.
func (cv *CodeView) MaxScrollX() int {
	if cv == nil || cv.WrapLines || cv.lastCodeW <= 0 || cv.maxLineW <= cv.lastCodeW {
		return 0
	}
	return cv.maxLineW - cv.lastCodeW
}

// ClampScrollX clamps ScrollX to [0, MaxScrollX] when viewport width is known.
func (cv *CodeView) ClampScrollX() {
	if cv == nil {
		return
	}
	if cv.WrapLines || cv.ScrollX < 0 {
		cv.ScrollX = 0
		return
	}
	if cv.lastCodeW > 0 {
		if maxX := cv.MaxScrollX(); cv.ScrollX > maxX {
			cv.ScrollX = maxX
		}
	}
}

// ScrollHorizontal shifts horizontal scroll by dx columns.
func (cv *CodeView) ScrollHorizontal(dx int) bool {
	if cv == nil || dx == 0 || cv.WrapLines {
		return false
	}
	prev := cv.ScrollX
	cv.ScrollX += dx
	if cv.ScrollX < 0 {
		cv.ScrollX = 0
	}
	return cv.ScrollX != prev
}

// HandleKey processes vertical/horizontal scrolling and search navigation keys.
func (cv *CodeView) HandleKey(ev *tcell.EventKey) bool {
	if cv == nil || ev == nil {
		return false
	}
	switch NormalizeKey(ev) {
	case "up", "k":
		return cv.ScrollBy(-1)
	case "down", "j":
		return cv.ScrollBy(1)
	case "left", "h":
		return cv.ScrollHorizontal(-4)
	case "right", "l":
		if cv.ScrollHorizontal(4) {
			cv.ClampScrollX()
			return true
		}
		return false
	case "0":
		if cv.ScrollX == 0 {
			return false
		}
		cv.ScrollX = 0
		return true
	case "H", "shift+h", "shift+left":
		return cv.ScrollHorizontal(-12)
	case "L", "shift+l", "shift+right":
		if cv.ScrollHorizontal(12) {
			cv.ClampScrollX()
			return true
		}
		return false
	case "pageup":
		return cv.PageUp()
	case "pagedown":
		return cv.PageDown()
	case "home", "g":
		cv.Top()
		return true
	case "end", "G", "shift+g":
		cv.Bottom()
		return true
	case "n":
		return cv.NextMatch()
	case "N", "shift+n":
		return cv.PrevMatch()
	}
	return false
}

// HandleMouse processes wheel scrolling, scrollbar clicks, and line clicks.
func (cv *CodeView) HandleMouse(ev *tcell.EventMouse, hm *render.HitMap) bool {
	if cv == nil || ev == nil {
		return false
	}
	x, y := ev.Position()
	btns := ev.Buttons()
	prevBtns := cv.lastMouseBtns
	cv.lastMouseBtns = btns
	primaryPressed := btns&tcell.ButtonPrimary != 0 && prevBtns&tcell.ButtonPrimary == 0
	step := cv.WheelStep
	if step <= 0 {
		step = 3
	}
	if btns&tcell.WheelUp != 0 && cv.lastRect.Contains(x, y) {
		return cv.ScrollBy(-step)
	}
	if btns&tcell.WheelDown != 0 && cv.lastRect.Contains(x, y) {
		return cv.ScrollBy(step)
	}
	if btns&tcell.ButtonPrimary != 0 && hm != nil {
		target, ok := hm.Hit(x, y)
		if ok && target.Kind == render.HitScrollTrack && target.ID == cv.ID && target.Rect.H > 0 {
			maxY := max(0, cv.visualRowCount()-cv.effectiveViewH())
			if maxY == 0 || target.Rect.H == 1 {
				cv.ScrollY = 0
			} else {
				relY := y - target.Rect.Y
				cv.ScrollY = (relY*maxY + (target.Rect.H-1)/2) / (target.Rect.H - 1)
			}
			cv.clampScroll(cv.effectiveViewH())
			return true
		}
	}
	if primaryPressed && cv.ShowCursor && cv.lastRect.Contains(x, y) {
		if hm != nil {
			if target, ok := hm.Hit(x, y); ok && target.ID == cv.ID+":line" {
				cv.CursorLine = target.Index
				cv.clampCursor()
				return true
			}
		}
		if !cv.WrapLines {
			idx := cv.ScrollY + (y - cv.lastRect.Y)
			if idx >= 0 && idx < len(cv.lines) {
				cv.CursorLine = idx
				cv.clampCursor()
				return true
			}
		}
	}
	return false
}

func (cv *CodeView) addLineHit(hm *render.HitMap, contentRect layout.Rect, y, lineIdx int) {
	if hm == nil || cv.ID == "" {
		return
	}
	hm.Add(render.HitTarget{
		Rect:   layout.Rect{X: contentRect.X, Y: y, W: contentRect.W, H: 1},
		Kind:   render.HitButton,
		ID:     cv.ID + ":line",
		Index:  lineIdx,
		ZIndex: cv.ZIndex,
	})
}
