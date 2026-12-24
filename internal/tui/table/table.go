package table

import (
	"slices"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/gdamore/tcell/v3"
	"github.com/rivo/uniseg"
)

// Align controls horizontal cell alignment inside a column.
type Align uint8

const (
	AlignLeft Align = iota
	AlignCenter
	AlignRight
)

// Rect specifies a viewport rectangle in terminal cell coordinates.
type Rect struct {
	X, Y, W, H int
}

// Surface is the minimal rendering target required by Grid.
type Surface interface {
	FillArea(x, y, w, h int, r rune, style tcell.Style)
	Put(x, y int, s string, style tcell.Style)
}

// Cell describes one table cell's text, style, alignment, expansion weight, and
// optional fuzzy-match highlight rune indices.
type Cell struct {
	Text      string
	Style     tcell.Style
	Align     Align
	Expand    int
	Matches   []int
	Highlight tcell.Style
}

type glyph struct {
	x, y, cell int
	start, end int
	text       string
}

// Grid computes proportional column widths and caches laid-out glyphs so
// selection/theme updates do not re-measure or re-lay out unchanged text.
type Grid struct {
	Cells     []Cell
	Cols      int
	RowCount  int
	last      []Cell
	lastCols  int
	lastW     int
	lastH     int
	glyphs    []glyph
	colWidths []int
	colExpand []int
	colX      []int
}

func sameLayout(a, b Cell) bool {
	return a.Text == b.Text && a.Align == b.Align && a.Expand == b.Expand
}

// Begin resets the grid for a new frame with cols columns.
func (v *Grid) Begin(cols int) {
	v.Cols = cols
	v.Cells = v.Cells[:0]
}

// Add appends a cell to the grid.
func (v *Grid) Add(text string, st tcell.Style, align Align, expand int) {
	v.Cells = append(v.Cells, Cell{Text: text, Style: st, Align: align, Expand: expand})
}

// Draw renders the laid-out table inside r on screen, reusing cached glyph
// positions when text/alignment/expand/width are unchanged.
func (v *Grid) Draw(screen Surface, r Rect) {
	if r.W <= 0 || r.H <= 0 || screen == nil || v.Cols <= 0 || len(v.Cells) == 0 {
		v.RowCount = 0
		return
	}
	rows := min(r.H, len(v.Cells)/v.Cols)
	if rows <= 0 {
		v.RowCount = 0
		return
	}
	if v.lastW != r.W || v.lastH < rows || v.lastCols != v.Cols || !slices.EqualFunc(v.Cells, v.last, sameLayout) {
		v.lastW = r.W
		if v.lastH < rows {
			v.lastH = rows
		}
		v.last = append(v.last[:0], v.Cells...)
		v.lastCols = v.Cols
		v.render(r.W, rows)
	}
	v.RowCount = rows
	for y := 0; y < rows; y++ {
		screen.FillArea(r.X, r.Y+y, r.W, 1, ' ', v.Cells[y*v.Cols].Style)
	}
	for _, g := range v.glyphs {
		if g.y >= rows || g.cell >= len(v.Cells) {
			continue
		}
		c := &v.Cells[g.cell]
		st := c.Style
		if len(c.Matches) > 0 {
			pos, _ := slices.BinarySearch(c.Matches, g.start)
			if pos < len(c.Matches) && c.Matches[pos] < g.end {
				st = c.Highlight
			}
		}
		screen.Put(r.X+g.x, r.Y+g.y, g.text, st)
	}
}

func (v *Grid) render(w, h int) {
	v.RowCount = h
	v.glyphs = v.glyphs[:0]
	if v.Cols <= 0 || h <= 0 || w <= 0 {
		return
	}
	if cap(v.colWidths) < v.Cols {
		v.colWidths = make([]int, v.Cols)
		v.colExpand = make([]int, v.Cols)
		v.colX = make([]int, v.Cols)
	} else {
		v.colWidths = v.colWidths[:v.Cols]
		v.colExpand = v.colExpand[:v.Cols]
		v.colX = v.colX[:v.Cols]
		clear(v.colWidths)
		clear(v.colExpand)
	}

	for i, c := range v.Cells {
		col := i % v.Cols
		text := c.Text
		if strings.IndexFunc(text, unicode.IsControl) >= 0 {
			text = sanitizeSingleLine(text)
		}
		if c.Align == AlignRight && text != "" {
			text = " " + text
		}
		if cw := displayWidth(text); cw > v.colWidths[col] {
			v.colWidths[col] = cw
		}
		if c.Expand > v.colExpand[col] {
			v.colExpand[col] = c.Expand
		}
	}

	const sep = 1
	totalW := max(0, v.Cols-1) * sep
	totalExp := 0
	for col := 0; col < v.Cols; col++ {
		totalW += v.colWidths[col]
		totalExp += v.colExpand[col]
	}

	if rem := w - totalW; rem > 0 && totalExp > 0 {
		used := 0
		lastExpCol := -1
		for col := 0; col < v.Cols; col++ {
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
		excess := totalW - w
		for col := v.Cols - 1; col >= 0 && excess > 0; col-- {
			if v.colExpand[col] > 0 && v.colWidths[col] > 0 {
				cut := min(excess, v.colWidths[col])
				v.colWidths[col] -= cut
				excess -= cut
			}
		}
	}

	xPos := 0
	for col := 0; col < v.Cols; col++ {
		v.colX[col] = xPos
		xPos += v.colWidths[col] + sep
	}

	for i, c := range v.Cells {
		row, col := i/v.Cols, i%v.Cols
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
		text := c.Text
		if strings.IndexFunc(text, unicode.IsControl) >= 0 {
			text = sanitizeSingleLine(text)
		}
		if c.Align == AlignRight && text != "" {
			text = " " + text
		}
		if text == "" {
			continue
		}
		colEnd := colStart + colW
		x := colStart
		if c.Align == AlignRight {
			if tw := displayWidth(text); tw < colW {
				x = colEnd - tw
			}
		} else if c.Align == AlignCenter {
			if tw := displayWidth(text); tw < colW {
				x = colStart + (colW-tw)/2
			}
		}
		if isPrintableASCII(text) {
			for j := 0; j < len(text) && x < colEnd; j++ {
				if text[j] != ' ' {
					v.glyphs = append(v.glyphs, glyph{x, row, i, j, j + 1, text[j : j+1]})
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
				v.glyphs = append(v.glyphs, glyph{x, row, i, offset, next, str})
			}
			offset = next
			x += gw
		}
	}
}

func isPrintableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

func displayWidth(s string) int {
	if isPrintableASCII(s) {
		return len(s)
	}
	return uniseg.StringWidth(s)
}

func sanitizeSingleLine(s string) string {
	if strings.ContainsRune(s, '\r') {
		s = strings.ReplaceAll(s, "\r\n", "\n")
		s = strings.ReplaceAll(s, "\r", "\n")
	}
	var b strings.Builder
	b.Grow(len(s))
	for _, r := range s {
		if r == '\n' || r == '\t' {
			b.WriteByte(' ')
			continue
		}
		if unicode.IsControl(r) {
			continue
		}
		b.WriteRune(r)
	}
	return b.String()
}
