package hookctrl

import (
	"context"
	"fmt"
	"maps"
	"os"
	"strings"
	"time"
	"unicode/utf8"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core/events"
	"dodo/internal/hookrunner"
	"dodo/internal/inbox"
)

// ResolvedTarget holds the resolved pane metadata and telemetry transition
// applied atomically under the host's workbench lock.
type ResolvedTarget struct {
	WorkspaceID       int
	WorkspaceTitle    string
	WorkspaceRoot     string
	TabID             int
	PaneID            int
	PaneRef           string
	PaneUID           string
	OwnerBotID        string
	Instance          string
	InboxFrom         string
	Config            config.Config
	UpdateTelemetry   bool
	ToolFailureStreak int
	HasReview         bool
	InjectCooldown    time.Duration
}

// Host is the narrow workbench callback port required by Process.
type Host interface {
	ApplyHookTelemetry(req Request, agentName string, cls ExternalHookClassification, now time.Time) (ResolvedTarget, bool)
	PublishEvent(ev events.Event)
	RefreshReviewAsync(wsID int)
	PostInbox(msg inbox.Message) inbox.Message
	InboxStore() *inbox.Store
	TakePendingGroupContext(paneUID string, req Request) string
	ClearGroupSessionDigest(paneUID string)
	NotifyGroupHookStop(paneUID, message string, payload map[string]any)
	EmitChange()
}

// Process evaluates and dispatches a normalized external CLI agent lifecycle
// hook event without WorkspaceManager or daemon transport coupling.
func Process(ctx context.Context, host Host, req Request) (Result, error) {
	if strings.TrimSpace(req.Event) == "" {
		return Result{}, appport.NewError(appport.CodeInvalidArgument, "hook event is required")
	}
	agentName := strings.TrimSpace(req.Agent)
	if agentName == "" {
		agentName = "external"
	}
	cls := ClassifyExternalHookEvent(req.Event, req.Tool, req.Message, req.Payload)
	if req.FilePath != "" && cls.DodoEvent != "PreToolUse" && !IsReadOnlyTool(req.Tool) {
		cls.RefreshDiff = true
	}

	resolved, found := host.ApplyHookTelemetry(req, agentName, cls, time.Now())
	if !found {
		// Older clients expect a successful no-op for untargeted hooks.
		if req.Target == "" && !req.RequireAgentMatch && !req.TargetFromEnv && IsSharedDaemonAgent(agentName) {
			return Result{OK: true}, nil
		}
		return Result{}, appport.NewError(appport.CodeNotFound, "no matching workspace or pane for hook")
	}

	wsID := resolved.WorkspaceID
	wsTitle := resolved.WorkspaceTitle
	wsRoot := resolved.WorkspaceRoot
	tabID := resolved.TabID
	paneID := resolved.PaneID
	paneRef := resolved.PaneRef
	paneUID := resolved.PaneUID
	instance := resolved.Instance
	inboxFrom := resolved.InboxFrom
	updatePaneTelemetry := resolved.UpdateTelemetry
	toolFailureStreak := resolved.ToolFailureStreak
	cfg := resolved.Config

	// Publish granular hook event and canonical agent lifecycle events so
	// `dodo mux events` and `dodo mux wait` react immediately. Use the pane's
	// resolved instance name (e.g. "pi-1") when set so multi-instance streams
	// are unambiguous without cross-referencing paneRef.
	if updatePaneTelemetry {
		host.PublishEvent(events.Event{
			Type:        "external_agent.hook",
			WorkspaceID: wsID,
			TabID:       tabID,
			PaneID:      paneID,
			BotID:       resolved.OwnerBotID,
			Detail:      inboxFrom + ":" + req.Event,
			Text:        strings.TrimSpace(req.Message),
		})
		switch cls.State {
		case "running":
			if !cls.IsToolFailure {
				host.PublishEvent(events.Event{
					Type:        "agent.turn_start",
					WorkspaceID: wsID,
					TabID:       tabID,
					PaneID:      paneID,
					BotID:       resolved.OwnerBotID,
					Detail:      inboxFrom,
				})
			}
		case "permission":
			detail := strings.TrimSpace(req.Message)
			if detail == "" {
				detail = inboxFrom + " waiting for approval"
			}
			host.PublishEvent(events.Event{
				Type:        "agent.permission",
				WorkspaceID: wsID,
				TabID:       tabID,
				PaneID:      paneID,
				BotID:       resolved.OwnerBotID,
				Detail:      detail,
			})
		case "completed":
			host.PublishEvent(events.Event{
				Type:        "agent.turn_end",
				WorkspaceID: wsID,
				TabID:       tabID,
				PaneID:      paneID,
				BotID:       resolved.OwnerBotID,
				Detail:      inboxFrom,
				Text:        extractHookAssistantReply(req),
			})
		case "idle":
			host.PublishEvent(events.Event{
				Type:        "agent.ready",
				WorkspaceID: wsID,
				TabID:       tabID,
				PaneID:      paneID,
				BotID:       resolved.OwnerBotID,
				Detail:      inboxFrom,
			})
		case "clear":
			host.PublishEvent(events.Event{
				Type:        "agent.session_end",
				WorkspaceID: wsID,
				TabID:       tabID,
				PaneID:      paneID,
				BotID:       resolved.OwnerBotID,
				Detail:      inboxFrom,
			})
		case "error":
			host.PublishEvent(events.Event{
				Type:        "agent.error",
				WorkspaceID: wsID,
				TabID:       tabID,
				PaneID:      paneID,
				BotID:       resolved.OwnerBotID,
				Detail:      strings.TrimSpace(req.Message),
			})
		}
	}

	if cls.RefreshDiff && resolved.HasReview {
		host.RefreshReviewAsync(wsID)
	}

	resp := Result{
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
	if resolved.OwnerBotID != "" && req.DeliverInbox == nil {
		deliverInbox = false
	}
	if req.DeliverInbox != nil {
		deliverInbox = *req.DeliverInbox
	}
	inb := host.InboxStore()
	if deliverInbox && inb != nil {
		kind := cls.InboxKind
		if kind == "" {
			kind = "hook"
		}
		title := BuildInboxTitle(inboxFrom, kind, req.Event, req.Tool, req.Message, req.FilePath)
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
		saved := host.PostInbox(inbox.Message{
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
		if cfgHooks := HooksForExternalAgent(cfg, agentName); len(cfgHooks) > 0 {
			runner := hookrunner.NewHookRunner(wsRoot, false, false, cfgHooks)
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
			toolName := NormalizeExternalTool(req.Tool)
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
					host.EmitChange()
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
	// default only for claude/gemini/codex/agy) and no hook decision overrides output.
	acceptCtx := SupportsContextInjection(agentName)
	if req.AcceptContext != nil {
		acceptCtx = *req.AcceptContext
	}
	if updatePaneTelemetry && cls.InjectContext && acceptCtx && resp.Decision == "" && agentName != "" && agentName != "external" {
		if gctx := host.TakePendingGroupContext(paneUID, req); gctx != "" {
			if strings.TrimSpace(resp.AdditionalContext) != "" {
				resp.AdditionalContext = gctx + "\n\n" + resp.AdditionalContext
			} else {
				resp.AdditionalContext = gctx
			}
		}
	}
	if cls.InjectContext && acceptCtx && resp.Decision == "" && inb != nil && agentName != "" && agentName != "external" {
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
		candidates := inb.List(inbox.Filter{
			WorkspaceID: wsID,
			DirectToAny: aliases,
			UnreadFor:   reader,
		})
		cooldown := resolved.InjectCooldown
		if cooldown <= 0 {
			cooldown = inbox.DefaultInjectCooldown
		}
		nowInject := time.Now()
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
				_, _ = inb.SetRead(inbox.ReadChange{Reader: reader, Aliases: aliases, IDs: readerIDs, Injected: true, WorkspaceID: wsID, Changed: &injectedIDs})
			}
			if len(paneIDs) > 0 {
				_, _ = inb.SetRead(inbox.ReadChange{Reader: paneAddr, Aliases: aliases, IDs: paneIDs, Injected: true, WorkspaceID: wsID, Changed: &injectedIDs})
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
				host.PublishEvent(events.Event{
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
			host.ClearGroupSessionDigest(paneUID)
		}
	}
	if updatePaneTelemetry && cls.State == "completed" && paneUID != "" {
		host.NotifyGroupHookStop(paneUID, req.Message, req.Payload)
	}

	host.EmitChange()
	return resp, nil
}

const maxHookAssistantReplyBytes = 64 * 1024

func extractHookAssistantReply(req Request) string {
	reply := ""
	if len(req.Payload) > 0 {
		reply = HookField(
			req.Payload,
			"last_assistant_message",
			"last-assistant-message",
			"assistant_message",
			"assistantMessage",
			"prompt_response",
			"response",
			"final_response",
			"finalResponse",
		)
	}
	if reply == "" {
		cand := strings.TrimSpace(req.Message)
		if cand != "" && !isGenericHookStopMessage(cand) {
			reason := ""
			if len(req.Payload) > 0 {
				reason = HookField(req.Payload, "terminationReason", "reason", "notification_type")
			}
			if reason == "" || !strings.EqualFold(cand, reason) {
				reply = cand
			}
		}
	}
	if len(reply) > maxHookAssistantReplyBytes {
		n := maxHookAssistantReplyBytes
		for n > 0 && !utf8.RuneStart(reply[n]) {
			n--
		}
		reply = strings.TrimSpace(reply[:n])
	}
	return reply
}

func isGenericHookStopMessage(msg string) bool {
	switch strings.ToLower(strings.TrimSpace(msg)) {
	case "", "done", "completed", "turn_complete", "turn-complete", "no_tool_call", "end_turn", "stop", "turn aborted", "turn completed", "waiting for approval", "waiting for input", "ready for input":
		return true
	}
	return false
}
