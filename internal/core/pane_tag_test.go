package core

import (
	"testing"

	"dodo/internal/config"
)

func TestAlphanumericPaneTagsAndTargetResolution(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ws := mgr.ActiveWorkspace()
	p1 := ws.ActivePane()
	p2, err := mgr.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil {
		t.Fatalf("SplitActive: %v", err)
	}
	p3 := mgr.NewWorkspaceTabWithKind(PaneFiles)

	if tag, full := mgr.PaneTag(p1.ID); tag != "1a" || full != "1:1a" {
		t.Fatalf("p1 tag = (%q, %q), want (1a, 1:1a)", tag, full)
	}
	if tag, full := mgr.PaneTag(p2.ID); tag != "1b" || full != "1:1b" {
		t.Fatalf("p2 tag = (%q, %q), want (1b, 1:1b)", tag, full)
	}
	if tag, full := mgr.PaneTag(p3.ID); tag != "2a" || full != "1:2a" {
		t.Fatalf("p3 tag = (%q, %q), want (2a, 1:2a)", tag, full)
	}

	mgr.mu.RLock()
	defer mgr.mu.RUnlock()
	for target, wantID := range map[string]int{
		"1a":     p1.ID,
		"1b":     p2.ID,
		"2a":     p3.ID,
		"a":      p3.ID, // active tab is tab 2
		"1:1b":   p2.ID,
		"tag:1a": p1.ID,
	} {
		_, got, err := mgr.resolveTargetLocked(target)
		if err != nil || got == nil || got.ID != wantID {
			t.Fatalf("resolveTargetLocked(%q) = (pane=%v, err=%v), want paneID=%d", target, got, err, wantID)
		}
	}
}

func TestACPDisabledInAgentController(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	p := mgr.ActiveWorkspace().ActivePane()
	if !p.Agent.Snapshot().IsNative {
		t.Fatal("expected built-in native dodo agent by default")
	}
	if err := p.Agent.SwitchAgent("claude"); err == nil {
		t.Fatal("expected external ACP SwitchAgent('claude') to fail when ACP is removed")
	}
	if err := p.Agent.SwitchAgent("dodo"); err != nil {
		t.Fatalf("expected SwitchAgent('dodo') to succeed, got %v", err)
	}
}

func TestSeamlessLayoutHasTwoCellDividerSeam(t *testing.T) {
	root := &LayoutNode{PaneID: 1}
	root.SplitLeaf(1, SplitHorizontal, 2, 0.5)
	rects, divs := root.Layout(Rect{X: 0, Y: 0, W: 100, H: 40}, 0)
	if len(divs) != 1 {
		t.Fatalf("expected 1 divider, got %d", len(divs))
	}
	r1, r2 := rects[1], rects[2]
	if r1.X+r1.W != r2.X {
		t.Fatalf("expected flush panes with no middle line gap: r1=%+v r2=%+v", r1, r2)
	}
	if divs[0].Rect.W != 2 || divs[0].Rect.X != r1.X+r1.W-1 {
		t.Fatalf("expected 2-cell seam divider at %d, got %+v", r1.X+r1.W-1, divs[0].Rect)
	}
}
