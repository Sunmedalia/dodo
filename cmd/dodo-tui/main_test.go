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
	"dodo/internal/tui/attach"
	"dodo/internal/tui/clientapp"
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
func (s *stubTTY) Read(p []byte) (int, error)  { return 0, nil }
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

func TestModeValidation(t *testing.T) {
	var stderr bytes.Buffer
	code, err := runWithDeps([]string{"--mode", "invalid-mode", "--socket", "/tmp/dodo.sock"}, runtimeDeps{
		stderr: &stderr,
	})
	if code != 1 || err == nil || !strings.Contains(err.Error(), `unknown --mode "invalid-mode"`) {
		t.Fatalf("invalid --mode returned (%d, %v), want unknown --mode error", code, err)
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
			openTTY: func() (tcell.Tty, error) { return &stubTTY{}, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, error) {
				return newTestScreen(t), nil
			},
			newClient: func(endpoint string, _ client.Options) appport.WorkbenchClient {
				gotEndpoint = endpoint
				return appport.WorkbenchClient{}
			},
			runStructured: func(context.Context, clientapp.Options) (clientapp.ExitReason, error) {
				return clientapp.ExitDetach, nil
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

	t.Run("openTTY error", func(t *testing.T) {
		var stderr bytes.Buffer
		code, err := runWithDeps([]string{"--socket", "/tmp/test.sock"}, runtimeDeps{
			stderr:  &stderr,
			openTTY: func() (tcell.Tty, error) { return nil, errors.New("no controlling tty") },
		})
		if code != 1 || err == nil || !strings.Contains(err.Error(), "open terminal tty: no controlling tty") {
			t.Fatalf("openTTY error returned (%d, %v)", code, err)
		}
	})
}

func TestStructuredModeWiringEndToEndAndErrors(t *testing.T) {
	t.Run("wires real clientapp.New and Run cleanly", func(t *testing.T) {
		var stderr bytes.Buffer
		ttyDev := &stubTTY{}
		scr := newTestScreen(t)
		listCalled := false
		var gotEndpoint, gotClientID string

		ctx, cancel := context.WithCancel(context.Background())
		defer cancel()

		code, err := runWithDeps([]string{"--mode", "  STRUCTURED  ", "--socket", "/tmp/dodo.sock", "--client-id", "tui-42"}, runtimeDeps{
			stderr:    &stderr,
			openTTY:   func() (tcell.Tty, error) { return ttyDev, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, error) { return scr, nil },
			notifyContext: func(context.Context) (context.Context, context.CancelFunc) {
				return ctx, cancel
			},
			newClient: func(endpoint string, opts client.Options) appport.WorkbenchClient {
				gotEndpoint = endpoint
				gotClientID = opts.ClientID
				return appport.WorkbenchClient{
					Queries: &fakeQueries{
						snap: appport.WorkspaceSnapshot{
							DaemonID:          "d-1",
							ActiveWorkspaceID: 1,
							Workspaces:        []appport.WorkspaceInfo{{ID: 1, Ref: "w1", Title: "main", Active: true}},
						},
						onListing: func() {
							listCalled = true
							// Cancel after initial Refresh so App.Run exits cleanly.
							cancel()
						},
					},
				}
			},
		})
		if code != 0 || err != nil {
			t.Fatalf("structured mode returned (%d, %v), want (0, nil)", code, err)
		}
		if gotEndpoint != "/tmp/dodo.sock" || gotClientID != "tui-42" || !listCalled {
			t.Fatalf("unexpected structured wiring: endpoint=%q clientID=%q listCalled=%v", gotEndpoint, gotClientID, listCalled)
		}
	})

	t.Run("structured mode surfaces app.Run error with recovery hint", func(t *testing.T) {
		var stderr bytes.Buffer
		scr := newTestScreen(t)
		code, err := runWithDeps([]string{"--socket", "/tmp/dodo.sock"}, runtimeDeps{
			stderr:    &stderr,
			openTTY:   func() (tcell.Tty, error) { return &stubTTY{}, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, error) { return scr, nil },
			newClient: func(string, client.Options) appport.WorkbenchClient {
				return appport.WorkbenchClient{
					Queries: &fakeQueries{err: appport.NewError(appport.CodeUnavailable, "daemon offline")},
				}
			},
		})
		if code != 1 || err == nil || !strings.Contains(err.Error(), "daemon offline") || !strings.Contains(err.Error(), "dodo-server") {
			t.Fatalf("expected daemon offline error with hint, got (%d, %v)", code, err)
		}
	})

	t.Run("structured theme, ssh mode badge, and daemon shutdown lifecycle", func(t *testing.T) {
		var stderr bytes.Buffer
		code, err := runWithDeps([]string{"--theme", "neon", "--socket", "/tmp/dodo.sock"}, runtimeDeps{stderr: &stderr})
		if code != 1 || err == nil || !strings.Contains(err.Error(), `unknown --theme "neon"`) {
			t.Fatalf("invalid --theme returned (%d, %v)", code, err)
		}

		stderr.Reset()
		var gotOpts clientapp.Options
		var sdCalls []daemon.ShutdownOptions
		code, err = runWithDeps([]string{"--theme", "light", "--socket", "ssh://dev@host/repo"}, runtimeDeps{
			stderr:    &stderr,
			openTTY:   func() (tcell.Tty, error) { return &stubTTY{}, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, error) { return newTestScreen(t), nil },
			newClient: func(string, client.Options) appport.WorkbenchClient { return appport.WorkbenchClient{} },
			shutdownDaemon: func(endpoint string, opts daemon.ShutdownOptions) error {
				if endpoint != "ssh://dev@host/repo" {
					t.Fatalf("shutdown endpoint = %q", endpoint)
				}
				sdCalls = append(sdCalls, opts)
				return nil
			},
			runStructured: func(ctx context.Context, opts clientapp.Options) (clientapp.ExitReason, error) {
				gotOpts = opts
				if err := opts.OnShutdownDaemon(ctx, false); err != nil {
					t.Fatalf("OnShutdownDaemon: %v", err)
				}
				return clientapp.ExitShutdown, nil
			},
		})
		if code != 0 || err != nil {
			t.Fatalf("structured shutdown returned (%d, %v)", code, err)
		}
		if gotOpts.Theme != clientapp.ThemeLight || gotOpts.ModeLabel != "structured/ssh" {
			t.Fatalf("unexpected opts: theme=%q mode=%q", gotOpts.Theme, gotOpts.ModeLabel)
		}
		if len(sdCalls) != 1 || sdCalls[0].Force || !sdCalls[0].IdleOnly || !sdCalls[0].KeepSession {
			t.Fatalf("unexpected shutdown opts: %+v", sdCalls)
		}
		if !strings.Contains(stderr.String(), "Stopped dodo daemon (ssh://dev@host/repo)") {
			t.Fatalf("expected stopped notice on stderr, got %q", stderr.String())
		}
	})

	t.Run("newScreen error closes devTty", func(t *testing.T) {
		var stderr bytes.Buffer
		ttyDev := &stubTTY{}
		code, err := runWithDeps([]string{"--socket", "/tmp/dodo.sock"}, runtimeDeps{
			stderr:    &stderr,
			openTTY:   func() (tcell.Tty, error) { return ttyDev, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, error) { return nil, errors.New("terminfo missing") },
		})
		if code != 1 || err == nil || !strings.Contains(err.Error(), "terminfo missing") {
			t.Fatalf("newScreen error returned (%d, %v)", code, err)
		}
		if ttyDev.closed.Load() != 1 {
			t.Fatalf("expected devTty closed once on newScreen failure, got %d", ttyDev.closed.Load())
		}
	})

	t.Run("screen.Init error closes devTty", func(t *testing.T) {
		var stderr bytes.Buffer
		ttyDev := &stubTTY{}
		code, err := runWithDeps([]string{"--socket", "/tmp/dodo.sock"}, runtimeDeps{
			stderr:  &stderr,
			openTTY: func() (tcell.Tty, error) { return ttyDev, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, error) {
				return &failingInitScreen{Screen: newTestScreen(t), initErr: errors.New("init boom")}, nil
			},
		})
		if code != 1 || err == nil || !strings.Contains(err.Error(), "init boom") {
			t.Fatalf("screen.Init error returned (%d, %v)", code, err)
		}
		if ttyDev.closed.Load() != 1 {
			t.Fatalf("expected devTty closed once on screen.Init failure, got %d", ttyDev.closed.Load())
		}
	})
}

func TestAttachModeWiringAndDetachHandling(t *testing.T) {
	t.Run("error before OnAttached closes devTty", func(t *testing.T) {
		var stderr bytes.Buffer
		ttyDev := &stubTTY{}
		code, err := runWithDeps([]string{"--mode", "Attach", "--socket", "/tmp/a.sock"}, runtimeDeps{
			stderr:  &stderr,
			openTTY: func() (tcell.Tty, error) { return ttyDev, nil },
			attachWithOptions: func(endpoint, _, _ string, _ tcell.Tty, _ attach.AttachOptions) (daemon.DetachPayload, error) {
				if endpoint != "/tmp/a.sock" {
					t.Fatalf("endpoint = %q", endpoint)
				}
				return daemon.DetachPayload{}, errors.New("dial refused")
			},
		})
		if code != 1 || err == nil || !strings.Contains(err.Error(), "dial refused") {
			t.Fatalf("attach error returned (%d, %v)", code, err)
		}
		if ttyDev.closed.Load() != 1 {
			t.Fatalf("expected devTty closed once, got %d", ttyDev.closed.Load())
		}
	})

	t.Run("error after OnAttached does not double-close devTty", func(t *testing.T) {
		var stderr bytes.Buffer
		ttyDev := &stubTTY{}
		code, err := runWithDeps([]string{"--mode", "attach", "--socket", "/tmp/a.sock"}, runtimeDeps{
			stderr:  &stderr,
			openTTY: func() (tcell.Tty, error) { return ttyDev, nil },
			attachWithOptions: func(_, _, _ string, _ tcell.Tty, opts attach.AttachOptions) (daemon.DetachPayload, error) {
				opts.OnAttached()
				return daemon.DetachPayload{}, errors.New("stream dropped")
			},
		})
		if code != 1 || err == nil {
			t.Fatalf("attach drop returned (%d, %v)", code, err)
		}
		if ttyDev.closed.Load() != 0 {
			t.Fatalf("expected devTty NOT closed again after OnAttached, got %d", ttyDev.closed.Load())
		}
	})

	t.Run("DetachError returns exit code and message", func(t *testing.T) {
		var stderr bytes.Buffer
		code, err := runWithDeps([]string{"--mode", "attach", "--socket", "/tmp/a.sock"}, runtimeDeps{
			stderr:  &stderr,
			openTTY: func() (tcell.Tty, error) { return &stubTTY{}, nil },
			attachWithOptions: func(_, _, _ string, _ tcell.Tty, _ attach.AttachOptions) (daemon.DetachPayload, error) {
				return daemon.DetachPayload{Reason: daemon.DetachError, Message: "  ", ExitCode: 0}, nil
			},
		})
		if code != 1 || err == nil || err.Error() != "daemon error" {
			t.Fatalf("DetachError returned (%d, %v), want (1, 'daemon error')", code, err)
		}
	})

	t.Run("normal detach prints message to stderr and returns exit code", func(t *testing.T) {
		var stderr bytes.Buffer
		code, err := runWithDeps([]string{"--mode", "attach", "--socket", "/tmp/a.sock"}, runtimeDeps{
			stderr:  &stderr,
			openTTY: func() (tcell.Tty, error) { return &stubTTY{}, nil },
			attachWithOptions: func(_, _, _ string, _ tcell.Tty, _ attach.AttachOptions) (daemon.DetachPayload, error) {
				return daemon.DetachPayload{Message: "detached cleanly", ExitCode: 0}, nil
			},
		})
		if code != 0 || err != nil || !strings.Contains(stderr.String(), "detached cleanly") {
			t.Fatalf("normal detach returned (%d, %v, stderr=%q)", code, err, stderr.String())
		}
	})
}

func TestUIVersionFlagAndV2Routing(t *testing.T) {
	t.Run("invalid ui flag and env rejected", func(t *testing.T) {
		var stderr bytes.Buffer
		code, err := runWithDeps([]string{"--ui", "v9", "--socket", "/tmp/dodo.sock"}, runtimeDeps{stderr: &stderr})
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

	t.Run("ui v2 flag and DODO_UI env dispatch runV2 with auto theme and notices", func(t *testing.T) {
		var stderr bytes.Buffer
		var gotOpts v2RunOptions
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
		if !strings.Contains(stderr.String(), "dodo-tui --ui=v2 --socket ssh://dev@host/repo") {
			t.Fatalf("expected v2 reattach hint in stderr, got %q", stderr.String())
		}

		// DODO_UI=v2 env fallback with high-contrast theme + shutdown notice.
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
			runV2: func(_ context.Context, _ tcell.Screen, opts v2RunOptions) (string, error) {
				gotOpts = opts
				return "shutdown", nil
			},
		})
		if code != 0 || err != nil || gotOpts.ThemeName != "high-contrast" || gotOpts.ModeLabel != "v2" {
			t.Fatalf("DODO_UI=v2 high-contrast = (%d, %v, opts=%+v)", code, err, gotOpts)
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

		code, err := runWithDeps([]string{"--ui=v2", "--socket", "/tmp/dodo.sock"}, runtimeDeps{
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
		if !strings.Contains(stderr.String(), "dodo-tui --ui=v2 --socket /tmp/dodo.sock") {
			t.Fatalf("expected v2 detach notice on stderr, got %q", stderr.String())
		}
	})
}
