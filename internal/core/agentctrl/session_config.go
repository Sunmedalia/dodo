package agentctrl

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"sync/atomic"

	"dodo/internal/agent/contract"
	"dodo/internal/agentport"
	"dodo/internal/config"
)

// sessionConfig owns provider/model/mode/tools/backend/hooks/MCP configuration
// state, config version tracking, and cached model metadata resolution.
//
// All *Locked methods require the caller to hold c.ctrl.mu.
type sessionConfig struct {
	ctrl                      *AgentController
	cfg                       config.Config
	agentID                   string
	agentName                 string
	isNative                  bool
	providerID                string
	model                     string
	mode                      string
	reasoningEffort           string
	modeOverridden            bool
	modelOverridden           bool
	pendingProviderRebuild    bool
	cfgVersion                uint64
	appliedCfgVersion         uint64
	modelMetaCache            atomic.Pointer[cachedAgentModelMeta]
	agentBackend              AgentBackend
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
}

func (c *sessionConfig) init(ctrl *AgentController, cfg config.Config) {
	c.ctrl = ctrl
	c.cfg = cfg
	c.agentID = config.NativeAgentID
	c.agentName = config.NativeAgentID
	c.isNative = true
	c.mode = cfg.NativeAgent.EffectiveMode()
	if c.mode == "" {
		c.mode = "auto"
	}
	c.reasoningEffort = cfg.NativeAgent.ReasoningEffort
	pid, _, mod := config.ResolveActiveNativeProvider(cfg.NativeAgent, cfg.AgentSecrets)
	c.providerID = pid
	c.model = mod
}

func (c *sessionConfig) activeAgentBackendLocked() AgentBackend {
	if c.agentBackend != nil {
		return c.agentBackend
	}
	return ResolveDefaultAgentBackend()
}

func (c *sessionConfig) knownContextWindowFullLocked(providerID, modelID string, provCfg config.LLMProviderConfig, globalWindow, globalMaxIn int) int {
	if b := c.activeAgentBackendLocked(); b != nil {
		if ecb, ok := b.(agentport.ExtendedCatalogBackend); ok {
			return ecb.KnownContextWindowFull(providerID, modelID, provCfg, globalWindow, globalMaxIn)
		}
		if cb, ok := b.(CatalogBackend); ok {
			return cb.KnownContextWindow(modelID, provCfg, globalWindow)
		}
	}
	return contract.KnownContextWindowFull(providerID, modelID, provCfg, globalWindow, globalMaxIn)
}

func (c *sessionConfig) resolveModelInfoFullLocked(providerID, modelID string, provCfg config.LLMProviderConfig, globalWindow, globalMaxIn, globalMaxOut int) contract.ModelInfo {
	if b := c.activeAgentBackendLocked(); b != nil {
		if ecb, ok := b.(agentport.ExtendedCatalogBackend); ok {
			return ecb.ResolveModelInfoFull(providerID, modelID, provCfg, globalWindow, globalMaxIn, globalMaxOut)
		}
		if cb, ok := b.(CatalogBackend); ok {
			return cb.ResolveModelInfoWithOverrides(modelID, provCfg, globalWindow, globalMaxOut)
		}
	}
	return contract.ResolveModelInfoFull(providerID, modelID, provCfg, globalWindow, globalMaxIn, globalMaxOut)
}

func (c *sessionConfig) resolveKnownWindowForActiveModelLocked() int {
	provCfg, _ := c.cfg.NativeAgent.EffectiveProviderConfig(c.providerID)
	na := c.cfg.NativeAgent
	return c.knownContextWindowFullLocked(c.providerID, c.model, provCfg, na.ContextWindow, na.MaxInputTokens)
}

func (c *sessionConfig) resolveContextWindowForTelemetryLocked(contextWindow int) int {
	if contextWindow <= 0 && c.isNative && c.model != "" {
		return c.resolveKnownWindowForActiveModelLocked()
	}
	return contextWindow
}

func (c *sessionConfig) resolveModelMetaLocked(contextWindow int) (resolvedCtxWin, fallbackWindow int, hasPricing bool) {
	resolvedCtxWin = contextWindow
	if !c.isNative {
		return resolvedCtxWin, 0, false
	}
	if mc := c.modelMetaCache.Load(); mc != nil &&
		mc.cfgVersion == c.cfgVersion &&
		mc.providerID == c.providerID &&
		mc.model == c.model &&
		mc.contextWindow == contextWindow {
		return mc.resolvedCtxWin, mc.fallbackWindow, mc.hasPricing
	}
	provCfg, _ := c.cfg.NativeAgent.EffectiveProviderConfig(c.providerID)
	na := c.cfg.NativeAgent
	info := c.resolveModelInfoFullLocked(c.providerID, c.model, provCfg, na.ContextWindow, na.MaxInputTokens, na.MaxOutputTokens)
	hasPricing = info.HasPricing()
	if resolvedCtxWin <= 0 && c.model != "" {
		resolvedCtxWin = c.knownContextWindowFullLocked(c.providerID, c.model, provCfg, na.ContextWindow, na.MaxInputTokens)
		if resolvedCtxWin <= 0 {
			fallbackWindow = info.ContextWindow
		}
	}
	c.modelMetaCache.Store(&cachedAgentModelMeta{
		cfgVersion:     c.cfgVersion,
		providerID:     c.providerID,
		model:          c.model,
		contextWindow:  contextWindow,
		resolvedCtxWin: resolvedCtxWin,
		fallbackWindow: fallbackWindow,
		hasPricing:     hasPricing,
	})
	return resolvedCtxWin, fallbackWindow, hasPricing
}

func (c *sessionConfig) permissionTimeoutSecLocked() int {
	timeoutSec := c.cfg.NativeAgent.EffectivePermissionTimeoutSec()
	if !c.isNative {
		if agCfg, ok := c.cfg.Agents[c.agentID]; ok {
			timeoutSec = agCfg.EffectivePermissionTimeoutSec()
		}
	}
	return timeoutSec
}

func (c *sessionConfig) effectiveToolScopeLocked() AgentToolScope {
	scope := AgentToolScope{
		IsGroupMember:      c.toolScopeGroupMember,
		IsGroupAdmin:       c.toolScopeGroupAdmin,
		IsDispatchedWorker: c.toolScopeDispatchedWorker,
	}
	if !scope.IsDispatchedWorker && envVarValue(c.muxEnv, "DODO_DISPATCH_ID") != "" {
		scope.IsDispatchedWorker = true
	}
	return scope
}

func (c *sessionConfig) modelLabelLocked() string {
	if c.model != "" {
		return c.model
	}
	if c.providerID != "" {
		return c.providerID
	}
	return "unconfigured"
}

func (c *sessionConfig) needsRunnerConfigSyncLocked() bool {
	return c.pendingProviderRebuild || c.appliedCfgVersion != c.cfgVersion
}

func (c *sessionConfig) compactCallbacksLocked() (onGroupCompact, onFullCompact func()) {
	return c.onGroupCompact, c.onFullCompact
}

func (c *sessionConfig) resetBackendConfigTrackingLocked() {
	c.mcpStatuses = nil
	c.pendingProviderRebuild = false
	c.appliedCfgVersion = 0
}

func (c *sessionConfig) resetToNativeDefaultsLocked() {
	c.agentID = config.NativeAgentID
	c.agentName = config.NativeAgentID
	c.isNative = true
	if b := c.activeAgentBackendLocked(); b == nil || b.Capabilities().Kind == "native" {
		pid, _, mod := config.ResolveActiveNativeProvider(c.cfg.NativeAgent, c.cfg.AgentSecrets)
		c.providerID = pid
		c.model = mod
	}
	if c.mode == "" {
		c.mode = c.cfg.NativeAgent.EffectiveMode()
	}
	if c.mode == "" {
		c.mode = "auto"
	}
}

func (c *sessionConfig) setAgentBackend(b AgentBackend) {
	var id, modelName, kind string
	if b != nil {
		id = strings.TrimSpace(b.ID())
		caps := b.Capabilities()
		modelName = strings.TrimSpace(caps.Name)
		kind = strings.TrimSpace(caps.Kind)
	}
	c.ctrl.mu.Lock()
	c.agentBackend = b
	if b != nil && kind != "native" {
		if id != "" {
			c.providerID = id
		}
		if modelName != "" {
			c.model = modelName
		}
	} else {
		pid, _, mod := config.ResolveActiveNativeProvider(c.cfg.NativeAgent, c.cfg.AgentSecrets)
		c.providerID = pid
		c.model = mod
	}
	c.ctrl.mu.Unlock()
}

func (c *sessionConfig) backendCapabilities() AgentBackendCapabilities {
	c.ctrl.mu.RLock()
	b := c.activeAgentBackendLocked()
	curRunner := c.ctrl.runner
	hasInbox := c.inboxHandler != nil
	hasGroup := c.toolScopeGroupMember
	hasOrch := c.toolScopeDispatchedWorker || len(c.orchestrationTools) > 0
	c.ctrl.mu.RUnlock()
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

func (c *sessionConfig) configureGroupSession(staticExt, compactionFocus, messageCacheTTL string) bool {
	staticExt = strings.TrimSpace(staticExt)
	compactionFocus = strings.TrimSpace(compactionFocus)
	messageCacheTTL = strings.TrimSpace(messageCacheTTL)
	c.ctrl.mu.Lock()
	c.staticSystemExt = staticExt
	c.compactionFocus = compactionFocus
	c.messageCacheTTL = messageCacheTTL
	cr, _ := c.ctrl.runner.(*customBackendRunner)
	b := c.activeAgentBackendLocked()
	realNative := c.isNative && (b == nil || b.Capabilities().Kind == "native")
	c.ctrl.mu.Unlock()
	if cr != nil && cr.sess != nil {
		if cs, ok := cr.sess.(ConfigurableSession); ok {
			cs.SetStaticSystemExtension(staticExt)
			cs.SetCompactionFocus(compactionFocus)
			cs.SetMessageCacheTTL(messageCacheTTL)
		}
	}
	return realNative
}

func (c *sessionConfig) configureToolScope(isGroupMember, isGroupAdmin, isDispatchedWorker bool) {
	c.ctrl.mu.Lock()
	c.toolScopeGroupMember = isGroupMember
	c.toolScopeGroupAdmin = isGroupAdmin
	c.toolScopeDispatchedWorker = isDispatchedWorker
	cr, _ := c.ctrl.runner.(*customBackendRunner)
	c.ctrl.mu.Unlock()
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

// SetProviderFactory overrides LLM provider construction (primarily for deterministic unit tests).
func (c *sessionConfig) SetProviderFactory(fn ProviderFactoryFn) {
	c.ctrl.mu.Lock()
	c.providerFactory = fn
	c.ctrl.mu.Unlock()
}

// SetMCPHTTPTransport overrides the HTTP transport used by managed HTTP MCP servers (primarily for tests).
func (c *sessionConfig) SetMCPHTTPTransport(rt http.RoundTripper) {
	c.ctrl.mu.Lock()
	c.mcpHTTPTransport = rt
	cr, _ := c.ctrl.runner.(*customBackendRunner)
	c.ctrl.mu.Unlock()
	if cr != nil && cr.sess != nil {
		if ms, ok := cr.sess.(MCPSession); ok {
			ms.SetMCPHTTPTransport(rt)
		}
	}
}

// SetMuxHooks injects daemon/pane environment variables for child commands and
// installs an event callback for mux wait/subscribe consumers.
func (c *sessionConfig) SetMuxHooks(env []string, onEvent func(eventType, detail string)) {
	c.ctrl.mu.Lock()
	c.muxEnv = append([]string(nil), env...)
	c.onMuxEvent = onEvent
	if envVarValue(env, "DODO_DISPATCH_ID") != "" {
		c.toolScopeDispatchedWorker = true
	}
	cr, _ := c.ctrl.runner.(*customBackendRunner)
	scope := AgentToolScope{
		IsGroupMember:      c.toolScopeGroupMember,
		IsGroupAdmin:       c.toolScopeGroupAdmin,
		IsDispatchedWorker: c.toolScopeDispatchedWorker,
	}
	envCopy := append([]string(nil), c.muxEnv...)
	c.ctrl.mu.Unlock()
	if cr != nil && cr.sess != nil {
		if cs, ok := cr.sess.(ConfigurableSession); ok {
			cs.SetExtraEnv(envCopy)
			if scope.IsDispatchedWorker {
				cs.ActivateDeferredTools(ScopedDeferredToolNames(scope)...)
			}
		}
	}
}

// SetCommandPIDHook registers a callback invoked with the PID of each direct
// child command spawned by the native agent so the daemon can attribute peer
// Unix-socket RPCs to this pane even if DODO_PANE_UID/REF are unset.
func (c *sessionConfig) SetCommandPIDHook(fn func(pid int) func()) {
	c.ctrl.mu.Lock()
	c.onCommandPID = fn
	c.ctrl.mu.Unlock()
}

// SetInboxHandler binds the shared workbench inbox to this agent's native Inbox tool.
func (c *sessionConfig) SetInboxHandler(fn func(ctx context.Context, req agentport.InboxRequest) (string, error)) {
	c.ctrl.mu.Lock()
	c.inboxHandler = fn
	c.ctrl.mu.Unlock()
}

// SetNativeProviderModel validates the provider before changing selection and
// preserves native session history.
func (c *sessionConfig) SetNativeProviderModel(providerID, model string) error {
	providerID, model = strings.TrimSpace(providerID), strings.TrimSpace(model)
	c.ctrl.rebuildMu.Lock()
	defer c.ctrl.rebuildMu.Unlock()

	c.ctrl.mu.Lock()
	if c.ctrl.closed {
		c.ctrl.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if c.ctrl.turnTracker.turnActive || c.ctrl.switching {
		c.ctrl.mu.Unlock()
		return fmt.Errorf("wait for the current turn before changing models")
	}
	pc, ok := c.cfg.NativeAgent.EffectiveProviderConfig(providerID)
	if !ok || pc.Disabled || model == "" {
		c.ctrl.mu.Unlock()
		return fmt.Errorf("unavailable model or provider")
	}
	old := c.ctrl.runner
	cr, _ := old.(*customBackendRunner)
	var cs ConfigurableSession
	if cr != nil && cr.sess != nil {
		cs, _ = cr.sess.(ConfigurableSession)
	}
	cfgSnap := c.cfg
	cfgSnap.NativeAgent.DefaultProvider = providerID
	cfgSnap.NativeAgent.DefaultModel = model
	factorySnap := c.providerFactory
	backendSnap := c.activeAgentBackendLocked()
	c.ctrl.mu.Unlock()

	if cs != nil {
		if _, _, err := cs.SetProviderModel(providerID, model, cfgSnap, factorySnap); err != nil {
			return err
		}
	} else {
		key, _ := config.ResolveProviderAPIKey(providerID, pc, cfgSnap.AgentSecrets)
		expandedCfg := config.ExpandProviderConfigHeaders(pc, cfgSnap.AgentSecrets)
		if factorySnap != nil {
			if _, err := factorySnap(providerID, expandedCfg, key, ""); err != nil {
				return err
			}
		} else if cb, ok := backendSnap.(CatalogBackend); ok {
			if err := cb.ValidateProvider(providerID, expandedCfg, key, ""); err != nil {
				return err
			}
		} else {
			return fmt.Errorf("unavailable model or provider")
		}
	}

	c.ctrl.mu.Lock()
	if c.ctrl.closed {
		c.ctrl.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if c.ctrl.turnTracker.turnActive || c.ctrl.switching {
		c.ctrl.mu.Unlock()
		return fmt.Errorf("wait for the current turn before changing models")
	}
	var toClose Runner
	if cs == nil {
		if !c.isNative {
			c.mode = c.cfg.NativeAgent.EffectiveMode()
		}
		if c.ctrl.runner == old {
			toClose = old
			c.ctrl.runner = nil
			c.mcpStatuses = nil
			c.ctrl.turnTracker.resetUsageLocked()
		}
	}
	c.isNative = true
	c.agentID, c.agentName = config.NativeAgentID, config.NativeAgentID
	c.providerID, c.model = providerID, model
	c.modelOverridden = true
	c.cfg.NativeAgent.DefaultProvider, c.cfg.NativeAgent.DefaultModel = providerID, model
	c.ctrl.turnTracker.state, c.ctrl.turnTracker.lastError = "ready", ""
	c.ctrl.transcriptStore.appendSystemLocked("Model set to " + providerID + " / " + model)
	c.ctrl.mu.Unlock()
	if toClose != nil {
		toClose.Close()
	}
	c.ctrl.emitNotify()
	return nil
}

// CycleMode advances through auto -> plan -> ask -> bypass -> auto.
func (c *sessionConfig) CycleMode() (string, error) {
	c.ctrl.mu.RLock()
	cur := c.mode
	c.ctrl.mu.RUnlock()
	next := map[string]string{
		"auto":   "plan",
		"plan":   "ask",
		"ask":    "bypass",
		"bypass": "auto",
	}[cur]
	if next == "" {
		next = "auto"
	}
	return next, c.SetMode(next)
}

// SetMode updates the execution permission mode on the controller and live runner.
func (c *sessionConfig) SetMode(mode string) error {
	// Serialize the mode override with runner installation and config reload.
	c.ctrl.rebuildMu.Lock()
	defer c.ctrl.rebuildMu.Unlock()
	c.ctrl.mu.RLock()
	native, r := c.isNative, c.ctrl.runner
	c.ctrl.mu.RUnlock()
	if native {
		m, ok := config.NormalizeAgentMode(mode)
		if !ok || m == "" {
			return fmt.Errorf("unknown mode %q", mode)
		}
		mode = m
	}
	if r != nil {
		if err := r.SetMode(mode); err != nil {
			return err
		}
	}
	c.ctrl.mu.Lock()
	c.mode = mode
	c.modeOverridden = true
	c.ctrl.mu.Unlock()
	c.ctrl.emitNotify()
	return nil
}

// AutoVerify returns the active post-edit verification policy for this agent.
func (c *sessionConfig) AutoVerify() string {
	c.ctrl.mu.Lock()
	defer c.ctrl.mu.Unlock()
	return c.cfg.NativeAgent.EffectiveAutoVerify()
}

// SetAutoVerify updates the post-edit verification policy for the active native session.
func (c *sessionConfig) SetAutoVerify(policy string) error {
	norm, ok := config.NormalizeAutoVerify(policy)
	if !ok || norm == "" {
		return fmt.Errorf("invalid verify policy %q (expected off|on_failure|always)", policy)
	}
	c.ctrl.mu.Lock()
	c.cfg.NativeAgent.AutoVerify = norm
	prevVer := c.cfgVersion
	c.cfgVersion++
	cr, _ := c.ctrl.runner.(*customBackendRunner)
	if cr != nil && c.appliedCfgVersion == prevVer {
		c.appliedCfgVersion = c.cfgVersion
	}
	c.ctrl.mu.Unlock()
	if cr != nil && cr.sess != nil {
		if cs, ok := cr.sess.(ConfigurableSession); ok {
			cs.SetAutoVerify(norm)
		}
	}
	c.ctrl.emitNotify()
	return nil
}

// SetReasoningEffort updates reasoning effort for the native session.
func (c *sessionConfig) SetReasoningEffort(effort string) error {
	norm, ok := config.NormalizeReasoningEffort(effort)
	if !ok {
		return fmt.Errorf("invalid reasoning effort %q (expected off|low|medium|high|max)", effort)
	}
	c.ctrl.mu.Lock()
	c.reasoningEffort = norm
	c.cfg.NativeAgent.ReasoningEffort = norm
	prevVer := c.cfgVersion
	c.cfgVersion++
	cr, _ := c.ctrl.runner.(*customBackendRunner)
	if cr != nil && c.appliedCfgVersion == prevVer {
		c.appliedCfgVersion = c.cfgVersion
	}
	c.ctrl.mu.Unlock()
	if cr != nil && cr.sess != nil {
		if cs, ok := cr.sess.(ConfigurableSession); ok {
			_ = cs.SetReasoningEffort(norm)
		}
	}
	c.ctrl.emitNotify()
	return nil
}
