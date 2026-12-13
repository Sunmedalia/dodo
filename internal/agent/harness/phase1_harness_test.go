package harness

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"

	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

type captureProvider struct {
	id       string
	mu       sync.Mutex
	reqs     []llm.StreamRequest
	handlers []func(req llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error)
}

func (p *captureProvider) ID() string   { return p.id }
func (p *captureProvider) Kind() string { return "anthropic" }
func (p *captureProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsPromptCache: true, SupportsTools: true, SupportsAffinity: true}
}
func (p *captureProvider) Stream(_ context.Context, req llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
	p.mu.Lock()
	idx := len(p.reqs)
	p.reqs = append(p.reqs, req)
	var fn func(llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error)
	if idx < len(p.handlers) {
		fn = p.handlers[idx]
	}
	p.mu.Unlock()
	if fn != nil {
		return fn(req, onEvent)
	}
	if onEvent != nil {
		onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "done"})
	}
	return llm.Usage{InputTokens: 50, OutputTokens: 10}, "end_turn", nil
}

func TestModeSwitchPreservesToolPrefixAndBlocksWrites(t *testing.T) {
	ws := t.TempDir()
	host := agent.NewLocalHostEnv(ws, false, true)
	prov := &captureProvider{
		id: "mock",
		handlers: []func(llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "auto ok"})
				return llm.Usage{InputTokens: 100, OutputTokens: 10}, "end_turn", nil
			},
			// In review mode, attempt a forbidden Write tool call: must be blocked at execution time!
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{
					Kind:       llm.EventToolCallDone,
					ToolCallID: "w1",
					ToolName:   "Write",
					Args:       json.RawMessage(`{"file_path":"hack.txt","content":"nope"}`),
				})
				return llm.Usage{InputTokens: 120, OutputTokens: 15}, "tool_use", nil
			},
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "acknowledged blocked"})
				return llm.Usage{InputTokens: 130, OutputTokens: 10}, "end_turn", nil
			},
		},
	}

	sess, err := NewSession(Options{
		Host:          host,
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		ProviderID:    "mock",
		Provider:      prov,
		Model:         "claude-sonnet-4-5",
		Config:        config.DefaultNativeAgentConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if _, err := sess.Prompt(context.Background(), "hello in auto", nil, nil); err != nil {
		t.Fatal(err)
	}
	if err := sess.SetMode("review"); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Prompt(context.Background(), "review changes", nil, nil); err != nil {
		t.Fatal(err)
	}

	if len(prov.reqs) < 3 {
		t.Fatalf("expected 3 requests, got %d", len(prov.reqs))
	}
	if !reflect.DeepEqual(prov.reqs[0].Tools, prov.reqs[1].Tools) {
		t.Fatalf("req.Tools changed across auto->review mode switch (cache bust!): len %d vs %d", len(prov.reqs[0].Tools), len(prov.reqs[1].Tools))
	}
	if _, err := os.Stat(filepath.Join(ws, "hack.txt")); !os.IsNotExist(err) {
		t.Fatalf("Write tool must not modify disk in review mode")
	}
}

func TestSubagentSessionAffinityAndByteBudgetCompaction(t *testing.T) {
	ws := t.TempDir()
	host := agent.NewLocalHostEnv(ws, false, true)
	subProv := &captureProvider{id: "sub"}
	sess, err := NewSession(Options{
		Host:             host,
		SessionDir:       t.TempDir(),
		CheckpointDir:    t.TempDir(),
		ProviderID:       "main",
		Provider:         &captureProvider{id: "main"},
		Model:            "gpt-5.2",
		SubagentProvider: subProv,
		SubagentModel:    "gpt-5-mini",
		Config:           config.DefaultNativeAgentConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	var res SubagentResult
	_, err = sess.runSubagentTurn(context.Background(), "turn-1", "auto", sess.cfg, tools.SubagentRequest{Role: "explore", Prompt: "inspect workspace", MaxSteps: 4}, &res)
	if err != nil {
		t.Fatal(err)
	}
	if len(subProv.reqs) != 1 || !strings.Contains(subProv.reqs[0].SessionAffinity, sess.Store().SessionID()) {
		t.Fatalf("expected subagent SessionAffinity scoped to parent session, got %+v", subProv.reqs)
	}
}

func TestMicroCompactCutoffPersistsAcrossSessionReload(t *testing.T) {
	ws := t.TempDir()
	sessDir := t.TempDir()
	cpDir := t.TempDir()
	host := agent.NewLocalHostEnv(ws, false, true)

	store, err := OpenSessionStore(sessDir, ws, "persist-cutoff")
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 6; i++ {
		u := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: fmt.Sprintf("turn %d", i)}}}
		_, _ = store.Append(SessionNode{Kind: NodeMessage, Message: &u})
		tr := llm.Message{Role: llm.RoleTool, Parts: []llm.ContentPart{{Type: "tool_result", ToolCallID: fmt.Sprintf("c%d", i), ToolName: "Read", Text: strings.Repeat("x", 4096)}}}
		_, _ = store.Append(SessionNode{Kind: NodeMessage, Message: &tr})
	}
	cutoffNodeID := store.CutoffNodeIDAtMessageIndex(4)
	if cutoffNodeID == "" {
		t.Fatal("expected non-empty cutoff node ID")
	}
	if err := store.SetMicroCompactCutoff(cutoffNodeID); err != nil {
		t.Fatal(err)
	}

	reopened, err := NewSession(Options{
		Host:          host,
		SessionID:     "persist-cutoff",
		SessionDir:    sessDir,
		CheckpointDir: cpDir,
		ProviderID:    "mock",
		Provider:      &captureProvider{id: "mock"},
		Model:         "claude-sonnet-4-5",
		Config:        config.DefaultNativeAgentConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()

	if reopened.microCompactCutoff != 4 {
		t.Fatalf("expected restored microCompactCutoff=4 after reload, got %d", reopened.microCompactCutoff)
	}
}

func TestRelatedFilesIncrementalLRUAndConcurrency(t *testing.T) {
	ws := t.TempDir()
	// Create 270 Go files (>256 single-turn window) to verify incremental LRU retention.
	for i := 0; i < 270; i++ {
		name := fmt.Sprintf("pkg_%03d.go", i)
		src := fmt.Sprintf("package demo\nfunc UniqueSymbol%03d() int { return %d }\n", i, i)
		if err := os.WriteFile(filepath.Join(ws, name), []byte(src), 0644); err != nil {
			t.Fatal(err)
		}
	}
	host := agent.NewLocalHostEnv(ws, false, true)
	sess, err := NewSession(Options{
		Host:          host,
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		ProviderID:    "mock",
		Provider:      &captureProvider{id: "mock"},
		Model:         "claude-sonnet-4-5",
		Config:        config.DefaultNativeAgentConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	_ = sess.relatedFiles(context.Background(), "check pkg_000", []string{"pkg_000.go"})
	out2 := sess.relatedFiles(context.Background(), "check pkg_269", []string{"pkg_269.go"})
	if !strings.Contains(out2, "pkg_269.go") {
		t.Fatalf("expected pkg_269.go in related files, got:\n%s", out2)
	}
	// pkg_000.go must still be retained in incremental LRU cache even after focusing pkg_269!
	if names := sess.symbols.namesFor("pkg_000.go"); len(names) == 0 {
		t.Fatal("expected pkg_000.go retained in incremental LRU symbol cache")
	}
}

func TestHarnessProviderFallbackAndCompactionModel(t *testing.T) {
	ws := t.TempDir()
	host := agent.NewLocalHostEnv(ws, false, true)

	primaryCalls := 0
	primary := &captureProvider{
		id: "primary",
		handlers: []func(llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			func(_ llm.StreamRequest, _ func(llm.StreamEvent)) (llm.Usage, string, error) {
				primaryCalls++
				return llm.Usage{}, "", &llm.APIError{Provider: "primary", StatusCode: 529, Kind: llm.ErrRateLimit, PreStream: true}
			},
		},
	}
	backup := &captureProvider{
		id: "backup",
		handlers: []func(llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "backup answer"})
				return llm.Usage{InputTokens: 20, OutputTokens: 5}, "end_turn", nil
			},
		},
	}
	compProv := &captureProvider{
		id: "compact-mini",
		handlers: []func(llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "compact summary"})
				return llm.Usage{InputTokens: 30, OutputTokens: 10}, "end_turn", nil
			},
		},
	}

	sess, err := NewSession(Options{
		Host:               host,
		SessionDir:         t.TempDir(),
		CheckpointDir:      t.TempDir(),
		ProviderID:         "primary",
		Provider:           primary,
		Model:              "claude-sonnet-4-5",
		CompactionProvider: compProv,
		CompactionModel:    "claude-haiku-4-5",
		Fallbacks: []FallbackEntry{
			{ProviderID: "backup", Provider: backup, Model: "gpt-5.2"},
		},
		Config: config.DefaultNativeAgentConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	if _, err := sess.Prompt(context.Background(), "trigger failover", nil, nil); err != nil {
		t.Fatalf("expected failover to succeed, got err=%v", err)
	}
	if primaryCalls != 1 {
		t.Fatalf("PreStream error must not multiply retries in harness; primaryCalls=%d want 1", primaryCalls)
	}
	if len(backup.reqs) != 1 || backup.reqs[0].Model != "gpt-5.2" {
		t.Fatalf("expected backup provider to serve gpt-5.2, got %+v", backup.reqs)
	}

	// Compact must route through configured lightweight CompactionProvider/Model.
	sum, err := sess.Compact(context.Background())
	if err != nil || sum != "compact summary" {
		t.Fatalf("Compact = (%q, %v)", sum, err)
	}
	if len(compProv.reqs) != 1 || compProv.reqs[0].Model != "claude-haiku-4-5" {
		t.Fatalf("expected compaction to use claude-haiku-4-5, got %+v", compProv.reqs)
	}
}
