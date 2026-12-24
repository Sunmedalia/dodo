package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/agent/skills"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
	"dodo/internal/toolpath"
)

// EventKind categorizes real-time Harness lifecycle events streamed to UI / CLI / ACP server.
type EventKind uint8

const (
	EventTurnStart EventKind = iota
	EventTextDelta
	EventThinkingDelta
	EventThinkingDone
	EventPlanUpdate
	EventToolStart
	EventToolUpdate
	EventToolDone
	EventSubagentStart
	EventSubagentDone
	EventUsageUpdate
	EventModeChanged
	EventCompacted
	EventCheckpointCreated
	EventMCPStatusChanged
	EventSystemNotice
	EventTurnDone
	// EventUserMessageInjected reports a queued steering / follow-up user
	// message delivered into the running turn (SystemKind = "steering" | "follow_up").
	EventUserMessageInjected
	EventVerification
	EventThinkingStart
	EventStepReset
	EventEffortChanged
	EventGoalUpdate
	EventLoopUpdate
)

// Event carries one streaming harness notification.
type Event struct {
	ErrorKind             string          `json:",omitempty"`
	Checks                []CheckEvidence `json:",omitempty"`
	EditVersion           int             `json:",omitempty"`
	EditedFiles           []string        `json:",omitempty"`
	Kind                  EventKind
	TurnID                string
	MessageID             string
	Text                  string
	Title                 string
	ToolCallID            string
	ToolName              string
	ToolKind              string
	Status                string // "pending" | "in_progress" | "completed" | "failed"
	RawInput              json.RawMessage
	DurationMs            int64
	OutputTokensPerSecond float64
	SpillPath             string
	MCPServer             string
	SystemKind            string // "info" | "notice" | "error" | "checkpoint" | "compaction" | "skill" | "mcp"
	Redacted              bool
	Locations             []acp.ToolCallLocation
	Diffs                 []tools.FileDiff
	TermTail              string
	Plan                  []acp.PlanEntry
	Goal                  *GoalState `json:",omitempty"`
	Loop                  *LoopState `json:",omitempty"`
	Mode                  string
	Effort                string
	SubagentID            string
	SubagentRole          string
	Subagent              *SubagentResult `json:",omitempty"`
	CheckpointID          string
	Usage                 *llm.Usage
	TotalUsage            *llm.Usage
	LastPromptTokens      int
	PromptEstimated       bool
	LastCacheReadTokens   int
	ContextWindow         int
	ContextWindowExplicit bool
	MCPServers            []tools.MCPServerStatus
	StopReason            string
	IsError               bool
	FullCompaction        bool
	Labels                []string // context chip labels for EventUserMessageInjected
}

// PromptOptions configures one user turn submitted to Session.PromptWithOptions.
type PromptOptions struct {
	ExtraContext     []string
	FocusPaths       []string
	Images           []llm.ContentPart
	KeywordQuery     string
	SkipTaskGuide    bool
	SkipRelatedFiles bool
}

type refReadFingerprint struct {
	size, mtime int64
}

// StreamOutput describes which live response events a client can retract.
type StreamOutput uint8

const (
	StreamResettable            StreamOutput = iota // workbench and JSON event consumers
	StreamAppendText                                // CLI stdout
	StreamAppendTextAndThinking                     // ACP v1
)

// FallbackEntry pairs a backup provider, config, and model tried in order when
// the primary provider fails before streaming visible output.
type FallbackEntry struct {
	ProviderID  string
	ProviderCfg config.LLMProviderConfig
	Provider    llm.Provider
	Model       string
}

// Options configures a Harness Session.
type Options struct {
	PromptVersion string
	StreamOutput  StreamOutput
	Interactive   bool // Native workbench references and post-edit verification
	AgentName     string
	WorkspaceKey  string
	SessionID     string
	SessionDir    string // optional override for tests
	CheckpointDir string // optional override for tests
	ScratchDir    string // optional override for tests
	ConfigDir     string // directory containing config.json (used for user skills)
	HomeDir       string // optional override for tests
	Config        config.NativeAgentConfig
	MCPSecrets    map[string]config.BoundMCPSecret
	// WorkspaceMCPTrusted controls whether project-level .dodo/mcp.json and
	// .mcp.json servers may be discovered and launched. Defaults to false unless
	// explicitly granted by a trusted TUI workspace, saved trustedFolders match,
	// or explicit CLI opt-in.
	WorkspaceMCPTrusted bool
	ProviderID          string
	ProviderCfg         config.LLMProviderConfig
	Provider            llm.Provider
	Model               string
	SubagentProvider    llm.Provider
	SubagentModel       string
	CompactionProvider  llm.Provider
	CompactionModel     string
	CompactionProvCfg   config.LLMProviderConfig
	Fallbacks           []FallbackEntry
	Host                agent.HostEnv
	Registry            *tools.Registry
	InboxHandler        func(ctx context.Context, req tools.InboxRequest) (string, error)
	OnEvent             func(Event)
}

// ErrSessionBusy is returned by Prompt when another turn is already running
// on the same Session; turns must be strictly serialized per session.
var ErrSessionBusy = errors.New("harness: a prompt turn is already running for this session")

// Session owns the full stateful Agent Harness runtime for one workspace conversation.
type Session struct {
	childSlots          chan struct{}
	promptVersion       string
	interactive         bool
	streamOutput        StreamOutput
	mu                  sync.Mutex
	emitMu              sync.Mutex // serializes onEvent callbacks (tools may run in parallel)
	busy                atomic.Bool
	agentName           string
	workspaceKey        string
	sessionDir          string
	checkpointDir       string
	scratchDir          string
	reads               *tools.ReadTracker // files Read this session (Edit/Write precondition)
	bgProcs             *agent.BackgroundProcessManager
	ownsScratch         bool
	configDir           string
	homeDir             string
	cfg                 config.NativeAgentConfig
	cfgSnap             atomic.Pointer[config.NativeAgentConfig]
	mcpSecrets          map[string]config.BoundMCPSecret
	workspaceMCPTrusted bool
	mcpAllocRev         uint64
	mcpAppliedConfigRev uint64
	closed              bool
	sessionCtx          context.Context
	sessionCancel       context.CancelFunc
	webCalls            map[context.Context]context.CancelFunc // protected by mu
	providerID          string
	providerCfg         config.LLMProviderConfig
	provider            llm.Provider
	model               string
	modelInfo           llm.ModelInfo
	subagentProvider    llm.Provider
	subagentModel       string
	compactionProvider  llm.Provider
	compactionModel     string
	compactionProvCfg   config.LLMProviderConfig
	fallbacks           []FallbackEntry
	mode                string
	reasoningEffort     string
	host                agent.HostEnv
	registry            *tools.Registry
	store               *SessionStore
	checkpoints         *CheckpointStore
	hooks               *HookRunner
	mcpMgr              *tools.MCPManager
	skillsCatalog       *skills.Catalog
	loadedSkills        map[string]bool
	skillsReloadedAt    int
	inboxHandler        func(ctx context.Context, req tools.InboxRequest) (string, error)
	onEvent             func(Event)

	symbols                    symbolLRUCache
	projectMem                 ProjectMemory
	projectMemLoaded           bool
	repoMapCache               string
	warmupMu                   sync.Mutex
	warmupDone                 chan struct{}
	microCompactCutoff         int
	requestMetrics             RequestMetrics
	calibration                promptCalibration
	pinnedSysMode              string
	pinnedSysAutoVerify        string
	lastEmittedRuntimeSig      string
	staticSystemExt            string
	compactionFocus            string
	messageCacheTTL            string
	referencedReadFingerprints map[string]refReadFingerprint

	totalUsage            llm.Usage
	lastPromptTokens      int
	promptEstimated       bool
	lastCacheReadTokens   int
	explicitContextWindow bool
	turnSeq               atomic.Uint64
	activeCancel          context.CancelFunc

	// Pi-style mid-run input queues (guarded by mu).
	acceptingQueue bool
	steeringQueue  []QueuedInput
	followUpQueue  []QueuedInput

	// turnCostNano tracks total estimated spend (main model + AutoCompact +
	// subagents) for the active request so maxCostUSDPerTurn is enforced
	// uniformly across every model call.
	turnCostNano atomic.Int64

	// Orthogonal run-mode overlay state (guarded by mu).
	goalState             *GoalState
	goalPauseReq          bool
	goalIterOutcome       string // "" | "completed" | "blocked"
	goalIterProgressed    bool
	goalVerifyRanThisIter bool
	loopState             *LoopState
}

func (s *Session) costBudgetExceeded(maxCostUSD float64) bool {
	return maxCostUSD > 0 && float64(s.turnCostNano.Load())/1e9 >= maxCostUSD
}

func (s *Session) effectiveMaxCostUSD() float64 {
	return s.runtimeConfig().MaxCostUSDPerTurn
}

// NewSession initializes a Native Agent Harness Session with persistent JSONL
// tree storage, checkpointing, hooks, and IDE-native ACI tools.
func NewSession(opts Options) (*Session, error) {
	if opts.Host == nil {
		return nil, errors.New("harness: HostEnv is required")
	}
	if opts.AgentName == "" {
		opts.AgentName = config.NativeAgentID
	}
	wsKey := opts.WorkspaceKey
	if wsKey == "" {
		wsKey = opts.Host.WorkspaceRoot()
	}
	store, err := OpenSessionStore(opts.SessionDir, wsKey, opts.SessionID)
	if err != nil {
		return nil, err
	}
	cpStore, err := NewCheckpointStore(opts.CheckpointDir, wsKey, store.SessionID())
	if err != nil {
		return nil, err
	}
	scratch := opts.ScratchDir
	ownsScratch := false
	if scratch == "" {
		scratch = filepath.Join(scratchBaseDir(), store.SessionID())
		ownsScratch = true
	}
	reg := opts.Registry
	if reg == nil {
		reg = tools.DefaultRegistry()
	}
	mode := opts.Config.EffectiveMode()
	if opts.Host.ReadOnly() && config.IsWritableMode(mode) {
		mode = "plan"
	}
	sessCtx, sessCancel := context.WithCancel(context.Background())
	s := &Session{
		interactive:         opts.Interactive,
		promptVersion:       opts.PromptVersion,
		streamOutput:        opts.StreamOutput,
		agentName:           opts.AgentName,
		workspaceKey:        wsKey,
		sessionDir:          opts.SessionDir,
		checkpointDir:       opts.CheckpointDir,
		scratchDir:          scratch,
		reads:               tools.NewReadTracker(),
		bgProcs:             agent.NewBackgroundProcessManager(opts.Host, scratch),
		ownsScratch:         ownsScratch,
		configDir:           opts.ConfigDir,
		homeDir:             opts.HomeDir,
		cfg:                 config.CloneNativeAgentConfig(opts.Config),
		mcpSecrets:          config.CloneAgentMCPSecrets(opts.MCPSecrets),
		workspaceMCPTrusted: opts.WorkspaceMCPTrusted,
		sessionCtx:          sessCtx,
		sessionCancel:       sessCancel,
		providerID:          opts.ProviderID,
		providerCfg:         opts.ProviderCfg,
		provider:            opts.Provider,
		model:               opts.Model,
		childSlots:          make(chan struct{}, 3),
		modelInfo:           llm.ResolveModelInfoWithOverrides(opts.Model, opts.ProviderCfg, opts.Config.ContextWindow, opts.Config.MaxOutputTokens),
		subagentProvider:    opts.SubagentProvider,
		subagentModel:       opts.SubagentModel,
		compactionProvider:  opts.CompactionProvider,
		compactionModel:     opts.CompactionModel,
		compactionProvCfg:   opts.CompactionProvCfg,
		fallbacks:           append([]FallbackEntry(nil), opts.Fallbacks...),
		mode:                mode,
		reasoningEffort:     opts.Config.ReasoningEffort,
		host:                opts.Host,
		registry:            reg,
		store:               store,
		checkpoints:         cpStore,
		hooks:               NewHookRunner(opts.Host.WorkspaceRoot(), opts.Host.ReadOnly(), opts.Host.IsRemote(), opts.Config.Hooks),
		inboxHandler:        opts.InboxHandler,
		onEvent:             opts.OnEvent,
	}
	s.publishConfigLocked()
	var hostResolver *toolpath.Resolver
	if b := opts.Host.Backend(); b != nil {
		hostResolver = b.ToolResolver()
	}
	s.hooks.SetToolResolver(hostResolver)
	s.mcpMgr = tools.NewMCPManager(reg, agent.ProviderSecretEnvNames(opts.Config), func(statuses []tools.MCPServerStatus) {
		s.emit(Event{Kind: EventMCPStatusChanged, MCPServers: statuses})
	})
	s.mcpMgr.SetDeferredLoadingMode(opts.Config.EffectiveMCPDeferredLoading())
	s.mcpMgr.SetToolResolver(hostResolver)
	s.configureOptionalBuiltins(opts)
	s.restoreFromStore()
	return s, nil
}

// configureOptionalBuiltins hides optional built-in tools (load_skill,
// mcp_tool_search, and standalone Inbox) from req.Tools when unused in this
// session to avoid upfront schema bloat. They remain callable and are
// automatically promoted via ActivateDeferred if skills or MCP servers appear.
func (s *Session) configureOptionalBuiltins(opts Options) {
	if s.registry == nil {
		return
	}
	if !opts.Host.IsRemote() {
		switch opts.Host.TargetOS() {
		case "windows":
			tools.RegisterWindowsTools(s.registry)
		case "linux":
			tools.RegisterLinuxTools(s.registry)
		}
	}
	s.registry.DeferIfPresent("load_skill")
	s.registry.DeferIfPresent("mcp_tool_search")
	s.registry.DeferIfPresent("goal_update")
	if len(opts.Config.MCPServers) > 0 || (opts.WorkspaceMCPTrusted && hasWorkspaceMCPConfigFile(opts.Host)) {
		s.registry.ActivateDeferred("mcp_tool_search")
	}
	if opts.InboxHandler == nil && strings.TrimSpace(os.Getenv("DODO_INBOX_FILE")) == "" {
		s.registry.DeferIfPresent("Inbox")
	}
}

func hasWorkspaceMCPConfigFile(host agent.HostEnv) bool {
	if host == nil || host.IsRemote() || host.Backend() == nil {
		return false
	}
	root := host.WorkspaceRoot()
	for _, rel := range []string{".mcp.json", ".dodo/mcp.json", ".dodo/config.jsonc", ".dodo/config.json"} {
		if _, err := host.Backend().Stat(context.Background(), joinHostPath(root, rel, false)); err == nil {
			return true
		}
	}
	return false
}

// restoreFromStore replays persisted usage and last mode when resuming an existing session.
func (s *Session) restoreFromStore() {
	if s.store == nil {
		return
	}
	for _, n := range s.store.Nodes() {
		if n.Usage != nil {
			s.totalUsage.Add(*n.Usage)
		}
		if n.Kind == NodeMeta && n.MetaKind == "goal_state" && n.Goal != nil {
			cp := cloneGoalState(n.Goal)
			if cp.Status == GoalRunning {
				// Never auto-resume paid autonomous loops across process restarts.
				cp.Status = GoalPaused
			}
			s.goalState = cp
		}
	}
	lineage := s.store.ActiveLineageNodes()
	if len(lineage) == 0 {
		return
	}
	var lastMode string
	for _, n := range lineage {
		switch {
		case n.Kind == NodeCompaction:
			s.lastPromptTokens, s.lastCacheReadTokens, s.promptEstimated = 0, 0, true
		case n.Usage != nil && n.Usage.TotalPromptTokens() > 0:
			s.lastPromptTokens = n.Usage.TotalPromptTokens()
			s.lastCacheReadTokens = n.Usage.CacheReadTokens
			s.promptEstimated = false
		case n.EstimatedPromptTokens > 0:
			s.lastPromptTokens, s.lastCacheReadTokens, s.promptEstimated = n.EstimatedPromptTokens, 0, true
		}
		if n.Mode != "" {
			if norm, ok := config.NormalizeAgentMode(n.Mode); ok && norm != "" {
				lastMode = norm
			}
		}
	}
	// A compaction with no subsequent reply replaces the previous prompt.
	if s.promptEstimated && s.lastPromptTokens == 0 {
		_, _, s.lastPromptTokens = s.store.ActiveMessagesView()
	}
	if lastMode != "" && lastMode != "bypass" && !config.IsWritableMode(lastMode) && s.mode == "auto" {
		s.mode = lastMode
	}
	if cutoffID, cutoffOff := s.store.MicroCompactCutoffAnchor(); cutoffID != "" {
		s.microCompactCutoff = s.store.ResolveMicroCompactCutoffIndex(cutoffID, cutoffOff)
	}
	if n := s.store.CorruptLineCount(); n > 0 {
		s.emit(Event{
			Kind:       EventSystemNotice,
			SystemKind: "error",
			IsError:    true,
			Text:       fmt.Sprintf("Session log skipped %d corrupted line(s) during reload; earlier history may be incomplete.", n),
		})
	}
}

func (s *Session) Close() {
	s.mu.Lock()
	s.closed = true
	s.cancelWebCallsLocked()
	cancel := s.sessionCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.Cancel()
	if s.bgProcs != nil {
		s.bgProcs.CloseAll()
	}
	if s.mcpMgr != nil {
		s.mcpMgr.CloseAll()
	}
	if s.ownsScratch && isStrictChild(scratchBaseDir(), s.scratchDir) {
		_ = os.RemoveAll(s.scratchDir)
	}
}

func scratchBaseDir() string {
	return filepath.Join(os.TempDir(), "dodo-agent-scratch")
}

// isStrictChild reports whether child lies strictly inside base (never base itself).
func isStrictChild(base, child string) bool {
	if base == "" || child == "" {
		return false
	}
	rel, err := filepath.Rel(filepath.Clean(base), filepath.Clean(child))
	if err != nil || rel == "." || filepath.IsAbs(rel) {
		return false
	}
	if rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	for _, seg := range strings.Split(filepath.ToSlash(rel), "/") {
		if seg == ".." {
			return false
		}
	}
	return true
}
