package llm

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"testing"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func sseResponse(body string) *http.Response {
	return &http.Response{
		StatusCode: http.StatusOK,
		Header:     http.Header{"Content-Type": []string{"text/event-stream"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestOpenAIChatStreamTextAndToolCall(t *testing.T) {
	p, err := NewOpenAIChatProvider("openai", ProviderConfig{
		Kind:              "openai-chat",
		BaseURL:           "https://api.example.test/v1",
		AllowInsecureHTTP: false,
	}, "test-key", "")
	if err != nil {
		t.Fatalf("NewOpenAIChatProvider: %v", err)
	}
	p.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v1/chat/completions" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		if got := r.Header.Get("Authorization"); got != "Bearer test-key" {
			t.Errorf("unexpected auth header: %q", got)
		}
		body := strings.Join([]string{
			`data: {"choices":[{"delta":{"content":"Checking "}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"id":"call_1","type":"function","function":{"name":"dodo_list","arguments":"{\"all\":"}}]}}]}`,
			`data: {"choices":[{"delta":{"tool_calls":[{"index":0,"function":{"arguments":"true}"}}]}}]}`,
			`data: {"choices":[{"delta":{},"finish_reason":"tool_calls"}],"usage":{"prompt_tokens":12,"completion_tokens":8}}`,
			`data: [DONE]`,
		}, "\n\n") + "\n\n"
		return sseResponse(body), nil
	})

	var text strings.Builder
	var toolCalls []StreamEvent
	usage, stop, err := p.Stream(context.Background(), StreamRequest{
		Model: "gpt-4o-mini",
		Messages: []Message{{
			Role:  RoleUser,
			Parts: []ContentPart{{Type: "text", Text: "list panes"}},
		}},
		Tools: []ToolSpec{{
			Name:        "dodo_list",
			Description: "List workspaces and panes",
			InputSchema: json.RawMessage(`{"type":"object","properties":{"all":{"type":"boolean"}}}`),
		}},
	}, func(ev StreamEvent) {
		switch ev.Kind {
		case EventTextDelta:
			text.WriteString(ev.Text)
		case EventToolCallDone:
			toolCalls = append(toolCalls, ev)
		}
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if stop != "tool_use" {
		t.Fatalf("stop=%q, want tool_use", stop)
	}
	if text.String() != "Checking " {
		t.Fatalf("text=%q", text.String())
	}
	if len(toolCalls) != 1 || toolCalls[0].ToolName != "dodo_list" || string(toolCalls[0].Args) != `{"all":true}` {
		t.Fatalf("unexpected tool calls: %+v", toolCalls)
	}
	if usage.InputTokens != 12 || usage.OutputTokens != 8 {
		t.Fatalf("unexpected usage: %+v", usage)
	}
}

func TestAnthropicStreamTextAndToolCall(t *testing.T) {
	p, err := NewAnthropicProvider("anthropic", ProviderConfig{
		Kind:    "anthropic",
		BaseURL: "https://api.anthropic.test",
	}, "sk-ant-test", "")
	if err != nil {
		t.Fatalf("NewAnthropicProvider: %v", err)
	}
	p.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if r.URL.Path != "/v1/messages" {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		body := strings.Join([]string{
			"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"usage\":{\"input_tokens\":10}}}",
			"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}",
			"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"Done!\"}}",
			"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}",
			"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"end_turn\"},\"usage\":{\"output_tokens\":4}}",
			"event: message_stop\ndata: {\"type\":\"message_stop\"}",
		}, "\n\n") + "\n\n"
		return sseResponse(body), nil
	})

	var got strings.Builder
	usage, stop, err := p.Stream(context.Background(), StreamRequest{
		Model: "claude-sonnet-4-20250514",
		Messages: []Message{{
			Role:  RoleUser,
			Parts: []ContentPart{{Type: "text", Text: "hi"}},
		}},
	}, func(ev StreamEvent) {
		if ev.Kind == EventTextDelta {
			got.WriteString(ev.Text)
		}
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if stop != "end_turn" || got.String() != "Done!" || usage.OutputTokens != 4 {
		t.Fatalf("got text=%q stop=%q usage=%+v", got.String(), stop, usage)
	}
}

func TestGeminiStreamTextAndToolCall(t *testing.T) {
	p, err := NewGeminiProvider("gemini", ProviderConfig{
		Kind:    "gemini",
		BaseURL: "https://generativelanguage.test/v1beta",
	}, "gem-key", "")
	if err != nil {
		t.Fatalf("NewGeminiProvider: %v", err)
	}
	p.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if !strings.Contains(r.URL.Path, ":streamGenerateContent") {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		return sseResponse("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"OK\"}]},\"finishReason\":\"STOP\"}],\"usageMetadata\":{\"promptTokenCount\":5,\"candidatesTokenCount\":2}}\n\n"), nil
	})

	var got strings.Builder
	_, stop, err := p.Stream(context.Background(), StreamRequest{
		Model: "gemini-2.5-flash",
		Messages: []Message{{
			Role:  RoleUser,
			Parts: []ContentPart{{Type: "text", Text: "hi"}},
		}},
	}, func(ev StreamEvent) {
		if ev.Kind == EventTextDelta {
			got.WriteString(ev.Text)
		}
	})
	if err != nil {
		t.Fatalf("Stream: %v", err)
	}
	if stop != "end_turn" || got.String() != "OK" {
		t.Fatalf("got text=%q stop=%q", got.String(), stop)
	}
}

func TestProviderKindValidation(t *testing.T) {
	if _, err := NewProvider("bad", ProviderConfig{Kind: "bogus", BaseURL: "https://example.com"}, "k", ""); err == nil {
		t.Fatal("expected error for unsupported provider kind")
	}
	if _, err := NewProvider("http-remote", ProviderConfig{Kind: "openai-chat", BaseURL: "http://api.example.com/v1"}, "k", ""); err == nil {
		t.Fatal("expected error for remote insecure HTTP without opt-in")
	}
}

func TestLLMClientBlocksRedirects(t *testing.T) {
	calls := 0
	p, err := NewOpenAIChatProvider("redir", ProviderConfig{Kind: "openai-chat", BaseURL: "https://api.example.com/v1"}, "sk-secret", "")
	if err != nil {
		t.Fatal(err)
	}
	p.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		calls++
		if calls > 1 {
			t.Fatalf("HTTP client followed redirect to %s with Authorization=%q", r.URL.String(), r.Header.Get("Authorization"))
		}
		return &http.Response{
			StatusCode: http.StatusFound,
			Header:     http.Header{"Location": []string{"http://evil.example.net/steal"}},
			Body:       io.NopCloser(strings.NewReader("redirect")),
		}, nil
	})
	_, _, err = p.Stream(context.Background(), StreamRequest{
		Model:    "gpt-4o-mini",
		Messages: []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, func(StreamEvent) {})
	if err == nil {
		t.Fatal("expected HTTP 302 error when server redirects")
	}
	if calls != 1 {
		t.Fatalf("expected exactly 1 HTTP call (no redirect followed), got %d", calls)
	}
}

func TestKeylessLocalLoopbackAllowedForAnthropicAndGemini(t *testing.T) {
	// 1. Keyless local Anthropic endpoint succeeds without x-api-key header.
	ap, err := NewAnthropicProvider("local-anth", ProviderConfig{
		Kind:    "anthropic",
		BaseURL: "http://127.0.0.1:8080",
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	ap.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if got := r.Header.Get("x-api-key"); got != "" {
			t.Errorf("expected no x-api-key header for keyless local request, got %q", got)
		}
		return sseResponse("event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}\n\nevent: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"text_delta\",\"text\":\"OK\"}}\n\nevent: message_stop\ndata: {\"type\":\"message_stop\"}\n\n"), nil
	})
	if _, _, err := ap.Stream(context.Background(), StreamRequest{
		Model:    "claude-local",
		Messages: []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, func(StreamEvent) {}); err != nil {
		t.Fatalf("local keyless Anthropic failed: %v", err)
	}

	// 2. Remote keyless Anthropic endpoint must still fail with ErrAuth.
	remoteAnth, err := NewAnthropicProvider("remote-anth", ProviderConfig{
		Kind:    "anthropic",
		BaseURL: "https://api.anthropic.com",
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := remoteAnth.Stream(context.Background(), StreamRequest{
		Model:    "claude-sonnet-4-5",
		Messages: []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, func(StreamEvent) {}); err == nil {
		t.Fatal("expected ErrAuth for keyless remote Anthropic endpoint")
	}

	// 3. Keyless local Gemini endpoint succeeds without x-goog-api-key header.
	gp, err := NewGeminiProvider("local-gem", ProviderConfig{
		Kind:    "gemini",
		BaseURL: "http://localhost:8081/v1beta",
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	gp.httpClient.Transport = roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if got := r.Header.Get("x-goog-api-key"); got != "" {
			t.Errorf("expected no x-goog-api-key header for keyless local request, got %q", got)
		}
		return sseResponse("data: {\"candidates\":[{\"content\":{\"parts\":[{\"text\":\"OK\"}]},\"finishReason\":\"STOP\"}]}\n\n"), nil
	})
	if _, _, err := gp.Stream(context.Background(), StreamRequest{
		Model:    "gemini-local",
		Messages: []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, func(StreamEvent) {}); err != nil {
		t.Fatalf("local keyless Gemini failed: %v", err)
	}

	// 4. Remote keyless Gemini endpoint must still fail with ErrAuth.
	remoteGem, err := NewGeminiProvider("remote-gem", ProviderConfig{
		Kind:    "gemini",
		BaseURL: "https://generativelanguage.googleapis.com/v1beta",
	}, "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := remoteGem.Stream(context.Background(), StreamRequest{
		Model:    "gemini-2.5-flash",
		Messages: []Message{{Role: RoleUser, Parts: []ContentPart{{Type: "text", Text: "hi"}}}},
	}, func(StreamEvent) {}); err == nil {
		t.Fatal("expected ErrAuth for keyless remote Gemini endpoint")
	}
}
