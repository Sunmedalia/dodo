package core

import (
	"context"
	"reflect"
	"sync"
	"testing"
	"time"

	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/group"
)

type captureScopeProvider struct {
	mu   sync.Mutex
	reqs []llm.StreamRequest
}

func (p *captureScopeProvider) ID() string   { return "capture" }
func (p *captureScopeProvider) Kind() string { return "openai" }
func (p *captureScopeProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsTools: true}
}
func (p *captureScopeProvider) Stream(_ context.Context, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
	p.mu.Lock()
	p.reqs = append(p.reqs, req)
	p.mu.Unlock()
	emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "ok"})
	return llm.Usage{InputTokens: 10, OutputTokens: 5}, "end_turn", nil
}

func specNameSet(specs []llm.ToolSpec) map[string]bool {
	out := make(map[string]bool, len(specs))
	for _, sp := range specs {
		out[sp.Name] = true
	}
	return out
}

func stringNameSet(names []string) map[string]bool {
	out := make(map[string]bool, len(names))
	for _, n := range names {
		out[n] = true
	}
	return out
}

func runnerToolSets(t *testing.T, cr *customBackendRunner) (active map[string]bool, all map[string]bool) {
	t.Helper()
	cs, ok := cr.sess.(ConfigurableSession)
	if !ok {
		t.Fatalf("session %T does not implement ConfigurableSession", cr.sess)
	}
	act, def := cs.ToolNames()
	active = stringNameSet(act)
	all = stringNameSet(act)
	for _, n := range def {
		all[n] = true
	}
	return active, all
}

func TestToolScopingStandaloneWorkerAndGroupSessions(t *testing.T) {
	cfg := testNativeConfig("openai", "gpt-5")
	cfg.AgentSecrets = map[string]string{"openai": "sk-test"}

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      cfg,
		InboxPath:   t.TempDir() + "/inbox.jsonl",
		SkipTermPTY: true,
	})
	defer mgr.Close()

	providerFn := func(string, config.LLMProviderConfig, string, string) (llm.Provider, error) {
		return &stubLLMProvider{reply: "ok"}, nil
	}

	allWorkerNames := []string{
		"WorkerStart", "WorkerStop", "TaskCreate", "WorkerReport",
		"NoticeAck", "WorkerList", "TaskStatus", "TaskWait",
	}
	dispatchedWorkerNames := []string{
		"WorkerReport", "NoticeAck", "WorkerList", "TaskStatus", "TaskWait",
	}
	nonAdminGroupNames := []string{
		"GroupPost", "GroupPass", "GroupClaim", "GroupRead", "GroupMembers",
	}
	allGroupNames := append(append([]string(nil), nonAdminGroupNames...), "GroupSetHistory")

	// 1. Ordinary standalone native pane: NO Group* and NO Worker* tools in StableSpecs,
	//    while all registered tools remain reachable via registry.Get when deferred.
	ws := mgr.ActiveWorkspace()
	standalonePane := ws.ActivePane()
	if standalonePane == nil || standalonePane.Kind != PaneAgent || standalonePane.Agent == nil {
		t.Fatal("expected standalone PaneAgent")
	}
	standalonePane.Agent.SetProviderFactory(providerFn)
	initStandalone, err := standalonePane.Agent.openBackendRunner(context.Background(), "")
	if err != nil {
		t.Fatalf("standalone openBackendRunner: %v", err)
	}
	defer initStandalone.runner.Close()
	standaloneSpecs, standaloneAll := runnerToolSets(t, initStandalone.runner)
	for _, name := range append(append([]string(nil), allWorkerNames...), allGroupNames...) {
		if standaloneSpecs[name] {
			t.Fatalf("standalone session leaked %q into StableSpecs", name)
		}
	}
	for _, name := range []string{"WorkerStart", "WorkerStop", "TaskCreate", "NoticeAck", "WorkerList", "TaskStatus", "TaskWait"} {
		if !standaloneAll[name] {
			t.Fatalf("deferred worker tool %q not reachable via registry.Get", name)
		}
	}
	for _, name := range allGroupNames {
		if !standaloneAll[name] {
			t.Fatalf("deferred group tool %q not reachable via registry.Get", name)
		}
	}

	// 2. Dispatched worker native session (DODO_DISPATCH_ID=dp_1):
	//    has WorkerReport, NoticeAck, WorkerList, TaskStatus, TaskWait and NO Group* tools.
	workerPane, _ := mgr.Layouts().newTabIn(ws.ID, PaneAgent, false, terminalSpawnOpts{
		Title:    "worker",
		ExtraEnv: []string{"DODO_DISPATCH_ID=dp_1"},
	})
	if workerPane == nil || workerPane.Agent == nil {
		t.Fatal("failed to create dispatched worker PaneAgent")
	}
	workerPane.Agent.SetProviderFactory(providerFn)
	initWorker, err := workerPane.Agent.openBackendRunner(context.Background(), "")
	if err != nil {
		t.Fatalf("worker openBackendRunner: %v", err)
	}
	defer initWorker.runner.Close()
	workerSpecs, workerAll := runnerToolSets(t, initWorker.runner)
	for _, name := range dispatchedWorkerNames {
		if !workerSpecs[name] {
			t.Fatalf("dispatched worker missing %q in StableSpecs", name)
		}
	}
	for _, name := range append([]string{"WorkerStart", "WorkerStop", "TaskCreate"}, allGroupNames...) {
		if workerSpecs[name] {
			t.Fatalf("dispatched worker leaked %q into StableSpecs", name)
		}
		if name == "WorkerStart" || name == "WorkerStop" || name == "TaskCreate" {
			continue // workerTools omits coordinator-only tools when dispatch != ""
		}
		if !workerAll[name] {
			t.Fatalf("deferred group tool %q not reachable via registry.Get on worker", name)
		}
	}

	// 3. Non-admin group member: has GroupPost..GroupMembers, NO GroupSetHistory, NO Worker*.
	g, err := mgr.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	peerMem, err := mgr.AddGroupMember(context.Background(), group.AddMemberRequest{
		Group:   g.ID,
		AgentID: config.NativeAgentID,
		Alias:   "peer",
		Admin:   false,
	})
	if err != nil {
		t.Fatalf("AddGroupMember peer: %v", err)
	}
	peerPane := mgr.Queries().PaneReferences()[mgr.WorkerPaneID(peerMem.PaneUID)]
	if peerPane == nil || peerPane.Agent == nil {
		t.Fatal("missing peer PaneAgent")
	}
	peerPane.Agent.SetProviderFactory(providerFn)
	initPeer, err := peerPane.Agent.openBackendRunner(context.Background(), "")
	if err != nil {
		t.Fatalf("peer openBackendRunner: %v", err)
	}
	defer initPeer.runner.Close()
	peerSpecs, peerAll := runnerToolSets(t, initPeer.runner)
	for _, name := range nonAdminGroupNames {
		if !peerSpecs[name] {
			t.Fatalf("non-admin group member missing %q in StableSpecs", name)
		}
	}
	if peerSpecs["GroupSetHistory"] {
		t.Fatal("non-admin group member must NOT expose GroupSetHistory in StableSpecs")
	}
	if !peerAll["GroupSetHistory"] {
		t.Fatal("GroupSetHistory must remain reachable via registry.Get when deferred")
	}
	for _, name := range allWorkerNames {
		if peerSpecs[name] {
			t.Fatalf("non-admin group member leaked worker tool %q into StableSpecs", name)
		}
	}

	// 4. Admin group member: has all 6 Group* tools including GroupSetHistory, NO Worker*.
	adminMem, err := mgr.AddGroupMember(context.Background(), group.AddMemberRequest{
		Group:   g.ID,
		AgentID: config.NativeAgentID,
		Alias:   "lead",
		Admin:   true,
	})
	if err != nil {
		t.Fatalf("AddGroupMember lead: %v", err)
	}
	adminPane := mgr.Queries().PaneReferences()[mgr.WorkerPaneID(adminMem.PaneUID)]
	if adminPane == nil || adminPane.Agent == nil {
		t.Fatal("missing admin PaneAgent")
	}
	adminPane.Agent.SetProviderFactory(providerFn)
	initAdmin, err := adminPane.Agent.openBackendRunner(context.Background(), "")
	if err != nil {
		t.Fatalf("admin openBackendRunner: %v", err)
	}
	defer initAdmin.runner.Close()
	adminSpecs, _ := runnerToolSets(t, initAdmin.runner)
	for _, name := range allGroupNames {
		if !adminSpecs[name] {
			t.Fatalf("admin group member missing %q in StableSpecs", name)
		}
	}
	for _, name := range allWorkerNames {
		if adminSpecs[name] {
			t.Fatalf("admin group member leaked worker tool %q into StableSpecs", name)
		}
	}
}

func TestToolScopingAttachAdminToggleAndMCPCallPreTurn1(t *testing.T) {
	cfg := testNativeConfig("openai", "gpt-5")
	cfg.AgentSecrets = map[string]string{"openai": "sk-test"}
	cfg.NativeAgent.MCPServers = map[string]config.MCPServerConfig{
		"demo": {Transport: "http", URL: "https://mock.local/rpc"},
	}

	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        t.TempDir(),
		Config:      cfg,
		InboxPath:   t.TempDir() + "/inbox.jsonl",
		SkipTermPTY: true,
	})
	defer mgr.Close()

	providerFn := func(string, config.LLMProviderConfig, string, string) (llm.Provider, error) {
		return &stubLLMProvider{reply: "ok"}, nil
	}

	// Install an active runner on the standalone pane before attaching it to a group.
	ws := mgr.ActiveWorkspace()
	p := ws.ActivePane()
	p.Agent.SetProviderFactory(providerFn)
	initRes, err := p.Agent.openBackendRunner(context.Background(), "")
	if err != nil {
		t.Fatalf("openBackendRunner: %v", err)
	}
	if !p.Agent.installBackendRunner(context.Background(), initRes, nil) {
		t.Fatal("installBackendRunner failed")
	}
	cr := p.Agent.runner.(*customBackendRunner)

	// Configured MCP server + default "auto" mode must activate mcp_call before Turn 1.
	specsBefore, _ := runnerToolSets(t, cr)
	if !specsBefore["mcp_tool_search"] || !specsBefore["mcp_call"] {
		t.Fatalf("expected mcp_tool_search and mcp_call active before Turn 1 when MCP servers configured, got search=%v call=%v", specsBefore["mcp_tool_search"], specsBefore["mcp_call"])
	}
	if specsBefore["GroupPost"] || specsBefore["GroupSetHistory"] {
		t.Fatal("ordinary pane should not have Group* tools before attach")
	}

	// Attach pane as non-admin in group 1 -> GroupPost..GroupMembers promote into active registry.
	eng, err := mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g1, err := mgr.EnsureDefaultGroup()
	if err != nil {
		t.Fatal(err)
	}
	mem1, err := mgr.AddGroupMember(context.Background(), group.AddMemberRequest{
		Group:  g1.ID,
		Pane:   p.UID,
		Alias:  "attached",
		Source: group.SourceAttached,
		Admin:  false,
	})
	if err != nil {
		t.Fatalf("AddGroupMember attach g1: %v", err)
	}
	specsAfterAttach, _ := runnerToolSets(t, cr)
	for _, name := range []string{"GroupPost", "GroupPass", "GroupClaim", "GroupRead", "GroupMembers"} {
		if !specsAfterAttach[name] {
			t.Fatalf("attached pane missing %q after attach", name)
		}
	}
	if specsAfterAttach["GroupSetHistory"] {
		t.Fatal("non-admin attach should not promote GroupSetHistory")
	}

	// Attach same pane as admin in group 2 -> GroupSetHistory promotes immediately.
	g2, err := eng.Store().CreateGroup("admins", "", ws.ID, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	mem2, err := mgr.AddGroupMember(context.Background(), group.AddMemberRequest{
		Group:  g2.ID,
		Pane:   p.UID,
		Alias:  "attached-admin",
		Source: group.SourceAttached,
		Admin:  true,
	})
	if err != nil {
		t.Fatalf("AddGroupMember attach g2: %v", err)
	}
	if specsAdmin, _ := runnerToolSets(t, cr); !specsAdmin["GroupSetHistory"] {
		t.Fatal("admin attach in second group should promote GroupSetHistory")
	}

	// Toggling admin off on g1 still leaves pane admin because it is admin in g2.
	off := false
	if _, err := mgr.Groups().UpdateGroupMember(context.Background(), group.UpdateMemberRequest{
		Group:  g1.ID,
		Member: mem1.ID,
		Admin:  &off,
	}); err != nil {
		t.Fatal(err)
	}
	if _, isAdmin, _ := p.Agent.ToolScope(); !isAdmin {
		t.Fatal("pane admin in g2 should retain toolScopeGroupAdmin=true")
	}

	// Toggling admin off on g2 updates ToolScope() to isAdmin=false without busting active cache mid-session.
	cs := cr.sess.(ConfigurableSession)
	activeBefore, _ := cs.ToolNames()
	if _, err := mgr.Groups().UpdateGroupMember(context.Background(), group.UpdateMemberRequest{
		Group:  g2.ID,
		Member: mem2.ID,
		Admin:  &off,
	}); err != nil {
		t.Fatal(err)
	}
	activeAfter, _ := cs.ToolNames()
	if !reflect.DeepEqual(activeBefore, activeAfter) {
		t.Fatal("revoking admin mid-session must not mutate active StableSpecs cache")
	}
	isMem, isAdmin, _ := p.Agent.ToolScope()
	if !isMem || isAdmin {
		t.Fatalf("expected ToolScope() = (true, false, _), got (%v, %v)", isMem, isAdmin)
	}

	// Verify SetMuxHooks derives isDispatchedWorker from DODO_DISPATCH_ID=, and
	// sessions without MCP servers keep mcp_call deferred.
	cfgNoMCP := testNativeConfig("openai", "gpt-5")
	cfgNoMCP.AgentSecrets = map[string]string{"openai": "sk-test"}
	ctrl := NewAgentController(t.TempDir(), cfgNoMCP, nil, nil, nil)
	ctrl.SetProviderFactory(providerFn)
	ctrl.orchestrationTools = mgr.Orchestration().workerTools("pn_manual", []string{"DODO_DISPATCH_ID=dp_9"})
	ctrl.SetMuxHooks([]string{"DODO_DISPATCH_ID=dp_9"}, nil)
	initManual, err := ctrl.openBackendRunner(context.Background(), "")
	if err != nil {
		t.Fatalf("manual openBackendRunner: %v", err)
	}
	defer initManual.runner.Close()
	manualSpecs, _ := runnerToolSets(t, initManual.runner)
	if !manualSpecs["WorkerReport"] || manualSpecs["mcp_call"] {
		t.Fatalf("unexpected specs on manual controller: WorkerReport=%v mcp_call=%v", manualSpecs["WorkerReport"], manualSpecs["mcp_call"])
	}

	// End-to-end Turn 1 request check: standalone pane sends NO Group*/Worker* schemas in req.Tools,
	// whereas reopen/admin-upgrade via UpdateGroupMember(Restart=true) updates Turn 1 req.Tools accurately.
	standaloneCap := &captureScopeProvider{}
	standaloneTurn := NewAgentController(t.TempDir(), cfgNoMCP, nil, nil, nil)
	defer standaloneTurn.Close()
	standaloneTurn.orchestrationTools = append(mgr.Orchestration().workerTools("pn_turn", nil), mgr.Groups().groupTools("pn_turn")...)
	standaloneTurn.SetProviderFactory(func(string, config.LLMProviderConfig, string, string) (llm.Provider, error) {
		return standaloneCap, nil
	})
	if err := standaloneTurn.Send("hello", nil); err != nil {
		t.Fatalf("standalone Send: %v", err)
	}
	deadline := time.Now().Add(4 * time.Second)
	for standaloneTurn.RunningNative() && time.Now().Before(deadline) {
		time.Sleep(5 * time.Millisecond)
	}
	standaloneCap.mu.Lock()
	if len(standaloneCap.reqs) != 1 {
		standaloneCap.mu.Unlock()
		t.Fatalf("expected 1 standalone turn request, got %d", len(standaloneCap.reqs))
	}
	turn1Names := specNameSet(standaloneCap.reqs[0].Tools)
	standaloneCap.mu.Unlock()
	for _, bad := range []string{"GroupPost", "GroupSetHistory", "WorkerStart", "WorkerReport", "TaskWait"} {
		if turn1Names[bad] {
			t.Fatalf("standalone Turn 1 req.Tools leaked %q", bad)
		}
	}

	// Reopen & restart a spawned group member with Admin toggled on -> new pane exposes GroupSetHistory.
	spawnedPeer, err := mgr.AddGroupMember(context.Background(), group.AddMemberRequest{
		Group:   g1.ID,
		AgentID: config.NativeAgentID,
		Alias:   "spawned-peer",
		Admin:   false,
	})
	if err != nil {
		t.Fatalf("AddGroupMember spawned-peer: %v", err)
	}
	on := true
	restartedAdmin, err := mgr.Groups().UpdateGroupMember(context.Background(), group.UpdateMemberRequest{
		Group:   g1.ID,
		Member:  spawnedPeer.ID,
		Admin:   &on,
		Restart: true,
	})
	if err != nil {
		t.Fatalf("UpdateGroupMember restart admin=true: %v", err)
	}
	restartedPane := mgr.Queries().PaneReferences()[mgr.WorkerPaneID(restartedAdmin.PaneUID)]
	if restartedPane == nil || restartedPane.Agent == nil {
		t.Fatal("missing restarted admin pane")
	}
	restartedPane.Agent.SetProviderFactory(providerFn)
	initRestarted, err := restartedPane.Agent.openBackendRunner(context.Background(), "")
	if err != nil {
		t.Fatalf("restarted openBackendRunner: %v", err)
	}
	defer initRestarted.runner.Close()
	if restartedSpecs, _ := runnerToolSets(t, initRestarted.runner); !restartedSpecs["GroupSetHistory"] {
		t.Fatal("restarted admin member missing GroupSetHistory")
	}

	// Close & reopen keeps admin tool scope intact.
	if err := mgr.ClosePane(restartedPane.ID); err != nil {
		t.Fatalf("ClosePane: %v", err)
	}
	reopened, err := mgr.Groups().ReopenGroupMember(context.Background(), g1.ID, restartedAdmin.ID, nil)
	if err != nil {
		t.Fatalf("ReopenGroupMember: %v", err)
	}
	reopenedPane := mgr.Queries().PaneReferences()[mgr.WorkerPaneID(reopened.PaneUID)]
	if reopenedPane == nil || reopenedPane.Agent == nil {
		t.Fatal("missing reopened admin pane")
	}
	reopenedPane.Agent.SetProviderFactory(providerFn)
	initReopened, err := reopenedPane.Agent.openBackendRunner(context.Background(), "")
	if err != nil {
		t.Fatalf("reopened openBackendRunner: %v", err)
	}
	defer initReopened.runner.Close()
	if reopenedSpecs, _ := runnerToolSets(t, initReopened.runner); !reopenedSpecs["GroupSetHistory"] {
		t.Fatal("reopened admin member missing GroupSetHistory")
	}
}
