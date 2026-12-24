package core

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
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
	native, _ := a.runner.(*nativeRunner)
	if native != nil && a.appliedCfgVersion == prevVer {
		a.appliedCfgVersion = a.cfgVersion
	}
	a.mu.Unlock()
	if native != nil {
		native.sess.SetAutoVerify(norm)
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
	native, _ := a.runner.(*nativeRunner)
	if native != nil && a.appliedCfgVersion == prevVer {
		a.appliedCfgVersion = a.cfgVersion
	}
	a.mu.Unlock()
	if native != nil {
		native.sess.SetReasoningEffort(norm)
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
type SlashCommand struct {
	Name        string
	Description string
}

// AvailableSlashCommands returns Harness commands, discovered skills, and MCP prompts.
func (a *AgentController) AvailableSlashCommands() []SlashCommand {
	a.mu.RLock()
	isNative := a.isNative
	native, _ := a.runner.(*nativeRunner)
	a.mu.RUnlock()
	if !isNative {
		return nil
	}
	var out []SlashCommand
	for _, c := range harness.AvailableCommands() {
		out = append(out, SlashCommand{Name: "/" + c.Name, Description: c.Description})
	}
	if native != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
		defer cancel()
		for _, sk := range native.sess.Skills(ctx) {
			if sk.Disabled {
				continue
			}
			desc := sk.Description
			if desc == "" {
				desc = "Invoke skill " + sk.ID
			}
			out = append(out, SlashCommand{Name: "/" + sk.ID, Description: "[skill] " + desc})
		}
		for _, pr := range native.sess.MCPPrompts() {
			desc := pr.Description
			if desc == "" {
				desc = "MCP prompt from " + pr.ServerID
			}
			out = append(out, SlashCommand{Name: fmt.Sprintf("/mcp:%s:%s", pr.ServerID, pr.Name), Description: "[mcp] " + desc})
		}
	}
	return out
}

// ListSessions returns saved Native Agent sessions for this workspace (newest first).
func (a *AgentController) ListSessions(limit int) ([]harness.SessionSummary, error) {
	a.mu.RLock()
	root := a.root
	a.mu.RUnlock()
	return harness.ListWorkspaceSessions("", root, limit)
}

// SearchSessions performs full-text search across saved Native Agent sessions
// in this workspace (or across all workspaces when opts.AllWorkspaces is true).
func (a *AgentController) SearchSessions(opts harness.SessionSearchOptions) ([]harness.SessionSearchHit, error) {
	if !opts.AllWorkspaces && strings.TrimSpace(opts.WorkspaceKey) == "" {
		a.mu.RLock()
		opts.WorkspaceKey = a.root
		a.mu.RUnlock()
	}
	return harness.SearchSessions(opts)
}

func nativeSessionExists(root, sessionID string) (bool, error) {
	return harness.SessionExists("", root, sessionID)
}

// ResumeSession switches this Agent controller (Native or external ACP) to a
// previously saved session ID. The previous active runner is kept intact until
// the target session initializes cleanly, and concurrent lifecycle operations
// are gated while the switch is in flight.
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
	customBackend := a.agentBackend
	a.mu.Unlock()

	clearedSwitching := false
	defer func() {
		if !clearedSwitching {
			a.mu.Lock()
			a.switching = false
			a.mu.Unlock()
		}
	}()

	if customBackend != nil {
		exists, err := customBackend.SessionExists(root, sessionID)
		if err != nil {
			return err
		}
		if !exists {
			return fmt.Errorf("session %q not found", sessionID)
		}
		custom, err := a.openCustomBackendRunner(context.Background(), sessionID)
		if err != nil {
			return err
		}
		a.mu.Lock()
		if a.closed {
			a.switching = false
			clearedSwitching = true
			a.mu.Unlock()
			custom.Close()
			return fmt.Errorf("agent controller is closed")
		}
		prev := a.runner
		a.runner = custom
		a.switching = false
		clearedSwitching = true
		a.sessionSeq++
		if m := strings.TrimSpace(custom.sess.Mode()); m != "" {
			a.mode = m
		}
		a.goalState = nil
		a.loopState = nil
		a.mcpStatuses = nil
		a.cancelAllPermissionsLocked()
		a.instanceID = newControllerInstanceID()
		a.allowedRules = map[string]bool{}
		a.resolvedPerms = map[string]PermissionResolveResult{}
		a.resetUsageLocked()
		a.items = nil
		a.markItemsDirtyLocked()
		a.draft = ""
		a.state = "ready"
		a.lastError = ""
		a.appendSystemLocked("Resumed session " + sessionID)
		onFullCompact := a.onFullCompact
		a.mu.Unlock()
		if prev != nil {
			prev.Close()
		}
		if onFullCompact != nil {
			onFullCompact()
		}
		a.emitNotify()
		return nil
	}

	exists, err := harness.SessionExists("", root, sessionID)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("session %q not found", sessionID)
	}

	// Initialize the replacement runner BEFORE touching or closing the current
	// runner so a failed resume leaves the previous session completely intact.
	init, err := a.initNativeRunnerWithSession(sessionID)
	if err != nil {
		return err
	}
	lineage := init.runner.sess.Store().ActiveLineageNodes()

	installed := a.installNativeRunner(context.Background(), init, func(nr *nativeRunner) {
		a.switching = false
		clearedSwitching = true
		a.isNative = true
		a.agentID, a.agentName = config.NativeAgentID, config.NativeAgentID
		a.mode = nr.sess.Mode()
		a.resetUsageLocked()
		a.items = nil
		a.markItemsDirtyLocked()
		a.draft = ""
		a.cancelAllPermissionsLocked()
		a.instanceID = newControllerInstanceID()
		a.allowedRules = map[string]bool{}
		a.resolvedPerms = map[string]PermissionResolveResult{}
		a.state = "ready"
		a.lastError = ""
		a.replayLineageLocked(lineage)
		a.appendSystemLocked("Resumed session " + sessionID)
		tot, _, _ := nr.sess.Telemetry()
		a.inputTokens = tot.TotalPromptTokens()
		a.cacheReadTokens = tot.CacheReadTokens
		a.cacheWriteTokens = tot.CacheWriteTokens
		a.outputTokens = tot.OutputTokens
		a.costUSD = tot.EstimatedCostUSD()
		a.lastPrompt, a.lastCacheRead, a.contextWindow, a.promptEstimated = nr.sess.PromptTelemetry()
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

// replayLineageLocked populates a.items from a session store's active lineage nodes.
func (a *AgentController) replayLineageLocked(lineage []harness.SessionNode) {
	toolIdxByCallID := make(map[string]int)
	replayMsg := func(msg llm.Message, ts time.Time) {
		switch msg.Role {
		case llm.RoleUser:
			if text := harness.ExtractUserPromptText(msg.Parts); strings.TrimSpace(text) != "" {
				a.appendItemLocked(TranscriptItem{Kind: ItemUser, Text: text, CreatedAt: ts})
			}
		case llm.RoleAssistant:
			for _, p := range msg.Parts {
				switch p.Type {
				case "thinking":
					if p.Text != "" {
						a.appendItemLocked(TranscriptItem{Kind: ItemThinking, Text: p.Text, Finished: true, Collapsed: true, CreatedAt: ts})
					}
				case "redacted_thinking":
					a.appendItemLocked(TranscriptItem{Kind: ItemThinking, Text: "[Encrypted reasoning (redacted)]", Finished: true, Collapsed: true, CreatedAt: ts})
				case "text":
					if p.Text != "" {
						a.appendItemLocked(TranscriptItem{Kind: ItemAssistant, Text: p.Text, Finished: true, CreatedAt: ts})
					}
				case "tool_use":
					args := ""
					if a.cfg.NativeAgent.UI.EffectiveShowToolArgs() && len(p.Input) > 0 {
						args = boundedDetail(string(p.Input))
					}
					title := FormatToolTitleFromInput(p.ToolName, p.Input, a.root)
					idx := len(a.items)
					a.appendItemLocked(TranscriptItem{
						Kind:       ItemToolCall,
						ID:         p.ToolCallID,
						ToolName:   p.ToolName,
						Title:      title,
						Args:       args,
						ToolStatus: "done",
						Collapsed:  true,
						CreatedAt:  ts,
					})
					if p.ToolCallID != "" {
						toolIdxByCallID[p.ToolCallID] = idx
					}
				}
			}
		case llm.RoleTool:
			for _, p := range msg.Parts {
				if p.Type != "tool_result" {
					continue
				}
				st := "done"
				if p.IsError {
					st = "failed"
				}
				toolName := p.ToolName
				if idx, ok := toolIdxByCallID[p.ToolCallID]; ok && idx < len(a.items) {
					if toolName == "" {
						toolName = a.items[idx].ToolName
					}
					summary, cleanDetail := SummarizeToolResult(toolName, p.Text, "", nil, p.IsError)
					a.items[idx].ToolStatus = st
					a.items[idx].Summary = summary
					a.items[idx].Detail = boundedDetail(cleanDetail)
					if p.IsError {
						a.items[idx].Collapsed = false
					}
					a.markItemsDirtyLocked()
				} else {
					title := toolName
					if title == "" {
						title = "Tool"
					}
					summary, cleanDetail := SummarizeToolResult(toolName, p.Text, "", nil, p.IsError)
					a.appendItemLocked(TranscriptItem{
						Kind:       ItemToolCall,
						ID:         p.ToolCallID,
						ToolName:   toolName,
						Title:      NormalizeToolTitle(toolName, title, nil, a.root, p.IsError),
						Summary:    summary,
						Detail:     boundedDetail(cleanDetail),
						ToolStatus: st,
						Collapsed:  !p.IsError,
						CreatedAt:  ts,
					})
				}
			}
		}
	}
	for _, node := range lineage {
		switch node.Kind {
		case harness.NodeCompaction:
			if strings.TrimSpace(node.Summary) != "" {
				a.appendItemLocked(TranscriptItem{
					Kind:      ItemSystem,
					Text:      "Context compacted:\n" + node.Summary,
					CreatedAt: node.Timestamp,
				})
			}
			for _, tm := range node.PreservedTail {
				replayMsg(tm, node.Timestamp)
			}
		case harness.NodeMessage:
			if node.Message != nil {
				replayMsg(*node.Message, node.Timestamp)
			}
		case harness.NodeCheckpoint:
			if node.CheckpointID != "" {
				label := strings.TrimSpace(node.Label)
				if label != "" {
					a.appendItemLocked(TranscriptItem{Kind: ItemSystem, Text: fmt.Sprintf("Checkpoint %s (%s)", node.CheckpointID, label), CreatedAt: node.Timestamp})
				} else {
					a.appendItemLocked(TranscriptItem{Kind: ItemSystem, Text: "Checkpoint " + node.CheckpointID, CreatedAt: node.Timestamp})
				}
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
	a.runner = nil
	a.mcpStatuses = nil
	a.cancelAllPermissionsLocked()
	a.mu.Unlock()
	if r != nil {
		r.Close()
	}
}
