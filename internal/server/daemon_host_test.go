package server

import (
	"context"
	"dodo/internal/core"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
)

func shortDaemonHostTestDir(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return t.TempDir()
	}
	dir, err := os.MkdirTemp("/tmp", "dodo-dh-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func TestDaemonHostHeadlessRPCAndRefusesAttach(t *testing.T) {
	if !daemon.Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	dir := shortDaemonHostTestDir(t)
	root := daemon.CanonicalPath(t.TempDir())
	cfgPath := filepath.Join(root, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadWithOptions(config.LoadOptions{GlobalPath: cfgPath, WorkspaceRoot: root})
	if err != nil {
		t.Fatal(err)
	}

	var hostPtr atomic.Pointer[DaemonHost]
	mgr := newTestManager(core.ManagerOptions{
		Root:   root,
		Config: cfg,
		OnChange: func() {
			if h := hostPtr.Load(); h != nil {
				h.Notify()
			}
		},
	})
	defer mgr.Close()

	sockPath := daemon.DaemonEndpoint(dir, cfgPath, "hdls0001")
	metaPath := filepath.Join(dir, "hdls0001.json")
	srv, err := daemon.NewServer("hdls0001", sockPath, metaPath, cfgPath, "test", root)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	host := NewDaemonHost(DaemonHostOptions{
		Manager:         mgr.WorkspaceManager,
		Server:          srv,
		Config:          cfg,
		SessionAutoSave: true,
	})
	hostPtr.Store(host)
	host.InstallHandlers()
	srv.Start(0)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var runErr error
	go func() {
		defer close(done)
		runErr = host.RunHeadless(ctx)
	}()
	defer func() {
		cancel()
		<-done
	}()

	// 1. Control RPC works with zero TUI.
	var listResp daemon.MuxListResponse
	if err := daemon.Control(context.Background(), sockPath, daemon.ActionMuxList, daemon.MuxListRequest{}, &listResp); err != nil {
		t.Fatalf("mux.list failed: %v", err)
	}
	if listResp.Root == "" || len(listResp.Workspaces) == 0 {
		t.Fatalf("unexpected mux.list response: %+v", listResp)
	}

	// 2. ModeAttach is gracefully refused when no AttachHandler is registered.
	conn, err := daemon.DialEndpoint(context.Background(), sockPath, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	if err := daemon.WriteJSONFrame(conn, daemon.FrameHello, daemon.HelloRequest{
		ProtocolVersion: daemon.ProtocolVersion,
		Mode:            daemon.ModeAttach,
		Width:           80,
		Height:          24,
	}); err != nil {
		t.Fatal(err)
	}
	typ, payload, err := daemon.ReadFrame(conn)
	if err != nil {
		t.Fatal(err)
	}
	if typ != daemon.FrameWelcome {
		t.Fatalf("expected FrameWelcome, got %d", typ)
	}
	var welcome daemon.WelcomeResponse
	if err := daemon.DecodeJSONFrame(payload, &welcome); err != nil {
		t.Fatal(err)
	}
	if welcome.ProjectSwitch || welcome.OK || !strings.Contains(welcome.Error, "attach") {
		t.Fatalf("expected attach refusal, got %+v", welcome)
	}

	// 3. Shutdown with KeepSession=true preserves saved snapshot; without clears it.
	snapPath := filepath.Join(dir, "session.json")
	mgr.SetSessionSnapshotPath(snapPath)
	if err := os.WriteFile(snapPath, []byte(`{"version":3}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := daemon.RequestShutdownWithOptions(sockPath, daemon.ShutdownOptions{
		Force:       true,
		KeepSession: true,
		Timeout:     2 * time.Second,
	}); err != nil {
		t.Fatalf("shutdown keep-session failed: %v", err)
	}
	select {
	case <-done:
		if runErr != nil {
			t.Fatalf("RunHeadless returned error: %v", runErr)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RunHeadless did not exit after shutdown")
	}
	if _, err := os.Stat(snapPath); err != nil {
		t.Fatalf("expected snapshot preserved with KeepSession=true, got %v", err)
	}
}

func TestDaemonHostIdleShutdownAndClearSnapshot(t *testing.T) {
	if !daemon.Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	dir := shortDaemonHostTestDir(t)
	root := daemon.CanonicalPath(t.TempDir())
	cfgPath := filepath.Join(root, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadWithOptions(config.LoadOptions{GlobalPath: cfgPath, WorkspaceRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	mgr := newTestManager(core.ManagerOptions{Root: root, Config: cfg})
	defer mgr.Close()

	snapPath := filepath.Join(dir, "session.json")
	mgr.SetSessionSnapshotPath(snapPath)
	if err := os.WriteFile(snapPath, []byte(`{"version":3}`), 0o600); err != nil {
		t.Fatal(err)
	}

	sockPath := daemon.DaemonEndpoint(dir, cfgPath, "hdls0002")
	metaPath := filepath.Join(dir, "hdls0002.json")
	srv, err := daemon.NewServer("hdls0002", sockPath, metaPath, cfgPath, "test", root)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	var attached atomic.Int64
	attached.Store(1)
	host := NewDaemonHost(DaemonHostOptions{
		Manager:         mgr.WorkspaceManager,
		Server:          srv,
		Config:          cfg,
		SessionAutoSave: true,
		UI: DaemonUIHooks{
			AttachedClients: func() int { return int(attached.Load()) },
		},
	})
	host.InstallHandlers()
	srv.Start(0)

	done := make(chan error, 1)
	go func() { done <- host.RunHeadless(context.Background()) }()

	// Attached client hook blocks idle shutdown.
	err = daemon.RequestShutdownWithOptions(sockPath, daemon.ShutdownOptions{
		IdleOnly: true,
		Timeout:  time.Second,
	})
	var refused *daemon.ShutdownRefusedError
	if !errors.As(err, &refused) {
		t.Fatalf("expected ShutdownRefusedError when attached=1, got %v", err)
	}

	// Clearing attached count still leaves Force=true clearing snapshot when KeepSession=false.
	attached.Store(0)
	if err := daemon.RequestShutdownWithOptions(sockPath, daemon.ShutdownOptions{
		Force:       true,
		KeepSession: false,
		Timeout:     2 * time.Second,
	}); err != nil {
		t.Fatalf("expected forced shutdown to succeed, got %v", err)
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatalf("RunHeadless error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("RunHeadless did not exit after idle shutdown")
	}
	if _, err := os.Stat(snapPath); !os.IsNotExist(err) {
		t.Fatalf("expected snapshot removed when KeepSession=false, err=%v", err)
	}
}

func TestDaemonHostReloadConfig(t *testing.T) {
	if !daemon.Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	dir := shortDaemonHostTestDir(t)
	root := daemon.CanonicalPath(t.TempDir())
	cfgPath := filepath.Join(root, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"shell":"/bin/sh"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadWithOptions(config.LoadOptions{GlobalPath: cfgPath, WorkspaceRoot: root})
	if err != nil {
		t.Fatal(err)
	}
	mgr := newTestManager(core.ManagerOptions{Root: root, Config: cfg})
	defer mgr.Close()

	sockPath := daemon.DaemonEndpoint(dir, cfgPath, "hdls0003")
	metaPath := filepath.Join(dir, "hdls0003.json")
	srv, err := daemon.NewServer("hdls0003", sockPath, metaPath, cfgPath, "test", root)
	if err != nil {
		t.Fatal(err)
	}
	defer srv.Close()

	host := NewDaemonHost(DaemonHostOptions{
		Manager: mgr.WorkspaceManager,
		Server:  srv,
		Config:  cfg,
	})
	host.InstallHandlers()
	srv.Start(0)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})
	var runErr error
	go func() {
		defer close(done)
		runErr = host.RunHeadless(ctx)
	}()
	defer func() {
		cancel()
		<-done
		if runErr != nil {
			t.Errorf("RunHeadless returned error: %v", runErr)
		}
	}()

	// Ensure server listener is ready and metadata flush has settled before updating config.
	if _, err := daemon.Ping(sockPath, 2*time.Second); err != nil {
		t.Fatalf("daemon Ping failed: %v", err)
	}
	if err := srv.FlushMetadata(); err != nil {
		t.Fatalf("FlushMetadata failed: %v", err)
	}

	if err := os.WriteFile(cfgPath, []byte(`{"shell":"/bin/bash"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	daemon.NotifyConfigChangedInDir(context.Background(), dir, cfgPath, "")

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		gotShell := mgr.Config().Shell
		if gotShell == "/bin/bash" {
			return
		}
		_ = daemon.RequestReloadConfig(context.Background(), sockPath, time.Second)
		time.Sleep(50 * time.Millisecond)
	}
	gotShell := mgr.Config().Shell
	t.Fatalf("expected ReloadConfig to update WorkspaceManager shell to /bin/bash, got %q", gotShell)
}
