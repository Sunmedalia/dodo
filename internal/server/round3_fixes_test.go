package server

import (
	"context"
	"dodo/internal/core"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
)

func TestBugFixesAmbiguousTabRenamePaneTitleAndMoveTab(t *testing.T) {
	dir := t.TempDir()
	mgr := newTestManager(core.ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Create two terminal tabs: BUG-7 gives them distinct default titles ("Term 2", "Term 3").
	t1, err := mgr.muxNewTab(daemon.MuxNewTabRequest{Kind: "terminal"})
	if err != nil {
		t.Fatal(err)
	}
	t2, err := mgr.muxNewTab(daemon.MuxNewTabRequest{Kind: "terminal"})
	if err != nil {
		t.Fatal(err)
	}
	tabsResp, err := mgr.muxListTabs(daemon.MuxListTabsRequest{})
	if err != nil || len(tabsResp.Tabs) != 3 {
		t.Fatalf("muxListTabs = (%+v, %v)", tabsResp, err)
	}
	if tabsResp.Tabs[1].Title != "Term 2" || tabsResp.Tabs[2].Title != "Term 3" {
		t.Fatalf("expected distinct default terminal tab titles Term 2 / Term 3, got %q / %q", tabsResp.Tabs[1].Title, tabsResp.Tabs[2].Title)
	}

	// BUG-8: default terminal pane TITLE is distinct ("Term w1:t2:p2" / "Term w1:t3:p3") rather than repeating "zsh".
	listResp := mgr.muxList(daemon.MuxListRequest{})
	if len(listResp.Workspaces) == 0 || len(listResp.Workspaces[0].Panes) < 3 {
		t.Fatalf("expected 3 panes in muxList, got %+v", listResp)
	}
	wantTitle1 := "Term " + t1.Pane.Ref
	wantTitle2 := "Term " + t2.Pane.Ref
	if listResp.Workspaces[0].Panes[1].Title != wantTitle1 || listResp.Workspaces[0].Panes[2].Title != wantTitle2 {
		t.Fatalf("expected distinct default terminal pane titles %q / %q, got %q / %q",
			wantTitle1, wantTitle2, listResp.Workspaces[0].Panes[1].Title, listResp.Workspaces[0].Panes[2].Title)
	}

	// Explicit duplicate custom titles still fail loudly as ambiguous.
	if _, err := mgr.muxRenameTab(daemon.MuxRenameRequest{Tab: t1.Tab.Ref, Title: "Dup"}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.muxRenameTab(daemon.MuxRenameRequest{Tab: t2.Tab.Ref, Title: "Dup"}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.muxKillTab(daemon.MuxKillTabRequest{Tab: "Dup"}); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("expected ambiguous tab title error for kill-tab Dup, got %v", err)
	}
	// Specifying exact canonical tab ref succeeds cleanly.
	if _, err := mgr.muxKillTab(daemon.MuxKillTabRequest{Tab: t2.Tab.Ref}); err != nil {
		t.Fatalf("expected kill-tab %s to succeed, got %v", t2.Tab.Ref, err)
	}
	// Empty title resets tab back to auto title ("Term").
	if _, err := mgr.muxRenameTab(daemon.MuxRenameRequest{Tab: t1.Tab.Ref, Title: ""}); err != nil {
		t.Fatal(err)
	}
	tabsAfterReset, _ := mgr.muxListTabs(daemon.MuxListTabsRequest{})
	if len(tabsAfterReset.Tabs) != 2 || tabsAfterReset.Tabs[1].Title != "Term 2" {
		t.Fatalf("expected empty rename-tab to restore auto title 'Term 2', got %+v", tabsAfterReset.Tabs)
	}

	// Pane rename works for terminal panes, and empty title restores auto title.
	p0Ref := mgr.PaneRefByID(mgr.ActiveWorkspace().ActivePane().ID)
	if _, err := mgr.muxRenamePane(daemon.MuxRenameRequest{Target: p0Ref, Title: "Architect"}); err != nil {
		t.Fatalf("expected rename-pane to succeed, got %v", err)
	}
	listAfterRename := mgr.muxList(daemon.MuxListRequest{})
	foundRenamed := false
	for _, p := range listAfterRename.Workspaces[0].Panes {
		if p.Title == "Architect" {
			foundRenamed = true
			break
		}
	}
	if !foundRenamed {
		t.Fatalf("expected renamed pane title 'Architect', got %+v", listAfterRename)
	}
	if _, err := mgr.muxRenamePane(daemon.MuxRenameRequest{Target: p0Ref, Title: ""}); err != nil {
		t.Fatalf("expected empty rename-pane to restore auto title, got %v", err)
	}
	if got := mgr.PaneCustomTitle(mgr.ActiveWorkspace().ActivePane().ID); got != "" {
		t.Fatalf("expected cleared custom title, got %q", got)
	}

	// Req #3: MoveWorkspaceTab reorders tabs cleanly.
	ws := mgr.ActiveWorkspace()
	if !mgr.MoveWorkspaceTab(ws.ID, t1.Tab.ID, 0) {
		t.Fatal("expected MoveWorkspaceTab to move tab to index 0")
	}
	_, tabs := mgr.WorkspaceTabs()
	if len(tabs) < 2 || tabs[0].ID != t1.Tab.ID {
		t.Fatalf("expected tab %d moved to index 0, got %+v", t1.Tab.ID, tabs)
	}
}

func TestInboxRPCReplyAndPaneTagHookDelivery(t *testing.T) {
	dir := t.TempDir()
	mgr := newTestManager(core.ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   dir + "/inbox.jsonl",
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ws := mgr.ActiveWorkspace()
	termPane := ws.ActivePane()
	termRef := mgr.PaneRefByID(termPane.ID)

	m1 := mgr.PostInbox(inbox.Message{
		WorkspaceID: ws.ID,
		From:        "claude",
		To:          "@" + termRef,
		Kind:        "message",
		Title:       "ping term ref",
		Body:        "hello via pane ref",
	})
	if !strings.HasPrefix(m1.DisplayID(), "msg_") || len(m1.DisplayID()) != 16 {
		t.Fatalf("expected generated msg_ id for m1, got %q", m1.DisplayID())
	}

	// External hook UserPromptSubmit on termPane receives direct unread message addressed to @w1:t1:p1!
	raw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Target: termRef,
		Agent:  "claude",
		Event:  "UserPromptSubmit",
	}))
	if err != nil {
		t.Fatal(err)
	}
	var hookResp daemon.MuxHookResponse
	_ = json.Unmarshal(raw, &hookResp)
	if !strings.Contains(hookResp.AdditionalContext, "hello via pane ref") || !strings.Contains(hookResp.AdditionalContext, m1.DisplayID()) {
		t.Fatalf("expected UserPromptSubmit to inject @%s message %s, got %q", termRef, m1.DisplayID(), hookResp.AdditionalContext)
	}
}

func TestBug1WorkspaceTabAndTabPaneIndexTargeting(t *testing.T) {
	mgr := newTestManager(core.ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Tab 1: pane p1, split to add p2.
	p1 := mgr.ActiveWorkspace().ActivePane()
	p2, err := mgr.SplitActive(core.SplitHorizontal, core.PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	// Tab 2: pane p3, split to add p4.
	p3 := mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
	p3Info, err := mgr.Kernel().ResolvePaneTarget(p3.UID)
	if err != nil {
		t.Fatal(err)
	}
	tab2ID := p3Info.TabID
	p4, err := mgr.SplitActive(core.SplitHorizontal, core.PaneFiles)
	if err != nil {
		t.Fatal(err)
	}
	// Switch active pane in tab 2 back to p3 so tab 2 active pane is p3.
	mgr.Layouts().FocusPaneByID(p3.ID)
	// Tab 3: pane p5.
	p5 := mgr.NewWorkspaceTabWithKind(core.PaneDiff)
	p5Info, err := mgr.Kernel().ResolvePaneTarget(p5.UID)
	if err != nil {
		t.Fatal(err)
	}

	cases := map[string]int{
		fmt.Sprintf("w1:t%d", tab2ID):            p3.ID,
		fmt.Sprintf("w1:t%d", p5Info.TabID):      p5.ID,
		fmt.Sprintf("w1:t%d:p%d", tab2ID, p3.ID): p3.ID,
		fmt.Sprintf("w1:t%d:p%d", tab2ID, p4.ID): p4.ID,
		fmt.Sprintf("w1:t%d.files", tab2ID):      p4.ID,
		fmt.Sprintf("w1:p%d", p2.ID):             p2.ID,
		p1.UID:                                   p1.ID,
		p4.UID:                                   p4.ID,
		p3Info.TabUID:                            p3.ID,
	}
	for spec, wantID := range cases {
		got, err := mgr.Kernel().ResolvePaneTarget(spec)
		if err != nil || got.PaneID != wantID {
			t.Fatalf("ResolvePaneTarget(%q) = (pane=%+v, err=%v), want p%d", spec, got, err, wantID)
		}
	}
	// Out-of-range tab ref and legacy bare/at/percent/tag targets must fail loudly.
	for _, bad := range []string{"w1:t99", "1:2", "1:@2", "@2", "%2", "1a", "2b", "1:2.2"} {
		if got, err := mgr.Kernel().ResolvePaneTarget(bad); err == nil {
			t.Fatalf("expected error for invalid/legacy target %q, got pane=%+v", bad, got)
		}
	}
}

func TestDefaultSessionRestoreAndClearSessionSnapshot(t *testing.T) {
	if got := config.Default().SessionRestore; got != "prompt" {
		t.Fatalf("expected default SessionRestore=\"prompt\" so reopening after daemon stop starts fresh, got %q", got)
	}
	dir := t.TempDir()
	mgr := newTestManager(core.ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Rename an agent pane, save snapshot, verify snapshot exists with pane title, then ClearSessionSnapshot removes it.
	p := mgr.ActiveWorkspace().ActivePane()
	if !mgr.RenamePane(p.ID, "My Custom Agent") {
		t.Fatal("RenamePane failed")
	}
	snapPath, _, err := mgr.SaveWorkbenchSnapshot("", nil)
	if err != nil {
		t.Fatalf("SaveWorkbenchSnapshot: %v", err)
	}
	snap, err := core.LoadWorkbenchSnapshot(snapPath)
	if err != nil || len(snap.Workspaces) == 0 {
		t.Fatalf("LoadWorkbenchSnapshot: snap=%+v err=%v", snap, err)
	}
	if gotTitle := snap.Workspaces[0].Tabs[0].Layout.Title; gotTitle != "My Custom Agent" {
		t.Fatalf("expected persisted custom pane title 'My Custom Agent', got %q", gotTitle)
	}
	if err := mgr.ClearSessionSnapshot(); err != nil {
		t.Fatalf("ClearSessionSnapshot: %v", err)
	}
	if _, err := core.LoadWorkbenchSnapshot(snapPath); err == nil {
		t.Fatalf("expected error loading removed snapshot after ClearSessionSnapshot")
	}
}

func TestPRReviewPass1CoreHardening(t *testing.T) {
	mgr := newTestManager(core.ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// 1. Canonical PaneRef uses ws.ID (not slice index) even after closing an earlier workspace.
	ws2, _ := mgr.CreateSharedWorkspace("ws2", core.PaneTerminal)
	ws3, _ := mgr.CreateSharedWorkspace("ws3", core.PaneTerminal)
	if err := mgr.CloseWorkspace(ws2.ID); err != nil {
		t.Fatalf("CloseWorkspace(ws2): %v", err)
	}
	p3 := ws3.ActivePane()
	ref3 := mgr.PaneRefByID(p3.ID)
	p3Info, err := mgr.Kernel().ResolvePaneTarget(p3.UID)
	if err != nil {
		t.Fatal(err)
	}
	wantRef := fmt.Sprintf("w%d:t%d:p%d", ws3.ID, p3Info.TabID, p3.ID)
	if ref3 != wantRef {
		t.Fatalf("expected PaneRef=%q (using ws.ID), got %q", wantRef, ref3)
	}
	resolved, rerr := mgr.Kernel().ResolvePaneTarget(ref3)
	if rerr != nil || resolved.PaneID != p3.ID {
		t.Fatalf("ResolvePaneTarget(%q) = (%+v, %v), want pane p%d", ref3, resolved, rerr, p3.ID)
	}

	// 2. Dotted custom pane titles (e.g. README.md) resolve via wN:README.md.
	if !mgr.RenamePane(p3.ID, "README.md") {
		t.Fatal("RenamePane README.md failed")
	}
	dottedPane, derr := mgr.Kernel().ResolvePaneTarget(fmt.Sprintf("%s:README.md", ws3.ScopeRef()))
	if derr != nil || dottedPane.PaneID != p3.ID {
		t.Fatalf("expected dotted pane title to resolve to p%d, got (%+v, %v)", p3.ID, dottedPane, derr)
	}

	// 3. Clearing terminal custom title restores non-empty shell fallback across sub-tabs.
	if !mgr.RenamePane(p3.ID, "") {
		t.Fatal("RenamePane clear failed")
	}
	tabTitle, tabCustom := p3.ActiveTerminal().TitleSnapshot()
	if tabCustom || strings.TrimSpace(tabTitle) == "" {
		t.Fatalf("expected non-empty fallback shell title with CustomTitle=false, got (%q, %v)", tabTitle, tabCustom)
	}
}
