package contract

import (
	"testing"

	"dodo/internal/config"
)

func TestLookupBuiltinModelNormalizationAndMaxInput(t *testing.T) {
	// OpenRouter prefixed + tagged + dot-versioned Claude alias.
	c, ok := LookupBuiltinModel("anthropic/claude-sonnet-4.6:thinking")
	if !ok {
		t.Fatal("expected anthropic/claude-sonnet-4.6:thinking to match builtin catalog")
	}
	if c.ContextWindow != 1000000 || c.MaxInputTokens != 1000000 || c.MaxOutputTokens != 64000 {
		t.Fatalf("unexpected claude-sonnet-4.6 info: %+v", c)
	}

	// GPT-5 distinct max input < context window.
	g5, ok := LookupBuiltinModel("openai/gpt-5.2:exacto")
	if !ok {
		t.Fatal("expected openai/gpt-5.2:exacto to match")
	}
	if g5.ContextWindow != 400000 || g5.MaxInputTokens != 272000 || g5.MaxOutputTokens != 128000 {
		t.Fatalf("unexpected gpt-5.2 info: %+v", g5)
	}
}

func TestResolveModelInfoFullPrecedenceAndExternalCache(t *testing.T) {
	t.Cleanup(func() { RegisterCachedMetadataLookup(nil) })

	RegisterCachedMetadataLookup(func(providerID string, _ config.LLMProviderConfig, modelID string) (ModelInfo, bool) {
		if modelID == "brand-new-model" {
			return ModelInfo{
				ID:               modelID,
				ContextWindow:    512000,
				MaxInputTokens:   384000,
				MaxOutputTokens:  65536,
				SupportsThinking: true,
				MetadataSource:   "models.dev",
			}, true
		}
		return ModelInfo{}, false
	})

	// Cached models.dev hit when absent from static catalog.
	info := ResolveModelInfoFull("openai", "brand-new-model", config.LLMProviderConfig{}, 0, 0, 0)
	if info.ContextWindow != 512000 || info.MaxInputTokens != 384000 || info.MaxOutputTokens != 65536 || info.MetadataSource != "models.dev" {
		t.Fatalf("expected models.dev metadata, got %+v", info)
	}
	if win := KnownContextWindowFull("openai", "brand-new-model", config.LLMProviderConfig{}, 0, 0); win != 512000 {
		t.Fatalf("KnownContextWindowFull = %d, want 512000", win)
	}

	// Per-model > provider > global > models.dev precedence.
	provCfg := config.LLMProviderConfig{
		ContextWindow:  300000,
		MaxInputTokens: 200000,
		Models: []config.ModelConfig{
			{ID: "brand-new-model", MaxInputTokens: 150000},
		},
	}
	overridden := ResolveModelInfoFull("openai", "brand-new-model", provCfg, 600000, 400000, 32000)
	if overridden.ContextWindow != 300000 || overridden.MaxInputTokens != 150000 || overridden.MaxOutputTokens != 32000 {
		t.Fatalf("unexpected override precedence: %+v", overridden)
	}
}

func TestUnknownModelInputLimitBeforeFallback(t *testing.T) {
	for _, n := range []int{32000, 512000} {
		got := ResolveModelInfoFull("custom", "uncatalogued-model", config.LLMProviderConfig{MaxInputTokens: n}, 0, 0, 0)
		if got.ContextWindow != n || got.MaxInputTokens != n {
			t.Fatalf("input-only limit %d: %+v", n, got)
		}
	}
}
