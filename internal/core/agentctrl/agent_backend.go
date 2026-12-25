package agentctrl

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/contract"
	"dodo/internal/config"
)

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
	return ResolveDefaultAgentBackend()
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
		Name: "none",
		Kind: "none",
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
	orchTools := append([]AgentHostTool(nil), a.orchestrationTools...)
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
					rev.RecordWriteOutcome(out, agentName)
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

// OpenDetachedSession opens a backend AgentSession configured with this
// controller's current tool scope and host adapters without installing it.
// Callers own closing the returned session.
func (a *AgentController) OpenDetachedSession(ctx context.Context, sessionID string) (AgentSession, error) {
	init, err := a.openBackendRunner(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return init.runner.sess, nil
}

// OpenAndInstallSession opens a backend AgentSession and installs it as this
// controller's active runner.
func (a *AgentController) OpenAndInstallSession(ctx context.Context, sessionID string) (AgentSession, error) {
	init, err := a.openBackendRunner(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if !a.installBackendRunner(ctx, init, nil) {
		return nil, fmt.Errorf("agent controller is closed or cancelled")
	}
	return init.runner.sess, nil
}
