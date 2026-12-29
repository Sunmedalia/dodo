package app

import (
	"context"
	"strings"
	"sync"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/store"

	"github.com/gdamore/tcell/v3"
)

type fakeBotAdvConfigPort struct {
	fakeConfigPort
	harnesses []appport.EcosystemExternalHarnessInfo
}

func (f *fakeBotAdvConfigPort) InspectEcosystem(context.Context) (appport.EcosystemSnapshot, error) {
	return appport.EcosystemSnapshot{
		ExternalHarnesses: append([]appport.EcosystemExternalHarnessInfo(nil), f.harnesses...),
	}, nil
}
func (f *fakeBotAdvConfigPort) MutateEcosystem(context.Context, appport.EcosystemMutationRequest) (appport.EcosystemSnapshot, error) {
	return f.InspectEcosystem(context.Background())
}
func (f *fakeBotAdvConfigPort) GetBotConfig(context.Context) (appport.BotConfigInfo, error) {
	return appport.BotConfigInfo{}, nil
}
func (f *fakeBotAdvConfigPort) UpdateBotConfig(context.Context, appport.BotConfigUpdateRequest) (appport.BotConfigInfo, error) {
	return appport.BotConfigInfo{}, nil
}
func (f *fakeBotAdvConfigPort) SetBotAPIKey(context.Context, string) (appport.BotConfigInfo, error) {
	return appport.BotConfigInfo{}, nil
}
func (f *fakeBotAdvConfigPort) DeleteBotAPIKey(context.Context) (appport.BotConfigInfo, error) {
	return appport.BotConfigInfo{}, nil
}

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
		o.Client.Config = &fakeBotAdvConfigPort{
			harnesses: []appport.EcosystemExternalHarnessInfo{
				{ID: "claude", Name: "Claude Code", Scope: "user", Detected: true, BinaryPath: "/usr/local/bin/claude", SupportsHook: true, Hooked: true},
				{ID: "codex", Name: "Codex", Scope: "user", Detected: true, BinaryPath: "/usr/local/bin/codex", SupportsHook: true, Hooked: true},
				{ID: "gemini", Name: "Gemini CLI", Scope: "user", Detected: true, BinaryPath: "/usr/local/bin/gemini", SupportsHook: true, Hooked: false},
			},
		}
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

func TestBotFormDropdownHookedOnlyAndSidebarBusySpinner(t *testing.T) {
	botPort := newMockAppBotPort()
	fb := newFakeBackend()
	fb.bot = botPort
	advCfg := &fakeBotAdvConfigPort{
		harnesses: []appport.EcosystemExternalHarnessInfo{
			{ID: "claude", Name: "Claude Code", Scope: "user", Detected: true, BinaryPath: "/usr/local/bin/claude", SupportsHook: true, Hooked: true},
			{ID: "opencode", Name: "OpenCode", Scope: "user", Detected: true, BinaryPath: "/usr/local/bin/opencode", SupportsHook: true, Hooked: true},
			{ID: "gemini", Name: "Gemini CLI", Scope: "user", Detected: true, BinaryPath: "/usr/local/bin/gemini", SupportsHook: true, Hooked: false},
		},
	}
	m, h, _ := newTestWorkbench(t, fb, func(o *Options) {
		o.Client.Config = advCfg
	})
	ctx := context.Background()
	h.DrainCmds(ctx)

	// 1. Open New Bot form: harness field is Dropdown=true with ONLY hooked harnesses.
	m.invalidateLaunchToolsCache()
	if cmd := m.openBotProfileForm(nil); cmd != nil {
		msg := cmd(ctx)
		m.Update(msg)
		h.DrainCmds(ctx)
	}
	var harnessField *kit.FormField
	for i := range m.formModal.Fields {
		if m.formModal.Fields[i].ID == "harness" {
			harnessField = &m.formModal.Fields[i]
			break
		}
	}
	if harnessField == nil || !harnessField.Dropdown {
		t.Fatalf("expected harness field with Dropdown=true, got %+v", harnessField)
	}
	joined := strings.Join(harnessField.Options, ",")
	if !strings.Contains(joined, "claude") || !strings.Contains(joined, "opencode") || strings.Contains(joined, "gemini") {
		t.Fatalf("expected ONLY hooked harnesses (claude, opencode) in dropdown options, got %v", harnessField.Options)
	}

	// Open the harness dropdown, pick "opencode", fill name, and submit.
	for _, r := range "OpenCode Ops" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyTab, 0, tcell.ModNone) // -> driver
	h.SendKey(tcell.KeyTab, 0, tcell.ModNone) // -> harness dropdown
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.SendKey(tcell.KeyDown, 0, tcell.ModNone)  // highlight opencode
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone) // select opencode
	h.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	h.DrainCmds(ctx)

	botPort.mu.Lock()
	var gotUpsert appport.BotProfileUpsertRequest
	if n := len(botPort.upsertReqs); n > 0 {
		gotUpsert = botPort.upsertReqs[n-1]
	}
	botPort.mu.Unlock()
	if gotUpsert.Name != "OpenCode Ops" || gotUpsert.Driver != "harness" || gotUpsert.Harness != "opencode" {
		t.Fatalf("expected dropdown-selected harness opencode, got %+v", gotUpsert)
	}

	// 2. With 0 hooked harnesses, submitting driver=harness shows validation error and allows driver=llm.
	advCfg.harnesses = []appport.EcosystemExternalHarnessInfo{
		{ID: "gemini", Name: "Gemini CLI", Scope: "user", Detected: true, BinaryPath: "/usr/local/bin/gemini", SupportsHook: true, Hooked: false},
	}
	m.invalidateLaunchToolsCache()
	if cmd := m.openBotProfileForm(nil); cmd != nil {
		m.Update(cmd(ctx))
		h.DrainCmds(ctx)
	}
	for _, r := range "Blocked Harness" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	if m.ActiveOverlay() != "form" || !strings.Contains(m.formModal.Error, "No hooked harness") {
		t.Fatalf("expected validation error blocking 0-hooked harness submit, overlay=%q err=%q", m.ActiveOverlay(), m.formModal.Error)
	}
	// Switching driver dropdown to "llm" clears validation and succeeds.
	h.SendKey(tcell.KeyTab, 0, tcell.ModNone) // -> driver dropdown
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.SendKey(tcell.KeyDown, 0, tcell.ModNone)  // llm
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone) // select llm
	h.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	h.DrainCmds(ctx)
	if m.ActiveOverlay() == "form" {
		t.Fatalf("expected driver=llm submit to succeed even with 0 hooked harnesses, err=%q", m.formModal.Error)
	}

	// 3. Busy bot activates needsAnimationTick and renders spinner in Bots sidebar.
	botPort.mu.Lock()
	botPort.bots[1].Busy = true
	botPort.mu.Unlock()
	m.Update(botListLoadedMsg{res: appport.BotListResult{DefaultBotID: "default", Bots: botPort.bots}})
	if !m.needsAnimationTick(nil) {
		t.Fatal("expected needsAnimationTick(nil) == true when a bot is Busy")
	}
	g0 := m.spinnerGlyph()
	h.Draw()
	m.attention.spinIdx++
	if g1 := m.spinnerGlyph(); g1 == g0 {
		t.Fatalf("expected spinnerGlyph to advance on spinIdx increment, stayed %q", g0)
	}
	if !strings.Contains(h.ViewText(), m.spinnerGlyph()) && !strings.Contains(h.ViewText(), "Claude Helper") {
		t.Fatalf("expected Bots sidebar busy row rendered:\n%s", h.ViewText())
	}

	// 4. handleBotEvent updates Busy in-place on phase:/streaming without issuing a BotList RPC, and clears synchronously on bot.done.
	m.bots[1].Busy = false
	if cmd := m.handleBotEvent(appport.EventEnvelope{Type: "bot.updated", BotID: "claude-bot", Detail: "phase:running", Text: "Running claude…"}); cmd != nil {
		t.Fatalf("expected phase:* bot.updated not to schedule BotList RPC when bot is known, got %v", cmd)
	}
	if !m.bots[1].Busy {
		t.Fatal("expected phase:* bot.updated to mark claude-bot Busy in place")
	}
	if cmd := m.handleBotEvent(appport.EventEnvelope{Type: "bot.updated", BotID: "claude-bot", Detail: "streaming"}); cmd != nil {
		t.Fatalf("expected streaming bot.updated not to schedule BotList RPC when bot is known, got %v", cmd)
	}
	if cmd := m.handleBotEvent(appport.EventEnvelope{Type: "bot.done", BotID: "claude-bot"}); cmd == nil {
		t.Fatal("expected bot.done to still schedule authoritative BotList refresh")
	}
	if m.bots[1].Busy {
		t.Fatal("expected bot.done to clear Busy synchronously")
	}
}
