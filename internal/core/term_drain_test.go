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
	p := mgr.FocusKind(PaneTerminal)
	if p == nil {
		t.Fatal("expected terminal pane")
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
	p := mgr.FocusKind(PaneTerminal)
	if p == nil {
		t.Fatal("expected terminal pane")
	}
	tab := p.ActiveTerminal()
	tb := wsBackend.lastBackend()

	// Hide the terminal pane so it stays alive in background.
	if err := mgr.HidePane(p.ID); err != nil {
		t.Fatalf("HidePane failed: %v", err)
	}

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
