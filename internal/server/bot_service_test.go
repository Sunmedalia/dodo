package server

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/bot"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/core/hookctrl"
	"dodo/internal/daemon"
	"dodo/internal/llm"
	"dodo/internal/server/muxrpc"
	"dodo/internal/terminal"
)

type scriptedBotProvider struct {
	step int
}

func (p *scriptedBotProvider) ID() string   { return "test-bot" }
func (p *scriptedBotProvider) Kind() string { return "openai-chat" }
func (p *scriptedBotProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{}
}

func (p *scriptedBotProvider) Stream(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
	p.step++
	if p.step == 1 {
		emit(llm.StreamEvent{
			Kind:       llm.EventToolCallDone,
			ToolCallID: "tc_1",
			ToolName:   "dodo_list",
			Args:       json.RawMessage(`{}`),
		})
		return llm.Usage{}, "tool_use", nil
	}
	emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "Found 1 active workspace."})
	return llm.Usage{}, "end_turn", nil
}

func TestBotServiceEndToEndRPCAndEvents(t *testing.T) {
	ctx := context.Background()
	cfg := config.Default()
	cfg.Bot.Model = "test-model"

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        t.TempDir(),
		Config:      cfg,
		DaemonID:    "d-bot-test",
		SkipTermPTY: true,
	})
	defer mgr.Close()

	disp := NewControlDispatcher(mgr)
	if _, err := disp.wb.WorkbenchSetBotAPIKey(ctx, "sk-bot-unit"); err != nil {
		t.Fatalf("WorkbenchSetBotAPIKey: %v", err)
	}
	provider := &scriptedBotProvider{}
	disp.SetBotService(NewBotServiceWithProviderFactory(disp, func(config.BotConfig, string) (llm.Provider, error) {
		return provider, nil
	}))

	// Subscribe to bot.* events before sending.
	local := &localAppClient{m: mgr, disp: disp}
	evCh, unsub, err := local.SubscribeEvents(ctx, appport.SubscribeRequest{
		Types: []string{"bot.delta", "bot.tool", "bot.done", "bot.error"},
	})
	if err != nil {
		t.Fatalf("SubscribeEvents: %v", err)
	}
	defer unsub()

	// Dispatch mux.bot.send through ControlDispatcher RPC router.
	sendPayload, _ := json.Marshal(daemon.MuxBotSendRequest{Prompt: "how many workspaces exist?"})
	rawRes, err := disp.HandleControlRPC(ctx, daemon.ActionMuxBotSend, sendPayload)
	if err != nil {
		t.Fatalf("ActionMuxBotSend: %v", err)
	}
	var sendRes daemon.MuxBotActionResult
	if err := json.Unmarshal(rawRes, &sendRes); err != nil || !sendRes.OK {
		t.Fatalf("unexpected send response: %s (%v)", string(rawRes), err)
	}

	var gotDelta, gotTool, gotDone bool
	deadline := time.After(5 * time.Second)
	for !gotDone {
		select {
		case ev := <-evCh:
			switch ev.Type {
			case "bot.delta":
				if ev.Text != "" {
					gotDelta = true
				}
			case "bot.tool":
				gotTool = true
			case "bot.done":
				gotDone = true
			case "bot.error":
				t.Fatalf("unexpected bot.error event: %+v", ev)
			}
		case <-deadline:
			t.Fatal("timed out waiting for bot.done event")
		}
	}
	if !gotDelta || !gotTool {
		t.Fatalf("expected bot.delta and bot.tool events, got delta=%v tool=%v", gotDelta, gotTool)
	}

	// Verify mux.bot.snapshot RPC returns the completed turn and tool call record.
	rawSnap, err := disp.HandleControlRPC(ctx, daemon.ActionMuxBotSnapshot, nil)
	if err != nil {
		t.Fatalf("ActionMuxBotSnapshot: %v", err)
	}
	var snap daemon.MuxBotSnapshot
	if err := json.Unmarshal(rawSnap, &snap); err != nil {
		t.Fatalf("unmarshal snapshot: %v", err)
	}
	if !snap.Configured || snap.Busy || len(snap.Messages) != 2 {
		t.Fatalf("unexpected bot snapshot: %+v", snap)
	}
	if snap.Messages[1].Text != "Found 1 active workspace." || len(snap.Messages[1].Tools) != 1 ||
		snap.Messages[1].Tools[0].Name != "dodo_list" || snap.Messages[1].Tools[0].Status != "done" || snap.Messages[1].Tools[0].IsError {
		t.Fatalf("unexpected assistant message: %+v", snap.Messages[1])
	}

	// Verify mux.bot.clear resets history.
	if _, err := disp.HandleControlRPC(ctx, daemon.ActionMuxBotClear, nil); err != nil {
		t.Fatalf("ActionMuxBotClear: %v", err)
	}
	snapAfter, err := local.BotSnapshot(ctx, "")
	if err != nil || len(snapAfter.Messages) != 0 {
		t.Fatalf("expected cleared bot messages, got %+v err=%v", snapAfter.Messages, err)
	}
}

func TestBotConfigUpdateRespectsPersistFalseAndGlobalIsolation(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	globalPath := filepath.Join(tmp, "config.json")
	if err := os.WriteFile(globalPath, []byte(`{"bot":{"model":"global-model","maxSteps":20}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.FilePath = globalPath
	// Simulate trusted project override in memory ("project-model") on top of global ("global-model").
	cfg.Bot.Model = "project-model"
	cfg.Bot.MaxSteps = 20

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        tmp,
		Config:      cfg,
		DaemonID:    "d-bot-cfg",
		SkipTermPTY: true,
	})
	defer mgr.Close()
	disp := NewControlDispatcher(mgr)
	defer disp.Close()

	// 1. Persist: false API key update must NOT write .bot-secret.json on disk.
	memKey := "sk-ephemeral-mem-only"
	info, err := disp.wb.WorkbenchUpdateBotConfig(ctx, appport.BotConfigUpdateRequest{
		APIKey:  &memKey,
		Persist: false,
	})
	if err != nil || !info.HasAPIKey {
		t.Fatalf("Persist:false API key update failed: info=%+v err=%v", info, err)
	}
	if _, statErr := os.Stat(config.BotSecretPath(globalPath)); !os.IsNotExist(statErr) {
		t.Fatalf("expected no .bot-secret.json written on Persist:false, statErr=%v", statErr)
	}
	if got := mgr.Config().BotAPIKey; got != memKey {
		t.Fatalf("expected WorkspaceManager Config.BotAPIKey synced, got %q", got)
	}

	// 2. Persist: true update of MaxSteps must NOT leak project override "project-model" into global config.json.
	newSteps := 35
	if _, err := disp.wb.WorkbenchUpdateBotConfig(ctx, appport.BotConfigUpdateRequest{
		MaxSteps: &newSteps,
		Persist:  true,
	}); err != nil {
		t.Fatalf("Persist:true MaxSteps update failed: %v", err)
	}
	reloadedGlobal, err := config.LoadWithOptions(config.LoadOptions{
		GlobalPath:   globalPath,
		SkipEnvLayer: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if reloadedGlobal.Bot.Model != "global-model" || reloadedGlobal.Bot.MaxSteps != 35 {
		t.Fatalf("global config leaked project override or missed patch: %+v", reloadedGlobal.Bot)
	}
}

func TestBotServiceWaitTimeoutPreservesTailAndProfileCRUD(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	globalPath := filepath.Join(tmp, "config.json")
	if err := os.WriteFile(globalPath, []byte(`{"bot":{"model":"default-model"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := config.Default()
	cfg.FilePath = globalPath
	cfg.Bot.Model = "default-model"

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        tmp,
		Config:      cfg,
		DaemonID:    "d-bot-crud",
		SkipTermPTY: true,
	})
	defer mgr.Close()
	disp := NewControlDispatcher(mgr)
	defer disp.Close()
	local := &localAppClient{m: mgr, disp: disp}

	// 1. WaitPane timeout via bot adapter returns err == nil + TimedOut == true + preserved State/PaneRef.
	adapter := &botWorkbenchAdapter{disp: disp, local: local}
	wres, err := adapter.WaitPane(ctx, bot.WaitPaneRequest{
		Match:     "definitely-never-matches-anything",
		TimeoutMs: 120,
		LastLines: 20,
	})
	if err != nil {
		t.Fatalf("adapter.WaitPane should return TimedOut instead of discarding TailText, got err=%v", err)
	}
	if !wres.TimedOut || wres.Reason != "timeout" || wres.PaneRef == "" {
		t.Fatalf("unexpected timeout wait result: %+v", wres)
	}

	// 2. BotList starts with default Bot in bypass mode.
	list, err := local.BotList(ctx)
	if err != nil || len(list.Bots) != 1 || list.Bots[0].PermissionMode != appport.BotPermBypass {
		t.Fatalf("unexpected initial BotList: %+v err=%v", list, err)
	}

	// 3. Upsert custom harness Bot + custom LLM Bot with secret key.
	list, err = local.BotUpsertProfile(ctx, appport.BotProfileUpsertRequest{
		ID:             "codex-ops",
		Name:           "Codex Ops",
		Driver:         "harness",
		Harness:        "codex",
		PermissionMode: "bypass",
	})
	if err != nil || len(list.Bots) != 2 {
		t.Fatalf("BotUpsertProfile harness failed: %+v err=%v", list, err)
	}

	// 4. Persist permission mode switch on custom bot.
	res, err := local.BotSetMode(ctx, appport.BotSetModeRequest{
		BotID:          "codex-ops",
		PermissionMode: "confirm",
		Persist:        true,
	})
	if err != nil || res.Snapshot == nil || res.Snapshot.PermissionMode != "confirm" {
		t.Fatalf("BotSetMode failed: %+v err=%v", res, err)
	}

	// 5. Verify hidden OwnerBotID backing pane isolation from agents, PS, group candidates & untargeted inbox hooks.
	botPty, err := disp.k.SplitPane(core.KernelSplitOptions{
		Target: "w1:t1:p1",
		Kind:   core.PaneTerminal,
		TermOpts: core.KernelTerminalSpawnOpts{
			OwnerBotID:    "codex-ops",
			ManagedHidden: true,
			Title:         "Bot: Codex Ops",
		},
	})
	if err != nil {
		t.Fatalf("SplitPane ManagedHidden OwnerBotID: %v", err)
	}
	// Fire targeted hook telemetry at the Bot PTY: should tag BotID on event and NOT spam human inbox.
	hookRes, err := disp.ProcessExternalHook(ctx, muxrpc.HookRequest{
		Agent:   "codex",
		Event:   "Stop",
		Target:  botPty.UID,
		Message: "finished",
	})
	if err != nil || hookRes.PaneID != botPty.PaneID || hookRes.InboxID != 0 {
		t.Fatalf("unexpected bot PTY hook result (want no human inbox spam): %+v err=%v", hookRes, err)
	}
	wsList := disp.ListWorkspacesDomain(muxrpc.ListRequest{})
	if wsList.TotalAgents != 0 {
		t.Fatalf("OwnerBotID backing PTY leaked into TotalAgents=%d", wsList.TotalAgents)
	}
	psRes, err := local.WorkspacePS(ctx, false, false)
	if err != nil || len(psRes.Workspaces) == 0 || psRes.Workspaces[0].ActiveAgents != 0 {
		t.Fatalf("OwnerBotID backing PTY leaked into WorkspacePS: %+v err=%v", psRes, err)
	}

	// 6. Delete custom Bot profile removes it cleanly.
	afterDel, err := local.BotDeleteProfile(ctx, "codex-ops")
	if err != nil || len(afterDel.Bots) != 1 {
		t.Fatalf("BotDeleteProfile failed: %+v err=%v", afterDel, err)
	}
}

func TestBotPersistFailureKeepsLiveMode(t *testing.T) {
	root := t.TempDir()
	cfg := config.Default()
	cfg.FilePath = filepath.Join(root, "config.json")
	if err := os.WriteFile(cfg.FilePath, []byte("{broken"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg.Bot.PermissionMode = "read-only"
	cfg.Bots = []config.BotProfile{{ID: "ops", PermissionMode: "read-only"}}
	mgr := core.NewWorkspaceManager(core.ManagerOptions{Root: root, Config: cfg, SkipTermPTY: true})
	defer mgr.Close()
	disp := NewControlDispatcher(mgr)
	defer disp.Close()
	local := &localAppClient{m: mgr, disp: disp}
	for _, id := range []string{"default", "ops"} {
		if _, err := local.BotSetMode(t.Context(), appport.BotSetModeRequest{BotID: id, PermissionMode: "bypass", Persist: true}); err == nil {
			t.Fatalf("%s: persistence failure ignored", id)
		}
		snap, err := local.BotSnapshot(t.Context(), id)
		if err != nil || snap.PermissionMode != "read-only" {
			t.Fatalf("%s: mode=%q err=%v", id, snap.PermissionMode, err)
		}
	}
}

func TestBotReadOnlyUnsupportedHarnessDoesNotSpawn(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("POSIX CLI fixture")
	}
	root := t.TempDir()
	const name = "dodo-test-no-read-only"
	if err := os.WriteFile(filepath.Join(root, name), []byte("#!/bin/sh\necho '  --approve'\n"), 0755); err != nil {
		t.Fatal(err)
	}
	t.Setenv("PATH", root+string(os.PathListSeparator)+os.Getenv("PATH"))
	mgr := core.NewWorkspaceManager(core.ManagerOptions{Root: root, Config: config.Default(), SkipTermPTY: true})
	defer mgr.Close()
	disp := NewControlDispatcher(mgr)
	defer disp.Close()
	adapter := &botWorkbenchAdapter{disp: disp}
	ws, err := adapter.ResolveBotWorkspace("active")
	if err != nil {
		t.Fatal(err)
	}
	_, err = adapter.SpawnBotHarnessPane(t.Context(), bot.BotHarnessSpawnRequest{BotID: "ops", Harness: name, Workspace: ws, PermissionMode: "read-only"})
	if !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("expected unsupported read-only mode, got %v", err)
	}
}

type stubHarnessAdapterOps struct {
	*botWorkbenchAdapter
	paneInfo bot.BotHarnessPaneInfo
	paneUID  string
	paneRef  string
	mu       sync.Mutex
	spawns   int
}

func (s *stubHarnessAdapterOps) SpawnBotHarnessPane(context.Context, bot.BotHarnessSpawnRequest) (bot.BotHarnessPaneInfo, error) {
	s.mu.Lock()
	s.spawns++
	s.mu.Unlock()
	return s.paneInfo, nil
}

func (s *stubHarnessAdapterOps) IsPaneAlive(_ context.Context, paneUID string) (bool, appport.PaneInfo) {
	if paneUID != s.paneUID {
		return false, appport.PaneInfo{}
	}
	return true, appport.PaneInfo{UID: s.paneUID, Ref: s.paneRef}
}

func TestBotHarnessRealKernelWaitPaneStreamEndToEnd(t *testing.T) {
	ctx := context.Background()
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        t.TempDir(),
		Config:      config.Default(),
		DaemonID:    "d-bot-real-wait",
		SkipTermPTY: true,
	})
	defer mgr.Close()

	termPane := mgr.FocusKind(core.PaneTerminal)
	if termPane == nil {
		t.Fatal("expected initial terminal pane")
	}
	stub := newStubTermBackend()
	sess, err := terminal.StartBackendWithOptions(stub, terminal.StartOptions{Width: 100, Height: 30})
	if err != nil {
		t.Fatalf("StartBackendWithOptions: %v", err)
	}
	termPane.ActiveTerminal().Session = sess
	defer func() {
		termPane.ActiveTerminal().Session = nil
		sess.Close()
	}()
	feedSafe := func(b []byte) {
		termPane.ActiveTerminal().VTMu.Lock()
		sess.Feed(b)
		termPane.ActiveTerminal().VTMu.Unlock()
	}
	// Seed Codex-style ready TUI banner + bracketed paste mode.
	feedSafe([]byte("\x1b[?2004h╭──────────────────╮\r\n│ ›                │\r\n╰──────────────────╯\r\n  95% context left\r\n"))

	disp := NewControlDispatcher(mgr)
	defer disp.Close()
	local := &localAppClient{m: mgr, disp: disp}
	termRef := mgr.PaneRefByID(termPane.ID)
	termPane.SetExternalAgent(&core.ExternalAgentStatus{
		Agent:     "codex",
		State:     "idle",
		UpdatedAt: time.Now(),
	})

	ops := &stubHarnessAdapterOps{
		botWorkbenchAdapter: &botWorkbenchAdapter{disp: disp, local: local},
		paneInfo: bot.BotHarnessPaneInfo{
			WorkspaceID: 1,
			PaneID:      termPane.ID,
			PaneUID:     termPane.UID,
			PaneRef:     termRef,
		},
		paneUID: termPane.UID,
		paneRef: termRef,
	}

	var evMu sync.Mutex
	var events []bot.Event
	bs := bot.NewSession(bot.Options{
		Ops: ops,
		ProfileProvider: func() (config.BotProfile, string) {
			return config.BotProfile{
				ID:             "real-codex",
				Name:           "Codex Real",
				Driver:         config.BotDriverHarness,
				Harness:        "codex",
				PermissionMode: config.BotPermBypass,
			}, ""
		},
		OnEvent: func(ev bot.Event) {
			evMu.Lock()
			events = append(events, ev)
			evMu.Unlock()
		},
	})
	defer bs.Close()

	// Helper to wait for incoming prompt payload written by SendKeys into stub PTY.
	drainStubWrites := func() {
		for {
			select {
			case <-stub.wrote:
			default:
				return
			}
		}
	}
	waitPromptWrite := func(substr string) {
		t.Helper()
		deadline := time.After(3 * time.Second)
		var buf strings.Builder
		for {
			select {
			case p := <-stub.wrote:
				buf.Write(p)
				if substr == "" || strings.Contains(buf.String(), substr) {
					return
				}
			case <-deadline:
				t.Fatalf("timed out waiting for prompt %q in stub harness PTY (got %q)", substr, buf.String())
			}
		}
	}

	turnStart := time.Now()
	drainStubWrites()
	// Turn 1: Real Kernel.WaitPane + onOutput (must NOT short-circuit at 0ms) + screen reply extraction.
	if _, err := bs.Send(ctx, appport.BotSendRequest{Prompt: "summarize repo"}); err != nil {
		t.Fatalf("Turn 1 Send: %v", err)
	}
	waitPromptWrite("summarize repo")
	// Emit intermediate screen with busy indicator ("esc to interrupt"), then final markdown reply + chrome.
	feedSafe([]byte("\r\n› summarize repo\r\nWorking...  esc to interrupt\r\n"))
	time.Sleep(180 * time.Millisecond)
	feedSafe([]byte("\r\n• ## Repo Summary\r\n\r\nKernel and mux are healthy.\r\n╭──────────────────╮\r\n│ ›                │\r\n╰──────────────────╯\r\n  90% context left\r\n"))

	if err := bs.WaitIdle(ctx); err != nil {
		t.Fatalf("Turn 1 WaitIdle: %v", err)
	}
	if dur := time.Since(turnStart); dur > 10*time.Second {
		t.Fatalf("Turn 1 took %v (expected <10s; likely hit WaitPane timeout)", dur)
	}
	snap1 := bs.Snapshot()
	if snap1.LastError != "" || len(snap1.Messages) != 2 {
		t.Fatalf("unexpected Turn 1 snapshot: %+v", snap1)
	}
	if !strings.Contains(snap1.Messages[1].Text, "## Repo Summary") || !strings.Contains(snap1.Messages[1].Text, "Kernel and mux are healthy.") {
		t.Fatalf("Turn 1 extracted text mismatch: %q", snap1.Messages[1].Text)
	}
	if strings.Contains(snap1.Messages[1].Text, "context left") {
		t.Fatalf("Turn 1 failed to strip Codex chrome: %q", snap1.Messages[1].Text)
	}

	// Turn 2: Real Kernel.WaitPane captures HookReply from ProcessExternalHook("Stop", last_assistant_message).
	turn2Start := time.Now()
	drainStubWrites()
	if _, err := bs.Send(ctx, appport.BotSendRequest{Prompt: "check hook stop"}); err != nil {
		t.Fatalf("Turn 2 Send: %v", err)
	}
	waitPromptWrite("check hook stop")
	feedSafe([]byte("\r\n› check hook stop\r\nThinking...  esc to interrupt\r\n"))
	time.Sleep(80 * time.Millisecond)
	if _, err := disp.k.ProcessExternalHook(ctx, hookctrl.Request{
		Target: termRef,
		Agent:  "codex",
		Event:  "Stop",
		Payload: map[string]any{
			"last_assistant_message": "## Hook Reply\n\nVerified end-to-end via Stop hook.",
		},
	}); err != nil {
		t.Fatalf("ProcessExternalHook Stop: %v", err)
	}
	if err := bs.WaitIdle(ctx); err != nil {
		t.Fatalf("Turn 2 WaitIdle: %v", err)
	}
	if dur := time.Since(turn2Start); dur > 10*time.Second {
		t.Fatalf("Turn 2 took %v (expected <10s; likely hit WaitPane timeout)", dur)
	}
	snap2 := bs.Snapshot()
	if len(snap2.Messages) != 4 || snap2.Messages[3].Text != "## Hook Reply\n\nVerified end-to-end via Stop hook." {
		t.Fatalf("Turn 2 expected HookReply via real Kernel.WaitPane, got %+v", snap2.Messages)
	}
}
