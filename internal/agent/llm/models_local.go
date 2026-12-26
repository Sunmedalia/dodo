package llm

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"dodo/internal/config"
)

const (
	localProbeTimeout    = 4 * time.Second
	ollamaMaxShowModels  = 30
	ollamaShowWorkers    = 4
	maxLocalProbeBytes   = 4 * 1024 * 1024
)

func providerOriginURL(raw string) string {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.Scheme == "" || u.Host == "" {
		return ""
	}
	return u.Scheme + "://" + u.Host
}

func isLikelyOllama(providerID, baseURL string) bool {
	if strings.Contains(strings.ToLower(providerID), "ollama") {
		return true
	}
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	return u.Port() == "11434"
}

func isLikelyLMStudio(providerID, baseURL string) bool {
	low := strings.ToLower(providerID)
	if strings.Contains(low, "lmstudio") || strings.Contains(low, "lm-studio") {
		return true
	}
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	return u.Port() == "1234"
}

func modelsNeedLimitEnrichment(models []RemoteModel) bool {
	for _, m := range models {
		if m.ContextWindow <= 0 || m.MaxInputTokens <= 0 {
			return true
		}
	}
	return false
}

// enrichLocalAndGatewayModels runs best-effort native metadata probes for
// Ollama (/api/show), LM Studio (/api/v0/models), and LiteLLM (/model/info)
// when the OpenAI-compatible /models response lacked context limits.
func (b *baseHTTPClient) enrichLocalAndGatewayModels(ctx context.Context, models []RemoteModel) bool {
	if len(models) == 0 || !modelsNeedLimitEnrichment(models) {
		return false
	}
	origin := providerOriginURL(b.baseURL)
	if origin == "" {
		return false
	}
	probeCtx, cancel := context.WithTimeout(ctx, localProbeTimeout)
	defer cancel()

	switch {
	case isLikelyOllama(b.id, b.baseURL):
		return b.probeOllamaContextLimits(probeCtx, origin, models)
	case isLikelyLMStudio(b.id, b.baseURL):
		return b.probeLMStudioContextLimits(probeCtx, origin, models)
	case config.ProviderIsLocal(b.cfgSnapshot()):
		if b.probeOllamaContextLimits(probeCtx, origin, models) {
			return true
		}
		if b.probeLMStudioContextLimits(probeCtx, origin, models) {
			return true
		}
		return b.probeLiteLLMModelInfo(probeCtx, origin, models)
	case !isOfficialOpenAIEndpoint(b.baseURL) && (b.kind == "openai-chat" || b.kind == "openai-responses"):
		// Best-effort LiteLLM proxy /model/info check only when no model got any context window.
		anyCtx := false
		for _, m := range models {
			if m.ContextWindow > 0 {
				anyCtx = true
				break
			}
		}
		if !anyCtx {
			return b.probeLiteLLMModelInfo(probeCtx, origin, models)
		}
	}
	return false
}

func (b *baseHTTPClient) probeOllamaContextLimits(ctx context.Context, origin string, models []RemoteModel) bool {
	limit := min(len(models), ollamaMaxShowModels)
	jobs := make(chan int, limit)
	for i := 0; i < limit; i++ {
		if models[i].ContextWindow <= 0 {
			jobs <- i
		}
	}
	close(jobs)

	var (
		wg      sync.WaitGroup
		mu      sync.Mutex
		updated bool
	)
	workers := min(ollamaShowWorkers, max(1, limit))
	for w := 0; w < workers; w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				ctxLen, thinking, tools, ok := b.fetchOllamaShow(ctx, origin, models[idx].ID)
				if !ok {
					continue
				}
				mu.Lock()
				if ctxLen > 0 && models[idx].ContextWindow <= 0 {
					models[idx].ContextWindow = ctxLen
					if models[idx].MaxInputTokens <= 0 {
						models[idx].MaxInputTokens = ctxLen
					}
					models[idx].MetadataSource = mergeMetaSource(models[idx].MetadataSource, "provider")
					updated = true
				}
				if thinking != nil && models[idx].SupportsThinking == nil {
					models[idx].SupportsThinking = thinking
				}
				if tools != nil && models[idx].SupportsTools == nil {
					models[idx].SupportsTools = tools
				}
				mu.Unlock()
			}
		}()
	}
	wg.Wait()
	return updated
}

func (b *baseHTTPClient) fetchOllamaShow(ctx context.Context, origin, modelID string) (ctxLen int, thinking *bool, tools *bool, ok bool) {
	bodyBytes, err := json.Marshal(map[string]string{"name": modelID})
	if err != nil {
		return 0, nil, nil, false
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, origin+"/api/show", bytes.NewReader(bodyBytes))
	if err != nil {
		return 0, nil, nil, false
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if b.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+b.apiKey)
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return 0, nil, nil, false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return 0, nil, nil, false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxLocalProbeBytes))
	if err != nil || len(raw) == 0 {
		return 0, nil, nil, false
	}
	var payload struct {
		Parameters   string         `json:"parameters"`
		ModelInfo    map[string]any `json:"model_info"`
		Capabilities []string       `json:"capabilities"`
	}
	if err := json.Unmarshal(raw, &payload); err != nil {
		return 0, nil, nil, false
	}
	// Explicit num_ctx in Ollama Modelfile parameters takes precedence over architectural max.
	for _, line := range strings.Split(payload.Parameters, "\n") {
		fields := strings.Fields(line)
		if len(fields) >= 2 && strings.EqualFold(fields[0], "num_ctx") {
			if n, err := strconv.Atoi(fields[1]); err == nil && n > 0 {
				ctxLen = clampReasonableContext(n)
				break
			}
		}
	}
	if ctxLen == 0 {
		for k, v := range payload.ModelInfo {
			if !strings.HasSuffix(strings.ToLower(k), ".context_length") {
				continue
			}
			switch nv := v.(type) {
			case float64:
				if c := clampReasonableContext(int(nv)); c > ctxLen {
					ctxLen = c
				}
			}
		}
	}
	for _, capName := range payload.Capabilities {
		switch strings.ToLower(strings.TrimSpace(capName)) {
		case "thinking":
			v := true
			thinking = &v
		case "tools":
			v := true
			tools = &v
		}
	}
	return ctxLen, thinking, tools, ctxLen > 0 || thinking != nil || tools != nil
}

func (b *baseHTTPClient) probeLMStudioContextLimits(ctx context.Context, origin string, models []RemoteModel) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, origin+"/api/v0/models", nil)
	if err != nil {
		return false
	}
	req.Header.Set("Accept", "application/json")
	if b.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+b.apiKey)
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxLocalProbeBytes))
	if err != nil || len(raw) == 0 {
		return false
	}
	var body struct {
		Data []struct {
			ID                  string   `json:"id"`
			MaxContextLength    int      `json:"max_context_length"`
			LoadedContextLength int      `json:"loaded_context_length"`
			Capabilities        []string `json:"capabilities"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || len(body.Data) == 0 {
		return false
	}
	byID := make(map[string]int, len(models))
	for i, m := range models {
		byID[strings.ToLower(strings.TrimSpace(m.ID))] = i
	}
	updated := false
	for _, item := range body.Data {
		idx, ok := byID[strings.ToLower(strings.TrimSpace(item.ID))]
		if !ok {
			continue
		}
		ctxLen := clampReasonableContext(firstPositive(item.LoadedContextLength, item.MaxContextLength))
		if ctxLen > 0 && models[idx].ContextWindow <= 0 {
			models[idx].ContextWindow = ctxLen
			if models[idx].MaxInputTokens <= 0 {
				models[idx].MaxInputTokens = ctxLen
			}
			models[idx].MetadataSource = mergeMetaSource(models[idx].MetadataSource, "provider")
			updated = true
		}
		for _, c := range item.Capabilities {
			if strings.EqualFold(strings.TrimSpace(c), "tool_use") && models[idx].SupportsTools == nil {
				v := true
				models[idx].SupportsTools = &v
			}
		}
	}
	return updated
}

func (b *baseHTTPClient) probeLiteLLMModelInfo(ctx context.Context, origin string, models []RemoteModel) bool {
	subCtx, cancel := context.WithTimeout(ctx, 2500*time.Millisecond)
	defer cancel()
	req, err := http.NewRequestWithContext(subCtx, http.MethodGet, origin+"/model/info", nil)
	if err != nil {
		return false
	}
	req.Header.Set("Accept", "application/json")
	if b.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+b.apiKey)
	}
	resp, err := b.httpClient.Do(req)
	if err != nil {
		return false
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxLocalProbeBytes))
	if err != nil || len(raw) == 0 {
		return false
	}
	var body struct {
		Data []struct {
			ModelName string `json:"model_name"`
			ModelInfo *struct {
				MaxInputTokens          int     `json:"max_input_tokens"`
				MaxOutputTokens         int     `json:"max_output_tokens"`
				MaxTokens               int     `json:"max_tokens"`
				InputCostPerToken       float64 `json:"input_cost_per_token"`
				OutputCostPerToken      float64 `json:"output_cost_per_token"`
				SupportsReasoning       *bool   `json:"supports_reasoning"`
				SupportsFunctionCalling *bool   `json:"supports_function_calling"`
			} `json:"model_info"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &body); err != nil || len(body.Data) == 0 {
		return false
	}
	byID := make(map[string]int, len(models))
	for i, m := range models {
		byID[strings.ToLower(strings.TrimSpace(m.ID))] = i
	}
	updated := false
	for _, item := range body.Data {
		if item.ModelInfo == nil {
			continue
		}
		idx, ok := byID[strings.ToLower(strings.TrimSpace(item.ModelName))]
		if !ok {
			continue
		}
		mi := item.ModelInfo
		maxIn := clampReasonableMaxInput(mi.MaxInputTokens)
		maxOut := clampReasonableMaxOut(firstPositive(mi.MaxOutputTokens, mi.MaxTokens))
		ctxWin := clampReasonableContext(firstPositive(mi.MaxInputTokens, mi.MaxTokens))
		if ctxWin > 0 && models[idx].ContextWindow <= 0 {
			models[idx].ContextWindow = ctxWin
			updated = true
		}
		if maxIn > 0 && models[idx].MaxInputTokens <= 0 {
			models[idx].MaxInputTokens = maxIn
			updated = true
		}
		if maxOut > 0 && models[idx].MaxOutputTokens <= 0 {
			models[idx].MaxOutputTokens = maxOut
			updated = true
		}
		if mi.InputCostPerToken > 0 && models[idx].InputPricePerMTok <= 0 {
			models[idx].InputPricePerMTok = mi.InputCostPerToken * 1e6
		}
		if mi.OutputCostPerToken > 0 && models[idx].OutputPricePerMTok <= 0 {
			models[idx].OutputPricePerMTok = mi.OutputCostPerToken * 1e6
		}
		if mi.SupportsReasoning != nil && models[idx].SupportsThinking == nil {
			v := *mi.SupportsReasoning
			models[idx].SupportsThinking = &v
		}
		if mi.SupportsFunctionCalling != nil && models[idx].SupportsTools == nil {
			v := *mi.SupportsFunctionCalling
			models[idx].SupportsTools = &v
		}
		if updated {
			models[idx].MetadataSource = mergeMetaSource(models[idx].MetadataSource, "provider")
		}
	}
	return updated
}
