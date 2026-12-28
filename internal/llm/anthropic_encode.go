package llm

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
)

func resolveAnthropicCacheTTL(reqTTL, cfgTTL string) string {
	ttl := strings.ToLower(strings.TrimSpace(reqTTL))
	if ttl == "" {
		ttl = strings.ToLower(strings.TrimSpace(cfgTTL))
	}
	if ttl == "1h" || ttl == "24h" {
		return "1h"
	}
	return "5m"
}

func resolveAnthropicMessageCacheTTL(reqMsgTTL, cfgMsgTTL, staticCacheTTL string) string {
	if strings.ToLower(strings.TrimSpace(staticCacheTTL)) != "1h" {
		return "5m"
	}
	ttl := strings.ToLower(strings.TrimSpace(reqMsgTTL))
	if ttl == "" {
		ttl = strings.ToLower(strings.TrimSpace(cfgMsgTTL))
	}
	if ttl == "1h" {
		return "1h"
	}
	return "5m"
}

func anthropicCacheControl(ttl string) map[string]string {
	if ttl == "1h" {
		return map[string]string{"type": "ephemeral", "ttl": "1h"}
	}
	return map[string]string{"type": "ephemeral"}
}

func mergeHeaderCSV(h http.Header, key, token string) {
	cur := strings.TrimSpace(h.Get(key))
	if cur == "" {
		h.Set(key, token)
		return
	}
	for _, part := range strings.Split(cur, ",") {
		if strings.EqualFold(strings.TrimSpace(part), token) {
			return
		}
	}
	h.Set(key, cur+","+token)
}

func encodeAnthropicSystemWithTTL(sections []SystemSection, cacheTTL string) []map[string]any {
	var out []map[string]any
	for _, s := range sections {
		if strings.TrimSpace(s.Text) == "" {
			continue
		}
		blk := map[string]any{
			"type": "text",
			"text": s.Text,
		}
		if s.CachePoint {
			blk["cache_control"] = anthropicCacheControl(cacheTTL)
		}
		out = append(out, blk)
	}
	return out
}

func encodeAnthropicToolsWithTTL(tools []ToolSpec, cacheTTL string) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for i, t := range tools {
		schema := t.InputSchema
		if len(bytes.TrimSpace(schema)) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		entry := map[string]any{
			"name":         t.Name,
			"description":  t.Description,
			"input_schema": json.RawMessage(schema),
		}
		if i == len(tools)-1 {
			entry["cache_control"] = anthropicCacheControl(cacheTTL)
		}
		out = append(out, entry)
	}
	return out
}

func encodeAnthropicMessages(msgs []Message) []map[string]any {
	return encodeAnthropicMessagesWithTTL(msgs, "5m")
}

func encodeAnthropicMessagesWithTTL(msgs []Message, cacheTTL string) []map[string]any {
	var out []map[string]any
	appendRole := func(role string, blocks []map[string]any) {
		if len(blocks) == 0 {
			return
		}
		// Anthropic requires strictly alternating user/assistant turns; merge adjacent same-role blocks.
		// Never keep duplicate cache_control markers inside a single merged physical turn.
		if n := len(out); n > 0 && out[n-1]["role"] == role {
			prev := out[n-1]["content"].([]map[string]any)
			incomingHasCache := false
			for _, b := range blocks {
				if _, ok := b["cache_control"]; ok {
					incomingHasCache = true
					break
				}
			}
			if incomingHasCache {
				for _, b := range prev {
					delete(b, "cache_control")
				}
			}
			out[n-1]["content"] = append(prev, blocks...)
			return
		}
		out = append(out, map[string]any{
			"role":    role,
			"content": blocks,
		})
	}
	for _, m := range msgs {
		var role string
		switch m.Role {
		case RoleAssistant:
			role = "assistant"
		case RoleUser, RoleTool:
			role = "user"
		default:
			continue
		}
		var blocks []map[string]any
		for _, p := range m.Parts {
			var blk map[string]any
			switch p.Type {
			case "text":
				if p.Text == "" {
					continue
				}
				blk = map[string]any{"type": "text", "text": p.Text}
			case "image":
				if p.Data == "" {
					continue
				}
				mime := p.MimeType
				if mime == "" {
					mime = "image/png"
				}
				blk = map[string]any{
					"type": "image",
					"source": map[string]any{
						"type":       "base64",
						"media_type": mime,
						"data":       p.Data,
					},
				}
			case "thinking":
				if p.Signature == "" {
					continue
				}
				blk = map[string]any{
					"type":      "thinking",
					"thinking":  p.Text,
					"signature": p.Signature,
				}
			case "redacted_thinking":
				if p.Data == "" {
					continue
				}
				blk = map[string]any{"type": "redacted_thinking", "data": p.Data}
			case "tool_use":
				in := p.Input
				if len(bytes.TrimSpace(in)) == 0 {
					in = json.RawMessage(`{}`)
				}
				blk = map[string]any{
					"type":  "tool_use",
					"id":    p.ToolCallID,
					"name":  p.ToolName,
					"input": json.RawMessage(in),
				}
			case "tool_result":
				var content any = p.Text
				if len(p.Images) > 0 {
					cblocks := make([]map[string]any, 0, 1+len(p.Images))
					if p.Text != "" {
						cblocks = append(cblocks, map[string]any{"type": "text", "text": p.Text})
					}
					for _, img := range p.Images {
						if img.Data == "" {
							continue
						}
						mime := img.MimeType
						if mime == "" {
							mime = "image/png"
						}
						cblocks = append(cblocks, map[string]any{
							"type": "image",
							"source": map[string]any{
								"type":       "base64",
								"media_type": mime,
								"data":       img.Data,
							},
						})
					}
					if len(cblocks) > 0 {
						content = cblocks
					}
				}
				blk = map[string]any{
					"type":        "tool_result",
					"tool_use_id": p.ToolCallID,
					"content":     content,
				}
				if p.IsError {
					blk["is_error"] = true
				}
			}
			if blk != nil {
				if p.CachePoint && isAnthropicCacheablePart(p) {
					blk["cache_control"] = anthropicCacheControl(cacheTTL)
				}
				blocks = append(blocks, blk)
			}
		}
		appendRole(role, blocks)
	}
	return out
}

func isAnthropicAdaptiveModel(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(lower, "/"); i >= 0 {
		lower = lower[i+1:]
	}
	return strings.HasPrefix(lower, "claude-opus-4-6") || strings.HasPrefix(lower, "claude-sonnet-4-6")
}

func isAnthropicMaxEffortModel(model string) bool {
	lower := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndex(lower, "/"); i >= 0 {
		lower = lower[i+1:]
	}
	return strings.HasPrefix(lower, "claude-opus-4-6")
}

// anthropicHistorySupportsThinking returns false when continuing an active tool-use
// loop whose assistant turn(s) lack a valid Anthropic thinking / redacted_thinking
// leading block (e.g. after cross-provider failover from OpenAI/Gemini or after
// enabling thinking mid-loop). Anthropic rejects such requests with HTTP 400.
func anthropicHistorySupportsThinking(msgs []Message) bool {
	sawToolTail := false
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		switch m.Role {
		case RoleTool:
			sawToolTail = true
		case RoleUser:
			// A pure user message with no tool results after it starts a brand-new
			// turn; Anthropic permits enabling thinking on new turns regardless of
			// prior turns' thinking blocks.
			if !sawToolTail {
				return true
			}
		case RoleAssistant:
			if !sawToolTail {
				return true
			}
			hasToolUse := false
			firstBlockIsThinking := false
			sawFirstBlock := false
			for _, p := range m.Parts {
				switch p.Type {
				case "thinking":
					if p.Signature == "" {
						continue
					}
					if !sawFirstBlock {
						sawFirstBlock = true
						firstBlockIsThinking = true
					}
				case "redacted_thinking":
					if p.Data == "" {
						continue
					}
					if !sawFirstBlock {
						sawFirstBlock = true
						firstBlockIsThinking = true
					}
				case "text":
					if p.Text == "" {
						continue
					}
					if !sawFirstBlock {
						sawFirstBlock = true
					}
				case "image":
					if p.Data == "" {
						continue
					}
					if !sawFirstBlock {
						sawFirstBlock = true
					}
				case "tool_use":
					hasToolUse = true
					if !sawFirstBlock {
						sawFirstBlock = true
					}
				}
			}
			if hasToolUse && !firstBlockIsThinking {
				return false
			}
			// Continue scanning backwards only while still inside the current tool loop.
			sawToolTail = false
			if i > 0 && msgs[i-1].Role == RoleTool {
				sawToolTail = true
			} else {
				return true
			}
		}
	}
	return true
}

func anthropicThinkingBudget(effort string, maxOut int, supported bool) int {
	if !supported || effort == "" {
		return 0
	}
	var want int
	switch strings.ToLower(effort) {
	case "low":
		want = 2048
	case "medium":
		want = 4096
	case "high":
		want = 8192
	case "max":
		want = 16384
	default:
		return 0
	}
	if maxOut <= 1024 {
		return 0
	}
	if want >= maxOut {
		want = maxOut - 1024
	}
	if want < 1024 {
		return 0
	}
	return want
}

func normalizeAnthropicStopReason(r string) string {
	switch r {
	case "tool_use":
		return "tool_use"
	case "max_tokens":
		return "max_tokens"
	case "end_turn", "stop_sequence":
		return "end_turn"
	default:
		return fmt.Sprintf("%s", r)
	}
}
