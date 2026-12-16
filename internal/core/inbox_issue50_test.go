package core

import (
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
)

// B4 + B11: hook notices go to the operator, not every agent; unacked direct
// mail is injected at most DefaultMaxInjections times.
func TestIssue50HookNoticesAndInjectionCap(t *testing.T) {
	dir := t.TempDir()
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox.jsonl"), SkipTermPTY: true})
	defer m.Close()
	m.injectCooldown = 5 * time.Millisecond

	p := m.FocusKind(PaneTerminal)
	m.RenamePane(p.ID, "pi-1")
	ref := m.PaneRefByID(p.ID)

	perm, err := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: ref, Event: "PermissionRequest", Tool: "Bash", Message: "rm -rf build"})
	if err != nil || perm.InboxID == 0 {
		t.Fatalf("permission hook: %+v %v", perm, err)
	}
	if msg, _ := m.GetInbox(perm.InboxID); msg.To != "human" || msg.IsBroadcast() {
		t.Fatalf("permission notice must target human, got to=%q", msg.To)
	}
	res, err := m.muxInbox(daemon.MuxInboxRequest{Action: "list", To: "codex", UnreadOnly: true})
	if err != nil || res.Total != 0 || res.Unread != 0 {
		t.Fatalf("agents must not see hook notices: %+v %v", res, err)
	}

	sent, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "dodo", To: "pi-1", Body: "cap me"})
	if err != nil || sent.Message == nil {
		t.Fatalf("send: %+v %v", sent, err)
	}
	accept := true
	injections := 0
	for i := 0; i < 6; i++ {
		r, _ := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "pi", Target: ref, Event: "UserPromptSubmit", AcceptContext: &accept})
		if strings.Contains(r.AdditionalContext, "cap me") {
			injections++
		}
		time.Sleep(10 * time.Millisecond)
	}
	if injections != 3 {
		t.Fatalf("want exactly 3 injections, got %d", injections)
	}
	if msg, _ := m.GetInbox(sent.Message.ID); msg.TotalInjections() != 3 {
		t.Fatalf("injection count not observable: %+v", msg.InjectCount)
	}
}

// B8: sending to a recipient without hooks returns a warning.
func TestIssue50SendWarnsWithoutHooks(t *testing.T) {
	dir := t.TempDir()
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox.jsonl"), SkipTermPTY: true})
	defer m.Close()
	p := m.FocusKind(PaneTerminal)
	ref := m.PaneRefByID(p.ID)

	r, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "human", To: ref, Body: "hello"})
	if err != nil || !strings.Contains(r.Warning, "no agent hook") {
		t.Fatalf("want no-hook warning, got %+v %v", r, err)
	}
	r, err = m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "human", To: "codex", Body: "hello"})
	if err != nil || !strings.Contains(r.Warning, "no live pane") {
		t.Fatalf("want no-live-pane warning, got %+v %v", r, err)
	}
	r, err = m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "human", To: "*", Body: "hello"})
	if err != nil || r.Warning != "" {
		t.Fatalf("broadcast must not warn, got %+v %v", r, err)
	}
}

// B5: mail to a closed pane expires and no longer counts as unread.
func TestIssue50ClosedPaneMailExpires(t *testing.T) {
	dir := t.TempDir()
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox.jsonl"), SkipTermPTY: true})
	defer m.Close()
	keep := m.FocusKind(PaneTerminal)
	_ = keep
	victim, err := m.SplitActive(SplitVertical, PaneTerminal)
	if err != nil || victim == nil {
		t.Skipf("split unavailable in this harness: %v", err)
	}
	ref := m.PaneRefByID(victim.ID)
	if _, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "human", To: ref, Body: "ghost"}); err != nil {
		t.Fatal(err)
	}
	before := m.UnreadInboxCount("human", 0)
	if err := m.ClosePane(victim.ID); err != nil {
		t.Fatal(err)
	}
	m.sweepDeadPaneInbox()
	if after := m.UnreadInboxCount("human", 0); after != before-1 {
		t.Fatalf("want unread %d after close, got %d", before-1, after)
	}
}
