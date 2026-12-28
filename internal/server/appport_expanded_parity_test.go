package server_test

import (
	"context"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/client"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/server"
)

func TestAppPortExpandedLocalVsRemoteParity(t *testing.T) {
	ctx := context.Background()
	root := t.TempDir()
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	sock, meta := testParityEndpoint(t, cfgPath, "daemon-exp-1")

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        root,
		Config:      config.Default(),
		DaemonID:    "daemon-exp-1",
		DaemonSock:  sock,
		SkipTermPTY: true,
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
	p2, err := remote.Layout.SplitPane(ctx, appport.SplitRequest{Target: ".", Direction: "right", Kind: "terminal", Title: "shell"})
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

	// 2. Structured Review Hunks + Context Expansion + Per-Hunk Accept / Undo / Reject parity.
	absMulti := filepath.Join(root, "multi.txt")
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
	if err := os.WriteFile(absMulti, []byte(newText), 0o644); err != nil {
		t.Fatal(err)
	}
	mgr.ActiveWorkspace().Review.RecordAgentWrite(absMulti, oldText, true, newText, "codex")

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
	if _, err := remote.Review.DecideReviewHunk(ctx, appport.ReviewHunkDecision{
		WorkspaceID:      1,
		Path:             rf.Path,
		HunkIndex:        0,
		Action:           "reject_hunk",
		ExpectedRevision: rf.Revision,
		ExpectedHash:     rf.ContentHash,
	}); !appport.IsCode(err, appport.CodeStalePrecondition) {
		t.Fatalf("expected CodeStalePrecondition on stale hunk reject, got %v", err)
	}

	// 3. Tasks create + list + events parity.
	runID, err := remote.Tasks.CreateRun(ctx, "Parity Run")
	if err != nil || runID == "" {
		t.Fatalf("CreateRun: %q err=%v", runID, err)
	}
	taskRes, err := remote.Tasks.CreateTask(ctx, appport.CreateTaskRequest{
		RunID: runID,
		Title: "Task Alpha",
		Spec:  "Implement feature",
		Agent: "codex",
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

	// 4. Diagnostics & Restore parity.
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

	// 5. Task RunEvents isolation across multiple runs.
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

	// 6. ExpandReviewContext with extreme Offset must not overflow or panic.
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

	// 7. ResizeTerminal must reject out-of-range dimensions cleanly.
	if err := remote.Terminal.ResizeTerminal(ctx, p2.UID, 99999, 24); err == nil {
		t.Fatal("expected ResizeTerminal with cols=99999 to fail")
	}

	// 8. CRLF + UTF-8 BOM file on disk must NOT trigger false CodeStalePrecondition on accept_hunk.
	absCRLF := filepath.Join(root, "crlf_bom.txt")
	disk := append([]byte{0xEF, 0xBB, 0xBF}, []byte("alpha\r\nbeta NEW\r\ngamma\r\n")...)
	if err := os.WriteFile(absCRLF, disk, 0o644); err != nil {
		t.Fatal(err)
	}
	mgr.ActiveWorkspace().Review.RecordAgentWrite(absCRLF, "alpha\nbeta OLD\ngamma\n", true, "alpha\nbeta NEW\ngamma\n", "codex")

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
