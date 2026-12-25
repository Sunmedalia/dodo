package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"dodo/internal/acp"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
)

type stepAction uint8

const (
	stepActionContinue stepAction = iota
	stepActionRetry
	stepActionBreak
	stepActionReturn
)

type stepTarget struct {
	provider    llm.Provider
	providerID  string
	model       string
	providerCfg config.LLMProviderConfig
	modelInfo   llm.ModelInfo
	effort      string
}

type preparedStep struct {
	req          llm.StreamRequest
	history      []llm.Message
	estimated    int
	threshold    int
	pinnedCutoff int
	calibration  promptCalibration
	stopReason   string
	action       stepAction
	err          error
}

type turnRunner struct {
	s          *Session
	store      *SessionStore
	turnID     string
	provider   llm.Provider
	providerID string
	model      string
	mode       string

	pm          ProjectMemory
	repoMap     string
	checks      verification
	background  *pendingSummary
	stop        permissionStop
	doom        *DoomLoopDetector
	prefixCache promptPrefixCache

	editedAnyFile          bool
	overflowRetries        int
	streamRetries          int
	emptyRetries           int
	stage2Compactions      int
	compactionNudged       bool
	omitRepoMapForOverflow bool
	llmCalls               int
	nextAttempt            modelRetry
	lastCompactedLeaf      string

	fallbackIdx    int
	activeFallback *FallbackEntry
	triedFallbacks map[string]bool
}

func (r *turnRunner) refuse(msgID string) (string, error) {
	reason := r.stop.reason.Load()
	reply := "I stopped after a permission denial. " + *reason
	if len(r.checks.files) > 0 {
		reply += "\nFiles changed so far: " + strings.Join(r.checks.files, ", ")
	}
	reply += "\nShould I skip this operation, or do you have another permitted approach in mind?"
	msg := llm.Message{Role: llm.RoleAssistant, Parts: []llm.ContentPart{{Type: "text", Text: reply}}}
	if _, err := r.store.Append(SessionNode{Kind: NodeMessage, Mode: r.s.Mode(), Message: &msg}); err != nil {
		return "error", err
	}
	r.s.emit(Event{Kind: EventTextDelta, TurnID: r.turnID, MessageID: msgID + "-denial", Text: reply})
	return acp.StopReasonRefusal, nil
}

func (r *turnRunner) prepareInitialMessage(ctx context.Context, userPrompt, trimmed string, extraContext []string, opts PromptOptions) (string, bool, error) {
	focusPaths := opts.FocusPaths
	images := opts.Images

	if r.s.interactive {
		extraContext = append(extraContext, r.s.referenceContext(ctx, focusPaths, &r.stop)...)
		if ctx.Err() != nil {
			return acp.StopReasonCancelled, true, nil
		}
	}

	if r.stop.reason.Load() != nil {
		msg := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: userPrompt}}}
		if _, err := r.store.Append(SessionNode{Kind: NodeMessage, Mode: r.mode, Message: &msg, Task: &TaskState{Goal: trimmed}}); err != nil {
			return "error", true, err
		}
		reason, err := r.refuse(r.turnID)
		return reason, true, err
	}

	// Wait for any in-flight background warmup so we reuse its cached memory
	// and repo map instead of duplicating ListFiles / git / file scans.
	r.s.waitWarmup(ctx)
	if ctx.Err() != nil {
		return acp.StopReasonCancelled, true, nil
	}

	// Parallelize turn-startup context discovery (project memory/skills +
	// single shared ListFiles -> concurrent RepoMap & RelatedFiles) so cold
	// turns avoid redundant directory walks and sequential I/O.
	cfgSnap := r.s.runtimeConfig()
	enableRepoMap := cfgSnap.EffectiveEnableRepoMap()
	keywordQuery := userPrompt
	if opts.KeywordQuery != "" {
		keywordQuery = opts.KeywordQuery
	}
	needRelated := r.s.promptVersion != "v1" && !strings.HasPrefix(trimmed, "/") && enableRepoMap && !r.s.host.IsRemote() && !opts.SkipRelatedFiles && shouldRunRelatedFiles(keywordQuery, focusPaths)
	needRepoMapBuild := enableRepoMap && r.s.cachedRepoMap() == ""

	var (
		sharedFiles []string
		relatedText string
	)
	if enableRepoMap && !needRepoMapBuild {
		r.repoMap = r.s.cachedRepoMap()
	}

	var prepWG sync.WaitGroup
	prepWG.Add(1)
	go func() {
		defer prepWG.Done()
		r.pm = r.s.ensureProjectMemory(ctx)
	}()
	if needRelated || needRepoMapBuild {
		prepWG.Add(1)
		go func() {
			defer prepWG.Done()
			if ws := r.s.host.Backend(); ws != nil {
				if listed, lerr := ws.ListFiles(ctx, r.s.host.WorkspaceRoot()); lerr == nil {
					sharedFiles = listed
				}
			}
		}()
	}
	prepWG.Wait()
	if ctx.Err() != nil {
		return acp.StopReasonCancelled, true, nil
	}
	if needRelated || needRepoMapBuild {
		var scanWG sync.WaitGroup
		if needRelated {
			scanWG.Add(1)
			go func() {
				defer scanWG.Done()
				relatedText = r.s.relatedFilesWithFiles(ctx, keywordQuery, focusPaths, sharedFiles)
			}()
		}
		if needRepoMapBuild {
			scanWG.Add(1)
			go func() {
				defer scanWG.Done()
				r.repoMap = r.s.ensureRepoMapWithFiles(ctx, sharedFiles)
			}()
		}
		scanWG.Wait()
	}
	if ctx.Err() != nil {
		return acp.StopReasonCancelled, true, nil
	}

	// Pin the branch's initial system section mode/autoVerify baseline on Turn 1
	// and emit any divergence (or active Goal/Loop state) in appended messages.
	var runtimeUpdate, nextRuntimeSig string
	r.mode, _, _, _, runtimeUpdate, nextRuntimeSig = r.s.pinAndComputeRuntimeUpdate(cfgSnap.EffectiveAutoVerify())

	// Assemble user message (context blocks + prompt text).
	var userParts []llm.ContentPart
	if r.s.promptVersion != "v1" && !strings.HasPrefix(trimmed, "/") {
		if !opts.SkipTaskGuide {
			if guide := taskGuide(r.mode, keywordQuery); guide != "" {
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
	if _, err := r.store.Append(SessionNode{
		Kind:     NodeMessage,
		Mode:     r.mode,
		Provider: r.providerID,
		Model:    r.model,
		Message:  &userMsg,
		Task:     &TaskState{Goal: trimmed},
	}); err != nil {
		return "error", true, fmt.Errorf("persist user message: %w", err)
	}
	if runtimeUpdate != "" {
		r.s.mu.Lock()
		r.s.lastEmittedRuntimeSig = nextRuntimeSig
		r.s.mu.Unlock()
	}
	return "", false, nil
}

// injectQueued persists queued steering / follow-up input as a user message
// and resets loop guardrails so the agent starts fresh in the new direction.
// If persisting fails, the batch is put back at the front of its queue so the
// accepted input (text and context) stays recoverable via ClearQueues.
func (r *turnRunner) injectQueued(ctx context.Context, kind string, msgs []QueuedInput) error {
	enriched := make([]QueuedInput, len(msgs))
	copy(enriched, msgs)
	if r.s.interactive {
		for i := range enriched {
			refs := r.s.referenceContext(ctx, enriched[i].Labels, &r.stop)
			if r.stop.reason.Load() != nil {
				r.s.requeueFront(kind, msgs)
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
		r.s.requeueFront(kind, msgs)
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
	if _, err := r.store.Append(SessionNode{Kind: NodeMessage, Mode: r.mode, Provider: r.providerID, Model: r.model, Message: &m, Task: task}); err != nil {
		r.s.requeueFront(kind, msgs)
		return fmt.Errorf("persist %s message: %w", kind, err)
	}
	for _, in := range msgs {
		r.s.emit(Event{Kind: EventUserMessageInjected, TurnID: r.turnID, SystemKind: kind, Text: in.Text, Labels: in.Labels})
	}
	r.doom.Reset()
	r.s.mu.Lock()
	if r.s.goalState != nil && kind == queueKindSteering {
		r.s.goalState.NoProgressCount = 0
	}
	r.s.mu.Unlock()
	return nil
}

func (r *turnRunner) drainSteering(ctx context.Context) (injected bool, stopReason string, action stepAction, err error) {
	for steer := r.s.drainSteering(); len(steer) > 0; steer = r.s.drainSteering() {
		if err := r.injectQueued(ctx, queueKindSteering, steer); err != nil {
			if ctx.Err() != nil {
				return injected, acp.StopReasonCancelled, stepActionBreak, nil
			}
			return injected, "error", stepActionReturn, err
		}
		if r.stop.reason.Load() != nil {
			reason, err := r.refuse(r.turnID)
			return injected, reason, stepActionReturn, err
		}
		injected = true
	}
	return injected, "", stepActionContinue, nil
}

func (r *turnRunner) prepareStepRequest(ctx context.Context, cfgSnap *config.NativeAgentConfig, tgt stepTarget, pinnedCutoff int, calibration promptCalibration) preparedStep {
	autoCompactOn := cfgSnap.EffectiveAutoCompact()
	compactRatio := cfgSnap.EffectiveCompactionThreshold()

	if cfgSnap.EffectiveEnableRepoMap() && r.repoMap == "" && !r.omitRepoMapForOverflow {
		r.repoMap = r.s.ensureRepoMap(ctx)
	}

	if r.s.mcpMgr != nil {
		r.s.mcpMgr.LockToolPrefix()
	}
	var sysSections []llm.SystemSection
	var toolSpecs []llm.ToolSpec
	var prefixTokens int
	var err error
	r.mode, sysSections, toolSpecs, prefixTokens, err = r.s.syncTurnLoopPrefixAndRuntime(
		r.store, &r.prefixCache, cfgSnap, tgt.modelInfo, tgt.providerID, tgt.model, r.pm, r.repoMap,
	)
	if err != nil {
		return preparedStep{stopReason: "error", action: stepActionReturn, err: err}
	}
	if r.background != nil && (!cfgSnap.BackgroundCompaction || cfgSnap.MaxCostUSDPerTurn > 0 || !autoCompactOn) {
		r.background.stop()
		r.background = nil
	}
	history, historyTokens, historyTotal := r.store.ActiveMessagesView()
	effBudget, effMaxOut := effectiveBudgets(tgt.modelInfo)
	req := llm.StreamRequest{
		Model:           tgt.model,
		SystemSections:  sysSections,
		Tools:           toolSpecs,
		MaxOutputTokens: effMaxOut,
		ReasoningEffort: tgt.effort,
		SessionAffinity: r.store.SessionID(),
		CacheTTL:        cfgSnap.EffectivePromptCacheTTL(tgt.providerCfg),
		MessageCacheTTL: r.s.effectiveMessageCacheTTL(cfgSnap, tgt.providerCfg),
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
				reqMsgTokens, reqMsgTotal, estimated, prunedEnough = r.s.pruneRequestWithTokens(r.turnID, &req, reqMsgTokens, reqMsgTotal, prefixTokens, candidateCutoff, estimated, threshold)
				if prunedEnough {
					pinnedCutoff = candidateCutoff
					calibration = promptCalibration{}
					r.doom.NoteContextChanged()
				}
			}

			// Keep at most one proactive summary call per model step, even
			// if the user adds more input while that summary is streaming.
			if !prunedEnough && !summaryTried && r.store.LeafID() != r.lastCompactedLeaf {
				summaryTried = true
				prefixCtx := &compactionPrefixContext{
					SystemSections:     req.SystemSections,
					Tools:              req.Tools,
					SessionAffinity:    req.SessionAffinity,
					CacheTTL:           req.CacheTTL,
					MessageCacheTTL:    req.MessageCacheTTL,
					MicroCompactCutoff: pinnedCutoff,
				}
				_, err := r.s.compactPreparedWithContext(ctx, "", true, false, r.background, tgt.provider, tgt.model, tgt.modelInfo, prefixCtx)
				r.background = nil
				if errors.Is(err, context.Canceled) || ctx.Err() != nil {
					return preparedStep{stopReason: acp.StopReasonCancelled, action: stepActionBreak}
				}
				if err == nil {
					r.stage2Compactions++
					calibration = promptCalibration{}
					r.doom.NoteContextChanged()
					pinnedCutoff = 0
					// Establish clean prefix baseline for the compacted branch while keeping repoMap pinned.
					r.mode, sysSections, toolSpecs, prefixTokens, err = r.s.syncTurnLoopPrefixAndRuntime(
						r.store, &r.prefixCache, cfgSnap, tgt.modelInfo, tgt.providerID, tgt.model, r.pm, r.repoMap,
					)
					if err != nil {
						return preparedStep{stopReason: "error", action: stepActionReturn, err: err}
					}
					r.lastCompactedLeaf = r.store.LeafID()
					req.SystemSections = sysSections
					req.Tools = toolSpecs
					history, historyTokens, historyTotal = r.store.ActiveMessagesView()
					req.Messages = history
					reqMsgTokens, reqMsgTotal = historyTokens, historyTotal
					estimated = prefixTokens + reqMsgTotal
				}
			}
		}

		// A summary call can consume the remaining budget. Check before
		// accepting more steering into the model-facing history.
		if maxCost := r.s.effectiveMaxCostUSD(); r.s.costBudgetExceeded(maxCost) {
			r.s.emit(Event{Kind: EventSystemNotice, TurnID: r.turnID, Text: fmt.Sprintf("Turn paused: reached maxCostUSDPerTurn budget ($%.2f).", maxCost)})
			return preparedStep{stopReason: acp.StopReasonMaxTurnRequests, action: stepActionBreak}
		}
		if r.stage2Compactions >= compactThrashHaltAt {
			r.s.emit(Event{Kind: EventSystemNotice, TurnID: r.turnID, SystemKind: "compaction", IsError: true, Text: fmt.Sprintf(
				"Turn paused: context was fully compacted %d times in this turn without converging. Review progress and send a follow-up prompt to continue.", r.stage2Compactions)})
			return preparedStep{stopReason: acp.StopReasonMaxTurnRequests, action: stepActionBreak}
		}

		historyChanged := false
		if r.stage2Compactions >= compactThrashNudgeAt && !r.compactionNudged {
			r.compactionNudged = true
			nudge := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: fmt.Sprintf(
				"Harness notice: the conversation context has been compacted %d times during this request. Converge now: summarize what is done, finish the remaining essential work with minimal additional reading, or ask the user to narrow the scope.", r.stage2Compactions)}}}
			if _, err := r.store.Append(SessionNode{Kind: NodeMessage, Mode: r.mode, Message: &nudge}); err != nil {
				return preparedStep{stopReason: "error", action: stepActionReturn, err: fmt.Errorf("persist compaction notice: %w", err)}
			}
			historyChanged = true
			r.s.emit(Event{Kind: EventSystemNotice, TurnID: r.turnID, SystemKind: "compaction", Text: "Context compacted repeatedly this turn; asked the agent to converge."})
		}

		injected, stopReason, action, steerErr := r.drainSteering(ctx)
		if action != stepActionContinue {
			return preparedStep{stopReason: stopReason, action: action, err: steerErr}
		}
		if injected {
			historyChanged = true
		}
		if !historyChanged {
			break
		}
		history, historyTokens, historyTotal = r.store.ActiveMessagesView()
		reqMsgs, reqMsgTokens, reqMsgTotal, _ = MicroCompactUpToWithTokens(history, historyTokens, historyTotal, pinnedCutoff)
		req.Messages = reqMsgs
	}

	if ctx.Err() != nil {
		return preparedStep{stopReason: acp.StopReasonCancelled, action: stepActionBreak}
	}
	return preparedStep{
		req:          req,
		history:      history,
		estimated:    estimated,
		threshold:    threshold,
		pinnedCutoff: pinnedCutoff,
		calibration:  calibration,
		action:       stepActionContinue,
	}
}
