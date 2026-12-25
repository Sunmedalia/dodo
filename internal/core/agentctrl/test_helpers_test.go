package agentctrl

import (
	"context"

	"dodo/internal/agent/llm"
	"dodo/internal/config"
)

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
