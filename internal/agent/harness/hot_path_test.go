package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"

	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

func TestRuntimeConfigSnapshotPublishesUpdatesConcurrently(t *testing.T) {
	s := newTestSession(t, agent.NewLocalHostEnv(t.TempDir(), false, true), &funcProvider{}, config.DefaultNativeAgentConfig(), nil)
	initial := s.runtimeConfig()
	initialVerify := initial.EffectiveAutoVerify()

	var wg sync.WaitGroup
	done := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-done:
					return
				default:
					snap := s.runtimeConfig()
					_ = snap.EffectiveAutoVerify()
					_ = snap.Web.IsEnabled()
					_ = snap.ContextWindow
					_ = snap.ReasoningEffort
				}
			}
		}()
	}

	s.SetAutoVerify("always")
	s.SetContextWindow(128000, 8192)
	s.SetReasoningEffort("high")
	next := s.runtimeConfigSnapshot()
	next.AutoVerify = "off"
	disabled := false
	next.Web.Enabled = &disabled
	s.UpdateRuntimeConfig(next, config.LLMProviderConfig{})
	_ = s.ReloadSkills(context.Background(), config.NativeSkillsConfig{})

	close(done)
	wg.Wait()

	if initial.EffectiveAutoVerify() != initialVerify {
		t.Fatalf("earlier config snapshot mutated: got %q, want %q", initial.EffectiveAutoVerify(), initialVerify)
	}
	latest := s.runtimeConfig()
	if latest.EffectiveAutoVerify() != "off" {
		t.Fatalf("latest AutoVerify = %q, want off", latest.EffectiveAutoVerify())
	}
	if latest.Web.IsEnabled() {
		t.Fatal("latest Web.IsEnabled() = true, want false")
	}
	if latest.ContextWindow != 128000 || latest.MaxOutputTokens != 8192 {
		t.Fatalf("unexpected context window override: %d/%d", latest.ContextWindow, latest.MaxOutputTokens)
	}
	if latest.ReasoningEffort != "high" {
		t.Fatalf("latest ReasoningEffort = %q, want high", latest.ReasoningEffort)
	}
}

func TestPromptPrefixCacheHitAndInvalidation(t *testing.T) {
	s := newTestSession(t, agent.NewLocalHostEnv(t.TempDir(), false, true), &funcProvider{}, config.DefaultNativeAgentConfig(), nil)
	pm := ProjectMemory{Instructions: "Be concise.", SkillStubs: "skill-a"}
	var cache promptPrefixCache

	sys1, tools1, tok1 := cache.resolve(s, "auto", "on_failure", true, true, RunOverlay{}, pm, "repo-map-v1")
	wantTok1 := llm.EstimatePrefixTokens(sys1, tools1)
	if tok1 != wantTok1 {
		t.Fatalf("prefixTokens = %d, want %d", tok1, wantTok1)
	}

	// Identical inputs must reuse exact cached slices.
	sys2, tools2, tok2 := cache.resolve(s, "auto", "on_failure", true, true, RunOverlay{}, pm, "repo-map-v1")
	if tok2 != tok1 || &sys1[0] != &sys2[0] || (len(tools1) > 0 && &tools1[0] != &tools2[0]) {
		t.Fatal("expected promptPrefixCache hit with identical slice pointers")
	}

	// Mode change invalidates system sections.
	sysMode, _, tokMode := cache.resolve(s, "plan", "on_failure", true, true, RunOverlay{}, pm, "repo-map-v1")
	if &sysMode[0] == &sys1[0] || tokMode != llm.EstimatePrefixTokens(sysMode, tools1) {
		t.Fatal("mode change did not invalidate promptPrefixCache")
	}

	// Disabling web must not mutate Registry's shared StableSpecs cache.
	sharedBefore := s.registry.StableSpecsShared(true)
	hadWebBefore := false
	for _, sp := range sharedBefore {
		if sp.Name == "web_search" || sp.Name == "web_fetch" {
			hadWebBefore = true
		}
	}
	sysNoWeb, toolsNoWeb, tokNoWeb := cache.resolve(s, "auto", "on_failure", false, true, RunOverlay{}, pm, "repo-map-v1")
	if tokNoWeb != llm.EstimatePrefixTokens(sysNoWeb, toolsNoWeb) {
		t.Fatalf("web-disabled prefixTokens = %d, want %d", tokNoWeb, llm.EstimatePrefixTokens(sysNoWeb, toolsNoWeb))
	}
	for _, sp := range toolsNoWeb {
		if sp.Name == "web_search" || sp.Name == "web_fetch" {
			t.Fatalf("web tool %q leaked when web disabled", sp.Name)
		}
	}
	if hadWebBefore {
		stillHasWeb := false
		for _, sp := range s.registry.StableSpecsShared(true) {
			if sp.Name == "web_search" || sp.Name == "web_fetch" {
				stillHasWeb = true
			}
		}
		if !stillHasWeb {
			t.Fatal("applyWebPolicyImmutable mutated Registry's shared StableSpecs cache")
		}
	}

	// AutoVerify, repoMap, Goal overlay, and Registry version changes invalidate cache.
	sysV, toolsV, tokV := cache.resolve(s, "auto", "always", true, true, RunOverlay{}, pm, "repo-map-v1")
	if tokV != llm.EstimatePrefixTokens(sysV, toolsV) || &sysV[0] == &sys1[0] {
		t.Fatal("autoVerify change did not invalidate cache")
	}
	sysMap, _, _ := cache.resolve(s, "auto", "always", true, true, RunOverlay{}, pm, "repo-map-v2")
	if &sysMap[0] == &sysV[0] {
		t.Fatal("repoMap change did not invalidate cache")
	}
	goalOverlay := RunOverlay{Goal: &GoalState{
		ID:        "goal-1",
		Status:    GoalRunning,
		Iteration: 1,
		Config:    GoalConfig{Objective: "ship cache", MaxIterations: 3},
	}}
	sysGoal, _, _ := cache.resolve(s, "auto", "always", true, true, goalOverlay, pm, "repo-map-v2")
	if &sysGoal[0] == &sysMap[0] {
		t.Fatal("Goal overlay change did not invalidate cache")
	}

	// Adding a tool bumps Registry.Version() and refreshes toolSpecs.
	s.registry.Register(extraCacheTestTool{})
	sysReg, toolsReg, tokReg := cache.resolve(s, "auto", "always", true, true, goalOverlay, pm, "repo-map-v2")
	if tokReg != llm.EstimatePrefixTokens(sysReg, toolsReg) || len(toolsReg) != len(tools1)+1 {
		t.Fatalf("Registry update did not refresh cache: got %d tools, want %d", len(toolsReg), len(tools1)+1)
	}
}

type extraCacheTestTool struct{}

func (extraCacheTestTool) Name() string            { return "cache_probe_extra" }
func (extraCacheTestTool) Description() string     { return "extra probe tool" }
func (extraCacheTestTool) Kind() string            { return "read" }
func (extraCacheTestTool) ReadOnly() bool          { return true }
func (extraCacheTestTool) Schema() json.RawMessage { return json.RawMessage(`{"type":"object"}`) }
func (extraCacheTestTool) Execute(context.Context, *tools.ExecContext, json.RawMessage) tools.ToolOutput {
	return tools.ToolOutput{Text: "ok"}
}

func TestSessionStoreActiveMessagesViewAndIncrementalTokens(t *testing.T) {
	dir := t.TempDir()
	st, err := OpenSessionStore(dir, t.TempDir(), "view-test")
	if err != nil {
		t.Fatalf("OpenSessionStore: %v", err)
	}

	assertExact := func(label string) {
		t.Helper()
		msgs, toks, total := st.ActiveMessagesView()
		if len(msgs) != len(toks) {
			t.Fatalf("%s: len(msgs)=%d len(toks)=%d", label, len(msgs), len(toks))
		}
		wantTotal := llm.EstimateMessagesTokens(llm.StreamRequest{Messages: msgs})
		if total != wantTotal {
			t.Fatalf("%s: total=%d want=%d", label, total, wantTotal)
		}
		sum := 0
		for i, m := range msgs {
			wantMsg := llm.EstimateMessageTokens(m)
			if toks[i] != wantMsg {
				t.Fatalf("%s: toks[%d]=%d want=%d", label, i, toks[i], wantMsg)
			}
			sum += toks[i]
		}
		if sum != total {
			t.Fatalf("%s: sum(toks)=%d != total=%d", label, sum, total)
		}
	}

	n1, err := st.Append(SessionNode{Kind: NodeMessage, Message: &llm.Message{
		Role:  llm.RoleUser,
		Parts: []llm.ContentPart{{Type: "text", Text: "hello world"}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	assertExact("after user")

	// Orphan tool_use forces synthetic tool_result during recovery.
	_, err = st.Append(SessionNode{Kind: NodeMessage, Message: &llm.Message{
		Role: llm.RoleAssistant,
		Parts: []llm.ContentPart{{
			Type:       "tool_use",
			ToolCallID: "call-1",
			ToolName:   "Read",
		}},
	}})
	if err != nil {
		t.Fatal(err)
	}
	assertExact("after orphan tool_use")

	// Add matching tool_result with oversized text to exercise MicroCompactUpToWithTokens.
	bigText := strings.Repeat("line of output\n", 300)
	if _, err := st.Append(SessionNode{Kind: NodeMessage, Message: &llm.Message{
		Role: llm.RoleTool,
		Parts: []llm.ContentPart{{
			Type:       "tool_result",
			ToolCallID: "call-1",
			ToolName:   "Read",
			Text:       bigText,
		}},
	}}); err != nil {
		t.Fatal(err)
	}
	assertExact("after tool_result")

	msgs, toks, total := st.ActiveMessagesView()
	pruned, pToks, pTotal, count := MicroCompactUpToWithTokens(msgs, toks, total, len(msgs))
	if count == 0 {
		t.Fatal("expected oversized tool_result to be pruned")
	}
	wantPruned := llm.EstimateMessagesTokens(llm.StreamRequest{Messages: pruned})
	if pTotal != wantPruned {
		t.Fatalf("pruned total=%d want=%d", pTotal, wantPruned)
	}
	if len(pToks) != len(pruned) {
		t.Fatalf("pruned len(toks)=%d len(msgs)=%d", len(pToks), len(pruned))
	}

	// Branch back with SetLeaf.
	if err := st.SetLeaf(n1.ID); err != nil {
		t.Fatal(err)
	}
	assertExact("after SetLeaf")

	// Stage-2 compaction node.
	if _, err := st.Append(SessionNode{
		Kind:    NodeCompaction,
		Summary: "summarized earlier turn",
	}); err != nil {
		t.Fatal(err)
	}
	assertExact("after compaction")

	// Concurrent reader/writer smoke test for -race.
	var wg sync.WaitGroup
	done := make(chan struct{})
	wg.Add(1)
	go func() {
		defer wg.Done()
		for {
			select {
			case <-done:
				return
			default:
				_, _, _ = st.ActiveMessagesView()
			}
		}
	}()
	for i := 0; i < 10; i++ {
		if _, err := st.Append(SessionNode{Kind: NodeMessage, Message: &llm.Message{
			Role:  llm.RoleUser,
			Parts: []llm.ContentPart{{Type: "text", Text: fmt.Sprintf("msg %d", i)}},
		}}); err != nil {
			close(done)
			wg.Wait()
			t.Fatal(err)
		}
	}
	close(done)
	wg.Wait()
	assertExact("after concurrent writes")
}

func BenchmarkTurnHotPathPrefixAndTokens(b *testing.B) {
	dir := b.TempDir()
	s, err := NewSession(Options{
		SessionDir:    dir,
		CheckpointDir: b.TempDir(),
		ScratchDir:    b.TempDir(),
		WorkspaceKey:  dir,
		Config:        config.DefaultNativeAgentConfig(),
		ProviderID:    "bench",
		Provider:      &funcProvider{},
		Model:         "bench-model",
		Host:          agent.NewLocalHostEnv(dir, false, true),
	})
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { s.Close() })
	store := s.Store()
	for i := 0; i < 100; i++ {
		role := llm.RoleUser
		if i%2 == 1 {
			role = llm.RoleAssistant
		}
		if _, err := store.Append(SessionNode{
			Kind: NodeMessage,
			Message: &llm.Message{
				Role:  role,
				Parts: []llm.ContentPart{{Type: "text", Text: strings.Repeat("sample conversation text ", 16)}},
			},
		}); err != nil {
			b.Fatal(err)
		}
	}
	pm := ProjectMemory{Instructions: "Project rules"}
	var cache promptPrefixCache
	// Warm caches once before steady-state loop.
	_, _, _ = cache.resolve(s, "auto", "on_failure", true, true, RunOverlay{}, pm, "repo-map")
	_, _, _ = store.ActiveMessagesView()

	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		cfg := s.runtimeConfig()
		_, _, prefixTok := cache.resolve(s, "auto", cfg.EffectiveAutoVerify(), cfg.Web.IsEnabled(), true, RunOverlay{}, pm, "repo-map")
		msgs, toks, total := store.ActiveMessagesView()
		_, _, total, _ = MicroCompactUpToWithTokens(msgs, toks, total, 0)
		if prefixTok+total == 0 {
			b.Fatal("unexpected zero tokens")
		}
	}
}
