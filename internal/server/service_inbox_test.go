package server

import (
	"context"
	"dodo/internal/core"
	"encoding/json"
	"errors"
	"path/filepath"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core/events"
	"dodo/internal/daemon"
	"dodo/internal/server/muxrpc"
)

func drainBusEvents(ch <-chan events.Event) []events.Event {
	var out []events.Event
	for {
		select {
		case ev := <-ch:
			out = append(out, ev)
		default:
			return out
		}
	}
}

func TestInboxServiceParityWithWorkspaceManager(t *testing.T) {
	t.Parallel()
	dir := t.TempDir()
	mgr := newTestManager(core.ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   filepath.Join(dir, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	if mgr.Inbox() != mgr.Inbox() {
		t.Fatal("WorkspaceManager.Inbox() must return the single persistent InboxService instance")
	}
	ch, unsub := mgr.Kernel().Events().Subscribe(0, 16)
	defer unsub()

	inbRPC := muxrpc.NewInboxHandler(mgr.Inbox())
	resp, err := inbRPC.Inbox(context.Background(), daemon.MuxInboxRequest{
		Action: "send",
		From:   "human",
		To:     "codex",
		Body:   "unified path check",
	})
	if err != nil || !resp.OK || resp.Message == nil {
		t.Fatalf("HandleRPC send = (%+v, %v)", resp, err)
	}
	evs := drainBusEvents(ch)
	if len(evs) != 1 || evs[0].Type != "inbox.message" {
		t.Fatalf("expected exactly 1 inbox.message event, got %+v", evs)
	}

	// RPC error code mapping: not_found vs invalid.
	_, err = inbRPC.Inbox(context.Background(), daemon.MuxInboxRequest{Action: "get", MessageID: 99999})
	var ce *daemon.ControlError
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlNotFound {
		t.Fatalf("missing get err = %v, want CodeControlNotFound", err)
	}
	_, err = inbRPC.Inbox(context.Background(), daemon.MuxInboxRequest{Action: "send", From: "human"})
	if !errors.As(err, &ce) || ce.Code != daemon.CodeControlInvalid {
		t.Fatalf("empty send err = %v, want CodeControlInvalid", err)
	}

	// RPC ack delegates through the exact same InboxService and emits inbox.acked.
	if _, err := inbRPC.Inbox(context.Background(), daemon.MuxInboxRequest{
		Action:    "ack",
		Reader:    "codex",
		MessageID: resp.Message.ID,
	}); err != nil {
		t.Fatalf("inbRPC ack: %v", err)
	}
	evs = drainBusEvents(ch)
	if len(evs) != 1 || evs[0].Type != "inbox.acked" || evs[0].InboxID != resp.Message.DisplayID() {
		t.Fatalf("expected 1 inbox.acked event from ack RPC, got %+v", evs)
	}
}

func TestEventSubscriptionResyncSeqGapAndDaemonChanged(t *testing.T) {
	t.Parallel()

	// 1. Same daemon ring eviction triggers seq_gap resync before incremental replay.
	m := newTestManager(core.ManagerOptions{
		Root:        t.TempDir(),
		DaemonID:    "daemon-A",
		EventBus:    events.NewBus(events.WithHistoryCapacity(4, 4)),
		SkipTermPTY: true,
	})
	defer m.Close()

	for i := 0; i < 10; i++ {
		m.Kernel().PublishEvent(events.Event{Type: "inbox.message", Detail: "msg"})
	}
	payload, _ := json.Marshal(daemon.MuxSubscribeRequest{
		Kind:             "events",
		SinceSeq:         1,
		ExpectedDaemonID: "daemon-A",
		NoFollow:         true,
	})
	var received []daemon.MuxEvent
	if err := m.HandleSubscribeRPC(context.Background(), payload, func(raw json.RawMessage) error {
		if raw == nil {
			return nil
		}
		var ev daemon.MuxEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			return err
		}
		received = append(received, ev)
		return nil
	}); err != nil {
		t.Fatalf("HandleSubscribeRPC seq_gap: %v", err)
	}
	if len(received) < 2 || received[0].Type != "events.resync_required" || !received[0].ResyncRequired || received[0].ResyncReason != "seq_gap" || received[0].DaemonID != "daemon-A" {
		t.Fatalf("expected seq_gap resync event first, got %+v", received)
	}

	// 2. Replaced daemon triggers daemon_changed resync.
	payloadReplaced, _ := json.Marshal(daemon.MuxSubscribeRequest{
		Kind:             "events",
		SinceSeq:         10,
		ExpectedDaemonID: "daemon-OLD",
		NoFollow:         true,
	})
	received = nil
	if err := m.HandleSubscribeRPC(context.Background(), payloadReplaced, func(raw json.RawMessage) error {
		if raw == nil {
			return nil
		}
		var ev daemon.MuxEvent
		if err := json.Unmarshal(raw, &ev); err != nil {
			return err
		}
		received = append(received, ev)
		return nil
	}); err != nil {
		t.Fatalf("HandleSubscribeRPC daemon_changed: %v", err)
	}
	if len(received) != 1 || received[0].Type != "events.resync_required" || received[0].ResyncReason != "daemon_changed" || received[0].DaemonID != "daemon-A" {
		t.Fatalf("expected daemon_changed resync event, got %+v", received)
	}
}
