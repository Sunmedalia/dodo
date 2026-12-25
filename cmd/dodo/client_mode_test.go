package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"

	"dodo/internal/cli"
	"dodo/internal/daemon"
)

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
