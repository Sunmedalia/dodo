package core

import (
	"bytes"
	"sync"
	"testing"

	"dodo/internal/terminal"
)

func TestTerminalTabViewOpsLockSafeSnapshotSearchAndMouse(t *testing.T) {
	var written bytes.Buffer
	var writeMu sync.Mutex
	sess := terminal.NewPipeSession(&syncWriter{mu: &writeMu, buf: &written}, 40, 10, nil)
	t.Cleanup(func() { sess.Close() })

	tab := &TerminalTab{
		ID:      1,
		Title:   "shell",
		Dir:     "/tmp",
		Session: sess,
	}
	tab.UnreadAlert.Store(true)

	// 1. Header snapshot reads and clears unread alert safely.
	hdr := tab.ViewHeaderSnapshot(false)
	if hdr.Title != "shell" || !hdr.UnreadAlert || hdr.Exited {
		t.Fatalf("unexpected header snapshot: %+v", hdr)
	}
	hdrCleared := tab.ViewHeaderSnapshot(true)
	if hdrCleared.UnreadAlert {
		t.Fatalf("expected UnreadAlert cleared when clearUnread=true")
	}

	// 2. Feed content with OSC 8 link and verify RenderFrame + cache hit + HyperlinkAt.
	tab.VTMu.Lock()
	sess.Feed([]byte("alpha beta\r\n\x1b]8;id=doc1;https://dodo.dev\x1b\\Docs\x1b]8;;\x1b\\ end\r\n"))
	tab.VTMu.Unlock()

	var cellsBuf []terminal.SnapshotCell
	r1 := tab.RenderFrame(TermRenderRequest{
		Width:      40,
		Height:     10,
		DrainBytes: TermDrainBudgetBytes,
	}, cellsBuf)
	if !r1.HasSession || r1.CacheHit || len(r1.Snapshot.Cells) != 400 {
		t.Fatalf("unexpected first RenderFrame: has=%v hit=%v cells=%d", r1.HasSession, r1.CacheHit, len(r1.Snapshot.Cells))
	}
	if r1.Snapshot.Cells[0].Content != "a" {
		t.Fatalf("expected cell[0]='a', got %q", r1.Snapshot.Cells[0].Content)
	}
	if got := tab.HyperlinkAt(1, 1); got != "https://dodo.dev" {
		t.Fatalf("HyperlinkAt(1,1) = %q, want https://dodo.dev", got)
	}

	// Second frame with matching token/seq/scroll hits cache without re-snapshotting.
	r2 := tab.RenderFrame(TermRenderRequest{
		Width:        40,
		Height:       10,
		DrainBytes:   TermDrainBudgetBytes,
		CacheValid:   true,
		SessionToken: r1.SessionToken,
		FeedSeq:      r1.Snapshot.FeedSeq,
		CachedScroll: r1.Scroll,
		CachedSBLen:  r1.ScrollbackLen,
	}, r1.Snapshot.Cells)
	if !r2.CacheHit {
		t.Fatal("expected CacheHit=true on unchanged frame")
	}

	// 3. Copy mode search, word motion, selection extraction, and hint snapshot.
	search := tab.SearchCopyMode("beta", 0, 0, false, false)
	if !search.HasSession || len(search.Matches) != 1 || search.Matches[0].AbsRow != 0 || search.Matches[0].StartCol != 6 {
		t.Fatalf("unexpected SearchCopyMode result: %+v", search)
	}
	row, col, _, ok := tab.CopyWordMotion(TermCopyWordForward, 0, 0)
	if !ok || row != 0 || col != 6 {
		t.Fatalf("CopyWordMotion(forward) = (%d,%d,%v), want (0,6,true)", row, col, ok)
	}
	yanked := tab.ExtractCopySelection(terminal.CopySelectLine, 0, 0, 0, 0)
	if yanked != "alpha beta" {
		t.Fatalf("ExtractCopySelection(line) = %q, want %q", yanked, "alpha beta")
	}
	sel, selOK := tab.ExtractViewportSelection(Rect{X: 0, Y: 0, W: 40, H: 10}, 0, 0, 9, 0)
	if !selOK || sel != "alpha beta" {
		t.Fatalf("ExtractViewportSelection = (%q,%v), want ('alpha beta',true)", sel, selOK)
	}
	hints, hOK := tab.SnapshotHints("/workspace")
	if !hOK || len(hints.Rows) != 10 || len(hints.Rows[1].OSC8Links) != 1 || hints.Rows[1].OSC8Links[0].URL != "https://dodo.dev" {
		t.Fatalf("unexpected SnapshotHints: ok=%v rows=%d", hOK, len(hints.Rows))
	}

	// 4. Focus/Blur and ScrollBy are race-safe under concurrent RenderFrame.
	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			tab.FocusSession(r1.SessionToken)
			tab.BlurSession(r1.SessionToken)
			tab.ScrollBy(1, true)
			tab.ResetScroll()
		}
	}()
	go func() {
		defer wg.Done()
		for i := 0; i < 50; i++ {
			_ = tab.RenderFrame(TermRenderRequest{Width: 40, Height: 10, DrainBytes: TermDrainBudgetBytes}, nil)
		}
	}()
	wg.Wait()
}

type syncWriter struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func TestKernelClearUnreadAlertOnFocusAndTabSwitch(t *testing.T) {
	mgr, k := newKernelTestManager(t)

	// Locate the initial terminal pane (or split one if workspace starts without one).
	var termPane *Pane
	mgr.mu.Lock()
	ws := mgr.activeWorkspaceLocked()
	for _, p := range ws.Panes {
		if p != nil && p.Kind == PaneTerminal {
			termPane = p
			break
		}
	}
	if termPane == nil {
		mgr.mu.Unlock()
		info, err := k.SplitPane(KernelSplitOptions{Kind: PaneTerminal, Axis: SplitHorizontal})
		if err != nil {
			t.Fatalf("SplitPane terminal: %v", err)
		}
		mgr.mu.Lock()
		termPane = ws.Panes[info.PaneID]
	}

	var buf1, buf2 bytes.Buffer
	var mu1, mu2 sync.Mutex
	sess1 := terminal.NewPipeSession(&syncWriter{mu: &mu1, buf: &buf1}, 80, 24, nil)
	sess2 := terminal.NewPipeSession(&syncWriter{mu: &mu2, buf: &buf2}, 80, 24, nil)
	t.Cleanup(func() {
		sess1.Close()
		sess2.Close()
	})
	tab1 := &TerminalTab{ID: 101, Title: "sh1", Dir: ws.Root, Session: sess1}
	tab2 := &TerminalTab{ID: 102, Title: "sh2", Dir: ws.Root, Session: sess2}
	tab1.UnreadAlert.Store(true)
	tab2.UnreadAlert.Store(true)
	termPane.Terms = []*TerminalTab{tab1, tab2}
	termPane.ActiveTab = 0
	targetUID := termPane.UID
	mgr.mu.Unlock()

	// 1. Blur (focused=false) must NOT clear UnreadAlert on active tab1.
	if err := k.SendTerminalFocus(targetUID, false); err != nil {
		t.Fatalf("SendTerminalFocus(false): %v", err)
	}
	if !tab1.UnreadAlert.Load() {
		t.Fatal("SendTerminalFocus(false) must preserve UnreadAlert")
	}

	// 2. Focus (focused=true) clears UnreadAlert atomically on active tab1, leaving tab2 untouched.
	if err := k.SendTerminalFocus(targetUID, true); err != nil {
		t.Fatalf("SendTerminalFocus(true): %v", err)
	}
	if tab1.UnreadAlert.Load() {
		t.Fatal("SendTerminalFocus(true) must clear UnreadAlert on active tab")
	}
	if !tab2.UnreadAlert.Load() {
		t.Fatal("SendTerminalFocus(true) must not clear UnreadAlert on inactive tab2")
	}

	// 3. SwitchTerminalTab to tab index 1 clears UnreadAlert atomically on tab2.
	if err := k.SwitchTerminalTab(targetUID, 1); err != nil {
		t.Fatalf("SwitchTerminalTab(1): %v", err)
	}
	if tab2.UnreadAlert.Load() {
		t.Fatal("SwitchTerminalTab(1) must clear UnreadAlert on newly activated tab2")
	}
	tabs, err := k.ListTerminalTabs(targetUID)
	if err != nil {
		t.Fatalf("ListTerminalTabs: %v", err)
	}
	if len(tabs) != 2 || tabs[0].UnreadAlert || tabs[1].UnreadAlert || !tabs[1].Active {
		t.Fatalf("unexpected ListTerminalTabs after focus & switch: %+v", tabs)
	}
}
