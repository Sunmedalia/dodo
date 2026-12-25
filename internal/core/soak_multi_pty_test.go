package core

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
	"dodo/internal/workspace"
)

type soakConfig struct {
	duration   time.Duration
	projects   int
	ptysPerPrj int
	clients    int
	burstBytes int
	burstEvery time.Duration
	maxP95     time.Duration
}

func loadSoakConfig(t *testing.T) soakConfig {
	t.Helper()
	cfg := soakConfig{
		duration:   900 * time.Millisecond,
		projects:   2,
		ptysPerPrj: 4,
		clients:    3,
		burstBytes: 2048,
		burstEvery: 15 * time.Millisecond,
		maxP95:     1 * time.Second,
	}
	if testing.Short() {
		cfg.duration = 450 * time.Millisecond
		cfg.ptysPerPrj = 2
		cfg.clients = 2
	}
	parseDur := func(envKey string, dst *time.Duration) {
		if raw := strings.TrimSpace(os.Getenv(envKey)); raw != "" {
			d, err := time.ParseDuration(raw)
			if err != nil || d <= 0 {
				t.Fatalf("invalid %s %q: %v", envKey, raw, err)
			}
			*dst = d
		}
	}
	parseDur("DODO_SOAK_DURATION", &cfg.duration)
	parseDur("DODO_SOAK_MAX_P95", &cfg.maxP95)
	parseInt := func(envKey string, dst *int) {
		if raw := strings.TrimSpace(os.Getenv(envKey)); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 1 {
				t.Fatalf("invalid %s %q: must be positive integer", envKey, raw)
			}
			*dst = n
		}
	}
	parseInt("DODO_SOAK_PROJECTS", &cfg.projects)
	parseInt("DODO_SOAK_PTYS", &cfg.ptysPerPrj)
	parseInt("DODO_SOAK_CLIENTS", &cfg.clients)
	parseInt("DODO_SOAK_BURST_BYTES", &cfg.burstBytes)
	return cfg
}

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
	mgr     *WorkspaceManager
	mu      sync.Mutex
	nextID  int
	clients map[int]*soakAttachSession
	closed  bool
	wg      sync.WaitGroup
}

func newSoakAttachHandler(srv *daemon.Server, mgr *WorkspaceManager) *soakAttachHandler {
	return &soakAttachHandler{srv: srv, mgr: mgr, clients: make(map[int]*soakAttachSession)}
}

func (h *soakAttachHandler) attachedCount() int {
	h.mu.Lock()
	defer h.mu.Unlock()
	return len(h.clients)
}

func (h *soakAttachHandler) syncVisibleViews() {
	h.mu.Lock()
	views := make([]TabViewRef, 0, len(h.clients))
	for _, c := range h.clients {
		views = append(views, TabViewRef{WorkspaceID: c.wsID, TabID: c.tab})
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
					if vs.ActivePane != nil && vs.ActivePane.Kind == PaneTerminal {
						if tt := vs.ActivePane.ActiveTerminal(); tt != nil {
							tt.VTMu.Lock()
							if tt.Session != nil {
								_ = tt.Session.Resize(max(20, rp.Width/2), max(8, rp.Height-2))
							}
							_, _ = tt.DrainOutputLocked(TermDrainBudgetBytes)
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

type soakProject struct {
	name       string
	sockPath   string
	backend    *soakWSBackend
	mgr        *WorkspaceManager
	srv        *daemon.Server
	hostCancel context.CancelFunc
	hostDone   chan error
	views      []TabViewRef
	paneRefs   []string
}

func buildSoakProject(t *testing.T, sockRoot string, idx, ptysPerProject int) *soakProject {
	t.Helper()
	root := daemon.CanonicalPath(t.TempDir())
	cfgPath := filepath.Join(root, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"sessionRestore":"auto"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadWithOptions(config.LoadOptions{GlobalPath: cfgPath, WorkspaceRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	wsBackend := &soakWSBackend{LocalBackend: workspace.NewLocalBackend()}
	var hostPtr atomic.Pointer[DaemonHost]
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:    root,
		Config:  cfg,
		Backend: wsBackend,
		OnChange: func() {
			if h := hostPtr.Load(); h != nil {
				h.Notify()
			}
		},
	})
	mgr.SetSessionSnapshotPath(filepath.Join(root, "soak-session.json"))

	ws1 := mgr.ActiveWorkspace()
	ws2, p2 := mgr.CreateSharedWorkspaceIn(fmt.Sprintf("proj%d-ws2", idx), PaneTerminal, false)
	var termPanes []*Pane
	if p1 := mgr.FocusKindIn(ws1.ID, ws1.WorkspaceTab.ID, PaneTerminal); p1 != nil {
		termPanes = append(termPanes, p1)
	}
	if p2 != nil {
		termPanes = append(termPanes, p2)
	}
	wsList := []*Workspace{ws1, ws2}
	for len(termPanes) < ptysPerProject {
		targetWS := wsList[len(termPanes)%len(wsList)]
		if len(termPanes)%2 == 0 {
			if p, _ := mgr.NewWorkspaceTabIn(targetWS.ID, PaneTerminal, false); p != nil {
				termPanes = append(termPanes, p)
			}
		} else if p, err := mgr.SplitActiveIn(targetWS.ID, targetWS.WorkspaceTab.ID, SplitHorizontal, PaneTerminal); err == nil && p != nil {
			termPanes = append(termPanes, p)
		}
	}

	var views []TabViewRef
	var paneRefs []string
	mgr.mu.RLock()
	for _, ws := range mgr.workspaces {
		for _, tab := range ws.tabs {
			views = append(views, TabViewRef{WorkspaceID: ws.ID, TabID: tab.ID})
		}
	}
	for _, p := range termPanes {
		for _, ws := range mgr.workspaces {
			if ws.Panes[p.ID] == p {
				paneRefs = append(paneRefs, p.ScopeRef(ws.ID))
				break
			}
		}
	}
	mgr.mu.RUnlock()

	p := &soakProject{name: fmt.Sprintf("proj-%d", idx), backend: wsBackend, mgr: mgr, views: views, paneRefs: paneRefs}
	if daemon.Supported() {
		id := fmt.Sprintf("soak%02d", idx)
		sockPath := daemon.DaemonEndpoint(sockRoot, cfgPath, id)
		metaPath := filepath.Join(sockRoot, id+".json")
		srv, err := daemon.NewServer(id, sockPath, metaPath, cfgPath, "soak", root)
		if err != nil {
			mgr.Close()
			t.Fatal(err)
		}
		attach := newSoakAttachHandler(srv, mgr)
		srv.SetAttachHandler(attach)
		host := NewDaemonHost(DaemonHostOptions{
			Manager:         mgr,
			Server:          srv,
			Config:          cfg,
			SessionAutoSave: true,
			UI:              DaemonUIHooks{AttachedClients: attach.attachedCount},
		})
		hostPtr.Store(host)
		host.InstallHandlers()
		srv.Start(0)
		hostCtx, hostCancel := context.WithCancel(context.Background())
		hostDone := make(chan error, 1)
		go func() { hostDone <- host.RunHeadless(hostCtx) }()
		p.sockPath, p.srv, p.hostCancel, p.hostDone = sockPath, srv, hostCancel, hostDone
	}
	return p
}

func (p *soakProject) close(t *testing.T) {
	t.Helper()
	done := make(chan struct{})
	go func() {
		defer close(done)
		if p.hostCancel != nil {
			p.hostCancel()
		}
		if p.hostDone != nil {
			<-p.hostDone
		}
		if p.srv != nil {
			p.srv.Close()
		}
		p.mgr.Close()
	}()
	select {
	case <-done:
	case <-time.After(10 * time.Second):
		t.Fatalf("deadlock closing soak project %s", p.name)
	}
}

func runSoakAttachCycle(sockPath string, view TabViewRef, step int, attachLat, resizeLat *soakLatencyRecorder, ops *atomic.Int64) error {
	t0 := time.Now()
	opCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, err := daemon.DialEndpoint(opCtx, sockPath, 5*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	if err := daemon.WriteJSONFrame(conn, daemon.FrameHello, daemon.HelloRequest{
		ProtocolVersion: daemon.ProtocolVersion,
		Mode:            daemon.ModeAttach,
		ViewWorkspace:   view.WorkspaceID,
		ViewTab:         view.TabID,
		Width:           100 + (step%5)*10,
		Height:          30 + (step%4)*4,
	}); err != nil {
		return err
	}
	typ, payload, err := daemon.ReadFrame(conn)
	var welcome daemon.WelcomeResponse
	if err != nil || typ != daemon.FrameWelcome || daemon.DecodeJSONFrame(payload, &welcome) != nil || !welcome.OK {
		return err
	}
	attachLat.Record(time.Since(t0))
	ops.Add(1)
	for r := 0; r < 2; r++ {
		rt0 := time.Now()
		if werr := daemon.WriteJSONFrame(conn, daemon.FrameResize, daemon.ResizePayload{
			Width:  80 + ((step+r)%6)*12,
			Height: 24 + ((step+r)%5)*4,
		}); werr != nil {
			return werr
		}
		if _, _, ackErr := daemon.ReadFrame(conn); ackErr != nil {
			return ackErr
		}
		resizeLat.Record(time.Since(rt0))
		ops.Add(1)
	}
	_ = daemon.WriteFrame(conn, daemon.FrameClientBye, nil)
	_, _, _ = daemon.ReadFrame(conn)
	return nil
}

// TestMultiProjectMultiPTYConcurrentSoak stresses concurrent projects/workspaces
// with multiple high-output PTYs and multiple clients attaching, detaching,
// resizing, switching views, and invoking control RPCs simultaneously.
//
// Tuning env vars for local heavy runs:
//
//	DODO_SOAK_DURATION=30s DODO_SOAK_PROJECTS=4 DODO_SOAK_PTYS=8 DODO_SOAK_CLIENTS=6 \
//	  go test -race -v ./internal/core -run TestMultiProjectMultiPTYConcurrentSoak
func TestMultiProjectMultiPTYConcurrentSoak(t *testing.T) {
	cfg := loadSoakConfig(t)
	sockRoot := shortDaemonHostTestDir(t)

	runtime.GC()
	runtime.Gosched()
	time.Sleep(30 * time.Millisecond)
	baseG := runtime.NumGoroutine()
	baseFD, fdSupported := countOpenFDs()

	projects := make([]*soakProject, 0, cfg.projects)
	for i := 0; i < cfg.projects; i++ {
		projects = append(projects, buildSoakProject(t, sockRoot, i+1, cfg.ptysPerPrj))
	}

	soakCtx, cancelSoak := context.WithTimeout(context.Background(), cfg.duration)
	defer cancelSoak()

	var (
		wg                                       sync.WaitGroup
		totalBursts, totalBytes, totalOps, nErrs atomic.Int64
		firstErrMu                               sync.Mutex
		firstErr                                 error
		attachLat, resizeLat, switchLat, ctrlLat soakLatencyRecorder
	)
	recordErr := func(err error) {
		if err == nil {
			return
		}
		nErrs.Add(1)
		firstErrMu.Lock()
		if firstErr == nil {
			firstErr = err
		}
		firstErrMu.Unlock()
	}

	line := []byte("\x1b[32m[soak]\x1b[0m throughput line 0123456789abcdef0123456789abcdef\r\n")
	burst := bytes.Repeat(line, max(1, cfg.burstBytes/len(line)))

	var allBackends []*soakPipeTermBackend
	for _, prj := range projects {
		for bi, tb := range prj.backend.snapshotBackends() {
			allBackends = append(allBackends, tb)
			tb := tb
			payload := append([]byte(fmt.Sprintf("\x1b]0;%s-pty-%d\x07", prj.name, bi)), burst...)
			wg.Add(1)
			go func() {
				defer wg.Done()
				for soakCtx.Err() == nil {
					n, err := tb.pw.Write(payload)
					if err != nil {
						return
					}
					tb.bytesOut.Add(int64(n))
					totalBytes.Add(int64(n))
					totalBursts.Add(1)
					select {
					case <-soakCtx.Done():
						return
					case <-time.After(cfg.burstEvery):
					}
				}
			}()
		}
	}

	for _, prj := range projects {
		prj := prj
		for ci := 0; ci < cfg.clients; ci++ {
			ci := ci
			wg.Add(1)
			go func() {
				defer wg.Done()
				for step := 1; soakCtx.Err() == nil; step++ {
					view := prj.views[(ci+step)%len(prj.views)]
					paneRef := prj.paneRefs[(ci+step)%len(prj.paneRefs)]

					if prj.sockPath != "" {
						recordErr(runSoakAttachCycle(prj.sockPath, view, step, &attachLat, &resizeLat, &totalOps))
					}

					st0 := time.Now()
					vs := prj.mgr.ViewSnapshotFor(view.WorkspaceID, view.TabID)
					_, _ = prj.mgr.WorkspaceTabsFor(view.WorkspaceID, view.TabID)
					if vs.ActivePane != nil {
						prj.mgr.FocusPaneInTab(vs.ActivePane.ID)
						if step%4 == 0 {
							prj.mgr.ResizeActiveIn(view.WorkspaceID, view.TabID, DirRight, 0.02)
						} else if step%4 == 2 {
							prj.mgr.ResizeActiveIn(view.WorkspaceID, view.TabID, DirLeft, 0.02)
						}
						if vs.ActivePane.Kind == PaneTerminal {
							if tt := vs.ActivePane.ActiveTerminal(); tt != nil {
								tt.VTMu.Lock()
								_, _ = tt.DrainOutputLocked(TermDrainBudgetBytes)
								tt.VTMu.Unlock()
							}
						}
					}
					switchLat.Record(time.Since(st0))
					totalOps.Add(1)

					ct0 := time.Now()
					rpcCtx, rpcCancel := context.WithTimeout(context.Background(), 5*time.Second)
					if prj.sockPath != "" {
						var listResp daemon.MuxListResponse
						if err := daemon.Control(rpcCtx, prj.sockPath, daemon.ActionMuxList, daemon.MuxListRequest{}, &listResp); err != nil {
							recordErr(err)
						} else {
							ctrlLat.Record(time.Since(ct0))
							totalOps.Add(1)
						}
						if step%2 == 0 {
							ct1 := time.Now()
							var capResp daemon.MuxCaptureResponse
							if err := daemon.Control(rpcCtx, prj.sockPath, daemon.ActionMuxCapture, daemon.MuxCaptureRequest{Target: paneRef, LastLines: 20}, &capResp); err != nil {
								recordErr(err)
							} else {
								ctrlLat.Record(time.Since(ct1))
								totalOps.Add(1)
							}
						}
						if step%5 == 0 {
							var diagResp daemon.MuxDiagnosticsResponse
							recordErr(daemon.Control(rpcCtx, prj.sockPath, daemon.ActionMuxDiagnostics, daemon.MuxDiagnosticsRequest{}, &diagResp))
						}
					} else if _, err := prj.mgr.HandleControlRPC(rpcCtx, daemon.ActionMuxList, json.RawMessage(`{}`)); err != nil {
						recordErr(err)
					} else {
						ctrlLat.Record(time.Since(ct0))
						totalOps.Add(1)
					}
					rpcCancel()
				}
			}()
		}
	}

	<-soakCtx.Done()
	for _, tb := range allBackends {
		tb.stopWrites()
	}

	workersDone := make(chan struct{})
	go func() { wg.Wait(); close(workersDone) }()
	select {
	case <-workersDone:
	case <-time.After(12 * time.Second):
		t.Fatal("deadlock detected: soak worker goroutines did not exit after soak deadline")
	}

	for _, prj := range projects {
		prj.close(t)
	}

	if totalBursts.Load() == 0 || totalOps.Load() == 0 {
		t.Fatalf("soak produced insufficient activity: bursts=%d ops=%d", totalBursts.Load(), totalOps.Load())
	}
	if errs := nErrs.Load(); errs != 0 {
		t.Fatalf("unexpected RPC errors during soak: %d (first=%v)", errs, firstErr)
	}

	aN, aP50, aP95, aMax := attachLat.Summary()
	rN, rP50, rP95, rMax := resizeLat.Summary()
	sN, sP50, sP95, sMax := switchLat.Summary()
	cN, cP50, cP95, cMax := ctrlLat.Summary()
	for name, p95 := range map[string]time.Duration{"attach": aP95, "resize": rP95, "switch": sP95, "control": cP95} {
		if p95 > cfg.maxP95 {
			t.Fatalf("%s P95 latency exceeded bound: %v > %v", name, p95, cfg.maxP95)
		}
	}

	gotG, gotFD, bounded := waitForBoundedResources(baseG, 8, baseFD, fdSupported, 8, 3*time.Second)
	if !bounded {
		var fdDump string
		if out, err := exec.Command("lsof", "-nP", "-p", strconv.Itoa(os.Getpid())).CombinedOutput(); err == nil {
			fdDump = "\n" + string(out)
		}
		t.Fatalf("resource leak after soak close: goroutines=%d (base=%d) fds=%d (base=%d supported=%v)%s",
			gotG, baseG, gotFD, baseFD, fdSupported, fdDump)
	}
	t.Logf(
		"soak passed: duration=%v projects=%d ptys/proj=%d clients/proj=%d bursts=%d bytes=%d ops=%d | "+
			"attach(n=%d p50=%v p95=%v max=%v) resize(n=%d p50=%v p95=%v max=%v) "+
			"switch(n=%d p50=%v p95=%v max=%v) control(n=%d p50=%v p95=%v max=%v) | "+
			"goroutines=%d->%d fds=%d->%d(supported=%v)",
		cfg.duration, cfg.projects, cfg.ptysPerPrj, cfg.clients, totalBursts.Load(), totalBytes.Load(), totalOps.Load(),
		aN, aP50, aP95, aMax, rN, rP50, rP95, rMax, sN, sP50, sP95, sMax, cN, cP50, cP95, cMax,
		baseG, gotG, baseFD, gotFD, fdSupported,
	)
}

// TestRealPTYMultiWorkspaceLifecycleLeakCheck validates real OS PTY creation,
// sustained shell output, concurrent resize/capture, and leak-free teardown of
// goroutines and file descriptors across multiple workspaces.
func TestRealPTYMultiWorkspaceLifecycleLeakCheck(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("unix PTY lifecycle check")
	}
	if _, err := exec.LookPath("/bin/sh"); err != nil {
		t.Skip("/bin/sh unavailable")
	}

	runtime.GC()
	runtime.Gosched()
	time.Sleep(30 * time.Millisecond)
	baseG := runtime.NumGoroutine()
	baseFD, fdSupported := countOpenFDs()

	cfg := config.Default()
	cfg.Shell = "/bin/sh"
	mgr := NewWorkspaceManager(ManagerOptions{Root: t.TempDir(), Config: cfg})

	ws1 := mgr.ActiveWorkspace()
	ws2, p2 := mgr.CreateSharedWorkspaceIn("real-pty-ws2", PaneTerminal, false)
	p1 := mgr.FocusKindIn(ws1.ID, ws1.WorkspaceTab.ID, PaneTerminal)
	if p1 == nil || p2 == nil {
		mgr.Close()
		t.Fatal("expected terminal panes in both workspaces")
	}
	p3, err := mgr.SplitActiveIn(ws2.ID, ws2.WorkspaceTab.ID, SplitHorizontal, PaneTerminal)
	if err != nil || p3 == nil {
		mgr.Close()
		t.Fatalf("SplitActiveIn failed: %v", err)
	}

	panes := []*Pane{p1, p2, p3}
	for i, p := range panes {
		tab := p.ActiveTerminal()
		if tab == nil || tab.ActiveSession() == nil {
			mgr.Close()
			t.Fatalf("pane %d missing live PTY session", i)
		}
		cmd := fmt.Sprintf("i=0; while [ $i -lt 40 ]; do printf 'REAL_PTY_%d_LINE_%%d\\n' $i; i=$((i+1)); done; echo REAL_PTY_DONE_%d", i, i)
		tab.VTMu.Lock()
		if tab.Session != nil {
			_ = tab.Session.SendInput(cmd, terminal.InputOptions{Submit: true})
			_ = tab.Session.Resize(90+i*10, 28+i*2)
		}
		tab.VTMu.Unlock()
	}

	deadline := time.Now().Add(8 * time.Second)
	for i, p := range panes {
		marker := fmt.Sprintf("REAL_PTY_DONE_%d", i)
		tab := p.ActiveTerminal()
		seen := false
		for time.Now().Before(deadline) {
			tab.VTMu.Lock()
			_, _ = tab.FlushOutputLocked(TermDrainBudgetBytes, 8)
			capRes := tab.Session.CaptureScreen(terminal.CaptureOptions{ScrollbackLines: 200})
			if !strings.Contains(capRes.Text, marker) {
				_ = tab.Session.Resize(85+i*8, 26+i*2)
			}
			tab.VTMu.Unlock()
			if strings.Contains(capRes.Text, marker) {
				seen = true
				break
			}
			time.Sleep(25 * time.Millisecond)
		}
		if !seen {
			mgr.Close()
			t.Fatalf("real PTY %d did not deliver marker %q", i, marker)
		}
	}

	closeDone := make(chan struct{})
	go func() { mgr.Close(); close(closeDone) }()
	select {
	case <-closeDone:
	case <-time.After(10 * time.Second):
		t.Fatal("deadlock closing WorkspaceManager with real PTYs")
	}

	gotG, gotFD, bounded := waitForBoundedResources(baseG, 10, baseFD, fdSupported, 10, 3*time.Second)
	if !bounded {
		t.Fatalf("real PTY leak after Close: goroutines=%d (base=%d) fds=%d (base=%d supported=%v)",
			gotG, baseG, gotFD, baseFD, fdSupported)
	}
	t.Logf("real PTY lifecycle passed: panes=%d goroutines=%d->%d fds=%d->%d(supported=%v)",
		len(panes), baseG, gotG, baseFD, gotFD, fdSupported)
}
