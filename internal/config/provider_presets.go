package config

import (
	"net/url"
	"strings"
)

// ProviderPreset describes an opt-in UI template for adding a popular cloud or
// local LLM provider. Presets are strictly UI helpers and are never injected as
// implicit runtime defaults when a configured provider omits baseURL.
type ProviderPreset struct {
	ID                  string
	Name                string
	Kind                string // "openai-responses" | "openai-chat" | "anthropic" | "gemini"
	BaseURL             string
	APIKeyEnv           string
	Description         string
	IsLocal             bool
	ModelsDevProviderID string
}

var builtinProviderPresets = []ProviderPreset{
	{
		ID:                  "openai",
		Name:                "OpenAI",
		Kind:                "openai-responses",
		BaseURL:             "https://api.openai.com/v1",
		APIKeyEnv:           "OPENAI_API_KEY",
		Description:         "Official OpenAI Responses API (GPT-5, o3/o4, GPT-4.1)",
		ModelsDevProviderID: "openai",
	},
	{
		ID:                  "anthropic",
		Name:                "Anthropic",
		Kind:                "anthropic",
		BaseURL:             "https://api.anthropic.com",
		APIKeyEnv:           "ANTHROPIC_API_KEY",
		Description:         "Official Anthropic Messages API (Claude Opus/Sonnet/Haiku)",
		ModelsDevProviderID: "anthropic",
	},
	{
		ID:                  "gemini",
		Name:                "Google Gemini",
		Kind:                "gemini",
		BaseURL:             "https://generativelanguage.googleapis.com/v1beta",
		APIKeyEnv:           "GEMINI_API_KEY",
		Description:         "Official Google Gemini Developer API (Gemini 2.5 / 3.x)",
		ModelsDevProviderID: "google",
	},
	{
		ID:                  "openrouter",
		Name:                "OpenRouter",
		Kind:                "openai-chat",
		BaseURL:             "https://openrouter.ai/api/v1",
		APIKeyEnv:           "OPENROUTER_API_KEY",
		Description:         "Unified OpenAI-compatible router across 200+ models",
		ModelsDevProviderID: "openrouter",
	},
	{
		ID:                  "deepseek",
		Name:                "DeepSeek",
		Kind:                "openai-chat",
		BaseURL:             "https://api.deepseek.com/v1",
		APIKeyEnv:           "DEEPSEEK_API_KEY",
		Description:         "DeepSeek Chat & Reasoner (V3 / R1)",
		ModelsDevProviderID: "deepseek",
	},
	{
		ID:                  "xai",
		Name:                "xAI (Grok)",
		Kind:                "openai-chat",
		BaseURL:             "https://api.x.ai/v1",
		APIKeyEnv:           "XAI_API_KEY",
		Description:         "xAI Grok models (OpenAI-compatible)",
		ModelsDevProviderID: "xai",
	},
	{
		ID:                  "groq",
		Name:                "Groq",
		Kind:                "openai-chat",
		BaseURL:             "https://api.groq.com/openai/v1",
		APIKeyEnv:           "GROQ_API_KEY",
		Description:         "Ultra-fast inference on Groq LPU",
		ModelsDevProviderID: "groq",
	},
	{
		ID:                  "dashscope",
		Name:                "DashScope (Qwen)",
		Kind:                "openai-chat",
		BaseURL:             "https://dashscope.aliyuncs.com/compatible-mode/v1",
		APIKeyEnv:           "DASHSCOPE_API_KEY",
		Description:         "Alibaba Cloud DashScope OpenAI-compatible endpoint",
		ModelsDevProviderID: "alibaba",
	},
	{
		ID:                  "zhipu",
		Name:                "Zhipu AI (GLM)",
		Kind:                "openai-chat",
		BaseURL:             "https://open.bigmodel.cn/api/paas/v4",
		APIKeyEnv:           "ZHIPU_API_KEY",
		Description:         "Zhipu BigModel GLM-4 / GLM-5 API",
		ModelsDevProviderID: "zhipuai",
	},
	{
		ID:                  "moonshot",
		Name:                "Moonshot (Kimi)",
		Kind:                "openai-chat",
		BaseURL:             "https://api.moonshot.cn/v1",
		APIKeyEnv:           "MOONSHOT_API_KEY",
		Description:         "Moonshot AI Kimi models",
		ModelsDevProviderID: "moonshotai",
	},
	{
		ID:                  "siliconflow",
		Name:                "SiliconFlow",
		Kind:                "openai-chat",
		BaseURL:             "https://api.siliconflow.cn/v1",
		APIKeyEnv:           "SILICONFLOW_API_KEY",
		Description:         "SiliconFlow hosted open-weight models",
		ModelsDevProviderID: "siliconflow",
	},
	{
		ID:                  "ollama",
		Name:                "Ollama (Local)",
		Kind:                "openai-chat",
		BaseURL:             "http://127.0.0.1:11434/v1",
		APIKeyEnv:           "",
		Description:         "Local Ollama server with automatic /api/show context detection",
		IsLocal:             true,
		ModelsDevProviderID: "ollama",
	},
	{
		ID:                  "lmstudio",
		Name:                "LM Studio (Local)",
		Kind:                "openai-chat",
		BaseURL:             "http://127.0.0.1:1234/v1",
		APIKeyEnv:           "",
		Description:         "Local LM Studio server with /api/v0/models context detection",
		IsLocal:             true,
		ModelsDevProviderID: "lmstudio",
	},
	{
		ID:          "vllm",
		Name:        "vLLM / SGLang (Local)",
		Kind:        "openai-chat",
		BaseURL:     "http://127.0.0.1:8000/v1",
		APIKeyEnv:   "",
		Description: "Local vLLM or SGLang OpenAI-compatible server",
		IsLocal:     true,
	},
}

// ProviderPresets returns a fresh copy of built-in provider creation templates.
func ProviderPresets() []ProviderPreset {
	out := make([]ProviderPreset, len(builtinProviderPresets))
	copy(out, builtinProviderPresets)
	return out
}

// FindProviderPreset looks up a preset by ID (case-insensitive).
func FindProviderPreset(id string) (ProviderPreset, bool) {
	want := strings.ToLower(strings.TrimSpace(id))
	for _, p := range builtinProviderPresets {
		if strings.EqualFold(p.ID, want) {
			return p, true
		}
	}
	return ProviderPreset{}, false
}

// InferModelsDevProviderID maps a provider ID, API kind, and BaseURL hostname
// to the best matching top-level provider key in models.dev/api.json.
func InferModelsDevProviderID(providerID, kind, baseURL string) string {
	host := ""
	if u, err := url.Parse(strings.TrimSpace(baseURL)); err == nil {
		host = strings.ToLower(strings.TrimSpace(u.Hostname()))
	}
	switch {
	case strings.Contains(host, "openrouter.ai"):
		return "openrouter"
	case host == "api.openai.com" || strings.HasSuffix(host, ".openai.com"):
		return "openai"
	case host == "api.anthropic.com" || strings.HasSuffix(host, ".anthropic.com"):
		return "anthropic"
	case strings.Contains(host, "generativelanguage.googleapis.com") || strings.Contains(host, "aiplatform.googleapis.com"):
		return "google"
	case strings.Contains(host, "deepseek.com"):
		return "deepseek"
	case host == "api.x.ai" || strings.HasSuffix(host, ".x.ai"):
		return "xai"
	case strings.Contains(host, "groq.com"):
		return "groq"
	case strings.Contains(host, "dashscope"):
		return "alibaba"
	case strings.Contains(host, "bigmodel.cn") || strings.Contains(host, "zhipu"):
		return "zhipuai"
	case strings.Contains(host, "moonshot"):
		return "moonshotai"
	case strings.Contains(host, "siliconflow"):
		return "siliconflow"
	case strings.Contains(host, "together.xyz"):
		return "togetherai"
	case strings.Contains(host, "fireworks.ai"):
		return "fireworks-ai"
	case strings.Contains(host, "mistral.ai"):
		return "mistral"
	case strings.Contains(host, "minimax"):
		return "minimax"
	}

	if preset, ok := FindProviderPreset(providerID); ok && preset.ModelsDevProviderID != "" {
		return preset.ModelsDevProviderID
	}
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "anthropic":
		return "anthropic"
	case "gemini":
		return "google"
	case "openai-responses":
		return "openai"
	}
	return ""
}
