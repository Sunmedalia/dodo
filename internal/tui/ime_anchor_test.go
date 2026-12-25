package tui

import (
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/terminal"
	"dodo/internal/tui/tty"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

func newIMEAnchorMockScreen(t *testing.T, w, h int) (tcell.Screen, vt.MockTerm) {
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

type writeRecordingTty struct {
	tcell.Tty
	mu     sync.Mutex
	writes []string
}

func (r *writeRecordingTty) Write(p []byte) (int, error) {
	n, err := r.Tty.Write(p)
	r.mu.Lock()
	r.writes = append(r.writes, string(p[:n]))
	r.mu.Unlock()
	return n, err
}

func (r *writeRecordingTty) takeWrites() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := append([]string(nil), r.writes...)
	r.writes = nil
	return out
}

func makeBlankSnapshot(viewW, viewH int, anchor imeAnchor) *frameSnapshot {
	cells := make([]frameCell, viewW*viewH)
	for i := range cells {
		cells[i] = frameCell{str: " ", width: 1}
	}
	return &frameSnapshot{
		viewW:     viewW,
		viewH:     viewH,
		fillRune:  ' ',
		cells:     cells,
		imeAnchor: anchor,
	}
}

func TestRenderFrameParksHiddenCursorAtIMEAnchor(t *testing.T) {
	scr, mt := newIMEAnchorMockScreen(t, 80, 24)
	snap := makeBlankSnapshot(80, 24, imeAnchor{x: 12, y: 7, ok: true})
	renderFrame(scr, snap, nil, false)
	if pos := mt.Pos(); pos.X != 12 || pos.Y != 7 {
		t.Fatalf("hidden cursor at %v, want (12,7)", pos)
	}
	if mt.Backend().GetCursor().IsVisible() {
		t.Fatal("hidden cursor should remain invisible")
	}

	// Clearing the anchor must not leave a stale cursor position behind.
	snapCleared := *snap
	snapCleared.imeAnchor = imeAnchor{}
	renderFrame(scr, &snapCleared, nil, true)
	if pos := mt.Pos(); pos.X == 12 && pos.Y == 7 {
		t.Fatalf("cursor should not stay at stale anchor %v", pos)
	}

	// A visible cursor always wins over the IME anchor.
	snapVisible := *snap
	snapVisible.cursorVisible = true
	snapVisible.cursorX, snapVisible.cursorY = 3, 4
	renderFrame(scr, &snapVisible, nil, true)
	if pos := mt.Pos(); pos.X != 3 || pos.Y != 4 {
		t.Fatalf("visible cursor at %v, want (3,4)", pos)
	}
	if !mt.Backend().GetCursor().IsVisible() {
		t.Fatal("visible cursor should be visible")
	}

	// Multi-client larger host screen (margin around smaller shared viewport):
	// anchor inside viewport works, anchor outside viewport is rejected so it stays inside dodo.
	scrLarge, mtLarge := newIMEAnchorMockScreen(t, 100, 30)
	snapMarginIn := makeBlankSnapshot(80, 24, imeAnchor{x: 20, y: 10, ok: true})
	renderFrame(scrLarge, snapMarginIn, nil, false)
	if pos := mtLarge.Pos(); pos.X != 20 || pos.Y != 10 {
		t.Fatalf("margin viewport in-bounds anchor at %v, want (20,10)", pos)
	}

	snapMarginOut := makeBlankSnapshot(80, 24, imeAnchor{x: 85, y: 26, ok: true})
	renderFrame(scrLarge, snapMarginOut, nil, true)
	if pos := mtLarge.Pos(); pos.X == 85 && pos.Y == 26 {
		t.Fatalf("anchor outside dodo viewport should be clamped/rejected, got %v", pos)
	}

	// Smaller host screen watching larger viewport: out-of-bounds anchor is rejected.
	scrSmall, mtSmall := newIMEAnchorMockScreen(t, 60, 20)
	snapSmallOut := makeBlankSnapshot(80, 24, imeAnchor{x: 70, y: 22, ok: true})
	renderFrame(scrSmall, snapSmallOut, nil, false)
	if pos := mtSmall.Pos(); pos.X == 70 || pos.Y == 22 {
		t.Fatalf("anchor beyond physical screen should be ignored, got %v", pos)
	}
}

func TestRenderFrameWithColorTtyRewritesAtomically(t *testing.T) {
	mt := vt.NewMockTerm(vt.MockOptSize{X: 80, Y: 24})
	rec := &writeRecordingTty{Tty: mt}
	colorTTY := tty.NewColorTty(rec)
	scr, err := tcell.NewTerminfoScreenFromTty(colorTTY, tcell.OptNegotiation(false))
	if err != nil {
		t.Fatal(err)
	}
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { scr.Fini() })

	// Discard init sequences.
	rec.takeWrites()

	snap := makeBlankSnapshot(80, 24, imeAnchor{x: 12, y: 7, ok: true})
	prev := renderFrame(scr, snap, nil, false)

	writes := rec.takeWrites()
	if len(writes) != 1 {
		t.Fatalf("expected 1 atomic Write on hidden-cursor frame, got %d (%q)", len(writes), writes)
	}
	wire := writes[0]
	if strings.Contains(wire, "\x1b[25;81H") {
		t.Fatalf("wire frame leaked bottom-right park coordinates: %q", wire)
	}
	if !strings.HasPrefix(wire, "\x1b[?2026h") || !strings.HasSuffix(wire, "\x1b[?2026l") {
		t.Fatalf("expected synchronized output envelope, got %q", wire)
	}
	if !strings.Contains(wire, "\x1b[8;13H\x1b[?25l") {
		t.Fatalf("expected anchor cursor inside sync frame, got %q", wire)
	}
	if pos := mt.Pos(); pos.X != 12 || pos.Y != 7 {
		t.Fatalf("mock term cursor at %v, want (12,7)", pos)
	}
	if mt.Backend().GetCursor().IsVisible() {
		t.Fatal("hidden cursor became visible")
	}

	// Incremental no-op frame (all rows equal) still flushes atomically with anchor intact.
	_ = renderFrame(scr, snap, prev, false)
	writes2 := rec.takeWrites()
	if len(writes2) != 1 {
		t.Fatalf("expected 1 atomic Write on idle frame, got %d", len(writes2))
	}
	if strings.Contains(writes2[0], "\x1b[25;81H") {
		t.Fatalf("idle frame leaked bottom-right park coordinates: %q", writes2[0])
	}
	if pos := mt.Pos(); pos.X != 12 || pos.Y != 7 {
		t.Fatalf("idle frame cursor at %v, want (12,7)", pos)
	}
}

func TestTerminalHiddenCursorIMEAnchorEndToEnd(t *testing.T) {
	app, _, mt, _ := newTestApp(t, 120, 36)
	p := app.mgr.FocusKind(core.PaneTerminal)
	app.SyncFocusWithActivePane()

	sess, err := terminal.StartBackendWithOptions(newNopTermBackend(), terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	p.Terms = []*core.TerminalTab{{Session: sess}}
	p.ActiveTab = 0

	// Initial draw sizes the terminal session to the pane's inner viewport.
	app.Draw()

	// Simulate Pi / Claude Code drawing CJK wide text with DECTCEM (?25l) hiding
	// the cursor and parking the hidden VT cursor right after "❯ 你好".
	sess.Feed([]byte("\x1b[2J\x1b[H\x1b[?25l\x1b[3;1H❯ 你好\x1b[7m \x1b[27m\x1b[3;7H"))
	if !sess.CursorHidden() {
		t.Fatal("expected session CursorHidden() == true")
	}
	app.Draw()

	wantX := p.BodyRect.X + 6
	wantY := p.BodyRect.Y + 2
	if pos := mt.Pos(); pos.X != vt.Col(wantX) || pos.Y != vt.Row(wantY) {
		t.Fatalf("live draw hidden cursor at %v, want (%d,%d)", pos, wantX, wantY)
	}
	if mt.Backend().GetCursor().IsVisible() {
		t.Fatal("expected host cursor to stay hidden")
	}

	// Second draw without VT changes hits the cell cache in drawTerminalPane
	// and must still anchor the IME at the hidden VT cursor.
	app.Draw()
	if pos := mt.Pos(); pos.X != vt.Col(wantX) || pos.Y != vt.Row(wantY) {
		t.Fatalf("cacheHit draw hidden cursor at %v, want (%d,%d)", pos, wantX, wantY)
	}

	// Focusing the sidebar clears the terminal pane's IME anchor.
	app.focus = FocusSidebar
	app.Draw()
	if pos := mt.Pos(); pos.X == vt.Col(wantX) && pos.Y == vt.Row(wantY) {
		t.Fatalf("sidebar focus should not keep terminal IME anchor at %v", pos)
	}

	// Opening a modal over a focused terminal pane also clears the IME anchor.
	app.SyncFocusWithActivePane()
	app.modalCtrl.openModal(&Modal{Title: "Palette", Items: []ModalItem{{Label: "Action"}}})
	app.Draw()
	if pos := mt.Pos(); pos.X == vt.Col(wantX) && pos.Y == vt.Row(wantY) {
		t.Fatalf("open modal should not keep terminal IME anchor at %v", pos)
	}
	app.modalCtrl.dismissAllModals()

	// Make underlying tiled pane cursor visible, then open a floating popup with
	// a hidden-cursor terminal: popup must clear the underlying visible cursor
	// and anchor at the floating terminal's hidden VT cursor.
	sess.Feed([]byte("\x1b[?25h"))
	app.Draw()
	if !mt.Backend().GetCursor().IsVisible() {
		t.Fatal("expected visible cursor after ?25h")
	}

	fp, err := app.mgr.OpenOrTogglePopup(core.PopupOptions{Title: "pi-popup"})
	if err != nil || fp == nil || fp.Pane == nil {
		t.Fatalf("OpenOrTogglePopup failed: %v", err)
	}
	popSess, err := terminal.StartBackendWithOptions(newNopTermBackend(), terminal.StartOptions{Width: 60, Height: 18})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { popSess.Close() })
	fp.Pane.Terms = []*core.TerminalTab{{Session: popSess}}
	fp.Pane.ActiveTab = 0
	app.Draw()

	popSess.Feed([]byte("\x1b[2J\x1b[H\x1b[?25l\x1b[4;1H❯ 拼音\x1b[4;7H"))
	app.Draw()
	if mt.Backend().GetCursor().IsVisible() {
		t.Fatal("floating popup with hidden cursor must clear underlying visible cursor")
	}
	popX := fp.Pane.BodyRect.X + 6
	popY := fp.Pane.BodyRect.Y + 3
	if pos := mt.Pos(); pos.X != vt.Col(popX) || pos.Y != vt.Row(popY) {
		t.Fatalf("floating popup IME anchor at %v, want (%d,%d)", pos, popX, popY)
	}
}

func TestAsyncClientSyncPreservesIMEAnchorWithMargin(t *testing.T) {
	// Client screen 100x30 is larger than 80x24 snapshot, so renderFrame returns previous == nil.
	// Subsequent enqueueSync() must still preserve the last IME anchor.
	scr, mt := newIMEAnchorMockScreen(t, 100, 30)
	c := &attachedClient{id: 1, screen: scr}
	c.startRenderLoop()
	t.Cleanup(func() { c.stopRenderLoop() })

	snap := makeBlankSnapshot(80, 24, imeAnchor{x: 15, y: 9, ok: true})
	c.enqueueFrame(snap, false)
	waitUntil(t, 2*time.Second, "async margin frame parks hidden cursor at IME anchor", func() bool {
		pos := mt.Pos()
		return pos.X == 15 && pos.Y == 9
	})

	// Move cursor elsewhere on mt, then trigger a sync without a new frame snapshot.
	tty, ok := scr.Tty()
	if !ok || tty == nil {
		t.Fatal("expected screen tty")
	}
	_, _ = fmt.Fprint(tty, "\x1b[30;100H")
	c.enqueueSync()
	waitUntil(t, 2*time.Second, "async sync restores last IME anchor when previous is nil", func() bool {
		pos := mt.Pos()
		return pos.X == 15 && pos.Y == 9
	})
}

func TestIndependentMultiClientIMEAnchorIsolation(t *testing.T) {
	dir := t.TempDir()
	scrA, mtA := newIMEAnchorMockScreen(t, 100, 30)
	scrB, mtB := newIMEAnchorMockScreen(t, 100, 30)

	cfg := config.Default()
	cfg.MultiClientMode = "independent"
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        dir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	t.Cleanup(func() { mgr.Close() })

	ws1 := mgr.Workspaces()[0]
	termPane := mgr.FocusKind(core.PaneTerminal)
	sess, err := terminal.StartBackendWithOptions(newNopTermBackend(), terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { sess.Close() })
	termPane.Terms = []*core.TerminalTab{{Session: sess}}
	termPane.ActiveTab = 0

	// Workspace 2 stays on Agent input (visible cursor).
	ws2, _ := mgr.CreateSharedWorkspace("agent-ws", core.PaneAgent)
	mgr.SwitchWorkspaceByID(ws1.ID)

	app := New(AppOptions{Manager: mgr, Config: cfg, Version: "test"})
	t.Cleanup(func() { app.Close() })
	app.ascii = false
	app.mirror = newMirrorScreen()
	clientA := &attachedClient{id: 1, screen: scrA, width: 100, height: 30}
	clientB := &attachedClient{id: 2, screen: scrB, width: 100, height: 30}
	app.mirror.add(clientA)
	app.mirror.add(clientB)
	app.screen = app.mirror
	app.setAttachedClientCount(2)

	viewA := app.ensureClientView(clientA)
	viewA.wsID = ws1.ID
	viewA.tabByWS[ws1.ID] = ws1.WorkspaceTab.ID
	viewA.focus = FocusTerminal

	viewB := app.ensureClientView(clientB)
	viewB.wsID = ws2.ID
	viewB.tabByWS[ws2.ID] = ws2.WorkspaceTab.ID
	viewB.focus = FocusAgentInput

	// Draw once so termPane lays out and resizes sess, then feed hidden-cursor agent output.
	app.drawIndependentClients()
	sess.Feed([]byte("\x1b[2J\x1b[H\x1b[?25l\x1b[5;1H❯ 中文\x1b[5;7H"))
	app.drawIndependentClients()

	// Client A (hidden-cursor terminal) should have hidden cursor parked at pane's VT cursor.
	var wantAX, wantAY int
	app.withClientView(clientA, func() {
		wantAX = termPane.BodyRect.X + 6
		wantAY = termPane.BodyRect.Y + 4
	})
	if posA := mtA.Pos(); posA.X != vt.Col(wantAX) || posA.Y != vt.Row(wantAY) {
		t.Fatalf("client A IME anchor at %v, want (%d,%d)", posA, wantAX, wantAY)
	}
	if mtA.Backend().GetCursor().IsVisible() {
		t.Fatal("client A cursor should stay hidden")
	}

	// Client B (agent input) must keep its visible cursor and not inherit client A's IME anchor.
	if !mtB.Backend().GetCursor().IsVisible() {
		t.Fatal("client B visible cursor should remain visible")
	}
	if posB := mtB.Pos(); posB.X == vt.Col(wantAX) && posB.Y == vt.Row(wantAY) {
		t.Fatalf("client B leaked client A's IME anchor: %v", posB)
	}
}
