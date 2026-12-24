package core

import (
	"testing"

	"dodo/internal/core/events"
	"dodo/internal/inbox"
)

type fakeInboxLocator struct {
	wsID      int
	wsTitle   string
	uid       string
	ref       string
	recipient string
}

func (f fakeInboxLocator) ResolvePaneForInbox(string) (int, string, string, string, string, error) {
	return f.wsID, f.wsTitle, f.uid, f.ref, f.recipient, nil
}
func (f fakeInboxLocator) WorkspaceTitle(int) string      { return f.wsTitle }
func (f fakeInboxLocator) LivePaneAddrs() map[string]bool { return map[string]bool{f.uid: true} }

func TestInboxServiceStandalonePostListAckAndEvent(t *testing.T) {
	t.Parallel()
	store, err := inbox.Open("", inbox.DefaultMaxMessages)
	if err != nil {
		t.Fatalf("inbox.Open: %v", err)
	}
	bus := events.NewBus()
	ch, unsub := bus.Subscribe(0, 8)
	defer unsub()

	changed := 0
	svc := NewInboxService(store, fakeInboxLocator{
		wsID:      2,
		wsTitle:   "feat",
		uid:       "pn_abc123",
		ref:       "w2:t1:p3",
		recipient: "pi",
	}, bus, func() { changed++ })

	saved := svc.Post(inbox.Message{
		From:  "codex",
		To:    "w2:t1:p3",
		Kind:  "handoff",
		Title: "Review ready",
		Body:  "Please inspect PR",
	})
	if saved.To != "pn_abc123" || saved.WorkspaceID != 2 || saved.RecipientRef != "w2:t1:p3" {
		t.Fatalf("unexpected saved message: %+v", saved)
	}
	if changed != 1 {
		t.Fatalf("onChange count = %d, want 1", changed)
	}
	select {
	case ev := <-ch:
		if ev.Type != "inbox.message" || ev.InboxTo != "pn_abc123" || ev.InboxID == "" {
			t.Fatalf("unexpected event: %+v", ev)
		}
	default:
		t.Fatal("expected inbox.message event to be published")
	}

	if got := svc.UnreadCount("dodo", 2); got != 0 && got != 1 {
		t.Fatalf("unexpected UnreadCount = %d", got)
	}
	if got := svc.Ack("pi", 0, []uint64{saved.ID}); got != 1 {
		t.Fatalf("Ack count = %d, want 1", got)
	}
	if got := svc.Unack("pi", []uint64{saved.ID}); got != 1 {
		t.Fatalf("Unack count = %d, want 1", got)
	}
	if got, ok := svc.Get(saved.ID); !ok || got.ID != saved.ID {
		t.Fatalf("Get(%d) = (%+v, %v)", saved.ID, got, ok)
	}
	if svc.Version() == 0 {
		t.Fatal("expected non-zero inbox version")
	}
	if got := svc.Delete([]uint64{saved.ID}); got != 1 {
		t.Fatalf("Delete count = %d, want 1", got)
	}
	if got := len(svc.List(inbox.Filter{})); got != 0 {
		t.Fatalf("List after Delete = %d, want 0", got)
	}
}
