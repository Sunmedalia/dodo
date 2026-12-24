package core

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/agent/contract"
	"dodo/internal/agent/llm"
)

// Send submits a user prompt asynchronously to the active runner.
func (a *AgentController) Send(prompt string, focusPaths []string) error {
	return a.SendWithAttachments(prompt, focusPaths, nil)
}

// SendWithAttachments submits a user prompt with optional image attachments.
func (a *AgentController) SendWithAttachments(prompt string, focusPaths []string, images []ImageAttachment) error {
	return a.sendTurn(context.Background(), prompt, focusPaths, images, nil)
}

type agentTurnResult struct {
	text string
	err  error
}

func imageAttachmentsToParts(images []ImageAttachment) []llm.ContentPart {
	if len(images) == 0 {
		return nil
	}
	var parts []llm.ContentPart
	for _, img := range images {
		if img.Data == "" {
			continue
		}
		mime := img.MimeType
		if mime == "" {
			mime = "image/png"
		}
		parts = append(parts, llm.ContentPart{
			Type:     "image",
			MimeType: mime,
			Data:     img.Data,
		})
	}
	return parts
}

// sendTurn ties completion and cancellation to this invocation. A later turn
// on the same pane must never inherit its reply or cancellation.
func (a *AgentController) sendTurn(parent context.Context, prompt string, focusPaths []string, images []ImageAttachment, done chan<- agentTurnResult) error {
	return a.sendTurnWithOptions(parent, prompt, contract.PromptOptions{FocusPaths: focusPaths}, images, done)
}

func (a *AgentController) sendTurnWithOptions(parent context.Context, prompt string, opts contract.PromptOptions, images []ImageAttachment, done chan<- agentTurnResult) error {
	prompt = strings.TrimSpace(prompt)
	if prompt == "" && len(images) == 0 {
		return nil
	}
	if prompt == "" {
		prompt = "Please analyze the attached image(s)."
	}
	displayPrompt := prompt
	if len(images) > 0 {
		var labels []string
		for _, img := range images {
			lbl := img.Label
			if lbl == "" {
				lbl = img.Path
			}
			if lbl == "" {
				lbl = "image"
			}
			labels = append(labels, "[Image: "+lbl+"]")
		}
		displayPrompt = strings.Join(labels, " ") + "\n" + prompt
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnActive {
		a.mu.Unlock()
		return fmt.Errorf("agent is currently busy; press Ctrl+C to cancel first")
	}
	if a.switching {
		a.mu.Unlock()
		return fmt.Errorf("session switch is in progress; please wait")
	}
	b := a.activeAgentBackendLocked()
	if a.isNative && (b == nil || b.Capabilities().Kind == "native") && a.runner != nil && (a.providerID == "" || a.model == "") {
		a.mu.Unlock()
		return fmt.Errorf("no model configured, open Settings → Providers")
	}
	a.appendItemLocked(TranscriptItem{
		Kind:      ItemUser,
		Text:      displayPrompt,
		CreatedAt: time.Now(),
	})
	start := len(a.items)
	ctx, cancel := context.WithCancel(parent)
	a.cancel = cancel
	a.plan = nil
	a.verification = ""
	a.turnActive = true
	a.turnStartedAt = time.Now()
	a.state = "thinking"
	a.lastError = ""
	runner := a.runner
	onSession := a.onNewGroupSession
	a.mu.Unlock()
	a.emitNotify()
	a.emitMuxEvent("agent.turn_start", "")

	go func() {
		defer cancel()
		var err error
		var reply string
		if done != nil {
			defer func() {
				if err == nil {
					err = ctx.Err()
				}
				done <- agentTurnResult{text: reply, err: err}
			}()
		}
		if runner == nil {
			var init backendRunnerInit
			init, err = a.openBackendRunner(ctx, "")
			if err != nil {
				a.finishTurnError(err)
				return
			}
			if !a.installBackendRunner(ctx, init, nil) {
				a.mu.Lock()
				a.turnActive = false
				a.cancel = nil
				if ctx.Err() != nil {
					a.state = "cancelled"
				}
				a.signalTurnDoneLocked()
				a.mu.Unlock()
				a.emitNotify()
				a.emitMuxEvent("agent.turn_end", "")
				return
			}
			runner = init.runner
			if onSession != nil {
				onSession(init.runner.sess.SessionID())
			}
			a.emitNotify()
		}
		useOptions := opts.KeywordQuery != "" || opts.SkipTaskGuide || opts.SkipRelatedFiles || len(opts.ExtraContext) > 0 || len(opts.Images) > 0
		if useOptions {
			if optSender, ok := runner.(optionsSender); ok {
				callOpts := opts
				if len(images) > 0 {
					merged := append([]llm.ContentPart(nil), callOpts.Images...)
					merged = append(merged, imageAttachmentsToParts(images)...)
					callOpts.Images = merged
				}
				err = optSender.SendWithOptions(ctx, prompt, callOpts)
			} else if len(images) > 0 {
				if sender, ok := runner.(imageSender); ok {
					err = sender.SendWithImages(ctx, prompt, opts.FocusPaths, images)
				} else {
					err = runner.Send(ctx, prompt, opts.FocusPaths)
				}
			} else {
				err = runner.Send(ctx, prompt, opts.FocusPaths)
			}
		} else if len(images) > 0 {
			if sender, ok := runner.(imageSender); ok {
				err = sender.SendWithImages(ctx, prompt, opts.FocusPaths, images)
			} else {
				err = runner.Send(ctx, prompt, opts.FocusPaths)
			}
		} else {
			err = runner.Send(ctx, prompt, opts.FocusPaths)
		}

		a.mu.Lock()
		isNativeKind := false
		if cr, ok := runner.(*customBackendRunner); ok && cr != nil && cr.sess != nil {
			isNativeKind = cr.sess.Capabilities().Kind == "native"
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
		}
		a.finishOpenThinkingLocked(a.cfg.NativeAgent.UI)
		for i := len(a.items) - 1; i >= start; i-- {
			if a.items[i].Kind == ItemAssistant && !a.items[i].Finished {
				a.items[i].Finished = true
				a.markItemsDirtyLocked()
			}
		}
		if done != nil {
			for i := len(a.items) - 1; i >= start; i-- {
				if a.items[i].Kind == ItemAssistant && strings.TrimSpace(a.items[i].Text) != "" {
					reply = a.items[i].Text
					break
				}
			}
		}
		a.turnActive = false
		a.cancel = nil
		a.signalTurnDoneLocked()
		rebuildRunner, _ := a.runner.(*customBackendRunner)
		needSync := rebuildRunner != nil && (a.pendingProviderRebuild || a.appliedCfgVersion != a.cfgVersion)
		if ctx.Err() != nil {
			a.state = "cancelled"
		} else if err != nil {
			a.state = "error"
			a.lastError = err.Error()
			a.appendItemLocked(TranscriptItem{Kind: ItemError, Text: a.lastError, CreatedAt: time.Now()})
		} else if !isNativeKind {
			a.state = "completed"
			a.completedAt = time.Now()
		} else if a.state == "thinking" || a.state == "verifying" {
			a.state = "ready"
		}
		a.mu.Unlock()
		if needSync {
			a.syncBackendRunnerConfig(rebuildRunner)
		}
		a.emitNotify()
		if err != nil && ctx.Err() == nil {
			a.emitMuxEvent("agent.error", err.Error())
		}
		a.emitMuxEvent("agent.turn_end", "")
		if a.review != nil {
			go func() { _ = a.review.RefreshFromGit(context.Background()) }()
		}
	}()
	return nil
}

func (a *AgentController) finishTurnError(err error) {
	a.mu.Lock()
	a.turnActive = false
	a.cancel = nil
	a.signalTurnDoneLocked()
	a.state = "error"
	a.lastError = err.Error()
	a.appendItemLocked(TranscriptItem{
		Kind:      ItemError,
		Text:      err.Error(),
		CreatedAt: time.Now(),
	})
	a.mu.Unlock()
	a.emitNotify()
	a.emitMuxEvent("agent.error", err.Error())
	a.emitMuxEvent("agent.turn_end", "")
}

// Cancel interrupts an in-flight turn and cancels any waiting permission prompts.
func (a *AgentController) Cancel() {
	a.mu.Lock()
	if a.cancel != nil {
		a.cancel()
	}
	r := a.runner
	pb, localPerms := a.takePermissionsForCancelLocked(r)
	a.mu.Unlock()
	cancelPermissionsUnlocked(pb, localPerms)
	if r != nil {
		r.Cancel()
	}
	a.emitNotify()
}

// RewindPoint describes one rewindable user turn or file checkpoint in the
// active Agent conversation lineage.
type RewindPoint struct {
	ID           string    // checkpoint ID or "node:<beforeNodeID>"
	CheckpointID string    // earliest checkpoint ID to restore files from (if any)
	BeforeNodeID string    // lineage node ID immediately before this turn ("" = empty session)
	Prompt       string    // user prompt text sent at this turn
	CreatedAt    time.Time // timestamp of the turn/checkpoint
	FilesCount   int       // number of distinct modified files from this point onward
	Files        []string  // distinct file paths modified from this point onward
}

// ListRewindPoints returns rewindable turns/checkpoints in the active session ordered newest-first.
func (a *AgentController) ListRewindPoints() []RewindPoint {
	a.mu.RLock()
	cr, _ := a.runner.(*customBackendRunner)
	a.mu.RUnlock()
	if cr == nil || cr.sess == nil {
		return nil
	}
	if rs, ok := cr.sess.(RewindableSession); ok {
		return rs.ListRewindPoints()
	}
	return nil
}

// Rewind rolls back the last checkpoint.
func (a *AgentController) Rewind(ctx context.Context) (string, error) {
	return a.RewindTo(ctx, "")
}

// RewindTo rolls back the workspace and conversation to checkpointID (or latest if empty).
func (a *AgentController) RewindTo(ctx context.Context, checkpointID string) (string, error) {
	a.mu.Lock()
	if a.turnActive || a.switching {
		a.mu.Unlock()
		return "", fmt.Errorf("wait for the active turn before rewinding")
	}
	r := a.runner
	if r == nil {
		a.mu.Unlock()
		return "", fmt.Errorf("no active session to rewind")
	}
	a.turnActive = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.turnActive = false
		cr, _ := a.runner.(*customBackendRunner)
		needSync := cr != nil && (a.pendingProviderRebuild || a.appliedCfgVersion != a.cfgVersion)
		a.mu.Unlock()
		if needSync {
			a.syncBackendRunnerConfig(cr)
		}
		a.emitNotify()
	}()
	msg, err := r.Rewind(ctx, checkpointID)
	if err != nil {
		return "", err
	}
	if cr, ok := r.(*customBackendRunner); ok && cr != nil && cr.sess != nil {
		if ts, hasTS := cr.sess.(TranscriptSession); hasTS {
			history := ts.ReplayTranscript()
			a.mu.Lock()
			a.items = nil
			a.markItemsDirtyLocked()
			a.draft = ""
			a.replayHistoryItemsLocked(history)
			a.appendSystemLocked(msg)
			a.mu.Unlock()
		} else {
			a.AppendSystem(msg)
		}
	} else {
		a.AppendSystem(msg)
	}
	a.mu.RLock()
	onCompact := a.onGroupCompact
	onFullCompact := a.onFullCompact
	a.mu.RUnlock()
	if onCompact != nil {
		onCompact()
	}
	if onFullCompact != nil {
		onFullCompact()
	}
	if a.review != nil {
		_ = a.review.RefreshFromGit(ctx)
	}
	return msg, nil
}

// RewindToPoint rolls back to a specific RewindPoint, optionally restoring
// modified files when restoreFiles is true and a checkpoint covers the turn.
func (a *AgentController) RewindToPoint(ctx context.Context, pt RewindPoint, restoreFiles bool) (string, error) {
	a.mu.Lock()
	if a.turnActive || a.switching {
		a.mu.Unlock()
		return "", fmt.Errorf("wait for the active turn before rewinding")
	}
	cr, _ := a.runner.(*customBackendRunner)
	if cr == nil || cr.sess == nil {
		a.mu.Unlock()
		return "", fmt.Errorf("no active session to rewind")
	}
	rs, ok := cr.sess.(RewindableSession)
	if !ok {
		a.mu.Unlock()
		return "", fmt.Errorf("active agent backend does not support granular rewind")
	}
	a.turnActive = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.turnActive = false
		curCR, _ := a.runner.(*customBackendRunner)
		needSync := curCR != nil && (a.pendingProviderRebuild || a.appliedCfgVersion != a.cfgVersion)
		a.mu.Unlock()
		if needSync {
			a.syncBackendRunnerConfig(curCR)
		}
		a.emitNotify()
	}()

	msg, filesRestored, rewindErr := rs.RewindToPoint(ctx, pt, restoreFiles)
	if rewindErr != nil {
		return "", rewindErr
	}
	if ts, hasTS := cr.sess.(TranscriptSession); hasTS {
		history := ts.ReplayTranscript()
		a.mu.Lock()
		a.items = nil
		a.markItemsDirtyLocked()
		a.draft = ""
		a.replayHistoryItemsLocked(history)
		a.appendSystemLocked(msg)
		a.mu.Unlock()
	} else {
		a.AppendSystem(msg)
	}
	a.mu.RLock()
	onCompact := a.onGroupCompact
	onFullCompact := a.onFullCompact
	a.mu.RUnlock()
	if onCompact != nil {
		onCompact()
	}
	if onFullCompact != nil {
		onFullCompact()
	}
	if filesRestored && a.review != nil {
		_ = a.review.RefreshFromGit(ctx)
	}
	return msg, nil
}

// ResumeLatestSession resumes the most recently updated saved Agent session
// in this workspace (skipping the currently active empty session if needed).
func (a *AgentController) ResumeLatestSession() (string, error) {
	sessions, err := a.ListSessions(10)
	if err != nil {
		return "", err
	}
	if len(sessions) == 0 {
		return "", fmt.Errorf("no saved sessions in this workspace")
	}
	curID := a.SessionID()
	target := sessions[0].SessionID
	if target == curID && len(sessions) > 1 {
		target = sessions[1].SessionID
	}
	if err := a.ResumeSession(target); err != nil {
		return "", err
	}
	return target, nil
}

// Compact summarizes conversation history to free context window.
func (a *AgentController) Compact(ctx context.Context) (string, error) {
	return a.CompactWithFocus(ctx, "")
}

// CompactWithFocus summarizes conversation history with optional focus instructions.
func (a *AgentController) CompactWithFocus(ctx context.Context, focus string) (string, error) {
	a.mu.Lock()
	if a.turnActive || a.switching {
		a.mu.Unlock()
		return "", fmt.Errorf("wait for the active turn before compacting")
	}
	r := a.runner
	if r == nil {
		a.mu.Unlock()
		return "", fmt.Errorf("no active session to compact")
	}
	a.turnActive = true
	a.mu.Unlock()
	defer func() {
		a.mu.Lock()
		a.turnActive = false
		cr, _ := a.runner.(*customBackendRunner)
		needSync := cr != nil && (a.pendingProviderRebuild || a.appliedCfgVersion != a.cfgVersion)
		a.mu.Unlock()
		if needSync {
			a.syncBackendRunnerConfig(cr)
		}
		a.emitNotify()
	}()
	msg, err := r.Compact(ctx, focus)
	if err != nil {
		return "", err
	}
	a.mu.Lock()
	onCompact := a.onGroupCompact
	onFullCompact := a.onFullCompact
	a.mu.Unlock()
	if onCompact != nil {
		onCompact()
	}
	if onFullCompact != nil {
		onFullCompact()
	}
	isNative := false
	if cr, ok := r.(*customBackendRunner); ok && cr != nil && cr.sess != nil {
		isNative = cr.sess.Capabilities().Kind == "native"
	}
	if !isNative {
		a.AppendSystem(msg)
	}
	return msg, nil
}
