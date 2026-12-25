package agentctrl

import (
	"context"
	"net/http"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/contract"
	"dodo/internal/agentport"
	"dodo/internal/config"
	"dodo/internal/core/reviewctrl"
	"dodo/internal/workspace"
)

// ItemKind identifies a single transcript entry in the Agent conversation stream.
type ItemKind uint8

const (
	ItemUser ItemKind = iota
	ItemAssistant
	ItemThinking
	ItemToolCall
	ItemSystem
	ItemError
)

// TranscriptItem represents one rendered block in the Agent conversation log.
type TranscriptItem struct {
	Args       string
	StepID     string
	Manual     bool
	Finished   bool
	ID         string
	Kind       ItemKind
	Text       string
	Title      string
	ToolName   string
	ToolStatus string // "running" | "done" | "failed"
	Summary    string // concise 1-line human summary shown when collapsed
	IsDiff     bool   // true when Detail contains a structured unified diff
	Detail     string
	DurationMs int64
	Collapsed  bool
	CreatedAt  time.Time
}

// PendingPermission is an interactive approval request waiting on the user.
type PendingPermission struct {
	ID         string
	InstanceID string
	AgentName  string
	ToolName   string
	Title      string
	Detail     string // compact summary shown inline on the permission card
	FullDetail string // complete untruncated RawInput payload for the Details viewer
	Risk       string
	Options    []acp.PermissionOption
	CreatedAt  time.Time

	ruleKey string
	respCh  chan acp.RequestPermissionResult
	once    sync.Once
}

func (p *PendingPermission) CanAlways() bool {
	for _, o := range p.Options {
		if o.Kind == acp.PermissionAllowAlways {
			return true
		}
	}
	return false
}

// Resolve delivers a user decision to the blocked agent tool call.
func (p *PendingPermission) Resolve(res acp.RequestPermissionResult) {
	if p == nil || p.respCh == nil {
		return
	}
	p.once.Do(func() {
		p.respCh <- res
		close(p.respCh)
	})
}

// AgentSnapshot is a thread-safe, read-only copy of an AgentController's state for rendering or RPC.
type AgentSnapshot struct {
	Queued                    []string
	Pending                   int
	Draft                     string
	LastPrompt, ContextWindow int
	FallbackWindow            int // Native budget used only when the actual window is unknown.
	PromptEstimated           bool
	LastCacheRead             int
	CacheReadTokens           int
	CacheWriteTokens          int
	CostUSD                   float64
	HasPricing                bool
	Verification              string
	AgentID                   string
	AgentName                 string
	SessionID                 string
	IsNative                  bool
	ProviderID                string
	Model                     string
	Mode                      string
	ReasoningEffort           string
	ThinkingDisplay           string
	State                     string
	TurnActive                bool
	TurnStartedAt             time.Time
	ActiveTool                string
	Items                     []TranscriptItem
	Plan                      []acp.PlanEntry
	Goal                      *contract.GoalState
	Loop                      *contract.LoopState
	Permissions               []*PendingPermission
	InputTokens               int
	OutputTokens              int
	OutputTokensPerSecond     float64
	SpeedEstimated            bool
	LastError                 string
}

// ImageAttachment represents a user-attached image (clipboard paste or dragged file).
type ImageAttachment struct {
	Path     string
	Label    string
	MimeType string
	Data     string // base64-encoded image bytes
}

// Runner is the minimal session execution interface driven by AgentController.
type Runner interface {
	Send(ctx context.Context, prompt string, focusPaths []string) error
	Cancel()
	SetMode(mode string) error
	Rewind(ctx context.Context, checkpointID string) (string, error)
	Compact(ctx context.Context, focus string) (string, error)
	Close()
}

type imageSender interface {
	SendWithImages(ctx context.Context, prompt string, focusPaths []string, images []ImageAttachment) error
}

type optionsSender interface {
	SendWithOptions(ctx context.Context, prompt string, opts contract.PromptOptions) error
}

type cachedAgentModelMeta struct {
	cfgVersion     uint64
	providerID     string
	model          string
	contextWindow  int
	resolvedCtxWin int
	fallbackWindow int
	hasPricing     bool
}

type cachedItemsSnap struct {
	ver      uint64
	srcPtr   *TranscriptItem
	lastItem TranscriptItem
	items    []TranscriptItem // immutable, capacity-capped [:n:n]
}

// AgentController provides the conversation & tool-execution state machine
// backed by Dodo's built-in agent (dodo).
type AgentController struct {
	mu           sync.RWMutex
	root         string
	cfg          config.Config
	backend      workspace.Backend
	review       *reviewctrl.ReviewController
	notify       func()
	streamNotify func()

	agentID           string
	agentName         string
	isNative          bool
	providerID        string
	model             string
	mode              string
	reasoningEffort   string
	state             string
	turnActive        bool
	runtimeDrivenTurn bool
	turnStartedAt     time.Time
	completedAt       time.Time
	allowedRules      map[string]bool
	items             []TranscriptItem
	itemsVer          uint64
	itemsSnap         atomic.Pointer[cachedItemsSnap]
	modelMetaCache    atomic.Pointer[cachedAgentModelMeta]
	plan              []acp.PlanEntry
	goalState         *contract.GoalState
	loopState         *contract.LoopState
	turnDoneCh        chan struct{}
	permissions       []*PendingPermission
	inputTokens       int
	outputTokens      int
	outputRate        float64
	speedEstimated    bool
	lastError         string
	seq               int

	steering, followUps       []string
	sessionSeq                int
	draft                     string
	lastPrompt, contextWindow int
	promptEstimated           bool
	lastCacheRead             int
	cacheReadTokens           int
	cacheWriteTokens          int
	costUSD                   float64
	verification              string
	closed                    bool
	switching                 bool
	modeOverridden            bool
	modelOverridden           bool
	pendingProviderRebuild    bool
	cfgVersion                uint64
	appliedCfgVersion         uint64
	rebuildMu                 sync.Mutex
	cancel                    context.CancelFunc
	runner                    Runner
	agentBackend              AgentBackend
	instanceID                string
	resolvedPerms             map[string]PermissionResolveResult
	providerFactory           ProviderFactoryFn
	muxEnv                    []string
	onMuxEvent                func(eventType, detail string)
	onCommandPID              func(pid int) func()
	onNewGroupSession         func(sessionID string)
	onGroupCompact            func()
	onFullCompact             func()
	staticSystemExt           string
	compactionFocus           string
	messageCacheTTL           string
	orchestrationTools        []AgentHostTool
	toolScopeGroupMember      bool
	toolScopeGroupAdmin       bool
	toolScopeDispatchedWorker bool
	inboxHandler              func(ctx context.Context, req agentport.InboxRequest) (string, error)
	mcpHTTPTransport          http.RoundTripper
	mcpStatuses               []agentport.MCPServerStatus
	rev                       atomic.Uint64
}

func NewAgentController(root string, cfg config.Config, backend workspace.Backend, rev *reviewctrl.ReviewController, notify func()) *AgentController {
	ac := &AgentController{
		root:            root,
		cfg:             cfg,
		backend:         backend,
		review:          rev,
		notify:          notify,
		agentID:         config.NativeAgentID,
		agentName:       config.NativeAgentID,
		isNative:        true,
		mode:            cfg.NativeAgent.EffectiveMode(),
		reasoningEffort: cfg.NativeAgent.ReasoningEffort,
		state:           "ready",
		instanceID:      newControllerInstanceID(),
		allowedRules:    map[string]bool{},
		resolvedPerms:   map[string]PermissionResolveResult{},
	}
	pid, _, mod := config.ResolveActiveNativeProvider(cfg.NativeAgent, cfg.AgentSecrets)
	ac.providerID = pid
	ac.model = mod
	if ac.mode == "" {
		ac.mode = "auto"
	}
	return ac
}

// SetProviderFactory overrides LLM provider construction (primarily for deterministic unit tests).
func (a *AgentController) SetProviderFactory(fn ProviderFactoryFn) {
	a.mu.Lock()
	a.providerFactory = fn
	a.mu.Unlock()
}

// SetMCPHTTPTransport overrides the HTTP transport used by managed HTTP MCP servers (primarily for tests).
func (a *AgentController) SetMCPHTTPTransport(rt http.RoundTripper) {
	a.mu.Lock()
	a.mcpHTTPTransport = rt
	cr, _ := a.runner.(*customBackendRunner)
	a.mu.Unlock()
	if cr != nil && cr.sess != nil {
		if ms, ok := cr.sess.(MCPSession); ok {
			ms.SetMCPHTTPTransport(rt)
		}
	}
}

// SetOnFullCompact registers a callback invoked outside a.mu whenever the
// controller completes a full (Stage-2) compaction or Clear().
func (a *AgentController) SetOnFullCompact(fn func()) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.onFullCompact = fn
	a.mu.Unlock()
}

// SetGroupSessionHooks registers callbacks invoked when a group-owned native
// agent opens/clears a session or completes compaction/rewind.
func (a *AgentController) SetGroupSessionHooks(onNewSession func(sessionID string), onCompact func()) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.onNewGroupSession = onNewSession
	a.onGroupCompact = onCompact
	a.mu.Unlock()
}

// SetOrchestrationTools registers host-provided orchestration and group tools
// exposed to this agent's session.
func (a *AgentController) SetOrchestrationTools(tools []AgentHostTool) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.orchestrationTools = append([]AgentHostTool(nil), tools...)
	a.mu.Unlock()
}

// ConfigureGroupSession applies session-static system instructions, compaction
// focus, and rolling message cache TTL for a native group member pane.
// Returns true when backed by a real (or lazy-initialized) native session.
func (a *AgentController) ConfigureGroupSession(staticExt, compactionFocus, messageCacheTTL string) bool {
	if a == nil {
		return false
	}
	staticExt = strings.TrimSpace(staticExt)
	compactionFocus = strings.TrimSpace(compactionFocus)
	messageCacheTTL = strings.TrimSpace(messageCacheTTL)
	a.mu.Lock()
	a.staticSystemExt = staticExt
	a.compactionFocus = compactionFocus
	a.messageCacheTTL = messageCacheTTL
	cr, _ := a.runner.(*customBackendRunner)
	b := a.activeAgentBackendLocked()
	realNative := a.isNative && (b == nil || b.Capabilities().Kind == "native")
	a.mu.Unlock()
	if cr != nil && cr.sess != nil {
		if cs, ok := cr.sess.(ConfigurableSession); ok {
			cs.SetStaticSystemExtension(staticExt)
			cs.SetCompactionFocus(compactionFocus)
			cs.SetMessageCacheTTL(messageCacheTTL)
		}
	}
	return realNative
}

// ToolScope returns the controller's (isGroupMember, isGroupAdmin, isDispatchedWorker) scope flags.
func (a *AgentController) ToolScope() (isGroupMember, isGroupAdmin, isDispatchedWorker bool) {
	if a == nil {
		return false, false, false
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.toolScopeGroupMember, a.toolScopeGroupAdmin, a.toolScopeDispatchedWorker
}

// ConfigureToolScope configures which orchestration/group tool schemas are exposed
// to the model for this agent pane. If a session is already active, newly
// required deferred tools are promoted without unregistering existing tools.
func (a *AgentController) ConfigureToolScope(isGroupMember, isGroupAdmin, isDispatchedWorker bool) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.toolScopeGroupMember = isGroupMember
	a.toolScopeGroupAdmin = isGroupAdmin
	a.toolScopeDispatchedWorker = isDispatchedWorker
	cr, _ := a.runner.(*customBackendRunner)
	a.mu.Unlock()
	if cr != nil && cr.sess != nil {
		if cs, ok := cr.sess.(ConfigurableSession); ok {
			cs.ActivateDeferredTools(ScopedDeferredToolNames(AgentToolScope{
				IsGroupMember:      isGroupMember,
				IsGroupAdmin:       isGroupAdmin,
				IsDispatchedWorker: isDispatchedWorker,
			})...)
		}
	}
}

// SetMuxHooks injects daemon/pane environment variables for child commands and
// installs an event callback for mux wait/subscribe consumers.
func (a *AgentController) SetMuxHooks(env []string, onEvent func(eventType, detail string)) {
	a.mu.Lock()
	a.muxEnv = append([]string(nil), env...)
	a.onMuxEvent = onEvent
	if envVarValue(env, "DODO_DISPATCH_ID") != "" {
		a.toolScopeDispatchedWorker = true
	}
	cr, _ := a.runner.(*customBackendRunner)
	scope := AgentToolScope{
		IsGroupMember:      a.toolScopeGroupMember,
		IsGroupAdmin:       a.toolScopeGroupAdmin,
		IsDispatchedWorker: a.toolScopeDispatchedWorker,
	}
	envCopy := append([]string(nil), a.muxEnv...)
	a.mu.Unlock()
	if cr != nil && cr.sess != nil {
		if cs, ok := cr.sess.(ConfigurableSession); ok {
			cs.SetExtraEnv(envCopy)
			if scope.IsDispatchedWorker {
				cs.ActivateDeferredTools(ScopedDeferredToolNames(scope)...)
			}
		}
	}
}

// MuxEnv returns a defensive copy of the environment variables injected into
// child commands spawned by this controller.
func (a *AgentController) MuxEnv() []string {
	if a == nil {
		return nil
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return append([]string(nil), a.muxEnv...)
}

// SetCommandPIDHook registers a callback invoked with the PID of each direct
// child command spawned by the native agent so the daemon can attribute peer
// Unix-socket RPCs to this pane even if DODO_PANE_UID/REF are unset.
func (a *AgentController) SetCommandPIDHook(fn func(pid int) func()) {
	a.mu.Lock()
	a.onCommandPID = fn
	a.mu.Unlock()
}

// SetInboxHandler binds the shared workbench inbox to this agent's native Inbox tool.
func (a *AgentController) SetInboxHandler(fn func(ctx context.Context, req agentport.InboxRequest) (string, error)) {
	a.mu.Lock()
	a.inboxHandler = fn
	a.mu.Unlock()
}

// Revision returns a monotonically increasing state revision counter.
func (a *AgentController) Revision() uint64 {
	if a == nil {
		return 0
	}
	return a.rev.Load()
}

func (a *AgentController) emitMuxEvent(eventType, detail string) {
	a.mu.RLock()
	fn := a.onMuxEvent
	a.mu.RUnlock()
	if fn != nil {
		fn(eventType, detail)
	}
}

// SetStreamNotify registers a lightweight repaint callback used for high-frequency
// streaming deltas (text/thinking/tool-tail) so callers can avoid triggering
// structural session saves or daemon stats recomputation on every token.
func (a *AgentController) SetStreamNotify(fn func()) {
	a.mu.Lock()
	a.streamNotify = fn
	a.mu.Unlock()
}

func (a *AgentController) emitNotify() {
	a.rev.Add(1)
	if a.notify != nil {
		a.notify()
	}
}

func (a *AgentController) emitStreamNotify() {
	a.rev.Add(1)
	a.mu.RLock()
	fn := a.streamNotify
	a.mu.RUnlock()
	if fn != nil {
		fn()
		return
	}
	if a.notify != nil {
		a.notify()
	}
}
