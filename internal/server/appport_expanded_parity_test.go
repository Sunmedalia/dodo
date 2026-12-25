package server_test

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/agent"
	"dodo/internal/appport"
	"dodo/internal/client"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/server"
)

type focusCaptureBackend struct {
	mu             sync.Mutex
	lastFocusPaths []string
}

func (b *focusCaptureBackend) ID() string { return "focus-mock" }
func (b *focusCaptureBackend) Capabilities() core.AgentBackendCapabilities {
	return core.AgentBackendCapabilities{
		Name:                    "focus-mock",
		Kind:                    "mock",
		SupportsResume:          true,
		SupportsApproval:        true,
		SupportsCompact:         true,
		SupportsRewind:          true,
		SupportsStreamingEvents: true,
	}
}
func (b *focusCaptureBackend) SessionExists(string, string) (bool, error) { return true, nil }
func (b *focusCaptureBackend) OpenSession(_ context.Context, req core.AgentSessionRequest) (core.AgentSession, error) {
	return &focusCaptureSession{b: b, root: req.WorkspaceRoot, mode: req.Mode, cb: req.Callbacks}, nil
}

type focusCaptureSession struct {
	b    *focusCaptureBackend
	root string
	mode string
	cb   core.AgentSessionCallbacks
}

func (s *focusCaptureSession) SessionID() string                              { return "sess-exp-1" }
func (s *focusCaptureSession) Mode() string                                   { return s.mode }
func (s *focusCaptureSession) SetMode(m string) error                         { s.mode = m; return nil }
func (s *focusCaptureSession) Cancel()                                        {}
func (s *focusCaptureSession) Close()                                         {}
func (s *focusCaptureSession) Rewind(context.Context, string) (string, error) { return "rewound", nil }
func (s *focusCaptureSession) Compact(context.Context, string) (string, error) {
	return "compacted", nil
}
func (s *focusCaptureSession) Capabilities() core.AgentBackendCapabilities { return s.b.Capabilities() }
func (s *focusCaptureSession) Send(_ context.Context, prompt string, focusPaths []string) error {
	s.b.mu.Lock()
	s.b.lastFocusPaths = append([]string(nil), focusPaths...)
	s.b.mu.Unlock()
	if strings.Contains(prompt, "write-multi-hunk") {
		abs := filepath.Join(s.root, "multi.txt")
		var oldLines, newLines []string
		for i := 1; i <= 30; i++ {
			line := fmt.Sprintf("line %02d", i)
			oldLines = append(oldLines, line)
			switch i {
			case 3:
				newLines = append(newLines, "line 03 UPDATED")
			case 25:
				newLines = append(newLines, "line 25 UPDATED")
			default:
				newLines = append(newLines, line)
			}
		}
		oldText := strings.Join(oldLines, "\n") + "\n"
		newText := strings.Join(newLines, "\n") + "\n"
		_ = os.WriteFile(abs, []byte(newText), 0o644)
		if s.cb.OnWrite != nil {
			s.cb.OnWrite(agent.WriteOutcome{
				AbsPath:   abs,
				OldText:   oldText,
				OldExists: true,
				NewText:   newText,
				Added:     2,
				Removed:   2,
			}, "dodo")
		}
	} else if strings.Contains(prompt, "write-crlf-bom") {
		abs := filepath.Join(s.root, "crlf_bom.txt")
		disk := append([]byte{0xEF, 0xBB, 0xBF}, []byte("alpha\r\nbeta NEW\r\ngamma\r\n")...)
		_ = os.WriteFile(abs, disk, 0o644)
		if s.cb.OnWrite != nil {
			s.cb.OnWrite(agent.WriteOutcome{
				AbsPath:   abs,
				OldText:   "alpha\nbeta OLD\ngamma\n",
				OldExists: true,
				NewText:   "alpha\nbeta NEW\ngamma\n",
				Added:     1,
				Removed:   1,
			}, "dodo")
		}
	}
	s.cb.OnEvent(core.AgentBackendEvent{Kind: "text_delta", Text: "ok:" + prompt})
	return nil
}

func TestAppPortExpandedLocalVsRemoteParity(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	sock, meta := testParityEndpoint(t, cfgPath, "daemon-exp-1")

	backend := &focusCaptureBackend{}
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:         root,
		Config:       config.Default(),
		AgentBackend: backend,
		DaemonID:     "daemon-exp-1",
		DaemonSock:   sock,
		SkipTermPTY:  true,
	})
	defer mgr.Close()

	srv, err := daemon.NewServer("daemon-exp-1", sock, meta, "", "test", root)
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
	defer func() {
		cancelHost()
		<-hostDone
	}()

	local := server.NewLocalAppClient(mgr)
	remote := client.NewRPCClient(sock, client.Options{ClientID: "parity-remote"})

	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if _, err := remote.Queries.ListWorkspaces(ctx); err == nil {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}

	// 1. Layout/BSP/Tabs parity: split pane, create tab, verify both clients see identical BSP trees & versions.
	p2, err := remote.Layout.SplitPane(ctx, appport.SplitRequest{Target: "agent", Direction: "right", Kind: "terminal", Title: "shell"})
	if err != nil || p2.PaneID == 0 {
		t.Fatalf("remote SplitPane: %+v err=%v", p2, err)
	}
	if _, err := remote.Layout.ZoomPane(ctx, p2.UID, "toggle"); err != nil {
		t.Fatalf("remote ZoomPane: %v", err)
	}
	if _, err := remote.Layout.ZoomPane(ctx, p2.UID, "off"); err != nil {
		t.Fatalf("remote ZoomPane off: %v", err)
	}
	tabRes, err := remote.Layout.NewTab(ctx, appport.NewTabRequest{Kind: "terminal", Title: "logs"})
	if err != nil || tabRes.Tab.ID == 0 {
		t.Fatalf("remote NewTab: %+v err=%v", tabRes, err)
	}
	if _, err := remote.Layout.SwitchTab(ctx, "", "t1"); err != nil {
		t.Fatalf("remote SwitchTab: %v", err)
	}
	locSnap, err := local.Queries.ListWorkspaces(ctx)
	if err != nil {
		t.Fatalf("local ListWorkspaces: %v", err)
	}
	remSnap, err := remote.Queries.ListWorkspaces(ctx)
	if err != nil {
		t.Fatalf("remote ListWorkspaces: %v", err)
	}
	if locSnap.Version != remSnap.Version || len(locSnap.Workspaces) != len(remSnap.Workspaces) {
		t.Fatalf("snapshot mismatch: local ver=%d ws=%d remote ver=%d ws=%d", locSnap.Version, len(locSnap.Workspaces), remSnap.Version, len(remSnap.Workspaces))
	}
	if len(remSnap.Workspaces[0].Tabs) < 2 || remSnap.Workspaces[0].Tabs[0].Layout == nil || remSnap.Workspaces[0].Tabs[0].Layout.Axis != "horizontal" {
		t.Fatalf("expected live BSP tree on tab 0, got %+v", remSnap.Workspaces[0].Tabs)
	}

	// 2. FocusPaths propagation + AgentCapabilities + Compact parity.
	if err := remote.Agent.SendPrompt(ctx, appport.PromptRequest{
		Target:     "agent",
		Prompt:     "write-multi-hunk",
		FocusPaths: []string{"multi.txt", "README.md"},
	}); err != nil {
		t.Fatalf("remote SendPrompt: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := remote.Agent.AgentSnapshot(ctx, "agent")
		if err == nil && !snap.TurnActive && len(snap.Items) > 0 {
			break
		}
		time.Sleep(15 * time.Millisecond)
	}
	backend.mu.Lock()
	gotFocus := append([]string(nil), backend.lastFocusPaths...)
	backend.mu.Unlock()
	if len(gotFocus) != 2 || gotFocus[0] != "multi.txt" || gotFocus[1] != "README.md" {
		t.Fatalf("expected FocusPaths propagated over RPC, got %v", gotFocus)
	}
	locCaps, err := local.Agent.AgentCapabilities(ctx, "agent")
	if err != nil {
		t.Fatalf("local AgentCapabilities: %v", err)
	}
	remCaps, err := remote.Agent.AgentCapabilities(ctx, "agent")
	if err != nil {
		t.Fatalf("remote AgentCapabilities: %v", err)
	}
	if locCaps != remCaps || !remCaps.SupportsCompact {
		t.Fatalf("capabilities parity mismatch: local=%+v remote=%+v", locCaps, remCaps)
	}

	// 3. Structured Review Hunks + Context Expansion + Per-Hunk Accept / Undo / Reject parity.
	revLoc, err := local.Review.ListReviewFiles(ctx, 1)
	if err != nil {
		t.Fatalf("local ListReviewFiles: %v", err)
	}
	revRem, err := remote.Review.ListReviewFiles(ctx, 1)
	if err != nil {
		t.Fatalf("remote ListReviewFiles: %v", err)
	}
	if len(revRem.Files) != 1 || len(revRem.Files[0].Hunks) != 2 || len(revLoc.Files[0].Hunks) != 2 {
		t.Fatalf("expected 1 file with 2 hunks on both local and remote, local=%+v remote=%+v", revLoc.Files, revRem.Files)
	}
	rf := revRem.Files[0]
	if rf.Hunks[1].ContextAbove == 0 {
		t.Fatalf("expected expandable context above hunk 1, got %+v", rf.Hunks[1])
	}
	ctxExp, err := remote.Review.ExpandReviewContext(ctx, appport.ReviewContextRequest{
		WorkspaceID: 1,
		Path:        rf.Path,
		HunkIndex:   1,
		Direction:   "up",
		Lines:       5,
	})
	if err != nil || len(ctxExp.Above) != 5 {
		t.Fatalf("ExpandReviewContext up 5: %+v err=%v", ctxExp, err)
	}
	// Accept hunk 0 via remote, verify 1 hunk remains + CanUndo=true, then undo_accept, verify 2 hunks restored!
	decRes, err := remote.Review.DecideReviewHunk(ctx, appport.ReviewHunkDecision{
		WorkspaceID:      1,
		Path:             rf.Path,
		HunkIndex:        0,
		Action:           "accept_hunk",
		ExpectedRevision: rf.Revision,
		ExpectedHash:     rf.ContentHash,
	})
	if err != nil || !decRes.Applied {
		t.Fatalf("accept_hunk 0: %+v err=%v", decRes, err)
	}
	revAfterAccept, err := remote.Review.ListReviewFiles(ctx, 1)
	if err != nil || len(revAfterAccept.Files) != 1 || len(revAfterAccept.Files[0].Hunks) != 1 || !revAfterAccept.Files[0].CanUndo {
		t.Fatalf("expected 1 remaining hunk and CanUndo=true after accept_hunk, got %+v err=%v", revAfterAccept, err)
	}
	rf2 := revAfterAccept.Files[0]
	if _, err := remote.Review.DecideReviewHunk(ctx, appport.ReviewHunkDecision{
		WorkspaceID:      1,
		Path:             rf2.Path,
		Action:           "undo_accept",
		ExpectedRevision: rf2.Revision,
		ExpectedHash:     rf2.ContentHash,
	}); err != nil {
		t.Fatalf("undo_accept: %v", err)
	}
	revAfterUndo, err := remote.Review.ListReviewFiles(ctx, 1)
	if err != nil || len(revAfterUndo.Files) != 1 || len(revAfterUndo.Files[0].Hunks) != 2 {
		t.Fatalf("expected 2 hunks restored after undo_accept, got %+v err=%v", revAfterUndo, err)
	}
	// Stale revision must fail with CodeStalePrecondition!
	if _, err := remote.Review.DecideReviewHunk(ctx, appport.ReviewHunkDecision{
		WorkspaceID:      1,
		Path:             rf.Path,
		HunkIndex:        0,
		Action:           "reject_hunk",
		ExpectedRevision: rf.Revision, // stale!
		ExpectedHash:     rf.ContentHash,
	}); !appport.IsCode(err, appport.CodeStalePrecondition) {
		t.Fatalf("expected CodeStalePrecondition on stale hunk reject, got %v", err)
	}

	// 4. Tasks create + list + events parity.
	runID, err := remote.Tasks.CreateRun(ctx, "Parity Run")
	if err != nil || runID == "" {
		t.Fatalf("CreateRun: %q err=%v", runID, err)
	}
	taskRes, err := remote.Tasks.CreateTask(ctx, appport.CreateTaskRequest{
		RunID: runID,
		Title: "Task Alpha",
		Spec:  "Implement feature",
		Agent: "dodo",
	})
	if err != nil || taskRes.TaskID == "" {
		t.Fatalf("CreateTask: %+v err=%v", taskRes, err)
	}
	runsLoc, err := local.Tasks.ListRuns(ctx)
	if err != nil {
		t.Fatalf("local ListRuns: %v", err)
	}
	runsRem, err := remote.Tasks.ListRuns(ctx)
	if err != nil {
		t.Fatalf("remote ListRuns: %v", err)
	}
	if len(runsLoc) != len(runsRem) || len(runsRem) == 0 || len(runsRem[0].Tasks) != 1 || runsRem[0].Tasks[0].Spec != "Implement feature" {
		t.Fatalf("runs parity mismatch: local=%+v remote=%+v", runsLoc, runsRem)
	}
	evs, err := remote.Tasks.RunEvents(ctx, runID, 0)
	if err != nil || len(evs) == 0 {
		t.Fatalf("RunEvents: %+v err=%v", evs, err)
	}

	// 5. Diagnostics & Restore parity.
	diagLoc, err := local.Diagnostics.Diagnostics(ctx)
	if err != nil {
		t.Fatalf("local Diagnostics: %v", err)
	}
	diagRem, err := remote.Diagnostics.Diagnostics(ctx)
	if err != nil {
		t.Fatalf("remote Diagnostics: %v", err)
	}
	if diagLoc.DaemonID != diagRem.DaemonID {
		t.Fatalf("diagnostics daemonId mismatch: %q vs %q", diagLoc.DaemonID, diagRem.DaemonID)
	}
	if _, err := remote.Restore.RestoreReport(ctx); err != nil {
		t.Fatalf("remote RestoreReport: %v", err)
	}

	// 6. Task RunEvents isolation across multiple runs + StartWorker on existing task.
	runID2, err := remote.Tasks.CreateRun(ctx, "Second Isolated Run")
	if err != nil || runID2 == "" {
		t.Fatalf("CreateRun 2: %q err=%v", runID2, err)
	}
	evsRun1, err := remote.Tasks.RunEvents(ctx, runID, 0)
	if err != nil || len(evsRun1) == 0 {
		t.Fatalf("RunEvents run1: %+v err=%v", evsRun1, err)
	}
	for _, ev := range evsRun1 {
		if ev.RunID != runID {
			t.Fatalf("RunEvents(%s) leaked event from another run: %+v", runID, ev)
		}
	}
	evsRun2, err := remote.Tasks.RunEvents(ctx, runID2, 0)
	if err != nil || len(evsRun2) == 0 {
		t.Fatalf("RunEvents run2: %+v err=%v", evsRun2, err)
	}
	for _, ev := range evsRun2 {
		if ev.RunID != runID2 {
			t.Fatalf("RunEvents(%s) leaked event from another run: %+v", runID2, ev)
		}
	}

	// 7. ExpandReviewContext with extreme Offset must not overflow or panic.
	if _, err := remote.Review.ExpandReviewContext(ctx, appport.ReviewContextRequest{
		WorkspaceID: 1,
		Path:        rf.Path,
		HunkIndex:   0,
		Direction:   "down",
		Lines:       10,
		Offset:      math.MaxInt,
	}); err != nil {
		t.Fatalf("ExpandReviewContext with MaxInt offset failed: %v", err)
	}

	// 8. ResizeTerminal must reject out-of-range dimensions cleanly.
	if err := remote.Terminal.ResizeTerminal(ctx, p2.UID, 99999, 24); err == nil {
		t.Fatal("expected ResizeTerminal with cols=99999 to fail")
	}

	// 9. CRLF + UTF-8 BOM file on disk must NOT trigger false CodeStalePrecondition on accept_hunk.
	if err := remote.Agent.SendPrompt(ctx, appport.PromptRequest{
		Target: "agent",
		Prompt: "write-crlf-bom",
	}); err != nil {
		t.Fatalf("remote SendPrompt crlf-bom: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		snap, err := remote.Agent.AgentSnapshot(ctx, "agent")
		if err == nil && !snap.TurnActive {
			if revCheck, rErr := remote.Review.ListReviewFiles(ctx, 1); rErr == nil {
				found := false
				for _, f := range revCheck.Files {
					if f.RelPath == "crlf_bom.txt" {
						found = true
						break
					}
				}
				if found {
					break
				}
			}
		}
		time.Sleep(15 * time.Millisecond)
	}
	revCRLF, err := remote.Review.ListReviewFiles(ctx, 1)
	if err != nil {
		t.Fatalf("ListReviewFiles CRLF: %v", err)
	}
	var crlfSummary *appport.ReviewFileSummary
	for i := range revCRLF.Files {
		if revCRLF.Files[i].RelPath == "crlf_bom.txt" {
			crlfSummary = &revCRLF.Files[i]
			break
		}
	}
	if crlfSummary == nil {
		t.Fatalf("expected crlf_bom.txt in review files, got %+v", revCRLF.Files)
	}
	if res, err := remote.Review.DecideReviewHunk(ctx, appport.ReviewHunkDecision{
		WorkspaceID:      1,
		Path:             crlfSummary.Path,
		HunkIndex:        0,
		Action:           "accept_hunk",
		ExpectedRevision: crlfSummary.Revision,
		ExpectedHash:     crlfSummary.ContentHash,
	}); err != nil || !res.Applied {
		t.Fatalf("expected CRLF+BOM accept_hunk to succeed without false stale error, got res=%+v err=%v", res, err)
	}
}
