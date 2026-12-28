package server

import (
	"context"
	"encoding/json"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	"dodo/internal/llm"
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
			ToolName:   "dodo_list_workspaces",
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
	if snap.Messages[1].Text != "Found 1 active workspace." || len(snap.Messages[1].Tools) != 1 || snap.Messages[1].Tools[0].Name != "dodo_list_workspaces" {
		t.Fatalf("unexpected assistant message: %+v", snap.Messages[1])
	}

	// Verify mux.bot.clear resets history.
	if _, err := disp.HandleControlRPC(ctx, daemon.ActionMuxBotClear, nil); err != nil {
		t.Fatalf("ActionMuxBotClear: %v", err)
	}
	snapAfter, err := local.BotSnapshot(ctx)
	if err != nil || len(snapAfter.Messages) != 0 {
		t.Fatalf("expected cleared bot messages, got %+v err=%v", snapAfter.Messages, err)
	}
}
