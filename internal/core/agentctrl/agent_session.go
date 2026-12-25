package agentctrl

import (
	"context"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/contract"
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

// AgentController coordinates the conversation & tool-execution state machine
// backed by Dodo's built-in agent (dodo), delegating cohesive domain state to
// transcriptStore, permissionBroker, turnTracker, and sessionConfig under mu.
type AgentController struct {
	mu           sync.RWMutex
	rebuildMu    sync.Mutex
	root         string
	backend      workspace.Backend
	review       *reviewctrl.ReviewController
	notify       func()
	streamNotify func()
	rev          atomic.Uint64
	closed       bool
	switching    bool
	runner       Runner
	sessionSeq   int

	transcriptStore
	permissionBroker
	turnTracker
	sessionConfig
	agentTestHooks
}

func NewAgentController(root string, cfg config.Config, backend workspace.Backend, rev *reviewctrl.ReviewController, notify func()) *AgentController {
	ac := &AgentController{
		root:    root,
		backend: backend,
		review:  rev,
		notify:  notify,
	}
	ac.transcriptStore.init(ac)
	ac.permissionBroker.init(ac)
	ac.turnTracker.init(ac)
	ac.sessionConfig.init(ac, cfg)
	ac.agentTestHooks.init(ac)
	return ac
}

// SetOnFullCompact registers a callback invoked outside a.mu whenever the
// controller completes a full (Stage-2) compaction or Clear().
func (a *AgentController) SetOnFullCompact(fn func()) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.sessionConfig.onFullCompact = fn
	a.mu.Unlock()
}

// SetGroupSessionHooks registers callbacks invoked when a group-owned native
// agent opens/clears a session or completes compaction/rewind.
func (a *AgentController) SetGroupSessionHooks(onNewSession func(sessionID string), onCompact func()) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.sessionConfig.onNewGroupSession = onNewSession
	a.sessionConfig.onGroupCompact = onCompact
	a.mu.Unlock()
}

// SetOrchestrationTools registers host-provided orchestration and group tools
// exposed to this agent's session.
func (a *AgentController) SetOrchestrationTools(tools []AgentHostTool) {
	if a == nil {
		return
	}
	a.mu.Lock()
	a.sessionConfig.orchestrationTools = append([]AgentHostTool(nil), tools...)
	a.mu.Unlock()
}

// ConfigureGroupSession applies session-static system instructions, compaction
// focus, and rolling message cache TTL for a native group member pane.
// Returns true when backed by a real (or lazy-initialized) native session.
func (a *AgentController) ConfigureGroupSession(staticExt, compactionFocus, messageCacheTTL string) bool {
	if a == nil {
		return false
	}
	return a.sessionConfig.configureGroupSession(staticExt, compactionFocus, messageCacheTTL)
}

// ToolScope returns the controller's (isGroupMember, isGroupAdmin, isDispatchedWorker) scope flags.
func (a *AgentController) ToolScope() (isGroupMember, isGroupAdmin, isDispatchedWorker bool) {
	if a == nil {
		return false, false, false
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.sessionConfig.toolScopeGroupMember, a.sessionConfig.toolScopeGroupAdmin, a.sessionConfig.toolScopeDispatchedWorker
}

// ConfigureToolScope configures which orchestration/group tool schemas are exposed
// to the model for this agent pane. If a session is already active, newly
// required deferred tools are promoted without unregistering existing tools.
func (a *AgentController) ConfigureToolScope(isGroupMember, isGroupAdmin, isDispatchedWorker bool) {
	if a == nil {
		return
	}
	a.sessionConfig.configureToolScope(isGroupMember, isGroupAdmin, isDispatchedWorker)
}

// MuxEnv returns a defensive copy of the environment variables injected into
// child commands spawned by this controller.
func (a *AgentController) MuxEnv() []string {
	if a == nil {
		return nil
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return append([]string(nil), a.sessionConfig.muxEnv...)
}

// Revision returns a monotonically increasing state revision counter.
func (a *AgentController) Revision() uint64 {
	if a == nil {
		return 0
	}
	return a.rev.Load()
}

// SetStreamNotify registers a lightweight repaint callback used for high-frequency
// streaming deltas (text/thinking/tool-tail) so callers can avoid triggering
// structural session saves or daemon stats recomputation on every token.
func (a *AgentController) SetStreamNotify(fn func()) {
	a.mu.Lock()
	a.streamNotify = fn
	a.mu.Unlock()
}

func (a *AgentController) emitMuxEvent(eventType, detail string) {
	a.mu.RLock()
	fn := a.sessionConfig.onMuxEvent
	a.mu.RUnlock()
	if fn != nil {
		fn(eventType, detail)
	}
}

func (a *AgentController) emitNotify() {
	a.rev.Add(1)
	a.transcriptStore.watchers.notify()
	if a.notify != nil {
		a.notify()
	}
}

func (a *AgentController) emitStreamNotify() {
	a.rev.Add(1)
	a.transcriptStore.watchers.notify()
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

// Close shuts down the active loop/turn, cancels pending permissions, and closes the runner.
func (a *AgentController) Close() {
	a.turnTracker.stopLoopController(true)
	a.mu.Lock()
	a.closed = true
	if a.turnTracker.cancel != nil {
		a.turnTracker.cancel()
	}
	a.turnTracker.signalTurnDoneLocked()
	r := a.runner
	pb, localPerms := a.permissionBroker.takePermissionsForCancelLocked(r)
	a.runner = nil
	a.sessionConfig.mcpStatuses = nil
	a.mu.Unlock()
	cancelPermissionsUnlocked(pb, localPerms)
	if r != nil {
		r.Close()
	}
}
