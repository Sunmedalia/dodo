package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/daemon"
)

type lifecycleCall struct {
	Op          string
	Action      string
	DaemonID    string
	KeepSession bool
	Force       bool
	SpawnArgs   []string
	ClearedRoot string
}

type recordingDaemonClient struct {
	mu           sync.Mutex
	daemons      []daemon.Info
	calls        []lifecycleCall
	stopErr      error
	shutdownErr  error
	spawnErr     error
	saveErr      error
	dialFn       func(ctx context.Context, sockPath string, timeout time.Duration) (net.Conn, error)
	onStopRemove bool
}

var _ DaemonClient = (*recordingDaemonClient)(nil)

func (r *recordingDaemonClient) EndpointExists(sockPath string) bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.daemons {
		if d.SocketPath == sockPath {
			return true
		}
	}
	return false
}

func (r *recordingDaemonClient) Dial(ctx context.Context, sockPath string, timeout time.Duration) (net.Conn, error) {
	r.mu.Lock()
	r.calls = append(r.calls, lifecycleCall{Op: "dial", Action: sockPath})
	fn := r.dialFn
	r.mu.Unlock()
	if fn != nil {
		return fn(ctx, sockPath, timeout)
	}
	return nil, errors.New("dial not configured")
}

func (r *recordingDaemonClient) Control(_ context.Context, _ string, action string, _ any, resp any) error {
	r.mu.Lock()
	r.calls = append(r.calls, lifecycleCall{Op: "control", Action: action})
	saveErr := r.saveErr
	r.mu.Unlock()
	if action == daemon.ActionMuxSaveSession {
		if saveErr != nil {
			return saveErr
		}
		if resp != nil {
			raw, _ := json.Marshal(daemon.MuxSessionSnapshotResponse{OK: true, Workspaces: 1, Tabs: 2, Panes: 3})
			return json.Unmarshal(raw, resp)
		}
	}
	return nil
}

func (r *recordingDaemonClient) Subscribe(context.Context, string, daemon.MuxSubscribeRequest, func(json.RawMessage) error) error {
	return nil
}

func (r *recordingDaemonClient) List(string) ([]daemon.Info, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return append([]daemon.Info(nil), r.daemons...), nil
}

func (r *recordingDaemonClient) ListInDir(string) ([]daemon.Info, error) {
	return r.List("")
}

func (r *recordingDaemonClient) Ping(sockPath string, _ time.Duration) (daemon.WelcomeResponse, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for _, d := range r.daemons {
		if d.SocketPath == sockPath {
			return daemon.WelcomeResponse{ID: d.ID, PID: d.PID, Root: d.Root}, nil
		}
	}
	return daemon.WelcomeResponse{}, errors.New("not found")
}

func (r *recordingDaemonClient) StopWithOptions(info daemon.Info, opts daemon.ShutdownOptions) error {
	r.mu.Lock()
	r.calls = append(r.calls, lifecycleCall{
		Op:          "stop",
		DaemonID:    info.ID,
		KeepSession: opts.KeepSession,
		Force:       opts.Force,
	})
	err := r.stopErr
	if err == nil && r.onStopRemove {
		var kept []daemon.Info
		for _, d := range r.daemons {
			if d.ID != info.ID {
				kept = append(kept, d)
			}
		}
		r.daemons = kept
	}
	r.mu.Unlock()
	return err
}

func (r *recordingDaemonClient) ShutdownWithOptions(sockPath string, opts daemon.ShutdownOptions) error {
	r.mu.Lock()
	r.calls = append(r.calls, lifecycleCall{
		Op:          "shutdown",
		Action:      sockPath,
		KeepSession: opts.KeepSession,
		Force:       opts.Force,
	})
	err := r.shutdownErr
	r.mu.Unlock()
	return err
}

func (r *recordingDaemonClient) ClearSessionSnapshot(_ string, root string) {
	r.mu.Lock()
	r.calls = append(r.calls, lifecycleCall{Op: "clear-snapshot", ClearedRoot: root})
	r.mu.Unlock()
}

func (r *recordingDaemonClient) SpawnAndWait(_ string, args []string, _ time.Duration) error {
	r.mu.Lock()
	r.calls = append(r.calls, lifecycleCall{Op: "spawn", SpawnArgs: append([]string(nil), args...)})
	err := r.spawnErr
	r.mu.Unlock()
	return err
}

func (r *recordingDaemonClient) NotifyConfigChanged(context.Context, string, string) {}

func (r *recordingDaemonClient) WithRegistryLock(_ string, fn func() error) error {
	return fn()
}

func (r *recordingDaemonClient) ProjectForRoot(string, string) (daemon.Project, bool, error) {
	return daemon.Project{}, false, nil
}

func (r *recordingDaemonClient) ops() []string {
	r.mu.Lock()
	defer r.mu.Unlock()
	out := make([]string, 0, len(r.calls))
	for _, c := range r.calls {
		if c.Action != "" && c.Op == "control" {
			out = append(out, c.Op+":"+c.Action)
		} else {
			out = append(out, c.Op)
		}
	}
	return out
}

func TestCLIMuxRestartSaveStopSpawnOrdering(t *testing.T) {
	t.Parallel()
	if !daemon.Supported() {
		t.Skip("daemon unsupported on this platform")
	}

	root := daemon.CanonicalPath(t.TempDir())
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	rec := &recordingDaemonClient{
		onStopRemove: true,
		daemons: []daemon.Info{
			{ID: "d-old", PID: 9001, Root: root, SocketPath: "/fake/d-old.sock"},
		},
	}

	var stdout, stderr bytes.Buffer
	app := New(Options{
		Client: rec,
		Env: MuxCLIEnv{
			Stdout: &stdout,
			Stderr: &stderr,
			Getenv: func(k string) string { return "" },
			Getwd:  func() (string, error) { return root, nil },
		},
	})

	code, err := app.Run([]string{"mux", "--config", cfgPath, "--dir", root, "--json", "restart"})
	if err != nil || code != 0 {
		t.Fatalf("mux restart = (%d, %v), stderr=%q", code, err, stderr.String())
	}

	wantOps := []string{"control:" + daemon.ActionMuxSaveSession, "stop", "spawn"}
	if got := rec.ops(); !slices.Equal(got, wantOps) {
		t.Fatalf("restart op sequence = %v, want %v", got, wantOps)
	}
	if !rec.calls[1].KeepSession {
		t.Fatal("restart must stop old daemon with KeepSession=true")
	}
	if !slices.Contains(rec.calls[2].SpawnArgs, "--daemon-restore-session") {
		t.Fatalf("restart must spawn replacement with --daemon-restore-session, got args=%v", rec.calls[2].SpawnArgs)
	}
	if !slices.Contains(rec.calls[2].SpawnArgs, "--daemon-no-tui") {
		t.Fatalf("restart default must spawn replacement with --daemon-no-tui, got args=%v", rec.calls[2].SpawnArgs)
	}
}

func TestCLIMuxRestartStopFailureDoesNotSpawnOrClearSnapshot(t *testing.T) {
	t.Parallel()
	if !daemon.Supported() {
		t.Skip("daemon unsupported on this platform")
	}

	root := daemon.CanonicalPath(t.TempDir())
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	rec := &recordingDaemonClient{
		daemons: []daemon.Info{
			{ID: "d-busy", PID: 9002, Root: root, SocketPath: "/fake/d-busy.sock"},
		},
		stopErr: errors.New("refused: unsaved buffer"),
	}

	var stdout, stderr bytes.Buffer
	app := New(Options{
		Client: rec,
		Env: MuxCLIEnv{
			Stdout: &stdout,
			Stderr: &stderr,
			Getenv: func(k string) string { return "" },
			Getwd:  func() (string, error) { return root, nil },
		},
	})

	code, err := app.Run([]string{"mux", "--config", cfgPath, "--dir", root, "restart"})
	if code == 0 || err == nil || !strings.Contains(err.Error(), "unsaved buffer") {
		t.Fatalf("expected stop failure, got code=%d err=%v", code, err)
	}

	for _, c := range rec.calls {
		if c.Op == "spawn" {
			t.Fatalf("stop failure MUST NOT spawn replacement daemon, calls=%+v", rec.calls)
		}
		if c.Op == "clear-snapshot" {
			t.Fatalf("stop failure MUST NOT clear session snapshot, calls=%+v", rec.calls)
		}
	}
}

func TestCLIMuxStopAndKillDaemonSnapshotSafety(t *testing.T) {
	t.Parallel()
	if !daemon.Supported() {
		t.Skip("daemon unsupported on this platform")
	}

	root := daemon.CanonicalPath(t.TempDir())
	cfgPath := filepath.Join(t.TempDir(), "config.json")

	t.Run("StopFailurePreservesSnapshot", func(t *testing.T) {
		t.Parallel()
		rec := &recordingDaemonClient{
			daemons: []daemon.Info{{ID: "d1", PID: 1001, Root: root, SocketPath: "/fake/d1.sock"}},
			stopErr: errors.New("attached client"),
		}
		app := New(Options{Client: rec, Env: MuxCLIEnv{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, Getenv: func(string) string { return "" }}})
		code, err := app.Run([]string{"mux", "--config", cfgPath, "--dir", root, "stop"})
		if code == 0 || err == nil {
			t.Fatalf("expected stop error, got code=%d err=%v", code, err)
		}
		if slices.Contains(rec.ops(), "clear-snapshot") {
			t.Fatalf("stop failure must not clear snapshot: ops=%v", rec.ops())
		}
	})

	t.Run("StopKeepSessionPreservesSnapshot", func(t *testing.T) {
		t.Parallel()
		rec := &recordingDaemonClient{
			daemons: []daemon.Info{{ID: "d2", PID: 1002, Root: root, SocketPath: "/fake/d2.sock"}},
		}
		app := New(Options{Client: rec, Env: MuxCLIEnv{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, Getenv: func(string) string { return "" }}})
		code, err := app.Run([]string{"mux", "--config", cfgPath, "--dir", root, "stop", "--keep-session"})
		if code != 0 || err != nil {
			t.Fatalf("stop --keep-session failed: code=%d err=%v", code, err)
		}
		if slices.Contains(rec.ops(), "clear-snapshot") {
			t.Fatalf("stop --keep-session must not clear snapshot: ops=%v", rec.ops())
		}
		if !rec.calls[0].KeepSession {
			t.Fatal("expected KeepSession=true forwarded to StopWithOptions")
		}
	})

	t.Run("StopAndKillWithoutKeepSessionClearSnapshot", func(t *testing.T) {
		t.Parallel()
		rec := &recordingDaemonClient{
			daemons: []daemon.Info{{ID: "d3", PID: 1003, Root: root, SocketPath: "/fake/d3.sock"}},
		}
		var out bytes.Buffer
		app := New(Options{Client: rec, Env: MuxCLIEnv{Stdout: &out, Stderr: &bytes.Buffer{}, Getenv: func(string) string { return "" }}})
		code, err := app.Run([]string{"--config", cfgPath, "--kill-daemon", root})
		if code != 0 || err != nil {
			t.Fatalf("--kill-daemon failed: code=%d err=%v", code, err)
		}
		if !slices.Equal(rec.ops(), []string{"stop", "clear-snapshot"}) {
			t.Fatalf("--kill-daemon ops = %v, want [stop clear-snapshot]", rec.ops())
		}
		if !strings.Contains(out.String(), "Stopped Dodo daemon d3") {
			t.Fatalf("unexpected stdout: %q", out.String())
		}
	})

	t.Run("KillAllFailureStopsBeforeClearingFailedDaemon", func(t *testing.T) {
		t.Parallel()
		rec := &recordingDaemonClient{
			daemons: []daemon.Info{{ID: "d4", PID: 1004, Root: root, SocketPath: "/fake/d4.sock"}},
			stopErr: errors.New("busy"),
		}
		app := New(Options{Client: rec, Env: MuxCLIEnv{Stdout: &bytes.Buffer{}, Stderr: &bytes.Buffer{}, Getenv: func(string) string { return "" }}})
		code, err := app.Run([]string{"--config", cfgPath, "--kill-all-daemons"})
		if code == 0 || err == nil {
			t.Fatalf("expected --kill-all-daemons error, got code=%d err=%v", code, err)
		}
		if slices.Contains(rec.ops(), "clear-snapshot") {
			t.Fatalf("failed --kill-all-daemons must not clear snapshot: ops=%v", rec.ops())
		}
	})
}

func TestCLIDaemonBridgeInjectedClientAndStreams(t *testing.T) {
	t.Parallel()

	root := daemon.CanonicalPath(t.TempDir())
	cfgPath := filepath.Join(t.TempDir(), "config.json")

	// Pipe-backed fake daemon connection reads 4 bytes, echoes "pong:<msg>", and closes immediately.
	clientConn, serverConn := net.Pipe()
	go func() {
		defer serverConn.Close()
		buf := make([]byte, 4)
		if _, err := io.ReadFull(serverConn, buf); err == nil {
			_, _ = serverConn.Write(append([]byte("pong:"), buf...))
		}
	}()

	rec := &recordingDaemonClient{
		daemons: []daemon.Info{{ID: "d-bridge", PID: 2001, Root: root, SocketPath: "/fake/bridge.sock"}},
		dialFn: func(_ context.Context, sockPath string, _ time.Duration) (net.Conn, error) {
			if sockPath != "/fake/bridge.sock" {
				return nil, errors.New("wrong socket: " + sockPath)
			}
			return clientConn, nil
		},
	}

	var stdout, stderr bytes.Buffer
	app := New(Options{
		Client: rec,
		Env: MuxCLIEnv{
			Stdin:  strings.NewReader("ping"),
			Stdout: &stdout,
			Stderr: &stderr,
			Getenv: func(string) string { return "" },
			Getwd:  func() (string, error) { return root, nil },
		},
	})

	// Help text goes strictly to injected Stdout.
	code, err := app.Run([]string{"daemon", "--help"})
	if code != 0 || err != nil || !strings.Contains(stdout.String(), "Usage: dodo daemon bridge") {
		t.Fatalf("daemon --help = (%d, %v) stdout=%q", code, err, stdout.String())
	}
	stdout.Reset()

	// Bridge uses injected Client (resolve + Dial) and copies stdin/stdout without real sockets.
	code, err = app.Run([]string{"daemon", "bridge", "--config", cfgPath, "--dir", root})
	if code != 0 || err != nil {
		t.Fatalf("daemon bridge = (%d, %v), stderr=%q", code, err, stderr.String())
	}
	if !slices.Contains(rec.ops(), "dial") {
		t.Fatalf("expected bridge to use injected Client.Dial, ops=%v", rec.ops())
	}
	if got := stdout.String(); got != "pong:ping" {
		t.Fatalf("bridge stdout = %q, want %q", got, "pong:ping")
	}
}

func TestCLIMuxRestartSaveFailureKeepsDaemonRunning(t *testing.T) {
	t.Parallel()
	if !daemon.Supported() {
		t.Skip("daemon unsupported on this platform")
	}

	root := daemon.CanonicalPath(t.TempDir())
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	rec := &recordingDaemonClient{
		onStopRemove: true, saveErr: errors.New("disk full"),
		daemons: []daemon.Info{
			{ID: "d-old", PID: 9001, Root: root, SocketPath: "/fake/d-old.sock"},
		},
	}

	var stdout, stderr bytes.Buffer
	app := New(Options{
		Client: rec,
		Env: MuxCLIEnv{
			Stdout: &stdout,
			Stderr: &stderr,
			Getenv: func(k string) string { return "" },
			Getwd:  func() (string, error) { return root, nil },
		},
	})

	code, err := app.Run([]string{"mux", "--config", cfgPath, "--dir", root, "--json", "restart"})
	if code == 0 || err == nil || !strings.Contains(err.Error(), "disk full") || stdout.Len() != 0 {
		t.Fatalf("restart after failed save: code=%d err=%v stdout=%q", code, err, stdout.String())
	}
	if ops := rec.ops(); !slices.Equal(ops, []string{"control:" + daemon.ActionMuxSaveSession}) {
		t.Fatalf("unexpected operations after failed save: %v", ops)
	}
}
