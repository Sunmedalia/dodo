// Package agentport defines the neutral execution-backend ports shared between
// Workbench Core and pluggable Agent backend adapters (native runtime, external
// CLI adapters, and test mocks) without forcing adapters to import internal/core.
package agentport

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/contract"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/workspace"
)

// Neutral DTOs re-exported from internal/agent/contract so workbench Core,
// TUI, and pluggable backends share one canonical contract without importing
// internal/agent/llm or internal/agent/tools.
type (
	ContentPart           = contract.ContentPart
	RemoteModel           = contract.RemoteModel
	ModelInfo             = contract.ModelInfo
	FileDiff              = contract.FileDiff
	InboxRequest          = contract.InboxRequest
	MCPServerCapabilities = contract.MCPServerCapabilities
	MCPToolDescriptor     = contract.MCPToolDescriptor
	MCPResourceDescriptor = contract.MCPResourceDescriptor
	MCPPromptArgument     = contract.MCPPromptArgument
	MCPPromptDescriptor   = contract.MCPPromptDescriptor
	MCPServerStatus       = contract.MCPServerStatus
)

const (
	MCPStateDisabled     = contract.MCPStateDisabled
	MCPStateDisconnected = contract.MCPStateDisconnected
	MCPStateConnecting   = contract.MCPStateConnecting
	MCPStateConnected    = contract.MCPStateConnected
	MCPStateError        = contract.MCPStateError
)

// HostToolContext carries the narrow execution context passed to host-owned
// workbench tools (group / orchestration) without exposing internal/agent/tools.
type HostToolContext struct {
	Mode              string
	ReadOnly          bool
	BypassPermissions bool
	RequestPermission func(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error)
}

// HostToolOutput is the neutral result returned by a host-owned workbench tool.
type HostToolOutput struct {
	Text    string
	IsError bool
}

// HostTool defines a workbench-owned callable tool injected into an AgentBackend
// without coupling Workbench Core to internal/agent/tools.
type HostTool interface {
	Name() string
	Description() string
	Kind() string
	ReadOnly() bool
	Schema() json.RawMessage
	Execute(ctx context.Context, ec *HostToolContext, rawInput json.RawMessage) HostToolOutput
}

// ProviderFactoryFn constructs an LLM provider from configuration and secrets.
type ProviderFactoryFn = func(id string, cfg config.LLMProviderConfig, apiKey, proxyURL string) (llm.Provider, error)

// Capabilities declares what an Agent execution backend supports so workbench
// UI, orchestration, and review never assume unsupported capabilities on mock
// or external CLI backends.
type Capabilities struct {
	Name                    string `json:"name"`
	Kind                    string `json:"kind"` // "native" | "external_cli" | "mock"
	SupportsResume          bool   `json:"supportsResume"`
	SupportsApproval        bool   `json:"supportsApproval"`
	SupportsRewind          bool   `json:"supportsRewind"`
	SupportsCompact         bool   `json:"supportsCompact"`
	SupportsGoal            bool   `json:"supportsGoal"`
	SupportsLoop            bool   `json:"supportsLoop"`
	SupportsStreamingEvents bool   `json:"supportsStreamingEvents"`
	HostInbox               bool   `json:"hostInbox"`
	HostGroup               bool   `json:"hostGroup"`
	HostOrchestration       bool   `json:"hostOrchestration"`
}

// ExternalCLICapabilities returns honest capability declarations for external
// CLI agents hosted inside workbench terminals.
func ExternalCLICapabilities(agentID string) Capabilities {
	id := strings.ToLower(strings.TrimSpace(agentID))
	caps := Capabilities{
		Name:                    id,
		Kind:                    "external_cli",
		SupportsStreamingEvents: true, // via PTY screen & external lifecycle hooks
	}
	switch id {
	case "claude", "codex", "gemini", "opencode", "pi", "agy":
		caps.SupportsResume = true
		caps.SupportsApproval = true // via interactive PTY approval prompts / hooks
	}
	return caps
}

// PermissionPrompt carries immutable permission metadata emitted by a backend's
// permission broker to workbench observers.
type PermissionPrompt struct {
	ID         string
	InstanceID string
	AgentName  string
	ToolName   string
	Title      string
	Detail     string
	FullDetail string
	Risk       string
	Options    []acp.PermissionOption
	CreatedAt  time.Time
}

// PermissionResolveResult reports the atomic, deduplicated result of resolving
// an interactive tool permission request.
type PermissionResolveResult struct {
	PermissionID    string `json:"permissionId"`
	InstanceID      string `json:"instanceId"`
	Decision        string `json:"decision,omitempty"`
	ResolvedBy      string `json:"resolvedBy,omitempty"`
	Applied         bool   `json:"applied"`
	AlreadyResolved bool   `json:"alreadyResolved,omitempty"`
	Reason          string `json:"reason,omitempty"`
}

// Event is a harness-free event emitted by a pluggable AgentSession.
type Event struct {
	Kind                  string
	TurnID                string
	MessageID             string
	Text                  string
	ToolCallID            string
	ToolName              string
	Title                 string
	Detail                string
	TermTail              string
	RawInput              json.RawMessage
	Diffs                 []FileDiff
	Status                string
	StopReason            string
	SystemKind            string
	Effort                string
	Mode                  string
	SubagentID            string
	SubagentRole          string
	SubagentStatus        string
	DurationMs            int64
	Redacted              bool
	IsError               bool
	FullCompaction        bool
	AbsoluteUsage         bool
	InputTokens           int
	OutputTokens          int
	CacheReadTokens       int
	CacheWriteTokens      int
	LastPromptTokens      int
	LastCacheReadTokens   int
	ContextWindow         int
	ContextWindowExplicit bool
	PromptEstimated       bool
	OutputTokensPerSecond float64
	CostUSD               float64
	Plan                  []acp.PlanEntry
	Goal                  *contract.GoalState
	Loop                  *contract.LoopState
	MCPServers            []MCPServerStatus
	Permission            *PermissionPrompt
	PermissionResolution  *PermissionResolveResult
}

// ToolScope controls which optional orchestration/group tool schemas are
// promoted into the active model toolset.
type ToolScope struct {
	IsGroupMember      bool
	IsGroupAdmin       bool
	IsDispatchedWorker bool
}

// ScopedDeferredToolNames returns the deferred tool names active for scope.
func ScopedDeferredToolNames(scope ToolScope) []string {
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

// HostAdapters injects workbench-owned capabilities into a pluggable Backend
// without coupling Native Agent to Core.
type HostAdapters struct {
	InboxHandler          func(ctx context.Context, req InboxRequest) (string, error)
	OrchestrationTools    []HostTool
	GroupTools            []HostTool
	ToolScope             ToolScope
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

// Callbacks bridges a pluggable Session back into Workbench Core.
type Callbacks struct {
	OnEvent      func(Event)
	OnPermission func(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error)
	OnWrite      func(out agent.WriteOutcome, agentName string)
}

// SessionRequest configures opening or resuming a session on a Backend.
type SessionRequest struct {
	WorkspaceRoot    string
	SessionID        string
	Mode             string
	ModelOverridden  bool
	OverrideProvider string
	OverrideModel    string
	Config           config.Config
	Backend          workspace.Backend
	Host             HostAdapters
	Callbacks        Callbacks
}

// PromptTelemetry summarizes cumulative token usage and latest prompt context stats.
type PromptTelemetry struct {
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

// HistoryItem is a harness-free projected transcript item used when replaying
// resumed or rewound session lineage.
type HistoryItem struct {
	Kind       string
	Text       string
	ToolCallID string
	ToolName   string
	RawInput   json.RawMessage
	IsError    bool
	Redacted   bool
	CreatedAt  time.Time
}

// RewindPoint describes one rewindable user turn or file checkpoint in the
// active Agent conversation lineage.
type RewindPoint struct {
	ID           string
	CheckpointID string
	BeforeNodeID string
	Prompt       string
	CreatedAt    time.Time
	FilesCount   int
	Files        []string
}

// SlashCommand describes one discoverable slash command for autocomplete.
type SlashCommand struct {
	Name        string
	Description string
}

// SummaryRequest configures a stateless single-shot text summarization call
// routed through an AgentBackend (e.g. settled multi-agent group round summaries).
type SummaryRequest struct {
	Config          config.Config
	ProviderID      string
	Model           string
	SystemPrompt    string
	UserPrompt      string
	MaxOutputTokens int
}

// Session is the execution session contract consumed by Workbench Core.
type Session interface {
	SessionID() string
	Mode() string
	Send(ctx context.Context, prompt string, focusPaths []string) error
	Cancel()
	SetMode(mode string) error
	Rewind(ctx context.Context, checkpointID string) (string, error)
	Compact(ctx context.Context, focus string) (string, error)
	Capabilities() Capabilities
	Close()
}

// Backend decouples Workbench Core from any concrete Agent implementation.
type Backend interface {
	ID() string
	Capabilities() Capabilities
	OpenSession(ctx context.Context, req SessionRequest) (Session, error)
	SessionExists(workspaceRoot, sessionID string) (bool, error)
}

// SummaryBackend is an optional extension on Backend for stateless lightweight
// summarization (so Core never imports internal/agent/llm directly).
type SummaryBackend interface {
	Summarize(ctx context.Context, req SummaryRequest) (string, error)
}

// FetchModelsOptions configures remote model discovery and 3-tier metadata enrichment.
type FetchModelsOptions struct {
	ConfigDir            string
	ForceRefreshMetadata bool
	SkipExternalMetadata bool
}

// FetchModelsOutcome wraps discovered models together with latency and enrichment provenance.
type FetchModelsOutcome struct {
	Models       []RemoteModel
	LatencyMs    int64
	EnrichedFrom string
	Warning      string
}

// CatalogBackend is an optional extension on Backend for remote model
// discovery, model metadata resolution, provider validation, and workspace MCP
// discovery (so Core and TUI never import internal/agent/llm or
// internal/agent/tools directly).
type CatalogBackend interface {
	FetchModels(ctx context.Context, providerID string, cfg config.LLMProviderConfig, apiKey, proxyURL string) ([]RemoteModel, error)
	ResolveModelInfo(modelID string, providerCfg config.LLMProviderConfig) ModelInfo
	ResolveModelInfoWithOverrides(modelID string, providerCfg config.LLMProviderConfig, globalContextWindow, globalMaxOutput int) ModelInfo
	KnownContextWindow(modelID string, providerCfg config.LLMProviderConfig, globalContextWindow int) int
	DiscoverWorkspaceMCP(ctx context.Context, backend workspace.Backend, wsRoot string, isRemote bool) []config.DiscoveredMCPServer
	ValidateProvider(providerID string, cfg config.LLMProviderConfig, apiKey, proxyURL string) error
}

// ExtendedCatalogBackend is an optional extension on CatalogBackend adding
// 3-tier enriched model fetching, single-model auto-detection, models.dev disk
// cache warming, and MaxInputTokens-aware metadata resolution.
type ExtendedCatalogBackend interface {
	FetchModelsWithOptions(ctx context.Context, providerID string, cfg config.LLMProviderConfig, apiKey, proxyURL string, opts FetchModelsOptions) (FetchModelsOutcome, error)
	LookupModelMetadata(ctx context.Context, providerID string, cfg config.LLMProviderConfig, modelID, configDir string, forceRefresh bool) RemoteModel
	WarmMetadataCache(configDir string)
	ResolveModelInfoFull(providerID, modelID string, providerCfg config.LLMProviderConfig, globalContextWindow, globalMaxInput, globalMaxOutput int) ModelInfo
	KnownContextWindowFull(providerID, modelID string, providerCfg config.LLMProviderConfig, globalContextWindow, globalMaxInput int) int
}

// SessionListingBackend is an optional extension on Backend for listing and
// searching persisted sessions.
type SessionListingBackend interface {
	ListSessions(workspaceRoot string, limit int) ([]contract.SessionSummary, error)
	SearchSessions(opts contract.SessionSearchOptions) ([]contract.SessionSearchHit, error)
}

// ToolResolverPort is the narrow resolver interface passed to external backends.
type ToolResolverPort interface {
	ResolveCommand(command string) (string, error)
}

// ExternalLaunchSpec describes how an external CLI backend launches inside a PTY pane.
type ExternalLaunchSpec struct {
	Binary string
	Args   []string
	Env    []string
}

// ExternalLaunchBackend is an optional extension implemented by external CLI
// adapters to build real PTY launch commands while reporting honest capabilities.
type ExternalLaunchBackend interface {
	ResolveLaunch(ctx context.Context, resolver ToolResolverPort, prompt string, model string, effort string, extraArgs []string) (ExternalLaunchSpec, error)
}

// RichTurnSession is an optional extension on Session supporting full prompt options.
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
	PromptTelemetry() PromptTelemetry
}

// MCPSession is an optional extension supporting MCP status, reconnect, hot
// reconciliation, and discoverable slash commands.
type MCPSession interface {
	MCPStatus() []MCPServerStatus
	ReconnectMCPServer(ctx context.Context, serverID string) (string, error)
	AllocateMCPRevision() uint64
	ReconcileMCPWithRevision(ctx context.Context, rev uint64, cfg config.Config) ([]string, []MCPServerStatus, bool, error)
	ReconcileMCP(ctx context.Context, cfg config.Config) ([]string, []MCPServerStatus, error)
	SetMCPHTTPTransport(rt http.RoundTripper)
	AvailableSlashCommands(ctx context.Context) []SlashCommand
}

// TranscriptSession is an optional extension projecting persisted lineage for UI replay.
type TranscriptSession interface {
	ReplayTranscript() []HistoryItem
}

// PermissionBrokerSession is an optional extension for sessions that own a
// native PermissionBroker (avoiding duplicated permission arbitration in Core).
type PermissionBrokerSession interface {
	InstanceID() string
	ResolvePermission(permID, decision, actor string) PermissionResolveResult
	LookupResolvedPermission(permID string) (PermissionResolveResult, bool)
	CancelAllPermissions()
}
