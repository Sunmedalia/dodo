package review

import (
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/appport"
)

type expandedHunk struct {
	Above          []appport.ReviewDiffLine
	Below          []appport.ReviewDiffLine
	RemainingAbove int
	RemainingBelow int
	HasAbove       bool
	HasBelow       bool
}

func expandKey(path string, rev uint64, hunkIdx int) string {
	return fmt.Sprintf("%s#%d#%d", path, rev, hunkIdx)
}

func displayPath(f appport.ReviewFileSummary) string {
	if p := strings.TrimSpace(f.RelPath); p != "" {
		return p
	}
	return strings.TrimSpace(f.Path)
}

func statusBadge(status string) (glyph string, label string) {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "accepted":
		return "✓", "accepted"
	case "rejected":
		return "✗", "rejected"
	default:
		return "●", "pending"
	}
}

// buildUnifiedDiff renders a ReviewFileSummary into unified diff text suitable
// for kit.DiffView, incorporating any expanded unchanged context blocks stored
// in expanded for (file.Path, file.Revision, hunkIndex).
func buildUnifiedDiff(f appport.ReviewFileSummary, expanded map[string]expandedHunk) string {
	if len(f.Hunks) > 0 {
		return buildDiffFromHunks(f, expanded)
	}
	if strings.TrimSpace(f.Diff) == "" {
		return ""
	}
	if len(expanded) == 0 {
		return f.Diff
	}
	return spliceExpandedIntoRawDiff(f, expanded)
}

func buildDiffFromHunks(f appport.ReviewFileSummary, expanded map[string]expandedHunk) string {
	var b strings.Builder
	for i, h := range f.Hunks {
		exp := expanded[expandKey(f.Path, f.Revision, i)]
		oldStart := h.OldStart
		newStart := h.NewStart
		oldCount := h.OldCount
		newCount := h.NewCount

		if len(exp.Above) > 0 {
			if exp.Above[0].OldLine > 0 {
				oldStart = exp.Above[0].OldLine
			} else if oldStart > len(exp.Above) {
				oldStart -= len(exp.Above)
			}
			if exp.Above[0].NewLine > 0 {
				newStart = exp.Above[0].NewLine
			} else if newStart > len(exp.Above) {
				newStart -= len(exp.Above)
			}
			oldCount += len(exp.Above)
			newCount += len(exp.Above)
		}
		if len(exp.Below) > 0 {
			oldCount += len(exp.Below)
			newCount += len(exp.Below)
		}

		header := formatHunkHeader(h, oldStart, oldCount, newStart, newCount, len(exp.Above) > 0 || len(exp.Below) > 0)
		b.WriteString(header)
		b.WriteByte('\n')

		for _, ln := range exp.Above {
			b.WriteByte(' ')
			b.WriteString(ln.Text)
			b.WriteByte('\n')
		}
		for _, ln := range h.Lines {
			switch strings.ToLower(strings.TrimSpace(ln.Kind)) {
			case "add", "+":
				b.WriteByte('+')
			case "del", "delete", "-":
				b.WriteByte('-')
			default:
				b.WriteByte(' ')
			}
			b.WriteString(ln.Text)
			b.WriteByte('\n')
		}
		for _, ln := range exp.Below {
			b.WriteByte(' ')
			b.WriteString(ln.Text)
			b.WriteByte('\n')
		}
	}
	return b.String()
}

func formatHunkHeader(h appport.ReviewHunk, oldStart, oldCount, newStart, newCount int, adjusted bool) string {
	base := ""
	if !adjusted && strings.HasPrefix(strings.TrimSpace(h.Header), "@@") {
		base = strings.TrimSpace(h.Header)
	} else {
		base = fmt.Sprintf("@@ -%d,%d +%d,%d @@", oldStart, oldCount, newStart, newCount)
		if suffix := hunkHeaderTrailingContext(h.Header); suffix != "" {
			base += " " + suffix
		}
	}
	if strings.EqualFold(strings.TrimSpace(h.Status), "accepted") && !strings.Contains(base, "[accepted]") {
		base += " [accepted]"
	}
	return base
}

func hunkHeaderTrailingContext(header string) string {
	trimmed := strings.TrimSpace(header)
	if !strings.HasPrefix(trimmed, "@@") {
		return ""
	}
	rest := trimmed[2:]
	idx := strings.Index(rest, "@@")
	if idx < 0 {
		return ""
	}
	return strings.TrimSpace(rest[idx+2:])
}

// spliceExpandedIntoRawDiff inserts expanded context lines into a raw unified
// diff string when structured Hunks are absent on the ReviewFileSummary.
func spliceExpandedIntoRawDiff(f appport.ReviewFileSummary, expanded map[string]expandedHunk) string {
	norm := strings.ReplaceAll(f.Diff, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	rawLines := strings.Split(norm, "\n")
	if len(rawLines) > 0 && rawLines[len(rawLines)-1] == "" {
		rawLines = rawLines[:len(rawLines)-1]
	}

	var out []string
	hunkIdx := -1
	flushBelow := func() {
		if hunkIdx < 0 {
			return
		}
		if exp, ok := expanded[expandKey(f.Path, f.Revision, hunkIdx)]; ok && len(exp.Below) > 0 {
			for _, ln := range exp.Below {
				out = append(out, " "+ln.Text)
			}
		}
	}

	for _, raw := range rawLines {
		if strings.HasPrefix(raw, "@@") {
			flushBelow()
			hunkIdx++
			exp := expanded[expandKey(f.Path, f.Revision, hunkIdx)]
			if len(exp.Above) > 0 || len(exp.Below) > 0 {
				out = append(out, adjustRawHunkHeader(raw, exp))
			} else {
				out = append(out, raw)
			}
			for _, ln := range exp.Above {
				out = append(out, " "+ln.Text)
			}
			continue
		}
		out = append(out, raw)
	}
	flushBelow()
	return strings.Join(out, "\n") + "\n"
}

func adjustRawHunkHeader(raw string, exp expandedHunk) string {
	parts := strings.Fields(raw)
	if len(parts) < 4 || parts[0] != "@@" {
		return raw
	}
	oStart, oCount, ok1 := parseRangeToken(parts[1], '-')
	nStart, nCount, ok2 := parseRangeToken(parts[2], '+')
	if !ok1 || !ok2 {
		return raw
	}
	if len(exp.Above) > 0 {
		if exp.Above[0].OldLine > 0 {
			oStart = exp.Above[0].OldLine
		} else if oStart > len(exp.Above) {
			oStart -= len(exp.Above)
		}
		if exp.Above[0].NewLine > 0 {
			nStart = exp.Above[0].NewLine
		} else if nStart > len(exp.Above) {
			nStart -= len(exp.Above)
		}
		oCount += len(exp.Above)
		nCount += len(exp.Above)
	}
	if len(exp.Below) > 0 {
		oCount += len(exp.Below)
		nCount += len(exp.Below)
	}
	header := fmt.Sprintf("@@ -%d,%d +%d,%d @@", oStart, oCount, nStart, nCount)
	if suffix := hunkHeaderTrailingContext(raw); suffix != "" {
		header += " " + suffix
	}
	return header
}

func parseRangeToken(tok string, prefix byte) (start, count int, ok bool) {
	if len(tok) < 2 || tok[0] != prefix {
		return 0, 0, false
	}
	body := tok[1:]
	if comma := strings.IndexByte(body, ','); comma >= 0 {
		s, err1 := strconv.Atoi(body[:comma])
		c, err2 := strconv.Atoi(body[comma+1:])
		if err1 != nil || err2 != nil {
			return 0, 0, false
		}
		return s, c, true
	}
	s, err := strconv.Atoi(body)
	if err != nil {
		return 0, 0, false
	}
	return s, 1, true
}

// singleLineInput is a minimal UTF-8 safe single-line text editor used for
// the review pane's inline search bar.
type singleLineInput struct {
	runes  []rune
	cursor int
}

func (in *singleLineInput) Value() string {
	return string(in.runes)
}

func (in *singleLineInput) SetValue(s string) {
	in.runes = []rune(s)
	in.cursor = len(in.runes)
}

func (in *singleLineInput) Clear() {
	in.runes = nil
	in.cursor = 0
}

func (in *singleLineInput) Cursor() int {
	return in.cursor
}

func (in *singleLineInput) Runes() []rune {
	return in.runes
}

func (in *singleLineInput) Insert(s string) bool {
	if s == "" {
		return false
	}
	clean := strings.ReplaceAll(strings.ReplaceAll(s, "\r", ""), "\n", " ")
	add := []rune(clean)
	if len(add) == 0 {
		return false
	}
	next := make([]rune, 0, len(in.runes)+len(add))
	next = append(next, in.runes[:in.cursor]...)
	next = append(next, add...)
	next = append(next, in.runes[in.cursor:]...)
	in.runes = next
	in.cursor += len(add)
	return true
}

func (in *singleLineInput) Backspace() bool {
	if in.cursor <= 0 || len(in.runes) == 0 {
		return false
	}
	in.runes = append(in.runes[:in.cursor-1], in.runes[in.cursor:]...)
	in.cursor--
	return true
}

func (in *singleLineInput) Delete() bool {
	if in.cursor >= len(in.runes) {
		return false
	}
	in.runes = append(in.runes[:in.cursor], in.runes[in.cursor+1:]...)
	return true
}

func (in *singleLineInput) MoveLeft() {
	if in.cursor > 0 {
		in.cursor--
	}
}

func (in *singleLineInput) MoveRight() {
	if in.cursor < len(in.runes) {
		in.cursor++
	}
}

func (in *singleLineInput) Home() {
	in.cursor = 0
}

func (in *singleLineInput) End() {
	in.cursor = len(in.runes)
}

func (in *singleLineInput) DeleteWordBack() bool {
	if in.cursor <= 0 {
		return false
	}
	i := in.cursor
	for i > 0 && in.runes[i-1] == ' ' {
		i--
	}
	for i > 0 && in.runes[i-1] != ' ' {
		i--
	}
	in.runes = append(in.runes[:i], in.runes[in.cursor:]...)
	in.cursor = i
	return true
}
