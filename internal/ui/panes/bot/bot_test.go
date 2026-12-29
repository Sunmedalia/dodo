package bot

import (
	"context"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"dodo/internal/ui/theme"

	"github.com/gdamore/tcell/v3"
)

type fakeBotPort struct {
	mu        sync.Mutex
	snap      appport.BotSnapshot
	snapshots map[string]appport.BotSnapshot
	bots      []appport.BotSummary
	binds     []appport.BotBindPaneRequest
	sends     []appport.BotSendRequest
	modes     []appport.BotSetModeRequest
	confirms  []appport.BotConfirmRequest
	upserts   []appport.BotProfileUpsertRequest
	cancels   int
	clears    int
	restarts  int
}

func (f *fakeBotPort) BotList(context.Context) (appport.BotListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if len(f.bots) > 0 {
		out := append([]appport.BotSummary(nil), f.bots...)
		return appport.BotListResult{DefaultBotID: f.snap.BotID, Bots: out}, nil
	}
	return appport.BotListResult{DefaultBotID: f.snap.BotID}, nil
}

func (f *fakeBotPort) BotSnapshot(_ context.Context, botID string) (appport.BotSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if botID != "" && f.snapshots != nil {
		if sp, ok := f.snapshots[botID]; ok {
			return sp, nil
		}
	}
	cp := f.snap
	if botID != "" {
		cp.BotID = botID
	}
	return cp, nil
}

func (f *fakeBotPort) BotSend(_ context.Context, req appport.BotSendRequest) (appport.BotActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sends = append(f.sends, req)
	f.snap.Busy = true
	f.snap.Revision++
	f.snap.Messages = append(f.snap.Messages,
		appport.BotMessage{ID: "u1", Role: "user", Text: req.Prompt, Finished: true},
		appport.BotMessage{ID: "a1", Role: "assistant", Text: "", Finished: false},
	)
	cp := f.snap
	return appport.BotActionResult{OK: true, Busy: true, Snapshot: &cp}, nil
}

func (f *fakeBotPort) BotCancel(context.Context, string) (appport.BotActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.cancels++
	f.snap.Busy = false
	f.snap.Revision++
	cp := f.snap
	return appport.BotActionResult{OK: true, Snapshot: &cp}, nil
}

func (f *fakeBotPort) BotClear(context.Context, string) (appport.BotActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.clears++
	f.snap.Messages = nil
	f.snap.Revision++
	cp := f.snap
	return appport.BotActionResult{OK: true, Snapshot: &cp}, nil
}

func (f *fakeBotPort) BotRestart(context.Context, string) (appport.BotActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.restarts++
	f.snap.Revision++
	cp := f.snap
	return appport.BotActionResult{OK: true, Snapshot: &cp}, nil
}

func (f *fakeBotPort) BotConfirm(_ context.Context, req appport.BotConfirmRequest) (appport.BotActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.confirms = append(f.confirms, req)
	f.snap.PendingConfirm = nil
	f.snap.Revision++
	cp := f.snap
	return appport.BotActionResult{OK: true, Snapshot: &cp}, nil
}

func (f *fakeBotPort) BotSetMode(_ context.Context, req appport.BotSetModeRequest) (appport.BotActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.modes = append(f.modes, req)
	f.snap.PermissionMode = req.PermissionMode
	f.snap.Revision++
	cp := f.snap
	return appport.BotActionResult{OK: true, Snapshot: &cp}, nil
}

func (f *fakeBotPort) BotBindPane(_ context.Context, req appport.BotBindPaneRequest) (appport.BotActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.binds = append(f.binds, req)
	if req.BotID != "" && f.snapshots != nil {
		if sp, ok := f.snapshots[req.BotID]; ok {
			sp.SelfPaneUID = req.SelfPaneUID
			sp.SelfPaneRef = req.SelfPaneRef
			sp.Revision++
			f.snapshots[req.BotID] = sp
			cp := sp
			return appport.BotActionResult{OK: true, Snapshot: &cp}, nil
		}
	}
	f.snap.SelfPaneUID = req.SelfPaneUID
	f.snap.SelfPaneRef = req.SelfPaneRef
	f.snap.Revision++
	cp := f.snap
	return appport.BotActionResult{OK: true, Snapshot: &cp}, nil
}

func (f *fakeBotPort) BotUpsertProfile(_ context.Context, req appport.BotProfileUpsertRequest) (appport.BotListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.upserts = append(f.upserts, req)
	return appport.BotListResult{DefaultBotID: f.snap.BotID, Bots: append([]appport.BotSummary(nil), f.bots...)}, nil
}

type fakeBotConfigAdv struct {
	harnesses []appport.EcosystemExternalHarnessInfo
}

func (c *fakeBotConfigAdv) GetConfig(context.Context) (appport.ConfigSnapshot, error) {
	return appport.ConfigSnapshot{}, nil
}
func (c *fakeBotConfigAdv) UpdateConfig(context.Context, appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error) {
	return appport.ConfigSnapshot{}, nil
}
func (c *fakeBotConfigAdv) ReloadConfig(context.Context) (appport.ConfigSnapshot, error) {
	return appport.ConfigSnapshot{}, nil
}
func (c *fakeBotConfigAdv) InspectEcosystem(context.Context) (appport.EcosystemSnapshot, error) {
	return appport.EcosystemSnapshot{ExternalHarnesses: c.harnesses}, nil
}
func (c *fakeBotConfigAdv) MutateEcosystem(context.Context, appport.EcosystemMutationRequest) (appport.EcosystemSnapshot, error) {
	return appport.EcosystemSnapshot{}, nil
}
func (c *fakeBotConfigAdv) GetBotConfig(context.Context) (appport.BotConfigInfo, error) {
	return appport.BotConfigInfo{}, nil
}
func (c *fakeBotConfigAdv) UpdateBotConfig(context.Context, appport.BotConfigUpdateRequest) (appport.BotConfigInfo, error) {
	return appport.BotConfigInfo{}, nil
}
func (c *fakeBotConfigAdv) SetBotAPIKey(context.Context, string) (appport.BotConfigInfo, error) {
	return appport.BotConfigInfo{}, nil
}
func (c *fakeBotConfigAdv) DeleteBotAPIKey(context.Context) (appport.BotConfigInfo, error) {
	return appport.BotConfigInfo{}, nil
}

func (f *fakeBotPort) BotDeleteProfile(context.Context, string) (appport.BotListResult, error) {
	return appport.BotListResult{}, nil
}

func runBatchCmd(m *Model, cmd runtime.Cmd, ctx pane.Context) {
	if cmd == nil {
		return
	}
	msg := cmd(context.Background())
	switch batch := msg.(type) {
	case runtime.BatchMsg:
		for _, sub := range batch {
			runBatchCmd(m, sub, ctx)
		}
	case nil:
	default:
		next := m.Update(msg, ctx)
		runBatchCmd(m, next, ctx)
	}
}

func TestPaneBotSelfBindMarkdownModeCycleAndSlashCommands(t *testing.T) {
	port := &fakeBotPort{
		snap: appport.BotSnapshot{
			BotID:          "codex-ops",
			Name:           "Codex Ops",
			Driver:         "harness",
			Harness:        "codex",
			Configured:     true,
			Enabled:        true,
			PermissionMode: appport.BotPermBypass,
			BackingPaneUID: "pn_back_1",
			BackingPaneRef: "w1:t1:p99",
			Messages: []appport.BotMessage{
				{ID: "m1", Role: "user", Text: "show workspace status", Finished: true},
				{
					ID: "m2", Role: "assistant", Finished: true,
					Tools: []appport.BotToolCall{{ID: "t1", Name: "dodo_list", Status: "done"}},
					Text:  "## Workbench\n\n- **w1** is idle\n\n```go\nfmt.Println(\"ok\")\n```",
				},
			},
		},
	}

	var hostActions []pane.HostAction
	m := New("pn_bot_ui", 1, port)
	m.SetBotID("codex-ops")
	ctx := pane.Context{
		PaneID:      5,
		PaneUID:     "pn_bot_ui",
		PaneRef:     "w1:t2:p5",
		WorkspaceID: 1,
		Focused:     true,
		Width:       80,
		Height:      24,
		Theme:       theme.DarkTheme(),
		HostAction: func(act pane.HostAction) {
			hostActions = append(hostActions, act)
		},
	}

	// Initial update binds self-pane coordinates and loads snapshot.
	initCmd := m.Update(runtime.ResizeMsg{Width: 80, Height: 24}, ctx)
	runBatchCmd(m, initCmd, ctx)

	port.mu.Lock()
	if len(port.binds) != 1 || port.binds[0].SelfPaneUID != "pn_bot_ui" || port.binds[0].SelfPaneRef != "w1:t2:p5" {
		t.Fatalf("expected self-pane bind on Update, got %+v", port.binds)
	}
	port.mu.Unlock()

	// Render view and verify top bar + Markdown body + self ref appear cleanly.
	surf := render.NewBufferSurface(80, 24)
	canvas := render.NewCanvas(surf)
	hits := render.NewHitMap()
	m.View(canvas, hits, ctx)
	screen := surf.String()
	for _, want := range []string{"Codex Ops", "BYPASS", "Terminal", "Workbench", "w1 is idle", `fmt.Println("ok")`, "dodo_list"} {
		if !strings.Contains(screen, want) {
			t.Fatalf("expected %q in rendered PaneBot view, got:\n%s", want, screen)
		}
	}

	// Clicking mode pill cycles bypass -> confirm -> read-only.
	var modeTarget render.HitTarget
	foundMode := false
	for _, ht := range hits.Targets() {
		if ht.ID == m.btnID("mode") {
			modeTarget = ht
			foundMode = true
			break
		}
	}
	if !foundMode {
		t.Fatalf("expected mode button hit target in %v", hits.Targets())
	}
	m.lastMouseBtns = 0
	cmd := m.Update(runtime.MouseMsg{EventMouse: tcell.NewEventMouse(modeTarget.Rect.X, modeTarget.Rect.Y, tcell.ButtonPrimary, 0)}, ctx)
	runBatchCmd(m, cmd, ctx)
	if m.effectivePermissionMode() != appport.BotPermConfirm {
		t.Fatalf("after 1st mode click want confirm, got %q", m.effectivePermissionMode())
	}

	// Slash commands: /terminal triggers toggle_bot_terminal, /restart calls BotRestart.
	cmd = m.handleSubmit("/terminal", ctx)
	if cmd != nil {
		runBatchCmd(m, cmd, ctx)
	}
	if len(hostActions) != 1 || hostActions[0].Kind != "toggle_bot_terminal" || hostActions[0].Target != "pn_back_1" {
		t.Fatalf("expected toggle_bot_terminal HostAction, got %+v", hostActions)
	}

	cmd = m.handleSubmit("/restart", ctx)
	runBatchCmd(m, cmd, ctx)
	port.mu.Lock()
	if port.restarts != 1 {
		t.Fatalf("expected BotRestart called once, got %d", port.restarts)
	}
	port.mu.Unlock()
}

func TestPaneBotStreamingDeltaAndConfirm(t *testing.T) {
	port := &fakeBotPort{
		snap: appport.BotSnapshot{
			BotID:          "default",
			Name:           "Dodo Bot",
			Driver:         "llm",
			Kind:           "openai-chat",
			Model:          "gpt-4o-mini",
			Configured:     true,
			Enabled:        true,
			PermissionMode: appport.BotPermConfirm,
		},
	}
	m := New("pn_bot_2", 1, port)
	ctx := pane.Context{PaneUID: "pn_bot_2", PaneRef: "w1:t1:p2", Focused: true, Theme: theme.DarkTheme()}
	runBatchCmd(m, m.Update(runtime.ResizeMsg{Width: 72, Height: 20}, ctx), ctx)

	// Send prompt -> creates streaming assistant placeholder.
	runBatchCmd(m, m.handleSubmit("status report", ctx), ctx)
	if len(port.sends) != 1 || port.sends[0].SelfPaneUID != "pn_bot_2" || port.sends[0].SelfPaneRef != "w1:t1:p2" {
		t.Fatalf("unexpected BotSend args: %+v", port.sends)
	}

	// Stream partial Markdown delta for matching BotID; mismatching BotID must be ignored.
	m.Update(store.EventEnvelopeMsg{Event: appport.EventEnvelope{Type: "bot.delta", BotID: "other", Text: "IGNORE"}}, ctx)
	m.Update(store.EventEnvelopeMsg{Event: appport.EventEnvelope{Type: "bot.delta", BotID: "default", Text: "### Live\n- **ok**"}}, ctx)

	surf := render.NewBufferSurface(72, 20)
	canvas := render.NewCanvas(surf)
	m.View(canvas, render.NewHitMap(), ctx)
	if out := surf.String(); !strings.Contains(out, "Live") || strings.Contains(out, "IGNORE") {
		t.Fatalf("unexpected streaming output:\n%s", out)
	}

	// PendingConfirm banner + 'y' shortcut.
	port.mu.Lock()
	port.snap.PendingConfirm = &appport.BotPendingConfirm{ID: "cf_7", ToolName: "dodo_kill_workspace", Summary: "Kill w2"}
	port.mu.Unlock()
	runBatchCmd(m, m.loadSnapshotCmd("default"), ctx)

	cmd := m.Update(runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyRune, "y", 0)}, ctx)
	runBatchCmd(m, cmd, ctx)
	port.mu.Lock()
	if len(port.confirms) != 1 || !port.confirms[0].Allow || port.confirms[0].ConfirmID != "cf_7" {
		t.Fatalf("expected confirm allow cf_7, got %+v", port.confirms)
	}
	port.mu.Unlock()
}

func TestBotModeWaitsForServerAndRejectsTypos(t *testing.T) {
	port := &fakeBotPort{}
	m := New("pn_bot", 1, port)
	m.snap.PermissionMode = "read-only"
	ctx := pane.Context{}
	if appport.NormalizeBotPermissionMode("read-onyl") == "bypass" {
		t.Fatal("typo elevated permissions")
	}
	cmd := m.setModeCmd("bypass", true)
	if cmd == nil || m.effectivePermissionMode() != "read-only" {
		t.Fatal("mode changed before acknowledgement")
	}
	m.composer.Insert("draft")
	if m.handleKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone), ctx) != nil || m.composer.Empty() {
		t.Fatal("submitted draft while mode change pending")
	}
	m.Update(botActionMsg{op: "mode", err: context.Canceled}, ctx)
	if m.modePending || m.effectivePermissionMode() != "read-only" {
		t.Fatal("failed write changed mode")
	}
	runBatchCmd(m, m.sendCmd("test"), ctx)
	if len(port.sends) != 1 || port.sends[0].PermissionMode != "" {
		t.Fatal("UI overrode server permission mode")
	}
}

func TestPaneBotSlashPopupAutocompleteSwitchAndPassthrough(t *testing.T) {
	port := &fakeBotPort{
		snap: appport.BotSnapshot{
			BotID:          "bot-a",
			Revision:       10,
			Name:           "Bot A",
			Driver:         "harness",
			Harness:        "claude",
			Configured:     true,
			Enabled:        true,
			PermissionMode: appport.BotPermBypass,
		},
		snapshots: map[string]appport.BotSnapshot{
			"bot-a": {BotID: "bot-a", Revision: 10, Name: "Bot A", Driver: "harness", Harness: "claude", Configured: true, Enabled: true, PermissionMode: appport.BotPermBypass},
			"bot-b": {BotID: "bot-b", Revision: 1, Name: "Bot B", Driver: "harness", Harness: "codex", Configured: true, Enabled: true, PermissionMode: appport.BotPermConfirm, Messages: []appport.BotMessage{{ID: "m1", Role: "assistant", Text: "Bot B Ready", Finished: true}}},
		},
		bots: []appport.BotSummary{
			{ID: "bot-a", Name: "Bot A", Driver: "harness", Harness: "claude", Enabled: true, Configured: true},
			{ID: "bot-b", Name: "Bot B", Driver: "harness", Harness: "codex", Enabled: true, Configured: true},
		},
	}
	cfgAdv := &fakeBotConfigAdv{
		harnesses: []appport.EcosystemExternalHarnessInfo{
			{ID: "claude", Name: "Claude Code", BinaryPath: "/usr/local/bin/claude", SupportsHook: true, Hooked: true},
			{ID: "codex", Name: "Codex", BinaryPath: "/usr/local/bin/codex", SupportsHook: true, Hooked: true},
			{ID: "gemini", Name: "Gemini", BinaryPath: "/usr/local/bin/gemini", SupportsHook: true, Hooked: false},
		},
	}

	m := New("pn_slash", 1, port)
	m.SetConfigPort(cfgAdv)
	m.SetBotID("bot-a")
	ctx := pane.Context{PaneUID: "pn_slash", PaneRef: "w1:t1:p1", Focused: true, Width: 84, Height: 26, Theme: theme.DarkTheme()}
	runBatchCmd(m, m.Update(runtime.ResizeMsg{Width: 84, Height: 26}, ctx), ctx)

	// 1. Typing '/' opens grouped popup; Esc dismisses; moving cursor does NOT reopen it.
	runBatchCmd(m, m.Update(runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyRune, "/", 0)}, ctx), ctx)
	if !m.popupOpen || len(m.popupItems) < 5 {
		t.Fatalf("expected '/' to open grouped popup, open=%v len=%d", m.popupOpen, len(m.popupItems))
	}
	surf := render.NewBufferSurface(84, 26)
	m.View(render.NewCanvas(surf), render.NewHitMap(), ctx)
	if !strings.Contains(surf.String(), "Bot & Harness") || !strings.Contains(surf.String(), "Commands (/)") {
		t.Fatalf("expected grouped command popup rendered:\n%s", surf.String())
	}
	m.Update(runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyEsc, "", 0)}, ctx)
	if m.popupOpen {
		t.Fatal("expected Esc to close slash popup")
	}
	m.Update(runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyLeft, "", 0)}, ctx)
	if m.popupOpen {
		t.Fatal("expected cursor movement not to reopen dismissed popup")
	}

	// 2. Typing '/mod' ranks shorter prefix '/mode' ahead of '/model'; Tab enters 2nd-level arg completion; Down + Enter executes '/mode confirm'.
	m.composer.Clear()
	for _, r := range "/mod" {
		m.Update(runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyRune, string(r), 0)}, ctx)
	}
	if !m.popupOpen || m.popupItems[0].insert != "/mode " {
		t.Fatalf("expected top match /mode for '/mod', got open=%v items=%+v", m.popupOpen, m.popupItems)
	}
	m.Update(runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyTab, "", 0)}, ctx)
	if !m.popupOpen || !m.popupArgMode || m.composer.FullText() != "/mode " {
		t.Fatalf("expected Tab on /mode to enter 2nd-level arg popup, open=%v arg=%v val=%q", m.popupOpen, m.popupArgMode, m.composer.FullText())
	}
	m.Update(runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyDown, "", 0)}, ctx) // highlight confirm
	cmd := m.Update(runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyEnter, "", 0)}, ctx)
	runBatchCmd(m, cmd, ctx)
	port.mu.Lock()
	modeCount := len(port.modes)
	lastMode := ""
	if modeCount > 0 {
		lastMode = port.modes[modeCount-1].PermissionMode
	}
	port.mu.Unlock()
	if modeCount == 0 || lastMode != appport.BotPermConfirm {
		t.Fatalf("expected /mode confirm execution, modes=%+v", port.modes)
	}

	// 3. Typing '/new ' shows ONLY hooked harnesses (claude, codex; excludes unhooked gemini).
	m.composer.Clear()
	for _, r := range "/new " {
		m.Update(runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyRune, string(r), 0)}, ctx)
	}
	if !m.popupOpen || !m.popupArgMode {
		t.Fatalf("expected /new arg popup, open=%v arg=%v", m.popupOpen, m.popupArgMode)
	}
	var argVals []string
	for _, it := range m.popupItems {
		argVals = append(argVals, strings.TrimSpace(it.insert))
	}
	if got := strings.Join(argVals, ","); !strings.Contains(got, "claude") || !strings.Contains(got, "codex") || strings.Contains(got, "gemini") {
		t.Fatalf("expected /new popup to filter to hooked harnesses only, got %v", argVals)
	}

	// 4. Clicking direct-run popup item (/clear) executes it immediately.
	m.composer.Clear()
	for _, r := range "/clear" {
		m.Update(runtime.KeyMsg{EventKey: tcell.NewEventKey(tcell.KeyRune, string(r), 0)}, ctx)
	}
	surf2 := render.NewBufferSurface(84, 26)
	hits2 := render.NewHitMap()
	m.View(render.NewCanvas(surf2), hits2, ctx)
	var popupHit render.HitTarget
	for _, ht := range hits2.Targets() {
		if strings.HasPrefix(ht.ID, "pn_slash:popup:") {
			popupHit = ht
			break
		}
	}
	if popupHit.Rect.W == 0 {
		t.Fatal("expected popup hit target for /clear")
	}
	m.lastMouseBtns = 0
	cmd = m.Update(runtime.MouseMsg{EventMouse: tcell.NewEventMouse(popupHit.Rect.X+1, popupHit.Rect.Y, tcell.ButtonPrimary, 0)}, ctx)
	runBatchCmd(m, cmd, ctx)
	port.mu.Lock()
	clears := port.clears
	port.mu.Unlock()
	if clears != 1 {
		t.Fatalf("expected popup click on /clear to run BotClear, clears=%d", clears)
	}

	// 5. Unknown slash command (/compact) passes through to BotSend.
	runBatchCmd(m, m.handleSubmit("/compact", ctx), ctx)
	port.mu.Lock()
	sentLast := port.sends[len(port.sends)-1].Prompt
	port.mu.Unlock()
	if sentLast != "/compact" {
		t.Fatalf("expected unknown /compact forwarded to BotSend, got %q", sentLast)
	}

	// 6. '/bot bot-b' resets snap revision so lower-revision snapshot (Rev=1 < Rev=10) still loads.
	m.snap.Revision = 10
	runBatchCmd(m, m.handleSubmit("/bot bot-b", ctx), ctx)
	if m.BotID() != "bot-b" || len(m.snap.Messages) == 0 || m.snap.Messages[0].Text != "Bot B Ready" {
		t.Fatalf("expected /bot bot-b to reset snap & load revision 1 snapshot, got id=%q snap=%+v", m.BotID(), m.snap)
	}
}

func TestPaneBotRuntimeStatusSpinnerPhaseAndElapsed(t *testing.T) {
	port := &fakeBotPort{
		snap: appport.BotSnapshot{
			BotID:          "codex-bot",
			Name:           "Codex",
			Driver:         "harness",
			Harness:        "codex",
			Configured:     true,
			Enabled:        true,
			PermissionMode: appport.BotPermBypass,
		},
	}
	m := New("pn_status", 1, port)
	m.SetBotID("codex-bot")
	ctx := pane.Context{PaneUID: "pn_status", PaneRef: "w1:t1:p1", Focused: true, Width: 84, Height: 24, Theme: theme.DarkTheme()}
	runBatchCmd(m, m.Update(runtime.ResizeMsg{Width: 84, Height: 24}, ctx), ctx)

	start := time.Date(2026, 12, 29, 10, 0, 0, 0, time.UTC)
	m.Update(runtime.FrameTickMsg{Now: start}, ctx)
	runBatchCmd(m, m.handleSubmit("check repo", ctx), ctx)
	m.runStartedAt = start

	// Backend phase update arrives + clock advances 5s across ticks.
	m.Update(store.EventEnvelopeMsg{Event: appport.EventEnvelope{
		Type:   "bot.updated",
		BotID:  "codex-bot",
		Detail: "phase:waiting_reply",
		Text:   "Waiting for codex…",
	}}, ctx)
	g0 := m.spinnerGlyph(false)
	m.Update(runtime.FrameTickMsg{Now: start.Add(5 * time.Second)}, ctx)
	g1 := m.spinnerGlyph(false)
	if g0 == g1 {
		t.Fatalf("expected spinner glyph to animate across FrameTickMsg, stayed %q", g0)
	}

	ind := m.StatusIndicator()
	if ind.Tone != "info" || !strings.Contains(ind.Label, "running 5s") {
		t.Fatalf("unexpected busy StatusIndicator: %+v", ind)
	}

	surf := render.NewBufferSurface(84, 24)
	m.View(render.NewCanvas(surf), render.NewHitMap(), ctx)
	view := surf.String()
	for _, want := range []string{"Running 5s", "Waiting for codex…", "(5s)", "^C stop"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected %q in running PaneBot view:\n%s", want, view)
		}
	}

	// bot.done clears busy status bar cleanly.
	port.mu.Lock()
	port.snap.Busy = false
	port.snap.Revision++
	port.snap.Messages[1].Finished = true
	port.snap.Messages[1].Text = "Done."
	port.mu.Unlock()
	runBatchCmd(m, m.Update(store.EventEnvelopeMsg{Event: appport.EventEnvelope{
		Type:  "bot.done",
		BotID: "codex-bot",
	}}, ctx), ctx)
	if m.isBusy() {
		t.Fatal("expected bot.done to clear busy state")
	}
	if indDone := m.StatusIndicator(); indDone.Tone != "success" {
		t.Fatalf("expected StatusIndicator tone=success after done, got %+v", indDone)
	}

	// Regression checks:
	// 1. /mode typo is rejected client-side without silently coercing to confirm.
	port.mu.Lock()
	modeCountBefore := len(port.modes)
	port.mu.Unlock()
	if cmd := m.handleSubmit("/mode read-onyl", ctx); cmd != nil {
		t.Fatalf("expected invalid /mode arg rejected locally, got non-nil cmd")
	}
	if !strings.Contains(m.noticeText, "Usage: /mode") {
		t.Fatalf("expected /mode usage warning, got %q", m.noticeText)
	}
	port.mu.Lock()
	if len(port.modes) != modeCountBefore {
		t.Fatalf("expected invalid /mode not to call BotSetMode, calls went from %d to %d", modeCountBefore, len(port.modes))
	}
	port.mu.Unlock()

	// 2. Stale snap.LastError is cleared on sendCmd, inflight bind error preserves m.sending/livePhase, and busy status bar stays visible.
	m.snap.LastError = "old error from previous turn"
	sendCmd := m.sendCmd("new turn")
	if sendCmd == nil {
		t.Fatal("expected non-nil sendCmd")
	}
	m.runStartedAt = start
	if m.snap.LastError != "" {
		t.Fatalf("expected sendCmd to clear stale snap.LastError, got %q", m.snap.LastError)
	}
	m.Update(botActionMsg{op: "bind", botID: "codex-bot", err: context.Canceled}, ctx)
	if !m.sending || m.livePhase == "" {
		t.Fatalf("expected unrelated bind action not to clear active sending=%v phase=%q", m.sending, m.livePhase)
	}
	m.errText = ""
	runBatchCmd(m, sendCmd, ctx)
	surfBusy := render.NewBufferSurface(84, 24)
	m.View(render.NewCanvas(surfBusy), render.NewHitMap(), ctx)
	if !strings.Contains(surfBusy.String(), "^C stop") {
		t.Fatalf("expected running strip shown when busy:\n%s", surfBusy.String())
	}

	// 3. LLM Bot with Usage renders CACHE XX% badge in top bar.
	mLLM := New("pn_cache", 1, &fakeBotPort{
		snap: appport.BotSnapshot{
			BotID:          "default",
			Name:           "Dodo Bot",
			Driver:         "llm",
			Kind:           "anthropic",
			Model:          "claude-sonnet-4-5",
			Configured:     true,
			Enabled:        true,
			PermissionMode: appport.BotPermBypass,
			Usage: &appport.BotUsage{
				Requests:         2,
				InputTokens:      150,
				CacheReadTokens:  800,
				CacheWriteTokens: 50,
				OutputTokens:     40,
			},
		},
	})
	runBatchCmd(mLLM, mLLM.Update(runtime.ResizeMsg{Width: 84, Height: 24}, ctx), ctx)
	surfCache := render.NewBufferSurface(84, 24)
	mLLM.View(render.NewCanvas(surfCache), render.NewHitMap(), ctx)
	if !strings.Contains(surfCache.String(), "CACHE 80%") {
		t.Fatalf("expected CACHE 80%% badge in LLM PaneBot top bar:\n%s", surfCache.String())
	}
}
