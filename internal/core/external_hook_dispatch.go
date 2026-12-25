package core

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dodo/internal/agent/hooks"
	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core/events"
	"dodo/internal/core/muxrpc"
	"dodo/internal/inbox"
	"dodo/internal/terminal"
)

func isReadOnlyHookTool(tool string) bool {
	switch strings.ToLower(strings.TrimSpace(tool)) {
	case "read", "read_file", "view_file", "glob", "list_dir", "find_by_name", "grep", "search", "grep_search", "outline":
		return true
	default:
		return false
	}
}

// ProcessExternalHook evaluates and dispatches an external CLI agent lifecycle
// hook event without daemon wire DTOs.
func (mx *muxService) ProcessExternalHook(ctx context.Context, req muxrpc.HookRequest) (muxrpc.HookResult, error) {
	m := mx.m
	if strings.TrimSpace(req.Event) == "" {
		return muxrpc.HookResult{}, appport.NewError(appport.CodeInvalidArgument, "hook event is required")
	}
	agentName := strings.TrimSpace(req.Agent)
	if agentName == "" {
		agentName = "external"
	}
	cls := ClassifyExternalHookEvent(req.Event, req.Tool, req.Message, req.Payload)
	if req.FilePath != "" && cls.DodoEvent != "PreToolUse" && !isReadOnlyHookTool(req.Tool) {
		cls.RefreshDiff = true
	}

	m.mu.Lock()
	ws, p := mx.resolveHookTargetLocked(req, agentName, cls)
	if ws == nil || p == nil {
		m.mu.Unlock()
		// Older clients expect a successful no-op for untargeted hooks.
		if req.Target == "" && !req.RequireAgentMatch && !req.TargetFromEnv && isSharedDaemonHookAgent(agentName) {
			return muxrpc.HookResult{OK: true}, nil
		}
		return muxrpc.HookResult{}, appport.NewError(appport.CodeNotFound, "no matching workspace or pane for hook")
	}
	wsID := ws.ID
	wsTitle := ws.DisplayTitle()
	wsRoot := ws.Root
	tabID := 0
	if p.tab != nil {
		tabID = p.tab.ID
	}
	paneID := p.ID
	paneRef := PaneRef(wsID, tabID, paneID)
	paneUID := p.UID
	m.Inbox().NoteOwnedPanes(paneUID, paneRef)
	instance := inbox.NormalizeRecipient(p.CustomTitle)
	inboxFrom := agentName
	if inbox.ValidIdentity(instance) {
		inboxFrom = instance
	}
	review := ws.Review
	cfg := m.cfg

	// Only attach external-agent telemetry to a live terminal pane that either was
	// explicitly/env targeted or is actually running this agent. This prevents
	// untargeted hooks (including from older dodo binaries on PATH) from marking a
	// native PaneAgent, idle shell, or different agent pane as "active".
	now := time.Now()
	updatePaneTelemetry := false
	if p.Kind == PaneTerminal {
		// The resolver already validated strict CWD matches, including
		// transitions from a completed session after a fresh submit.
		if strings.TrimSpace(req.Target) != "" || req.RequireAgentMatch || req.TargetFromEnv || isSharedDaemonHookAgent(agentName) {
			updatePaneTelemetry = true
		} else if !paneIncompatibleWithHookAgent(p, agentName) {
			sameSess, noConf, sameAg, _, _ := paneMatchesHookAgent(p, agentName, strings.TrimSpace(req.SessionID), cls, now)
			updatePaneTelemetry = sameSess || (sameAg && noConf)
		}
	}

	toolFailureStreak := 0
	if updatePaneTelemetry {
		if cls.IsToolFailure {
			p.toolFailureStreak++
			toolFailureStreak = p.toolFailureStreak
		} else if cls.DodoEvent == "PostToolUse" || cls.DodoEvent == "PostEdit" ||
			cls.State == "completed" || cls.State == "idle" || cls.State == "clear" || cls.State == "error" ||
			cls.InjectContext {
			// Reset the consecutive tool-failure streak only on a successful tool
			// completion, turn/session boundary, or fatal error — never on PreToolUse
			// or intermediate model hooks that fire between consecutive tool retries.
			p.toolFailureStreak = 0
		}

		if cls.State == "clear" {
			p.SetExternalAgent(nil)
		} else {
			msg := strings.TrimSpace(req.Message)
			if cls.IsToolFailure && strings.TrimSpace(req.Tool) != "" {
				if msg != "" {
					msg = strings.TrimSpace(req.Tool) + " failed: " + msg
				} else {
					msg = strings.TrimSpace(req.Tool) + " failed"
				}
			} else if msg == "" && strings.TrimSpace(req.Tool) != "" {
				msg = strings.TrimSpace(req.Tool)
				if req.FilePath != "" {
					msg += " " + filepath.Base(req.FilePath)
				}
			}
			if len(msg) > 120 {
				msg = strings.ToValidUTF8(msg[:120], "") + "…"
			}
			sessionID := strings.TrimSpace(req.SessionID)
			model := hookField(req.Payload, "model", "model_id", "modelId", "model_name", "modelName")
			effort := hookField(req.Payload, "reasoning_effort", "reasoningEffort", "thinking_level", "thinkingLevel", "effort")
			if prev := p.ExternalAgentStatus(); prev != nil && sameNormalizedHookAgent(prev.Agent, agentName) {
				if sessionID == "" {
					sessionID = prev.SessionID
				}
				if sessionID == "" || prev.SessionID == "" || prev.SessionID == sessionID {
					if model == "" {
						model = prev.Model
					}
					if effort == "" {
						effort = prev.ReasoningEffort
					}
				}
			}
			p.SetExternalAgent(&ExternalAgentStatus{
				Agent:           agentName,
				State:           cls.State,
				Tool:            strings.TrimSpace(req.Tool),
				Message:         msg,
				SessionID:       sessionID,
				Model:           model,
				ReasoningEffort: effort,
				UpdatedAt:       now,
			})
		}
		if cls.State == "completed" || cls.State == "idle" || cls.State == "clear" || cls.State == "error" {
			if t := p.ActiveTerminal(); t != nil && t.Session != nil {
				prog := t.Session.ProgressState()
				if prog.State == terminal.ProgressIndeterminate || prog.State == terminal.ProgressNormal {
					t.Session.ClearProgress()
				}
				t.Session.ResetAutonomousOutput()
			}
		}
	}
	m.mu.Unlock()

	// Publish granular hook event and canonical agent lifecycle events so
	// `dodo mux events` and `dodo mux wait` react immediately. Use the pane's
	// resolved instance name (e.g. "pi-1") when set so multi-instance streams
	// are unambiguous without cross-referencing paneRef.
	if updatePaneTelemetry {
		m.publishEvent(events.Event{
			Type:        "external_agent.hook",
			WorkspaceID: wsID,
			TabID:       tabID,
			PaneID:      paneID,
			Detail:      inboxFrom + ":" + req.Event,
			Text:        strings.TrimSpace(req.Message),
		})
		switch cls.State {
		case "running":
			if !cls.IsToolFailure {
				m.publishEvent(events.Event{
					Type:        "agent.turn_start",
					WorkspaceID: wsID,
					TabID:       tabID,
					PaneID:      paneID,
					Detail:      inboxFrom,
				})
			}
		case "permission":
			detail := strings.TrimSpace(req.Message)
			if detail == "" {
				detail = inboxFrom + " waiting for approval"
			}
			m.publishEvent(events.Event{
				Type:        "agent.permission",
				WorkspaceID: wsID,
				TabID:       tabID,
				PaneID:      paneID,
				Detail:      detail,
			})
		case "completed":
			m.publishEvent(events.Event{
				Type:        "agent.turn_end",
				WorkspaceID: wsID,
				TabID:       tabID,
				PaneID:      paneID,
				Detail:      inboxFrom,
			})
		case "idle":
			m.publishEvent(events.Event{
				Type:        "agent.ready",
				WorkspaceID: wsID,
				TabID:       tabID,
				PaneID:      paneID,
				Detail:      inboxFrom,
			})
		case "clear":
			m.publishEvent(events.Event{
				Type:        "agent.session_end",
				WorkspaceID: wsID,
				TabID:       tabID,
				PaneID:      paneID,
				Detail:      inboxFrom,
			})
		case "error":
			m.publishEvent(events.Event{
				Type:        "agent.error",
				WorkspaceID: wsID,
				TabID:       tabID,
				PaneID:      paneID,
				Detail:      strings.TrimSpace(req.Message),
			})
		}
	}

	if cls.RefreshDiff && review != nil {
		go func() {
			_ = review.RefreshFromGit(context.Background())
			m.emitChange()
		}()
	}

	resp := muxrpc.HookResult{
		OK:          true,
		WorkspaceID: wsID,
		PaneID:      paneID,
		Agent:       agentName,
		State:       cls.State,
	}

	// Deliver high-signal hook events (or explicit --inbox requests) into the shared inbox.
	// Single per-tool failures (PostToolUseFailure) stay out of the inbox to avoid noise,
	// escalating only when consecutive failures repeat on the same pane.
	const repeatedToolFailureThreshold = 3
	deliverInbox := updatePaneTelemetry && cls.PostInbox
	aggregatedToolFailure := false
	if updatePaneTelemetry && cls.IsToolFailure && toolFailureStreak >= repeatedToolFailureThreshold && toolFailureStreak%repeatedToolFailureThreshold == 0 {
		deliverInbox = true
		aggregatedToolFailure = true
	}
	if req.DeliverInbox != nil {
		deliverInbox = *req.DeliverInbox
	}
	if deliverInbox && m.inbox != nil {
		kind := cls.InboxKind
		if kind == "" {
			kind = "hook"
		}
		title := buildHookInboxTitle(inboxFrom, kind, req.Event, req.Tool, req.Message, req.FilePath)
		if aggregatedToolFailure {
			latest := strings.TrimSpace(req.Tool)
			if latest == "" {
				latest = strings.TrimSpace(req.Message)
			}
			if latest != "" {
				title = fmt.Sprintf("Repeated tool failures (%dx, latest: %s)", toolFailureStreak, latest)
			} else {
				title = fmt.Sprintf("Repeated tool failures (%dx)", toolFailureStreak)
			}
		}
		saved := m.PostInbox(inbox.Message{
			WorkspaceID: wsID,
			Workspace:   wsTitle,
			PaneID:      paneID,
			From:        inboxFrom,
			// Lifecycle notices (permission/done/error) carry raw tool input such
			// as command lines; address them to the operator instead of
			// broadcasting them into every agent's mailbox.
			To:       "human",
			Kind:     kind,
			Event:    req.Event,
			Title:    title,
			Body:     strings.TrimSpace(req.Message),
			FilePath: req.FilePath,
		})
		resp.InboxID = saved.ID
	}

	// Optionally evaluate dodo's configured hooks for this agent (with recursion guard).
	if cls.DodoEvent != "" && !req.FromHook && os.Getenv("DODO_HOOK_ACTIVE") != "1" {
		piCheck := agentName == "pi" && cls.DodoEvent == "PreToolUse" && req.PiPolicy != nil
		if piCheck {
			resp.PiPolicyChecked = true
			resp.Decision = "allow"
		}
		if cfgHooks := hooksForExternalAgent(cfg, agentName); len(cfgHooks) > 0 {
			runner := hooks.NewHookRunner(wsRoot, false, false, cfgHooks)
			payload := map[string]any{
				"agent":     agentName,
				"rawEvent":  req.Event,
				"tool":      req.Tool,
				"message":   req.Message,
				"filePath":  req.FilePath,
				"sessionId": req.SessionID,
				"cwd":       req.CWD,
				"paneId":    paneID,
			}
			if len(req.Payload) > 0 {
				payload["raw"] = req.Payload
			}
			toolName := normalizeExternalHookTool(req.Tool)
			if piCheck && runner.HasMatch(cls.DodoEvent, toolName) {
				// Reconstruct the legacy policy view only after telemetry and inbox delivery.
				public, _ := req.Payload["tool_input"].(map[string]any)
				input := make(map[string]any)
				maps.Copy(input, public)
				maps.Copy(input, req.PiPolicy.Fields)
				command, _ := input["command"].(string)
				if req.PiPolicy.Incomplete || (toolName == "Command" && strings.TrimSpace(command) == "") {
					resp.Decision = "deny"
					resp.Reason = "Pi policy requires tool fields withheld by privacy settings. Review DODO_PI_POLICY_FIELDS."
					m.emitChange()
					return resp, nil
				}
				raw := make(map[string]any)
				maps.Copy(raw, req.Payload)
				raw["tool_input"] = input
				payload["raw"] = raw
				for _, key := range []string{"command", "description", "file_path", "path", "pattern"} {
					if value, ok := input[key].(string); ok && strings.TrimSpace(value) != "" {
						payload["message"] = strings.TrimSpace(value)
						break
					}
				}
			}
			var feedbacks []string
			// External agents like Claude Code emit PostToolUse for Edit/Write rather than a
			// separate PostEdit event; trigger PostEdit hooks ONLY when an edit tool actually ran.
			if cls.DodoEvent == "PostToolUse" && cls.IsEdit {
				peDec := runner.RunEvent(ctx, "PostEdit", toolName, payload)
				if fb := strings.TrimSpace(peDec.Feedback); fb != "" {
					feedbacks = append(feedbacks, fb)
				}
			}
			dec := runner.RunEvent(ctx, cls.DodoEvent, toolName, payload)
			resp.Decision = dec.Decision
			resp.Reason = dec.Reason
			if fb := strings.TrimSpace(dec.Feedback); fb != "" {
				feedbacks = append(feedbacks, fb)
			}
			resp.Feedback = strings.Join(feedbacks, "\n")
		}
	}

	// On turn-start hooks (UserPromptSubmit / BeforeAgent), deliver only unread
	// messages explicitly addressed to this harness (to == @<agent>) when the
	// client accepts context injection (explicitly via AcceptContext, or by
	// default only for claude/gemini) and no hook decision overrides output.
	acceptCtx := supportsHookContextInjection(agentName)
	if req.AcceptContext != nil {
		acceptCtx = *req.AcceptContext
	}
	if updatePaneTelemetry && cls.InjectContext && acceptCtx && resp.Decision == "" && agentName != "" && agentName != "external" {
		if gctx := m.Groups().takePendingGroupContext(paneUID, req); gctx != "" {
			if strings.TrimSpace(resp.AdditionalContext) != "" {
				resp.AdditionalContext = gctx + "\n\n" + resp.AdditionalContext
			} else {
				resp.AdditionalContext = gctx
			}
		}
	}
	if cls.InjectContext && acceptCtx && resp.Decision == "" && m.inbox != nil && agentName != "" && agentName != "external" {
		reader := agentName
		aliases := []string{agentName}
		if inbox.ValidIdentity(instance) && strings.HasPrefix(instance, agentName+"-") {
			reader = instance
			aliases = append(aliases, instance)
		}
		if paneRef != "" {
			aliases = append(aliases, paneRef)
		}
		if paneUID != "" {
			aliases = append(aliases, paneUID)
		}
		paneAddr := paneUID
		if paneAddr == "" {
			paneAddr = paneRef
		}
		candidates := m.inbox.List(inbox.Filter{
			WorkspaceID: wsID,
			DirectToAny: aliases,
			UnreadFor:   reader,
		})
		cooldown := m.injectCooldown
		if cooldown <= 0 {
			cooldown = inbox.DefaultInjectCooldown
		}
		nowInject := time.Now()
		// injectReaderFor is the key read/inject state is tracked under:
		// unnamed pane mail lives under the pane address, the rest under reader.
		injectReaderFor := func(msg inbox.Message) string {
			if paneAddr != "" && inbox.IsPaneAddress(msg.To) && msg.RecipientName == "" {
				return paneAddr
			}
			return reader
		}
		directUnread := make([]inbox.Message, 0, min(len(candidates), 5))
		for _, msg := range candidates {
			effectiveReader := injectReaderFor(msg)
			if msg.IsReadBy(effectiveReader) || msg.IsRepliedBy(effectiveReader) || msg.IsRecentlyInjectedFor(effectiveReader, nowInject, cooldown) {
				continue
			}
			if msg.InjectionsFor(effectiveReader) >= inbox.DefaultMaxInjections {
				// Re-delivery budget exhausted: stop re-injecting an unacked
				// message forever; it stays visible via `dodo inbox unread`.
				continue
			}
			directUnread = append(directUnread, msg)
		}
		if len(directUnread) > 5 {
			directUnread = directUnread[len(directUnread)-5:]
		}
		if len(directUnread) > 0 {
			counts := make(map[uint64]int, len(directUnread))
			for _, msg := range directUnread {
				counts[msg.ID] = msg.InjectionsFor(injectReaderFor(msg))
			}
			if strings.TrimSpace(resp.AdditionalContext) != "" {
				resp.AdditionalContext = strings.TrimSpace(resp.AdditionalContext) + "\n\n" + inbox.FormatDirectContextCounts(reader, directUnread, counts)
			} else {
				resp.AdditionalContext = inbox.FormatDirectContextCounts(reader, directUnread, counts)
			}
			var readerIDs, paneIDs []uint64
			for _, msg := range directUnread {
				if paneAddr != "" && inbox.IsPaneAddress(msg.To) && msg.RecipientName == "" {
					paneIDs = append(paneIDs, msg.ID)
				} else {
					readerIDs = append(readerIDs, msg.ID)
				}
			}
			var injectedIDs []uint64
			if len(readerIDs) > 0 {
				_, _ = m.inbox.SetRead(inbox.ReadChange{Reader: reader, Aliases: aliases, IDs: readerIDs, Injected: true, WorkspaceID: wsID, Changed: &injectedIDs})
			}
			if len(paneIDs) > 0 {
				_, _ = m.inbox.SetRead(inbox.ReadChange{Reader: paneAddr, Aliases: aliases, IDs: paneIDs, Injected: true, WorkspaceID: wsID, Changed: &injectedIDs})
			}
			recorded := make(map[uint64]bool, len(injectedIDs))
			for _, id := range injectedIDs {
				recorded[id] = true
			}
			for _, msg := range directUnread {
				if !recorded[msg.ID] {
					continue // injection state not persisted: do not report delivery
				}
				who := injectReaderFor(msg)
				m.publishEvent(events.Event{
					Type:      "inbox.delivered",
					InboxFrom: msg.From, InboxTo: msg.To, InboxKind: msg.Kind, InboxRecipient: who, InboxRef: msg.RecipientRef, InboxID: msg.DisplayID(),
					WorkspaceID: wsID,
					PaneID:      paneID,
					PaneRef:     paneRef,
					Detail:      fmt.Sprintf("%s delivery %d/%d", who, counts[msg.ID]+1, inbox.DefaultMaxInjections),
					Text:        msg.Summary(),
				})
			}
		}
	}

	if updatePaneTelemetry && paneUID != "" {
		evNorm := strings.ReplaceAll(strings.ToLower(strings.TrimSpace(req.Event)), "-", "_")
		if cls.State == "clear" ||
			evNorm == "sessionstart" || evNorm == "session_start" ||
			evNorm == "precompact" || evNorm == "pre_compact" ||
			evNorm == "postcompact" || evNorm == "post_compact" ||
			evNorm == "compact" {
			m.Groups().clearGroupPaneSessionDigest(paneUID)
		}
	}
	if updatePaneTelemetry && cls.State == "completed" && paneUID != "" {
		m.Groups().notifyGroupHookStop(paneUID, req.Message, req.Payload)
	}

	m.emitChange()
	return resp, nil
}

func supportsHookContextInjection(agentName string) bool {
	switch strings.ToLower(strings.TrimSpace(agentName)) {
	case "claude", "gemini", "codex", "agy":
		return true
	default:
		return false
	}
}

func hooksForExternalAgent(cfg config.Config, agentName string) []config.AgentHookConfig {
	low := strings.ToLower(strings.TrimSpace(agentName))
	agCfg, ok := cfg.Agents[low]
	if !ok {
		return nil
	}
	var out []config.AgentHookConfig
	if agCfg.InheritHooks && len(cfg.NativeAgent.Hooks) > 0 {
		out = append(out, cfg.NativeAgent.Hooks...)
	}
	if len(agCfg.Hooks) > 0 {
		out = append(out, agCfg.Hooks...)
	}
	return out
}

func normalizeExternalHookTool(tool string) string {
	switch strings.ToLower(strings.TrimSpace(tool)) {
	case "bash", "shell", "run_shell_command", "run_command", "terminal", "command":
		return "Command"
	case "read", "read_file", "view_file":
		return "Read"
	case "write", "write_file", "write_to_file":
		return "Write"
	case "edit", "edit_file", "replace", "replace_file_content", "apply_patch":
		return "Edit"
	case "multiedit", "multi_replace_file_content":
		return "MultiEdit"
	case "glob", "list_dir", "find_by_name":
		return "Glob"
	case "grep", "search", "grep_search":
		return "Grep"
	default:
		return strings.TrimSpace(tool)
	}
}

func buildHookInboxTitle(agent, kind, event, tool, message, filePath string) string {
	msg := strings.TrimSpace(message)
	if nl := strings.IndexByte(msg, '\n'); nl >= 0 {
		msg = strings.TrimSpace(msg[:nl])
	}
	if len(msg) > 96 {
		msg = strings.ToValidUTF8(msg[:96], "") + "…"
	}
	switch kind {
	case "permission":
		if msg != "" {
			return "Permission: " + msg
		}
		if tool != "" {
			return "Permission requested for " + tool
		}
		return "Waiting for approval"
	case "done":
		if msg != "" {
			return "Done: " + msg
		}
		return "Turn completed"
	case "error":
		if msg != "" {
			return "Error: " + msg
		}
		if tool != "" {
			return tool + " failed"
		}
		return "Hook reported an error"
	default:
		if msg != "" {
			return msg
		}
		if filePath != "" {
			return event + ": " + filepath.Base(filePath)
		}
		if tool != "" {
			return event + " (" + tool + ")"
		}
		return event
	}
}
