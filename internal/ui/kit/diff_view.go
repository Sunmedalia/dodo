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

// DiffView renders unified and side-by-side syntax-highlighted diffs with hunk
// headers, +/- line gutters, theme.DiffAddBG/DiffDelBG styling, hunk jump
// navigation, and search match highlighting.
type DiffView struct {
	ID                string
	Mode              DiffMode
	ShowLineNumbers   bool
	ShowScrollbar     bool
	ShowHunkActions   bool
	HunkActionButtons []DiffHunkButtonSpec
	WrapLines         bool
	TabWidth          int
	WheelStep         int
	ZIndex            int
	HoverX            int
	HoverY            int
	HasHover          bool

	ScrollY int
	ScrollX int

	path         string
	rawDiff      string
	unified      []DiffLine
	split        []SplitDiffRow
	unifiedHunks []int
	splitHunks   []int
	currentHunk  int
	maxLineNum   int

	searchQuery string
	matches     []diffSearchMatch
	activeMatch int

	contentRev     uint64
	wrapCache      diffWrapCache
	splitWrapCache splitDiffWrapCache

	lastRect  layout.Rect
	lastViewH int
	maxLineW  int
	lastCodeW int
}

// NewDiffView constructs a DiffView defaulting to Unified mode.
func NewDiffView(id string) *DiffView {
	return &DiffView{
		ID:              id,
		Mode:            DiffModeUnified,
		ShowLineNumbers: true,
		ShowScrollbar:   true,
		TabWidth:        4,
		WheelStep:       3,
		currentHunk:     -1,
		activeMatch:     -1,
	}
}

// SetUnifiedDiff parses unified diffText (inferring path from +++/--- headers
// when path is empty), highlights old and new code lines via internal/syntax,
// and prepares both Unified and Side-by-Side layouts.
func (dv *DiffView) SetUnifiedDiff(path, diffText string) {
	if dv == nil {
		return
	}
	if dv.path == path && dv.rawDiff == diffText {
		return
	}
	dv.path = path
	dv.rawDiff = diffText
	dv.contentRev++
	dv.wrapCache.valid = false
	dv.splitWrapCache.valid = false
	dv.ScrollY = 0
	dv.ScrollX = 0

	tabW := dv.TabWidth
	if tabW <= 0 {
		tabW = 4
	}
	tabSpaces := strings.Repeat(" ", tabW)

	lines, detectedPath, maxNum := parseUnifiedDiff(diffText, tabSpaces)
	langPath := path
	if langPath == "" {
		langPath = detectedPath
	}
	highlightDiffLines(langPath, lines)
	computeIntralineDiffs(lines)

	dv.unified = lines
	dv.maxLineNum = maxNum
	dv.maxLineW = 0
	dv.unifiedHunks = nil
	for i, ln := range dv.unified {
		if w := render.MeasureWidth(ln.Text); w > dv.maxLineW {
			dv.maxLineW = w
		}
		if ln.Kind == DiffLineHunk {
			dv.unifiedHunks = append(dv.unifiedHunks, i)
		}
	}
	dv.split, dv.splitHunks = buildSplitDiffRows(dv.unified)
	if len(dv.activeHunks()) > 0 {
		dv.currentHunk = 0
	} else {
		dv.currentHunk = -1
	}
	dv.recomputeMatches()
}

// SetMode switches between DiffModeUnified and DiffModeSplit, keeping hunk context.
func (dv *DiffView) SetMode(mode DiffMode) {
	if dv == nil || dv.Mode == mode {
		return
	}
	curHunk := dv.CurrentHunk()
	dv.Mode = mode
	dv.recomputeMatches()
	hunks := dv.activeHunks()
	if curHunk >= 0 && curHunk < len(hunks) {
		dv.ScrollY = dv.visualRowForUnifiedLine(hunks[curHunk])
	}
	dv.clampScroll(dv.effectiveViewH())
}

// ToggleMode flips between Unified and Side-by-Side diff views.
func (dv *DiffView) ToggleMode() DiffMode {
	if dv == nil {
		return DiffModeUnified
	}
	if dv.Mode == DiffModeUnified {
		dv.SetMode(DiffModeSplit)
	} else {
		dv.SetMode(DiffModeUnified)
	}
	return dv.Mode
}

// RowCount returns the number of display rows in the current DiffMode.
func (dv *DiffView) RowCount() int {
	if dv == nil {
		return 0
	}
	if dv.Mode == DiffModeSplit {
		return len(dv.split)
	}
	return len(dv.unified)
}

func (dv *DiffView) activeHunks() []int {
	if dv.effectiveSplitMode() {
		return dv.splitHunks
	}
	return dv.unifiedHunks
}

// HunkCount returns the number of diff hunks.
func (dv *DiffView) HunkCount() int {
	if dv == nil {
		return 0
	}
	return len(dv.activeHunks())
}

// CurrentHunk returns the 0-based active hunk index, or -1 when there are no hunks.
func (dv *DiffView) CurrentHunk() int {
	if dv == nil {
		return -1
	}
	hunks := dv.activeHunks()
	if len(hunks) == 0 {
		return -1
	}
	if dv.currentHunk >= 0 && dv.currentHunk < len(hunks) {
		return dv.currentHunk
	}
	return dv.hunkForRow(dv.ScrollY)
}

func (dv *DiffView) hunkForRow(row int) int {
	hunks := dv.activeHunks()
	if len(hunks) == 0 {
		return -1
	}
	cur := 0
	for i, hr := range hunks {
		vr := dv.visualRowForUnifiedLine(hr)
		if vr <= row {
			cur = i
		} else {
			break
		}
	}
	return cur
}

// NextHunk jumps to the next diff hunk (wrapping to 0) and scrolls it into view.
func (dv *DiffView) NextHunk() bool {
	_, ok := dv.NextHunkStep()
	return ok
}

// NextHunkStep advances to the next hunk and reports (wrappedAround, moved).
func (dv *DiffView) NextHunkStep() (wrapped bool, ok bool) {
	if dv == nil {
		return false, false
	}
	hunks := dv.activeHunks()
	if len(hunks) == 0 {
		return false, false
	}
	if dv.currentHunk < 0 || dv.currentHunk >= len(hunks) {
		dv.currentHunk = 0
	} else {
		wrapped = dv.currentHunk+1 >= len(hunks)
		dv.currentHunk = (dv.currentHunk + 1) % len(hunks)
	}
	dv.ScrollY = dv.visualRowForUnifiedLine(hunks[dv.currentHunk])
	dv.clampScroll(dv.effectiveViewH())
	return wrapped, true
}

// PrevHunk jumps to the previous diff hunk (wrapping to last) and scrolls it into view.
func (dv *DiffView) PrevHunk() bool {
	_, ok := dv.PrevHunkStep()
	return ok
}

// PrevHunkStep moves to the previous hunk and reports (wrappedAround, moved).
func (dv *DiffView) PrevHunkStep() (wrapped bool, ok bool) {
	if dv == nil {
		return false, false
	}
	hunks := dv.activeHunks()
	if len(hunks) == 0 {
		return false, false
	}
	if dv.currentHunk < 0 || dv.currentHunk >= len(hunks) {
		dv.currentHunk = len(hunks) - 1
	} else {
		wrapped = dv.currentHunk-1 < 0
		dv.currentHunk = (dv.currentHunk - 1 + len(hunks)) % len(hunks)
	}
	dv.ScrollY = dv.visualRowForUnifiedLine(hunks[dv.currentHunk])
	dv.clampScroll(dv.effectiveViewH())
	return wrapped, true
}

// SetSearch highlights case-insensitive matches across the diff and jumps to the first.
func (dv *DiffView) SetSearch(query string) int {
	if dv == nil {
		return 0
	}
	if dv.searchQuery == query {
		return len(dv.matches)
	}
	dv.searchQuery = query
	dv.recomputeMatches()
	if len(dv.matches) > 0 {
		dv.activeMatch = 0
		dv.scrollToMatch(dv.matches[0])
	}
	return len(dv.matches)
}

// MatchCount returns the number of search matches in the current diff view.
func (dv *DiffView) MatchCount() int {
	if dv == nil {
		return 0
	}
	return len(dv.matches)
}

// NextMatch jumps to the next search match.
func (dv *DiffView) NextMatch() bool {
	if dv == nil || len(dv.matches) == 0 {
		return false
	}
	dv.activeMatch = (dv.activeMatch + 1) % len(dv.matches)
	dv.scrollToMatch(dv.matches[dv.activeMatch])
	return true
}

// PrevMatch jumps to the previous search match.
func (dv *DiffView) PrevMatch() bool {
	if dv == nil || len(dv.matches) == 0 {
		return false
	}
	dv.activeMatch = (dv.activeMatch - 1 + len(dv.matches)) % len(dv.matches)
	dv.scrollToMatch(dv.matches[dv.activeMatch])
	return true
}

func (dv *DiffView) recomputeMatches() {
	dv.matches = computeDiffMatches(dv.Mode, dv.unified, dv.split, dv.searchQuery)
	if len(dv.matches) > 0 {
		dv.activeMatch = 0
	} else {
		dv.activeMatch = -1
	}
}

func (dv *DiffView) effectiveViewH() int {
	if dv.lastViewH > 0 {
		return dv.lastViewH
	}
	return 1
}

func (dv *DiffView) clampScroll(viewH int) {
	if dv.ScrollY < 0 {
		dv.ScrollY = 0
	}
	if dv.ScrollX < 0 {
		dv.ScrollX = 0
	}
	if viewH > 0 {
		maxY := max(0, dv.visualRowCount()-viewH)
		if dv.ScrollY > maxY {
			dv.ScrollY = maxY
		}
	}
}

func (dv *DiffView) scrollToRow(row int) {
	targetRow := dv.visualRowForUnifiedLine(row)
	viewH := dv.effectiveViewH()
	if targetRow < dv.ScrollY || targetRow >= dv.ScrollY+viewH {
		dv.ScrollY = max(0, targetRow-viewH/3)
	}
	dv.clampScroll(viewH)
}

// ScrollBy shifts vertical scroll by dy rows.
func (dv *DiffView) ScrollBy(dy int) bool {
	if dv == nil || dy == 0 {
		return false
	}
	prev := dv.ScrollY
	dv.ScrollY += dy
	dv.clampScroll(dv.effectiveViewH())
	if dv.ScrollY != prev {
		dv.currentHunk = dv.hunkForRow(dv.ScrollY)
		return true
	}
	return false
}

// MaxScrollX returns the largest valid horizontal column offset for the current viewport width.
func (dv *DiffView) MaxScrollX() int {
	if dv == nil || dv.WrapLines || dv.lastCodeW <= 0 || dv.maxLineW <= dv.lastCodeW {
		return 0
	}
	return dv.maxLineW - dv.lastCodeW
}

// ClampScrollX clamps ScrollX to [0, MaxScrollX] when viewport width is known.
func (dv *DiffView) ClampScrollX() {
	if dv == nil {
		return
	}
	if dv.WrapLines || dv.ScrollX < 0 {
		dv.ScrollX = 0
		return
	}
	if dv.lastCodeW > 0 {
		if maxX := dv.MaxScrollX(); dv.ScrollX > maxX {
			dv.ScrollX = maxX
		}
	}
}

// ScrollHorizontal shifts horizontal scroll by dx columns, clamped to MaxScrollX.
func (dv *DiffView) ScrollHorizontal(dx int) bool {
	if dv == nil || dx == 0 || dv.WrapLines {
		return false
	}
	prev := dv.ScrollX
	dv.ScrollX += dx
	dv.ClampScrollX()
	return dv.ScrollX != prev
}

// Top scrolls to row 0.
func (dv *DiffView) Top() {
	if dv != nil {
		dv.ScrollY = 0
		dv.currentHunk = dv.hunkForRow(0)
	}
}

// Bottom scrolls to the end of the diff.
func (dv *DiffView) Bottom() {
	if dv != nil {
		dv.ScrollY = max(0, dv.visualRowCount()-dv.effectiveViewH())
		dv.currentHunk = dv.hunkForRow(dv.ScrollY)
	}
}

// PageUp scrolls up one page.
func (dv *DiffView) PageUp() bool {
	if dv == nil {
		return false
	}
	return dv.ScrollBy(-dv.effectiveViewH())
}

// PageDown scrolls down one page.
func (dv *DiffView) PageDown() bool {
	if dv == nil {
		return false
	}
	return dv.ScrollBy(dv.effectiveViewH())
}

// Render paints either Unified or Side-by-Side diff rows inside rect.
func (dv *DiffView) Render(c *render.Canvas, hm *render.HitMap, rect layout.Rect, th theme.Theme) {
	if dv == nil || c == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	dv.lastRect = rect
	dv.lastViewH = rect.H

	c.Fill(rect, ' ', th.BaseStyle())

	// Determine effective layout mode up front so row count, scroll clamping,
	// scrollbar scale, and search highlights stay consistent on narrow viewports.
	useSplit := dv.effectiveSplitMode()
	contentRect := rect
	var hasScrollbar bool
	var total int
	if useSplit {
		if dv.WrapLines {
			wl := dv.ensureSplitWrappedLayout(rect.W, rect.H)
			total = len(wl.vrows)
			hasScrollbar = wl.hasScrollbar
		} else {
			total = len(dv.split)
			hasScrollbar = dv.ShowScrollbar && total > rect.H && rect.W > 1
		}
		if hasScrollbar {
			contentRect.W--
		}
	} else if dv.WrapLines {
		wl := dv.ensureUnifiedWrappedLayout(rect.W, rect.H)
		total = len(wl.vrows)
		hasScrollbar = wl.hasScrollbar
		if hasScrollbar {
			contentRect.W--
		}
	} else {
		total = len(dv.unified)
		hasScrollbar = dv.ShowScrollbar && total > rect.H && rect.W > 1
		if hasScrollbar {
			contentRect.W--
		}
	}
	maxOff := max(0, total-rect.H)
	if dv.ScrollY > maxOff {
		dv.ScrollY = maxOff
	}
	if dv.ScrollY < 0 {
		dv.ScrollY = 0
	}

	if hasScrollbar {
		sbRect := layout.Rect{X: rect.X + contentRect.W, Y: rect.Y, W: 1, H: rect.H}
		trackSt := tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0)
		thumbSt := tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface0)
		c.DrawScrollbar(sbRect, total, rect.H, dv.ScrollY, trackSt, thumbSt)
		if hm != nil {
			hm.Add(render.HitTarget{
				Rect:   sbRect,
				Kind:   render.HitScrollTrack,
				ID:     dv.ID,
				ZIndex: dv.ZIndex,
			})
		}
	}

	if total == 0 || contentRect.W <= 0 {
		return
	}
	if useSplit {
		if dv.WrapLines {
			dv.renderSplitWrapped(c, hm, contentRect, th)
		} else {
			dv.renderSplit(c, hm, contentRect, th)
		}
	} else {
		fallbackUnifiedMatches := dv.Mode == DiffModeSplit && dv.searchQuery != ""
		if dv.WrapLines {
			dv.renderUnifiedWrapped(c, hm, contentRect, th, fallbackUnifiedMatches)
		} else {
			dv.renderUnified(c, hm, contentRect, th, fallbackUnifiedMatches)
		}
	}
}

func (dv *DiffView) unifiedMatchesAt(idx int, text string, inlineFallback bool) []lineSearchSpan {
	if !inlineFallback {
		return dv.matchesFor(idx, 0)
	}
	if dv.searchQuery == "" || text == "" {
		return nil
	}
	found := findLineMatches([]string{text}, dv.searchQuery)
	if len(found) == 0 {
		return nil
	}
	out := make([]lineSearchSpan, 0, len(found))
	for _, m := range found {
		out = append(out, lineSearchSpan{start: m.StartByte, end: m.EndByte})
	}
	return out
}

func (dv *DiffView) renderUnified(c *render.Canvas, hm *render.HitMap, rect layout.Rect, th theme.Theme, inlineMatchFallback bool) {
	numDigits := len(strconv.Itoa(max(1, dv.maxLineNum)))
	showNums := dv.ShowLineNumbers && rect.W > numDigits*2+6
	gutterW := 2
	if showNums {
		gutterW += numDigits*2 + 2
	}
	dv.lastCodeW = max(1, rect.W-gutterW)
	dv.ClampScrollX()
	matchSt := th.BadgeStyle(th.AccentSoft)
	activeMatchSt := th.BadgeStyle(th.Warning)

	for row := 0; row < rect.H; row++ {
		idx := dv.ScrollY + row
		if idx >= len(dv.unified) {
			break
		}
		ln := dv.unified[idx]
		sy := rect.Y + row

		if ln.Kind == DiffLineHunk {
			dv.renderHunkHeader(c, hm, layout.Rect{X: rect.X, Y: sy, W: rect.W, H: 1}, idx, ln.Text, dv.unifiedMatchesAt(idx, ln.Text, inlineMatchFallback), th)
			continue
		}
		if ln.Kind == DiffLineFileHeader || ln.Kind == DiffLineMeta {
			st := th.PanelStyle().Bold(ln.Kind == DiffLineFileHeader)
			c.Fill(layout.Rect{X: rect.X, Y: sy, W: rect.W, H: 1}, ' ', st)
			drawSyntaxClippedLine(c, rect.X, sy, rect.W, dv.ScrollX, ln.Text, nil, dv.unifiedMatchesAt(idx, ln.Text, inlineMatchFallback), st, matchSt, activeMatchSt, nil)
			continue
		}

		bg, baseSt, signCh, signSt := diffLineStyles(ln.Kind, th)
		strongSt := diffStrongStyle(ln.Kind, th)
		c.Fill(layout.Rect{X: rect.X, Y: sy, W: rect.W, H: 1}, ' ', baseSt)

		x := rect.X
		rem := rect.W
		if showNums {
			oldS := formatLineNum(ln.OldLine, numDigits)
			newS := formatLineNum(ln.NewLine, numDigits)
			numSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
			gutter := oldS + " " + newS + " "
			w := c.DrawText(x, sy, rem, gutter, numSt)
			x += w
			rem -= w
		}
		if rem > 0 {
			c.SetCell(x, sy, signCh, signSt)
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
				c, x, sy, rem, dv.ScrollX,
				ln.Text, ln.Spans, dv.unifiedMatchesAt(idx, ln.Text, inlineMatchFallback),
				ln.ChangedStart, ln.ChangedEnd, ln.ChangedSpans,
				baseSt, strongSt, diffWordBG(ln.Kind, th), th.NoColor, matchSt, activeMatchSt,
				func(tok syntax.TokenKind) tcell.Style {
					return SyntaxStyle(th, tok, bg)
				},
			)
		}
	}
}

func (dv *DiffView) renderSplit(c *render.Canvas, hm *render.HitMap, rect layout.Rect, th theme.Theme) {
	halfW := (rect.W - 1) / 2
	rightW := rect.W - 1 - halfW
	divX := rect.X + halfW
	rightX := divX + 1

	numDigits := len(strconv.Itoa(max(1, dv.maxLineNum)))
	showNums := dv.ShowLineNumbers && halfW > numDigits+4
	gutterW := 2
	if showNums {
		gutterW += numDigits + 1
	}
	dv.lastCodeW = max(1, min(halfW, rightW)-gutterW)
	dv.ClampScrollX()
	matchSt := th.BadgeStyle(th.AccentSoft)
	activeMatchSt := th.BadgeStyle(th.Warning)
	divSt := th.DividerStyle(false)
	emptySt := tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0)

	for row := 0; row < rect.H; row++ {
		idx := dv.ScrollY + row
		if idx >= len(dv.split) {
			break
		}
		sr := dv.split[idx]
		sy := rect.Y + row

		if sr.FullLine != nil {
			if sr.FullLine.Kind == DiffLineHunk {
				dv.renderHunkHeader(c, hm, layout.Rect{X: rect.X, Y: sy, W: rect.W, H: 1}, idx, sr.FullLine.Text, dv.matchesFor(idx, 0), th)
				continue
			}
			st := th.PanelStyle()
			if sr.FullLine.Kind == DiffLineFileHeader {
				st = st.Bold(true)
			}
			c.Fill(layout.Rect{X: rect.X, Y: sy, W: rect.W, H: 1}, ' ', st)
			drawSyntaxClippedLine(c, rect.X, sy, rect.W, dv.ScrollX, sr.FullLine.Text, nil, dv.matchesFor(idx, 0), st, matchSt, activeMatchSt, nil)
			continue
		}

		dv.renderSplitSide(c, rect.X, sy, halfW, sr.Left, true, showNums, numDigits, dv.matchesFor(idx, 1), emptySt, matchSt, activeMatchSt, th)
		c.SetCell(divX, sy, '│', divSt)
		dv.renderSplitSide(c, rightX, sy, rightW, sr.Right, false, showNums, numDigits, dv.matchesFor(idx, 2), emptySt, matchSt, activeMatchSt, th)
	}
}

func (dv *DiffView) renderSplitSide(
	c *render.Canvas,
	x, y, w int,
	ln *DiffLine,
	isLeft bool,
	showNums bool,
	numDigits int,
	matches []lineSearchSpan,
	emptySt, matchSt, activeMatchSt tcell.Style,
	th theme.Theme,
) {
	if w <= 0 {
		return
	}
	if ln == nil {
		c.Fill(layout.Rect{X: x, Y: y, W: w, H: 1}, ' ', emptySt)
		return
	}
	bg, baseSt, signCh, signSt := diffLineStyles(ln.Kind, th)
	c.Fill(layout.Rect{X: x, Y: y, W: w, H: 1}, ' ', baseSt)

	curX := x
	rem := w
	if showNums {
		num := ln.NewLine
		if isLeft {
			num = ln.OldLine
		}
		numSt := tcell.StyleDefault.Foreground(th.TextMuted).Background(bg)
		written := c.DrawText(curX, y, rem, formatLineNum(num, numDigits)+" ", numSt)
		curX += written
		rem -= written
	}
	if rem > 0 {
		c.SetCell(curX, y, signCh, signSt)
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
			c, curX, y, rem, dv.ScrollX,
			ln.Text, ln.Spans, matches,
			ln.ChangedStart, ln.ChangedEnd, ln.ChangedSpans,
			baseSt, strongSt, diffWordBG(ln.Kind, th), th.NoColor, matchSt, activeMatchSt,
			func(tok syntax.TokenKind) tcell.Style {
				return SyntaxStyle(th, tok, bg)
			},
		)
	}
}
