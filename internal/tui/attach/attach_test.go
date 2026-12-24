package attach

import (
	"bytes"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/daemon"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/tty"
)

func shortTestDir(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return t.TempDir()
	}
	dir, err := os.MkdirTemp("/tmp", "sb-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func testDaemonEndpoint(dir, cfgPath, id string) string {
	if cfgPath == "" {
		cfgPath = filepath.Join(dir, "cfg.json")
	}
	return daemon.DaemonEndpoint(dir, cfgPath, id)
}

func TestRemoteTtyDrainPreservesTeardownOutputOrder(t *testing.T) {
	serverConn, clientConn := net.Pipe()
	defer clientConn.Close()

	rt := NewRemoteTty(serverConn, tty.WindowSize{Width: 100, Height: 30})
	if err := rt.Start(); err != nil {
		t.Fatal(err)
	}

	// Collect all frames received on client side in exact wire order.
	type frame struct {
		typ     byte
		payload []byte
	}
	var got []frame
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			typ, payload, err := daemon.ReadFrame(clientConn)
			if err != nil {
				return
			}
			got = append(got, frame{typ: typ, payload: payload})
		}
	}()

	// Send input + resize from client.
	if err := daemon.WriteFrame(clientConn, daemon.FrameStdin, []byte("abc")); err != nil {
		t.Fatal(err)
	}
	resizeCh := make(chan bool, 1)
	rt.NotifyResize(resizeCh)
	if err := daemon.WriteJSONFrame(clientConn, daemon.FrameResize, daemon.ResizePayload{Width: 120, Height: 40}); err != nil {
		t.Fatal(err)
	}

	buf := make([]byte, 8)
	n, err := rt.Read(buf)
	if err != nil || string(buf[:n]) != "abc" {
		t.Fatalf("expected abc, got %q err=%v", buf[:n], err)
	}
	select {
	case <-resizeCh:
	case <-time.After(time.Second):
		t.Fatal("timed out waiting for resize notification")
	}
	if ws, _ := rt.WindowSize(); ws.Width != 120 || ws.Height != 40 {
		t.Fatalf("unexpected window size: %+v", ws)
	}

	// Simulate tcell disengage order: Drain -> Read unblocks -> Write exitCA -> Stop -> Close.
	readUnblocked := make(chan error, 1)
	go func() {
		_, rerr := rt.Read(buf)
		readUnblocked <- rerr
	}()
	time.Sleep(15 * time.Millisecond)
	if err := rt.Drain(); err != nil {
		t.Fatal(err)
	}
	select {
	case rerr := <-readUnblocked:
		if rerr != io.EOF {
			t.Fatalf("expected EOF after Drain, got %v", rerr)
		}
	case <-time.After(time.Second):
		t.Fatal("Read did not unblock on Drain")
	}

	// Teardown escapes written AFTER Drain must still reach the client before daemon.FrameDetach.
	rt.SetDetachNotice(daemon.DetachBackground, "kept running", 0)
	if _, err := rt.Write([]byte("\x1b[?1049l")); err != nil {
		t.Fatalf("Write after Drain failed: %v", err)
	}
	if err := rt.Close(); err != nil {
		t.Fatalf("Close failed: %v", err)
	}
	<-done

	if len(got) != 2 {
		t.Fatalf("expected 2 frames (stdout then detach), got %d: %+v", len(got), got)
	}
	if got[0].typ != daemon.FrameStdout || string(got[0].payload) != "\x1b[?1049l" {
		t.Fatalf("unexpected first frame: %+v", got[0])
	}
	if got[1].typ != daemon.FrameDetach {
		t.Fatalf("expected daemon.FrameDetach second, got type %d", got[1].typ)
	}
	var notice daemon.DetachPayload
	if err := daemon.DecodeJSONFrame(got[1].payload, &notice); err != nil {
		t.Fatal(err)
	}
	if notice.Reason != daemon.DetachBackground || notice.Message != "kept running" {
		t.Fatalf("unexpected detach notice: %+v", notice)
	}
}

func TestRemoteTtyWriteTimeoutAndLockFreeSetWriteDeadline(t *testing.T) {
	// 1. Bounded per-write timeout automatically disconnects a peer that never reads.
	serverConn, clientConn := net.Pipe()
	defer clientConn.Close()
	rt := NewRemoteTty(serverConn, tty.WindowSize{Width: 80, Height: 24})
	rt.SetWriteTimeout(80 * time.Millisecond)

	start := time.Now()
	if _, err := rt.Write([]byte("blocked output")); err == nil {
		t.Fatal("expected write timeout when peer never reads")
	}
	if elapsed := time.Since(start); elapsed > 600*time.Millisecond {
		t.Fatalf("write timeout took too long: %v", elapsed)
	}
	select {
	case <-rt.Disconnected():
	default:
		t.Fatal("expected Disconnected() closed immediately after write timeout")
	}
	// Subsequent writes in the same frame must fail immediately without waiting again.
	start = time.Now()
	if _, err := rt.Write([]byte("second write")); err != io.ErrClosedPipe {
		t.Fatalf("expected io.ErrClosedPipe on subsequent write, got %v", err)
	}
	if elapsed := time.Since(start); elapsed > 50*time.Millisecond {
		t.Fatalf("subsequent write after failure should return immediately, took %v", elapsed)
	}
	_ = rt.Close()

	// 2. SetWriteDeadline from another goroutine interrupts a blocked Write without
	// deadlocking on writeMu.
	serverConn2, clientConn2 := net.Pipe()
	defer clientConn2.Close()
	rt2 := NewRemoteTty(serverConn2, tty.WindowSize{Width: 80, Height: 24})
	rt2.SetWriteTimeout(5 * time.Second)

	writeDone := make(chan error, 1)
	go func() {
		_, err := rt2.Write([]byte("stuck in write"))
		writeDone <- err
	}()
	time.Sleep(30 * time.Millisecond)

	deadlineDone := make(chan error, 1)
	go func() {
		deadlineDone <- rt2.SetWriteDeadline(time.Now())
	}()
	select {
	case err := <-deadlineDone:
		if err != nil {
			t.Fatalf("SetWriteDeadline failed: %v", err)
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("SetWriteDeadline deadlocked waiting on writeMu")
	}
	select {
	case err := <-writeDone:
		if err == nil {
			t.Fatal("expected blocked Write to fail after SetWriteDeadline(now)")
		}
	case <-time.After(500 * time.Millisecond):
		t.Fatal("blocked Write did not unblock after SetWriteDeadline(now)")
	}
	_ = rt2.Close()
}

type fakeLocalTty struct {
	mu       sync.Mutex
	ws       tty.WindowSize
	resizeCh chan<- bool
	inCh     chan []byte
	drainCh  chan struct{}
	drainOne sync.Once
	outBuf   bytes.Buffer
	started  bool
	stopped  bool
	closed   bool
}

func newFakeLocalTty(w, h int) *fakeLocalTty {
	return &fakeLocalTty{
		ws:      tty.WindowSize{Width: w, Height: h},
		inCh:    make(chan []byte, 16),
		drainCh: make(chan struct{}),
	}
}

func (f *fakeLocalTty) Start() error {
	f.mu.Lock()
	f.started = true
	f.mu.Unlock()
	return nil
}

func (f *fakeLocalTty) Drain() error {
	f.drainOne.Do(func() { close(f.drainCh) })
	return nil
}

func (f *fakeLocalTty) Stop() error {
	f.mu.Lock()
	f.stopped = true
	f.mu.Unlock()
	return nil
}

func (f *fakeLocalTty) Close() error {
	f.mu.Lock()
	f.closed = true
	f.mu.Unlock()
	return nil
}

func (f *fakeLocalTty) Read(p []byte) (int, error) {
	select {
	case <-f.drainCh:
		return 0, io.EOF
	case chunk := <-f.inCh:
		return copy(p, chunk), nil
	}
}

func (f *fakeLocalTty) Write(p []byte) (int, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.outBuf.Write(p)
}

func (f *fakeLocalTty) NotifyResize(ch chan<- bool) {
	f.mu.Lock()
	f.resizeCh = ch
	f.mu.Unlock()
}

func (f *fakeLocalTty) WindowSize() (tty.WindowSize, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.ws, nil
}

func (f *fakeLocalTty) Output() string {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.outBuf.String()
}

func TestServerAttachDetachPingAndCleanup(t *testing.T) {
	if !daemon.Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("TCELL_NEGOTIATE", "disable")
	t.Setenv("TCELL_KEYBOARD_PROTOCOL", "legacy")

	dir := shortTestDir(t)
	root := daemon.CanonicalPath(t.TempDir())
	sub := filepath.Join(root, "sub")
	if err := os.MkdirAll(sub, 0755); err != nil {
		t.Fatal(err)
	}

	cfgPath := filepath.Join(root, "config.json")
	// Drop a stale dead-PID entry to verify daemon.ListInDir cleans it up.
	staleSock := testDaemonEndpoint(dir, cfgPath, "dead0001")
	staleMeta := filepath.Join(dir, "dead0001.json")
	if runtime.GOOS != "windows" {
		_ = os.WriteFile(staleSock, nil, 0600)
	}
	_ = daemon.WriteMetadata(staleMeta, daemon.Metadata{
		ProtocolVersion: daemon.ProtocolVersion,
		ID:              "dead0001",
		PID:             99999999,
		Root:            root,
		SocketPath:      staleSock,
	})

	sockPath := testDaemonEndpoint(dir, cfgPath, "live0001")
	metaPath := filepath.Join(dir, "live0001.json")
	srv, err := daemon.NewServer("live0001", sockPath, metaPath, cfgPath, "test", root)
	if err != nil {
		t.Fatal(err)
	}
	host := NewHost(srv)
	srv.Start(5 * time.Second)
	defer srv.Close()

	srv.UpdateState(daemon.StateSnapshot{Root: root, OpenDocs: 2, DirtyDocs: 1, Terminals: 1})
	if err := srv.FlushMetadata(); err != nil {
		t.Fatalf("FlushMetadata: %v", err)
	}

	list, err := daemon.ListInDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].ID != "live0001" || list[0].OpenDocs != 2 || list[0].Terminals != 1 {
		t.Fatalf("unexpected daemon list: %+v", list)
	}
	if _, err := os.Stat(staleMeta); !os.IsNotExist(err) {
		t.Fatalf("expected stale metadata to be cleaned up, err=%v", err)
	}

	// Attach a fake client targeting subdirectory `sub`.
	localTty := newFakeLocalTty(90, 28)
	type attachRes struct {
		notice daemon.DetachPayload
		err    error
	}
	done := make(chan attachRes, 1)
	go func() {
		notice, err := AttachWithOptions(sockPath, sub, "", localTty, AttachOptions{})
		done <- attachRes{notice: notice, err: err}
	}()

	var ac AttachConnection
	select {
	case ac = <-host.AttachCh():
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for server attach")
	}
	if ac.TargetDir != sub {
		t.Fatalf("expected TargetDir %s, got %s", sub, ac.TargetDir)
	}
	w, h := ac.Screen.Size()
	if w != 90 || h != 28 {
		t.Fatalf("expected screen 90x28, got %dx%d", w, h)
	}

	// Deliver a keystroke from client to daemon's tcell.Screen.
	localTty.inCh <- []byte("x")
	gotKey := false
	deadline := time.After(2 * time.Second)
	for !gotKey {
		select {
		case ev := <-ac.Screen.EventQ():
			if ke, ok := ev.(*tcell.EventKey); ok && ke.Str() == "x" {
				gotKey = true
			}
		case <-deadline:
			t.Fatal("timed out waiting for keystroke 'x' on remote screen")
		}
	}

	// Detach cleanly to background.
	ac.RemoteTTY.SetDetachNotice(daemon.DetachBackground, "kept in background", 0)
	ac.Screen.Fini()

	select {
	case res := <-done:
		if res.err != nil {
			t.Fatalf("client Attach error: %v", res.err)
		}
		if res.notice.Reason != daemon.DetachBackground || !strings.Contains(res.notice.Message, "kept in background") {
			t.Fatalf("unexpected detach notice: %+v", res.notice)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("client did not exit after detach")
	}
	if !localTty.stopped || !localTty.closed {
		t.Fatalf("expected local tty stopped & closed, got stopped=%v closed=%v", localTty.stopped, localTty.closed)
	}
	if !strings.Contains(localTty.Output(), "\x1b[?1049l") {
		t.Fatalf("expected client output to include alt-screen exit escape sequence")
	}

	// Shutdown RPC should refuse when dirty without force, then succeed with force.
	if err := daemon.RequestShutdown(sockPath, false, time.Second); !errors.Is(err, daemon.ErrUnsavedChanges) {
		t.Fatalf("expected daemon.ErrUnsavedChanges when DirtyDocs=1 and force=false, got %v", err)
	}
	select {
	case <-srv.ShutdownCh():
		t.Fatal("daemon must not shut down when daemon.RequestShutdown refused unsaved changes")
	default:
	}
	// daemon.StopDaemon without force must also refuse and NOT fall back to SIGTERM.
	info := list[0]
	if err := daemon.StopDaemon(info, false, time.Second); !errors.Is(err, daemon.ErrUnsavedChanges) {
		t.Fatalf("expected daemon.StopDaemon(force=false) to return daemon.ErrUnsavedChanges, got %v", err)
	}
	if _, err := daemon.Ping(sockPath, time.Second); err != nil {
		t.Fatalf("daemon must stay reachable after refused daemon.StopDaemon: %v", err)
	}

	// Explicit force shutdown succeeds.
	if err := daemon.RequestShutdown(sockPath, true, time.Second); err != nil {
		t.Fatal(err)
	}
	select {
	case <-srv.ShutdownCh():
	case <-time.After(time.Second):
		t.Fatal("expected ShutdownCh to close after forced daemon.RequestShutdown")
	}
}

func TestInitRemoteScreenInputFloodDoesNotDeadlock(t *testing.T) {
	if !daemon.Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("TCELL_NEGOTIATE", "disable")
	t.Setenv("TCELL_KEYBOARD_PROTOCOL", "legacy")

	serverConn, clientConn := net.Pipe()
	defer serverConn.Close()
	defer clientConn.Close()

	// Drain client side output so Init/EnableMouse/Fini writes succeed while we
	// blast a large stdin burst (>256 events) before anyone reads EventQ().
	drainDone := make(chan struct{})
	go func() {
		defer close(drainDone)
		for {
			if _, _, err := daemon.ReadFrame(clientConn); err != nil {
				return
			}
		}
	}()

	rt := NewRemoteTty(serverConn, tty.WindowSize{Width: 80, Height: 24})
	floodStop := make(chan struct{})
	floodDone := make(chan struct{})
	go func() {
		defer close(floodDone)
		chunk := bytes.Repeat([]byte("a"), 512)
		for range 16 {
			select {
			case <-floodStop:
				return
			default:
			}
			if err := daemon.WriteFrame(clientConn, daemon.FrameStdin, chunk); err != nil {
				return
			}
		}
	}()

	done := make(chan error, 1)
	go func() {
		screen, _, err := InitRemoteScreen(rt, map[string]string{
			"TERM":                    "xterm-256color",
			"TCELL_NEGOTIATE":         "disable",
			"TCELL_KEYBOARD_PROTOCOL": "legacy",
		})
		if err != nil {
			done <- err
			return
		}
		// Give the stdin burst time to arrive before EnableMouse/Fini without reading EventQ.
		time.Sleep(50 * time.Millisecond)
		screen.EnableMouse(tcell.MouseMotionEvents, tcell.MouseButtonEvents, tcell.MouseDragEvents)
		screen.EnablePaste()
		screen.Fini()
		done <- nil
	}()

	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("InitRemoteScreen failed under input flood: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("InitRemoteScreen/EnableMouse/Fini deadlocked under stdin flood")
	}
	close(floodStop)
	_ = clientConn.Close()
	<-floodDone
	<-drainDone
}

func TestAttachWithOptionsForwardsWorkspaceMode(t *testing.T) {
	if !daemon.Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	t.Setenv("TERM", "xterm-256color")
	t.Setenv("TCELL_NEGOTIATE", "disable")
	t.Setenv("TCELL_KEYBOARD_PROTOCOL", "legacy")

	dir := shortTestDir(t)
	root := daemon.CanonicalPath(t.TempDir())
	cfgPath := filepath.Join(root, "config.json")
	sockPath := testDaemonEndpoint(dir, cfgPath, "att00001")
	metaPath := filepath.Join(dir, "att00001.json")
	srv, err := daemon.NewServer("att00001", sockPath, metaPath, cfgPath, "test", root)
	if err != nil {
		t.Fatal(err)
	}
	host := NewHost(srv)
	srv.Start(5 * time.Second)
	defer srv.Close()

	cases := []struct {
		name      string
		useLegacy bool
		sendMode  string
		wantMode  string
	}{
		{name: "ade", sendMode: "ade", wantMode: "ade"},
		{name: "ide_normalized", sendMode: " IDE ", wantMode: "ide"},
		{name: "invalid_ignored", sendMode: "bogus", wantMode: ""},
		{name: "legacy_attach", useLegacy: true, wantMode: ""},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			localTty := newFakeLocalTty(80, 24)
			done := make(chan error, 1)
			go func() {
				var aerr error
				if tc.useLegacy {
					_, aerr = AttachWithOptions(sockPath, root, "", localTty, AttachOptions{})
				} else {
					_, aerr = AttachWithOptions(sockPath, root, "", localTty, AttachOptions{WorkspaceMode: tc.sendMode})
				}
				done <- aerr
			}()

			var ac AttachConnection
			select {
			case ac = <-host.AttachCh():
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for server attach")
			}
			if ac.WorkspaceMode != tc.wantMode {
				t.Fatalf("AttachConnection.WorkspaceMode = %q, want %q", ac.WorkspaceMode, tc.wantMode)
			}
			ac.RemoteTTY.SetDetachNotice(daemon.DetachBackground, "detached", 0)
			ac.Screen.Fini()

			select {
			case aerr := <-done:
				if aerr != nil {
					t.Fatalf("attach returned error: %v", aerr)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("timed out waiting for client attach exit")
			}
		})
	}
}
