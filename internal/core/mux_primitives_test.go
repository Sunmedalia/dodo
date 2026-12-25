package core

import (
	"math"
	"testing"

	"dodo/internal/config"
)

func TestBuildPresetLayoutRecursiveBalanceAndBalanceRatios(t *testing.T) {
	// 8 panes in even-h must distribute near-equally without right-skew clamping at 0.15.
	ids := []int{1, 2, 3, 4, 5, 6, 7, 8}
	root, err := BuildPresetLayout(ids, PresetEvenH)
	if err != nil {
		t.Fatalf("BuildPresetLayout even-h failed: %v", err)
	}
	rects, _ := root.Layout(Rect{X: 0, Y: 0, W: 160, H: 40}, 0)
	for _, id := range ids {
		r := rects[id]
		if r.W < 18 || r.W > 22 {
			t.Fatalf("expected balanced width ~20 for pane %d among 8 panes, got %d", id, r.W)
		}
	}

	// PresetSingle must succeed even with multiple panes.
	if _, err := BuildPresetLayout(ids, PresetSingle); err != nil {
		t.Fatalf("BuildPresetLayout single failed: %v", err)
	}

	// BalanceRatios equalizes skewed ratios without altering split topology.
	skewed := &LayoutNode{
		Axis:  SplitHorizontal,
		Ratio: 0.2,
		Left:  &LayoutNode{PaneID: 1},
		Right: &LayoutNode{
			Axis:  SplitHorizontal,
			Ratio: 0.8,
			Left:  &LayoutNode{PaneID: 2},
			Right: &LayoutNode{PaneID: 3},
		},
	}
	skewed.BalanceRatios()
	if math.Abs(skewed.Ratio-1.0/3.0) > 0.02 || math.Abs(skewed.Right.Ratio-0.5) > 0.02 {
		t.Fatalf("expected balanced ratios ~0.333 and ~0.50, got %.3f and %.3f", skewed.Ratio, skewed.Right.Ratio)
	}
}

func TestMovePaneToRootSplitIn(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ws := mgr.ActiveWorkspace()
	pA := ws.ActivePane()
	pB, err := mgr.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil {
		t.Fatalf("split horizontal: %v", err)
	}
	pC, err := mgr.SplitActive(SplitVertical, PaneTerminal)
	if err != nil {
		t.Fatalf("split vertical: %v", err)
	}
	tabID := ws.WorkspaceTab.ID

	// Promote C from nested right-bottom [A | (B / C)] to full-width bottom [(A | B) / C].
	if _, err := mgr.Layouts().MovePaneToRootSplitIn(pC.ID, ws.ID, tabID, SplitVertical, 0.65, false, true); err != nil {
		t.Fatalf("MovePaneToRootSplitIn bottom: %v", err)
	}
	root := ws.WorkspaceTab.Layout
	if root.Axis != SplitVertical || root.Right == nil || !root.Right.IsLeaf() || root.Right.PaneID != pC.ID {
		t.Fatalf("expected root SplitVertical with C on Right, got axis=%v left=%v right=%v", root.Axis, root.Left.LeafIDs(), root.Right.LeafIDs())
	}
	if left := root.Left.LeafIDs(); len(left) != 2 || left[0] != pA.ID || left[1] != pB.ID {
		t.Fatalf("expected left subtree [%d %d], got %v", pA.ID, pB.ID, left)
	}
	if ws.WorkspaceTab.ActivePaneID != pC.ID {
		t.Fatalf("expected moved pane %d active, got %d", pC.ID, ws.WorkspaceTab.ActivePaneID)
	}

	// Promote C to full-height left [C | (A | B)].
	if _, err := mgr.Layouts().MovePaneToRootSplitIn(pC.ID, ws.ID, tabID, SplitHorizontal, 0.35, true, true); err != nil {
		t.Fatalf("MovePaneToRootSplitIn left: %v", err)
	}
	root = ws.WorkspaceTab.Layout
	if root.Axis != SplitHorizontal || root.Left == nil || !root.Left.IsLeaf() || root.Left.PaneID != pC.ID {
		t.Fatalf("expected root SplitHorizontal with C on Left, got axis=%v left=%v right=%v", root.Axis, root.Left.LeafIDs(), root.Right.LeafIDs())
	}

	// Single-pane tab cannot root-split its sole leaf.
	soloPane := mgr.NewWorkspaceTabWithKind(PaneTerminal)
	if _, err := mgr.Layouts().MovePaneToRootSplitIn(soloPane.ID, ws.ID, ws.WorkspaceTab.ID, SplitHorizontal, 0.5, false, true); err == nil {
		t.Fatal("expected error root-splitting sole visible pane of a tab")
	}
}

func TestMergeTabIntoPaneIn(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ws := mgr.ActiveWorkspace()
	tab1 := ws.WorkspaceTab
	pA := ws.ActivePane()

	// 1. Single-pane tab merged into tab1's pane A on the right.
	pB := mgr.NewWorkspaceTabWithKind(PaneTerminal)
	tab2ID := ws.WorkspaceTab.ID
	if _, err := mgr.Layouts().MergeTabIntoPaneIn(ws.ID, tab2ID, tab1.ID, pA.ID, SplitHorizontal, 0.50, false, true); err != nil {
		t.Fatalf("MergeTabIntoPaneIn single-pane: %v", err)
	}
	if _, tabs := mgr.WorkspaceTabs(); len(tabs) != 1 {
		t.Fatalf("expected tab2 removed after merge, got %d tabs", len(tabs))
	}
	if leaves := tab1.Layout.LeafIDs(); len(leaves) != 2 || leaves[0] != pA.ID || leaves[1] != pB.ID {
		t.Fatalf("expected tab1 leaves [%d %d], got %v", pA.ID, pB.ID, leaves)
	}
	if pB.tab != tab1 || tab1.ActivePaneID != pB.ID {
		t.Fatalf("expected pB owned by tab1 and active, got tab=%v active=%d", pB.tab, tab1.ActivePaneID)
	}

	// 2. Multi-pane tab (with a hidden pane) merged into pB on the bottom.
	pC := mgr.NewWorkspaceTabWithKind(PaneTerminal)
	tab3ID := ws.WorkspaceTab.ID
	pD, err := mgr.SplitActive(SplitVertical, PaneTerminal)
	if err != nil {
		t.Fatalf("split tab3: %v", err)
	}
	pE, err := mgr.SplitActive(SplitHorizontal, PaneFiles)
	if err != nil {
		t.Fatalf("split tab3 files: %v", err)
	}
	if err := mgr.HidePane(pE.ID); err != nil {
		t.Fatalf("expected HidePane(pE) to succeed: %v", err)
	}
	if _, err := mgr.Layouts().MergeTabIntoPaneIn(ws.ID, tab3ID, tab1.ID, pB.ID, SplitVertical, 0.50, false, true); err != nil {
		t.Fatalf("MergeTabIntoPaneIn multi-pane: %v", err)
	}
	if _, tabs := mgr.WorkspaceTabs(); len(tabs) != 1 {
		t.Fatalf("expected tab3 removed after merge, got %d tabs", len(tabs))
	}
	if leaves := tab1.Layout.LeafIDs(); len(leaves) != 4 {
		t.Fatalf("expected 4 visible leaves after merging 2-pane tab, got %v", leaves)
	}
	if pC.tab != tab1 || pD.tab != tab1 || pE.tab != tab1 {
		t.Fatalf("expected all panes from tab3 owned by tab1")
	}
	if tab1.hiddenIndex(pE.ID) < 0 {
		t.Fatalf("expected hidden pane pE transferred to tab1.Hidden")
	}

	// 3. Root-level merge (dstPaneID == 0) wraps tab1's root on top.
	pF := mgr.NewWorkspaceTabWithKind(PaneTerminal)
	tab4ID := ws.WorkspaceTab.ID
	if _, err := mgr.Layouts().MergeTabIntoPaneIn(ws.ID, tab4ID, tab1.ID, 0, SplitVertical, 0.35, true, true); err != nil {
		t.Fatalf("MergeTabIntoPaneIn root: %v", err)
	}
	if tab1.Layout.Axis != SplitVertical || tab1.Layout.Left == nil || !tab1.Layout.Left.IsLeaf() || tab1.Layout.Left.PaneID != pF.ID {
		t.Fatalf("expected tab4 leaf %d wrapped at top root, got axis=%v left=%v", pF.ID, tab1.Layout.Axis, tab1.Layout.Left.LeafIDs())
	}
}
