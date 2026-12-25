package kit

import (
	"fmt"
	"strings"
	"testing"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func TestVirtualListFixedHeightOViewportAndNavigation(t *testing.T) {
	th := theme.DarkTheme()
	vl := NewVirtualList("items")
	vl.SetCount(100_000)

	buf := render.NewBufferSurface(30, 8)
	c := render.NewCanvas(buf)
	hm := render.NewHitMap()
	rect := layout.Rect{X: 0, Y: 0, W: 30, H: 8}

	drawCount := 0
	renderItem := func(rc *render.Canvas, r layout.Rect, idx int, sel bool) {
		drawCount++
		st := th.BaseStyle()
		if sel {
			st = th.SelectionStyle()
		}
		rc.Fill(r, ' ', st)
		rc.DrawTextEllipsis(r.X, r.Y, r.W, fmt.Sprintf("item-%06d", idx), st)
	}

	vl.Render(c, hm, rect, th, renderItem)
	if drawCount != 8 || vl.LastRenderedCount() != 8 {
		t.Fatalf("expected O(viewport)=8 draws, got drawCount=%d LastRenderedCount=%d", drawCount, vl.LastRenderedCount())
	}
	first, last := vl.VisibleRange()
	if first != 0 || last != 7 {
		t.Fatalf("VisibleRange = (%d, %d), want (0, 7)", first, last)
	}
	if !strings.HasPrefix(buf.RowText(0), "item-000000") {
		t.Fatalf("row 0 = %q", buf.RowText(0))
	}
	// Scrollbar rendered on rightmost column (x=29)
	sbCell, _ := buf.CellAt(29, 0)
	if sbCell.Main != '┃' && sbCell.Main != '│' {
		t.Fatalf("expected scrollbar glyph at x=29, got %+v", sbCell)
	}

	// PageDown, Bottom, Top, EnsureVisible
	vl.PageDown()
	if vl.Selection != 8 || vl.ScrollOffset != 8 {
		t.Fatalf("after PageDown: sel=%d off=%d", vl.Selection, vl.ScrollOffset)
	}
	vl.Bottom()
	if vl.Selection != 99_999 || vl.ScrollOffset != 100_000-8 {
		t.Fatalf("after Bottom: sel=%d off=%d", vl.Selection, vl.ScrollOffset)
	}
	drawCount = 0
	buf.Clear(tcell.StyleDefault)
	hm.Clear()
	vl.Render(c, hm, rect, th, renderItem)
	if drawCount != 8 {
		t.Fatalf("expected 8 draws at bottom, got %d", drawCount)
	}
	if !strings.HasPrefix(buf.RowText(7), "item-099999") {
		t.Fatalf("bottom row 7 = %q", buf.RowText(7))
	}

	// PageUp from bottom
	vl.PageUp()
	if vl.Selection >= 99_999 {
		t.Fatalf("expected selection to move up on PageUp, got %d", vl.Selection)
	}

	// Top
	vl.Top()
	if vl.Selection != 0 || vl.ScrollOffset != 0 {
		t.Fatalf("after Top: sel=%d off=%d", vl.Selection, vl.ScrollOffset)
	}

	// Select far item ensures visibility
	vl.Select(500)
	if vl.ScrollOffset != 500-7 {
		t.Fatalf("EnsureVisible after Select(500): off=%d, want %d", vl.ScrollOffset, 500-7)
	}
}

func TestVirtualListVariableHeightClipAndIncrementalTail(t *testing.T) {
	th := theme.DarkTheme()
	heights := []int{1, 3, 2, 4, 2}
	measureCalls := make([]int, len(heights))

	vl := NewVirtualList("varlist")
	vl.FollowBottom = true
	vl.Measure = func(i int) int {
		measureCalls[i]++
		return heights[i]
	}
	vl.SetCount(len(heights))

	buf := render.NewBufferSurface(24, 5)
	c := render.NewCanvas(buf)
	hm := render.NewHitMap()
	rect := layout.Rect{X: 0, Y: 0, W: 24, H: 5}

	renderItem := func(rc *render.Canvas, r layout.Rect, idx int, sel bool) {
		for line := 0; line < r.H; line++ {
			rc.DrawText(r.X, r.Y+line, r.W, fmt.Sprintf("i%d-l%d", idx, line), th.BaseStyle())
		}
	}

	// Scroll to row 2 -> item 1 (top=1, h=3) is partially clipped at top (row 0 shows l1, row 1 shows l2).
	vl.ScrollOffset = 2
	vl.Render(c, hm, rect, th, renderItem)
	if !strings.HasPrefix(buf.RowText(0), "i1-l1") || !strings.HasPrefix(buf.RowText(1), "i1-l2") || !strings.HasPrefix(buf.RowText(2), "i2-l0") {
		t.Fatalf("unexpected variable-height clipped rows:\n%s", buf.String())
	}

	// Pin to bottom, then grow only tail item via InvalidateFrom(4).
	vl.Bottom()
	before0 := measureCalls[0]
	heights[4] = 5
	vl.InvalidateFrom(4)
	if measureCalls[0] != before0 {
		t.Fatalf("InvalidateFrom(4) re-measured item 0 (%d -> %d)", before0, measureCalls[0])
	}
	if !vl.AtBottom() {
		t.Fatalf("FollowBottom should keep list pinned at bottom (off=%d total=%d)", vl.ScrollOffset, vl.TotalHeight())
	}
}

func TestVirtualListMouseClickWheelAndScrollbar(t *testing.T) {
	th := theme.DarkTheme()
	vl := NewVirtualList("clicks")
	vl.SetCount(40)

	buf := render.NewBufferSurface(20, 6)
	c := render.NewCanvas(buf)
	hm := render.NewHitMap()
	rect := layout.Rect{X: 2, Y: 1, W: 16, H: 5}

	vl.Render(c, hm, rect, th, func(rc *render.Canvas, r layout.Rect, idx int, sel bool) {
		rc.DrawText(r.X, r.Y, r.W, fmt.Sprintf("row-%d", idx), th.BaseStyle())
	})

	// Click on visual row 3 (y = 1+3 = 4) -> selects item 3
	evClick := tcell.NewEventMouse(4, 4, tcell.ButtonPrimary, tcell.ModNone)
	handled, clicked := vl.HandleMouse(evClick, hm)
	if !handled || clicked != 3 || vl.Selection != 3 {
		t.Fatalf("click row 3: handled=%v clicked=%d sel=%d", handled, clicked, vl.Selection)
	}

	// MouseWheel down inside rect
	evWheel := tcell.NewEventMouse(4, 2, tcell.WheelDown, tcell.ModNone)
	handled, clicked = vl.HandleMouse(evWheel, hm)
	if !handled || clicked != -1 || vl.ScrollOffset != 3 {
		t.Fatalf("wheel down: handled=%v clicked=%d off=%d", handled, clicked, vl.ScrollOffset)
	}

	// Click bottom of scrollbar track (x = 2+16-1 = 17, y = 1+5-1 = 5)
	evTrack := tcell.NewEventMouse(17, 5, tcell.ButtonPrimary, tcell.ModNone)
	handled, _ = vl.HandleMouse(evTrack, hm)
	if !handled || vl.ScrollOffset != 40-5 {
		t.Fatalf("scrollbar bottom click: handled=%v off=%d, want %d", handled, vl.ScrollOffset, 35)
	}

	// Keyboard navigation with VimKeys
	vl.VimKeys = true
	vl.HandleKey(tcell.NewEventKey(tcell.KeyRune, "g", tcell.ModNone))
	if vl.Selection != 0 {
		t.Fatalf("expected vim 'g' to jump to top, got %d", vl.Selection)
	}
	vl.HandleKey(tcell.NewEventKey(tcell.KeyRune, "j", tcell.ModNone))
	if vl.Selection != 1 {
		t.Fatalf("expected vim 'j' to move to 1, got %d", vl.Selection)
	}
	vl.HandleKey(tcell.NewEventKey(tcell.KeyRune, "G", tcell.ModShift))
	if vl.Selection != 39 {
		t.Fatalf("expected vim 'G' to jump to 39, got %d", vl.Selection)
	}
}

func TestVirtualListShrinkFollowBottomNoPanicAndInvalidateFromZero(t *testing.T) {
	heights := []int{2, 2, 2, 2, 2, 2}
	vl := NewVirtualList("shrink")
	vl.FollowBottom = true
	vl.SetViewportHeight(4)
	vl.Measure = func(i int) int { return heights[i] }
	vl.SetCount(len(heights))

	// Shrink backing slice, mark heights dirty, and call SetCount — must not panic OOB.
	heights = heights[:2]
	vl.InvalidateHeights()
	vl.SetCount(len(heights))
	if vl.Count() != 2 {
		t.Fatalf("Count = %d, want 2", vl.Count())
	}

	// Growing item 0 with InvalidateFrom(0) must keep FollowBottom pinned to bottom.
	heights = []int{2}
	vl.SetCount(1)
	heights[0] = 10
	vl.InvalidateFrom(0)
	if !vl.AtBottom() {
		t.Fatalf("expected FollowBottom pinned after InvalidateFrom(0), offset=%d total=%d", vl.ScrollOffset, vl.TotalHeight())
	}

	// PageDown on an item taller than viewport must advance ScrollOffset.
	vl.ScrollOffset = 0
	vl.Selection = 0
	if !vl.PageDown() || vl.ScrollOffset == 0 {
		t.Fatalf("PageDown on tall item should advance ScrollOffset, got %d", vl.ScrollOffset)
	}
}

func TestVirtualListPageDownPageUpMonotonicAndShortLists(t *testing.T) {
	// Case 1: count=7, vpH=5, ScrollOffset=0, Selection=4 -> PageDown must advance forward to 6, not backward to 2.
	vl := NewVirtualList("p1")
	vl.SetViewportHeight(5)
	vl.SetCount(7)
	vl.ScrollOffset = 0
	vl.Selection = 4
	if !vl.PageDown() || vl.Selection != 6 {
		t.Fatalf("case 1: expected Selection=6, got %d (off=%d)", vl.Selection, vl.ScrollOffset)
	}

	// Case 2: already at last page (count=10, vpH=5, ScrollOffset=5, Selection=8) -> PageDown reaches 9, never moves up to 5.
	vl = NewVirtualList("p2")
	vl.SetViewportHeight(5)
	vl.SetCount(10)
	vl.ScrollOffset = 5
	vl.Selection = 8
	if !vl.PageDown() || vl.Selection != 9 {
		t.Fatalf("case 2: expected Selection=9, got %d (off=%d)", vl.Selection, vl.ScrollOffset)
	}

	// Case 3: short list (count=5 <= vpH=10) -> PageDown jumps to trailing item 4, PageUp returns to 0.
	vl = NewVirtualList("p3")
	vl.SetViewportHeight(10)
	vl.SetCount(5)
	vl.ScrollOffset = 0
	vl.Selection = 0
	if !vl.PageDown() || vl.Selection != 4 {
		t.Fatalf("case 3 PageDown: expected Selection=4, got %d", vl.Selection)
	}
	if !vl.PageUp() || vl.Selection != 0 {
		t.Fatalf("case 3 PageUp: expected Selection=0, got %d", vl.Selection)
	}

	// Case 4: mouse-wheel detached selection above viewport -> PageUp must not move Selection downward.
	vl = NewVirtualList("p4")
	vl.SetViewportHeight(5)
	vl.SetCount(20)
	vl.ScrollOffset = 10
	vl.Selection = 2
	if !vl.PageUp() || vl.Selection > 2 {
		t.Fatalf("case 4 PageUp: expected Selection<=2, got %d (off=%d)", vl.Selection, vl.ScrollOffset)
	}
}
