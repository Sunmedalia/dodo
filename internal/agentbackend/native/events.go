package native

import (
	"fmt"

	"dodo/internal/acp"
	"dodo/internal/agent/harness"
	agentrt "dodo/internal/agent/runtime"
	"dodo/internal/core"
)

func translateRuntimeEvent(rev agentrt.RuntimeEvent) []core.AgentBackendEvent {
	switch rev.Kind {
	case agentrt.EventTurnStarted:
		return []core.AgentBackendEvent{{
			Kind:   "runtime_turn_start",
			TurnID: rev.TurnID,
			Text:   rev.Text,
		}}
	case agentrt.EventTurnFinished:
		if rev.TurnResult != nil {
			tr := rev.TurnResult
			return []core.AgentBackendEvent{{
				Kind:       "runtime_turn_done",
				TurnID:     rev.TurnID,
				Status:     string(tr.Status),
				StopReason: tr.StopReason,
				Text:       tr.Error,
				IsError:    tr.Status == agentrt.TurnFailed,
			}}
		}
	case agentrt.EventGoalUpdated:
		if rev.GoalState != nil {
			return []core.AgentBackendEvent{{Kind: "goal_update", Goal: rev.GoalState}}
		}
	case agentrt.EventLoopUpdated:
		if rev.LoopState != nil {
			return []core.AgentBackendEvent{{Kind: "loop_update", Loop: rev.LoopState}}
		}
	case agentrt.EventPermissionRequested:
		if rev.Permission != nil {
			p := rev.Permission
			return []core.AgentBackendEvent{{
				Kind: "permission_requested",
				Permission: &core.PendingPermission{
					ID:         p.ID,
					InstanceID: p.InstanceID,
					AgentName:  "dodo",
					ToolName:   p.ToolName,
					Title:      p.Title,
					Detail:     p.Detail,
					FullDetail: p.FullDetail,
					Risk:       p.Risk,
					Options:    append([]acp.PermissionOption(nil), p.Options...),
					CreatedAt:  p.CreatedAt,
				},
			}}
		}
	case agentrt.EventPermissionResolved:
		if rev.Resolution != nil {
			r := rev.Resolution
			note := ""
			if r.Reason == "timeout" {
				note = fmt.Sprintf("Permission timed out: %s", r.PermissionID)
			}
			return []core.AgentBackendEvent{{
				Kind: "permission_resolved",
				Text: note,
				PermissionResolution: &core.PermissionResolveResult{
					PermissionID:    r.PermissionID,
					InstanceID:      r.InstanceID,
					Decision:        string(r.Decision),
					ResolvedBy:      r.ResolvedBy,
					Applied:         r.Applied,
					AlreadyResolved: r.AlreadyResolved,
					Reason:          r.Reason,
				},
			}}
		}
	case agentrt.EventHarness:
		if rev.HarnessEvent != nil {
			if ev, ok := translateHarnessEvent(*rev.HarnessEvent); ok {
				return []core.AgentBackendEvent{ev}
			}
		}
	}
	return nil
}

func translateHarnessEvent(ev harness.Event) (core.AgentBackendEvent, bool) {
	out := core.AgentBackendEvent{
		TurnID:                ev.TurnID,
		MessageID:             ev.MessageID,
		Text:                  ev.Text,
		ToolCallID:            ev.ToolCallID,
		ToolName:              ev.ToolName,
		Title:                 ev.Title,
		TermTail:              ev.TermTail,
		RawInput:              ev.RawInput,
		Diffs:                 ev.Diffs,
		Status:                ev.Status,
		StopReason:            ev.StopReason,
		SystemKind:            ev.SystemKind,
		Effort:                ev.Effort,
		Mode:                  ev.Mode,
		SubagentID:            ev.SubagentID,
		SubagentRole:          ev.SubagentRole,
		DurationMs:            ev.DurationMs,
		Redacted:              ev.Redacted,
		IsError:               ev.IsError,
		FullCompaction:        ev.FullCompaction,
		OutputTokensPerSecond: ev.OutputTokensPerSecond,
		Plan:                  ev.Plan,
		Goal:                  ev.Goal,
		Loop:                  ev.Loop,
		MCPServers:            ev.MCPServers,
	}
	if ev.Subagent != nil {
		out.SubagentStatus = ev.Subagent.Status
	}
	switch ev.Kind {
	case harness.EventTurnStart:
		out.Kind = "turn_start"
	case harness.EventUserMessageInjected:
		out.Kind = "user_message_injected"
	case harness.EventVerification:
		out.Kind = "verification"
	case harness.EventTurnDone:
		out.Kind = "turn_done"
	case harness.EventStepReset:
		out.Kind = "step_reset"
	case harness.EventEffortChanged:
		out.Kind = "effort_changed"
	case harness.EventSubagentStart:
		out.Kind = "subagent_start"
	case harness.EventSubagentDone:
		out.Kind = "subagent_done"
	case harness.EventThinkingStart:
		out.Kind = "thinking_start"
	case harness.EventThinkingDone:
		out.Kind = "thinking_done"
	case harness.EventTextDelta:
		out.Kind = "text_delta"
	case harness.EventThinkingDelta:
		out.Kind = "thinking_delta"
	case harness.EventPlanUpdate:
		out.Kind = "plan_update"
	case harness.EventGoalUpdate:
		out.Kind = "goal_update"
	case harness.EventLoopUpdate:
		out.Kind = "loop_update"
	case harness.EventToolStart:
		out.Kind = "tool_start"
	case harness.EventToolUpdate:
		out.Kind = "tool_update"
	case harness.EventToolDone:
		out.Kind = "tool_done"
	case harness.EventUsageUpdate:
		out.Kind = "usage"
		if ev.TotalUsage != nil {
			out.AbsoluteUsage = true
			out.InputTokens = ev.TotalUsage.TotalPromptTokens()
			out.OutputTokens = ev.TotalUsage.OutputTokens
			out.CacheReadTokens = ev.TotalUsage.CacheReadTokens
			out.CacheWriteTokens = ev.TotalUsage.CacheWriteTokens
			out.CostUSD = ev.TotalUsage.EstimatedCostUSD()
		}
		out.LastPromptTokens = ev.LastPromptTokens
		out.LastCacheReadTokens = ev.LastCacheReadTokens
		out.ContextWindow = ev.ContextWindow
		out.ContextWindowExplicit = ev.ContextWindowExplicit
		out.PromptEstimated = ev.PromptEstimated
	case harness.EventModeChanged:
		out.Kind = "mode_changed"
	case harness.EventMCPStatusChanged:
		out.Kind = "mcp_status_changed"
	case harness.EventSystemNotice:
		out.Kind = "system"
	case harness.EventCompacted:
		out.Kind = "compacted"
	default:
		return core.AgentBackendEvent{}, false
	}
	return out, true
}
