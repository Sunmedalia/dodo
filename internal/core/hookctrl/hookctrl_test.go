package hookctrl

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core/events"
	"dodo/internal/inbox"
)

func TestClassifyExternalHookEvent(t *testing.T) {
	cases := []struct {
		event, tool, msg string
		payload          map[string]any
		wantState        string
		wantDodoEv       string
		wantDiff         bool
		wantInject       bool
	}{
		{"UserPromptSubmit", "", "", nil, "running", "", false, true},
		{"PreInvocation", "", "", map[string]any{"invocationNum": float64(0)}, "running", "", false, true},
		{"PreInvocation", "", "", map[string]any{"invocationNum": float64(2)}, "running", "", false, false},
		{"PreToolUse", "Bash", "go test", nil, "running", "PreToolUse", false, false},
		{"PostToolUse", "Edit", "", nil, "running", "PostToolUse", true, false},
		{"PostToolUse", "Read", "", nil, "running", "PostToolUse", false, false},
		{"PostEdit", "Write", "", nil, "running", "PostEdit", true, false},
		{"PermissionRequest", "Bash", "Run rm?", nil, "permission", "", false, false},
		{"Notification", "", "", map[string]any{"notification_type": "permission_prompt"}, "permission", "", false, false},
		{"Notification", "", "", map[string]any{"notification_type": "idle_prompt"}, "idle", "", false, false},
		{"notify", "", "", map[string]any{"type": "agent-turn-complete"}, "completed", "Stop", true, false},
		{"Stop", "", "", nil, "completed", "Stop", true, false},
		{"PostToolUseFailure", "Bash", "exit 1", nil, "running", "", false, false},
		{"error", "", "fatal crash", nil, "error", "", false, false},
		{"SessionEnd", "", "", nil, "clear", "", false, false},
	}
	for _, tc := range cases {
		got := ClassifyExternalHookEvent(tc.event, tc.tool, tc.msg, tc.payload)
		if got.State != tc.wantState || got.DodoEvent != tc.wantDodoEv || got.RefreshDiff != tc.wantDiff || got.InjectContext != tc.wantInject {
			t.Errorf("ClassifyExternalHookEvent(%q,%q) = %+v, want state=%q dodoEv=%q diff=%v inject=%v",
				tc.event, tc.tool, got, tc.wantState, tc.wantDodoEv, tc.wantDiff, tc.wantInject)
		}
	}
}

func TestResolveTargetSessionOwnershipAndNestedCWD(t *testing.T) {
	parentDir := t.TempDir()
	childDir := filepath.Join(parentDir, "child")
	if err := os.MkdirAll(childDir, 0o755); err != nil {
		t.Fatal(err)
	}

	paneA := PaneSnapshot{
		WorkspaceID:    1,
		WorkspaceRoot:  parentDir,
		PaneID:         1,
		IsTerminal:     true,
		IsActiveWS:     true,
		IsActivePane:   true,
		TermCWD:        parentDir,
		CommandRunning: true,
		External:       &ExternalAgentStatus{Agent: "claude", State: "running", SessionID: "s-A"},
	}
	paneB := PaneSnapshot{
		WorkspaceID:    1,
		WorkspaceRoot:  parentDir,
		PaneID:         2,
		IsTerminal:     true,
		IsActiveWS:     true,
		TermCWD:        parentDir,
		CommandRunning: true,
		External:       &ExternalAgentStatus{Agent: "claude", State: "running", SessionID: "s-B"},
	}
	childAgent := PaneSnapshot{
		WorkspaceID:   2,
		WorkspaceRoot: childDir,
		PaneID:        3,
		IsTerminal:    false,
		IsActivePane:  true,
	}
	workspaces := []WorkspaceSnapshot{
		{ID: 1, Root: parentDir, IsActive: true, ActivePane: &paneA, Panes: []PaneSnapshot{paneA, paneB}},
		{ID: 2, Root: childDir, IsActive: false, ActivePane: &childAgent, Panes: []PaneSnapshot{childAgent}},
	}

	// Env target points to paneA, but SessionID "s-B" is owned by paneB -> routes to paneB.
	cls := ClassifyExternalHookEvent("Stop", "", "", nil)
	wsID, paneID, ok := ResolveTarget(Request{
		Target:        "w1:t1:p1",
		TargetFromEnv: true,
		Agent:         "claude",
		Event:         "Stop",
		SessionID:     "s-B",
	}, "claude", cls, &paneA, workspaces, &workspaces[0])
	if !ok || wsID != 1 || paneID != 2 {
		t.Fatalf("expected routing to paneB (1, 2), got (%d, %d, %v)", wsID, paneID, ok)
	}

	// Untargeted CWD inside nested child workspace routes to child workspace (wsID=2)
	// when parent terminal pane is not already bound to the same agent.
	plainParentTerm := PaneSnapshot{
		WorkspaceID:    1,
		WorkspaceRoot:  parentDir,
		PaneID:         1,
		IsTerminal:     true,
		IsActiveWS:     true,
		IsActivePane:   true,
		TermCWD:        parentDir,
		CommandRunning: false,
	}
	nestedWorkspaces := []WorkspaceSnapshot{
		{ID: 1, Root: parentDir, IsActive: true, ActivePane: &plainParentTerm, Panes: []PaneSnapshot{plainParentTerm}},
		{ID: 2, Root: childDir, IsActive: false, ActivePane: &childAgent, Panes: []PaneSnapshot{childAgent}},
	}
	wsID, paneID, ok = ResolveTarget(Request{
		Agent: "claude",
		Event: "PostToolUse",
		Tool:  "Bash",
		CWD:   childDir,
	}, "claude", ClassifyExternalHookEvent("PostToolUse", "Bash", "", nil), nil, nestedWorkspaces, &nestedWorkspaces[0])
	if !ok || wsID != 2 || paneID != 3 {
		t.Fatalf("expected nested child workspace (2, 3), got (%d, %d, %v)", wsID, paneID, ok)
	}
}

type fakeHookHost struct {
	resolved       ResolvedTarget
	found          bool
	events         []events.Event
	inb            *inbox.Store
	refreshedWS    int
	groupCtx       string
	clearedDigest  string
	stoppedPaneUID string
	emittedChange  int
}

func (h *fakeHookHost) ApplyHookTelemetry(req Request, agentName string, cls ExternalHookClassification, now time.Time) (ResolvedTarget, bool) {
	return h.resolved, h.found
}
func (h *fakeHookHost) PublishEvent(ev events.Event) { h.events = append(h.events, ev) }
func (h *fakeHookHost) RefreshReviewAsync(wsID int)  { h.refreshedWS = wsID }
func (h *fakeHookHost) PostInbox(msg inbox.Message) inbox.Message {
	saved, _ := h.inb.Post(msg)
	return saved
}
func (h *fakeHookHost) InboxStore() *inbox.Store { return h.inb }
func (h *fakeHookHost) TakePendingGroupContext(paneUID string, req Request) string {
	return h.groupCtx
}
func (h *fakeHookHost) ClearGroupSessionDigest(paneUID string) { h.clearedDigest = paneUID }
func (h *fakeHookHost) NotifyGroupHookStop(paneUID, message string, payload map[string]any) {
	h.stoppedPaneUID = paneUID
}
func (h *fakeHookHost) EmitChange() { h.emittedChange++ }

func TestProcessEventsInboxContextInjectionAndValidation(t *testing.T) {
	inb, err := inbox.Open(filepath.Join(t.TempDir(), "inbox.jsonl"), 500)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := inb.Post(inbox.Message{
		WorkspaceID: 1,
		From:        "human",
		To:          "claude",
		Kind:        "message",
		Title:       "Focus on tests",
		Body:        "Please verify edge cases",
	}); err != nil {
		t.Fatal(err)
	}

	host := &fakeHookHost{
		found: true,
		inb:   inb,
		resolved: ResolvedTarget{
			WorkspaceID:     1,
			WorkspaceTitle:  "main",
			WorkspaceRoot:   t.TempDir(),
			TabID:           1,
			PaneID:          4,
			PaneRef:         "w1:t1:p4",
			PaneUID:         "pn_4",
			InboxFrom:       "claude",
			Config:          config.Default(),
			UpdateTelemetry: true,
			HasReview:       true,
		},
		groupCtx: "<group_context/>",
	}

	// Empty event rejected with CodeInvalidArgument.
	if _, err := Process(context.Background(), host, Request{Agent: "claude"}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("expected CodeInvalidArgument for empty event, got %v", err)
	}

	// UserPromptSubmit injects group context + unread direct inbox message.
	res, err := Process(context.Background(), host, Request{
		Agent: "claude",
		Event: "UserPromptSubmit",
	})
	if err != nil || !res.OK || res.State != "running" {
		t.Fatalf("UserPromptSubmit failed: res=%+v err=%v", res, err)
	}
	if !strings.Contains(res.AdditionalContext, "<group_context/>") || !strings.Contains(res.AdditionalContext, "Focus on tests") {
		t.Fatalf("expected both group and inbox context injected, got %q", res.AdditionalContext)
	}

	// Stop triggers diff refresh, inbox delivery, and group stop notification.
	resStop, err := Process(context.Background(), host, Request{
		Agent:   "claude",
		Event:   "Stop",
		Message: "all green",
	})
	if err != nil || !resStop.OK || resStop.State != "completed" || resStop.InboxID == 0 {
		t.Fatalf("Stop failed: res=%+v err=%v", resStop, err)
	}
	if host.refreshedWS != 1 || host.stoppedPaneUID != "pn_4" || host.emittedChange < 2 {
		t.Fatalf("expected review refresh + group stop + emitChange, got refreshed=%d stop=%q changes=%d",
			host.refreshedWS, host.stoppedPaneUID, host.emittedChange)
	}
}

func TestCopyWorktreeFilesRejectsTraversal(t *testing.T) {
	repo := t.TempDir()
	wt := t.TempDir()
	if err := os.WriteFile(filepath.Join(repo, ".env"), []byte("KEY=VAL\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	res, err := CopyWorktreeFiles(repo, wt, []string{".env", ".missing"})
	if err != nil {
		t.Fatalf("CopyWorktreeFiles: %v", err)
	}
	if len(res.Copied) != 1 || res.Copied[0] != ".env" || len(res.SkippedMissing) != 1 {
		t.Fatalf("unexpected copy result: %+v", res)
	}
	if _, err := CopyWorktreeFiles(repo, wt, []string{"../escape"}); err == nil {
		t.Fatal("expected traversal rejected")
	}
}

func TestCanonicalPathCaseInsensitiveMatching(t *testing.T) {
	base := CanonicalPath(t.TempDir())
	mixed := filepath.Join(base, "WorkTree")
	sub := filepath.Join(mixed, "Pkg")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	lowerSub := filepath.Join(base, "worktree", "pkg")
	if _, err := os.Stat(lowerSub); err != nil {
		t.Skipf("filesystem is case-sensitive (%v)", err)
	}
	gotRoot := CanonicalPath(filepath.Join(base, "worktree"))
	if gotRoot != mixed {
		t.Fatalf("CanonicalPath(lower root) = %q, want %q", gotRoot, mixed)
	}
	matched, exact, _ := MatchPath(CanonicalPath(lowerSub), mixed)
	if !matched || exact {
		t.Fatalf("expected nested MatchPath across case variants, got matched=%v exact=%v", matched, exact)
	}
}

func TestProcessStopAndAfterAgentCapturesAssistantReply(t *testing.T) {
	inb, err := inbox.Open(filepath.Join(t.TempDir(), "inbox.jsonl"), 100)
	if err != nil {
		t.Fatal(err)
	}
	mkHost := func() *fakeHookHost {
		return &fakeHookHost{
			found: true,
			inb:   inb,
			resolved: ResolvedTarget{
				WorkspaceID: 1,
				TabID:       1,
				PaneID:      7,
				PaneRef:     "w1:t1:p7",
				PaneUID:     "pn_bot_pty",
				OwnerBotID:      "codex-bot",
				InboxFrom:       "codex",
				Config:          config.Default(),
				UpdateTelemetry: true,
			},
		}
	}

	turnEndText := func(evs []events.Event) string {
		for i := len(evs) - 1; i >= 0; i-- {
			if evs[i].Type == "agent.turn_end" {
				return evs[i].Text
			}
		}
		return "<missing>"
	}

	// 1. Stop with last_assistant_message captures structured reply onto agent.turn_end.Text.
	h1 := mkHost()
	if _, err := Process(context.Background(), h1, Request{
		Agent: "codex",
		Event: "Stop",
		Payload: map[string]any{
			"last_assistant_message": "## Summary\n\nAll tests passed.",
		},
	}); err != nil {
		t.Fatal(err)
	}
	if got := turnEndText(h1.events); got != "## Summary\n\nAll tests passed." {
		t.Fatalf("Stop turn_end Text = %q, want structured assistant reply", got)
	}

	// 2. Gemini AfterAgent with response field captures structured reply.
	h2 := mkHost()
	if _, err := Process(context.Background(), h2, Request{
		Agent: "gemini",
		Event: "AfterAgent",
		Payload: map[string]any{
			"response": "Gemini finished auditing.",
		},
	}); err != nil {
		t.Fatal(err)
	}
	if got := turnEndText(h2.events); got != "Gemini finished auditing." {
		t.Fatalf("AfterAgent turn_end Text = %q, want Gemini reply", got)
	}

	// 3. Generic stop messages ("Done", "Waiting for input") are ignored so screen capture stays primary.
	for _, msg := range []string{"Done", "Waiting for input", "Ready for input"} {
		h3 := mkHost()
		if _, err := Process(context.Background(), h3, Request{
			Agent:   "claude",
			Event:   "Stop",
			Message: msg,
		}); err != nil {
			t.Fatal(err)
		}
		if got := turnEndText(h3.events); got != "" {
			t.Fatalf("expected generic Stop message %q ignored, got %q", msg, got)
		}
	}
}
