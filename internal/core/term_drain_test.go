package core

import (
	"bytes"
	"context"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/inbox"
	"dodo/internal/terminal"
	"dodo/internal/workspace"
)

type pipeTermBackend struct {
	pr      *io.PipeReader
	pw      *io.PipeWriter
	closeCh chan struct{}
	once    sync.Once
}

func newPipeTermBackend(initialPayload []byte) *pipeTermBackend {
	pr, pw := io.Pipe()
	b := &pipeTermBackend{
		pr:      pr,
		pw:      pw,
		closeCh: make(chan struct{}),
	}
	if len(initialPayload) > 0 {
		go func() {
			_, _ = pw.Write(initialPayload)
		}()
	}
	return b
}

func (b *pipeTermBackend) Read(p []byte) (int, error)  { return b.pr.Read(p) }
func (b *pipeTermBackend) Write(p []byte) (int, error) { return len(p), nil }
func (b *pipeTermBackend) Resize(w, h int) error       { return nil }
func (b *pipeTermBackend) Wait() error {
	<-b.closeCh
	return nil
}
func (b *pipeTermBackend) Close() error {
	b.once.Do(func() {
		close(b.closeCh)
		_ = b.pw.Close()
		_ = b.pr.Close()
	})
	return nil
}
func (b *pipeTermBackend) Inspect(shell, title string) (terminal.Inspection, bool) {
	return terminal.Inspection{}, false
}

type mockTermWSBackend struct {
	*workspace.LocalBackend
	mu       sync.Mutex
	backends []*pipeTermBackend
	initial  []byte
}

func (m *mockTermWSBackend) StartTerminalWithOptions(_ context.Context, opts terminal.StartOptions) (*terminal.Session, error) {
	tb := newPipeTermBackend(m.initial)
	m.mu.Lock()
	m.backends = append(m.backends, tb)
	m.mu.Unlock()
	return terminal.StartBackendWithOptions(tb, opts)
}

func (m *mockTermWSBackend) lastBackend() *pipeTermBackend {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.backends) == 0 {
		return nil
	}
	return m.backends[len(m.backends)-1]
}

func TestStartupFirstByteNotLostAndBoundedBackpressureDrain(t *testing.T) {
	dir := t.TempDir()
	firstPacket := []byte("HELLO_FIRST_PACKET_12345\r\n")
	wsBackend := &mockTermWSBackend{
		LocalBackend: workspace.NewLocalBackend(),
		initial:      firstPacket,
	}

	var onTermCalls atomic.Int64
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:    dir,
		Config:  config.Default(),
		Backend: wsBackend,
		OnTermOutput: func() {
			onTermCalls.Add(1)
		},
	})
	defer mgr.Close()

	// UI attached mode: visible terminal stays buffered until UI drains in 64 KiB slices.
	mgr.SetUIAttached(true)
	p, err := mgr.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil || p == nil {
		t.Fatalf("expected split terminal pane: %v", err)
	}
	tab := p.ActiveTerminal()
	if tab == nil || tab.Session == nil {
		t.Fatal("expected live terminal session")
	}

	// Wait until the first packet is buffered or already signaled.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		if tab.Session.HasPendingOutput() {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	if !tab.Session.HasPendingOutput() {
		t.Fatal("expected first packet buffered in Session pending output queue")
	}

	// Drain inline like drawTerminalPane does and verify zero bytes were dropped.
	tab.VTMu.Lock()
	n, _ := tab.DrainOutputLocked(TermDrainBudgetBytes)
	cap1 := tab.Session.CaptureScreen(terminal.CaptureOptions{})
	tab.VTMu.Unlock()
	if n == 0 || !strings.Contains(cap1.Text, "HELLO_FIRST_PACKET_12345") {
		t.Fatalf("first packet lost: drained=%d text=%q", n, cap1.Text)
	}

	// Saturate beyond the 512 KiB backpressure limit (~650 KiB) in a background writer
	// and verify 64 KiB bounded drains unblock the writer cleanly and preserve tail marker.
	tb := wsBackend.lastBackend()
	line := bytes.Repeat([]byte("A"), 96)
	line = append(line, '\r', '\n')
	payload := bytes.Repeat(line, 6800) // ~666 KiB > 512 KiB high-water mark
	payload = append(payload, []byte("END_MARKER_700KB\r\n")...)

	writeDone := make(chan error, 1)
	go func() {
		_, err := tb.pw.Write(payload)
		writeDone <- err
	}()

	totalDrained := 0
	drainDeadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(drainDeadline) {
		tab.VTMu.Lock()
		got, more := tab.DrainOutputLocked(TermDrainBudgetBytes)
		tab.VTMu.Unlock()
		if got > TermDrainBudgetBytes {
			t.Fatalf("drain exceeded budget: got %d > %d", got, TermDrainBudgetBytes)
		}
		totalDrained += got
		if totalDrained >= len(payload) && !more {
			break
		}
		if got == 0 {
			time.Sleep(5 * time.Millisecond)
		}
	}

	select {
	case err := <-writeDone:
		if err != nil {
			t.Fatalf("writer failed: %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatalf("backpressured writer did not unblock after draining %d/%d bytes", totalDrained, len(payload))
	}

	tab.VTMu.Lock()
	cap2 := tab.Session.CaptureScreen(terminal.CaptureOptions{ScrollbackLines: 100})
	tab.VTMu.Unlock()
	if !strings.Contains(cap2.Text, "END_MARKER_700KB") {
		t.Fatalf("expected tail marker after bounded drain, got %q", cap2.Text)
	}
}

func TestBackgroundHiddenTabConsumesVTWithoutTriggeringForegroundNotify(t *testing.T) {
	dir := t.TempDir()
	wsBackend := &mockTermWSBackend{
		LocalBackend: workspace.NewLocalBackend(),
	}

	var onChangeCalls atomic.Int64
	var onTermCalls atomic.Int64
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:    dir,
		Config:  config.Default(),
		Backend: wsBackend,
		OnChange: func() {
			onChangeCalls.Add(1)
		},
		OnTermOutput: func() {
			onTermCalls.Add(1)
		},
	})
	defer mgr.Close()

	mgr.SetUIAttached(true)
	p, err := mgr.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil || p == nil {
		t.Fatalf("expected split terminal pane: %v", err)
	}
	tab := p.ActiveTerminal()
	tb := wsBackend.lastBackend()

	// Hide the terminal pane so it stays alive in background.
	if err := mgr.HidePane(p.ID); err != nil {
		t.Fatalf("HidePane failed: %v", err)
	}

	// Wait for initial async workspace setup (e.g. Files tree warmup) so any
	// subsequent OnChange can only come from the hidden terminal output below.
	mgr.bgWG.Wait()

	// Reset counters after structural HidePane change.
	onChangeCalls.Store(0)
	onTermCalls.Store(0)

	// Emit output into the hidden terminal.
	if _, err := tb.pw.Write([]byte("HIDDEN_BG_OUTPUT_OK\r\n")); err != nil {
		t.Fatalf("write failed: %v", err)
	}

	// Background drain loop must consume into VT so FeedSeq advances & capture sees it.
	deadline := time.Now().Add(2 * time.Second)
	seen := false
	for time.Now().Before(deadline) {
		tab.VTMu.Lock()
		cap := tab.Session.CaptureScreen(terminal.CaptureOptions{})
		tab.VTMu.Unlock()
		if strings.Contains(cap.Text, "HIDDEN_BG_OUTPUT_OK") {
			seen = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !seen {
		t.Fatal("background drain loop did not consume hidden terminal output into VT")
	}

	if got := onTermCalls.Load(); got != 0 {
		t.Fatalf("hidden terminal must not trigger foreground OnTermOutput, got %d", got)
	}
	if got := onChangeCalls.Load(); got != 0 {
		t.Fatalf("hidden terminal must not trigger foreground OnChange, got %d", got)
	}
}

func TestOSCNotificationDuringConcurrentSnapshotAndWritersDoesNotDeadlock(t *testing.T) {
	dir := t.TempDir()
	wsBackend := &mockTermWSBackend{
		LocalBackend: workspace.NewLocalBackend(),
	}
	cfg := config.Default()
	tBool := true
	cfg.TerminalNotificationsInbox = &tBool

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:    dir,
		Config:  cfg,
		Backend: wsBackend,
	})
	defer mgr.Close()

	mgr.SetUIAttached(true)
	p := mgr.FocusKind(PaneTerminal)
	if p == nil {
		t.Fatal("expected terminal pane")
	}
	tb := wsBackend.lastBackend()

	done := make(chan struct{})
	var wg sync.WaitGroup

	// Writer hammering m.mu.Lock() to provoke RWMutex writer-priority deadlock
	// if VT.Write callbacks ever recursively acquire m.mu.RLock().
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 80; i++ {
			mgr.SetWorkspaceBranch(1, "main")
			time.Sleep(time.Millisecond)
		}
	}()

	// Concurrent snapshot/list/capture callers while OSC 9/99/777 bursts arrive.
	wg.Add(1)
	go func() {
		defer wg.Done()
		for i := 0; i < 40; i++ {
			_ = mgr.DumpWorkbenchSnapshot(nil)
			_ = mgr.Kernel().SnapshotWorkspaces("", "")
			_, _ = mgr.Kernel().CapturePaneEnriched(KernelCaptureRequest{Target: "term"}, 0, "")
		}
	}()

	// Emit OSC 9, 99, 777 notifications into the PTY stream.
	wg.Add(1)
	go func() {
		defer wg.Done()
		burst := []byte("\x1b]9;Build complete\x07\x1b]777;notify;Tests;All passed\x07\x1b]99;i=1:p=title;Deploy\x1b\\\x1b]99;i=1:p=body;Live\x1b\\")
		for i := 0; i < 20; i++ {
			if _, err := tb.pw.Write(burst); err != nil {
				return
			}
			time.Sleep(2 * time.Millisecond)
		}
	}()

	go func() {
		wg.Wait()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatal("deadlock detected during concurrent OSC notifications, snapshots, and writers")
	}

	// Verify notifications actually arrived asynchronously in Inbox.
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		mgr.DrainAllTerminals(DefaultTerminalDrainBytes)
		msgs := mgr.ListInbox(inbox.Filter{Limit: 10})
		if len(msgs) > 0 {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("expected OSC notifications to be posted asynchronously to Inbox")
}

func TestVisibleToHiddenTransitionWithPendingOutputDoesNotStall(t *testing.T) {
	dir := t.TempDir()
	wsBackend := &mockTermWSBackend{
		LocalBackend: workspace.NewLocalBackend(),
	}
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:    dir,
		Config:  config.Default(),
		Backend: wsBackend,
	})
	defer mgr.Close()

	mgr.SetUIAttached(true)
	p, err := mgr.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil || p == nil {
		t.Fatalf("expected split terminal pane: %v", err)
	}
	tab := p.ActiveTerminal()
	tb := wsBackend.lastBackend()

	// Write output while pane is visible so outPending flips false->true BEFORE
	// any UI frame drains it.
	if _, err := tb.pw.Write([]byte("VISIBLE_BEFORE_HIDE\r\n")); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !tab.Session.HasPendingOutput() {
		time.Sleep(5 * time.Millisecond)
	}
	if !tab.Session.HasPendingOutput() {
		t.Fatal("expected output pending before hiding pane")
	}

	// Hide pane WITHOUT draining it first; then blast >600 KiB (>512 KiB buffer).
	if err := mgr.HidePane(p.ID); err != nil {
		t.Fatalf("HidePane failed: %v", err)
	}
	line := append(bytes.Repeat([]byte("Z"), 96), '\r', '\n')
	payload := bytes.Repeat(line, 6400)
	payload = append(payload, []byte("AFTER_HIDE_MARKER\r\n")...)

	writeDone := make(chan error, 1)
	go func() {
		_, err := tb.pw.Write(payload)
		writeDone <- err
	}()

	select {
	case err := <-writeDone:
		if err != nil {
			t.Fatalf("writer error: %v", err)
		}
	case <-time.After(10 * time.Second):
		t.Fatal("hidden terminal stalled at 512 KiB backpressure after visible->hidden transition")
	}

	seen := false
	endDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(endDeadline) {
		tab.VTMu.Lock()
		cap := tab.Session.CaptureScreen(terminal.CaptureOptions{ScrollbackLines: 50})
		tab.VTMu.Unlock()
		if strings.Contains(cap.Text, "AFTER_HIDE_MARKER") {
			seen = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !seen {
		t.Fatal("background drain did not deliver AFTER_HIDE_MARKER")
	}
}

func TestBackgroundDrainTracksDirtyTabsWithoutFullScan(t *testing.T) {
	dir := t.TempDir()
	wsBackend := &mockTermWSBackend{
		LocalBackend: workspace.NewLocalBackend(),
	}
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:    dir,
		Config:  config.Default(),
		Backend: wsBackend,
	})
	defer mgr.Close()

	mgr.SetUIAttached(true)
	// When no tab is marked dirty, collectBackgroundDrainTargets returns nil immediately.
	if targets := mgr.termDrain.collectTargets(); len(targets) != 0 {
		t.Fatalf("expected empty drain targets when no dirty tabs, got %d", len(targets))
	}

	p, err := mgr.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil || p == nil {
		t.Fatalf("expected split terminal pane: %v", err)
	}
	tab := p.ActiveTerminal()
	tb := wsBackend.lastBackend()

	// Output arriving while visible marks the tab dirty and stays queued in dirtyDrainTabs
	// even if collected before hiding.
	if _, err := tb.pw.Write([]byte("DIRTY_BEFORE_HIDE\r\n")); err != nil {
		t.Fatalf("write failed: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !tab.Session.HasPendingOutput() {
		time.Sleep(5 * time.Millisecond)
	}
	if got := mgr.termDrain.collectTargets(); len(got) != 0 {
		t.Fatalf("visible tab should not be drained by background worker, got %d", len(got))
	}

	// Hide pane and blast >128 KiB so multi-chunk draining must re-mark tab dirty.
	if err := mgr.HidePane(p.ID); err != nil {
		t.Fatalf("HidePane failed: %v", err)
	}
	chunk := bytes.Repeat([]byte("D"), 96)
	chunk = append(chunk, '\r', '\n')
	payload := bytes.Repeat(chunk, 1500)
	payload = append(payload, []byte("DIRTY_MULTICHUNK_END\r\n")...)
	go func() {
		_, _ = tb.pw.Write(payload)
	}()

	seen := false
	endDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(endDeadline) {
		tab.VTMu.Lock()
		cap := tab.Session.CaptureScreen(terminal.CaptureOptions{ScrollbackLines: 50})
		tab.VTMu.Unlock()
		if strings.Contains(cap.Text, "DIRTY_MULTICHUNK_END") {
			seen = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !seen {
		t.Fatal("dirty-tab background drain did not deliver DIRTY_MULTICHUNK_END")
	}
}

func TestTerminalEventPriorityAndDropCounters(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Block the worker briefly so both queues accumulate deterministically.
	release := make(chan struct{})
	entered := make(chan struct{})
	mgr.termEvents.Enqueue(func() {
		close(entered)
		<-release
	})
	<-entered

	var mu sync.Mutex
	var order []string
	record := func(tag string) func() {
		return func() {
			mu.Lock()
			order = append(order, tag)
			mu.Unlock()
		}
	}

	// Fill low-priority queue beyond capacity (256) to verify drop accounting.
	for i := 0; i < 300; i++ {
		mgr.termEvents.Enqueue(record("low"))
	}
	mgr.termEvents.EnqueueHigh(record("high-1"))
	mgr.termEvents.EnqueueHigh(record("high-2"))
	close(release)
	mgr.termEvents.Stop()

	highDrops, lowDrops := mgr.TermEventDrops()
	if highDrops != 0 {
		t.Fatalf("highDrops = %d, want 0", highDrops)
	}
	if lowDrops == 0 {
		t.Fatal("expected lowDrops > 0 after overflowing low-priority queue")
	}
	if len(order) < 2 || order[0] != "high-1" || order[1] != "high-2" {
		t.Fatalf("expected high-priority events to run before queued low events, got prefix %v", order[:min(5, len(order))])
	}
}
