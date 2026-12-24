package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	agentrt "dodo/internal/agent/runtime"
	"dodo/internal/config"
	"dodo/internal/core/session"
)

// --- Pure Mock AgentBackend (zero harness, zero LLM) ---

type mockAgentBackend struct {
	mu       sync.Mutex
	sessions map[string]bool
	execCnt  atomic.Int32
	seq      int
}

func newMockAgentBackend() *mockAgentBackend {
	return &mockAgentBackend{sessions: make(map[string]bool)}
}

func (b *mockAgentBackend) ID() string { return "mock-backend" }

func (b *mockAgentBackend) Capabilities() AgentBackendCapabilities {
	return AgentBackendCapabilities{
		Name:                    "mock-agent-v1",
		Kind:                    "mock",
		SupportsResume:          true,
		SupportsApproval:        true,
		SupportsStreamingEvents: true,
	}
}

func (b *mockAgentBackend) SessionExists(_, sessionID string) (bool, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.sessions[sessionID], nil
}

func (b *mockAgentBackend) OpenSession(_ context.Context, req AgentSessionRequest) (AgentSession, error) {
	b.mu.Lock()
	sid := req.SessionID
	if sid == "" {
		b.seq++
		sid = "mock-sess-" + string(rune('0'+b.seq))
	}
	b.sessions[sid] = true
	b.mu.Unlock()
	return &mockAgentSession{
		backend: b,
		sid:     sid,
		mode:    req.Mode,
		root:    req.WorkspaceRoot,
		cb:      req.Callbacks,
	}, nil
}

type mockAgentSession struct {
	backend *mockAgentBackend
	sid     string
	mode    string
	root    string
	cb      AgentSessionCallbacks
	mu      sync.Mutex
	cancel  context.CancelFunc
}

func (s *mockAgentSession) SessionID() string                              { return s.sid }
func (s *mockAgentSession) Mode() string                                   { return s.mode }
func (s *mockAgentSession) SetMode(mode string) error                      { s.mode = mode; return nil }
func (s *mockAgentSession) Rewind(context.Context, string) (string, error) { return "mock rewind", nil }
func (s *mockAgentSession) Compact(context.Context, string) (string, error) {
	return "mock compact", nil
}
func (s *mockAgentSession) Capabilities() AgentBackendCapabilities { return s.backend.Capabilities() }
func (s *mockAgentSession) Cancel() {
	s.mu.Lock()
	c := s.cancel
	s.mu.Unlock()
	if c != nil {
		c()
	}
}
func (s *mockAgentSession) Close() { s.Cancel() }

func (s *mockAgentSession) Send(ctx context.Context, prompt string, _ []string) error {
	runCtx, cancel := context.WithCancel(ctx)
	s.mu.Lock()
	s.cancel = cancel
	s.mu.Unlock()
	defer cancel()

	if strings.Contains(prompt, "hang") {
		<-runCtx.Done()
		return runCtx.Err()
	}
	if strings.Contains(prompt, "need-approval") {
		raw, _ := json.Marshal(map[string]any{"op": "deploy"})
		res, err := s.cb.OnPermission(runCtx, acp.RequestPermissionParams{
			ToolCall: acp.ToolCallSummary{
				ToolCallID: "mock-call-1",
				Title:      "Mock Deploy",
				Kind:       "MockTool",
				RawInput:   raw,
			},
			Options: []acp.PermissionOption{
				{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
				{OptionID: "allow_always", Name: "Allow always", Kind: acp.PermissionAllowAlways},
				{OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce},
			},
		})
		if err != nil {
			return err
		}
		if res.Outcome.Outcome != "selected" || (res.Outcome.OptionID != "allow_once" && res.Outcome.OptionID != "allow_always") {
			s.cb.OnEvent(AgentBackendEvent{Kind: "text_delta", Text: "denied"})
			return nil
		}
		s.backend.execCnt.Add(1)
	}
	if strings.Contains(prompt, "edit-file") {
		abs := filepath.Join(s.root, "mock_edit.txt")
		_ = os.WriteFile(abs, []byte("updated-by-mock\n"), 0644)
		if s.cb.OnWrite != nil {
			s.cb.OnWrite(agent.WriteOutcome{
				AbsPath:   abs,
				OldText:   "",
				OldExists: false,
				NewText:   "updated-by-mock\n",
				Added:     1,
			}, "mock-agent")
		}
	}
	s.cb.OnEvent(AgentBackendEvent{Kind: "text_delta", Text: "mock-reply:" + prompt})
	s.cb.OnEvent(AgentBackendEvent{Kind: "usage", InputTokens: 5, OutputTokens: 3})
	return nil
}

// TestCoreWorkbenchWithMockAgentBackendAndPartialSessionResilience verifies
// Decoupling.md Section 4:
//   - Core runs workspace, approval dedup, cancel, review, and snapshot restore
//     with a pluggable mock AgentBackend (zero harness, zero real models).
//   - Deleting one workspace's Agent session does NOT prevent restoring other
//     workspaces from the workbench snapshot.
func TestCoreWorkbenchWithMockAgentBackendAndPartialSessionResilience(t *testing.T) {
	root := t.TempDir()
	mockBackend := newMockAgentBackend()
	repo := session.NewMemoryRepository()

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:         root,
		AgentBackend: mockBackend,
		SessionRepo:  repo,
		SkipTermPTY:  true,
	})
	defer mgr.Close()

	ws1 := mgr.ActiveWorkspace()
	ag1 := ws1.PrimaryAgent()
	if ag1 == nil {
		t.Fatal("expected primary agent pane")
	}
	caps := ag1.BackendCapabilities()
	if caps.Kind != "mock" || !caps.SupportsApproval || caps.SupportsRewind || caps.HostInbox {
		t.Fatalf("expected honest mock backend capabilities without undeclared host tools, got %+v", caps)
	}

	// External CLI capability honesty check.
	extCaps := ExternalCLIBackendCapabilities("codex")
	if extCaps.Kind != "external_cli" || extCaps.SupportsRewind || !extCaps.SupportsResume {
		t.Fatalf("unexpected external CLI capabilities: %+v", extCaps)
	}

	// 1. Approval + duplicate approval rejection + review write tracking.
	if err := ag1.Send("need-approval edit-file", nil); err != nil {
		t.Fatalf("Send: %v", err)
	}
	var permID string
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		if perms := ag1.Snapshot().Permissions; len(perms) > 0 {
			permID = perms[0].ID
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	if permID == "" {
		t.Fatal("expected pending permission from mock backend")
	}

	r1 := ag1.ResolvePermissionWithResult(permID, "allow_always", "client-A")
	if !r1.Applied || r1.AlreadyResolved {
		t.Fatalf("expected client-A approval applied, got %+v", r1)
	}
	r2 := ag1.ResolvePermissionWithResult(permID, "allow_once", "client-B")
	if r2.Applied || !r2.AlreadyResolved || r2.ResolvedBy != "client-A" {
		t.Fatalf("expected late client-B approval deduplicated, got %+v", r2)
	}

	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && ag1.Snapshot().TurnActive {
		time.Sleep(10 * time.Millisecond)
	}
	if got := mockBackend.execCnt.Load(); got != 1 {
		t.Fatalf("expected privileged mock op executed once, got %d", got)
	}
	if ws1.Review == nil || len(ws1.Review.Files()) == 0 {
		t.Fatal("expected mock AgentBackend write to be tracked by ReviewController")
	}

	// 2. Create a second workspace with its own mock agent session, save workbench snapshot.
	ws2, _ := mgr.CreateSharedWorkspace("ws-healthy", PaneAgent)
	if ws2 == nil {
		t.Fatal("CreateSharedWorkspace returned nil")
	}
	ag2 := ws2.PrimaryAgent()
	if err := ag2.Send("hello-ws2", nil); err != nil {
		t.Fatalf("ws2 Send: %v", err)
	}
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && ag2.Snapshot().TurnActive {
		time.Sleep(10 * time.Millisecond)
	}
	sid1 := ag1.SessionID()
	sid2 := ag2.SessionID()
	if sid1 == "" || sid2 == "" {
		t.Fatalf("expected persisted mock session IDs, got sid1=%q sid2=%q", sid1, sid2)
	}

	snapPath := filepath.Join(t.TempDir(), "session.json")
	_, snap, saveErr := mgr.Sessions().Save(snapPath, nil)
	if saveErr != nil {
		t.Fatalf("Save snapshot: %v", saveErr)
	}

	// 3. Delete ONLY ws1's agent session from backend storage -> restoring into a fresh
	// WorkspaceManager must still restore BOTH workspace layouts AND ws2's healthy agent session!
	mockBackend.mu.Lock()
	delete(mockBackend.sessions, sid1)
	mockBackend.mu.Unlock()

	mgr2 := NewWorkspaceManager(ManagerOptions{
		Root:         root,
		AgentBackend: mockBackend,
		SessionRepo:  repo,
		SkipTermPTY:  true,
	})
	defer mgr2.Close()

	restRes, restErr := mgr2.Sessions().Restore(context.Background(), snap)
	if restErr != nil {
		t.Fatalf("Restore failed when one agent session was missing: %v", restErr)
	}
	if restRes.Workspaces != 2 {
		t.Fatalf("expected 2 workspaces restored despite 1 missing agent session, got %d", restRes.Workspaces)
	}
	if restRes.ResumedAgent != 1 {
		t.Fatalf("expected 1 healthy agent session resumed (ws2), got %d (warnings=%v)", restRes.ResumedAgent, restRes.Warnings)
	}
	if len(restRes.Warnings) == 0 {
		t.Fatalf("expected warning reporting missing agent session %q", sid1)
	}

	// 4. Cancel test via mock backend.
	ag2Restored := mgr2.ActiveWorkspace().PrimaryAgent()
	if err := ag2Restored.Send("hang forever", nil); err != nil {
		t.Fatalf("Send hang: %v", err)
	}
	time.Sleep(25 * time.Millisecond)
	ag2Restored.Cancel()
	deadline = time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) && ag2Restored.Snapshot().TurnActive {
		time.Sleep(10 * time.Millisecond)
	}
	if st := ag2Restored.Snapshot().State; st != "cancelled" {
		t.Fatalf("expected cancelled state, got %q", st)
	}
}

type parityScriptedProvider struct {
	mu    sync.Mutex
	steps []struct {
		text string
		call *llm.StreamEvent
	}
	idx int
}

func (p *parityScriptedProvider) ID() string   { return "parity" }
func (p *parityScriptedProvider) Kind() string { return "parity" }
func (p *parityScriptedProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsTools: true}
}
func (p *parityScriptedProvider) Stream(_ context.Context, _ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
	p.mu.Lock()
	var text string
	var call *llm.StreamEvent
	if p.idx < len(p.steps) {
		text = p.steps[p.idx].text
		call = p.steps[p.idx].call
		p.idx++
	} else {
		text = "done"
	}
	p.mu.Unlock()
	if text != "" {
		onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: text})
	}
	stop := acp.StopReasonEndTurn
	if call != nil {
		onEvent(*call)
		stop = "tool_use"
	}
	u := llm.Usage{InputTokens: 10, OutputTokens: 5}
	onEvent(llm.StreamEvent{Kind: llm.EventDone, StopReason: stop, Usage: &u})
	return u, stop, nil
}

// TestStandaloneVsWorkbenchContractParityAndCrossResume verifies Decoupling.md
// Section 3.2 & Section 7:
//   - Identical deterministic inputs produce matching file & reply semantics in
//     standalone Native Agent runtime and Workbench Core.
//   - A session created & saved by standalone Native Agent can be resumed by
//     Workbench Core within the same workspace & storage scope.
//   - Host capability differences (Inbox/ReviewHook/Orchestration) are explicit.
func TestStandaloneVsWorkbenchContractParityAndCrossResume(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("XDG_DATA_HOME", filepath.Join(home, "xdg-data"))

	ws := t.TempDir()
	writeArgs, _ := json.Marshal(map[string]any{
		"file_path": "parity.txt",
		"content":   "deterministic-content\n",
	})
	makeProvider := func() *parityScriptedProvider {
		return &parityScriptedProvider{
			steps: []struct {
				text string
				call *llm.StreamEvent
			}{
				{call: &llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: "tc-1", ToolName: "Write", Args: writeArgs}},
				{text: "parity-ok"},
			},
		}
	}

	// 1. Run in standalone Native Agent runtime (using default session store under HOME).
	standaloneSess, err := agentrt.NewSession(agentrt.Options{
		WorkspaceRoot: ws,
		Mode:          "auto",
		AutoApprove:   true,
		Provider:      makeProvider(),
		ProviderID:    "parity",
		Model:         "parity-v1",
	})
	if err != nil {
		t.Fatalf("standalone NewSession: %v", err)
	}
	standaloneCaps := standaloneSess.Capabilities()
	if standaloneCaps.Host.Inbox || standaloneCaps.Host.Group || standaloneCaps.Host.Orchestration || standaloneCaps.Host.ReviewHook {
		t.Fatalf("standalone must explicitly report workbench host capabilities false: %+v", standaloneCaps.Host)
	}
	sRes, err := standaloneSess.Send(context.Background(), "write parity.txt", harness.PromptOptions{})
	if err != nil || sRes.Status != agentrt.TurnCompleted || !strings.Contains(sRes.Text, "parity-ok") {
		t.Fatalf("standalone Send failed: %+v err=%v", sRes, err)
	}
	savedSID := standaloneSess.SessionID()
	if err := standaloneSess.Close(); err != nil {
		t.Fatalf("standalone Close: %v", err)
	}
	standaloneBytes, err := os.ReadFile(filepath.Join(ws, "parity.txt"))
	if err != nil || string(standaloneBytes) != "deterministic-content\n" {
		t.Fatalf("standalone write mismatch: %q err=%v", string(standaloneBytes), err)
	}

	// 2. Resume that EXACT standalone session inside Workbench Core!
	cfg := config.Default()
	cfg.NativeAgent.DefaultProvider = "parity"
	cfg.NativeAgent.DefaultModel = "parity-v1"
	cfg.NativeAgent.Providers = map[string]config.LLMProviderConfig{
		"parity": {Kind: "openai_chat", BaseURL: "http://127.0.0.1:1", Models: []config.ModelConfig{{ID: "parity-v1"}}},
	}
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        ws,
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	wbAgent := mgr.ActiveWorkspace().PrimaryAgent()
	wbAgent.SetProviderFactory(func(_ string, _ config.LLMProviderConfig, _, _ string) (llm.Provider, error) {
		return makeProvider(), nil
	})
	wbCaps := wbAgent.BackendCapabilities()
	if !wbCaps.HostInbox || !wbCaps.HostOrchestration {
		t.Fatalf("workbench agent must explicitly advertise workbench host capabilities: %+v", wbCaps)
	}

	if err := wbAgent.ResumeSession(savedSID); err != nil {
		t.Fatalf("workbench ResumeSession(%q) from standalone store failed: %v", savedSID, err)
	}
	if wbAgent.SessionID() != savedSID {
		t.Fatalf("expected resumed session ID %q, got %q", savedSID, wbAgent.SessionID())
	}
	// Verify standalone conversation lineage was replayed into workbench transcript!
	snap := wbAgent.Snapshot()
	sawUserPrompt := false
	sawAssistantReply := false
	for _, it := range snap.Items {
		if it.Kind == ItemUser && strings.Contains(it.Text, "write parity.txt") {
			sawUserPrompt = true
		}
		if it.Kind == ItemAssistant && strings.Contains(it.Text, "parity-ok") {
			sawAssistantReply = true
		}
	}
	if !sawUserPrompt || !sawAssistantReply {
		t.Fatalf("expected standalone history replayed in workbench transcript, got items=%+v", snap.Items)
	}
}
