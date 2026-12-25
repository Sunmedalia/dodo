package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
)

type stepStreamResult struct {
	usage           llm.Usage
	stepStop        string
	err             error
	outputPublished bool
	orderedParts    []llm.ContentPart
	pendingCalls    []llm.ContentPart
	argErrs         []string
	estimatedPrompt int
	closeThinking   func(redacted bool)
}

func (r *turnRunner) streamModelStep(ctx context.Context, cfgSnap *config.NativeAgentConfig, tgt stepTarget, msgID string, prep preparedStep) stepStreamResult {
	req := prep.req
	autoCompactOn := cfgSnap.EffectiveAutoCompact()

	var (
		textBuf         strings.Builder
		textSig         string
		orderedParts    []llm.ContentPart // complete blocks in exact stream order
		pendingCalls    []llm.ContentPart
		argErrs         []string // aligned with pendingCalls; non-empty => malformed args
		thinkingStarted time.Time
		thinkingOpen    bool
	)
	flushTextPart := func() {
		if textBuf.Len() > 0 {
			orderedParts = append(orderedParts, llm.ContentPart{Type: "text", Text: textBuf.String(), Signature: textSig})
			textBuf.Reset()
			textSig = ""
		}
	}
	closeThinking := func(redacted bool) {
		if !thinkingOpen {
			if redacted {
				r.s.emit(Event{Kind: EventThinkingDone, TurnID: r.turnID, MessageID: msgID, Redacted: true})
			}
			return
		}
		var durMs int64
		if !thinkingStarted.IsZero() {
			durMs = time.Since(thinkingStarted).Milliseconds()
		}
		thinkingStarted = time.Time{}
		thinkingOpen = false
		r.s.emit(Event{
			Kind:       EventThinkingDone,
			TurnID:     r.turnID,
			MessageID:  msgID,
			DurationMs: durMs,
			Redacted:   redacted,
		})
	}

	outputPublished := false
	if r.background == nil && cfgSnap.BackgroundCompaction && autoCompactOn && cfgSnap.MaxCostUSDPerTurn == 0 &&
		len(prep.history) >= 4 && prep.estimated >= prep.threshold*4/5 && prep.estimated < prep.threshold {
		prefixCtx := &compactionPrefixContext{
			SystemSections:     req.SystemSections,
			Tools:              req.Tools,
			SessionAffinity:    req.SessionAffinity,
			CacheTTL:           req.CacheTTL,
			MessageCacheTTL:    req.MessageCacheTTL,
			MicroCompactCutoff: prep.pinnedCutoff,
		}
		r.background = r.s.prepareSummaryWithPrefix(ctx, tgt.provider, tgt.model, tgt.modelInfo, r.store, prep.history, prefixCtx)
	}
	if tgt.modelInfo.ContextWindow > 0 && (tgt.modelInfo.ContextWindow >= 65536 || len(req.Messages) > 1) {
		actualEst := prep.calibration.estimate(req, prep.estimated)
		if actualEst+req.MaxOutputTokens > tgt.modelInfo.ContextWindow {
			room := tgt.modelInfo.ContextWindow - actualEst
			if room > 1536 {
				room -= 256
			}
			floor := min(1024, req.MaxOutputTokens)
			if room > floor {
				req.MaxOutputTokens = room
			} else {
				req.MaxOutputTokens = floor
			}
		}
	}
	r.s.recordModelRequest(prep.estimated, r.nextAttempt)
	r.nextAttempt = modelInitial
	// Measure each model request separately, excluding tools and user waits.
	streamStart := time.Now()
	var estimate llm.TokenEstimate
	emitDelta := func(kind EventKind, text string) {
		estimate.Add(text)
		var rate float64
		if elapsed := time.Since(streamStart); elapsed >= 250*time.Millisecond {
			rate = float64(estimate.Tokens()) / elapsed.Seconds()
		}
		r.s.emit(Event{Kind: kind, TurnID: r.turnID, MessageID: msgID, Text: text, OutputTokensPerSecond: rate})
	}
	usage, stepStop, err := tgt.provider.Stream(ctx, req, func(ev llm.StreamEvent) {
		switch ev.Kind {
		case llm.EventThinkingStart:
			if !thinkingOpen {
				thinkingOpen = true
				thinkingStarted = time.Now()
				r.s.emit(Event{Kind: EventThinkingStart, TurnID: r.turnID, MessageID: msgID})
			}
		case llm.EventTextDelta:
			if ev.Signature != "" {
				textSig = ev.Signature
			}
			if ev.Text != "" {
				if r.s.streamOutput != StreamResettable {
					outputPublished = true
				}
				closeThinking(false)
				textBuf.WriteString(ev.Text)
				emitDelta(EventTextDelta, ev.Text)
			}
		case llm.EventThinkingDelta:
			// Deltas are for live display only; persistence uses EventThinkingBlockDone.
			if ev.Text != "" {
				if r.s.streamOutput == StreamAppendTextAndThinking {
					outputPublished = true
				}
				if !thinkingOpen {
					thinkingOpen = true
					thinkingStarted = time.Now()
					r.s.emit(Event{Kind: EventThinkingStart, TurnID: r.turnID, MessageID: msgID})
				}
				emitDelta(EventThinkingDelta, ev.Text)
			}
		case llm.EventThinkingBlockDone:
			if b := thinkingBlockPart(ev); b != nil {
				flushTextPart()
				orderedParts = append(orderedParts, *b)
				closeThinking(b.Type == "redacted_thinking")
			}
		case llm.EventToolCallStart:
			closeThinking(false)
			if r.s.streamOutput != StreamAppendTextAndThinking {
				r.s.emitToolStart(r.turnID, msgID, ev.ToolCallID, ev.ToolName)
			}
		case llm.EventToolCallDone:
			if duplicateToolCall(pendingCalls, ev.ToolCallID) {
				return
			}
			flushTextPart()
			tu := toolUsePart(ev)
			orderedParts = append(orderedParts, tu)
			pendingCalls = append(pendingCalls, tu)
			argErrs = append(argErrs, invalidArgsReason(ev))
		}
	})

	elapsed := time.Since(streamStart)
	r.s.turnCostNano.Add(usage.EstimatedCostNano)
	if err != nil || len(orderedParts) == 0 && textBuf.Len() == 0 {
		r.s.persistAdditionalUsage("attempt", usage)
	}
	estimatedPrompt := 0
	if usage != (llm.Usage{}) || err == nil && (len(orderedParts) > 0 || textBuf.Len() > 0) {
		promptTokens := 0
		if err == nil {
			promptTokens = usage.TotalPromptTokens()
			if promptTokens > 0 {
				r.s.mu.Lock()
				r.s.calibration = newPromptCalibration(req, prep.estimated, promptTokens)
				r.s.mu.Unlock()
			} else {
				// Display an estimate without adding it to billed token totals.
				promptTokens = prep.estimated
				estimatedPrompt = prep.estimated
			}
		}
		r.s.recordUsageForModel(usage, promptTokens, estimatedPrompt > 0, tgt.model, tgt.providerCfg, tgt.modelInfo, elapsed)
	}
	if err == nil {
		closeThinking(false)
		flushTextPart()
	}
	return stepStreamResult{
		usage:           usage,
		stepStop:        stepStop,
		err:             err,
		outputPublished: outputPublished,
		orderedParts:    orderedParts,
		pendingCalls:    pendingCalls,
		argErrs:         argErrs,
		estimatedPrompt: estimatedPrompt,
		closeThinking:   closeThinking,
	}
}

func (r *turnRunner) handleStepError(ctx context.Context, cfgSnap *config.NativeAgentConfig, tgt stepTarget, msgID string, req llm.StreamRequest, streamRes stepStreamResult, fallbacks []FallbackEntry) (string, stepAction, error) {
	err := streamRes.err
	outputPublished := streamRes.outputPublished

	if errors.Is(err, context.Canceled) || ctx.Err() != nil {
		streamRes.closeThinking(false)
		return acp.StopReasonCancelled, stepActionBreak, nil
	}
	if !outputPublished && errors.Is(err, llm.ErrContextOverflow) && r.overflowRetries < 2 && len(req.Messages) >= 2 {
		if r.s.costBudgetExceeded(r.s.effectiveMaxCostUSD()) {
			r.s.emit(Event{Kind: EventSystemNotice, TurnID: r.turnID, Text: "Turn paused: reached maxCostUSDPerTurn before overflow recovery."})
			return acp.StopReasonMaxTurnRequests, stepActionBreak, nil
		}
		r.overflowRetries++
		forceFull := r.overflowRetries >= 2
		r.s.emit(Event{Kind: EventStepReset, TurnID: r.turnID, MessageID: msgID})
		r.s.emit(Event{Kind: EventSystemNotice, SystemKind: "compaction", Text: "Context window exceeded; running emergency structured compaction and retrying…"})
		r.background.stop()
		r.background = nil
		leaf := r.store.LeafID()
		if _, cerr := r.s.compactPreparedWithContext(ctx, "", true, forceFull, nil, tgt.provider, tgt.model, tgt.modelInfo, nil); cerr == nil && leaf != r.store.LeafID() {
			r.stage2Compactions++
			r.doom.NoteContextChanged()
			r.repoMap = ""
			r.omitRepoMapForOverflow = true
			r.mode, _, _, _, cerr = r.s.syncTurnLoopPrefixAndRuntime(
				r.store, &r.prefixCache, cfgSnap, tgt.modelInfo, tgt.providerID, tgt.model, r.pm, r.repoMap,
			)
			if cerr != nil {
				return "error", stepActionReturn, cerr
			}
			r.lastCompactedLeaf = r.store.LeafID()
			r.nextAttempt = modelOverflowRetry
			return "", stepActionRetry, nil
		}
	}
	if ctx.Err() != nil {
		streamRes.closeThinking(false)
		return acp.StopReasonCancelled, stepActionBreak, nil
	}
	if !outputPublished && isRetryableStreamError(err) && r.streamRetries < maxStreamRetries {
		// Discard this step's partial text / thinking / tool calls (nothing was
		// persisted yet) and retry the same step.
		r.streamRetries++
		waitDur := streamRetryDelay(err, r.streamRetries)
		r.s.emit(Event{Kind: EventStepReset, TurnID: r.turnID, MessageID: msgID})
		r.s.emit(Event{Kind: EventSystemNotice, TurnID: r.turnID, IsError: true, Text: fmt.Sprintf(
			"Model stream interrupted (%v); retrying in %s (%d/%d)…", err, waitDur.Round(time.Millisecond), r.streamRetries, maxStreamRetries)})
		if !sleepCtx(ctx, waitDur) {
			return acp.StopReasonCancelled, stepActionBreak, nil
		}
		r.nextAttempt = modelStreamRetry
		return "", stepActionRetry, nil
	}
	if !outputPublished && llm.ShouldFallback(err) && r.fallbackIdx < len(fallbacks) {
		var nextFB *FallbackEntry
		for r.fallbackIdx < len(fallbacks) {
			cand := fallbacks[r.fallbackIdx]
			r.fallbackIdx++
			if cand.Provider == nil || strings.TrimSpace(cand.Model) == "" {
				continue
			}
			key := cand.ProviderID + "\x00" + cand.Model
			if r.triedFallbacks[key] || (cand.ProviderID == tgt.providerID && cand.Model == tgt.model) {
				continue
			}
			r.triedFallbacks[key] = true
			cp := cand
			nextFB = &cp
			break
		}
		if nextFB != nil {
			r.activeFallback = nextFB
			r.streamRetries = 0
			r.s.mu.Lock()
			r.s.calibration = promptCalibration{}
			r.s.mu.Unlock()
			r.s.emit(Event{Kind: EventStepReset, TurnID: r.turnID, MessageID: msgID})
			r.s.emit(Event{Kind: EventSystemNotice, TurnID: r.turnID, Text: fmt.Sprintf(
				"Provider %s/%s unavailable (%v); failing over to %s/%s…",
				tgt.providerID, tgt.model, err, nextFB.ProviderID, nextFB.Model)})
			r.nextAttempt = modelStreamRetry
			return "", stepActionRetry, nil
		}
	}
	streamRes.closeThinking(false)
	return "error", stepActionReturn, err
}
