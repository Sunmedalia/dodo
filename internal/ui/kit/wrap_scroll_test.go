package kit

import (
	"strings"
	"testing"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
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
}
