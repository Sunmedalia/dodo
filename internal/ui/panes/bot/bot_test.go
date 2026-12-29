package bot

import (
	"context"
	"strings"
	"sync"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"dodo/internal/ui/theme"

	"github.com/gdamore/tcell/v3"
)

type fakeBotPort struct {
	mu       sync.Mutex
	snap     appport.BotSnapshot
	binds    []appport.BotBindPaneRequest
	sends    []appport.BotSendRequest
	modes    []appport.BotSetModeRequest
	confirms []appport.BotConfirmRequest
	cancels  int
	clears   int
	restarts int
}

func (f *fakeBotPort) BotList(context.Context) (appport.BotListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return appport.BotListResult{DefaultBotID: f.snap.BotID}, nil
}

func (f *fakeBotPort) BotSnapshot(_ context.Context, botID string) (appport.BotSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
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
	f.snap.SelfPaneUID = req.SelfPaneUID
	f.snap.SelfPaneRef = req.SelfPaneRef
	f.snap.Revision++
	cp := f.snap
	return appport.BotActionResult{OK: true, Snapshot: &cp}, nil
}

func (f *fakeBotPort) BotUpsertProfile(context.Context, appport.BotProfileUpsertRequest) (appport.BotListResult, error) {
	return appport.BotListResult{}, nil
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
