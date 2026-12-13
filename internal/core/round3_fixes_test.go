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

	// Create two terminal tabs both titled "Term" (BUG-12).
	t1, err := mgr.muxNewTab(daemon.MuxNewTabRequest{Kind: "terminal"})
	if err != nil {
		t.Fatal(err)
	}
	t2, err := mgr.muxNewTab(daemon.MuxNewTabRequest{Kind: "terminal"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.muxKillTab(daemon.MuxKillTabRequest{Tab: "Term"}); err == nil || !strings.Contains(err.Error(), "ambiguous") {
		t.Fatalf("expected ambiguous tab title error for kill-tab Term, got %v", err)
	}
	// Specifying exact @id succeeds cleanly.
	if _, err := mgr.muxKillTab(daemon.MuxKillTabRequest{Tab: fmt.Sprintf("@%d", t2.Tab.ID)}); err != nil {
		t.Fatalf("expected kill-tab @%d to succeed, got %v", t2.Tab.ID, err)
	}

	// BUG-4: rename-pane on an agent pane reports the resolved pane ID and kind.
	if _, err := mgr.muxRenamePane(daemon.MuxRenameRequest{Target: "agent", Title: "x"}); err == nil || !strings.Contains(err.Error(), "(agent)") {
		t.Fatalf("expected descriptive non-terminal error naming (agent), got %v", err)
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

	// Agent replies using ReplyTo and targets terminal pane tag (@1b).
	sendOut, err := mgr.handleAgentInboxTool(context.Background(), ws.ID, agentPane.ID, "dodo", tools.InboxRequest{
		Action:  "send",
		To:      "@" + termTag,
		ReplyTo: m1.ID,
		Message: "ack from dodo",
	})
	if err != nil || !strings.Contains(sendOut, "M002") {
		t.Fatalf("expected M002 reply posted, got out=%q err=%v", sendOut, err)
	}
	m2, ok := mgr.GetInbox(2)
	if !ok || m2.ReplyTo != m1.ID {
		t.Fatalf("expected M002 to preserve ReplyTo=%d, got (%+v, %v)", m1.ID, m2, ok)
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
	if !strings.Contains(hookResp.AdditionalContext, "ack from dodo") || !strings.Contains(hookResp.AdditionalContext, "M002") {
		t.Fatalf("expected UserPromptSubmit to inject @%s message M002, got %q", termTag, hookResp.AdditionalContext)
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
