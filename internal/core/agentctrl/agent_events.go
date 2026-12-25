package agentctrl

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"

	"dodo/internal/acp"
	"dodo/internal/agent/contract"
	"dodo/internal/agentport"
	"dodo/internal/config"
	"dodo/internal/review"
)

func boundedDetail(text string) string {
	const limit = 16 * 1024
	if len(text) <= limit {
		return strings.ToValidUTF8(text, "")
	}
	i, j := limit/2, len(text)-limit/2
	for i > 0 && !utf8.RuneStart(text[i]) {
		i--
	}
	for j < len(text) && !utf8.RuneStart(text[j]) {
		j++
	}
	return strings.ToValidUTF8(text[:i]+"\n… truncated …\n"+text[j:], "")
}

// HandleBackendEvent processes a normalized AgentBackendEvent into transcript,
// permission, token, and lifecycle state.
func (a *AgentController) HandleBackendEvent(ev AgentBackendEvent) {
	a.handleBackendEvent(ev)
}

func (a *AgentController) handleBackendEvent(ev AgentBackendEvent) {
	var onGroupCompact, onFullCompact func()
	var muxEvType, muxEvDetail string
	var muxErrDetail string
	var syncRunner *customBackendRunner
	refreshReview := false
	streamOnly := false

	a.mu.Lock()
	ui := a.cfg.NativeAgent.UI
	toolKey := ev.ToolCallID
	if ev.TurnID != "" && ev.ToolCallID != "" {
		toolKey = fmt.Sprintf("%d/%s/%s", a.sessionSeq, ev.TurnID, ev.ToolCallID)
	}
	if ev.OutputTokensPerSecond > 0 {
		a.outputRate = ev.OutputTokensPerSecond
		a.speedEstimated = ev.Kind != "usage"
	}

	switch ev.Kind {
	case "runtime_turn_start":
		// Runtime-driven turns (e.g. /loop iterations) start directly in
		// runtime.Session without going through AgentController.SendTurn.
		if !a.turnActive {
			a.turnActive = true
			a.runtimeDrivenTurn = true
			a.turnStartedAt = time.Now()
			a.plan = nil
			a.verification = ""
			a.state = "thinking"
			a.lastError = ""
			if p := strings.TrimSpace(ev.Text); p != "" {
				a.appendItemLocked(TranscriptItem{
					Kind:      ItemUser,
					Text:      p,
					CreatedAt: time.Now(),
				})
			}
			muxEvType = "agent.turn_start"
		}
	case "runtime_turn_done":
		if a.runtimeDrivenTurn {
			if cr, ok := a.runner.(*customBackendRunner); ok && cr != nil && cr.sess != nil {
				if qs, hasQ := cr.sess.(QueueableSession); hasQ {
					steer, follow := qs.ClearQueues()
					for _, m := range append(steer, follow...) {
						if a.draft != "" {
							a.draft += "\n"
						}
						a.draft += m.Text
					}
					a.steering, a.followUps = nil, nil
				}
				if a.pendingProviderRebuild || a.appliedCfgVersion != a.cfgVersion {
					syncRunner = cr
				}
			}
			a.finishOpenThinkingLocked(ui)
			for i := len(a.items) - 1; i >= 0; i-- {
				if a.items[i].Kind == ItemAssistant && !a.items[i].Finished {
					a.items[i].Finished = true
					a.markItemsDirtyLocked()
				}
			}
			a.turnActive = false
			a.runtimeDrivenTurn = false
			a.signalTurnDoneLocked()
			switch ev.Status {
			case "cancelled":
				a.state = "cancelled"
			case "failed":
				a.state = "error"
				if ev.Text != "" {
					a.lastError = ev.Text
					a.appendItemLocked(TranscriptItem{Kind: ItemError, Text: ev.Text, CreatedAt: time.Now()})
					muxErrDetail = ev.Text
				}
			default:
				if a.state == "thinking" || a.state == "verifying" {
					a.state = "completed"
					a.completedAt = time.Now()
				}
			}
			muxEvType = "agent.turn_end"
			refreshReview = true
		}
	case "turn_start":
		a.outputRate, a.speedEstimated = 0, false
		a.turnStartedAt = time.Now()
	case "user_message_injected":
		if ev.SystemKind == "follow_up" && len(a.followUps) > 0 {
			a.followUps = a.followUps[1:]
		} else if ev.SystemKind == "steering" && len(a.steering) > 0 {
			a.steering = a.steering[1:]
		}
		if ev.SystemKind == "follow_up" {
			a.plan = nil
			a.verification = ""
			a.state = "thinking"
		} else if ev.SystemKind == "steering" && a.state == "verifying" {
			a.state = "thinking"
		}
		a.appendItemLocked(TranscriptItem{Kind: ItemUser, Text: ev.Text, CreatedAt: time.Now()})
	case "verification":
		a.verification = ev.Status
		if ev.Status == "running" {
			a.state = "verifying"
		} else {
			kind := ItemSystem
			if ev.Status == "failed" {
				kind = ItemError
			}
			a.appendItemLocked(TranscriptItem{Kind: kind, Text: ev.Text, CreatedAt: time.Now()})
		}
	case "turn_done":
		switch ev.StopReason {
		case acp.StopReasonCancelled:
			a.state = "cancelled"
		case acp.StopReasonEndTurn:
			a.state = "completed"
			a.completedAt = time.Now()
		case "error":
			a.state = "error"
		default:
			if ev.StopReason != "" {
				a.state = "paused"
				a.appendSystemLocked("Stopped · " + ev.StopReason)
			}
		}
		a.finishOpenThinkingLocked(ui)
		for i := range a.items {
			it := &a.items[i]
			if it.Kind == ItemAssistant && !it.Finished {
				it.Finished = true
				a.markItemsDirtyLocked()
			}
			if it.ToolStatus == "running" {
				it.ToolStatus = "stopped"
				a.markItemsDirtyLocked()
			}
		}
	case "step_reset":
		if ev.MessageID != "" {
			kept := a.items[:0]
			for _, it := range a.items {
				if it.StepID == ev.MessageID {
					continue
				}
				kept = append(kept, it)
			}
			a.items = kept
			a.markItemsDirtyLocked()
		}
	case "effort_changed":
		a.reasoningEffort = ev.Effort
	case "subagent_start":
		subKey := fmt.Sprintf("%d/sub/%s", a.sessionSeq, ev.SubagentID)
		title := strings.SplitN(ev.Text, "\n", 2)[0]
		a.upsertToolCallLocked(subKey, "agent", "Agent · "+ev.SubagentRole+" · "+title, "running", boundedDetail(ev.Text), 0)
	case "subagent_done":
		subKey := fmt.Sprintf("%d/sub/%s", a.sessionSeq, ev.SubagentID)
		status := "done"
		if ev.IsError {
			status = "failed"
		}
		label := ""
		switch ev.SubagentStatus {
		case "cancelled", "partial", "budget_exceeded":
			status = "stopped"
			label = strings.ReplaceAll(ev.SubagentStatus, "_", " ")
		case "failed":
			status = "failed"
		}
		it := a.upsertToolCallLocked(subKey, "agent", "", status, boundedDetail(ev.Text), 0)
		if label != "" {
			it.Title = "[" + label + "] " + it.Title
		}
		it.DurationMs = time.Since(it.CreatedAt).Milliseconds()
		if ev.IsError && !it.Manual {
			it.Collapsed = false
		}
	case "thinking_start":
		if n := len(a.items); n == 0 || a.items[n-1].Kind != ItemThinking || a.items[n-1].Finished {
			a.appendItemLocked(TranscriptItem{
				Kind:      ItemThinking,
				StepID:    ev.MessageID,
				Collapsed: ui.EffectiveThinkingDisplay() == config.ThinkingDisplayCollapsed,
				CreatedAt: time.Now(),
			})
		}
	case "thinking_done":
		found := false
		for i := len(a.items) - 1; i >= 0; i-- {
			it := &a.items[i]
			if it.Kind == ItemThinking && !it.Finished {
				found = true
				it.Finished = true
				it.DurationMs = ev.DurationMs
				if !it.Manual {
					it.Collapsed = ui.EffectiveThinkingDisplay() != config.ThinkingDisplayExpanded
				}
				if ev.Redacted {
					if strings.TrimSpace(it.Text) == "" {
						it.Text = "[Encrypted reasoning (redacted)]"
					}
					if !it.Manual {
						it.Collapsed = true
					}
				}
				a.markItemsDirtyLocked()
				break
			}
		}
		if !found && ev.Redacted {
			a.appendItemLocked(TranscriptItem{
				Kind:       ItemThinking,
				StepID:     ev.MessageID,
				Text:       "[Encrypted reasoning (redacted)]",
				Finished:   true,
				DurationMs: ev.DurationMs,
				Collapsed:  true,
				CreatedAt:  time.Now(),
			})
		}
	case "text_delta":
		streamOnly = true
		if ev.Text != "" {
			a.appendDeltaLocked(ItemAssistant, ev.Text, ev.MessageID)
		}
	case "thinking_delta":
		streamOnly = true
		if ev.Text != "" {
			a.appendDeltaLocked(ItemThinking, ev.Text, ev.MessageID)
			if n := len(a.items); n > 0 && a.items[n-1].Kind == ItemThinking && !a.items[n-1].Manual {
				nextCollapsed := ui.EffectiveThinkingDisplay() == config.ThinkingDisplayCollapsed
				if a.items[n-1].Collapsed != nextCollapsed {
					a.items[n-1].Collapsed = nextCollapsed
					a.markItemsDirtyLocked()
				}
			}
		}
	case "plan_update":
		a.plan = append([]acp.PlanEntry(nil), ev.Plan...)
	case "goal_update":
		if ev.Goal != nil {
			a.goalState = contract.CloneGoalState(ev.Goal)
		}
	case "loop_update":
		if ev.Loop != nil {
			a.loopState = contract.CloneLoopState(ev.Loop)
		}
	case "tool_start":
		title := ev.Title
		if ev.TurnID != "" || len(ev.RawInput) > 0 {
			title = NormalizeToolTitle(ev.ToolName, ev.Title, ev.RawInput, a.root, false)
		} else if title == "" {
			title = ev.ToolName
		}
		it := a.upsertToolCallLocked(toolKey, ev.ToolName, title, "running", "", 0)
		it.StepID = ev.MessageID
	case "tool_update":
		streamOnly = true
		title := NormalizeToolTitle(ev.ToolName, ev.Title, ev.RawInput, a.root, false)
		it := a.upsertToolCallLocked(toolKey, ev.ToolName, title, "running", boundedDetail(ev.TermTail), ev.DurationMs)
		if ui.EffectiveShowToolArgs() && len(ev.RawInput) > 0 {
			it.Args = boundedDetail(string(ev.RawInput))
		}
		if ev.TermTail != "" && !it.Manual {
			it.Collapsed = false
		}
	case "tool_done":
		st := "done"
		if ev.IsError || ev.Status == "failed" {
			st = "failed"
		}
		isErr := st == "failed"
		if ev.TurnID != "" || len(ev.RawInput) > 0 || len(ev.Diffs) > 0 || ev.TermTail != "" {
			title := NormalizeToolTitle(ev.ToolName, ev.Title, ev.RawInput, a.root, isErr)
			summary, cleanDetail := SummarizeToolResult(ev.ToolName, ev.Text, ev.TermTail, ev.Diffs, isErr)
			detail := boundedDetail(cleanDetail)
			isDiff := false
			diffLines := 0
			if len(ev.Diffs) > 0 && !isErr {
				if !strings.Contains(title, "(+") && !strings.Contains(title, "  +") {
					totalAdd, totalRem := 0, 0
					for _, d := range ev.Diffs {
						totalAdd += d.Added
						totalRem += d.Removed
					}
					title += fmt.Sprintf("  +%d −%d", totalAdd, totalRem)
				}
				if preview, nLines := formatToolDiffPreview(a.root, ev.Diffs, 80); preview != "" {
					detail = boundedDetail(preview)
					isDiff = true
					diffLines = nLines
				}
			}
			it := a.upsertToolCallLocked(toolKey, ev.ToolName, title, st, detail, ev.DurationMs)
			it.Summary = summary
			it.IsDiff = isDiff
			it.Finished = true
			if ui.EffectiveShowToolArgs() && len(ev.RawInput) > 0 {
				it.Args = boundedDetail(string(ev.RawInput))
			}
			if !it.Manual {
				it.Collapsed = !isErr && !(diffLines > 0 && diffLines <= 14)
			}
		} else {
			detail := ev.Detail
			if detail == "" {
				detail = ev.Text
			}
			detail = boundedDetail(detail)
			it := a.upsertToolCallLocked(toolKey, ev.ToolName, ev.Title, st, detail, ev.DurationMs)
			it.Finished = true
			it.Summary = ev.Title
			if !it.Manual {
				it.Collapsed = !isErr
			}
		}
	case "usage":
		if ev.AbsoluteUsage {
			a.inputTokens = ev.InputTokens
			a.outputTokens = ev.OutputTokens
			a.cacheReadTokens = ev.CacheReadTokens
			a.cacheWriteTokens = ev.CacheWriteTokens
			a.costUSD = ev.CostUSD
			a.lastPrompt = ev.LastPromptTokens
			a.promptEstimated = ev.PromptEstimated
			a.lastCacheRead = ev.LastCacheReadTokens
			provCfg, _ := a.cfg.NativeAgent.EffectiveProviderConfig(a.providerID)
			if ev.ContextWindowExplicit || a.knownContextWindowLocked(a.model, provCfg, a.cfg.NativeAgent.ContextWindow) > 0 {
				a.contextWindow = ev.ContextWindow
			} else {
				a.contextWindow = 0
			}
		} else {
			a.inputTokens += ev.InputTokens
			a.outputTokens += ev.OutputTokens
			a.costUSD += ev.CostUSD
		}
	case "mode_changed":
		if ev.Mode != "" {
			a.mode = ev.Mode
		}
	case "mcp_status_changed":
		a.mcpStatuses = append([]agentport.MCPServerStatus(nil), ev.MCPServers...)
	case "system":
		if strings.TrimSpace(ev.Text) != "" {
			a.appendSystemLocked(ev.Text)
		}
	case "compacted":
		if strings.TrimSpace(ev.Text) != "" {
			a.appendSystemLocked(ev.Text)
		}
		if ev.FullCompaction {
			onGroupCompact = a.onGroupCompact
			onFullCompact = a.onFullCompact
		}
	case "error":
		if ev.Text != "" {
			a.lastError = ev.Text
			a.appendItemLocked(TranscriptItem{Kind: ItemError, Text: ev.Text, CreatedAt: time.Now()})
		}
	case "permission_requested":
		if ev.Permission != nil {
			p := ev.Permission
			cp := &PendingPermission{
				ID:         p.ID,
				InstanceID: p.InstanceID,
				AgentName:  p.AgentName,
				ToolName:   p.ToolName,
				Title:      p.Title,
				Detail:     p.Detail,
				FullDetail: p.FullDetail,
				Risk:       p.Risk,
				Options:    append([]acp.PermissionOption(nil), p.Options...),
				CreatedAt:  p.CreatedAt,
			}
			a.permissions = append(a.permissions, cp)
			muxEvType = "agent.permission"
			muxEvDetail = cp.Title
		}
	case "permission_resolved":
		if ev.PermissionResolution != nil {
			res := *ev.PermissionResolution
			for i, p := range a.permissions {
				if p.ID == res.PermissionID {
					a.permissions = append(a.permissions[:i], a.permissions[i+1:]...)
					break
				}
			}
			a.recordResolvedPermLocked(res.PermissionID, res)
			muxEvType = "agent.permission_resolved"
			muxEvDetail = fmt.Sprintf("%s:%s:%s", res.PermissionID, res.Decision, res.ResolvedBy)
			if res.Reason == "timeout" && ev.Text != "" {
				a.appendSystemLocked(ev.Text)
			}
		}
	}
	a.mu.Unlock()

	if syncRunner != nil {
		go a.syncBackendRunnerConfig(syncRunner)
	}
	if onGroupCompact != nil {
		onGroupCompact()
	}
	if onFullCompact != nil {
		onFullCompact()
	}
	if muxErrDetail != "" {
		a.emitMuxEvent("agent.error", muxErrDetail)
	}
	if muxEvType != "" {
		a.emitMuxEvent(muxEvType, muxEvDetail)
	}
	if refreshReview && a.review != nil {
		go func() { _ = a.review.RefreshFromGit(context.Background()) }()
	}
	if streamOnly {
		a.emitStreamNotify()
	} else {
		a.emitNotify()
	}
}

// formatToolDiffPreview renders a compact, bounded unified diff from structured
// tool FileDiffs using review.ComputeDiff so the TUI transcript displays colored
// +/- inline previews.
func formatToolDiffPreview(root string, diffs []agentport.FileDiff, maxLines int) (string, int) {
	if len(diffs) == 0 {
		return "", 0
	}
	if maxLines <= 0 {
		maxLines = 80
	}
	lines := make([]string, 0, min(maxLines, 32))
	truncated := 0
	appendLine := func(s string) bool {
		if len(lines) >= maxLines {
			truncated++
			return false
		}
		lines = append(lines, s)
		return true
	}
	for _, d := range diffs {
		res := review.ComputeDiff(d.OldText, d.NewText, 2)
		if len(res.Hunks) == 0 {
			continue
		}
		label := filepath.ToSlash(d.Path)
		if root != "" {
			if rel, err := filepath.Rel(root, d.Path); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
				label = filepath.ToSlash(rel)
			}
		}
		if len(diffs) > 1 {
			oldHdr := "--- a/" + label
			if !d.OldExists {
				oldHdr = "--- /dev/null"
			}
			appendLine(oldHdr)
			appendLine("+++ b/" + label)
		}
		for _, h := range res.Hunks {
			oldCount := max(0, h.DisplayOldHi-h.DisplayOldLo)
			oldStart := h.DisplayOldLo + 1
			if oldCount == 0 {
				oldStart = 0
			}
			newCount := max(0, h.DisplayNewHi-h.DisplayNewLo)
			newStart := h.DisplayNewLo + 1
			if newCount == 0 {
				newStart = 0
			}
			appendLine(fmt.Sprintf("@@ -%d,%d +%d,%d @@", oldStart, oldCount, newStart, newCount))

			var remBuf, addBuf []string
			flushChanges := func() {
				for _, r := range remBuf {
					appendLine("-" + r)
				}
				for _, a := range addBuf {
					appendLine("+" + a)
				}
				remBuf = remBuf[:0]
				addBuf = addBuf[:0]
			}
			for _, row := range h.Rows {
				if row.Removed || row.Added {
					if row.Removed {
						remBuf = append(remBuf, row.OldLine)
					}
					if row.Added {
						addBuf = append(addBuf, row.NewLine)
					}
					continue
				}
				flushChanges()
				appendLine(" " + row.NewLine)
			}
			flushChanges()
		}
	}
	if len(lines) == 0 {
		return "", 0
	}
	if truncated > 0 {
		lines = append(lines, fmt.Sprintf("... (+%d more diff lines)", truncated))
	}
	return strings.Join(lines, "\n"), len(lines)
}
