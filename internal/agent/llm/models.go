package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"dodo/internal/agent/contract"
	"dodo/internal/config"
)

const (
	maxModelsResponseBytes = 4 * 1024 * 1024
	maxModelListPages      = 5
)

// RemoteModel describes one model entry discovered dynamically from a provider's
// /models endpoint, including optional context limits when reported by the API.
type RemoteModel = contract.RemoteModel

// FetchModelsOptions controls remote /models discovery and 3-tier metadata enrichment.
type FetchModelsOptions struct {
	ConfigDir            string // directory containing config.json (for models.dev disk cache)
	ForceRefreshMetadata bool   // bypass models.dev 24h cache TTL
	SkipExternalMetadata bool   // skip models.dev lookup (keep provider API + built-in catalog)
}

// FetchModelsOutcome wraps discovered models together with probe latency and enrichment provenance.
type FetchModelsOutcome struct {
	Models       []RemoteModel
	LatencyMs    int64
	EnrichedFrom string
	Warning      string
}

var (
	recentFetchedMu       sync.RWMutex
	recentFetchedByProv   = map[string]map[string]RemoteModel{}
	fetchModelsTestClient *http.Client // optional test hook for socket-free HTTP mocking
)

func recentFetchKey(providerID, baseURL string) string {
	return strings.ToLower(strings.TrimSpace(providerID)) + "\x00" + strings.TrimRight(strings.TrimSpace(baseURL), "/")
}

func recordRecentFetchedModels(providerID, baseURL string, models []RemoteModel) {
	key := recentFetchKey(providerID, baseURL)
	byID := make(map[string]RemoteModel, len(models))
	for _, m := range models {
		byID[strings.ToLower(strings.TrimSpace(m.ID))] = m
	}
	recentFetchedMu.Lock()
	recentFetchedByProv[key] = byID
	recentFetchedMu.Unlock()
}

func lookupRecentFetchedModel(providerID, baseURL, modelID string) (RemoteModel, bool) {
	recentFetchedMu.RLock()
	defer recentFetchedMu.RUnlock()
	if bucket, ok := recentFetchedByProv[recentFetchKey(providerID, baseURL)]; ok {
		if m, found := bucket[strings.ToLower(strings.TrimSpace(modelID))]; found {
			return m, true
		}
	}
	return RemoteModel{}, false
}

// FetchModels queries the configured LLM provider's models listing API using the
// exact same TLS, custom header, SSH-network proxy, and secret-redaction settings
// as streaming inference.
func FetchModels(ctx context.Context, providerID string, cfg config.LLMProviderConfig, apiKey, proxyURL string) ([]RemoteModel, error) {
	out, err := FetchModelsWithOptions(ctx, providerID, cfg, apiKey, proxyURL, FetchModelsOptions{})
	if err != nil {
		return nil, err
	}
	return out.Models, nil
}

// FetchModelsWithOptions executes the 3-tier fetch & metadata enrichment pipeline:
// Tier 1 (Provider /models + local Ollama/LM Studio/LiteLLM probes) ->
// Tier 2 (cached models.dev registry) -> Tier 3 (built-in static catalog).
func FetchModelsWithOptions(ctx context.Context, providerID string, cfg config.LLMProviderConfig, apiKey, proxyURL string, opts FetchModelsOptions) (FetchModelsOutcome, error) {
	kind := strings.ToLower(strings.TrimSpace(cfg.Kind))
	if !config.ValidProviderKind(kind) {
		return FetchModelsOutcome{}, fmt.Errorf("unsupported provider kind %q", cfg.Kind)
	}
	base, err := newBaseHTTPClient(providerID, cfg, apiKey, proxyURL)
	if err != nil {
		return FetchModelsOutcome{}, err
	}
	if fetchModelsTestClient != nil {
		client := *fetchModelsTestClient
		base.httpClient = &client
	}
	// Custom provider headers must never be forwarded to another origin.
	base.httpClient.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 10 || !strings.EqualFold(req.URL.Host, via[0].URL.Host) || req.URL.Scheme != via[0].URL.Scheme {
			return http.ErrUseLastResponse
		}
		return nil
	}
	started := time.Now()
	models, err := base.fetchModels(ctx)
	latencyMs := time.Since(started).Milliseconds()
	if err != nil {
		return FetchModelsOutcome{LatencyMs: latencyMs}, err
	}

	usedProvider := false
	for i := range models {
		if models[i].ContextWindow > 0 || models[i].MaxInputTokens > 0 || models[i].MaxOutputTokens > 0 {
			models[i].MetadataSource = mergeMetaSource(models[i].MetadataSource, "provider")
			usedProvider = true
		}
	}
	if base.enrichLocalAndGatewayModels(ctx, models) {
		usedProvider = true
	}

	// Keep only provider data in the recent cache. Registry and catalog
	// fallbacks must be recomputed after metadata refresh.
	recordRecentFetchedModels(providerID, cfg.BaseURL, models)
	usedModelsDev := false
	if !opts.SkipExternalMetadata {
		if cat := ensureModelsDevCatalog(ctx, opts.ConfigDir, opts.ForceRefreshMetadata); cat != nil {
			for i := range models {
				if entry, ok := cat.lookup(providerID, cfg, models[i].ID); ok {
					if enrichRemoteModelFromInfo(&models[i], entry.DisplayName, entry.Info, "models.dev") {
						usedModelsDev = true
					}
				}
			}
		}
	}

	usedCatalog := false
	for i := range models {
		if info, ok := contract.LookupBuiltinModel(models[i].ID); ok {
			if enrichRemoteModelFromInfo(&models[i], "", info, "catalog") {
				usedCatalog = true
			}
		}
	}

	for i := range models {
		normalizeRemoteLimits(&models[i])
	}

	var sources []string
	if usedProvider {
		sources = append(sources, "provider")
	}
	if usedModelsDev {
		sources = append(sources, "models.dev")
	}
	if usedCatalog {
		sources = append(sources, "catalog")
	}
	return FetchModelsOutcome{
		Models:       models,
		LatencyMs:    latencyMs,
		EnrichedFrom: strings.Join(sources, "+"),
	}, nil
}

// LookupSingleModelMetadata auto-detects limits, pricing, and capabilities for a
// single model ID without requiring a full /models round-trip, checking recent
// provider fetches -> models.dev cache -> built-in catalog.
func LookupSingleModelMetadata(ctx context.Context, providerID string, cfg config.LLMProviderConfig, modelID, configDir string, forceRefresh bool) RemoteModel {
	mid := strings.TrimSpace(modelID)
	out := RemoteModel{ID: mid}
	if mid == "" {
		return out
	}
	if cached, ok := lookupRecentFetchedModel(providerID, cfg.BaseURL, mid); ok {
		out = cached
	}
	if cat := ensureModelsDevCatalog(ctx, configDir, forceRefresh); cat != nil {
		if entry, ok := cat.lookup(providerID, cfg, mid); ok {
			enrichRemoteModelFromInfo(&out, entry.DisplayName, entry.Info, "models.dev")
		}
	}
	if info, ok := contract.LookupBuiltinModel(mid); ok {
		enrichRemoteModelFromInfo(&out, "", info, "catalog")
	}
	normalizeRemoteLimits(&out)
	return out
}

func normalizeRemoteLimits(m *RemoteModel) {
	if m.ContextWindow == 0 && m.MaxInputTokens > 0 {
		m.ContextWindow = m.MaxInputTokens
	}
	if m.ContextWindow > 0 && m.MaxInputTokens > m.ContextWindow {
		m.MaxInputTokens = m.ContextWindow
	}
}

func enrichRemoteModelFromInfo(dst *RemoteModel, displayName string, info contract.ModelInfo, source string) bool {
	if dst == nil {
		return false
	}
	changed := false
	if dst.DisplayName == "" && strings.TrimSpace(displayName) != "" {
		dst.DisplayName = strings.TrimSpace(displayName)
		changed = true
	}
	if dst.ContextWindow <= 0 && info.ContextWindow > 0 {
		dst.ContextWindow = info.ContextWindow
		changed = true
	}
	if dst.MaxInputTokens <= 0 && info.MaxInputTokens > 0 {
		dst.MaxInputTokens = info.MaxInputTokens
		changed = true
	}
	if dst.MaxOutputTokens <= 0 && info.MaxOutputTokens > 0 {
		dst.MaxOutputTokens = info.MaxOutputTokens
		changed = true
	}
	if dst.InputPricePerMTok <= 0 && info.InputPricePerMTok > 0 {
		dst.InputPricePerMTok = info.InputPricePerMTok
		changed = true
	}
	if dst.OutputPricePerMTok <= 0 && info.OutputPricePerMTok > 0 {
		dst.OutputPricePerMTok = info.OutputPricePerMTok
		changed = true
	}
	if dst.CacheReadPricePerMTok <= 0 && info.CacheReadPricePerMTok > 0 {
		dst.CacheReadPricePerMTok = info.CacheReadPricePerMTok
		changed = true
	}
	if dst.CacheWritePricePerMTok <= 0 && info.CacheWritePricePerMTok > 0 {
		dst.CacheWritePricePerMTok = info.CacheWritePricePerMTok
		changed = true
	}
	if dst.SupportsThinking == nil && (info.ThinkingKnown || info.SupportsThinking) {
		v := info.SupportsThinking
		dst.SupportsThinking = &v
		changed = true
	}
	if dst.SupportsTools == nil && (info.ToolsKnown || info.SupportsTools) {
		v := info.SupportsTools
		dst.SupportsTools = &v
		changed = true
	}
	if changed {
		dst.MetadataSource = mergeMetaSource(dst.MetadataSource, source)
	}
	return changed
}

func mergeMetaSource(prev, add string) string {
	prev = strings.TrimSpace(prev)
	add = strings.TrimSpace(add)
	if add == "" {
		return prev
	}
	if prev == "" {
		return add
	}
	for _, part := range strings.Split(prev, "+") {
		if part == add {
			return prev
		}
	}
	return prev + "+" + add
}

func (b *baseHTTPClient) fetchModels(ctx context.Context) ([]RemoteModel, error) {
	switch b.kind {
	case "anthropic":
		if b.apiKey == "" && !b.hasCustomHeader("x-api-key", "authorization") {
			return nil, &APIError{Provider: b.id, StatusCode: 401, Message: "missing Anthropic API key", Kind: ErrAuth}
		}
		baseEndpoint := b.baseURL + "/v1/models"
		if strings.HasSuffix(b.baseURL, "/v1") {
			baseEndpoint = b.baseURL + "/models"
		}
		var out []RemoteModel
		afterID := ""
		for page := 0; page < maxModelListPages; page++ {
			endpoint := baseEndpoint + "?limit=200"
			if afterID != "" {
				endpoint += "&after_id=" + url.QueryEscape(afterID)
			}
			raw, err := b.getJSON(ctx, endpoint, func(r *http.Request) {
				r.Header.Set("x-api-key", b.apiKey)
				r.Header.Set("anthropic-version", anthropicAPIVersion)
			}, func(status int, raw []byte, hdr http.Header) *APIError {
				var env struct {
					Error struct {
						Type    string `json:"type"`
						Message string `json:"message"`
					} `json:"error"`
				}
				msg, code := string(raw), ""
				if json.Unmarshal(raw, &env) == nil && env.Error.Message != "" {
					code, msg = env.Error.Type, env.Error.Message
				}
				return classifyProviderError(b.id, status, code, msg, parseRetryAfter(hdr), b.secrets()...)
			})
			if err != nil {
				return nil, err
			}
			var body struct {
				Data []struct {
					ID             string `json:"id"`
					DisplayName    string `json:"display_name"`
					MaxInputTokens int    `json:"max_input_tokens"`
					MaxTokens      int    `json:"max_tokens"`
					ContextWindow  int    `json:"context_window"`
					Capabilities   *struct {
						Thinking *struct {
							Supported bool `json:"supported"`
						} `json:"thinking"`
					} `json:"capabilities"`
				} `json:"data"`
				HasMore bool   `json:"has_more"`
				LastID  string `json:"last_id"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				return nil, fmt.Errorf("%s models response decode failed: %w", b.id, err)
			}
			for _, item := range body.Data {
				id := strings.TrimSpace(item.ID)
				if id == "" {
					continue
				}
				maxIn := clampReasonableMaxInput(item.MaxInputTokens)
				ctxWin := clampReasonableContext(firstPositive(item.ContextWindow, item.MaxInputTokens))
				maxOut := clampReasonableMaxOut(item.MaxTokens)
				var think *bool
				if item.Capabilities != nil && item.Capabilities.Thinking != nil {
					v := item.Capabilities.Thinking.Supported
					think = &v
				}
				out = append(out, RemoteModel{
					ID:               id,
					DisplayName:      strings.TrimSpace(item.DisplayName),
					ContextWindow:    ctxWin,
					MaxInputTokens:   maxIn,
					MaxOutputTokens:  maxOut,
					SupportsThinking: think,
				})
			}
			if !body.HasMore || strings.TrimSpace(body.LastID) == "" || body.LastID == afterID {
				break
			}
			afterID = strings.TrimSpace(body.LastID)
		}
		return finalizeRemoteModels(out), nil

	case "gemini":
		if b.apiKey == "" && !b.hasCustomHeader("x-goog-api-key", "authorization") {
			return nil, &APIError{Provider: b.id, StatusCode: 401, Message: "missing Gemini API key", Kind: ErrAuth}
		}
		var out []RemoteModel
		pageToken := ""
		for page := 0; page < maxModelListPages; page++ {
			endpoint := b.baseURL + "/models?pageSize=200"
			if pageToken != "" {
				endpoint += "&pageToken=" + url.QueryEscape(pageToken)
			}
			raw, err := b.getJSON(ctx, endpoint, func(r *http.Request) {
				r.Header.Set("x-goog-api-key", b.apiKey)
			}, func(status int, raw []byte, hdr http.Header) *APIError {
				var env struct {
					Error struct {
						Status  string `json:"status"`
						Message string `json:"message"`
					} `json:"error"`
				}
				msg, code := string(raw), ""
				if json.Unmarshal(raw, &env) == nil && env.Error.Message != "" {
					code, msg = env.Error.Status, env.Error.Message
				}
				return classifyProviderError(b.id, status, code, msg, parseRetryAfter(hdr), b.secrets()...)
			})
			if err != nil {
				return nil, err
			}
			var body struct {
				Models []struct {
					Name                       string   `json:"name"`
					DisplayName                string   `json:"displayName"`
					InputTokenLimit            int      `json:"inputTokenLimit"`
					OutputTokenLimit           int      `json:"outputTokenLimit"`
					Thinking                   *bool    `json:"thinking"`
					SupportedGenerationMethods []string `json:"supportedGenerationMethods"`
				} `json:"models"`
				NextPageToken string `json:"nextPageToken"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
				return nil, fmt.Errorf("%s models response decode failed: %w", b.id, err)
			}
			for _, m := range body.Models {
				if len(m.SupportedGenerationMethods) > 0 {
					okGen := false
					for _, meth := range m.SupportedGenerationMethods {
						if meth == "generateContent" || meth == "streamGenerateContent" {
							okGen = true
							break
						}
					}
					if !okGen {
						continue
					}
				}
				id := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(m.Name), "models/"))
				if id == "" {
					continue
				}
				inLim := clampReasonableMaxInput(m.InputTokenLimit)
				var think *bool
				if m.Thinking != nil {
					v := *m.Thinking
					think = &v
				}
				out = append(out, RemoteModel{
					ID:               id,
					DisplayName:      strings.TrimSpace(m.DisplayName),
					ContextWindow:    clampReasonableContext(m.InputTokenLimit),
					MaxInputTokens:   inLim,
					MaxOutputTokens:  clampReasonableMaxOut(m.OutputTokenLimit),
					SupportsThinking: think,
				})
			}
			next := strings.TrimSpace(body.NextPageToken)
			if next == "" || next == pageToken {
				break
			}
			pageToken = next
		}
		return finalizeRemoteModels(out), nil

	default: // "openai-chat", "openai-responses"
		root := b.baseURL
		root = strings.TrimSuffix(root, "/chat/completions")
		root = strings.TrimSuffix(root, "/responses")
		root = strings.TrimRight(root, "/")
		endpoint := root + "/models"
		raw, err := b.getJSON(ctx, endpoint, func(r *http.Request) {
			if b.apiKey != "" {
				r.Header.Set("Authorization", "Bearer "+b.apiKey)
			}
		}, func(status int, raw []byte, hdr http.Header) *APIError {
			return parseOpenAIError(b.id, status, raw, hdr, b.secrets()...)
		})
		if err != nil {
			return nil, err
		}
		return parseOpenAIModelsResponse(b.id, raw)
	}
}

func (b *baseHTTPClient) getJSON(ctx context.Context, endpoint string, setHeaders func(*http.Request), parseErr func(status int, body []byte, hdr http.Header) *APIError) ([]byte, error) {
	resp, err := b.doWithRetry(ctx, func() (*http.Request, error) {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return nil, err
		}
		req.Header.Set("Accept", "application/json")
		if setHeaders != nil {
			setHeaders(req)
		}
		return req, nil
	}, parseErr)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsResponseBytes))
	if err != nil {
		return nil, fmt.Errorf("%s read models body: %s", b.id, redactSecrets(err.Error(), b.secrets()...))
	}
	return data, nil
}

func parseFlexFloat(raw any) float64 {
	switch v := raw.(type) {
	case float64:
		if v > 0 {
			return v
		}
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(v), 64); err == nil && f > 0 {
			return f
		}
	}
	return 0
}

func parseOpenAIModelsResponse(providerID string, raw []byte) ([]RemoteModel, error) {
	type oaModel struct {
		ID                      string   `json:"id"`
		Name                    string   `json:"name"`
		DisplayName             string   `json:"display_name"`
		ContextLength           int      `json:"context_length"`
		ContextWindow           int      `json:"context_window"`
		MaxContextLength        int      `json:"max_context_length"`
		MaxModelLen             int      `json:"max_model_len"`
		MaxInputTokens          int      `json:"max_input_tokens"`
		InputTokenLimit         int      `json:"input_token_limit"`
		MaxPromptTokens         int      `json:"max_prompt_tokens"`
		MaxCompletionTokens     int      `json:"max_completion_tokens"`
		MaxOutputTokens         int      `json:"max_output_tokens"`
		OutputTokenLimit        int      `json:"output_token_limit"`
		SupportsReasoning       *bool    `json:"supports_reasoning"`
		SupportsFunctionCalling *bool    `json:"supports_function_calling"`
		SupportedParameters     []string `json:"supported_parameters"`
		Limits                  *struct {
			Context int `json:"context"`
			Input   int `json:"input"`
			Output  int `json:"output"`
		} `json:"limits"`
		TopProvider *struct {
			ContextLength       int `json:"context_length"`
			MaxInputTokens      int `json:"max_input_tokens"`
			MaxCompletionTokens int `json:"max_completion_tokens"`
		} `json:"top_provider"`
		Pricing *struct {
			Prompt          any `json:"prompt"`
			Completion      any `json:"completion"`
			InputCacheRead  any `json:"input_cache_read"`
			InputCacheWrite any `json:"input_cache_write"`
		} `json:"pricing"`
	}
	var env struct {
		Data   []oaModel `json:"data"`
		Models []oaModel `json:"models"`
	}
	if err := json.Unmarshal(raw, &env); err != nil {
		// Some OpenAI-compatible gateways return a bare JSON array of models.
		var arr []oaModel
		if err2 := json.Unmarshal(raw, &arr); err2 != nil {
			return nil, fmt.Errorf("%s models response decode failed: %w", providerID, err)
		}
		env.Data = arr
	}
	list := env.Data
	if len(list) == 0 {
		list = env.Models
	}
	out := make([]RemoteModel, 0, len(list))
	for _, m := range list {
		id := strings.TrimSpace(m.ID)
		if id == "" {
			id = strings.TrimSpace(m.Name)
		}
		if id == "" {
			continue
		}
		name := strings.TrimSpace(m.DisplayName)
		if name == "" && strings.TrimSpace(m.Name) != "" && !strings.EqualFold(strings.TrimSpace(m.Name), id) {
			name = strings.TrimSpace(m.Name)
		}
		ctxWin := firstPositive(m.ContextWindow, m.ContextLength, m.MaxContextLength, m.MaxModelLen)
		maxIn := firstPositive(m.MaxInputTokens, m.InputTokenLimit, m.MaxPromptTokens)
		maxOut := firstPositive(m.MaxOutputTokens, m.MaxCompletionTokens, m.OutputTokenLimit)
		if m.Limits != nil {
			if ctxWin == 0 {
				ctxWin = m.Limits.Context
			}
			if maxIn == 0 {
				maxIn = m.Limits.Input
			}
			if maxOut == 0 {
				maxOut = m.Limits.Output
			}
		}
		if m.TopProvider != nil {
			if ctxWin == 0 {
				ctxWin = m.TopProvider.ContextLength
			}
			if maxIn == 0 {
				maxIn = m.TopProvider.MaxInputTokens
			}
			if maxOut == 0 {
				maxOut = m.TopProvider.MaxCompletionTokens
			}
		}
		if ctxWin == 0 && maxIn > 0 {
			ctxWin = maxIn
		}
		var inPrice, outPrice, crPrice, cwPrice float64
		if m.Pricing != nil {
			// OpenRouter reports USD per single token (e.g. "0.000003"); convert to USD/MTok.
			inPrice = parseFlexFloat(m.Pricing.Prompt) * 1e6
			outPrice = parseFlexFloat(m.Pricing.Completion) * 1e6
			crPrice = parseFlexFloat(m.Pricing.InputCacheRead) * 1e6
			cwPrice = parseFlexFloat(m.Pricing.InputCacheWrite) * 1e6
		}
		var think, tools *bool
		if m.SupportsReasoning != nil {
			v := *m.SupportsReasoning
			think = &v
		}
		if m.SupportsFunctionCalling != nil {
			v := *m.SupportsFunctionCalling
			tools = &v
		}
		for _, param := range m.SupportedParameters {
			switch strings.ToLower(strings.TrimSpace(param)) {
			case "reasoning", "include_reasoning":
				if think == nil {
					v := true
					think = &v
				}
			case "tools":
				if tools == nil {
					v := true
					tools = &v
				}
			}
		}
		out = append(out, RemoteModel{
			ID:                     id,
			DisplayName:            name,
			ContextWindow:          clampReasonableContext(ctxWin),
			MaxInputTokens:         clampReasonableMaxInput(maxIn),
			MaxOutputTokens:        clampReasonableMaxOut(maxOut),
			InputPricePerMTok:      inPrice,
			OutputPricePerMTok:     outPrice,
			CacheReadPricePerMTok:  crPrice,
			CacheWritePricePerMTok: cwPrice,
			SupportsThinking:       think,
			SupportsTools:          tools,
		})
	}
	return finalizeRemoteModels(out), nil
}

func firstPositive(vals ...int) int {
	for _, v := range vals {
		if v > 0 {
			return v
		}
	}
	return 0
}

func clampReasonableContext(v int) int {
	if v < config.MinContextWindowTokens {
		return 0
	}
	if v > config.MaxContextWindowTokens {
		return config.MaxContextWindowTokens
	}
	return v
}

func clampReasonableMaxInput(v int) int {
	if v < config.MinMaxInputTokens {
		return 0
	}
	if v > config.MaxMaxInputTokens {
		return config.MaxMaxInputTokens
	}
	return v
}

func clampReasonableMaxOut(v int) int {
	if v < config.MinMaxOutputTokens {
		return 0
	}
	if v > config.MaxMaxOutputTokens {
		return config.MaxMaxOutputTokens
	}
	return v
}

func isNonChatUtilityModel(id string) bool {
	low := strings.ToLower(strings.TrimSpace(id))
	for _, needle := range []string{
		"text-embedding", "embedding-", "embed-", "-embedding",
		"whisper", "tts-", "dall-e", "gpt-image", "chatgpt-image",
		"moderation", "omni-moderation", "babbage-", "davinci-",
		"realtime-preview", "audio-preview", "transcribe",
		"imagen-", "veo-", "lyria-", "aqa",
	} {
		if strings.Contains(low, needle) {
			return true
		}
	}
	return false
}

func finalizeRemoteModels(in []RemoteModel) []RemoteModel {
	if len(in) == 0 {
		return nil
	}
	seen := make(map[string]int, len(in))
	dedup := make([]RemoteModel, 0, len(in))
	for _, m := range in {
		key := strings.ToLower(strings.TrimSpace(m.ID))
		if key == "" {
			continue
		}
		if idx, exists := seen[key]; exists {
			if dedup[idx].ContextWindow == 0 && m.ContextWindow > 0 {
				dedup[idx].ContextWindow = m.ContextWindow
			}
			if dedup[idx].MaxInputTokens == 0 && m.MaxInputTokens > 0 {
				dedup[idx].MaxInputTokens = m.MaxInputTokens
			}
			if dedup[idx].MaxOutputTokens == 0 && m.MaxOutputTokens > 0 {
				dedup[idx].MaxOutputTokens = m.MaxOutputTokens
			}
			if dedup[idx].DisplayName == "" && m.DisplayName != "" {
				dedup[idx].DisplayName = m.DisplayName
			}
			if dedup[idx].SupportsThinking == nil && m.SupportsThinking != nil {
				dedup[idx].SupportsThinking = m.SupportsThinking
			}
			if dedup[idx].SupportsTools == nil && m.SupportsTools != nil {
				dedup[idx].SupportsTools = m.SupportsTools
			}
			continue
		}
		seen[key] = len(dedup)
		dedup = append(dedup, m)
	}
	filtered := make([]RemoteModel, 0, len(dedup))
	for _, m := range dedup {
		if !isNonChatUtilityModel(m.ID) {
			filtered = append(filtered, m)
		}
	}
	if len(filtered) > 0 {
		dedup = filtered
	}
	sort.Slice(dedup, func(i, j int) bool {
		return strings.ToLower(dedup[i].ID) < strings.ToLower(dedup[j].ID)
	})
	return dedup
}
