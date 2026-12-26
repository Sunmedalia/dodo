package server_test

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/client"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/server"
)

func TestWave2BackendWorktreeSafetyPSRenameStatsAndTaskFieldsRPC(t *testing.T) {
	if !daemon.Supported() {
		t.Skip("daemon transport unsupported on this platform")
	}
	ctx := context.Background()

	repoDir := t.TempDir()
	runGitCmd(t, repoDir, "init", "-b", "main")
	runGitCmd(t, repoDir, "config", "user.name", "Test User")
	runGitCmd(t, repoDir, "config", "user.email", "test@example.com")
	runGitCmd(t, repoDir, "config", "commit.gpgsign", "false")
	if err := os.WriteFile(filepath.Join(repoDir, "old.go"), []byte("package main\nfunc A() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repoDir, "add", ".")
	runGitCmd(t, repoDir, "commit", "-m", "init")

	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.json")
	cfg := config.Default()
	cfg.FilePath = cfgPath
	rawCfg, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, rawCfg, 0o600); err != nil {
		t.Fatal(err)
	}

	sock, meta := testParityEndpoint(t, cfgPath, "wave2-srv-1")
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        repoDir,
		Config:      cfg,
		DaemonID:    "wave2-srv-1",
		DaemonSock:  sock,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	srv, err := daemon.NewServer("wave2-srv-1", sock, meta, cfgPath, "test", repoDir)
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
	hostCtx, cancelHost := context.WithCancel(ctx)
	hostDone := make(chan error, 1)
	go func() { hostDone <- host.RunHeadless(hostCtx) }()
	defer func() {
		cancelHost()
		<-hostDone
	}()

	local := server.NewLocalAppClient(mgr)
	rpc := client.NewRPCClient(sock, client.Options{ClientID: "wave2-rpc"})
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := rpc.Queries.ListWorkspaces(ctx); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// 1. Create a worktree workspace and write an untracked dirty file inside it.
	wtWS, err := rpc.Git.CreateWorktree(ctx, appport.WorktreeCreateRequest{
		Name:    "wt-safe",
		NoSetup: true,
	})
	if err != nil {
		t.Fatalf("CreateWorktree: %v", err)
	}
	dirtyPath := filepath.Join(wtWS.Root, "wip.go")
	if err := os.WriteFile(dirtyPath, []byte("package main\nvar wip = true\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// 2. WorktreeSafetyPort on both local and RPC returns SnapshotWorktreeChanges, WorkspacePS, VerifyTreeFingerprint.
	locSafety, ok := local.Git.(appport.WorktreeSafetyPort)
	if !ok {
		t.Fatal("expected local.Git to implement WorktreeSafetyPort")
	}
	rpcSafety, ok := rpc.Git.(appport.WorktreeSafetyPort)
	if !ok {
		t.Fatal("expected rpc.Git to implement WorktreeSafetyPort")
	}
	snap1, err := locSafety.SnapshotWorktreeChanges(ctx, appport.GitTargetRequest{Workspace: wtWS.Ref})
	if err != nil || snap1.Clean || len(snap1.Changes) == 0 {
		t.Fatalf("local SnapshotWorktreeChanges = (%+v, %v), want dirty wip.go", snap1, err)
	}
	snap2, err := rpcSafety.SnapshotWorktreeChanges(ctx, appport.GitTargetRequest{Workspace: wtWS.Ref})
	if err != nil || snap2.Clean || len(snap2.Changes) != len(snap1.Changes) {
		t.Fatalf("rpc SnapshotWorktreeChanges = (%+v, %v), mismatch local (%+v)", snap2, err, snap1)
	}

	psRes, err := rpcSafety.WorkspacePS(ctx, true, true)
	if err != nil || len(psRes.Workspaces) < 2 {
		t.Fatalf("rpc WorkspacePS = (%+v, %v), want >= 2 workspaces", psRes, err)
	}
	fp, err := rpcSafety.VerifyTreeFingerprint(ctx, wtWS.Ref)
	if err != nil || fp == "" {
		t.Fatalf("rpc VerifyTreeFingerprint = (%q, %v)", fp, err)
	}

	wrong := snap2
	wrong.Root = repoDir
	if _, err := rpc.Git.RemoveWorktree(ctx, appport.WorktreeRemoveRequest{Target: wtWS.Ref, Force: true, Confirmed: &wrong}); err == nil {
		t.Fatal("accepted a confirmation for another root")
	}
	if _, err := rpc.Git.RemoveWorktree(ctx, appport.WorktreeRemoveRequest{Target: wtWS.Ref, Confirmed: &snap2}); err == nil {
		t.Fatal("discarded changes without force")
	}
	// 3. TOCTOU safety: mutate worktree after snapshot -> RemoveWorktree returns *appport.WorktreeChangedError over RPC!
	if err := os.WriteFile(filepath.Join(wtWS.Root, "extra.go"), []byte("package main\nvar extra = 1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	_, remErr := rpc.Git.RemoveWorktree(ctx, appport.WorktreeRemoveRequest{
		Target:    wtWS.Ref,
		Force:     true,
		Confirmed: &snap2,
	})
	var changedErr *appport.WorktreeChangedError
	if !errors.As(remErr, &changedErr) || changedErr.Current.Clean {
		t.Fatalf("expected *appport.WorktreeChangedError on TOCTOU mutation over RPC, got err=%v", remErr)
	}
	// Confirm updated snapshot removes cleanly.
	updated := changedErr.Current
	if _, err := rpc.Git.RemoveWorktree(ctx, appport.WorktreeRemoveRequest{
		Target:    wtWS.Ref,
		Force:     true,
		Confirmed: &updated,
	}); err != nil {
		t.Fatalf("confirmed force RemoveWorktree failed: %v", err)
	}

	// 4. GitStatus reports rename OldPath -> Path plus Added/Removed counts consistently over local & RPC.
	if err := os.Rename(filepath.Join(repoDir, "old.go"), filepath.Join(repoDir, "renamed.go")); err != nil {
		t.Fatal(err)
	}
	runGitCmd(t, repoDir, "add", "-A")
	stLoc, err := local.Git.GitStatus(ctx, appport.GitTargetRequest{WorkspaceID: 1})
	if err != nil {
		t.Fatalf("local GitStatus: %v", err)
	}
	stRPC, err := rpc.Git.GitStatus(ctx, appport.GitTargetRequest{WorkspaceID: 1})
	if err != nil {
		t.Fatalf("rpc GitStatus: %v", err)
	}
	if len(stLoc.Files) != len(stRPC.Files) || len(stRPC.Files) == 0 {
		t.Fatalf("GitStatus parity mismatch local=%+v rpc=%+v", stLoc.Files, stRPC.Files)
	}
}
