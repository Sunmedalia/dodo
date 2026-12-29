package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

type OpenAIChatProvider struct {
	*baseHTTPClient
}

func NewOpenAIChatProvider(id string, cfg ProviderConfig, apiKey, proxyURL string) (*OpenAIChatProvider, error) {
	base, err := newBaseHTTPClient(id, cfg, apiKey, proxyURL)
	if err != nil {
		return nil, err
	}
	return &OpenAIChatProvider{baseHTTPClient: base}, nil
}

func (p *OpenAIChatProvider) ID() string   { return p.id }
func (p *OpenAIChatProvider) Kind() string { return "openai-chat" }

func (p *OpenAIChatProvider) Capabilities() ProviderCapabilities {
	cfg := p.cfgSnapshot()
	return ProviderCapabilities{
		SupportsPromptCache: true,
		SupportsThinking:    true,
		SupportsTools:       true,
		SupportsAffinity:    supportsOpenAIPromptCacheWithConfig(p.baseURL, cfg),
	}
}

func isOfficialOpenAIEndpoint(baseURL string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return host == "api.openai.com" || strings.HasSuffix(host, ".openai.com")
}

func supportsOpenAIPromptCache(baseURL string) bool {
	if isOfficialOpenAIEndpoint(baseURL) {
		return true
	}
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	return strings.HasSuffix(host, ".openai.azure.com") || strings.HasSuffix(host, ".cognitiveservices.azure.com")
}

func supportsOpenAIPromptCacheWithConfig(baseURL string, cfg ProviderConfig) bool {
	if cfg.PromptCacheKey != nil {
		return *cfg.PromptCacheKey
	}
	return supportsOpenAIPromptCache(baseURL)
}

func isOpenRouterAnthropic(baseURL, model string) bool {
	u, err := url.Parse(strings.TrimSpace(baseURL))
	if err != nil {
		return false
	}
	host := strings.ToLower(u.Hostname())
	if host != "openrouter.ai" && !strings.HasSuffix(host, ".openrouter.ai") {
		return false
	}
	m := strings.ToLower(strings.TrimSpace(model))
	return strings.HasPrefix(m, "anthropic/") || strings.Contains(m, "claude")
}

func applyOpenAIPromptCachePayload(payload map[string]any, baseURL string, cfg ProviderConfig, req StreamRequest) {
	if !supportsOpenAIPromptCacheWithConfig(baseURL, cfg) {
		return
	}
	if req.SessionAffinity != "" {
		payload["prompt_cache_key"] = req.SessionAffinity
	}
	if isOpenAI24hCacheModel(req.Model) && (supportsOpenAIPromptCache(baseURL) || strings.TrimSpace(cfg.PromptCacheTTL) != "") {
		if ret := resolveOpenAICacheRetention(req.CacheTTL, cfg.PromptCacheTTL); ret != "" {
			payload["prompt_cache_retention"] = ret
		}
	}
}

func isOpenAI24hCacheModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	for _, prefix := range []string{"gpt-4.1", "gpt-5.1", "gpt-5.2", "gpt-5.3", "gpt-5.4"} {
		if strings.HasPrefix(m, prefix) {
			return true
		}
	}
	return false
}

func resolveOpenAICacheRetention(reqTTL, cfgTTL string) string {
	ttl := strings.ToLower(strings.TrimSpace(reqTTL))
	if ttl == "" {
		ttl = strings.ToLower(strings.TrimSpace(cfgTTL))
	}
	if ttl == "24h" || ttl == "1h" {
		return "24h"
	}
	return ""
}

func preserveReasoningHistory(lowerBase, lowerModel string) bool {
	shortModel := lowerModel
	if i := strings.LastIndex(shortModel, "/"); i >= 0 {
		shortModel = shortModel[i+1:]
	}
	switch {
	case strings.Contains(lowerBase, "deepseek") || strings.HasPrefix(shortModel, "deepseek"):
		return true
	case strings.Contains(lowerBase, "moonshot") || strings.HasPrefix(shortModel, "kimi"):
		return true
	case strings.Contains(lowerBase, "bigmodel") || strings.Contains(lowerBase, "zhipu") || strings.HasPrefix(shortModel, "glm-"):
		return true
	case strings.Contains(lowerBase, "dashscope") || strings.HasPrefix(shortModel, "qwen3") || strings.HasPrefix(shortModel, "qwq"):
		return true
	case strings.Contains(lowerBase, "minimax") || strings.HasPrefix(shortModel, "minimax"):
		return true
	default:
		return false
	}
}

func (p *OpenAIChatProvider) Stream(ctx context.Context, req StreamRequest, onEvent func(StreamEvent)) (Usage, string, error) {
	cfg := p.cfgSnapshot()
	openRouterAnthropic := isOpenRouterAnthropic(p.baseURL, req.Model)
	if openRouterAnthropic {
		req = ApplyCachePolicy("anthropic", req)
	} else {
		req = ApplyCachePolicy("openai-chat", req)
	}
	modelInfo := ResolveModelInfo(req.Model, cfg)

	maxOut := resolveMaxOutputTokens(req.MaxOutputTokens, modelInfo.MaxOutputTokens)

	lowerModel := strings.ToLower(strings.TrimSpace(req.Model))
	shortModel := lowerModel
	if i := strings.LastIndex(shortModel, "/"); i >= 0 {
		shortModel = shortModel[i+1:]
	}
	lowerBase := strings.ToLower(strings.TrimSpace(p.baseURL))
	isDeepSeek := strings.Contains(lowerBase, "deepseek") || (strings.HasPrefix(shortModel, "deepseek") && !strings.Contains(lowerBase, "openrouter"))
	keepReasoning := preserveReasoningHistory(lowerBase, lowerModel)
	allowReasoning := !supportsOpenAIPromptCache(p.baseURL) && !openRouterAnthropic

	encodeOpts := openAIChatEncodeOptions{
		includeAllReasoning:          keepReasoning,
		allowReasoningContent:        allowReasoning,
		keepHistoricalToolReasoning:  allowReasoning,
		enableOpenRouterCacheControl: openRouterAnthropic,
	}

	payload := map[string]any{
		"model":          req.Model,
		"messages":       encodeOpenAIChatMessagesWithOptions(req.SystemSections, req.Messages, encodeOpts),
		"stream":         true,
		"stream_options": map[string]any{"include_usage": true},
	}
	reasoningModel := isOpenAIReasoningModel(req.Model)
	if reasoningModel {
		// o-series / gpt-5 reject max_tokens and non-default temperature.
		payload["max_completion_tokens"] = maxOut
	} else {
		payload["max_tokens"] = maxOut
		if req.Temperature != nil {
			payload["temperature"] = *req.Temperature
		}
	}
	if len(req.Tools) > 0 {
		payload["tools"] = encodeOpenAIChatToolsWithOptions(req.Tools, openRouterAnthropic)
	}
	applyOpenAIPromptCachePayload(payload, p.baseURL, cfg, req)
	if effort := strings.ToLower(strings.TrimSpace(req.ReasoningEffort)); effort != "" && effort != "off" && modelInfo.SupportsThinking {
		switch {
		case isDeepSeek:
			payload["thinking"] = map[string]any{"type": "enabled"}
		case strings.Contains(lowerBase, ":11434") || strings.EqualFold(p.id, "ollama"):
			payload["think"] = true
		default:
			if effort == "max" {
				effort = "high"
			}
			payload["reasoning_effort"] = effort
		}
	}

	endpoint := p.baseURL + "/chat/completions"
	if strings.HasSuffix(p.baseURL, "/chat/completions") {
		endpoint = p.baseURL
	}

	type pendingTool struct {
		index   int
		id      string
		name    string
		started bool
		args    strings.Builder
	}
	toolMap := map[int]*pendingTool{}
	callPrefix := newSyntheticCallPrefix("call")
	var usage Usage
	stopReason := "end_turn"
	sawTerminal := false // [DONE] or a finish_reason
	var thinkSplit thinkTagSplitter
	var thinkBuf strings.Builder
	sawStructuredReasoning := false
	useThinkTags := modelInfo.SupportsThinking

	flushThinking := func() { flushThinkingBuffer(&thinkBuf, onEvent) }

	emitThinking := func(delta string) {
		if delta == "" {
			return
		}
		if thinkBuf.Len() == 0 && onEvent != nil {
			onEvent(StreamEvent{Kind: EventThinkingStart})
		}
		thinkBuf.WriteString(delta)
		if onEvent != nil {
			onEvent(StreamEvent{Kind: EventThinkingDelta, Text: delta})
		}
	}

	emitText := func(delta string) {
		if delta == "" {
			return
		}
		if !useThinkTags || sawStructuredReasoning {
			flushThinking()
			if onEvent != nil {
				onEvent(StreamEvent{Kind: EventTextDelta, Text: delta})
			}
			return
		}
		for _, seg := range thinkSplit.PushSegments(delta) {
			if seg.isThink {
				if seg.text != "" {
					emitThinking(seg.text)
				}
				if seg.closedThink {
					flushThinking()
				}
				continue
			}
			if seg.text != "" {
				flushThinking()
				if onEvent != nil {
					onEvent(StreamEvent{Kind: EventTextDelta, Text: seg.text})
				}
			}
		}
	}

	err := p.postJSONSSE(ctx, endpoint, payload, func(h http.Header) {
		if p.apiKey != "" {
			h.Set("Authorization", "Bearer "+p.apiKey)
		}
	}, func(status int, raw []byte, hdr http.Header) *APIError {
		return parseOpenAIError(p.id, status, raw, hdr, p.secrets()...)
	}, func(ev sseEvent, touch func()) error {
		data := strings.TrimSpace(ev.Data)
		if data == "[DONE]" {
			touch()
			sawTerminal = true
			return nil
		}
		if data == "" {
			return nil
		}
		var chunk struct {
			Choices []struct {
				Delta struct {
					Content          string `json:"content"`
					ReasoningContent string `json:"reasoning_content"`
					Reasoning        string `json:"reasoning"`
					ToolCalls        []struct {
						Index    int    `json:"index"`
						ID       string `json:"id"`
						Function struct {
							Name      string `json:"name"`
							Arguments string `json:"arguments"`
						} `json:"function"`
					} `json:"tool_calls"`
				} `json:"delta"`
				FinishReason string `json:"finish_reason"`
			} `json:"choices"`
			Usage *struct {
				PromptTokens         int `json:"prompt_tokens"`
				CompletionTokens     int `json:"completion_tokens"`
				PromptCacheHitTokens int `json:"prompt_cache_hit_tokens"`
				PromptTokensDetails  *struct {
					CachedTokens     int `json:"cached_tokens"`
					CacheWriteTokens int `json:"cache_write_tokens"`
				} `json:"prompt_tokens_details"`
				CompletionTokensDetails *struct {
					ReasoningTokens int `json:"reasoning_tokens"`
				} `json:"completion_tokens_details"`
			} `json:"usage"`
			Error *struct {
				Code    any    `json:"code"`
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			return nil
		}
		if chunk.Error != nil && (chunk.Error.Message != "" || chunk.Error.Code != nil || chunk.Error.Type != "") {
			code, status := extractOpenAIErrorCodeStatus(chunk.Error.Code, chunk.Error.Type)
			msg := chunk.Error.Message
			if msg == "" {
				msg = code
			}
			return classifyProviderError(p.id, status, code, msg, 0, p.secrets()...)
		}
		if chunk.Usage != nil {
			touch()
			cached := 0
			cacheWrite := 0
			if chunk.Usage.PromptTokensDetails != nil {
				cached = chunk.Usage.PromptTokensDetails.CachedTokens
				cacheWrite = chunk.Usage.PromptTokensDetails.CacheWriteTokens
			}
			if cached == 0 && chunk.Usage.PromptCacheHitTokens > 0 {
				cached = chunk.Usage.PromptCacheHitTokens
			}
			usage.CacheReadTokens = cached
			usage.CacheWriteTokens = cacheWrite
			usage.InputTokens = max(0, chunk.Usage.PromptTokens-cached-cacheWrite)
			usage.OutputTokens = chunk.Usage.CompletionTokens
			if chunk.Usage.CompletionTokensDetails != nil {
				usage.ReasoningTokens = chunk.Usage.CompletionTokensDetails.ReasoningTokens
			}
		}
		for _, ch := range chunk.Choices {
			if ch.Delta.ReasoningContent != "" || ch.Delta.Reasoning != "" {
				sawStructuredReasoning = true
			}
			if rc := ch.Delta.ReasoningContent; rc != "" {
				touch()
				emitThinking(rc)
			} else if r := ch.Delta.Reasoning; r != "" {
				touch()
				emitThinking(r)
			}
			if ch.Delta.Content != "" {
				touch()
				emitText(ch.Delta.Content)
			}
			for _, tc := range ch.Delta.ToolCalls {
				touch()
				flushThinking()
				pt := toolMap[tc.Index]
				if pt == nil {
					pt = &pendingTool{index: tc.Index}
					toolMap[tc.Index] = pt
				}
				if tc.ID != "" && !pt.started {
					pt.id = tc.ID
				}
				if tc.Function.Name != "" {
					pt.name = tc.Function.Name
				}
				if !pt.started && pt.name != "" {
					if pt.id == "" {
						pt.id = fmt.Sprintf("%s_%d", callPrefix, tc.Index)
					}
					pt.started = true
					if onEvent != nil {
						onEvent(StreamEvent{
							Kind:       EventToolCallStart,
							ToolCallID: pt.id,
							ToolName:   pt.name,
						})
					}
				}
				if tc.Function.Arguments != "" {
					pt.args.WriteString(tc.Function.Arguments)
					if pt.started && onEvent != nil {
						onEvent(StreamEvent{
							Kind:       EventToolCallDelta,
							ToolCallID: pt.id,
							ToolName:   pt.name,
							ArgsDelta:  tc.Function.Arguments,
						})
					}
				}
			}
			if ch.FinishReason != "" {
				touch()
				sawTerminal = true
				stopReason = normalizeOpenAIStopReason(ch.FinishReason)
			}
		}
		return nil
	})
	usage.EstimatedCostNano = EstimateCostNano(usage, modelInfo)
	if err != nil {
		return usage, stopReason, err
	}
	if !sawTerminal {
		return usage, stopReason, newTruncatedError(p.id, "missing finish_reason / [DONE]")
	}

	if think, text := thinkSplit.Flush(); think != "" || text != "" {
		if think != "" {
			emitThinking(think)
		}
		if text != "" {
			flushThinking()
			if onEvent != nil {
				onEvent(StreamEvent{Kind: EventTextDelta, Text: text})
			}
		}
	}
	flushThinking()

	if len(toolMap) > 0 && onEvent != nil {
		indices := make([]int, 0, len(toolMap))
		for idx := range toolMap {
			indices = append(indices, idx)
		}
		sort.Ints(indices)
		for _, idx := range indices {
			pt := toolMap[idx]
			if pt.name == "" {
				continue
			}
			if !pt.started {
				if pt.id == "" {
					pt.id = fmt.Sprintf("%s_%d", callPrefix, pt.index)
				}
				onEvent(StreamEvent{Kind: EventToolCallStart, ToolCallID: pt.id, ToolName: pt.name})
			}
			onEvent(toolCallDoneEvent(pt.id, pt.name, pt.args.String(), ""))
		}
		if stopReason == "end_turn" {
			stopReason = "tool_use"
		}
	}

	if onEvent != nil {
		uCopy := usage
		onEvent(StreamEvent{Kind: EventUsage, Usage: &uCopy})
		onEvent(StreamEvent{Kind: EventDone, StopReason: stopReason, Usage: &uCopy})
	}
	return usage, stopReason, nil
}

func extractOpenAIErrorCodeStatus(rawCode any, errType string) (code string, status int) {
	switch v := rawCode.(type) {
	case string:
		code = strings.TrimSpace(v)
		if n, err := strconv.Atoi(code); err == nil && n >= 400 && n <= 599 {
			status = n
		}
	case float64:
		n := int(v)
		if n > 0 {
			code = strconv.Itoa(n)
			if n >= 400 && n <= 599 {
				status = n
			}
		}
	case int:
		if v > 0 {
			code = strconv.Itoa(v)
			if v >= 400 && v <= 599 {
				status = v
			}
		}
	}
	if code == "" {
		code = strings.TrimSpace(errType)
	}
	return code, status
}

func parseOpenAIError(provider string, status int, raw []byte, hdr http.Header, secrets ...string) *APIError {
	var env struct {
		Error struct {
			Message string `json:"message"`
			Type    string `json:"type"`
			Code    any    `json:"code"`
		} `json:"error"`
	}
	msg := string(raw)
	code := ""
	if json.Unmarshal(raw, &env) == nil && env.Error.Message != "" {
		msg = env.Error.Message
		var parsedStatus int
		code, parsedStatus = extractOpenAIErrorCodeStatus(env.Error.Code, env.Error.Type)
		if status == 0 && parsedStatus > 0 {
			status = parsedStatus
		}
	}
	return classifyProviderError(provider, status, code, msg, parseRetryAfter(hdr), secrets...)
}

// isOpenAIReasoningModel reports o-series and gpt-5 family models, which take
// max_completion_tokens instead of max_tokens.
func isOpenAIReasoningModel(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	if strings.HasPrefix(m, "gpt-5") {
		return true
	}
	if len(m) >= 2 && m[0] == 'o' && m[1] >= '1' && m[1] <= '9' {
		return true
	}
	return false
}

// isOpenAIGPT51Plus reports GPT-5.1+ models that accept reasoning.effort = "none".
func isOpenAIGPT51Plus(model string) bool {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(m, "/"); i >= 0 {
		m = m[i+1:]
	}
	return strings.HasPrefix(m, "gpt-5.")
}

func normalizeOpenAIStopReason(r string) string {
	switch r {
	case "tool_calls", "function_call":
		return "tool_use"
	case "length":
		return "max_tokens"
	default:
		return "end_turn"
	}
}
