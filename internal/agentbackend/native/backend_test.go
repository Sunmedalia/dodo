package native_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/agent/contract"
	"dodo/internal/agent/llm"
	nativebackend "dodo/internal/agentbackend/native"
	"dodo/internal/agentport"
	"dodo/internal/config"
)

type scriptedProvider struct {
	mu      sync.Mutex
	calls   int
	reply   string
	blockCh chan struct{}
	started chan struct{}
}

func (p *scriptedProvider) ID() string   { return "openai" }
func (p *scriptedProvider) Kind() string { return "openai-responses" }
func (p *scriptedProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsTools: true}
}
func (p *scriptedProvider) Stream(ctx context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
	p.mu.Lock()
	p.calls++
	reply := p.reply
	if reply == "" {
		reply = "native-ok"
	}
	block := p.blockCh
	started := p.started
	p.mu.Unlock()
	if started != nil {
		select {
		case <-started:
		default:
			close(started)
		}
	}
	if block != nil {
		select {
		case <-block:
		case <-ctx.Done():
			return llm.Usage{}, "", ctx.Err()
		}
	}
	emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: reply})
	return llm.Usage{InputTokens: 12, OutputTokens: 6}, "end_turn", nil
}

func testConfig() config.Config {
	cfg := config.Default()
	cfg.NativeAgent.DefaultProvider = "openai"
	cfg.NativeAgent.DefaultModel = "gpt-5"
	cfg.NativeAgent.Providers = map[string]config.LLMProviderConfig{
		"openai": {
			Kind:         "openai-responses",
			DefaultModel: "gpt-5",
			Models:       []config.ModelConfig{{ID: "gpt-5", ContextWindow: 128000}},
		},
	}
	cfg.AgentSecrets = map[string]string{"openai": "sk-test"}
	return cfg
}

func TestNativeBackendLifecycleControlsAndCrossResume(t *testing.T) {
	ws := t.TempDir()
	sessDir := t.TempDir()
	b := nativebackend.New(nativebackend.Options{
		SessionDir:    sessDir,
		CheckpointDir: t.TempDir(),
		ScratchDir:    t.TempDir(),
	})

	caps := b.Capabilities()
	if caps.Kind != "native" || !caps.SupportsResume || !caps.SupportsRewind || !caps.SupportsCompact || !caps.SupportsGoal || !caps.SupportsLoop {
		t.Fatalf("unexpected native capabilities: %+v", caps)
	}

	prov := &scriptedProvider{reply: "hello from native backend"}
	var evMu sync.Mutex
	var events []agentport.Event
	sess, err := b.OpenSession(context.Background(), agentport.SessionRequest{
		WorkspaceRoot: ws,
		Mode:          "auto",
		Config:        testConfig(),
		Host: agentport.HostAdapters{
			ProviderFactory: func(string, config.LLMProviderConfig, string, string) (llm.Provider, error) {
				return prov, nil
			},
		},
		Callbacks: agentport.Callbacks{
			OnEvent: func(ev agentport.Event) {
				evMu.Lock()
				events = append(events, ev)
				evMu.Unlock()
			},
		},
	})
	if err != nil {
		t.Fatalf("OpenSession: %v", err)
	}

	if err := sess.Send(context.Background(), "turn one", nil); err != nil {
		t.Fatalf("Send 1: %v", err)
	}
	if err := sess.Send(context.Background(), "turn two", nil); err != nil {
		t.Fatalf("Send 2: %v", err)
	}

	// Verify ListRewindPoints + RewindToPoint.
	rs, ok := sess.(agentport.RewindableSession)
	if !ok {
		t.Fatal("native session must implement RewindableSession")
	}
	pts := rs.ListRewindPoints()
	if len(pts) != 2 || pts[0].Prompt != "turn two" || pts[1].Prompt != "turn one" {
		t.Fatalf("unexpected rewind points: %+v", pts)
	}

	// Verify QueueableSession while an active turn is running.
	qs := sess.(agentport.QueueableSession)
	prov.mu.Lock()
	prov.started = make(chan struct{})
	prov.blockCh = make(chan struct{})
	prov.mu.Unlock()
	turnDone := make(chan error, 1)
	go func() {
		turnDone <- sess.Send(context.Background(), "turn three", nil)
	}()
	select {
	case <-prov.started:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for blocking turn to start")
	}
	if !qs.SteerInput(contract.QueuedInput{Text: "steer-msg"}) || !qs.FollowUpInput(contract.QueuedInput{Text: "follow-msg"}) {
		t.Fatal("expected queue push to succeed during active turn")
	}
	sess.Cancel()
	<-turnDone
	prov.mu.Lock()
	prov.started = nil
	prov.blockCh = nil
	prov.mu.Unlock()
	steer, follow := qs.ClearQueues()
	if len(steer) != 1 || steer[0].Text != "steer-msg" || len(follow) != 1 || follow[0].Text != "follow-msg" {
		t.Fatalf("unexpected cleared queues: steer=%+v follow=%+v", steer, follow)
	}

	// Verify Compact.
	msg, err := sess.Compact(context.Background(), "focus summary")
	if err != nil || !strings.Contains(strings.ToLower(msg), "compact") {
		t.Fatalf("Compact failed: msg=%q err=%v", msg, err)
	}

	// Verify Loop start/pause/resume/stop on GoalLoopSession.
	gls := sess.(agentport.GoalLoopSession)
	if err := gls.StartLoop(contract.LoopConfig{
		Prompt:        "ping",
		Kind:          contract.LoopKindPeriodic,
		Interval:      time.Hour,
		MaxIterations: 2,
	}, 2); err != nil {
		t.Fatalf("StartLoop: %v", err)
	}
	if err := gls.PauseLoop(); err != nil {
		t.Fatalf("PauseLoop: %v", err)
	}
	waitPaused := time.Now().Add(3 * time.Second)
	for time.Now().Before(waitPaused) {
		if st := gls.LoopState(); st != nil && st.Status == contract.LoopPaused {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if err := gls.ResumeLoop(); err != nil {
		t.Fatalf("ResumeLoop: %v", err)
	}
	if err := gls.StopLoop(); err != nil {
		t.Fatalf("StopLoop: %v", err)
	}

	// Verify SessionListingBackend and Resume.
	sid := sess.SessionID()
	sess.Close()

	exists, err := b.SessionExists(ws, sid)
	if err != nil || !exists {
		t.Fatalf("SessionExists(%q) = (%v, %v)", sid, exists, err)
	}
	listed, err := b.ListSessions(ws, 10)
	if err != nil || len(listed) == 0 || listed[0].SessionID != sid {
		t.Fatalf("ListSessions mismatch: %+v err=%v", listed, err)
	}

	resumed, err := b.OpenSession(context.Background(), agentport.SessionRequest{
		WorkspaceRoot: ws,
		SessionID:     sid,
		Mode:          "auto",
		Config:        testConfig(),
		Host: agentport.HostAdapters{
			ProviderFactory: func(string, config.LLMProviderConfig, string, string) (llm.Provider, error) {
				return prov, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("Resume OpenSession: %v", err)
	}
	defer resumed.Close()
	if resumed.SessionID() != sid {
		t.Fatalf("expected resumed session %q, got %q", sid, resumed.SessionID())
	}
	ts := resumed.(agentport.TranscriptSession)
	history := ts.ReplayTranscript()
	if len(history) == 0 {
		t.Fatal("expected non-empty replayed history after resume")
	}

	evMu.Lock()
	sawDelta := false
	for _, ev := range events {
		if ev.Kind == "text_delta" && strings.Contains(ev.Text, "hello from native backend") {
			sawDelta = true
			break
		}
	}
	evMu.Unlock()
	if !sawDelta {
		t.Fatalf("expected translated text_delta event from native backend, got %d events", len(events))
	}
}

type stubHostTool struct {
	name   string
	called bool
}

func (s *stubHostTool) Name() string            { return s.name }
func (s *stubHostTool) Description() string     { return "stub host tool" }
func (s *stubHostTool) Kind() string            { return "other" }
func (s *stubHostTool) ReadOnly() bool          { return true }
func (s *stubHostTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (s *stubHostTool) Execute(_ context.Context, _ *agentport.HostToolContext, _ json.RawMessage) agentport.HostToolOutput {
	s.called = true
	return agentport.HostToolOutput{Text: "ok"}
}

func TestNativeBackendCatalogOperationsAndHostTools(t *testing.T) {
	b := nativebackend.New()
	var cb agentport.CatalogBackend = b

	info := cb.ResolveModelInfo("claude-sonnet-4-6", config.LLMProviderConfig{})
	if info.ContextWindow != 1000000 || !info.HasPricing() {
		t.Fatalf("unexpected ResolveModelInfo: %+v", info)
	}
	if got := cb.KnownContextWindow("unknown-custom-model", config.LLMProviderConfig{}, 0); got != 0 {
		t.Fatalf("expected 0 for uncatalogued model without overrides, got %d", got)
	}
	if got := cb.ResolveModelInfoWithOverrides("unknown-custom-model", config.LLMProviderConfig{}, 300000, 32000).ContextWindow; got != 300000 {
		t.Fatalf("expected global override 300000, got %d", got)
	}

	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, ".mcp.json"), []byte(`{"mcpServers":{"demo":{"type":"http","url":"https://mcp.example.com/demo"}}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	mcps := cb.DiscoverWorkspaceMCP(context.Background(), nil, ws, false)
	if len(mcps) != 1 || mcps[0].ID != "demo" {
		t.Fatalf("unexpected DiscoverWorkspaceMCP: %+v", mcps)
	}

	if err := cb.ValidateProvider("openai", config.LLMProviderConfig{Kind: "openai-responses", BaseURL: "https://api.openai.com/v1"}, "sk-test", ""); err != nil {
		t.Fatalf("ValidateProvider valid failed: %v", err)
	}
	if err := cb.ValidateProvider("bad", config.LLMProviderConfig{Kind: "nonexistent"}, "", ""); err == nil {
		t.Fatal("expected ValidateProvider to reject unsupported kind")
	}

	ht := &stubHostTool{name: "WorkerList"}
	prov := &scriptedProvider{reply: "done"}
	sess, err := b.OpenSession(context.Background(), agentport.SessionRequest{
		WorkspaceRoot: ws,
		Mode:          "auto",
		Config:        testConfig(),
		Host: agentport.HostAdapters{
			OrchestrationTools: []agentport.HostTool{ht},
			ToolScope:          agentport.ToolScope{IsDispatchedWorker: true},
			ProviderFactory: func(string, config.LLMProviderConfig, string, string) (llm.Provider, error) {
				return prov, nil
			},
		},
	})
	if err != nil {
		t.Fatalf("OpenSession with HostTool: %v", err)
	}
	defer sess.Close()
	active, _ := sess.(agentport.ConfigurableSession).ToolNames()
	found := false
	for _, name := range active {
		if name == "WorkerList" {
			found = true
			break
		}
	}
	if !found {
		t.Fatalf("expected bridged HostTool WorkerList in active tools, got %v", active)
	}
}
