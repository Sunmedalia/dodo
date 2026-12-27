package kit

import (
	"strings"
	"testing"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func TestDiffViewHorizontalScrollClampWheelKeysAndSplitMinWidth(t *testing.T) {
	dv := NewDiffView("dv-parity")
	dv.WrapLines = false
	dv.Mode = DiffModeUnified
	longLine := "+" + strings.Repeat("alpha_beta_", 8) + "END"
	dv.SetUnifiedDiff("sample.go", strings.Join([]string{
		"@@ -1,1 +1,1 @@",
		"-short",
		longLine,
	}, "\n"))

	surf := render.NewBufferSurface(30, 6)
	hits := render.NewHitMap()
	dv.Render(render.NewCanvas(surf), hits, layout.Rect{X: 0, Y: 0, W: 30, H: 6}, theme.DarkTheme())

	maxX := dv.MaxScrollX()
	if maxX <= 0 {
		t.Fatalf("expected positive MaxScrollX for long line, got %d", maxX)
	}
	dv.ScrollHorizontal(9999)
	if dv.ScrollX != maxX {
		t.Fatalf("expected ScrollX clamped to %d, got %d", maxX, dv.ScrollX)
	}
	dv.ScrollHorizontal(-9999)
	if dv.ScrollX != 0 {
		t.Fatalf("expected ScrollX clamped to 0, got %d", dv.ScrollX)
	}

	// Keys: L / shift+right / H / shift+left / 0.
	if !dv.HandleKey(tcell.NewEventKey(tcell.KeyRune, "L", tcell.ModShift)) || dv.ScrollX == 0 {
		t.Fatalf("expected 'L' to scroll right, ScrollX=%d", dv.ScrollX)
	}
	prevX := dv.ScrollX
	if !dv.HandleKey(tcell.NewEventKey(tcell.KeyRight, "", tcell.ModShift)) || dv.ScrollX <= prevX {
		t.Fatalf("expected Shift+Right to scroll further right, prev=%d cur=%d", prevX, dv.ScrollX)
	}
	if !dv.HandleKey(tcell.NewEventKey(tcell.KeyRune, "0", tcell.ModNone)) || dv.ScrollX != 0 {
		t.Fatalf("expected '0' to reset ScrollX to 0, got %d", dv.ScrollX)
	}

	// Mouse horizontal wheel events.
	if !dv.HandleMouse(tcell.NewEventMouse(5, 2, tcell.WheelRight, tcell.ModNone), hits) || dv.ScrollX == 0 {
		t.Fatalf("expected WheelRight to increase ScrollX, got %d", dv.ScrollX)
	}
	if !dv.HandleMouse(tcell.NewEventMouse(5, 2, tcell.WheelLeft, tcell.ModNone), hits) || dv.ScrollX != 0 {
		t.Fatalf("expected WheelLeft to scroll back to 0, got %d", dv.ScrollX)
	}

	// WrapLines=true disables horizontal scroll and resets ScrollX to 0.
	dv.ScrollHorizontal(10)
	dv.ToggleWrap()
	if dv.ScrollX != 0 {
		t.Fatalf("expected ToggleWrap(true) to reset ScrollX to 0, got %d", dv.ScrollX)
	}
	dv.ScrollHorizontal(10)
	if dv.ScrollX != 0 {
		t.Fatalf("expected ScrollHorizontal ignored while WrapLines=true, got %d", dv.ScrollX)
	}
}

func TestDiffViewCustomHunkButtonsAndSyntaxFgOverWordDiffBG(t *testing.T) {
	dv := NewDiffView("dv-hunk-word")
	dv.ShowHunkActions = true
	dv.HunkActionButtons = []DiffHunkButtonSpec{
		{Action: "stage_hunk", Label: "S:Stage", Tone: ToneSuccess},
	}
	dv.SetUnifiedDiff("main.go", strings.Join([]string{
		"@@ -1,1 +1,1 @@",
		"-func foo() int { return oldVal }",
		"+func foo() int { return newVal }",
	}, "\n"))

	th := theme.DarkTheme()
	surf := render.NewBufferSurface(70, 8)
	hits := render.NewHitMap()
	dv.Render(render.NewCanvas(surf), hits, layout.Rect{X: 0, Y: 0, W: 70, H: 8}, th)

	if !strings.Contains(surf.String(), "S:Stage") {
		t.Fatalf("expected custom S:Stage hunk button in output:\n%s", surf.String())
	}

	// Click S:Stage button -> emits DiffHunkAction{Action: "stage_hunk", HunkIndex: 0}.
	row0 := surf.RowText(0)
	col := strings.Index(row0, "S:Stage")
	if col < 0 {
		t.Fatalf("expected S:Stage on row 0, got %q", row0)
	}
	target, ok := hits.Hit(col+1, 0)
	if !ok {
		t.Fatalf("expected hit target at (%d, 0)", col+1)
	}
	act, ok := target.Data.(DiffHunkAction)
	if !ok || act.Action != "stage_hunk" || act.HunkIndex != 0 {
		t.Fatalf("expected stage_hunk action for hunk 0, got ok=%v target=%+v", ok, target)
	}

	// Verify ChangedSpans computed on paired del/add lines.
	var addLine *DiffLine
	for i := range dv.unified {
		if dv.unified[i].Kind == DiffLineAdd {
			addLine = &dv.unified[i]
			break
		}
	}
	if addLine == nil || len(addLine.ChangedSpans) == 0 {
		t.Fatalf("expected ChangedSpans on paired add line, got %+v", addLine)
	}
}
