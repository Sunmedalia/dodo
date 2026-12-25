package contract

import (
	"net/url"
	"slices"
	"sort"
	"strings"

	"dodo/internal/config"
)

// RemoteModel describes one model entry discovered dynamically from a provider's
// /models endpoint, including optional context limits when reported by the API.
type RemoteModel struct {
	ID              string
	DisplayName     string
	ContextWindow   int
	MaxOutputTokens int
}

// ModelInfo describes context limits and pricing for token budgeting & cost display.
type ModelInfo struct {
	ID                       string
	ContextWindow            int
	MaxOutputTokens          int
	InputPricePerMTok        float64
	OutputPricePerMTok       float64
	CacheReadPricePerMTok    float64
	CacheWritePricePerMTok   float64
	CacheWrite1hPricePerMTok float64
	SupportsThinking         bool
	SupportsTools            bool
}

// HasPricing reports whether any non-zero token price is known for this model.
func (m ModelInfo) HasPricing() bool {
	return m.InputPricePerMTok > 0 || m.OutputPricePerMTok > 0 || m.CacheReadPricePerMTok > 0 || m.CacheWritePricePerMTok > 0 || m.CacheWrite1hPricePerMTok > 0
}

// builtinModelCatalog is matched by longest ID prefix. Prices are USD per
// million tokens and only filled in where they are known; entries with zero
// prices (family fallbacks such as "claude-opus-4") deliberately report unknown
// cost rather than a guess for newer, unlisted versions.
var builtinModelCatalog = []ModelInfo{
	// Anthropic (5m cache write = 1.25x input, 1h cache write = 2.0x input)
	{ID: "claude-opus-4-6", ContextWindow: 1000000, MaxOutputTokens: 128000, InputPricePerMTok: 5.0, OutputPricePerMTok: 25.0, CacheReadPricePerMTok: 0.50, CacheWritePricePerMTok: 6.25, CacheWrite1hPricePerMTok: 10.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-opus-4-5", ContextWindow: 200000, MaxOutputTokens: 64000, InputPricePerMTok: 5.0, OutputPricePerMTok: 25.0, CacheReadPricePerMTok: 0.50, CacheWritePricePerMTok: 6.25, CacheWrite1hPricePerMTok: 10.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-opus-4-1", ContextWindow: 200000, MaxOutputTokens: 32000, InputPricePerMTok: 15.0, OutputPricePerMTok: 75.0, CacheReadPricePerMTok: 1.5, CacheWritePricePerMTok: 18.75, CacheWrite1hPricePerMTok: 30.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-opus-4-0", ContextWindow: 200000, MaxOutputTokens: 32000, InputPricePerMTok: 15.0, OutputPricePerMTok: 75.0, CacheReadPricePerMTok: 1.5, CacheWritePricePerMTok: 18.75, CacheWrite1hPricePerMTok: 30.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-opus-4-2025", ContextWindow: 200000, MaxOutputTokens: 32000, InputPricePerMTok: 15.0, OutputPricePerMTok: 75.0, CacheReadPricePerMTok: 1.5, CacheWritePricePerMTok: 18.75, CacheWrite1hPricePerMTok: 30.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-opus-4", ContextWindow: 200000, MaxOutputTokens: 32000, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-sonnet-4-6", ContextWindow: 1000000, MaxOutputTokens: 64000, InputPricePerMTok: 3.0, OutputPricePerMTok: 15.0, CacheReadPricePerMTok: 0.30, CacheWritePricePerMTok: 3.75, CacheWrite1hPricePerMTok: 6.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-sonnet-4-5", ContextWindow: 200000, MaxOutputTokens: 64000, InputPricePerMTok: 3.0, OutputPricePerMTok: 15.0, CacheReadPricePerMTok: 0.30, CacheWritePricePerMTok: 3.75, CacheWrite1hPricePerMTok: 6.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-sonnet-4", ContextWindow: 200000, MaxOutputTokens: 64000, InputPricePerMTok: 3.0, OutputPricePerMTok: 15.0, CacheReadPricePerMTok: 0.30, CacheWritePricePerMTok: 3.75, CacheWrite1hPricePerMTok: 6.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-haiku-4-5", ContextWindow: 200000, MaxOutputTokens: 64000, InputPricePerMTok: 1.0, OutputPricePerMTok: 5.0, CacheReadPricePerMTok: 0.10, CacheWritePricePerMTok: 1.25, CacheWrite1hPricePerMTok: 2.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-haiku-4", ContextWindow: 200000, MaxOutputTokens: 8192, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-3-7-sonnet", ContextWindow: 200000, MaxOutputTokens: 64000, InputPricePerMTok: 3.0, OutputPricePerMTok: 15.0, CacheReadPricePerMTok: 0.30, CacheWritePricePerMTok: 3.75, CacheWrite1hPricePerMTok: 6.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-3-5-sonnet", ContextWindow: 200000, MaxOutputTokens: 8192, InputPricePerMTok: 3.0, OutputPricePerMTok: 15.0, CacheReadPricePerMTok: 0.30, CacheWritePricePerMTok: 3.75, CacheWrite1hPricePerMTok: 6.0, SupportsThinking: false, SupportsTools: true},
	{ID: "claude-3-5-haiku", ContextWindow: 200000, MaxOutputTokens: 8192, InputPricePerMTok: 0.80, OutputPricePerMTok: 4.0, CacheReadPricePerMTok: 0.08, CacheWritePricePerMTok: 1.0, CacheWrite1hPricePerMTok: 1.60, SupportsThinking: false, SupportsTools: true},
	// OpenAI
	{ID: "gpt-5.4-pro", ContextWindow: 1050000, MaxOutputTokens: 128000, InputPricePerMTok: 30.0, OutputPricePerMTok: 180.0, CacheReadPricePerMTok: 3.0, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-5.4-mini", ContextWindow: 400000, MaxOutputTokens: 128000, InputPricePerMTok: 0.75, OutputPricePerMTok: 4.5, CacheReadPricePerMTok: 0.075, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-5.4-nano", ContextWindow: 400000, MaxOutputTokens: 128000, InputPricePerMTok: 0.20, OutputPricePerMTok: 1.25, CacheReadPricePerMTok: 0.02, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-5.4", ContextWindow: 1050000, MaxOutputTokens: 128000, InputPricePerMTok: 2.50, OutputPricePerMTok: 15.0, CacheReadPricePerMTok: 0.25, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-5.3", ContextWindow: 400000, MaxOutputTokens: 128000, InputPricePerMTok: 1.75, OutputPricePerMTok: 14.0, CacheReadPricePerMTok: 0.175, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-5.2", ContextWindow: 400000, MaxOutputTokens: 128000, InputPricePerMTok: 1.75, OutputPricePerMTok: 14.0, CacheReadPricePerMTok: 0.175, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-5.1", ContextWindow: 400000, MaxOutputTokens: 128000, InputPricePerMTok: 1.25, OutputPricePerMTok: 10.0, CacheReadPricePerMTok: 0.125, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-5-mini", ContextWindow: 400000, MaxOutputTokens: 128000, InputPricePerMTok: 0.25, OutputPricePerMTok: 2.0, CacheReadPricePerMTok: 0.025, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-5-nano", ContextWindow: 400000, MaxOutputTokens: 128000, InputPricePerMTok: 0.05, OutputPricePerMTok: 0.40, CacheReadPricePerMTok: 0.005, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-5", ContextWindow: 400000, MaxOutputTokens: 128000, InputPricePerMTok: 1.25, OutputPricePerMTok: 10.0, CacheReadPricePerMTok: 0.125, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-4.1-nano", ContextWindow: 1000000, MaxOutputTokens: 32768, InputPricePerMTok: 0.10, OutputPricePerMTok: 0.40, CacheReadPricePerMTok: 0.025, SupportsThinking: false, SupportsTools: true},
	{ID: "gpt-4.1-mini", ContextWindow: 1000000, MaxOutputTokens: 32768, InputPricePerMTok: 0.40, OutputPricePerMTok: 1.60, CacheReadPricePerMTok: 0.10, SupportsThinking: false, SupportsTools: true},
	{ID: "gpt-4.1", ContextWindow: 1000000, MaxOutputTokens: 32768, InputPricePerMTok: 2.0, OutputPricePerMTok: 8.0, CacheReadPricePerMTok: 0.50, SupportsThinking: false, SupportsTools: true},
	{ID: "gpt-4o-mini", ContextWindow: 128000, MaxOutputTokens: 16384, InputPricePerMTok: 0.15, OutputPricePerMTok: 0.60, CacheReadPricePerMTok: 0.075, SupportsThinking: false, SupportsTools: true},
	{ID: "gpt-4o", ContextWindow: 128000, MaxOutputTokens: 16384, InputPricePerMTok: 2.5, OutputPricePerMTok: 10.0, CacheReadPricePerMTok: 1.25, SupportsThinking: false, SupportsTools: true},
	{ID: "o3-pro", ContextWindow: 200000, MaxOutputTokens: 100000, InputPricePerMTok: 20.0, OutputPricePerMTok: 80.0, CacheReadPricePerMTok: 5.0, SupportsThinking: true, SupportsTools: true},
	{ID: "o3-mini", ContextWindow: 200000, MaxOutputTokens: 100000, InputPricePerMTok: 1.10, OutputPricePerMTok: 4.40, CacheReadPricePerMTok: 0.55, SupportsThinking: true, SupportsTools: true},
	{ID: "o3", ContextWindow: 200000, MaxOutputTokens: 100000, InputPricePerMTok: 2.0, OutputPricePerMTok: 8.0, CacheReadPricePerMTok: 0.50, SupportsThinking: true, SupportsTools: true},
	{ID: "o4-mini", ContextWindow: 200000, MaxOutputTokens: 100000, InputPricePerMTok: 1.10, OutputPricePerMTok: 4.40, CacheReadPricePerMTok: 0.275, SupportsThinking: true, SupportsTools: true},
	{ID: "o1", ContextWindow: 200000, MaxOutputTokens: 100000, InputPricePerMTok: 15.0, OutputPricePerMTok: 60.0, CacheReadPricePerMTok: 7.50, SupportsThinking: true, SupportsTools: true},
	// Google
	{ID: "gemini-3.1-pro", ContextWindow: 1000000, MaxOutputTokens: 65536, InputPricePerMTok: 2.00, OutputPricePerMTok: 12.0, CacheReadPricePerMTok: 0.20, SupportsThinking: true, SupportsTools: true},
	{ID: "gemini-3-pro", ContextWindow: 1000000, MaxOutputTokens: 65536, InputPricePerMTok: 2.00, OutputPricePerMTok: 12.0, CacheReadPricePerMTok: 0.20, SupportsThinking: true, SupportsTools: true},
	{ID: "gemini-3-flash", ContextWindow: 1000000, MaxOutputTokens: 65536, InputPricePerMTok: 0.50, OutputPricePerMTok: 3.00, CacheReadPricePerMTok: 0.05, SupportsThinking: true, SupportsTools: true},
	{ID: "gemini-3", ContextWindow: 1000000, MaxOutputTokens: 65536, SupportsThinking: true, SupportsTools: true},
	{ID: "gemini-2.5-pro", ContextWindow: 1000000, MaxOutputTokens: 65536, InputPricePerMTok: 1.25, OutputPricePerMTok: 10.0, CacheReadPricePerMTok: 0.125, SupportsThinking: true, SupportsTools: true},
	{ID: "gemini-2.5-flash-lite", ContextWindow: 1000000, MaxOutputTokens: 65536, InputPricePerMTok: 0.10, OutputPricePerMTok: 0.40, CacheReadPricePerMTok: 0.01, SupportsThinking: true, SupportsTools: true},
	{ID: "gemini-2.5-flash", ContextWindow: 1000000, MaxOutputTokens: 65536, InputPricePerMTok: 0.30, OutputPricePerMTok: 2.50, CacheReadPricePerMTok: 0.03, SupportsThinking: true, SupportsTools: true},
	// DeepSeek, Qwen, GLM, Kimi, MiniMax, Llama
	{ID: "deepseek-reasoner", ContextWindow: 128000, MaxOutputTokens: 64000, SupportsThinking: true, SupportsTools: true},
	{ID: "deepseek-chat", ContextWindow: 128000, MaxOutputTokens: 8192, SupportsThinking: true, SupportsTools: true},
	{ID: "deepseek-r1", ContextWindow: 128000, MaxOutputTokens: 64000, SupportsThinking: true, SupportsTools: true},
	{ID: "deepseek-v3.2", ContextWindow: 128000, MaxOutputTokens: 64000, SupportsThinking: true, SupportsTools: true},
	{ID: "deepseek-v3.1", ContextWindow: 128000, MaxOutputTokens: 64000, SupportsThinking: true, SupportsTools: true},
	{ID: "deepseek-v3", ContextWindow: 128000, MaxOutputTokens: 8192, SupportsThinking: false, SupportsTools: true},
	{ID: "qwen3", ContextWindow: 262144, MaxOutputTokens: 32768, SupportsThinking: true, SupportsTools: true},
	{ID: "qwq", ContextWindow: 131072, MaxOutputTokens: 32768, SupportsThinking: true, SupportsTools: true},
	{ID: "qvq", ContextWindow: 131072, MaxOutputTokens: 32768, SupportsThinking: true, SupportsTools: true},
	{ID: "qwen", ContextWindow: 128000, MaxOutputTokens: 16384, SupportsThinking: false, SupportsTools: true},
	{ID: "glm-5", ContextWindow: 200000, MaxOutputTokens: 16384, SupportsThinking: true, SupportsTools: true},
	{ID: "glm-4", ContextWindow: 128000, MaxOutputTokens: 16384, SupportsThinking: true, SupportsTools: true},
	{ID: "kimi", ContextWindow: 256000, MaxOutputTokens: 16384, SupportsThinking: true, SupportsTools: true},
	{ID: "minimax", ContextWindow: 200000, MaxOutputTokens: 16384, SupportsThinking: true, SupportsTools: true},
	{ID: "llama-4", ContextWindow: 256000, MaxOutputTokens: 16384, SupportsThinking: false, SupportsTools: true},
}

// catalogByPrefixLen is builtinModelCatalog ordered by descending ID length so
// the first HasPrefix hit is the longest (most specific) match.
var catalogByPrefixLen = func() []ModelInfo {
	out := slices.Clone(builtinModelCatalog)
	sort.SliceStable(out, func(i, j int) bool { return len(out[i].ID) > len(out[j].ID) })
	return out
}()

// Default context window fallbacks for models absent from builtinModelCatalog.
// Users can override these at the global, provider, or per-model level.
const (
	DefaultUnknownModelContextWindow = 200000
	defaultUnknownModelMaxOutput     = 16384
	LocalUnknownModelContextWindow   = 128000
)

func lookupBuiltinModel(modelID string) (ModelInfo, bool) {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	// Strip routing prefixes such as "models/" or "openrouter-vendor/".
	if i := strings.LastIndex(lower, "/"); i >= 0 {
		lower = lower[i+1:]
	}
	for _, m := range catalogByPrefixLen {
		if strings.HasPrefix(lower, m.ID) {
			return m, true
		}
	}
	return ModelInfo{}, false
}

func isLocalEndpoint(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	switch strings.ToLower(u.Hostname()) {
	case "localhost", "127.0.0.1", "::1":
		return true
	}
	return false
}

// KnownContextWindow excludes fallback budgets for uncatalogued models.
func KnownContextWindow(modelID string, pc config.LLMProviderConfig, global int) int {
	_, known := lookupBuiltinModel(modelID)
	for _, m := range pc.Models {
		if strings.EqualFold(m.ID, modelID) && m.ContextWindow > 0 {
			known = true
		}
	}
	if !known && pc.ContextWindow <= 0 && global <= 0 {
		return 0
	}
	return ResolveModelInfoWithOverrides(modelID, pc, global, 0).ContextWindow
}

// ResolveModelInfo resolves context window and pricing metadata for modelID,
// giving precedence to explicit overrides in providerCfg.Models and providerCfg.
func ResolveModelInfo(modelID string, providerCfg config.LLMProviderConfig) ModelInfo {
	return ResolveModelInfoWithOverrides(modelID, providerCfg, 0, 0)
}

// ResolveModelInfoWithOverrides resolves model metadata using precedence:
// per-model config > provider default override > global override > builtin catalog > defaults.
func ResolveModelInfoWithOverrides(modelID string, providerCfg config.LLMProviderConfig, globalContextWindow, globalMaxOutput int) ModelInfo {
	info := ModelInfo{
		ID:              modelID,
		ContextWindow:   DefaultUnknownModelContextWindow,
		MaxOutputTokens: defaultUnknownModelMaxOutput,
		SupportsTools:   true,
	}
	if m, ok := lookupBuiltinModel(modelID); ok {
		info = m
		info.ID = modelID
	} else if isLocalEndpoint(providerCfg.BaseURL) {
		info.ContextWindow = LocalUnknownModelContextWindow
	}
	if globalContextWindow > 0 {
		info.ContextWindow = globalContextWindow
	}
	if globalMaxOutput > 0 {
		info.MaxOutputTokens = globalMaxOutput
	}
	if providerCfg.ContextWindow > 0 {
		info.ContextWindow = providerCfg.ContextWindow
	}
	if providerCfg.MaxOutputTokens > 0 {
		info.MaxOutputTokens = providerCfg.MaxOutputTokens
	}
	for _, custom := range providerCfg.Models {
		if strings.EqualFold(strings.TrimSpace(custom.ID), strings.TrimSpace(modelID)) {
			if custom.ContextWindow > 0 {
				info.ContextWindow = custom.ContextWindow
			}
			if custom.MaxOutputTokens > 0 {
				info.MaxOutputTokens = custom.MaxOutputTokens
			}
			if custom.InputPricePerMTok > 0 {
				info.InputPricePerMTok = custom.InputPricePerMTok
				// Clear stale catalog 1h cache-write price so EstimateCostNano derives
				// 2.0x from the overridden input price instead of mixing catalog pricing.
				info.CacheWrite1hPricePerMTok = 0
			}
			if custom.OutputPricePerMTok > 0 {
				info.OutputPricePerMTok = custom.OutputPricePerMTok
			}
			if custom.CacheReadPricePerMTok > 0 {
				info.CacheReadPricePerMTok = custom.CacheReadPricePerMTok
			}
			if custom.CacheWritePricePerMTok > 0 {
				info.CacheWritePricePerMTok = custom.CacheWritePricePerMTok
			}
			if custom.SupportsThinking != nil {
				info.SupportsThinking = *custom.SupportsThinking
			}
			if custom.SupportsTools != nil {
				info.SupportsTools = *custom.SupportsTools
			}
			break
		}
	}
	return info
}
