package contract

import (
	"net/url"
	"slices"
	"sort"
	"strings"
	"sync/atomic"

	"dodo/internal/config"
)

// RemoteModel describes one model entry discovered dynamically from a provider's
// /models endpoint (optionally enriched by local runtime probes, models.dev, or
// the built-in model catalog).
type RemoteModel struct {
	ID                     string
	DisplayName            string
	ContextWindow          int
	MaxInputTokens         int
	MaxOutputTokens        int
	InputPricePerMTok      float64
	OutputPricePerMTok     float64
	CacheReadPricePerMTok  float64
	CacheWritePricePerMTok float64
	SupportsThinking       *bool
	SupportsTools          *bool
	MetadataSource         string // "provider" | "provider+models.dev" | "models.dev" | "catalog" | ""
}

// ModelInfo describes context limits and pricing for token budgeting & cost display.
type ModelInfo struct {
	ID                       string
	ContextWindow            int
	MaxInputTokens           int
	MaxOutputTokens          int
	InputPricePerMTok        float64
	OutputPricePerMTok       float64
	CacheReadPricePerMTok    float64
	CacheWritePricePerMTok   float64
	CacheWrite1hPricePerMTok float64
	SupportsThinking         bool
	SupportsTools            bool
	// Cached metadata can explicitly disable a capability or omit it.
	ThinkingKnown  bool
	ToolsKnown     bool
	MetadataSource string // "model" | "provider" | "global" | "models.dev" | "catalog" | "default"
}

// HasPricing reports whether any non-zero token price is known for this model.
func (m ModelInfo) HasPricing() bool {
	return m.InputPricePerMTok > 0 || m.OutputPricePerMTok > 0 || m.CacheReadPricePerMTok > 0 || m.CacheWritePricePerMTok > 0 || m.CacheWrite1hPricePerMTok > 0
}

// EffectiveMaxInputTokens returns the resolved input token ceiling: explicit
// MaxInputTokens when known, otherwise ContextWindow.
func (m ModelInfo) EffectiveMaxInputTokens() int {
	if m.MaxInputTokens > 0 {
		return m.MaxInputTokens
	}
	return m.ContextWindow
}

// ModelMetadataLookupFunc resolves cached external model metadata (e.g. from
// a locally cached models.dev snapshot) without performing blocking network I/O.
type ModelMetadataLookupFunc func(providerID string, providerCfg config.LLMProviderConfig, modelID string) (ModelInfo, bool)

var cachedMetadataLookup atomic.Pointer[ModelMetadataLookupFunc]

// RegisterCachedMetadataLookup registers a non-blocking in-memory metadata
// lookup callback consulted between built-in catalog and user overrides.
func RegisterCachedMetadataLookup(fn ModelMetadataLookupFunc) {
	if fn == nil {
		cachedMetadataLookup.Store(nil)
		return
	}
	cachedMetadataLookup.Store(&fn)
}

func lookupCachedExternalMetadata(providerID string, providerCfg config.LLMProviderConfig, modelID string) (ModelInfo, bool) {
	fnPtr := cachedMetadataLookup.Load()
	if fnPtr == nil || *fnPtr == nil {
		return ModelInfo{}, false
	}
	return (*fnPtr)(providerID, providerCfg, modelID)
}

// builtinModelCatalog is matched by longest ID prefix. Prices are USD per
// million tokens and only filled in where they are known; entries with zero
// prices (family fallbacks such as "claude-opus-4") deliberately report unknown
// cost rather than a guess for newer, unlisted versions.
var builtinModelCatalog = []ModelInfo{
	// Anthropic (5m cache write = 1.25x input, 1h cache write = 2.0x input)
	{ID: "claude-opus-4-6", ContextWindow: 1000000, MaxInputTokens: 1000000, MaxOutputTokens: 128000, InputPricePerMTok: 5.0, OutputPricePerMTok: 25.0, CacheReadPricePerMTok: 0.50, CacheWritePricePerMTok: 6.25, CacheWrite1hPricePerMTok: 10.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-opus-4-5", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 64000, InputPricePerMTok: 5.0, OutputPricePerMTok: 25.0, CacheReadPricePerMTok: 0.50, CacheWritePricePerMTok: 6.25, CacheWrite1hPricePerMTok: 10.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-opus-4-1", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 32000, InputPricePerMTok: 15.0, OutputPricePerMTok: 75.0, CacheReadPricePerMTok: 1.5, CacheWritePricePerMTok: 18.75, CacheWrite1hPricePerMTok: 30.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-opus-4-0", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 32000, InputPricePerMTok: 15.0, OutputPricePerMTok: 75.0, CacheReadPricePerMTok: 1.5, CacheWritePricePerMTok: 18.75, CacheWrite1hPricePerMTok: 30.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-opus-4-2025", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 32000, InputPricePerMTok: 15.0, OutputPricePerMTok: 75.0, CacheReadPricePerMTok: 1.5, CacheWritePricePerMTok: 18.75, CacheWrite1hPricePerMTok: 30.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-opus-4", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 32000, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-sonnet-4-6", ContextWindow: 1000000, MaxInputTokens: 1000000, MaxOutputTokens: 64000, InputPricePerMTok: 3.0, OutputPricePerMTok: 15.0, CacheReadPricePerMTok: 0.30, CacheWritePricePerMTok: 3.75, CacheWrite1hPricePerMTok: 6.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-sonnet-4-5", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 64000, InputPricePerMTok: 3.0, OutputPricePerMTok: 15.0, CacheReadPricePerMTok: 0.30, CacheWritePricePerMTok: 3.75, CacheWrite1hPricePerMTok: 6.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-sonnet-4", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 64000, InputPricePerMTok: 3.0, OutputPricePerMTok: 15.0, CacheReadPricePerMTok: 0.30, CacheWritePricePerMTok: 3.75, CacheWrite1hPricePerMTok: 6.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-haiku-4-5", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 64000, InputPricePerMTok: 1.0, OutputPricePerMTok: 5.0, CacheReadPricePerMTok: 0.10, CacheWritePricePerMTok: 1.25, CacheWrite1hPricePerMTok: 2.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-haiku-4", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 8192, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-3-7-sonnet", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 64000, InputPricePerMTok: 3.0, OutputPricePerMTok: 15.0, CacheReadPricePerMTok: 0.30, CacheWritePricePerMTok: 3.75, CacheWrite1hPricePerMTok: 6.0, SupportsThinking: true, SupportsTools: true},
	{ID: "claude-3-5-sonnet", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 8192, InputPricePerMTok: 3.0, OutputPricePerMTok: 15.0, CacheReadPricePerMTok: 0.30, CacheWritePricePerMTok: 3.75, CacheWrite1hPricePerMTok: 6.0, SupportsThinking: false, SupportsTools: true},
	{ID: "claude-3-5-haiku", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 8192, InputPricePerMTok: 0.80, OutputPricePerMTok: 4.0, CacheReadPricePerMTok: 0.08, CacheWritePricePerMTok: 1.0, CacheWrite1hPricePerMTok: 1.60, SupportsThinking: false, SupportsTools: true},
	// OpenAI (GPT-5 family enforces distinct max input < total context window)
	{ID: "gpt-5.4-pro", ContextWindow: 1050000, MaxInputTokens: 922000, MaxOutputTokens: 128000, InputPricePerMTok: 30.0, OutputPricePerMTok: 180.0, CacheReadPricePerMTok: 3.0, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-5.4-mini", ContextWindow: 400000, MaxInputTokens: 272000, MaxOutputTokens: 128000, InputPricePerMTok: 0.75, OutputPricePerMTok: 4.5, CacheReadPricePerMTok: 0.075, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-5.4-nano", ContextWindow: 400000, MaxInputTokens: 272000, MaxOutputTokens: 128000, InputPricePerMTok: 0.20, OutputPricePerMTok: 1.25, CacheReadPricePerMTok: 0.02, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-5.4", ContextWindow: 1050000, MaxInputTokens: 922000, MaxOutputTokens: 128000, InputPricePerMTok: 2.50, OutputPricePerMTok: 15.0, CacheReadPricePerMTok: 0.25, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-5.3", ContextWindow: 400000, MaxInputTokens: 272000, MaxOutputTokens: 128000, InputPricePerMTok: 1.75, OutputPricePerMTok: 14.0, CacheReadPricePerMTok: 0.175, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-5.2", ContextWindow: 400000, MaxInputTokens: 272000, MaxOutputTokens: 128000, InputPricePerMTok: 1.75, OutputPricePerMTok: 14.0, CacheReadPricePerMTok: 0.175, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-5.1", ContextWindow: 400000, MaxInputTokens: 272000, MaxOutputTokens: 128000, InputPricePerMTok: 1.25, OutputPricePerMTok: 10.0, CacheReadPricePerMTok: 0.125, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-5-mini", ContextWindow: 400000, MaxInputTokens: 272000, MaxOutputTokens: 128000, InputPricePerMTok: 0.25, OutputPricePerMTok: 2.0, CacheReadPricePerMTok: 0.025, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-5-nano", ContextWindow: 400000, MaxInputTokens: 272000, MaxOutputTokens: 128000, InputPricePerMTok: 0.05, OutputPricePerMTok: 0.40, CacheReadPricePerMTok: 0.005, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-5", ContextWindow: 400000, MaxInputTokens: 272000, MaxOutputTokens: 128000, InputPricePerMTok: 1.25, OutputPricePerMTok: 10.0, CacheReadPricePerMTok: 0.125, SupportsThinking: true, SupportsTools: true},
	{ID: "gpt-4.1-nano", ContextWindow: 1047576, MaxInputTokens: 1047576, MaxOutputTokens: 32768, InputPricePerMTok: 0.10, OutputPricePerMTok: 0.40, CacheReadPricePerMTok: 0.025, SupportsThinking: false, SupportsTools: true},
	{ID: "gpt-4.1-mini", ContextWindow: 1047576, MaxInputTokens: 1047576, MaxOutputTokens: 32768, InputPricePerMTok: 0.40, OutputPricePerMTok: 1.60, CacheReadPricePerMTok: 0.10, SupportsThinking: false, SupportsTools: true},
	{ID: "gpt-4.1", ContextWindow: 1047576, MaxInputTokens: 1047576, MaxOutputTokens: 32768, InputPricePerMTok: 2.0, OutputPricePerMTok: 8.0, CacheReadPricePerMTok: 0.50, SupportsThinking: false, SupportsTools: true},
	{ID: "gpt-4o-mini", ContextWindow: 128000, MaxInputTokens: 128000, MaxOutputTokens: 16384, InputPricePerMTok: 0.15, OutputPricePerMTok: 0.60, CacheReadPricePerMTok: 0.075, SupportsThinking: false, SupportsTools: true},
	{ID: "gpt-4o", ContextWindow: 128000, MaxInputTokens: 128000, MaxOutputTokens: 16384, InputPricePerMTok: 2.5, OutputPricePerMTok: 10.0, CacheReadPricePerMTok: 1.25, SupportsThinking: false, SupportsTools: true},
	{ID: "o3-pro", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 100000, InputPricePerMTok: 20.0, OutputPricePerMTok: 80.0, CacheReadPricePerMTok: 5.0, SupportsThinking: true, SupportsTools: true},
	{ID: "o3-mini", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 100000, InputPricePerMTok: 1.10, OutputPricePerMTok: 4.40, CacheReadPricePerMTok: 0.55, SupportsThinking: true, SupportsTools: true},
	{ID: "o3", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 100000, InputPricePerMTok: 2.0, OutputPricePerMTok: 8.0, CacheReadPricePerMTok: 0.50, SupportsThinking: true, SupportsTools: true},
	{ID: "o4-mini", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 100000, InputPricePerMTok: 1.10, OutputPricePerMTok: 4.40, CacheReadPricePerMTok: 0.275, SupportsThinking: true, SupportsTools: true},
	{ID: "o1", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 100000, InputPricePerMTok: 15.0, OutputPricePerMTok: 60.0, CacheReadPricePerMTok: 7.50, SupportsThinking: true, SupportsTools: true},
	// Google Gemini
	{ID: "gemini-3.1-pro", ContextWindow: 1000000, MaxInputTokens: 1000000, MaxOutputTokens: 65536, InputPricePerMTok: 2.00, OutputPricePerMTok: 12.0, CacheReadPricePerMTok: 0.20, SupportsThinking: true, SupportsTools: true},
	{ID: "gemini-3-pro", ContextWindow: 1000000, MaxInputTokens: 1000000, MaxOutputTokens: 65536, InputPricePerMTok: 2.00, OutputPricePerMTok: 12.0, CacheReadPricePerMTok: 0.20, SupportsThinking: true, SupportsTools: true},
	{ID: "gemini-3-flash", ContextWindow: 1000000, MaxInputTokens: 1000000, MaxOutputTokens: 65536, InputPricePerMTok: 0.50, OutputPricePerMTok: 3.00, CacheReadPricePerMTok: 0.05, SupportsThinking: true, SupportsTools: true},
	{ID: "gemini-3", ContextWindow: 1000000, MaxInputTokens: 1000000, MaxOutputTokens: 65536, SupportsThinking: true, SupportsTools: true},
	{ID: "gemini-2.5-pro", ContextWindow: 1000000, MaxInputTokens: 1000000, MaxOutputTokens: 65536, InputPricePerMTok: 1.25, OutputPricePerMTok: 10.0, CacheReadPricePerMTok: 0.125, SupportsThinking: true, SupportsTools: true},
	{ID: "gemini-2.5-flash-lite", ContextWindow: 1000000, MaxInputTokens: 1000000, MaxOutputTokens: 65536, InputPricePerMTok: 0.10, OutputPricePerMTok: 0.40, CacheReadPricePerMTok: 0.01, SupportsThinking: true, SupportsTools: true},
	{ID: "gemini-2.5-flash", ContextWindow: 1000000, MaxInputTokens: 1000000, MaxOutputTokens: 65536, InputPricePerMTok: 0.30, OutputPricePerMTok: 2.50, CacheReadPricePerMTok: 0.03, SupportsThinking: true, SupportsTools: true},
	// xAI Grok
	{ID: "grok-4", ContextWindow: 256000, MaxInputTokens: 256000, MaxOutputTokens: 65536, InputPricePerMTok: 3.0, OutputPricePerMTok: 15.0, CacheReadPricePerMTok: 0.75, SupportsThinking: true, SupportsTools: true},
	{ID: "grok-3-mini", ContextWindow: 131072, MaxInputTokens: 131072, MaxOutputTokens: 32768, InputPricePerMTok: 0.30, OutputPricePerMTok: 0.50, SupportsThinking: true, SupportsTools: true},
	{ID: "grok-3", ContextWindow: 131072, MaxInputTokens: 131072, MaxOutputTokens: 32768, InputPricePerMTok: 3.0, OutputPricePerMTok: 15.0, SupportsThinking: false, SupportsTools: true},
	// DeepSeek, Qwen, GLM, Kimi, MiniMax, Llama, Mistral
	{ID: "deepseek-reasoner", ContextWindow: 128000, MaxInputTokens: 128000, MaxOutputTokens: 64000, SupportsThinking: true, SupportsTools: true},
	{ID: "deepseek-chat", ContextWindow: 128000, MaxInputTokens: 128000, MaxOutputTokens: 8192, SupportsThinking: true, SupportsTools: true},
	{ID: "deepseek-r1", ContextWindow: 128000, MaxInputTokens: 128000, MaxOutputTokens: 64000, SupportsThinking: true, SupportsTools: true},
	{ID: "deepseek-v3.2", ContextWindow: 128000, MaxInputTokens: 128000, MaxOutputTokens: 64000, SupportsThinking: true, SupportsTools: true},
	{ID: "deepseek-v3.1", ContextWindow: 128000, MaxInputTokens: 128000, MaxOutputTokens: 64000, SupportsThinking: true, SupportsTools: true},
	{ID: "deepseek-v3", ContextWindow: 128000, MaxInputTokens: 128000, MaxOutputTokens: 8192, SupportsThinking: false, SupportsTools: true},
	{ID: "qwen3-coder", ContextWindow: 262144, MaxInputTokens: 262144, MaxOutputTokens: 65536, SupportsThinking: false, SupportsTools: true},
	{ID: "qwen3", ContextWindow: 262144, MaxInputTokens: 262144, MaxOutputTokens: 32768, SupportsThinking: true, SupportsTools: true},
	{ID: "qwq", ContextWindow: 131072, MaxInputTokens: 131072, MaxOutputTokens: 32768, SupportsThinking: true, SupportsTools: true},
	{ID: "qvq", ContextWindow: 131072, MaxInputTokens: 131072, MaxOutputTokens: 32768, SupportsThinking: true, SupportsTools: true},
	{ID: "qwen", ContextWindow: 128000, MaxInputTokens: 128000, MaxOutputTokens: 16384, SupportsThinking: false, SupportsTools: true},
	{ID: "glm-5", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 16384, SupportsThinking: true, SupportsTools: true},
	{ID: "glm-4.5", ContextWindow: 128000, MaxInputTokens: 128000, MaxOutputTokens: 96000, SupportsThinking: true, SupportsTools: true},
	{ID: "glm-4", ContextWindow: 128000, MaxInputTokens: 128000, MaxOutputTokens: 16384, SupportsThinking: true, SupportsTools: true},
	{ID: "kimi-k2", ContextWindow: 256000, MaxInputTokens: 256000, MaxOutputTokens: 32768, SupportsThinking: true, SupportsTools: true},
	{ID: "kimi", ContextWindow: 256000, MaxInputTokens: 256000, MaxOutputTokens: 16384, SupportsThinking: true, SupportsTools: true},
	{ID: "minimax", ContextWindow: 200000, MaxInputTokens: 200000, MaxOutputTokens: 16384, SupportsThinking: true, SupportsTools: true},
	{ID: "llama-4-scout", ContextWindow: 10000000, MaxInputTokens: 10000000, MaxOutputTokens: 16384, SupportsThinking: false, SupportsTools: true},
	{ID: "llama-4", ContextWindow: 1000000, MaxInputTokens: 1000000, MaxOutputTokens: 16384, SupportsThinking: false, SupportsTools: true},
	{ID: "mistral-large", ContextWindow: 128000, MaxInputTokens: 128000, MaxOutputTokens: 16384, SupportsThinking: false, SupportsTools: true},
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

// NormalizeModelLookupID strips vendor routing prefixes (e.g. "anthropic/",
// "models/") and gateway suffixes (e.g. ":free", ":thinking", "@latest").
func NormalizeModelLookupID(modelID string) string {
	lower := strings.ToLower(strings.TrimSpace(modelID))
	if i := strings.LastIndex(lower, "/"); i >= 0 {
		lower = lower[i+1:]
	}
	if i := strings.IndexAny(lower, ":@"); i > 0 {
		lower = lower[:i]
	}
	return strings.TrimSpace(lower)
}

func canonicalClaudeAlias(norm string) string {
	if !strings.HasPrefix(norm, "claude-") {
		return norm
	}
	// Map OpenRouter/relay dot forms ("claude-sonnet-4.6", "claude-3.5-sonnet")
	// onto Anthropic's canonical hyphenated catalog IDs.
	repl := strings.NewReplacer(
		"claude-opus-4.6", "claude-opus-4-6",
		"claude-opus-4.5", "claude-opus-4-5",
		"claude-opus-4.1", "claude-opus-4-1",
		"claude-opus-4.0", "claude-opus-4-0",
		"claude-sonnet-4.6", "claude-sonnet-4-6",
		"claude-sonnet-4.5", "claude-sonnet-4-5",
		"claude-haiku-4.5", "claude-haiku-4-5",
		"claude-3.7-sonnet", "claude-3-7-sonnet",
		"claude-3.5-sonnet", "claude-3-5-sonnet",
		"claude-3.5-haiku", "claude-3-5-haiku",
	)
	return repl.Replace(norm)
}

// LookupBuiltinModel looks up modelID in the static built-in catalog using
// longest-prefix matching after prefix/tag/alias normalization.
func LookupBuiltinModel(modelID string) (ModelInfo, bool) {
	return lookupBuiltinModel(modelID)
}

func lookupBuiltinModel(modelID string) (ModelInfo, bool) {
	norm := canonicalClaudeAlias(NormalizeModelLookupID(modelID))
	if norm == "" {
		return ModelInfo{}, false
	}
	for _, m := range catalogByPrefixLen {
		if strings.HasPrefix(norm, m.ID) {
			m.MetadataSource = "catalog"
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
	return KnownContextWindowFull("", modelID, pc, global, 0)
}

// KnownContextWindowFull reports the resolved context window only when it comes
// from a known source (explicit model/provider/global limits, cached models.dev,
// or built-in catalog), returning 0 for purely uncatalogued fallback budgets.
func KnownContextWindowFull(providerID, modelID string, pc config.LLMProviderConfig, globalCtx, globalMaxIn int) int {
	_, known := lookupBuiltinModel(modelID)
	if !known {
		if ext, ok := lookupCachedExternalMetadata(providerID, pc, modelID); ok && (ext.ContextWindow > 0 || ext.MaxInputTokens > 0) {
			known = true
		}
	}
	for _, m := range pc.Models {
		if strings.EqualFold(m.ID, modelID) && (m.ContextWindow > 0 || m.MaxInputTokens > 0) {
			known = true
			break
		}
	}
	if !known && pc.ContextWindow <= 0 && pc.MaxInputTokens <= 0 && globalCtx <= 0 && globalMaxIn <= 0 {
		return 0
	}
	return ResolveModelInfoFull(providerID, modelID, pc, globalCtx, globalMaxIn, 0).ContextWindow
}

// ResolveModelInfo resolves context window and pricing metadata for modelID,
// giving precedence to explicit overrides in providerCfg.Models and providerCfg.
func ResolveModelInfo(modelID string, providerCfg config.LLMProviderConfig) ModelInfo {
	return ResolveModelInfoFull("", modelID, providerCfg, 0, 0, 0)
}

// ResolveModelInfoWithOverrides resolves model metadata using precedence:
// per-model config > provider default override > global override > cached models.dev > builtin catalog > defaults.
func ResolveModelInfoWithOverrides(modelID string, providerCfg config.LLMProviderConfig, globalContextWindow, globalMaxOutput int) ModelInfo {
	return ResolveModelInfoFull("", modelID, providerCfg, globalContextWindow, 0, globalMaxOutput)
}

// ResolveModelInfoFull resolves full model metadata including MaxInputTokens:
// per-model config > provider default > global override > cached models.dev > builtin catalog > defaults.
func ResolveModelInfoFull(providerID, modelID string, providerCfg config.LLMProviderConfig, globalContextWindow, globalMaxInput, globalMaxOutput int) ModelInfo {
	info := ModelInfo{
		ID:              modelID,
		MaxOutputTokens: defaultUnknownModelMaxOutput,
		SupportsTools:   true,
		MetadataSource:  "default",
	}
	if m, ok := lookupBuiltinModel(modelID); ok {
		info = m
		info.ID = modelID
		info.MetadataSource = "catalog"
	}
	if ext, ok := lookupCachedExternalMetadata(providerID, providerCfg, modelID); ok {
		if ext.ContextWindow > 0 {
			info.ContextWindow = ext.ContextWindow
		}
		if ext.MaxInputTokens > 0 {
			info.MaxInputTokens = ext.MaxInputTokens
		}
		if ext.MaxOutputTokens > 0 {
			info.MaxOutputTokens = ext.MaxOutputTokens
		}
		if ext.InputPricePerMTok > 0 {
			info.InputPricePerMTok = ext.InputPricePerMTok
			info.CacheWrite1hPricePerMTok = 0
		}
		if ext.OutputPricePerMTok > 0 {
			info.OutputPricePerMTok = ext.OutputPricePerMTok
		}
		if ext.CacheReadPricePerMTok > 0 {
			info.CacheReadPricePerMTok = ext.CacheReadPricePerMTok
		}
		if ext.CacheWritePricePerMTok > 0 {
			info.CacheWritePricePerMTok = ext.CacheWritePricePerMTok
		}
		if ext.ThinkingKnown || ext.SupportsThinking {
			info.SupportsThinking = ext.SupportsThinking
		}
		if ext.ToolsKnown || ext.SupportsTools {
			info.SupportsTools = ext.SupportsTools
		}
		if ext.MetadataSource != "" {
			info.MetadataSource = ext.MetadataSource
		} else {
			info.MetadataSource = "models.dev"
		}
	}
	if globalContextWindow > 0 {
		info.ContextWindow = globalContextWindow
		info.MetadataSource = "global"
	}
	if globalMaxInput > 0 {
		info.MaxInputTokens = globalMaxInput
		if info.MetadataSource == "default" {
			info.MetadataSource = "global"
		}
	}
	if globalMaxOutput > 0 {
		info.MaxOutputTokens = globalMaxOutput
	}
	if providerCfg.ContextWindow > 0 {
		info.ContextWindow = providerCfg.ContextWindow
		info.MetadataSource = "provider"
	}
	if providerCfg.MaxInputTokens > 0 {
		info.MaxInputTokens = providerCfg.MaxInputTokens
		if info.MetadataSource == "default" {
			info.MetadataSource = "provider"
		}
	}
	if providerCfg.MaxOutputTokens > 0 {
		info.MaxOutputTokens = providerCfg.MaxOutputTokens
	}
	for _, custom := range providerCfg.Models {
		if strings.EqualFold(strings.TrimSpace(custom.ID), strings.TrimSpace(modelID)) {
			if custom.ContextWindow > 0 {
				info.ContextWindow = custom.ContextWindow
				info.MetadataSource = "model"
			}
			if custom.MaxInputTokens > 0 {
				info.MaxInputTokens = custom.MaxInputTokens
				info.MetadataSource = "model"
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
	if info.ContextWindow <= 0 {
		switch {
		case info.MaxInputTokens > 0:
			info.ContextWindow = info.MaxInputTokens
		case isLocalEndpoint(providerCfg.BaseURL):
			info.ContextWindow = LocalUnknownModelContextWindow
		default:
			info.ContextWindow = DefaultUnknownModelContextWindow
		}
	}
	if info.ContextWindow > 0 && info.MaxInputTokens > info.ContextWindow {
		info.MaxInputTokens = info.ContextWindow
	}
	return info
}
