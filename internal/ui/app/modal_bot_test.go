package app

import (
	"context"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

func TestBotOverlayOpenSendStreamConfirmAndHide(t *testing.T) {
	ctx := context.Background()
	fb := newFakeBackend()
	bp := &fakeBotPort{
		snap: appport.BotSnapshot{
			Configured: true,
			Enabled:    true,
			Kind:       "openai-chat",
			Model:      "gpt-4o-mini",
			Messages: []appport.BotMessage{
				{
					ID:   "m1",
					Role: "user",
					Text: "list panes",
				},
				{
					ID:   "m2",
					Role: "assistant",
					Text: "Found 3 panes in main-app.",
					Tools: []appport.BotToolCall{
						{ID: "tc1", Name: "dodo_list_panes", Status: "done", DurationMs: 12},
					},
					Finished: true,
				},
			},
		},
	}

	m, h, recs := newTestWorkbench(t, fb, func(o *Options) {
		o.Client.Bot = bp
	})

	// 1. On a non-raw pane (e.g. Files/Diff/Sidebar), Alt+B opens the Dodo Bot overlay directly.
	if fp := m.store.FocusedPane(); fp != nil && recs[fp.UID] != nil {
		recs[fp.UID].acceptsRaw = false
	}
	h.SendKey(tcell.KeyRune, 'b', tcell.ModAlt)
	h.DrainCmds(ctx)
	if m.ActiveOverlay() != "bot" {
		t.Fatalf("expected Alt+B to open bot overlay, got %q", m.ActiveOverlay())
	}
	h.Draw()
	view := h.ViewText()
	for _, want := range []string{"Dodo Bot · openai-chat/gpt-4o-mini", "dodo_list_panes", "Found 3 panes"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected bot overlay to render %q:\n%s", want, view)
		}
	}

	// 2. Typing a prompt and pressing Enter sends via BotPort with active workspace ref.
	for _, r := range "split terminal right" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	bp.mu.Lock()
	if len(bp.sends) != 1 || bp.sends[0].Prompt != "split terminal right" || bp.sends[0].Workspace != "w1" {
		bp.mu.Unlock()
		t.Fatalf("unexpected BotSend calls: %+v", bp.sends)
	}
	bp.mu.Unlock()

	// 3. Streaming delta event updates live transcript while busy; Ctrl+C cancels active turn.
	h.Send(store.EventEnvelopeMsg{Event: appport.EventEnvelope{Type: "bot.delta", Text: "Splitting pane now..."}})
	h.Draw()
	if !strings.Contains(h.ViewText(), "Splitting pane now...") {
		t.Fatalf("expected streaming delta in bot overlay:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyCtrlC, 0, tcell.ModCtrl)
	h.DrainCmds(ctx)
	bp.mu.Lock()
	if bp.cancels != 1 {
		bp.mu.Unlock()
		t.Fatalf("expected Ctrl+C while busy to call BotCancel once, got %d", bp.cancels)
	}
	bp.mu.Unlock()

	// 4. Destructive confirmation banner displays BOTH summary and detail (e.g. send_keys payload),
	//    transcript shows pending tool args, and 'y' (Allow) works when input is empty.
	bp.mu.Lock()
	bp.snap.Messages = append(bp.snap.Messages, appport.BotMessage{
		ID:   "m3",
		Role: "assistant",
		Tools: []appport.BotToolCall{{
			ID:     "tc_send",
			Name:   "dodo_send_keys",
			Args:   `{"target":"w1:t1:p1","text":"echo hello-secret-check","enter":true}`,
			Status: "pending_confirm",
		}},
	})
	bp.snap.PendingConfirm = &appport.BotPendingConfirm{
		ID:       "cfm-42",
		ToolName: "dodo_send_keys",
		Summary:  `Send input to pane "w1:t1:p1"`,
		Detail:   `target="w1:t1:p1" enter=true text="echo hello-secret-check"`,
	}
	bp.mu.Unlock()
	h.Send(store.EventEnvelopeMsg{Event: appport.EventEnvelope{Type: "bot.confirm", Detail: "cfm-42", Text: `Send input to pane "w1:t1:p1"`}})
	h.DrainCmds(ctx)
	h.Draw()
	confirmView := h.ViewText()
	for _, want := range []string{
		"Confirm destructive action: dodo_send_keys",
		`Send input to pane "w1:t1:p1"`,
		`echo hello-secret-check`,
		`enter=true`,
	} {
		if !strings.Contains(confirmView, want) {
			t.Fatalf("expected confirm banner/transcript to display %q before approval:\n%s", want, confirmView)
		}
	}
	h.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	h.DrainCmds(ctx)
	bp.mu.Lock()
	if len(bp.confirms) != 1 || bp.confirms[0].ConfirmID != "cfm-42" || !bp.confirms[0].Allow {
		bp.mu.Unlock()
		t.Fatalf("expected Allow confirmation for cfm-42, got %+v", bp.confirms)
	}
	bp.mu.Unlock()

	// 5. /clear command calls BotClear; Esc hides overlay.
	for _, r := range "/clear" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	bp.mu.Lock()
	if bp.clears != 1 {
		bp.mu.Unlock()
		t.Fatalf("expected /clear to call BotClear once, got %d", bp.clears)
	}
	bp.mu.Unlock()

	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if m.ActiveOverlay() != "" {
		t.Fatalf("expected Esc to close bot overlay, got %q", m.ActiveOverlay())
	}
}

func TestBotOverlayUnconfiguredSetupShortcutOpensBotSettings(t *testing.T) {
	ctx := context.Background()
	fb := newFakeBackend()
	bp := &fakeBotPort{
		snap: appport.BotSnapshot{
			Configured: false,
			Enabled:    true,
		},
	}
	m, h, _ := newTestWorkbench(t, fb, func(o *Options) {
		o.Client.Bot = bp
	})

	// Open via ^B b prefix chord.
	sendPrefix(h, tcell.KeyRune, 'b', tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()
	if m.ActiveOverlay() != "bot" {
		t.Fatalf("expected ^B b to open bot overlay, got %q", m.ActiveOverlay())
	}
	if !strings.Contains(h.ViewText(), "Dodo Bot is not configured yet") {
		t.Fatalf("expected unconfigured setup guide:\n%s", h.ViewText())
	}

	// Pressing 'S' closes overlay and queues Settings -> Bot section.
	h.SendKey(tcell.KeyRune, 'S', tcell.ModShift)
	h.DrainCmds(ctx)
	if m.ActiveOverlay() != "" {
		t.Fatalf("expected S shortcut to close bot overlay, got %q", m.ActiveOverlay())
	}
	if m.ops.pendingConfigSection != "section:bot" {
		t.Fatalf("expected pendingConfigSection='section:bot', got %q", m.ops.pendingConfigSection)
	}
	_ = runtime.QuitMsg{}
}

func TestBotOverlayNoDuplicateStreamAndAltBYieldsToRawPane(t *testing.T) {
	ctx := context.Background()
	fb := newFakeBackend()
	bp := &fakeBotPort{
		snap: appport.BotSnapshot{
			Configured: true,
			Enabled:    true,
			Kind:       "openai-chat",
			Model:      "gpt-4o-mini",
			Busy:       true,
			Revision:   5,
			Messages: []appport.BotMessage{
				{ID: "bm_1", Role: "user", Text: "status", Finished: true},
				{ID: "bm_2", Role: "assistant", Text: "Already streamed ", Finished: false},
			},
		},
	}
	m, h, recs := newTestWorkbench(t, fb, func(o *Options) {
		o.Client.Bot = bp
	})

	// 1. When focused pane accepts raw keys (e.g. terminal / composer), bare Alt+B yields to pane,
	//    while ^B b still opens the Dodo Bot overlay.
	fp := m.store.FocusedPane()
	if fp == nil || recs[fp.UID] == nil {
		t.Fatal("missing focused recording pane")
	}
	recs[fp.UID].acceptsRaw = true
	h.SendKey(tcell.KeyRune, 'b', tcell.ModAlt)
	if m.ActiveOverlay() == "bot" {
		t.Fatal("expected bare Alt+B to yield when focused pane accepts raw keys")
	}
	sendPrefix(h, tcell.KeyRune, 'b', tcell.ModNone)
	h.DrainCmds(ctx)
	if m.ActiveOverlay() != "bot" {
		t.Fatalf("expected ^B b to open bot overlay even on raw pane, got %q", m.ActiveOverlay())
	}

	// 2. Unfinished assistant message + incremental bot.delta must render ONE header and merged text (no duplicate).
	h.Send(store.EventEnvelopeMsg{Event: appport.EventEnvelope{Type: "bot.delta", Text: "delta."}})
	h.Draw()
	view := h.ViewText()
	if strings.Count(view, "◆ Dodo Bot") != 1 {
		t.Fatalf("expected single Dodo Bot header during live stream, got:\n%s", view)
	}
	if !strings.Contains(view, "Already streamed delta.") {
		t.Fatalf("expected merged live text, got:\n%s", view)
	}

	// 3. Submitting non-slash text while busy preserves input draft.
	for _, r := range "follow up" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if got := m.bot.input.Value(); got != "follow up" {
		t.Fatalf("expected busy submit to preserve input draft, got %q", got)
	}
	// Clear input and verify Alt+B toggles overlay closed when input is empty.
	m.bot.input.Clear()
	h.SendKey(tcell.KeyRune, 'b', tcell.ModAlt)
	if m.ActiveOverlay() != "" {
		t.Fatalf("expected Alt+B with empty input to close bot overlay, got %q", m.ActiveOverlay())
	}
}
