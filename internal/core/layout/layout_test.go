package layout

import (
	"math"
	"reflect"
	"testing"
)

func TestRectContainsAndNormalizePaneKind(t *testing.T) {
	r := Rect{X: 10, Y: 5, W: 20, H: 10}
	if !r.Contains(10, 5) || !r.Contains(29, 14) {
		t.Fatalf("expected edges inside rect %+v", r)
	}
	if r.Contains(9, 5) || r.Contains(30, 5) || r.Contains(10, 15) {
		t.Fatalf("expected outside coordinates rejected for %+v", r)
	}

	cases := map[string]PaneKind{
		"term":     PaneTerminal,
		"review":   PaneDiff,
		"code":     PaneFiles,
		"settings": PaneConfig,
		"mail":     PaneInbox,
		"chatroom": PaneGroup,
	}
	for raw, want := range cases {
		got, ok := NormalizePaneKind(raw)
		if !ok || got != want {
			t.Errorf("NormalizePaneKind(%q) = (%q, %v), want (%q, true)", raw, got, ok, want)
		}
	}
	for _, retired := range []string{"agent", "chat", "bogus"} {
		if _, ok := NormalizePaneKind(retired); ok {
			t.Fatalf("expected retired/unknown kind %q rejected", retired)
		}
	}
}

func TestClampRatio(t *testing.T) {
	if got := ClampRatio(math.NaN()); got != 0.5 {
		t.Fatalf("NaN clamped to %v, want 0.5", got)
	}
	if got := ClampRatio(math.Inf(1)); got != 0.5 {
		t.Fatalf("+Inf clamped to %v, want 0.5", got)
	}
	if got := ClampRatio(0.01); got != 0.15 {
		t.Fatalf("low ratio clamped to %v, want 0.15", got)
	}
	if got := ClampRatio(0.99); got != 0.85 {
		t.Fatalf("high ratio clamped to %v, want 0.85", got)
	}
	if got := ClampRatio(0.42); got != 0.42 {
		t.Fatalf("mid ratio = %v, want 0.42", got)
	}
}

func TestBSPSplitCloneSwapWrapRemove(t *testing.T) {
	root := &LayoutNode{PaneID: 1}
	if !root.SplitLeaf(1, SplitHorizontal, 2, 0.5) {
		t.Fatal("SplitLeaf failed")
	}
	if !root.SplitLeafAt(2, SplitVertical, 3, 0.4, true) {
		t.Fatal("SplitLeafAt failed")
	}
	if got := root.LeafIDs(); !reflect.DeepEqual(got, []int{1, 3, 2}) {
		t.Fatalf("LeafIDs = %v, want [1 3 2]", got)
	}

	cloned := root.Clone()
	if !cloned.SwapLeaves(1, 2) {
		t.Fatal("SwapLeaves failed on clone")
	}
	if got := cloned.LeafIDs(); !reflect.DeepEqual(got, []int{2, 3, 1}) {
		t.Fatalf("cloned LeafIDs after swap = %v, want [2 3 1]", got)
	}
	// Original must remain untouched.
	if got := root.LeafIDs(); !reflect.DeepEqual(got, []int{1, 3, 2}) {
		t.Fatalf("original mutated after clone swap: %v", got)
	}

	parent := root.ParentOf(3)
	if parent == nil || !root.ContainsNode(parent) || root.ContainsNode(cloned) {
		t.Fatal("ParentOf / ContainsNode mismatch")
	}

	// Wrap subtree {3, 2} with pane 4 on the left.
	if !root.WrapSubtree([]int{2, 3}, SplitHorizontal, 4, 0.3, true) {
		t.Fatal("WrapSubtree failed")
	}
	if got := root.LeafIDs(); !reflect.DeepEqual(got, []int{1, 4, 3, 2}) {
		t.Fatalf("LeafIDs after WrapSubtree = %v, want [1 4 3 2]", got)
	}

	// WrapRootWithNode and SplitLeafWithNode.
	root = WrapRootWithNode(root, SplitVertical, &LayoutNode{PaneID: 5}, 0.8, false)
	if got := root.LeafIDs(); !reflect.DeepEqual(got, []int{1, 4, 3, 2, 5}) {
		t.Fatalf("LeafIDs after WrapRootWithNode = %v", got)
	}
	if !root.SplitLeafWithNode(5, SplitHorizontal, &LayoutNode{PaneID: 6}, 0.5, true) {
		t.Fatal("SplitLeafWithNode failed")
	}
	if got := root.LeafIDs(); !reflect.DeepEqual(got, []int{1, 4, 3, 2, 6, 5}) {
		t.Fatalf("LeafIDs after SplitLeafWithNode = %v", got)
	}

	// RemoveLeaf shrinks cleanly.
	var ok bool
	root, ok = RemoveLeaf(root, 4)
	if !ok {
		t.Fatal("RemoveLeaf(4) failed")
	}
	if root.FindLeaf(4) != nil {
		t.Fatal("leaf 4 still present after RemoveLeaf")
	}
	if got := root.LeafIDs(); !reflect.DeepEqual(got, []int{1, 3, 2, 6, 5}) {
		t.Fatalf("LeafIDs after RemoveLeaf = %v", got)
	}
}

func TestLayoutGeometryZoomResizeNavigatePresetsAndBalance(t *testing.T) {
	root, err := BuildPresetLayout([]int{1, 2, 3, 4}, PresetGrid)
	if err != nil {
		t.Fatalf("BuildPresetLayout grid: %v", err)
	}
	bounds := Rect{X: 0, Y: 0, W: 100, H: 40}
	rects, dividers := root.Layout(bounds, 0)
	if len(rects) != 4 || len(dividers) != 3 {
		t.Fatalf("expected 4 rects and 3 dividers, got %d / %d", len(rects), len(dividers))
	}

	// Navigate right from pane 1 -> pane 2; down from pane 1 -> pane 3.
	if rightID, ok := NavigateRects(rects, 1, DirRight); !ok || rightID != 2 {
		t.Fatalf("NavigateRects right from 1 = (%d, %v), want (2, true)", rightID, ok)
	}
	if downID, ok := NavigateRects(rects, 1, DirDown); !ok || downID != 3 {
		t.Fatalf("NavigateRects down from 1 = (%d, %v), want (3, true)", downID, ok)
	}

	// Zoom returns only zoomed pane filling bounds with no dividers.
	zRects, zDivs := root.Layout(bounds, 3)
	if len(zRects) != 1 || zRects[3] != bounds || len(zDivs) != 0 {
		t.Fatalf("unexpected zoom layout: rects=%+v divs=%d", zRects, len(zDivs))
	}

	// ResizePane shifts ratio on matching axis.
	before := root.Left.Ratio
	if !ResizePane(root, 1, DirRight, 0.1) {
		t.Fatal("ResizePane DirRight failed")
	}
	if root.Left.Ratio <= before {
		t.Fatalf("expected ratio to increase from %v, got %v", before, root.Left.Ratio)
	}

	// BalanceRatios restores 0.5 on equal-weight splits.
	root.BalanceRatios()
	if math.Abs(root.Left.Ratio-0.5) > 1e-9 || math.Abs(root.Ratio-0.5) > 1e-9 {
		t.Fatalf("expected balanced ratios 0.5, got root=%v left=%v", root.Ratio, root.Left.Ratio)
	}

	// Balanced chain with 8 panes stays well above 0.15 floor.
	eight, err := BuildPresetLayout([]int{1, 2, 3, 4, 5, 6, 7, 8}, PresetEvenH)
	if err != nil {
		t.Fatalf("BuildPresetLayout even-h 8: %v", err)
	}
	if math.Abs(eight.Ratio-0.5) > 1e-9 {
		t.Fatalf("expected root ratio 0.5 for 8-pane even-h, got %v", eight.Ratio)
	}
	if _, err := BuildPresetLayout(nil, PresetSingle); err == nil {
		t.Fatal("expected error for zero panes")
	}
	if _, err := BuildPresetLayout([]int{1, 2}, LayoutPreset("nope")); err == nil {
		t.Fatal("expected error for unknown preset")
	}
}
