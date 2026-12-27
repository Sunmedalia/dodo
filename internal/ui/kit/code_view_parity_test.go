package kit

import (
	"testing"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func TestCodeViewLineHitAllowsPlainDragSelectionAndClick(t *testing.T) {
	cv := NewCodeView("cv-drag")
	cv.ShowCursor = true
	cv.SetContent("a.go", "package main\nfunc hello() {}\nfunc world() {}")
	surf := render.NewBufferSurface(40, 5)
	hits := render.NewHitMap()
	cv.Render(render.NewCanvas(surf), hits, layout.Rect{X: 0, Y: 0, W: 40, H: 5}, theme.DarkTheme())

	target, ok := hits.Hit(8, 1)
	if !ok {
		t.Fatal("expected hit target on code line 1")
	}
	if target.ID != "cv-drag:line" {
		t.Fatalf("expected hit ID cv-drag:line, got %q", target.ID)
	}
	if target.Kind == render.HitButton {
		t.Fatalf("expected :line hit kind to NOT be HitButton (must allow plain mouse drag-selection), got %v", target.Kind)
	}

	// Clicking line still moves cursor to that line.
	handled := cv.HandleMouse(tcell.NewEventMouse(8, 1, tcell.Button1, tcell.ModNone), hits)
	if !handled || cv.CursorLine != 1 {
		t.Fatalf("expected click on row 1 to move cursor to line index 1, got handled=%v cursorLine=%d", handled, cv.CursorLine)
	}
}
