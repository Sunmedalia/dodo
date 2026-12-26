package app

import (
	"context"
	"strings"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

func TestInboxIncomingEventToastGlobalRefreshAndCtrlPRawPassThrough(t *testing.T) {
	fb := newFakeBackend()
	wp := &fakeWaveBPorts{unreadCount: 2}

	now := time.Now()
	m, h, recs := newTestWorkbench(t, fb, func(o *Options) {
		o.Client.Inbox = wp
	})
	m.nowFn = func() time.Time { return now }
	ctx := context.Background()
	h.DrainCmds(ctx)

	// 1. TopBar renders "✉ 2" when unread > 0.
	h.Draw()
	if !strings.Contains(h.ViewText(), "✉ 2") {
		t.Fatalf("expected TopBar/StatusBar to show unread inbox count '✉ 2':\n%s", h.ViewText())
	}

	// 2. Incoming inbox.message carrying PaneUID still triggers global refresh + leveled toast!
	wp.unreadCount = 3
	now = now.Add(2 * time.Second)
	h.Send(store.EventEnvelopeMsg{Event: appport.EventEnvelope{
		Type:      "inbox.message",
		PaneUID:   "pn_agent",
		InboxFrom: "claude",
		InboxTo:   "human",
		InboxKind: "permission",
		Text:      "Approve migration",
	}})
	h.DrainCmds(ctx)
	if m.ops.inboxUnread != 3 {
		t.Fatalf("expected inboxUnread=3 after inbox.message with PaneUID, got %d", m.ops.inboxUnread)
	}
	if len(m.ops.toastLog) == 0 || !strings.Contains(m.ops.toastLog[len(m.ops.toastLog)-1].Message, "Approve migration") {
		t.Fatalf("expected incoming inbox.message to emit toast, got %+v", m.ops.toastLog)
	}

	// 3. Human-sent inbox.message must NOT emit a toast.
	prevToasts := len(m.ops.toastLog)
	h.Send(store.EventEnvelopeMsg{Event: appport.EventEnvelope{
		Type:      "inbox.message",
		InboxFrom: "human",
		InboxTo:   "claude",
		Text:      "self send",
	}})
	h.DrainCmds(ctx)
	if len(m.ops.toastLog) != prevToasts {
		t.Fatalf("human-sent inbox.message should not emit toast, got %+v", m.ops.toastLog)
	}

	// 4. Ctrl+P must pass through when focused pane accepts raw keys!
	m.pushToast(kit.ToastInfo, "test", "ok")
	termRec := recs["pn_term"]
	if termRec == nil {
		t.Fatal("missing terminal recorder")
	}
	m.store.FocusPane("pn_term")
	beforeKeys := len(termRec.keys)
	h.SendKey(tcell.KeyCtrlP, 0, tcell.ModCtrl)
	if m.ActiveOverlay() == "quick_open" {
		t.Fatal("Ctrl+P must not steal key from raw-key terminal pane")
	}
	if len(termRec.keys) != beforeKeys+1 {
		t.Fatalf("expected Ctrl+P forwarded to terminal pane, got %d keys", len(termRec.keys)-beforeKeys)
	}
}
