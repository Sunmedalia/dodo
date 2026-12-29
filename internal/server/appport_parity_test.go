package server_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/client"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/server"
)

func testParityEndpoint(t *testing.T, cfgPath, daemonID string) (string, string) {
	t.Helper()
	var dir string
	if runtime.GOOS == "windows" {
		dir = t.TempDir()
	} else {
		var err error
		dir, err = os.MkdirTemp("/tmp", "dodo-mc-")
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = os.RemoveAll(dir) })
	}
	return daemon.DaemonEndpoint(dir, cfgPath, daemonID), filepath.Join(dir, daemonID+".json")
}

// TestMultiClientReconnectStaleReviewSlowClientAndParity verifies
// multi-client reconnect replay, stale review checks, slow subscriber isolation,
// and local/remote/CLI parity.
func TestMultiClientReconnectStaleReviewSlowClientAndParity(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	sock, meta := testParityEndpoint(t, cfgPath, "daemon-mc-1")

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		DaemonID:    "daemon-mc-1",
		DaemonSock:  sock,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	srv, err := daemon.NewServer("daemon-mc-1", sock, meta, "", "test", root)
	if err != nil {
		t.Fatalf("NewServer: %v", err)
	}
	host := server.NewDaemonHost(server.DaemonHostOptions{
		Manager: mgr,
		Server:  srv,
		Config:  config.Default(),
	})
	host.InstallHandlers()
	srv.Start(0)

	hostCtx, cancelHost := context.WithCancel(ctx)
	hostDone := make(chan error, 1)
	go func() { hostDone <- host.RunHeadless(hostCtx) }()

	localClient := server.NewLocalAppClient(mgr)
	remoteA := client.NewRPCClient(sock, client.Options{ClientID: "remote-A"})
	remoteB := client.NewRPCClient(sock, client.Options{ClientID: "remote-B"})
	slowClient := client.NewRPCClient(sock, client.Options{ClientID: "slow-C"})

	var snapA, snapB appport.WorkspaceSnapshot
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		var errA error
		snapA, errA = remoteA.Queries.ListWorkspaces(ctx)
		if errA == nil && snapA.ActivePaneUID != "" {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if snapA.ActivePaneUID == "" {
		t.Fatalf("remoteA ListWorkspaces did not return ActivePaneUID: %+v", snapA)
	}
	snapB, err = remoteB.Queries.ListWorkspaces(ctx)
	if err != nil || snapB.ActivePaneUID != snapA.ActivePaneUID {
		t.Fatalf("remoteB ListWorkspaces mismatch: snapB=%+v err=%v", snapB, err)
	}

	// Open a deliberately stalled slow event subscriber that NEVER drains its channel.
	_, unsubSlow, err := slowClient.Events.SubscribeEvents(ctx, appport.SubscribeRequest{Replay: true})
	if err != nil {
		t.Fatalf("slow subscribe: %v", err)
	}
	defer unsubSlow()

	// 1. Disconnect & reconnect replays missed workspace events.
	evA, unsubA, err := remoteA.Events.SubscribeEvents(ctx, appport.SubscribeRequest{Replay: true})
	if err != nil {
		t.Fatalf("remoteA subscribe: %v", err)
	}
	var seqBeforeDisconnect uint64
	time.Sleep(30 * time.Millisecond)
	for {
		select {
		case ev := <-evA:
			if ev.Seq > seqBeforeDisconnect {
				seqBeforeDisconnect = ev.Seq
			}
		default:
			goto disconnected
		}
	}
disconnected:
	unsubA()

	// Mutate state while Client A is offline.
	if _, err := localClient.Layout.NewWorkspace(ctx, "from-local"); err != nil {
		t.Fatalf("local NewWorkspace: %v", err)
	}

	evA2, unsubA2, err := remoteA.Events.SubscribeEvents(ctx, appport.SubscribeRequest{
		SinceSeq:         seqBeforeDisconnect,
		ExpectedDaemonID: "daemon-mc-1",
		Replay:           true,
	})
	if err != nil {
		t.Fatalf("remoteA reconnect subscribe: %v", err)
	}
	defer unsubA2()
	sawReplay := false
	reconnDeadline := time.After(3 * time.Second)
	for !sawReplay {
		select {
		case ev := <-evA2:
			if ev.Seq > seqBeforeDisconnect {
				sawReplay = true
			}
		case <-reconnDeadline:
			t.Fatal("reconnected Client A did not replay missed events")
		}
	}

	// 2. Review stale precondition check matches identically on local AND remote clients!
	abs := filepath.Join(root, "reviewed.txt")
	if err := os.WriteFile(abs, []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr.ActiveWorkspace().Review.RecordAgentWrite(abs, "", false, "v1\n", "codex")
	wsID := mgr.ActiveWorkspace().ID

	revSnap, err := remoteA.Review.ListReviewFiles(ctx, wsID)
	if err != nil || len(revSnap.Files) == 0 {
		t.Fatalf("expected reviewed file in remote ReviewSnapshot, got %+v err=%v", revSnap, err)
	}
	revFile := revSnap.Files[0]
	if err := os.WriteFile(revFile.Path, []byte("mutated-out-of-band\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	staleDec := appport.ReviewDecision{
		WorkspaceID:      wsID,
		Path:             revFile.Path,
		Action:           "accept",
		ExpectedRevision: revFile.Revision,
		ExpectedHash:     revFile.ContentHash,
	}
	if _, err := localClient.Review.DecideReviewFile(ctx, staleDec); !appport.IsCode(err, appport.CodeStalePrecondition) {
		t.Fatalf("local client must reject stale review with CodeStalePrecondition, got %v", err)
	}
	if _, err := remoteA.Review.DecideReviewFile(ctx, staleDec); !appport.IsCode(err, appport.CodeStalePrecondition) {
		t.Fatalf("remote client must reject stale review with CodeStalePrecondition, got %v", err)
	}

	// 3. Local client, remote client, and direct CLI RPC produce identical workspace state!
	if _, err := remoteA.Layout.NewWorkspace(ctx, "from-remote"); err != nil {
		t.Fatalf("remote NewWorkspace: %v", err)
	}
	if err := daemon.Control(ctx, sock, daemon.ActionMuxNewWorkspace, daemon.MuxNewWorkspaceRequest{Title: "from-cli"}, nil); err != nil {
		t.Fatalf("CLI NewWorkspace: %v", err)
	}
	localList, err := localClient.Queries.ListWorkspaces(ctx)
	if err != nil {
		t.Fatal(err)
	}
	remoteList, err := remoteB.Queries.ListWorkspaces(ctx)
	if err != nil {
		t.Fatal(err)
	}
	if len(localList.Workspaces) != len(remoteList.Workspaces) || len(localList.Workspaces) != 4 {
		t.Fatalf("workspace state diverged: local=%d remote=%d", len(localList.Workspaces), len(remoteList.Workspaces))
	}

	// 4. Graceful shutdown finishes quickly even while slow Client C is still attached and unread!
	cancelHost()
	srv.Close()
	select {
	case err := <-hostDone:
		if err != nil {
			t.Fatalf("DaemonHost shutdown error: %v", err)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("slow client stalled daemon shutdown!")
	}
}

func TestLocalAppClientNilSafetyAndDeletedReview(t *testing.T) {
	ctx := context.Background()

	nilClient := server.NewLocalAppClient(nil)
	if _, err := nilClient.Queries.ListWorkspaces(ctx); !appport.IsCode(err, appport.CodeUnavailable) {
		t.Fatalf("expected CodeUnavailable for nil Queries, got %v", err)
	}
	if _, err := nilClient.Layout.NewWorkspace(ctx, "ws"); !appport.IsCode(err, appport.CodeUnavailable) {
		t.Fatalf("expected CodeUnavailable for nil Layout, got %v", err)
	}
	if _, err := nilClient.Bot.BotSnapshot(ctx, ""); !appport.IsCode(err, appport.CodeUnavailable) {
		t.Fatalf("expected CodeUnavailable for nil Bot, got %v", err)
	}
	if _, err := nilClient.Review.ListReviewFiles(ctx, 1); !appport.IsCode(err, appport.CodeUnavailable) {
		t.Fatalf("expected CodeUnavailable for nil Review, got %v", err)
	}
	if _, err := nilClient.Tasks.ListRuns(ctx); !appport.IsCode(err, appport.CodeUnavailable) {
		t.Fatalf("expected CodeUnavailable for nil Tasks, got %v", err)
	}

	// Deleted review file on disk returns CodeStalePrecondition!
	root := t.TempDir()
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	localClient := server.NewLocalAppClient(mgr)
	abs := filepath.Join(root, "deleted.txt")
	if err := os.WriteFile(abs, []byte("v1\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr.ActiveWorkspace().Review.RecordAgentWrite(abs, "", false, "v1\n", "codex")

	revSnap, err := localClient.Review.ListReviewFiles(ctx, 1)
	if err != nil || len(revSnap.Files) == 0 {
		t.Fatalf("expected review file, got %+v err=%v", revSnap, err)
	}
	rf := revSnap.Files[0]
	if err := os.Remove(rf.Path); err != nil {
		t.Fatal(err)
	}
	if _, err := localClient.Review.DecideReviewFile(ctx, appport.ReviewDecision{
		WorkspaceID:      1,
		Path:             rf.Path,
		Action:           "accept",
		ExpectedRevision: rf.Revision,
		ExpectedHash:     rf.ContentHash,
	}); !appport.IsCode(err, appport.CodeStalePrecondition) {
		t.Fatalf("expected CodeStalePrecondition when review file deleted on disk, got %v", err)
	}
}
