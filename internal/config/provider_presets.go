package config

import (
	"fmt"
	"net/url"
	"slices"
	"strings"
)

// ProviderPreset defines a read-only template used when adding a new LLM provider.
// Presets are never injected automatically into config.json or active provider lists;
// users pick a preset to auto-fill connection defaults (and may create multiple
// provider instances from the same preset, e.g. official + relay/proxy).
type ProviderPreset struct {
	ID                string   // "anthropic" | "openai" | "gemini" | "deepseek" | "ollama" | "custom"
	Label             string   // Human-readable vendor/template name
	Description       string   // Short summary displayed in preset picker
	DefaultProviderID string   // Suggested initial provider ID (auto-suffixed if already used)
	Kind              string   // Wire protocol: "anthropic" | "openai-responses" | "openai-chat" | "gemini"
	BaseURL           string   // Pre-filled endpoint URL (empty for custom)
	APIKeyEnv         string   // Pre-filled env var name (empty for local/custom)
	LocalNoKey        bool     // True when API key is typically unnecessary (e.g. local Ollama)
	SuggestedModels   []string // Curated quick-pick model IDs for Add Model flow
}

var builtinProviderPresets = []ProviderPreset{
	{
		ID:                "anthropic",
		Label:             "Anthropic",
		Description:       "Claude API (anthropic)",
		DefaultProviderID: "anthropic",
		Kind:              "anthropic",
		BaseURL:           "https://api.anthropic.com",
		APIKeyEnv:         "ANTHROPIC_API_KEY",
		SuggestedModels:   []string{"claude-sonnet-4-6", "claude-opus-4-6", "claude-haiku-4-5", "claude-sonnet-4-5"},
	},
	{
		ID:                "openai",
		Label:             "OpenAI",
		Description:       "OpenAI API (openai-responses)",
		DefaultProviderID: "openai",
		Kind:              "openai-responses",
		BaseURL:           "https://api.openai.com/v1",
		APIKeyEnv:         "OPENAI_API_KEY",
		SuggestedModels:   []string{"gpt-5.4", "gpt-5", "gpt-5-mini", "gpt-4.1", "o3", "o4-mini"},
	},
	{
		ID:                "gemini",
		Label:             "Google Gemini",
		Description:       "Gemini API (gemini)",
		DefaultProviderID: "gemini",
		Kind:              "gemini",
		BaseURL:           "https://generativelanguage.googleapis.com/v1beta",
		APIKeyEnv:         "GEMINI_API_KEY",
		SuggestedModels:   []string{"gemini-3.1-pro", "gemini-2.5-pro", "gemini-2.5-flash"},
	},
	{
		ID:                "deepseek",
		Label:             "DeepSeek",
		Description:       "DeepSeek API (openai-chat)",
		DefaultProviderID: "deepseek",
		Kind:              "openai-chat",
		BaseURL:           "https://api.deepseek.com/v1",
		APIKeyEnv:         "DEEPSEEK_API_KEY",
		SuggestedModels:   []string{"deepseek-chat", "deepseek-reasoner"},
	},
	{
		ID:                "ollama",
		Label:             "Ollama (Local)",
		Description:       "Local Ollama (127.0.0.1:11434)",
		DefaultProviderID: "ollama",
		Kind:              "openai-chat",
		BaseURL:           "http://127.0.0.1:11434/v1",
		LocalNoKey:        true,
		SuggestedModels:   []string{"qwen3:32b", "qwen2.5-coder:14b", "deepseek-r1:14b"},
	},
	{
		ID:                "custom",
		Label:             "Custom Provider",
		Description:       "OpenRouter, vLLM, or proxy",
		DefaultProviderID: "",
		Kind:              "openai-chat",
	},
}

// BuiltinProviderPresets returns a cloned slice of all built-in provider templates.
func BuiltinProviderPresets() []ProviderPreset {
	out := make([]ProviderPreset, len(builtinProviderPresets))
	for i, p := range builtinProviderPresets {
		p.SuggestedModels = slices.Clone(p.SuggestedModels)
		out[i] = p
	}
	return out
}

// LookupProviderPreset finds a built-in provider template by ID (case-insensitive).
func LookupProviderPreset(id string) (ProviderPreset, bool) {
	want := strings.ToLower(strings.TrimSpace(id))
	for _, p := range builtinProviderPresets {
		if p.ID == want {
			p.SuggestedModels = slices.Clone(p.SuggestedModels)
			return p, true
		}
	}
	return ProviderPreset{}, false
}

// ValidProviderPreset reports whether preset is empty or a known provider preset ID.
func ValidProviderPreset(preset string) bool {
	s := strings.ToLower(strings.TrimSpace(preset))
	if s == "" {
		return true
	}
	_, ok := LookupProviderPreset(s)
	return ok
}

// SuggestUniqueProviderID returns a case-insensitively unique provider ID derived
// from base (e.g. "anthropic" -> "anthropic-2" if "anthropic" is already configured).
func SuggestUniqueProviderID(base string, existing map[string]LLMProviderConfig) string {
	base = strings.TrimSpace(base)
	if base == "" {
		return ""
	}
	exists := func(cand string) bool {
		for k := range existing {
			if strings.EqualFold(k, cand) {
				return true
			}
		}
		return false
	}
	if !exists(base) {
		return base
	}
	for n := 2; n < 1000; n++ {
		cand := fmt.Sprintf("%s-%d", base, n)
		if !exists(cand) {
			return cand
		}
	}
	return base
}

// SuggestedModelsForProvider returns curated quick-pick model IDs for a configured
// provider based on its Preset metadata (falling back to wire Kind).
func SuggestedModelsForProvider(p LLMProviderConfig) []string {
	if pr, ok := LookupProviderPreset(p.Preset); ok && len(pr.SuggestedModels) > 0 {
		return slices.Clone(pr.SuggestedModels)
	}
	switch strings.ToLower(strings.TrimSpace(p.Kind)) {
	case "anthropic":
		if pr, ok := LookupProviderPreset("anthropic"); ok {
			return slices.Clone(pr.SuggestedModels)
		}
	case "openai-responses":
		if pr, ok := LookupProviderPreset("openai"); ok {
			return slices.Clone(pr.SuggestedModels)
		}
	case "gemini":
		if pr, ok := LookupProviderPreset("gemini"); ok {
			return slices.Clone(pr.SuggestedModels)
		}
	}
	return nil
}

// ProviderIsLocal reports whether p targets a local no-key endpoint (e.g. Ollama or loopback URL).
func ProviderIsLocal(p LLMProviderConfig) bool {
	if strings.EqualFold(strings.TrimSpace(p.Preset), "ollama") {
		return true
	}
	raw := strings.TrimSpace(p.BaseURL)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

// hydrateLegacyProviderFromPreset fills missing connection fields ONLY for a provider
// key already explicitly declared in a legacy config.json without "kind" whose ID
// matches a built-in preset (e.g. {"providers": {"anthropic": {"defaultModel": "claude-sonnet-4-5"}}}).
// Providers that already declare "kind" are left untouched so intentionally cleared
// fields like apiKeyEnv are respected, and undeclared presets are never created.
func hydrateLegacyProviderFromPreset(id string, p LLMProviderConfig) LLMProviderConfig {
	if strings.TrimSpace(p.Kind) != "" {
		return p
	}
	pr, ok := LookupProviderPreset(id)
	if !ok || pr.ID == "custom" {
		return p
	}
	p.Kind = pr.Kind
	if strings.TrimSpace(p.Preset) == "" {
		p.Preset = pr.ID
	}
	if strings.TrimSpace(p.BaseURL) == "" {
		p.BaseURL = pr.BaseURL
	}
	if strings.TrimSpace(p.APIKeyEnv) == "" && pr.APIKeyEnv != "" && !p.Disabled {
		p.APIKeyEnv = pr.APIKeyEnv
	}
	if strings.TrimSpace(p.Name) == "" {
		p.Name = pr.Label
	}
	return p
}
