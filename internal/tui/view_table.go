package tui

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"dodo/internal/core"

	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// Dodo owns focus, scrolling and hit testing. viewTable computes column widths
// and caches laid-out glyphs directly without an intermediate widget buffer.
type viewTable struct {
	cells     []viewCell
	cols      int
	last      []viewCell
	lastCols  int
	lastW     int
	lastH     int
	rowCount  int
	glyphs    []tableGlyph
	colWidths []int
	colExpand []int
	colX      []int
}

// Store positions separately from styles: moving selection or changing
// themes must not re-measure or re-lay out every cell.
type tableGlyph struct {
	x, y, cell int
	start, end int
	text       string
}

type viewCell struct {
	text      string
	style     tcell.Style
	align     tableAlign
	expand    int
	matches   []int
	highlight tcell.Style
}

func sameLayout(a, b viewCell) bool {
	return a.text == b.text && a.align == b.align && a.expand == b.expand
}

func (v *viewTable) begin(cols int) {
	v.cols = cols
	v.cells = v.cells[:0]
}

func (v *viewTable) add(text string, st tcell.Style, align tableAlign, expand int) {
	v.cells = append(v.cells, viewCell{text: text, style: st, align: align, expand: expand})
}

// Matches are rune indices into the label. Apply them when replaying the
// layout so wide glyphs are written once and never cross a column boundary.
func (a *App) highlightLabel(t *viewTable, m *Modal, row int) {
	idx := m.firstItem + row
	if idx >= len(m.visibleMatches) || len(m.visibleMatches[idx]) == 0 {
		return
	}
	c := &t.cells[len(t.cells)-1]
	c.matches = m.visibleMatches[idx]
	c.highlight = c.style.Foreground(a.palette.Accent).Bold(true)
	if a.palette.NoColor {
		c.highlight = c.highlight.Underline(true)
	}
}

func (v *viewTable) draw(screen renderSurface, r core.Rect) {
	if r.W <= 0 || r.H <= 0 || screen == nil {
		return
	}
	// Filtering changes the row count on most keystrokes. Retain spare
	// cached rows until the viewport width changes, but draw only active rows.
	if v.lastW != r.W || v.lastH < r.H || v.lastCols != v.cols || !slices.EqualFunc(v.cells, v.last, sameLayout) {
		v.lastW = r.W
		if v.lastH < r.H {
			v.lastH = r.H
		}
		v.last = append(v.last[:0], v.cells...)
		v.lastCols = v.cols
		v.render(r.W, r.H)
	}
	// All cells in a row share the selection background. Fill it in one
	// operation, including gaps between columns and reverse-video padding.
	for y := 0; y < r.H; y++ {
		screen.FillArea(r.X, r.Y+y, r.W, 1, ' ', v.cells[y*v.cols].style)
	}
	for _, g := range v.glyphs {
		c := &v.cells[g.cell]
		st := c.style
		if len(c.matches) > 0 {
			pos, _ := slices.BinarySearch(c.matches, g.start)
			if pos < len(c.matches) && c.matches[pos] < g.end {
				st = c.highlight
			}
		}
		screen.Put(r.X+g.x, r.Y+g.y, g.text, st)
	}
}

func (v *viewTable) render(w, h int) {
	v.rowCount = h
	v.glyphs = v.glyphs[:0]
	if v.cols <= 0 || h <= 0 || w <= 0 {
		return
	}
	if cap(v.colWidths) < v.cols {
		v.colWidths = make([]int, v.cols)
		v.colExpand = make([]int, v.cols)
		v.colX = make([]int, v.cols)
	} else {
		v.colWidths = v.colWidths[:v.cols]
		v.colExpand = v.colExpand[:v.cols]
		v.colX = v.colX[:v.cols]
		clear(v.colWidths)
		clear(v.colExpand)
	}

	// Measure max display width and expansion weight per column.
	for i, c := range v.cells {
		col := i % v.cols
		text := c.text
		if strings.IndexFunc(text, unicode.IsControl) >= 0 {
			text = sanitizeSingleLinePaste(text)
		}
		if c.align == alignRight && text != "" {
			text = " " + text
		}
		if cw := displayWidth(text); cw > v.colWidths[col] {
			v.colWidths[col] = cw
		}
		if c.expand > v.colExpand[col] {
			v.colExpand[col] = c.expand
		}
	}

	// cview.Table separates adjacent columns with a 1-cell gap.
	const sep = 1
	totalW := max(0, v.cols-1) * sep
	totalExp := 0
	for col := 0; col < v.cols; col++ {
		totalW += v.colWidths[col]
		totalExp += v.colExpand[col]
	}

	// Distribute leftover width proportionally across expanding columns.
	if rem := w - totalW; rem > 0 && totalExp > 0 {
		used := 0
		lastExpCol := -1
		for col := 0; col < v.cols; col++ {
			if v.colExpand[col] <= 0 {
				continue
			}
			share := rem * v.colExpand[col] / totalExp
			v.colWidths[col] += share
			used += share
			lastExpCol = col
		}
		if leftover := rem - used; leftover > 0 && lastExpCol >= 0 {
			v.colWidths[lastExpCol] += leftover
		}
	} else if totalW > w {
		// Shrink expanding columns first, then clamp rightmost overflow cleanly.
		excess := totalW - w
		for col := v.cols - 1; col >= 0 && excess > 0; col-- {
			if v.colExpand[col] > 0 && v.colWidths[col] > 0 {
				cut := min(excess, v.colWidths[col])
				v.colWidths[col] -= cut
				excess -= cut
			}
		}
	}

	xPos := 0
	for col := 0; col < v.cols; col++ {
		v.colX[col] = xPos
		xPos += v.colWidths[col] + sep
	}

	for i, c := range v.cells {
		row, col := i/v.cols, i%v.cols
		if row >= h {
			break
		}
		colStart := v.colX[col]
		if colStart >= w {
			continue
		}
		colW := min(v.colWidths[col], w-colStart)
		if colW <= 0 {
			continue
		}
		text := c.text
		if strings.IndexFunc(text, unicode.IsControl) >= 0 {
			text = sanitizeSingleLinePaste(text)
		}
		if c.align == alignRight && text != "" {
			text = " " + text
		}
		if text == "" {
			continue
		}
		colEnd := colStart + colW
		x := colStart
		if c.align == alignRight {
			if tw := displayWidth(text); tw < colW {
				x = colEnd - tw
			}
		}
		// Fast path for printable ASCII avoids uniseg grapheme iterator allocations.
		if isPrintableASCII(text) {
			for j := 0; j < len(text) && x < colEnd; j++ {
				if text[j] != ' ' {
					v.glyphs = append(v.glyphs, tableGlyph{x, row, i, j, j + 1, text[j : j+1]})
				}
				x++
			}
			continue
		}
		offset := 0
		g := uniseg.NewGraphemes(text)
		for g.Next() && x < colEnd {
			str := g.Str()
			gw := max(1, g.Width())
			if x+gw > colEnd {
				break
			}
			next := offset + utf8.RuneCountInString(str)
			if str != " " {
				v.glyphs = append(v.glyphs, tableGlyph{x, row, i, offset, next, str})
			}
			offset = next
			x += gw
		}
	}
}

type settingText struct{ id, label, detail, badge, source string }

type viewSettings struct {
	viewTable
	source []settingText
	width  int
	ascii  bool
}

func (v *viewSettings) layout(a *App, rows []configItem, width int) {
	if v.width == width && v.ascii == a.ascii && len(rows) == len(v.source) {
		same := true
		for i, it := range rows {
			if v.source[i] != (settingText{it.id, it.label, it.detail, it.badge, it.sourceTag}) {
				same = false
				break
			}
		}
		if same {
			return
		}
	}
	v.width, v.ascii = width, a.ascii
	v.source = v.source[:0]
	// Cap the value column at half the row and reserve a two-cell gap before it.
	values := 0
	for _, it := range rows {
		values = max(values, displayWidth(it.sourceTag)+1+displayWidth(it.badge))
	}
	values = min(values, width/2, max(0, width-7))
	label := max(1, width-values-6)
	detail := 0
	if label >= 36 {
		detail = label / 2
		label -= detail + 1
	}
	t := &v.viewTable
	cols := 3
	if detail > 0 {
		cols++
	}
	t.begin(cols)
	for _, it := range rows {
		v.source = append(v.source, settingText{it.id, it.label, it.detail, it.badge, it.sourceTag})
		st := tcell.StyleDefault
		t.add("  ", st, alignLeft, 0)
		name := a.cleanASCII(it.label)
		if detail > 0 {
			t.add(a.fit(name, label), st, alignLeft, 1)
			t.add(a.fit(a.cleanASCII(it.detail), detail), st, alignLeft, 1)
		} else {
			// Keep the root navigation compact when there is no detail column.
			rootItem := strings.HasPrefix(it.id, "page.") || it.id == "action.reload"
			if !rootItem && it.detail != "" && label-displayWidth(name) >= 7 {
				name += a.dotSep() + a.cleanASCII(it.detail)
			}
			t.add(a.fit(name, label), st, alignLeft, 1)
		}
		val := it.badge
		if it.sourceTag != "" && displayWidth(it.sourceTag+" "+val) <= values {
			val = strings.TrimSpace(it.sourceTag + " " + val)
		}
		t.add(a.fit(a.cleanASCII(val), values), st, alignRight, 0)
	}
}

func (a *App) drawSettingsTable(v *configPaneView, rows []configItem, selected int) {
	r := v.listRect
	r.H = len(rows)
	v.table.layout(a, rows, r.W)
	t := &v.table.viewTable
	for i, it := range rows {
		st := a.styles.Base
		color := a.palette.Accent
		if i == selected {
			st = a.styles.Selection.Bold(true)
		} else if it.modified {
			color = a.palette.Info
		}
		cells := t.cells[i*t.cols : (i+1)*t.cols]
		cells[0].style = st.Foreground(color)
		cells[1].style = st
		if t.cols == 4 {
			cells[2].style = st.Foreground(a.palette.Muted)
		}
		badge := st.Foreground(a.palette.Muted)
		switch it.badgeStyle {
		case "accent":
			badge = st.Foreground(a.palette.Accent).Bold(true)
		case "success":
			badge = st.Foreground(a.palette.Success).Bold(true)
		case "warning":
			badge = st.Foreground(a.palette.Warning).Bold(true)
		}
		cells[t.cols-1].style = badge
	}
	t.draw(a.screen, r)
	if r.W < 2 || a.screen == nil {
		return
	}
	for i, it := range rows {
		mark := "•"
		if a.ascii {
			mark = "*"
		}
		if i == selected {
			mark = a.caretRight()
		} else if !it.modified {
			continue
		}
		a.screen.Put(r.X+1, r.Y+i, mark, t.cells[i*t.cols].style)
	}
}

func (a *App) taskStatusStyle(st tcell.Style, status string) tcell.Style {
	if a.palette.NoColor {
		return st.Bold(true)
	}
	switch status {
	case "succeeded", "done":
		return st.Foreground(a.palette.Success)
	case "pending", "blocked", "waiting":
		return st.Foreground(a.palette.Warning)
	case "failed", "cancelled":
		return st.Foreground(a.palette.Danger)
	default:
		return st.Foreground(a.palette.Accent)
	}
}

func (a *App) drawTaskTable(m *Modal) {
	r := m.itemRect
	if r.W <= 0 || r.H <= 0 {
		return
	}
	// Use the spacer below the filter as a header, outside the clickable rows.
	r.Y--
	r.H++
	t := m.taskTable
	agent, timeCol := r.W >= 48, r.W >= 68
	statusW := min(11, r.W/3)
	titleW := max(1, r.W-statusW-1)
	cols := 2
	if agent {
		cols++
		titleW -= 15
	}
	if timeCol {
		cols++
		titleW -= 13
	}
	t.begin(cols)
	header := a.styles.Raised.Foreground(a.palette.Muted).Bold(true)
	t.add("Task", header, alignLeft, 1)
	if agent {
		t.add("Agent", header, alignLeft, 0)
	}
	t.add("Status", header, alignLeft, 0)
	if timeCol {
		t.add("Time", header, alignRight, 0)
	}
	items := m.Visible[m.firstItem : m.firstItem+m.itemRect.H]
	for row, it := range items {
		st := a.styles.Raised
		if m.firstItem+row == m.Selected {
			st = a.styles.Selection.Bold(true)
		}
		if it.Value == "" {
			st = st.Bold(true)
		}
		label := it.Label
		if it.task.reason != "" {
			label += a.dotSep() + it.task.reason
		}
		t.add(a.fit(a.cleanASCII(label), titleW), st, alignLeft, 1)
		a.highlightLabel(t, m, row)
		if agent {
			t.add(a.fit(a.cleanASCII(it.task.agent), 14), st.Foreground(a.palette.Muted), alignLeft, 0)
		}
		t.add(a.fit(it.Badge, statusW), a.taskStatusStyle(st, it.Badge), alignLeft, 0)
		if timeCol {
			t.add(a.fit(it.task.elapsed, 11), st, alignRight, 0)
		}
	}
	t.draw(a.screen, r)
}
