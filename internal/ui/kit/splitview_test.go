package kit

import (
	"fmt"
	"math"
	"testing"

	"dodo/internal/core/layout"
	"dodo/internal/ui/render"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func TestBuildTreeFromSpecAndRoundTrip(t *testing.T) {
	spec := &SplitSpec{
		Axis:  layout.SplitHorizontal,
		Ratio: 0.99, // should clamp to 0.85
		Left:  &SplitSpec{PaneID: 1},
		Right: &SplitSpec{
			Axis:  layout.SplitVertical,
			Ratio: 0, // default 0.5
			Left:  &SplitSpec{PaneID: 2},
			Right: &SplitSpec{
				// Degenerate single-child branch collapses to leaf 3
				Axis: layout.SplitHorizontal,
				Left: &SplitSpec{PaneID: 3},
			},
		},
	}

	root := BuildTreeFromSpec(spec)
	if root == nil || math.Abs(root.Ratio-0.85) > 1e-9 {
		t.Fatalf("root ratio = %v, want 0.85", root.Ratio)
	}
	if root.Right == nil || math.Abs(root.Right.Ratio-0.5) > 1e-9 {
		t.Fatalf("right ratio = %v, want 0.5", root.Right.Ratio)
	}
	if ids := root.LeafIDs(); len(ids) != 3 || ids[0] != 1 || ids[1] != 2 || ids[2] != 3 {
		t.Fatalf("LeafIDs = %v, want [1 2 3]", ids)
	}

	back := SpecFromTree(root)
	rebuilt := BuildTreeFromSpec(back)
	if got := rebuilt.LeafIDs(); len(got) != 3 || got[2] != 3 {
		t.Fatalf("round-trip LeafIDs = %v", got)
	}
}

func TestSplitViewOneCellDividersJunctionsAndHitMap(t *testing.T) {
	th := theme.DarkTheme()
	root, err := PresetTree([]int{1, 2, 3}, layout.PresetMainLeft)
	if err != nil {
		t.Fatalf("PresetTree: %v", err)
	}

	sv := NewSplitView(root)
	sv.FocusedPaneID = 1

	bounds := layout.Rect{X: 0, Y: 0, W: 41, H: 15}
	buf := render.NewBufferSurface(bounds.W, bounds.H)
	c := render.NewCanvas(buf)
	hm := render.NewHitMap()

	sl := sv.Render(c, hm, bounds, th, func(pc *render.Canvas, paneID int, r layout.Rect, focused bool) {
		pc.Fill(r, ' ', th.BaseStyle())
		pc.DrawText(r.X, r.Y, r.W, fmt.Sprintf("P%d", paneID), th.BaseStyle())
	})

	if len(sl.Leaves) != 3 || len(sl.Dividers) != 2 {
		t.Fatalf("leaves=%d dividers=%d, want 3 / 2", len(sl.Leaves), len(sl.Dividers))
	}

	// Verify every cell in bounds is covered by exactly one leaf or one 1-cell divider.
	covered := make([]int, bounds.W*bounds.H)
	for _, r := range sl.Leaves {
		for y := r.Y; y < r.Y+r.H; y++ {
			for x := r.X; x < r.X+r.W; x++ {
				covered[y*bounds.W+x]++
			}
		}
	}
	for _, d := range sl.Dividers {
		if d.Axis == layout.SplitHorizontal && d.Rect.W != 1 {
			t.Fatalf("horizontal split divider width = %d, want 1", d.Rect.W)
		}
		if d.Axis == layout.SplitVertical && d.Rect.H != 1 {
			t.Fatalf("vertical split divider height = %d, want 1", d.Rect.H)
		}
		for y := d.Rect.Y; y < d.Rect.Y+d.Rect.H; y++ {
			for x := d.Rect.X; x < d.Rect.X+d.Rect.W; x++ {
				covered[y*bounds.W+x]++
			}
		}
	}
	for y := 0; y < bounds.H; y++ {
		for x := 0; x < bounds.W; x++ {
			if covered[y*bounds.W+x] != 1 {
				t.Fatalf("cell (%d,%d) coverage = %d, want 1", x, y, covered[y*bounds.W+x])
			}
		}
	}

	// Junction where right-side horizontal divider meets main vertical divider should render '├'.
	vDiv := sl.Dividers[0]
	hDiv := sl.Dividers[1]
	jCell, ok := buf.CellAt(vDiv.Rect.X, hDiv.Rect.Y)
	if !ok || jCell.Main != '├' {
		t.Fatalf("junction at (%d,%d) = %q, want '├'", vDiv.Rect.X, hDiv.Rect.Y, jCell.Main)
	}

	// HitMap hits divider on seam and pane inside leaf.
	hitDiv, ok := hm.Hit(vDiv.Rect.X, vDiv.Rect.Y+1)
	if !ok || hitDiv.Kind != render.HitDivider || hitDiv.ID != vDiv.ID {
		t.Fatalf("Hit(divider) = (%+v, %v), want divider %q", hitDiv, ok, vDiv.ID)
	}
	p2 := sl.Leaves[2]
	hitPane, ok := hm.Hit(p2.X+1, p2.Y+1)
	if !ok || hitPane.Kind != render.HitPane || hitPane.Index != 2 {
		t.Fatalf("Hit(pane 2) = (%+v, %v), want pane 2", hitPane, ok)
	}
}

func TestSplitViewHoverDragResizeNavigateAndZoom(t *testing.T) {
	th := theme.DarkTheme()
	root := BuildTreeFromSpec(&SplitSpec{
		Axis:  layout.SplitHorizontal,
		Ratio: 0.5,
		Left:  &SplitSpec{PaneID: 1},
		Right: &SplitSpec{PaneID: 2},
	})
	sv := NewSplitView(root)
	sv.FocusedPaneID = 1

	bounds := layout.Rect{X: 0, Y: 0, W: 41, H: 10}
	buf := render.NewBufferSurface(bounds.W, bounds.H)
	c := render.NewCanvas(buf)
	hm := render.NewHitMap()

	sl := sv.Render(c, hm, bounds, th, nil)
	div := sl.Dividers[0]

	// Hover over divider activates accent highlight.
	res := sv.HandleMouse(tcell.NewEventMouse(div.Rect.X, 3, tcell.ButtonNone, tcell.ModNone), hm)
	if !res.Handled || !res.HoverChanged || sv.HoveredDivider != div.ID {
		t.Fatalf("hover result = %+v, hovered=%q", res, sv.HoveredDivider)
	}
	buf.Clear(tcell.StyleDefault)
	hm.Clear()
	sv.Render(c, hm, bounds, th, nil)
	divCell, _ := buf.CellAt(div.Rect.X, 3)
	if divCell.Main != '┃' || divCell.Style.GetForeground() != th.DividerActive {
		t.Fatalf("expected active heavy accent divider, got glyph=%q fg=%v want=%v", divCell.Main, divCell.Style.GetForeground(), th.DividerActive)
	}

	// Press and drag divider right to x=30 (ratio ~ 30/40 = 0.75), then release.
	press := sv.HandleMouse(tcell.NewEventMouse(div.Rect.X, 3, tcell.ButtonPrimary, tcell.ModNone), hm)
	if !press.Handled || sv.DraggingDivider != div.ID {
		t.Fatalf("press result = %+v dragging=%q", press, sv.DraggingDivider)
	}
	drag := sv.HandleMouse(tcell.NewEventMouse(30, 3, tcell.ButtonPrimary, tcell.ModNone), hm)
	if !drag.Handled || !drag.Resized || math.Abs(root.Ratio-0.75) > 0.02 {
		t.Fatalf("drag result = %+v ratio=%v, want ~0.75", drag, root.Ratio)
	}
	release := sv.HandleMouse(tcell.NewEventMouse(30, 3, tcell.ButtonNone, tcell.ModNone), hm)
	if !release.Handled || sv.DraggingDivider != "" {
		t.Fatalf("release result = %+v dragging=%q", release, sv.DraggingDivider)
	}

	// Navigate right focuses pane 2; ResizeFocused shifts ratio.
	if nextID, ok := sv.Navigate(layout.DirRight); !ok || nextID != 2 || sv.FocusedPaneID != 2 {
		t.Fatalf("Navigate right = (%d, %v), focused=%d", nextID, ok, sv.FocusedPaneID)
	}
	beforeRatio := root.Ratio
	if !sv.ResizeFocused(layout.DirLeft, 0.1) || root.Ratio >= beforeRatio {
		t.Fatalf("ResizeFocused left failed: before=%v after=%v", beforeRatio, root.Ratio)
	}

	// Zoom mode renders only zoomed pane with zero dividers.
	sv.ZoomedPaneID = 2
	buf.Clear(tcell.StyleDefault)
	hm.Clear()
	zsl := sv.Render(c, hm, bounds, th, nil)
	if len(zsl.Leaves) != 1 || zsl.Leaves[2] != bounds || len(zsl.Dividers) != 0 {
		t.Fatalf("zoom layout = %+v", zsl)
	}
}
