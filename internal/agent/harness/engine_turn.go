package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"dodo/internal/acp"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
)

// Prompt executes one user turn (including slash commands, multi-step tool loop,
// automatic LSP verification, compaction, checkpoints, guardrails, and hooks).
func (s *Session) Prompt(parent context.Context, userPrompt string, extraContext []string, focusPaths []string) (stopReason string, turnErr error) {
	return s.PromptWithOptions(parent, userPrompt, PromptOptions{
		ExtraContext: extraContext,
		FocusPaths:   focusPaths,
	})
}

func (s *Session) PromptWithImages(parent context.Context, userPrompt string, extraContext []string, focusPaths []string, images []llm.ContentPart) (stopReason string, turnErr error) {
	return s.PromptWithOptions(parent, userPrompt, PromptOptions{
		ExtraContext: extraContext,
		FocusPaths:   focusPaths,
		Images:       images,
	})
}

// PromptWithOptions executes one user turn with fine-grained prompt controls.
func (s *Session) PromptWithOptions(parent context.Context, userPrompt string, opts PromptOptions) (stopReason string, turnErr error) {
	if !s.busy.CompareAndSwap(false, true) {
		return "error", ErrSessionBusy
	}
	defer s.busy.Store(false)
	ctx, cancel := context.WithCancel(parent)
	s.mu.Lock()
	s.activeCancel = cancel
	s.mu.Unlock()
	defer func() {
		cancel()
		s.mu.Lock()
		s.activeCancel = nil
		s.mu.Unlock()
	}()
	return s.promptSingleTurn(ctx, userPrompt, opts, true)
}

func (s *Session) promptSingleTurn(ctx context.Context, userPrompt string, opts PromptOptions, allowSlash bool) (stopReason string, turnErr error) {
	extraContext := append([]string(nil), opts.ExtraContext...)
	trimmed := strings.TrimSpace(userPrompt)
	if pending := s.cps().PendingRewind(); pending != "" {
		fields := strings.Fields(trimmed)
		if len(fields) < 2 || !strings.EqualFold(fields[0], "/rewind") {
			return "error", fmt.Errorf("finish the interrupted rewind with /rewind %s", pending)
		}
	}
	if allowSlash && strings.HasPrefix(trimmed, "/") {
		handled, rewritePrompt, stopReason, err := s.handleSlashCommand(ctx, trimmed)
		if handled {
			return stopReason, err
		}
		if rewritePrompt != "" {
			userPrompt = rewritePrompt
		}
	}

	s.mu.Lock()
	provider := s.provider
	model := s.model
	mode := s.mode
	modelInfo := s.modelInfo
	providerID := s.providerID
	s.mu.Unlock()

	if provider == nil || strings.TrimSpace(model) == "" {
		return "error", errors.New("no LLM provider or model configured; open Configure dodo to set a provider and API key")
	}

	// /fork (handled above) may have swapped the store; pin it for this turn.
	store := s.Store()
	checkpoints := s.cps()

	turnID := fmt.Sprintf("turn-%d", s.turnSeq.Add(1))
	beforeNodeID := store.LeafID()
	checkpoints.BeginTurn(turnID, summarizeLabel(userPrompt), beforeNodeID)

	tr := &turnRunner{
		s:              s,
		store:          store,
		turnID:         turnID,
		provider:       provider,
		providerID:     providerID,
		model:          model,
		mode:           mode,
		checks:         verification{remote: s.host.IsRemote()},
		doom:           &DoomLoopDetector{},
		triedFallbacks: map[string]bool{providerID + "\x00" + model: true},
	}

	defer func() {
		tr.background.stop()
		tr.checks.finish(s, turnID, s.runtimeConfig().EffectiveAutoVerify())
		if cp, err := checkpoints.CommitTurn(); err != nil {
			s.emit(Event{Kind: EventSystemNotice, TurnID: turnID, IsError: true, Text: "Failed to save checkpoint: " + err.Error()})
		} else if cp != nil {
			if _, err := store.Append(SessionNode{Kind: NodeCheckpoint, CheckpointID: cp.ID, Label: cp.Label}); err != nil {
				s.emit(Event{Kind: EventSystemNotice, TurnID: turnID, IsError: true, Text: "Failed to record checkpoint in session: " + err.Error()})
			}
			s.emit(Event{Kind: EventCheckpointCreated, TurnID: turnID, CheckpointID: cp.ID,
				Text: fmt.Sprintf("Checkpoint %s saved (%d file(s))", cp.ID, len(cp.Files))})
		}
		if turnErr == nil && ctx.Err() == nil {
			if dec := s.currentHooks().RunEvent(ctx, "Stop", "", map[string]any{"turnId": turnID, "stopReason": stopReason, "edited": tr.editedAnyFile}); dec.Feedback != "" {
				s.emit(Event{Kind: EventSystemNotice, TurnID: turnID, Text: dec.Feedback})
			}
		}
		done := Event{Kind: EventTurnDone, TurnID: turnID, StopReason: stopReason}
		if turnErr != nil {
			done.IsError = true
			done.Text = turnErr.Error()
		}
		s.emit(done)
	}()
	s.emit(Event{Kind: EventTurnStart, TurnID: turnID, Mode: mode})

	if earlyStop, done, err := tr.prepareInitialMessage(ctx, userPrompt, trimmed, extraContext, opts); done {
		return earlyStop, err
	}

	stopReason = acp.StopReasonEndTurn

	// Like Pi's agent loop there is no implicit step ceiling: the turn runs until
	// the model stops calling tools, the user cancels or steers, a semantic loop
	// guardrail fires, or an optional maxStepsPerTurn / maxCostUSDPerTurn budget
	// is reached. Mid-run user input is accepted via Steer / FollowUp.
	s.openQueue()
	defer s.closeQueue()
	s.turnCostNano.Store(0)

turnLoop:
	for step := 1; ; step++ {
		if err := ctx.Err(); err != nil {
			stopReason = acp.StopReasonCancelled
			break
		}

		s.mu.Lock()
		tr.mode = s.mode
		effort := s.reasoningEffort
		modelInfo = s.modelInfo
		providerCfg := s.providerCfg
		fallbacks := append([]FallbackEntry(nil), s.fallbacks...)
		pinnedCutoff := s.microCompactCutoff
		calibration := s.calibration
		s.mu.Unlock()

		cfgSnap := s.runtimeConfig()
		tgt := stepTarget{
			provider:    provider,
			providerID:  providerID,
			model:       model,
			providerCfg: providerCfg,
			modelInfo:   modelInfo,
			effort:      effort,
		}
		if tr.activeFallback != nil && tr.activeFallback.Provider != nil {
			tgt.provider = tr.activeFallback.Provider
			tgt.providerID = tr.activeFallback.ProviderID
			tgt.model = tr.activeFallback.Model
			tgt.providerCfg = tr.activeFallback.ProviderCfg
			tgt.modelInfo = llm.ResolveModelInfoFull(tgt.providerID, tgt.model, tgt.providerCfg, 0, 0, 0)
		}

		maxSteps := cfgSnap.EffectiveMaxSteps() // 0 = unlimited; hot-reloadable

		// Single budget gate before EVERY model request (normal continuation,
		// steering, verification nudges, retries). Undelivered steering stays
		// queued so the UI can restore it as a draft.
		if s.costBudgetExceeded(cfgSnap.MaxCostUSDPerTurn) {
			s.emit(Event{Kind: EventSystemNotice, Text: fmt.Sprintf("Turn paused: reached maxCostUSDPerTurn budget ($%.2f).", cfgSnap.MaxCostUSDPerTurn)})
			stopReason = acp.StopReasonMaxTurnRequests
			break
		}
		if maxSteps > 0 && step > maxSteps {
			s.emit(Event{Kind: EventSystemNotice, Text: fmt.Sprintf("Reached maxStepsPerTurn limit (%d). Send a follow-up prompt to continue.", maxSteps)})
			stopReason = acp.StopReasonMaxTurnRequests
			break
		}

		// Deliver every steering message queued so far right before assembling
		// the request, so a message sent during a previous injection is not
		// delayed by a round. This point always follows a complete user / tool
		// result message, so appending a user message keeps the transcript valid.
		// Repeat until empty: input can arrive while a batch is being injected.
		if _, reason, action, err := tr.drainSteering(ctx); action != stepActionContinue {
			if action == stepActionBreak {
				stopReason = reason
				break turnLoop
			}
			return reason, err
		}

		prep := tr.prepareStepRequest(ctx, cfgSnap, tgt, pinnedCutoff, calibration)
		switch prep.action {
		case stepActionBreak:
			stopReason = prep.stopReason
			break turnLoop
		case stepActionReturn:
			return prep.stopReason, prep.err
		}
		// Estimates guide proactive compaction. The provider decides whether
		// its encoded request fits and can trigger bounded overflow recovery.

		tr.llmCalls++
		msgID := fmt.Sprintf("%s-step-%d", turnID, tr.llmCalls)
		streamRes := tr.streamModelStep(ctx, cfgSnap, tgt, msgID, prep)
		if streamRes.err != nil {
			reason, action, err := tr.handleStepError(ctx, cfgSnap, tgt, msgID, prep.req, streamRes, fallbacks)
			switch action {
			case stepActionRetry:
				step--
				continue
			case stepActionBreak:
				stopReason = reason
				break turnLoop
			case stepActionReturn:
				return reason, err
			}
		}

		if len(streamRes.orderedParts) == 0 && len(streamRes.pendingCalls) == 0 {
			if !streamRes.outputPublished && tr.emptyRetries < 1 {
				tr.emptyRetries++
				tr.nextAttempt = modelEmptyRetry
				s.emit(Event{Kind: EventStepReset, TurnID: turnID, MessageID: msgID})
				step--
				continue
			}
			return "error", llm.ErrEmptyResponse
		}
		tr.streamRetries = 0
		tr.emptyRetries = 0

		// The user may have changed mode while the response streamed.
		tr.mode = s.Mode()
		// Persist assistant message node preserving exact stream block order.
		if len(streamRes.orderedParts) > 0 {
			aMsg := llm.Message{Role: llm.RoleAssistant, Parts: streamRes.orderedParts}
			uCopy := streamRes.usage
			if _, err := store.Append(SessionNode{
				Kind:                  NodeMessage,
				Mode:                  tr.mode,
				Provider:              tgt.providerID,
				Model:                 tgt.model,
				Message:               &aMsg,
				Usage:                 &uCopy,
				EstimatedPromptTokens: streamRes.estimatedPrompt,
			}); err != nil {
				// Never execute tool calls whose tool_use was not persisted: history would be corrupt.
				return "error", fmt.Errorf("persist assistant message: %w", err)
			}
		}

		// If model finished without calling tools, run verification nudge check before completing.
		if len(streamRes.pendingCalls) == 0 {
			// A steering message that arrived while the model was answering takes
			// priority; the loop top applies the budget gate and delivers it.
			if s.hasSteering() {
				continue
			}
			var advice string
			if s.interactive && config.IsWritableMode(tr.mode) && mapStopReason(streamRes.stepStop) == acp.StopReasonEndTurn && ctx.Err() == nil {
				advice = tr.checks.reminder(ctx, s, s.runtimeConfig().EffectiveAutoVerify())
			}
			if advice != "" {
				reminder := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: advice}}}
				if _, err := store.Append(SessionNode{Kind: NodeMessage, Mode: tr.mode, Message: &reminder}); err != nil {
					return "error", err
				}
				s.emit(Event{Kind: EventVerification, TurnID: turnID, Status: "running", Text: "Checking latest edits"})
				continue
			}
			// The turn would end here: deliver queued input atomically or close the
			// queue so later Steer/FollowUp calls are rejected (never lost).
			switch kind, msgs := s.takeQueuedOrClose(); kind {
			case queueKindSteering:
				continue // delivered at the loop top after the budget gate
			case queueKindFollowUp:
				tr.checks.finish(s, turnID, s.runtimeConfig().EffectiveAutoVerify())
				tr.background.stop()
				tr.background = nil
				tr.checks = verification{remote: s.host.IsRemote()}
				if err := tr.injectQueued(ctx, kind, msgs); err != nil {
					if ctx.Err() != nil {
						stopReason = acp.StopReasonCancelled
						break turnLoop
					}
					return "error", err
				}
				if tr.stop.reason.Load() != nil {
					return tr.refuse(turnID)
				}
				// A follow-up is a new user request: per-request budgets restart.
				tr.overflowRetries = 0
				step = 0
				s.turnCostNano.Store(0)
				tr.stage2Compactions = 0
				tr.compactionNudged = false
				continue
			}
			stopReason = mapStopReason(streamRes.stepStop)
			break
		}

		// ACP cannot retract speculative cards. Announce only committed calls.
		if s.streamOutput == StreamAppendTextAndThinking {
			for _, call := range streamRes.pendingCalls {
				s.emitToolStart(turnID, msgID, call.ToolCallID, call.ToolName)
			}
		}
		// Execute tool calls: parallel for pure read-only batches, strictly serial for mutations.
		results, doomHalt, doomNotice, stepEdited := s.executeToolBatch(ctx, turnID, *cfgSnap, streamRes.pendingCalls, streamRes.argErrs, tr.doom, &tr.checks, &tr.stop)
		if stepEdited {
			tr.editedAnyFile = true
			s.mu.Lock()
			s.goalIterProgressed = true
			s.mu.Unlock()
		}

		var pendingRuntimeSig string
		if len(results) > 0 {
			liveVerify := s.runtimeConfig().EffectiveAutoVerify()
			_, _, _, _, runtimeUpdate, nextRuntimeSig := s.pinAndComputeRuntimeUpdate(liveVerify)
			if runtimeUpdate != "" {
				lastPart := &results[len(results)-1]
				if strings.TrimSpace(lastPart.Text) != "" {
					lastPart.Text += "\n\n" + runtimeUpdate
				} else {
					lastPart.Text = runtimeUpdate
				}
				pendingRuntimeSig = nextRuntimeSig
			}
		}

		toolMsg := llm.Message{Role: llm.RoleTool, Parts: results}
		if _, err := store.Append(SessionNode{Kind: NodeMessage, Mode: s.Mode(), Message: &toolMsg, Task: tr.checks.snapshot()}); err != nil {
			return "error", fmt.Errorf("persist tool results: %w", err)
		}
		if pendingRuntimeSig != "" {
			s.mu.Lock()
			s.lastEmittedRuntimeSig = pendingRuntimeSig
			s.mu.Unlock()
		}

		if tr.stop.reason.Load() != nil && ctx.Err() == nil {
			return tr.refuse(msgID)
		}

		// Budgets are enforced by the gate at the top of the loop, before the next
		// model request. User steering supersedes guardrail halts: the human just
		// gave new direction (the gate still applies before it is delivered).
		if s.hasSteering() {
			continue
		}
		if doomHalt {
			s.emit(Event{Kind: EventSystemNotice, Text: doomNotice, IsError: true})
			stopReason = acp.StopReasonMaxTurnRequests
			break
		}
	}

	return stopReason, nil
}
