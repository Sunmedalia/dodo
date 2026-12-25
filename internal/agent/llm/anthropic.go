package llm

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"sort"
	"strings"

	"dodo/internal/config"
)

const (
	anthropicAPIVersion        = "2023-06-01"
	anthropicExtendedCacheBeta = "extended-cache-ttl-2025-04-11"
)

type AnthropicProvider struct {
	*baseHTTPClient
}

func NewAnthropicProvider(id string, cfg config.LLMProviderConfig, apiKey, proxyURL string) (*AnthropicProvider, error) {
	base, err := newBaseHTTPClient(id, cfg, apiKey, proxyURL)
	if err != nil {
		return nil, err
	}
	return &AnthropicProvider{baseHTTPClient: base}, nil
}

func (p *AnthropicProvider) ID() string   { return p.id }
func (p *AnthropicProvider) Kind() string { return "anthropic" }

func (p *AnthropicProvider) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{
		SupportsPromptCache: true,
		SupportsThinking:    true,
		SupportsTools:       true,
		SupportsAffinity:    false,
	}
}

func (p *AnthropicProvider) Stream(ctx context.Context, req StreamRequest, onEvent func(StreamEvent)) (Usage, string, error) {
	if p.apiKey == "" && !p.hasCustomHeader("x-api-key", "authorization") {
		return Usage{}, "", &APIError{Provider: p.id, StatusCode: 401, Message: "missing Anthropic API key", Kind: ErrAuth}
	}
	cfg := p.cfgSnapshot()
	req = ApplyCachePolicy("anthropic", req)
	modelInfo := ResolveModelInfo(req.Model, cfg)

	maxOut := resolveMaxOutputTokens(req.MaxOutputTokens, modelInfo.MaxOutputTokens)

	payload := map[string]any{
		"model":      req.Model,
		"max_tokens": maxOut,
		"stream":     true,
	}

	// Tiered TTL: keep static prefix (tools + system) at extended 1h TTL when
	// enabled, while rolling message-tail breakpoints default to 5m TTL (1.25x
	// vs 2.0x write cost) or 1h when MessageCacheTTL="1h". Anthropic requires
	// non-increasing TTLs along tools->system->messages.
	cacheTTL := resolveAnthropicCacheTTL(req.CacheTTL, cfg.PromptCacheTTL)
	msgTTL := resolveAnthropicMessageCacheTTL(req.MessageCacheTTL, cfg.MessageCacheTTL, cacheTTL)
	if sys := encodeAnthropicSystemWithTTL(req.SystemSections, cacheTTL); len(sys) > 0 {
		payload["system"] = sys
	}
	payload["messages"] = encodeAnthropicMessagesWithTTL(req.Messages, msgTTL)
	if len(req.Tools) > 0 {
		payload["tools"] = encodeAnthropicToolsWithTTL(req.Tools, cacheTTL)
	}
	effort := strings.ToLower(strings.TrimSpace(req.ReasoningEffort))
	thinkingEnabled := false
	if effort != "" && effort != "off" && effort != "none" && modelInfo.SupportsThinking && anthropicHistorySupportsThinking(req.Messages) {
		if isAnthropicAdaptiveModel(req.Model) {
			effOut := effort
			if effOut == "max" && !isAnthropicMaxEffortModel(req.Model) {
				effOut = "high"
			}
			payload["thinking"] = map[string]any{"type": "adaptive"}
			payload["output_config"] = map[string]any{"effort": effOut}
			thinkingEnabled = true
		} else if budget := anthropicThinkingBudget(effort, maxOut, modelInfo.SupportsThinking); budget > 0 {
			payload["thinking"] = map[string]any{
				"type":          "enabled",
				"budget_tokens": budget,
			}
			thinkingEnabled = true
		}
	}
	if !thinkingEnabled && req.Temperature != nil {
		payload["temperature"] = *req.Temperature
	}

	endpoint := p.baseURL + "/v1/messages"
	if strings.HasSuffix(p.baseURL, "/v1") {
		endpoint = p.baseURL + "/messages"
	}

	type activeBlock struct {
		kind         string
		id           string
		name         string
		args         strings.Builder
		initialInput string
		thinking     strings.Builder
		signature    string
		data         string
	}
	blocks := map[int]*activeBlock{}
	var usage Usage
	stopReason := "end_turn"
	sawMessageStop := false

	// finishBlock emits the terminal event for a completed content block.
	finishBlock := func(ab *activeBlock) {
		if onEvent == nil {
			return
		}
		switch ab.kind {
		case "tool_use":
			rawArgs := ab.args.String()
			if strings.TrimSpace(rawArgs) == "" && ab.initialInput != "" {
				rawArgs = ab.initialInput
			}
			onEvent(toolCallDoneEvent(ab.id, ab.name, rawArgs, ""))
		case "thinking":
			if ab.thinking.Len() > 0 || ab.signature != "" {
				onEvent(StreamEvent{Kind: EventThinkingBlockDone, Block: &ContentPart{Type: "thinking", Text: ab.thinking.String(), Signature: ab.signature}})
			}
		case "redacted_thinking":
			if ab.data != "" {
				onEvent(StreamEvent{Kind: EventThinkingBlockDone, Block: &ContentPart{Type: "redacted_thinking", Data: ab.data}})
			}
		}
	}

	err := p.postJSONSSE(ctx, endpoint, payload, func(h http.Header) {
		if p.apiKey != "" {
			h.Set("x-api-key", p.apiKey)
		}
		h.Set("anthropic-version", anthropicAPIVersion)
		if cacheTTL == "1h" {
			mergeHeaderCSV(h, "anthropic-beta", anthropicExtendedCacheBeta)
		}
	}, func(status int, raw []byte, hdr http.Header) *APIError {
		var env struct {
			Error struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error"`
		}
		msg := string(raw)
		code := ""
		if json.Unmarshal(raw, &env) == nil && env.Error.Message != "" {
			code = env.Error.Type
			msg = env.Error.Message
		}
		return classifyProviderError(p.id, status, code, msg, parseRetryAfter(hdr), p.secrets()...)
	}, func(ev sseEvent, touch func()) error {
		if ev.Data == "" || ev.Data == "[DONE]" {
			return nil
		}
		var base struct {
			Type  string `json:"type"`
			Index int    `json:"index"`
			Error *struct {
				Type    string `json:"type"`
				Message string `json:"message"`
			} `json:"error,omitempty"`
		}
		if err := json.Unmarshal([]byte(ev.Data), &base); err != nil {
			return nil
		}
		switch base.Type {
		case "ping":
			// Keepalive ping carries no model progress; do not reset semantic idle timeout.
			return nil
		case "error":
			touch()
			if base.Error != nil {
				return classifyProviderError(p.id, 0, base.Error.Type, base.Error.Message, 0, p.secrets()...)
			}
		case "message_start":
			touch()
			var ms struct {
				Message struct {
					Usage struct {
						InputTokens              int `json:"input_tokens"`
						OutputTokens             int `json:"output_tokens"`
						CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
						CacheReadInputTokens     int `json:"cache_read_input_tokens"`
						CacheCreation            *struct {
							Ephemeral5mInputTokens int `json:"ephemeral_5m_input_tokens"`
							Ephemeral1hInputTokens int `json:"ephemeral_1h_input_tokens"`
						} `json:"cache_creation,omitempty"`
					} `json:"usage"`
				} `json:"message"`
			}
			if json.Unmarshal([]byte(ev.Data), &ms) == nil {
				u := ms.Message.Usage
				usage.InputTokens += u.InputTokens
				usage.OutputTokens += u.OutputTokens
				usage.CacheReadTokens += u.CacheReadInputTokens
				cw := u.CacheCreationInputTokens
				if u.CacheCreation != nil && (u.CacheCreation.Ephemeral5mInputTokens > 0 || u.CacheCreation.Ephemeral1hInputTokens > 0) {
					usage.CacheWrite5mTokens += u.CacheCreation.Ephemeral5mInputTokens
					usage.CacheWrite1hTokens += u.CacheCreation.Ephemeral1hInputTokens
					if cw <= 0 {
						cw = u.CacheCreation.Ephemeral5mInputTokens + u.CacheCreation.Ephemeral1hInputTokens
					}
				} else if cw > 0 && (msgTTL == "1h" || (cacheTTL == "1h" && u.CacheReadInputTokens == 0)) {
					usage.CacheWrite1hTokens += cw
				} else if cw > 0 {
					usage.CacheWrite5mTokens += cw
				}
				usage.CacheWriteTokens += cw
			}
		case "content_block_start":
			touch()
			var cbs struct {
				Index        int `json:"index"`
				ContentBlock struct {
					Type      string          `json:"type"`
					ID        string          `json:"id"`
					Name      string          `json:"name"`
					Text      string          `json:"text"`
					Input     json.RawMessage `json:"input"`
					Data      string          `json:"data"`
					Thinking  string          `json:"thinking"`
					Signature string          `json:"signature"`
				} `json:"content_block"`
			}
			if json.Unmarshal([]byte(ev.Data), &cbs) == nil {
				ab := &activeBlock{
					kind:      cbs.ContentBlock.Type,
					id:        cbs.ContentBlock.ID,
					name:      cbs.ContentBlock.Name,
					data:      cbs.ContentBlock.Data,
					signature: cbs.ContentBlock.Signature,
				}
				if ab.kind == "tool_use" {
					if rawIn := strings.TrimSpace(string(cbs.ContentBlock.Input)); rawIn != "" && rawIn != "{}" && rawIn != "null" {
						ab.initialInput = rawIn
					}
				}
				ab.thinking.WriteString(cbs.ContentBlock.Thinking)
				blocks[cbs.Index] = ab
				if ab.kind == "text" && cbs.ContentBlock.Text != "" && onEvent != nil {
					onEvent(StreamEvent{Kind: EventTextDelta, Text: cbs.ContentBlock.Text})
				}
				if ab.kind == "thinking" && onEvent != nil {
					onEvent(StreamEvent{Kind: EventThinkingStart})
					if cbs.ContentBlock.Thinking != "" {
						onEvent(StreamEvent{Kind: EventThinkingDelta, Text: cbs.ContentBlock.Thinking})
					}
				}
				if ab.kind == "tool_use" && onEvent != nil {
					onEvent(StreamEvent{
						Kind:       EventToolCallStart,
						ToolCallID: ab.id,
						ToolName:   ab.name,
					})
				}
			}
		case "content_block_delta":
			touch()
			var cbd struct {
				Index int `json:"index"`
				Delta struct {
					Type        string `json:"type"`
					Text        string `json:"text"`
					Thinking    string `json:"thinking"`
					Signature   string `json:"signature"`
					PartialJSON string `json:"partial_json"`
				} `json:"delta"`
			}
			if json.Unmarshal([]byte(ev.Data), &cbd) == nil {
				ab := blocks[cbd.Index]
				switch cbd.Delta.Type {
				case "text_delta":
					if onEvent != nil && cbd.Delta.Text != "" {
						onEvent(StreamEvent{Kind: EventTextDelta, Text: cbd.Delta.Text})
					}
				case "thinking_delta":
					if ab != nil {
						ab.thinking.WriteString(cbd.Delta.Thinking)
					}
					if onEvent != nil && cbd.Delta.Thinking != "" {
						onEvent(StreamEvent{Kind: EventThinkingDelta, Text: cbd.Delta.Thinking})
					}
				case "signature_delta":
					if ab != nil {
						ab.signature += cbd.Delta.Signature
					}
					// Legacy: harness versions that predate EventThinkingBlockDone
					// accumulate this. Prefer the per-block event.
					if onEvent != nil && cbd.Delta.Signature != "" {
						onEvent(StreamEvent{Kind: EventThinkingDelta, Signature: cbd.Delta.Signature})
					}
				case "input_json_delta":
					if ab != nil {
						ab.args.WriteString(cbd.Delta.PartialJSON)
						if onEvent != nil && cbd.Delta.PartialJSON != "" {
							onEvent(StreamEvent{
								Kind:       EventToolCallDelta,
								ToolCallID: ab.id,
								ToolName:   ab.name,
								ArgsDelta:  cbd.Delta.PartialJSON,
							})
						}
					}
				}
			}
		case "content_block_stop":
			touch()
			if ab := blocks[base.Index]; ab != nil {
				finishBlock(ab)
				delete(blocks, base.Index)
			}
		case "message_stop":
			touch()
			sawMessageStop = true
			// Flush blocks the server never closed (in index order) rather
			// than silently dropping a tool_use.
			idxs := make([]int, 0, len(blocks))
			for i := range blocks {
				idxs = append(idxs, i)
			}
			sort.Ints(idxs)
			for _, i := range idxs {
				finishBlock(blocks[i])
				delete(blocks, i)
			}
		case "message_delta":
			touch()
			var md struct {
				Delta struct {
					StopReason string `json:"stop_reason"`
				} `json:"delta"`
				Usage struct {
					InputTokens              int `json:"input_tokens"`
					OutputTokens             int `json:"output_tokens"`
					CacheCreationInputTokens int `json:"cache_creation_input_tokens"`
					CacheReadInputTokens     int `json:"cache_read_input_tokens"`
				} `json:"usage"`
			}
			if json.Unmarshal([]byte(ev.Data), &md) == nil {
				if md.Delta.StopReason != "" {
					stopReason = normalizeAnthropicStopReason(md.Delta.StopReason)
				}
				if md.Usage.InputTokens > usage.InputTokens {
					usage.InputTokens = md.Usage.InputTokens
				}
				if md.Usage.OutputTokens > usage.OutputTokens {
					usage.OutputTokens = md.Usage.OutputTokens
				}
				if md.Usage.CacheReadInputTokens > usage.CacheReadTokens {
					usage.CacheReadTokens = md.Usage.CacheReadInputTokens
				}
				if md.Usage.CacheCreationInputTokens > usage.CacheWriteTokens {
					delta := md.Usage.CacheCreationInputTokens - usage.CacheWriteTokens
					usage.CacheWriteTokens = md.Usage.CacheCreationInputTokens
					if msgTTL == "1h" || (cacheTTL == "1h" && usage.CacheReadTokens == 0) {
						usage.CacheWrite1hTokens += delta
					} else {
						usage.CacheWrite5mTokens += delta
					}
				}
			}
		}
		return nil
	})
	usage.EstimatedCostNano = EstimateCostNano(usage, modelInfo)
	if err != nil {
		return usage, stopReason, err
	}
	if !sawMessageStop {
		detail := "missing message_stop"
		if len(blocks) > 0 {
			detail += fmt.Sprintf(" (%d content block(s) left open)", len(blocks))
		}
		return usage, stopReason, newTruncatedError(p.id, detail)
	}
	if onEvent != nil {
		uCopy := usage
		onEvent(StreamEvent{Kind: EventUsage, Usage: &uCopy})
		onEvent(StreamEvent{Kind: EventDone, StopReason: stopReason, Usage: &uCopy})
	}
	return usage, stopReason, nil
}
