package agentctrl

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"dodo/internal/acp"
	"dodo/internal/agent/contract"
	"dodo/internal/config"
)

func (a *AgentController) knownContextWindowLocked(modelID string, provCfg config.LLMProviderConfig, globalWindow int) int {
	if b := a.activeAgentBackendLocked(); b != nil {
		if cb, ok := b.(CatalogBackend); ok {
			return cb.KnownContextWindow(modelID, provCfg, globalWindow)
		}
	}
	return contract.KnownContextWindow(modelID, provCfg, globalWindow)
}

func (a *AgentController) resolveModelInfoWithOverridesLocked(modelID string, provCfg config.LLMProviderConfig, globalWindow, globalMaxOut int) contract.ModelInfo {
	if b := a.activeAgentBackendLocked(); b != nil {
		if cb, ok := b.(CatalogBackend); ok {
			return cb.ResolveModelInfoWithOverrides(modelID, provCfg, globalWindow, globalMaxOut)
		}
	}
	return contract.ResolveModelInfoWithOverrides(modelID, provCfg, globalWindow, globalMaxOut)
}

// Summary returns a lightweight snapshot of model, turn activity, permissions,
// and token counters without copying transcript items or plans.
func (a *AgentController) Summary() AgentSnapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return AgentSnapshot{
		ProviderID:      a.providerID,
		Model:           a.model,
		ReasoningEffort: a.reasoningEffort,
		TurnActive:      a.turnActive,
		ActiveTool:      a.activeToolSummaryLocked(),
		State:           a.state,
		Permissions:     append([]*PendingPermission(nil), a.permissions...),
		InputTokens:     a.inputTokens,
		OutputTokens:    a.outputTokens,
	}
}

// PromptTelemetry returns lightweight prompt token and context-window metrics
// without copying transcript items or plan/permission slices.
func (a *AgentController) PromptTelemetry() (prompt, cached, window int, estimated bool) {
	if a == nil {
		return 0, 0, 0, false
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	ctxWin := a.contextWindow
	if ctxWin <= 0 && a.isNative && a.model != "" {
		provCfg, _ := a.cfg.NativeAgent.EffectiveProviderConfig(a.providerID)
		ctxWin = a.knownContextWindowLocked(a.model, provCfg, a.cfg.NativeAgent.ContextWindow)
	}
	return a.lastPrompt, a.lastCacheRead, ctxWin, a.promptEstimated
}

// NativeTurnActivity captures a lightweight, read-only snapshot of an active
// native agent turn for display in group timelines without copying full history.
type NativeTurnActivity struct {
	Active           bool
	State            string // "thinking" | "running" | "verifying" | ""
	ThinkingActive   bool
	ThinkingText     string // latest ItemThinking in current turn, tail-capped to <= 1200 valid UTF-8 bytes
	ThinkingDoneMs   int64
	ActiveTool       string // currently running ItemToolCall title/name
	CompletedTools   int
	Reads            int
	Searches         int
	StreamingReply   string // latest ItemAssistant text in current turn
	PermissionTitle  string
	PermissionTool   string
	PermissionDetail string
	StartedAt        time.Time
}

// LiveTurnActivity returns a thread-safe snapshot of the currently executing
// turn strictly scoped to items after the most recent ItemUser entry.
func (a *AgentController) LiveTurnActivity() NativeTurnActivity {
	if a == nil {
		return NativeTurnActivity{}
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	if !a.turnActive && len(a.permissions) == 0 {
		return NativeTurnActivity{}
	}
	out := NativeTurnActivity{
		Active:    a.turnActive,
		State:     a.state,
		StartedAt: a.turnStartedAt,
	}
	if len(a.permissions) > 0 && a.permissions[0] != nil {
		p := a.permissions[0]
		out.PermissionTitle = compactActivityLabel(p.Title)
		out.PermissionTool = compactActivityLabel(p.ToolName)
		out.PermissionDetail = compactActivityLabel(p.Detail)
	}
	hasReply := false
	hasThinking := false
	for i := len(a.items) - 1; i >= 0; i-- {
		it := a.items[i]
		if it.Kind == ItemUser {
			break
		}
		switch it.Kind {
		case ItemAssistant:
			if !hasReply && strings.TrimSpace(it.Text) != "" {
				out.StreamingReply = it.Text
				hasReply = true
			}
		case ItemThinking:
			if !hasThinking {
				hasThinking = true
				out.ThinkingActive = !it.Finished
				out.ThinkingDoneMs = it.DurationMs
				out.ThinkingText = tailUTF8(strings.TrimSpace(it.Text), 1200)
			} else if !it.Finished {
				out.ThinkingActive = true
			}
		case ItemToolCall:
			if it.ToolStatus == "running" || !it.Finished {
				if out.ActiveTool == "" {
					if title := compactActivityLabel(it.Title); title != "" {
						out.ActiveTool = title
					} else if tool := compactActivityLabel(it.ToolName); tool != "" {
						out.ActiveTool = tool
					}
				}
			} else {
				out.CompletedTools++
				switch it.ToolName {
				case "Read", "ReadMany", "FileInfo", "Outline":
					out.Reads++
				case "Glob", "Grep", "ListDir", "web_search", "web_fetch":
					out.Searches++
				}
			}
		}
	}
	return out
}

func tailUTF8(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return s[start:]
}

func (a *AgentController) activeToolSummaryLocked() string {
	if len(a.permissions) > 0 {
		if tool := compactActivityLabel(a.permissions[0].ToolName); tool != "" {
			return tool
		}
		if title := compactActivityLabel(a.permissions[0].Title); title != "" {
			return title
		}
	}
	if !a.turnActive {
		return ""
	}
	for i := len(a.items) - 1; i >= 0; i-- {
		it := a.items[i]
		if it.Kind == ItemUser {
			break
		}
		if it.Kind == ItemToolCall && (it.ToolStatus == "running" || !it.Finished) {
			if tool := compactActivityLabel(it.ToolName); tool != "" {
				return tool
			}
			if title := compactActivityLabel(it.Title); title != "" {
				return title
			}
		}
	}
	for i := len(a.items) - 1; i >= 0; i-- {
		it := a.items[i]
		if it.Kind == ItemUser {
			break
		}
		if it.Kind == ItemThinking && !it.Finished {
			return "Thinking"
		}
		if it.Kind == ItemAssistant && !it.Finished {
			return "Writing"
		}
	}
	return ""
}

func compactActivityLabel(raw string) string {
	s := strings.Join(strings.Fields(raw), " ")
	if s == "" {
		return ""
	}
	const maxRunes = 36
	rs := []rune(s)
	if len(rs) > maxRunes {
		return string(rs[:maxRunes-1]) + "…"
	}
	return s
}

// SessionID returns the active agent session identifier for session
// persistence and resurrection, or "" if the runner has not been initialized yet.
func (a *AgentController) SessionID() string {
	if a == nil {
		return ""
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.sessionIDLocked()
}

func (a *AgentController) sessionIDLocked() string {
	if r, ok := a.runner.(*customBackendRunner); ok && r != nil && r.sess != nil {
		return r.sess.SessionID()
	}
	return ""
}

// AgentAttentionSummary is a lightweight, zero-allocation snapshot of an
// agent's attention state used by per-frame TUI attention rings and desktop
// notifications without deep-copying transcript items or plans.
type AgentAttentionSummary struct {
	AgentName            string
	State                string
	TurnActive           bool
	CompletedAt          time.Time
	LastError            string
	PermissionCount      int
	FirstPermissionTitle string
}

// AttentionSummary returns the current attention state under a brief read lock.
func (a *AgentController) AttentionSummary() AgentAttentionSummary {
	if a == nil {
		return AgentAttentionSummary{}
	}
	a.mu.RLock()
	defer a.mu.RUnlock()
	sum := AgentAttentionSummary{
		AgentName:       a.agentName,
		State:           a.state,
		TurnActive:      a.turnActive,
		CompletedAt:     a.completedAt,
		LastError:       a.lastError,
		PermissionCount: len(a.permissions),
	}
	if len(a.permissions) > 0 && a.permissions[0] != nil {
		sum.FirstPermissionTitle = a.permissions[0].Title
	}
	return sum
}

// AgentKeyState is a minimal, zero-item-copy state projection for hot keyboard
// dispatch (avoiding cloning Items, Plan, Queued, or computing pricing metadata
// on every keystroke).
type AgentKeyState struct {
	HasItems    bool
	TurnActive  bool
	IsNative    bool
	Model       string
	Permissions []*PendingPermission
}

// KeyState returns only the fields required by key dispatch without copying
// transcript items, plan entries, or queues.
func (a *AgentController) KeyState() AgentKeyState {
	a.mu.RLock()
	defer a.mu.RUnlock()
	var perms []*PendingPermission
	if len(a.permissions) > 0 {
		perms = make([]*PendingPermission, len(a.permissions))
		copy(perms, a.permissions)
	}
	return AgentKeyState{
		HasItems:    len(a.items) > 0,
		TurnActive:  a.turnActive,
		IsNative:    a.isNative,
		Model:       a.model,
		Permissions: perms,
	}
}

func (a *AgentController) markItemsDirtyLocked() {
	a.itemsVer++
}

func (a *AgentController) Snapshot() AgentSnapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()
	var srcPtr *TranscriptItem
	var lastItem TranscriptItem
	if n := len(a.items); n > 0 {
		srcPtr = &a.items[0]
		lastItem = a.items[n-1]
	}
	var items []TranscriptItem
	if cached := a.itemsSnap.Load(); cached != nil &&
		cached.ver == a.itemsVer &&
		len(cached.items) == len(a.items) &&
		cached.srcPtr == srcPtr &&
		(len(a.items) == 0 || cached.lastItem == lastItem) {
		items = cached.items
	} else {
		if len(a.items) > 0 {
			items = make([]TranscriptItem, len(a.items))
			copy(items, a.items)
			items = items[:len(items):len(items)]
		}
		a.itemsSnap.Store(&cachedItemsSnap{
			ver:      a.itemsVer,
			srcPtr:   srcPtr,
			lastItem: lastItem,
			items:    items,
		})
	}
	plan := make([]acp.PlanEntry, len(a.plan))
	copy(plan, a.plan)
	perms := make([]*PendingPermission, len(a.permissions))
	copy(perms, a.permissions)
	queued := append(append([]string(nil), a.steering...), a.followUps...)
	ctxWin := a.contextWindow
	var fallbackWindow int
	var hasPricing bool
	if a.isNative {
		if mc := a.modelMetaCache.Load(); mc != nil &&
			mc.cfgVersion == a.cfgVersion &&
			mc.providerID == a.providerID &&
			mc.model == a.model &&
			mc.contextWindow == a.contextWindow {
			ctxWin = mc.resolvedCtxWin
			fallbackWindow = mc.fallbackWindow
			hasPricing = mc.hasPricing
		} else {
			provCfg, _ := a.cfg.NativeAgent.EffectiveProviderConfig(a.providerID)
			na := a.cfg.NativeAgent
			info := a.resolveModelInfoWithOverridesLocked(a.model, provCfg, na.ContextWindow, na.MaxOutputTokens)
			hasPricing = info.HasPricing()
			if ctxWin <= 0 && a.model != "" {
				ctxWin = a.knownContextWindowLocked(a.model, provCfg, na.ContextWindow)
				if ctxWin <= 0 {
					fallbackWindow = info.ContextWindow
				}
			}
			a.modelMetaCache.Store(&cachedAgentModelMeta{
				cfgVersion:     a.cfgVersion,
				providerID:     a.providerID,
				model:          a.model,
				contextWindow:  a.contextWindow,
				resolvedCtxWin: ctxWin,
				fallbackWindow: fallbackWindow,
				hasPricing:     hasPricing,
			})
		}
	}
	return AgentSnapshot{
		Pending:          len(queued),
		Queued:           queued,
		Draft:            a.draft,
		LastPrompt:       a.lastPrompt,
		PromptEstimated:  a.promptEstimated,
		ContextWindow:    ctxWin,
		FallbackWindow:   fallbackWindow,
		LastCacheRead:    a.lastCacheRead,
		CacheReadTokens:  a.cacheReadTokens,
		CacheWriteTokens: a.cacheWriteTokens,
		CostUSD:          a.costUSD,
		HasPricing:       hasPricing,
		Verification:     a.verification,
		AgentID:          a.agentID,
		AgentName:        a.agentName,
		SessionID:        a.sessionIDLocked(),
		IsNative:         a.isNative,
		ProviderID:       a.providerID,
		Model:            a.model,
		Mode:             a.mode,
		ReasoningEffort:  a.reasoningEffort,
		ThinkingDisplay:  a.cfg.NativeAgent.UI.EffectiveThinkingDisplay(),
		State:            a.state,
		TurnActive:       a.turnActive,
		TurnStartedAt:    a.turnStartedAt,
		Items:            items,
		Plan:             plan,
		Goal:             contract.CloneGoalState(a.goalState),
		Loop:             contract.CloneLoopState(a.loopState),
		Permissions:      perms,
		InputTokens:      a.inputTokens,
		OutputTokens:     a.outputTokens,

		OutputTokensPerSecond: a.outputRate,
		SpeedEstimated:        a.speedEstimated,
		LastError:             a.lastError,
	}
}

// SwitchAgent resets the active built-in dodo native agent session.
// External ACP agents are disabled.
func (a *AgentController) SwitchAgent(agentID string) error {
	agentID = strings.TrimSpace(agentID)
	a.stopLoopController(true)
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnActive || a.switching {
		a.mu.Unlock()
		return fmt.Errorf("wait for the current turn before switching agents")
	}
	if agentID != "" && !config.SelectsNativeAgent(a.cfg.Agents, agentID) {
		a.mu.Unlock()
		return fmt.Errorf("external ACP agents are disabled; built-in dodo agent is active")
	}
	a.resetUsageLocked()
	old := a.runner
	pb, localPerms := a.takePermissionsForCancelLocked(old)
	a.runner = nil
	a.goalState = nil
	a.loopState = nil
	a.mcpStatuses = nil
	a.pendingProviderRebuild = false
	a.appliedCfgVersion = 0
	a.turnActive = false
	a.runtimeDrivenTurn = false
	a.draft = ""
	a.instanceID = newControllerInstanceID()
	a.allowedRules = map[string]bool{}
	a.resolvedPerms = map[string]PermissionResolveResult{}
	a.lastError = ""

	a.agentID = config.NativeAgentID
	a.agentName = config.NativeAgentID
	a.isNative = true
	if b := a.activeAgentBackendLocked(); b == nil || b.Capabilities().Kind == "native" {
		pid, _, mod := config.ResolveActiveNativeProvider(a.cfg.NativeAgent, a.cfg.AgentSecrets)
		a.providerID = pid
		a.model = mod
	}
	if a.mode == "" {
		a.mode = a.cfg.NativeAgent.EffectiveMode()
	}
	if a.mode == "" {
		a.mode = "auto"
	}
	a.state = "ready"
	a.appendSystemLocked("Switched to dodo (" + a.modelLabelLocked() + ")")
	onSession := a.onNewGroupSession
	onFullCompact := a.onFullCompact
	a.mu.Unlock()
	cancelPermissionsUnlocked(pb, localPerms)
	if onSession != nil {
		onSession("")
	}
	if onFullCompact != nil {
		onFullCompact()
	}
	if old != nil {
		old.Close()
	}
	a.emitNotify()
	return nil
}

func (a *AgentController) resetUsageLocked() {
	a.promptEstimated = false
	a.outputRate, a.speedEstimated = 0, false
	a.inputTokens, a.outputTokens, a.lastPrompt, a.lastCacheRead, a.cacheReadTokens, a.cacheWriteTokens, a.contextWindow, a.costUSD = 0, 0, 0, 0, 0, 0, 0, 0
	a.verification = ""
	a.plan = nil
}

// Validate the provider before changing selection. Preserve native session history.
func (a *AgentController) SetNativeProviderModel(providerID, model string) error {
	providerID, model = strings.TrimSpace(providerID), strings.TrimSpace(model)
	a.rebuildMu.Lock()
	defer a.rebuildMu.Unlock()

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnActive || a.switching {
		a.mu.Unlock()
		return fmt.Errorf("wait for the current turn before changing models")
	}
	pc, ok := a.cfg.NativeAgent.EffectiveProviderConfig(providerID)
	if !ok || pc.Disabled || model == "" {
		a.mu.Unlock()
		return fmt.Errorf("unavailable model or provider")
	}
	old := a.runner
	cr, _ := old.(*customBackendRunner)
	var cs ConfigurableSession
	if cr != nil && cr.sess != nil {
		cs, _ = cr.sess.(ConfigurableSession)
	}
	cfgSnap := a.cfg
	cfgSnap.NativeAgent.DefaultProvider = providerID
	cfgSnap.NativeAgent.DefaultModel = model
	factorySnap := a.providerFactory
	backendSnap := a.activeAgentBackendLocked()
	a.mu.Unlock()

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

	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnActive || a.switching {
		a.mu.Unlock()
		return fmt.Errorf("wait for the current turn before changing models")
	}
	var toClose Runner
	if cs == nil {
		if !a.isNative {
			a.mode = a.cfg.NativeAgent.EffectiveMode()
		}
		if a.runner == old {
			toClose = old
			a.runner = nil
			a.mcpStatuses = nil
			a.resetUsageLocked()
		}
	}
	a.isNative = true
	a.agentID, a.agentName = config.NativeAgentID, config.NativeAgentID
	a.providerID, a.model = providerID, model
	a.modelOverridden = true
	a.cfg.NativeAgent.DefaultProvider, a.cfg.NativeAgent.DefaultModel = providerID, model
	a.state, a.lastError = "ready", ""
	a.appendSystemLocked("Model set to " + providerID + " / " + model)
	a.mu.Unlock()
	if toClose != nil {
		toClose.Close()
	}
	a.emitNotify()
	return nil
}

func (a *AgentController) CycleMode() (string, error) {
	a.mu.RLock()
	cur := a.mode
	a.mu.RUnlock()
	next := map[string]string{
		"auto":   "plan",
		"plan":   "ask",
		"ask":    "bypass",
		"bypass": "auto",
	}[cur]
	if next == "" {
		next = "auto"
	}
	return next, a.SetMode(next)
}

func (a *AgentController) SetMode(mode string) error {
	// Serialize the mode override with runner installation and config reload.
	a.rebuildMu.Lock()
	defer a.rebuildMu.Unlock()
	a.mu.RLock()
	native, r := a.isNative, a.runner
	a.mu.RUnlock()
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
	a.mu.Lock()
	a.mode = mode
	a.modeOverridden = true
	a.mu.Unlock()
	a.emitNotify()
	return nil
}

// Clear resets the visual transcript and closes the underlying runner so the next prompt starts fresh.
func (a *AgentController) Clear() error {
	a.stopLoopController(true)
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnActive || a.switching {
		a.mu.Unlock()
		return fmt.Errorf("cancel the active turn before clearing")
	}
	a.resetUsageLocked()
	old := a.runner
	pb, localPerms := a.takePermissionsForCancelLocked(old)
	a.runner = nil
	a.goalState = nil
	a.loopState = nil
	a.mcpStatuses = nil
	a.pendingProviderRebuild = false
	a.appliedCfgVersion = 0
	a.turnActive = false
	a.runtimeDrivenTurn = false
	a.draft = ""
	a.instanceID = newControllerInstanceID()
	a.allowedRules = map[string]bool{}
	a.resolvedPerms = map[string]PermissionResolveResult{}
	a.items = nil
	a.markItemsDirtyLocked()
	a.plan = nil
	a.lastError = ""
	a.state = "ready"
	onSession := a.onNewGroupSession
	onFullCompact := a.onFullCompact
	a.mu.Unlock()
	cancelPermissionsUnlocked(pb, localPerms)
	if onSession != nil {
		onSession("")
	}
	if onFullCompact != nil {
		onFullCompact()
	}
	if old != nil {
		old.Close()
	}
	a.emitNotify()
	return nil
}

// TakeDraft transfers undelivered text once, without overwriting current typing.
func (a *AgentController) TakeDraft() string {
	a.mu.Lock()
	d := a.draft
	a.draft = ""
	a.mu.Unlock()
	if d != "" {
		a.rev.Add(1)
	}
	return d
}

func (a *AgentController) Queue(prompt string, refs []string, follow bool) error {
	a.mu.Lock()
	cr, ok := a.runner.(*customBackendRunner)
	var qs QueueableSession
	if ok && cr != nil && cr.sess != nil {
		qs, _ = cr.sess.(QueueableSession)
	}
	if qs == nil || !a.turnActive {
		a.mu.Unlock()
		return fmt.Errorf("agent not accepting messages yet")
	}
	in := contract.QueuedInput{Text: prompt, Labels: refs}
	var accepted bool
	if follow {
		accepted = qs.FollowUpInput(in)
	} else {
		accepted = qs.SteerInput(in)
	}
	if accepted {
		if follow {
			a.followUps = append(a.followUps, "Next · "+prompt)
		} else {
			a.steering = append(a.steering, "Steer · "+prompt)
		}
	}
	a.mu.Unlock()
	if !accepted {
		return fmt.Errorf("turn closing; press Enter again to send")
	}
	a.emitNotify()
	return nil
}
