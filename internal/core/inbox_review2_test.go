package core

import (
	"path/filepath"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
)

func review2Mgr(t *testing.T) *WorkspaceManager {
	dir := t.TempDir()
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox.jsonl"), SkipTermPTY: true})
	t.Cleanup(m.Close)
	return m
}

func review2Drain(ch <-chan daemon.MuxEvent, typ string) []daemon.MuxEvent {
	var out []daemon.MuxEvent
	deadline := time.After(200 * time.Millisecond)
	for {
		select {
		case ev := <-ch:
			if ev.Type == typ {
				out = append(out, ev)
			}
		case <-deadline:
			return out
		}
	}
}

// R1: ack of a message the reader cannot see must not emit inbox.acked.
func TestReview2_AckEventForInvisibleMessage(t *testing.T) {
	m := review2Mgr(t)
	m.FocusKind(PaneTerminal)
	a, _ := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "claude", To: "pi-2", Body: "for pi-2"})
	b, _ := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "claude", To: "pi-3", Body: "for pi-3"})
	ch, cancel := m.events.Subscribe(0, 256)
	defer cancel()
	res, err := m.muxInbox(daemon.MuxInboxRequest{Action: "ack", Reader: "pi-2", IDs: []uint64{a.Message.ID, b.Message.ID}})
	t.Logf("ack affected=%d err=%v", res.Affected, err)
	if got, _ := m.GetInbox(b.Message.ID); got.IsReadBy("pi-2") {
		t.Logf("NOTE: pi-3's message actually marked read by pi-2")
	}
	for _, ev := range review2Drain(ch, "inbox.acked") {
		if ev.InboxID == b.Message.DisplayID() {
			t.Errorf("regression: inbox.acked emitted for pi-3's message %s by pi-2 (not actually acked)", ev.InboxID)
		}
	}
}

// R2: closing any pane expires mail to panes owned by another process.
func TestReview2_SweepExpiresForeignPaneMail(t *testing.T) {
	m := review2Mgr(t)
	m.FocusKind(PaneTerminal)
	victim, err := m.SplitActive(SplitVertical, PaneTerminal)
	if err != nil {
		t.Fatal(err)
	}
	foreign, err := m.inbox.Post(inbox.Message{From: "codex", To: "pn_otherproc", Title: "for another dodo process"})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.ClosePane(victim.ID); err != nil {
		t.Fatal(err)
	}
	m.sweepDeadPaneInbox()
	if got, _ := m.GetInbox(foreign.ID); got.Expired {
		t.Errorf("regression: closing local pane expired mail to foreign pane pn_otherproc (reason=%q)", got.ExpiredReason)
	}
}

// R3: bulk ack event carries no InboxFrom / WorkspaceID.
func TestReview2_BulkAckEventMissingFrom(t *testing.T) {
	m := review2Mgr(t)
	m.FocusKind(PaneTerminal)
	if _, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "alice", To: "pi-2", Body: "x"}); err != nil {
		t.Fatal(err)
	}
	ch, cancel := m.events.Subscribe(0, 256)
	defer cancel()
	if _, err := m.muxInbox(daemon.MuxInboxRequest{Action: "ack", Reader: "pi-2", AllMessages: true}); err != nil {
		t.Fatal(err)
	}
	evs := review2Drain(ch, "inbox.acked")
	if len(evs) == 0 {
		t.Fatal("no acked event at all")
	}
	for _, ev := range evs {
		t.Logf("bulk acked event: from=%q to=%q ws=%d id=%q", ev.InboxFrom, ev.InboxTo, ev.WorkspaceID, ev.InboxID)
		if ev.InboxFrom == "" {
			t.Errorf("regression: bulk inbox.acked has empty InboxFrom; `watch --from alice` can never match it")
		}
	}
}

// R4: send --to <harness> warns even though hook injection delivers it.
func TestReview2_WarningForHarnessName(t *testing.T) {
	m := review2Mgr(t)
	p := m.FocusKind(PaneTerminal)
	m.RenamePane(p.ID, "claude-1")
	ref := m.PaneRefByID(p.ID)
	if _, err := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "claude", Target: ref, Event: "SessionStart"}); err != nil {
		t.Fatal(err)
	}
	r, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "human", To: "claude", Body: "harness-addressed"})
	if err != nil {
		t.Fatal(err)
	}
	accept := true
	hr, _ := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "claude", Target: ref, Event: "UserPromptSubmit", AcceptContext: &accept})
	delivered := hr.AdditionalContext != ""
	t.Logf("warning=%q delivered=%v", r.Warning, delivered)
	if r.Warning != "" && delivered {
		t.Errorf("regression: send warned %q but the message was injected", r.Warning)
	}
}

// R5 (nit): delivered event names the harness, not the pane key the state lives under.
func TestReview2_DeliveredRecipientForUnnamedPane(t *testing.T) {
	m := review2Mgr(t)
	p := m.FocusKind(PaneTerminal)
	ref := m.PaneRefByID(p.ID)
	if _, err := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "claude", Target: ref, Event: "SessionStart"}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.muxInbox(daemon.MuxInboxRequest{Action: "send", From: "human", To: ref, Body: "to the pane"}); err != nil {
		t.Fatal(err)
	}
	ch, cancel := m.events.Subscribe(0, 256)
	defer cancel()
	accept := true
	if _, err := m.muxHook(t.Context(), daemon.MuxHookRequest{Agent: "claude", Target: ref, Event: "UserPromptSubmit", AcceptContext: &accept}); err != nil {
		t.Fatal(err)
	}
	evs := review2Drain(ch, "inbox.delivered")
	if len(evs) == 0 {
		t.Fatal("no delivered event")
	}
	for _, ev := range evs {
		t.Logf("delivered: recipient=%q to=%q pane uid=%q ref=%q", ev.InboxRecipient, ev.InboxTo, p.UID, ref)
		if ev.InboxRecipient != inbox.NormalizeRecipient(p.UID) && ev.InboxRecipient != ref {
			t.Errorf("regression: delivered recipient=%q, not the pane key", ev.InboxRecipient)
		}
	}
}
