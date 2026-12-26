package termctrl

import (
	"bytes"
	"io"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/terminal"
)

type pipeTermBackend struct {
	pr      *io.PipeReader
	pw      *io.PipeWriter
	closeCh chan struct{}
	once    sync.Once
}

func newPipeTermBackend(initial []byte) *pipeTermBackend {
	pr, pw := io.Pipe()
	b := &pipeTermBackend{
		pr:      pr,
		pw:      pw,
		closeCh: make(chan struct{}),
	}
	if len(initial) > 0 {
		go func() {
			_, _ = pw.Write(initial)
		}()
	}
	return b
}

func (b *pipeTermBackend) Read(p []byte) (int, error)  { return b.pr.Read(p) }
func (b *pipeTermBackend) Write(p []byte) (int, error) { return len(p), nil }
func (b *pipeTermBackend) Resize(w, h int) error       { return nil }
func (b *pipeTermBackend) Wait() error                 { <-b.closeCh; return nil }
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

type mockDrainHost struct {
	mu                sync.RWMutex
	tabs              []DrainTab
	visible           map[DrainTab]bool
	closed            atomic.Bool
	extHandler        atomic.Bool
	termOutputCalls   atomic.Int64
	changeCalls       atomic.Int64
	paneOutputCalls   atomic.Int64
	extNotifyCalls    atomic.Int64
	fullScanCalls     atomic.Int64
	dirtyCollectCalls atomic.Int64
	onHostCall        func(method string)
}

func newMockDrainHost() *mockDrainHost {
	return &mockDrainHost{
		visible: make(map[DrainTab]bool),
	}
}

func (h *mockDrainHost) addTab(tab DrainTab, visible bool) {
	h.mu.Lock()
	h.tabs = append(h.tabs, tab)
	h.visible[tab] = visible
	h.mu.Unlock()
}

func (h *mockDrainHost) setVisible(tab DrainTab, visible bool) {
	h.mu.Lock()
	h.visible[tab] = visible
	h.mu.Unlock()
}

func (h *mockDrainHost) hook(method string) {
	if h.onHostCall != nil {
		h.onHostCall(method)
	}
}

func (h *mockDrainHost) IsClosed() bool {
	return h.closed.Load()
}

func (h *mockDrainHost) IsTabVisible(wsID, paneID int, tab DrainTab) bool {
	h.hook("IsTabVisible")
	h.mu.RLock()
	defer h.mu.RUnlock()
	return h.visible[tab]
}

func (h *mockDrainHost) EmitTermOutput() {
	h.hook("EmitTermOutput")
	h.termOutputCalls.Add(1)
}

func (h *mockDrainHost) EmitChange() {
	h.hook("EmitChange")
	h.changeCalls.Add(1)
}

func (h *mockDrainHost) PublishPaneOutput(wsID, wsTabID, paneID int) {
	h.hook("PublishPaneOutput")
	h.paneOutputCalls.Add(1)
}

func (h *mockDrainHost) HasExternalDataReadyHandler() bool {
	return h.extHandler.Load()
}

func (h *mockDrainHost) NotifyExternalDataReady() bool {
	h.hook("NotifyExternalDataReady")
	if h.extHandler.Load() {
		h.extNotifyCalls.Add(1)
		return true
	}
	return false
}

func (h *mockDrainHost) AllTerminalTabs() []DrainTab {
	h.hook("AllTerminalTabs")
	h.mu.RLock()
	defer h.mu.RUnlock()
	return append([]DrainTab(nil), h.tabs...)
}

func (h *mockDrainHost) PendingTerminalTabs(_ string) []DrainTab {
	h.hook("PendingTerminalTabs")
	h.mu.RLock()
	defer h.mu.RUnlock()
	var out []DrainTab
	for _, tab := range h.tabs {
		if tab != nil && tab.HasPendingOutput() {
			out = append(out, tab)
		}
	}
	return out
}

func (h *mockDrainHost) ResolvePendingTarget(_ string) (DrainTarget, bool) {
	h.hook("ResolvePendingTarget")
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, tab := range h.tabs {
		if tab != nil && tab.HasPendingOutput() {
			wsID, tabID, paneID := tab.TabScope()
			return DrainTarget{
				WorkspaceID: wsID,
				TabID:       tabID,
				PaneID:      paneID,
				Tab:         tab,
			}, true
		}
	}
	return DrainTarget{}, false
}

func (h *mockDrainHost) CollectAllPendingTargets(uiAttached bool) ([]DrainTarget, []DrainTab) {
	h.hook("CollectAllPendingTargets")
	h.fullScanCalls.Add(1)
	h.mu.RLock()
	defer h.mu.RUnlock()
	var targets []DrainTarget
	var requeue []DrainTab
	for _, tab := range h.tabs {
		if tab == nil || !tab.HasPendingOutput() {
			continue
		}
		if uiAttached && h.visible[tab] {
			requeue = append(requeue, tab)
			continue
		}
		wsID, tabID, paneID := tab.TabScope()
		targets = append(targets, DrainTarget{
			WorkspaceID: wsID,
			TabID:       tabID,
			PaneID:      paneID,
			Tab:         tab,
		})
	}
	return targets, requeue
}

func (h *mockDrainHost) CollectDirtyTargets(dirty []DrainTab, uiAttached bool) ([]DrainTarget, []DrainTab) {
	h.hook("CollectDirtyTargets")
	h.dirtyCollectCalls.Add(1)
	h.mu.RLock()
	defer h.mu.RUnlock()
	var targets []DrainTarget
	var requeue []DrainTab
	for _, tab := range dirty {
		if tab == nil || !tab.HasPendingOutput() {
			continue
		}
		if uiAttached && h.visible[tab] {
			requeue = append(requeue, tab)
			continue
		}
		wsID, tabID, paneID := tab.TabScope()
		targets = append(targets, DrainTarget{
			WorkspaceID: wsID,
			TabID:       tabID,
			PaneID:      paneID,
			Tab:         tab,
		})
	}
	return targets, requeue
}

type lockTrackingTab struct {
	vtHeld atomic.Bool
	chunks int
}

func (l *lockTrackingTab) DrainOutput(maxBytes int) (int, bool) {
	l.vtHeld.Store(true)
	defer l.vtHeld.Store(false)
	if l.chunks <= 0 {
		return 0, false
	}
	l.chunks--
	return 16, l.chunks > 0
}

func (l *lockTrackingTab) FlushOutput(chunkBytes, maxChunks int) (int, bool) {
	l.vtHeld.Store(true)
	defer l.vtHeld.Store(false)
	total := 0
	for i := 0; i < maxChunks && l.chunks > 0; i++ {
		l.chunks--
		total += 16
	}
	return total, l.chunks > 0
}

func (l *lockTrackingTab) HasPendingOutput() bool {
	l.vtHeld.Store(true)
	defer l.vtHeld.Store(false)
	return l.chunks > 0
}

func (l *lockTrackingTab) TabScope() (int, int, int) {
	return 1, 2, 3
}

// TestDrainCoordinatorStrictLockOrder verifies that no synchronous drain/flush
// path ever invokes a DrainHost method while holding a tab's VTMu lock.
func TestDrainCoordinatorStrictLockOrder(t *testing.T) {
	tab := &lockTrackingTab{chunks: 5}
	host := newMockDrainHost()
	host.onHostCall = func(method string) {
		if tab.vtHeld.Load() {
			t.Errorf("lock-order violation: DrainHost.%s invoked while tab VTMu was held", method)
		}
	}
	host.addTab(tab, false)
	coord := NewDrainCoordinator(host)
	defer func() {
		host.closed.Store(true)
		coord.StopBackground()
		coord.StopHeadlessDrainer()
	}()

	if !coord.HasPendingOutput() {
		t.Fatal("expected pending output")
	}
	coord.MarkDirty(tab)
	if targets := coord.CollectTargets(); len(targets) != 1 {
		t.Fatalf("expected 1 target, got %d", len(targets))
	}
	if n, more := coord.DrainTab(1, 2, 3, tab, DrainBudgetBytes); n == 0 || !more {
		t.Fatalf("DrainTab = (%d,%v), want (>0,true)", n, more)
	}
	if ok, more := coord.DrainReadyTab(tab); !ok || !more {
		t.Fatalf("DrainReadyTab = (%v,%v), want (true,true)", ok, more)
	}
	coord.FlushTarget("term")
	tab.chunks = 2
	coord.FlushAll("")
	tab.chunks = 2
	coord.FlushTab(tab)
	tab.chunks = 1
	coord.DrainAll(DefaultDrainBytes)
}

func startPipeTab(t *testing.T, coord *DrainCoordinator, wsID, wsTabID, paneID int, initial []byte) (*Tab, *pipeTermBackend) {
	t.Helper()
	tb := newPipeTermBackend(initial)
	tab := &Tab{ID: 1, Title: "shell"}
	tab.SetScope(wsID, wsTabID, paneID)
	sess, err := terminal.StartBackendWithOptions(tb, terminal.StartOptions{
		Width:  80,
		Height: 24,
		OnDataReady: func() {
			coord.OnDataReady(wsID, paneID, tab)
		},
	})
	if err != nil {
		t.Fatalf("StartBackendWithOptions: %v", err)
	}
	tab.VTMu.Lock()
	tab.Session = sess
	tab.VTMu.Unlock()
	t.Cleanup(func() {
		sess.Close()
		_ = tb.Close()
	})
	return tab, tb
}

func TestDrainCoordinatorVisibleVsHidden(t *testing.T) {
	host := newMockDrainHost()
	coord := NewDrainCoordinator(host)
	defer func() {
		host.closed.Store(true)
		coord.StopBackground()
		coord.StopHeadlessDrainer()
	}()

	coord.SetUIAttached(true)
	tab, tb := startPipeTab(t, coord, 1, 2, 3, nil)
	host.addTab(tab, true)

	// 1. Visible tab in UI-attached mode triggers EmitTermOutput and stays buffered.
	if _, err := tb.pw.Write([]byte("VISIBLE_HELLO\r\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && (!tab.HasPendingOutput() || host.termOutputCalls.Load() == 0) {
		time.Sleep(5 * time.Millisecond)
	}
	if !tab.HasPendingOutput() {
		t.Fatal("expected pending output for visible tab")
	}
	if got := coord.CollectTargets(); len(got) != 0 {
		t.Fatalf("visible tab must not be collected for background drain, got %d", len(got))
	}
	if host.termOutputCalls.Load() == 0 {
		t.Fatal("expected EmitTermOutput for visible tab")
	}

	// 2. Transition visible -> hidden without prior drain, then push >600 KiB.
	host.termOutputCalls.Store(0)
	host.changeCalls.Store(0)
	host.setVisible(tab, false)
	coord.NudgeIfStarted()

	line := append(bytes.Repeat([]byte("X"), 96), '\r', '\n')
	payload := bytes.Repeat(line, 6400)
	payload = append(payload, []byte("HIDDEN_TAIL_OK\r\n")...)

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
		t.Fatal("hidden terminal stalled at 512 KiB backpressure")
	}

	seen := false
	// Under race instrumentation a large VT update may take several seconds.
	// Bound both time without progress and the overall wait.
	endDeadline := time.Now().Add(15 * time.Second)
	stalledAt := time.Now().Add(5 * time.Second)
	progress := host.paneOutputCalls.Load()
	for time.Now().Before(endDeadline) && time.Now().Before(stalledAt) {
		if n := host.paneOutputCalls.Load(); n != progress {
			progress = n
			stalledAt = time.Now().Add(5 * time.Second)
		}
		tab.VTMu.Lock()
		cap := tab.Session.CaptureScreen(terminal.CaptureOptions{ScrollbackLines: 50})
		tab.VTMu.Unlock()
		if strings.Contains(cap.Text, "HIDDEN_TAIL_OK") {
			seen = true
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if !seen {
		t.Fatal("background drain did not deliver HIDDEN_TAIL_OK")
	}
	if got := host.termOutputCalls.Load(); got != 0 {
		t.Fatalf("hidden background drain must not emit foreground term output, got %d", got)
	}
	if got := host.changeCalls.Load(); got != 0 {
		t.Fatalf("hidden background drain must not emit foreground change, got %d", got)
	}
	if host.paneOutputCalls.Load() == 0 {
		t.Fatal("expected PublishPaneOutput calls from background drain")
	}
}

func TestDrainCoordinatorDirtyScanFlushAndHeadless(t *testing.T) {
	host := newMockDrainHost()
	coord := NewDrainCoordinator(host)
	defer func() {
		host.closed.Store(true)
		coord.StopBackground()
		coord.StopHeadlessDrainer()
		// Verify double-stop is idempotent.
		coord.StopBackground()
		coord.StopHeadlessDrainer()
	}()

	coord.SetUIAttached(true)
	if targets := coord.CollectTargets(); len(targets) != 0 {
		t.Fatalf("expected 0 targets when clean, got %d", len(targets))
	}
	if host.fullScanCalls.Load() != 0 {
		t.Fatalf("expected 0 full scans when clean, got %d", host.fullScanCalls.Load())
	}

	tab, tb := startPipeTab(t, coord, 2, 4, 6, nil)
	host.addTab(tab, true)

	if _, err := tb.pw.Write([]byte("FLUSH_TARGET_DATA\r\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && !tab.HasPendingOutput() {
		time.Sleep(5 * time.Millisecond)
	}
	if !coord.HasPendingOutput() {
		t.Fatal("expected HasPendingOutput() = true")
	}

	// FlushTarget drains without holding host lock and emits pane output + change.
	coord.FlushTarget("term")
	if host.paneOutputCalls.Load() == 0 || host.changeCalls.Load() == 0 {
		t.Fatalf("expected FlushTarget to publish output & change, got out=%d chg=%d",
			host.paneOutputCalls.Load(), host.changeCalls.Load())
	}

	// Detaching UI triggers dirtyScan full scan on next drain.
	coord.SetUIAttached(false)
	deadline = time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) && host.fullScanCalls.Load() == 0 {
		time.Sleep(5 * time.Millisecond)
	}
	if host.fullScanCalls.Load() == 0 {
		t.Fatal("expected SetUIAttached(true->false) to schedule full scan")
	}

	// SignalHeadlessReady routes to external handler when installed, else headless drainer.
	host.extHandler.Store(true)
	coord.SignalHeadlessReady()
	if host.extNotifyCalls.Load() != 1 {
		t.Fatalf("expected NotifyExternalDataReady=1, got %d", host.extNotifyCalls.Load())
	}

	host.extHandler.Store(false)
	if _, err := tb.pw.Write([]byte("HEADLESS_DRAIN_OK\r\n")); err != nil {
		t.Fatalf("write: %v", err)
	}
	coord.SignalHeadlessReady()
	deadline = time.Now().Add(2 * time.Second)
	seen := false
	for time.Now().Before(deadline) {
		tab.VTMu.Lock()
		cap := tab.Session.CaptureScreen(terminal.CaptureOptions{})
		tab.VTMu.Unlock()
		if strings.Contains(cap.Text, "HEADLESS_DRAIN_OK") {
			seen = true
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if !seen {
		t.Fatal("headless drainer did not consume HEADLESS_DRAIN_OK")
	}

	if drained, more := coord.DrainReadyTab(tab); drained || more {
		t.Fatalf("expected empty DrainReadyTab after drain, got (%v,%v)", drained, more)
	}
	coord.FlushAll("")
	coord.FlushTab(tab)
}
