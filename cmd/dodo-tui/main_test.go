package main

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/client"
	"dodo/internal/daemon"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

type stubTTY struct {
	closed atomic.Int32
}

func (s *stubTTY) Start() error             { return nil }
func (s *stubTTY) Stop() error              { return nil }
func (s *stubTTY) Drain() error             { return nil }
func (s *stubTTY) NotifyResize(chan<- bool) {}
func (s *stubTTY) WindowSize() (tcell.WindowSize, error) {
	return tcell.WindowSize{Width: 80, Height: 24}, nil
}
func (s *stubTTY) Read([]byte) (int, error)    { return 0, nil }
func (s *stubTTY) Write(p []byte) (int, error) { return len(p), nil }
func (s *stubTTY) Close() error {
	s.closed.Add(1)
	return nil
}

type failingInitScreen struct {
	tcell.Screen
	initErr error
}

func (f *failingInitScreen) Init() error { return f.initErr }

type fakeQueries struct {
	snap      appport.WorkspaceSnapshot
	err       error
	onListing func()
}

func (f *fakeQueries) ListWorkspaces(context.Context) (appport.WorkspaceSnapshot, error) {
	if f.onListing != nil {
		f.onListing()
	}
	if f.err != nil {
		return appport.WorkspaceSnapshot{}, f.err
	}
	return f.snap, nil
}

func newTestScreen(t *testing.T) tcell.Screen {
	t.Helper()
	scr, err := tcell.NewTerminfoScreenFromTty(vt.NewMockTerm(vt.MockOptSize{X: 100, Y: 24}))
	if err != nil {
		t.Fatalf("NewTerminfoScreenFromTty: %v", err)
	}
	return scr
}

func TestVersionFlag(t *testing.T) {
	var stdout, stderr bytes.Buffer
	listCalled := false
	ttyCalled := false
	code, err := runWithDeps([]string{"--version"}, runtimeDeps{
		stdout: &stdout,
		stderr: &stderr,
		listDaemons: func(string) ([]daemon.Info, error) {
			listCalled = true
			return nil, nil
		},
		openTTY: func() (tcell.Tty, error) {
			ttyCalled = true
			return &stubTTY{}, nil
		},
	})
	if err != nil || code != 0 {
		t.Fatalf("--version returned (%d, %v), want (0, nil)", code, err)
	}
	want := "dodo-tui " + version + " (" + buildID + ")\n"
	if stdout.String() != want {
		t.Fatalf("stdout = %q, want %q", stdout.String(), want)
	}
	if listCalled || ttyCalled {
		t.Fatalf("--version must not discover daemons or open TTY (list=%v tty=%v)", listCalled, ttyCalled)
	}
}

func TestFlagParsingHelpAndUnknownFlags(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code, err := runWithDeps([]string{"--help"}, runtimeDeps{stdout: &stdout, stderr: &stderr})
	if err != nil || code != 0 {
		t.Fatalf("--help returned (%d, %v), want (0, nil)", code, err)
	}
	if !strings.Contains(stderr.String(), "-socket") || !strings.Contains(stderr.String(), "-mode") {
		t.Fatalf("expected usage text in stderr, got %q", stderr.String())
	}

	stderr.Reset()
	code, err = runWithDeps([]string{"--definitely-unknown-flag"}, runtimeDeps{stdout: &stdout, stderr: &stderr})
	if err == nil || code != 1 {
		t.Fatalf("unknown flag returned (%d, %v), want (1, non-nil err)", code, err)
	}
}

func TestModeAndThemeValidation(t *testing.T) {
	var stderr bytes.Buffer
	code, err := runWithDeps([]string{"--mode", "invalid-mode", "--socket", "/tmp/dodo.sock"}, runtimeDeps{
		stderr: &stderr,
	})
	if code != 1 || err == nil || !strings.Contains(err.Error(), `unknown --mode "invalid-mode"`) {
		t.Fatalf("invalid --mode returned (%d, %v), want unknown --mode error", code, err)
	}

	code, err = runWithDeps([]string{"--theme", "neon-unknown-xyz", "--socket", "/tmp/dodo.sock"}, runtimeDeps{
		stderr: &stderr,
	})
	if code != 1 || err == nil || !strings.Contains(err.Error(), `unknown --theme "neon-unknown-xyz"`) {
		t.Fatalf("invalid --theme returned (%d, %v), want unknown --theme error", code, err)
	}
}

func TestDaemonDiscoveryErrorPathsAndPrecedence(t *testing.T) {
	t.Run("getwd error", func(t *testing.T) {
		var stderr bytes.Buffer
		code, err := runWithDeps(nil, runtimeDeps{
			stderr: &stderr,
			getwd:  func() (string, error) { return "", errors.New("cwd deleted") },
		})
		if code != 1 || err == nil || !strings.Contains(err.Error(), "cwd deleted") {
			t.Fatalf("getwd failure returned (%d, %v)", code, err)
		}
	})

	t.Run("daemon.List error", func(t *testing.T) {
		var stderr bytes.Buffer
		var gotCfg string
		code, err := runWithDeps([]string{"--config", "/tmp/cfg.json", "--root", "/repo/a"}, runtimeDeps{
			stderr: &stderr,
			listDaemons: func(cfg string) ([]daemon.Info, error) {
				gotCfg = cfg
				return nil, errors.New("registry unreadable")
			},
		})
		if code != 1 || err == nil || !strings.Contains(err.Error(), "registry unreadable") {
			t.Fatalf("daemon.List failure returned (%d, %v)", code, err)
		}
		if gotCfg != "/tmp/cfg.json" {
			t.Fatalf("configPath = %q, want /tmp/cfg.json", gotCfg)
		}
	})

	t.Run("no matching daemon found", func(t *testing.T) {
		var stderr bytes.Buffer
		code, err := runWithDeps([]string{"/projects/unmatched"}, runtimeDeps{
			stderr: &stderr,
			listDaemons: func(string) ([]daemon.Info, error) {
				return []daemon.Info{{ID: "d1", Root: "/projects/other", SocketPath: "/tmp/other.sock"}}, nil
			},
		})
		if code != 1 || err == nil || !strings.Contains(err.Error(), "no running dodo-server or dodo daemon found for /projects/unmatched") {
			t.Fatalf("unmatched discovery returned (%d, %v)", code, err)
		}
	})

	t.Run("root flag overrides positional arg and matches best daemon", func(t *testing.T) {
		var stderr bytes.Buffer
		var gotEndpoint string
		code, err := runWithDeps([]string{"--root", "/projects/app/sub", "/projects/ignored"}, runtimeDeps{
			stderr: &stderr,
			listDaemons: func(string) ([]daemon.Info, error) {
				return []daemon.Info{
					{ID: "d-parent", Root: "/projects/app", SocketPath: "/tmp/app.sock"},
					{ID: "d-other", Root: "/projects/ignored", SocketPath: "/tmp/ignored.sock"},
				}, nil
			},
			openTTY:   func() (tcell.Tty, error) { return &stubTTY{}, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, error) { return newTestScreen(t), nil },
			newClient: func(endpoint string, _ client.Options) appport.WorkbenchClient {
				gotEndpoint = endpoint
				return appport.WorkbenchClient{}
			},
			runV2: func(context.Context, tcell.Screen, v2RunOptions) (string, error) {
				return "detach", nil
			},
		})
		if code != 0 || err != nil {
			t.Fatalf("expected clean exit, got (%d, %v)", code, err)
		}
		if gotEndpoint != "/tmp/app.sock" {
			t.Fatalf("endpoint = %q, want /tmp/app.sock", gotEndpoint)
		}
		if !strings.Contains(stderr.String(), "Detached from dodo daemon (/projects/app)") {
			t.Fatalf("expected detach notice on stderr, got %q", stderr.String())
		}
	})

	t.Run("openTTY, newScreen, and screen.Init errors close devTty", func(t *testing.T) {
		var stderr bytes.Buffer
		code, err := runWithDeps([]string{"--socket", "/tmp/test.sock"}, runtimeDeps{
			stderr:  &stderr,
			openTTY: func() (tcell.Tty, error) { return nil, errors.New("no controlling tty") },
		})
		if code != 1 || err == nil || !strings.Contains(err.Error(), "open terminal tty: no controlling tty") {
			t.Fatalf("openTTY error returned (%d, %v)", code, err)
		}

		ttyDev := &stubTTY{}
		code, err = runWithDeps([]string{"--socket", "/tmp/dodo.sock"}, runtimeDeps{
			stderr:    &stderr,
			openTTY:   func() (tcell.Tty, error) { return ttyDev, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, error) { return nil, errors.New("terminfo missing") },
		})
		if code != 1 || err == nil || ttyDev.closed.Load() != 1 {
			t.Fatalf("newScreen error = (%d, %v, closed=%d)", code, err, ttyDev.closed.Load())
		}

		ttyDev2 := &stubTTY{}
		code, err = runWithDeps([]string{"--socket", "/tmp/dodo.sock"}, runtimeDeps{
			stderr:  &stderr,
			openTTY: func() (tcell.Tty, error) { return ttyDev2, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, error) {
				return &failingInitScreen{Screen: newTestScreen(t), initErr: errors.New("init boom")}, nil
			},
		})
		if code != 1 || err == nil || ttyDev2.closed.Load() != 1 {
			t.Fatalf("screen.Init error = (%d, %v, closed=%d)", code, err, ttyDev2.closed.Load())
		}
	})
}

func TestUIVersionFlagAndV2Routing(t *testing.T) {
	t.Run("invalid and retired v1 ui flag and env rejected", func(t *testing.T) {
		var stderr bytes.Buffer
		code, err := runWithDeps([]string{"--ui", "v1", "--socket", "/tmp/dodo.sock"}, runtimeDeps{stderr: &stderr})
		if code != 1 || err == nil || !strings.Contains(err.Error(), "retired") {
			t.Fatalf("--ui=v1 returned (%d, %v), want retired error", code, err)
		}

		code, err = runWithDeps([]string{"--socket", "/tmp/dodo.sock"}, runtimeDeps{
			stderr: &stderr,
			getenv: func(k string) string {
				if k == "DODO_UI" {
					return "v1"
				}
				return ""
			},
		})
		if code != 1 || err == nil || !strings.Contains(err.Error(), "retired") {
			t.Fatalf("DODO_UI=v1 returned (%d, %v), want retired error", code, err)
		}

		code, err = runWithDeps([]string{"--ui", "v9", "--socket", "/tmp/dodo.sock"}, runtimeDeps{stderr: &stderr})
		if code != 1 || err == nil || !strings.Contains(err.Error(), `unknown --ui "v9"`) {
			t.Fatalf("invalid --ui returned (%d, %v)", code, err)
		}

		code, err = runWithDeps([]string{"--socket", "/tmp/dodo.sock"}, runtimeDeps{
			stderr: &stderr,
			getenv: func(k string) string {
				if k == "DODO_UI" {
					return "bad"
				}
				return ""
			},
		})
		if code != 1 || err == nil || !strings.Contains(err.Error(), `unknown DODO_UI "bad"`) {
			t.Fatalf("invalid DODO_UI returned (%d, %v)", code, err)
		}
	})

	t.Run("ui v2 flag, ssh mode, theme, and daemon shutdown lifecycle", func(t *testing.T) {
		var stderr bytes.Buffer
		var gotOpts v2RunOptions
		var sdCalls []daemon.ShutdownOptions
		code, err := runWithDeps([]string{"--ui=v2", "--socket", "ssh://dev@host/repo", "--client-id", "c-v2"}, runtimeDeps{
			stderr:    &stderr,
			openTTY:   func() (tcell.Tty, error) { return &stubTTY{}, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, error) { return newTestScreen(t), nil },
			newClient: func(string, client.Options) appport.WorkbenchClient { return appport.WorkbenchClient{} },
			runV2: func(_ context.Context, _ tcell.Screen, opts v2RunOptions) (string, error) {
				gotOpts = opts
				return "detach", nil
			},
		})
		if code != 0 || err != nil {
			t.Fatalf("--ui=v2 returned (%d, %v)", code, err)
		}
		if gotOpts.ThemeName != "auto" || gotOpts.ModeLabel != "v2/ssh" || gotOpts.ClientID != "c-v2" {
			t.Fatalf("unexpected v2 opts: %+v", gotOpts)
		}
		if !strings.Contains(stderr.String(), "dodo-tui --socket ssh://dev@host/repo") {
			t.Fatalf("expected clean reattach hint in stderr, got %q", stderr.String())
		}

		stderr.Reset()
		gotOpts = v2RunOptions{}
		code, err = runWithDeps([]string{"--theme", "high-contrast", "--socket", "/tmp/dodo.sock"}, runtimeDeps{
			stderr: &stderr,
			getenv: func(k string) string {
				if k == "DODO_UI" {
					return "v2"
				}
				return ""
			},
			openTTY:   func() (tcell.Tty, error) { return &stubTTY{}, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, error) { return newTestScreen(t), nil },
			newClient: func(string, client.Options) appport.WorkbenchClient { return appport.WorkbenchClient{} },
			shutdownDaemon: func(_ string, opts daemon.ShutdownOptions) error {
				sdCalls = append(sdCalls, opts)
				return nil
			},
			runV2: func(ctx context.Context, _ tcell.Screen, opts v2RunOptions) (string, error) {
				gotOpts = opts
				if err := opts.OnShutdownDaemon(ctx, false); err != nil {
					t.Fatalf("OnShutdownDaemon: %v", err)
				}
				return "shutdown", nil
			},
		})
		if code != 0 || err != nil || gotOpts.ThemeName != "high-contrast" || gotOpts.ModeLabel != "v2" {
			t.Fatalf("DODO_UI=v2 high-contrast = (%d, %v, opts=%+v)", code, err, gotOpts)
		}
		if len(sdCalls) != 1 || sdCalls[0].Force || !sdCalls[0].IdleOnly || !sdCalls[0].KeepSession {
			t.Fatalf("unexpected shutdown opts: %+v", sdCalls)
		}
		if !strings.Contains(stderr.String(), "Stopped dodo daemon (/tmp/dodo.sock)") {
			t.Fatalf("expected stopped notice, got %q", stderr.String())
		}
	})

	t.Run("default runV2 wires real uiapp.RunWithReason and detaches cleanly", func(t *testing.T) {
		var stderr bytes.Buffer
		scr := newTestScreen(t)
		listed := make(chan struct{}, 1)
		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		go func() {
			<-listed
			scr.EventQ() <- tcell.NewEventKey(tcell.KeyCtrlB, "", tcell.ModCtrl)
			scr.EventQ() <- tcell.NewEventKey(tcell.KeyRune, "d", tcell.ModNone)
		}()

		code, err := runWithDeps([]string{"--socket", "/tmp/dodo.sock"}, runtimeDeps{
			stderr:    &stderr,
			openTTY:   func() (tcell.Tty, error) { return &stubTTY{}, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, error) { return scr, nil },
			notifyContext: func(context.Context) (context.Context, context.CancelFunc) {
				return ctx, cancel
			},
			newClient: func(string, client.Options) appport.WorkbenchClient {
				return appport.WorkbenchClient{
					Queries: &fakeQueries{
						snap: appport.WorkspaceSnapshot{
							DaemonID:          "d-v2",
							ActiveWorkspaceID: 1,
							Workspaces:        []appport.WorkspaceInfo{{ID: 1, Ref: "w1", Title: "main", Active: true}},
						},
						onListing: func() {
							select {
							case listed <- struct{}{}:
							default:
							}
						},
					},
				}
			},
		})
		if code != 0 || err != nil {
			t.Fatalf("default runV2 returned (%d, %v)", code, err)
		}
		if !strings.Contains(stderr.String(), "dodo-tui --socket /tmp/dodo.sock") {
			t.Fatalf("expected clean detach notice on stderr, got %q", stderr.String())
		}
	})

	t.Run("mode attach routes to v2 workbench client", func(t *testing.T) {
		var stderr bytes.Buffer
		v2Called := false
		code, err := runWithDeps([]string{"--mode=attach", "--socket", "/tmp/dodo.sock"}, runtimeDeps{
			stderr:    &stderr,
			openTTY:   func() (tcell.Tty, error) { return &stubTTY{}, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, error) { return newTestScreen(t), nil },
			newClient: func(string, client.Options) appport.WorkbenchClient { return appport.WorkbenchClient{} },
			runV2: func(context.Context, tcell.Screen, v2RunOptions) (string, error) {
				v2Called = true
				return "detach", nil
			},
		})
		if code != 0 || err != nil || !v2Called {
			t.Fatalf("--mode=attach = (%d, %v, v2=%v)", code, err, v2Called)
		}
	})
}

func TestDefaultClientIDsIsolateTerminalViewports(t *testing.T) {
	seen := map[string]bool{}
	for range 2 {
		var id string
		code, err := runWithDeps([]string{"--ui=v2", "--socket", "/tmp/dodo.sock"}, runtimeDeps{
			stderr:    &bytes.Buffer{},
			openTTY:   func() (tcell.Tty, error) { return &stubTTY{}, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, error) { return newTestScreen(t), nil },
			newClient: func(_ string, opts client.Options) appport.WorkbenchClient {
				id = opts.ClientID
				return appport.WorkbenchClient{}
			},
			runV2: func(_ context.Context, _ tcell.Screen, opts v2RunOptions) (string, error) {
				if opts.ClientID != id {
					t.Fatalf("UI ID %q and transport ID %q differ", opts.ClientID, id)
				}
				return "detach", nil
			},
		})
		if err != nil || code != 0 || id == "" || seen[id] {
			t.Fatalf("client ID %q, exit %d, err=%v", id, code, err)
		}
		seen[id] = true
	}
}
