package core

import (
	"context"
	"encoding/json"
	"net/http"
	"sync/atomic"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/contract"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

// ProviderFactoryFn constructs an LLM provider from configuration and secrets.
type ProviderFactoryFn = func(id string, cfg config.LLMProviderConfig, apiKey, proxyURL string) (llm.Provider, error)

// AgentToolScope controls which optional orchestration/group tool schemas are
// promoted into the active model toolset.
type AgentToolScope struct {
	IsGroupMember      bool
	IsGroupAdmin       bool
	IsDispatchedWorker bool
}

// ScopedDeferredToolNames returns the deferred tool names that should be active
// for scope.
func ScopedDeferredToolNames(scope AgentToolScope) []string {
	var names []string
	if scope.IsDispatchedWorker {
		names = append(names, "WorkerReport", "NoticeAck", "WorkerList", "TaskStatus", "TaskWait")
	}
	if scope.IsGroupMember {
		names = append(names, "GroupPost", "GroupPass", "GroupClaim", "GroupRead", "GroupMembers")
		if scope.IsGroupAdmin {
			names = append(names, "GroupSetHistory")
		}
	}
	return names
}

// AgentHostAdapters injects workbench-owned capabilities (Inbox, Group/Orch
// tools, MuxEnv, command PID hook, MCP HTTP transport, static prompt extension)
// into a pluggable AgentBackend without coupling Native Agent to Core.
type AgentHostAdapters struct {
	InboxHandler          func(ctx context.Context, req tools.InboxRequest) (string, error)
	OrchestrationTools    []tools.Tool
	GroupTools            []tools.Tool
	ToolScope             AgentToolScope
	ExtraEnv              []string
	OnCommandPID          func(pid int) func()
	StaticSystemExtension string
	CompactionFocus       string
	MessageCacheTTL       string
	MCPHTTPTransport      http.RoundTripper
	ProviderFactory       ProviderFactoryFn
	ConnectMCPAsync       bool
	WarmupAsync           bool
}

// AgentPromptTelemetry summarizes cumulative token usage and latest prompt context stats.
type AgentPromptTelemetry struct {
	InputTokens         int
	OutputTokens        int
	CacheReadTokens     int
	CacheWriteTokens    int
	CostUSD             float64
	LastPromptTokens    int
	LastCacheReadTokens int
	ContextWindow       int
	ContextExplicit     bool
	PromptEstimated     bool
}

// AgentHistoryItem is a harness-free projected transcript item used when
// replaying resumed or rewound session lineage.
type AgentHistoryItem struct {
	Kind       string // "user" | "assistant" | "thinking" | "tool_use" | "tool_result" | "system" | "checkpoint"
	Text       string
	ToolCallID string
	ToolName   string
	RawInput   json.RawMessage
	IsError    bool
	Redacted   bool
	CreatedAt  time.Time
}

// SessionListingBackend is an optional extension on AgentBackend for listing
// and searching persisted sessions.
type SessionListingBackend interface {
	ListSessions(workspaceRoot string, limit int) ([]contract.SessionSummary, error)
	SearchSessions(opts contract.SessionSearchOptions) ([]contract.SessionSearchHit, error)
}

// ExternalLaunchSpec describes how an external CLI backend launches inside a PTY pane.
type ExternalLaunchSpec struct {
	Binary string
	Args   []string
	Env    []string
}

// ExternalLaunchBackend is an optional extension implemented by external CLI
// adapters (claude, codex, gemini, agy, pi, opencode) to build real PTY launch
// commands while reporting honest AgentBackendCapabilities.
type ExternalLaunchBackend interface {
	ResolveLaunch(ctx context.Context, resolver ToolResolverPort, prompt string, model string, effort string, extraArgs []string) (ExternalLaunchSpec, error)
}

// ToolResolverPort is the narrow resolver interface passed to external backends.
type ToolResolverPort interface {
	ResolveCommand(command string) (string, error)
}

// RichTurnSession is an optional extension on AgentSession supporting full
// prompt options (images, keyword query, hints).
type RichTurnSession interface {
	SendWithOptions(ctx context.Context, prompt string, opts contract.PromptOptions) error
}

// QueueableSession is an optional extension supporting Steer / FollowUp queues.
type QueueableSession interface {
	SteerInput(in contract.QueuedInput) bool
	FollowUpInput(in contract.QueuedInput) bool
	ClearQueues() (steer []contract.QueuedInput, followUp []contract.QueuedInput)
}

// RewindableSession is an optional extension supporting active-lineage rewind points.
type RewindableSession interface {
	ListRewindPoints() []RewindPoint
	RewindToPoint(ctx context.Context, pt RewindPoint, restoreFiles bool) (msg string, filesRestored bool, err error)
}

// GoalLoopSession is an optional extension supporting autonomous Goal and Loop controls.
type GoalLoopSession interface {
	RunGoal(ctx context.Context, cfg contract.GoalConfig, focusPaths []string) (contract.GoalState, error)
	ResumeGoal(ctx context.Context, extraIters int) (contract.GoalState, error)
	PauseGoal(cancelStep bool) error
	StopGoal() (*contract.GoalState, error)
	GoalState() *contract.GoalState
	StartLoop(cfg contract.LoopConfig, defaultMaxIters int) error
	PauseLoop() error
	ResumeLoop() error
	TriggerLoopNow() error
	StopLoop() error
	LoopState() *contract.LoopState
}

// ConfigurableSession is an optional extension supporting hot-reload config,
// model switching, reasoning effort, auto-verify, tool scope promotion, and telemetry.
type ConfigurableSession interface {
	ProviderID() string
	Model() string
	ReasoningEffort() string
	SetProviderModel(providerID, model string, cfg config.Config, factory ProviderFactoryFn) (string, string, error)
	UpdateConfig(ctx context.Context, cfg config.Config, overrideProv, overrideMod string, modeOverridden bool, factory ProviderFactoryFn) (providerID, model, mode string, err error)
	ApplyLivePolicy(cfg config.Config)
	SetAutoVerify(policy string) bool
	SetReasoningEffort(level string) error
	SetStaticSystemExtension(ext string)
	SetCompactionFocus(focus string)
	SetMessageCacheTTL(ttl string)
	ActivateDeferredTools(names ...string)
	ToolNames() (active []string, deferred []string)
	SetExtraEnv(env []string)
	PromptTelemetry() AgentPromptTelemetry
}

// MCPSession is an optional extension supporting MCP status, reconnect, hot
// reconciliation, and discoverable slash commands.
type MCPSession interface {
	MCPStatus() []tools.MCPServerStatus
	ReconnectMCPServer(ctx context.Context, serverID string) (string, error)
	AllocateMCPRevision() uint64
	ReconcileMCPWithRevision(ctx context.Context, rev uint64, cfg config.Config) ([]string, []tools.MCPServerStatus, bool, error)
	ReconcileMCP(ctx context.Context, cfg config.Config) ([]string, []tools.MCPServerStatus, error)
	SetMCPHTTPTransport(rt http.RoundTripper)
	AvailableSlashCommands(ctx context.Context) []SlashCommand
}

// TranscriptSession is an optional extension projecting persisted lineage for UI replay.
type TranscriptSession interface {
	ReplayTranscript() []AgentHistoryItem
}

// PermissionBrokerSession is an optional extension for sessions that own a
// native PermissionBroker (avoiding duplicated permission arbitration in Core).
type PermissionBrokerSession interface {
	InstanceID() string
	ResolvePermission(permID, decision, actor string) PermissionResolveResult
	LookupResolvedPermission(permID string) (PermissionResolveResult, bool)
	CancelAllPermissions()
}

type defaultAgentBackendHolder struct {
	b AgentBackend
}

var testDefaultAgentBackend atomic.Pointer[defaultAgentBackendHolder]

// SetTestDefaultAgentBackend registers a default AgentBackend factory target
// for whitebox package tests (production entrypoints cmd/dodo and cmd/dodo-server
// inject AgentBackend explicitly via ManagerOptions).
func SetTestDefaultAgentBackend(b AgentBackend) {
	if b == nil {
		testDefaultAgentBackend.Store(nil)
		return
	}
	testDefaultAgentBackend.Store(&defaultAgentBackendHolder{b: b})
}

func resolveDefaultAgentBackend() AgentBackend {
	if h := testDefaultAgentBackend.Load(); h != nil {
		return h.b
	}
	return nil
}

// Ensure acp import stays linked for permission options in backend types.
var _ acp.PermissionOption
