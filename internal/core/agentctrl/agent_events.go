package agentctrl

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/contract"
	"dodo/internal/agentport"
)

// HandleBackendEvent processes a normalized AgentBackendEvent into transcript,
// permission, token, and lifecycle state.
func (a *AgentController) HandleBackendEvent(ev AgentBackendEvent) {
	var onGroupCompact, onFullCompact func()
	var muxEvType, muxEvDetail string
	var muxErrDetail string
	var syncRunner *customBackendRunner
	refreshReview := false
	streamOnly := false

	a.mu.Lock()
	ui := a.sessionConfig.cfg.NativeAgent.UI
	toolKey := ev.ToolCallID
	if ev.TurnID != "" && ev.ToolCallID != "" {
		toolKey = fmt.Sprintf("%d/%s/%s", a.sessionSeq, ev.TurnID, ev.ToolCallID)
	}
	a.turnTracker.applyOutputRateLocked(ev)

	switch ev.Kind {
	case "runtime_turn_start":
		// Runtime-driven turns (e.g. /loop iterations) start directly in
		// runtime.Session without going through AgentController.SendTurn.
		if !a.turnTracker.turnActive {
			a.turnTracker.turnActive = true
			a.turnTracker.runtimeDrivenTurn = true
			a.turnTracker.turnStartedAt = time.Now()
			a.turnTracker.plan = nil
			a.turnTracker.verification = ""
			a.turnTracker.state = "thinking"
			a.turnTracker.lastError = ""
			if p := strings.TrimSpace(ev.Text); p != "" {
				a.transcriptStore.appendItemLocked(TranscriptItem{
					Kind:      ItemUser,
					Text:      p,
					CreatedAt: time.Now(),
				})
			}
			muxEvType = "agent.turn_start"
		}
	case "runtime_turn_done":
		if a.turnTracker.runtimeDrivenTurn {
			if cr, ok := a.runner.(*customBackendRunner); ok && cr != nil && cr.sess != nil {
				if qs, hasQ := cr.sess.(QueueableSession); hasQ {
					steer, follow := qs.ClearQueues()
					a.turnTracker.drainClearedQueuesLocked(steer, follow)
				}
				if a.sessionConfig.needsRunnerConfigSyncLocked() {
					syncRunner = cr
				}
			}
			a.transcriptStore.finishOpenThinkingLocked(ui)
			a.transcriptStore.finishOpenAssistantLocked(0)
			a.turnTracker.turnActive = false
			a.turnTracker.runtimeDrivenTurn = false
			a.turnTracker.signalTurnDoneLocked()
			switch ev.Status {
			case "cancelled":
				a.turnTracker.state = "cancelled"
			case "failed":
				a.turnTracker.state = "error"
				if ev.Text != "" {
					a.turnTracker.lastError = ev.Text
					a.transcriptStore.appendErrorLocked(ev.Text)
					muxErrDetail = ev.Text
				}
			default:
				if a.turnTracker.state == "thinking" || a.turnTracker.state == "verifying" {
					a.turnTracker.state = "completed"
					a.turnTracker.completedAt = time.Now()
				}
			}
			muxEvType = "agent.turn_end"
			refreshReview = true
		}
	case "turn_start":
		a.turnTracker.outputRate, a.turnTracker.speedEstimated = 0, false
		a.turnTracker.turnStartedAt = time.Now()
	case "user_message_injected":
		a.turnTracker.handleUserInjectedLocked(ev.SystemKind)
		a.transcriptStore.appendItemLocked(TranscriptItem{Kind: ItemUser, Text: ev.Text, CreatedAt: time.Now()})
	case "verification":
		a.turnTracker.verification = ev.Status
		if ev.Status == "running" {
			a.turnTracker.state = "verifying"
		} else {
			kind := ItemSystem
			if ev.Status == "failed" {
				kind = ItemError
			}
			a.transcriptStore.appendItemLocked(TranscriptItem{Kind: kind, Text: ev.Text, CreatedAt: time.Now()})
		}
	case "turn_done":
		if note := a.turnTracker.handleTurnDoneStatusLocked(ev.StopReason); note != "" {
			a.transcriptStore.appendSystemLocked(note)
		}
		a.transcriptStore.finalizeTurnItemsLocked(ui)
	case "step_reset":
		a.transcriptStore.resetStepLocked(ev.MessageID)
	case "effort_changed":
		a.sessionConfig.reasoningEffort = ev.Effort
	case "subagent_start":
		a.transcriptStore.handleSubagentStartLocked(a.sessionSeq, ev)
	case "subagent_done":
		a.transcriptStore.handleSubagentDoneLocked(a.sessionSeq, ev)
	case "thinking_start":
		a.transcriptStore.startThinkingLocked(ev.MessageID, ui)
	case "thinking_done":
		a.transcriptStore.finishThinkingEventLocked(ev.MessageID, ev.DurationMs, ev.Redacted, ui)
	case "text_delta":
		streamOnly = true
		if ev.Text != "" {
			a.transcriptStore.appendDeltaLocked(ItemAssistant, ev.Text, ev.MessageID)
		}
	case "thinking_delta":
		streamOnly = true
		a.transcriptStore.appendThinkingDeltaLocked(ev.Text, ev.MessageID, ui)
	case "plan_update":
		a.turnTracker.plan = append([]acp.PlanEntry(nil), ev.Plan...)
	case "goal_update":
		if ev.Goal != nil {
			a.turnTracker.goalState = contract.CloneGoalState(ev.Goal)
		}
	case "loop_update":
		if ev.Loop != nil {
			a.turnTracker.loopState = contract.CloneLoopState(ev.Loop)
		}
	case "tool_start":
		a.transcriptStore.handleToolStartLocked(toolKey, a.root, ev)
	case "tool_update":
		streamOnly = true
		a.transcriptStore.handleToolUpdateLocked(toolKey, a.root, ui, ev)
	case "tool_done":
		a.transcriptStore.handleToolDoneLocked(toolKey, a.root, ui, ev)
	case "usage":
		knownWin := 0
		if ev.AbsoluteUsage {
			knownWin = a.sessionConfig.resolveKnownWindowForActiveModelLocked()
		}
		a.turnTracker.applyUsageEventLocked(ev, knownWin)
	case "mode_changed":
		if ev.Mode != "" {
			a.sessionConfig.mode = ev.Mode
		}
	case "mcp_status_changed":
		a.sessionConfig.mcpStatuses = append([]agentport.MCPServerStatus(nil), ev.MCPServers...)
	case "system":
		if strings.TrimSpace(ev.Text) != "" {
			a.transcriptStore.appendSystemLocked(ev.Text)
		}
	case "compacted":
		if strings.TrimSpace(ev.Text) != "" {
			a.transcriptStore.appendSystemLocked(ev.Text)
		}
		if ev.FullCompaction {
			onGroupCompact, onFullCompact = a.sessionConfig.compactCallbacksLocked()
		}
	case "error":
		if ev.Text != "" {
			a.turnTracker.lastError = ev.Text
			a.transcriptStore.appendErrorLocked(ev.Text)
		}
	case "permission_requested":
		if ev.Permission != nil {
			muxEvType = "agent.permission"
			muxEvDetail = a.permissionBroker.enqueueRemoteEventLocked(ev.Permission)
		}
	case "permission_resolved":
		if ev.PermissionResolution != nil {
			res := *ev.PermissionResolution
			muxEvType = "agent.permission_resolved"
			muxEvDetail = a.permissionBroker.resolveRemoteEventLocked(res)
			if res.Reason == "timeout" && ev.Text != "" {
				a.transcriptStore.appendSystemLocked(ev.Text)
			}
		}
	}
	a.mu.Unlock()

	if syncRunner != nil {
		go a.sessionConfig.syncBackendRunnerConfig(syncRunner)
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
