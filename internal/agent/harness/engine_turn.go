package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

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
	focusPaths := opts.FocusPaths
	images := opts.Images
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
	effort := s.reasoningEffort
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
	checks := verification{remote: s.host.IsRemote()}
	var background *pendingSummary

	var editedAnyFile bool
	defer func() {
		background.stop()
		checks.finish(s, turnID, s.runtimeConfig().EffectiveAutoVerify())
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
			if dec := s.currentHooks().RunEvent(ctx, "Stop", "", map[string]any{"turnId": turnID, "stopReason": stopReason, "edited": editedAnyFile}); dec.Feedback != "" {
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

	var stop permissionStop
	refuse := func(msgID string) (string, error) {
		reason := stop.reason.Load()
		reply := "I stopped after a permission denial. " + *reason
		if len(checks.files) > 0 {
			reply += "\nFiles changed so far: " + strings.Join(checks.files, ", ")
		}
		reply += "\nShould I skip this operation, or do you have another permitted approach in mind?"
		msg := llm.Message{Role: llm.RoleAssistant, Parts: []llm.ContentPart{{Type: "text", Text: reply}}}
		if _, err := store.Append(SessionNode{Kind: NodeMessage, Mode: s.Mode(), Message: &msg}); err != nil {
			return "error", err
		}
		s.emit(Event{Kind: EventTextDelta, TurnID: turnID, MessageID: msgID + "-denial", Text: reply})
		return acp.StopReasonRefusal, nil
	}

	if s.interactive {
		extraContext = append(extraContext, s.referenceContext(ctx, focusPaths, &stop)...)
		if ctx.Err() != nil {
			return acp.StopReasonCancelled, nil
		}
	}

	if stop.reason.Load() != nil {
		msg := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: userPrompt}}}
		if _, err := store.Append(SessionNode{Kind: NodeMessage, Mode: mode, Message: &msg, Task: &TaskState{Goal: trimmed}}); err != nil {
			return "error", err
		}
		return refuse(turnID)
	}

	// Wait for any in-flight background warmup so we reuse its cached memory
	// and repo map instead of duplicating ListFiles / git / file scans.
	s.waitWarmup(ctx)
	if ctx.Err() != nil {
		return acp.StopReasonCancelled, nil
	}

	// Parallelize turn-startup context discovery (project memory/skills +
	// single shared ListFiles -> concurrent RepoMap & RelatedFiles) so cold
	// turns avoid redundant directory walks and sequential I/O.
	cfgSnap := s.runtimeConfig()
	enableRepoMap := cfgSnap.EffectiveEnableRepoMap()
	keywordQuery := userPrompt
	if opts.KeywordQuery != "" {
		keywordQuery = opts.KeywordQuery
	}
	needRelated := s.promptVersion != "v1" && !strings.HasPrefix(trimmed, "/") && enableRepoMap && !s.host.IsRemote() && !opts.SkipRelatedFiles && shouldRunRelatedFiles(keywordQuery, focusPaths)
	needRepoMapBuild := enableRepoMap && s.cachedRepoMap() == ""

	var (
		pm          ProjectMemory
		sharedFiles []string
		relatedText string
		repoMap     string
	)
	if enableRepoMap && !needRepoMapBuild {
		repoMap = s.cachedRepoMap()
	}

	var prepWG sync.WaitGroup
	prepWG.Add(1)
	go func() {
		defer prepWG.Done()
		pm = s.ensureProjectMemory(ctx)
	}()
	if needRelated || needRepoMapBuild {
		prepWG.Add(1)
		go func() {
			defer prepWG.Done()
			if ws := s.host.Backend(); ws != nil {
				if listed, lerr := ws.ListFiles(ctx, s.host.WorkspaceRoot()); lerr == nil {
					sharedFiles = listed
				}
			}
		}()
	}
	prepWG.Wait()
	if ctx.Err() != nil {
		return acp.StopReasonCancelled, nil
	}
	if needRelated || needRepoMapBuild {
		var scanWG sync.WaitGroup
		if needRelated {
			scanWG.Add(1)
			go func() {
				defer scanWG.Done()
				relatedText = s.relatedFilesWithFiles(ctx, keywordQuery, focusPaths, sharedFiles)
			}()
		}
		if needRepoMapBuild {
			scanWG.Add(1)
			go func() {
				defer scanWG.Done()
				repoMap = s.ensureRepoMapWithFiles(ctx, sharedFiles)
			}()
		}
		scanWG.Wait()
	}
	if ctx.Err() != nil {
		return acp.StopReasonCancelled, nil
	}

	// Pin the branch's initial system section mode/autoVerify baseline on Turn 1
	// and emit any divergence (or active Goal/Loop state) in appended messages.
	mode, _, _, _, runtimeUpdate, nextRuntimeSig := s.pinAndComputeRuntimeUpdate(cfgSnap.EffectiveAutoVerify())

	// Assemble user message (context blocks + prompt text).
	var userParts []llm.ContentPart
	if s.promptVersion != "v1" && !strings.HasPrefix(trimmed, "/") {
		if !opts.SkipTaskGuide {
			if guide := taskGuide(mode, keywordQuery); guide != "" {
				userParts = append(userParts, llm.ContentPart{Type: "text", Text: guide})
			}
		}
		if !opts.SkipRelatedFiles && relatedText != "" {
			userParts = append(userParts, llm.ContentPart{Type: "text", Text: relatedText})
		}
	}
	for _, cb := range extraContext {
		if strings.TrimSpace(cb) != "" {
			userParts = append(userParts, llm.ContentPart{Type: "text", Text: cb})
		}
	}
	if runtimeUpdate != "" {
		userParts = append(userParts, llm.ContentPart{Type: "text", Text: runtimeUpdate})
	}
	// Place attached images BEFORE the user's prompt text so userPrompt remains
	// the final text part even after disk sanitization replaces images with
	// "[Attached image (...) omitted from session log]" placeholders.
	for _, img := range images {
		if img.Type == "image" && img.Data != "" {
			userParts = append(userParts, img)
		}
	}
	userParts = append(userParts, llm.ContentPart{Type: "text", Text: userPrompt})
	userMsg := llm.Message{Role: llm.RoleUser, Parts: userParts}
	if _, err := store.Append(SessionNode{
		Kind:     NodeMessage,
		Mode:     mode,
		Provider: providerID,
		Model:    model,
		Message:  &userMsg,
		Task:     &TaskState{Goal: trimmed},
	}); err != nil {
		return "error", fmt.Errorf("persist user message: %w", err)
	}
	if runtimeUpdate != "" {
		s.mu.Lock()
		s.lastEmittedRuntimeSig = nextRuntimeSig
		s.mu.Unlock()
	}

	doom := &DoomLoopDetector{}
	var (
		overflowRetries        int
		streamRetries          int
		emptyRetries           int
		stage2Compactions      int
		compactionNudged       bool
		omitRepoMapForOverflow bool
		llmCalls               int
		nextAttempt            modelRetry
		lastCompactedLeaf      string
	)
	stopReason = acp.StopReasonEndTurn

	// injectQueued persists queued steering / follow-up input as a user message
	// and resets loop guardrails so the agent starts fresh in the new direction.
	// If persisting fails, the batch is put back at the front of its queue so the
	// accepted input (text and context) stays recoverable via ClearQueues.
	injectQueued := func(kind string, msgs []QueuedInput) error {
		enriched := make([]QueuedInput, len(msgs))
		copy(enriched, msgs)
		if s.interactive {
			for i := range enriched {
				refs := s.referenceContext(ctx, enriched[i].Labels, &stop)
				if stop.reason.Load() != nil {
					s.requeueFront(kind, msgs)
					return nil
				}
				if len(refs) > 0 {
					merged := make([]string, 0, len(enriched[i].ExtraContext)+len(refs))
					merged = append(merged, enriched[i].ExtraContext...)
					merged = append(merged, refs...)
					enriched[i].ExtraContext = merged
				}
			}
		}
		if err := ctx.Err(); err != nil {
			s.requeueFront(kind, msgs)
			return err
		}
		m := queuedUserMessage(enriched)
		var instructions []string
		for _, in := range msgs {
			instructions = append(instructions, in.Text)
		}
		task := &TaskState{Steering: strings.Join(instructions, "\n")}
		if kind == queueKindFollowUp {
			task.Goal, task.Steering = task.Steering, ""
		}
		if _, err := store.Append(SessionNode{Kind: NodeMessage, Mode: mode, Provider: providerID, Model: model, Message: &m, Task: task}); err != nil {
			s.requeueFront(kind, msgs)
			return fmt.Errorf("persist %s message: %w", kind, err)
		}
		for _, in := range msgs {
			s.emit(Event{Kind: EventUserMessageInjected, TurnID: turnID, SystemKind: kind, Text: in.Text, Labels: in.Labels})
		}
		doom.Reset()
		s.mu.Lock()
		if s.goalState != nil && kind == queueKindSteering {
			s.goalState.NoProgressCount = 0
		}
		s.mu.Unlock()
		return nil
	}

	// Like Pi's agent loop there is no implicit step ceiling: the turn runs until
	// the model stops calling tools, the user cancels or steers, a semantic loop
	// guardrail fires, or an optional maxStepsPerTurn / maxCostUSDPerTurn budget
	// is reached. Mid-run user input is accepted via Steer / FollowUp.
	s.openQueue()
	defer s.closeQueue()
	s.turnCostNano.Store(0)
	fallbackIdx := 0
	var activeFallback *FallbackEntry
	triedFallbacks := map[string]bool{providerID + "\x00" + model: true}
	var prefixCache promptPrefixCache

turnLoop:
	for step := 1; ; step++ {
		if err := ctx.Err(); err != nil {
			stopReason = acp.StopReasonCancelled
			break
		}

		s.mu.Lock()
		mode = s.mode
		effort = s.reasoningEffort
		modelInfo = s.modelInfo
		providerCfg := s.providerCfg
		fallbacks := append([]FallbackEntry(nil), s.fallbacks...)
		pinnedCutoff := s.microCompactCutoff
		calibration := s.calibration
		s.mu.Unlock()
		cfgSnap = s.runtimeConfig()
		stepProvider := provider
		stepProviderID := providerID
		stepModel := model
		stepProviderCfg := providerCfg
		stepModelInfo := modelInfo
		if activeFallback != nil && activeFallback.Provider != nil {
			stepProvider = activeFallback.Provider
			stepProviderID = activeFallback.ProviderID
			stepModel = activeFallback.Model
			stepProviderCfg = activeFallback.ProviderCfg
			stepModelInfo = llm.ResolveModelInfoWithOverrides(stepModel, stepProviderCfg, 0, 0)
		}

		autoCompactOn := cfgSnap.EffectiveAutoCompact()
		compactRatio := cfgSnap.EffectiveCompactionThreshold()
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
		for steer := s.drainSteering(); len(steer) > 0; steer = s.drainSteering() {
			if err := injectQueued(queueKindSteering, steer); err != nil {
				if ctx.Err() != nil {
					stopReason = acp.StopReasonCancelled
					break turnLoop
				}
				return "error", err
			}
			if stop.reason.Load() != nil {
				return refuse(turnID)
			}
		}

		if cfgSnap.EffectiveEnableRepoMap() && repoMap == "" && !omitRepoMapForOverflow {
			repoMap = s.ensureRepoMap(ctx)
		}

		if s.mcpMgr != nil {
			s.mcpMgr.LockToolPrefix()
		}
		var sysSections []llm.SystemSection
		var toolSpecs []llm.ToolSpec
		var prefixTokens int
		var err error
		mode, sysSections, toolSpecs, prefixTokens, err = s.syncTurnLoopPrefixAndRuntime(
			store, &prefixCache, cfgSnap, stepModelInfo, stepProviderID, stepModel, pm, repoMap,
		)
		if err != nil {
			return "error", err
		}
		if background != nil && (!cfgSnap.BackgroundCompaction || cfgSnap.MaxCostUSDPerTurn > 0 || !autoCompactOn) {
			background.stop()
			background = nil
		}
		history, historyTokens, historyTotal := store.ActiveMessagesView()
		effBudget, effMaxOut := effectiveBudgets(stepModelInfo)
		req := llm.StreamRequest{
			Model:           stepModel,
			SystemSections:  sysSections,
			Tools:           toolSpecs,
			MaxOutputTokens: effMaxOut,
			ReasoningEffort: effort,
			SessionAffinity: store.SessionID(),
			CacheTTL:        cfgSnap.EffectivePromptCacheTTL(stepProviderCfg),
			MessageCacheTTL: s.effectiveMessageCacheTTL(cfgSnap, stepProviderCfg),
		}
		reqMsgs, reqMsgTokens, reqMsgTotal, _ := MicroCompactUpToWithTokens(history, historyTokens, historyTotal, pinnedCutoff)
		req.Messages = reqMsgs

		threshold := int(float64(effBudget) * compactRatio)
		var estimated int
		summaryTried := false
		for {
			estimated = prefixTokens + reqMsgTotal
			if autoCompactOn && threshold > 0 && calibration.estimate(req, estimated) > threshold && len(history) >= 4 {
				candidateCutoff := len(history) - microCompactKeepTail
				// If the recent window alone exceeds half the threshold, protect
				// the last two exchanges and try trimming older outputs first.
				if len(history) > microCompactKeepTail {
					tailTokens := 0
					for i := len(history) - 1; i >= candidateCutoff; i-- {
						tailTokens += historyTokens[i]
						if tailTokens > threshold/2 {
							candidateCutoff = min(i+1, len(history)-4)
							break
						}
					}
				}
				prunedEnough := false
				if candidateCutoff > pinnedCutoff {
					reqMsgTokens, reqMsgTotal, estimated, prunedEnough = s.pruneRequestWithTokens(turnID, &req, reqMsgTokens, reqMsgTotal, prefixTokens, candidateCutoff, estimated, threshold)
					if prunedEnough {
						pinnedCutoff = candidateCutoff
						calibration = promptCalibration{}
						doom.NoteContextChanged()
					}
				}

				// Keep at most one proactive summary call per model step, even
				// if the user adds more input while that summary is streaming.
				if !prunedEnough && !summaryTried && store.LeafID() != lastCompactedLeaf {
					summaryTried = true
					prefixCtx := &compactionPrefixContext{
						SystemSections:     req.SystemSections,
						Tools:              req.Tools,
						SessionAffinity:    req.SessionAffinity,
						CacheTTL:           req.CacheTTL,
						MessageCacheTTL:    req.MessageCacheTTL,
						MicroCompactCutoff: pinnedCutoff,
					}
					_, err := s.compactPreparedWithContext(ctx, "", true, false, background, stepProvider, stepModel, stepModelInfo, prefixCtx)
					background = nil
					if errors.Is(err, context.Canceled) || ctx.Err() != nil {
						stopReason = acp.StopReasonCancelled
						break turnLoop
					}
					if err == nil {
						stage2Compactions++
						calibration = promptCalibration{}
						doom.NoteContextChanged()
						pinnedCutoff = 0
						// Establish clean prefix baseline for the compacted branch while keeping repoMap pinned.
						mode, sysSections, toolSpecs, prefixTokens, err = s.syncTurnLoopPrefixAndRuntime(
							store, &prefixCache, cfgSnap, stepModelInfo, stepProviderID, stepModel, pm, repoMap,
						)
						if err != nil {
							return "error", err
						}
						lastCompactedLeaf = store.LeafID()
						req.SystemSections = sysSections
						req.Tools = toolSpecs
						history, historyTokens, historyTotal = store.ActiveMessagesView()
						req.Messages = history
						reqMsgTokens, reqMsgTotal = historyTokens, historyTotal
						estimated = prefixTokens + reqMsgTotal
					}
				}
			}

			// A summary call can consume the remaining budget. Check before
			// accepting more steering into the model-facing history.
			if maxCost := s.effectiveMaxCostUSD(); s.costBudgetExceeded(maxCost) {
				s.emit(Event{Kind: EventSystemNotice, TurnID: turnID, Text: fmt.Sprintf("Turn paused: reached maxCostUSDPerTurn budget ($%.2f).", maxCost)})
				stopReason = acp.StopReasonMaxTurnRequests
				break turnLoop
			}
			if stage2Compactions >= compactThrashHaltAt {
				s.emit(Event{Kind: EventSystemNotice, TurnID: turnID, SystemKind: "compaction", IsError: true, Text: fmt.Sprintf(
					"Turn paused: context was fully compacted %d times in this turn without converging. Review progress and send a follow-up prompt to continue.", stage2Compactions)})
				stopReason = acp.StopReasonMaxTurnRequests
				break turnLoop
			}

			historyChanged := false
			if stage2Compactions >= compactThrashNudgeAt && !compactionNudged {
				compactionNudged = true
				nudge := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: fmt.Sprintf(
					"Harness notice: the conversation context has been compacted %d times during this request. Converge now: summarize what is done, finish the remaining essential work with minimal additional reading, or ask the user to narrow the scope.", stage2Compactions)}}}
				if _, err := store.Append(SessionNode{Kind: NodeMessage, Mode: mode, Message: &nudge}); err != nil {
					return "error", fmt.Errorf("persist compaction notice: %w", err)
				}
				historyChanged = true
				s.emit(Event{Kind: EventSystemNotice, TurnID: turnID, SystemKind: "compaction", Text: "Context compacted repeatedly this turn; asked the agent to converge."})
			}

			for steer := s.drainSteering(); len(steer) > 0; steer = s.drainSteering() {
				if err := injectQueued(queueKindSteering, steer); err != nil {
					if ctx.Err() != nil {
						stopReason = acp.StopReasonCancelled
						break turnLoop
					}
					return "error", err
				}
				if stop.reason.Load() != nil {
					return refuse(turnID)
				}
				historyChanged = true
			}
			if !historyChanged {
				break
			}
			history, historyTokens, historyTotal = store.ActiveMessagesView()
			reqMsgs, reqMsgTokens, reqMsgTotal, _ = MicroCompactUpToWithTokens(history, historyTokens, historyTotal, pinnedCutoff)
			req.Messages = reqMsgs
		}

		if ctx.Err() != nil {
			stopReason = acp.StopReasonCancelled
			break
		}
		// Estimates guide proactive compaction. The provider decides whether
		// its encoded request fits and can trigger bounded overflow recovery.

		llmCalls++
		msgID := fmt.Sprintf("%s-step-%d", turnID, llmCalls)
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
					s.emit(Event{Kind: EventThinkingDone, TurnID: turnID, MessageID: msgID, Redacted: true})
				}
				return
			}
			var durMs int64
			if !thinkingStarted.IsZero() {
				durMs = time.Since(thinkingStarted).Milliseconds()
			}
			thinkingStarted = time.Time{}
			thinkingOpen = false
			s.emit(Event{
				Kind:       EventThinkingDone,
				TurnID:     turnID,
				MessageID:  msgID,
				DurationMs: durMs,
				Redacted:   redacted,
			})
		}

		outputPublished := false
		if background == nil && cfgSnap.BackgroundCompaction && autoCompactOn && cfgSnap.MaxCostUSDPerTurn == 0 &&
			len(history) >= 4 && estimated >= threshold*4/5 && estimated < threshold {
			prefixCtx := &compactionPrefixContext{
				SystemSections:     req.SystemSections,
				Tools:              req.Tools,
				SessionAffinity:    req.SessionAffinity,
				CacheTTL:           req.CacheTTL,
				MessageCacheTTL:    req.MessageCacheTTL,
				MicroCompactCutoff: pinnedCutoff,
			}
			background = s.prepareSummaryWithPrefix(ctx, stepProvider, stepModel, stepModelInfo, store, history, prefixCtx)
		}
		if stepModelInfo.ContextWindow > 0 && (stepModelInfo.ContextWindow >= 65536 || len(req.Messages) > 1) {
			actualEst := calibration.estimate(req, estimated)
			if actualEst+req.MaxOutputTokens > stepModelInfo.ContextWindow {
				room := stepModelInfo.ContextWindow - actualEst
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
		s.recordModelRequest(estimated, nextAttempt)
		nextAttempt = modelInitial
		// Measure each model request separately, excluding tools and user waits.
		streamStart := time.Now()
		var estimate llm.TokenEstimate
		emitDelta := func(kind EventKind, text string) {
			estimate.Add(text)
			var rate float64
			if elapsed := time.Since(streamStart); elapsed >= 250*time.Millisecond {
				rate = float64(estimate.Tokens()) / elapsed.Seconds()
			}
			s.emit(Event{Kind: kind, TurnID: turnID, MessageID: msgID, Text: text, OutputTokensPerSecond: rate})
		}
		usage, stepStop, err := stepProvider.Stream(ctx, req, func(ev llm.StreamEvent) {
			switch ev.Kind {
			case llm.EventThinkingStart:
				if !thinkingOpen {
					thinkingOpen = true
					thinkingStarted = time.Now()
					s.emit(Event{Kind: EventThinkingStart, TurnID: turnID, MessageID: msgID})
				}
			case llm.EventTextDelta:
				if ev.Signature != "" {
					textSig = ev.Signature
				}
				if ev.Text != "" {
					if s.streamOutput != StreamResettable {
						outputPublished = true
					}
					closeThinking(false)
					textBuf.WriteString(ev.Text)
					emitDelta(EventTextDelta, ev.Text)
				}
			case llm.EventThinkingDelta:
				// Deltas are for live display only; persistence uses EventThinkingBlockDone.
				if ev.Text != "" {
					if s.streamOutput == StreamAppendTextAndThinking {
						outputPublished = true
					}
					if !thinkingOpen {
						thinkingOpen = true
						thinkingStarted = time.Now()
						s.emit(Event{Kind: EventThinkingStart, TurnID: turnID, MessageID: msgID})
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
				if s.streamOutput != StreamAppendTextAndThinking {
					s.emitToolStart(turnID, msgID, ev.ToolCallID, ev.ToolName)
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
		s.turnCostNano.Add(usage.EstimatedCostNano)
		if err != nil || len(orderedParts) == 0 && textBuf.Len() == 0 {
			s.persistAdditionalUsage("attempt", usage)
		}
		estimatedPrompt := 0
		if usage != (llm.Usage{}) || err == nil && (len(orderedParts) > 0 || textBuf.Len() > 0) {
			promptTokens := 0
			if err == nil {
				promptTokens = usage.TotalPromptTokens()
				if promptTokens > 0 {
					s.mu.Lock()
					s.calibration = newPromptCalibration(req, estimated, promptTokens)
					s.mu.Unlock()
				} else {
					// Display an estimate without adding it to billed token totals.
					promptTokens = estimated
					estimatedPrompt = estimated
				}
			}
			s.recordUsageForModel(usage, promptTokens, estimatedPrompt > 0, stepModel, stepProviderCfg, stepModelInfo, elapsed)
		}
		if err != nil {
			if errors.Is(err, context.Canceled) || ctx.Err() != nil {
				closeThinking(false)
				stopReason = acp.StopReasonCancelled
				break
			}
			if !outputPublished && errors.Is(err, llm.ErrContextOverflow) && overflowRetries < 2 && len(req.Messages) >= 2 {
				if s.costBudgetExceeded(s.effectiveMaxCostUSD()) {
					s.emit(Event{Kind: EventSystemNotice, TurnID: turnID, Text: "Turn paused: reached maxCostUSDPerTurn before overflow recovery."})
					stopReason = acp.StopReasonMaxTurnRequests
					break
				}
				overflowRetries++
				forceFull := overflowRetries >= 2
				s.emit(Event{Kind: EventStepReset, TurnID: turnID, MessageID: msgID})
				s.emit(Event{Kind: EventSystemNotice, SystemKind: "compaction", Text: "Context window exceeded; running emergency structured compaction and retrying…"})
				background.stop()
				background = nil
				leaf := store.LeafID()
				if _, cerr := s.compactPreparedWithContext(ctx, "", true, forceFull, nil, stepProvider, stepModel, stepModelInfo, nil); cerr == nil && leaf != store.LeafID() {
					stage2Compactions++
					doom.NoteContextChanged()
					repoMap = ""
					omitRepoMapForOverflow = true
					mode, _, _, _, cerr = s.syncTurnLoopPrefixAndRuntime(
						store, &prefixCache, cfgSnap, stepModelInfo, stepProviderID, stepModel, pm, repoMap,
					)
					if cerr != nil {
						return "error", cerr
					}
					lastCompactedLeaf = store.LeafID()
					nextAttempt = modelOverflowRetry
					step--
					continue
				}
			}
			if ctx.Err() != nil {
				closeThinking(false)
				stopReason = acp.StopReasonCancelled
				break
			}
			if !outputPublished && isRetryableStreamError(err) && streamRetries < maxStreamRetries {
				// Discard this step's partial text / thinking / tool calls (nothing was
				// persisted yet) and retry the same step.
				streamRetries++
				waitDur := streamRetryDelay(err, streamRetries)
				s.emit(Event{Kind: EventStepReset, TurnID: turnID, MessageID: msgID})
				s.emit(Event{Kind: EventSystemNotice, TurnID: turnID, IsError: true, Text: fmt.Sprintf(
					"Model stream interrupted (%v); retrying in %s (%d/%d)…", err, waitDur.Round(time.Millisecond), streamRetries, maxStreamRetries)})
				if !sleepCtx(ctx, waitDur) {
					stopReason = acp.StopReasonCancelled
					break
				}
				nextAttempt = modelStreamRetry
				step--
				continue
			}
			if !outputPublished && llm.ShouldFallback(err) && fallbackIdx < len(fallbacks) {
				var nextFB *FallbackEntry
				for fallbackIdx < len(fallbacks) {
					cand := fallbacks[fallbackIdx]
					fallbackIdx++
					if cand.Provider == nil || strings.TrimSpace(cand.Model) == "" {
						continue
					}
					key := cand.ProviderID + "\x00" + cand.Model
					if triedFallbacks[key] || (cand.ProviderID == stepProviderID && cand.Model == stepModel) {
						continue
					}
					triedFallbacks[key] = true
					cp := cand
					nextFB = &cp
					break
				}
				if nextFB != nil {
					activeFallback = nextFB
					streamRetries = 0
					s.mu.Lock()
					s.calibration = promptCalibration{}
					s.mu.Unlock()
					s.emit(Event{Kind: EventStepReset, TurnID: turnID, MessageID: msgID})
					s.emit(Event{Kind: EventSystemNotice, TurnID: turnID, Text: fmt.Sprintf(
						"Provider %s/%s unavailable (%v); failing over to %s/%s…",
						stepProviderID, stepModel, err, nextFB.ProviderID, nextFB.Model)})
					nextAttempt = modelStreamRetry
					step--
					continue
				}
			}
			closeThinking(false)
			return "error", err
		}
		closeThinking(false)
		flushTextPart()
		if len(orderedParts) == 0 && len(pendingCalls) == 0 {
			if !outputPublished && emptyRetries < 1 {
				emptyRetries++
				nextAttempt = modelEmptyRetry
				s.emit(Event{Kind: EventStepReset, TurnID: turnID, MessageID: msgID})
				step--
				continue
			}
			return "error", llm.ErrEmptyResponse
		}
		streamRetries = 0
		emptyRetries = 0

		// The user may have changed mode while the response streamed.
		mode = s.Mode()
		// Persist assistant message node preserving exact stream block order.
		aParts := orderedParts
		if len(aParts) > 0 {
			aMsg := llm.Message{Role: llm.RoleAssistant, Parts: aParts}
			uCopy := usage
			if _, err := store.Append(SessionNode{
				Kind:                  NodeMessage,
				Mode:                  mode,
				Provider:              stepProviderID,
				Model:                 stepModel,
				Message:               &aMsg,
				Usage:                 &uCopy,
				EstimatedPromptTokens: estimatedPrompt,
			}); err != nil {
				// Never execute tool calls whose tool_use was not persisted: history would be corrupt.
				return "error", fmt.Errorf("persist assistant message: %w", err)
			}
		}

		// If model finished without calling tools, run verification nudge check before completing.
		if len(pendingCalls) == 0 {
			// A steering message that arrived while the model was answering takes
			// priority; the loop top applies the budget gate and delivers it.
			if s.hasSteering() {
				continue
			}
			var advice string
			if s.interactive && config.IsWritableMode(mode) && mapStopReason(stepStop) == acp.StopReasonEndTurn && ctx.Err() == nil {
				advice = checks.reminder(ctx, s, s.runtimeConfig().EffectiveAutoVerify())
			}
			if advice != "" {
				reminder := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: advice}}}
				if _, err := store.Append(SessionNode{Kind: NodeMessage, Mode: mode, Message: &reminder}); err != nil {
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
				checks.finish(s, turnID, s.runtimeConfig().EffectiveAutoVerify())
				background.stop()
				background = nil
				checks = verification{remote: s.host.IsRemote()}
				if err := injectQueued(kind, msgs); err != nil {
					if ctx.Err() != nil {
						stopReason = acp.StopReasonCancelled
						break turnLoop
					}
					return "error", err
				}
				if stop.reason.Load() != nil {
					return refuse(turnID)
				}
				// A follow-up is a new user request: per-request budgets restart.
				overflowRetries = 0
				step = 0
				s.turnCostNano.Store(0)
				stage2Compactions = 0
				compactionNudged = false
				continue
			}
			stopReason = mapStopReason(stepStop)
			break
		}

		// ACP cannot retract speculative cards. Announce only committed calls.
		if s.streamOutput == StreamAppendTextAndThinking {
			for _, call := range pendingCalls {
				s.emitToolStart(turnID, msgID, call.ToolCallID, call.ToolName)
			}
		}
		// Execute tool calls: parallel for pure read-only batches, strictly serial for mutations.
		results, doomHalt, doomNotice, stepEdited := s.executeToolBatch(ctx, turnID, *cfgSnap, pendingCalls, argErrs, doom, &checks, &stop)
		if stepEdited {
			editedAnyFile = true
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
		if _, err := store.Append(SessionNode{Kind: NodeMessage, Mode: s.Mode(), Message: &toolMsg, Task: checks.snapshot()}); err != nil {
			return "error", fmt.Errorf("persist tool results: %w", err)
		}
		if pendingRuntimeSig != "" {
			s.mu.Lock()
			s.lastEmittedRuntimeSig = pendingRuntimeSig
			s.mu.Unlock()
		}

		if stop.reason.Load() != nil && ctx.Err() == nil {
			return refuse(msgID)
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
