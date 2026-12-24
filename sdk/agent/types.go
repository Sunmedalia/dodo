package agent

import (
	"context"
	"encoding/json"
	"time"
)

// ProviderConfig configures a built-in LLM provider (openai_chat,
// openai_responses, anthropic, gemini) when ModelProvider is not injected.
type ProviderConfig struct {
	ID      string
	Kind    string // "openai_chat" | "openai_responses" | "anthropic" | "gemini"
	BaseURL string
	APIKey  string
	Model   string
	Headers map[string]string
}

// ModelMessage represents one message passed to a custom ModelProvider.
type ModelMessage struct {
	Role       string          `json:"role"`
	Text       string          `json:"text,omitempty"`
	ToolCallID string          `json:"toolCallId,omitempty"`
	ToolName   string          `json:"toolName,omitempty"`
	ToolInput  json.RawMessage `json:"toolInput,omitempty"`
	IsError    bool            `json:"isError,omitempty"`
}

// ToolDefinition describes one tool exposed to the model.
type ToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// ModelToolCall is a tool invocation requested by a ModelProvider.
type ModelToolCall struct {
	ID   string          `json:"id"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args"`
}

// ModelRequest is passed to ModelProvider.Generate.
type ModelRequest struct {
	Model    string           `json:"model"`
	System   string           `json:"system,omitempty"`
	Messages []ModelMessage   `json:"messages"`
	Tools    []ToolDefinition `json:"tools,omitempty"`
}

// Usage reports token usage for a turn or session.
type Usage struct {
	InputTokens      int     `json:"inputTokens,omitempty"`
	OutputTokens     int     `json:"outputTokens,omitempty"`
	CacheReadTokens  int     `json:"cacheReadTokens,omitempty"`
	CacheWriteTokens int     `json:"cacheWriteTokens,omitempty"`
	EstimatedCostUSD float64 `json:"estimatedCostUsd,omitempty"`
}

// ModelResponse is returned by a custom ModelProvider.
type ModelResponse struct {
	Text       string          `json:"text,omitempty"`
	ToolCalls  []ModelToolCall `json:"toolCalls,omitempty"`
	StopReason string          `json:"stopReason,omitempty"` // "end_turn" | "tool_use" | "max_tokens" | "cancelled"
	Usage      Usage           `json:"usage"`
}

// ModelProvider lets external Go applications supply custom or test models
// without importing any Dodo internal packages.
type ModelProvider interface {
	ID() string
	Generate(ctx context.Context, req ModelRequest, onTextDelta func(string)) (ModelResponse, error)
}

// ToolResult is returned by a custom SDK Tool.
type ToolResult struct {
	Text    string `json:"text"`
	Title   string `json:"title,omitempty"`
	IsError bool   `json:"isError,omitempty"`
}

// PermissionPrompt describes a permission check initiated by a custom SDK Tool.
type PermissionPrompt struct {
	ToolCallID  string          `json:"toolCallId,omitempty"`
	ToolName    string          `json:"toolName"`
	Title       string          `json:"title"`
	RawInput    json.RawMessage `json:"rawInput,omitempty"`
	AllowAlways bool            `json:"allowAlways,omitempty"`
}

// ToolContext provides workspace and permission hooks to a custom SDK Tool.
type ToolContext struct {
	WorkspaceDir      string
	ReadOnly          bool
	RequestPermission func(ctx context.Context, prompt PermissionPrompt) (approved bool, err error)
}

// Tool lets external Go applications register custom callable tools on a Session.
type Tool interface {
	Name() string
	Description() string
	ReadOnly() bool
	Schema() json.RawMessage
	Execute(ctx context.Context, tc ToolContext, rawInput json.RawMessage) ToolResult
}

// WriteOutcome reports one workspace file write committed by the agent.
type WriteOutcome struct {
	Path      string `json:"path"`
	AgentName string `json:"agentName,omitempty"`
	Added     int    `json:"added,omitempty"`
	Removed   int    `json:"removed,omitempty"`
	Created   bool   `json:"created,omitempty"`
}

// PermissionPolicy lets SDK callers programmatically decide tool permission
// requests ("allow" | "always" | "deny" | "cancel" | "" to fall back to interactive broker).
type PermissionPolicy func(ctx context.Context, req PermissionRequest) (decision string, err error)

// Config configures a standalone Native Agent SDK Session.
type Config struct {
	WorkspaceDir      string
	ConfigDir         string // optional; works even when empty
	SessionDir        string // optional override for session persistence
	Mode              string // "auto" | "plan" | "ask" | "bypass"
	Model             string
	Provider          ProviderConfig
	ModelProvider     ModelProvider // optional custom/mock provider
	Tools             []Tool        // optional custom host tools
	PermissionPolicy  PermissionPolicy
	OnWrite           func(WriteOutcome)
	AutoApprove       bool
	DenyAll           bool
	ReadOnly          bool
	MaxStepsPerTurn   int
	MaxCostUSDPerTurn float64
	PermissionTimeout time.Duration
}

// HostCapabilities reports which optional capabilities are attached.
type HostCapabilities struct {
	Inbox         bool `json:"inbox"`
	Group         bool `json:"group"`
	Orchestration bool `json:"orchestration"`
	Interactive   bool `json:"interactive"`
	ReadOnly      bool `json:"readOnly"`
	AutoApprove   bool `json:"autoApprove"`
}

// Capabilities describes available tools and supported run modes before execution.
type Capabilities struct {
	InstanceID        string           `json:"instanceId"`
	SessionID         string           `json:"sessionId"`
	WorkspaceDir      string           `json:"workspaceDir"`
	Mode              string           `json:"mode"`
	ProviderID        string           `json:"providerId"`
	Model             string           `json:"model"`
	AvailableTools    []string         `json:"availableTools"`
	DeferredTools     []string         `json:"deferredTools,omitempty"`
	SupportedRunModes []string         `json:"supportedRunModes"`
	Host              HostCapabilities `json:"host"`
}

// PermissionRequest represents a pending tool permission waiting on Approve/Deny.
type PermissionRequest struct {
	ID         string    `json:"id"`
	InstanceID string    `json:"instanceId"`
	ToolName   string    `json:"toolName,omitempty"`
	Title      string    `json:"title"`
	Detail     string    `json:"detail,omitempty"`
	Risk       string    `json:"risk,omitempty"`
	CanAlways  bool      `json:"canAlways"`
	CreatedAt  time.Time `json:"createdAt"`
}

// PermissionResolution reports the outcome of Approve or Deny.
type PermissionResolution struct {
	PermissionID    string `json:"permissionId"`
	InstanceID      string `json:"instanceId"`
	Decision        string `json:"decision,omitempty"`
	ResolvedBy      string `json:"resolvedBy,omitempty"`
	Applied         bool   `json:"applied"`
	AlreadyResolved bool   `json:"alreadyResolved,omitempty"`
	Reason          string `json:"reason,omitempty"`
}

// TurnStatus is the single confirmed terminal outcome of a turn, goal, or loop.
type TurnStatus string

const (
	TurnCompleted  TurnStatus = "completed"
	TurnCancelled  TurnStatus = "cancelled"
	TurnFailed     TurnStatus = "failed"
	TurnIncomplete TurnStatus = "incomplete"
)

// TurnResult holds the confirmed final result of one turn.
type TurnResult struct {
	TurnID     string     `json:"turnId"`
	SessionID  string     `json:"sessionId"`
	InstanceID string     `json:"instanceId"`
	Status     TurnStatus `json:"status"`
	StopReason string     `json:"stopReason,omitempty"`
	Text       string     `json:"text,omitempty"`
	Error      string     `json:"error,omitempty"`
	Err        error      `json:"-"`
	Usage      Usage      `json:"usage"`
}

// EventKind categorizes SDK stream events.
type EventKind string

const (
	EventTurnStarted         EventKind = "turn.started"
	EventTextDelta           EventKind = "text.delta"
	EventThinkingDelta       EventKind = "thinking.delta"
	EventToolStarted         EventKind = "tool.started"
	EventToolFinished        EventKind = "tool.finished"
	EventPlanUpdated         EventKind = "plan.updated"
	EventUsageUpdated        EventKind = "usage.updated"
	EventCompacted           EventKind = "session.compacted"
	EventMCPStatusChanged    EventKind = "mcp.status"
	EventGoalUpdated         EventKind = "goal.updated"
	EventLoopUpdated         EventKind = "loop.updated"
	EventPermissionRequested EventKind = "permission.requested"
	EventPermissionResolved  EventKind = "permission.resolved"
	EventTurnFinished        EventKind = "turn.finished"
	EventSessionClosed       EventKind = "session.closed"
	EventSubscriberDropped   EventKind = "subscriber.dropped"
)

// PlanEntry describes one item in an agent plan update event.
type PlanEntry struct {
	Content  string `json:"content"`
	Status   string `json:"status,omitempty"`
	Priority string `json:"priority,omitempty"`
}

// MCPServerStatus describes one MCP server's connection health in an SDK event.
type MCPServerStatus struct {
	Name      string `json:"name"`
	Connected bool   `json:"connected"`
	ToolCount int    `json:"toolCount,omitempty"`
	Error     string `json:"error,omitempty"`
}

// Event is one immutable notification emitted on Session.Subscribe.
type Event struct {
	Seq        uint64                `json:"seq"`
	InstanceID string                `json:"instanceId"`
	SessionID  string                `json:"sessionId"`
	TurnID     string                `json:"turnId,omitempty"`
	Kind       EventKind             `json:"kind"`
	Text       string                `json:"text,omitempty"`
	ToolName   string                `json:"toolName,omitempty"`
	Title      string                `json:"title,omitempty"`
	Status     string                `json:"status,omitempty"`
	Summary    string                `json:"summary,omitempty"`
	IsError    bool                  `json:"isError,omitempty"`
	Usage      *Usage                `json:"usage,omitempty"`
	Plan       []PlanEntry           `json:"plan,omitempty"`
	MCPServers []MCPServerStatus     `json:"mcpServers,omitempty"`
	Permission *PermissionRequest    `json:"permission,omitempty"`
	Resolution *PermissionResolution `json:"resolution,omitempty"`
	TurnResult *TurnResult           `json:"turnResult,omitempty"`
	Dropped    uint64                `json:"dropped,omitempty"`
	Timestamp  time.Time             `json:"timestamp"`
}

// SessionSnapshot is a thread-safe read-only snapshot of a Session.
type SessionSnapshot struct {
	InstanceID         string              `json:"instanceId"`
	SessionID          string              `json:"sessionId"`
	WorkspaceDir       string              `json:"workspaceDir"`
	ProviderID         string              `json:"providerId"`
	Model              string              `json:"model"`
	Mode               string              `json:"mode"`
	ActiveTurn         bool                `json:"activeTurn"`
	State              string              `json:"state"`
	PendingPermissions []PermissionRequest `json:"pendingPermissions,omitempty"`
	Usage              Usage               `json:"usage"`
	LastError          string              `json:"lastError,omitempty"`
	Capabilities       Capabilities        `json:"capabilities"`
}

// SessionSummary describes a persisted session returned by ListSessions.
type SessionSummary struct {
	SessionID string    `json:"sessionId"`
	Title     string    `json:"title,omitempty"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// SendOption configures an individual Send or StartTurn call.
type SendOption func(*sendOptions)

type sendOptions struct {
	focusPaths   []string
	extraContext []string
}

// WithFocusPaths supplies file paths to prioritize for a prompt turn.
func WithFocusPaths(paths ...string) SendOption {
	return func(o *sendOptions) {
		o.focusPaths = append(o.focusPaths, paths...)
	}
}

// WithExtraContext appends additional context blocks for a prompt turn.
func WithExtraContext(blocks ...string) SendOption {
	return func(o *sendOptions) {
		o.extraContext = append(o.extraContext, blocks...)
	}
}

// GoalRequest configures a Goal execution.
type GoalRequest struct {
	Objective     string
	VerifyCommand string
	MaxIterations int
	MaxCostUSD    float64
	Timeout       time.Duration
}

// LoopRequest configures a Loop execution.
type LoopRequest struct {
	Prompt        string
	Interval      time.Duration
	MaxIterations int
	UntilCommand  string
	UntilMatch    string
	FreshContext  bool
	MaxCostUSD    float64
	Timeout       time.Duration
}
