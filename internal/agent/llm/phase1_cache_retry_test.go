package llm

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
)

func TestAnthropicCachePolicyMergesAdjacentUserTurns(t *testing.T) {
	req := StreamRequest{
		SystemSections: []SystemSection{
			{Text: "core", CachePoint: false},
			{Text: "workspace", CachePoint: true},
			{Text: "mode", CachePoint: false},
		},
		Tools: []ToolSpec{{Name: "Read", Description: "read file"}},
		Messages: []Message{
			{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "first user turn"}}},
			{Role: RoleAssistant, Parts: []ContentPart{{Type: "tool_use", ToolCallID: "c1", ToolName: "Read"}}},
			{Role: RoleTool, Parts: []ContentPart{{Type: "tool_result", ToolCallID: "c1", Text: "file content"}}},
			{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "steering follow-up"}}},
		},
	}

	got := ApplyCachePolicy("anthropic", req)
	if !got.Messages[0].Parts[0].CachePoint {
		t.Fatal("expected first user turn to carry penultimate cache breakpoint")
	}
	if got.Messages[2].Parts[0].CachePoint {
		t.Fatal("RoleTool merged with trailing RoleUser must NOT consume a second breakpoint")
	}
	if !got.Messages[3].Parts[0].CachePoint {
		t.Fatal("expected trailing merged user turn's last part to carry final cache breakpoint")
	}

	encoded := encodeAnthropicMessagesWithTTL(got.Messages, "1h")
	if len(encoded) != 3 {
		t.Fatalf("expected 3 physical Anthropic turns (user, assistant, merged user), got %d", len(encoded))
	}
	countCache := func(turn map[string]any) int {
		n := 0
		for _, blk := range turn["content"].([]map[string]any) {
			if cc, ok := blk["cache_control"].(map[string]string); ok {
				if cc["ttl"] != "1h" {
					t.Fatalf("expected 1h ttl on cache_control, got %+v", cc)
				}
				n++
			}
		}
		return n
	}
	if c := countCache(encoded[0]); c != 1 {
		t.Fatalf("turn 0 cache breakpoints = %d, want 1", c)
	}
	if c := countCache(encoded[2]); c != 1 {
		t.Fatalf("merged turn 2 cache breakpoints = %d, want 1", c)
	}
}

func TestAnthropicCacheTTL5m1hAutoAndBilling(t *testing.T) {
	na := config.NativeAgentConfig{
		PromptCacheTTL:       "auto",
		PermissionTimeoutSec: 600,
	}
	if ttl := na.EffectivePromptCacheTTL(config.LLMProviderConfig{}); ttl != "1h" {
		t.Fatalf("auto TTL with 600s timeout = %q, want 1h", ttl)
	}
	na.PermissionTimeoutSec = 180
	if ttl := na.EffectivePromptCacheTTL(config.LLMProviderConfig{}); ttl != "5m" {
		t.Fatalf("auto TTL with 180s timeout = %q, want 5m", ttl)
	}
	if ttl := na.EffectivePromptCacheTTL(config.LLMProviderConfig{PromptCacheTTL: "1h"}); ttl != "1h" {
		t.Fatalf("provider override TTL = %q, want 1h", ttl)
	}

	var gotBeta string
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
			gotBeta = r.Header.Get("anthropic-beta")
			raw, _ := io.ReadAll(r.Body)
			_ = json.Unmarshal(raw, &gotBody)
			body := strings.Join([]string{
				`event: message_start`,
				`data: {"type":"message_start","message":{"usage":{"input_tokens":1000,"cache_creation_input_tokens":2000,"cache_read_input_tokens":1000,"cache_creation":{"ephemeral_5m_input_tokens":500,"ephemeral_1h_input_tokens":1500}}}}`,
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
				`data: {"type":"message_delta","delta":{"stop_reason":"end_turn"},"usage":{"output_tokens":100}}`,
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
		Model:          "claude-sonnet-4-5",
		CacheTTL:       "1h",
		SystemSections: []SystemSection{{Text: "static", CachePoint: true}},
		Messages:       []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, nil)
	if err != nil || stop != "end_turn" {
		t.Fatalf("Stream failed: stop=%q err=%v", stop, err)
	}
	if !strings.Contains(gotBeta, anthropicExtendedCacheBeta) {
		t.Fatalf("expected anthropic-beta %q, got %q", anthropicExtendedCacheBeta, gotBeta)
	}
	if usage.CacheWrite5mTokens != 500 || usage.CacheWrite1hTokens != 1500 || usage.CacheWriteTokens != 2000 {
		t.Fatalf("unexpected cache write breakdown: %+v", usage)
	}
	// claude-sonnet-4-5: input $3, output $15, cache_read $0.30, 5m $3.75, 1h $6.00
	// Expected nano-USD: 1000*3000 + 100*15000 + 1000*300 + 500*3750 + 1500*6000 = 15,675,000
	const wantNano = int64(15675000)
	if usage.EstimatedCostNano != wantNano {
		t.Fatalf("EstimatedCostNano = %d, want %d", usage.EstimatedCostNano, wantNano)
	}
}

func TestEstimatePartTokensIncludesOpaqueReasoningBlobs(t *testing.T) {
	blob := strings.Repeat("A", 3600)
	base := EstimateMessagesTokens(StreamRequest{
		Messages: []Message{{Role: RoleAssistant, Parts: []ContentPart{{Type: "thinking", Text: "short"}}}},
	})
	withOpaque := EstimateMessagesTokens(StreamRequest{
		Messages: []Message{{Role: RoleAssistant, Parts: []ContentPart{
			{Type: "thinking", Text: "short", Signature: blob},
			{Type: "redacted_thinking", Data: blob},
			{Type: "thinking", EncryptedContent: blob},
		}}},
	})
	if withOpaque-base < 2500 {
		t.Fatalf("expected opaque Signature/Data/EncryptedContent to contribute ~3000 tokens, delta=%d", withOpaque-base)
	}
}

func TestBuiltinCatalogPricingGPT51To54AndGemini3(t *testing.T) {
	models := []string{"gpt-5.1", "gpt-5.2", "gpt-5.3", "gpt-5.4", "gemini-3-pro", "gemini-3.1-pro", "gemini-3-flash"}
	for _, m := range models {
		info := ResolveModelInfo(m, config.LLMProviderConfig{})
		if !info.HasPricing() || info.InputPricePerMTok <= 0 || info.OutputPricePerMTok <= 0 || info.CacheReadPricePerMTok <= 0 {
			t.Fatalf("model %q missing pricing: %+v", m, info)
		}
	}
}

type stubFailoverProvider struct {
	id   string
	err  error
	text string
}

func (s *stubFailoverProvider) ID() string   { return s.id }
func (s *stubFailoverProvider) Kind() string { return "anthropic" }
func (s *stubFailoverProvider) Capabilities() ProviderCapabilities {
	return ProviderCapabilities{SupportsTools: true}
}
func (s *stubFailoverProvider) Stream(_ context.Context, _ StreamRequest, onEvent func(StreamEvent)) (Usage, string, error) {
	if s.err != nil {
		return Usage{}, "", s.err
	}
	if onEvent != nil {
		onEvent(StreamEvent{Kind: EventTextDelta, Text: s.text})
	}
	return Usage{InputTokens: 10, OutputTokens: 5}, "end_turn", nil
}

func TestParseRetryAfterAndFallbackProvider(t *testing.T) {
	h := http.Header{}
	h.Set("retry-after-ms", "1500")
	if d := parseRetryAfter(h); d != 1500*time.Millisecond {
		t.Fatalf("retry-after-ms = %v, want 1.5s", d)
	}
	h2 := http.Header{}
	h2.Set("Retry-After", "0")
	if d := parseRetryAfter(h2); d != 50*time.Millisecond {
		t.Fatalf("Retry-After: 0 = %v, want 50ms", d)
	}
	h3 := http.Header{}
	h3.Set("x-ratelimit-reset-requests", "2s")
	if d := parseRetryAfter(h3); d != 2*time.Second {
		t.Fatalf("x-ratelimit-reset-requests = %v, want 2s", d)
	}

	// Mid-stream status=0 api_error should be retryable.
	midErr := &APIError{Provider: "anthropic", StatusCode: 0, Code: "api_error", Message: "internal error"}
	if !midErr.Retryable() {
		t.Fatal("expected mid-stream api_error to be retryable")
	}

	// FallbackProvider should fail over on 529/rate-limit, but NOT on ErrContextOverflow.
	primary := &stubFailoverProvider{id: "p1", err: &APIError{Provider: "p1", StatusCode: 529, Kind: ErrRateLimit, PreStream: true}}
	backup := &stubFailoverProvider{id: "p2", text: "from-backup"}
	failedOver := false
	fb := NewFallbackProvider(primary, []FallbackCandidate{{Provider: backup, Model: "m2"}}, func(_, to, _ string, _ error) {
		failedOver = to == "p2"
	})
	var out strings.Builder
	_, stop, err := fb.Stream(context.Background(), StreamRequest{Model: "m1"}, func(ev StreamEvent) {
		if ev.Kind == EventTextDelta {
			out.WriteString(ev.Text)
		}
	})
	if err != nil || stop != "end_turn" || !failedOver || out.String() != "from-backup" {
		t.Fatalf("unexpected failover result: err=%v stop=%q failedOver=%v out=%q", err, stop, failedOver, out.String())
	}

	overflowPrimary := &stubFailoverProvider{id: "p1", err: &APIError{Provider: "p1", StatusCode: 400, Kind: ErrContextOverflow}}
	fb2 := NewFallbackProvider(overflowPrimary, []FallbackCandidate{{Provider: backup, Model: "m2"}}, nil)
	_, _, err = fb2.Stream(context.Background(), StreamRequest{Model: "m1"}, nil)
	if !errors.Is(err, ErrContextOverflow) {
		t.Fatalf("context overflow must not fail over, got err=%v", err)
	}
}
