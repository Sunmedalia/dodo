package main

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/cli"
	"dodo/internal/client"
	"dodo/internal/daemon"
	"dodo/internal/tui/clientapp"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

type stubDevTTY struct{}

func (stubDevTTY) Start() error             { return nil }
func (stubDevTTY) Stop() error              { return nil }
func (stubDevTTY) Drain() error             { return nil }
func (stubDevTTY) NotifyResize(chan<- bool) {}
func (stubDevTTY) WindowSize() (tcell.WindowSize, error) {
	return tcell.WindowSize{Width: 100, Height: 24}, nil
}
func (stubDevTTY) Read([]byte) (int, error)    { return 0, nil }
func (stubDevTTY) Write(p []byte) (int, error) { return len(p), nil }
func (stubDevTTY) Close() error                { return nil }

func TestCmdDodoClientModeValidationAndHooks(t *testing.T) {
	hooks := buildRuntimeHooks()
	if hooks.AttachLocal == nil || hooks.AttachRemote == nil || hooks.AttachMux == nil || hooks.RunDaemonServer == nil || hooks.RunStandalone == nil {
		t.Fatalf("expected all runtime hooks wired: %+v", hooks)
	}

	code, err := cli.Run([]string{"--client-mode=invalid"}, cli.BuildInfo{Version: version, BuildID: buildID}, hooks)
	if code != 2 || err == nil || !strings.Contains(err.Error(), "legacy") || !strings.Contains(err.Error(), "structured") {
		t.Fatalf("cli.Run(--client-mode=invalid) = (%d, %v), want exit 2 with allowed values", code, err)
	}

	t.Setenv("DODO_CLIENT_MODE", "unsupported")
	code, err = cli.Run([]string{}, cli.BuildInfo{Version: version, BuildID: buildID}, hooks)
	if code != 2 || err == nil || !strings.Contains(err.Error(), "DODO_CLIENT_MODE") {
		t.Fatalf("cli.Run(DODO_CLIENT_MODE=unsupported) = (%d, %v), want exit 2", code, err)
	}

	// Config clientMode precedence through cmd/dodo cli.Run: flag > env > config > legacy.
	t.Setenv("DODO_CLIENT_MODE", "")
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.jsonc")
	if err := os.WriteFile(cfgPath, []byte(`{"clientMode": "structured"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	var gotLocal cli.AttachLocalRequest
	stubHooks := hooks
	stubHooks.AttachLocal = func(req cli.AttachLocalRequest) (int, error) {
		gotLocal = req
		return 0, nil
	}
	if daemon.Supported() {
		code, err = cli.Run([]string{"--config", cfgPath, cfgDir}, cli.BuildInfo{Version: version, BuildID: buildID}, stubHooks)
		if code != 0 || err != nil || gotLocal.ClientMode != cli.ClientModeStructured {
			t.Fatalf("config structured via cli.Run = (%d, %v, mode=%q)", code, err, gotLocal.ClientMode)
		}
		t.Setenv("DODO_CLIENT_MODE", "legacy")
		code, err = cli.Run([]string{"--config", cfgPath, cfgDir}, cli.BuildInfo{Version: version, BuildID: buildID}, stubHooks)
		if code != 0 || err != nil || gotLocal.ClientMode != cli.ClientModeLegacy {
			t.Fatalf("env override via cli.Run = (%d, %v, mode=%q)", code, err, gotLocal.ClientMode)
		}
		code, err = cli.Run([]string{"--config", cfgPath, "--client-mode=structured", cfgDir}, cli.BuildInfo{Version: version, BuildID: buildID}, stubHooks)
		if code != 0 || err != nil || gotLocal.ClientMode != cli.ClientModeStructured {
			t.Fatalf("flag override via cli.Run = (%d, %v, mode=%q)", code, err, gotLocal.ClientMode)
		}
	}
}

func TestRunStructuredClientLifecycleDetachShutdownAndErrors(t *testing.T) {
	newMockScr := func(t *testing.T) tcell.Screen {
		t.Helper()
		scr, err := tcell.NewTerminfoScreenFromTty(vt.NewMockTerm(vt.MockOptSize{X: 100, Y: 24}))
		if err != nil {
			t.Fatal(err)
		}
		return scr
	}

	t.Run("detach_prints_headless_reattach_hint_and_wires_light_theme", func(t *testing.T) {
		cfgDir := t.TempDir()
		cfgPath := filepath.Join(cfgDir, "config.json")
		if err := os.WriteFile(cfgPath, []byte(`{"theme": {"mode": "light"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		var gotOpts clientapp.Options
		code, err := runStructuredClientWith(structuredClientRequest{
			SocketPath: "/tmp/headless.sock",
			ConfigPath: cfgPath,
			Root:       "/repo/demo",
			Stderr:     &stderr,
		}, structuredClientDeps{
			openTTY:   func() (tcell.Tty, error) { return stubDevTTY{}, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, error) { return newMockScr(t), nil },
			newClient: func(string, client.Options) appport.WorkbenchClient { return appport.WorkbenchClient{} },
			runApp: func(_ context.Context, opts clientapp.Options) (clientapp.ExitReason, error) {
				gotOpts = opts
				return clientapp.ExitDetach, nil
			},
		})
		if code != 0 || err != nil {
			t.Fatalf("runStructuredClientWith detach = (%d, %v)", code, err)
		}
		if gotOpts.ModeLabel != "structured/headless" || gotOpts.Theme != clientapp.ThemeLight {
			t.Fatalf("unexpected clientapp opts: mode=%q theme=%q", gotOpts.ModeLabel, gotOpts.Theme)
		}
		if !strings.Contains(stderr.String(), "Detached from headless dodo daemon (/repo/demo)") ||
			!strings.Contains(stderr.String(), "dodo --client-mode=structured /repo/demo") {
			t.Fatalf("unexpected detach stderr: %q", stderr.String())
		}
	})

	t.Run("shutdown_wires_daemon_options_and_prints_stopped_notice", func(t *testing.T) {
		var stderr bytes.Buffer
		var gotSock string
		var gotSDOpts []daemon.ShutdownOptions
		code, err := runStructuredClientWith(structuredClientRequest{
			SocketPath: "/tmp/headless.sock",
			Root:       "/repo/demo",
			Stderr:     &stderr,
		}, structuredClientDeps{
			openTTY:   func() (tcell.Tty, error) { return stubDevTTY{}, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, error) { return newMockScr(t), nil },
			newClient: func(string, client.Options) appport.WorkbenchClient { return appport.WorkbenchClient{} },
			shutdownDaemon: func(endpoint string, opts daemon.ShutdownOptions) error {
				gotSock = endpoint
				gotSDOpts = append(gotSDOpts, opts)
				return nil
			},
			runApp: func(ctx context.Context, opts clientapp.Options) (clientapp.ExitReason, error) {
				if err := opts.OnShutdownDaemon(ctx, false); err != nil {
					t.Fatalf("graceful OnShutdownDaemon: %v", err)
				}
				if err := opts.OnShutdownDaemon(ctx, true); err != nil {
					t.Fatalf("forced OnShutdownDaemon: %v", err)
				}
				return clientapp.ExitShutdown, nil
			},
		})
		if code != 0 || err != nil {
			t.Fatalf("runStructuredClientWith shutdown = (%d, %v)", code, err)
		}
		if gotSock != "/tmp/headless.sock" || len(gotSDOpts) != 2 {
			t.Fatalf("unexpected shutdown calls: sock=%q opts=%+v", gotSock, gotSDOpts)
		}
		if gotSDOpts[0].Force || !gotSDOpts[0].IdleOnly || !gotSDOpts[0].KeepSession {
			t.Fatalf("graceful shutdown opts mismatch: %+v", gotSDOpts[0])
		}
		if !gotSDOpts[1].Force || gotSDOpts[1].IdleOnly || !gotSDOpts[1].KeepSession {
			t.Fatalf("forced shutdown opts mismatch: %+v", gotSDOpts[1])
		}
		if !strings.Contains(stderr.String(), "Stopped headless dodo daemon (/repo/demo)") {
			t.Fatalf("unexpected shutdown stderr: %q", stderr.String())
		}
	})

	t.Run("remote_ssh_detach_and_wrapped_retryable_errors", func(t *testing.T) {
		var stderr bytes.Buffer
		var gotMode string
		code, err := runStructuredClientWith(structuredClientRequest{
			SocketPath: "ssh://dev@example.com/srv/app",
			RemoteHost: "example.com",
			RemoteDir:  "/srv/app",
			Stderr:     &stderr,
		}, structuredClientDeps{
			openTTY:   func() (tcell.Tty, error) { return stubDevTTY{}, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, error) { return newMockScr(t), nil },
			newClient: func(string, client.Options) appport.WorkbenchClient { return appport.WorkbenchClient{} },
			runApp: func(_ context.Context, opts clientapp.Options) (clientapp.ExitReason, error) {
				gotMode = opts.ModeLabel
				return clientapp.ExitDetach, nil
			},
		})
		if code != 0 || err != nil || gotMode != "structured/ssh" {
			t.Fatalf("remote structured detach = (%d, %v, mode=%q)", code, err, gotMode)
		}
		if !strings.Contains(stderr.String(), "dodo --client-mode=structured --remote example.com /srv/app") {
			t.Fatalf("unexpected remote detach stderr: %q", stderr.String())
		}

		// Wrapped os.ErrNotExist inside appport.AppError and io.EOF must be detected as retryable.
		wrappedNotExist := appport.WrapError(appport.CodeUnavailable, "socket gone", os.ErrNotExist)
		if !isRetryableStructuredAttachError(wrappedNotExist) {
			t.Fatal("expected wrapped os.ErrNotExist to be retryable")
		}
		if !isRetryableStructuredAttachError(appport.WrapError(appport.CodeUnavailable, "eof", io.EOF)) {
			t.Fatal("expected wrapped io.EOF to be retryable")
		}
		if isRetryableStructuredAttachError(errors.New("permission denied")) {
			t.Fatal("permission denied must not be treated as retryable")
		}
	})
}

func TestRunWithDaemonStructuredSpawnsNoTUIAndRetriesStaleExisting(t *testing.T) {
	var seenOpts []cli.ProjectSocketOptions
	var seenSocks []string
	build := cli.BuildInfo{Version: "0.2.0", BuildID: "test-build"}

	resolveCalls := 0
	code, err := runWithDaemonStructuredWith(
		"/tmp/cfg.json",
		"/tmp/proj",
		true,
		"sess-9",
		build,
		func(cfgPath, targetDir string, opts cli.ProjectSocketOptions) (string, bool, string, error) {
			resolveCalls++
			seenOpts = append(seenOpts, opts)
			if cfgPath != "/tmp/cfg.json" || targetDir != "/tmp/proj" {
				t.Fatalf("unexpected args: cfg=%q root=%q", cfgPath, targetDir)
			}
			if resolveCalls == 1 {
				return "/tmp/stale.sock", true, "", nil
			}
			return "/tmp/fresh-notui.sock", false, "", nil
		},
		func(sockPath, cfgPath, root string) (int, error) {
			seenSocks = append(seenSocks, sockPath)
			if len(seenSocks) == 1 {
				return 1, os.ErrNotExist
			}
			return 0, nil
		},
	)
	if code != 0 || err != nil {
		t.Fatalf("runWithDaemonStructuredWith = (%d, %v), want (0, nil)", code, err)
	}
	if len(seenOpts) != 2 {
		t.Fatalf("expected 2 socket resolution attempts, got %d", len(seenOpts))
	}
	for i, opt := range seenOpts {
		if !opt.NoTUI || !opt.NoSession || opt.ResumeID != "sess-9" || opt.Exact || opt.Build != build {
			t.Fatalf("attempt %d opts = %+v, want NoTUI=true NoSession=true ResumeID=sess-9 Exact=false Build=%+v", i, opt, build)
		}
	}
	if len(seenSocks) != 2 || seenSocks[0] != "/tmp/stale.sock" || seenSocks[1] != "/tmp/fresh-notui.sock" {
		t.Fatalf("unexpected attached sockets: %v", seenSocks)
	}
}

func TestRunDaemonServerNoTUIServesPureHeadlessRPC(t *testing.T) {
	if !daemon.Supported() {
		t.Skip("daemon server unsupported on this platform")
	}
	root := t.TempDir()
	var rtDir string
	if runtime.GOOS == "windows" {
		rtDir = t.TempDir()
	} else {
		var err error
		rtDir, err = os.MkdirTemp("/tmp", "dodo-nt-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(rtDir) })
	}
	cfgPath := filepath.Join(rtDir, "config.json")
	sock := daemon.DaemonEndpoint(rtDir, cfgPath, "notui-test")
	meta := filepath.Join(rtDir, "notui-test.json")

	done := make(chan error, 1)
	go func() {
		done <- runDaemonServer(cli.DaemonServeOptions{
			ConfigPath: cfgPath,
			NoTUI:      true,
			NoSession:  true,
			DaemonID:   "notui-test",
			SocketPath: sock,
			MetaPath:   meta,
			ReadyFD:    -1,
			TargetArg:  root,
		})
	}()

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	var listResp daemon.MuxListResponse
	var lastErr error
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if ctx.Err() != nil {
			break
		}
		lastErr = daemon.Control(ctx, sock, daemon.ActionMuxList, daemon.MuxListRequest{}, &listResp)
		if lastErr == nil {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if lastErr != nil {
		t.Fatalf("headless --daemon-no-tui server failed to answer mux.list: %v", lastErr)
	}
	if len(listResp.Workspaces) == 0 {
		t.Fatalf("expected at least 1 workspace from headless server, got %+v", listResp)
	}
	if err := daemon.RequestShutdownWithOptions(sock, daemon.ShutdownOptions{Force: true, Timeout: 5 * time.Second}); err != nil {
		t.Fatalf("shutdown headless server: %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("runDaemonServer(NoTUI=true) exited with error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for headless daemon to stop")
	}
}
