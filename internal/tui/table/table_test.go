package table

import (
	"testing"

	"github.com/gdamore/tcell/v3"
)

type memSurface struct {
	w, h  int
	cells map[[2]int]string
}

func newMemSurface(w, h int) *memSurface {
	return &memSurface{w: w, h: h, cells: map[[2]int]string{}}
}

func (m *memSurface) FillArea(x, y, w, h int, r rune, _ tcell.Style) {
	for yy := y; yy < y+h; yy++ {
		for xx := x; xx < x+w; xx++ {
			m.cells[[2]int{xx, yy}] = string(r)
		}
	}
}

func (m *memSurface) Put(x, y int, s string, _ tcell.Style) {
	m.cells[[2]int{x, y}] = s
}

func TestGridEdgeCasesAndViewportClipping(t *testing.T) {
	surf := newMemSurface(20, 5)
	var g Grid

	// Empty / zero-cols must not panic.
	g.Draw(surf, Rect{0, 0, 10, 3})
	if g.RowCount != 0 {
		t.Fatalf("empty RowCount = %d, want 0", g.RowCount)
	}

	g.Begin(2)
	g.Add("row0", tcell.StyleDefault, AlignLeft, 1)
	g.Add("r0", tcell.StyleDefault, AlignRight, 0)
	g.Add("row1", tcell.StyleDefault, AlignLeft, 1)
	g.Add("r1", tcell.StyleDefault, AlignRight, 0)
	g.Add("row2", tcell.StyleDefault, AlignLeft, 1)
	g.Add("r2", tcell.StyleDefault, AlignRight, 0)

	g.Draw(surf, Rect{0, 0, 12, 3})
	if g.RowCount != 3 {
		t.Fatalf("RowCount = %d, want 3", g.RowCount)
	}

	// Shrink viewport height to 1; row 1/2 glyphs must not be drawn.
	shrunk := newMemSurface(20, 5)
	g.Draw(shrunk, Rect{0, 0, 12, 1})
	if g.RowCount != 1 {
		t.Fatalf("shrunk RowCount = %d, want 1", g.RowCount)
	}
	for pos := range shrunk.cells {
		if pos[1] >= 1 {
			t.Fatalf("drew outside shrunk viewport at %v", pos)
		}
	}

	// Short cell count (< cols) must not panic.
	g.Begin(3)
	g.Add("only", tcell.StyleDefault, AlignLeft, 1)
	g.Draw(newMemSurface(10, 2), Rect{0, 0, 10, 2})
	if g.RowCount != 0 {
		t.Fatalf("incomplete row RowCount = %d, want 0", g.RowCount)
	}
}

func TestGridAlignCenterAndSanitizeCRLF(t *testing.T) {
	var g Grid
	g.Begin(1)
	g.Add("hi", tcell.StyleDefault, AlignCenter, 1)
	surf := newMemSurface(10, 1)
	g.Draw(surf, Rect{0, 0, 6, 1})
	if surf.cells[[2]int{2, 0}] != "h" || surf.cells[[2]int{3, 0}] != "i" {
		t.Fatalf("AlignCenter placed glyphs wrong: %+v", surf.cells)
	}
	if got := sanitizeSingleLine("a\r\nb\tc"); got != "a b c" {
		t.Fatalf("sanitizeSingleLine = %q, want %q", got, "a b c")
	}
}
