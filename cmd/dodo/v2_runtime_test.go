package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/cli"
	"dodo/internal/client"
	"dodo/internal/daemon"
	"dodo/internal/tui/tty"
	uiapp "dodo/internal/ui/app"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

func TestCmdDodoV2EntrypointsAndHooks(t *testing.T) {
	hooks := buildRuntimeHooks()
	if hooks.RunStandaloneV2 == nil {
		t.Fatal("expected RunStandaloneV2 hook to be wired")
	}

	code, err := cli.Run([]string{"--ui=invalid"}, cli.BuildInfo{Version: version, BuildID: buildID}, hooks)
	if code != 2 || err == nil || !strings.Contains(err.Error(), "--ui") {
		t.Fatalf("cli.Run(--ui=invalid) = (%d, %v), want exit 2", code, err)
	}

	if daemon.Supported() {
		var gotLocal cli.AttachLocalRequest
		stub := hooks
		stub.AttachLocal = func(req cli.AttachLocalRequest) (int, error) {
			gotLocal = req
			return 0, nil
		}
		code, err = cli.Run([]string{"--ui=v2", t.TempDir()}, cli.BuildInfo{Version: version, BuildID: buildID}, stub)
		if code != 0 || err != nil || gotLocal.UIVersion != cli.UIVersionV2 {
			t.Fatalf("--ui=v2 attach routing = (%d, %v, ui=%q)", code, err, gotLocal.UIVersion)
		}

		t.Setenv("DODO_UI", "v2")
		gotLocal = cli.AttachLocalRequest{}
		code, err = cli.Run([]string{t.TempDir()}, cli.BuildInfo{Version: version, BuildID: buildID}, stub)
		if code != 0 || err != nil || gotLocal.UIVersion != cli.UIVersionV2 {
			t.Fatalf("DODO_UI=v2 attach routing = (%d, %v, ui=%q)", code, err, gotLocal.UIVersion)
		}
	}
}

func TestRunV2ClientLifecycleAndHeadlessDaemonRetry(t *testing.T) {
	newMockScr := func(t *testing.T) (tcell.Screen, *tty.ColorTty) {
		t.Helper()
		ct := tty.NewColorTty(vt.NewMockTerm(vt.MockOptSize{X: 100, Y: 30}))
		scr, err := tcell.NewTerminfoScreenFromTty(ct)
		if err != nil {
			t.Fatal(err)
		}
		return scr, ct
	}

	t.Run("local_detach_wires_theme_panefactory_and_osc52", func(t *testing.T) {
		cfgDir := t.TempDir()
		cfgPath := filepath.Join(cfgDir, "config.json")
		if err := os.WriteFile(cfgPath, []byte(`{"theme": {"mode": "light"}}`), 0o600); err != nil {
			t.Fatal(err)
		}
		var stderr bytes.Buffer
		var gotOpts uiapp.Options
		code, err := runV2ClientWith(v2ClientRequest{
			SocketPath: "/tmp/headless-v2.sock",
			ConfigPath: cfgPath,
			Root:       "/repo/v2demo",
			Stderr:     &stderr,
		}, v2ClientDeps{
			openTTY:   func() (tcell.Tty, error) { return stubDevTTY{}, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, *tty.ColorTty, error) { s, ct := newMockScr(t); return s, ct, nil },
			newClient: func(string, client.Options) appport.WorkbenchClient { return appport.WorkbenchClient{} },
			runV2: func(_ context.Context, _ tcell.Screen, opts uiapp.Options) (string, error) {
				gotOpts = opts
				return "detach", nil
			},
		})
		if code != 0 || err != nil {
			t.Fatalf("runV2ClientWith detach = (%d, %v)", code, err)
		}
		if gotOpts.ThemeName != "light" || gotOpts.ModeLabel != "v2/headless" || gotOpts.PaneFactory == nil || gotOpts.OSC52Writer == nil {
			t.Fatalf("unexpected uiapp.Options: theme=%q mode=%q factory=%v osc=%v",
				gotOpts.ThemeName, gotOpts.ModeLabel, gotOpts.PaneFactory != nil, gotOpts.OSC52Writer != nil)
		}
		if !strings.Contains(stderr.String(), "dodo --ui=v2 /repo/v2demo") {
			t.Fatalf("expected v2 detach hint in stderr, got %q", stderr.String())
		}
	})

	t.Run("remote_shutdown_calls_daemon_shutdown", func(t *testing.T) {
		var stderr bytes.Buffer
		var gotSD []daemon.ShutdownOptions
		code, err := runV2ClientWith(v2ClientRequest{
			SocketPath: "ssh://dev@host/srv/app",
			RemoteHost: "host",
			RemoteDir:  "/srv/app",
			Stderr:     &stderr,
		}, v2ClientDeps{
			openTTY:   func() (tcell.Tty, error) { return stubDevTTY{}, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, *tty.ColorTty, error) { s, ct := newMockScr(t); return s, ct, nil },
			newClient: func(string, client.Options) appport.WorkbenchClient { return appport.WorkbenchClient{} },
			shutdownDaemon: func(_ string, opts daemon.ShutdownOptions) error {
				gotSD = append(gotSD, opts)
				return nil
			},
			runV2: func(ctx context.Context, _ tcell.Screen, opts uiapp.Options) (string, error) {
				if err := opts.OnShutdownDaemon(ctx, true); err != nil {
					t.Fatalf("OnShutdownDaemon: %v", err)
				}
				return "shutdown", nil
			},
		})
		if code != 0 || err != nil || len(gotSD) != 1 || !gotSD[0].Force {
			t.Fatalf("remote v2 shutdown = (%d, %v, sd=%+v)", code, err, gotSD)
		}
		if !strings.Contains(stderr.String(), "Stopped remote dodo daemon on host (/srv/app)") {
			t.Fatalf("unexpected shutdown stderr: %q", stderr.String())
		}
	})

	t.Run("daemon_v2_spawns_no_tui_and_retries_stale_socket", func(t *testing.T) {
		var attempts int
		code, err := runWithDaemonV2With(
			"/tmp/cfg.json",
			"/tmp/proj",
			false,
			"",
			cli.BuildInfo{Version: version, BuildID: buildID},
			func(_ string, _ string, opts cli.ProjectSocketOptions) (string, bool, string, error) {
				attempts++
				if !opts.NoTUI {
					t.Fatalf("expected NoTUI=true for v2 daemon spawn")
				}
				if attempts == 1 {
					return "/tmp/stale.sock", true, "", nil
				}
				return "/tmp/fresh.sock", false, "", nil
			},
			func(sock, _, _ string) (int, error) {
				if sock == "/tmp/stale.sock" {
					return 1, os.ErrNotExist
				}
				return 0, nil
			},
		)
		if code != 0 || err != nil || attempts != 2 {
			t.Fatalf("runWithDaemonV2With = (%d, %v, attempts=%d)", code, err, attempts)
		}
	})
}
