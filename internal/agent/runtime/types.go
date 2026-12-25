package runtime

import (
	"context"
	"net/http"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/contract"
	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
	"dodo/internal/toolpath"
	"dodo/internal/workspace"
)

// Re-exported harness/contract configuration and event kinds so runtime callers
// (dodo-agent, sdk/agent, CLI, adapters) never need to import internal/agent/harness.
type (
	StreamOutput         = harness.StreamOutput
	PromptOptions        = contract.PromptOptions
	GoalConfig           = contract.GoalConfig
	GoalState            = contract.GoalState
	LoopConfig           = contract.LoopConfig
	LoopState            = contract.LoopState
	SessionSearchOptions = contract.SessionSearchOptions
	SessionSearchHit     = contract.SessionSearchHit
	HarnessEventKind     = harness.EventKind
)

const (
	StreamAppendText = harness.StreamAppendText
	StreamResettable = harness.StreamResettable

	GoalCompleted = contract.GoalCompleted
	GoalPaused    = contract.GoalPaused
	GoalBlocked   = contract.GoalBlocked
	GoalCancelled = contract.GoalCancelled

	LoopCompleted = contract.LoopCompleted
	LoopPaused    = contract.LoopPaused
	LoopCancelled = contract.LoopCancelled

	HarnessEventTextDelta        = harness.EventTextDelta
	HarnessEventThinkingDelta    = harness.EventThinkingDelta
	HarnessEventToolStart        = harness.EventToolStart
	HarnessEventToolDone         = harness.EventToolDone
	HarnessEventPlanUpdate       = harness.EventPlanUpdate
	HarnessEventUsageUpdate      = harness.EventUsageUpdate
	HarnessEventCompacted        = harness.EventCompacted
	HarnessEventMCPStatusChanged = harness.EventMCPStatusChanged
	HarnessEventSystemNotice     = harness.EventSystemNotice
	HarnessEventVerification     = harness.EventVerification
	HarnessEventStepReset        = harness.EventStepReset
	HarnessEventTurnDone         = harness.EventTurnDone
)

// HarnessEvent aliases harness.Event for standalone CLI JSON output decoding.
type HarnessEvent = harness.Event

// TurnStatus classifies the single confirmed terminal outcome of a turn, goal, or loop.
type TurnStatus string

const (
	TurnCompleted  TurnStatus = "completed"
	TurnCancelled  TurnStatus = "cancelled"
	TurnFailed     TurnStatus = "failed"
	TurnIncomplete TurnStatus = "incomplete"
)

// EventKind identifies events delivered on the Native Agent runtime event bus.
type EventKind string

const (
	EventHarness              EventKind = "harness"
	EventPermissionRequested  EventKind = "permission.requested"
	EventPermissionResolved   EventKind = "permission.resolved"
	EventTurnStarted          EventKind = "turn.started"
	EventTurnFinished         EventKind = "turn.finished"
	EventGoalUpdated          EventKind = "goal.updated"
	EventLoopUpdated          EventKind = "loop.updated"
	EventSessionClosed        EventKind = "session.closed"
	EventSubscriberResyncHint EventKind = "subscriber.dropped"
)

// HostCapabilities explicitly declares which optional workbench capabilities
// are attached to this Native Agent execution instance.
type HostCapabilities struct {
	Inbox         bool `json:"inbox"`
	Group         bool `json:"group"`
	Orchestration bool `json:"orchestration"`
	ReviewHook    bool `json:"reviewHook"`
	Interactive   bool `json:"interactive"`
	ReadOnly      bool `json:"readOnly"`
	AutoApprove   bool `json:"autoApprove"`
}

// Capabilities describes tools, run modes, and host capabilities available to
// a session before or during execution.
type Capabilities struct {
	InstanceID        string           `json:"instanceId"`
	SessionID         string           `json:"sessionId"`
	WorkspaceRoot     string           `json:"workspaceRoot"`
	Mode              string           `json:"mode"`
	ProviderID        string           `json:"providerId"`
	Model             string           `json:"model"`
	AvailableTools    []string         `json:"availableTools"`
	DeferredTools     []string         `json:"deferredTools,omitempty"`
	SupportedRunModes []string         `json:"supportedRunModes"`
	Host              HostCapabilities `json:"host"`
}

// TurnResult captures the single confirmed terminal result of one turn.
type TurnResult struct {
	TurnID     string     `json:"turnId"`
	SessionID  string     `json:"sessionId"`
	InstanceID string     `json:"instanceId"`
	Status     TurnStatus `json:"status"`
	StopReason string     `json:"stopReason,omitempty"`
	Text       string     `json:"text,omitempty"`
	Error      string     `json:"error,omitempty"`
	Err        error      `json:"-"`
	Usage      llm.Usage  `json:"usage"`
}

// RuntimeEvent is an immutable event published to subscribers.
type RuntimeEvent struct {
	Seq          uint64                `json:"seq"`
	InstanceID   string                `json:"instanceId"`
	SessionID    string                `json:"sessionId"`
	TurnID       string                `json:"turnId,omitempty"`
	Kind         EventKind             `json:"kind"`
	Text         string                `json:"text,omitempty"`
	HarnessEvent *harness.Event        `json:"harness,omitempty"`
	Permission   *PermissionRequest    `json:"permission,omitempty"`
	Resolution   *PermissionResolution `json:"resolution,omitempty"`
	TurnResult   *TurnResult           `json:"turnResult,omitempty"`
	GoalState    *harness.GoalState    `json:"goalState,omitempty"`
	LoopState    *harness.LoopState    `json:"loopState,omitempty"`
	Dropped      uint64                `json:"dropped,omitempty"`
	Timestamp    time.Time             `json:"timestamp"`
}

// SessionSnapshot is a read-only point-in-time view of a runtime Session.
type SessionSnapshot struct {
	InstanceID         string              `json:"instanceId"`
	SessionID          string              `json:"sessionId"`
	WorkspaceRoot      string              `json:"workspaceRoot"`
	ProviderID         string              `json:"providerId"`
	Model              string              `json:"model"`
	Mode               string              `json:"mode"`
	ActiveTurn         bool                `json:"activeTurn"`
	ActiveTurnID       string              `json:"activeTurnId,omitempty"`
	State              string              `json:"state"` // "ready" | "running" | "cancelled" | "error" | "closed"
	PendingPermissions []PermissionRequest `json:"pendingPermissions,omitempty"`
	Usage              llm.Usage           `json:"usage"`
	LastError          string              `json:"lastError,omitempty"`
	Capabilities       Capabilities        `json:"capabilities"`
}

// HostAdapters injects optional host-provided capabilities (e.g. workbench
// review tracking, inbox delivery, group/orchestration tools) without coupling
// Native Agent to Core, TUI, CLI, or daemon packages.
type HostAdapters struct {
	InboxHandler        func(ctx context.Context, req tools.InboxRequest) (string, error)
	DeferredTools       []tools.Tool
	ActiveTools         []tools.Tool
	ActiveDeferredNames []string
	HasGroup            bool
	HasOrch             bool
	OnWrite             func(out agent.WriteOutcome, agentName string)
	ExtraEnv            []string
	OnCommandPID        func(pid int) func()
	MCPHTTPTransport    http.RoundTripper
	ConnectMCPAsync     bool
	WarmupAsync         bool
}

// Options configures a unified Native Agent runtime session.
type Options struct {
	WorkspaceRoot         string
	ConfigDir             string
	SessionDir            string // optional override for isolated tests
	CheckpointDir         string // optional override for isolated tests
	ScratchDir            string // optional override for isolated tests
	SessionID             string
	AgentName             string
	Mode                  string
	ProviderID            string
	Model                 string
	StrictProviderSelect  bool
	Config                config.NativeAgentConfig
	Secrets               map[string]string
	MCPSecrets            map[string]config.BoundMCPSecret
	TrustedFolders        []string
	TrustWorkspaceMCP     bool
	Interactive           bool
	ReadOnly              bool
	AutoApprove           bool
	DenyAll               bool
	StreamOutput          harness.StreamOutput
	ProviderFactory       ProviderFactory
	Provider              llm.Provider
	ProviderCfg           config.LLMProviderConfig
	Backend               workspace.Backend
	ToolResolver          *toolpath.Resolver
	PermissionTimeout     time.Duration
	PermissionFn          func(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error)
	Host                  HostAdapters
	StaticSystemExtension string
	CompactionFocus       string
	MessageCacheTTL       string
	OnEvent               func(RuntimeEvent)
}
