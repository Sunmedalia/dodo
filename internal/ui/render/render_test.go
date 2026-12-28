package render

import (
	"strings"
	"testing"

	"dodo/internal/core/layout"
	"github.com/charmbracelet/x/ansi"
	"github.com/gdamore/tcell/v3"
)

func TestCanvasClippingAndSub(t *testing.T) {
	buf := NewBufferSurface(12, 6)
	root := NewCanvas(buf)
	if root.Bounds() != (layout.Rect{X: 0, Y: 0, W: 12, H: 6}) {
		t.Fatalf("root bounds = %+v", root.Bounds())
	}

	// Sub-canvas clipped to middle box [2..8) x [1..4).
	sub := root.Sub(layout.Rect{X: 2, Y: 1, W: 6, H: 3})
	if sub.Width() != 6 || sub.Height() != 3 {
		t.Fatalf("sub size = %dx%d, want 6x3", sub.Width(), sub.Height())
	}

	// Fill extending outside sub clip must only affect [2..8) x [1..4).
	sub.Fill(layout.Rect{X: 0, Y: 0, W: 12, H: 6}, '.', tcell.StyleDefault)
	if got := buf.RowText(0); got != "" {
		t.Fatalf("row 0 leaked outside clip: %q", got)
	}
	if got := buf.RowText(1); got != "  ......" {
		t.Fatalf("row 1 = %q, want %q", got, "  ......")
	}
	if got := buf.RowText(4); got != "" {
		t.Fatalf("row 4 leaked outside clip: %q", got)
	}

	// DrawText starting left of clip and overflowing right of clip.
	sub.DrawText(0, 2, 12, "0123456789AB", tcell.StyleDefault)
	if got := buf.RowText(2); got != "  234567" {
		t.Fatalf("clipped text row 2 = %q, want %q", got, "  234567")
	}

	// Nested sub intersects further.
	nested := sub.Sub(layout.Rect{X: 5, Y: 2, W: 10, H: 10})
	if nested.Bounds() != (layout.Rect{X: 5, Y: 2, W: 3, H: 2}) {
		t.Fatalf("nested bounds = %+v, want {5 2 3 2}", nested.Bounds())
	}
	nested.SetCell(4, 2, 'X', tcell.StyleDefault) // outside nested clip
	nested.SetCell(5, 2, 'Z', tcell.StyleDefault) // inside nested clip
	if got := buf.RowText(2); got != "  234Z67" {
		t.Fatalf("nested clip row 2 = %q, want %q", got, "  234Z67")
	}
}

func TestWideCJKEmojiTextMetricsTruncateAndWrap(t *testing.T) {
	if got := MeasureWidth("hello"); got != 5 {
		t.Fatalf("MeasureWidth ASCII = %d, want 5", got)
	}
	if got := MeasureWidth("你好世界"); got != 8 {
		t.Fatalf("MeasureWidth CJK = %d, want 8", got)
	}
	if got := MeasureWidth("e\u0301"); got != 1 {
		t.Fatalf("MeasureWidth combining = %d, want 1", got)
	}
	family := "👨‍👩‍👧‍👦"
	if got := MeasureWidth(family); got != 2 {
		t.Fatalf("MeasureWidth ZWJ emoji = %d, want 2", got)
	}

	// Truncation never splits a grapheme cluster or exceeds maxW.
	if got := Truncate("你好世界", 5); got != "你好…" || MeasureWidth(got) != 5 {
		t.Fatalf("Truncate(CJK, 5) = %q (w=%d), want %q", got, MeasureWidth(got), "你好…")
	}
	if got := Truncate("你好世界", 4); got != "你…" || MeasureWidth(got) > 4 {
		t.Fatalf("Truncate(CJK, 4) = %q (w=%d), want %q", got, MeasureWidth(got), "你…")
	}
	if got := Truncate("A"+family+"B", 3); got != "A…" || MeasureWidth(got) > 3 {
		t.Fatalf("Truncate(ZWJ, 3) = %q (w=%d), want %q", got, MeasureWidth(got), "A…")
	}
	if got := Truncate("A"+family+"BC", 4); got != "A"+family+"…" || MeasureWidth(got) != 4 {
		t.Fatalf("Truncate(ZWJ, 4) = %q (w=%d), want %q", got, MeasureWidth(got), "A"+family+"…")
	}
	if got := Truncate("A"+family+"B", 4); got != "A"+family+"B" || MeasureWidth(got) != 4 {
		t.Fatalf("Truncate(ZWJ exact, 4) = %q (w=%d)", got, MeasureWidth(got))
	}
	if got := Truncate("hello", 1); got != "…" {
		t.Fatalf("Truncate(maxW=1) = %q, want …", got)
	}
	if got := Truncate("hello", 5); got != "hello" {
		t.Fatalf("Truncate exact fit = %q, want hello", got)
	}

	// WrapText handles words, CJK, emoji, and explicit newlines cleanly.
	wrapped := WrapText("hello world from dodo", 11)
	want := []string{"hello world", "from dodo"}
	if strings.Join(wrapped, "|") != strings.Join(want, "|") {
		t.Fatalf("WrapText words = %q, want %q", wrapped, want)
	}

	cjkWrap := WrapText("你好世界测试", 5)
	for i, line := range cjkWrap {
		if MeasureWidth(line) > 5 {
			t.Fatalf("CJK wrapped line %d %q width %d > 5", i, line, MeasureWidth(line))
		}
	}
	if strings.Join(cjkWrap, "") != "你好世界测试" {
		t.Fatalf("CJK wrap lost characters: %q", cjkWrap)
	}

	nlWrap := WrapText("alpha\n\nbeta "+family+" end", 7)
	if len(nlWrap) < 4 || nlWrap[0] != "alpha" || nlWrap[1] != "" {
		t.Fatalf("WrapText newlines = %#v", nlWrap)
	}
	for i, line := range nlWrap {
		if MeasureWidth(line) > 7 {
			t.Fatalf("nlWrap[%d] %q width %d > 7", i, line, MeasureWidth(line))
		}
	}

	// Single wide glyph with maxW == 1 must not infinite-loop or drop glyph.
	narrow := WrapText("你好", 1)
	if len(narrow) != 2 || narrow[0] != "你" || narrow[1] != "好" {
		t.Fatalf("WrapText(CJK, 1) = %#v, want [你 好]", narrow)
	}
}

func TestDrawTextWideClippingAndBufferRepair(t *testing.T) {
	buf := NewBufferSurface(10, 3)
	root := NewCanvas(buf)

	// Draw wide CJK across row 0.
	w := root.DrawText(0, 0, 10, "你好世界", tcell.StyleDefault)
	if w != 8 {
		t.Fatalf("DrawText returned %d, want 8", w)
	}
	if got := buf.RowText(0); got != "你好世界" {
		t.Fatalf("row 0 = %q, want 你好世界", got)
	}

	// Overwrite second half of '你' (col 1) with ASCII 'X' -> col 0 repaired to space!
	root.SetCell(1, 0, 'X', tcell.StyleDefault)
	if got := buf.RowText(0); got != " X好世界" {
		t.Fatalf("after wide repair row 0 = %q, want %q", got, " X好世界")
	}

	// Clip wide glyph straddling left & right edges of sub-canvas [1..6).
	sub := root.Sub(layout.Rect{X: 1, Y: 1, W: 5, H: 1})
	sub.DrawText(0, 1, 8, "你好世界", tcell.StyleDefault)
	// Col 0 is clipped out; col 1 is right half of '你' -> ' ';
	// '好' at [2..3]; '世' at [4..5]; col 6 is outside clip.
	// Wait: sub covers [1, 6) = cols 1,2,3,4,5.
	// '你' spans [0,2) -> straddles left edge -> col 1 = ' '.
	// '好' spans [2,4) -> fully inside [1,6) -> cols 2,3 = '好'.
	// '世' spans [4,6) -> fully inside [1,6) -> cols 4,5 = '世'.
	// '界' spans [6,8) -> outside clip!
	if got := buf.RowText(1); got != "  好世" {
		t.Fatalf("wide edge clip row 1 = %q, want %q", got, "  好世")
	}

	// DrawTextEllipsis with CJK.
	root.DrawTextEllipsis(0, 2, 5, "你好世界", tcell.StyleDefault)
	if got := buf.RowText(2); got != "你好…" {
		t.Fatalf("DrawTextEllipsis row 2 = %q, want 你好…", got)
	}
}

func TestDrawBoxInnerRectAndHeader(t *testing.T) {
	buf := NewBufferSurface(24, 5)
	c := NewCanvas(buf)

	boxRect := layout.Rect{X: 1, Y: 0, W: 22, H: 4}
	inner := c.DrawBox(boxRect, BoxOptions{
		Border:   BorderRounded,
		Focused:  true,
		Title:    "Agent",
		Subtitle: "LIVE",
	})
	wantInner := layout.Rect{X: 2, Y: 1, W: 20, H: 2}
	if inner != wantInner {
		t.Fatalf("DrawBox inner = %+v, want %+v", inner, wantInner)
	}
	topRow := buf.RowText(0)
	if !strings.HasPrefix(topRow, " ╭") || !strings.HasSuffix(topRow, "╮") {
		t.Fatalf("unexpected rounded top row: %q", topRow)
	}
	if !strings.Contains(topRow, "Agent") || !strings.Contains(topRow, "LIVE") {
		t.Fatalf("top row missing title/subtitle: %q", topRow)
	}
	botRow := buf.RowText(3)
	if botRow != " ╰────────────────────╯" {
		t.Fatalf("unexpected bottom row: %q", botRow)
	}

	// Focused border should have Bold set when FocusedStyle is omitted.
	cell, ok := buf.CellAt(1, 0)
	if !ok || !cell.Style.HasBold() {
		t.Fatalf("expected focused corner cell to be bold, got %+v", cell)
	}

	// Too-small box returns empty inner rect safely.
	if got := c.DrawBox(layout.Rect{X: 0, Y: 0, W: 1, H: 1}, BoxOptions{Border: BorderLight}); got != (layout.Rect{}) {
		t.Fatalf("tiny box inner = %+v, want empty", got)
	}
	// BorderNone returns r unchanged.
	if got := c.DrawBox(layout.Rect{X: 2, Y: 2, W: 5, H: 3}, BoxOptions{Border: BorderNone}); got != (layout.Rect{X: 2, Y: 2, W: 5, H: 3}) {
		t.Fatalf("BorderNone inner = %+v", got)
	}
}

func TestDrawLinesAndScrollbar(t *testing.T) {
	buf := NewBufferSurface(10, 6)
	c := NewCanvas(buf)

	c.DrawHLine(1, 0, 5, '─', tcell.StyleDefault)
	if got := buf.RowText(0); got != " ─────" {
		t.Fatalf("DrawHLine = %q", got)
	}
	c.DrawVLine(0, 1, 3, '│', tcell.StyleDefault)
	if buf.RowText(1) != "│" || buf.RowText(2) != "│" || buf.RowText(3) != "│" {
		t.Fatalf("DrawVLine mismatch:\n%s", buf.String())
	}

	trackSt := tcell.StyleDefault.Dim(true)
	thumbSt := tcell.StyleDefault.Bold(true)
	c.DrawScrollbar(layout.Rect{X: 9, Y: 0, W: 1, H: 6}, 100, 20, 80, trackSt, thumbSt)

	// At bottom offset, thumb should reach the bottom row (row 5).
	bottomCell, _ := buf.CellAt(9, 5)
	topCell, _ := buf.CellAt(9, 0)
	if bottomCell.Main != '┃' || !bottomCell.Style.HasBold() {
		t.Fatalf("expected thumb at bottom row, got %+v", bottomCell)
	}
	if topCell.Main != '│' || !topCell.Style.HasDim() {
		t.Fatalf("expected track at top row, got %+v", topCell)
	}
}

func TestIMEAnchorSharedAcrossSubCanvases(t *testing.T) {
	buf := NewBufferSurface(20, 10)
	root := NewCanvas(buf)

	if _, _, ok := root.IMEAnchor(); ok {
		t.Fatal("expected unset IME anchor initially")
	}

	child := root.Sub(layout.Rect{X: 5, Y: 3, W: 10, H: 5})
	// Out-of-clip anchor should be ignored.
	child.SetIMEAnchor(2, 2)
	if _, _, ok := root.IMEAnchor(); ok {
		t.Fatal("out-of-clip SetIMEAnchor must be ignored")
	}

	// In-clip anchor propagates to root and sibling sub-canvases.
	child.SetIMEAnchor(7, 4)
	x, y, ok := root.IMEAnchor()
	if !ok || x != 7 || y != 4 {
		t.Fatalf("root.IMEAnchor() = (%d,%d,%v), want (7,4,true)", x, y, ok)
	}

	sibling := root.Sub(layout.Rect{X: 0, Y: 0, W: 4, H: 4})
	sx, sy, sok := sibling.IMEAnchor()
	if !sok || sx != 7 || sy != 4 {
		t.Fatalf("sibling.IMEAnchor() = (%d,%d,%v), want (7,4,true)", sx, sy, sok)
	}

	sibling.ClearIMEAnchor()
	if _, _, ok := root.IMEAnchor(); ok {
		t.Fatal("expected IME anchor cleared across shared state")
	}
}

func TestHitMapZOrderAndTieBreak(t *testing.T) {
	hm := NewHitMap()
	hm.Add(HitTarget{Rect: layout.Rect{X: 0, Y: 0, W: 20, H: 10}, Kind: HitPane, ID: "pane-1", ZIndex: 0})
	hm.Add(HitTarget{Rect: layout.Rect{X: 5, Y: 2, W: 10, H: 5}, Kind: HitButton, ID: "btn-1", ZIndex: 0})
	hm.Add(HitTarget{Rect: layout.Rect{X: 4, Y: 1, W: 12, H: 6}, Kind: HitBackdrop, ID: "backdrop", ZIndex: 10})
	hm.Add(HitTarget{Rect: layout.Rect{X: 6, Y: 3, W: 6, H: 3}, Kind: HitModal, ID: "modal", ZIndex: 20})
	// Added AFTER modal, but lower ZIndex -> modal must still win!
	hm.Add(HitTarget{Rect: layout.Rect{X: 0, Y: 0, W: 20, H: 10}, Kind: HitDivider, ID: "divider-late", ZIndex: 5})

	// Inside modal (Z=20)
	got, ok := hm.Hit(8, 4)
	if !ok || got.ID != "modal" || got.Kind != HitModal {
		t.Fatalf("Hit(8,4) = (%+v, %v), want modal", got, ok)
	}
	// Inside backdrop (Z=10) but outside modal
	got, ok = hm.Hit(5, 2)
	if !ok || got.ID != "backdrop" || got.Kind != HitBackdrop {
		t.Fatalf("Hit(5,2) = (%+v, %v), want backdrop", got, ok)
	}
	// Outside backdrop -> divider-late (Z=5) beats pane-1 (Z=0)
	got, ok = hm.Hit(1, 1)
	if !ok || got.ID != "divider-late" {
		t.Fatalf("Hit(1,1) = (%+v, %v), want divider-late", got, ok)
	}

	// Same ZIndex tie-break: last added wins.
	hm.Clear()
	if hm.Len() != 0 {
		t.Fatalf("expected Len()==0 after Clear, got %d", hm.Len())
	}
	hm.Add(HitTarget{Rect: layout.Rect{X: 0, Y: 0, W: 10, H: 10}, Kind: HitTab, ID: "first", Index: 0, ZIndex: 1})
	hm.Add(HitTarget{Rect: layout.Rect{X: 0, Y: 0, W: 10, H: 10}, Kind: HitStatusPill, ID: "second", Index: 1, ZIndex: 1})
	got, ok = hm.Hit(3, 3)
	if !ok || got.ID != "second" || got.Kind != HitStatusPill || got.Index != 1 {
		t.Fatalf("tie-break Hit(3,3) = (%+v, %v), want second", got, ok)
	}

	// Out of bounds returns false.
	if _, ok := hm.Hit(50, 50); ok {
		t.Fatal("expected miss at (50,50)")
	}
	if HitStatusPill.String() != "status-pill" || HitNone.String() != "none" {
		t.Fatalf("unexpected HitKind.String(): %q %q", HitStatusPill.String(), HitNone.String())
	}
}

func TestBufferSurfaceCombiningAndRightEdgeWide(t *testing.T) {
	buf := NewBufferSurface(5, 2)
	c := NewCanvas(buf)

	// Combining character cluster stays intact in one cell.
	w := c.DrawText(0, 0, 5, "cafe\u0301!", tcell.StyleDefault)
	if w != 5 {
		t.Fatalf("DrawText combining width = %d, want 5", w)
	}
	if got := buf.RowText(0); got != "cafe\u0301!" {
		t.Fatalf("row 0 = %q, want %q", got, "cafe\u0301!")
	}

	// Wide rune at the very last column is safely replaced with space.
	buf.SetContent(4, 1, '你', nil, tcell.StyleDefault)
	cell, ok := buf.CellAt(4, 1)
	if !ok || cell.Main != ' ' || cell.Width != 1 {
		t.Fatalf("last-col wide cell = %+v, want space width 1", cell)
	}
}

func TestDrawBoxNarrowTitleSubtitleNeverCorruptsCorners(t *testing.T) {
	for w := 2; w <= 16; w++ {
		buf := NewBufferSurface(w, 3)
		c := NewCanvas(buf)
		inner := c.DrawBox(layout.Rect{X: 0, Y: 0, W: w, H: 3}, BoxOptions{
			Border:   BorderLight,
			Title:    "VeryLongTitleName",
			Subtitle: "BADGE-99",
		})
		if inner != (layout.Rect{X: 1, Y: 1, W: w - 2, H: 1}) {
			t.Fatalf("w=%d: inner = %+v", w, inner)
		}
		tl, _ := buf.CellAt(0, 0)
		tr, _ := buf.CellAt(w-1, 0)
		if tl.Main != '┌' || tr.Main != '┐' {
			t.Fatalf("w=%d: corners corrupted: top=%q", w, buf.RowText(0))
		}
	}
}

type recordingScreen struct {
	tcell.Screen
	w, h  int
	cells map[[2]int]rune
}

func (s *recordingScreen) Size() (int, int) { return s.w, s.h }
func (s *recordingScreen) SetContent(x, y int, mainc rune, _ []rune, _ tcell.Style) {
	if s.cells == nil {
		s.cells = make(map[[2]int]rune)
	}
	s.cells[[2]int{x, y}] = mainc
}

func TestScreenSurfaceRepairsOverwrittenWideGlyph(t *testing.T) {
	scr := &recordingScreen{w: 10, h: 2}
	surf := NewScreenSurface(scr)

	// Draw wide CJK char '中' spanning columns (2,0) and (3,0).
	surf.SetContent(2, 0, '中', nil, tcell.StyleDefault)
	// Overlay border '│' at column (3,0) must repair (2,0) to ' '.
	surf.SetContent(3, 0, '│', nil, tcell.StyleDefault)
	if got := scr.cells[[2]int{2, 0}]; got != ' ' {
		t.Fatalf("expected wide-char left half at (2,0) repaired to space, got %q", got)
	}
	if got := scr.cells[[2]int{3, 0}]; got != '│' {
		t.Fatalf("expected overlay cell '│' at (3,0), got %q", got)
	}
}

func TestWidthEngineMatchesCharmANSIForDivergentGlyphs(t *testing.T) {
	samples := []string{
		"☰",       // U+2630 trigram (uniseg=1 vs displaywidth=2)
		"✨\uFE0E", // text-presentation variation selector
		"✨\uFE0F", // emoji-presentation variation selector
		"你好世界",    // CJK wide
		"👨‍👩‍👧‍👦", // ZWJ family emoji
		"e\u0301", // combining acute accent
		"A☰B✨\uFE0EC",
	}
	for _, s := range samples {
		want := 0
		for rest := s; len(rest) > 0; {
			cl, w := ansi.FirstGraphemeCluster(rest, ansi.GraphemeWidth)
			want += w
			rest = rest[len(cl):]
		}
		if got := MeasureWidth(s); got != want {
			t.Fatalf("MeasureWidth(%q) = %d, want %d (matching charmbracelet/x/ansi)", s, got, want)
		}
		buf := NewBufferSurface(20, 1)
		c := NewCanvas(buf)
		drawn := c.DrawText(0, 0, 20, s, tcell.StyleDefault)
		if drawn != want {
			t.Fatalf("DrawText(%q) consumed %d cols, want %d", s, drawn, want)
		}
	}
}
