package llm

import (
	"context"
	"crypto/x509"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/config"
)

func TestAnthropicTieredCacheTTLAndEmptyBlockSafety(t *testing.T) {
	var gotBody map[string]any
	prov, err := NewAnthropicProvider("anthropic", config.LLMProviderConfig{
		Kind:              "anthropic",
		BaseURL:           "https://mock-anthropic.local",
		AllowInsecureHTTP: true,
	}, "sk-test", "")
	if err != nil {
		t.Fatal(err)
	}
	prov.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			body := strings.Join([]string{
				`event: message_start`,
				`data: {"type":"message_start","message":{"usage":{"input_tokens":100,"cache_creation_input_tokens":400,"cache_read_input_tokens":5000}}}`,
				``,
				`event: content_block_start`,
				`data: {"type":"content_block_start","index":0,"content_block":{"type":"text","text":""}}`,
				``,
				`event: content_block_delta`,
				`data: {"type":"content_block_delta","index":0,"delta":{"type":"text_delta","text":"ok"}}`,
				``,
				`event: content_block_stop`,
				`data: {"type":"content_block_stop","index":0}`,
				``,
				`event: message_delta`,
				`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":10}}`,
				``,
				`event: message_stop`,
				`data: {"type":"message_stop"}`,
				``,
				``,
			}, "\n")
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
	}

	usage, stop, err := prov.Stream(context.Background(), StreamRequest{
		Model:    "claude-sonnet-4-5",
		CacheTTL: "1h",
		Tools:    []ToolSpec{{Name: "Read", Description: "read"}},
		SystemSections: []SystemSection{
			{Text: "core", CachePoint: false},
			{Text: "workspace", CachePoint: true},
			{Text: "mode", CachePoint: false},
		},
		Messages: []Message{
			{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "first"}}},
			{Role: RoleAssistant, Parts: []ContentPart{{Type: "tool_use", ToolCallID: "c1", ToolName: "Read"}}},
			// Empty tool_result must NOT receive cache_control; earlier non-empty text should instead.
			{Role: RoleTool, Parts: []ContentPart{{Type: "tool_result", ToolCallID: "c1", Text: "   "}}},
			{Role: RoleUser, Parts: []ContentPart{
				{Type: "text", Text: "second"},
				{Type: "text", Text: "   \n\t  "},
			}},
		},
	}, nil)
	if err != nil || stop != "end_turn" {
		t.Fatalf("Stream failed: stop=%q err=%v", stop, err)
	}

	// Tools and static system prefix must use 1h TTL.
	toolsArr := gotBody["tools"].([]any)
	toolCC := toolsArr[0].(map[string]any)["cache_control"].(map[string]any)
	if toolCC["ttl"] != "1h" {
		t.Fatalf("tool cache_control = %+v, want ttl=1h", toolCC)
	}
	sysArr := gotBody["system"].([]any)
	sysCC := sysArr[1].(map[string]any)["cache_control"].(map[string]any)
	if sysCC["ttl"] != "1h" {
		t.Fatalf("system[1] cache_control = %+v, want ttl=1h", sysCC)
	}

	// Rolling message breakpoints must use 5m TTL (no ttl field) and never attach to empty/whitespace parts.
	msgsArr := gotBody["messages"].([]any)
	msgCacheCount := 0
	for _, rawTurn := range msgsArr {
		turn := rawTurn.(map[string]any)
		for _, rawBlk := range turn["content"].([]any) {
			blk := rawBlk.(map[string]any)
			cc, hasCC := blk["cache_control"].(map[string]any)
			if !hasCC {
				continue
			}
			msgCacheCount++
			if _, hasTTL := cc["ttl"]; hasTTL {
				t.Fatalf("rolling message breakpoint should use 5m TTL (omit ttl), got %+v", cc)
			}
			if blk["type"] == "text" && strings.TrimSpace(blk["text"].(string)) == "" {
				t.Fatalf("cache_control attached to whitespace-only text block: %+v", blk)
			}
			if blk["type"] == "tool_result" && strings.TrimSpace(blk["content"].(string)) == "" {
				t.Fatalf("cache_control attached to empty tool_result block: %+v", blk)
			}
		}
	}
	if msgCacheCount != 2 {
		t.Fatalf("expected 2 rolling message cache breakpoints, got %d", msgCacheCount)
	}
	// Warm hit without cache_creation breakdown should attribute incremental write to 5m tier.
	if usage.CacheWrite5mTokens != 400 || usage.CacheWrite1hTokens != 0 {
		t.Fatalf("expected warm hit fallback write to 5m bucket, got %+v", usage)
	}
}

func TestOpenAIPromptCacheAzureAndRetentionAndReasoningHistory(t *testing.T) {
	// 1. Azure OpenAI + gpt-5.4 + 24h retention sends prompt_cache_key + prompt_cache_retention.
	var gotChat map[string]any
	azureChat, err := NewOpenAIChatProvider("azure", config.LLMProviderConfig{
		Kind:    "openai-chat",
		BaseURL: "https://my-resource.openai.azure.com/openai/deployments/gpt54",
	}, "sk-test", "")
	if err != nil {
		t.Fatal(err)
	}
	if !azureChat.Capabilities().SupportsAffinity {
		t.Fatal("expected Azure OpenAI endpoint to support prompt_cache_key affinity")
	}
	azureChat.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotChat)
			sse := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
		}),
	}
	_, _, err = azureChat.Stream(context.Background(), StreamRequest{
		Model:           "gpt-5.4",
		SessionAffinity: "sess-az",
		CacheTTL:        "24h",
		Messages:        []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if gotChat["prompt_cache_key"] != "sess-az" || gotChat["prompt_cache_retention"] != "24h" {
		t.Fatalf("unexpected Azure payload cache fields: key=%v retention=%v", gotChat["prompt_cache_key"], gotChat["prompt_cache_retention"])
	}

	// Older gpt-4o must NOT receive prompt_cache_retention: "24h".
	gotChat = nil
	_, _, err = azureChat.Stream(context.Background(), StreamRequest{
		Model:           "gpt-4o",
		SessionAffinity: "sess-az",
		CacheTTL:        "24h",
		Messages:        []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if gotChat["prompt_cache_retention"] != nil {
		t.Fatalf("gpt-4o should not send prompt_cache_retention, got %v", gotChat["prompt_cache_retention"])
	}

	// 2. OpenAI Responses API also sends prompt_cache_retention: "24h" on gpt-5.4.
	var gotResp map[string]any
	respProv, err := NewOpenAIResponsesProvider("openai", config.LLMProviderConfig{
		Kind:    "openai-responses",
		BaseURL: "https://api.openai.com/v1",
	}, "sk-test", "")
	if err != nil {
		t.Fatal(err)
	}
	respProv.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotResp)
			sse := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
		}),
	}
	_, _, err = respProv.Stream(context.Background(), StreamRequest{
		Model:           "gpt-5.4",
		SessionAffinity: "sess-resp",
		CacheTTL:        "1h",
		Messages:        []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if gotResp["prompt_cache_key"] != "sess-resp" || gotResp["prompt_cache_retention"] != "24h" {
		t.Fatalf("unexpected Responses cache fields: key=%v retention=%v", gotResp["prompt_cache_key"], gotResp["prompt_cache_retention"])
	}

	// 3. Kimi/OpenRouter DeepSeek: preserve reasoning_content across steering/turns; OpenRouter does NOT send DeepSeek thinking object.
	var gotOR map[string]any
	orProv, err := NewOpenAIChatProvider("openrouter", config.LLMProviderConfig{
		Kind:    "openai-chat",
		BaseURL: "https://openrouter.ai/api/v1",
	}, "sk-or", "")
	if err != nil {
		t.Fatal(err)
	}
	orProv.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotOR)
			sse := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
		}),
	}
	history := []Message{
		{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "turn 1"}}},
		{Role: RoleAssistant, Parts: []ContentPart{
			{Type: "thinking", Text: "first reasoning"},
			{Type: "tool_use", ToolCallID: "c1", ToolName: "Read", Input: json.RawMessage(`{}`)},
		}},
		{Role: RoleTool, Parts: []ContentPart{{Type: "tool_result", ToolCallID: "c1", Text: "data"}}},
		{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "steering turn 2"}}},
	}
	_, _, err = orProv.Stream(context.Background(), StreamRequest{
		Model:           "deepseek/deepseek-r1",
		ReasoningEffort: "high",
		Messages:        history,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if _, hasDeepSeekThinking := gotOR["thinking"]; hasDeepSeekThinking {
		t.Fatalf("OpenRouter must not receive DeepSeek proprietary thinking object: %+v", gotOR["thinking"])
	}
	if gotOR["reasoning_effort"] != "high" {
		t.Fatalf("OpenRouter should use reasoning_effort, got %v", gotOR["reasoning_effort"])
	}
	rawMsgs := gotOR["messages"].([]any)
	asst1 := rawMsgs[1].(map[string]any)
	if asst1["reasoning_content"] != "first reasoning" {
		t.Fatalf("expected historical reasoning_content preserved on deepseek/deepseek-r1 across steering, got %+v", asst1)
	}
	if !preserveReasoningHistory("https://api.moonshot.cn/v1", "kimi-k2.5") ||
		!preserveReasoningHistory("https://open.bigmodel.cn/api/paas/v4", "glm-5") ||
		!preserveReasoningHistory("https://dashscope.aliyuncs.com/compatible-mode/v1", "qwen3-coder") {
		t.Fatal("expected preserveReasoningHistory=true for Kimi/GLM/Qwen3")
	}
}

func TestTransportSemanticIdleTimeoutPingStallAndEOFRace(t *testing.T) {
	// 1. Keepalive comments/pings must NOT extend semantic SSE idle timeout.
	pr, pw := io.Pipe()
	go func() {
		defer pw.Close()
		for range 8 {
			_, err := pw.Write([]byte(": keep-alive\n\nevent: ping\ndata: {\"type\":\"ping\"}\n\n"))
			if err != nil {
				return
			}
			time.Sleep(15 * time.Millisecond)
		}
	}()
	body := newIdleTimeoutBody(pr, "anthropic", 50*time.Millisecond)
	defer body.Close()
	err := scanSSE(context.Background(), body, func(ev sseEvent) error {
		// Deliberately do NOT call touchStreamProgress on ping events.
		return nil
	})
	if !errors.Is(err, ErrStreamTruncated) {
		t.Fatalf("expected ping-only stream to abort with ErrStreamTruncated, got %v", err)
	}

	// 2. Clean (n > 0, io.EOF) delivered simultaneously with timer expiry must NOT be overwritten.
	eofBody := newIdleTimeoutBody(io.NopCloser(strings.NewReader("final-bytes")), "x", time.Hour).(*idleTimeoutBody)
	defer eofBody.Close()
	eofBody.fired.Store(true)
	buf := make([]byte, 32)
	n, rerr := eofBody.Read(buf)
	if string(buf[:n]) != "final-bytes" || (rerr != nil && !errors.Is(rerr, io.EOF)) {
		t.Fatalf("valid trailing bytes corrupted by fired timer: n=%d data=%q err=%v", n, string(buf[:n]), rerr)
	}

	// 3. effectiveStreamIdleTimeout scales with cfg.TimeoutSec and honors UpdateConfig.
	prov, err := NewAnthropicProvider("anthropic", config.LLMProviderConfig{
		Kind:       "anthropic",
		BaseURL:    "https://api.anthropic.com",
		TimeoutSec: 300,
	}, "sk-test", "")
	if err != nil {
		t.Fatal(err)
	}
	if got := prov.effectiveStreamIdleTimeout(); got != 300*time.Second {
		t.Fatalf("effectiveStreamIdleTimeout = %v, want 300s", got)
	}
	prov.UpdateConfig(config.LLMProviderConfig{TimeoutSec: 420})
	if got := prov.effectiveStreamIdleTimeout(); got != 420*time.Second {
		t.Fatalf("effectiveStreamIdleTimeout after UpdateConfig = %v, want 420s", got)
	}
}

func TestDoWithRetrySkipsPermanentErrorsAndParsesRateLimitHeaders(t *testing.T) {
	// Permanent TLS / ResponseHeaderTimeout / DNS NotFound errors must NOT retry 3x.
	cases := []struct {
		name string
		err  error
	}{
		{"tls", x509.UnknownAuthorityError{}},
		{"dns-notfound", &net.DNSError{Name: "bad.invalid", IsNotFound: true}},
		{"header-timeout", errors.New("net/http: timeout awaiting response headers")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var attempts atomic.Int32
			prov, err := NewOpenAIChatProvider("o", config.LLMProviderConfig{
				Kind:    "openai-chat",
				BaseURL: "https://api.openai.com/v1",
			}, "sk-test", "")
			if err != nil {
				t.Fatal(err)
			}
			prov.httpClient = &http.Client{
				Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
					attempts.Add(1)
					return nil, tc.err
				}),
			}
			_, err = prov.doWithRetry(context.Background(), func() (*http.Request, error) {
				return http.NewRequest(http.MethodPost, "https://api.openai.com/v1/chat/completions", nil)
			}, func(status int, raw []byte, hdr http.Header) *APIError {
				return parseOpenAIError("o", status, raw, hdr)
			})
			if err == nil {
				t.Fatal("expected error")
			}
			if attempts.Load() != 1 {
				t.Fatalf("%s retried %d times, want 1 attempt", tc.name, attempts.Load())
			}
		})
	}

	// parseRetryAfter takes the max across request and token reset headers and supports RFC3339.
	h := http.Header{}
	h.Set("x-ratelimit-reset-requests", "10ms")
	h.Set("x-ratelimit-reset-tokens", "15s")
	if d := parseRetryAfter(h); d != 15*time.Second {
		t.Fatalf("parseRetryAfter(req=10ms, tok=15s) = %v, want 15s", d)
	}
	future := time.Now().UTC().Add(12 * time.Second).Format(time.RFC3339)
	h2 := http.Header{}
	h2.Set("anthropic-ratelimit-tokens-reset", future)
	if d := parseRetryAfter(h2); d < 9*time.Second || d > 14*time.Second {
		t.Fatalf("parseRetryAfter(RFC3339 +12s) = %v, want ~12s", d)
	}

	// Oversized SSE line & cumulative multi-line data return non-retryable ErrStreamLineTooLarge.
	huge := "data: " + strings.Repeat("a", maxSSELineBytes+32) + "\n\n"
	err := scanSSE(context.Background(), strings.NewReader(huge), func(sseEvent) error { return nil })
	if !errors.Is(err, ErrStreamLineTooLarge) || errors.Is(err, ErrStreamTruncated) {
		t.Fatalf("expected non-retryable ErrStreamLineTooLarge, got %v", err)
	}
	var multi strings.Builder
	chunk := "data: " + strings.Repeat("b", 512*1024) + "\n"
	for range 9 {
		multi.WriteString(chunk)
	}
	multi.WriteString("\n")
	err = scanSSE(context.Background(), strings.NewReader(multi.String()), func(sseEvent) error { return nil })
	if !errors.Is(err, ErrStreamLineTooLarge) {
		t.Fatalf("expected multi-line data overflow to return ErrStreamLineTooLarge, got %v", err)
	}
}

func TestOpenRouterClaudeCacheControlAndDeepSeekCacheHitAndPromptCacheKey(t *testing.T) {
	// 1. isOpenRouterAnthropic detection.
	if !isOpenRouterAnthropic("https://openrouter.ai/api/v1", "anthropic/claude-sonnet-4-6") ||
		!isOpenRouterAnthropic("https://api.openrouter.ai/v1", "claude-3-5-sonnet") {
		t.Fatal("expected OpenRouter Anthropic/Claude models to match isOpenRouterAnthropic")
	}
	if isOpenRouterAnthropic("https://notopenrouter.ai/api/v1", "anthropic/claude-sonnet-4-6") ||
		isOpenRouterAnthropic("https://openrouter.ai/api/v1", "openai/gpt-5.4") {
		t.Fatal("unexpected match in isOpenRouterAnthropic")
	}

	// 2. OpenRouter + Claude encodes cache_control on marked system & user/tool blocks without anthropic-beta.
	var orBody map[string]any
	var orHeaders http.Header
	orProv, err := NewOpenAIChatProvider("openrouter", config.LLMProviderConfig{
		Kind:    "openai-chat",
		BaseURL: "https://openrouter.ai/api/v1",
	}, "sk-or", "")
	if err != nil {
		t.Fatal(err)
	}
	orProv.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			orHeaders = r.Header.Clone()
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &orBody)
			sse := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
		}),
	}
	_, _, err = orProv.Stream(context.Background(), StreamRequest{
		Model:           "anthropic/claude-sonnet-4-6",
		SessionAffinity: "sess-or",
		Tools:           []ToolSpec{{Name: "Read", Description: "read file"}},
		SystemSections: []SystemSection{
			{Text: "core rules"},
			{Text: "workspace map", CachePoint: true},
			{Text: "mode dynamic"},
		},
		Messages: []Message{
			{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "turn 1"}}},
			{Role: RoleAssistant, Parts: []ContentPart{{Type: "tool_use", ToolCallID: "c1", ToolName: "Read"}}},
			{Role: RoleTool, Parts: []ContentPart{{Type: "tool_result", ToolCallID: "c1", Text: "file1"}}},
			{Role: RoleAssistant, Parts: []ContentPart{{Type: "tool_use", ToolCallID: "c2", ToolName: "Read"}}},
			{Role: RoleTool, Parts: []ContentPart{{Type: "tool_result", ToolCallID: "c2", Text: "file2"}}},
		},
	}, nil)
	if err != nil {
		t.Fatalf("OpenRouter Claude stream failed: %v", err)
	}
	if orHeaders.Get("anthropic-beta") != "" {
		t.Fatalf("must not send anthropic-beta header to OpenRouter, got %q", orHeaders.Get("anthropic-beta"))
	}
	if orBody["prompt_cache_key"] != nil {
		t.Fatalf("OpenRouter should not send prompt_cache_key by default, got %v", orBody["prompt_cache_key"])
	}
	orMsgs := orBody["messages"].([]any)
	// System message content must be a block array with cache_control only on index 1.
	sysContent := orMsgs[0].(map[string]any)["content"].([]any)
	if len(sysContent) != 3 {
		t.Fatalf("expected 3 system blocks, got %+v", sysContent)
	}
	if _, hasCC := sysContent[0].(map[string]any)["cache_control"]; hasCC {
		t.Fatalf("unexpected cache_control on system[0]: %+v", sysContent[0])
	}
	if cc, _ := sysContent[1].(map[string]any)["cache_control"].(map[string]any); cc["type"] != "ephemeral" {
		t.Fatalf("expected ephemeral cache_control on system[1], got %+v", sysContent[1])
	}
	if _, hasCC := sysContent[2].(map[string]any)["cache_control"]; hasCC {
		t.Fatalf("unexpected cache_control on dynamic system[2]: %+v", sysContent[2])
	}
	// Unmarked user turn 1 remains a plain string; last two tool turns carry cache_control block arrays.
	if _, isStr := orMsgs[1].(map[string]any)["content"].(string); !isStr {
		t.Fatalf("expected unmarked user message content to remain plain string, got %T", orMsgs[1].(map[string]any)["content"])
	}
	for _, idx := range []int{3, 5} {
		blocks, ok := orMsgs[idx].(map[string]any)["content"].([]any)
		if !ok || len(blocks) != 1 {
			t.Fatalf("expected marked tool turn[%d] content block array, got %+v", idx, orMsgs[idx])
		}
		if cc, _ := blocks[0].(map[string]any)["cache_control"].(map[string]any); cc["type"] != "ephemeral" {
			t.Fatalf("expected ephemeral cache_control on tool turn[%d], got %+v", idx, blocks[0])
		}
	}

	// 3. DeepSeek prompt_cache_hit_tokens fallback (and precedence of prompt_tokens_details.cached_tokens > 0).
	dsProv, err := NewOpenAIChatProvider("deepseek", config.LLMProviderConfig{
		Kind:    "openai-chat",
		BaseURL: "https://api.deepseek.com/v1",
	}, "sk-ds", "")
	if err != nil {
		t.Fatal(err)
	}
	var dsSSE string
	dsProv.httpClient = &http.Client{
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(dsSSE))}, nil
		}),
	}
	dsSSE = "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1000,\"completion_tokens\":50,\"prompt_cache_hit_tokens\":750,\"prompt_cache_miss_tokens\":250}}\n\ndata: [DONE]\n\n"
	dsUsage, _, err := dsProv.Stream(context.Background(), StreamRequest{
		Model:    "deepseek-chat",
		Messages: []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if dsUsage.CacheReadTokens != 750 || dsUsage.InputTokens != 250 || dsUsage.OutputTokens != 50 {
		t.Fatalf("unexpected DeepSeek prompt_cache_hit_tokens usage: %+v", dsUsage)
	}
	dsSSE = "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}],\"usage\":{\"prompt_tokens\":1000,\"completion_tokens\":50,\"prompt_cache_hit_tokens\":750,\"prompt_tokens_details\":{\"cached_tokens\":600}}}\n\ndata: [DONE]\n\n"
	dsUsage2, _, err := dsProv.Stream(context.Background(), StreamRequest{
		Model:    "deepseek-chat",
		Messages: []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if dsUsage2.CacheReadTokens != 600 || dsUsage2.InputTokens != 400 {
		t.Fatalf("expected prompt_tokens_details.cached_tokens to take precedence over prompt_cache_hit_tokens, got %+v", dsUsage2)
	}

	// 4. PromptCacheKey opt-in on compatible gateway and opt-out on official OpenAI (both Chat and Responses).
	optIn, optOut := true, false
	var gwChatBody, oaChatBody, gwRespBody, oaRespBody map[string]any
	gwChat, err := NewOpenAIChatProvider("gw-chat", config.LLMProviderConfig{
		Kind:           "openai-chat",
		BaseURL:        "https://gateway.example.com/v1",
		PromptCacheKey: &optIn,
	}, "sk-gw", "")
	if err != nil {
		t.Fatal(err)
	}
	if !gwChat.Capabilities().SupportsAffinity {
		t.Fatal("expected PromptCacheKey=true to enable SupportsAffinity on compatible chat gateway")
	}
	gwChat.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gwChatBody)
			sse := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
		}),
	}
	_, _, err = gwChat.Stream(context.Background(), StreamRequest{
		Model:           "gpt-5.4",
		SessionAffinity: "sess-gw",
		CacheTTL:        "24h",
		Messages:        []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if gwChatBody["prompt_cache_key"] != "sess-gw" || gwChatBody["prompt_cache_retention"] != nil {
		t.Fatalf("expected prompt_cache_key without prompt_cache_retention when cfg.PromptCacheTTL is empty, got key=%v retention=%v", gwChatBody["prompt_cache_key"], gwChatBody["prompt_cache_retention"])
	}
	gwChat.UpdateConfig(config.LLMProviderConfig{PromptCacheKey: &optIn, PromptCacheTTL: "24h"})
	gwChatBody = nil
	_, _, err = gwChat.Stream(context.Background(), StreamRequest{
		Model:           "gpt-5.4",
		SessionAffinity: "sess-gw",
		CacheTTL:        "24h",
		Messages:        []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if gwChatBody["prompt_cache_key"] != "sess-gw" || gwChatBody["prompt_cache_retention"] != "24h" {
		t.Fatalf("expected prompt_cache_key + retention on opted-in gateway with explicit cfg.PromptCacheTTL, got key=%v retention=%v", gwChatBody["prompt_cache_key"], gwChatBody["prompt_cache_retention"])
	}

	oaChat, err := NewOpenAIChatProvider("oa-chat", config.LLMProviderConfig{
		Kind:           "openai-chat",
		BaseURL:        "https://api.openai.com/v1",
		PromptCacheKey: &optOut,
	}, "sk-oa", "")
	if err != nil {
		t.Fatal(err)
	}
	if oaChat.Capabilities().SupportsAffinity {
		t.Fatal("expected PromptCacheKey=false to disable SupportsAffinity on official OpenAI chat")
	}
	oaChat.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &oaChatBody)
			sse := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
		}),
	}
	_, _, err = oaChat.Stream(context.Background(), StreamRequest{
		Model:           "gpt-5.4",
		SessionAffinity: "sess-oa",
		CacheTTL:        "24h",
		Messages: []Message{
			{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "turn 1"}}},
			{Role: RoleAssistant, Parts: []ContentPart{
				{Type: "thinking", Text: "should not be sent to official OpenAI"},
				{Type: "tool_use", ToolCallID: "c1", ToolName: "Read", Input: json.RawMessage(`{}`)},
			}},
			{Role: RoleTool, Parts: []ContentPart{{Type: "tool_result", ToolCallID: "c1", Text: "ok"}}},
		},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if oaChatBody["prompt_cache_key"] != nil || oaChatBody["prompt_cache_retention"] != nil {
		t.Fatalf("expected PromptCacheKey=false to omit cache fields, got key=%v retention=%v", oaChatBody["prompt_cache_key"], oaChatBody["prompt_cache_retention"])
	}
	oaAsst := oaChatBody["messages"].([]any)[1].(map[string]any)
	if _, hasRC := oaAsst["reasoning_content"]; hasRC {
		t.Fatalf("official OpenAI endpoint must never receive reasoning_content: %+v", oaAsst)
	}

	// Responses provider opt-in / opt-out.
	gwResp, err := NewOpenAIResponsesProvider("gw-resp", config.LLMProviderConfig{
		Kind:           "openai-responses",
		BaseURL:        "https://gateway.example.com/v1",
		PromptCacheKey: &optIn,
	}, "sk-gw", "")
	if err != nil {
		t.Fatal(err)
	}
	if !gwResp.Capabilities().SupportsAffinity {
		t.Fatal("expected PromptCacheKey=true on compatible responses gateway")
	}
	gwResp.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gwRespBody)
			sse := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
		}),
	}
	_, _, err = gwResp.Stream(context.Background(), StreamRequest{
		Model:           "gpt-5.4",
		SessionAffinity: "sess-r-gw",
		CacheTTL:        "24h",
		Messages:        []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if gwRespBody["prompt_cache_key"] != "sess-r-gw" || gwRespBody["prompt_cache_retention"] != nil {
		t.Fatalf("expected Responses prompt_cache_key without retention when cfg.PromptCacheTTL is empty, got key=%v retention=%v", gwRespBody["prompt_cache_key"], gwRespBody["prompt_cache_retention"])
	}
	gwResp.UpdateConfig(config.LLMProviderConfig{PromptCacheKey: &optIn, PromptCacheTTL: "24h"})
	gwRespBody = nil
	_, _, err = gwResp.Stream(context.Background(), StreamRequest{
		Model:           "gpt-5.4",
		SessionAffinity: "sess-r-gw",
		CacheTTL:        "24h",
		Messages:        []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if gwRespBody["prompt_cache_key"] != "sess-r-gw" || gwRespBody["prompt_cache_retention"] != "24h" {
		t.Fatalf("expected Responses prompt_cache_key + retention on opted-in gateway with explicit cfg.PromptCacheTTL, got key=%v retention=%v", gwRespBody["prompt_cache_key"], gwRespBody["prompt_cache_retention"])
	}

	oaResp, err := NewOpenAIResponsesProvider("oa-resp", config.LLMProviderConfig{
		Kind:           "openai-responses",
		BaseURL:        "https://api.openai.com/v1",
		PromptCacheKey: &optOut,
	}, "sk-oa", "")
	if err != nil {
		t.Fatal(err)
	}
	if oaResp.Capabilities().SupportsAffinity {
		t.Fatal("expected PromptCacheKey=false to disable SupportsAffinity on official OpenAI responses")
	}
	oaResp.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &oaRespBody)
			sse := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
		}),
	}
	_, _, err = oaResp.Stream(context.Background(), StreamRequest{
		Model:           "gpt-5.4",
		SessionAffinity: "sess-r-oa",
		CacheTTL:        "24h",
		Messages:        []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if oaRespBody["prompt_cache_key"] != nil || oaRespBody["prompt_cache_retention"] != nil {
		t.Fatalf("expected Responses PromptCacheKey=false to omit cache fields, got key=%v retention=%v", oaRespBody["prompt_cache_key"], oaRespBody["prompt_cache_retention"])
	}

	// 5. Compatible non-OpenAI gateway keeps reasoning_content stable on historical tool_calls across turns.
	turn1History := []Message{
		{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "turn 1"}}},
		{Role: RoleAssistant, Parts: []ContentPart{
			{Type: "thinking", Text: "step 1 thought"},
			{Type: "tool_use", ToolCallID: "c1", ToolName: "Read", Input: json.RawMessage(`{}`)},
		}},
		{Role: RoleTool, Parts: []ContentPart{{Type: "tool_result", ToolCallID: "c1", Text: "data"}}},
	}
	turn2History := append(append([]Message(nil), turn1History...),
		Message{Role: RoleAssistant, Parts: []ContentPart{
			{Type: "thinking", Text: "final answer thought"},
			{Type: "text", Text: "done"},
		}},
		Message{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "turn 2"}}},
	)
	var turn1Msgs, turn2Msgs []any
	step := 0
	gwChat.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			var body map[string]any
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &body)
			if step == 0 {
				turn1Msgs = body["messages"].([]any)
			} else {
				turn2Msgs = body["messages"].([]any)
			}
			step++
			sse := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
		}),
	}
	if _, _, err := gwChat.Stream(context.Background(), StreamRequest{Model: "custom-reasoner", Messages: turn1History}, nil); err != nil {
		t.Fatal(err)
	}
	if _, _, err := gwChat.Stream(context.Background(), StreamRequest{Model: "custom-reasoner", Messages: turn2History}, nil); err != nil {
		t.Fatal(err)
	}
	b1, _ := json.Marshal(turn1Msgs[1])
	b2, _ := json.Marshal(turn2Msgs[1])
	if string(b1) != string(b2) || turn2Msgs[1].(map[string]any)["reasoning_content"] != "step 1 thought" {
		t.Fatalf("expected historical assistant tool_calls prefix to remain byte-identical across turns:\nturn1=%s\nturn2=%s", b1, b2)
	}
}

func TestAzureAndOpenRouterClaudeOmitReasoningContentAndProxyRetention(t *testing.T) {
	history := []Message{
		{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "turn 1"}}},
		{Role: RoleAssistant, Parts: []ContentPart{
			{Type: "thinking", Text: "internal thought"},
			{Type: "tool_use", ToolCallID: "c1", ToolName: "Read", Input: json.RawMessage(`{}`)},
		}},
		{Role: RoleTool, Parts: []ContentPart{{Type: "tool_result", ToolCallID: "c1", Text: "file data"}}},
	}

	// 1. Azure OpenAI and OpenRouter Claude must NOT emit raw unsigned reasoning_content.
	for _, tc := range []struct {
		name    string
		baseURL string
		model   string
	}{
		{
			name:    "azure-openai",
			baseURL: "https://my-resource.openai.azure.com/openai/deployments/gpt54",
			model:   "gpt-5.4",
		},
		{
			name:    "openrouter-claude",
			baseURL: "https://openrouter.ai/api/v1",
			model:   "anthropic/claude-sonnet-4.5",
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var gotBody map[string]any
			prov, err := NewOpenAIChatProvider(tc.name, config.LLMProviderConfig{
				Kind:    "openai-chat",
				BaseURL: tc.baseURL,
			}, "sk-test", "")
			if err != nil {
				t.Fatal(err)
			}
			prov.httpClient = &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					raw, _ := io.ReadAll(r.Body)
					_ = json.Unmarshal(raw, &gotBody)
					sse := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
					return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
				}),
			}
			if _, _, err := prov.Stream(context.Background(), StreamRequest{
				Model:    tc.model,
				Messages: history,
			}, nil); err != nil {
				t.Fatal(err)
			}
			msgs := gotBody["messages"].([]any)
			asst := msgs[1].(map[string]any)
			if _, hasRC := asst["reasoning_content"]; hasRC {
				t.Fatalf("%s must not emit reasoning_content on historical assistant tool_calls: %+v", tc.name, asst)
			}
		})
	}

	// 2. Third-party proxy with PromptCacheKey=true and empty cfg.PromptCacheTTL
	// sends prompt_cache_key without prompt_cache_retention; explicit cfg.PromptCacheTTL="24h"
	// sends prompt_cache_retention="24h" (both Chat and Responses).
	optIn := true
	proxyURL := "https://proxy.example.com/v1"

	var chatBody map[string]any
	proxyChat, err := NewOpenAIChatProvider("proxy-chat", config.LLMProviderConfig{
		Kind:           "openai-chat",
		BaseURL:        proxyURL,
		PromptCacheKey: &optIn,
	}, "sk-proxy", "")
	if err != nil {
		t.Fatal(err)
	}
	proxyChat.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &chatBody)
			sse := "data: {\"choices\":[{\"delta\":{\"content\":\"ok\"},\"finish_reason\":\"stop\"}]}\n\ndata: [DONE]\n\n"
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
		}),
	}
	if _, _, err := proxyChat.Stream(context.Background(), StreamRequest{
		Model:           "gpt-5.4",
		SessionAffinity: "sess-proxy",
		CacheTTL:        "1h",
		Messages:        []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if chatBody["prompt_cache_key"] != "sess-proxy" || chatBody["prompt_cache_retention"] != nil {
		t.Fatalf("proxy chat with empty cfg.PromptCacheTTL: key=%v retention=%v", chatBody["prompt_cache_key"], chatBody["prompt_cache_retention"])
	}
	proxyChat.UpdateConfig(config.LLMProviderConfig{PromptCacheKey: &optIn, PromptCacheTTL: "24h"})
	chatBody = nil
	if _, _, err := proxyChat.Stream(context.Background(), StreamRequest{
		Model:           "gpt-5.4",
		SessionAffinity: "sess-proxy",
		CacheTTL:        "1h",
		Messages:        []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if chatBody["prompt_cache_key"] != "sess-proxy" || chatBody["prompt_cache_retention"] != "24h" {
		t.Fatalf("proxy chat with explicit cfg.PromptCacheTTL=24h: key=%v retention=%v", chatBody["prompt_cache_key"], chatBody["prompt_cache_retention"])
	}

	var respBody map[string]any
	proxyResp, err := NewOpenAIResponsesProvider("proxy-resp", config.LLMProviderConfig{
		Kind:           "openai-responses",
		BaseURL:        proxyURL,
		PromptCacheKey: &optIn,
	}, "sk-proxy", "")
	if err != nil {
		t.Fatal(err)
	}
	proxyResp.httpClient = &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &respBody)
			sse := "data: {\"type\":\"response.output_text.delta\",\"delta\":\"ok\"}\n\ndata: {\"type\":\"response.completed\",\"response\":{\"status\":\"completed\"}}\n\n"
			return &http.Response{StatusCode: 200, Header: http.Header{"Content-Type": []string{"text/event-stream"}}, Body: io.NopCloser(strings.NewReader(sse))}, nil
		}),
	}
	if _, _, err := proxyResp.Stream(context.Background(), StreamRequest{
		Model:           "gpt-5.4",
		SessionAffinity: "sess-proxy-r",
		CacheTTL:        "1h",
		Messages:        []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if respBody["prompt_cache_key"] != "sess-proxy-r" || respBody["prompt_cache_retention"] != nil {
		t.Fatalf("proxy responses with empty cfg.PromptCacheTTL: key=%v retention=%v", respBody["prompt_cache_key"], respBody["prompt_cache_retention"])
	}
	proxyResp.UpdateConfig(config.LLMProviderConfig{PromptCacheKey: &optIn, PromptCacheTTL: "24h"})
	respBody = nil
	if _, _, err := proxyResp.Stream(context.Background(), StreamRequest{
		Model:           "gpt-5.4",
		SessionAffinity: "sess-proxy-r",
		CacheTTL:        "1h",
		Messages:        []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, nil); err != nil {
		t.Fatal(err)
	}
	if respBody["prompt_cache_key"] != "sess-proxy-r" || respBody["prompt_cache_retention"] != "24h" {
		t.Fatalf("proxy responses with explicit cfg.PromptCacheTTL=24h: key=%v retention=%v", respBody["prompt_cache_key"], respBody["prompt_cache_retention"])
	}
}
