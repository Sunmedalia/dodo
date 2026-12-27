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

type wrappedDiffRow struct {
	lineIdx  int
	startCol int
	isFirst  bool
}

type diffWrapCache struct {
	valid           bool
	contentRev      uint64
	showLineNumbers bool
	showScrollbar   bool
	availW          int
	viewH           int
	numDigits       int
	showNums        bool
	codeW           int
	hasScrollbar    bool
	vrows           []wrappedDiffRow
	lineStarts      []int
}

const minSplitDiffWidth = 40

func (dv *DiffView) effectiveSplitMode() bool {
	if dv == nil || dv.Mode != DiffModeSplit {
		return false
	}
	w := dv.lastRect.W
	if w <= 0 {
		return true
	}
	if w < minSplitDiffWidth {
		return false
	}
	if dv.ShowScrollbar && len(dv.split) > dv.effectiveViewH() && w-1 < minSplitDiffWidth {
		return false
	}
	return true
}

func (dv *DiffView) ensureUnifiedWrappedLayout(availW, viewH int) *diffWrapCache {
	if availW <= 0 {
		availW = 80
	}
	if viewH <= 0 {
		viewH = 1
	}
	c := &dv.wrapCache
	if c.valid &&
		c.contentRev == dv.contentRev &&
		c.showLineNumbers == dv.ShowLineNumbers &&
		c.showScrollbar == dv.ShowScrollbar &&
		c.availW == availW &&
		c.viewH == viewH {
		return c
	}
	numDigits, showNums, codeW, vrows, lineStarts := dv.buildUnifiedWrappedRows(availW)
	hasSB := dv.ShowScrollbar && len(vrows) > viewH && availW > 1
	if hasSB {
		numDigits, showNums, codeW, vrows, lineStarts = dv.buildUnifiedWrappedRows(availW - 1)
	}
	c.valid = true
	c.contentRev = dv.contentRev
	c.showLineNumbers = dv.ShowLineNumbers
	c.showScrollbar = dv.ShowScrollbar
	c.availW = availW
	c.viewH = viewH
	c.numDigits = numDigits
	c.showNums = showNums
	c.codeW = codeW
	c.hasScrollbar = hasSB
	c.vrows = vrows
	c.lineStarts = lineStarts
	return c
}

func (dv *DiffView) buildUnifiedWrappedRows(availW int) (numDigits int, showNums bool, codeW int, vrows []wrappedDiffRow, lineStarts []int) {
	numDigits = len(strconv.Itoa(max(1, dv.maxLineNum)))
	showNums = dv.ShowLineNumbers && availW > numDigits*2+6
	gutterW := 2
	if showNums {
		gutterW += numDigits*2 + 2
	}
	codeW = max(1, availW-gutterW)

	vrows = make([]wrappedDiffRow, 0, len(dv.unified))
	lineStarts = make([]int, len(dv.unified))
	for i, ln := range dv.unified {
		lineStarts[i] = len(vrows)
		if ln.Kind == DiffLineHunk || ln.Kind == DiffLineFileHeader || ln.Kind == DiffLineMeta {
			vrows = append(vrows, wrappedDiffRow{lineIdx: i, startCol: 0, isFirst: true})
			continue
		}
		starts := wrapLineCols(ln.Text, codeW)
		for seg, sc := range starts {
			vrows = append(vrows, wrappedDiffRow{lineIdx: i, startCol: sc, isFirst: seg == 0})
		}
	}
	return numDigits, showNums, codeW, vrows, lineStarts
}

func (dv *DiffView) visualRowCount() int {
	if dv == nil {
		return 0
	}
	if dv.effectiveSplitMode() {
		if dv.WrapLines {
			return len(dv.ensureSplitWrappedLayout(dv.lastRect.W, dv.effectiveViewH()).vrows)
		}
		return len(dv.split)
	}
	if !dv.WrapLines {
		return len(dv.unified)
	}
	return len(dv.ensureUnifiedWrappedLayout(dv.lastRect.W, dv.effectiveViewH()).vrows)
}

func (dv *DiffView) visualRowForUnifiedLine(line int) int {
	if dv == nil {
		return line
	}
	if dv.effectiveSplitMode() {
		if dv.WrapLines {
			return dv.visualRowForSplitLine(line)
		}
		return line
	}
	if !dv.WrapLines || len(dv.unified) == 0 {
		return line
	}
	if line < 0 {
		return 0
	}
	c := dv.ensureUnifiedWrappedLayout(dv.lastRect.W, dv.effectiveViewH())
	if line >= len(c.lineStarts) {
		line = len(c.lineStarts) - 1
	}
	return c.lineStarts[line]
}

func (dv *DiffView) visualRowForUnifiedLineByte(line, startByte int) int {
	if dv == nil || dv.effectiveSplitMode() || !dv.WrapLines || len(dv.unified) == 0 {
		return line
	}
	if line < 0 {
		return 0
	}
	if line >= len(dv.unified) {
		line = len(dv.unified) - 1
	}
	c := dv.ensureUnifiedWrappedLayout(dv.lastRect.W, dv.effectiveViewH())
	start := c.lineStarts[line]
	end := len(c.vrows) - 1
	if line+1 < len(c.lineStarts) {
		end = max(start, c.lineStarts[line+1]-1)
	}
	if start >= end || startByte <= 0 {
		return start
	}
	txt := dv.unified[line].Text
	if startByte > len(txt) {
		startByte = len(txt)
	}
	col := render.MeasureWidth(txt[:startByte])
	res := start
	for vr := start; vr <= end && vr < len(c.vrows); vr++ {
		if c.vrows[vr].startCol <= col {
			res = vr
		} else {
			break
		}
	}
	return res
}

func (dv *DiffView) scrollToMatch(m diffSearchMatch) {
	if dv == nil {
		return
	}
	targetRow := dv.visualRowForUnifiedLineByte(m.rowIdx, m.startByte)
	if dv.effectiveSplitMode() && dv.WrapLines {
		targetRow = dv.visualRowForSplitMatch(m)
	}
	viewH := dv.effectiveViewH()
	if targetRow < dv.ScrollY || targetRow >= dv.ScrollY+viewH {
		dv.ScrollY = max(0, targetRow-viewH/3)
	}
	dv.clampScroll(viewH)
}

func (dv *DiffView) renderUnifiedWrapped(c *render.Canvas, hm *render.HitMap, rect layout.Rect, th theme.Theme, inlineMatchFallback bool) {
	wl := dv.ensureUnifiedWrappedLayout(dv.lastRect.W, dv.lastRect.H)
	numDigits, showNums, vrows := wl.numDigits, wl.showNums, wl.vrows

	maxScroll := max(0, len(vrows)-rect.H)
	if dv.ScrollY > maxScroll {
		dv.ScrollY = maxScroll
	}
	if dv.ScrollY < 0 {
		dv.ScrollY = 0
	}

	matchSt := th.BadgeStyle(th.AccentSoft)
	activeMatchSt := th.BadgeStyle(th.Warning)

	for row := 0; row < rect.H; row++ {
		vrIdx := dv.ScrollY + row
		if vrIdx >= len(vrows) {
			break
		}
		vr := vrows[vrIdx]
		ln := dv.unified[vr.lineIdx]
		sy := rect.Y + row

		if ln.Kind == DiffLineHunk {
			dv.renderHunkHeader(c, hm, layout.Rect{X: rect.X, Y: sy, W: rect.W, H: 1}, vr.lineIdx, ln.Text, dv.unifiedMatchesAt(vr.lineIdx, ln.Text, inlineMatchFallback), th)
			continue
		}
		if ln.Kind == DiffLineFileHeader || ln.Kind == DiffLineMeta {
			st := th.PanelStyle().Bold(ln.Kind == DiffLineFileHeader)
			c.Fill(layout.Rect{X: rect.X, Y: sy, W: rect.W, H: 1}, ' ', st)
			drawSyntaxClippedLine(c, rect.X, sy, rect.W, 0, ln.Text, nil, dv.unifiedMatchesAt(vr.lineIdx, ln.Text, inlineMatchFallback), st, matchSt, activeMatchSt, nil)
			continue
		}

		bg, baseSt, signCh, signSt := diffLineStyles(ln.Kind, th)
		strongSt := diffStrongStyle(ln.Kind, th)
		c.Fill(layout.Rect{X: rect.X, Y: sy, W: rect.W, H: 1}, ' ', baseSt)

		x := rect.X
		rem := rect.W
		if showNums {
			numSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
			var gutter string
			if vr.isFirst {
				gutter = formatLineNum(ln.OldLine, numDigits) + " " + formatLineNum(ln.NewLine, numDigits) + " "
			} else {
				gutter = strings.Repeat(" ", numDigits*2+2)
			}
			w := c.DrawText(x, sy, rem, gutter, numSt)
			x += w
			rem -= w
		}
		if rem > 0 {
			ch := signCh
			if !vr.isFirst {
				ch = ' '
			}
			c.SetCell(x, sy, ch, signSt)
			x++
			rem--
		}
		if rem > 0 {
			c.SetCell(x, sy, ' ', baseSt)
			x++
			rem--
		}
		if rem > 0 {
			drawSyntaxDiffLine(
				c, x, sy, rem, vr.startCol,
				ln.Text, ln.Spans, dv.unifiedMatchesAt(vr.lineIdx, ln.Text, inlineMatchFallback),
				ln.ChangedStart, ln.ChangedEnd, ln.ChangedSpans,
				baseSt, strongSt, diffWordBG(ln.Kind, th), th.NoColor, matchSt, activeMatchSt,
				func(tok syntax.TokenKind) tcell.Style {
					return SyntaxStyle(th, tok, bg)
				},
			)
		}
	}
}
