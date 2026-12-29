package appport

import (
	"context"
	"strings"
	"time"
)

// Bot permission modes shared between server engine, RPC transport, UI, and CLI.
const (
	BotPermBypass   = "bypass"
	BotPermConfirm  = "confirm"
	BotPermReadOnly = "read-only"
)

// NormalizeBotPermissionMode canonicalizes a Bot permission mode string,
// preserving unknown values for rejection at the service boundary.
func NormalizeBotPermissionMode(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", BotPermBypass:
		return BotPermBypass
	case BotPermConfirm:
		return BotPermConfirm
	case "readonly", BotPermReadOnly:
		return BotPermReadOnly
	default:
		return strings.ToLower(strings.TrimSpace(raw))
	}
}

// BotToolCall records one Dodo-framework tool execution performed by the Bot.
type BotToolCall struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Args       string `json:"args,omitempty"`
	Result     string `json:"result,omitempty"`
	IsError    bool   `json:"isError,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
	Status     string `json:"status"` // "running" | "pending_confirm" | "done" | "error" | "denied"
}

// BotMessage is one entry in the Dodo Bot conversation transcript.
type BotMessage struct {
	ID        string        `json:"id"`
	Role      string        `json:"role"` // "user" | "assistant" | "system"
	Text      string        `json:"text,omitempty"`
	Tools     []BotToolCall `json:"tools,omitempty"`
	CreatedAt time.Time     `json:"createdAt,omitempty"`
	Finished  bool          `json:"finished,omitempty"`
}

// BotPendingConfirm describes a destructive Dodo action paused for user confirmation.
type BotPendingConfirm struct {
	ID        string    `json:"id"`
	ToolName  string    `json:"toolName"`
	Summary   string    `json:"summary"`
	Detail    string    `json:"detail,omitempty"`
	CreatedAt time.Time `json:"createdAt,omitempty"`
}

// BotSummary describes one configured Bot profile and its live session summary.
type BotSummary struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Driver         string `json:"driver"`            // "llm" | "harness"
	Harness        string `json:"harness,omitempty"` // external CLI id when driver == "harness"
	Kind           string `json:"kind,omitempty"`    // LLM protocol when driver == "llm"
	Model          string `json:"model,omitempty"`
	PermissionMode string `json:"permissionMode"` // "bypass" | "confirm" | "read-only"
	Enabled        bool   `json:"enabled"`
	Configured     bool   `json:"configured"`
	Default        bool   `json:"default,omitempty"`
	Busy           bool   `json:"busy,omitempty"`
	BackingPaneUID string `json:"backingPaneUid,omitempty"`
	BackingPaneRef string `json:"backingPaneRef,omitempty"`
	SelfPaneUID    string `json:"selfPaneUid,omitempty"`
	SelfPaneRef    string `json:"selfPaneRef,omitempty"`
	UnreadCount    int    `json:"unreadCount,omitempty"`
	LastError      string `json:"lastError,omitempty"`
}

// BotListResult lists all configured Bots and their live state summaries.
type BotListResult struct {
	DefaultBotID string       `json:"defaultBotId,omitempty"`
	Bots         []BotSummary `json:"bots"`
}

// BotUsage tracks cumulative and latest-request prompt cache and token counts for an LLM Bot session.
type BotUsage struct {
	Requests             int `json:"requests,omitempty"`
	InputTokens          int `json:"inputTokens,omitempty"`
	OutputTokens         int `json:"outputTokens,omitempty"`
	CacheReadTokens      int `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens     int `json:"cacheWriteTokens,omitempty"`
	ReasoningTokens      int `json:"reasoningTokens,omitempty"`
	LastInputTokens      int `json:"lastInputTokens,omitempty"`
	LastCacheReadTokens  int `json:"lastCacheReadTokens,omitempty"`
	LastCacheWriteTokens int `json:"lastCacheWriteTokens,omitempty"`
}

// TotalPromptTokens returns the cumulative prompt tokens processed across all requests.
func (u BotUsage) TotalPromptTokens() int {
	return u.InputTokens + u.CacheReadTokens + u.CacheWriteTokens
}

// CacheHitRatio returns the cumulative cache-read share of total prompt tokens in [0, 1].
func (u BotUsage) CacheHitRatio() float64 {
	total := u.TotalPromptTokens()
	if total <= 0 || u.CacheReadTokens <= 0 {
		return 0
	}
	return float64(u.CacheReadTokens) / float64(total)
}

// LastPromptTokens returns the prompt tokens processed in the most recent request.
func (u BotUsage) LastPromptTokens() int {
	return u.LastInputTokens + u.LastCacheReadTokens + u.LastCacheWriteTokens
}

// LastCacheHitRatio returns the cache-read share of the most recent request in [0, 1].
func (u BotUsage) LastCacheHitRatio() float64 {
	total := u.LastPromptTokens()
	if total <= 0 || u.LastCacheReadTokens <= 0 {
		return 0
	}
	return float64(u.LastCacheReadTokens) / float64(total)
}

// BotSnapshot is an immutable point-in-time view of a Dodo Operator Bot session.
type BotSnapshot struct {
	BotID          string             `json:"botId,omitempty"`
	Name           string             `json:"name,omitempty"`
	Driver         string             `json:"driver,omitempty"`  // "llm" | "harness"
	Harness        string             `json:"harness,omitempty"` // CLI id when driver == "harness"
	Configured     bool               `json:"configured"`
	Enabled        bool               `json:"enabled"`
	Kind           string             `json:"kind,omitempty"`
	Model          string             `json:"model,omitempty"`
	PermissionMode string             `json:"permissionMode,omitempty"` // "bypass" | "confirm" | "read-only"
	Busy           bool               `json:"busy,omitempty"`
	LastError      string             `json:"lastError,omitempty"`
	Revision       uint64             `json:"revision"`
	SelfPaneUID    string             `json:"selfPaneUid,omitempty"`
	SelfPaneRef    string             `json:"selfPaneRef,omitempty"`
	BackingPaneUID string             `json:"backingPaneUid,omitempty"`
	BackingPaneRef string             `json:"backingPaneRef,omitempty"`
	Usage          *BotUsage          `json:"usage,omitempty"`
	Messages       []BotMessage       `json:"messages,omitempty"`
	PendingConfirm *BotPendingConfirm `json:"pendingConfirm,omitempty"`
}

// BotSendRequest submits a natural-language operator instruction to a Dodo Bot.
type BotSendRequest struct {
	BotID          string `json:"botId,omitempty"`
	Prompt         string `json:"prompt"`
	PermissionMode string `json:"permissionMode,omitempty"` // "bypass" | "confirm" | "read-only"
	ReadOnly       bool   `json:"readOnly,omitempty"`
	AutoApprove    bool   `json:"autoApprove,omitempty"`
	Workspace      string `json:"workspace,omitempty"`
	SelfPaneUID    string `json:"selfPaneUid,omitempty"`
	SelfPaneRef    string `json:"selfPaneRef,omitempty"`
}

// BotConfirmRequest approves or denies a pending destructive Dodo Bot action.
type BotConfirmRequest struct {
	BotID     string `json:"botId,omitempty"`
	ConfirmID string `json:"confirmId"`
	Allow     bool   `json:"allow"`
}

// BotActionRequest targets a single Bot session by ID (empty selects the default Bot).
type BotActionRequest struct {
	BotID string `json:"botId,omitempty"`
}

// BotSetModeRequest updates the active permission mode for a Bot session.
type BotSetModeRequest struct {
	BotID          string `json:"botId,omitempty"`
	PermissionMode string `json:"permissionMode"` // "bypass" | "confirm" | "read-only"
	Persist        bool   `json:"persist,omitempty"`
}

// BotBindPaneRequest binds a Bot session to the PaneBot tab/pane displaying it.
type BotBindPaneRequest struct {
	BotID       string `json:"botId,omitempty"`
	SelfPaneUID string `json:"selfPaneUid,omitempty"`
	SelfPaneRef string `json:"selfPaneRef,omitempty"`
	Workspace   string `json:"workspace,omitempty"`
}

// BotProfileUpsertRequest creates or updates a named Bot profile and optionally its API key.
type BotProfileUpsertRequest struct {
	ID                string            `json:"id,omitempty"`
	Name              string            `json:"name"`
	Driver            string            `json:"driver"`            // "llm" | "harness"
	Harness           string            `json:"harness,omitempty"` // e.g. "claude", "codex", "gemini", "agy", "droid", "opencode", "pi"
	Kind              string            `json:"kind,omitempty"`    // LLM API kind
	BaseURL           string            `json:"baseUrl,omitempty"`
	APIKeyEnv         string            `json:"apiKeyEnv,omitempty"`
	APIKey            string            `json:"apiKey,omitempty"`
	ClearAPIKey       bool              `json:"clearApiKey,omitempty"`
	Model             string            `json:"model,omitempty"`
	ReasoningLevel    string            `json:"reasoningLevel,omitempty"`
	ReasoningLevelSet bool              `json:"reasoningLevelSet,omitempty"` // Explicitly clear when ReasoningLevel is empty.
	ExtraArgs         []string          `json:"extraArgs,omitempty"`
	PermissionMode    string            `json:"permissionMode,omitempty"` // "bypass" | "confirm" | "read-only"
	Enabled           *bool             `json:"enabled,omitempty"`
	MaxSteps          int               `json:"maxSteps,omitempty"`
	TimeoutSec        int               `json:"timeoutSec,omitempty"`
	Headers           map[string]string `json:"headers,omitempty"`
	HeadersSet        bool              `json:"headersSet,omitempty"`
	PromptCacheTTL    string            `json:"promptCacheTtl,omitempty"`
	MessageCacheTTL   string            `json:"messageCacheTtl,omitempty"`
	PromptCacheKey    *bool             `json:"promptCacheKey,omitempty"`
	Default           bool              `json:"default,omitempty"`
}

// BotActionResult reports the result of a Bot lifecycle or interaction call.
type BotActionResult struct {
	OK       bool         `json:"ok"`
	Busy     bool         `json:"busy,omitempty"`
	Message  string       `json:"message,omitempty"`
	Snapshot *BotSnapshot `json:"snapshot,omitempty"`
}

// BotConfigInfo is the redacted runtime view of Dodo Bot settings.
type BotConfigInfo struct {
	Enabled            bool              `json:"enabled"`
	Kind               string            `json:"kind"`
	BaseURL            string            `json:"baseUrl,omitempty"`
	APIKeyEnv          string            `json:"apiKeyEnv,omitempty"`
	Model              string            `json:"model,omitempty"`
	HasAPIKey          bool              `json:"hasApiKey,omitempty"`
	KeySource          string            `json:"keySource,omitempty"` // "secret-file" | "env:<VAR>" | "local" | ""
	Headers            map[string]string `json:"headers,omitempty"`
	AllowInsecureHTTP  bool              `json:"allowInsecureHttp,omitempty"`
	MaxSteps           int               `json:"maxSteps"`
	TimeoutSec         int               `json:"timeoutSec"`
	PermissionMode     string            `json:"permissionMode,omitempty"` // "bypass" | "confirm" | "read-only"
	ConfirmDestructive bool              `json:"confirmDestructive"`
	PromptCacheTTL     string            `json:"promptCacheTtl,omitempty"`
	MessageCacheTTL    string            `json:"messageCacheTtl,omitempty"`
	PromptCacheKey     *bool             `json:"promptCacheKey,omitempty"`
}

// BotConfigUpdateRequest updates Dodo Bot settings (and optionally its sidecar API key).
type BotConfigUpdateRequest struct {
	Enabled            *bool             `json:"enabled,omitempty"`
	Kind               *string           `json:"kind,omitempty"`
	BaseURL            *string           `json:"baseUrl,omitempty"`
	APIKeyEnv          *string           `json:"apiKeyEnv,omitempty"`
	Model              *string           `json:"model,omitempty"`
	APIKey             *string           `json:"apiKey,omitempty"`
	ClearAPIKey        bool              `json:"clearApiKey,omitempty"`
	Headers            map[string]string `json:"headers,omitempty"`
	HeadersSet         bool              `json:"headersSet,omitempty"`
	AllowInsecureHTTP  *bool             `json:"allowInsecureHttp,omitempty"`
	MaxSteps           *int              `json:"maxSteps,omitempty"`
	TimeoutSec         *int              `json:"timeoutSec,omitempty"`
	PermissionMode     *string           `json:"permissionMode,omitempty"`
	ConfirmDestructive *bool             `json:"confirmDestructive,omitempty"`
	PromptCacheTTL     *string           `json:"promptCacheTtl,omitempty"`
	MessageCacheTTL    *string           `json:"messageCacheTtl,omitempty"`
	PromptCacheKey     *bool             `json:"promptCacheKey,omitempty"`
	Persist            bool              `json:"persist,omitempty"`
}

// BotPort controls the Dodo Operator Bot roster and per-bot sessions.
type BotPort interface {
	BotList(ctx context.Context) (BotListResult, error)
	BotSnapshot(ctx context.Context, botID string) (BotSnapshot, error)
	BotSend(ctx context.Context, req BotSendRequest) (BotActionResult, error)
	BotCancel(ctx context.Context, botID string) (BotActionResult, error)
	BotClear(ctx context.Context, botID string) (BotActionResult, error)
	BotRestart(ctx context.Context, botID string) (BotActionResult, error)
	BotConfirm(ctx context.Context, req BotConfirmRequest) (BotActionResult, error)
	BotSetMode(ctx context.Context, req BotSetModeRequest) (BotActionResult, error)
	BotBindPane(ctx context.Context, req BotBindPaneRequest) (BotActionResult, error)
	BotUpsertProfile(ctx context.Context, req BotProfileUpsertRequest) (BotListResult, error)
	BotDeleteProfile(ctx context.Context, botID string) (BotListResult, error)
}
