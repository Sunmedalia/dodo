package server

import (
	"context"
	"dodo/internal/core"
	"io"
	"net"
	"os"
	"runtime"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/daemon"
	"dodo/internal/terminal"
	"dodo/internal/workspace"
)

type soakPipeTermBackend struct {
	pr          *io.PipeReader
	pw          *io.PipeWriter
	closeCh     chan struct{}
	once        sync.Once
	resizeCount atomic.Int64
	bytesOut    atomic.Int64
}

func newSoakPipeTermBackend() *soakPipeTermBackend {
	pr, pw := io.Pipe()
	return &soakPipeTermBackend{pr: pr, pw: pw, closeCh: make(chan struct{})}
}

func (b *soakPipeTermBackend) Read(p []byte) (int, error)  { return b.pr.Read(p) }
func (b *soakPipeTermBackend) Write(p []byte) (int, error) { return len(p), nil }
func (b *soakPipeTermBackend) Resize(int, int) error       { b.resizeCount.Add(1); return nil }
func (b *soakPipeTermBackend) Wait() error                 { <-b.closeCh; return nil }
func (b *soakPipeTermBackend) stopWrites()                 { _ = b.pw.Close() }
func (b *soakPipeTermBackend) Close() error {
	b.once.Do(func() {
		close(b.closeCh)
		_ = b.pw.Close()
		_ = b.pr.Close()
	})
	return nil
}
func (b *soakPipeTermBackend) Inspect(string, string) (terminal.Inspection, bool) {
	return terminal.Inspection{}, false
}

type soakWSBackend struct {
	*workspace.LocalBackend
	mu       sync.Mutex
	backends []*soakPipeTermBackend
}

func (m *soakWSBackend) StartTerminalWithOptions(_ context.Context, opts terminal.StartOptions) (*terminal.Session, error) {
	tb := newSoakPipeTermBackend()
	m.mu.Lock()
	m.backends = append(m.backends, tb)
	m.mu.Unlock()
	return terminal.StartBackendWithOptions(tb, opts)
}

func (m *soakWSBackend) snapshotBackends() []*soakPipeTermBackend {
	m.mu.Lock()
	defer m.mu.Unlock()
	return append([]*soakPipeTermBackend(nil), m.backends...)
}

type soakAttachSession struct {
	id   int
	conn net.Conn
	wsID int
	tab  int
}

// soakAttachHandler exercises real daemon.Server ModeAttach frames (Hello,
// Resize, ClientBye, Detach) and synchronized independent client view tracking
// on top of WorkspaceManager without importing internal/tui.
type soakAttachHandler struct {
	srv     *daemon.Server
	mgr     *core.WorkspaceManager
	mu      sync.Mutex
	nextID  int
	clients map[int]*soakAttachSession
	closed  bool
	wg      sync.WaitGroup
}

func newSoakAttachHandler(srv *daemon.Server, mgr *core.WorkspaceManager) *soakAttachHandler {
	return &soakAttachHandler{srv: srv, mgr: mgr, clients: make(map[int]*soakAttachSession)}
}

func (h *soakAttachHandler) attachedCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)
}

func (h *soakAttachHandler) syncVisibleViews() {
	h.mu.Lock()
	views := make([]core.TabViewRef, 0, len(h.clients))
	for _, c := range h.clients {
		views = append(views, core.TabViewRef{WorkspaceID: c.wsID, TabID: c.tab})
	}
	h.mu.Unlock()
	h.mgr.SetVisibleViews(views)
	h.mgr.SetUIAttached(len(views) > 0)
}

func (h *soakAttachHandler) HandleAttach(conn net.Conn, hello daemon.HelloRequest) {
	h.mu.Lock()
	if h.closed {
		h.mu.Unlock()
		_ = h.srv.WriteWelcome(conn, false, "closing")
		_ = conn.Close()
		return
	}
	h.nextID++
	cid := h.nextID
	sess := &soakAttachSession{id: cid, conn: conn, wsID: hello.ViewWorkspace, tab: hello.ViewTab}
	h.clients[cid] = sess
	h.wg.Add(1)
	h.mu.Unlock()
	h.syncVisibleViews()

	h.srv.MarkFirstAttach()
	if err := h.srv.WriteWelcome(conn, true, ""); err != nil {
		h.removeClient(cid)
		_ = conn.Close()
		h.wg.Done()
		return
	}
	go func() {
		defer h.wg.Done()
		defer func() {
			h.removeClient(cid)
			_ = conn.Close()
		}()
		for {
			_ = conn.SetReadDeadline(time.Now().Add(5 * time.Second))
			typ, payload, err := daemon.ReadFrame(conn)
			if err != nil {
				return
			}
			switch typ {
			case daemon.FrameResize:
				var rp daemon.ResizePayload
				if err := daemon.DecodeJSONFrame(payload, &rp); err == nil && rp.Width > 0 && rp.Height > 0 {
					vs := h.mgr.ViewSnapshotFor(sess.wsID, sess.tab)
					if vs.ActivePane != nil && vs.ActivePane.Kind == core.PaneTerminal {
						if tt := vs.ActivePane.ActiveTerminal(); tt != nil {
							tt.VTMu.Lock()
							if tt.Session != nil {
								_ = tt.Session.Resize(max(20, rp.Width/2), max(8, rp.Height-2))
							}
							_, _ = tt.DrainOutputLocked(core.TermDrainBudgetBytes)
							tt.VTMu.Unlock()
						}
					}
					_ = daemon.WriteFrame(conn, daemon.FrameStdout, []byte("ok"))
				}
			case daemon.FrameClientBye:
				_ = daemon.WriteJSONFrame(conn, daemon.FrameDetach, daemon.DetachPayload{Reason: daemon.DetachBackground})
				return
			}
		}
	}()
}

func (h *soakAttachHandler) removeClient(cid int) {
	h.mu.Lock()
	delete(h.clients, cid)
	h.mu.Unlock()
	h.syncVisibleViews()
}

func (h *soakAttachHandler) Close() {
	h.mu.Lock()
	h.closed = true
	conns := make([]net.Conn, 0, len(h.clients))
	for _, c := range h.clients {
		conns = append(conns, c.conn)
	}
	h.clients = map[int]*soakAttachSession{}
	h.mu.Unlock()
	h.mgr.SetVisibleViews(nil)
	h.mgr.SetUIAttached(false)
	for _, c := range conns {
		_ = c.Close()
	}
	h.wg.Wait()
}

type soakLatencyRecorder struct {
	mu      sync.Mutex
	samples []time.Duration
}

func (r *soakLatencyRecorder) Record(d time.Duration) {
	r.mu.Lock()
	r.samples = append(r.samples, d)
	r.mu.Unlock()
}

func (r *soakLatencyRecorder) Summary() (count int, p50, p95, maxVal time.Duration) {
	r.mu.Lock()
	cp := append([]time.Duration(nil), r.samples...)
	r.mu.Unlock()
	if len(cp) == 0 {
		return 0, 0, 0, 0
	}
	slices.Sort(cp)
	pct := func(p float64) time.Duration {
		return cp[min(max(int(float64(len(cp)-1)*p), 0), len(cp)-1)]
	}
	return len(cp), pct(0.50), pct(0.95), cp[len(cp)-1]
}

// countOpenFDs reads descriptor names without stat/lstat so macOS /dev/fd and
// Linux /proc/self/fd both report exact open FD counts reliably.
func countOpenFDs() (int, bool) {
	for _, dir := range []string{"/dev/fd", "/proc/self/fd"} {
		f, err := os.Open(dir)
		if err != nil {
			continue
		}
		names, rerr := f.Readdirnames(-1)
		_ = f.Close()
		if rerr == nil {
			return len(names), true
		}
	}
	return 0, false
}

func waitForBoundedResources(baseG, maxGDelta, baseFD int, fdSupported bool, maxFDDelta int, timeout time.Duration) (gotG, gotFD int, ok bool) {
	deadline := time.Now().Add(timeout)
	for {
		runtime.GC()
		runtime.Gosched()
		gotG = runtime.NumGoroutine()
		fdOK := true
		if fdSupported {
			if cur, okRead := countOpenFDs(); okRead {
				gotFD = cur
				fdOK = cur <= baseFD+maxFDDelta
			}
		}
		if gotG <= baseG+maxGDelta && fdOK {
			return gotG, gotFD, true
		}
		if time.Now().After(deadline) {
			return gotG, gotFD, false
		}
		time.Sleep(25 * time.Millisecond)
	}
}
