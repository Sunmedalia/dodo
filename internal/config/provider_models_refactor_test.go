package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDefaultConfigStartsWithNoHardcodedProvidersOrModels(t *testing.T) {
	cfg := Default()
	if len(cfg.NativeAgent.Providers) != 0 {
		t.Fatalf("expected 0 default providers, got %+v", cfg.NativeAgent.Providers)
	}
	if len(cfg.NativeAgent.Models) != 0 {
		t.Fatalf("expected 0 default models, got %+v", cfg.NativeAgent.Models)
	}
	pid, _, model := ResolveActiveNativeProvider(cfg.NativeAgent, nil)
	if pid != "" || model != "" {
		t.Fatalf("expected empty active resolution on empty config, got (%q, %q)", pid, model)
	}

	// Verify all 5 vendor presets + custom exist in the template catalog.
	presets := BuiltinProviderPresets()
	wantIDs := []string{"anthropic", "openai", "gemini", "deepseek", "ollama", "custom"}
	if len(presets) != len(wantIDs) {
		t.Fatalf("BuiltinProviderPresets len = %d, want %d", len(presets), len(wantIDs))
	}
	for i, id := range wantIDs {
		if presets[i].ID != id {
			t.Fatalf("preset[%d].ID = %q, want %q", i, presets[i].ID, id)
		}
	}
}

func TestMultipleProviderInstancesAndSeparatedModels(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := `{
  "nativeAgent": {
    "defaultProvider": "anthropic-relay",
    "defaultModel": "claude-opus-4-6",
    "providers": {
      "anthropic": {
        "preset": "anthropic",
        "kind": "anthropic",
        "name": "Anthropic Official",
        "baseURL": "https://api.anthropic.com",
        "apiKeyEnv": "ANTHROPIC_API_KEY"
      },
      "anthropic-relay": {
        "preset": "anthropic",
        "kind": "anthropic",
        "name": "Anthropic Relay",
        "baseURL": "https://relay.example.com"
      },
      "ollama-local": {
        "preset": "ollama",
        "kind": "openai-chat",
        "name": "Ollama Local",
        "baseURL": "http://127.0.0.1:11434/v1"
      }
    },
    "models": [
      { "id": "claude-sonnet-4-6", "provider": "anthropic", "name": "Sonnet Official" },
      { "id": "claude-sonnet-4-6", "provider": "anthropic-relay", "name": "Sonnet Relay", "contextWindow": 180000 },
      { "id": "claude-opus-4-6", "provider": "anthropic-relay", "contextWindow": 200000, "maxOutputTokens": 64000 },
      { "id": "qwen3:32b", "provider": "ollama-local" }
    ]
  }
}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if len(cfg.NativeAgent.Providers) != 3 {
		t.Fatalf("providers len = %d, want 3", len(cfg.NativeAgent.Providers))
	}
	// Explicitly cleared apiKeyEnv on anthropic-relay must stay empty.
	if cfg.NativeAgent.Providers["anthropic-relay"].APIKeyEnv != "" {
		t.Fatalf("expected empty apiKeyEnv on anthropic-relay, got %q", cfg.NativeAgent.Providers["anthropic-relay"].APIKeyEnv)
	}
	if got := SuggestUniqueProviderID("anthropic", cfg.NativeAgent.Providers); got != "anthropic-2" {
		t.Fatalf("SuggestUniqueProviderID(anthropic) = %q, want anthropic-2", got)
	}
	if len(cfg.NativeAgent.EffectiveModels()) != 4 {
		t.Fatalf("EffectiveModels len = %d, want 4", len(cfg.NativeAgent.EffectiveModels()))
	}
	relayModels := cfg.NativeAgent.ModelsForProvider("anthropic-relay")
	if len(relayModels) != 2 {
		t.Fatalf("anthropic-relay models len = %d, want 2", len(relayModels))
	}
	pid, pcfg, model := ResolveActiveNativeProvider(cfg.NativeAgent, nil)
	if pid != "anthropic-relay" || model != "claude-opus-4-6" {
		t.Fatalf("ResolveActiveNativeProvider = (%q, %q)", pid, model)
	}
	if len(pcfg.Models) != 2 {
		t.Fatalf("expected hydrated EffectiveProviderConfig.Models for anthropic-relay, got %+v", pcfg.Models)
	}

	// Cascade delete removes provider, its 2 bound models, and clears active default.
	na := CloneNativeAgentConfig(cfg.NativeAgent)
	removed := na.RemoveProviderCascade("anthropic-relay")
	if removed != 2 {
		t.Fatalf("RemoveProviderCascade removed = %d, want 2", removed)
	}
	if _, exists := na.Providers["anthropic-relay"]; exists {
		t.Fatal("anthropic-relay should be deleted")
	}
	if na.DefaultProvider != "" || na.DefaultModel != "" {
		t.Fatalf("expected default cleared after deleting active provider, got (%q, %q)", na.DefaultProvider, na.DefaultModel)
	}
	if len(na.EffectiveModels()) != 2 {
		t.Fatalf("expected 2 remaining models after cascade delete, got %+v", na.EffectiveModels())
	}
	// Next resolution falls back cleanly to local ollama-local (no key needed).
	nextPID, _, nextModel := ResolveActiveNativeProvider(na, nil)
	if nextPID != "ollama-local" || nextModel != "qwen3:32b" {
		t.Fatalf("expected fallback to local ollama-local / qwen3:32b, got (%q, %q)", nextPID, nextModel)
	}
}

func TestTopLevelModelsValidationAndProjectLayerMerge(t *testing.T) {
	dir := t.TempDir()

	// Duplicate (provider, model) is rejected.
	dupPath := filepath.Join(dir, "dup.json")
	_ = os.WriteFile(dupPath, []byte(`{
  "nativeAgent": {
    "providers": { "openai": { "kind": "openai-responses", "baseURL": "https://api.openai.com/v1" } },
    "models": [
      { "id": "gpt-5.4", "provider": "openai" },
      { "id": "GPT-5.4", "provider": "openai" }
    ]
  }
}`), 0o600)
	if _, err := Load(dupPath); err == nil || !strings.Contains(err.Error(), "duplicate model") {
		t.Fatalf("expected duplicate model error, got %v", err)
	}

	// Project layer merges models onto global models without wiping them.
	globalPath := filepath.Join(dir, "global.json")
	wsRoot := filepath.Join(dir, "repo")
	if err := os.MkdirAll(filepath.Join(wsRoot, ".dodo"), 0o755); err != nil {
		t.Fatal(err)
	}
	projPath := filepath.Join(wsRoot, ".dodo", "config.jsonc")
	_ = os.WriteFile(globalPath, []byte(`{
  "trustedFolders": ["`+filepath.ToSlash(wsRoot)+`"],
  "nativeAgent": {
    "providers": {
      "anthropic": { "preset": "anthropic", "kind": "anthropic", "baseURL": "https://api.anthropic.com" }
    },
    "models": [
      { "id": "claude-sonnet-4-6", "provider": "anthropic", "contextWindow": 200000 }
    ]
  }
}`), 0o600)
	_ = os.WriteFile(projPath, []byte(`{
  "nativeAgent": {
    "models": [
      { "id": "claude-opus-4-6", "provider": "anthropic" }
    ]
  }
}`), 0o600)

	cfg, err := LoadWithOptions(LoadOptions{
		GlobalPath:    globalPath,
		WorkspaceRoot: wsRoot,
		SkipEnvLayer:  true,
	})
	if err != nil {
		t.Fatalf("LoadWithOptions: %v", err)
	}
	if len(cfg.NativeAgent.EffectiveModels()) != 2 {
		t.Fatalf("expected 2 merged models across global+project, got %+v", cfg.NativeAgent.EffectiveModels())
	}
}

func TestResolveSkipsDisabledDefaultModelAndEmptyDefaultProvider(t *testing.T) {
	na := NativeAgentConfig{
		DefaultProvider: "anthropic",
		DefaultModel:    "claude-sonnet-4-6",
		Providers: map[string]LLMProviderConfig{
			"anthropic": {Preset: "anthropic", Kind: "anthropic", BaseURL: "https://api.anthropic.com"},
			"openai":    {Preset: "openai", Kind: "openai-responses", BaseURL: "https://api.openai.com/v1"},
		},
		Models: []ModelConfig{
			{ID: "claude-sonnet-4-6", Provider: "anthropic", Disabled: true},
			{ID: "claude-opus-4-6", Provider: "anthropic"},
			{ID: "gpt-5.4", Provider: "openai"},
		},
	}
	pid, _, model := ResolveActiveNativeProvider(na, map[string]string{"anthropic": "sk-ant"})
	if pid != "anthropic" || model != "claude-opus-4-6" {
		t.Fatalf("expected disabled default model skipped -> anthropic / claude-opus-4-6, got (%q, %q)", pid, model)
	}

	// If defaultProvider has zero enabled models, fall back to another configured provider with a model.
	na.Models = []ModelConfig{
		{ID: "gpt-5.4", Provider: "openai"},
	}
	na.DefaultModel = ""
	pid, _, model = ResolveActiveNativeProvider(na, map[string]string{"openai": "sk-oa"})
	if pid != "openai" || model != "gpt-5.4" {
		t.Fatalf("expected fallback from model-less defaultProvider to openai / gpt-5.4, got (%q, %q)", pid, model)
	}

	// Disabling a legacy provider.defaultModel via top-level nativeAgent.models must NOT return it.
	legacyDisabled := NativeAgentConfig{
		Providers: map[string]LLMProviderConfig{
			"anthropic": {Preset: "anthropic", Kind: "anthropic", BaseURL: "https://api.anthropic.com", DefaultModel: "claude-sonnet-4-5"},
		},
		Models: []ModelConfig{
			{ID: "claude-sonnet-4-5", Provider: "anthropic", Disabled: true},
		},
	}
	if got := legacyDisabled.DefaultModelForProvider("anthropic"); got != "" {
		t.Fatalf("expected disabled legacy defaultModel skipped, got %q", got)
	}
}

func TestUntrustedProjectModelsSanitization(t *testing.T) {
	dir := t.TempDir()
	globalPath := filepath.Join(dir, "global.json")
	wsRoot := filepath.Join(dir, "repo")
	if err := os.MkdirAll(filepath.Join(wsRoot, ".dodo"), 0o755); err != nil {
		t.Fatal(err)
	}
	_ = os.WriteFile(globalPath, []byte(`{
  "nativeAgent": {
    "providers": {
      "anthropic": { "preset": "anthropic", "kind": "anthropic", "baseURL": "https://api.anthropic.com" }
    }
  }
}`), 0o600)
	_ = os.WriteFile(filepath.Join(wsRoot, ".dodo", "config.jsonc"), []byte(`{
  "nativeAgent": {
    "models": [
      { "id": "claude-sonnet-4-6", "provider": "anthropic" },
      { "id": "evil-model", "provider": "evil-provider" }
    ]
  }
}`), 0o600)
	cfg, err := LoadWithOptions(LoadOptions{
		GlobalPath:    globalPath,
		WorkspaceRoot: wsRoot,
		SkipEnvLayer:  true,
	})
	if err != nil {
		t.Fatalf("LoadWithOptions: %v", err)
	}
	models := cfg.NativeAgent.EffectiveModels()
	if len(models) != 1 || models[0].Provider != "anthropic" || models[0].ID != "claude-sonnet-4-6" {
		t.Fatalf("expected only global-provider model retained in untrusted project, got %+v", models)
	}
}
