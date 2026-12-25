package termctrl

import (
	"bytes"
	"errors"
	"sync"
	"testing"
	"time"

	"dodo/internal/terminal"
)

type syncWriter struct {
	mu  *sync.Mutex
	buf *bytes.Buffer
}

func (w *syncWriter) Write(p []byte) (int, error) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.buf.Write(p)
}

func TestTabStartupInputOverflowAndLifecycle(t *testing.T) {
	tab := &Tab{ID: 7, Title: "zsh"}
	tab.SetScope(1, 2, 3)
	if ws, wt, p := tab.TabScope(); ws != 1 || wt != 2 || p != 3 {
		t.Fatalf("TabScope = (%d,%d,%d), want (1,2,3)", ws, wt, p)
	}

	now := time.Now()
	tab.BeginStartup(now)
	if tab.IsDead() {
		t.Fatal("starting tab must not be dead")
	}

	var written bytes.Buffer
	var writeMu sync.Mutex
	sess := terminal.NewPipeSession(&syncWriter{mu: &writeMu, buf: &written}, 40, 10, nil)
	t.Cleanup(func() { sess.Close() })

	tab.VTMu.Lock()
	if !tab.StartingAtLocked().Equal(now) {
		t.Fatalf("StartingAtLocked mismatch")
	}
	if !tab.SendInputLocked(terminal.Key{Code: 'a', Text: "a"}, "") || !tab.SendInputLocked(terminal.Key{}, "bc") {
		t.Fatal("expected startup input accepted")
	}
	tab.CompleteStartupLocked(sess, nil)
	tab.VTMu.Unlock()

	if !tab.HasLiveSession() || tab.ActiveSession() != sess {
		t.Fatal("expected live session attached after CompleteStartupLocked")
	}
	deadline := time.Now().Add(2 * time.Second)
	var got string
	for time.Now().Before(deadline) {
		writeMu.Lock()
		got = written.String()
		writeMu.Unlock()
		if got == "abc" {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if got != "abc" {
		t.Fatalf("replayed startup input = %q, want %q", got, "abc")
	}

	// Overflow cancels entire pending batch.
	overflowTab := &Tab{}
	overflowTab.BeginStartup(time.Now())
	overflowTab.VTMu.Lock()
	for range MaxStartupPendingInputs {
		if !overflowTab.SendInputLocked(terminal.Key{Code: 'a'}, "") {
			overflowTab.VTMu.Unlock()
			t.Fatal("early startup input rejection")
		}
	}
	if overflowTab.SendInputLocked(terminal.Key{Code: 'b'}, "") || overflowTab.PendingInputLenLocked() != 0 {
		overflowTab.VTMu.Unlock()
		t.Fatal("overflow retained partial command")
	}
	overflowTab.CompleteStartupLocked(nil, errors.New("boom"))
	overflowTab.VTMu.Unlock()

	exited, code, err := overflowTab.ExitStatus()
	if !exited || code != 0 || err == nil || err.Error() != "boom" {
		t.Fatalf("ExitStatus = (%v,%d,%v), want (true,0,boom)", exited, code, err)
	}

	tab.SetTitleState("custom", true)
	if title, custom := tab.TitleSnapshot(); title != "custom" || !custom {
		t.Fatalf("TitleSnapshot = (%q,%v), want ('custom',true)", title, custom)
	}
	tab.SetExited(42, nil)
	if !tab.IsExited() || tab.LiveSessionToken() != nil {
		t.Fatal("expected exited tab with nil LiveSessionToken")
	}
}

func TestTabViewAndCopyOpsSnapshotSearchAndMouse(t *testing.T) {
	var written bytes.Buffer
	var writeMu sync.Mutex
	sess := terminal.NewPipeSession(&syncWriter{mu: &writeMu, buf: &written}, 40, 10, nil)
	t.Cleanup(func() { sess.Close() })

	tab := &Tab{
		ID:      1,
		Title:   "shell",
		Dir:     "/tmp",
		Session: sess,
	}
	tab.UnreadAlert.Store(true)

	hdr := tab.ViewHeaderSnapshot(false)
	if hdr.Title != "shell" || !hdr.UnreadAlert || hdr.Exited {
		t.Fatalf("unexpected header snapshot: %+v", hdr)
	}
	hdrCleared := tab.ViewHeaderSnapshot(true)
	if hdrCleared.UnreadAlert {
		t.Fatal("expected UnreadAlert cleared when clearUnread=true")
	}

	tab.VTMu.Lock()
	sess.Feed([]byte("  alpha beta gamma\r\n\x1b]8;id=doc1;https://dodo.dev\x1b\\Docs\x1b]8;;\x1b\\ end\r\n"))
	tab.VTMu.Unlock()

	r1 := tab.RenderFrame(RenderRequest{
		Width:      40,
		Height:     10,
		DrainBytes: DrainBudgetBytes,
	}, nil)
	if !r1.HasSession || r1.CacheHit || len(r1.Snapshot.Cells) != 400 {
		t.Fatalf("unexpected first RenderFrame: has=%v hit=%v cells=%d", r1.HasSession, r1.CacheHit, len(r1.Snapshot.Cells))
	}
	if got := tab.HyperlinkAt(1, 1); got != "https://dodo.dev" {
		t.Fatalf("HyperlinkAt(1,1) = %q, want https://dodo.dev", got)
	}

	r2 := tab.RenderFrame(RenderRequest{
		Width:        40,
		Height:       10,
		DrainBytes:   DrainBudgetBytes,
		CacheValid:   true,
		SessionToken: r1.SessionToken,
		FeedSeq:      r1.Snapshot.FeedSeq,
		CachedScroll: r1.Scroll,
		CachedSBLen:  r1.ScrollbackLen,
	}, r1.Snapshot.Cells)
	if !r2.CacheHit {
		t.Fatal("expected CacheHit=true on unchanged frame")
	}

	// Copy Mode state, motions, search (forward, backward, invalid regex fallback), selection, hints.
	st, ok := tab.CopyModeState()
	if !ok || st.Width != 40 || st.Height != 10 {
		t.Fatalf("CopyModeState = (%+v,%v)", st, ok)
	}
	if _, col, _, ok := tab.CopyWordMotion(CopyLineFirstNonBlank, 0, 0); !ok || col != 2 {
		t.Fatalf("CopyLineFirstNonBlank col=%d ok=%v, want 2", col, ok)
	}
	if _, col, _, ok := tab.CopyWordMotion(CopyWordForward, 0, 2); !ok || col != 8 {
		t.Fatalf("CopyWordForward col=%d ok=%v, want 8", col, ok)
	}
	if _, col, _, ok := tab.CopyWordMotion(CopyWordEnd, 0, 8); !ok || col != 11 {
		t.Fatalf("CopyWordEnd col=%d ok=%v, want 11", col, ok)
	}
	if _, col, _, ok := tab.CopyWordMotion(CopyWordBackward, 0, 13); !ok || col != 8 {
		t.Fatalf("CopyWordBackward col=%d ok=%v, want 8", col, ok)
	}
	if _, col, _, ok := tab.CopyWordMotion(CopyLineEnd, 0, 0); !ok || col != 17 {
		t.Fatalf("CopyLineEnd col=%d ok=%v, want 17", col, ok)
	}

	search := tab.SearchCopyMode("beta", 0, 0, false, false)
	if !search.HasSession || len(search.Matches) != 1 || search.Matches[0].StartCol != 8 {
		t.Fatalf("unexpected SearchCopyMode: %+v", search)
	}
	badRe := tab.SearchCopyMode("[unclosed", 0, 0, true, false)
	if badRe.RegexErr == "" {
		t.Fatal("expected RegexErr on invalid regex")
	}

	yanked := tab.ExtractCopySelection(terminal.CopySelectLine, 0, 0, 0, 0)
	if yanked != "  alpha beta gamma" {
		t.Fatalf("ExtractCopySelection = %q", yanked)
	}
	sel, selOK := tab.ExtractViewportSelectionRect(0, 0, 40, 10, 2, 0, 11, 0)
	if !selOK || sel != "alpha beta" {
		t.Fatalf("ExtractViewportSelectionRect = (%q,%v), want ('alpha beta',true)", sel, selOK)
	}
	hints, hOK := tab.SnapshotHints("/workspace")
	if !hOK || hints.CWD != "/tmp" || len(hints.Rows) != 10 || len(hints.Rows[1].OSC8Links) != 1 {
		t.Fatalf("unexpected SnapshotHints: %+v ok=%v", hints, hOK)
	}

	var wg sync.WaitGroup
	wg.Add(2)
	go func() {
		defer wg.Done()
		for range 40 {
			tab.FocusSession(r1.SessionToken)
			tab.BlurSession(r1.SessionToken)
			tab.ScrollBy(1, true)
			tab.ResetScroll()
		}
	}()
	go func() {
		defer wg.Done()
		for range 40 {
			_ = tab.RenderFrame(RenderRequest{Width: 40, Height: 10, DrainBytes: DrainBudgetBytes}, nil)
		}
	}()
	wg.Wait()
}
