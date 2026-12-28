package app

import (
	"context"
	"strings"
	"sync"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/store"

	"github.com/gdamore/tcell/v3"
)

type mockAppBotPort struct {
	mu           sync.Mutex
	bots         []appport.BotSummary
	defaultBotID string
	snapshots    map[string]appport.BotSnapshot
	setModeReqs  []appport.BotSetModeRequest
	upsertReqs   []appport.BotProfileUpsertRequest
	deleteReqs   []string
	bindReqs     []appport.BotBindPaneRequest
	sendReqs     []appport.BotSendRequest
}

func newMockAppBotPort() *mockAppBotPort {
	return &mockAppBotPort{
		defaultBotID: "default",
		bots: []appport.BotSummary{
			{
				ID:             "default",
				Name:           "Dodo Bot",
				Driver:         "llm",
				Model:          "gpt-4o-mini",
				PermissionMode: appport.BotPermBypass,
				Enabled:        true,
				Configured:     true,
				Default:        true,
			},
			{
				ID:             "claude-bot",
				Name:           "Claude Helper",
				Driver:         "harness",
				Harness:        "claude",
				PermissionMode: appport.BotPermBypass,
				Enabled:        true,
				Configured:     true,
				BackingPaneUID: "pn_bot_pty",
				BackingPaneRef: "w1.t9.p1",
			},
		},
		snapshots: map[string]appport.BotSnapshot{
			"default": {
				BotID:          "default",
				Name:           "Dodo Bot",
				Driver:         "llm",
				Model:          "gpt-4o-mini",
				PermissionMode: appport.BotPermBypass,
				Enabled:        true,
				Configured:     true,
			},
			"claude-bot": {
				BotID:          "claude-bot",
				Name:           "Claude Helper",
				Driver:         "harness",
				Harness:        "claude",
				PermissionMode: appport.BotPermBypass,
				Enabled:        true,
				Configured:     true,
				BackingPaneUID: "pn_bot_pty",
				BackingPaneRef: "w1.t9.p1",
				Messages: []appport.BotMessage{
					{
						ID:   "m1",
						Role: "assistant",
						Text: "# Ready to help\n\n- Connected via **claude** harness",
					},
				},
			},
		},
	}
}

func (p *mockAppBotPort) BotList(context.Context) (appport.BotListResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]appport.BotSummary, len(p.bots))
	copy(out, p.bots)
	return appport.BotListResult{
		DefaultBotID: p.defaultBotID,
		Bots:         out,
	}, nil
}

func (p *mockAppBotPort) BotSnapshot(_ context.Context, botID string) (appport.BotSnapshot, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if botID == "" {
		botID = p.defaultBotID
	}
	if snap, ok := p.snapshots[botID]; ok {
		return snap, nil
	}
	return appport.BotSnapshot{BotID: botID, PermissionMode: appport.BotPermBypass}, nil
}

func (p *mockAppBotPort) BotSend(_ context.Context, req appport.BotSendRequest) (appport.BotActionResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.sendReqs = append(p.sendReqs, req)
	return appport.BotActionResult{OK: true}, nil
}

func (p *mockAppBotPort) BotCancel(context.Context, string) (appport.BotActionResult, error) {
	return appport.BotActionResult{OK: true}, nil
}

func (p *mockAppBotPort) BotClear(context.Context, string) (appport.BotActionResult, error) {
	return appport.BotActionResult{OK: true}, nil
}

func (p *mockAppBotPort) BotRestart(context.Context, string) (appport.BotActionResult, error) {
	return appport.BotActionResult{OK: true}, nil
}

func (p *mockAppBotPort) BotConfirm(context.Context, appport.BotConfirmRequest) (appport.BotActionResult, error) {
	return appport.BotActionResult{OK: true}, nil
}

func (p *mockAppBotPort) BotSetMode(_ context.Context, req appport.BotSetModeRequest) (appport.BotActionResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.setModeReqs = append(p.setModeReqs, req)
	mode := appport.NormalizeBotPermissionMode(req.PermissionMode)
	for i := range p.bots {
		if p.bots[i].ID == req.BotID {
			p.bots[i].PermissionMode = mode
		}
	}
	if snap, ok := p.snapshots[req.BotID]; ok {
		snap.PermissionMode = mode
		p.snapshots[req.BotID] = snap
	}
	snapCopy := p.snapshots[req.BotID]
	return appport.BotActionResult{OK: true, Snapshot: &snapCopy}, nil
}

func (p *mockAppBotPort) BotBindPane(_ context.Context, req appport.BotBindPaneRequest) (appport.BotActionResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.bindReqs = append(p.bindReqs, req)
	return appport.BotActionResult{OK: true}, nil
}

func (p *mockAppBotPort) BotUpsertProfile(_ context.Context, req appport.BotProfileUpsertRequest) (appport.BotListResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.upsertReqs = append(p.upsertReqs, req)
	id := req.ID
	if id == "" {
		id = strings.ToLower(strings.ReplaceAll(req.Name, " ", "-"))
	}
	mode := appport.NormalizeBotPermissionMode(req.PermissionMode)
	sum := appport.BotSummary{
		ID:             id,
		Name:           req.Name,
		Driver:         req.Driver,
		Harness:        req.Harness,
		Model:          req.Model,
		PermissionMode: mode,
		Enabled:        true,
	}
	p.bots = append(p.bots, sum)
	p.snapshots[id] = appport.BotSnapshot{
		BotID:          id,
		Name:           req.Name,
		Driver:         req.Driver,
		Harness:        req.Harness,
		Model:          req.Model,
		PermissionMode: mode,
		Enabled:        true,
	}
	out := make([]appport.BotSummary, len(p.bots))
	copy(out, p.bots)
	return appport.BotListResult{DefaultBotID: p.defaultBotID, Bots: out}, nil
}

func (p *mockAppBotPort) BotDeleteProfile(_ context.Context, botID string) (appport.BotListResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.deleteReqs = append(p.deleteReqs, botID)
	out := make([]appport.BotSummary, 0, len(p.bots))
	for _, b := range p.bots {
		if b.ID != botID {
			out = append(out, b)
		}
	}
	p.bots = out
	return appport.BotListResult{DefaultBotID: p.defaultBotID, Bots: out}, nil
}

func TestBotSidebarMultiBotIsolationAndProfileForm(t *testing.T) {
	botPort := newMockAppBotPort()
	fb := newFakeBackend()
	fb.bot = botPort
	// Add both a PaneBot and a hidden harness backing PTY owned by claude-bot.
	// Note that the backing PTY intentionally simulates ExternalState="approval"
	// and PendingPermissions=1 to prove it never leaks into Agent counts/headers/sidebar.
	fb.snap.Panes = append(fb.snap.Panes,
		appport.PaneInfo{
			PaneID:             40,
			UID:                "pn_bot_pty",
			Ref:                "w1:t9:p1",
			WorkspaceID:        1,
			TabID:              10,
			Kind:               "terminal",
			Title:              "Claude Helper [bot-pty]",
			ExternalAgent:      "claude",
			ExternalState:      "approval",
			PendingPermissions: 1,
			OwnerBotID:         "claude-bot",
			Collapsed:          true,
		},
		appport.PaneInfo{
			PaneID:      41,
			UID:         "pn_bot_pane",
			Ref:         "w1:t3:p1",
			WorkspaceID: 1,
			TabID:       30,
			Kind:        "bot",
			BotID:       "claude-bot",
			Title:       "Claude Helper",
		},
	)
	fb.snap.Workspaces[0].Tabs = append(fb.snap.Workspaces[0].Tabs, appport.TabInfo{
		ID:          30,
		WorkspaceID: 1,
		Index:       3,
		Ref:         "t3",
		Title:       "Claude Helper",
		Layout:      &appport.LayoutNodeSpec{PaneID: 41, PaneUID: "pn_bot_pane"},
	})

	m, h, _ := newTestWorkbench(t, fb, func(o *Options) {
		o.PaneFactory = nil // exercise real defaultPaneFactory -> botpane.Model
	})
	ctx := context.Background()
	h.DrainCmds(ctx)
	h.Draw()

	// 1. Bots section renders multiple configured Bots and BYP mode pills in stacked sidebar.
	view := h.ViewText()
	for _, want := range []string{"Bots", "Dodo Bot", "Claude Helper", "BYP"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected sidebar to render %q:\n%s", want, view)
		}
	}

	// 2. Strict isolation: OwnerBotID backing PTY & PaneBot never enter Agents rows, globalLiveCounts, or Agent Switcher.
	agentRows := m.buildAgentSidebarRows(nil)
	for _, row := range agentRows {
		if row.PaneUID == "pn_bot_pty" || row.PaneUID == "pn_bot_pane" {
			t.Fatalf("agent sidebar rows must exclude bot-owned panes, found %+v", row)
		}
	}
	perms, running, _, _ := m.globalLiveCounts()
	// sampleWorkspaceSnapshot has pn_agent (pending=1, external=approval) -> perms must be 1, NOT 2!
	if perms != 1 || running != 0 {
		t.Fatalf("globalLiveCounts must ignore OwnerBotID backing PTY; got perms=%d running=%d", perms, running)
	}
	m.openAgentSwitcher()
	for _, it := range m.quickOpenPicker.Filtered() {
		if it.Item.ID == "pn_bot_pty" || it.Item.ID == "pn_bot_pane" {
			t.Fatalf("agent switcher must exclude bot panes, found %+v", it)
		}
	}
	m.closeOverlay()

	// Pane header on OwnerBotID backing PTY shows "Bot PTY" and never external agent approval badge.
	hdrInd, hdrOK := m.paneHeaderStatus(appport.PaneInfo{
		UID:                "pn_bot_pty",
		Kind:               "terminal",
		ExternalAgent:      "claude",
		ExternalState:      "approval",
		PendingPermissions: 1,
		OwnerBotID:         "claude-bot",
	}, nil)
	if !hdrOK || hdrInd.Label != "Bot PTY" || hdrInd.Tone != "info" {
		t.Fatalf("backing PTY paneHeaderStatus = (%+v, %v), want Label='Bot PTY' Tone='info' ok=true", hdrInd, hdrOK)
	}

	// 3. Unread tracking on bot.done increments badge when unfocused, and clicking the sidebar Bot row clears it
	//    while focusing pn_bot_pane and loading its markdown transcript + BotBindPane.
	h.Send(store.EventEnvelopeMsg{Event: appport.EventEnvelope{
		Type:  "bot.done",
		BotID: "claude-bot",
		Text:  "Done",
	}})
	if m.botUnread["claude-bot"] != 1 {
		t.Fatalf("expected botUnread[claude-bot] == 1 after unfocused bot.done, got %d", m.botUnread["claude-bot"])
	}
	h.Draw()
	var botRowX, botRowY int
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "sidebar:bot:claude-bot" {
			botRowX, botRowY = tgt.Rect.X+1, tgt.Rect.Y
			break
		}
	}
	if botRowX == 0 && botRowY == 0 {
		t.Fatal("expected sidebar:bot:claude-bot hit target")
	}
	h.SendMouse(botRowX, botRowY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(botRowX, botRowY, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	if m.botUnread["claude-bot"] != 0 {
		t.Fatalf("expected focusing PaneBot to clear botUnread[claude-bot], got %d", m.botUnread["claude-bot"])
	}

	// Hidden Bot backing PTY must NOT appear in Spaces tree or leak warning count into 1:Code tab.
	if strings.Contains(h.ViewText(), "⚠2") || strings.Contains(h.ViewText(), "Claude Help…") {
		t.Fatalf("hidden OwnerBotID backing PTY leaked into Spaces sidebar/tab count:\n%s", h.ViewText())
	}

	// Real PaneBot bound itself to pn_bot_pane and rendered markdown message cleanly.
	h.Draw()
	paneView := h.ViewText()
	if !strings.Contains(paneView, "Ready to help") || !strings.Contains(paneView, "Connected via claude harness") {
		t.Fatalf("expected real PaneBot to render markdown assistant output, got:\n%s", paneView)
	}
	if strings.Contains(paneView, "# Ready") || strings.Contains(paneView, "**claude**") {
		t.Fatalf("expected raw markdown syntax to be rendered cleanly, got:\n%s", paneView)
	}
	botPort.mu.Lock()
	bindCount := len(botPort.bindReqs)
	botPort.mu.Unlock()
	if bindCount == 0 {
		t.Fatal("expected PaneBot initialization to call BotBindPane with self pane UID")
	}

	// 4. Bots '+' creates a new Bot via formBotUpsert.
	var plusX, plusY int
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "sidebar:section:new:1" {
			plusX, plusY = tgt.Rect.X+1, tgt.Rect.Y
			break
		}
	}
	if plusX == 0 && plusY == 0 {
		t.Fatal("expected Bots '+' hit target sidebar:section:new:1")
	}
	h.SendMouse(plusX, plusY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(plusX, plusY, tcell.ButtonNone, tcell.ModNone)
	if m.ActiveOverlay() != "form" {
		t.Fatalf("expected Bots '+' to open form overlay, got %q", m.ActiveOverlay())
	}
	for _, r := range "Codex Ops" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	botPort.mu.Lock()
	upserted := len(botPort.upsertReqs)
	var lastUpsert appport.BotProfileUpsertRequest
	if upserted > 0 {
		lastUpsert = botPort.upsertReqs[upserted-1]
	}
	botPort.mu.Unlock()
	if upserted == 0 || lastUpsert.Name != "Codex Ops" || lastUpsert.PermissionMode != appport.BotPermBypass {
		t.Fatalf("expected BotUpsertProfile for Codex Ops with bypass default, got count=%d req=%+v", upserted, lastUpsert)
	}

	// 5. Sidebar Bot context menu switches permission mode to confirm via UI selection.
	m.openBotSidebarContextMenu(sidebarRow{
		Kind:        sidebarRowBot,
		BotID:       "claude-bot",
		BotDriver:   "harness",
		BotPermMode: appport.BotPermBypass,
		Label:       "Claude Helper",
	}, 10, 10)
	// Navigate down to "Confirm Destructive" and press Enter.
	for i := 0; i < len(m.contextMenu.Items); i++ {
		if m.contextMenu.Selected >= 0 && m.contextMenu.Selected < len(m.contextMenu.Items) && m.contextMenu.Items[m.contextMenu.Selected].ID == "bot:mode:confirm" {
			break
		}
		h.SendKey(tcell.KeyDown, 0, tcell.ModNone)
	}
	if m.contextMenu.Selected < 0 || m.contextMenu.Selected >= len(m.contextMenu.Items) || m.contextMenu.Items[m.contextMenu.Selected].ID != "bot:mode:confirm" {
		t.Fatalf("expected contextMenu selection at bot:mode:confirm, got idx=%d items=%+v", m.contextMenu.Selected, m.contextMenu.Items)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	botPort.mu.Lock()
	modeReqs := append([]appport.BotSetModeRequest(nil), botPort.setModeReqs...)
	botPort.mu.Unlock()
	if len(modeReqs) == 0 || modeReqs[len(modeReqs)-1].PermissionMode != appport.BotPermConfirm {
		t.Fatalf("expected BotSetMode confirm from sidebar context menu, got %+v", modeReqs)
	}

	// 6. Clicking Dodo Bot in sidebar without an existing PaneBot opens a NewTabCmd with Kind="bot" (no modal overlay).
	fb.mu.Lock()
	fb.newTabs = nil
	fb.mu.Unlock()
	h.Draw()
	var defX, defY int
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "sidebar:bot:default" {
			defX, defY = tgt.Rect.X+1, tgt.Rect.Y
			break
		}
	}
	if defX == 0 && defY == 0 {
		t.Fatal("expected sidebar:bot:default hit target")
	}
	h.SendMouse(defX, defY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(defX, defY, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	if m.ActiveOverlay() != "" {
		t.Fatalf("opening bot must not open a modal overlay, got %q", m.ActiveOverlay())
	}
	fb.mu.Lock()
	newTabs := append([]appport.NewTabRequest(nil), fb.newTabs...)
	fb.mu.Unlock()
	if len(newTabs) == 0 || newTabs[len(newTabs)-1].Kind != "bot" || newTabs[len(newTabs)-1].BotID != "default" {
		t.Fatalf("expected NewTabRequest(Kind='bot', BotID='default'), got %+v", newTabs)
	}
}
