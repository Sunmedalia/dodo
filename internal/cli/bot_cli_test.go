package cli

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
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
	sendSnap     *appport.BotSnapshot
	confirmed    []appport.BotConfirmRequest
	cancels      int
	busy         bool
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
		Busy:           f.busy,
		Messages:       append([]appport.BotMessage(nil), f.lastMessages...),
		PendingConfirm: f.pending,
	}, nil
}

func (f *fakeBotWorkbench) BotSend(_ context.Context, req appport.BotSendRequest) (appport.BotActionResult, error) {
	f.mu.Lock()
	f.sent = req
	ch := f.evCh
	hook := f.sendHook
	snap := f.sendSnap
	f.mu.Unlock()
	if hook != nil && ch != nil {
		go hook(ch)
	}
	return appport.BotActionResult{OK: true, Busy: true, Message: "started", Snapshot: snap}, nil
}

func (f *fakeBotWorkbench) BotCancel(context.Context) (appport.BotActionResult, error) {
	f.mu.Lock()
	f.cancels++
	f.busy = false
	f.mu.Unlock()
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

func TestBotCLIDisconnectExitsNonZeroAndJSONAutoDeniesConfirm(t *testing.T) {
	// 1. Stream closing without bot.done must NOT exit 0.
	fbDisc := &fakeBotWorkbench{
		sendHook: func(ch chan appport.EventEnvelope) {
			ch <- appport.EventEnvelope{Type: "bot.delta", Text: "partial"}
			close(ch)
		},
	}
	var out, errBuf bytes.Buffer
	appDisc := New(Options{
		Client: &fakeDaemonClient{daemons: []daemon.Info{{ID: "d1", Root: "/proj", SocketPath: "/mock.sock"}}},
		AppClientFactory: func(string) appport.WorkbenchClient {
			return appport.WorkbenchClient{Bot: fbDisc, Events: fbDisc}
		},
		Env: MuxCLIEnv{Stdout: &out, Stderr: &errBuf, Getwd: func() (string, error) { return "/proj", nil }},
	})
	code, err := appDisc.Run([]string{"bot", "check"})
	if code == 0 || err == nil || !strings.Contains(err.Error(), "disconnected") {
		t.Fatalf("expected non-zero disconnect error, got code=%d err=%v", code, err)
	}

	// 2. --json without --yes auto-denies destructive confirmation instead of blocking stdin.
	fbConfirm := &fakeBotWorkbench{
		pending: &appport.BotPendingConfirm{ID: "cf_json", ToolName: "dodo_kill_workspace", Summary: "Kill w2"},
		sendHook: func(ch chan appport.EventEnvelope) {
			ch <- appport.EventEnvelope{Type: "bot.confirm", Detail: "cf_json", Text: "Kill w2"}
		},
	}
	out.Reset()
	errBuf.Reset()
	appJSON := New(Options{
		Client: &fakeDaemonClient{daemons: []daemon.Info{{ID: "d1", Root: "/proj", SocketPath: "/mock.sock"}}},
		AppClientFactory: func(string) appport.WorkbenchClient {
			return appport.WorkbenchClient{Bot: fbConfirm, Events: fbConfirm}
		},
		Env: MuxCLIEnv{Stdout: &out, Stderr: &errBuf, Getwd: func() (string, error) { return "/proj", nil }},
	})
	code, err = appJSON.Run([]string{"bot", "--json", "kill w2"})
	if code != 0 || err != nil {
		t.Fatalf("expected --json auto-deny flow to finish cleanly, got code=%d err=%v out=%s", code, err, out.String())
	}
	fbConfirm.mu.Lock()
	defer fbConfirm.mu.Unlock()
	if len(fbConfirm.confirmed) != 1 || fbConfirm.confirmed[0].ConfirmID != "cf_json" || fbConfirm.confirmed[0].Allow {
		t.Fatalf("expected Allow=false in --json without --yes, got %+v", fbConfirm.confirmed)
	}
}

func TestConfigEffectiveJSONRedactsBotHeaders(t *testing.T) {
	tmp := t.TempDir()
	cfgPath := filepath.Join(tmp, "config.json")
	raw := `{"bot":{"model":"gpt-4o-mini","headers":{"Authorization":"Bearer sk-super-secret-value","X-Trace":"ok"}}}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	var out, errBuf bytes.Buffer
	app := New(Options{
		Env: MuxCLIEnv{Stdout: &out, Stderr: &errBuf, Getwd: func() (string, error) { return tmp, nil }},
	})
	code, err := app.Run([]string{"config", "effective", "--config", cfgPath, "--json"})
	if err != nil || code != 0 {
		t.Fatalf("config effective --json failed: code=%d err=%v stderr=%q", code, err, errBuf.String())
	}
	if strings.Contains(out.String(), "sk-super-secret-value") {
		t.Fatalf("plaintext secret leaked in config effective --json output:\n%s", out.String())
	}
	if !strings.Contains(out.String(), "[REDACTED]") {
		t.Fatalf("expected [REDACTED] placeholder in output:\n%s", out.String())
	}
}

func TestBotCLIRecoversPartialReplyAndBufferOverflowResync(t *testing.T) {
	// 1. Partial delta followed by stream close after server finished must reconcile missing suffix.
	fbPartial := &fakeBotWorkbench{
		lastMessages: []appport.BotMessage{{ID: "bm_2", Role: "assistant", Text: "Hello complete world.", Finished: true}},
		sendHook: func(ch chan appport.EventEnvelope) {
			ch <- appport.EventEnvelope{Type: "bot.delta", Text: "Hello "}
			close(ch)
		},
	}
	var out, errBuf bytes.Buffer
	appPartial := New(Options{
		Client: &fakeDaemonClient{daemons: []daemon.Info{{ID: "d1", Root: "/proj", SocketPath: "/mock.sock"}}},
		AppClientFactory: func(string) appport.WorkbenchClient {
			return appport.WorkbenchClient{Bot: fbPartial, Events: fbPartial}
		},
		Env: MuxCLIEnv{Stdout: &out, Stderr: &errBuf, Getwd: func() (string, error) { return "/proj", nil }},
	})
	code, err := appPartial.Run([]string{"bot", "say hello"})
	if code != 0 || err != nil {
		t.Fatalf("partial disconnect reconcile failed: code=%d err=%v", code, err)
	}
	if strings.TrimSpace(out.String()) != "Hello complete world." {
		t.Fatalf("expected reconciled full reply, got %q", out.String())
	}

	// 2. Live buffer overflow (ResyncRequired without stream_error) while busy keeps consuming
	//    and reconciles complete text on bot.done without cancelling or truncating.
	fbOverflow := &fakeBotWorkbench{
		busy: true,
		lastMessages: []appport.BotMessage{
			{ID: "bm_3", Role: "assistant", Text: "Part1 ", Finished: false},
		},
	}
	fbOverflow.sendHook = func(ch chan appport.EventEnvelope) {
		ch <- appport.EventEnvelope{Type: "bot.delta", Text: "Part1 "}
		ch <- appport.EventEnvelope{Type: "events.resync_required", ResyncRequired: true, ResyncReason: "overflow"}
		fbOverflow.mu.Lock()
		fbOverflow.busy = false
		fbOverflow.lastMessages = []appport.BotMessage{
			{ID: "bm_3", Role: "assistant", Text: "Part1 Part2 Part3.", Finished: true},
		}
		fbOverflow.mu.Unlock()
		ch <- appport.EventEnvelope{Type: "bot.done", Detail: "completed"}
	}
	out.Reset()
	errBuf.Reset()
	appOverflow := New(Options{
		Client: &fakeDaemonClient{daemons: []daemon.Info{{ID: "d1", Root: "/proj", SocketPath: "/mock.sock"}}},
		AppClientFactory: func(string) appport.WorkbenchClient {
			return appport.WorkbenchClient{Bot: fbOverflow, Events: fbOverflow}
		},
		Env: MuxCLIEnv{Stdout: &out, Stderr: &errBuf, Getwd: func() (string, error) { return "/proj", nil }},
	})
	code, err = appOverflow.Run([]string{"bot", "overflow test"})
	if code != 0 || err != nil {
		t.Fatalf("overflow resync failed: code=%d err=%v", code, err)
	}
	if strings.TrimSpace(out.String()) != "Part1 Part2 Part3." {
		t.Fatalf("expected full reconciled reply after overflow, got %q", out.String())
	}
	if fbOverflow.cancels != 0 {
		t.Fatalf("expected 0 cancels on recoverable overflow, got %d", fbOverflow.cancels)
	}

	// 3. Fatal stream close while turn is still busy cancels active turn before exiting non-zero.
	fbBusyDrop := &fakeBotWorkbench{
		busy: true,
		lastMessages: []appport.BotMessage{
			{ID: "bm_4", Role: "assistant", Text: "working...", Finished: false},
		},
		sendHook: func(ch chan appport.EventEnvelope) {
			close(ch)
		},
	}
	out.Reset()
	errBuf.Reset()
	appBusyDrop := New(Options{
		Client: &fakeDaemonClient{daemons: []daemon.Info{{ID: "d1", Root: "/proj", SocketPath: "/mock.sock"}}},
		AppClientFactory: func(string) appport.WorkbenchClient {
			return appport.WorkbenchClient{Bot: fbBusyDrop, Events: fbBusyDrop}
		},
		Env: MuxCLIEnv{Stdout: &out, Stderr: &errBuf, Getwd: func() (string, error) { return "/proj", nil }},
	})
	code, err = appBusyDrop.Run([]string{"bot", "drop test"})
	if code == 0 || err == nil {
		t.Fatalf("expected non-zero error on fatal disconnect while busy, got code=%d err=%v", code, err)
	}
	if fbBusyDrop.cancels != 1 {
		t.Fatalf("expected active turn cancelled on fatal stream disconnect, got cancels=%d", fbBusyDrop.cancels)
	}

	// 4. Head-stamped ResyncRequired on surviving delta (real bounded-queue behavior)
	//    prevents out-of-order writes and reconciles full reply cleanly.
	fbHeadResync := &fakeBotWorkbench{
		busy: true,
		sendSnap: &appport.BotSnapshot{
			Busy:     true,
			Messages: []appport.BotMessage{{ID: "bm_5", Role: "assistant", Finished: false}},
		},
		lastMessages: []appport.BotMessage{{ID: "bm_5", Role: "assistant", Text: "A B C.", Finished: false}},
	}
	fbHeadResync.sendHook = func(ch chan appport.EventEnvelope) {
		ch <- appport.EventEnvelope{Type: "bot.delta", Detail: "bm_5", Text: "A "}
		// Simulate "B " dropped from queue and "C." stamped as head surviving event with ResyncRequired.
		ch <- appport.EventEnvelope{Type: "bot.delta", Detail: "bm_5", Text: "C.", ResyncRequired: true, ResyncReason: appport.ResyncReasonBufferOverflow}
		fbHeadResync.mu.Lock()
		fbHeadResync.busy = false
		fbHeadResync.lastMessages = []appport.BotMessage{{ID: "bm_5", Role: "assistant", Text: "A B C.", Finished: true}}
		fbHeadResync.mu.Unlock()
		ch <- appport.EventEnvelope{Type: "bot.done", Detail: "bm_5"}
	}
	out.Reset()
	errBuf.Reset()
	appHead := New(Options{
		Client: &fakeDaemonClient{daemons: []daemon.Info{{ID: "d1", Root: "/proj", SocketPath: "/mock.sock"}}},
		AppClientFactory: func(string) appport.WorkbenchClient {
			return appport.WorkbenchClient{Bot: fbHeadResync, Events: fbHeadResync}
		},
		Env: MuxCLIEnv{Stdout: &out, Stderr: &errBuf, Getwd: func() (string, error) { return "/proj", nil }},
	})
	code, err = appHead.Run([]string{"bot", "head resync"})
	if code != 0 || err != nil {
		t.Fatalf("head-stamped overflow resync failed: code=%d err=%v out=%q", code, err, out.String())
	}
	if strings.TrimSpace(out.String()) != "A B C." {
		t.Fatalf("expected exact reconciled reply 'A B C.', got %q", out.String())
	}

	// 5. Turn ownership check: if original turn bm_own was cleared and replaced by bm_other,
	//    CLI with --yes must NOT confirm or cancel bm_other!
	fbSuperseded := &fakeBotWorkbench{
		busy: true,
		sendSnap: &appport.BotSnapshot{
			Busy:     true,
			Messages: []appport.BotMessage{{ID: "bm_own", Role: "assistant", Finished: false}},
		},
		lastMessages: []appport.BotMessage{{ID: "bm_other", Role: "assistant", Text: "other turn", Finished: false}},
		pending:      &appport.BotPendingConfirm{ID: "cf_other", ToolName: "dodo_kill_workspace", Summary: "Kill w9"},
		sendHook: func(ch chan appport.EventEnvelope) {
			ch <- appport.EventEnvelope{Type: "events.resync_required", ResyncRequired: true, ResyncReason: appport.ResyncReasonBufferOverflow}
		},
	}
	out.Reset()
	errBuf.Reset()
	appSup := New(Options{
		Client: &fakeDaemonClient{daemons: []daemon.Info{{ID: "d1", Root: "/proj", SocketPath: "/mock.sock"}}},
		AppClientFactory: func(string) appport.WorkbenchClient {
			return appport.WorkbenchClient{Bot: fbSuperseded, Events: fbSuperseded}
		},
		Env: MuxCLIEnv{Stdout: &out, Stderr: &errBuf, Getwd: func() (string, error) { return "/proj", nil }},
	})
	code, err = appSup.Run([]string{"bot", "--yes", "superseded"})
	if code == 0 || err == nil {
		t.Fatalf("expected error when own turn was cleared/superseded, got code=%d err=%v", code, err)
	}
	if len(fbSuperseded.confirmed) != 0 || fbSuperseded.cancels != 0 {
		t.Fatalf("must not confirm or cancel unrelated turn: confirmed=%+v cancels=%d", fbSuperseded.confirmed, fbSuperseded.cancels)
	}

	// 6. Missing completed reply on bot.done after resync must fail instead of exiting 0 with truncated output.
	fbMissingDone := &fakeBotWorkbench{
		busy: true,
		sendSnap: &appport.BotSnapshot{
			Busy:     true,
			Messages: []appport.BotMessage{{ID: "bm_6", Role: "assistant", Finished: false}},
		},
		lastMessages: []appport.BotMessage{{ID: "bm_6", Role: "assistant", Text: "partial", Finished: false}},
	}
	fbMissingDone.sendHook = func(ch chan appport.EventEnvelope) {
		ch <- appport.EventEnvelope{Type: "bot.delta", Detail: "bm_6", Text: "partial"}
		ch <- appport.EventEnvelope{Type: "events.resync_required", ResyncRequired: true, ResyncReason: appport.ResyncReasonBufferOverflow}
		// Another client clears history right before bot.done snapshot reconciliation.
		fbMissingDone.mu.Lock()
		fbMissingDone.busy = false
		fbMissingDone.lastMessages = nil
		fbMissingDone.mu.Unlock()
		ch <- appport.EventEnvelope{Type: "bot.done", Detail: "bm_6"}
	}
	out.Reset()
	errBuf.Reset()
	appMissing := New(Options{
		Client: &fakeDaemonClient{daemons: []daemon.Info{{ID: "d1", Root: "/proj", SocketPath: "/mock.sock"}}},
		AppClientFactory: func(string) appport.WorkbenchClient {
			return appport.WorkbenchClient{Bot: fbMissingDone, Events: fbMissingDone}
		},
		Env: MuxCLIEnv{Stdout: &out, Stderr: &errBuf, Getwd: func() (string, error) { return "/proj", nil }},
	})
	code, err = appMissing.Run([]string{"bot", "missing done"})
	if code == 0 || err == nil {
		t.Fatalf("expected reconciliation error when completed message missing after resync, got code=%d err=%v", code, err)
	}

	// 7. Scoped confirmation IDs (<turnID>:cf_<n>) ignore confirmations for other turns cleanly.
	fbScoped := &fakeBotWorkbench{
		sendSnap: &appport.BotSnapshot{
			Busy:     true,
			Messages: []appport.BotMessage{{ID: "bm_mine", Role: "assistant", Finished: false}},
		},
		sendHook: func(ch chan appport.EventEnvelope) {
			// Unrelated turn's confirm must be ignored.
			ch <- appport.EventEnvelope{Type: "bot.confirm", Detail: "bm_other:cf_1", Text: "Kill w9"}
			ch <- appport.EventEnvelope{Type: "bot.delta", Detail: "bm_mine", Text: "safe reply"}
			ch <- appport.EventEnvelope{Type: "bot.done", Detail: "bm_mine"}
		},
	}
	out.Reset()
	errBuf.Reset()
	appScoped := New(Options{
		Client: &fakeDaemonClient{daemons: []daemon.Info{{ID: "d1", Root: "/proj", SocketPath: "/mock.sock"}}},
		AppClientFactory: func(string) appport.WorkbenchClient {
			return appport.WorkbenchClient{Bot: fbScoped, Events: fbScoped}
		},
		Env: MuxCLIEnv{Stdout: &out, Stderr: &errBuf, Getwd: func() (string, error) { return "/proj", nil }},
	})
	code, err = appScoped.Run([]string{"bot", "--yes", "scoped confirm"})
	if code != 0 || err != nil || strings.TrimSpace(out.String()) != "safe reply" {
		t.Fatalf("scoped confirm flow failed: code=%d err=%v out=%q", code, err, out.String())
	}
	if len(fbScoped.confirmed) != 0 {
		t.Fatalf("must ignore confirmation scoped to another turn: %+v", fbScoped.confirmed)
	}

	// 8. Interactive confirm skips prompting when snapshot shows confirmation was already resolved.
	fbStaleConfirm := &fakeBotWorkbench{
		sendSnap: &appport.BotSnapshot{
			Busy:     true,
			Messages: []appport.BotMessage{{ID: "bm_stale", Role: "assistant", Finished: false}},
		},
		pending: nil, // already resolved by another client
		sendHook: func(ch chan appport.EventEnvelope) {
			ch <- appport.EventEnvelope{Type: "bot.confirm", Detail: "bm_stale:cf_1", Text: "Old action"}
			ch <- appport.EventEnvelope{Type: "bot.delta", Detail: "bm_stale", Text: "already handled"}
			ch <- appport.EventEnvelope{Type: "bot.done", Detail: "bm_stale"}
		},
	}
	out.Reset()
	errBuf.Reset()
	appStale := New(Options{
		Client: &fakeDaemonClient{daemons: []daemon.Info{{ID: "d1", Root: "/proj", SocketPath: "/mock.sock"}}},
		AppClientFactory: func(string) appport.WorkbenchClient {
			return appport.WorkbenchClient{Bot: fbStaleConfirm, Events: fbStaleConfirm}
		},
		Env: MuxCLIEnv{Stdin: strings.NewReader(""), Stdout: &out, Stderr: &errBuf, Getwd: func() (string, error) { return "/proj", nil }},
	})
	code, err = appStale.Run([]string{"bot", "stale confirm"})
	if code != 0 || err != nil || strings.TrimSpace(out.String()) != "already handled" {
		t.Fatalf("stale confirm should skip prompting and finish cleanly: code=%d err=%v out=%q", code, err, out.String())
	}
	if strings.Contains(errBuf.String(), "Allow? [y/N]") || len(fbStaleConfirm.confirmed) != 0 {
		t.Fatalf("expected no prompt or confirm call for already-resolved confirm, stderr=%q confirmed=%+v", errBuf.String(), fbStaleConfirm.confirmed)
	}
}
