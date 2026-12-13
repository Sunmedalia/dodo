package core

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"testing"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
)

func TestBugFixesAmbiguousTabRenamePaneTitleAndMoveTab(t *testing.T) {
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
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

	// BUG-8: default terminal pane TITLE is distinct ("Term 2a" / "Term 3a") rather than repeating "zsh".
	listResp := mgr.muxList(daemon.MuxListRequest{})
	if len(listResp.Workspaces) == 0 || len(listResp.Workspaces[0].Panes) < 3 {
		t.Fatalf("expected 3 panes in muxList, got %+v", listResp)
	}
	if listResp.Workspaces[0].Panes[1].Title != "Term 2a" || listResp.Workspaces[0].Panes[2].Title != "Term 3a" {
		t.Fatalf("expected distinct default terminal pane titles Term 2a / Term 3a, got %q / %q",
			listResp.Workspaces[0].Panes[1].Title, listResp.Workspaces[0].Panes[2].Title)
	}

	// Explicit duplicate custom titles still fail loudly as ambiguous.
	if _, err := mgr.muxRenameTab(daemon.MuxRenameRequest{Tab: "2", Title: "Dup"}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.muxRenameTab(daemon.MuxRenameRequest{Tab: "3", Title: "Dup"}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.muxKillTab(daemon.MuxKillTabRequest{Tab: "Dup"}); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("expected ambiguous tab title error for kill-tab Dup, got %v", err)
	}
	// Specifying exact @id succeeds cleanly.
	if _, err := mgr.muxKillTab(daemon.MuxKillTabRequest{Tab: fmt.Sprintf("@%d", t2.Tab.ID)}); err != nil {
		t.Fatalf("expected kill-tab @%d to succeed, got %v", t2.Tab.ID, err)
	}
	// Empty title resets tab back to auto title ("Term").
	if _, err := mgr.muxRenameTab(daemon.MuxRenameRequest{Tab: "2", Title: ""}); err != nil {
		t.Fatal(err)
	}
	tabsAfterReset, _ := mgr.muxListTabs(daemon.MuxListTabsRequest{})
	if len(tabsAfterReset.Tabs) != 2 || tabsAfterReset.Tabs[1].Title != "Term" {
		t.Fatalf("expected empty rename-tab to restore auto title 'Term', got %+v", tabsAfterReset.Tabs)
	}

	// Pane rename works for ANY pane kind (including agent panes), and empty title restores auto title.
	if _, err := mgr.muxRenamePane(daemon.MuxRenameRequest{Target: "agent", Title: "Architect"}); err != nil {
		t.Fatalf("expected rename-pane on agent pane to succeed, got %v", err)
	}
	listAfterRename := mgr.muxList(daemon.MuxListRequest{})
	if len(listAfterRename.Workspaces) == 0 || listAfterRename.Workspaces[0].Panes[0].Title != "Architect" {
		t.Fatalf("expected renamed agent pane title 'Architect', got %+v", listAfterRename)
	}
	if _, err := mgr.muxRenamePane(daemon.MuxRenameRequest{Target: "agent", Title: ""}); err != nil {
		t.Fatalf("expected empty rename-pane to restore auto title, got %v", err)
	}
	if got := mgr.PaneCustomTitle(mgr.ActiveWorkspace().ActivePane().ID); got != "" {
		t.Fatalf("expected cleared custom title, got %q", got)
	}

	// BUG-13: looksLikeHostCWDTitle identifies boilerplate user@host:cwd titles.
	if !looksLikeHostCWDTitle("alice@macbook:/Volumes/l/dodo", "/Volumes/l/dodo") {
		t.Fatal("expected user@host:/path to be recognized as boilerplate host+cwd title")
	}
	if looksLikeHostCWDTitle("vitest --watch", "/Volumes/l/dodo") {
		t.Fatal("expected custom command title not to be flagged as host+cwd")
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

func TestInboxAgentToolReplyAndPaneTagHookDelivery(t *testing.T) {
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   dir + "/inbox.jsonl",
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ws := mgr.ActiveWorkspace()
	agentPane := ws.ActivePane()
	termPane := mgr.FocusKind(PaneTerminal)
	termTag := mgr.PaneTagShort(termPane.ID)
	agentTag := mgr.PaneTagShort(agentPane.ID)

	// Send message addressed directly to the agent's pane tag (@1a).
	m1 := mgr.PostInbox(inbox.Message{
		WorkspaceID: ws.ID,
		From:        "claude",
		To:          "@" + agentTag,
		Kind:        "message",
		Title:       "ping agent tag",
		Body:        "hello via pane tag",
	})

	// Agent's built-in Inbox tool sees messages addressed to its pane tag!
	listOut, err := mgr.handleAgentInboxTool(context.Background(), ws.ID, agentPane.ID, "dodo", tools.InboxRequest{
		Action: "list",
	})
	if err != nil || !strings.Contains(listOut, "ping agent tag") {
		t.Fatalf("expected agent Inbox tool to read message addressed to @%s, got out=%q err=%v", agentTag, listOut, err)
	}

	// Agent replies using ReplyToRef (generated msg_ ID) and targets terminal pane tag (@1b).
	if !strings.HasPrefix(m1.DisplayID(), "msg_") || len(m1.DisplayID()) != 16 {
		t.Fatalf("expected generated msg_ id for m1, got %q", m1.DisplayID())
	}
	sendOut, err := mgr.handleAgentInboxTool(context.Background(), ws.ID, agentPane.ID, "dodo", tools.InboxRequest{
		Action:     "send",
		To:         "@" + termTag,
		ReplyToRef: m1.DisplayID(),
		Message:    "ack from dodo",
	})
	m2, ok := mgr.GetInbox(2)
	if !ok || m2.ReplyTo != m1.ID || m2.ReplyDisplayID() != m1.DisplayID() {
		t.Fatalf("expected reply message to preserve ReplyTo=%d (%s), got (%+v, %v)", m1.ID, m1.DisplayID(), m2, ok)
	}
	if err != nil || !strings.Contains(sendOut, m2.DisplayID()) {
		t.Fatalf("expected %s reply posted, got out=%q err=%v", m2.DisplayID(), sendOut, err)
	}

	// External hook UserPromptSubmit on termPane receives direct unread message addressed to @1b!
	raw, err := mgr.HandleControlRPC(context.Background(), daemon.ActionMuxHook, mustMarshal(t, daemon.MuxHookRequest{
		Target: fmt.Sprintf("%%%d", termPane.ID),
		Agent:  "claude",
		Event:  "UserPromptSubmit",
	}))
	if err != nil {
		t.Fatal(err)
	}
	var hookResp daemon.MuxHookResponse
	_ = json.Unmarshal(raw, &hookResp)
	if !strings.Contains(hookResp.AdditionalContext, "ack from dodo") || !strings.Contains(hookResp.AdditionalContext, m2.DisplayID()) {
		t.Fatalf("expected UserPromptSubmit to inject @%s message %s, got %q", termTag, m2.DisplayID(), hookResp.AdditionalContext)
	}
}

func TestListRewindPointsAndConversationRewindRebuildsTranscript(t *testing.T) {
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	ag := mgr.ActiveWorkspace().PrimaryAgent()
	initRes, err := ag.initNativeRunner()
	if err != nil {
		t.Fatalf("initNativeRunner: %v", err)
	}
	if !ag.installNativeRunner(context.Background(), initRes, nil) {
		t.Fatal("installNativeRunner failed")
	}
	ag.mu.Lock()
	nr, _ := ag.runner.(*nativeRunner)
	ag.mu.Unlock()
	if nr == nil || nr.sess == nil || nr.sess.Store() == nil {
		t.Fatal("expected native session store")
	}

	store := nr.sess.Store()
	u1 := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: "first question"}}}
	a1 := llm.Message{Role: llm.RoleAssistant, Parts: []llm.ContentPart{{Type: "text", Text: "first answer"}}}
	u2 := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: "second question"}}}
	a2 := llm.Message{Role: llm.RoleAssistant, Parts: []llm.ContentPart{{Type: "text", Text: "second answer"}}}
	if _, err := store.Append(harness.SessionNode{Kind: harness.NodeMessage, Message: &u1}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Append(harness.SessionNode{Kind: harness.NodeMessage, Message: &a1}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Append(harness.SessionNode{Kind: harness.NodeMessage, Message: &u2}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.Append(harness.SessionNode{Kind: harness.NodeMessage, Message: &a2}); err != nil {
		t.Fatal(err)
	}

	pts := ag.ListRewindPoints()
	if len(pts) != 2 {
		t.Fatalf("expected 2 rewind points, got %+v", pts)
	}
	if pts[0].Prompt != "second question" || pts[1].Prompt != "first question" {
		t.Fatalf("expected newest-first prompts, got %+v", pts)
	}

	// Rewind to before "second question" -> transcript keeps only first turn!
	if _, err := ag.RewindToPoint(context.Background(), pts[0], false); err != nil {
		t.Fatalf("RewindToPoint: %v", err)
	}
	snap := ag.Snapshot()
	foundFirst := false
	foundSecond := false
	for _, it := range snap.Items {
		if strings.Contains(it.Text, "first question") {
			foundFirst = true
		}
		if strings.Contains(it.Text, "second question") {
			foundSecond = true
		}
	}
	if !foundFirst || foundSecond {
		t.Fatalf("expected transcript rebuilt to first turn only, got items=%+v", snap.Items)
	}
}

func TestBug1WorkspaceTabAndTabPaneIndexTargeting(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Tab 1: pane p1 (%1), split to add p2 (%2).
	p1 := mgr.ActiveWorkspace().ActivePane()
	p2, err := mgr.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	// Tab 2 (@tab2ID): pane p3 (%3), split to add p4 (%4).
	p3 := mgr.NewWorkspaceTabWithKind(PaneTerminal)
	tab2ID := p3.tab.ID
	p4, err := mgr.SplitActive(SplitHorizontal, PaneFiles)
	if err != nil {
		t.Fatal(err)
	}
	// Switch active pane in tab 2 back to p3 so tab 2 active pane is p3.
	mgr.FocusPaneByID(p3.ID)
	// Tab 3: pane p5 (%5).
	p5 := mgr.NewWorkspaceTabWithKind(PaneDiff)

	mgr.mu.RLock()
	defer mgr.mu.RUnlock()

	cases := map[string]int{
		"1:2":                          p3.ID, // ws1 tab 2 active pane (NOT pane %2!)
		"1:3":                          p5.ID, // ws1 tab 3 active pane
		fmt.Sprintf("1:@%d", tab2ID):   p3.ID,
		fmt.Sprintf("@%d", tab2ID):     p3.ID,
		fmt.Sprintf("1:2.%%%d", p3.ID): p3.ID,
		"1:2.2":                        p4.ID, // 2nd pane of tab 2 (NOT pane %2!)
		"1:1.2":                        p2.ID, // 2nd pane of tab 1
		fmt.Sprintf("1:%%%d", p2.ID):   p2.ID,
		"1a":                           p1.ID,
		"1b":                           p2.ID,
		"2a":                           p3.ID,
		"2b":                           p4.ID,
	}
	for spec, wantID := range cases {
		_, got, err := mgr.resolveTargetLocked(spec)
		if err != nil || got == nil || got.ID != wantID {
			t.Fatalf("resolveTargetLocked(%q) = (pane=%v, err=%v), want %%%d", spec, got, err, wantID)
		}
	}
	// Out-of-range bare tab number must fail loudly rather than hitting a pane ID.
	if _, got, err := mgr.resolveTargetLocked("1:99"); err == nil {
		t.Fatalf("expected error for out-of-range tab 1:99, got pane=%v", got)
	}
}

func TestDefaultSessionRestoreAndClearSessionSnapshot(t *testing.T) {
	if got := config.Default().SessionRestore; got != "prompt" {
		t.Fatalf("expected default SessionRestore=\"prompt\" so reopening after daemon stop starts fresh, got %q", got)
	}
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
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
	snap, err := LoadWorkbenchSnapshot(snapPath)
	if err != nil || len(snap.Workspaces) == 0 {
		t.Fatalf("LoadWorkbenchSnapshot: snap=%+v err=%v", snap, err)
	}
	if gotTitle := snap.Workspaces[0].Tabs[0].Layout.Title; gotTitle != "My Custom Agent" {
		t.Fatalf("expected persisted custom pane title 'My Custom Agent', got %q", gotTitle)
	}
	if err := mgr.ClearSessionSnapshot(); err != nil {
		t.Fatalf("ClearSessionSnapshot: %v", err)
	}
	if _, err := LoadWorkbenchSnapshot(snapPath); err == nil {
		t.Fatalf("expected error loading removed snapshot after ClearSessionSnapshot")
	}
}

func TestPRReviewPass1CoreHardening(t *testing.T) {
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// 1. FullTag uses ws.ID (not slice index) even after closing an earlier workspace.
	ws2, _ := mgr.CreateSharedWorkspace("ws2", PaneTerminal)
	ws3, _ := mgr.CreateSharedWorkspace("ws3", PaneTerminal)
	if err := mgr.CloseWorkspace(ws2.ID); err != nil {
		t.Fatalf("CloseWorkspace(ws2): %v", err)
	}
	p3 := ws3.ActivePane()
	_, fullTag := mgr.PaneTag(p3.ID)
	wantFull := fmt.Sprintf("%d:1a", ws3.ID)
	if fullTag != wantFull {
		t.Fatalf("expected FullTag=%q (using ws.ID), got %q", wantFull, fullTag)
	}
	mgr.mu.RLock()
	_, resolved, rerr := mgr.resolveTargetLocked(fullTag)
	mgr.mu.RUnlock()
	if rerr != nil || resolved == nil || resolved.ID != p3.ID {
		t.Fatalf("resolveTargetLocked(%q) = (%v, %v), want pane %%%d", fullTag, resolved, rerr, p3.ID)
	}

	// 2. Dotted custom pane titles (e.g. README.md) resolve via ws:README.md.
	if !mgr.RenamePane(p3.ID, "README.md") {
		t.Fatal("RenamePane README.md failed")
	}
	mgr.mu.RLock()
	_, dottedPane, derr := mgr.resolveTargetLocked(fmt.Sprintf("%d:README.md", ws3.ID))
	mgr.mu.RUnlock()
	if derr != nil || dottedPane == nil || dottedPane.ID != p3.ID {
		t.Fatalf("expected dotted pane title to resolve to %%%d, got (%v, %v)", p3.ID, dottedPane, derr)
	}

	// 3. Clearing terminal custom title restores non-empty shell fallback across sub-tabs.
	if !mgr.RenamePane(p3.ID, "") {
		t.Fatal("RenamePane clear failed")
	}
	tabTitle, tabCustom := p3.ActiveTerminal().TitleSnapshot()
	if tabCustom || strings.TrimSpace(tabTitle) == "" {
		t.Fatalf("expected non-empty fallback shell title with CustomTitle=false, got (%q, %v)", tabTitle, tabCustom)
	}

	// 4. muxNewWorkspace with external ACP agent fails cleanly without leaking workspace.
	beforeWS := len(mgr.Workspaces())
	if _, err := mgr.muxNewWorkspace(context.Background(), daemon.MuxNewWorkspaceRequest{AgentID: "claude"}); err == nil {
		t.Fatal("expected muxNewWorkspace --agent claude to return disabled-ACP error")
	}
	if len(mgr.Workspaces()) != beforeWS {
		t.Fatalf("expected no leaked workspace on rejected AgentID, count changed %d -> %d", beforeWS, len(mgr.Workspaces()))
	}
}
