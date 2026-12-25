package agentctrl

import (
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"dodo/internal/agent/contract"
	"dodo/internal/config"
)

func runnerSessionID(r Runner) string {
	if cr, ok := r.(*customBackendRunner); ok && cr != nil && cr.sess != nil {
		return cr.sess.SessionID()
	}
	return ""
}

// Summary returns a lightweight snapshot of model, turn activity, permissions,
// and token counters without copying transcript items or plans.
func (a *AgentController) Summary() AgentSnapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()
	activeTool := a.permissionBroker.activeSummaryLocked()
	if activeTool == "" && a.turnTracker.turnActive {
		activeTool = a.transcriptStore.activeToolSummaryLocked()
	}
	return AgentSnapshot{
		ProviderID:      a.sessionConfig.providerID,
		Model:           a.sessionConfig.model,
		ReasoningEffort: a.sessionConfig.reasoningEffort,
		TurnActive:      a.turnTracker.turnActive,
		ActiveTool:      activeTool,
		State:           a.turnTracker.state,
		Permissions:     a.permissionBroker.snapshotLocked(),
		InputTokens:     a.turnTracker.inputTokens,
		OutputTokens:    a.turnTracker.outputTokens,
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
	ctxWin := a.sessionConfig.resolveContextWindowForTelemetryLocked(a.turnTracker.contextWindow)
	return a.turnTracker.lastPrompt, a.turnTracker.lastCacheRead, ctxWin, a.turnTracker.promptEstimated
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
	if !a.turnTracker.turnActive && a.permissionBroker.countLocked() == 0 {
		return NativeTurnActivity{}
	}
	out := NativeTurnActivity{
		Active:    a.turnTracker.turnActive,
		State:     a.turnTracker.state,
		StartedAt: a.turnTracker.turnStartedAt,
	}
	if p := a.permissionBroker.firstLocked(); p != nil {
		out.PermissionTitle = compactActivityLabel(p.Title)
		out.PermissionTool = compactActivityLabel(p.ToolName)
		out.PermissionDetail = compactActivityLabel(p.Detail)
	}
	a.transcriptStore.scanLiveTurnActivityLocked(&out)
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
	return runnerSessionID(a.runner)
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
		AgentName:       a.sessionConfig.agentName,
		State:           a.turnTracker.state,
		TurnActive:      a.turnTracker.turnActive,
		CompletedAt:     a.turnTracker.completedAt,
		LastError:       a.turnTracker.lastError,
		PermissionCount: a.permissionBroker.countLocked(),
	}
	if p := a.permissionBroker.firstLocked(); p != nil {
		sum.FirstPermissionTitle = p.Title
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
	return AgentKeyState{
		HasItems:    a.transcriptStore.hasItemsLocked(),
		TurnActive:  a.turnTracker.turnActive,
		IsNative:    a.sessionConfig.isNative,
		Model:       a.sessionConfig.model,
		Permissions: a.permissionBroker.snapshotLocked(),
	}
}

// Snapshot builds a thread-safe, read-only copy of the controller state.
func (a *AgentController) Snapshot() AgentSnapshot {
	a.mu.RLock()
	defer a.mu.RUnlock()
	items := a.transcriptStore.snapshotItemsLocked()
	plan := a.turnTracker.snapshotPlanLocked()
	perms := a.permissionBroker.snapshotNonNilLocked()
	queued := a.turnTracker.snapshotQueuedLocked()
	ctxWin, fallbackWindow, hasPricing := a.sessionConfig.resolveModelMetaLocked(a.turnTracker.contextWindow)
	return AgentSnapshot{
		Pending:               len(queued),
		Queued:                queued,
		Draft:                 a.turnTracker.draft,
		LastPrompt:            a.turnTracker.lastPrompt,
		PromptEstimated:       a.turnTracker.promptEstimated,
		ContextWindow:         ctxWin,
		FallbackWindow:        fallbackWindow,
		LastCacheRead:         a.turnTracker.lastCacheRead,
		CacheReadTokens:       a.turnTracker.cacheReadTokens,
		CacheWriteTokens:      a.turnTracker.cacheWriteTokens,
		CostUSD:               a.turnTracker.costUSD,
		HasPricing:            hasPricing,
		Verification:          a.turnTracker.verification,
		AgentID:               a.sessionConfig.agentID,
		AgentName:             a.sessionConfig.agentName,
		SessionID:             runnerSessionID(a.runner),
		IsNative:              a.sessionConfig.isNative,
		ProviderID:            a.sessionConfig.providerID,
		Model:                 a.sessionConfig.model,
		Mode:                  a.sessionConfig.mode,
		ReasoningEffort:       a.sessionConfig.reasoningEffort,
		ThinkingDisplay:       a.sessionConfig.cfg.NativeAgent.UI.EffectiveThinkingDisplay(),
		State:                 a.turnTracker.state,
		TurnActive:            a.turnTracker.turnActive,
		TurnStartedAt:         a.turnTracker.turnStartedAt,
		Items:                 items,
		Plan:                  plan,
		Goal:                  contract.CloneGoalState(a.turnTracker.goalState),
		Loop:                  contract.CloneLoopState(a.turnTracker.loopState),
		Permissions:           perms,
		InputTokens:           a.turnTracker.inputTokens,
		OutputTokens:          a.turnTracker.outputTokens,
		OutputTokensPerSecond: a.turnTracker.outputRate,
		SpeedEstimated:        a.turnTracker.speedEstimated,
		LastError:             a.turnTracker.lastError,
	}
}

// RunningNative reports whether a built-in native turn is currently active.
func (a *AgentController) RunningNative() bool {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.turnTracker.turnActive && a.sessionConfig.isNative
}

// RenderPlainText returns a clean text transcript for `dodo mux capture` on an Agent pane.
func (a *AgentController) RenderPlainText() string {
	return renderPlainTextSnapshot(a.Snapshot())
}

// SwitchAgent resets the active built-in dodo native agent session.
// External ACP agents are disabled.
func (a *AgentController) SwitchAgent(agentID string) error {
	agentID = strings.TrimSpace(agentID)
	a.turnTracker.stopLoopController(true)
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnTracker.turnActive || a.switching {
		a.mu.Unlock()
		return fmt.Errorf("wait for the current turn before switching agents")
	}
	if agentID != "" && !config.SelectsNativeAgent(a.sessionConfig.cfg.Agents, agentID) {
		a.mu.Unlock()
		return fmt.Errorf("external ACP agents are disabled; built-in dodo agent is active")
	}
	old := a.runner
	pb, localPerms := a.permissionBroker.takePermissionsForCancelLocked(old)
	a.runner = nil
	a.sessionConfig.resetBackendConfigTrackingLocked()
	a.turnTracker.resetForSessionResetLocked()
	a.permissionBroker.resetPermissionsLocked("")
	a.sessionConfig.resetToNativeDefaultsLocked()
	a.transcriptStore.appendSystemLocked("Switched to dodo (" + a.sessionConfig.modelLabelLocked() + ")")
	onSession := a.sessionConfig.onNewGroupSession
	onFullCompact := a.sessionConfig.onFullCompact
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

// Clear resets the visual transcript and closes the underlying runner so the next prompt starts fresh.
func (a *AgentController) Clear() error {
	a.turnTracker.stopLoopController(true)
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnTracker.turnActive || a.switching {
		a.mu.Unlock()
		return fmt.Errorf("cancel the active turn before clearing")
	}
	old := a.runner
	pb, localPerms := a.permissionBroker.takePermissionsForCancelLocked(old)
	a.runner = nil
	a.sessionConfig.resetBackendConfigTrackingLocked()
	a.turnTracker.resetForSessionResetLocked()
	a.permissionBroker.resetPermissionsLocked("")
	a.transcriptStore.clearLocked()
	onSession := a.sessionConfig.onNewGroupSession
	onFullCompact := a.sessionConfig.onFullCompact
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
