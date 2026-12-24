package runtime

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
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

type hostBridge struct {
	*agent.LocalHostEnv
	broker  *PermissionBroker
	onWrite func(out agent.WriteOutcome, agentName string)
}

func (h *hostBridge) WriteWorkspaceText(ctx context.Context, absPath, content, agentName string, cond agent.WriteCondition) (agent.WriteOutcome, error) {
	out, err := h.LocalHostEnv.WriteWorkspaceText(ctx, absPath, content, agentName, cond)
	if err == nil && !cond.AllowOutsideWorkspace && h.onWrite != nil {
		h.onWrite(out, agentName)
	}
	return out, err
}

func (h *hostBridge) RequestPermission(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
	return h.broker.Request(ctx, req)
}

type subscriber struct {
	ch      chan RuntimeEvent
	dropped atomic.Uint64
	closed  bool
}

// Session is the unified Native Agent execution runtime shared by standalone
// CLI, dodo-agent, the public Go Agent SDK, and Workbench Core.
type Session struct {
	instanceID    string
	workspaceRoot string
	configDir     string
	sessionDir    string
	providerID    string
	model         string
	hostCaps      HostCapabilities

	sess            *harness.Session
	registry        *tools.Registry
	localHost       *agent.LocalHostEnv
	ownedBackend    workspace.Backend
	broker          *PermissionBroker
	providerFactory ProviderFactory
	onEvent         func(RuntimeEvent)

	mu            sync.Mutex
	closed        bool
	activeTurn    bool
	activeTurnID  string
	turnCancel    context.CancelFunc
	turnDone      chan struct{}
	turnSeq       uint64
	state         string
	lastError     string
	activeTextBuf strings.Builder
	goalState     *harness.GoalState
	loopState     *harness.LoopState
	loopCtrl      *loopController

	seq        atomic.Uint64
	subMu      sync.Mutex
	subsClosed bool
	subs       map[uint64]*subscriber
	subID      uint64
}

// InspectCapabilities returns the standalone/host capability report for opts
// without requiring an LLM provider to be configured.
func InspectCapabilities(opts Options) Capabilities {
	ws, _ := resolveWorkspaceDir(opts.WorkspaceRoot)
	na := opts.Config
	if strings.TrimSpace(opts.Mode) != "" {
		na.DefaultMode = strings.TrimSpace(opts.Mode)
	}
	readOnly := opts.ReadOnly
	if !opts.Interactive {
		readOnly = readOnly || !config.IsWritableMode(na.EffectiveMode())
	}
	registry := tools.DefaultRegistry()
	if opts.Host.InboxHandler == nil {
		registry.Unregister("Inbox")
	}
	for _, t := range opts.Host.DeferredTools {
		if t != nil {
			registry.RegisterDeferred(t)
		}
	}
	for _, t := range opts.Host.ActiveTools {
		if t != nil {
			registry.Register(t)
		}
	}
	for _, name := range opts.Host.ActiveDeferredNames {
		if strings.TrimSpace(name) != "" {
			registry.ActivateDeferred(name)
		}
	}
	if len(na.MCPServers) > 0 && !registry.IsDeferred("mcp_tool_search") && na.EffectiveMCPDeferredLoading() != "never" {
		registry.ActivateDeferred("mcp_call")
	}
	activeTools, deferredTools := registry.ToolNames()
	return Capabilities{
		WorkspaceRoot:     ws,
		Mode:              na.EffectiveMode(),
		ProviderID:        strings.TrimSpace(opts.ProviderID),
		Model:             strings.TrimSpace(opts.Model),
		AvailableTools:    activeTools,
		DeferredTools:     deferredTools,
		SupportedRunModes: []string{"single_turn", "conversation", "goal", "loop"},
		Host: HostCapabilities{
			Inbox:         opts.Host.InboxHandler != nil,
			Group:         opts.Host.HasGroup,
			Orchestration: opts.Host.HasOrch,
			ReviewHook:    opts.Host.OnWrite != nil,
			Interactive:   opts.Interactive,
			ReadOnly:      readOnly,
			AutoApprove:   opts.AutoApprove,
		},
	}
}

// NewSession creates a fresh Native Agent runtime session with its own
// execution InstanceID and empty permission approval cache.
func NewSession(opts Options) (*Session, error) {
	return openSession(opts, false)
}

// ResumeSession resumes a persisted Native Agent session by ID.
// It always creates a new execution InstanceID and a fresh PermissionBroker
// with empty allow_always memory so old approvals are never reused on resume.
func ResumeSession(opts Options, sessionID string) (*Session, error) {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return nil, errors.New("session ID is required to resume")
	}
	opts.SessionID = sessionID
	return openSession(opts, true)
}

// ListSessions returns saved Native Agent sessions for workspaceRoot.
func ListSessions(sessionDir, workspaceRoot string, limit int) ([]harness.SessionSummary, error) {
	ws, err := resolveWorkspaceDir(workspaceRoot)
	if err != nil {
		return nil, err
	}
	return harness.ListWorkspaceSessions(sessionDir, ws, limit)
}

func resolveWorkspaceDir(ws string) (string, error) {
	ws = strings.TrimSpace(ws)
	if ws == "" {
		cwd, err := os.Getwd()
		if err != nil {
			return "", err
		}
		ws = cwd
	}
	if abs, err := filepath.Abs(ws); err == nil {
		ws = abs
	}
	return filepath.Clean(ws), nil
}

func openSession(opts Options, mustExist bool) (*Session, error) {
	if opts.AutoApprove && opts.DenyAll {
		return nil, errors.New("autoApprove and denyAll are mutually exclusive")
	}
	ws, err := resolveWorkspaceDir(opts.WorkspaceRoot)
	if err != nil {
		return nil, err
	}
	if mustExist {
		exists, err := harness.SessionExists(opts.SessionDir, ws, opts.SessionID)
		if err != nil {
			return nil, err
		}
		if !exists {
			return nil, fmt.Errorf("session %q not found", opts.SessionID)
		}
	}

	na := opts.Config
	if strings.TrimSpace(opts.Mode) != "" {
		na.DefaultMode = strings.TrimSpace(opts.Mode)
	}
	var resolved ResolvedProviders
	if opts.Provider != nil {
		provID := strings.TrimSpace(opts.ProviderID)
		if provID == "" {
			provID = opts.Provider.ID()
		}
		if provID == "" {
			provID = "custom"
		}
		model := strings.TrimSpace(opts.Model)
		if model == "" {
			model = strings.TrimSpace(na.DefaultModel)
		}
		if model == "" {
			model = "custom-model"
		}
		resolved = ResolvedProviders{
			PrimaryID:  provID,
			PrimaryCfg: opts.ProviderCfg,
			Primary:    opts.Provider,
			Model:      model,
		}
	} else {
		resolved, err = ResolveProviders(ProviderResolveOptions{
			NativeConfig:     na,
			Secrets:          opts.Secrets,
			OverrideProvider: opts.ProviderID,
			OverrideModel:    opts.Model,
			StrictOverride:   opts.StrictProviderSelect,
			Factory:          opts.ProviderFactory,
		})
		if err != nil {
			return nil, err
		}
	}

	backend := opts.Backend
	var ownedBackend workspace.Backend
	if backend == nil {
		if opts.ToolResolver != nil {
			ownedBackend = workspace.NewLocalBackendWithResolver(opts.ToolResolver)
		} else {
			ownedBackend = workspace.NewLocalBackend()
		}
		backend = ownedBackend
	}

	readOnly := opts.ReadOnly
	if !opts.Interactive {
		readOnly = readOnly || !config.IsWritableMode(na.EffectiveMode())
	}
	localHost := agent.NewLocalHostEnvWithBackend(ws, readOnly, opts.AutoApprove, backend)
	localHost.SetSecretEnv(agent.ProviderSecretEnvNames(na))
	localHost.ExtraEnv = append([]string(nil), opts.Host.ExtraEnv...)
	localHost.OnCommandPID = opts.Host.OnCommandPID

	instID := newInstanceID()
	s := &Session{
		instanceID:      instID,
		workspaceRoot:   ws,
		configDir:       opts.ConfigDir,
		sessionDir:      opts.SessionDir,
		providerID:      resolved.PrimaryID,
		model:           resolved.Model,
		localHost:       localHost,
		ownedBackend:    ownedBackend,
		providerFactory: opts.ProviderFactory,
		onEvent:         opts.OnEvent,
		state:           "ready",
		subs:            make(map[uint64]*subscriber),
	}

	permTimeout := opts.PermissionTimeout
	if permTimeout <= 0 && opts.Interactive {
		if sec := na.EffectivePermissionTimeoutSec(); sec > 0 {
			permTimeout = time.Duration(sec) * time.Second
		}
	}
	s.broker = NewPermissionBroker(PermissionBrokerOptions{
		InstanceID:     instID,
		AutoApprove:    opts.AutoApprove,
		DenyAll:        opts.DenyAll,
		NonInteractive: !opts.Interactive,
		Timeout:        permTimeout,
		PolicyFn:       opts.PermissionFn,
		OnRequest: func(req PermissionRequest) {
			cp := req
			s.publish(RuntimeEvent{
				Kind:       EventPermissionRequested,
				Permission: &cp,
			})
		},
		OnResolved: func(res PermissionResolution) {
			cp := res
			s.publish(RuntimeEvent{
				Kind:       EventPermissionResolved,
				Resolution: &cp,
			})
		},
	})

	registry := tools.DefaultRegistry()
	if opts.Host.InboxHandler == nil {
		// Prevent standalone/SDK sessions from leaking parent workbench DODO_INBOX_FILE.
		registry.Unregister("Inbox")
	}
	for _, t := range opts.Host.DeferredTools {
		if t != nil {
			registry.RegisterDeferred(t)
		}
	}
	for _, t := range opts.Host.ActiveTools {
		if t != nil {
			registry.Register(t)
		}
	}
	for _, name := range opts.Host.ActiveDeferredNames {
		if strings.TrimSpace(name) != "" {
			registry.ActivateDeferred(name)
		}
	}
	s.registry = registry
	s.hostCaps = HostCapabilities{
		Inbox:         opts.Host.InboxHandler != nil,
		Group:         opts.Host.HasGroup,
		Orchestration: opts.Host.HasOrch,
		ReviewHook:    opts.Host.OnWrite != nil,
		Interactive:   opts.Interactive,
		ReadOnly:      readOnly,
		AutoApprove:   opts.AutoApprove,
	}

	bridge := &hostBridge{
		LocalHostEnv: localHost,
		broker:       s.broker,
		onWrite:      opts.Host.OnWrite,
	}

	agentName := strings.TrimSpace(opts.AgentName)
	if agentName == "" {
		agentName = config.NativeAgentID
	}
	wsMCPTrusted := opts.TrustWorkspaceMCP || config.IsLocalFolderTrusted(opts.TrustedFolders, ws)
	hs, err := harness.NewSession(harness.Options{
		StreamOutput:        opts.StreamOutput,
		Interactive:         opts.Interactive,
		Registry:            registry,
		AgentName:           agentName,
		WorkspaceKey:        ws,
		SessionID:           opts.SessionID,
		SessionDir:          opts.SessionDir,
		CheckpointDir:       opts.CheckpointDir,
		ScratchDir:          opts.ScratchDir,
		ConfigDir:           opts.ConfigDir,
		Config:              na,
		MCPSecrets:          opts.MCPSecrets,
		WorkspaceMCPTrusted: wsMCPTrusted,
		ProviderID:          resolved.PrimaryID,
		ProviderCfg:         resolved.PrimaryCfg,
		Provider:            resolved.Primary,
		Model:               resolved.Model,
		SubagentProvider:    resolved.SubagentProvider,
		SubagentModel:       resolved.SubagentModel,
		CompactionProvider:  resolved.CompactionProv,
		CompactionModel:     resolved.CompactionModel,
		CompactionProvCfg:   resolved.CompactionProvCfg,
		Fallbacks:           resolved.Fallbacks,
		Host:                bridge,
		InboxHandler:        opts.Host.InboxHandler,
		OnEvent:             s.handleHarnessEvent,
	})
	if err != nil {
		s.broker.Close()
		if ownedBackend != nil {
			ownedBackend.Close()
		}
		return nil, err
	}
	if !registry.IsDeferred("mcp_tool_search") && na.EffectiveMCPDeferredLoading() != "never" {
		registry.ActivateDeferred("mcp_call")
	}
	if opts.StaticSystemExtension != "" {
		hs.SetStaticSystemExtension(opts.StaticSystemExtension)
	}
	if opts.CompactionFocus != "" {
		hs.SetCompactionFocus(opts.CompactionFocus)
	}
	if opts.MessageCacheTTL != "" {
		hs.SetMessageCacheTTL(opts.MessageCacheTTL)
	}
	if opts.Host.MCPHTTPTransport != nil {
		hs.SetMCPHTTPTransport(opts.Host.MCPHTTPTransport)
	}
	s.sess = hs
	if opts.Host.ConnectMCPAsync {
		s.ConnectMCPServersAsync()
	}
	if opts.Host.WarmupAsync {
		s.WarmupAsync()
	}
	return s, nil
}

// InstanceID returns the unique execution instance ID of this session.
func (s *Session) InstanceID() string { return s.instanceID }

// SessionID returns the persisted conversation session ID.
func (s *Session) SessionID() string {
	if s == nil || s.sess == nil {
		return ""
	}
	return s.sess.SessionID()
}

// HarnessSession exposes the underlying harness session for internal callers
// (such as workbench MCP reconciliation and rewind checkpoints).
func (s *Session) HarnessSession() *harness.Session { return s.sess }

// Registry returns the tool registry bound to this session.
func (s *Session) Registry() *tools.Registry { return s.registry }

// Broker returns the instance-scoped PermissionBroker.
func (s *Session) Broker() *PermissionBroker { return s.broker }

// Capabilities returns the explicit tool, run-mode, and host capability report
// available before or during execution.
func (s *Session) Capabilities() Capabilities {
	var activeTools, deferredTools []string
	if s.registry != nil {
		activeTools, deferredTools = s.registry.ToolNames()
	}
	sort.Strings(activeTools)
	sort.Strings(deferredTools)
	mode := ""
	if s.sess != nil {
		mode = s.sess.Mode()
	}
	s.mu.Lock()
	provID := s.providerID
	mod := s.model
	s.mu.Unlock()
	return Capabilities{
		InstanceID:        s.instanceID,
		SessionID:         s.SessionID(),
		WorkspaceRoot:     s.workspaceRoot,
		Mode:              mode,
		ProviderID:        provID,
		Model:             mod,
		AvailableTools:    activeTools,
		DeferredTools:     deferredTools,
		SupportedRunModes: []string{"single_turn", "conversation", "goal", "loop"},
		Host:              s.hostCaps,
	}
}

// Snapshot returns a thread-safe, read-only point-in-time session view.
func (s *Session) Snapshot() SessionSnapshot {
	s.mu.Lock()
	active := s.activeTurn
	turnID := s.activeTurnID
	state := s.state
	lastErr := s.lastError
	provID := s.providerID
	mod := s.model
	s.mu.Unlock()

	var usage llm.Usage
	mode := ""
	if s.sess != nil {
		tot, _, _ := s.sess.Telemetry()
		usage = tot
		mode = s.sess.Mode()
	}
	return SessionSnapshot{
		InstanceID:         s.instanceID,
		SessionID:          s.SessionID(),
		WorkspaceRoot:      s.workspaceRoot,
		ProviderID:         provID,
		Model:              mod,
		Mode:               mode,
		ActiveTurn:         active,
		ActiveTurnID:       turnID,
		State:              state,
		PendingPermissions: s.broker.Pending(),
		Usage:              usage,
		LastError:          lastErr,
		Capabilities:       s.Capabilities(),
	}
}

// Subscribe opens a bounded, non-blocking event stream. Slow subscribers never
// block agent execution or Close(); overflowing events increment Dropped on the
// next delivered event.
func (s *Session) Subscribe(bufSize int) (<-chan RuntimeEvent, func()) {
	if bufSize <= 0 {
		bufSize = 64
	}
	sub := &subscriber{ch: make(chan RuntimeEvent, bufSize)}
	s.subMu.Lock()
	if s.subsClosed {
		sub.closed = true
		close(sub.ch)
		s.subMu.Unlock()
		return sub.ch, func() {}
	}
	s.subID++
	id := s.subID
	s.subs[id] = sub
	s.subMu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			s.subMu.Lock()
			if cur, ok := s.subs[id]; ok {
				delete(s.subs, id)
				cur.closed = true
				close(cur.ch)
			}
			s.subMu.Unlock()
		})
	}
	return sub.ch, cancel
}

func (s *Session) publish(ev RuntimeEvent) {
	ev.Seq = s.seq.Add(1)
	ev.InstanceID = s.instanceID
	ev.SessionID = s.SessionID()
	if ev.TurnID == "" {
		s.mu.Lock()
		ev.TurnID = s.activeTurnID
		s.mu.Unlock()
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now()
	}
	if s.onEvent != nil {
		s.onEvent(ev)
	}
	s.subMu.Lock()
	for _, sub := range s.subs {
		if sub.closed {
			continue
		}
		evCopy := ev
		if dropped := sub.dropped.Swap(0); dropped > 0 {
			evCopy.Dropped = dropped
		}
		select {
		case sub.ch <- evCopy:
		default:
			sub.dropped.Add(evCopy.Dropped + 1)
		}
	}
	s.subMu.Unlock()
}

func (s *Session) handleHarnessEvent(ev harness.Event) {
	s.mu.Lock()
	switch ev.Kind {
	case harness.EventStepReset:
		s.activeTextBuf.Reset()
	case harness.EventGoalUpdate:
		if ev.Goal != nil {
			s.goalState = cloneGoalState(ev.Goal)
		}
	case harness.EventTextDelta:
		if ev.Text != "" {
			// Cap in-memory buffer so long Goal/Loop runs cannot grow unboundedly.
			if s.activeTextBuf.Len() < 1<<20 {
				s.activeTextBuf.WriteString(ev.Text)
			}
		}
	}
	turnID := s.activeTurnID
	s.mu.Unlock()
	if turnID == "" {
		turnID = ev.TurnID
	}
	cp := ev
	s.publish(RuntimeEvent{
		TurnID:       turnID,
		Kind:         EventHarness,
		HarnessEvent: &cp,
	})
}

// PendingPermissions returns currently waiting approval requests.
func (s *Session) PendingPermissions() []PermissionRequest {
	return s.broker.Pending()
}

// ResolvePermission resolves a waiting tool approval request once and only once.
func (s *Session) ResolvePermission(permID string, decision PermissionDecision, actor string) PermissionResolution {
	return s.broker.Resolve(permID, decision, actor)
}

// SetMode changes the session permission/execution mode (auto|plan|ask|bypass).
func (s *Session) SetMode(mode string) error {
	s.mu.Lock()
	closed := s.closed
	s.mu.Unlock()
	if closed || s.sess == nil {
		return errors.New("session is closed")
	}
	return s.sess.SetMode(mode)
}

// Cancel interrupts the active turn and cancels waiting permission prompts.
func (s *Session) Cancel() {
	s.broker.CancelAll("client:cancel")
	s.mu.Lock()
	cancel := s.turnCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// Close cancels any running work, waits for active turns to unwind, closes the
// underlying harness session, releases owned backends, and closes subscribers.
func (s *Session) Close() error {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return nil
	}
	s.closed = true
	s.state = "closed"
	cancel := s.turnCancel
	turnDone := s.turnDone
	lc := s.loopCtrl
	s.mu.Unlock()

	if lc != nil {
		lc.cancel()
	}
	s.broker.Close()
	if cancel != nil {
		cancel()
	}
	if lc != nil {
		<-lc.done
	}
	if turnDone != nil {
		<-turnDone
	}
	s.publish(RuntimeEvent{Kind: EventSessionClosed})

	if s.sess != nil {
		s.sess.Close()
	}
	if s.ownedBackend != nil {
		s.ownedBackend.Close()
	}
	s.subMu.Lock()
	s.subsClosed = true
	for id, sub := range s.subs {
		if !sub.closed {
			sub.closed = true
			close(sub.ch)
		}
		delete(s.subs, id)
	}
	s.subMu.Unlock()
	return nil
}
