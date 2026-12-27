package kit

import (
	"fmt"
	"strconv"
	"strings"

	"dodo/internal/syntax"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

// DiffMode selects Unified or Side-by-Side diff presentation.
type DiffMode uint8

const (
	DiffModeUnified DiffMode = iota
	DiffModeSplit
)

// DiffLineKind classifies a parsed line in a unified diff.
type DiffLineKind uint8

const (
	DiffLineContext DiffLineKind = iota
	DiffLineAdd
	DiffLineDel
	DiffLineHunk
	DiffLineFileHeader
	DiffLineMeta
)

// DiffLine holds one parsed diff line with line numbers and syntax highlight spans.
type DiffLine struct {
	Kind         DiffLineKind
	OldLine      int
	NewLine      int
	Text         string
	Spans        []syntax.Span
	ChangedStart int      // optional intraline diff highlight start byte offset
	ChangedEnd   int      // optional intraline diff highlight end byte offset
	ChangedSpans [][2]int // optional multi-span intraline word-diff byte intervals
}

// SplitDiffRow pairs old-side and new-side DiffLines for Side-by-Side rendering.
type SplitDiffRow struct {
	FullLine *DiffLine // non-nil for hunk headers / file headers / meta rows
	Left     *DiffLine // old-side line (context or deletion)
	Right    *DiffLine // new-side line (context or addition)
}

type diffSearchMatch struct {
	rowIdx    int
	side      int // 0=unified/full, 1=split-left, 2=split-right
	startByte int
	endByte   int
}

func computeDiffMatches(mode DiffMode, unified []DiffLine, split []SplitDiffRow, query string) []diffSearchMatch {
	if query == "" {
		return nil
	}
	var matches []diffSearchMatch
	if mode == DiffModeUnified {
		texts := make([]string, len(unified))
		for i := range unified {
			texts[i] = unified[i].Text
		}
		for _, m := range findLineMatches(texts, query) {
			matches = append(matches, diffSearchMatch{
				rowIdx: m.Line, side: 0, startByte: m.StartByte, endByte: m.EndByte,
			})
		}
		return matches
	}
	for rowIdx, row := range split {
		if row.FullLine != nil {
			for _, m := range findLineMatches([]string{row.FullLine.Text}, query) {
				matches = append(matches, diffSearchMatch{
					rowIdx: rowIdx, side: 0, startByte: m.StartByte, endByte: m.EndByte,
				})
			}
			continue
		}
		if row.Left != nil {
			for _, m := range findLineMatches([]string{row.Left.Text}, query) {
				matches = append(matches, diffSearchMatch{
					rowIdx: rowIdx, side: 1, startByte: m.StartByte, endByte: m.EndByte,
				})
			}
		}
		if row.Right != nil {
			for _, m := range findLineMatches([]string{row.Right.Text}, query) {
				matches = append(matches, diffSearchMatch{
					rowIdx: rowIdx, side: 2, startByte: m.StartByte, endByte: m.EndByte,
				})
			}
		}
	}
	return matches
}

func diffLineStyles(kind DiffLineKind, th theme.Theme) (bg tcell.Color, baseSt tcell.Style, sign rune, signSt tcell.Style) {
	switch kind {
	case DiffLineAdd:
		return th.DiffAddBG, th.DiffAddStyle(), '+', th.DiffAddStyle().Bold(true)
	case DiffLineDel:
		return th.DiffDelBG, th.DiffDelStyle(), '-', th.DiffDelStyle().Bold(true)
	default:
		return th.Surface0, th.BaseStyle(), ' ', th.MutedStyle()
	}
}

func formatLineNum(n, digits int) string {
	if n <= 0 {
		return strings.Repeat(" ", digits)
	}
	return fmt.Sprintf("%*d", digits, n)
}

func parseUnifiedDiff(diffText, tabSpaces string) ([]DiffLine, string, int) {
	if diffText == "" {
		return nil, "", 0
	}
	norm := strings.ReplaceAll(diffText, "\r\n", "\n")
	norm = strings.ReplaceAll(norm, "\r", "\n")
	rawLines := strings.Split(norm, "\n")
	if len(rawLines) > 0 && rawLines[len(rawLines)-1] == "" {
		rawLines = rawLines[:len(rawLines)-1]
	}

	var out []DiffLine
	detectedPath := ""
	oldLine, newLine := 0, 0
	maxNum := 0
	inHunk := false

	for _, raw := range rawLines {
		switch {
		case strings.HasPrefix(raw, "diff --git "),
			strings.HasPrefix(raw, "index "),
			strings.HasPrefix(raw, "new file "),
			strings.HasPrefix(raw, "deleted file "),
			strings.HasPrefix(raw, "rename "):
			inHunk = false
			out = append(out, DiffLine{Kind: DiffLineFileHeader, Text: raw})

		case strings.HasPrefix(raw, "--- "):
			inHunk = false
			if detectedPath == "" {
				detectedPath = cleanDiffHeaderPath(strings.TrimPrefix(raw, "--- "))
			}
			out = append(out, DiffLine{Kind: DiffLineFileHeader, Text: raw})

		case strings.HasPrefix(raw, "+++ "):
			inHunk = false
			if p := cleanDiffHeaderPath(strings.TrimPrefix(raw, "+++ ")); p != "" {
				detectedPath = p
			}
			out = append(out, DiffLine{Kind: DiffLineFileHeader, Text: raw})

		case strings.HasPrefix(raw, "@@"):
			inHunk = true
			if o, n, ok := parseHunkHeader(raw); ok {
				oldLine, newLine = o, n
			}
			out = append(out, DiffLine{Kind: DiffLineHunk, Text: raw})

		case inHunk && strings.HasPrefix(raw, "+"):
			text := strings.ReplaceAll(raw[1:], "\t", tabSpaces)
			out = append(out, DiffLine{Kind: DiffLineAdd, NewLine: newLine, Text: text})
			if newLine > maxNum {
				maxNum = newLine
			}
			newLine++

		case inHunk && strings.HasPrefix(raw, "-"):
			text := strings.ReplaceAll(raw[1:], "\t", tabSpaces)
			out = append(out, DiffLine{Kind: DiffLineDel, OldLine: oldLine, Text: text})
			if oldLine > maxNum {
				maxNum = oldLine
			}
			oldLine++

		case inHunk && strings.HasPrefix(raw, "\\"):
			out = append(out, DiffLine{Kind: DiffLineMeta, Text: raw})

		case inHunk && strings.HasPrefix(raw, " "):
			text := strings.ReplaceAll(raw[1:], "\t", tabSpaces)
			out = append(out, DiffLine{Kind: DiffLineContext, OldLine: oldLine, NewLine: newLine, Text: text})
			if oldLine > maxNum {
				maxNum = oldLine
			}
			if newLine > maxNum {
				maxNum = newLine
			}
			oldLine++
			newLine++

		case inHunk:
			text := strings.ReplaceAll(raw, "\t", tabSpaces)
			out = append(out, DiffLine{Kind: DiffLineContext, OldLine: oldLine, NewLine: newLine, Text: text})
			if oldLine > maxNum {
				maxNum = oldLine
			}
			if newLine > maxNum {
				maxNum = newLine
			}
			oldLine++
			newLine++

		default:
			out = append(out, DiffLine{Kind: DiffLineMeta, Text: raw})
		}
	}
	return out, detectedPath, maxNum
}

func cleanDiffHeaderPath(raw string) string {
	p := strings.TrimSpace(raw)
	if idx := strings.IndexByte(p, '\t'); idx >= 0 {
		p = p[:idx]
	}
	if p == "/dev/null" {
		return ""
	}
	p = strings.TrimPrefix(p, "a/")
	p = strings.TrimPrefix(p, "b/")
	return p
}

func parseHunkHeader(raw string) (oldStart, newStart int, ok bool) {
	parts := strings.Fields(raw)
	if len(parts) < 3 || parts[0] != "@@" {
		return 0, 0, false
	}
	parseStart := func(tok string, prefix byte) (int, bool) {
		if len(tok) < 2 || tok[0] != prefix {
			return 0, false
		}
		body := tok[1:]
		if comma := strings.IndexByte(body, ','); comma >= 0 {
			body = body[:comma]
		}
		v, err := strconv.Atoi(body)
		if err != nil {
			return 0, false
		}
		return v, true
	}
	o, ok1 := parseStart(parts[1], '-')
	n, ok2 := parseStart(parts[2], '+')
	if !ok1 || !ok2 {
		return 0, 0, false
	}
	return o, n, true
}

func highlightDiffLines(path string, lines []DiffLine) {
	if path == "" || len(lines) == 0 {
		return
	}
	var oldIdx, newIdx []int
	var oldBuf, newBuf []string
	for i := range lines {
		switch lines[i].Kind {
		case DiffLineDel:
			oldIdx = append(oldIdx, i)
			oldBuf = append(oldBuf, lines[i].Text)
		case DiffLineAdd:
			newIdx = append(newIdx, i)
			newBuf = append(newBuf, lines[i].Text)
		case DiffLineContext:
			oldIdx = append(oldIdx, i)
			oldBuf = append(oldBuf, lines[i].Text)
			newIdx = append(newIdx, i)
			newBuf = append(newBuf, lines[i].Text)
		}
	}
	if len(oldBuf) > 0 {
		perLine := syntax.HighlightLines(path, strings.Join(oldBuf, "\n"))
		for k, lineIdx := range oldIdx {
			if k < len(perLine) && lines[lineIdx].Kind == DiffLineDel {
				lines[lineIdx].Spans = perLine[k]
			}
		}
	}
	if len(newBuf) > 0 {
		perLine := syntax.HighlightLines(path, strings.Join(newBuf, "\n"))
		for k, lineIdx := range newIdx {
			if k < len(perLine) {
				lines[lineIdx].Spans = perLine[k]
			}
		}
	}
}

func buildSplitDiffRows(unified []DiffLine) ([]SplitDiffRow, []int) {
	var rows []SplitDiffRow
	var hunks []int
	i := 0
	for i < len(unified) {
		ln := &unified[i]
		switch ln.Kind {
		case DiffLineHunk:
			hunks = append(hunks, len(rows))
			rows = append(rows, SplitDiffRow{FullLine: ln})
			i++
		case DiffLineFileHeader, DiffLineMeta:
			rows = append(rows, SplitDiffRow{FullLine: ln})
			i++
		case DiffLineContext:
			rows = append(rows, SplitDiffRow{Left: ln, Right: ln})
			i++
		case DiffLineDel, DiffLineAdd:
			var dels, adds []*DiffLine
			for i < len(unified) && (unified[i].Kind == DiffLineDel || unified[i].Kind == DiffLineAdd) {
				if unified[i].Kind == DiffLineDel {
					dels = append(dels, &unified[i])
				} else {
					adds = append(adds, &unified[i])
				}
				i++
			}
			pairs := max(len(dels), len(adds))
			for k := 0; k < pairs; k++ {
				var l, r *DiffLine
				if k < len(dels) {
					l = dels[k]
				}
				if k < len(adds) {
					r = adds[k]
				}
				rows = append(rows, SplitDiffRow{Left: l, Right: r})
			}
		default:
			i++
		}
	}
	return rows, hunks
}
