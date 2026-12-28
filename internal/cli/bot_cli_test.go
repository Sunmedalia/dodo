package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"strings"
	"sync"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

type fakeBotWorkbench struct {
	mu           sync.Mutex
	evCh         chan appport.EventEnvelope
	sent         appport.BotSendRequest
	confirmed    []appport.BotConfirmRequest
	pending      *appport.BotPendingConfirm
	sendHook     func(ch chan appport.EventEnvelope)
	lastMessages []appport.BotMessage
}

func (f *fakeBotWorkbench) SubscribeEvents(ctx context.Context, _ appport.SubscribeRequest) (<-chan appport.EventEnvelope, func(), error) {
	f.mu.Lock()
	ch := make(chan appport.EventEnvelope, 16)
	f.evCh = ch
	f.mu.Unlock()
	return ch, func() {}, nil
}

func (f *fakeBotWorkbench) BotSnapshot(context.Context) (appport.BotSnapshot, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return appport.BotSnapshot{
		Configured:     true,
		Enabled:        true,
		Kind:           "openai-chat",
		Model:          "gpt-4.1-mini",
		Messages:       append([]appport.BotMessage(nil), f.lastMessages...),
		PendingConfirm: f.pending,
	}, nil
}

func (f *fakeBotWorkbench) BotSend(_ context.Context, req appport.BotSendRequest) (appport.BotActionResult, error) {
	f.mu.Lock()
	f.sent = req
	ch := f.evCh
	hook := f.sendHook
	f.mu.Unlock()
	if hook != nil && ch != nil {
		go hook(ch)
	}
	return appport.BotActionResult{OK: true, Busy: true, Message: "started"}, nil
}

func (f *fakeBotWorkbench) BotCancel(context.Context) (appport.BotActionResult, error) {
	return appport.BotActionResult{OK: true, Message: "cancelled"}, nil
}

func (f *fakeBotWorkbench) BotClear(context.Context) (appport.BotActionResult, error) {
	return appport.BotActionResult{OK: true, Message: "cleared"}, nil
}

func (f *fakeBotWorkbench) BotConfirm(_ context.Context, req appport.BotConfirmRequest) (appport.BotActionResult, error) {
	f.mu.Lock()
	f.confirmed = append(f.confirmed, req)
	ch := f.evCh
	f.mu.Unlock()
	if ch != nil {
		ch <- appport.EventEnvelope{Type: "bot.delta", Text: "Workspace closed."}
		ch <- appport.EventEnvelope{Type: "bot.done", Detail: "completed"}
	}
	return appport.BotActionResult{OK: true, Message: "confirmed"}, nil
}

func TestBotCLIStreamsAndConfirmsDestructiveAction(t *testing.T) {
	fb := &fakeBotWorkbench{
		pending: &appport.BotPendingConfirm{
			ID:       "cf_9",
			ToolName: "dodo_kill_workspace",
			Summary:  "Kill workspace w2",
			Detail:   `{"target":"w2"}`,
		},
		sendHook: func(ch chan appport.EventEnvelope) {
			ch <- appport.EventEnvelope{Type: "bot.tool", Detail: "dodo_kill_workspace:pending_confirm"}
			ch <- appport.EventEnvelope{Type: "bot.confirm", Detail: "cf_9", Text: "Kill workspace w2"}
		},
	}

	var out, errBuf bytes.Buffer
	app := New(Options{
		Client: &fakeDaemonClient{
			daemons: []daemon.Info{{ID: "d1", Root: "/proj", SocketPath: "/mock.sock"}},
		},
		AppClientFactory: func(string) appport.WorkbenchClient {
			return appport.WorkbenchClient{Bot: fb, Events: fb}
		},
		Env: MuxCLIEnv{
			Stdin:  strings.NewReader("y\n"),
			Stdout: &out,
			Stderr: &errBuf,
			Getwd:  func() (string, error) { return "/proj", nil },
		},
	})

	code, err := app.Run([]string{"bot", "kill workspace w2"})
	if err != nil || code != 0 {
		t.Fatalf("dodo bot failed: code=%d err=%v stderr=%q", code, err, errBuf.String())
	}
	if !strings.Contains(out.String(), "Workspace closed.") {
		t.Fatalf("expected streamed reply in stdout, got %q", out.String())
	}
	if !strings.Contains(errBuf.String(), "Confirm destructive Dodo action") {
		t.Fatalf("expected confirmation prompt in stderr, got %q", errBuf.String())
	}
	fb.mu.Lock()
	defer fb.mu.Unlock()
	if len(fb.confirmed) != 1 || fb.confirmed[0].ConfirmID != "cf_9" || !fb.confirmed[0].Allow {
		t.Fatalf("unexpected confirmation calls: %+v", fb.confirmed)
	}
}

func TestBotCLIJSONAndReadOnlyFlags(t *testing.T) {
	fb := &fakeBotWorkbench{
		lastMessages: []appport.BotMessage{{ID: "bm_2", Role: "assistant", Text: "1 workspace active", Finished: true}},
		sendHook: func(ch chan appport.EventEnvelope) {
			ch <- appport.EventEnvelope{Type: "bot.delta", Text: "1 workspace active"}
			ch <- appport.EventEnvelope{Type: "bot.done", Detail: "completed"}
		},
	}

	var out, errBuf bytes.Buffer
	app := New(Options{
		Client: &fakeDaemonClient{
			daemons: []daemon.Info{{ID: "d1", Root: "/proj", SocketPath: "/mock.sock"}},
		},
		AppClientFactory: func(string) appport.WorkbenchClient {
			return appport.WorkbenchClient{Bot: fb, Events: fb}
		},
		Env: MuxCLIEnv{
			Stdout: &out,
			Stderr: &errBuf,
			Getwd:  func() (string, error) { return "/proj", nil },
		},
	})

	code, err := app.Run([]string{"bot", "--read-only", "--yes", "--json", "list workspaces"})
	if err != nil || code != 0 {
		t.Fatalf("dodo bot --json failed: code=%d err=%v stderr=%q", code, err, errBuf.String())
	}
	var res struct {
		OK    bool   `json:"ok"`
		Reply string `json:"reply"`
	}
	if err := json.Unmarshal(out.Bytes(), &res); err != nil || !res.OK || res.Reply != "1 workspace active" {
		t.Fatalf("unexpected json output: %q err=%v", out.String(), err)
	}
	if !fb.sent.ReadOnly || !fb.sent.AutoApprove || fb.sent.Prompt != "list workspaces" {
		t.Fatalf("unexpected BotSendRequest: %+v", fb.sent)
	}
}
