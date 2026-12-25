package server_test

import (
	"context"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/appport"
	"dodo/internal/client"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/server"
	"dodo/internal/tui/clientapp"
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

type parityMockBackend struct {
	execCnt atomic.Int32
	gateCh  chan struct{}
}

func (b *parityMockBackend) ID() string { return "parity-mock" }
func (b *parityMockBackend) Capabilities() core.AgentBackendCapabilities {
	return core.AgentBackendCapabilities{
		Name:                    "parity-mock",
		Kind:                    "mock",
		SupportsResume:          true,
		SupportsApproval:        true,
		SupportsStreamingEvents: true,
	}
}
func (b *parityMockBackend) SessionExists(string, string) (bool, error) { return true, nil }
func (b *parityMockBackend) OpenSession(_ context.Context, req core.AgentSessionRequest) (core.AgentSession, error) {
	return &parityMockSession{b: b, root: req.WorkspaceRoot, mode: req.Mode, cb: req.Callbacks}, nil
}

type parityMockSession struct {
	b    *parityMockBackend
	root string
	mode string
	cb   core.AgentSessionCallbacks
}

func (s *parityMockSession) SessionID() string                               { return "sess-parity-1" }
func (s *parityMockSession) Mode() string                                    { return s.mode }
func (s *parityMockSession) SetMode(m string) error                          { s.mode = m; return nil }
func (s *parityMockSession) Cancel()                                         {}
func (s *parityMockSession) Close()                                          {}
func (s *parityMockSession) Rewind(context.Context, string) (string, error)  { return "", nil }
func (s *parityMockSession) Compact(context.Context, string) (string, error) { return "", nil }
func (s *parityMockSession) Capabilities() core.AgentBackendCapabilities     { return s.b.Capabilities() }

func (s *parityMockSession) Send(ctx context.Context, prompt string, _ []string) error {
	if strings.Contains(prompt, "approve-me") {
		res, err := s.cb.OnPermission(ctx, acp.RequestPermissionParams{
			ToolCall: acp.ToolCallSummary{
				ToolCallID: "tc-approve",
				Title:      "Run privileged check",
				Kind:       "Bash",
				RawInput:   []byte(`{"command":"deploy"}`),
			},
			Options: []acp.PermissionOption{
				{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
				{OptionID: "allow_always", Name: "Allow always", Kind: acp.PermissionAllowAlways},
				{OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce},
			},
		})
		if err != nil {
			return err
		}
		if res.Outcome.Outcome != "selected" || (res.Outcome.OptionID != "allow_once" && res.Outcome.OptionID != "allow_always") {
			s.cb.OnEvent(core.AgentBackendEvent{Kind: "text_delta", Text: "denied"})
			return nil
		}
		s.b.execCnt.Add(1)
	}
	if strings.Contains(prompt, "wait-gate") && s.b.gateCh != nil {
		select {
		case <-s.b.gateCh:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	if strings.Contains(prompt, "write-review") {
		abs := filepath.Join(s.root, "reviewed.txt")
		_ = os.WriteFile(abs, []byte("v1\n"), 0644)
		if s.cb.OnWrite != nil {
			s.cb.OnWrite(agent.WriteOutcome{
				AbsPath:   abs,
				OldText:   "",
				OldExists: false,
				NewText:   "v1\n",
				Added:     1,
			}, "dodo")
		}
	}
	s.cb.OnEvent(core.AgentBackendEvent{Kind: "text_delta", Text: "reply:" + prompt})
	return nil
}

// TestMultiClientApprovalDedupReconnectStaleReviewSlowClientAndParity verifies
// Decoupling.md Sections 5 & 7 end-to-end across local appport, two independent
// remote clientapp instances, a slow subscriber, and direct CLI control RPCs.
func TestMultiClientApprovalDedupReconnectStaleReviewSlowClientAndParity(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	sock, meta := testParityEndpoint(t, cfgPath, "daemon-mc-1")

	backend := &parityMockBackend{gateCh: make(chan struct{})}
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:         root,
		Config:       config.Default(),
		AgentBackend: backend,
		DaemonID:     "daemon-mc-1",
		DaemonSock:   sock,
		SkipTermPTY:  true,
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

	// Construct local in-process client + two independent remote clients + a slow unread client.
	localClient := server.NewLocalAppClient(mgr)
	remoteA := client.NewRPCClient(sock, client.Options{ClientID: "remote-A"})
	remoteB := client.NewRPCClient(sock, client.Options{ClientID: "remote-B"})
	slowClient := client.NewRPCClient(sock, client.Options{ClientID: "slow-C"})

	// Wait until remote RPC responds.
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := remoteA.Queries.ListWorkspaces(ctx); err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}

	// Open a deliberately stalled slow event subscriber that NEVER drains its channel.
	_, unsubSlow, err := slowClient.Events.SubscribeEvents(ctx, appport.SubscribeRequest{Replay: true})
	if err != nil {
		t.Fatalf("slow subscribe: %v", err)
	}
	defer unsubSlow()

	appA := clientapp.New(clientapp.Options{ClientID: "remote-A", Client: remoteA})
	appB := clientapp.New(clientapp.Options{ClientID: "remote-B", Client: remoteB})
	if err := appA.Refresh(ctx); err != nil {
		t.Fatalf("appA Refresh: %v", err)
	}
	if err := appB.Refresh(ctx); err != nil {
		t.Fatalf("appB Refresh: %v", err)
	}

	// 1. Two clients viewing the same session preserve isolated drafts, scroll, and focus.
	appA.SetDraft("draft-A")
	appA.SetScroll(3)
	appB.SetDraft("draft-B")
	appB.SetScroll(0)
	if appA.ViewState().DraftText != "draft-A" || appB.ViewState().DraftText != "draft-B" ||
		appA.ViewState().ScrollOffset != 3 || appB.ViewState().ScrollOffset != 0 {
		t.Fatalf("client view state leaked between A and B")
	}

	// Subscribe Client B to live events so it observes permission updates.
	evB, unsubB, err := remoteB.Events.SubscribeEvents(ctx, appport.SubscribeRequest{Replay: false})
	if err != nil {
		t.Fatalf("remoteB subscribe: %v", err)
	}
	defer unsubB()

	// 2. Approval deduplication: Client A triggers approval + review write; both see pending perm;
	// Client A approves; Client B receives permission_resolved event; late approval from Client B
	// returns CodeAlreadyResolved and tool executes ONCE!
	if err := remoteA.Agent.SendPrompt(ctx, appport.PromptRequest{
		Target: appA.ViewState().FocusedPaneUID,
		Prompt: "approve-me write-review",
	}); err != nil {
		t.Fatalf("SendPrompt: %v", err)
	}

	var permID string
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		_ = appA.RefreshFocused(ctx)
		_ = appB.RefreshFocused(ctx)
		if perms := appA.AgentSnapshot().Permissions; len(perms) > 0 && len(appB.AgentSnapshot().Permissions) > 0 {
			permID = perms[0].ID
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if permID == "" {
		t.Fatal("both remote clients should observe pending permission")
	}

	resA, err := appA.ResolveTopPermission(ctx, "allow_once")
	if err != nil || !resA.Applied || resA.ResolvedBy != "remote-A" {
		t.Fatalf("expected Client A approval applied, got res=%+v err=%v", resA, err)
	}

	// Verify Client B receives agent.permission_resolved event.
	sawResolvedEv := false
	evDeadline := time.After(3 * time.Second)
	for !sawResolvedEv {
		select {
		case ev := <-evB:
			if ev.Type == "agent.permission_resolved" {
				sawResolvedEv = true
			}
		case <-evDeadline:
			t.Fatal("Client B did not receive agent.permission_resolved event")
		}
	}

	// Late approval from Client B using the same permID must be rejected without re-running the tool!
	resB, errB := remoteB.Approvals.ResolvePermission(ctx, appport.ApprovalDecision{
		PermissionID: permID,
		Decision:     "allow_once",
		ClientID:     "remote-B",
	})
	if !appport.IsCode(errB, appport.CodeAlreadyResolved) || resB.Applied || !resB.AlreadyResolved || resB.ResolvedBy != "remote-A" {
		t.Fatalf("expected late Client B approval deduplicated, got res=%+v err=%v", resB, errB)
	}

	// Wait for turn completion (despite slow Client C never reading its socket!).
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := remoteA.Agent.AgentSnapshot(ctx, appA.ViewState().FocusedPaneUID)
		if err == nil && !snap.TurnActive && len(snap.Items) > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	if got := backend.execCnt.Load(); got != 1 {
		t.Fatalf("expected privileged tool executed strictly once, got %d", got)
	}

	// 3. Disconnect & reconnect without losing an in-flight task!
	evA, unsubA, err := remoteA.Events.SubscribeEvents(ctx, appport.SubscribeRequest{Replay: true})
	if err != nil {
		t.Fatalf("remoteA subscribe: %v", err)
	}
	if err := remoteA.Agent.SendPrompt(ctx, appport.PromptRequest{
		Target: appA.ViewState().FocusedPaneUID,
		Prompt: "wait-gate reconnect-check",
	}); err != nil {
		t.Fatalf("SendPrompt wait-gate: %v", err)
	}
	// Capture current seq, then disconnect Client A while task is still running.
	var seqBeforeDisconnect uint64
	time.Sleep(40 * time.Millisecond)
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
	unsubA()              // Client A disconnects!
	close(backend.gateCh) // Server completes the turn while Client A is offline.
	deadline = time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if snap, err := localClient.Agent.AgentSnapshot(ctx, appA.ViewState().FocusedPaneUID); err == nil && !snap.TurnActive {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	// Reconnect Client A with SinceSeq & ExpectedDaemonID -> must replay missed turn_end!
	evA2, unsubA2, err := remoteA.Events.SubscribeEvents(ctx, appport.SubscribeRequest{
		SinceSeq:         seqBeforeDisconnect,
		ExpectedDaemonID: "daemon-mc-1",
		Replay:           true,
	})
	if err != nil {
		t.Fatalf("remoteA reconnect subscribe: %v", err)
	}
	defer unsubA2()
	sawTurnEnd := false
	reconnDeadline := time.After(3 * time.Second)
	for !sawTurnEnd {
		select {
		case ev := <-evA2:
			_ = appA.ApplyEvent(ctx, ev)
			if ev.Type == "agent.turn_end" {
				sawTurnEnd = true
			}
		case <-reconnDeadline:
			t.Fatal("reconnected Client A did not replay missed agent.turn_end event")
		}
	}
	// Confirm Client A now sees the completed reply after reconnect.
	snapAfter := appA.AgentSnapshot()
	sawReconnectReply := false
	for _, it := range snapAfter.Items {
		if strings.Contains(it.Text, "reply:wait-gate reconnect-check") {
			sawReconnectReply = true
		}
	}
	if !sawReconnectReply {
		t.Fatalf("expected reconnected Client A to observe completed reply, got %+v", snapAfter.Items)
	}

	// 4. Review stale precondition check matches identically on local AND remote clients!
	revSnap, err := remoteA.Review.ListReviewFiles(ctx, 1)
	if err != nil || len(revSnap.Files) == 0 {
		t.Fatalf("expected reviewed file in remote ReviewSnapshot, got %+v err=%v", revSnap, err)
	}
	revFile := revSnap.Files[0]
	// Mutate file on disk out-of-band after snapshot was taken!
	if err := os.WriteFile(revFile.Path, []byte("mutated-out-of-band\n"), 0644); err != nil {
		t.Fatal(err)
	}
	staleDec := appport.ReviewDecision{
		WorkspaceID:      1,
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

	// 5. Local client, remote client, and direct CLI RPC produce identical workspace & run state!
	wsLocal, err := localClient.Layout.NewWorkspace(ctx, "from-local")
	if err != nil {
		t.Fatalf("local NewWorkspace: %v", err)
	}
	wsRemote, err := remoteA.Layout.NewWorkspace(ctx, "from-remote")
	if err != nil {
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
		t.Fatalf("workspace state diverged: local=%d remote=%d (wsLocal=%d wsRemote=%d)", len(localList.Workspaces), len(remoteList.Workspaces), wsLocal.ID, wsRemote.ID)
	}

	// 6. Graceful shutdown finishes quickly even while slow Client C is still attached and unread!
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

func TestLocalAppClientNilSafetyClearInstanceRotationAndDeletedReview(t *testing.T) {
	ctx := context.Background()

	// 1. Nil manager local client must return CodeUnavailable cleanly without panicking.
	nilClient := server.NewLocalAppClient(nil)
	if _, err := nilClient.Queries.ListWorkspaces(ctx); !appport.IsCode(err, appport.CodeUnavailable) {
		t.Fatalf("expected CodeUnavailable for nil Queries, got %v", err)
	}
	if _, err := nilClient.Layout.NewWorkspace(ctx, "ws"); !appport.IsCode(err, appport.CodeUnavailable) {
		t.Fatalf("expected CodeUnavailable for nil Layout, got %v", err)
	}
	if _, err := nilClient.Agent.AgentSnapshot(ctx, "agent"); !appport.IsCode(err, appport.CodeUnavailable) {
		t.Fatalf("expected CodeUnavailable for nil Agent, got %v", err)
	}
	if _, err := nilClient.Approvals.ResolvePermission(ctx, appport.ApprovalDecision{PermissionID: "p1", Decision: "allow_once"}); !appport.IsCode(err, appport.CodeUnavailable) {
		t.Fatalf("expected CodeUnavailable for nil Approvals, got %v", err)
	}
	if _, err := nilClient.Review.ListReviewFiles(ctx, 1); !appport.IsCode(err, appport.CodeUnavailable) {
		t.Fatalf("expected CodeUnavailable for nil Review, got %v", err)
	}
	if _, err := nilClient.Tasks.ListRuns(ctx); !appport.IsCode(err, appport.CodeUnavailable) {
		t.Fatalf("expected CodeUnavailable for nil Tasks, got %v", err)
	}

	// 2. AgentController.Clear() rotates InstanceID -> stale permission ID returns CodeStalePrecondition;
	//    deleted review file on disk returns CodeStalePrecondition!
	root := t.TempDir()
	backend := &parityMockBackend{}
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:         root,
		Config:       config.Default(),
		AgentBackend: backend,
		SkipTermPTY:  true,
	})
	defer mgr.Close()

	localClient := server.NewLocalAppClient(mgr)
	ag := mgr.ActiveWorkspace().PrimaryAgent()
	oldInstance := ag.InstanceID()
	ag.Clear()
	if ag.InstanceID() == oldInstance {
		t.Fatal("expected AgentController.Clear() to rotate InstanceID")
	}
	if _, err := localClient.Approvals.ResolvePermission(ctx, appport.ApprovalDecision{
		PermissionID: oldInstance + ":perm-1",
		Decision:     "allow_once",
		ClientID:     "stale-client",
	}); !appport.IsCode(err, appport.CodeStalePrecondition) {
		t.Fatalf("expected CodeStalePrecondition for pre-Clear permission ID, got %v", err)
	}

	// Trigger write-review, then delete file from disk -> must fail stale hash check!
	if err := localClient.Agent.SendPrompt(ctx, appport.PromptRequest{
		Target: "agent",
		Prompt: "write-review",
	}); err != nil {
		t.Fatalf("SendPrompt write-review: %v", err)
	}
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := localClient.Agent.AgentSnapshot(ctx, "agent")
		if err == nil && !snap.TurnActive && len(snap.Items) > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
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
