package daemon

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

func TestFrameRoundTrip(t *testing.T) {
	var buf bytes.Buffer
	if err := WriteFrame(&buf, FrameStdin, []byte("hello world")); err != nil {
		t.Fatal(err)
	}
	if err := WriteFrame(&buf, FrameClientBye, nil); err != nil {
		t.Fatal(err)
	}
	if err := WriteJSONFrame(&buf, FrameResize, ResizePayload{Width: 120, Height: 40}); err != nil {
		t.Fatal(err)
	}

	typ, data, err := ReadFrame(&buf)
	if err != nil || typ != FrameStdin || string(data) != "hello world" {
		t.Fatalf("got (%d, %q, %v)", typ, data, err)
	}
	typ, data, err = ReadFrame(&buf)
	if err != nil || typ != FrameClientBye || len(data) != 0 {
		t.Fatalf("got (%d, %v, %v)", typ, data, err)
	}
	typ, data, err = ReadFrame(&buf)
	if err != nil || typ != FrameResize {
		t.Fatalf("got (%d, %v)", typ, err)
	}
	var rp ResizePayload
	if err := DecodeJSONFrame(data, &rp); err != nil || rp.Width != 120 || rp.Height != 40 {
		t.Fatalf("unexpected resize payload: %+v err=%v", rp, err)
	}
}

func TestFindBestMatchAndPrefixSafety(t *testing.T) {
	base := CanonicalPath(t.TempDir())
	repo := filepath.Join(base, "repo")
	repo2 := filepath.Join(base, "repo2")
	sub := filepath.Join(repo, "services", "api")
	deep := filepath.Join(sub, "cmd")
	for _, d := range []string{repo, repo2, deep} {
		if err := os.MkdirAll(d, 0755); err != nil {
			t.Fatal(err)
		}
	}

	if IsPathWithin(repo, repo2) {
		t.Fatalf("sibling prefix %s must not match %s", repo2, repo)
	}
	if !IsPathWithin(repo, deep) {
		t.Fatalf("expected %s within %s", deep, repo)
	}

	t1 := time.Now().Add(-2 * time.Minute)
	t2 := time.Now().Add(-1 * time.Minute)
	entries := []Info{
		{ID: "parent", Root: base, StartedAt: t1, ProtocolVersion: ProtocolVersion},
		{ID: "repo", Root: repo, StartedAt: t1, ProtocolVersion: ProtocolVersion},
		{ID: "sub-old", Root: sub, StartedAt: t1, LastAttachedAt: t1, ProtocolVersion: ProtocolVersion},
		{ID: "sub-new", Root: sub, StartedAt: t1, LastAttachedAt: t2, ProtocolVersion: ProtocolVersion},
	}

	// Nearest ancestor wins, and among equal roots the most recently attached wins.
	best, ok := FindBestMatch(entries, deep)
	if !ok || best.ID != "sub-new" {
		t.Fatalf("expected sub-new for %s, got %+v ok=%v", deep, best, ok)
	}

	// Inside repo2 should fall back to base, not repo.
	best, ok = FindBestMatch(entries, repo2)
	if !ok || best.ID != "parent" {
		t.Fatalf("expected parent for %s, got %+v ok=%v", repo2, best, ok)
	}

	// Unrelated directory matches nothing.
	other := CanonicalPath(t.TempDir())
	if _, ok := FindBestMatch(entries, other); ok {
		t.Fatalf("expected no match for unrelated dir %s", other)
	}
}

func TestRuntimeDirLengthAndIsolation(t *testing.T) {
	if !Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	t.Setenv("DODO_DAEMON_DIR", "")
	dirA, err := RuntimeDir("/some/very/long/path/to/configA/dodo/config.json")
	if err != nil {
		t.Fatal(err)
	}
	dirB, err := RuntimeDir("/some/very/long/path/to/configB/dodo/config.json")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.RemoveAll(dirA)
		_ = os.RemoveAll(dirB)
	})
	if dirA == dirB {
		t.Fatalf("expected distinct runtime dirs for distinct configs, both %s", dirA)
	}
	if runtime.GOOS != "windows" {
		sampleSock := filepath.Join(dirA, "12345678.sock")
		if len(sampleSock) >= 100 {
			t.Fatalf("socket path too long for unix sun_path: %d (%s)", len(sampleSock), sampleSock)
		}
	}
}

func TestWithRegistryLockSerializesCallers(t *testing.T) {
	if !Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	dir := t.TempDir()
	var active atomic.Int32
	var overlap atomic.Bool
	var wg sync.WaitGroup
	for range 6 {
		wg.Add(1)
		go func() {
			defer wg.Done()
			err := WithRegistryLock(dir, func() error {
				if active.Add(1) > 1 {
					overlap.Store(true)
				}
				time.Sleep(15 * time.Millisecond)
				active.Add(-1)
				return nil
			})
			if err != nil {
				t.Errorf("lock error: %v", err)
			}
		}()
	}
	wg.Wait()
	if overlap.Load() {
		t.Fatal("expected WithRegistryLock to serialize callers")
	}
}

func shortTestDir(t *testing.T) string {
	t.Helper()
	if runtime.GOOS == "windows" {
		return t.TempDir()
	}
	dir, err := os.MkdirTemp("/tmp", "sb-test-*")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	return dir
}

func testDaemonEndpoint(dir, cfgPath, id string) string {
	if cfgPath == "" {
		cfgPath = filepath.Join(dir, "cfg.json")
	}
	return DaemonEndpoint(dir, cfgPath, id)
}

func TestTrailingSpacePathsPreserved(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows Win32 paths strip trailing spaces from filenames")
	}
	base := CanonicalPath(t.TempDir())
	plain := filepath.Join(base, "trailing.txt")
	spaced := filepath.Join(base, "trailing.txt ")
	spacedDir := filepath.Join(base, "folder ")
	if err := os.WriteFile(plain, []byte("plain\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(spaced, []byte("spaced\n"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(spacedDir, 0755); err != nil {
		t.Fatal(err)
	}

	if got := CanonicalPath(spaced); got != spaced {
		t.Fatalf("CanonicalPath stripped trailing space: got %q want %q", got, spaced)
	}
	dir, file, err := ResolveTarget(spaced)
	if err != nil {
		t.Fatal(err)
	}
	if dir != base || file != spaced {
		t.Fatalf("ResolveTarget(%q) = (%q, %q), want (%q, %q)", spaced, dir, file, base, spaced)
	}
	dir2, file2, err := ResolveTarget(plain)
	if err != nil {
		t.Fatal(err)
	}
	if dir2 != base || file2 != plain {
		t.Fatalf("ResolveTarget(%q) = (%q, %q), want (%q, %q)", plain, dir2, file2, base, plain)
	}
	sDir, sFile, err := ResolveTarget(spacedDir)
	if err != nil {
		t.Fatal(err)
	}
	if sDir != spacedDir || sFile != "" {
		t.Fatalf("ResolveTarget(%q) = (%q, %q), want (%q, \"\")", spacedDir, sDir, sFile, spacedDir)
	}
	if !IsPathWithin(base, spacedDir) {
		t.Fatalf("expected %q within %q", spacedDir, base)
	}
}

func TestServerInitialAttachWatchdog(t *testing.T) {
	if !Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	dir := shortTestDir(t)
	cfgPath := filepath.Join(dir, "cfg.json")
	srv, err := NewServer("wd000001", testDaemonEndpoint(dir, cfgPath, "wd000001"), filepath.Join(dir, "wd000001.json"), cfgPath, "test", dir)
	if err != nil {
		t.Fatal(err)
	}
	srv.Start(80 * time.Millisecond)
	defer srv.Close()

	select {
	case <-srv.ShutdownCh():
	case <-time.After(time.Second):
		t.Fatal("expected watchdog to trigger shutdown when no client ever attaches")
	}
}

func TestLegacyDaemonWithoutSafeShutdownRefusedUnlessForced(t *testing.T) {
	if !Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	dir := shortTestDir(t)
	root := CanonicalPath(t.TempDir())
	sockPath := testDaemonEndpoint(dir, "", "old00001")
	metaPath := filepath.Join(dir, "old00001.json")

	ln, err := ListenDaemon(sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if err := WriteMetadata(metaPath, Metadata{
		ProtocolVersion: ProtocolVersion,
		ID:              "old00001",
		PID:             os.Getpid(),
		Root:            root,
		SocketPath:      sockPath,
		StartedAt:       time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	var dirtyDocs atomic.Int32
	dirtyDocs.Store(1)
	var shutdownCalls atomic.Int32
	var forcedShutdowns atomic.Int32

	go func() {
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				typ, payload, rerr := ReadFrame(c)
				if rerr != nil || typ != FrameHello {
					return
				}
				var req HelloRequest
				if err := DecodeJSONFrame(payload, &req); err != nil {
					return
				}
				// Legacy f64c829 server: ProtocolVersion=1, omits SafeShutdown (false).
				resp := WelcomeResponse{
					OK:              true,
					ProtocolVersion: ProtocolVersion,
					ID:              "old00001",
					PID:             os.Getpid(),
					Root:            root,
					DirtyDocs:       int(dirtyDocs.Load()),
					OpenDocs:        1,
					StartedAt:       time.Now().UTC(),
				}
				if req.Mode == ModeShutdown {
					shutdownCalls.Add(1)
					if req.Force {
						forcedShutdowns.Add(1)
					}
				}
				_ = WriteJSONFrame(c, FrameWelcome, resp)
			}(conn)
		}
	}()

	list, err := ListInDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].SafeShutdown || list[0].DirtyDocs != 1 {
		t.Fatalf("unexpected legacy daemon info: %+v", list)
	}
	// Normal attach lookup must still match legacy ProtocolVersion=1 daemon so users can reattach and save drafts.
	if match, ok := FindBestMatch(list, root); !ok || match.ID != "old00001" {
		t.Fatalf("expected FindBestMatch to preserve reattach path for legacy daemon, got %+v ok=%v", match, ok)
	}

	// Non-force shutdown MUST refuse via Ping capability check without sending ModeShutdown or SIGTERM.
	if err := RequestShutdown(sockPath, false, time.Second); !errors.Is(err, ErrUnsavedChanges) {
		t.Fatalf("expected ErrUnsavedChanges for dirty legacy daemon, got %v", err)
	}
	if err := StopDaemon(list[0], false, time.Second); !errors.Is(err, ErrUnsavedChanges) {
		t.Fatalf("expected StopDaemon(force=false) to refuse dirty legacy daemon, got %v", err)
	}
	if shutdownCalls.Load() != 0 {
		t.Fatalf("must not send ModeShutdown to legacy daemon without force, got %d calls", shutdownCalls.Load())
	}

	// Even when Ping reports 0 dirty docs, legacy daemon lacks atomic unsaved check -> refuse non-force stop.
	dirtyDocs.Store(0)
	if err := RequestShutdown(sockPath, false, time.Second); !errors.Is(err, ErrShutdownRefused) {
		t.Fatalf("expected ErrShutdownRefused for clean legacy daemon lacking safeShutdown, got %v", err)
	}
	if shutdownCalls.Load() != 0 {
		t.Fatalf("must not send ModeShutdown to legacy daemon without force, got %d calls", shutdownCalls.Load())
	}

	// Explicit --force sends ModeShutdown{Force: true} and succeeds.
	if err := RequestShutdown(sockPath, true, time.Second); err != nil {
		t.Fatalf("expected forced shutdown of legacy daemon to succeed, got %v", err)
	}
	if forcedShutdowns.Load() != 1 {
		t.Fatalf("expected 1 forced shutdown call, got %d", forcedShutdowns.Load())
	}
}

func TestServerShutdownTimeoutAndInProgressCodes(t *testing.T) {
	if !Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	dir := shortTestDir(t)
	cfgPath := filepath.Join(dir, "cfg.json")
	sockPath := testDaemonEndpoint(dir, cfgPath, "code0001")
	metaPath := filepath.Join(dir, "code0001.json")
	srv, err := NewServer("code0001", sockPath, metaPath, cfgPath, "test", dir)
	if err != nil {
		t.Fatal(err)
	}
	srv.Start(5 * time.Second)
	defer srv.Close()

	// 1. Pre-commit timeout maps to ErrShutdownTimeout and leaves daemon running (no SIGTERM fallback).
	srv.SetShutdownHandler(func(bool, time.Duration) error {
		return &ShutdownTimeoutError{}
	})
	if err := RequestShutdown(sockPath, false, time.Second); !errors.Is(err, ErrShutdownTimeout) {
		t.Fatalf("expected ErrShutdownTimeout, got %v", err)
	}
	if errors.Is(err, ErrShutdownInProgress) || errors.Is(err, ErrUnsavedChanges) {
		t.Fatalf("timeout error must stay distinct from in-progress and unsaved errors")
	}
	list, err := ListInDir(dir)
	if err != nil || len(list) != 1 {
		t.Fatalf("expected daemon still listed after timeout, list=%+v err=%v", list, err)
	}
	if err := StopDaemon(list[0], false, time.Second); !errors.Is(err, ErrShutdownTimeout) {
		t.Fatalf("expected StopDaemon(force=false) to return ErrShutdownTimeout without SIGTERM, got %v", err)
	}
	select {
	case <-srv.ShutdownCh():
		t.Fatal("daemon must remain alive after pre-commit timeout")
	default:
	}

	// 2. In-progress shutdown maps to ErrShutdownInProgress, distinct from refusal and timeout.
	srv.SetShutdownHandler(func(bool, time.Duration) error {
		return &ShutdownInProgressError{}
	})
	err = RequestShutdown(sockPath, false, time.Second)
	if !errors.Is(err, ErrShutdownInProgress) {
		t.Fatalf("expected ErrShutdownInProgress, got %v", err)
	}
	if errors.Is(err, ErrShutdownRefused) || errors.Is(err, ErrUnsavedChanges) || errors.Is(err, ErrShutdownTimeout) {
		t.Fatalf("in-progress error must stay distinct from refusal and timeout: %v", err)
	}
}

func TestReloadConfigBroadcastScopesByConfigAndExcludesSender(t *testing.T) {
	if !Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	dir := shortTestDir(t)

	cfgA := filepath.Join(t.TempDir(), "config-a.json")
	cfgB := filepath.Join(t.TempDir(), "config-b.json")
	rootA1 := t.TempDir()
	rootA2 := t.TempDir()
	rootB := t.TempDir()

	srvA1, err := NewServer("sender01", testDaemonEndpoint(dir, cfgA, "sender01"), filepath.Join(dir, "sender01.json"), cfgA, "test", rootA1)
	if err != nil {
		t.Fatal(err)
	}
	srvA1.Start(5 * time.Second)
	defer srvA1.Close()

	srvA2, err := NewServer("siblin01", testDaemonEndpoint(dir, cfgA, "siblin01"), filepath.Join(dir, "siblin01.json"), cfgA, "test", rootA2)
	if err != nil {
		t.Fatal(err)
	}
	srvA2.Start(5 * time.Second)
	defer srvA2.Close()

	srvB, err := NewServer("otherc01", testDaemonEndpoint(dir, cfgB, "otherc01"), filepath.Join(dir, "otherc01.json"), cfgB, "test", rootB)
	if err != nil {
		t.Fatal(err)
	}
	srvB.Start(5 * time.Second)
	defer srvB.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	NotifyConfigChangedInDir(ctx, dir, cfgA, "sender01")

	select {
	case <-srvA2.ReloadCh():
	case <-time.After(time.Second):
		t.Fatal("sibling daemon sharing config A did not receive reload signal")
	}
	select {
	case <-srvA1.ReloadCh():
		t.Fatal("sender daemon should have been excluded from reload broadcast")
	default:
	}
	select {
	case <-srvB.ReloadCh():
		t.Fatal("daemon using different config B should not receive config A reload")
	default:
	}

	// Reload requests are rejected once a daemon begins shutting down.
	srvA2.BeginShutdown()
	if err := RequestReloadConfig(ctx, srvA2.SocketPath(), 300*time.Millisecond); err == nil {
		t.Fatal("expected RequestReloadConfig to fail after BeginShutdown")
	}
}

func TestRequestIdleShutdownRefusesAttachedAndTerminals(t *testing.T) {
	if !Supported() {
		t.Skip("daemon mode unsupported")
	}
	dir := shortTestDir(t)

	cfgPath := filepath.Join(t.TempDir(), "config.json")
	root := t.TempDir()
	srv, err := NewServer("idle0001", testDaemonEndpoint(dir, cfgPath, "idle0001"), filepath.Join(dir, "idle0001.json"), cfgPath, "0.5.5", root)
	if err != nil {
		t.Fatal(err)
	}
	srv.Start(10 * time.Second)
	defer srv.Close()

	// 1. Refuse when attached (even with 0 dirty docs and 0 terminals).
	srv.UpdateState(StateSnapshot{Root: root, Attached: true, OpenDocs: 1, DirtyDocs: 0, Terminals: 0})
	if err := RequestShutdownWithOptions(srv.SocketPath(), ShutdownOptions{IdleOnly: true, Timeout: time.Second}); !errors.Is(err, ErrShutdownRefused) {
		t.Fatalf("expected ErrShutdownRefused while attached, got %v", err)
	}
	select {
	case <-srv.ShutdownCh():
		t.Fatal("daemon should remain alive while attached")
	default:
	}

	// 2. Refuse when detached but running a terminal.
	srv.UpdateState(StateSnapshot{Root: root, Attached: false, OpenDocs: 1, DirtyDocs: 0, Terminals: 1})
	if err := RequestShutdownWithOptions(srv.SocketPath(), ShutdownOptions{IdleOnly: true, Timeout: time.Second}); !errors.Is(err, ErrShutdownRefused) {
		t.Fatalf("expected ErrShutdownRefused with running terminal, got %v", err)
	}
	select {
	case <-srv.ShutdownCh():
		t.Fatal("daemon should remain alive while terminal is running")
	default:
	}

	// 2b. Refuse when detached but holding active forwarded ports.
	srv.UpdateState(StateSnapshot{Root: root, Attached: false, OpenDocs: 1, DirtyDocs: 0, Terminals: 0, ForwardedPorts: 2})
	if err := RequestShutdownWithOptions(srv.SocketPath(), ShutdownOptions{IdleOnly: true, Timeout: time.Second}); !errors.Is(err, ErrShutdownRefused) {
		t.Fatalf("expected ErrShutdownRefused with active forwarded ports, got %v", err)
	}
	select {
	case <-srv.ShutdownCh():
		t.Fatal("daemon should remain alive while forwarded ports are active")
	default:
	}

	// 3. Server-side handler atomically refuses idleOnly even if cached state looked idle.
	srv.UpdateState(StateSnapshot{Root: root, Attached: false, OpenDocs: 1, DirtyDocs: 0, Terminals: 0})
	srv.SetShutdownHandlerWithOptions(func(force, idleOnly bool, _ time.Duration) error {
		if !force && idleOnly {
			return &ShutdownRefusedError{Message: "client attached concurrently"}
		}
		return nil
	})
	if err := RequestShutdownWithOptions(srv.SocketPath(), ShutdownOptions{IdleOnly: true, Timeout: time.Second}); !errors.Is(err, ErrShutdownRefused) {
		t.Fatalf("expected atomic ErrShutdownRefused from handler, got %v", err)
	}

	// 4. Succeeds when truly idle.
	srv.SetShutdownHandlerWithOptions(func(force, idleOnly bool, _ time.Duration) error {
		return nil
	})
	if err := RequestShutdownWithOptions(srv.SocketPath(), ShutdownOptions{IdleOnly: true, Timeout: time.Second}); err != nil {
		t.Fatalf("expected idle shutdown to succeed when idle, got %v", err)
	}
	select {
	case <-srv.ShutdownCh():
	case <-time.After(time.Second):
		t.Fatal("daemon did not shut down after idle shutdown accepted")
	}
}

func TestLegacyDaemonWithoutIdleShutdownRefusedForIdleStop(t *testing.T) {
	if !Supported() {
		t.Skip("daemon mode unsupported")
	}
	dir := shortTestDir(t)

	root := t.TempDir()
	sockPath := testDaemonEndpoint(dir, "", "oldidle1")
	metaPath := filepath.Join(dir, "oldidle1.json")
	if err := WriteMetadata(metaPath, Metadata{
		ProtocolVersion: ProtocolVersion,
		ID:              "oldidle1",
		PID:             os.Getpid(),
		Root:            root,
		SocketPath:      sockPath,
		Version:         "0.5.5",
		StartedAt:       time.Now().UTC(),
	}); err != nil {
		t.Fatal(err)
	}

	ln, err := ListenDaemon(sockPath)
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var shutdownCalls atomic.Int32
	go func() {
		for {
			conn, acceptErr := ln.Accept()
			if acceptErr != nil {
				return
			}
			go func(c net.Conn) {
				defer c.Close()
				typ, payload, rerr := ReadFrame(c)
				if rerr != nil || typ != FrameHello {
					return
				}
				var req HelloRequest
				if err := DecodeJSONFrame(payload, &req); err != nil {
					return
				}
				// Legacy v0.5.5 daemon: advertises SafeShutdown=true, omits IdleShutdown (false).
				resp := WelcomeResponse{
					OK:              true,
					ProtocolVersion: ProtocolVersion,
					ID:              "oldidle1",
					PID:             os.Getpid(),
					Root:            root,
					Attached:        false,
					OpenDocs:        1,
					DirtyDocs:       0,
					Terminals:       0,
					SafeShutdown:    true,
					IdleShutdown:    false,
					StartedAt:       time.Now().UTC(),
				}
				if req.Mode == ModeShutdown {
					shutdownCalls.Add(1)
				}
				_ = WriteJSONFrame(c, FrameWelcome, resp)
			}(conn)
		}
	}()

	list, err := ListInDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || !list[0].SafeShutdown || list[0].IdleShutdown {
		t.Fatalf("unexpected legacy daemon capabilities: %+v", list)
	}

	// Idle-only shutdown MUST refuse without sending ModeShutdown RPC.
	if err := RequestShutdownWithOptions(sockPath, ShutdownOptions{IdleOnly: true, Timeout: time.Second}); !errors.Is(err, ErrShutdownRefused) {
		t.Fatalf("expected ErrShutdownRefused for legacy daemon lacking IdleShutdown, got %v", err)
	}
	if shutdownCalls.Load() != 0 {
		t.Fatalf("must not send ModeShutdown to legacy daemon lacking IdleShutdown, got %d calls", shutdownCalls.Load())
	}

	// Manual non-force shutdown path (e.g. --kill-daemon) remains available.
	if err := RequestShutdown(sockPath, false, time.Second); err != nil {
		t.Fatalf("expected manual RequestShutdown to still succeed on SafeShutdown daemon: %v", err)
	}
	if shutdownCalls.Load() != 1 {
		t.Fatalf("expected 1 manual ModeShutdown call, got %d", shutdownCalls.Load())
	}
}

func TestCollectClientEnvForwardsSSHClientAndExcludesMultiplexerVars(t *testing.T) {
	t.Setenv("SSH_CLIENT", "10.0.0.1 54321 22")
	t.Setenv("TMUX", "/tmp/tmux-1000/default,123,0")
	t.Setenv("STY", "12345.pts-0.host")

	env := CollectClientEnv()
	if env["SSH_CLIENT"] != "10.0.0.1 54321 22" {
		t.Fatalf("SSH_CLIENT = %q, want forwarded value", env["SSH_CLIENT"])
	}
	if _, ok := env["TMUX"]; ok {
		t.Fatalf("TMUX must not be forwarded into daemon process env, got %q", env["TMUX"])
	}
	if _, ok := env["STY"]; ok {
		t.Fatalf("STY must not be forwarded into daemon process env, got %q", env["STY"])
	}
}

func TestADEMetadataOmitEmptyAndStatePropagation(t *testing.T) {
	// Zero/empty ADE fields must be omitted on the wire for backward compatibility.
	helloBytes, err := json.Marshal(HelloRequest{ProtocolVersion: ProtocolVersion, Mode: ModeAttach})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(helloBytes), "workspaceMode") {
		t.Fatalf("HelloRequest should omit empty workspaceMode: %s", string(helloBytes))
	}
	welcomeBytes, err := json.Marshal(WelcomeResponse{OK: true, ProtocolVersion: ProtocolVersion})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"workspaceMode", "activeLanes", "runningLanes"} {
		if strings.Contains(string(welcomeBytes), field) {
			t.Fatalf("WelcomeResponse should omit empty/zero %s: %s", field, string(welcomeBytes))
		}
	}
	metaBytes, err := json.Marshal(Metadata{ProtocolVersion: ProtocolVersion, ID: "a1"})
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"workspaceMode", "activeLanes", "runningLanes"} {
		if strings.Contains(string(metaBytes), field) {
			t.Fatalf("Metadata should omit empty/zero %s: %s", field, string(metaBytes))
		}
	}

	if !Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	dir := shortTestDir(t)
	root := CanonicalPath(t.TempDir())
	cfgPath := filepath.Join(root, "config.json")
	sockPath := testDaemonEndpoint(dir, cfgPath, "ade00001")
	metaPath := filepath.Join(dir, "ade00001.json")
	srv, err := NewServer("ade00001", sockPath, metaPath, cfgPath, "test", root)
	if err != nil {
		t.Fatal(err)
	}
	srv.Start(5 * time.Second)
	defer srv.Close()

	srv.UpdateState(StateSnapshot{
		Root:          root,
		WorkspaceMode: " ADE ",
		ActiveLanes:   4,
		RunningLanes:  2,
	})

	resp, err := Ping(sockPath, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if resp.WorkspaceMode != "ade" || resp.ActiveLanes != 4 || resp.RunningLanes != 2 {
		t.Fatalf("unexpected Ping ADE state: %+v", resp)
	}

	if err := srv.FlushMetadata(); err != nil {
		t.Fatalf("FlushMetadata: %v", err)
	}
	meta, err := ReadMetadata(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	if meta.WorkspaceMode != "ade" || meta.ActiveLanes != 4 || meta.RunningLanes != 2 {
		t.Fatalf("unexpected on-disk Metadata ADE state: %+v", meta)
	}

	list, err := ListInDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(list) != 1 || list[0].WorkspaceMode != "ade" || list[0].ActiveLanes != 4 || list[0].RunningLanes != 2 {
		t.Fatalf("unexpected ListInDir ADE info: %+v", list)
	}

	// Negative lane counts must be clamped to 0 and omitted from serialized metadata.
	srv.UpdateState(StateSnapshot{
		Root:          root,
		WorkspaceMode: "ade",
		ActiveLanes:   -3,
		RunningLanes:  -1,
	})
	resp, err = Ping(sockPath, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if resp.ActiveLanes != 0 || resp.RunningLanes != 0 {
		t.Fatalf("expected negative lane counts clamped to 0 in Ping, got %+v", resp)
	}
	if err := srv.FlushMetadata(); err != nil {
		t.Fatalf("FlushMetadata: %v", err)
	}
	rawMeta, err := os.ReadFile(metaPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, field := range []string{"activeLanes", "runningLanes"} {
		if strings.Contains(string(rawMeta), field) {
			t.Fatalf("clamped zero %s should be omitted from metadata JSON: %s", field, string(rawMeta))
		}
	}
}

func TestIdleShutdownProtectsRunningLanes(t *testing.T) {
	if !Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	dir := shortTestDir(t)
	root := CanonicalPath(t.TempDir())
	cfgPath := filepath.Join(root, "config.json")
	sockPath := testDaemonEndpoint(dir, cfgPath, "lane0001")
	metaPath := filepath.Join(dir, "lane0001.json")
	srv, err := NewServer("lane0001", sockPath, metaPath, cfgPath, "test", root)
	if err != nil {
		t.Fatal(err)
	}
	srv.Start(10 * time.Second)
	defer srv.Close()

	// 1. Refuse idle shutdown when detached with running ADE lanes.
	srv.UpdateState(StateSnapshot{
		Root:          root,
		Attached:      false,
		WorkspaceMode: "ade",
		ActiveLanes:   3,
		RunningLanes:  2,
	})
	if err := RequestShutdownWithOptions(sockPath, ShutdownOptions{IdleOnly: true, Timeout: time.Second}); !errors.Is(err, ErrShutdownRefused) {
		t.Fatalf("expected ErrShutdownRefused with RunningLanes=2, got %v", err)
	} else if !strings.Contains(err.Error(), "2 running ADE lane(s)") {
		t.Fatalf("unexpected refusal message: %v", err)
	}

	if err := srv.FlushMetadata(); err != nil {
		t.Fatalf("FlushMetadata: %v", err)
	}
	list, err := ListInDir(dir)
	if err != nil || len(list) != 1 {
		t.Fatalf("expected daemon still listed, list=%+v err=%v", list, err)
	}

	// 2. Direct server-side ModeShutdown{IdleOnly: true} (without client Ping precheck)
	// must also refuse when RunningLanes > 0.
	conn, err := DialDaemonContext(context.Background(), sockPath, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	if err := WriteJSONFrame(conn, FrameHello, HelloRequest{
		ProtocolVersion: ProtocolVersion,
		Mode:            ModeShutdown,
		IdleOnly:        true,
	}); err != nil {
		_ = conn.Close()
		t.Fatal(err)
	}
	typ, payload, err := ReadFrame(conn)
	_ = conn.Close()
	if err != nil || typ != FrameWelcome {
		t.Fatalf("unexpected direct shutdown reply: typ=%d err=%v", typ, err)
	}
	var resp WelcomeResponse
	if err := DecodeJSONFrame(payload, &resp); err != nil {
		t.Fatal(err)
	}
	if resp.OK || resp.Code != CodeShutdownRefused || !strings.Contains(resp.Error, "2 running ADE lane(s)") {
		t.Fatalf("expected server-side CodeShutdownRefused for RunningLanes=2, got %+v", resp)
	}
	select {
	case <-srv.ShutdownCh():
		t.Fatal("daemon must remain alive while RunningLanes > 0")
	default:
	}

	// 3. Once RunningLanes drops to 0 (even if idle lanes remain open), idle shutdown succeeds.
	srv.UpdateState(StateSnapshot{
		Root:          root,
		Attached:      false,
		WorkspaceMode: "ade",
		ActiveLanes:   3,
		RunningLanes:  0,
	})
	if err := RequestShutdownWithOptions(sockPath, ShutdownOptions{IdleOnly: true, Timeout: time.Second}); err != nil {
		t.Fatalf("expected idle shutdown to succeed when RunningLanes=0, got %v", err)
	}
	select {
	case <-srv.ShutdownCh():
	case <-time.After(time.Second):
		t.Fatal("daemon did not shut down after RunningLanes dropped to 0")
	}
}

func TestServerSubscribeStreamingAndValidation(t *testing.T) {
	if !Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	dir := shortTestDir(t)
	root := CanonicalPath(t.TempDir())
	cfgPath := filepath.Join(root, "config.json")
	sockPath := testDaemonEndpoint(dir, cfgPath, "sub00001")
	metaPath := filepath.Join(dir, "sub00001.json")
	srv, err := NewServer("sub00001", sockPath, metaPath, cfgPath, "test", root)
	if err != nil {
		t.Fatal(err)
	}
	srv.SetSubscribeHandler(func(ctx context.Context, payload json.RawMessage, emit func(json.RawMessage) error) error {
		var req MuxSubscribeRequest
		_ = json.Unmarshal(payload, &req)
		if req.Target == "invalid" {
			return &ControlError{Code: CodeControlNotFound, Message: "target invalid not found"}
		}
		if err := emit(nil); err != nil {
			return err
		}
		for i := 1; i <= 2; i++ {
			raw, _ := json.Marshal(MuxEvent{Seq: uint64(i), Type: "pane.output", PaneID: 7})
			if err := emit(raw); err != nil {
				return err
			}
		}
		return nil
	})
	srv.Start(10 * time.Second)
	defer srv.Close()

	// 1. Upfront validation error returns ControlError.
	err = Subscribe(context.Background(), sockPath, MuxSubscribeRequest{Kind: "events", Target: "invalid"}, nil)
	var ce *ControlError
	if !errors.As(err, &ce) || ce.Code != CodeControlNotFound {
		t.Fatalf("expected CodeControlNotFound on invalid subscribe target, got %v", err)
	}

	// 2. Valid subscription receives all emitted FrameEvent payloads cleanly.
	var got []MuxEvent
	err = Subscribe(context.Background(), sockPath, MuxSubscribeRequest{Kind: "events"}, func(raw json.RawMessage) error {
		var ev MuxEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			return err
		}
		got = append(got, ev)
		return nil
	})
	if err != nil || len(got) != 2 || got[0].Seq != 1 || got[1].Seq != 2 {
		t.Fatalf("unexpected subscribe stream result: got=%+v err=%v", got, err)
	}
}

func TestServerSubscribeShutdownUnblocksSlowClient(t *testing.T) {
	if !Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	dir := shortTestDir(t)
	root := CanonicalPath(t.TempDir())
	cfgPath := filepath.Join(root, "config.json")
	sockPath := testDaemonEndpoint(dir, cfgPath, "slow0001")
	metaPath := filepath.Join(dir, "slow0001.json")
	srv, err := NewServer("slow0001", sockPath, metaPath, cfgPath, "test", root)
	if err != nil {
		t.Fatal(err)
	}
	started := make(chan struct{})
	srv.SetSubscribeHandler(func(ctx context.Context, _ json.RawMessage, emit func(json.RawMessage) error) error {
		if err := emit(nil); err != nil {
			return err
		}
		close(started)
		// Spam large events until socket write blocks or shutdown cancels/deadlines conn.
		big := json.RawMessage(`{"type":"pane.output","text":"` + strings.Repeat("x", 32*1024) + `"}`)
		for {
			if err := emit(big); err != nil {
				return err
			}
			if ctx.Err() != nil {
				return nil
			}
		}
	})
	srv.Start(10 * time.Second)

	// Dial and complete handshake, then stop reading to fill kernel socket buffer.
	conn, err := DialDaemonContext(context.Background(), sockPath, time.Second)
	if err != nil {
		srv.Close()
		t.Fatal(err)
	}
	defer conn.Close()
	if err := WriteJSONFrame(conn, FrameHello, HelloRequest{
		ProtocolVersion: ProtocolVersion,
		Mode:            ModeSubscribe,
		ControlPayload:  json.RawMessage(`{"kind":"events"}`),
	}); err != nil {
		srv.Close()
		t.Fatal(err)
	}
	if typ, _, err := ReadFrame(conn); err != nil || typ != FrameWelcome {
		srv.Close()
		t.Fatalf("expected FrameWelcome, got typ=%d err=%v", typ, err)
	}
	<-started
	time.Sleep(50 * time.Millisecond)

	closed := make(chan struct{})
	go func() {
		srv.Close()
		close(closed)
	}()
	select {
	case <-closed:
	case <-time.After(2 * time.Second):
		t.Fatal("Server.Close hung waiting for blocked subscriber write")
	}
}

func TestAttachedClientsStateAndIdleShutdown(t *testing.T) {
	if !Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	dir := shortTestDir(t)
	root := CanonicalPath(t.TempDir())
	cfgPath := filepath.Join(root, "config.json")
	sockPath := testDaemonEndpoint(dir, cfgPath, "multi001")
	metaPath := filepath.Join(dir, "multi001.json")
	srv, err := NewServer("multi001", sockPath, metaPath, cfgPath, "test", root)
	if err != nil {
		t.Fatal(err)
	}
	srv.Start(10 * time.Second)
	defer srv.Close()

	// Legacy Attached:true without explicit AttachedClients normalizes to 1.
	srv.UpdateState(StateSnapshot{Root: root, Attached: true})
	resp, err := Ping(sockPath, time.Second)
	if err != nil {
		t.Fatalf("Ping failed: %v", err)
	}
	if !resp.Attached || resp.AttachedClients != 1 {
		t.Fatalf("expected Attached=true AttachedClients=1, got %+v", resp)
	}

	// Multiple attached clients set Attached=true and propagate through Ping, Metadata, and ListInDir.
	srv.UpdateState(StateSnapshot{Root: root, AttachedClients: 2, ActiveAgents: 1, Terminals: 1})
	resp, err = Ping(sockPath, time.Second)
	if err != nil {
		t.Fatalf("Ping failed: %v", err)
	}
	if !resp.Attached || resp.AttachedClients != 2 {
		t.Fatalf("expected Attached=true AttachedClients=2, got %+v", resp)
	}
	if err := srv.FlushMetadata(); err != nil {
		t.Fatalf("FlushMetadata: %v", err)
	}
	meta, err := ReadMetadata(metaPath)
	if err != nil {
		t.Fatalf("ReadMetadata failed: %v", err)
	}
	if !meta.Attached || meta.AttachedClients != 2 {
		t.Fatalf("expected metadata Attached=true AttachedClients=2, got %+v", meta)
	}
	list, err := ListInDir(dir)
	if err != nil || len(list) != 1 {
		t.Fatalf("ListInDir failed: len=%d err=%v", len(list), err)
	}
	if !list[0].Attached || list[0].AttachedClients != 2 {
		t.Fatalf("expected ListInDir Info Attached=true AttachedClients=2, got %+v", list[0])
	}

	// Idle shutdown must refuse and mention the plural client count.
	err = RequestShutdownWithOptions(sockPath, ShutdownOptions{IdleOnly: true, Timeout: time.Second})
	if !errors.Is(err, ErrShutdownRefused) || !strings.Contains(err.Error(), "2 client terminals are currently attached") {
		t.Fatalf("expected plural attached-client refusal, got %v", err)
	}
}

func TestServerRefusesAttachWithoutAttachHandler(t *testing.T) {
	if !Supported() {
		t.Skip("daemon unsupported on this platform")
	}
	dir := shortTestDir(t)
	cfgPath := filepath.Join(dir, "config.json")
	sockPath := testDaemonEndpoint(dir, cfgPath, "noatt001")
	metaPath := filepath.Join(dir, "noatt001.json")
	srv, err := NewServer("noatt001", sockPath, metaPath, cfgPath, "test", dir)
	if err != nil {
		t.Fatal(err)
	}
	srv.Start(0)
	defer srv.Close()

	conn, err := DialEndpoint(context.Background(), sockPath, 2*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()

	hello := HelloRequest{
		ProtocolVersion: ProtocolVersion,
		Mode:            ModeAttach,
		Width:           80,
		Height:          24,
	}
	if err := WriteJSONFrame(conn, FrameHello, hello); err != nil {
		t.Fatal(err)
	}
	typ, payload, err := ReadFrame(conn)
	if err != nil {
		t.Fatal(err)
	}
	if typ != FrameWelcome {
		t.Fatalf("expected FrameWelcome, got %d", typ)
	}
	var welcome WelcomeResponse
	if err := DecodeJSONFrame(payload, &welcome); err != nil {
		t.Fatal(err)
	}
	if welcome.OK {
		t.Fatal("expected bare daemon.Server to refuse ModeAttach")
	}
	if !strings.Contains(welcome.Error, "attach") {
		t.Fatalf("unexpected refusal message: %q", welcome.Error)
	}
}
