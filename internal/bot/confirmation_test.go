package bot

import (
	"context"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/config"
)

func TestBotConcurrentConfirmationRouting(t *testing.T) {
	events := make(chan Event, 2)
	m := NewManager(ManagerOptions{
		ProfilesProvider: func() ([]config.BotProfile, map[string]string, string) {
			return []config.BotProfile{{ID: "default"}, {ID: "ops"}}, nil, "default"
		},
		OnEvent: func(e Event) {
			if e.Type == "bot.confirm" {
				events <- e
			}
		},
	})
	defer m.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	results := map[string]chan bool{}
	for _, id := range []string{"default", "ops"} {
		s, _, err := m.resolveSession(id)
		if err != nil {
			t.Fatal(err)
		}
		result := make(chan bool, 1)
		results[id] = result
		go func() {
			allowed, err := s.awaitConfirmation(ctx, "bm_2", appport.BotToolCall{ID: "tc_1"}, "test", "test", "")
			result <- allowed && err == nil
		}()
	}
	ids := map[string]string{}
	for range 2 {
		select {
		case ev := <-events:
			ids[ev.BotID] = ev.Confirm.ID
		case <-ctx.Done():
			t.Fatal(ctx.Err())
		}
	}
	if ids["default"] == ids["ops"] {
		t.Fatal("sessions shared a confirmation ID")
	}
	for _, req := range []appport.BotConfirmRequest{{BotID: "default", ConfirmID: ids["ops"]}, {BotID: "ops"}, {}} {
		if _, err := m.Confirm(req); err == nil {
			t.Fatalf("accepted mismatched or missing confirmation: %+v", req)
		}
	}
	if _, err := m.Confirm(appport.BotConfirmRequest{ConfirmID: ids["ops"], Allow: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Confirm(appport.BotConfirmRequest{ConfirmID: ids["ops"], Allow: true}); err == nil {
		t.Fatal("replayed approval")
	}
	if _, err := m.Confirm(appport.BotConfirmRequest{BotID: "default", ConfirmID: ids["default"]}); err != nil {
		t.Fatal(err)
	}
	if !<-results["ops"] || <-results["default"] {
		t.Fatal("approval routed to the wrong session")
	}
}

func TestBotAmbiguousConfirmationRejected(t *testing.T) {
	m := NewManager(ManagerOptions{})
	defer m.Close()
	for _, id := range []string{"default", "ops"} {
		s := m.ensureSessionLocked(id)
		s.pendingConfirm = &appport.BotPendingConfirm{ID: "bm_2:cf_3"}
		s.confirmCh = make(chan bool, 1)
	}
	if _, err := m.Confirm(appport.BotConfirmRequest{ConfirmID: "bm_2:cf_3", Allow: true}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("ambiguous confirmation: %v", err)
	}
	for _, s := range m.sessions {
		if s.pendingConfirm == nil {
			t.Fatal("ambiguous confirmation consumed")
		}
	}
}
