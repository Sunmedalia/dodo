package llm

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"dodo/internal/agent/contract"
	"dodo/internal/config"
	"dodo/internal/textutil"
)

// Sentinel error categories used by the Harness to decide recovery strategies
// (such as automatic compaction on ErrContextOverflow or backoff on ErrRateLimit).
var (
	ErrContextOverflow = errors.New("llm: context window exceeded")
	ErrRateLimit       = errors.New("llm: rate limit exceeded")
	ErrAuth            = errors.New("llm: authentication failed")
	ErrEmptyResponse   = errors.New("llm: empty response stream")
	// ErrStreamTruncated marks a response stream that ended (EOF or idle
	// timeout) before the provider's terminal event. It is retryable: the
	// partial assistant output must be discarded and the request re-sent.
	ErrStreamTruncated = errors.New("llm: response stream truncated before completion")
	// ErrStreamLineTooLarge marks a single SSE line or event exceeding the
	// bounded parser limit. It is deterministic and NOT retryable.
	ErrStreamLineTooLarge = errors.New("llm: response stream event exceeded size limit")
)

// newTruncatedError builds a retryable APIError wrapping ErrStreamTruncated.
func newTruncatedError(provider, detail string) *APIError {
	return &APIError{Provider: provider, Message: "response stream truncated: " + detail, Kind: ErrStreamTruncated}
}

// APIError captures structured HTTP/provider failure details with secrets redacted.
type APIError struct {
	Provider   string
	StatusCode int
	Code       string
	Message    string
	RetryAfter time.Duration
	Kind       error // optional sentinel: ErrContextOverflow, ErrRateLimit, ErrAuth
	// PreStream is true when HTTP transport retries were already exhausted
	// before any response stream opened, preventing harness retry amplification.
	PreStream bool
}

func (e *APIError) Error() string {
	if e == nil {
		return ""
	}
	if e.StatusCode > 0 {
		return fmt.Sprintf("%s API error (HTTP %d): %s", e.Provider, e.StatusCode, e.Message)
	}
	return fmt.Sprintf("%s API error: %s", e.Provider, e.Message)
}

func (e *APIError) Unwrap() error { return e.Kind }

func (e *APIError) Retryable() bool {
	if e == nil {
		return false
	}
	if isQuotaExhaustedError(strings.ToLower(e.Message + " " + e.Code)) {
		return false
	}
	if errors.Is(e.Kind, ErrRateLimit) || errors.Is(e.Kind, ErrStreamTruncated) {
		return true
	}
	switch e.StatusCode {
	case 408, 429, 500, 502, 503, 504, 529:
		return true
	}
	if e.StatusCode == 0 {
		switch strings.ToLower(strings.TrimSpace(e.Code)) {
		case "api_error", "server_error", "internal_error", "internal", "service_unavailable", "unavailable", "overloaded_error", "rate_limit_error", "resource_exhausted":
			return true
		}
	}
	return false
}

// Role identifies a normalized conversation turn participant.
type Role string

const (
	RoleSystem    Role = "system"
	RoleUser      Role = "user"
	RoleAssistant Role = "assistant"
	RoleTool      Role = "tool"
)

// ContentPart is a provider-agnostic message block.
type ContentPart = contract.ContentPart

// Message is one normalized turn message in the conversation history.
type Message struct {
	Role  Role          `json:"role"`
	Parts []ContentPart `json:"parts"`
}

// SystemSection represents a discrete segment of the system prompt so providers
// supporting block-level prompt caching can pin stable prefixes independently.
type SystemSection struct {
	Text       string `json:"text"`
	CachePoint bool   `json:"cachePoint,omitempty"`
}

// ToolSpec describes one callable tool in JSON Schema format.
type ToolSpec struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// Usage tracks token consumption and estimated cost (in nano-USD = 1e-9 USD).
type Usage struct {
	InputTokens        int   `json:"inputTokens,omitempty"`
	OutputTokens       int   `json:"outputTokens,omitempty"`
	CacheReadTokens    int   `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens   int   `json:"cacheWriteTokens,omitempty"`
	CacheWrite5mTokens int   `json:"cacheWrite5mTokens,omitempty"`
	CacheWrite1hTokens int   `json:"cacheWrite1hTokens,omitempty"`
	ReasoningTokens    int   `json:"reasoningTokens,omitempty"`
	EstimatedCostNano  int64 `json:"estimatedCostNano,omitempty"`
}

// Add accumulates another Usage sample into u.
func (u *Usage) Add(other Usage) {
	u.InputTokens += other.InputTokens
	u.OutputTokens += other.OutputTokens
	u.CacheReadTokens += other.CacheReadTokens
	u.CacheWriteTokens += other.CacheWriteTokens
	u.CacheWrite5mTokens += other.CacheWrite5mTokens
	u.CacheWrite1hTokens += other.CacheWrite1hTokens
	u.ReasoningTokens += other.ReasoningTokens
	u.EstimatedCostNano += other.EstimatedCostNano
}

// TotalPromptTokens returns the effective prompt size including cached prefix tokens.
func (u Usage) TotalPromptTokens() int {
	return u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens
}

// CacheHitRatio returns the cache-read share of total prompt tokens in [0, 1].
func (u Usage) CacheHitRatio() float64 {
	total := u.TotalPromptTokens()
	if total <= 0 || u.CacheReadTokens <= 0 {
		return 0
	}
	return float64(u.CacheReadTokens) / float64(total)
}

// EstimatedCostUSD returns the estimated cost in US dollars.
func (u Usage) EstimatedCostUSD() float64 {
	return float64(u.EstimatedCostNano) / 1e9
}

// StreamEventKind identifies incremental model stream updates.
type StreamEventKind uint8

const (
	EventTextDelta StreamEventKind = iota
	EventThinkingDelta
	EventToolCallStart
	EventToolCallDelta
	EventToolCallDone
	EventUsage
	EventDone
	// EventThinkingBlockDone carries one complete reasoning block (Block) that
	// must be persisted verbatim, in order, into the assistant message:
	// Anthropic "thinking" (with its own Signature) or "redacted_thinking"
	// (with Data). Thinking deltas are still emitted for live display.
	EventThinkingBlockDone
	// EventThinkingStart signals that a reasoning/thinking segment has begun.
	EventThinkingStart
)

// StreamEvent carries one streaming update emitted by a Provider.
type StreamEvent struct {
	Kind       StreamEventKind
	Text       string
	Signature  string
	ToolCallID string
	ToolName   string
	ArgsDelta  string
	// Args is always a valid JSON object on EventToolCallDone. When the model
	// produced empty args it is {}; when it produced malformed/non-object JSON,
	// ArgsInvalid is set, ArgsError describes why, and Args is
	// {"_invalid_json":"<raw>"} so history stays serializable. The harness
	// should not execute such a call but return a tool error to the model.
	Args        json.RawMessage
	ArgsInvalid bool
	ArgsError   string
	StopReason  string // "end_turn" | "tool_use" | "max_tokens" | "cancelled"
	Usage       *Usage
	// Block is set on EventThinkingBlockDone.
	Block *ContentPart
}

const maxInvalidArgsEcho = 16 * 1024

func truncateUTF8Bytes(s string, maxBytes int) string {
	return textutil.SafeUTF8Prefix(s, maxBytes)
}

// finalizeToolArgs validates streamed tool-call arguments. Empty or null input
// becomes {}; anything that is not a JSON object is wrapped as {"_invalid_json": raw}.
func finalizeToolArgs(raw string) (args json.RawMessage, invalid bool, reason string) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" || trimmed == "null" {
		return json.RawMessage(`{}`), false, ""
	}
	if !json.Valid([]byte(trimmed)) {
		reason = "tool call arguments are not valid JSON"
	} else if trimmed[0] != '{' {
		reason = "tool call arguments must be a JSON object"
	} else {
		return json.RawMessage(trimmed), false, ""
	}
	echo := truncateUTF8Bytes(trimmed, maxInvalidArgsEcho)
	b, _ := json.Marshal(map[string]string{"_invalid_json": echo})
	return json.RawMessage(b), true, reason
}

// toolCallDoneEvent builds a validated EventToolCallDone.
func toolCallDoneEvent(id, name, rawArgs, signature string) StreamEvent {
	args, invalid, reason := finalizeToolArgs(rawArgs)
	return StreamEvent{
		Kind:        EventToolCallDone,
		ToolCallID:  id,
		ToolName:    name,
		Args:        args,
		ArgsInvalid: invalid,
		ArgsError:   reason,
		Signature:   signature,
	}
}

// StreamRequest is the normalized input to Provider.Stream.
type StreamRequest struct {
	Model           string
	SystemSections  []SystemSection
	Messages        []Message
	Tools           []ToolSpec
	MaxOutputTokens int
	Temperature     *float64
	ReasoningEffort string // "" | "low" | "medium" | "high" | "max"
	SessionAffinity string
	CacheTTL        string // "" | "5m" | "1h" | "24h"
	MessageCacheTTL string // "" | "5m" | "1h"
}

// ProviderCapabilities advertises model/protocol features for harness planning.
type ProviderCapabilities struct {
	SupportsPromptCache bool
	SupportsThinking    bool
	SupportsTools       bool
	SupportsAffinity    bool
}

// Provider streams completions from a single configured LLM backend.
type Provider interface {
	ID() string
	Kind() string
	Capabilities() ProviderCapabilities
	Stream(ctx context.Context, req StreamRequest, onEvent func(StreamEvent)) (Usage, string, error)
}

// ModelInfo describes context limits and pricing for token budgeting & cost display.
type ModelInfo = contract.ModelInfo

const (
	defaultUnknownModelContextWindow = contract.DefaultUnknownModelContextWindow
	localUnknownModelContextWindow   = contract.LocalUnknownModelContextWindow
)

// KnownContextWindow excludes fallback budgets for uncatalogued models.
func KnownContextWindow(modelID string, pc config.LLMProviderConfig, global int) int {
	return contract.KnownContextWindow(modelID, pc, global)
}

// KnownContextWindowFull excludes fallback budgets while honoring global MaxInputTokens
// and cached external model metadata.
func KnownContextWindowFull(providerID, modelID string, pc config.LLMProviderConfig, globalCtx, globalMaxIn int) int {
	return contract.KnownContextWindowFull(providerID, modelID, pc, globalCtx, globalMaxIn)
}

// ResolveModelInfo resolves context window and pricing metadata for modelID,
// giving precedence to explicit overrides in providerCfg.Models and providerCfg.
func ResolveModelInfo(modelID string, providerCfg config.LLMProviderConfig) ModelInfo {
	return contract.ResolveModelInfo(modelID, providerCfg)
}

// ResolveModelInfoWithOverrides resolves model metadata using precedence:
// per-model config > provider default override > global override > builtin catalog > defaults.
func ResolveModelInfoWithOverrides(modelID string, providerCfg config.LLMProviderConfig, globalContextWindow, globalMaxOutput int) ModelInfo {
	return contract.ResolveModelInfoWithOverrides(modelID, providerCfg, globalContextWindow, globalMaxOutput)
}

// ResolveModelInfoFull resolves model metadata including MaxInputTokens using precedence:
// per-model config > provider default > global override > cached models.dev > builtin catalog > defaults.
func ResolveModelInfoFull(providerID, modelID string, providerCfg config.LLMProviderConfig, globalContextWindow, globalMaxInput, globalMaxOutput int) ModelInfo {
	return contract.ResolveModelInfoFull(providerID, modelID, providerCfg, globalContextWindow, globalMaxInput, globalMaxOutput)
}

// EstimateCostNano computes an estimated cost in nano-USD (1e-9 USD).
func EstimateCostNano(u Usage, info ModelInfo) int64 {
	// Price is USD per 1,000,000 tokens -> USD * 1000 nano-USD per token.
	cost := float64(u.InputTokens)*info.InputPricePerMTok*1000.0 +
		float64(u.OutputTokens)*info.OutputPricePerMTok*1000.0 +
		float64(u.CacheReadTokens)*info.CacheReadPricePerMTok*1000.0
	if u.CacheWrite5mTokens > 0 || u.CacheWrite1hTokens > 0 {
		price1h := info.CacheWrite1hPricePerMTok
		if price1h <= 0 && info.InputPricePerMTok > 0 {
			price1h = info.InputPricePerMTok * 2.0
		}
		cost += float64(u.CacheWrite5mTokens)*info.CacheWritePricePerMTok*1000.0 +
			float64(u.CacheWrite1hTokens)*price1h*1000.0
		if rem := u.CacheWriteTokens - u.CacheWrite5mTokens - u.CacheWrite1hTokens; rem > 0 {
			cost += float64(rem) * info.CacheWritePricePerMTok * 1000.0
		}
	} else {
		cost += float64(u.CacheWriteTokens) * info.CacheWritePricePerMTok * 1000.0
	}
	if cost <= 0 {
		return 0
	}
	return int64(cost + 0.5)
}

// EstimateTokens provides a fast UTF-8 / CJK aware heuristic token estimate for
// client-side budgeting and compaction triggers: ~3.6 bytes/token for ASCII code
// and ~2.0 bytes/token for multi-byte UTF-8 (e.g., CJK 3-byte chars ≈ 1.5 tokens).
func EstimateTokens(text string) int {
	if text == "" {
		return 0
	}
	var e TokenEstimate
	e.Add(text)
	return e.Tokens()
}

// TokenEstimate accumulates streamed text without rounding each delta.
type TokenEstimate struct{ asciiBytes, nonASCIIBytes int }

func (e *TokenEstimate) Add(text string) {
	for i := 0; i < len(text); i++ {
		if text[i] < 0x80 {
			e.asciiBytes++
		} else {
			e.nonASCIIBytes++
		}
	}
}

func (e TokenEstimate) Tokens() int {
	asciiBytes, nonASCIIBytes := e.asciiBytes, e.nonASCIIBytes
	if asciiBytes+nonASCIIBytes == 0 {
		return 0
	}
	// asciiBytes/3.6 ≈ asciiBytes*10/36, nonASCIIBytes/2.0 = nonASCIIBytes/2
	n := (asciiBytes*10+35)/36 + (nonASCIIBytes+1)/2
	if n < 1 {
		return 1
	}
	return n
}

// EstimatedImageTokens is a conservative fixed token budget per attached image
// so visual inputs are neither undercounted (6 tokens) nor miscounted by raw
// base64 byte length (~580k tokens for a 2 MiB PNG).
const EstimatedImageTokens = 1600

// EstimatePartTokens estimates prompt tokens contributed by a single ContentPart,
// including opaque reasoning/signature/redacted blobs replayed across turns.
func EstimatePartTokens(p ContentPart) int {
	if p.Type == "image" {
		if p.Data == "" {
			return 0
		}
		return EstimatedImageTokens + EstimateTokens(p.Text)
	}
	total := EstimateTokens(p.Text) +
		EstimateTokens(string(p.Input)) +
		EstimateTokens(p.ToolName) +
		EstimateTokens(p.Data) +
		EstimateTokens(p.Signature) +
		EstimateTokens(p.EncryptedContent) + 6
	for _, img := range p.Images {
		total += EstimatePartTokens(img)
	}
	return total
}

// EstimateMessageTokens estimates prompt tokens contributed by a single Message.
func EstimateMessageTokens(m Message) int {
	total := 6
	for _, p := range m.Parts {
		total += EstimatePartTokens(p)
	}
	return total
}

// EstimatePrefixTokens estimates prompt tokens for system sections and tool specs.
func EstimatePrefixTokens(sections []SystemSection, tools []ToolSpec) int {
	total := 0
	for _, s := range sections {
		total += EstimateTokens(s.Text) + 8
	}
	for _, t := range tools {
		total += EstimateTokens(t.Name) + EstimateTokens(t.Description) + EstimateTokens(string(t.InputSchema)) + 16
	}
	return total
}

// EstimateMessagesTokens estimates total prompt tokens for system + messages + tools.
func EstimateMessagesTokens(req StreamRequest) int {
	total := EstimatePrefixTokens(req.SystemSections, req.Tools)
	for _, m := range req.Messages {
		total += EstimateMessageTokens(m)
	}
	return total
}

func isQuotaExhaustedError(lower string) bool {
	return strings.Contains(lower, "insufficient_quota") ||
		strings.Contains(lower, "billing_hard_limit_reached") ||
		strings.Contains(lower, "exceeded your current quota")
}

func classifyProviderError(provider string, status int, code, msg string, retryAfter time.Duration, secrets ...string) *APIError {
	cleaned := redactSecrets(strings.TrimSpace(msg), secrets...)
	if len(cleaned) > 600 {
		cleaned = truncateUTF8Bytes(cleaned, 600) + "…"
	}
	lower := strings.ToLower(cleaned + " " + code)
	var kind error
	switch {
	case status == 401 || status == 403 || strings.Contains(lower, "invalid_api_key") || strings.Contains(lower, "authentication_error"):
		kind = ErrAuth
	case isQuotaExhaustedError(lower):
		// Exhausted account quota (often returned as HTTP 429) must not retry
		// on the same provider; leave Kind nil so Retryable() is false while
		// ShouldFallback() can still fail over to a backup provider.
	case status == 429 || status == 529 ||
		strings.Contains(lower, "rate_limit") ||
		strings.Contains(lower, "overloaded") ||
		strings.Contains(lower, "resource_exhausted"):
		kind = ErrRateLimit
	case status == 413 ||
		strings.Contains(lower, "request_too_large") ||
		strings.Contains(lower, "payload size exceeds") ||
		strings.Contains(lower, "input length and max_tokens exceed") ||
		strings.Contains(lower, "exceed context limit") ||
		strings.Contains(lower, "context_length_exceeded") ||
		strings.Contains(lower, "maximum context length") ||
		strings.Contains(lower, "exceeds the context window") ||
		strings.Contains(lower, "maximum prompt length") ||
		strings.Contains(lower, "num_ctx") ||
		strings.Contains(lower, "prompt is too long") ||
		strings.Contains(lower, "too many tokens") ||
		strings.Contains(lower, "exceeds the maximum number of tokens") ||
		strings.Contains(lower, "input token count") && strings.Contains(lower, "exceed"):
		kind = ErrContextOverflow
	}
	return &APIError{
		Provider:   provider,
		StatusCode: status,
		Code:       code,
		Message:    cleaned,
		RetryAfter: retryAfter,
		Kind:       kind,
	}
}

func redactSecrets(s string, secrets ...string) string {
	out := s
	for _, sec := range secrets {
		sec = strings.TrimSpace(sec)
		if len(sec) >= 6 {
			out = strings.ReplaceAll(out, sec, "[REDACTED]")
		}
		// "Bearer <token>" / "Basic <cred>" style header values: also redact the
		// credential on its own, since providers often echo just the token.
		if _, tok, ok := strings.Cut(sec, " "); ok {
			if tok = strings.TrimSpace(tok); len(tok) >= 6 {
				out = strings.ReplaceAll(out, tok, "[REDACTED]")
			}
		}
	}
	return out
}
