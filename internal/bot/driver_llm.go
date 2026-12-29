package bot

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/llm"
)

func (s *Session) runTurn(ctx context.Context, done chan struct{}, provider llm.Provider, prof config.BotProfile, cfg config.BotConfig, req appport.BotSendRequest, turnMode string, assistID string) {
	defer close(done)
	var finalErr error
	defer func() {
		if r := recover(); r != nil {
			finalErr = fmt.Errorf("bot panic: %v", r)
		}
		s.finishTurn(assistID, finalErr)
	}()

	var wsSnap *appport.WorkspaceSnapshot
	if snap, err := s.ops.ListWorkspaces(ctx); err == nil {
		wsSnap = &snap
	}
	if ctx.Err() != nil {
		finalErr = ctx.Err()
		return
	}
	selfUID, selfRef := s.selfPane()
	readOnly := turnMode == config.BotPermReadOnly
	pctx := promptContext{
		BotID:           prof.ID,
		BotName:         prof.Name,
		PermissionMode:  turnMode,
		SelfPaneUID:     selfUID,
		SelfPaneRef:     selfRef,
		ActiveWorkspace: req.Workspace,
		Snapshot:        wsSnap,
	}
	sysPrompt := buildSystemPrompt(pctx)
	workbenchCtx := buildWorkbenchContext(pctx)
	toolSpecs := s.toolSpecs(readOnly)
	maxSteps := cfg.EffectiveMaxSteps()

	s.mu.Lock()
	if s.sessionAffinity == "" {
		s.sessionAffinity = newBotSessionAffinity(s.botID)
	}
	affinity := s.sessionAffinity
	if workbenchCtx != "" && workbenchCtx != s.lastWorkbenchContext {
		if n := len(s.llmHistory); n > 0 && s.llmHistory[n-1].Role == llm.RoleUser {
			existing := s.llmHistory[n-1].Parts
			parts := make([]llm.ContentPart, 0, len(existing)+1)
			parts = append(parts, llm.ContentPart{Type: "text", Text: workbenchCtx})
			parts = append(parts, existing...)
			s.llmHistory[n-1].Parts = parts
			s.lastWorkbenchContext = workbenchCtx
		}
	}
	s.mu.Unlock()

	for step := 0; step < maxSteps; step++ {
		if ctx.Err() != nil {
			finalErr = ctx.Err()
			return
		}
		s.emitPhase(assistID, "thinking", "Thinking…")
		s.mu.Lock()
		histCopy := make([]llm.Message, len(s.llmHistory))
		copy(histCopy, s.llmHistory)
		s.mu.Unlock()

		var stepText strings.Builder
		var thinkingBlocks []llm.ContentPart
		type pendingCall struct {
			id        string
			name      string
			args      json.RawMessage
			signature string
			invalid   bool
			errMsg    string
		}
		var calls []pendingCall

		streamReq := llm.StreamRequest{
			Model:           strings.TrimSpace(cfg.Model),
			SystemSections:  []llm.SystemSection{{Text: sysPrompt, CachePoint: true}},
			Messages:        histCopy,
			Tools:           toolSpecs,
			SessionAffinity: affinity,
			CacheTTL:        cfg.PromptCacheTTL,
			MessageCacheTTL: cfg.MessageCacheTTL,
		}
		streamStarted := false
		stepUsage, _, err := provider.Stream(ctx, streamReq, func(ev llm.StreamEvent) {
			switch ev.Kind {
			case llm.EventTextDelta:
				if ev.Text == "" {
					return
				}
				if !streamStarted {
					streamStarted = true
					s.emitPhase(assistID, "streaming", "Streaming…")
				}
				stepText.WriteString(ev.Text)
				s.mu.Lock()
				if idx := s.findMessageIndexLocked(assistID); idx >= 0 {
					s.messages[idx].Text += ev.Text
				}
				s.revision++
				s.mu.Unlock()
				s.emit(Event{Type: "bot.delta", TurnID: assistID, Text: ev.Text})
			case llm.EventThinkingBlockDone:
				if ev.Block != nil {
					thinkingBlocks = append(thinkingBlocks, *ev.Block)
				}
			case llm.EventToolCallDone:
				calls = append(calls, pendingCall{
					id:        ev.ToolCallID,
					name:      ev.ToolName,
					args:      ev.Args,
					signature: ev.Signature,
					invalid:   ev.ArgsInvalid,
					errMsg:    ev.ArgsError,
				})
			}
		})
		s.mu.Lock()
		s.recordUsageLocked(stepUsage)
		s.mu.Unlock()
		if err != nil {
			finalErr = err
			return
		}

		assistParts := append([]llm.ContentPart(nil), thinkingBlocks...)
		if txt := stepText.String(); txt != "" {
			assistParts = append(assistParts, llm.ContentPart{Type: "text", Text: txt})
		}
		for i := range calls {
			if calls[i].id == "" {
				calls[i].id = s.nextID("tc")
			}
			assistParts = append(assistParts, llm.ContentPart{
				Type:       "tool_use",
				ToolCallID: calls[i].id,
				ToolName:   calls[i].name,
				Input:      calls[i].args,
				Signature:  calls[i].signature,
			})
		}
		if len(calls) == 0 {
			if len(assistParts) > 0 {
				s.mu.Lock()
				s.llmHistory = append(s.llmHistory, llm.Message{Role: llm.RoleAssistant, Parts: assistParts})
				s.trimHistoryLocked(maxLLMHistoryHardMsgs, targetLLMHistoryMsgs)
				s.mu.Unlock()
			}
			return
		}
		if ctx.Err() != nil {
			finalErr = ctx.Err()
			return
		}

		// Execute all calls, guaranteeing every tool_use gets a paired tool_result
		// even if cancelled mid-loop or if a tool handler panics.
		resultParts := make([]llm.ContentPart, 0, len(calls))
		for _, c := range calls {
			if ctx.Err() != nil {
				finalErr = ctx.Err()
				resultParts = append(resultParts, llm.ContentPart{
					Type:       "tool_result",
					ToolCallID: c.id,
					ToolName:   c.name,
					Text:       "cancelled: " + ctx.Err().Error(),
					IsError:    true,
				})
				continue
			}
			outText, isErr := s.executeToolCall(ctx, turnMode, assistID, c.id, c.name, c.args, c.invalid, c.errMsg)
			resultParts = append(resultParts, llm.ContentPart{
				Type:       "tool_result",
				ToolCallID: c.id,
				ToolName:   c.name,
				Text:       outText,
				IsError:    isErr,
			})
		}

		s.mu.Lock()
		s.llmHistory = append(s.llmHistory,
			llm.Message{Role: llm.RoleAssistant, Parts: assistParts},
			llm.Message{Role: llm.RoleTool, Parts: resultParts},
		)
		s.trimHistoryLocked(maxLLMHistoryHardMsgs, targetLLMHistoryMsgs)
		s.mu.Unlock()
		if finalErr != nil {
			return
		}
	}

	limitNote := fmt.Sprintf("\n[Stopped after reaching max steps limit (%d).]", maxSteps)
	s.mu.Lock()
	if idx := s.findMessageIndexLocked(assistID); idx >= 0 {
		s.messages[idx].Text += limitNote
	}
	s.revision++
	s.mu.Unlock()
	s.emit(Event{Type: "bot.delta", TurnID: assistID, Text: limitNote})
}

func (s *Session) executeToolCall(
	ctx context.Context,
	turnMode string,
	assistID, callID, name string,
	args json.RawMessage,
	invalid bool,
	invalidReason string,
) (string, bool) {
	if callID == "" {
		callID = s.nextID("tc")
	}
	rec := appport.BotToolCall{
		ID:     callID,
		Name:   name,
		Args:   truncateText(string(args), 512),
		Status: "running",
	}
	s.upsertToolCall(assistID, rec)
	s.emitPhase(assistID, "tool", "Tool: "+name)
	s.emit(Event{Type: "bot.tool", TurnID: assistID, Detail: name, Tool: &rec})

	if invalid {
		return s.finishToolCall(assistID, rec, time.Now(), "invalid tool arguments: "+invalidReason, true, "error")
	}
	tool, ok := s.toolsByName[name]
	if !ok {
		return s.finishToolCall(assistID, rec, time.Now(), fmt.Sprintf("unknown tool %q (Dodo Bot only operates the Dodo workbench)", name), true, "error")
	}
	if turnMode != config.BotPermConfirm && turnMode != config.BotPermBypass && !tool.ReadOnly {
		return s.finishToolCall(assistID, rec, time.Now(), fmt.Sprintf("tool %q is disabled in read-only mode", name), true, "denied")
	}

	if turnMode == config.BotPermConfirm && tool.Destructive != nil {
		if needs, summary, detail := tool.Destructive(args); needs {
			allowed, err := s.awaitConfirmation(ctx, assistID, rec, name, summary, detail)
			if err != nil {
				return s.finishToolCall(assistID, rec, time.Now(), "confirmation cancelled: "+err.Error(), true, "denied")
			}
			if !allowed {
				return s.finishToolCall(assistID, rec, time.Now(), `{"denied":true,"reason":"user declined destructive operation"}`, true, "denied")
			}
			rec.Status = "running"
			s.upsertToolCall(assistID, rec)
			s.emit(Event{Type: "bot.tool", TurnID: assistID, Detail: name, Tool: &rec})
		}
	}
	if ctx.Err() != nil {
		return s.finishToolCall(assistID, rec, time.Now(), "cancelled: "+ctx.Err().Error(), true, "denied")
	}

	start := time.Now()
	val, err := safeExecuteTool(ctx, tool, args)
	if err != nil {
		return s.finishToolCall(assistID, rec, start, err.Error(), true, "error")
	}
	raw, mErr := json.Marshal(val)
	if mErr != nil {
		return s.finishToolCall(assistID, rec, start, fmt.Sprintf("marshal tool result: %v", mErr), true, "error")
	}
	return s.finishToolCall(assistID, rec, start, truncateText(string(raw), maxToolResultBytes), false, "done")
}

func (s *Session) awaitConfirmation(ctx context.Context, assistID string, rec appport.BotToolCall, toolName, summary, detail string) (bool, error) {
	ch := make(chan bool, 1)
	// Turn counters are session-local and repeat after profile recreation.
	// Keep the CLI turn prefix but make each approval unique across sessions.
	confirmID := "cf_" + rand.Text()
	if assistID != "" {
		confirmID = assistID + ":" + confirmID
	}
	pc := appport.BotPendingConfirm{
		ID:        confirmID,
		ToolName:  toolName,
		Summary:   summary,
		Detail:    truncateText(detail, 512),
		CreatedAt: time.Now(),
	}
	rec.Status = "pending_confirm"

	s.mu.Lock()
	if ctx.Err() != nil {
		s.mu.Unlock()
		return false, ctx.Err()
	}
	s.pendingConfirm = &pc
	s.confirmCh = ch
	s.upsertToolCallLocked(assistID, rec)
	s.revision++
	s.mu.Unlock()

	s.emitPhase(assistID, "confirm", "Waiting confirmation: "+toolName)
	s.emit(Event{Type: "bot.confirm", TurnID: assistID, Detail: pc.ID, Text: pc.Summary, Tool: &rec, Confirm: &pc})

	select {
	case allow := <-ch:
		return allow, nil
	case <-ctx.Done():
		s.mu.Lock()
		if s.pendingConfirm != nil && s.pendingConfirm.ID == pc.ID {
			s.pendingConfirm = nil
			s.confirmCh = nil
			s.revision++
		}
		s.mu.Unlock()
		return false, ctx.Err()
	}
}

func (s *Session) finishToolCall(assistID string, rec appport.BotToolCall, started time.Time, text string, isErr bool, status string) (string, bool) {
	rec.Status = status
	rec.IsError = isErr
	rec.DurationMs = time.Since(started).Milliseconds()
	rec.Result = truncateText(text, 600)
	s.upsertToolCall(assistID, rec)
	s.emit(Event{Type: "bot.tool", TurnID: assistID, Detail: rec.Name, Tool: &rec})
	return text, isErr
}

func (s *Session) toolSpecs(readOnly bool) []llm.ToolSpec {
	specs := make([]llm.ToolSpec, 0, len(s.toolsOrder))
	for _, t := range s.toolsOrder {
		if readOnly && !t.ReadOnly {
			continue
		}
		specs = append(specs, llm.ToolSpec{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: t.Schema,
		})
	}
	return specs
}

func (s *Session) findMessageIndexLocked(id string) int {
	for i := len(s.messages) - 1; i >= 0; i-- {
		if s.messages[i].ID == id {
			return i
		}
	}
	return -1
}

func (s *Session) upsertToolCall(assistID string, tc appport.BotToolCall) {
	s.mu.Lock()
	s.upsertToolCallLocked(assistID, tc)
	s.revision++
	s.mu.Unlock()
}

func (s *Session) upsertToolCallLocked(assistID string, tc appport.BotToolCall) {
	idx := s.findMessageIndexLocked(assistID)
	if idx < 0 {
		return
	}
	tools := s.messages[idx].Tools
	for i := range tools {
		if tools[i].ID == tc.ID {
			tools[i] = tc
			return
		}
	}
	s.messages[idx].Tools = append(tools, tc)
}

func (s *Session) trimMessagesLocked() {
	if len(s.messages) > maxStoredMessages {
		s.messages = append([]appport.BotMessage(nil), s.messages[len(s.messages)-maxStoredMessages:]...)
	}
}

func (s *Session) recordUsageLocked(u llm.Usage) {
	if u.TotalPromptTokens() <= 0 && u.OutputTokens <= 0 && u.ReasoningTokens <= 0 {
		return
	}
	s.usage.Requests++
	s.usage.InputTokens += u.InputTokens
	s.usage.OutputTokens += u.OutputTokens
	s.usage.CacheReadTokens += u.CacheReadTokens
	s.usage.CacheWriteTokens += u.CacheWriteTokens
	s.usage.ReasoningTokens += u.ReasoningTokens
	s.usage.LastInputTokens = u.InputTokens
	s.usage.LastCacheReadTokens = u.CacheReadTokens
	s.usage.LastCacheWriteTokens = u.CacheWriteTokens
	s.revision++
}

func (s *Session) trimHistoryLocked(highWatermark, target int) {
	if highWatermark <= 0 || len(s.llmHistory) <= highWatermark {
		return
	}
	if target <= 0 || target > highWatermark {
		target = highWatermark
	}
	lastUser := -1
	for i := len(s.llmHistory) - 1; i >= 0; i-- {
		if s.llmHistory[i].Role == llm.RoleUser {
			lastUser = i
			break
		}
	}
	if lastUser <= 0 {
		return // Never slice inside the active turn's tool_use/tool_result pairs.
	}
	cut := min(len(s.llmHistory)-target, lastUser)
	for cut < lastUser && s.llmHistory[cut].Role != llm.RoleUser {
		cut++
	}
	if cut > 0 && cut <= lastUser && s.llmHistory[cut].Role == llm.RoleUser {
		s.llmHistory = append([]llm.Message(nil), s.llmHistory[cut:]...)
		s.lastWorkbenchContext = ""
	}
}
