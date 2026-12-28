package grouporch

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/group"
	"dodo/internal/terminal"
)

// Enforce the shared group cap across independent pane queues and rounds.
func (d *Dispatcher) acquire(ctx context.Context, g group.Group, triggerIntent string) bool {
	limit := g.Policy.Normalize().MaxParallelAgents
	if g.Policy.DispatchMode == group.DispatchModeSequential && triggerIntent != group.IntentAny {
		limit = 1
	}
	for {
		d.mu.Lock()
		if ctx.Err() != nil {
			d.mu.Unlock()
			return false
		}
		if d.running[g.ID] < limit {
			d.running[g.ID]++
			d.mu.Unlock()
			return true
		}
		wake := d.slotsChanged
		d.mu.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-wake:
		}
	}
}

func (d *Dispatcher) release(id string) {
	d.mu.Lock()
	d.running[id]--
	if d.running[id] == 0 {
		delete(d.running, id)
	}
	close(d.slotsChanged)
	d.slotsChanged = make(chan struct{})
	d.mu.Unlock()
}

func (d *Dispatcher) runJob(job groupDispatchJob) {
	dispID := job.dispatch.ID
	defer d.cancelDispatch(dispID)
	jobCtx := job.ctx
	if jobCtx.Err() != nil {
		return
	}
	// Skip if already cancelled while queued.
	cur, err := d.engine.Store().GetDispatch(dispID)
	if err != nil || group.IsTerminalDispatchStatus(cur.Status) {
		return
	}

	if !d.acquire(jobCtx, job.g, job.trigger.Intent) {
		return
	}
	defer d.release(job.g.ID)
	members, err := d.engine.Store().ListMembers(job.g.ID)
	if err != nil {
		_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, err.Error())
		return
	}
	var member group.Member
	found := false
	for _, mem := range members {
		if mem.ID == job.dispatch.MemberID {
			member = mem
			found = true
			break
		}
	}
	if !found {
		_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchCancelled, "member removed")
		return
	}

	// Jobs are serialized by the original pane UID. A reopen while waiting
	// for a slot must not redirect an old request into a different session.
	if member.PaneUID != cur.PaneUID {
		_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchCancelled, "member pane changed before delivery")
		return
	}

	if _, changed, err := d.engine.MarkDispatchStatus(dispID, group.DispatchDelivering, ""); err != nil || !changed {
		return
	}

	if strings.TrimSpace(member.PaneUID) == "" || d.svc == nil || d.svc.panes == nil {
		_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, "member pane offline (reopen in Members/Manage)")
		return
	}
	info, ok := d.svc.panes.ResolvePane(member.PaneUID)
	if !ok {
		_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, "member pane offline (reopen in Members/Manage)")
		return
	}
	kind := info.Kind
	paneRef := info.Ref
	paneUID := info.UID
	var termSess *terminal.Session
	var ext *ExternalAgentInfo
	if kind == PaneKindTerminal {
		if !info.TerminalExited {
			termSess = info.TerminalSession
		}
		ext = info.External
	}

	if kind != PaneKindTerminal || termSess == nil {
		_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, "terminal session exited")
		return
	}

	// Build incremental context envelope.
	gGen, mGen, pGen := d.sessionGeneration(job.g.ID, member.ID, member.PaneUID)
	envBuild := d.BuildContextEnvelopeDetailed(job.g, members, member, job.trigger, job.dispatch, false, false)
	envelope := envBuild.Envelope
	if envelope == "" {
		_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, "discussion context unavailable or too large; increase the context budget")
		return
	}
	if envBuild.StaticHash != "" || envBuild.DecisionsHash != "" || envBuild.SummariesHash != "" {
		defer func() {
			if cur, err := d.engine.Store().GetDispatch(dispID); err == nil && (cur.Status == group.DispatchReplied || cur.Status == group.DispatchSkipped) {
				d.recordSettledSessionIfUnchanged(job.g.ID, member.ID, member.PaneUID, envBuild.StaticHash, envBuild.DecisionsHash, envBuild.SummariesHash, gGen, mGen, pGen)
			}
		}()
	}
	timeoutDur := time.Duration(job.g.Policy.Normalize().ReplyTimeoutSec) * time.Second

	codex := member.AgentID == "codex"
	marked := codex || member.AgentID == "agy"
	stopCh := make(chan string, 1)

	d.mu.Lock()
	approvalTimeout := d.terminals[member.ID].ApprovalTimeout
	d.hookStopSignals[dispID] = stopCh
	d.mu.Unlock()
	readyTimeout := min(timeoutDur, 30*time.Second)
	if marked {
		readyTimeout = min(timeoutDur, 60*time.Second)
	}
	if err := d.waitForTerminalReady(jobCtx, member, termSess, dispID, readyTimeout, approvalTimeout); err != nil {
		if jobCtx.Err() == nil {
			_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, err.Error())
		}
		return
	}

	// Re-check hook telemetry after readiness wait.
	if info2, ok2 := d.svc.panes.ResolvePane(paneUID); ok2 {
		ext = info2.External
	}

	preCap, _ := d.svc.termIO.CapturePane(PaneCaptureRequest{
		Target:          paneRef,
		ScrollbackLines: 400,
		JoinWrapped:     true,
	})
	preFeedSeq := termSess.CurrentFeedSeq()
	preCmdSeq := termSess.OSC133State().CmdSeq
	var preEventSeq uint64
	if d.svc.rt != nil {
		preEventSeq = d.svc.rt.CurrentEventSeq()
	}
	var preExtUpdatedMs int64
	if ext != nil && !ext.UpdatedAt.IsZero() {
		preExtUpdatedMs = ext.UpdatedAt.UnixMilli()
	}

	injectableHook := ext != nil && supportsHookContextInjection(ext.Agent)
	triggerLine := buildCompactTriggerLine(job.g, job.trigger, job.dispatch, member)
	echoMarker := buildInlineEchoMarker(job.g, job.trigger, job.dispatch)
	captureMarker := triggerLine
	payloadText := triggerLine
	if codex {
		// A session-start event doesn't guarantee a prompt-submission hook.
		// Send once, inline, without a second copy of the request or a file.
		d.SetPendingGroupContextEntry(paneUID, dispID, "", true)
		payloadText = envelope
	} else if injectableHook {
		d.SetPendingGroupContextEntry(paneUID, dispID, envelope, marked)
	} else if marked {
		// AGY runs in a sandbox that may not access ~/.dodo/groups/ctx outside the
		// workspace; deliver the marked-reply envelope inline and register for Stop markers.
		d.SetPendingGroupContextEntry(paneUID, dispID, "", true)
		payloadText = envelope
	} else {
		if len(envelope) <= groupInlineCtxLimit {
			payloadText = envelope + "\n" + echoMarker
			captureMarker = echoMarker
		} else if ctxPath, werr := d.writeContextFile(dispID, envelope); werr == nil {
			defer os.Remove(ctxPath)
			payloadText = fmt.Sprintf("(Read full group context at %s)\n%s", ctxPath, triggerLine)
		} else {
			payloadText = envelope + "\n" + echoMarker
			captureMarker = echoMarker
		}
	}

	if err := d.sendGroupInput(jobCtx, member, termSess, dispID, payloadText); err != nil {
		if jobCtx.Err() != nil {
			return
		}
		_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, err.Error())
		return
	}
	if jobCtx.Err() != nil {
		termSess.SendEscape()
		return
	}

	_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchWorking, "")
	_ = d.engine.Store().UpdateMemberLastSeen(member.ID, member.PaneUID, job.trigger.GroupSeq)

	submitted := termSess.LastSubmitAt()
	d.recordGroupSubmit(member.ID, termSess, submitted)
	defer func() {
		cur, err := d.engine.Store().GetDispatch(dispID)
		if err != nil {
			return
		}
		if (cur.Status == group.DispatchReplied || cur.Status == group.DispatchSkipped) &&
			(cur.CaptureSource == group.CapturePTYCapture || cur.CaptureSource == group.CaptureHookStop) {
			d.ackGroupSubmit(member.ID, termSess, submitted)
		} else if cur.Status == group.DispatchCancelled || cur.Status == group.DispatchTimeout || cur.Status == group.DispatchFailed {
			d.deferAckGroupSubmit(member.ID, termSess, submitted, 0)
		}
	}()

	// Tier 3 watcher + Tier 2 stop signal handler with permission-aware timeout pause.
	remaining := timeoutDur
	var onOutput func(string) bool
	if marked {
		onOutput = func(text string) bool {
			body, complete := ParseMarkedGroupReply(dispID, preCap.Text, text)
			d.updateGroupPreview(paneUID, dispID, body)
			if body == "" {
				act := ExtractExternalLiveActivity(dispID, member.AgentID, preCap.Text, text)
				d.updateGroupActivity(paneUID, dispID, act)
			} else {
				d.updateGroupActivity(paneUID, dispID, "")
			}
			if complete {
				return true
			}
			_, passOK := ParseMarkedGroupPassComplete(dispID, preCap.Text, text)
			return passOK
		}
	}
	finishStop := func(hookMsg string) {
		if jobCtx.Err() != nil {
			return
		}
		if d.settleMarkedOrHook(jobCtx, dispID, hookMsg, marked) {
			return
		}
		// Empty Hook Stop: fall through to Tier 3 PTY delta immediately.
		afterCap, cerr := d.svc.termIO.CapturePane(PaneCaptureRequest{
			Target:          paneRef,
			ScrollbackLines: 400,
			JoinWrapped:     true,
		})
		if cerr != nil {
			_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, cerr.Error())
		} else {
			d.settleFromPTYCapture(dispID, preCap.Text, afterCap.Text, captureMarker, marked)
		}
	}
	for remaining > 0 {
		if jobCtx.Err() != nil {
			return
		}
		stepTimeout := min(remaining, 30*time.Second)
		waitStart := time.Now()
		waitCtx, waitCancel := context.WithCancel(jobCtx)
		waitDone := make(chan PaneWaitResult, 1)
		waitErrCh := make(chan error, 1)
		go func() {
			wr, we := d.svc.termIO.WaitPaneWithOutput(waitCtx, PaneWaitRequest{
				Target:               paneRef,
				Idle:                 !codex,
				Blocked:              true,
				Error:                true,
				Exit:                 true,
				TimeoutMs:            int(stepTimeout.Milliseconds()),
				Capture:              true,
				ScrollbackLines:      400,
				JoinWrapped:          true,
				AfterSend:            true,
				PreFeedSeq:           preFeedSeq,
				PreCmdSeq:            preCmdSeq,
				PreExternalUpdatedMs: preExtUpdatedMs,
				PreEventSeq:          preEventSeq,
				HasPreEventSeq:       true,
			}, onOutput)
			if we != nil {
				waitErrCh <- we
				return
			}
			waitDone <- wr
		}()

		select {
		case <-jobCtx.Done():
			waitCancel()
			return
		case hookMsg := <-stopCh:
			waitCancel()
			finishStop(hookMsg)
			return
		case wr := <-waitDone:
			waitCancel()
			switch wr.State {
			case "blocked", "permission":
				summary := "waiting for permission approval"
				if strings.TrimSpace(wr.BlockSummary) != "" {
					summary = wr.BlockSummary
				}
				_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchPermission, summary)
				hook, timedOut := d.waitWhileBlocked(jobCtx, paneUID, member.AgentID, approvalTimeout, stopCh)
				if jobCtx.Err() != nil {
					return
				}
				if hook != nil {
					finishStop(*hook)
					return
				}
				if timedOut {
					// A marked PTY answer can arrive before the permission
					// indicator clears even if no Stop hook is installed.
					if marked {
						if capRes, err := d.svc.termIO.CapturePane(PaneCaptureRequest{Target: paneUID, ScrollbackLines: 400, JoinWrapped: true}); err == nil && hasMarkedGroupOutcome(dispID, preCap.Text, capRes.Text) {
							d.settleFromPTYCapture(dispID, preCap.Text, capRes.Text, captureMarker, true)
							return
						}
					}
					_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, fmt.Sprintf("%s: approval timed out after %s (%s); open the member pane and retry", member.AgentID, approvalTimeout, summary))
					return
				}
				submitted = termSess.LastSubmitAt()
				d.recordGroupSubmit(member.ID, termSess, submitted)
				_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchWorking, "")
				continue
			case "exited":
				_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, "member terminal exited")
				return
			case "error":
				_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, wr.ErrorMessage)
				return
			default:
				// Idle / completed. Give Tier 1/2 a brief grace window before Tier 3 capture.
				select {
				case <-jobCtx.Done():
					return
				case hookMsg := <-stopCh:
					if d.settleMarkedOrHook(jobCtx, dispID, hookMsg, marked) {
						return
					}
				case <-time.After(groupHookGraceWindow):
				}
				if curD, derr := d.engine.Store().GetDispatch(dispID); derr == nil && group.IsTerminalDispatchStatus(curD.Status) {
					return
				}
				afterText := wr.CaptureText
				if afterText == "" || (marked && !hasMarkedGroupOutcome(dispID, preCap.Text, afterText)) {
					if ac, cerr := d.svc.termIO.CapturePane(PaneCaptureRequest{Target: paneRef, ScrollbackLines: 400, JoinWrapped: true}); cerr == nil {
						afterText = ac.Text
					}
				}
				d.settleFromPTYCapture(dispID, preCap.Text, afterText, captureMarker, marked)
				return
			}
		case werr := <-waitErrCh:
			waitCancel()
			if jobCtx.Err() != nil {
				return
			}
			if appport.IsCode(werr, appport.CodeTimeout) {
				remaining -= time.Since(waitStart)
				continue
			}
			_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, werr.Error())
			return
		}
	}
	_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchTimeout, "reply timed out")
}

func (d *Dispatcher) settleMarkedOrHook(ctx context.Context, id, hookMsg string, marked bool) bool {
	if marked {
		if body := MarkedGroupReply(id, "", hookMsg); strings.TrimSpace(body) != "" {
			d.settleHook(ctx, id, body, true)
			return true
		}
		if reason, ok := ParseMarkedGroupPass(id, "", hookMsg); ok {
			if ctx.Err() != nil {
				return true
			}
			if _, err := d.engine.SettlePass(group.PassInput{DispatchID: id, Reason: reason, CaptureSource: group.CaptureHookStop}); err != nil {
				_, _, _ = d.engine.MarkDispatchStatus(id, group.DispatchFailed, err.Error())
			}
			return true
		}
		return false
	}
	if strings.TrimSpace(hookMsg) != "" {
		// Let Tier 2 grace timer settle (unless Tier 1 already won).
		d.settleHook(ctx, id, hookMsg, false)
		return true
	}
	return false
}

func (d *Dispatcher) settleHook(ctx context.Context, id, text string, marked bool) {
	if !marked {
		select {
		case <-ctx.Done():
			return
		case <-time.After(groupHookGraceWindow):
		}
	}
	if ctx.Err() != nil {
		return
	}
	if _, _, _, err := d.engine.SettleReply(group.SettleInput{DispatchID: id, Body: text, CaptureSource: group.CaptureHookStop, MarkedEnvelope: marked}); err != nil {
		_, _, _ = d.engine.MarkDispatchStatus(id, group.DispatchFailed, err.Error())
	}
}

// A nil hook distinguishes resuming the turn from an empty Stop event,
// which requests PTY capture. Never let a pending Stop lose to the deadline.
func (d *Dispatcher) waitWhileBlocked(ctx context.Context, paneRef, agentID string, timeout time.Duration, stopCh <-chan string) (hook *string, timedOut bool) {
	// Attached and explicitly interactive sessions keep waiting for a person.
	var deadline <-chan time.Time
	if timeout > 0 {
		timer := time.NewTimer(timeout)
		defer timer.Stop()
		deadline = timer.C
	}
	ticker := time.NewTicker(300 * time.Millisecond)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return nil, false
		case msg := <-stopCh:
			return &msg, false
		case <-deadline:
			blocked := d.groupStillBlocked(paneRef, agentID)
			select {
			case msg := <-stopCh:
				return &msg, false
			default:
				return nil, blocked
			}
		case <-ticker.C:
			if !d.groupStillBlocked(paneRef, agentID) {
				return nil, false
			}
		}
	}
}

func (d *Dispatcher) groupStillBlocked(paneRef, agentID string) bool {
	if d.svc == nil || d.svc.termIO == nil {
		return false
	}
	capInfo, err := d.svc.termIO.CapturePane(PaneCaptureRequest{Target: paneRef})
	if err != nil || capInfo.Exited {
		return false
	}
	if capInfo.Blocked || capInfo.ExternalAgentState == "permission" {
		return true
	}
	if capInfo.Kind == PaneKindTerminal && capInfo.Idle != nil && !*capInfo.Idle {
		detAgent := agentID
		if capInfo.DetectedAgentID != "" {
			detAgent = capInfo.DetectedAgentID
		} else if capInfo.ExternalAgent != "" {
			detAgent = capInfo.ExternalAgent
		}
		if terminal.ClassifyScreenState(capInfo.Lines, terminal.ScreenClassifyOptions{
			Agent:         detAgent,
			CommandActive: true,
			BypassQuiet:   true,
		}).State == "blocked" {
			return true
		}
		if agentID == "codex" {
			if _, menu := CodexComposerState(capInfo.Lines); menu {
				return true
			}
		}
	}
	return false
}

func (d *Dispatcher) settleFromPTYCapture(dispID, beforeText, afterText, triggerLine string, marked bool) {
	var delta string
	if marked {
		delta = MarkedGroupReply(dispID, beforeText, afterText)
		if strings.TrimSpace(delta) == "" {
			if reason, ok := ParseMarkedGroupPass(dispID, beforeText, afterText); ok {
				if _, err := d.engine.SettlePass(group.PassInput{
					DispatchID:    dispID,
					Reason:        reason,
					CaptureSource: group.CapturePTYCapture,
				}); err != nil {
					_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, err.Error())
				}
				return
			}
		}
	} else {
		delta = ExtractPTYReplyDelta(beforeText, afterText, triggerLine)
	}
	if strings.TrimSpace(delta) == "" {
		_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, "no reply captured from terminal")
		return
	}
	if _, _, _, err := d.engine.SettleReply(group.SettleInput{
		DispatchID:     dispID,
		Body:           delta,
		CaptureSource:  group.CapturePTYCapture,
		MarkedEnvelope: marked,
	}); err != nil {
		_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, err.Error())
	}
}

func (d *Dispatcher) writeContextFile(dispID, content string) (string, error) {
	dir := filepath.Join(filepath.Dir(d.svc.DBPath()), "ctx")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, dispID+".md")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		return "", err
	}
	return path, nil
}
