package agentctrl

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/agent/contract"
)

// Send submits a user prompt asynchronously to the active runner.
func (a *AgentController) Send(prompt string, focusPaths []string) error {
	return a.SendWithAttachments(prompt, focusPaths, nil)
}

// SendWithAttachments submits a user prompt with optional image attachments.
func (a *AgentController) SendWithAttachments(prompt string, focusPaths []string, images []ImageAttachment) error {
	return a.SendTurn(context.Background(), prompt, focusPaths, images, nil)
}

// TurnResult delivers the final assistant reply text and error of a single
// SendTurn / SendTurnWithOptions invocation.
type TurnResult struct {
	Text string
	Err  error
}

func imageAttachmentsToParts(images []ImageAttachment) []contract.ContentPart {
	if len(images) == 0 {
		return nil
	}
	var parts []contract.ContentPart
	for _, img := range images {
		if img.Data == "" {
			continue
		}
		mime := img.MimeType
		if mime == "" {
			mime = "image/png"
		}
		parts = append(parts, contract.ContentPart{
			Type:     "image",
			MimeType: mime,
			Data:     img.Data,
		})
	}
	return parts
}

// SendTurn ties completion and cancellation to this invocation. A later turn
// on the same pane must never inherit its reply or cancellation.
func (a *AgentController) SendTurn(parent context.Context, prompt string, focusPaths []string, images []ImageAttachment, done chan<- TurnResult) error {
	return a.SendTurnWithOptions(parent, prompt, contract.PromptOptions{FocusPaths: focusPaths}, images, done)
}

// SendTurnWithOptions submits a prompt with structured PromptOptions and delivers
// its outcome to done (if non-nil).
func (a *AgentController) SendTurnWithOptions(parent context.Context, prompt string, opts contract.PromptOptions, images []ImageAttachment, done chan<- TurnResult) error {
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
	if a.turnTracker.turnActive {
		a.mu.Unlock()
		return fmt.Errorf("agent is currently busy; press Ctrl+C to cancel first")
	}
	if a.switching {
		a.mu.Unlock()
		return fmt.Errorf("session switch is in progress; please wait")
	}
	b := a.sessionConfig.activeAgentBackendLocked()
	if a.sessionConfig.isNative && (b == nil || b.Capabilities().Kind == "native") && a.runner != nil && (a.sessionConfig.providerID == "" || a.sessionConfig.model == "") {
		a.mu.Unlock()
		return fmt.Errorf("no model configured, open Settings → Providers")
	}
	a.transcriptStore.appendItemLocked(TranscriptItem{
		Kind:      ItemUser,
		Text:      displayPrompt,
		CreatedAt: time.Now(),
	})
	start := a.transcriptStore.lenLocked()
	ctx, cancel := context.WithCancel(parent)
	a.turnTracker.cancel = cancel
	a.turnTracker.plan = nil
	a.turnTracker.verification = ""
	a.turnTracker.turnActive = true
	a.turnTracker.turnStartedAt = time.Now()
	a.turnTracker.state = "thinking"
	a.turnTracker.lastError = ""
	runner := a.runner
	onSession := a.sessionConfig.onNewGroupSession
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
				done <- TurnResult{Text: reply, Err: err}
			}()
		}
		if runner == nil {
			var init backendRunnerInit
			init, err = a.openBackendRunner(ctx, "")
			if err != nil {
				a.turnTracker.finishTurnError(err)
				return
			}
			if !a.sessionConfig.installBackendRunner(ctx, init, nil) {
				a.mu.Lock()
				a.turnTracker.turnActive = false
				a.turnTracker.cancel = nil
				if ctx.Err() != nil {
					a.turnTracker.state = "cancelled"
				} else if a.turnTracker.state == "thinking" || a.turnTracker.state == "verifying" {
					a.turnTracker.state = "ready"
				}
				a.turnTracker.signalTurnDoneLocked()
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
					merged := append([]contract.ContentPart(nil), callOpts.Images...)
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
				a.turnTracker.drainClearedQueuesLocked(steer, follow)
			}
		}
		a.transcriptStore.finishOpenThinkingLocked(a.sessionConfig.cfg.NativeAgent.UI)
		a.transcriptStore.finishOpenAssistantLocked(start)
		if done != nil {
			reply = a.transcriptStore.latestAssistantReplyLocked(start)
		}
		a.turnTracker.turnActive = false
		a.turnTracker.cancel = nil
		a.turnTracker.signalTurnDoneLocked()
		rebuildRunner, _ := a.runner.(*customBackendRunner)
		needSync := rebuildRunner != nil && a.sessionConfig.needsRunnerConfigSyncLocked()
		if ctx.Err() != nil {
			a.turnTracker.state = "cancelled"
		} else if err != nil {
			a.turnTracker.state = "error"
			a.turnTracker.lastError = err.Error()
			a.transcriptStore.appendErrorLocked(a.turnTracker.lastError)
		} else if !isNativeKind {
			a.turnTracker.state = "completed"
			a.turnTracker.completedAt = time.Now()
		} else if a.turnTracker.state == "thinking" || a.turnTracker.state == "verifying" {
			a.turnTracker.state = "ready"
		}
		a.mu.Unlock()
		if needSync {
			a.sessionConfig.syncBackendRunnerConfig(rebuildRunner)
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

// Cancel interrupts an in-flight turn and cancels any waiting permission prompts.
func (a *AgentController) Cancel() {
	a.mu.Lock()
	if a.turnTracker.cancel != nil {
		a.turnTracker.cancel()
	}
	r := a.runner
	pb, localPerms := a.permissionBroker.takePermissionsForCancelLocked(r)
	a.mu.Unlock()
	cancelPermissionsUnlocked(pb, localPerms)
	if r != nil {
		r.Cancel()
	}
	a.emitNotify()
}
