package md

import (
	"strings"

	"github.com/gdamore/tcell/v3"
)

type parsedTable struct {
	headers []string
	aligns  []Align
	rows    [][]string
}

func SplitTableCells(line string) []string {
	return splitTableCells(line)
}

func splitTableCells(line string) []string {
	t := strings.TrimSpace(line)
	if strings.HasPrefix(t, "|") {
		t = t[1:]
	}
	if strings.HasSuffix(t, "|") {
		bs := 0
		for j := len(t) - 2; j >= 0 && t[j] == '\\'; j-- {
			bs++
		}
		if bs%2 == 0 {
			t = t[:len(t)-1]
		}
	}
	var cells []string
	var sb strings.Builder
	codeTicks := 0
	for i := 0; i < len(t); {
		if t[i] == '\\' && i+1 < len(t) && t[i+1] == '|' {
			sb.WriteByte('|')
			i += 2
			continue
		}
		if t[i] == '`' {
			j := i
			for j < len(t) && t[j] == '`' {
				j++
			}
			runLen := j - i
			if codeTicks == 0 {
				codeTicks = runLen
			} else if runLen == codeTicks {
				codeTicks = 0
			}
			sb.WriteString(t[i:j])
			i = j
			continue
		}
		if t[i] == '|' && codeTicks == 0 {
			cells = append(cells, strings.TrimSpace(sb.String()))
			sb.Reset()
			i++
			continue
		}
		sb.WriteByte(t[i])
		i++
	}
	cells = append(cells, strings.TrimSpace(sb.String()))
	return cells
}

func parseTableAlignments(line string) ([]Align, bool) {
	if !strings.Contains(line, "|") || !strings.Contains(line, "-") {
		return nil, false
	}
	cells := splitTableCells(line)
	if len(cells) == 0 {
		return nil, false
	}
	aligns := make([]Align, 0, len(cells))
	for _, c := range cells {
		c = strings.TrimSpace(c)
		if len(c) < 1 {
			return nil, false
		}
		leftColon := strings.HasPrefix(c, ":")
		rightColon := strings.HasSuffix(c, ":")
		inner := strings.Trim(c, ":")
		if len(inner) == 0 || strings.Trim(inner, "-") != "" {
			return nil, false
		}
		switch {
		case leftColon && rightColon:
			aligns = append(aligns, AlignCenter)
		case rightColon:
			aligns = append(aligns, AlignRight)
		default:
			aligns = append(aligns, AlignLeft)
		}
	}
	return aligns, true
}

func tryParseMarkdownTable(lines []string, start int) (parsedTable, int, bool) {
	if start+1 >= len(lines) {
		return parsedTable{}, start, false
	}
	hdrLine := strings.TrimSpace(lines[start])
	if !strings.Contains(hdrLine, "|") {
		return parsedTable{}, start, false
	}
	aligns, ok := parseTableAlignments(lines[start+1])
	if !ok {
		return parsedTable{}, start, false
	}
	headers := splitTableCells(hdrLine)
	if len(headers) != len(aligns) || len(headers) == 0 {
		return parsedTable{}, start, false
	}
	cols := len(headers)
	var body [][]string
	j := start + 2
	for j < len(lines) {
		tr := strings.TrimSpace(lines[j])
		if tr == "" || !strings.Contains(tr, "|") {
			break
		}
		cells := splitTableCells(tr)
		if len(cells) < cols {
			for len(cells) < cols {
				cells = append(cells, "")
			}
		} else if len(cells) > cols {
			cells = cells[:cols]
		}
		body = append(body, cells)
		j++
	}
	return parsedTable{headers: headers, aligns: aligns, rows: body}, j, true
}

func allocateTableColumnWidths(natural []int, avail int) []int {
	cols := len(natural)
	widths := make([]int, cols)
	sumNat := 0
	for i, n := range natural {
		if n < 3 {
			natural[i] = 3
		}
		sumNat += natural[i]
	}
	if sumNat <= avail {
		copy(widths, natural)
		return widths
	}
	// Start from fair share capped at each column's natural width, then
	// redistribute leftover space from short columns proportionally.
	minCol := 4
	remaining := avail
	for i := range widths {
		widths[i] = min(natural[i], max(minCol, avail/cols))
		remaining -= widths[i]
	}
	// If rounding pushed us slightly over avail, trim widest columns.
	for remaining < 0 {
		widest := -1
		for i, w := range widths {
			if w > minCol && (widest < 0 || w > widths[widest]) {
				widest = i
			}
		}
		if widest < 0 {
			break
		}
		widths[widest]--
		remaining++
	}
	// Greedily give spare columns to columns still shorter than natural width.
	for remaining > 0 {
		best := -1
		bestDeficit := 0
		for i := range widths {
			if d := natural[i] - widths[i]; d > bestDeficit {
				bestDeficit = d
				best = i
			}
		}
		if best < 0 {
			break
		}
		widths[best]++
		remaining--
	}
	return widths
}

func alignCellRuns(runs []StyledRun, colW int, align Align, baseSt tcell.Style) []StyledRun {
	rw := runsDisplayWidth(runs)
	pad := max(0, colW-rw)
	if pad == 0 {
		return runs
	}
	var out []StyledRun
	switch align {
	case AlignRight:
		out = append(out, StyledRun{Text: strings.Repeat(" ", pad), Style: baseSt})
		out = append(out, runs...)
	case AlignCenter:
		left := pad / 2
		right := pad - left
		if left > 0 {
			out = append(out, StyledRun{Text: strings.Repeat(" ", left), Style: baseSt})
		}
		out = append(out, runs...)
		if right > 0 {
			out = append(out, StyledRun{Text: strings.Repeat(" ", right), Style: baseSt})
		}
	default:
		out = append(out, runs...)
		out = append(out, StyledRun{Text: strings.Repeat(" ", pad), Style: baseSt})
	}
	return mergeStyledRuns(out)
}

func (a *Renderer) renderMarkdownTable(tbl parsedTable, w int) []RenderedLine {
	cols := len(tbl.headers)
	if cols == 0 {
		return nil
	}
	overhead := 3*cols + 1
	avail := w - overhead

	// Extremely narrow pane fallback: compact vertical key-value cards.
	if avail < 4*cols {
		var rows []RenderedLine
		sep := strings.Repeat("─", max(4, min(w-1, 24)))
		if a.cb.ASCII {
			sep = strings.Repeat("-", max(4, min(w-1, 24)))
		}
		if len(tbl.rows) == 0 {
			rows = append(rows, a.renderPrefixedInlineLine(nil, nil, strings.Join(tbl.headers, a.cb.DotSep), a.styles.Accent.Bold(true), w)...)
			return rows
		}
		contIndent := []StyledRun{{Text: "  ", Style: a.styles.Base}}
		for rIdx, row := range tbl.rows {
			if rIdx > 0 {
				rows = append(rows, RenderedLine{Text: sep, Style: a.styles.Border})
			}
			for c := 0; c < cols; c++ {
				key := tbl.headers[c] + ": "
				if displayWidth(key) > w-4 {
					rows = append(rows, newRunsLine(a.styles.Accent.Bold(true), false,
						StyledRun{Text: fitLabelASCII(key, w, a.cb.ASCII), Style: a.styles.Accent.Bold(true)},
					))
					rows = append(rows, a.renderPrefixedInlineLine(contIndent, contIndent, row[c], a.styles.Base, w)...)
					continue
				}
				pref := []StyledRun{{Text: key, Style: a.styles.Accent.Bold(true)}}
				rows = append(rows, a.renderPrefixedInlineLine(pref, contIndent, row[c], a.styles.Base, w)...)
			}
		}
		return rows
	}

	// Pre-parse inline Markdown for headers and body cells.
	hdrRuns := make([][]StyledRun, cols)
	natural := make([]int, cols)
	for c, h := range tbl.headers {
		hdrRuns[c] = a.ParseInlineRuns(h, a.styles.TableHeader)
		natural[c] = max(3, runsDisplayWidth(hdrRuns[c]))
	}
	bodyRuns := make([][][]StyledRun, len(tbl.rows))
	for r, row := range tbl.rows {
		bodyRuns[r] = make([][]StyledRun, cols)
		for c, cell := range row {
			bodyRuns[r][c] = a.ParseInlineRuns(cell, a.styles.Base)
			if dw := runsDisplayWidth(bodyRuns[r][c]); dw > natural[c] {
				natural[c] = dw
			}
		}
	}

	colW := allocateTableColumnWidths(natural, avail)

	tl, tm, tr := "┌", "┬", "┐"
	ml, mm, mr := "├", "┼", "┤"
	bl, bm, br := "└", "┴", "┘"
	hChar, vChar := "─", "│"
	if a.cb.ASCII {
		tl, tm, tr = "+", "+", "+"
		ml, mm, mr = "+", "+", "+"
		bl, bm, br = "+", "+", "+"
		hChar, vChar = "-", "|"
	}
	borderLine := func(left, mid, right string) RenderedLine {
		var sb strings.Builder
		sb.WriteString(left)
		for i, cw := range colW {
			if i > 0 {
				sb.WriteString(mid)
			}
			sb.WriteString(strings.Repeat(hChar, cw+2))
		}
		sb.WriteString(right)
		return RenderedLine{Text: sb.String(), Style: a.styles.Border}
	}
	renderRow := func(cells [][]StyledRun, rowSt tcell.Style) ([]RenderedLine, int) {
		wrapped := make([][][]StyledRun, cols)
		maxH := 1
		for c := 0; c < cols; c++ {
			wrapped[c] = wrapStyledRuns(cells[c], colW[c], colW[c])
			if len(wrapped[c]) > maxH {
				maxH = len(wrapped[c])
			}
		}
		out := make([]RenderedLine, 0, maxH)
		vSt := a.styles.Border
		if rowSt.GetBackground() == a.palette.TableHeaderBG {
			vSt = a.styles.TableHeader.Foreground(a.palette.Border)
		}
		for lineIdx := 0; lineIdx < maxH; lineIdx++ {
			var runs []StyledRun
			runs = append(runs, StyledRun{Text: vChar, Style: vSt})
			for c := 0; c < cols; c++ {
				var cellLine []StyledRun
				if lineIdx < len(wrapped[c]) {
					cellLine = wrapped[c][lineIdx]
				}
				runs = append(runs, StyledRun{Text: " ", Style: rowSt})
				runs = append(runs, alignCellRuns(cellLine, colW[c], tbl.aligns[c], rowSt)...)
				runs = append(runs, StyledRun{Text: " ", Style: rowSt})
				runs = append(runs, StyledRun{Text: vChar, Style: vSt})
			}
			out = append(out, newRunsLine(rowSt, false, runs...))
		}
		return out, maxH
	}

	var rows []RenderedLine
	rows = append(rows, borderLine(tl, tm, tr))
	hdrLines, _ := renderRow(hdrRuns, a.styles.TableHeader)
	rows = append(rows, hdrLines...)
	rows = append(rows, borderLine(ml, mm, mr))
	prevMulti := false
	for rIdx, cells := range bodyRuns {
		rowLines, h := renderRow(cells, a.styles.Base)
		if rIdx > 0 && (prevMulti || h > 1) {
			rows = append(rows, borderLine(ml, mm, mr))
		}
		rows = append(rows, rowLines...)
		prevMulti = h > 1
	}
	rows = append(rows, borderLine(bl, bm, br))
	return rows
}
