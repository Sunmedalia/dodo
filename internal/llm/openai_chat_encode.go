package llm

import (
	"bytes"
	"encoding/json"
	"strings"
)

type openAIChatEncodeOptions struct {
	includeAllReasoning          bool
	allowReasoningContent        bool
	keepHistoricalToolReasoning  bool
	enableOpenRouterCacheControl bool
}

func encodeOpenAIChatMessages(sections []SystemSection, msgs []Message) []map[string]any {
	return encodeOpenAIChatMessagesForProvider(sections, msgs, false)
}

func encodeOpenAIChatMessagesForProvider(sections []SystemSection, msgs []Message, includeAllReasoning bool) []map[string]any {
	return encodeOpenAIChatMessagesWithOptions(sections, msgs, openAIChatEncodeOptions{
		includeAllReasoning:         includeAllReasoning,
		allowReasoningContent:       true,
		keepHistoricalToolReasoning: includeAllReasoning,
	})
}

func encodeOpenAIChatMessagesWithOptions(sections []SystemSection, msgs []Message, opts openAIChatEncodeOptions) []map[string]any {
	var out []map[string]any
	var nonEmptySys []SystemSection
	hasSysCachePoint := false
	for _, s := range sections {
		if strings.TrimSpace(s.Text) == "" {
			continue
		}
		nonEmptySys = append(nonEmptySys, s)
		if s.CachePoint {
			hasSysCachePoint = true
		}
	}
	if len(nonEmptySys) > 0 {
		if opts.enableOpenRouterCacheControl && hasSysCachePoint {
			sysBlocks := make([]map[string]any, 0, len(nonEmptySys))
			for _, s := range nonEmptySys {
				blk := map[string]any{
					"type": "text",
					"text": s.Text,
				}
				if s.CachePoint {
					blk["cache_control"] = map[string]string{"type": "ephemeral"}
				}
				sysBlocks = append(sysBlocks, blk)
			}
			out = append(out, map[string]any{
				"role":    "system",
				"content": sysBlocks,
			})
		} else {
			sysParts := make([]string, 0, len(nonEmptySys))
			for _, s := range nonEmptySys {
				sysParts = append(sysParts, s.Text)
			}
			out = append(out, map[string]any{
				"role":    "system",
				"content": strings.Join(sysParts, "\n\n"),
			})
		}
	}
	// Find the last user message so reasoning_content is replayed for assistant
	// tool_calls within the active turn when keepHistoricalToolReasoning is false.
	lastUserIdx := -1
	for i := len(msgs) - 1; i >= 0; i-- {
		if msgs[i].Role == RoleUser {
			lastUserIdx = i
			break
		}
	}
	for idx, m := range msgs {
		switch m.Role {
		case RoleUser:
			hasImages := false
			hasCachePoint := false
			for _, p := range m.Parts {
				if p.Type == "image" && p.Data != "" {
					hasImages = true
				}
				if opts.enableOpenRouterCacheControl && p.CachePoint && isAnthropicCacheablePart(p) {
					hasCachePoint = true
				}
			}
			if hasImages || hasCachePoint {
				var content []map[string]any
				for _, p := range m.Parts {
					switch p.Type {
					case "text":
						if p.Text == "" {
							continue
						}
						blk := map[string]any{"type": "text", "text": p.Text}
						if opts.enableOpenRouterCacheControl && p.CachePoint && isAnthropicCacheablePart(p) {
							blk["cache_control"] = map[string]string{"type": "ephemeral"}
						}
						content = append(content, blk)
					case "image":
						if p.Data == "" {
							continue
						}
						mime := p.MimeType
						if mime == "" {
							mime = "image/png"
						}
						blk := map[string]any{
							"type": "image_url",
							"image_url": map[string]any{
								"url": "data:" + mime + ";base64," + p.Data,
							},
						}
						if opts.enableOpenRouterCacheControl && p.CachePoint {
							blk["cache_control"] = map[string]string{"type": "ephemeral"}
						}
						content = append(content, blk)
					}
				}
				if len(content) > 0 {
					out = append(out, map[string]any{"role": "user", "content": content})
				}
				continue
			}
			var sb strings.Builder
			for _, p := range m.Parts {
				if p.Type == "text" && p.Text != "" {
					if sb.Len() > 0 {
						sb.WriteString("\n")
					}
					sb.WriteString(p.Text)
				}
			}
			if sb.Len() > 0 {
				out = append(out, map[string]any{"role": "user", "content": sb.String()})
			}
		case RoleAssistant:
			var textBuf strings.Builder
			var thinkBuf strings.Builder
			var toolCalls []map[string]any
			for _, p := range m.Parts {
				switch p.Type {
				case "text":
					textBuf.WriteString(p.Text)
				case "thinking":
					if p.Text != "" {
						if thinkBuf.Len() > 0 {
							thinkBuf.WriteString("\n")
						}
						thinkBuf.WriteString(p.Text)
					}
				case "tool_use":
					args := strings.TrimSpace(string(p.Input))
					if args == "" {
						args = "{}"
					}
					toolCalls = append(toolCalls, map[string]any{
						"id":   p.ToolCallID,
						"type": "function",
						"function": map[string]any{
							"name":      p.ToolName,
							"arguments": args,
						},
					})
				}
			}
			if textBuf.Len() == 0 && len(toolCalls) == 0 {
				continue
			}
			entry := map[string]any{"role": "assistant"}
			if textBuf.Len() > 0 {
				entry["content"] = textBuf.String()
			} else {
				entry["content"] = nil
			}
			if len(toolCalls) > 0 {
				entry["tool_calls"] = toolCalls
			}
			// Official OpenAI endpoints never accept reasoning_content. DeepSeek/Kimi/GLM/
			// Qwen3/MiniMax require it on all historical assistant messages, while other
			// compatible endpoints keep it stable on historical assistant tool_calls
			// messages across turns so KV cache prefixes never mutate retroactively.
			if thinkBuf.Len() > 0 && opts.allowReasoningContent &&
				(opts.includeAllReasoning || (len(toolCalls) > 0 && (opts.keepHistoricalToolReasoning || idx > lastUserIdx))) {
				entry["reasoning_content"] = thinkBuf.String()
			}
			out = append(out, entry)
		case RoleTool:
			var attached []ContentPart
			for _, p := range m.Parts {
				if p.Type != "tool_result" {
					continue
				}
				var content any = p.Text
				if opts.enableOpenRouterCacheControl && p.CachePoint && isAnthropicCacheablePart(p) {
					content = []map[string]any{{
						"type":          "text",
						"text":          p.Text,
						"cache_control": map[string]string{"type": "ephemeral"},
					}}
				}
				out = append(out, map[string]any{
					"role":         "tool",
					"tool_call_id": p.ToolCallID,
					"content":      content,
				})
				for _, img := range p.Images {
					if img.Data != "" {
						attached = append(attached, img)
					}
				}
			}
			if len(attached) > 0 {
				content := make([]map[string]any, 0, 1+len(attached))
				content = append(content, map[string]any{
					"type": "text",
					"text": "[Image attachment(s) returned by the preceding tool call]",
				})
				for _, img := range attached {
					mime := img.MimeType
					if mime == "" {
						mime = "image/png"
					}
					content = append(content, map[string]any{
						"type": "image_url",
						"image_url": map[string]any{
							"url": "data:" + mime + ";base64," + img.Data,
						},
					})
				}
				out = append(out, map[string]any{
					"role":    "user",
					"content": content,
				})
			}
		}
	}
	return out
}

func encodeOpenAIChatTools(tools []ToolSpec) []map[string]any {
	return encodeOpenAIChatToolsWithOptions(tools, false)
}

func encodeOpenAIChatToolsWithOptions(tools []ToolSpec, enableOpenRouterCacheControl bool) []map[string]any {
	out := make([]map[string]any, 0, len(tools))
	for i, t := range tools {
		schema := t.InputSchema
		if len(bytes.TrimSpace(schema)) == 0 {
			schema = json.RawMessage(`{"type":"object","properties":{}}`)
		}
		entry := map[string]any{
			"type": "function",
			"function": map[string]any{
				"name":        t.Name,
				"description": t.Description,
				"parameters":  json.RawMessage(schema),
			},
		}
		if enableOpenRouterCacheControl && i == len(tools)-1 {
			entry["cache_control"] = map[string]string{"type": "ephemeral"}
		}
		out = append(out, entry)
	}
	return out
}
