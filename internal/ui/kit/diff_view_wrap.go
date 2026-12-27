package kit

import (
	"strconv"
	"strings"

	"dodo/internal/core/layout"
	"dodo/internal/syntax"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

type splitWrappedRow struct {
	splitIdx      int
	leftStartCol  int
	rightStartCol int
	isFirst       bool
	hasLeft       bool
	hasRight      bool
}

type splitDiffWrapCache struct {
	valid           bool
	contentRev      uint64
	showLineNumbers bool
	showScrollbar   bool
	availW          int
	viewH           int
	halfW           int
	rightW          int
	numDigits       int
	showNums        bool
	leftCodeW       int
	rightCodeW      int
	hasScrollbar    bool
	vrows           []splitWrappedRow
	rowStarts       []int
}

func (dv *DiffView) ensureSplitWrappedLayout(availW, viewH int) *splitDiffWrapCache {
	if availW <= 0 {
		availW = 80
	}
	if viewH <= 0 {
		viewH = 1
	}
	c := &dv.splitWrapCache
	if c.valid &&
		c.contentRev == dv.contentRev &&
		c.showLineNumbers == dv.ShowLineNumbers &&
		c.showScrollbar == dv.ShowScrollbar &&
		c.availW == availW &&
		c.viewH == viewH {
		return c
	}
	halfW, rightW, numDigits, showNums, leftCodeW, rightCodeW, vrows, rowStarts := dv.buildSplitWrappedRows(availW)
	hasSB := dv.ShowScrollbar && len(vrows) > viewH && availW > 1
	if hasSB {
		halfW, rightW, numDigits, showNums, leftCodeW, rightCodeW, vrows, rowStarts = dv.buildSplitWrappedRows(availW - 1)
	}
	c.valid = true
	c.contentRev = dv.contentRev
	c.showLineNumbers = dv.ShowLineNumbers
	c.showScrollbar = dv.ShowScrollbar
	c.availW = availW
	c.viewH = viewH
	c.halfW = halfW
	c.rightW = rightW
	c.numDigits = numDigits
	c.showNums = showNums
	c.leftCodeW = leftCodeW
	c.rightCodeW = rightCodeW
	c.hasScrollbar = hasSB
	c.vrows = vrows
	c.rowStarts = rowStarts
	return c
}

func (dv *DiffView) buildSplitWrappedRows(availW int) (halfW, rightW, numDigits int, showNums bool, leftCodeW, rightCodeW int, vrows []splitWrappedRow, rowStarts []int) {
	halfW = (availW - 1) / 2
	rightW = max(0, availW-1-halfW)
	numDigits = len(strconv.Itoa(max(1, dv.maxLineNum)))
	showNums = dv.ShowLineNumbers && halfW > numDigits+4
	gutterW := 2
	if showNums {
		gutterW += numDigits + 1
	}
	leftCodeW = max(1, halfW-gutterW)
	rightCodeW = max(1, rightW-gutterW)

	vrows = make([]splitWrappedRow, 0, len(dv.split))
	rowStarts = make([]int, len(dv.split))
	for i, sr := range dv.split {
		rowStarts[i] = len(vrows)
		if sr.FullLine != nil {
			vrows = append(vrows, splitWrappedRow{splitIdx: i, isFirst: true})
			continue
		}
		var leftCols, rightCols []int
		if sr.Left != nil {
			leftCols = wrapLineCols(sr.Left.Text, leftCodeW)
		}
		if sr.Right != nil {
			rightCols = wrapLineCols(sr.Right.Text, rightCodeW)
		}
		nSegs := max(1, max(len(leftCols), len(rightCols)))
		for seg := 0; seg < nSegs; seg++ {
			var lsc, rsc int
			hasL := seg < len(leftCols)
			hasR := seg < len(rightCols)
			if hasL {
				lsc = leftCols[seg]
			}
			if hasR {
				rsc = rightCols[seg]
			}
			vrows = append(vrows, splitWrappedRow{
				splitIdx:      i,
				leftStartCol:  lsc,
				rightStartCol: rsc,
				isFirst:       seg == 0,
				hasLeft:       hasL,
				hasRight:      hasR,
			})
		}
	}
	return halfW, rightW, numDigits, showNums, leftCodeW, rightCodeW, vrows, rowStarts
}

func (dv *DiffView) visualRowForSplitLine(splitIdx int) int {
	if dv == nil || !dv.WrapLines || len(dv.split) == 0 {
		return splitIdx
	}
	if splitIdx < 0 {
		return 0
	}
	c := dv.ensureSplitWrappedLayout(dv.lastRect.W, dv.effectiveViewH())
	if splitIdx >= len(c.rowStarts) {
		splitIdx = len(c.rowStarts) - 1
	}
	return c.rowStarts[splitIdx]
}

func (dv *DiffView) visualRowForSplitMatch(m diffSearchMatch) int {
	if dv == nil || !dv.WrapLines || len(dv.split) == 0 {
		return m.rowIdx
	}
	idx := clampIntDiff(m.rowIdx, 0, len(dv.split)-1)
	c := dv.ensureSplitWrappedLayout(dv.lastRect.W, dv.effectiveViewH())
	start := c.rowStarts[idx]
	end := len(c.vrows) - 1
	if idx+1 < len(c.rowStarts) {
		end = max(start, c.rowStarts[idx+1]-1)
	}
	sr := dv.split[idx]
	var txt string
	if m.side == 2 && sr.Right != nil {
		txt = sr.Right.Text
	} else if sr.Left != nil {
		txt = sr.Left.Text
	} else if sr.FullLine != nil {
		return start
	}
	sb := m.startByte
	if sb > len(txt) {
		sb = len(txt)
	}
	col := render.MeasureWidth(txt[:sb])
	res := start
	for vr := start; vr <= end && vr < len(c.vrows); vr++ {
		segCol := c.vrows[vr].leftStartCol
		if m.side == 2 {
			segCol = c.vrows[vr].rightStartCol
		}
		if segCol <= col {
			res = vr
		} else {
			break
		}
	}
	return res
}

func clampIntDiff(v, lo, hi int) int {
	if v < lo {
		return lo
	}
	if v > hi {
		return hi
	}
	return v
}

func (dv *DiffView) renderSplitWrapped(c *render.Canvas, hm *render.HitMap, rect layout.Rect, th theme.Theme) {
	wl := dv.ensureSplitWrappedLayout(dv.lastRect.W, dv.lastRect.H)
	halfW, rightW, numDigits, showNums, vrows := wl.halfW, wl.rightW, wl.numDigits, wl.showNums, wl.vrows
	divX := rect.X + halfW
	rightX := divX + 1

	matchSt := th.BadgeStyle(th.AccentSoft)
	activeMatchSt := th.BadgeStyle(th.Warning)
	divSt := th.DividerStyle(false)
	emptySt := tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0)

	for row := 0; row < rect.H; row++ {
		vrIdx := dv.ScrollY + row
		if vrIdx >= len(vrows) {
			break
		}
		vr := vrows[vrIdx]
		sr := dv.split[vr.splitIdx]
		sy := rect.Y + row

		if sr.FullLine != nil {
			if sr.FullLine.Kind == DiffLineHunk {
				dv.renderHunkHeader(c, hm, layout.Rect{X: rect.X, Y: sy, W: rect.W, H: 1}, vr.splitIdx, sr.FullLine.Text, dv.matchesFor(vr.splitIdx, 0), th)
				continue
			}
			st := th.PanelStyle()
			if sr.FullLine.Kind == DiffLineFileHeader {
				st = st.Bold(true)
			}
			c.Fill(layout.Rect{X: rect.X, Y: sy, W: rect.W, H: 1}, ' ', st)
			drawSyntaxClippedLine(c, rect.X, sy, rect.W, 0, sr.FullLine.Text, nil, dv.matchesFor(vr.splitIdx, 0), st, matchSt, activeMatchSt, nil)
			continue
		}

		dv.renderSplitWrappedSide(c, rect.X, sy, halfW, sr.Left, vr.hasLeft, vr.isFirst, vr.leftStartCol, true, showNums, numDigits, dv.matchesFor(vr.splitIdx, 1), emptySt, matchSt, activeMatchSt, th)
		c.SetCell(divX, sy, '│', divSt)
		dv.renderSplitWrappedSide(c, rightX, sy, rightW, sr.Right, vr.hasRight, vr.isFirst, vr.rightStartCol, false, showNums, numDigits, dv.matchesFor(vr.splitIdx, 2), emptySt, matchSt, activeMatchSt, th)
	}
}

func (dv *DiffView) renderSplitWrappedSide(
	c *render.Canvas,
	x, y, w int,
	ln *DiffLine,
	hasSeg, isFirst bool,
	startCol int,
	isLeft, showNums bool,
	numDigits int,
	matches []lineSearchSpan,
	emptySt, matchSt, activeMatchSt tcell.Style,
	th theme.Theme,
) {
	if w <= 0 {
		return
	}
	if ln == nil || !hasSeg {
		c.Fill(layout.Rect{X: x, Y: y, W: w, H: 1}, ' ', emptySt)
		return
	}
	bg, baseSt, signCh, signSt := diffLineStyles(ln.Kind, th)
	c.Fill(layout.Rect{X: x, Y: y, W: w, H: 1}, ' ', baseSt)

	curX := x
	rem := w
	if showNums {
		numSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
		gutter := strings.Repeat(" ", numDigits+1)
		if isFirst {
			num := ln.NewLine
			if isLeft {
				num = ln.OldLine
			}
			gutter = formatLineNum(num, numDigits) + " "
		}
		written := c.DrawText(curX, y, rem, gutter, numSt)
		curX += written
		rem -= written
	}
	if rem > 0 {
		ch := signCh
		if !isFirst {
			ch = ' '
		}
		c.SetCell(curX, y, ch, signSt)
		curX++
		rem--
	}
	if rem > 0 {
		c.SetCell(curX, y, ' ', baseSt)
		curX++
		rem--
	}
	if rem > 0 {
		strongSt := diffStrongStyle(ln.Kind, th)
		drawSyntaxDiffLine(
			c, curX, y, rem, startCol,
			ln.Text, ln.Spans, matches,
			ln.ChangedStart, ln.ChangedEnd, ln.ChangedSpans,
			baseSt, strongSt, diffWordBG(ln.Kind, th), th.NoColor, matchSt, activeMatchSt,
			func(tok syntax.TokenKind) tcell.Style {
				return SyntaxStyle(th, tok, bg)
			},
		)
	}
}

func (dv *DiffView) matchesFor(rowIdx, side int) []lineSearchSpan {
	if len(dv.matches) == 0 {
		return nil
	}
	var out []lineSearchSpan
	for i, m := range dv.matches {
		if m.rowIdx < rowIdx {
			continue
		}
		if m.rowIdx > rowIdx {
			break
		}
		if m.side != side {
			continue
		}
		out = append(out, lineSearchSpan{
			start:  m.startByte,
			end:    m.endByte,
			active: i == dv.activeMatch,
		})
	}
	return out
}

// HandleKey processes diff scrolling, hunk jumping, and search cycling.
func (dv *DiffView) HandleKey(ev *tcell.EventKey) bool {
	if dv == nil || ev == nil {
		return false
	}
	switch NormalizeKey(ev) {
	case "up", "k":
		return dv.ScrollBy(-1)
	case "down", "j":
		return dv.ScrollBy(1)
	case "left", "h":
		return dv.ScrollHorizontal(-4)
	case "right", "l":
		return dv.ScrollHorizontal(4)
	case "0":
		if dv.ScrollX == 0 || dv.WrapLines {
			return false
		}
		dv.ScrollX = 0
		return true
	case "H", "shift+h", "shift+left":
		return dv.ScrollHorizontal(-12)
	case "L", "shift+l", "shift+right":
		return dv.ScrollHorizontal(12)
	case "pageup":
		return dv.PageUp()
	case "pagedown":
		return dv.PageDown()
	case "home", "g":
		dv.Top()
		return true
	case "end", "G", "shift+g":
		dv.Bottom()
		return true
	case "]":
		return dv.NextHunk()
	case "[":
		return dv.PrevHunk()
	case "n":
		return dv.NextMatch()
	case "N", "shift+n":
		return dv.PrevMatch()
	}
	return false
}

// HandleMouse processes wheel scrolling and scrollbar clicks.
func (dv *DiffView) HandleMouse(ev *tcell.EventMouse, hm *render.HitMap) bool {
	if dv == nil || ev == nil {
		return false
	}
	x, y := ev.Position()
	btns := ev.Buttons()
	step := dv.WheelStep
	if step <= 0 {
		step = 3
	}
	if btns&tcell.WheelUp != 0 && dv.lastRect.Contains(x, y) {
		return dv.ScrollBy(-step)
	}
	if btns&tcell.WheelDown != 0 && dv.lastRect.Contains(x, y) {
		return dv.ScrollBy(step)
	}
	if btns&tcell.WheelLeft != 0 && dv.lastRect.Contains(x, y) {
		return dv.ScrollHorizontal(-4)
	}
	if btns&tcell.WheelRight != 0 && dv.lastRect.Contains(x, y) {
		return dv.ScrollHorizontal(4)
	}
	if btns&tcell.ButtonPrimary != 0 && hm != nil {
		target, ok := hm.Hit(x, y)
		if ok && target.Kind == render.HitScrollTrack && target.ID == dv.ID && target.Rect.H > 0 {
			maxY := max(0, dv.visualRowCount()-dv.effectiveViewH())
			if maxY == 0 || target.Rect.H == 1 {
				dv.ScrollY = 0
			} else {
				relY := y - target.Rect.Y
				dv.ScrollY = (relY*maxY + (target.Rect.H-1)/2) / (target.Rect.H - 1)
			}
			dv.clampScroll(dv.effectiveViewH())
			return true
		}
	}
	return false
}
