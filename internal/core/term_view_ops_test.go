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
