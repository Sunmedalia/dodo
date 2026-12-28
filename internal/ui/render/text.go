package render

import (
	"strings"

	"github.com/charmbracelet/x/ansi"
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

// NextGrapheme returns the first grapheme cluster in s, the remaining tail,
// and its display width using the same clipperhouse/displaywidth grapheme
// width engine used by charmbracelet/x/vt and tcell/v3.
func NextGrapheme(s string) (cluster, rest string, width int) {
	if len(s) == 0 {
		return "", "", 0
	}
	if s[0] >= 0x20 && s[0] < 0x7f && (len(s) == 1 || s[1] < 0x80) {
		return s[:1], s[1:], 1
	}
	cluster, width = ansi.FirstGraphemeCluster(s, ansi.GraphemeWidth)
	if len(cluster) == 0 {
		return s[:1], s[1:], 1
	}
	return cluster, s[len(cluster):], width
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
	cluster, w := ansi.FirstGraphemeCluster(grapheme, ansi.GraphemeWidth)
	if len(cluster) == len(grapheme) {
		return w
	}
	return MeasureWidth(grapheme)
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
	w := 0
	for rest := text; len(rest) > 0; {
		var str string
		var gw int
		str, rest, gw = NextGrapheme(rest)
		w += displayGraphemeWidth(str, gw)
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
	for rest := text; len(rest) > 0; {
		var str string
		var rawW int
		str, rest, rawW = NextGrapheme(rest)
		gw := displayGraphemeWidth(str, rawW)
		if w+gw > maxW {
			break
		}
		sb.WriteString(str)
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
	for rest := text; len(rest) > 0; {
		var str string
		var rawW int
		str, rest, rawW = NextGrapheme(rest)
		gw := displayGraphemeWidth(str, rawW)
		if w+gw > limit {
			break
		}
		sb.WriteString(str)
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

	for rest := para; len(rest) > 0; {
		var str string
		var rawW int
		str, rest, rawW = NextGrapheme(rest)
		gw := displayGraphemeWidth(str, rawW)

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
