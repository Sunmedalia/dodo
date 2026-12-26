package main

import (
	"bytes"
	"context"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/cli"
	"dodo/internal/client"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/server"
	"dodo/internal/term/tty"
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
		code, err = cli.Run([]string{t.TempDir()}, cli.BuildInfo{Version: version, BuildID: buildID}, stub)
		if code != 0 || err != nil || gotLocal.UIVersion != cli.UIVersionV2 {
			t.Fatalf("default attach routing = (%d, %v, ui=%q)", code, err, gotLocal.UIVersion)
		}

		gotLocal = cli.AttachLocalRequest{}
		code, err = cli.Run([]string{"--ui=v1", t.TempDir()}, cli.BuildInfo{Version: version, BuildID: buildID}, stub)
		if code != 2 || err == nil || !strings.Contains(err.Error(), "retired") {
			t.Fatalf("--ui=v1 must be rejected as retired, got (%d, %v)", code, err)
		}

		gotLocal = cli.AttachLocalRequest{}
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
		if !strings.Contains(stderr.String(), "Reattach with: dodo /repo/v2demo") {
			t.Fatalf("expected clean detach hint in stderr, got %q", stderr.String())
		}
	})

	t.Run("shutdown_after_reconnect", func(t *testing.T) {
		var stopped string
		_, err := runV2ClientWith(v2ClientRequest{SocketPath: "old", Stderr: io.Discard}, v2ClientDeps{
			openTTY:   func() (tcell.Tty, error) { return stubDevTTY{}, nil },
			newScreen: func(tcell.Tty) (tcell.Screen, *tty.ColorTty, error) { s, ct := newMockScr(t); return s, ct, nil },
			newClient: func(ep string, o client.Options) appport.WorkbenchClient {
				o.ResolveEndpoint = func(context.Context) (string, error) { return "new", nil }
				o.Control = func(_ context.Context, ep, action string, req, resp any) error {
					if ep == "old" {
						return io.EOF
					}
					return nil
				}
				return client.NewRPCClient(ep, o)
			},
			shutdownDaemon: func(ep string, _ daemon.ShutdownOptions) error { stopped = ep; return nil },
			runV2: func(ctx context.Context, _ tcell.Screen, o uiapp.Options) (string, error) {
				if _, err := o.Client.Queries.ListWorkspaces(ctx); err != nil {
					return "", err
				}
				return "shutdown", o.OnShutdownDaemon(ctx, false)
			},
		})
		if err != nil || stopped != "new" {
			t.Fatalf("stopped=%q err=%v", stopped, err)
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

	t.Run("daemon_v2_hot_switches_projects_and_passes_ascii_mode", func(t *testing.T) {
		cfgDir := t.TempDir()
		cfgPath := filepath.Join(cfgDir, "config.json")
		if err := os.WriteFile(cfgPath, []byte(`{"activityIcons": "ascii"}`), 0o600); err != nil {
			t.Fatal(err)
		}
		projA := filepath.Join(cfgDir, "proj-a")
		projB := filepath.Join(cfgDir, "proj-b")
		var gotASCII bool
		var visitedRoots []string
		code, err := runWithDaemonV2With(
			cfgPath,
			projA,
			false,
			"",
			cli.BuildInfo{Version: version, BuildID: buildID},
			func(_ string, targetDir string, _ cli.ProjectSocketOptions) (string, bool, string, error) {
				visitedRoots = append(visitedRoots, targetDir)
				return filepath.Join(cfgDir, filepath.Base(targetDir)+".sock"), true, "", nil
			},
			func(sock, cPath, root string) (int, error) {
				return runV2ClientWith(v2ClientRequest{
					SocketPath: sock,
					ConfigPath: cPath,
					Root:       root,
					Stderr:     &bytes.Buffer{},
				}, v2ClientDeps{
					openTTY:   func() (tcell.Tty, error) { return stubDevTTY{}, nil },
					newScreen: func(tcell.Tty) (tcell.Screen, *tty.ColorTty, error) { s, ct := newMockScr(t); return s, ct, nil },
					newClient: func(string, client.Options) appport.WorkbenchClient { return appport.WorkbenchClient{} },
					runV2: func(_ context.Context, _ tcell.Screen, opts uiapp.Options) (string, error) {
						gotASCII = opts.ASCII
						if root == projA {
							return "switch:" + projB, nil
						}
						return "detach", nil
					},
				})
			},
		)
		if code != 0 || err != nil {
			t.Fatalf("hot switch failed: (%d, %v)", code, err)
		}
		if !gotASCII {
			t.Fatal("expected ASCII=true from activityIcons='ascii'")
		}
		if len(visitedRoots) != 2 || visitedRoots[0] != projA || visitedRoots[1] != projB {
			t.Fatalf("expected project hot-switch [%s -> %s], got %v", projA, projB, visitedRoots)
		}
	})
}

func TestV2RealLocalAppClientEndToEndWithDefaultPaneFactory(t *testing.T) {
	root := t.TempDir()
	if err := os.WriteFile(filepath.Join(root, "hello.go"), []byte("package demo\n\nfunc Hello() string { return \"hi\" }\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:    root,
		Config:  cfg,
		Version: "test",
		BuildID: "test",
	})
	defer mgr.Close()

	localClient := server.NewLocalAppClient(mgr)
	if !localClient.Complete() {
		t.Fatalf("localAppClient incomplete; missing ports: %v", localClient.MissingPorts())
	}

	mt := vt.NewMockTerm(vt.MockOptSize{X: 120, Y: 36})
	scr, err := tcell.NewTerminfoScreenFromTty(mt)
	if err != nil {
		t.Fatalf("NewTerminfoScreenFromTty: %v", err)
	}
	if err := scr.Init(); err != nil {
		t.Fatalf("scr.Init: %v", err)
	}
	defer scr.Fini()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()

	type res struct {
		reason string
		err    error
	}
	done := make(chan res, 1)
	go func() {
		reason, runErr := uiapp.RunWithReason(ctx, scr, uiapp.Options{
			Client:      localClient,
			PaneFactory: uiapp.DefaultPaneFactory(),
			ThemeName:   "dark",
			ModeLabel:   "v2/e2e",
			ClientID:    "e2e-test",
			Version:     "test",
		})
		done <- res{reason: reason, err: runErr}
	}()

	// Wait briefly for initial snapshot + subscriptions to connect, then drive real ^B chords.
	time.Sleep(150 * time.Millisecond)

	sendPrefix := func(k tcell.Key, ch string, mod tcell.ModMask) {
		scr.EventQ() <- tcell.NewEventKey(tcell.KeyCtrlB, "", tcell.ModCtrl)
		scr.EventQ() <- tcell.NewEventKey(k, ch, mod)
	}

	// Open Files pane (^B f), open Diff Review pane (^B g), toggle sidebar (^B e),
	// toggle zoom (^B z), open & close Help (^B ? + Esc), open & close Palette (^B : + Esc), then detach (^B d).
	sendPrefix(tcell.KeyRune, "f", tcell.ModNone)
	time.Sleep(80 * time.Millisecond)
	sendPrefix(tcell.KeyRune, "g", tcell.ModNone)
	time.Sleep(80 * time.Millisecond)
	sendPrefix(tcell.KeyRune, "e", tcell.ModNone)
	sendPrefix(tcell.KeyRune, "z", tcell.ModNone)
	sendPrefix(tcell.KeyRune, "z", tcell.ModNone)
	sendPrefix(tcell.KeyRune, "?", tcell.ModNone)
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone)
	sendPrefix(tcell.KeyRune, ":", tcell.ModNone)
	scr.EventQ() <- tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone)
	time.Sleep(80 * time.Millisecond)
	sendPrefix(tcell.KeyRune, "d", tcell.ModNone)

	select {
	case out := <-done:
		if out.err != nil || out.reason != "detach" {
			t.Fatalf("v2 end-to-end RunWithReason = (%q, %v), want ('detach', nil)", out.reason, out.err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for v2 end-to-end RunWithReason to detach cleanly")
	}

	snap, err := localClient.Queries.ListWorkspaces(ctx)
	if err != nil {
		t.Fatalf("ListWorkspaces after e2e: %v", err)
	}
	kinds := map[string]bool{}
	for _, p := range snap.Panes {
		kinds[p.Kind] = true
	}
	if !kinds["files"] || !kinds["diff"] {
		t.Fatalf("expected ^B f and ^B g to create real files & diff panes, got kinds=%v", kinds)
	}
}

func TestStandaloneSaverTracksDisposal(t *testing.T) {
	mgr := core.NewWorkspaceManager(core.ManagerOptions{Root: t.TempDir(), Config: config.Default()})
	defer mgr.Close()
	saver := startStandaloneSaver(mgr, true)
	defer saver.StopWithoutFlush()
	if !saver.IsPaused() {
		t.Fatal("startup protection missing")
	}
	for _, action := range []string{"resume_autosave", "keep"} {
		_, paused, err := mgr.Sessions().Dispose(action)
		if err != nil || paused != saver.IsPaused() || paused != (action == "keep") {
			t.Fatalf("%s paused=%v saver=%v err=%v", action, paused, saver.IsPaused(), err)
		}
	}
}
