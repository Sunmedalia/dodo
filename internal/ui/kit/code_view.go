package kit

import (
	"fmt"
	"strconv"
	"strings"
	"unicode/utf8"

	"dodo/internal/core/layout"
	"dodo/internal/syntax"
	"dodo/internal/tui/color"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// SyntaxStyle maps a lexical syntax.TokenKind onto a theme-harmonized tcell.Style
// over background bg, enforcing WCAG AA readability when bg differs from Surface0.
func SyntaxStyle(th theme.Theme, tok syntax.TokenKind, bg tcell.Color) tcell.Style {
	if th.NoColor {
		switch tok {
		case syntax.TokenComment:
			return tcell.StyleDefault.Italic(true)
		case syntax.TokenKeyword:
			return tcell.StyleDefault.Bold(true)
		case syntax.TokenDecorator:
			return tcell.StyleDefault.Underline(true)
		case syntax.TokenOperator:
			return tcell.StyleDefault.Dim(true)
		default:
			return tcell.StyleDefault
		}
	}
	if !bg.Valid() || bg == tcell.ColorDefault {
		bg = th.Surface0
	}
	base := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
	var fg tcell.Color
	var bold, italic bool

	switch tok {
	case syntax.TokenComment:
		fg = th.TextMuted
		italic = true
	case syntax.TokenKeyword:
		fg = th.Accent
		bold = true
	case syntax.TokenString:
		fg = th.Success
	case syntax.TokenNumber:
		fg = th.Warning
	case syntax.TokenFunction:
		fg = th.Info
	case syntax.TokenType:
		fg = th.Warning
	case syntax.TokenDecorator:
		fg = th.Accent
	case syntax.TokenOperator:
		fg = th.TextSecondary
	default:
		return base
	}

	if bg != th.Surface0 && bg != tcell.ColorDefault && fg.Valid() && bg.Valid() {
		fg = color.EnsureContrastOKLab(fg, bg, 4.5)
	}
	st := base.Foreground(fg)
	if bold {
		st = st.Bold(true)
	}
	if italic {
		st = st.Italic(true)
	}
	return st
}

// SearchMatch identifies a byte-offset match within a single line.
type SearchMatch struct {
	Line      int
	StartByte int
	EndByte   int
}

// CodeView is a syntax-highlighted scrollable code viewer using internal/syntax
// with line numbers, optional search match highlighting, horizontal clipping
// and scrolling, and vertical scrolling.
type CodeView struct {
	ID              string
	ShowLineNumbers bool
	ShowScrollbar   bool
	ShowCursor      bool
	WrapLines       bool
	StartLine       int // 1-based line number of lines[0]; <= 1 defaults to 1
	TabWidth        int
	WheelStep       int
	ZIndex          int

	ScrollY      int
	ScrollX      int
	CursorLine   int
	SelectActive bool
	SelectAnchor int

	path        string
	rawSource   string
	lines       []string
	lineSpans   [][]syntax.Span
	searchQuery string
	matches     []SearchMatch
	activeMatch int

	contentRev uint64
	wrapCache  codeWrapCache

	lastRect  layout.Rect
	lastViewH int
}

// NewCodeView constructs a CodeView with sensible defaults.
func NewCodeView(id string) *CodeView {
	return &CodeView{
		ID:              id,
		ShowLineNumbers: true,
		ShowScrollbar:   true,
		TabWidth:        4,
		WheelStep:       3,
		activeMatch:     -1,
	}
}

// Path returns the current file path used for syntax language detection.
func (cv *CodeView) Path() string {
	if cv == nil {
		return ""
	}
	return cv.path
}

// LineCount returns the number of lines in the loaded source.
func (cv *CodeView) LineCount() int {
	if cv == nil {
		return 0
	}
	return len(cv.lines)
}

// SetContent loads path and source, caching syntax spans unless path or source changed.
func (cv *CodeView) SetContent(path, source string) {
	if cv == nil {
		return
	}
	if cv.path == path && cv.rawSource == source {
		return
	}
	pathChanged := cv.path != path
	cv.path = path
	cv.rawSource = source
	cv.contentRev++
	cv.wrapCache.valid = false
	if pathChanged {
		cv.CursorLine = 0
		cv.SelectActive = false
		cv.SelectAnchor = 0
	}
	if source == "" {
		cv.lines = nil
		cv.lineSpans = nil
		cv.ScrollY = 0
		cv.ScrollX = 0
		cv.CursorLine = 0
		cv.SelectActive = false
		cv.recomputeMatches()
		return
	}
	tabW := cv.TabWidth
	if tabW <= 0 {
		tabW = 4
	}
	norm := strings.ReplaceAll(source, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	expanded := strings.ReplaceAll(norm, "\t", strings.Repeat(" ", tabW))
	cv.lines = strings.Split(expanded, "\n")
	cv.lineSpans = syntax.HighlightLines(path, expanded)
	cv.clampCursor()
	cv.clampScroll(cv.effectiveViewH())
	cv.recomputeMatches()
}

// SetSearch updates the case-insensitive search highlight query and focuses the first match.
func (cv *CodeView) SetSearch(query string) int {
	if cv == nil {
		return 0
	}
	if cv.searchQuery == query {
		return len(cv.matches)
	}
	cv.searchQuery = query
	cv.recomputeMatches()
	if len(cv.matches) > 0 {
		cv.activeMatch = 0
		cv.scrollToMatch(cv.matches[0])
	}
	return len(cv.matches)
}

// SearchQuery returns the active search query.
func (cv *CodeView) SearchQuery() string {
	if cv == nil {
		return ""
	}
	return cv.searchQuery
}

// MatchCount returns the total number of search matches across the document.
func (cv *CodeView) MatchCount() int {
	if cv == nil {
		return 0
	}
	return len(cv.matches)
}

// ActiveMatchIndex returns the 0-based active match index, or -1 if none.
func (cv *CodeView) ActiveMatchIndex() int {
	if cv == nil || len(cv.matches) == 0 {
		return -1
	}
	return cv.activeMatch
}

// NextMatch cycles to the next search match and scrolls it into view.
func (cv *CodeView) NextMatch() bool {
	if cv == nil || len(cv.matches) == 0 {
		return false
	}
	cv.activeMatch = (cv.activeMatch + 1) % len(cv.matches)
	cv.scrollToMatch(cv.matches[cv.activeMatch])
	return true
}

// PrevMatch cycles to the previous search match and scrolls it into view.
func (cv *CodeView) PrevMatch() bool {
	if cv == nil || len(cv.matches) == 0 {
		return false
	}
	cv.activeMatch = (cv.activeMatch - 1 + len(cv.matches)) % len(cv.matches)
	cv.scrollToMatch(cv.matches[cv.activeMatch])
	return true
}

func (cv *CodeView) recomputeMatches() {
	cv.matches = nil
	cv.activeMatch = -1
	if cv.searchQuery == "" || len(cv.lines) == 0 {
		return
	}
	cv.matches = findLineMatches(cv.lines, cv.searchQuery)
	if len(cv.matches) > 0 {
		cv.activeMatch = 0
	}
}

func findLineMatches(lines []string, query string) []SearchMatch {
	if query == "" {
		return nil
	}
	lowerQ := strings.ToLower(query)
	qLen := len(lowerQ)
	qRunes := []rune(lowerQ)
	var out []SearchMatch
	for lineIdx, line := range lines {
		// Fast path only when every byte in both line and query is ASCII.
		if isASCIIString(line) && isASCIIString(query) {
			lowerL := strings.ToLower(line)
			offset := 0
			for offset <= len(lowerL)-qLen {
				found := strings.Index(lowerL[offset:], lowerQ)
				if found < 0 {
					break
				}
				start := offset + found
				out = append(out, SearchMatch{Line: lineIdx, StartByte: start, EndByte: start + qLen})
				offset = start + qLen
			}
			continue
		}
		// Rune-safe case-insensitive search preserving exact UTF-8 byte boundaries.
		type runePos struct {
			start int
			end   int
			r     rune
		}
		var rpos []runePos
		for pos := 0; pos < len(line); {
			r, sz := utf8.DecodeRuneInString(line[pos:])
			rpos = append(rpos, runePos{start: pos, end: pos + sz, r: r})
			pos += sz
		}
		if len(rpos) == 0 || len(qRunes) == 0 {
			continue
		}
		for i := 0; i < len(rpos); {
			// Match against case-folded substring starting at rune i.
			matchedEnd := -1
			var folded strings.Builder
			for j := i; j < len(rpos); j++ {
				folded.WriteString(strings.ToLower(string(rpos[j].r)))
				s := folded.String()
				if len(s) == len(lowerQ) {
					if s == lowerQ {
						matchedEnd = j
					}
					break
				}
				if len(s) > len(lowerQ) || !strings.HasPrefix(lowerQ, s) {
					break
				}
			}
			if matchedEnd >= i {
				out = append(out, SearchMatch{
					Line:      lineIdx,
					StartByte: rpos[i].start,
					EndByte:   rpos[matchedEnd].end,
				})
				i = matchedEnd + 1
			} else {
				i++
			}
		}
	}
	return out
}

func isASCIIString(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= 0x80 {
			return false
		}
	}
	return true
}

func (cv *CodeView) effectiveViewH() int {
	if cv.lastViewH > 0 {
		return cv.lastViewH
	}
	return 1
}

func (cv *CodeView) clampScroll(viewH int) {
	if cv.ScrollY < 0 {
		cv.ScrollY = 0
	}
	if cv.ScrollX < 0 {
		cv.ScrollX = 0
	}
	if viewH > 0 {
		maxY := max(0, cv.visualRowCount()-viewH)
		if cv.ScrollY > maxY {
			cv.ScrollY = maxY
		}
	}
}

// ClampScroll clamps ScrollY to the valid range for the current content and viewport height.
func (cv *CodeView) ClampScroll() {
	if cv == nil {
		return
	}
	cv.clampScroll(cv.effectiveViewH())
}

// ScrollBy shifts vertical scroll by dy lines.
func (cv *CodeView) ScrollBy(dy int) bool {
	if cv == nil || dy == 0 {
		return false
	}
	prev := cv.ScrollY
	cv.ScrollY += dy
	cv.clampScroll(cv.effectiveViewH())
	return cv.ScrollY != prev
}

// ScrollHorizontal shifts horizontal scroll by dx columns.
func (cv *CodeView) ScrollHorizontal(dx int) bool {
	if cv == nil || dx == 0 {
		return false
	}
	prev := cv.ScrollX
	cv.ScrollX += dx
	if cv.ScrollX < 0 {
		cv.ScrollX = 0
	}
	return cv.ScrollX != prev
}

// ScrollToLine ensures 0-based line index is visible in the viewport.
func (cv *CodeView) ScrollToLine(line int) {
	if cv == nil || len(cv.lines) == 0 {
		return
	}
	if line < 0 {
		line = 0
	}
	if line >= len(cv.lines) {
		line = len(cv.lines) - 1
	}
	if cv.ShowCursor {
		cv.CursorLine = line
	}
	targetRow := cv.visualRowForLine(line)
	viewH := cv.effectiveViewH()
	if targetRow < cv.ScrollY || targetRow >= cv.ScrollY+viewH {
		cv.ScrollY = max(0, targetRow-viewH/3)
	}
	cv.clampScroll(viewH)
}

// Top jumps to the first line.
func (cv *CodeView) Top() {
	if cv == nil {
		return
	}
	cv.ScrollY = 0
}

// Bottom jumps to the last visible page.
func (cv *CodeView) Bottom() {
	if cv == nil {
		return
	}
	cv.ScrollY = max(0, cv.visualRowCount()-cv.effectiveViewH())
}

// PageUp scrolls up by one viewport height.
func (cv *CodeView) PageUp() bool {
	if cv == nil {
		return false
	}
	return cv.ScrollBy(-cv.effectiveViewH())
}

// PageDown scrolls down by one viewport height.
func (cv *CodeView) PageDown() bool {
	if cv == nil {
		return false
	}
	return cv.ScrollBy(cv.effectiveViewH())
}

// Render paints syntax-highlighted source lines, optional line numbers,
// search highlights, and an optional vertical scrollbar inside rect.
func (cv *CodeView) Render(c *render.Canvas, hm *render.HitMap, rect layout.Rect, th theme.Theme) {
	if cv == nil || c == nil || rect.W <= 0 || rect.H <= 0 {
		return
	}
	cv.lastRect = rect
	cv.lastViewH = rect.H
	if cv.WrapLines {
		cv.renderWrapped(c, hm, rect, th)
		return
	}
	cv.clampScroll(rect.H)

	baseSt := th.BaseStyle()
	c.Fill(rect, ' ', baseSt)

	contentRect := rect
	hasScrollbar := cv.ShowScrollbar && len(cv.lines) > rect.H && rect.W > 1
	if hasScrollbar {
		contentRect.W--
		sbRect := layout.Rect{X: rect.X + contentRect.W, Y: rect.Y, W: 1, H: rect.H}
		trackSt := tcell.StyleDefault.Foreground(th.BorderSubtle).Background(th.Surface0)
		thumbSt := tcell.StyleDefault.Foreground(th.Accent).Background(th.Surface0)
		c.DrawScrollbar(sbRect, len(cv.lines), rect.H, cv.ScrollY, trackSt, thumbSt)
		if hm != nil {
			hm.Add(render.HitTarget{
				Rect:   sbRect,
				Kind:   render.HitScrollTrack,
				ID:     cv.ID,
				ZIndex: cv.ZIndex,
			})
		}
	}

	if len(cv.lines) == 0 || contentRect.W <= 0 {
		return
	}

	baseLine := cv.StartLine
	if baseLine < 1 {
		baseLine = 1
	}
	gutterW := 0
	numDigits := len(strconv.Itoa(max(1, baseLine+len(cv.lines)-1)))
	if cv.ShowLineNumbers && contentRect.W > numDigits+3 {
		gutterW = numDigits + 3 // "<num> │ "
	}
	codeX := contentRect.X + gutterW
	codeW := contentRect.W - gutterW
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
		lineIdx := cv.ScrollY + row
		if lineIdx >= len(cv.lines) {
			break
		}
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
			numStr := fmt.Sprintf("%*d ", numDigits, baseLine+lineIdx)
			c.DrawText(contentRect.X, sy, numDigits+1, numStr, gNumSt)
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
			c, codeX, sy, codeW, cv.ScrollX,
			cv.lines[lineIdx], spans,
			cv.matchesForLine(lineIdx),
			lineBase, matchSt, activeMatchSt,
			func(tok syntax.TokenKind) tcell.Style {
				return SyntaxStyle(th, tok, lineBG)
			},
		)
	}
}

type lineSearchSpan struct {
	start  int
	end    int
	active bool
}

func (cv *CodeView) matchesForLine(lineIdx int) []lineSearchSpan {
	if len(cv.matches) == 0 {
		return nil
	}
	var out []lineSearchSpan
	for i, m := range cv.matches {
		if m.Line < lineIdx {
			continue
		}
		if m.Line > lineIdx {
			break
		}
		out = append(out, lineSearchSpan{
			start:  m.StartByte,
			end:    m.EndByte,
			active: i == cv.activeMatch,
		})
	}
	return out
}

// drawSyntaxClippedLine renders a single code line horizontally scrolled by scrollX
// display columns and clipped to maxW cells, composing syntax token styles and
// optional search match highlights without splitting wide graphemes.
func drawSyntaxClippedLine(
	c *render.Canvas,
	x, y, maxW, scrollX int,
	line string,
	spans []syntax.Span,
	matches []lineSearchSpan,
	baseSt, matchSt, activeMatchSt tcell.Style,
	tokenStyle func(syntax.TokenKind) tcell.Style,
) {
	if maxW <= 0 || line == "" {
		return
	}
	spanIdx := 0
	matchIdx := 0
	bytePos := 0
	col := 0
	g := uniseg.NewGraphemes(line)

	for g.Next() {
		str := g.Str()
		gw := render.GraphemeWidth(str)
		startByte := bytePos
		bytePos += len(str)
		if gw <= 0 {
			continue
		}

		if col+gw <= scrollX {
			col += gw
			continue
		}
		visCol := col - scrollX
		if visCol >= maxW {
			break
		}

		// Resolve syntax style at startByte.
		st := baseSt
		for spanIdx < len(spans) && spans[spanIdx].End <= startByte {
			spanIdx++
		}
		if spanIdx < len(spans) && startByte >= spans[spanIdx].Start && startByte < spans[spanIdx].End {
			if tokenStyle != nil {
				st = tokenStyle(spans[spanIdx].Token)
			}
		}

		// Overlay search highlight if startByte falls inside a match.
		for matchIdx < len(matches) && matches[matchIdx].end <= startByte {
			matchIdx++
		}
		if matchIdx < len(matches) && startByte >= matches[matchIdx].start && startByte < matches[matchIdx].end {
			if matches[matchIdx].active {
				st = activeMatchSt
			} else {
				st = matchSt
			}
		}

		// Handle wide glyph straddling left scroll edge or right clip edge cleanly.
		if visCol < 0 {
			c.SetCell(x, y, ' ', st)
			col += gw
			continue
		}
		if visCol+gw > maxW {
			c.SetCell(x+visCol, y, ' ', st)
			break
		}
		c.DrawText(x+visCol, y, gw, str, st)
		col += gw
	}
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
		return cv.ScrollHorizontal(4)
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

// HandleMouse processes wheel scrolling and scrollbar clicks.
func (cv *CodeView) HandleMouse(ev *tcell.EventMouse, hm *render.HitMap) bool {
	if cv == nil || ev == nil {
		return false
	}
	x, y := ev.Position()
	btns := ev.Buttons()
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
	return false
}
