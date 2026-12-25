package agentctrl

import (
	"fmt"
	"sync"
	"testing"

	"dodo/internal/config"
)

func TestAgentControllerSnapshotCachesItemsAndModelMeta(t *testing.T) {
	cfg := config.Default()
	cfg.NativeAgent.ContextWindow = 64000
	cfg.NativeAgent.Providers = map[string]config.LLMProviderConfig{
		"openai": {Models: []config.ModelConfig{{ID: "gpt-4o"}}},
	}
	ag := NewAgentController(t.TempDir(), cfg, nil, nil, nil)
	ag.mu.Lock()
	ag.providerID = "openai"
	ag.model = "gpt-4o"
	ag.modelOverridden = true
	ag.mu.Unlock()
	ag.AppendSystem("first")
	ag.AppendSystem("second")

	s1 := ag.Snapshot()
	s2 := ag.Snapshot()
	if len(s1.Items) != 2 || len(s2.Items) != 2 {
		t.Fatalf("unexpected item count: %d / %d", len(s1.Items), len(s2.Items))
	}
	if &s1.Items[0] != &s2.Items[0] {
		t.Fatal("expected Snapshot to reuse cached immutable Items slice when unchanged")
	}

	// Non-item metadata updates must keep reusing cached Items slice.
	ag.mu.Lock()
	ag.outputRate = 42.5
	ag.lastPrompt = 1234
	ag.mu.Unlock()
	s3 := ag.Snapshot()
	if &s3.Items[0] != &s1.Items[0] {
		t.Fatal("expected non-item update to keep reusing cached Items slice")
	}
	if s3.OutputTokensPerSecond != 42.5 || s3.LastPrompt != 1234 {
		t.Fatalf("unexpected telemetry: rate=%v prompt=%d", s3.OutputTokensPerSecond, s3.LastPrompt)
	}

	// AppendSystem invalidates itemsSnap.
	ag.AppendSystem("third")
	s4 := ag.Snapshot()
	if len(s4.Items) != 3 || &s4.Items[0] == &s1.Items[0] {
		t.Fatal("expected AppendSystem to invalidate cached Items slice")
	}

	// ToggleItem invalidates itemsSnap even though slice length is unchanged.
	ag.mu.Lock()
	ag.appendItemLocked(TranscriptItem{ID: "think-1", Kind: ItemThinking, Text: "hmm", Collapsed: true})
	ag.mu.Unlock()
	sBeforeToggle := ag.Snapshot()
	ag.ToggleItem("think-1")
	sAfterToggle := ag.Snapshot()
	if !sBeforeToggle.Items[len(sBeforeToggle.Items)-1].Collapsed || sAfterToggle.Items[len(sAfterToggle.Items)-1].Collapsed {
		t.Fatal("ToggleItem change was not reflected in Snapshot")
	}

	// UpdateConfig bumps cfgVersion and invalidates modelMetaCache.
	nextCfg := cfg
	nextCfg.NativeAgent.ContextWindow = 128000
	ag.UpdateConfig(nextCfg)
	s5 := ag.Snapshot()
	if s5.ContextWindow != 128000 {
		t.Fatalf("expected ContextWindow 128000 after UpdateConfig, got ctx=%d fallback=%d", s5.ContextWindow, s5.FallbackWindow)
	}
	if mc := ag.modelMetaCache.Load(); mc == nil || mc.cfgVersion != ag.cfgVersion {
		t.Fatalf("expected modelMetaCache updated to cfgVersion %d, got %+v", ag.cfgVersion, mc)
	}

	// Concurrent Snapshot() + mutations under -race.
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
					snap := ag.Snapshot()
					_ = len(snap.Items)
				}
			}
		}()
	}
	for i := 0; i < 20; i++ {
		ag.AppendSystem(fmt.Sprintf("msg %d", i))
		ag.ToggleItem("think-1")
	}
	close(done)
	wg.Wait()
}
