package main

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/server"
)

type stubTaskPort struct {
	appport.TaskPort
	runs []appport.RunSummary
}

func (s *stubTaskPort) ListRuns(context.Context) ([]appport.RunSummary, error) {
	return s.runs, nil
}

func TestBuildV2CrossTodosFetcherAggregatesLiveAndOfflineDaemons(t *testing.T) {
	if !daemon.Supported() {
		t.Skip("daemon transport unsupported on this platform")
	}
	ctx := context.Background()

	// Setup project config registry under isolated temp directory.
	baseDir := t.TempDir()
	activeDir := filepath.Join(baseDir, "proj-active")
	remoteDir := filepath.Join(baseDir, "proj-remote")
	offlineDir := filepath.Join(baseDir, "proj-offline")
	for _, d := range []string{activeDir, remoteDir, offlineDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}

	cfgPath := filepath.Join(baseDir, "config.json")
	cfg := config.Default()
	cfg.FilePath = cfgPath
	rawCfg, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, rawCfg, 0o600); err != nil {
		t.Fatal(err)
	}

	// Start a live daemon host for remoteDir and register all 3 projects.
	sockDir := t.TempDir()
	if runtime.GOOS != "windows" {
		// Keep Unix socket paths below the platform length limit.
		sockDir, err = os.MkdirTemp("/tmp", "dodo-w2todos-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(sockDir) })
	}
	t.Setenv("DODO_DAEMON_DIR", sockDir)
	remoteSock := daemon.DaemonEndpoint(sockDir, cfgPath, "remote-d")
	remoteMeta := filepath.Join(sockDir, "remote.json")
	offlineSock := daemon.DaemonEndpoint(sockDir, cfgPath, "offline-d")

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        remoteDir,
		Config:      cfg,
		DaemonID:    "remote-d",
		DaemonSock:  remoteSock,
		SkipTermPTY: true,
	})
	defer mgr.Close()
	localRem := server.NewLocalAppClient(mgr)
	if _, err := localRem.Tasks.CreateRun(ctx, "Remote Run"); err != nil {
		t.Fatalf("CreateRun: %v", err)
	}

	srv, err := daemon.NewServer("remote-d", remoteSock, remoteMeta, cfgPath, "test", remoteDir)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	host := server.NewDaemonHost(server.DaemonHostOptions{
		Manager: mgr,
		Server:  srv,
		Config:  cfg,
	})
	host.InstallHandlers()
	srv.Start(0)
	hCtx, cancelHost := context.WithCancel(ctx)
	done := make(chan error, 1)
	go func() { done <- host.RunHeadless(hCtx) }()
	defer func() {
		cancelHost()
		<-done
	}()

	// Wait until remote RPC responds.
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := daemon.Ping(remoteSock, 500*time.Millisecond); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// Register remote live daemon metadata and offline metadata with a live PID whose socket does not respond.
	offMeta, err := json.Marshal(daemon.Metadata{
		ID:              "offline-d",
		Root:            offlineDir,
		SocketPath:      offlineSock,
		ConfigPath:      cfgPath,
		PID:             os.Getpid(),
		ProtocolVersion: daemon.ProtocolVersion,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(sockDir, "offline.json"), offMeta, 0o600); err != nil {
		t.Fatal(err)
	}

	fetcher := buildV2CrossTodosFetcher(cfgPath, activeDir, &stubTaskPort{
		runs: []appport.RunSummary{{ID: "r-act", Title: "Active Run"}},
	})
	snaps, err := fetcher(ctx)
	if err != nil {
		t.Fatalf("fetcher returned error: %v", err)
	}
	byRoot := map[string]appport.ProjectTodoSnapshot{}
	for _, s := range snaps {
		byRoot[s.ProjectName] = s
	}
	if act, ok := byRoot["proj-active"]; !ok || !act.Online || len(act.Runs) != 1 {
		t.Fatalf("expected online active project snapshot, got %+v", byRoot["proj-active"])
	}
	if rem, ok := byRoot["proj-remote"]; !ok || !rem.Online || len(rem.Runs) != 1 || rem.Runs[0].Title != "Remote Run" {
		t.Fatalf("expected online remote project snapshot with Remote Run, got %+v", byRoot["proj-remote"])
	}
	if off, ok := byRoot["proj-offline"]; !ok || off.Online || off.Error == "" {
		t.Fatalf("expected offline project error snapshot, got %+v", byRoot["proj-offline"])
	}
}
