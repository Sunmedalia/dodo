package kit

import (
	"strings"
	"unicode/utf8"

	"dodo/internal/core/layout"
	"dodo/internal/term/md"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"

	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// SetSearch highlights case-insensitive matches across rendered Markdown rows.
func (mv *MarkdownView) SetSearch(query string, th theme.Theme) int {
	if mv == nil {
		return 0
	}
	mv.searchQuery = query
	mv.searchWidth = max(1, mv.lastRect.W)
	if mv.ShowScrollbar {
		mv.searchWidth = max(1, mv.searchWidth-1)
	}
	lines := mv.Lines(mv.searchWidth, th)
	mv.recomputeMatches(lines)
	if len(mv.matchRows) > 0 {
		mv.activeMatch = 0
		mv.scrollToRow(mv.matchRows[0])
	}
	return len(mv.matchRows)
}

// MatchCount returns matched rendered line count.
func (mv *MarkdownView) MatchCount() int {
	if mv == nil {
		return 0
	}
	return len(mv.matchRows)
}

// ActiveMatchIndex returns the 0-based active match index or -1.
func (mv *MarkdownView) ActiveMatchIndex() int {
	if mv == nil || len(mv.matchRows) == 0 {
		return -1
	}
	return mv.activeMatch
}

// NextMatch jumps to the next Markdown search match.
func (mv *MarkdownView) NextMatch() bool {
	if mv == nil || len(mv.matchRows) == 0 {
		return false
	}
	mv.activeMatch = (mv.activeMatch + 1) % len(mv.matchRows)
	mv.scrollToRow(mv.matchRows[mv.activeMatch])
	return true
}

// PrevMatch jumps to the previous Markdown search match.
func (mv *MarkdownView) PrevMatch() bool {
	if mv == nil || len(mv.matchRows) == 0 {
		return false
	}
	mv.activeMatch = (mv.activeMatch - 1 + len(mv.matchRows)) % len(mv.matchRows)
	mv.scrollToRow(mv.matchRows[mv.activeMatch])
	return true
}

func (mv *MarkdownView) scrollToRow(row int) {
	viewH := max(1, mv.lastViewH)
	if row < mv.ScrollOffset || row >= mv.ScrollOffset+viewH {
		mv.ScrollOffset = max(0, row-viewH/3)
	}
	mv.clampScroll(mv.lastLines, viewH)
}

func (mv *MarkdownView) recomputeMatches(lines []md.RenderedLine) {
	mv.matchRows = nil
	mv.activeMatch = -1
	q := strings.ToLower(mv.searchQuery)
	if q == "" {
		return
	}
	for i, ln := range lines {
		if strings.Contains(strings.ToLower(renderedLineText(ln)), q) {
			mv.matchRows = append(mv.matchRows, i)
		}
	}
	if len(mv.matchRows) > 0 {
		mv.activeMatch = 0
	}
}

func renderedLineText(line md.RenderedLine) string {
	if len(line.Runs) == 0 {
		return line.Text
	}
	var sb strings.Builder
	for _, r := range line.Runs {
		sb.WriteString(r.Text)
	}
	return sb.String()
}

type mdHighlightSpan struct {
	start int
	end   int
}

func findCaseInsensitiveSpans(text, qLow string) []mdHighlightSpan {
	if text == "" || qLow == "" {
		return nil
	}
	if isASCIIString(text) && isASCIIString(qLow) {
		low := strings.ToLower(text)
		qLen := len(qLow)
		var out []mdHighlightSpan
		pos := 0
		for pos <= len(low)-qLen {
			idx := strings.Index(low[pos:], qLow)
			if idx < 0 {
				break
			}
			start := pos + idx
			out = append(out, mdHighlightSpan{start: start, end: start + qLen})
			pos = start + qLen
		}
		return out
	}
	type runeSpan struct {
		start int
		end   int
		r     rune
	}
	var spans []runeSpan
	for pos := 0; pos < len(text); {
		r, sz := utf8.DecodeRuneInString(text[pos:])
		spans = append(spans, runeSpan{start: pos, end: pos + sz, r: r})
		pos += sz
	}
	var out []mdHighlightSpan
	for i := 0; i < len(spans); {
		matchedEnd := -1
		var folded strings.Builder
		for j := i; j < len(spans); j++ {
			folded.WriteString(strings.ToLower(string(spans[j].r)))
			s := folded.String()
			if len(s) == len(qLow) {
				if s == qLow {
					matchedEnd = j
				}
				break
			}
			if len(s) > len(qLow) || !strings.HasPrefix(qLow, s) {
				break
			}
		}
		if matchedEnd >= i {
			out = append(out, mdHighlightSpan{start: spans[i].start, end: spans[matchedEnd].end})
			i = matchedEnd + 1
		} else {
			i++
		}
	}
	return out
}

func drawRenderedLineHighlighted(c *render.Canvas, rect layout.Rect, line md.RenderedLine, qLow string, hlSt tcell.Style) {
	if line.Fill {
		c.Fill(layout.Rect{X: rect.X, Y: rect.Y, W: rect.W, H: 1}, ' ', line.Style)
	}
	if len(line.Runs) == 0 {
		drawTextHighlighted(c, rect.X, rect.Y, rect.W, line.Text, qLow, line.Style, hlSt)
		return
	}
	if qLow == "" {
		DrawRenderedLine(c, rect, line)
		return
	}
	full := renderedLineText(line)
	matches := findCaseInsensitiveSpans(full, qLow)
	if len(matches) == 0 {
		DrawRenderedLine(c, rect, line)
		return
	}
	x := rect.X
	rem := rect.W
	bytePos := 0
	mIdx := 0
	for _, run := range line.Runs {
		if rem <= 0 {
			break
		}
		g := uniseg.NewGraphemes(run.Text)
		for g.Next() {
			if rem <= 0 {
				break
			}
			str := g.Str()
			startByte := bytePos
			bytePos += len(str)
			for mIdx < len(matches) && matches[mIdx].end <= startByte {
				mIdx++
			}
			st := run.Style
			if mIdx < len(matches) && startByte >= matches[mIdx].start && startByte < matches[mIdx].end {
				st = hlSt
			}
			w := c.DrawText(x, rect.Y, rem, str, st)
			if w == 0 {
				break
			}
			x += w
			rem -= w
		}
	}
}

func drawTextHighlighted(c *render.Canvas, x, y, maxW int, text, qLow string, baseSt, hlSt tcell.Style) int {
	if maxW <= 0 || text == "" {
		return 0
	}
	if qLow == "" {
		return c.DrawText(x, y, maxW, text, baseSt)
	}
	matches := findCaseInsensitiveSpans(text, qLow)
	if len(matches) == 0 {
		return c.DrawText(x, y, maxW, text, baseSt)
	}
	drawn := 0
	bytePos := 0
	mIdx := 0
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		if drawn >= maxW {
			break
		}
		str := g.Str()
		startByte := bytePos
		bytePos += len(str)
		for mIdx < len(matches) && matches[mIdx].end <= startByte {
			mIdx++
		}
		st := baseSt
		if mIdx < len(matches) && startByte >= matches[mIdx].start && startByte < matches[mIdx].end {
			st = hlSt
		}
		w := c.DrawText(x+drawn, y, maxW-drawn, str, st)
		if w == 0 {
			break
		}
		drawn += w
	}
	return drawn
}
