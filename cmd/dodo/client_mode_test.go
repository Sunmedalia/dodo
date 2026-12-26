package main

import (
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
	"dodo/internal/daemon"
	"github.com/gdamore/tcell/v3"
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
	if hooks.AttachLocal == nil || hooks.AttachRemote == nil || hooks.AttachMux == nil || hooks.RunDaemonServer == nil || hooks.RunStandaloneV2 == nil {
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

	// Retryable attach error detection for v2 daemon attach.
	if !isRetryableV2AttachError(appport.WrapError(appport.CodeUnavailable, "socket gone", os.ErrNotExist)) {
		t.Fatal("expected wrapped os.ErrNotExist to be retryable")
	}
	if !isRetryableV2AttachError(appport.WrapError(appport.CodeUnavailable, "eof", io.EOF)) {
		t.Fatal("expected wrapped io.EOF to be retryable")
	}
	if isRetryableV2AttachError(errors.New("permission denied")) {
		t.Fatal("permission denied must not be treated as retryable")
	}
}

func TestRunDaemonServerServesPureHeadlessRPC(t *testing.T) {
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
		t.Fatalf("headless daemon server failed to answer mux.list: %v", lastErr)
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
			t.Fatalf("runDaemonServer exited with error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for headless daemon to stop")
	}
}
