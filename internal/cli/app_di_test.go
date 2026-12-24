package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"net"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/daemon"
)

type recordedRPC struct {
	Sock   string
	Action string
	Req    any
}

type fakeDaemonClient struct {
	mu          sync.Mutex
	daemons     []daemon.Info
	rpcs        []recordedRPC
	controlFunc func(ctx context.Context, sockPath, action string, req, resp any) error
}

func (f *fakeDaemonClient) EndpointExists(sock string) bool {
	for _, d := range f.daemons {
		if d.SocketPath == sock {
			return true
		}
	}
	return false
}
func (f *fakeDaemonClient) Dial(context.Context, string, time.Duration) (net.Conn, error) {
	c1, c2 := net.Pipe()
	_ = c2.Close()
	return c1, nil
}
func (f *fakeDaemonClient) StopWithOptions(info daemon.Info, opts daemon.ShutdownOptions) error {
	return f.ShutdownWithOptions(info.SocketPath, opts)
}
func (f *fakeDaemonClient) ClearSessionSnapshot(string, string) {}
func (f *fakeDaemonClient) Control(ctx context.Context, sockPath, action string, req, resp any) error {
	f.mu.Lock()
	f.rpcs = append(f.rpcs, recordedRPC{Sock: sockPath, Action: action, Req: req})
	fn := f.controlFunc
	f.mu.Unlock()
	if fn != nil {
		return fn(ctx, sockPath, action, req, resp)
	}
	return nil
}

func (f *fakeDaemonClient) Subscribe(context.Context, string, daemon.MuxSubscribeRequest, func(json.RawMessage) error) error {
	return nil
}

func (f *fakeDaemonClient) List(string) ([]daemon.Info, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return append([]daemon.Info(nil), f.daemons...), nil
}

func (f *fakeDaemonClient) ListInDir(string) ([]daemon.Info, error) {
	return f.List("")
}

func (f *fakeDaemonClient) WithRegistryLock(_ string, fn func() error) error {
	return fn()
}

func (f *fakeDaemonClient) ProjectForRoot(string, string) (daemon.Project, bool, error) {
	return daemon.Project{}, false, nil
}

func (f *fakeDaemonClient) Ping(string, time.Duration) (daemon.WelcomeResponse, error) {
	return daemon.WelcomeResponse{ID: "d1", Root: "/proj"}, nil
}

func (f *fakeDaemonClient) ShutdownWithOptions(string, daemon.ShutdownOptions) error {
	return nil
}

func (f *fakeDaemonClient) SpawnAndWait(string, []string, time.Duration) error {
	return nil
}

func (f *fakeDaemonClient) NotifyConfigChanged(context.Context, string, string) {
}

func TestAppDIConcurrentIsolation(t *testing.T) {
	t.Parallel()
	var wg sync.WaitGroup
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			ver := "1.0.0-a"
			bid := "aaa"
			if id == 1 {
				ver = "2.0.0-b"
				bid = "bbb"
			}
			for j := 0; j < 20; j++ {
				var out bytes.Buffer
				app := New(Options{
					Build: BuildInfo{Version: ver, BuildID: bid},
					Env:   MuxCLIEnv{Stdout: &out, Stderr: &bytes.Buffer{}},
				})
				code, err := app.Run([]string{"--version"})
				if err != nil || code != 0 {
					t.Errorf("Run(--version) = (%d, %v)", code, err)
					return
				}
				want := "dodo " + ver + " (" + bid + ")"
				if got := strings.TrimSpace(out.String()); got != want {
					t.Errorf("version output = %q, want %q", got, want)
					return
				}
			}
		}(i)
	}
	wg.Wait()
}

func TestCLIWithFakeDaemonMuxListAndSend(t *testing.T) {
	t.Parallel()
	fc := &fakeDaemonClient{
		daemons: []daemon.Info{{ID: "d1", Root: "/proj", SocketPath: "/fake.sock"}},
		controlFunc: func(_ context.Context, _, action string, _, resp any) error {
			switch action {
			case daemon.ActionMuxList:
				raw, _ := json.Marshal(daemon.MuxListResponse{
					Workspaces: []daemon.MuxWorkspaceInfo{{ID: 1, Ref: "w1", Title: "main"}},
				})
				return json.Unmarshal(raw, resp)
			case daemon.ActionMuxSend:
				raw, _ := json.Marshal(map[string]any{"paneRef": "w1:t1:p1"})
				return json.Unmarshal(raw, resp)
			}
			return nil
		},
	}

	var out bytes.Buffer
	app := New(Options{
		Client: fc,
		Env: MuxCLIEnv{
			Stdout: &out,
			Stderr: &bytes.Buffer{},
			Getenv: func(k string) string {
				if k == "DODO_DAEMON_SOCK" {
					return "/fake.sock"
				}
				return ""
			},
			Getwd: func() (string, error) { return "/proj", nil },
		},
	})
	code, err := app.Run([]string{"mux", "--json", "ls"})
	if err != nil || code != 0 {
		t.Fatalf("mux ls = (%d, %v)", code, err)
	}
	if !strings.Contains(out.String(), `"title": "main"`) {
		t.Fatalf("unexpected mux ls output:\n%s", out.String())
	}

	out.Reset()
	code, err = app.Run([]string{"mux", "send", "-t", "w1:t1:p1", "echo hi", "Enter"})
	if err != nil || code != 0 {
		t.Fatalf("mux send = (%d, %v)", code, err)
	}
	if len(fc.rpcs) != 2 || fc.rpcs[1].Action != daemon.ActionMuxSend {
		t.Fatalf("unexpected RPC sequence: %+v", fc.rpcs)
	}
}

func TestCLIWithFakeDaemonOrchestrationAndGroup(t *testing.T) {
	t.Parallel()
	fc := &fakeDaemonClient{
		daemons: []daemon.Info{{ID: "d1", Root: "/proj", SocketPath: "/fake.sock"}},
		controlFunc: func(_ context.Context, _, action string, _, resp any) error {
			switch action {
			case daemon.ActionMuxGroup:
				raw, _ := json.Marshal(map[string]any{"groups": []any{}})
				return json.Unmarshal(raw, resp)
			default:
				raw, _ := json.Marshal(map[string]any{"ok": true})
				return json.Unmarshal(raw, resp)
			}
		},
	}
	var out bytes.Buffer
	app := New(Options{
		Client: fc,
		Env: MuxCLIEnv{
			Stdout: &out,
			Stderr: &bytes.Buffer{},
			Getenv: func(k string) string {
				if k == "DODO_DAEMON_SOCK" {
					return "/fake.sock"
				}
				return ""
			},
			Getwd: func() (string, error) { return "/proj", nil },
		},
	})
	if code, err := app.Run([]string{"group", "--json", "list"}); err != nil || code != 0 {
		t.Fatalf("group list = (%d, %v)", code, err)
	}
	if code, err := app.Run([]string{"run", "list", "--json"}); err != nil || code != 0 {
		t.Fatalf("run list = (%d, %v)", code, err)
	}
	if len(fc.rpcs) != 2 || fc.rpcs[0].Action != daemon.ActionMuxGroup || fc.rpcs[1].Action != "mux.orchestration" {
		t.Fatalf("unexpected RPCs: %+v", fc.rpcs)
	}
}

func TestRootFlagDiagnostics(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		arg        string
		code       int
		diagnostic string
	}{
		{"--invalid", 2, "flag provided but not defined"},
		{"--agent-max-steps=abc", 2, "invalid value"},
		{"--help", 0, "Usage: dodo"},
	} {
		var stderr bytes.Buffer
		app := New(Options{Env: MuxCLIEnv{Stderr: &stderr}})
		code, err := app.Run([]string{tc.arg})
		if code != tc.code || err != nil || strings.Count(stderr.String(), tc.diagnostic) != 1 {
			t.Fatalf("%s: code=%d err=%v stderr=%q", tc.arg, code, err, stderr.String())
		}
	}
}

func TestStaleEnvSocketFallsBackToRegistry(t *testing.T) {
	t.Parallel()
	if !daemon.Supported() {
		t.Skip("no daemon support")
	}
	fc := &fakeDaemonClient{daemons: []daemon.Info{{ID: "live", SocketPath: "live.sock", Root: t.TempDir()}}}
	var out bytes.Buffer
	app := New(Options{Client: fc, Env: MuxCLIEnv{Stdout: &out, Getenv: func(k string) string {
		switch k {
		case "DODO_DAEMON_SOCK":
			return "missing.sock"
		case "DODO_DAEMON_ID":
			return "live"
		}
		return ""
	}}})
	if code, err := app.Run([]string{"mux", "ls", "--json"}); err != nil || code != 0 {
		t.Fatalf("ls: %d %v", code, err)
	}
	if len(fc.rpcs) != 1 || fc.rpcs[0].Sock != "live.sock" {
		t.Fatalf("unexpected RPCs: %+v", fc.rpcs)
	}
}

type lifecycleClient struct {
	fakeDaemonClient
	stopped string
	cleared string
	keep    bool
}

func (f *lifecycleClient) StopWithOptions(info daemon.Info, opts daemon.ShutdownOptions) error {
	f.stopped = info.ID
	f.keep = opts.KeepSession
	return nil
}
func (f *lifecycleClient) ClearSessionSnapshot(_, root string) { f.cleared = root }

func TestInjectedDaemonStop(t *testing.T) {
	if !daemon.Supported() {
		t.Skip("no daemon support")
	}
	root := t.TempDir()
	t.Setenv("DODO_DAEMON_DIR", t.TempDir())
	fc := &lifecycleClient{}
	fc.daemons = []daemon.Info{{ID: "a1", Root: root, SocketPath: "test.sock", PID: 123}}
	var out bytes.Buffer
	app := New(Options{Client: fc, Env: MuxCLIEnv{Stdout: &out}})
	if code, err := app.Run([]string{"mux", "--socket", "test.sock", "stop", "--json"}); err != nil || code != 0 {
		t.Fatalf("stop: %d %v", code, err)
	}
	if fc.stopped != "a1" || fc.keep || fc.cleared != root {
		t.Fatalf("stop=%q keep=%t clear=%q", fc.stopped, fc.keep, fc.cleared)
	}
}
