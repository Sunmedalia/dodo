package render

import (
	"strings"

	"github.com/rivo/uniseg"
)

func isPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func hasControlRune(s string) bool {
	for _, r := range s {
		if r < 0x20 || r == 0x7f {
			return true
		}
	}
	return false
}

func displayGraphemeWidth(str string, rawW int) int {
	if hasControlRune(str) {
		return 1
	}
	return rawW
}

// GraphemeWidth returns the terminal cell display width of a single grapheme cluster,
// matching Canvas.DrawText's control-character sanitization (width 1 for C0/DEL).
func GraphemeWidth(grapheme string) int {
	if len(grapheme) == 0 {
		return 0
	}
	if len(grapheme) == 1 && grapheme[0] >= 0x20 && grapheme[0] <= 0x7e {
		return 1
	}
	if hasControlRune(grapheme) {
		return 1
	}
	return uniseg.StringWidth(grapheme)
}

// MeasureWidth returns the terminal cell display width of text using grapheme clusters,
// matching Canvas.DrawText (sanitized control characters occupy 1 cell).
func MeasureWidth(text string) int {
	if len(text) == 0 {
		return 0
	}
	if isPrintableASCII(text) {
		return len(text)
	}
	if !hasControlRune(text) {
		return uniseg.StringWidth(text)
	}
	w := 0
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		w += displayGraphemeWidth(g.Str(), g.Width())
	}
	return w
}

// ClipText truncates text on a grapheme-cluster boundary so its display width is <= maxW,
// without appending an ellipsis.
func ClipText(text string, maxW int) string {
	if maxW <= 0 || text == "" {
		return ""
	}
	if isPrintableASCII(text) {
		if len(text) <= maxW {
			return text
		}
		return text[:maxW]
	}
	if MeasureWidth(text) <= maxW {
		return text
	}
	var sb strings.Builder
	w := 0
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		gw := displayGraphemeWidth(g.Str(), g.Width())
		if w+gw > maxW {
			break
		}
		sb.WriteString(g.Str())
		w += gw
	}
	return sb.String()
}

// Truncate truncates text on a grapheme-cluster boundary to fit within maxW cells,
// appending "…" when truncated.
func Truncate(text string, maxW int) string {
	if maxW <= 0 || text == "" {
		return ""
	}
	if isPrintableASCII(text) {
		if len(text) <= maxW {
			return text
		}
		if maxW == 1 {
			return "…"
		}
		return text[:maxW-1] + "…"
	}
	if MeasureWidth(text) <= maxW {
		return text
	}
	if maxW == 1 {
		return "…"
	}
	limit := maxW - 1
	var sb strings.Builder
	w := 0
	g := uniseg.NewGraphemes(text)
	for g.Next() {
		gw := displayGraphemeWidth(g.Str(), g.Width())
		if w+gw > limit {
			break
		}
		sb.WriteString(g.Str())
		w += gw
	}
	sb.WriteString("…")
	return sb.String()
}

// WrapText wraps text into lines whose display width does not exceed maxW cells.
// Explicit newlines are preserved, word boundaries (spaces) are preferred when available,
// and long words / CJK / emoji are broken cleanly on grapheme-cluster boundaries.
func WrapText(text string, maxW int) []string {
	if maxW <= 0 {
		return nil
	}
	if text == "" {
		return []string{""}
	}
	normalized := strings.ReplaceAll(text, "\r\n", "\n")
	paragraphs := strings.Split(normalized, "\n")
	out := make([]string, 0, len(paragraphs))
	for _, para := range paragraphs {
		out = append(out, wrapParagraph(para, maxW)...)
	}
	return out
}

func wrapParagraph(para string, maxW int) []string {
	if para == "" {
		return []string{""}
	}
	if MeasureWidth(para) <= maxW {
		return []string{para}
	}

	var lines []string
	var cur strings.Builder
	curW := 0
	// Track the last breakable ASCII space in cur (byte offsets in cur).
	lastSpaceStart := -1
	lastSpaceEnd := -1
	widthBeforeSpace := 0

	g := uniseg.NewGraphemes(para)
	for g.Next() {
		str := g.Str()
		gw := g.Width()

		// A single grapheme wider than maxW (e.g. wide CJK/emoji when maxW == 1):
		// emit it on its own line rather than dropping or looping.
		if gw > maxW {
			if cur.Len() > 0 {
				lines = append(lines, strings.TrimRight(cur.String(), " "))
				cur.Reset()
				curW = 0
				lastSpaceStart = -1
				lastSpaceEnd = -1
				widthBeforeSpace = 0
			}
			lines = append(lines, str)
			continue
		}

		if curW+gw > maxW {
			if str == " " {
				// Break right at this space without carrying leading whitespace onto the next line.
				lines = append(lines, strings.TrimRight(cur.String(), " "))
				cur.Reset()
				curW = 0
				lastSpaceStart = -1
				lastSpaceEnd = -1
				widthBeforeSpace = 0
				continue
			}
			if lastSpaceStart >= 0 && widthBeforeSpace > 0 {
				full := cur.String()
				head := strings.TrimRight(full[:lastSpaceStart], " ")
				tail := full[lastSpaceEnd:]
				lines = append(lines, head)
				cur.Reset()
				cur.WriteString(tail)
				cur.WriteString(str)
				curW = MeasureWidth(tail) + gw
				lastSpaceStart = -1
				lastSpaceEnd = -1
				widthBeforeSpace = 0
				continue
			}
			// No breakable space in the current line: break cleanly on grapheme boundary.
			lines = append(lines, cur.String())
			cur.Reset()
			cur.WriteString(str)
			curW = gw
			lastSpaceStart = -1
			lastSpaceEnd = -1
			widthBeforeSpace = 0
			continue
		}

		if str == " " {
			lastSpaceStart = cur.Len()
			widthBeforeSpace = curW
			cur.WriteString(str)
			lastSpaceEnd = cur.Len()
			curW += gw
			continue
		}
		cur.WriteString(str)
		curW += gw
	}

	if cur.Len() > 0 || len(lines) == 0 {
		lines = append(lines, strings.TrimRight(cur.String(), " "))
	}
	return lines
}
