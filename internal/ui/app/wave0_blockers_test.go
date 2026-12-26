package app

import (
	"context"
	"errors"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/terminal"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

func TestWave0MultiClientIsolationPasteOverflowReconnectAndSyncInput(t *testing.T) {
	ctx := context.Background()

	// 1. Multi-client mode (AttachedClients=2): TopBar shows "⧉ 2", local zoom/focus/tab/ws stay isolated.
	fb := newFakeBackend()
	fb.snap.AttachedClients = 2
	fb.snap.Workspaces[0].Tabs[0].ZoomedPaneID = 1 // server has pane 1 zoomed from another client
	m, h, panes := newTestWorkbench(t, fb, nil)
	h.Draw()

	if m.store.EffectiveZoomPaneUID() != "" {
		t.Fatalf("multi-client must ignore server ZoomedPaneID on initial view, got %q", m.store.EffectiveZoomPaneUID())
	}
	if !strings.Contains(h.RowText(m.topBarRect.Y), "⧉ 2") && !strings.Contains(h.RowText(m.topBarRect.Y), "# 2") {
		t.Fatalf("expected multi-client count indicator in TopBar, got %q", h.RowText(m.topBarRect.Y))
	}

	// Toggle local zoom, focus another pane, switch tab, switch workspace -> ZERO server focus/zoom/tab/ws RPCs sent!
	sendPrefix(h, tcell.KeyRune, 'z', tcell.ModNone)
	h.DrainCmds(ctx)
	if m.store.EffectiveZoomPaneUID() != "pn_agent" {
		t.Fatalf("expected local zoom on pn_agent, got %q", m.store.EffectiveZoomPaneUID())
	}
	sendPrefix(h, tcell.KeyRune, 'n', tcell.ModNone)
	h.DrainCmds(ctx)
	sendPrefix(h, tcell.KeyRune, 'w', tcell.ModNone)
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	_ = m.switchWorkspaceNumber(2)
	h.DrainCmds(ctx)
	fb.mu.Lock()
	if len(fb.zooms) != 0 || len(fb.focuses) != 0 || len(fb.switchTabs) != 0 || len(fb.switchWS) != 0 {
		t.Fatalf("multi-client leaked local viewport mutations to server: zooms=%v focuses=%v tabs=%v ws=%v",
			fb.zooms, fb.focuses, fb.switchTabs, fb.switchWS)
	}
	fb.mu.Unlock()

	// 2. PasteOverflowMsg shows warning toast and never forwards truncated text to pane.
	beforePastes := len(panes["pn_agent"].pastes)
	h.Send(runtime.PasteOverflowMsg{Bytes: 512})
	h.Draw()
	if len(panes["pn_agent"].pastes) != beforePastes {
		t.Fatalf("expected PasteOverflowMsg not to forward paste to pane")
	}
	if !strings.Contains(h.ViewText(), "Paste Aborted") {
		t.Fatalf("expected PasteOverflowMsg toast in view:\n%s", h.ViewText())
	}

	// 3. Reconnect banner + Ctrl+R immediate reconnect when degraded.
	h.Send(store.ReconnectStateMsg{State: store.ConnReconnecting, Attempt: 3, Err: errors.New("broken pipe")})
	h.Draw()
	if !strings.Contains(h.ViewText(), "reconnecting (attempt 3)") {
		t.Fatalf("expected prominent reconnect banner in view:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyCtrlR, 0, tcell.ModCtrl)
	h.DrainCmds(ctx)
	if m.store.ConnState == store.ConnReconnecting {
		t.Fatalf("expected Ctrl+R to reset ConnState for immediate reconnect, still %q", m.store.ConnState)
	}

	// 4. Sidebar Groups mode pressing 'r' must NEVER fall into Rename Workspace.
	m.sidebarMode = sidebarModeGroups
	m.sidebarFocused = true
	m.sidebarIdx = 0
	h.SendKey(tcell.KeyRune, 'r', tcell.ModNone)
	if m.ActiveOverlay() == "prompt" {
		t.Fatalf("pressing 'r' in empty Groups sidebar must not open Rename Workspace prompt")
	}

	// 5. SyncInput skips terminals in CopyMode and does not broadcast from CopyMode outward.
	fbSync := newFakeBackend()
	fbSync.snap = appport.WorkspaceSnapshot{
		Version:           1,
		ActiveWorkspaceID: 1,
		ActivePaneUID:     "pn-t1",
		Workspaces: []appport.WorkspaceInfo{{
			ID: 1, Ref: "w1", Title: "WS1", Active: true, ActiveTabID: 1, ActivePaneID: 1,
			Tabs: []appport.TabInfo{{
				ID: 1, WorkspaceID: 1, Index: 1, Ref: "w1:t1", Title: "T1", Active: true, SyncInput: true, ActivePaneID: 1,
				Layout: &appport.LayoutNodeSpec{
					Axis: "horizontal", Ratio: 0.5,
					Left:  &appport.LayoutNodeSpec{PaneID: 1, PaneUID: "pn-t1"},
					Right: &appport.LayoutNodeSpec{PaneID: 2, PaneUID: "pn-t2"},
				},
			}},
		}},
		Panes: []appport.PaneInfo{
			{WorkspaceID: 1, TabID: 1, PaneID: 1, UID: "pn-t1", Kind: "terminal", Title: "T1"},
			{WorkspaceID: 1, TabID: 1, PaneID: 2, UID: "pn-t2", Kind: "terminal", Title: "T2"},
		},
	}
	var keysSent []string
	termSpy := func(uid string) pane.Factory {
		_ = uid
		return nil
	}
	_ = termSpy
	tIO := &syncTestTermIO{onSend: func(target string) { keysSent = append(keysSent, target) }}
	wbClient := fbSync.client()
	wbClient.Terminal = tIO
	mSync := New(Options{
		Client:      wbClient,
		PaneFactory: DefaultPaneFactory(),
		ThemeName:   "dark",
	})
	hSync := runtime.NewTestHarness(mSync, 120, 30)
	hSync.Send(runtime.ResizeMsg{Width: 120, Height: 30})
	hSync.DrainCmds(ctx)
	hSync.Draw()

	// Put pn-t2 into CopyMode; typing in pn-t1 must ONLY send to pn-t1 (never pn-t2)!
	t2 := mSync.PaneModel("pn-t2").(*terminal.Model)
	_ = t2.Update(pane.FocusActionMsg{PaneUID: "pn-t2", Action: "copy_mode"}, pane.Context{PaneUID: "pn-t2", Theme: theme.DarkTheme()})
	if t2.AcceptsLiveSyncInput() {
		t.Fatal("expected CopyMode terminal to report AcceptsLiveSyncInput() == false")
	}
	hSync.SendKey(tcell.KeyRune, 'a', tcell.ModNone)
	hSync.DrainCmds(ctx)
	for _, target := range keysSent {
		if target == "pn-t2" {
			t.Fatalf("SyncInput illegally broadcast keystrokes into CopyMode terminal pn-t2: %v", keysSent)
		}
	}
}

type syncTestTermIO struct {
	fakeTerminalPort
	onSend func(target string)
}

func (s *syncTestTermIO) SendTerminalKeys(_ context.Context, req appport.TerminalSendRequest) error {
	if s.onSend != nil {
		s.onSend(req.Target)
	}
	return nil
}
