package render

import (
	"slices"
	"strings"

	"github.com/gdamore/tcell/v3"
)

// Surface is the minimal cell-addressable rendering target used by Canvas.
// Both tcell.Screen (via ScreenSurface or directly) and BufferSurface implement it.
type Surface interface {
	Size() (int, int)
	SetContent(x, y int, mainc rune, combc []rune, st tcell.Style)
}

// ReadableSurface is an optional extension of Surface supporting cell inspection
// (used by shell-level text selection, highlight overlays, and testing).
type ReadableSurface interface {
	CellAt(x, y int) (Cell, bool)
}

// ScreenSurface adapts a tcell.Screen to Surface with nil safety and
// per-frame wide-character boundary repair.
type ScreenSurface struct {
	screen tcell.Screen
	w      int
	h      int
	runes  []rune
	combs  [][]rune
	widths []uint8
	styles []tcell.Style
}

// NewScreenSurface wraps a tcell.Screen as a Surface.
func NewScreenSurface(scr tcell.Screen) *ScreenSurface {
	s := &ScreenSurface{screen: scr}
	if scr != nil {
		s.ensureTracking()
	}
	return s
}

func (s *ScreenSurface) ensureTracking() (int, int) {
	w, h := s.screen.Size()
	if w <= 0 || h <= 0 {
		s.w, s.h = 0, 0
		s.runes = nil
		s.combs = nil
		s.widths = nil
		s.styles = nil
		return 0, 0
	}
	if s.w != w || s.h != h || len(s.widths) != w*h {
		s.w, s.h = w, h
		s.runes = make([]rune, w*h)
		s.combs = make([][]rune, w*h)
		s.widths = make([]uint8, w*h)
		s.styles = make([]tcell.Style, w*h)
	}
	return w, h
}

// CellAt returns the last drawn cell tracked by ScreenSurface at (x, y).
func (s *ScreenSurface) CellAt(x, y int) (Cell, bool) {
	if s == nil || x < 0 || y < 0 || x >= s.w || y >= s.h {
		return Cell{}, false
	}
	idx := y*s.w + x
	if idx < 0 || idx >= len(s.widths) {
		return Cell{}, false
	}
	w := int(s.widths[idx])
	if w == 3 {
		w = 0
	} else if w == 0 {
		w = 1
	}
	r := s.runes[idx]
	if r == 0 && w > 0 {
		r = ' '
	}
	var comb []rune
	if idx < len(s.combs) && len(s.combs[idx]) > 0 {
		comb = slices.Clone(s.combs[idx])
	}
	return Cell{Main: r, Comb: comb, Style: s.styles[idx], Width: w}, true
}

// Size returns the underlying screen's width and height.
func (s *ScreenSurface) Size() (int, int) {
	if s == nil || s.screen == nil {
		return 0, 0
	}
	return s.screen.Size()
}

// SetContent forwards cell content writes to the underlying tcell.Screen,
// repairing adjacent wide-character cells that would otherwise overwrite
// column x when tcell draws a width-2 glyph starting at x-1.
func (s *ScreenSurface) SetContent(x, y int, mainc rune, combc []rune, st tcell.Style) {
	if s == nil || s.screen == nil {
		return
	}
	w, h := s.ensureTracking()
	if x < 0 || y < 0 || x >= w || y >= h {
		return
	}
	if mainc == 0 {
		mainc = ' '
		combc = nil
	}
	gw := uint8(1)
	if len(combc) > 0 || mainc < 0x20 || mainc > 0x7e {
		var sb strings.Builder
		sb.WriteRune(mainc)
		for _, r := range combc {
			sb.WriteRune(r)
		}
		if w2 := GraphemeWidth(sb.String()); w2 > 1 {
			gw = 2
		}
	}

	idx := y*w + x
	// If (x, y) is the trailing continuation half of a wide glyph at (x-1, y),
	// clear the leading cell so tcell does not draw the wide glyph over column x.
	if s.widths[idx] == 3 && x > 0 {
		prevSt := s.styles[idx-1]
		s.runes[idx-1] = ' '
		s.combs[idx-1] = nil
		s.widths[idx-1] = 1
		s.screen.SetContent(x-1, y, ' ', nil, prevSt)
	} else if s.widths[idx] == 2 && x+1 < w {
		nextSt := s.styles[idx+1]
		s.runes[idx+1] = ' '
		s.combs[idx+1] = nil
		s.widths[idx+1] = 1
		s.screen.SetContent(x+1, y, ' ', nil, nextSt)
	}

	var combCopy []rune
	if len(combc) > 0 {
		combCopy = slices.Clone(combc)
	}
	if gw == 2 {
		if x+1 >= w {
			s.runes[idx] = ' '
			s.combs[idx] = nil
			s.widths[idx] = 1
			s.styles[idx] = st
			s.screen.SetContent(x, y, ' ', nil, st)
			return
		}
		if s.widths[idx+1] == 2 && x+2 < w {
			afterSt := s.styles[idx+2]
			s.runes[idx+2] = ' '
			s.combs[idx+2] = nil
			s.widths[idx+2] = 1
			s.screen.SetContent(x+2, y, ' ', nil, afterSt)
		}
		s.runes[idx] = mainc
		s.combs[idx] = combCopy
		s.widths[idx] = 2
		s.styles[idx] = st
		s.runes[idx+1] = 0
		s.combs[idx+1] = nil
		s.widths[idx+1] = 3 // marker for trailing continuation cell
		s.styles[idx+1] = st
	} else {
		s.runes[idx] = mainc
		s.combs[idx] = combCopy
		s.widths[idx] = 1
		s.styles[idx] = st
	}
	s.screen.SetContent(x, y, mainc, combc, st)
}

// Cell captures one logical terminal cell inside BufferSurface.
type Cell struct {
	Main  rune
	Comb  []rune
	Style tcell.Style
	// Width is 1 for normal cells, 2 for the leading cell of a wide glyph,
	// and 0 for the trailing continuation cell of a wide glyph.
	Width int
}

// BufferSurface is an in-memory deterministic Surface for headless rendering
// and golden snapshot unit tests.
type BufferSurface struct {
	w     int
	h     int
	cells []Cell
}

// NewBufferSurface allocates a w x h BufferSurface filled with default spaces.
func NewBufferSurface(w, h int) *BufferSurface {
	b := &BufferSurface{}
	b.Resize(w, h)
	return b
}

// Size returns the buffer dimensions.
func (b *BufferSurface) Size() (int, int) {
	if b == nil {
		return 0, 0
	}
	return b.w, b.h
}

// Resize resets the buffer to w x h cleared cells.
func (b *BufferSurface) Resize(w, h int) {
	if b == nil {
		return
	}
	if w < 0 {
		w = 0
	}
	if h < 0 {
		h = 0
	}
	b.w = w
	b.h = h
	total := w * h
	if total == 0 {
		b.cells = nil
		return
	}
	b.cells = make([]Cell, total)
	b.Clear(tcell.StyleDefault)
}

// Clear fills every cell in the buffer with a space using st.
func (b *BufferSurface) Clear(st tcell.Style) {
	if b == nil {
		return
	}
	blank := Cell{Main: ' ', Style: st, Width: 1}
	for i := range b.cells {
		b.cells[i] = blank
	}
}

// ResetSize ensures the buffer is w x h and clears all cells to st,
// reusing the underlying cell slice when capacity allows.
func (b *BufferSurface) ResetSize(w, h int, st tcell.Style) {
	if b == nil {
		return
	}
	if w < 0 {
		w = 0
	}
	if h < 0 {
		h = 0
	}
	total := w * h
	if b.w == w && b.h == h && len(b.cells) == total {
		b.Clear(st)
		return
	}
	b.w = w
	b.h = h
	if total == 0 {
		b.cells = nil
		return
	}
	if cap(b.cells) >= total {
		b.cells = b.cells[:total]
	} else {
		b.cells = make([]Cell, total)
	}
	b.Clear(st)
}

// RawCellAt returns the cell at (x, y) without cloning Comb.
// Callers must not mutate the returned Comb slice.
func (b *BufferSurface) RawCellAt(x, y int) (Cell, bool) {
	if b == nil || x < 0 || y < 0 || x >= b.w || y >= b.h {
		return Cell{}, false
	}
	return b.cells[y*b.w+x], true
}

// CellsEqual reports whether two BufferSurface cells have identical rune,
// combining marks, display width, and tcell style.
func CellsEqual(a, b Cell) bool {
	return a.Main == b.Main &&
		a.Width == b.Width &&
		a.Style == b.Style &&
		slices.Equal(a.Comb, b.Comb)
}

// SetContent writes a grapheme cluster at (x, y), maintaining wide-cell invariants.
func (b *BufferSurface) SetContent(x, y int, mainc rune, combc []rune, st tcell.Style) {
	if b == nil || x < 0 || y < 0 || x >= b.w || y >= b.h {
		return
	}
	if mainc == 0 {
		mainc = ' '
		combc = nil
	}

	gw := 1
	if len(combc) == 0 && mainc >= 0x20 && mainc <= 0x7e {
		gw = 1
	} else {
		var sb strings.Builder
		sb.WriteRune(mainc)
		for _, r := range combc {
			sb.WriteRune(r)
		}
		gw = GraphemeWidth(sb.String())
		if gw <= 0 {
			gw = 1
		} else if gw > 2 {
			gw = 2
		}
	}

	idx := y*b.w + x
	// Repair any previously written wide glyph whose right or left half is overwritten.
	if b.cells[idx].Width == 0 && x > 0 {
		prev := b.cells[idx-1]
		b.cells[idx-1] = Cell{Main: ' ', Style: prev.Style, Width: 1}
	} else if b.cells[idx].Width == 2 && x+1 < b.w {
		next := b.cells[idx+1]
		b.cells[idx+1] = Cell{Main: ' ', Style: next.Style, Width: 1}
	}

	// Wide glyph at the last column cannot fit; replace with single-width space.
	if gw == 2 && x+1 >= b.w {
		b.cells[idx] = Cell{Main: ' ', Style: st, Width: 1}
		return
	}

	var combCopy []rune
	if len(combc) > 0 {
		combCopy = slices.Clone(combc)
	}
	b.cells[idx] = Cell{
		Main:  mainc,
		Comb:  combCopy,
		Style: st,
		Width: gw,
	}

	if gw == 2 {
		// If the cell we are turning into a continuation held the start of another
		// wide glyph, clear that glyph's trailing continuation cell as well.
		if b.cells[idx+1].Width == 2 && x+2 < b.w {
			after := b.cells[idx+2]
			b.cells[idx+2] = Cell{Main: ' ', Style: after.Style, Width: 1}
		}
		b.cells[idx+1] = Cell{Main: 0, Style: st, Width: 0}
	}
}

// CellAt returns the cell at (x, y) and whether (x, y) is in bounds.
func (b *BufferSurface) CellAt(x, y int) (Cell, bool) {
	if b == nil || x < 0 || y < 0 || x >= b.w || y >= b.h {
		return Cell{}, false
	}
	c := b.cells[y*b.w+x]
	if len(c.Comb) > 0 {
		c.Comb = slices.Clone(c.Comb)
	}
	return c, true
}

// RawRowText returns the exact rendered characters of row y without trimming trailing spaces.
func (b *BufferSurface) RawRowText(y int) string {
	if b == nil || y < 0 || y >= b.h || b.w <= 0 {
		return ""
	}
	var sb strings.Builder
	sb.Grow(b.w)
	off := y * b.w
	for x := 0; x < b.w; x++ {
		c := b.cells[off+x]
		if c.Width == 0 {
			continue
		}
		if c.Main == 0 {
			sb.WriteByte(' ')
		} else {
			sb.WriteRune(c.Main)
		}
		for _, r := range c.Comb {
			sb.WriteRune(r)
		}
	}
	return sb.String()
}

// RowText returns the rendered text of row y with trailing ASCII spaces trimmed.
func (b *BufferSurface) RowText(y int) string {
	return strings.TrimRight(b.RawRowText(y), " ")
}

// String returns the multi-line snapshot of the entire buffer (rows joined by "\n",
// each row right-trimmed of trailing spaces).
func (b *BufferSurface) String() string {
	if b == nil || b.h <= 0 {
		return ""
	}
	var sb strings.Builder
	for y := 0; y < b.h; y++ {
		if y > 0 {
			sb.WriteByte('\n')
		}
		sb.WriteString(b.RowText(y))
	}
	return sb.String()
}
