package server

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/core/agentctrl"
	"dodo/internal/core/orchsvc"
	"dodo/internal/daemon"
	o "dodo/internal/orchestration"
	"dodo/internal/server/muxrpc"
	"dodo/internal/terminal"
)

// testManager pairs *core.WorkspaceManager with a ControlDispatcher so migrated
// server/RPC integration tests can invoke both manager operations and mux RPC
// handlers concisely without accessing internal/core unexported state.
type testManager struct {
	*core.WorkspaceManager
	disp *ControlDispatcher
}

func newTestManager(opts core.ManagerOptions) *testManager {
	m := core.NewWorkspaceManager(opts)
	return &testManager{
		WorkspaceManager: m,
		disp:             NewControlDispatcher(m),
	}
}

func (m *testManager) HandleControlRPC(ctx context.Context, action string, payload json.RawMessage) (json.RawMessage, error) {
	return m.disp.HandleControlRPC(ctx, action, payload)
}

func (m *testManager) HandleSubscribeRPC(ctx context.Context, payload json.RawMessage, emit func(json.RawMessage) error) error {
	return m.disp.HandleSubscribeRPC(ctx, payload, emit)
}

func (m *testManager) Diagnostics() *DiagnosticsService {
	return m.disp.Diagnostics()
}

func (m *testManager) ListProjectScripts(target string, refresh bool) (muxrpc.ScriptsResponseDTO, error) {
	return m.disp.ListProjectScripts(target, refresh)
}

func (m *testManager) RunProjectScript(ctx context.Context, req muxrpc.RunScriptRequestDTO) (muxrpc.RunScriptResponseDTO, error) {
	return m.disp.RunProjectScript(ctx, req)
}

func (m *testManager) WorkspacePSOverview(ctx context.Context, req muxrpc.PSRequestDTO) (muxrpc.PSResponseDTO, error) {
	return m.disp.WorkspacePSOverview(ctx, req)
}

func mustMarshal(t *testing.T, v any) json.RawMessage {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}
	return b
}

func (m *testManager) muxInbox(req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, error) {
	return muxrpc.NewInboxHandler(m.Inbox()).Inbox(context.Background(), req)
}

func (m *testManager) muxHook(ctx context.Context, req daemon.MuxHookRequest) (daemon.MuxHookResponse, error) {
	return muxrpc.NewHookHandler(m.disp).Hook(ctx, req)
}

func (m *testManager) muxPermissions(req daemon.MuxPermissionsRequest) (daemon.MuxPermissionsResponse, error) {
	return muxrpc.NewAgentHandler(m.disp).Permissions(req)
}

func (m *testManager) muxApprove(req daemon.MuxApproveRequest) (daemon.MuxApproveResponse, error) {
	return muxrpc.NewAgentHandler(m.disp).Approve(req)
}

func (m *testManager) muxAgent(ctx context.Context, req daemon.MuxAgentRequest) (daemon.MuxAgentResponse, error) {
	return muxrpc.NewAgentHandler(m.disp).Agent(ctx, req)
}

func (m *testManager) muxSplit(req daemon.MuxSplitRequest) (daemon.MuxSplitResponse, error) {
	return muxrpc.NewPaneHandler(m.disp).Split(req)
}

func (m *testManager) muxFocus(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m.disp).Focus(req)
}

func (m *testManager) muxZoom(req daemon.MuxZoomRequest) (daemon.MuxZoomResponse, error) {
	return muxrpc.NewPaneHandler(m.disp).Zoom(req)
}

func (m *testManager) muxResize(req daemon.MuxResizeRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m.disp).Resize(req)
}

func (m *testManager) muxLayout(req daemon.MuxLayoutRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m.disp).Layout(req)
}

func (m *testManager) muxBalanceLayout(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m.disp).BalanceLayout(req)
}

func (m *testManager) muxKillPane(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m.disp).KillPane(req)
}

func (m *testManager) muxHide(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m.disp).Hide(req)
}

func (m *testManager) muxShow(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m.disp).Show(req)
}

func (m *testManager) muxToggle(req daemon.MuxToggleRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m.disp).Toggle(req)
}

func (m *testManager) muxRenamePane(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m.disp).RenamePane(req)
}

func (m *testManager) muxRespawnPane(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m.disp).RespawnPane(req)
}

func (m *testManager) muxSwapPane(req daemon.MuxSwapPaneRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m.disp).SwapPane(req)
}

func (m *testManager) muxBreakPane(req daemon.MuxBreakPaneRequest) (daemon.MuxBreakPaneResponse, error) {
	return muxrpc.NewPaneHandler(m.disp).BreakPane(req)
}

func (m *testManager) muxJoinPane(req daemon.MuxJoinPaneRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewPaneHandler(m.disp).JoinPane(req)
}

func (m *testManager) muxSyncInput(req daemon.MuxSyncInputRequest) (daemon.MuxSyncInputResponse, error) {
	return muxrpc.NewPaneHandler(m.disp).SyncInput(req)
}

func (m *testManager) muxPopup(req daemon.MuxPopupRequest) (daemon.MuxPopupResponse, error) {
	return muxrpc.NewPaneHandler(m.disp).Popup(req)
}

func (m *testManager) muxOpen(ctx context.Context, req daemon.MuxOpenRequest) (daemon.MuxOpenResponse, error) {
	return muxrpc.NewPaneHandler(m.disp).Open(ctx, req)
}

func (m *testManager) muxList(req daemon.MuxListRequest) daemon.MuxListResponse {
	return muxrpc.NewWorkspaceHandler(m.disp).List(req)
}

func (m *testManager) muxNewWorkspace(ctx context.Context, req daemon.MuxNewWorkspaceRequest) (daemon.MuxNewWorkspaceResponse, error) {
	return muxrpc.NewWorkspaceHandler(m.disp).NewWorkspace(ctx, req)
}

func (m *testManager) muxKillWorkspace(ctx context.Context, req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewWorkspaceHandler(m.disp).KillWorkspace(ctx, req)
}

func (m *testManager) muxRenameWorkspace(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewWorkspaceHandler(m.disp).RenameWorkspace(req)
}

func (m *testManager) muxNewTab(req daemon.MuxNewTabRequest) (daemon.MuxNewTabResponse, error) {
	return muxrpc.NewWorkspaceHandler(m.disp).NewTab(req)
}

func (m *testManager) muxListTabs(req daemon.MuxListTabsRequest) (daemon.MuxListTabsResponse, error) {
	return muxrpc.NewWorkspaceHandler(m.disp).ListTabs(req)
}

func (m *testManager) muxSwitchTab(req daemon.MuxSwitchTabRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewWorkspaceHandler(m.disp).SwitchTab(req)
}

func (m *testManager) muxRenameTab(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewWorkspaceHandler(m.disp).RenameTab(req)
}

func (m *testManager) muxKillTab(req daemon.MuxKillTabRequest) (daemon.MuxOKResponse, error) {
	return muxrpc.NewWorkspaceHandler(m.disp).KillTab(req)
}

func (m *testManager) muxPS(ctx context.Context, req daemon.MuxPSRequest) (daemon.MuxPSResponse, error) {
	return muxrpc.NewPSHandler(m.disp).PS(ctx, req)
}

func (m *testManager) muxCapture(req daemon.MuxCaptureRequest) (daemon.MuxCaptureResponse, error) {
	return muxrpc.NewIOHandler(m.disp).Capture(req)
}

func (m *testManager) muxSend(ctx context.Context, req daemon.MuxSendRequest) (daemon.MuxSendResponse, error) {
	return muxrpc.NewIOHandler(m.disp).Send(ctx, req)
}

func (m *testManager) muxWait(ctx context.Context, req daemon.MuxWaitRequest) (daemon.MuxWaitResponse, error) {
	return muxrpc.NewIOHandler(m.disp).Wait(ctx, req)
}

func (m *testManager) muxExec(ctx context.Context, req daemon.MuxExecRequest) (daemon.MuxExecResponse, error) {
	return muxrpc.NewIOHandler(m.disp).Exec(ctx, req)
}

func (m *testManager) muxPrompt(ctx context.Context, req daemon.MuxPromptRequest) (daemon.MuxPromptResponse, error) {
	return muxrpc.NewIOHandler(m.disp).Prompt(ctx, req)
}

func (m *testManager) muxScripts(req daemon.MuxScriptsRequest) (daemon.MuxScriptsResponse, error) {
	return muxrpc.NewScriptsHandler(m.disp).Scripts(req)
}

func (m *testManager) muxRunScript(ctx context.Context, req daemon.MuxRunScriptRequest) (daemon.MuxRunScriptResponse, error) {
	return muxrpc.NewScriptsHandler(m.disp).RunScript(ctx, req)
}

func (m *testManager) DumpLayout(req daemon.MuxTargetRequest) (daemon.MuxLayoutSpec, error) {
	return muxrpc.NewLayoutHandler(m.disp).DumpLayout(req)
}

func (m *testManager) ApplyLayout(ctx context.Context, req daemon.MuxApplyLayoutRequest) (daemon.MuxApplyLayoutResponse, error) {
	return muxrpc.NewLayoutHandler(m.disp).ApplyLayout(ctx, req)
}

func (m *testManager) muxBatch(ctx context.Context, req daemon.MuxBatchRequest) (daemon.MuxBatchResponse, error) {
	payload, err := muxrpc.MarshalControl(req)
	if err != nil {
		return daemon.MuxBatchResponse{}, err
	}
	raw, err := m.HandleControlRPC(ctx, daemon.ActionMuxBatch, payload)
	if err != nil {
		return daemon.MuxBatchResponse{}, err
	}
	var resp daemon.MuxBatchResponse
	if err := muxrpc.DecodeOptionalJSON(raw, &resp); err != nil {
		return daemon.MuxBatchResponse{}, err
	}
	return resp, nil
}

type stubTermBackend struct {
	mu     sync.Mutex
	closed chan struct{}
	once   sync.Once
	wrote  chan []byte
}

func newStubTermBackend() *stubTermBackend {
	return &stubTermBackend{
		closed: make(chan struct{}),
		wrote:  make(chan []byte, 16),
	}
}

func (b *stubTermBackend) Read(_ []byte) (int, error) {
	<-b.closed
	return 0, io.EOF
}

func (b *stubTermBackend) Write(p []byte) (int, error) {
	cp := append([]byte(nil), p...)
	select {
	case b.wrote <- cp:
	default:
	}
	return len(p), nil
}

func (b *stubTermBackend) Close() error {
	b.once.Do(func() { close(b.closed) })
	return nil
}

func (b *stubTermBackend) Resize(_, _ int) error { return nil }
func (b *stubTermBackend) Wait() error           { <-b.closed; return nil }
func (b *stubTermBackend) Inspect(_, _ string) (terminal.Inspection, bool) {
	return terminal.Inspection{}, false
}

type stubLLMProvider struct {
	reply string
}

func (s *stubLLMProvider) ID() string   { return "stub" }
func (s *stubLLMProvider) Kind() string { return "openai" }
func (s *stubLLMProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{}
}
func (s *stubLLMProvider) Stream(_ context.Context, _ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
	emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: s.reply})
	return llm.Usage{InputTokens: 12, OutputTokens: 8}, "end_turn", nil
}

func testNativeConfig(defaultProvider, defaultModel string) config.Config {
	cfg := config.Default()
	cfg.NativeAgent.Providers = map[string]config.LLMProviderConfig{
		"anthropic": {Kind: "anthropic", Name: "Anthropic", BaseURL: "https://api.anthropic.com", APIKeyEnv: "ANTHROPIC_API_KEY"},
		"openai":    {Kind: "openai-responses", Name: "OpenAI", BaseURL: "https://api.openai.com/v1", APIKeyEnv: "OPENAI_API_KEY"},
		"gemini":    {Kind: "gemini", Name: "Google Gemini", BaseURL: "https://generativelanguage.googleapis.com/v1beta", APIKeyEnv: "GEMINI_API_KEY"},
		"ollama":    {Kind: "openai-chat", Name: "Ollama", BaseURL: "http://127.0.0.1:11434/v1"},
	}
	cfg.NativeAgent.DefaultProvider = defaultProvider
	cfg.NativeAgent.DefaultModel = defaultModel
	if defaultProvider != "" && defaultModel != "" {
		cfg.NativeAgent.UpsertModel(config.ModelConfig{ID: defaultModel, Provider: defaultProvider})
	}
	return cfg
}

func newTestGroupManager(t *testing.T, dir string) *testManager {
	t.Helper()
	mgr := newTestManager(core.ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   filepath.Join(dir, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	t.Cleanup(mgr.Close)
	return mgr
}

type waitingGroupRunner struct {
	agentctrl.Runner
	started chan context.Context
}

func (r *waitingGroupRunner) Send(ctx context.Context, _ string, _ []string) error {
	select {
	case r.started <- ctx:
	case <-ctx.Done():
		return ctx.Err()
	}
	<-ctx.Done()
	return ctx.Err()
}

func (r *waitingGroupRunner) Cancel() {}
func (r *waitingGroupRunner) Close()  {}

func initTempGitRepoForVerify(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	run := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = dir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=test",
			"GIT_AUTHOR_EMAIL=test@example.com",
			"GIT_COMMITTER_NAME=test",
			"GIT_COMMITTER_EMAIL=test@example.com",
		)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	run("init")
	if err := os.WriteFile(filepath.Join(dir, ".gitignore"), []byte(".worktrees/\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "base.txt"), []byte("v1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "keep.txt"), []byte("original\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("add", ".")
	run("commit", "-m", "initial")
	return dir, run("rev-parse", "HEAD")
}

type verifyBindRuntime struct {
	locs map[string]o.Location
}

func (r *verifyBindRuntime) Launch(_ context.Context, _ *o.Run, t *o.Task, bind func(o.Location) error) (o.Location, error) {
	loc := r.locs[t.ID]
	return loc, bind(loc)
}
func (r *verifyBindRuntime) Inspect(o.Location) (bool, bool, string) { return true, false, "" }
func (r *verifyBindRuntime) Stop(o.Location)                         {}
func (r *verifyBindRuntime) Wake(context.Context, string, string) bool {
	return true
}

func reviewedIntegration(t *testing.T, mgr *testManager, e *o.Engine, id string) o.Request {
	t.Helper()
	diff, err := mgr.Orchestration().RunGit(t.Context(), e, o.Request{Op: "run.diff", ID: id})
	if err != nil || diff.TreeHash == "" {
		t.Fatalf("review integration: %v", err)
	}
	return o.Request{Op: "run.integrate", ID: id, ConfirmedTreeHash: diff.TreeHash}
}

func workerGit(ctx context.Context, root, index string, input []byte, args ...string) ([]byte, error) {
	return orchsvc.WorkerGit(ctx, root, index, input, args...)
}
