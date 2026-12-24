package main

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"dodo/internal/daemon"
	"dodo/internal/orchestration"
)

func testServerEndpoint(t *testing.T, cfgPath, daemonID string) (string, string) {
	t.Helper()
	var dir string
	if runtime.GOOS == "windows" {
		dir = t.TempDir()
	} else {
		var err error
		dir, err = os.MkdirTemp("/tmp", "dsrv-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
	}
	return daemon.DaemonEndpoint(dir, cfgPath, daemonID), filepath.Join(dir, daemonID+".json")
}

func TestDodoServerHeadlessLifecycleTasksRecoveryAndShutdown(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("DODO_CONFIG_DIR", filepath.Join(home, "cfg"))
	t.Setenv("DODO_DAEMON_DIR", filepath.Join(home, "run"))

	root := t.TempDir()
	cfgPath := filepath.Join(home, "cfg", "config.json")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, []byte(`{"sessionRestore":"auto"}`), 0644); err != nil {
		t.Fatal(err)
	}
	sock1, meta1 := testServerEndpoint(t, cfgPath, "srv-1")

	ctx1, cancel1 := context.WithCancel(context.Background())
	errCh1 := make(chan error, 1)
	go func() {
		errCh1 <- serveHeadless(ctx1, serverFlags{
			root:       root,
			configPath: cfgPath,
			daemonID:   "srv-1",
			socketPath: sock1,
			metaPath:   meta1,
		}, nil)
	}()

	// Wait until socket responds to mux.list.
	waitControl := func(sock string) daemon.MuxListResponse {
		t.Helper()
		deadline := time.Now().Add(5 * time.Second)
		for time.Now().Before(deadline) {
			var resp daemon.MuxListResponse
			if err := daemon.Control(context.Background(), sock, daemon.ActionMuxList, daemon.MuxListRequest{}, &resp); err == nil && len(resp.Workspaces) > 0 {
				return resp
			}
			time.Sleep(25 * time.Millisecond)
		}
		t.Fatalf("dodo-server at %s did not become ready", sock)
		return daemon.MuxListResponse{}
	}

	_ = waitControl(sock1)

	// 1. Create a second workspace and an orchestration run without any TUI client.
	if err := daemon.Control(context.Background(), sock1, daemon.ActionMuxNewWorkspace, daemon.MuxNewWorkspaceRequest{
		Title: "headless-ws",
	}, nil); err != nil {
		t.Fatalf("mux.new_workspace: %v", err)
	}
	var orchRes orchestration.Response
	if err := daemon.Control(context.Background(), sock1, orchestration.Action, orchestration.Request{
		Op:    "run.create",
		Title: "server-managed-run",
	}, &orchRes); err != nil {
		t.Fatalf("orchestrate run.create: %v", err)
	}
	if orchRes.RunID == "" {
		t.Fatalf("unexpected run.create response: %+v", orchRes)
	}
	runID := orchRes.RunID

	// Save session snapshot and gracefully shut down server #1.
	if err := daemon.Control(context.Background(), sock1, daemon.ActionMuxSaveSession, daemon.MuxSessionSnapshotRequest{}, nil); err != nil {
		t.Fatalf("mux.save_session: %v", err)
	}
	cancel1()
	select {
	case err := <-errCh1:
		if err != nil {
			t.Fatalf("server #1 shutdown error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server #1 did not shut down cleanly")
	}

	// 2. Restart a fresh dodo-server #2 on the same project root -> must recover
	// BOTH the saved workspace ("headless-ws") AND the persisted orchestration run!
	sock2, meta2 := testServerEndpoint(t, cfgPath, "srv-2")
	ctx2, cancel2 := context.WithCancel(context.Background())
	errCh2 := make(chan error, 1)
	go func() {
		errCh2 <- serveHeadless(ctx2, serverFlags{
			root:           root,
			configPath:     cfgPath,
			daemonID:       "srv-2",
			socketPath:     sock2,
			metaPath:       meta2,
			restoreSession: true,
		}, nil)
	}()

	list2 := waitControl(sock2)
	foundWS := false
	for _, ws := range list2.Workspaces {
		if ws.Title == "headless-ws" {
			foundWS = true
		}
	}
	if !foundWS {
		t.Fatalf("expected restored workspace 'headless-ws', got %+v", list2.Workspaces)
	}

	var runsRes orchestration.Response
	if err := daemon.Control(context.Background(), sock2, orchestration.Action, orchestration.Request{Op: "run.list"}, &runsRes); err != nil {
		t.Fatalf("run.list after restart: %v", err)
	}
	foundRun := false
	for _, r := range runsRes.Runs {
		if r.ID == runID && r.Title == "server-managed-run" {
			foundRun = true
		}
	}
	if !foundRun {
		t.Fatalf("expected recovered orchestration run %q after restart, got %+v", runID, runsRes.Runs)
	}

	cancel2()
	select {
	case err := <-errCh2:
		if err != nil {
			t.Fatalf("server #2 shutdown error: %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("server #2 did not shut down cleanly")
	}
}
