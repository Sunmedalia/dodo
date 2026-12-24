package core

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"strings"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/contract"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
	"dodo/internal/workspace"
)

// AgentBackendCapabilities declares what an Agent execution backend supports so
// workbench UI, orchestration, and review never assume unsupported capabilities
// on mock or external CLI backends.
type AgentBackendCapabilities struct {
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

// ExternalCLIBackendCapabilities returns honest capability declarations for
// external CLI agents hosted inside workbench terminals.
func ExternalCLIBackendCapabilities(agentID string) AgentBackendCapabilities {
	id := strings.ToLower(strings.TrimSpace(agentID))
	caps := AgentBackendCapabilities{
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

// AgentBackendEvent is a harness-free event emitted by a pluggable AgentSession.
type AgentBackendEvent struct {
	Kind                  string // "text_delta" | "thinking_delta" | "thinking_start" | "thinking_done" | "tool_start" | "tool_update" | "tool_done" | "turn_start" | "turn_done" | "step_reset" | "subagent_start" | "subagent_done" | "plan_update" | "goal_update" | "loop_update" | "mode_changed" | "effort_changed" | "mcp_status_changed" | "user_message_injected" | "verification" | "compacted" | "usage" | "system" | "error" | "permission_requested" | "permission_resolved"
	TurnID                string
	MessageID             string
	Text                  string
	ToolCallID            string
	ToolName              string
	Title                 string
	Detail                string
	TermTail              string
	RawInput              json.RawMessage
	Diffs                 []tools.FileDiff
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
	MCPServers            []tools.MCPServerStatus
	Permission            *PendingPermission
	PermissionResolution  *PermissionResolveResult
}

// AgentSessionCallbacks bridges a pluggable AgentSession back into Workbench
// Core (transcript rendering, interactive permissions, and ReviewController).
type AgentSessionCallbacks struct {
	OnEvent      func(AgentBackendEvent)
	OnPermission func(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error)
	OnWrite      func(out agent.WriteOutcome, agentName string)
}

// AgentSessionRequest configures opening or resuming a session on an AgentBackend.
type AgentSessionRequest struct {
	WorkspaceRoot    string
	SessionID        string
	Mode             string
	ModelOverridden  bool
	OverrideProvider string
	OverrideModel    string
	Config           config.Config
	Backend          workspace.Backend
	Host             AgentHostAdapters
	Callbacks        AgentSessionCallbacks
}

// AgentSession is the execution session contract consumed by AgentController
// when backed by a pluggable AgentBackend (mock, native runtime, or adapter).
type AgentSession interface {
	SessionID() string
	Mode() string
	Send(ctx context.Context, prompt string, focusPaths []string) error
	Cancel()
	SetMode(mode string) error
	Rewind(ctx context.Context, checkpointID string) (string, error)
	Compact(ctx context.Context, focus string) (string, error)
	Capabilities() AgentBackendCapabilities
	Close()
}

// AgentBackend decouples Workbench Core from any concrete Native Agent
// implementation so workspace, orchestration, approval, and review tests can
// swap in a mock backend without real models or harness internals.
type AgentBackend interface {
	ID() string
	Capabilities() AgentBackendCapabilities
	OpenSession(ctx context.Context, req AgentSessionRequest) (AgentSession, error)
	SessionExists(workspaceRoot, sessionID string) (bool, error)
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

func cloneAgentBackendMap(in map[string]AgentBackend) map[string]AgentBackend {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]AgentBackend, len(in))
	for k, v := range in {
		if v == nil {
			continue
		}
		out[strings.ToLower(strings.TrimSpace(k))] = v
	}
	return out
}

// AgentBackendFor returns the registered AgentBackend for agentID (defaulting
// to the native AgentBackend for "dodo"/"" or matching an external CLI adapter).
func (m *WorkspaceManager) AgentBackendFor(agentID string) AgentBackend {
	if m == nil {
		return nil
	}
	id := strings.ToLower(strings.TrimSpace(agentID))
	m.mu.RLock()
	defer m.mu.RUnlock()
	if id == "" || id == config.NativeAgentID {
		if m.agentBackend != nil {
			return m.agentBackend
		}
		return resolveDefaultAgentBackend()
	}
	if b, ok := m.externalAgents[id]; ok && b != nil {
		return b
	}
	return nil
}

// AgentCapabilitiesFor returns honest AgentBackendCapabilities for agentID.
func (m *WorkspaceManager) AgentCapabilitiesFor(agentID string) AgentBackendCapabilities {
	if b := m.AgentBackendFor(agentID); b != nil {
		return b.Capabilities()
	}
	id := strings.ToLower(strings.TrimSpace(agentID))
	if id == "" || id == config.NativeAgentID {
		return AgentBackendCapabilities{
			Name:                    config.NativeAgentID,
			Kind:                    "native",
			SupportsResume:          true,
			SupportsApproval:        true,
			SupportsRewind:          true,
			SupportsCompact:         true,
			SupportsGoal:            true,
			SupportsLoop:            true,
			SupportsStreamingEvents: true,
		}
	}
	return ExternalCLIBackendCapabilities(id)
}

func newControllerInstanceID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "cinst_" + hex.EncodeToString(b[:])
}

type customBackendRunner struct {
	sess AgentSession
	ctrl *AgentController
}

func (r *customBackendRunner) Send(ctx context.Context, prompt string, focusPaths []string) error {
	return r.sess.Send(ctx, prompt, focusPaths)
}

func (r *customBackendRunner) SendWithOptions(ctx context.Context, prompt string, opts contract.PromptOptions) error {
	if rich, ok := r.sess.(RichTurnSession); ok {
		return rich.SendWithOptions(ctx, prompt, opts)
	}
	return r.sess.Send(ctx, prompt, opts.FocusPaths)
}

func (r *customBackendRunner) SendWithImages(ctx context.Context, prompt string, focusPaths []string, images []ImageAttachment) error {
	if rich, ok := r.sess.(RichTurnSession); ok {
		return rich.SendWithOptions(ctx, prompt, contract.PromptOptions{
			FocusPaths: focusPaths,
			Images:     imageAttachmentsToParts(images),
		})
	}
	return r.sess.Send(ctx, prompt, focusPaths)
}

func (r *customBackendRunner) Cancel() { r.sess.Cancel() }

func (r *customBackendRunner) SetMode(mode string) error { return r.sess.SetMode(mode) }

func (r *customBackendRunner) Rewind(ctx context.Context, checkpointID string) (string, error) {
	return r.sess.Rewind(ctx, checkpointID)
}

func (r *customBackendRunner) Compact(ctx context.Context, focus string) (string, error) {
	return r.sess.Compact(ctx, focus)
}

func (r *customBackendRunner) Close() { r.sess.Close() }

// SetAgentBackend injects a pluggable AgentBackend into this AgentController.
func (a *AgentController) SetAgentBackend(b AgentBackend) {
	if a == nil {
		return
	}
	var id, modelName, kind string
	if b != nil {
		id = strings.TrimSpace(b.ID())
		caps := b.Capabilities()
		modelName = strings.TrimSpace(caps.Name)
		kind = strings.TrimSpace(caps.Kind)
	}
	a.mu.Lock()
	a.agentBackend = b
	if b != nil && kind != "native" {
		if id != "" {
			a.providerID = id
		}
		if modelName != "" {
			a.model = modelName
		}
	} else {
		pid, _, mod := config.ResolveActiveNativeProvider(a.cfg.NativeAgent, a.cfg.AgentSecrets)
		a.providerID = pid
		a.model = mod
	}
	a.mu.Unlock()
}

func (a *AgentController) activeAgentBackendLocked() AgentBackend {
	if a.agentBackend != nil {
		return a.agentBackend
	}
	return resolveDefaultAgentBackend()
}

// BackendCapabilities returns the declared capabilities of this controller's
// active execution backend.
func (a *AgentController) BackendCapabilities() AgentBackendCapabilities {
	if a == nil {
		return AgentBackendCapabilities{}
	}
	a.mu.RLock()
	b := a.activeAgentBackendLocked()
	curRunner := a.runner
	hasInbox := a.inboxHandler != nil
	hasGroup := a.toolScopeGroupMember
	hasOrch := a.toolScopeDispatchedWorker || len(a.orchestrationTools) > 0
	a.mu.RUnlock()
	if cr, ok := curRunner.(*customBackendRunner); ok && cr != nil && cr.sess != nil {
		return cr.sess.Capabilities()
	}
	if b != nil {
		caps := b.Capabilities()
		if caps.Kind == "native" {
			caps.HostInbox = hasInbox
			caps.HostGroup = hasGroup
			caps.HostOrchestration = hasOrch
		}
		return caps
	}
	return AgentBackendCapabilities{
		Name:                    config.NativeAgentID,
		Kind:                    "native",
		SupportsResume:          true,
		SupportsApproval:        true,
		SupportsRewind:          true,
		SupportsCompact:         true,
		SupportsGoal:            true,
		SupportsLoop:            true,
		SupportsStreamingEvents: true,
		HostInbox:               hasInbox,
		HostGroup:               hasGroup,
		HostOrchestration:       hasOrch,
	}
}

// InstanceID returns the current execution instance identifier for permission scoping.
func (a *AgentController) InstanceID() string {
	if a == nil {
		return ""
	}
	a.mu.RLock()
	cr, _ := a.runner.(*customBackendRunner)
	inst := a.instanceID
	a.mu.RUnlock()
	if cr != nil && cr.sess != nil {
		if pb, ok := cr.sess.(PermissionBrokerSession); ok {
			if sid := pb.InstanceID(); sid != "" {
				return sid
			}
		}
	}
	return inst
}

// LookupResolvedPermission reports whether permID was already resolved on this
// controller instance so late replies from other clients can be deduplicated.
func (a *AgentController) LookupResolvedPermission(permID string) (PermissionResolveResult, bool) {
	if a == nil {
		return PermissionResolveResult{}, false
	}
	permID = strings.TrimSpace(permID)
	if permID == "" {
		return PermissionResolveResult{}, false
	}
	a.mu.RLock()
	cr, _ := a.runner.(*customBackendRunner)
	res, ok := a.resolvedPerms[permID]
	a.mu.RUnlock()
	if ok {
		return res, true
	}
	if cr != nil && cr.sess != nil {
		if pb, hasPB := cr.sess.(PermissionBrokerSession); hasPB {
			return pb.LookupResolvedPermission(permID)
		}
	}
	return PermissionResolveResult{}, false
}

// SessionExists reports whether sessionID exists in this controller's active
// execution backend.
func (a *AgentController) SessionExists(sessionID string) (bool, error) {
	if a == nil {
		return false, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false, nil
	}
	a.mu.RLock()
	b := a.activeAgentBackendLocked()
	root := a.root
	a.mu.RUnlock()
	if b == nil {
		return false, fmt.Errorf("agent backend is not configured")
	}
	return b.SessionExists(root, sessionID)
}

type backendRunnerInit struct {
	runner     *customBackendRunner
	cfgVersion uint64
	providerID string
	model      string
	mode       string
	effort     string
}

func (a *AgentController) openBackendRunner(ctx context.Context, sessionID string) (backendRunnerInit, error) {
	a.mu.RLock()
	b := a.activeAgentBackendLocked()
	initVer := a.cfgVersion
	root := a.root
	mode := a.mode
	modelOverridden := a.modelOverridden
	overrideProv := a.providerID
	overrideModel := a.model
	cfg := a.cfg
	wsBackend := a.backend
	rev := a.review
	inboxHandler := a.inboxHandler
	orchTools := append([]tools.Tool(nil), a.orchestrationTools...)
	scope := AgentToolScope{
		IsGroupMember:      a.toolScopeGroupMember,
		IsGroupAdmin:       a.toolScopeGroupAdmin,
		IsDispatchedWorker: a.toolScopeDispatchedWorker,
	}
	muxEnv := append([]string(nil), a.muxEnv...)
	onCommandPID := a.onCommandPID
	staticExt := a.staticSystemExt
	compFocus := a.compactionFocus
	msgTTL := a.messageCacheTTL
	mcpRT := a.mcpHTTPTransport
	factory := a.providerFactory
	a.mu.RUnlock()

	if b == nil {
		return backendRunnerInit{}, fmt.Errorf("agent backend is not configured")
	}
	if !scope.IsDispatchedWorker && envVarValue(muxEnv, "DODO_DISPATCH_ID") != "" {
		scope.IsDispatchedWorker = true
	}
	sess, err := b.OpenSession(ctx, AgentSessionRequest{
		WorkspaceRoot:    root,
		SessionID:        sessionID,
		Mode:             mode,
		ModelOverridden:  modelOverridden,
		OverrideProvider: overrideProv,
		OverrideModel:    overrideModel,
		Config:           cfg,
		Backend:          wsBackend,
		Host: AgentHostAdapters{
			InboxHandler:          inboxHandler,
			OrchestrationTools:    orchTools,
			ToolScope:             scope,
			ExtraEnv:              muxEnv,
			OnCommandPID:          onCommandPID,
			StaticSystemExtension: staticExt,
			CompactionFocus:       compFocus,
			MessageCacheTTL:       msgTTL,
			MCPHTTPTransport:      mcpRT,
			ProviderFactory:       factory,
			ConnectMCPAsync:       true,
			WarmupAsync:           true,
		},
		Callbacks: AgentSessionCallbacks{
			OnEvent: a.handleBackendEvent,
			OnPermission: func(pctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
				return a.requestPermission(pctx, req)
			},
			OnWrite: func(out agent.WriteOutcome, agentName string) {
				if rev != nil {
					rev.recordWrite(out, agentName)
				}
			},
		},
	})
	if err != nil {
		return backendRunnerInit{}, err
	}
	provID := overrideProv
	mod := overrideModel
	effort := cfg.NativeAgent.ReasoningEffort
	if cs, ok := sess.(ConfigurableSession); ok {
		if pid := cs.ProviderID(); pid != "" {
			provID = pid
		}
		if m := cs.Model(); m != "" {
			mod = m
		}
		if e := cs.ReasoningEffort(); e != "" {
			effort = e
		}
	} else if b.Capabilities().Kind != "native" {
		if id := strings.TrimSpace(b.ID()); id != "" {
			provID = id
		}
		if name := strings.TrimSpace(b.Capabilities().Name); name != "" {
			mod = name
		}
	}
	effMode := mode
	if sm := strings.TrimSpace(sess.Mode()); sm != "" {
		effMode = sm
	}
	return backendRunnerInit{
		runner:     &customBackendRunner{sess: sess, ctrl: a},
		cfgVersion: initVer,
		providerID: provID,
		model:      mod,
		mode:       effMode,
		effort:     effort,
	}, nil
}
