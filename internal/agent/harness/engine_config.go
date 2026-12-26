package harness

import (
	"fmt"
	"strings"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/toolpath"
)

func (s *Session) SessionID() string { return s.Store().SessionID() }

// Busy reports whether a prompt turn is currently running.
func (s *Session) Busy() bool { return s.busy.Load() }

func (s *Session) Mode() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.mode
}

func (s *Session) Model() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.model
}

func (s *Session) ProviderID() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.providerID
}

func (s *Session) SetMode(mode string) error {
	m, ok := config.NormalizeAgentMode(mode)
	if !ok || m == "" {
		return fmt.Errorf("unknown mode %q (expected auto, plan, ask, or bypass)", mode)
	}
	if s.host.ReadOnly() && config.IsWritableMode(m) {
		return fmt.Errorf("cannot enter %s mode in a read-only workspace", m)
	}
	s.mu.Lock()
	prev := s.mode
	s.mode = m
	if prev == "bypass" && m != "bypass" && (s.cfg.Web.RequirePermission || s.cfg.EffectiveRequireCommandPermission()) {
		s.cancelWebCallsLocked()
	}
	s.mu.Unlock()
	s.emit(Event{Kind: EventModeChanged, Mode: m})
	return nil
}

func (s *Session) SetProviderModel(providerID string, cfg config.LLMProviderConfig, provider llm.Provider, model string) {
	s.mu.Lock()
	s.calibration = promptCalibration{}
	s.providerID = providerID
	s.providerCfg = cfg
	s.provider = provider
	s.model = model
	s.modelInfo = llm.ResolveModelInfoFull(providerID, model, cfg, s.cfg.ContextWindow, s.cfg.MaxInputTokens, s.cfg.MaxOutputTokens)
	win := s.modelInfo.ContextWindow
	explicitWin := s.hasKnownContextWindowLocked()
	tot := s.totalUsage
	lastP := s.lastPromptTokens
	lastCache := s.lastCacheReadTokens
	estimatedPrompt := s.promptEstimated
	s.mu.Unlock()
	tCopy := tot
	s.emit(Event{
		Kind:                  EventUsageUpdate,
		TotalUsage:            &tCopy,
		LastPromptTokens:      lastP,
		PromptEstimated:       estimatedPrompt,
		LastCacheReadTokens:   lastCache,
		ContextWindow:         win,
		ContextWindowExplicit: explicitWin,
	})
}

// Read the current web policy at dispatch too, even for a turn started before a settings change.
func (s *Session) webConfig() config.NativeWebConfig {
	return s.runtimeConfig().Web
}

func (s *Session) applyWebPolicy(sections []llm.SystemSection, specs []llm.ToolSpec) ([]llm.SystemSection, []llm.ToolSpec) {
	return applyWebPolicyImmutable(sections, specs, s.runtimeConfig().Web.IsEnabled())
}

func (s *Session) publishConfigLocked() {
	snap := config.CloneNativeAgentConfig(s.cfg)
	s.cfgSnap.Store(&snap)
}

// runtimeConfig returns the current immutable published config snapshot without
// acquiring s.mu or deep-cloning. Callers MUST treat it as read-only.
func (s *Session) runtimeConfig() *config.NativeAgentConfig {
	if snap := s.cfgSnap.Load(); snap != nil {
		return snap
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if snap := s.cfgSnap.Load(); snap != nil {
		return snap
	}
	snap := config.CloneNativeAgentConfig(s.cfg)
	s.cfgSnap.Store(&snap)
	return &snap
}

// runtimeConfigSnapshot returns a deep-cloned, mutable copy of s.cfg.
func (s *Session) runtimeConfigSnapshot() config.NativeAgentConfig {
	return config.CloneNativeAgentConfig(*s.runtimeConfig())
}

func (s *Session) hasKnownContextWindowLocked() bool {
	return s.explicitContextWindow || s.cfg.ContextWindow > 0 || s.cfg.MaxInputTokens > 0 || llm.KnownContextWindowFull(s.providerID, s.model, s.providerCfg, s.cfg.ContextWindow, s.cfg.MaxInputTokens) > 0
}

// UpdateRuntimeConfig hot-applies context window, max output, AutoCompact,
// reasoning effort, hooks, skills, and security settings to a live session
// without restarting or losing prompt cache state.
func (s *Session) UpdateRuntimeConfig(naCfg config.NativeAgentConfig, provCfg config.LLMProviderConfig) {
	cloned := config.CloneNativeAgentConfig(naCfg)
	normEffort, ok := config.NormalizeReasoningEffort(cloned.ReasoningEffort)
	if !ok {
		normEffort = ""
	}
	s.mu.Lock()
	s.cfg.ContextWindow = cloned.ContextWindow
	s.cfg.MaxInputTokens = cloned.MaxInputTokens
	s.cfg.MaxOutputTokens = cloned.MaxOutputTokens
	s.cfg.AutoCompact = cloned.AutoCompact
	s.cfg.BackgroundCompaction = cloned.BackgroundCompaction
	s.cfg.CompactionThreshold = cloned.CompactionThreshold
	s.cfg.AutoVerify = cloned.AutoVerify
	s.cfg.MaxStepsPerTurn = cloned.MaxStepsPerTurn
	s.cfg.MaxCostUSDPerTurn = cloned.MaxCostUSDPerTurn
	s.cfg.EnableRepoMap = cloned.EnableRepoMap
	s.cfg.SandboxCommands = cloned.SandboxCommands
	s.cfg.SensitiveFilePolicy = cloned.SensitiveFilePolicy
	// Revoke the old policy before publishing its replacement. A quick
	// off/on cycle must not allow an earlier search to resume its fallback.
	if !cloned.Web.IsEnabled() || s.cfg.Web.SearchProvider != cloned.Web.SearchProvider ||
		s.cfg.Web.RequirePermission != cloned.Web.RequirePermission ||
		s.cfg.EffectiveRequireCommandPermission() != cloned.EffectiveRequireCommandPermission() {
		s.cancelWebCallsLocked()
	}
	s.cfg.RequireCommandPermission = cloned.RequireCommandPermission
	s.cfg.Web = cloned.Web
	s.cfg.PermissionTimeoutSec = cloned.PermissionTimeoutSec
	s.cfg.PromptCacheTTL = cloned.PromptCacheTTL
	s.cfg.MessageCacheTTL = cloned.MessageCacheTTL
	s.cfg.MCPDeferredLoading = cloned.MCPDeferredLoading
	mcpMgr := s.mcpMgr
	mcpDeferredMode := cloned.EffectiveMCPDeferredLoading()
	s.cfg.CompactionProvider = cloned.CompactionProvider
	s.cfg.CompactionModel = cloned.CompactionModel
	s.cfg.FallbackModels = cloned.FallbackModels
	s.cfg.ReasoningEffort = normEffort
	s.cfg.Hooks = cloned.Hooks
	s.cfg.Skills = cloned.Skills
	s.cfg.UI = cloned.UI
	s.publishConfigLocked()
	effortChanged := s.reasoningEffort != normEffort
	s.reasoningEffort = normEffort
	var hostResolver *toolpath.Resolver
	if b := s.host.Backend(); b != nil {
		hostResolver = b.ToolResolver()
	}
	s.hooks = NewHookRunner(s.host.WorkspaceRoot(), s.host.ReadOnly(), s.host.IsRemote(), cloned.Hooks).SetToolResolver(hostResolver)
	s.skillsCatalog = nil // reload lazily on next Skills() / prompt
	s.projectMemLoaded = false
	if s.mcpMgr != nil {
		s.mcpMgr.SetSecretEnvNames(agent.ProviderSecretEnvNames(cloned))
	}
	s.providerCfg = provCfg
	if up, ok := s.provider.(llm.ConfigUpdatable); ok {
		up.UpdateConfig(provCfg)
	}
	s.modelInfo = llm.ResolveModelInfoFull(s.providerID, s.model, provCfg, s.cfg.ContextWindow, s.cfg.MaxInputTokens, s.cfg.MaxOutputTokens)
	win := s.modelInfo.ContextWindow
	explicitWin := s.hasKnownContextWindowLocked()
	tot := s.totalUsage
	lastP := s.lastPromptTokens
	lastCache := s.lastCacheReadTokens
	estimatedPrompt := s.promptEstimated
	s.mu.Unlock()
	if mcpMgr != nil {
		mcpMgr.SetDeferredLoadingMode(mcpDeferredMode)
	}
	if effortChanged {
		s.emit(Event{Kind: EventEffortChanged, Effort: normEffort})
	}
	tCopy := tot
	s.emit(Event{
		Kind:                  EventUsageUpdate,
		TotalUsage:            &tCopy,
		LastPromptTokens:      lastP,
		PromptEstimated:       estimatedPrompt,
		LastCacheReadTokens:   lastCache,
		ContextWindow:         win,
		ContextWindowExplicit: explicitWin,
	})
}

func (s *Session) currentHooks() *HookRunner {
	s.mu.Lock()
	h := s.hooks
	s.mu.Unlock()
	return h
}

// SetSubagentProviderModel updates the subagent provider/model override on a live session.
func (s *Session) SetSubagentProviderModel(provider llm.Provider, model string) {
	s.mu.Lock()
	s.subagentProvider = provider
	s.subagentModel = strings.TrimSpace(model)
	s.mu.Unlock()
}

// SetCompactionProviderModel updates the compaction summary provider/model at runtime.
func (s *Session) SetCompactionProviderModel(provider llm.Provider, provCfg config.LLMProviderConfig, model string) {
	s.mu.Lock()
	s.compactionProvider = provider
	s.compactionProvCfg = provCfg
	s.compactionModel = strings.TrimSpace(model)
	s.mu.Unlock()
}

// SetFallbacks updates the ordered provider/model failover chain at runtime.
func (s *Session) SetFallbacks(entries []FallbackEntry) {
	s.mu.Lock()
	s.fallbacks = append([]FallbackEntry(nil), entries...)
	s.mu.Unlock()
}

// SetContextWindow overrides the active session's context window and max output
// tokens immediately without rebuilding the session.
func (s *Session) SetContextWindow(contextWindow, maxOutput int) {
	s.mu.Lock()
	if contextWindow > 0 {
		s.cfg.ContextWindow = contextWindow
		s.modelInfo.ContextWindow = contextWindow
		if s.cfg.MaxInputTokens > contextWindow {
			s.cfg.MaxInputTokens = contextWindow
		}
		if s.modelInfo.MaxInputTokens > contextWindow {
			s.modelInfo.MaxInputTokens = contextWindow
		}
		s.explicitContextWindow = true
	}
	if maxOutput > 0 {
		s.cfg.MaxOutputTokens = maxOutput
		s.modelInfo.MaxOutputTokens = maxOutput
	}
	s.publishConfigLocked()
	win := s.modelInfo.ContextWindow
	explicitWin := s.hasKnownContextWindowLocked()
	tot := s.totalUsage
	lastP := s.lastPromptTokens
	lastCache := s.lastCacheReadTokens
	estimatedPrompt := s.promptEstimated
	s.mu.Unlock()
	tCopy := tot
	s.emit(Event{
		Kind:                  EventUsageUpdate,
		TotalUsage:            &tCopy,
		LastPromptTokens:      lastP,
		PromptEstimated:       estimatedPrompt,
		LastCacheReadTokens:   lastCache,
		ContextWindow:         win,
		ContextWindowExplicit: explicitWin,
	})
}

// SetMaxInputTokens overrides the active session's maximum input token cap
// immediately without rebuilding the session.
func (s *Session) SetMaxInputTokens(maxInput int) error {
	s.mu.Lock()
	if maxInput <= 0 || (s.modelInfo.ContextWindow > 0 && maxInput > s.modelInfo.ContextWindow) {
		win := s.modelInfo.ContextWindow
		s.mu.Unlock()
		return fmt.Errorf("max input must be positive and cannot exceed the context window (%d)", win)
	}
	s.cfg.MaxInputTokens = maxInput
	s.modelInfo.MaxInputTokens = maxInput
	s.explicitContextWindow = true
	s.publishConfigLocked()
	win := s.modelInfo.ContextWindow
	explicitWin := s.hasKnownContextWindowLocked()
	tot := s.totalUsage
	lastP := s.lastPromptTokens
	lastCache := s.lastCacheReadTokens
	estimatedPrompt := s.promptEstimated
	s.mu.Unlock()
	tCopy := tot
	s.emit(Event{
		Kind:                  EventUsageUpdate,
		TotalUsage:            &tCopy,
		LastPromptTokens:      lastP,
		PromptEstimated:       estimatedPrompt,
		LastCacheReadTokens:   lastCache,
		ContextWindow:         win,
		ContextWindowExplicit: explicitWin,
	})
	return nil
}

func (s *Session) SetAutoVerify(policy string) bool {
	norm, ok := config.NormalizeAutoVerify(policy)
	if !ok || norm == "" {
		return false
	}
	s.mu.Lock()
	s.cfg.AutoVerify = norm
	s.publishConfigLocked()
	s.mu.Unlock()
	return true
}

// SetStaticSystemExtension configures session-static prompt instructions
// appended to SystemSections[1] before its cache boundary.
func (s *Session) SetStaticSystemExtension(text string) {
	trimmed := strings.TrimSpace(text)
	s.mu.Lock()
	if s.staticSystemExt != trimmed {
		s.staticSystemExt = trimmed
		s.calibration = promptCalibration{}
	}
	s.mu.Unlock()
}

// SetCompactionFocus configures persistent focus instructions combined into
// Stage-2 compaction prompts for this session.
func (s *Session) SetCompactionFocus(focus string) {
	trimmed := strings.TrimSpace(focus)
	s.mu.Lock()
	s.compactionFocus = trimmed
	s.mu.Unlock()
}

// SetMessageCacheTTL configures a session-scoped rolling message cache TTL
// override ("5m" or "1h"). Passing "" clears the override and falls back to config.
func (s *Session) SetMessageCacheTTL(ttl string) {
	trimmed := strings.ToLower(strings.TrimSpace(ttl))
	if trimmed == "" {
		s.mu.Lock()
		s.messageCacheTTL = ""
		s.mu.Unlock()
		return
	}
	norm, ok := config.NormalizeMessageCacheTTL(trimmed)
	if !ok {
		return
	}
	s.mu.Lock()
	s.messageCacheTTL = norm
	s.mu.Unlock()
}

func (s *Session) effectiveMessageCacheTTL(cfgSnap *config.NativeAgentConfig, provCfg config.LLMProviderConfig) string {
	s.mu.Lock()
	override := s.messageCacheTTL
	s.mu.Unlock()
	if override != "" {
		return override
	}
	if cfgSnap != nil {
		return cfgSnap.EffectiveMessageCacheTTL(provCfg)
	}
	return "5m"
}

func (s *Session) resetPinnedPrefixLocked(clearPinned bool) {
	if clearPinned {
		s.pinnedSysMode = ""
		s.pinnedSysAutoVerify = ""
	}
	s.lastEmittedRuntimeSig = ""
	s.referencedReadFingerprints = nil
}

func (s *Session) pinAndComputeRuntimeUpdate(autoVerify string) (mode, pinnedMode, pinnedVerify, staticExt, runtimeUpdate, nextRuntimeSig string) {
	s.mu.Lock()
	mode = s.mode
	if s.pinnedSysMode == "" {
		s.pinnedSysMode = normalizeModeOrDefault(mode)
		s.pinnedSysAutoVerify = normalizeAutoVerifyOrDefault(autoVerify)
	}
	pinnedMode = s.pinnedSysMode
	pinnedVerify = s.pinnedSysAutoVerify
	prevRuntimeSig := s.lastEmittedRuntimeSig
	staticExt = s.staticSystemExt
	overlay := RunOverlay{
		Goal: cloneGoalState(s.goalState),
		Loop: cloneLoopState(s.loopState),
	}
	s.mu.Unlock()

	runtimeUpdate, nextRuntimeSig = runtimeStateUpdateText(
		mode, autoVerify, pinnedMode, pinnedVerify, prevRuntimeSig, overlay,
	)
	return mode, pinnedMode, pinnedVerify, staticExt, runtimeUpdate, nextRuntimeSig
}

func (s *Session) syncTurnLoopPrefixAndRuntime(
	store *SessionStore,
	prefixCache *promptPrefixCache,
	cfgSnap *config.NativeAgentConfig,
	stepModelInfo llm.ModelInfo,
	stepProviderID, stepModel string,
	pm ProjectMemory,
	repoMap string,
) (mode string, sysSections []llm.SystemSection, toolSpecs []llm.ToolSpec, prefixTokens int, err error) {
	var pinnedMode, pinnedVerify, staticExt, runtimeUpdate, nextRuntimeSig string
	mode, pinnedMode, pinnedVerify, staticExt, runtimeUpdate, nextRuntimeSig = s.pinAndComputeRuntimeUpdate(cfgSnap.EffectiveAutoVerify())

	sysSections, toolSpecs, prefixTokens = prefixCache.resolveWithExtension(
		s,
		pinnedMode,
		pinnedVerify,
		s.runtimeConfig().Web.IsEnabled(),
		stepModelInfo.SupportsTools,
		RunOverlay{},
		pm,
		repoMap,
		staticExt,
	)
	if runtimeUpdate != "" {
		updMsg := llm.Message{
			Role:  llm.RoleUser,
			Parts: []llm.ContentPart{{Type: "text", Text: runtimeUpdate}},
		}
		if _, err := store.Append(SessionNode{Kind: NodeMessage, Mode: mode, Provider: stepProviderID, Model: stepModel, Message: &updMsg}); err != nil {
			return mode, nil, nil, 0, fmt.Errorf("persist runtime state update: %w", err)
		}
		s.mu.Lock()
		s.lastEmittedRuntimeSig = nextRuntimeSig
		s.mu.Unlock()
	}
	return mode, sysSections, toolSpecs, prefixTokens, nil
}

func (s *Session) SetReasoningEffort(effort string) {
	norm, ok := config.NormalizeReasoningEffort(effort)
	if !ok {
		return
	}
	s.mu.Lock()
	s.reasoningEffort = norm
	s.cfg.ReasoningEffort = norm
	s.publishConfigLocked()
	s.mu.Unlock()
	s.emit(Event{Kind: EventEffortChanged, Effort: norm})
}

func (s *Session) ReasoningEffort() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.reasoningEffort
}

func (s *Session) Telemetry() (total llm.Usage, lastPrompt int, ctxWindow int) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.totalUsage, s.lastPromptTokens, s.modelInfo.ContextWindow
}

// PromptTelemetry reports only known capacity, never the fallback budget
// used internally for compaction of uncatalogued models.
func (s *Session) PromptTelemetry() (prompt, cached, window int, estimated bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.hasKnownContextWindowLocked() {
		window = s.modelInfo.ContextWindow
	}
	return s.lastPromptTokens, s.lastCacheReadTokens, window, s.promptEstimated
}

// LastCacheReadTokens returns the cache-read tokens of the most recent main-session prompt.
func (s *Session) LastCacheReadTokens() int {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.lastCacheReadTokens
}

func (s *Session) Checkpoints() []Checkpoint {
	return s.cps().List()
}

// Store returns the active session store (swapped by /fork), safe for concurrent use.
func (s *Session) Store() *SessionStore {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.store
}

func (s *Session) cps() *CheckpointStore {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.checkpoints
}

func (s *Session) Cancel() {
	s.mu.Lock()
	cancel := s.activeCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
}

// AvailableModes returns the ACP-compatible primary mode list for UI mode switchers.
func AvailableModes(current string) *acp.SessionModeState {
	if norm, ok := config.NormalizeAgentMode(current); ok && norm != "" {
		current = norm
	}
	return &acp.SessionModeState{
		CurrentModeID: current,
		AvailableModes: []acp.SessionMode{
			{ID: "auto", Name: "Auto", Description: "Run routine commands automatically and review risky actions"},
			{ID: "plan", Name: "Plan", Description: "Read-only research & structured implementation plan"},
			{ID: "ask", Name: "Ask", Description: "Strictly read-only Q&A using path-guarded read, search, Outline & Git tools"},
			{ID: "bypass", Name: "Bypass", Description: "Run commands and edit files anywhere without approval"},
		},
	}
}

// AvailableCommands advertises built-in harness slash commands for the composer picker.
func AvailableCommands() []acp.AvailableCommand {
	return []acp.AvailableCommand{
		{Name: "auto", Description: "Switch to Auto editing mode"},
		{Name: "plan", Description: "Switch to read-only Plan mode"},
		{Name: "bypass", Description: "Bypass approvals for commands and files, including external paths"},
		{Name: "ask", Description: "Switch to read-only Ask mode"},
		{Name: "effort", Description: "Set reasoning effort: /effort [off|low|medium|high|max]"},
		{Name: "verify", Description: "Set post-edit verification policy: /verify [off|on_failure|always]"},
		{Name: "compact", Description: "Compact conversation context: /compact [focus]"},
		{Name: "context", Description: "Show or set context window / max input size: /context [200k|1m] | /context input <size>"},
		{Name: "checkpoint", Description: "List workspace checkpoints captured this session"},
		{Name: "rewind", Description: "Rewind files & conversation to the latest (or specified) checkpoint"},
		{Name: "fork", Description: "Fork conversation into a new session branch from current state"},
		{Name: "cost", Description: "Show token usage, KV cache hit rate, and estimated cost"},
		{Name: "skills", Description: "List discovered workspace and user skills"},
		{Name: "skill", Description: "Invoke an enabled skill: /skill <name> [instructions]"},
		{Name: "mcp", Description: "Show MCP servers, connected tools, resources, and prompts"},
		{Name: "memory", Description: "Show or reload loaded project instructions (DODO.md/AGENTS.md)"},
		{Name: "init", Description: "Generate a project AGENTS.md guide from the current codebase"},
		{Name: "goal", Description: "Autonomous goal mode: /goal [--max N] [--verify cmd] [--audit] <objective> | status|pause|resume|stop"},
		{Name: "loop", Description: "Periodic or continuous loop: /loop [interval] [--max N] [--until cmd] <prompt> | status|pause|resume|now|stop"},
	}
}
