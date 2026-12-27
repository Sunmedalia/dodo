package kit

import (
	"strings"
	"testing"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func TestCodeViewWrapScrollVisualRows(t *testing.T) {
	cv := NewCodeView("code-wrap")
	cv.WrapLines = true
	cv.ShowCursor = true
	cv.ShowLineNumbers = true
	// 3 long lines that each wrap across multiple visual rows in a 24-col viewport.
	longLine := strings.Repeat("abcdefghij", 6) // 60 cols -> wraps into ~4 visual rows at codeW=18
	cv.SetContent("demo.txt", longLine+"\n"+longLine+"\n"+longLine)

	c := render.NewCanvas(render.NewBufferSurface(24, 5))
	hm := render.NewHitMap()
	cv.Render(c, hm, layout.Rect{X: 0, Y: 0, W: 24, H: 5}, theme.DarkTheme())

	totalVis := cv.visualRowCount()
	if totalVis <= 3 {
		t.Fatalf("expected wrapped visual row count > 3 logical lines, got %d", totalVis)
	}
	cv.Bottom()
	wantMax := totalVis - 5
	if cv.ScrollY != wantMax {
		t.Fatalf("Bottom() ScrollY = %d, want visual max %d (not logical 0)", cv.ScrollY, wantMax)
	}
	cv.Top()
	cv.SetCursorLine(2)
	if cv.ScrollY == 0 {
		t.Fatalf("SetCursorLine(2) in wrapped view must scroll past visual row 0, got ScrollY=%d", cv.ScrollY)
	}
}

func TestDiffViewWrapScrollAndHunkJumpVisualRows(t *testing.T) {
	dv := NewDiffView("diff-wrap")
	dv.WrapLines = true
	dv.Mode = DiffModeUnified

	longAdd := "+" + strings.Repeat("1234567890", 6)
	diff := strings.Join([]string{
		"@@ -1,2 +1,3 @@",
		longAdd,
		longAdd,
		" context",
		"@@ -10,1 +11,2 @@",
		"+second hunk line",
	}, "\n")
	dv.SetUnifiedDiff("a.go", diff)

	c := render.NewCanvas(render.NewBufferSurface(26, 4))
	hm := render.NewHitMap()
	dv.Render(c, hm, layout.Rect{X: 0, Y: 0, W: 26, H: 4}, theme.DarkTheme())

	totalVis := dv.visualRowCount()
	if totalVis <= len(dv.unified) {
		t.Fatalf("expected wrapped visual rows (%d) > logical unified rows (%d)", totalVis, len(dv.unified))
	}
	dv.Bottom()
	if dv.ScrollY != totalVis-4 {
		t.Fatalf("DiffView Bottom() ScrollY = %d, want %d", dv.ScrollY, totalVis-4)
	}

	// NextHunk jumps to hunk 0 (row 0), then hunk 1 (visual row > logical index 4!).
	dv.Top()
	dv.SelectHunk(1)
	if dv.ScrollY <= 4 {
		t.Fatalf("SelectHunk(1) in wrapped diff should land on visual row > 4, got %d", dv.ScrollY)
	}

	// SetMode(Split) -> SetMode(Unified) with WrapLines=true must still land on wrapped visual row > 4!
	dv.SetMode(DiffModeSplit)
	dv.SetMode(DiffModeUnified)
	if dv.ScrollY <= 4 {
		t.Fatalf("SetMode(Unified) in wrapped diff should land on wrapped visual row > 4, got %d", dv.ScrollY)
	}
}

func TestWrapScrollTallLineSearchFormModalScrollAndTabBarNoColor(t *testing.T) {
	// 1. Tall single wrapped line (> viewH rows): repeated ensureCursorVisible must not oscillate,
	//    and search match near end of wrapped line scrolls to that wrapped visual segment!
	cv := NewCodeView("code-tall")
	cv.WrapLines = true
	cv.ShowCursor = true
	cv.ShowLineNumbers = true
	tallLine := strings.Repeat("x", 180) + "NEEDLE_AT_END"
	cv.SetContent("tall.txt", tallLine+"\nshort")

	c := render.NewCanvas(render.NewBufferSurface(24, 4))
	hm := render.NewHitMap()
	cv.Render(c, hm, layout.Rect{X: 0, Y: 0, W: 24, H: 4}, theme.DarkTheme())
	cv.SetCursorLine(0)
	firstScroll := cv.ScrollY
	cv.ensureCursorVisible()
	if cv.ScrollY != firstScroll {
		t.Fatalf("tall wrapped line oscillated on ensureCursorVisible: %d -> %d", firstScroll, cv.ScrollY)
	}
	if n := cv.SetSearch("NEEDLE_AT_END"); n != 1 || cv.ScrollY == 0 {
		t.Fatalf("SetSearch for late match in wrapped line must scroll down; n=%d scrollY=%d", n, cv.ScrollY)
	}

	// 2. FormModal with 11 fields scrolls cleanly to keep focused last field visible!
	fm := NewFormModal("form:prov11", "Add Provider")
	fields := make([]FormField, 11)
	for i := range fields {
		fields[i] = FormField{ID: "f" + string(rune('a'+i)), Label: "Field " + string(rune('A'+i)), Kind: FieldText}
	}
	fields[10] = FormField{ID: "disabled", Label: "Disable Provider", Kind: FieldToggle}
	fm.Open("Add Provider", "Save", fields, nil)
	fm.FocusIdx = 10
	surf := render.NewBufferSurface(80, 24)
	fc := render.NewCanvas(surf)
	fhm := render.NewHitMap()
	fm.Render(fc, fhm, theme.DarkTheme())
	if !strings.Contains(surf.String(), "Disable Provider") {
		t.Fatalf("scrolled FormModal must render focused 11th field 'Disable Provider':\n%s", surf.String())
	}

	// 3. TabBar AlignLeftDivider in NO_COLOR mode must not paint '▐' half-block artifact.
	tb := NewTabBar("tabs:nocolor")
	tb.AlignLeftDivider = true
	tb.Items = []TabItem{{ID: "t1", Title: "1:dodo"}}
	tb.ActiveIndex = 0
	noColor := theme.DarkTheme()
	noColor.NoColor = true
	tsurf := render.NewBufferSurface(30, 1)
	tb.Render(render.NewCanvas(tsurf), render.NewHitMap(), layout.Rect{X: 0, Y: 0, W: 30, H: 1}, noColor)
	if strings.Contains(tsurf.String(), "▐") {
		t.Fatalf("TabBar in NO_COLOR mode must not draw '▐' artifact: %q", tsurf.String())
	}
	_ = tcell.KeyEnter
}

func TestDiffViewSplitWrapHunkStepAndMultilineEnter(t *testing.T) {
	// 1. Split diff soft-wrap renders wrapped continuation visual rows and steps hunks cleanly.
	dv := NewDiffView("diff-split-wrap")
	dv.WrapLines = true
	dv.Mode = DiffModeSplit
	longOld := "-" + strings.Repeat("oldseg_", 8) + "TAIL_OLD"
	longNew := "+" + strings.Repeat("newseg_", 8) + "TAIL_NEW"
	dv.SetUnifiedDiff("split.go", strings.Join([]string{
		"@@ -1,2 +1,2 @@",
		longOld,
		longNew,
		" context",
		"@@ -10,1 +10,1 @@",
		"-a",
		"+b",
	}, "\n"))

	// Width below minSplitDiffWidth (40) gracefully falls back to unified mode.
	surfNarrow := render.NewBufferSurface(36, 5)
	dv.Render(render.NewCanvas(surfNarrow), render.NewHitMap(), layout.Rect{X: 0, Y: 0, W: 36, H: 5}, theme.DarkTheme())
	if dv.effectiveSplitMode() {
		t.Fatal("expected width 36 (<40) to fall back to unified mode")
	}

	surf := render.NewBufferSurface(44, 5)
	dv.Render(render.NewCanvas(surf), render.NewHitMap(), layout.Rect{X: 0, Y: 0, W: 44, H: 5}, theme.DarkTheme())
	if dv.visualRowCount() <= len(dv.split) {
		t.Fatalf("expected split wrapped visual rows (%d) > logical split rows (%d)", dv.visualRowCount(), len(dv.split))
	}
	dv.Bottom()
	surfBottom := render.NewBufferSurface(44, 5)
	dv.Render(render.NewCanvas(surfBottom), render.NewHitMap(), layout.Rect{X: 0, Y: 0, W: 44, H: 5}, theme.DarkTheme())
	// After scrolling to bottom, the tail of split wrap hunk 0/1 is visible; verify wrapped lines exist above hunk 1.
	dv.ScrollY = 4
	surfMid := render.NewBufferSurface(44, 5)
	dv.Render(render.NewCanvas(surfMid), render.NewHitMap(), layout.Rect{X: 0, Y: 0, W: 44, H: 5}, theme.DarkTheme())
	if !strings.Contains(surfMid.String(), "_OLD") || !strings.Contains(surfMid.String(), "_NEW") {
		t.Fatalf("expected split soft-wrap after scrolling to render wrapped tail segments:\n%s", surfMid.String())
	}

	// NextHunkStep / PrevHunkStep report boundary wrap cleanly for cross-file stepping.
	dv.Top()
	if cur := dv.CurrentHunk(); cur != 0 {
		t.Fatalf("after Top(), CurrentHunk=%d, want 0", cur)
	}
	wrapped, ok := dv.NextHunkStep()
	if !ok || wrapped || dv.CurrentHunk() != 1 {
		t.Fatalf("first NextHunkStep: wrapped=%v ok=%v cur=%d", wrapped, ok, dv.CurrentHunk())
	}
	wrapped, ok = dv.NextHunkStep()
	if !ok || !wrapped || dv.CurrentHunk() != 0 {
		t.Fatalf("second NextHunkStep should wrap to 0: wrapped=%v ok=%v cur=%d", wrapped, ok, dv.CurrentHunk())
	}
	wrapped, ok = dv.PrevHunkStep()
	if !ok || !wrapped || dv.CurrentHunk() != 1 {
		t.Fatalf("PrevHunkStep from hunk 0 should wrap to hunk 1: wrapped=%v ok=%v cur=%d", wrapped, ok, dv.CurrentHunk())
	}

	// 2. FormModal with MultilineNewlineOnEnter inserts newline on Enter and submits on Ctrl+S.
	fm := NewFormModal("fm:multiline", "Commit")
	fm.MultilineNewlineOnEnter = true
	fm.Open("Commit", "Commit", []FormField{
		{ID: "msg", Label: "Description", Kind: FieldMultiline},
	}, nil)
	fm.HandleKey(tcell.NewEventKey(tcell.KeyRune, "a", tcell.ModNone))
	res := fm.HandleKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if res.Submitted {
		t.Fatal("Enter in multiline field with MultilineNewlineOnEnter must insert newline instead of submitting")
	}
	fm.HandleKey(tcell.NewEventKey(tcell.KeyRune, "b", tcell.ModNone))
	res = fm.HandleKey(tcell.NewEventKey(tcell.KeyCtrlS, "", tcell.ModCtrl))
	if !res.Submitted || res.Values["msg"] != "a\nb" {
		t.Fatalf("Ctrl+S submit result = %+v, want Submitted=true msg=%q", res, "a\\nb")
	}
}
