package tui

import (
	"testing"

	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

func newFitMockScreen(t *testing.T, w, h int) (tcell.Screen, vt.MockTerm) {
	t.Helper()
	mt := vt.NewMockTerm(vt.MockOptSize{X: vt.Col(w), Y: vt.Row(h)})
	scr, err := tcell.NewTerminfoScreenFromTty(mt)
	if err != nil {
		t.Fatal(err)
	}
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { scr.Fini() })
	return scr, mt
}

func TestFitSizePinOverridesSmallestPolicy(t *testing.T) {
	scrLarge, _ := newFitMockScreen(t, 140, 40)
	scrStale, _ := newFitMockScreen(t, 90, 26)

	m := newMirrorScreen()
	m.add(&attachedClient{id: 1, screen: scrStale}) // old client left attached
	m.add(&attachedClient{id: 2, screen: scrLarge})
	if w, h := m.Size(); w != 90 || h != 26 {
		t.Fatalf("smallest expected 90x26, got %dx%d", w, h)
	}

	if !m.pinSize(2) {
		t.Fatal("pinning the large client should change the viewport")
	}
	if w, h := m.Size(); w != 140 || h != 40 {
		t.Fatalf("pinned expected 140x40, got %dx%d", w, h)
	}
	if got := m.effectivePolicyLabel(); got != "pinned" {
		t.Fatalf("policy label = %q, want pinned", got)
	}

	// Unpin restores the configured policy.
	m.pinSize(0)
	if w, h := m.Size(); w != 90 || h != 26 {
		t.Fatalf("unpinned expected 90x26, got %dx%d", w, h)
	}

	// Pin is dropped when the pinned client detaches.
	m.pinSize(2)
	m.remove(2)
	if m.pinnedID != 0 {
		t.Fatalf("pin should be cleared when pinned client detaches")
	}
	if w, h := m.Size(); w != 90 || h != 26 {
		t.Fatalf("after pinned detach expected 90x26, got %dx%d", w, h)
	}

	// Unknown client ids are ignored.
	if m.pinSize(99) || m.pinnedID != 0 {
		t.Fatalf("pinning an unknown client must be a no-op")
	}
}

func TestFitSizePinClearedByPolicyChange(t *testing.T) {
	a, _ := newFitMockScreen(t, 140, 40)
	b, _ := newFitMockScreen(t, 90, 26)
	m := newMirrorScreen()
	m.add(&attachedClient{id: 1, screen: a})
	m.add(&attachedClient{id: 2, screen: b})
	m.pinSize(1)
	m.setPolicy("latest")
	if m.pinnedID != 0 {
		t.Fatal("changing windowSizePolicy should clear the pin")
	}
}

func TestRenderFrameParksHiddenCursorAtIMEAnchor(t *testing.T) {
	scr, mt := newFitMockScreen(t, 80, 24)
	snap := &frameSnapshot{
		viewW:     80,
		viewH:     24,
		fillRune:  ' ',
		cells:     make([]frameCell, 80*24),
		imeAnchor: imeAnchor{x: 12, y: 7, ok: true},
	}
	for i := range snap.cells {
		snap.cells[i] = frameCell{str: " ", width: 1}
	}
	renderFrame(scr, snap, nil, false)
	if pos := mt.Pos(); pos.X != 12 || pos.Y != 7 {
		t.Fatalf("hidden cursor at %v, want (12,7)", pos)
	}

	// Without an anchor tcell parks the hidden cursor in the corner (old behaviour).
	snap2 := *snap
	snap2.imeAnchor = imeAnchor{}
	renderFrame(scr, &snap2, nil, true)
	if pos := mt.Pos(); pos.X == 12 && pos.Y == 7 {
		t.Fatalf("cursor should not stay at a stale anchor")
	}

	// A visible cursor always wins over the IME anchor.
	snap3 := *snap
	snap3.cursorVisible = true
	snap3.cursorX, snap3.cursorY = 3, 4
	renderFrame(scr, &snap3, nil, true)
	if pos := mt.Pos(); pos.X != 3 || pos.Y != 4 {
		t.Fatalf("visible cursor at %v, want (3,4)", pos)
	}
}
