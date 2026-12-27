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

	// 4. Ctrl+P opens Quick Open in live terminal/composer, and yields only when
	// the focused pane actively claims Ctrl+P (e.g. inline/history search).
	m.pushToast(kit.ToastInfo, "test", "ok")
	termRec := recs["pn_term"]
	if termRec == nil {
		t.Fatal("missing terminal recorder")
	}
	m.store.FocusPane("pn_term")
	h.SendKey(tcell.KeyCtrlP, 0, tcell.ModCtrl)
	if m.ActiveOverlay() != "quick_open" {
		t.Fatalf("expected Ctrl+P to open quick_open on normal live terminal, got %q", m.ActiveOverlay())
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	termRec.claimsCtrlP = true
	beforeKeys := len(termRec.keys)
	h.SendKey(tcell.KeyCtrlP, 0, tcell.ModCtrl)
	if m.ActiveOverlay() == "quick_open" {
		t.Fatal("Ctrl+P must yield when focused pane actively claims inline/history search")
	}
	if len(termRec.keys) != beforeKeys+1 {
		t.Fatalf("expected Ctrl+P forwarded to pane claiming inline search, got %d keys", len(termRec.keys)-beforeKeys)
	}
}

func TestCloseInboxTabClosesInboxNotReturnTab(t *testing.T) {
	fb := newFakeBackend()
	// Add a third tab in workspace 1 holding the Inbox pane (Tab 20 / Ref "t3", pane pn_inbox).
	fb.snap.Workspaces[0].Tabs[0].Active = false
	fb.snap.Workspaces[0].Tabs = append(fb.snap.Workspaces[0].Tabs, appport.TabInfo{
		ID: 20, WorkspaceID: 1, Index: 3, Ref: "t3", Title: "Inbox", Active: true, ActivePaneID: 99, PaneCount: 1,
		Layout: &appport.LayoutNodeSpec{PaneID: 99, PaneUID: "pn_inbox"},
	})
	fb.snap.Workspaces[0].ActiveTabID = 20
	fb.snap.Workspaces[0].ActivePaneID = 99
	fb.snap.Workspaces[0].ActivePaneUID = "pn_inbox"
	fb.snap.Panes = append(fb.snap.Panes, appport.PaneInfo{
		UID: "pn_inbox", PaneID: 99, WorkspaceID: 1, TabID: 20, Kind: "inbox", Title: "Inbox",
	})
	fb.snap.ActivePaneUID = "pn_inbox"

	m, h, _ := newTestWorkbench(t, fb, func(o *Options) {
		o.PaneFactory = nil // use real Inbox pane so Esc invokes ctx.ClosePane() -> closeInboxTabOrPane
	})
	m.ops.inboxReturnWSID = 1
	m.ops.inboxReturnTabID = 10 // return to Tab 10 ("t1") when closing Inbox Tab 20 ("t3")
	ctx := context.Background()
	h.DrainCmds(ctx)

	// Press Esc in the focused Inbox pane -> triggers ctx.ClosePane() -> closeInboxTabOrPane("pn_inbox").
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	h.DrainCmds(ctx)

	fb.mu.Lock()
	closedTabs := append([]struct{ ws, tab string }(nil), fb.closeTabs...)
	switchTabs := append([]struct{ ws, tab string }(nil), fb.switchTabs...)
	fb.mu.Unlock()
	if len(closedTabs) == 0 {
		t.Fatal("expected CloseTab to be called for Inbox tab")
	}
	if closedTabs[0].tab != "t3" {
		t.Fatalf("expected Inbox tab (t3) to be closed, NOT return tab (t1); got closedTabs=%+v", closedTabs)
	}
	if len(switchTabs) == 0 || switchTabs[0].tab != "t1" {
		t.Fatalf("expected switch back to return tab (t1), got switchTabs=%+v", switchTabs)
	}
}
