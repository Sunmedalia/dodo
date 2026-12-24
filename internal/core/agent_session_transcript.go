package core

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/agent/contract"
	"dodo/internal/agent/llm"
	"dodo/internal/agentport"
	"dodo/internal/config"
)

// AutoVerify returns the active post-edit verification policy for this agent.
func (a *AgentController) AutoVerify() string {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.cfg.NativeAgent.EffectiveAutoVerify()
}

// SetAutoVerify updates the post-edit verification policy for the active native session.
func (a *AgentController) SetAutoVerify(policy string) error {
	norm, ok := config.NormalizeAutoVerify(policy)
	if !ok || norm == "" {
		return fmt.Errorf("invalid verify policy %q (expected off|on_failure|always)", policy)
	}
	a.mu.Lock()
	a.cfg.NativeAgent.AutoVerify = norm
	prevVer := a.cfgVersion
	a.cfgVersion++
	cr, _ := a.runner.(*customBackendRunner)
	if cr != nil && a.appliedCfgVersion == prevVer {
		a.appliedCfgVersion = a.cfgVersion
	}
	a.mu.Unlock()
	if cr != nil && cr.sess != nil {
		if cs, ok := cr.sess.(ConfigurableSession); ok {
			cs.SetAutoVerify(norm)
		}
	}
	a.emitNotify()
	return nil
}

// SetReasoningEffort updates reasoning effort for the native session.
func (a *AgentController) SetReasoningEffort(effort string) error {
	norm, ok := config.NormalizeReasoningEffort(effort)
	if !ok {
		return fmt.Errorf("invalid reasoning effort %q (expected off|low|medium|high|max)", effort)
	}
	a.mu.Lock()
	a.reasoningEffort = norm
	a.cfg.NativeAgent.ReasoningEffort = norm
	prevVer := a.cfgVersion
	a.cfgVersion++
	cr, _ := a.runner.(*customBackendRunner)
	if cr != nil && a.appliedCfgVersion == prevVer {
		a.appliedCfgVersion = a.cfgVersion
	}
	a.mu.Unlock()
	if cr != nil && cr.sess != nil {
		if cs, ok := cr.sess.(ConfigurableSession); ok {
			_ = cs.SetReasoningEffort(norm)
		}
	}
	a.emitNotify()
	return nil
}

// SetThinkingDisplay updates thinking display policy and refreshes non-manual items.
func (a *AgentController) SetThinkingDisplay(mode string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if !config.ValidThinkingDisplay(mode) {
		return fmt.Errorf("invalid thinking display %q (expected stream_collapse|expanded|collapsed|hidden)", mode)
	}
	if mode == "" {
		mode = config.ThinkingDisplayStreamCollapse
	}
	a.mu.Lock()
	a.cfg.NativeAgent.UI.ThinkingDisplay = mode
	for i := range a.items {
		it := &a.items[i]
		if it.Kind != ItemThinking || it.Manual {
			continue
		}
		if it.Finished {
			it.Collapsed = mode != config.ThinkingDisplayExpanded
		} else {
			it.Collapsed = mode == config.ThinkingDisplayCollapsed
		}
	}
	a.markItemsDirtyLocked()
	a.mu.Unlock()
	a.emitNotify()
	return nil
}

// ToggleLatestThinking toggles the most recent thinking block, falling back to the last tool item.
func (a *AgentController) ToggleLatestThinking() bool {
	a.mu.Lock()
	toggled := false
	for i := len(a.items) - 1; i >= 0; i-- {
		if a.items[i].Kind == ItemThinking {
			a.items[i].Manual = true
			a.items[i].Collapsed = !a.items[i].Collapsed
			toggled = true
			break
		}
	}
	if !toggled {
		for i := len(a.items) - 1; i >= 0; i-- {
			if a.items[i].Kind == ItemToolCall {
				a.items[i].Manual = true
				a.items[i].Collapsed = !a.items[i].Collapsed
				toggled = true
				break
			}
		}
	}
	if toggled {
		a.markItemsDirtyLocked()
	}
	a.mu.Unlock()
	if toggled {
		a.emitNotify()
	}
	return toggled
}

// ToggleAllThinking expands all thinking blocks if any are collapsed, otherwise collapses all.
func (a *AgentController) ToggleAllThinking() (expanded bool, count int) {
	a.mu.Lock()
	anyCollapsed := false
	for _, it := range a.items {
		if it.Kind == ItemThinking {
			count++
			if it.Collapsed {
				anyCollapsed = true
			}
		}
	}
	if count > 0 {
		expanded = anyCollapsed
		for i := range a.items {
			if a.items[i].Kind == ItemThinking {
				a.items[i].Manual = true
				a.items[i].Collapsed = !expanded
			}
		}
		a.markItemsDirtyLocked()
	}
	a.mu.Unlock()
	if count > 0 {
		a.emitNotify()
	}
	return expanded, count
}

func (a *AgentController) finishOpenThinkingLocked(ui config.AgentUIConfig) {
	changed := false
	for i := range a.items {
		it := &a.items[i]
		if it.Kind == ItemThinking && !it.Finished {
			it.Finished = true
			if it.DurationMs == 0 && !it.CreatedAt.IsZero() {
				it.DurationMs = time.Since(it.CreatedAt).Milliseconds()
			}
			if !it.Manual {
				it.Collapsed = ui.EffectiveThinkingDisplay() != config.ThinkingDisplayExpanded
			}
			changed = true
		}
	}
	if changed {
		a.markItemsDirtyLocked()
	}
}

// SlashCommand describes one discoverable slash command for TUI autocomplete.
type SlashCommand = agentport.SlashCommand

// AvailableSlashCommands returns Harness commands, discovered skills, and MCP prompts.
func (a *AgentController) AvailableSlashCommands() []SlashCommand {
	a.mu.RLock()
	isNative := a.isNative
	cr, _ := a.runner.(*customBackendRunner)
	a.mu.RUnlock()
	if !isNative {
		return nil
	}
	if cr != nil && cr.sess != nil {
		if ms, ok := cr.sess.(MCPSession); ok {
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			return ms.AvailableSlashCommands(ctx)
		}
	}
	return defaultBuiltinSlashCommands()
}

func defaultBuiltinSlashCommands() []SlashCommand {
	return []SlashCommand{
		{Name: "/help", Description: "Show available commands"},
		{Name: "/clear", Description: "Start a fresh conversation"},
		{Name: "/compact", Description: "Summarize conversation to free context window"},
		{Name: "/rewind", Description: "Rewind files and/or conversation to an earlier checkpoint"},
		{Name: "/resume", Description: "Resume a previous saved session"},
		{Name: "/model", Description: "Switch active model"},
		{Name: "/mode", Description: "Switch permission mode (auto|plan|ask|bypass)"},
		{Name: "/effort", Description: "Set reasoning effort (off|low|medium|high|max)"},
		{Name: "/verify", Description: "Set post-edit auto-verify policy"},
		{Name: "/goal", Description: "Run an autonomous goal loop"},
		{Name: "/loop", Description: "Run a periodic or continuous prompt loop"},
		{Name: "/mcp", Description: "Inspect or reconnect MCP servers"},
	}
}

// ListSessions returns saved Agent sessions for this workspace (newest first).
func (a *AgentController) ListSessions(limit int) ([]contract.SessionSummary, error) {
	a.mu.RLock()
	root := a.root
	b := a.activeAgentBackendLocked()
	a.mu.RUnlock()
	if b == nil {
		return nil, nil
	}
	if lb, ok := b.(SessionListingBackend); ok {
		return lb.ListSessions(root, limit)
	}
	return nil, nil
}

// SearchSessions performs full-text search across saved Agent sessions
// in this workspace (or across all workspaces when opts.AllWorkspaces is true).
func (a *AgentController) SearchSessions(opts contract.SessionSearchOptions) ([]contract.SessionSearchHit, error) {
	a.mu.RLock()
	if !opts.AllWorkspaces && strings.TrimSpace(opts.WorkspaceKey) == "" {
		opts.WorkspaceKey = a.root
	}
	b := a.activeAgentBackendLocked()
	a.mu.RUnlock()
	if b == nil {
		return nil, nil
	}
	if lb, ok := b.(SessionListingBackend); ok {
		return lb.SearchSessions(opts)
	}
	return nil, nil
}

// ResumeSession switches this Agent controller to a previously saved session ID.
// The previous active runner is kept intact until the target session initializes
// cleanly, and concurrent lifecycle operations are gated while the switch is in flight.
func (a *AgentController) ResumeSession(sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return fmt.Errorf("empty session ID")
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnActive {
		a.mu.Unlock()
		return fmt.Errorf("wait for the active turn before switching sessions")
	}
	if a.switching {
		a.mu.Unlock()
		return fmt.Errorf("session switch already in progress")
	}
	a.switching = true
	root := a.root
	backend := a.activeAgentBackendLocked()
	a.mu.Unlock()

	clearedSwitching := false
	defer func() {
		if !clearedSwitching {
			a.mu.Lock()
			a.switching = false
			a.mu.Unlock()
		}
	}()

	if backend == nil {
		return fmt.Errorf("agent backend is not configured")
	}
	exists, err := backend.SessionExists(root, sessionID)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("session %q not found", sessionID)
	}

	init, err := a.openBackendRunner(context.Background(), sessionID)
	if err != nil {
		return err
	}
	var history []AgentHistoryItem
	if ts, ok := init.runner.sess.(TranscriptSession); ok {
		history = ts.ReplayTranscript()
	}
	var telemetry *AgentPromptTelemetry
	if cs, ok := init.runner.sess.(ConfigurableSession); ok {
		t := cs.PromptTelemetry()
		telemetry = &t
	}

	installed := a.installBackendRunner(context.Background(), init, func(cr *customBackendRunner) {
		a.switching = false
		clearedSwitching = true
		if cr.sess.Capabilities().Kind == "native" {
			a.isNative = true
			a.agentID, a.agentName = config.NativeAgentID, config.NativeAgentID
		}
		if m := strings.TrimSpace(cr.sess.Mode()); m != "" {
			a.mode = m
		}
		if _, hasGL := cr.sess.(GoalLoopSession); !hasGL {
			a.goalState = nil
		}
		a.loopState = nil
		a.mcpStatuses = nil
		if pb, ok := cr.sess.(PermissionBrokerSession); ok {
			if sid := pb.InstanceID(); sid != "" {
				a.instanceID = sid
			}
		} else {
			a.instanceID = newControllerInstanceID()
		}
		a.allowedRules = map[string]bool{}
		a.resolvedPerms = map[string]PermissionResolveResult{}
		a.resetUsageLocked()
		a.items = nil
		a.markItemsDirtyLocked()
		a.draft = ""
		a.state = "ready"
		a.lastError = ""
		if len(history) > 0 {
			a.replayHistoryItemsLocked(history)
		}
		a.appendSystemLocked("Resumed session " + sessionID)
		if telemetry != nil {
			a.inputTokens = telemetry.InputTokens
			a.cacheReadTokens = telemetry.CacheReadTokens
			a.cacheWriteTokens = telemetry.CacheWriteTokens
			a.outputTokens = telemetry.OutputTokens
			a.costUSD = telemetry.CostUSD
			a.lastPrompt = telemetry.LastPromptTokens
			a.lastCacheRead = telemetry.LastCacheReadTokens
			provCfg, _ := a.cfg.NativeAgent.EffectiveProviderConfig(a.providerID)
			if telemetry.ContextExplicit || llm.KnownContextWindow(a.model, provCfg, a.cfg.NativeAgent.ContextWindow) > 0 {
				a.contextWindow = telemetry.ContextWindow
			} else {
				a.contextWindow = 0
			}
			a.promptEstimated = telemetry.PromptEstimated
		}
	})
	if !installed {
		return fmt.Errorf("agent controller is closed")
	}
	a.mu.RLock()
	onFullCompact := a.onFullCompact
	a.mu.RUnlock()
	if onFullCompact != nil {
		onFullCompact()
	}
	a.emitNotify()
	return nil
}

// replayHistoryItemsLocked populates a.items from backend-projected history items.
func (a *AgentController) replayHistoryItemsLocked(history []AgentHistoryItem) {
	toolIdxByCallID := make(map[string]int)
	for _, h := range history {
		switch h.Kind {
		case "user":
			if strings.TrimSpace(h.Text) != "" {
				a.appendItemLocked(TranscriptItem{Kind: ItemUser, Text: h.Text, CreatedAt: h.CreatedAt})
			}
		case "thinking":
			if h.Text != "" {
				a.appendItemLocked(TranscriptItem{Kind: ItemThinking, Text: h.Text, Finished: true, Collapsed: true, CreatedAt: h.CreatedAt})
			}
		case "assistant":
			if h.Text != "" {
				a.appendItemLocked(TranscriptItem{Kind: ItemAssistant, Text: h.Text, Finished: true, CreatedAt: h.CreatedAt})
			}
		case "system":
			if strings.TrimSpace(h.Text) != "" {
				a.appendItemLocked(TranscriptItem{Kind: ItemSystem, Text: h.Text, CreatedAt: h.CreatedAt})
			}
		case "checkpoint":
			if strings.TrimSpace(h.Text) != "" {
				a.appendItemLocked(TranscriptItem{Kind: ItemSystem, Text: h.Text, CreatedAt: h.CreatedAt})
			}
		case "tool_use":
			args := ""
			if a.cfg.NativeAgent.UI.EffectiveShowToolArgs() && len(h.RawInput) > 0 {
				args = boundedDetail(string(h.RawInput))
			}
			title := FormatToolTitleFromInput(h.ToolName, h.RawInput, a.root)
			idx := len(a.items)
			a.appendItemLocked(TranscriptItem{
				Kind:       ItemToolCall,
				ID:         h.ToolCallID,
				ToolName:   h.ToolName,
				Title:      title,
				Args:       args,
				ToolStatus: "done",
				Collapsed:  true,
				CreatedAt:  h.CreatedAt,
			})
			if h.ToolCallID != "" {
				toolIdxByCallID[h.ToolCallID] = idx
			}
		case "tool_result":
			st := "done"
			if h.IsError {
				st = "failed"
			}
			toolName := h.ToolName
			if idx, ok := toolIdxByCallID[h.ToolCallID]; ok && idx < len(a.items) {
				if toolName == "" {
					toolName = a.items[idx].ToolName
				}
				summary, cleanDetail := SummarizeToolResult(toolName, h.Text, "", nil, h.IsError)
				a.items[idx].ToolStatus = st
				a.items[idx].Summary = summary
				a.items[idx].Detail = boundedDetail(cleanDetail)
				if h.IsError {
					a.items[idx].Collapsed = false
				}
				a.markItemsDirtyLocked()
			} else {
				title := toolName
				if title == "" {
					title = "Tool"
				}
				summary, cleanDetail := SummarizeToolResult(toolName, h.Text, "", nil, h.IsError)
				a.appendItemLocked(TranscriptItem{
					Kind:       ItemToolCall,
					ID:         h.ToolCallID,
					ToolName:   toolName,
					Title:      NormalizeToolTitle(toolName, title, nil, a.root, h.IsError),
					Summary:    summary,
					Detail:     boundedDetail(cleanDetail),
					ToolStatus: st,
					Collapsed:  !h.IsError,
					CreatedAt:  h.CreatedAt,
				})
			}
		}
	}
}

func (a *AgentController) ToggleItem(id string) {
	a.mu.Lock()
	for i := len(a.items) - 1; i >= 0; i-- {
		if (id == "" || a.items[i].ID == id) && (a.items[i].Kind == ItemThinking || a.items[i].Kind == ItemToolCall) {
			a.items[i].Manual = true
			a.items[i].Collapsed = !a.items[i].Collapsed
			a.markItemsDirtyLocked()
			break
		}
	}
	a.mu.Unlock()
	a.emitNotify()
}

func (a *AgentController) AppendSystem(msg string) {
	a.mu.Lock()
	a.appendSystemLocked(msg)
	a.mu.Unlock()
	a.emitNotify()
}

func (a *AgentController) appendSystemLocked(msg string) {
	a.appendItemLocked(TranscriptItem{
		Kind:      ItemSystem,
		Text:      msg,
		CreatedAt: time.Now(),
	})
}

func (a *AgentController) appendItemLocked(it TranscriptItem) {
	a.seq++
	if it.ID == "" {
		it.ID = fmt.Sprintf("msg-%d", a.seq)
	}
	a.items = append(a.items, it)
	a.markItemsDirtyLocked()
}

func (a *AgentController) appendDeltaLocked(kind ItemKind, text, stepID string) {
	if text == "" {
		return
	}
	if n := len(a.items); n > 0 && a.items[n-1].Kind == kind && a.items[n-1].StepID == stepID && !a.items[n-1].Finished {
		a.items[n-1].Text += text
		a.markItemsDirtyLocked()
		return
	}
	a.appendItemLocked(TranscriptItem{
		Kind:      kind,
		StepID:    stepID,
		Text:      text,
		Collapsed: kind == ItemThinking,
		CreatedAt: time.Now(),
	})
}

func (a *AgentController) upsertToolCallLocked(id, name, title, status, detail string, durMs int64) *TranscriptItem {
	for i := len(a.items) - 1; i >= 0; i-- {
		if a.items[i].Kind == ItemToolCall && a.items[i].ID == id && id != "" {
			if title != "" {
				a.items[i].Title = title
			}
			if name != "" {
				a.items[i].ToolName = name
			}
			if status != "" {
				a.items[i].ToolStatus = status
			}
			if detail != "" {
				a.items[i].Detail = detail
			}
			if durMs > 0 {
				a.items[i].DurationMs = durMs
			}
			a.markItemsDirtyLocked()
			return &a.items[i]
		}
	}
	a.appendItemLocked(TranscriptItem{
		ID:         id,
		Kind:       ItemToolCall,
		ToolName:   name,
		Title:      title,
		ToolStatus: status,
		Detail:     detail,
		DurationMs: durMs,
		Collapsed:  true,
		CreatedAt:  time.Now(),
	})
	return &a.items[len(a.items)-1]
}

func (a *AgentController) modelLabelLocked() string {
	if a.model != "" {
		return a.model
	}
	if a.providerID != "" {
		return a.providerID
	}
	return "unconfigured"
}

// RenderPlainText returns a clean text transcript for `dodo mux capture` on an Agent pane.
func (a *AgentController) RenderPlainText() string {
	snap := a.Snapshot()
	var b strings.Builder
	fmt.Fprintf(&b, "Agent: %s", snap.AgentName)
	if snap.Model != "" {
		fmt.Fprintf(&b, " (%s)", snap.Model)
	}
	if snap.Mode != "" {
		fmt.Fprintf(&b, " [%s]", snap.Mode)
	}
	fmt.Fprintf(&b, " state=%s\n", snap.State)
	for _, it := range snap.Items {
		switch it.Kind {
		case ItemUser:
			fmt.Fprintf(&b, "\n> %s\n", it.Text)
		case ItemAssistant:
			fmt.Fprintf(&b, "\n%s\n", it.Text)
		case ItemToolCall:
			lbl := it.Title
			if lbl == "" {
				lbl = it.ToolName
			}
			fmt.Fprintf(&b, "[tool:%s %s]\n", lbl, it.ToolStatus)
		case ItemSystem:
			fmt.Fprintf(&b, "-- %s\n", it.Text)
		case ItemError:
			fmt.Fprintf(&b, "ERROR: %s\n", it.Text)
		}
	}
	for _, p := range snap.Permissions {
		fmt.Fprintf(&b, "\n[PENDING PERMISSION %s] %s\n", p.ID, p.Title)
	}
	return b.String()
}

func (a *AgentController) Close() {
	a.stopLoopController(true)
	a.mu.Lock()
	a.closed = true
	if a.cancel != nil {
		a.cancel()
	}
	a.signalTurnDoneLocked()
	r := a.runner
	pb, localPerms := a.takePermissionsForCancelLocked(r)
	a.runner = nil
	a.mcpStatuses = nil
	a.mu.Unlock()
	cancelPermissionsUnlocked(pb, localPerms)
	if r != nil {
		r.Close()
	}
}
