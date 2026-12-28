package appport

import (
	"context"
	"time"
)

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

// BotSnapshot is an immutable point-in-time view of the Dodo Operator Bot session.
type BotSnapshot struct {
	Configured     bool               `json:"configured"`
	Enabled        bool               `json:"enabled"`
	Kind           string             `json:"kind,omitempty"`
	Model          string             `json:"model,omitempty"`
	Busy           bool               `json:"busy,omitempty"`
	LastError      string             `json:"lastError,omitempty"`
	Revision       uint64             `json:"revision"`
	Messages       []BotMessage       `json:"messages,omitempty"`
	PendingConfirm *BotPendingConfirm `json:"pendingConfirm,omitempty"`
}

// BotSendRequest submits a natural-language operator instruction to Dodo Bot.
type BotSendRequest struct {
	Prompt      string `json:"prompt"`
	ReadOnly    bool   `json:"readOnly,omitempty"`
	AutoApprove bool   `json:"autoApprove,omitempty"`
	Workspace   string `json:"workspace,omitempty"`
}

// BotConfirmRequest approves or denies a pending destructive Dodo Bot action.
type BotConfirmRequest struct {
	ConfirmID string `json:"confirmId"`
	Allow     bool   `json:"allow"`
}

// BotActionResult reports the result of a Bot lifecycle or interaction call.
type BotActionResult struct {
	OK       bool         `json:"ok"`
	Busy     bool         `json:"busy,omitempty"`
	Message  string       `json:"message,omitempty"`
	Snapshot *BotSnapshot `json:"snapshot,omitempty"`
}

// BotConfigInfo is the redacted runtime view of Dodo Bot LLM settings.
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
	ConfirmDestructive bool              `json:"confirmDestructive"`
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
	ConfirmDestructive *bool             `json:"confirmDestructive,omitempty"`
	Persist            bool              `json:"persist,omitempty"`
}

// BotPort controls the lightweight Dodo Operator Bot session.
type BotPort interface {
	BotSnapshot(ctx context.Context) (BotSnapshot, error)
	BotSend(ctx context.Context, req BotSendRequest) (BotActionResult, error)
	BotCancel(ctx context.Context) (BotActionResult, error)
	BotClear(ctx context.Context) (BotActionResult, error)
	BotConfirm(ctx context.Context, req BotConfirmRequest) (BotActionResult, error)
}
