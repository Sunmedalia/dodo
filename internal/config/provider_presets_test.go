package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestMaxInputTokensValidationAnd2MiBWindow(t *testing.T) {
	dir := t.TempDir()
	writeAndLoad := func(name, content string) (Config, error) {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
		return Load(p)
	}

	// 1. Valid 2 MiB (2097152) contextWindow + maxInputTokens + large maxOutputTokens.
	cfg, err := writeAndLoad("valid.json", `{
		"nativeAgent": {
			"contextWindow": 2097152,
			"maxInputTokens": 1048576,
			"maxOutputTokens": 262144,
			"providers": {
				"openai": {
					"kind": "openai-responses",
					"baseURL": "https://api.openai.com/v1",
					"contextWindow": 1050000,
					"maxInputTokens": 922000,
					"maxOutputTokens": 128000,
					"models": [
						{"id": "gpt-5.4", "contextWindow": 1050000, "maxInputTokens": 922000, "maxOutputTokens": 128000}
					]
				}
			}
		}
	}`)
	if err != nil {
		t.Fatalf("expected valid 2MiB + maxInputTokens config, got %v", err)
	}
	if cfg.NativeAgent.MaxInputTokens != 1048576 {
		t.Fatalf("global MaxInputTokens = %d, want 1048576", cfg.NativeAgent.MaxInputTokens)
	}
	prov := cfg.NativeAgent.Providers["openai"]
	if prov.MaxInputTokens != 922000 || len(prov.Models) != 1 || prov.Models[0].MaxInputTokens != 922000 {
		t.Fatalf("provider/model MaxInputTokens not loaded: %+v", prov)
	}

	// 2. Reject maxInputTokens > contextWindow on same model.
	if _, err := writeAndLoad("exceeds.json", `{
		"nativeAgent": {
			"providers": {
				"p": {
					"kind": "openai-chat",
					"baseURL": "https://example.com/v1",
					"models": [{"id": "m", "contextWindow": 128000, "maxInputTokens": 200000}]
				}
			}
		}
	}`); err == nil || !strings.Contains(err.Error(), "must not exceed contextWindow") {
		t.Fatalf("expected maxInputTokens > contextWindow error, got %v", err)
	}

	// 3. Reject out-of-range maxInputTokens (< 8192).
	if _, err := writeAndLoad("small.json", `{
		"nativeAgent": {"maxInputTokens": 1024}
	}`); err == nil || !strings.Contains(err.Error(), "maxInputTokens") {
		t.Fatalf("expected small maxInputTokens error, got %v", err)
	}
}

func TestProviderNeedsAPIKeyAndPresets(t *testing.T) {
	if ProviderNeedsAPIKey(LLMProviderConfig{BaseURL: "http://127.0.0.1:11434/v1"}) {
		t.Fatal("local Ollama endpoint should not require API key")
	}
	if ProviderNeedsAPIKey(LLMProviderConfig{BaseURL: "http://localhost:1234/v1"}) {
		t.Fatal("localhost LM Studio endpoint should not require API key")
	}
	if ProviderNeedsAPIKey(LLMProviderConfig{
		BaseURL: "https://gw.example.com/v1",
		Headers: map[string]string{"Authorization": "Bearer ${secret:gw}"},
	}) {
		t.Fatal("header-authenticated endpoint should not require separate API key")
	}
	if !ProviderNeedsAPIKey(LLMProviderConfig{BaseURL: "https://api.openai.com/v1", APIKeyEnv: "OPENAI_API_KEY"}) {
		t.Fatal("cloud OpenAI endpoint should require API key")
	}

	presets := ProviderPresets()
	if len(presets) < 10 {
		t.Fatalf("expected >= 10 provider presets, got %d", len(presets))
	}
	for _, p := range presets {
		if p.ID == "" || p.BaseURL == "" || !ValidProviderKind(p.Kind) {
			t.Fatalf("invalid preset %+v", p)
		}
	}
	if got := InferModelsDevProviderID("my-router", "openai-chat", "https://openrouter.ai/api/v1"); got != "openrouter" {
		t.Fatalf("InferModelsDevProviderID(openrouter) = %q, want openrouter", got)
	}
	if got := InferModelsDevProviderID("custom", "anthropic", "https://relay.example.com"); got != "anthropic" {
		t.Fatalf("InferModelsDevProviderID(anthropic kind) = %q, want anthropic", got)
	}
}
