package core

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"dodo/internal/agent/contract"
	"dodo/internal/appport"
	"dodo/internal/core/agentctrl"
	"dodo/internal/core/muxrpc"
	"dodo/internal/group"
	"dodo/internal/terminal"
)

// Enforce the shared group cap across independent pane queues and rounds.
func (d *groupDispatcher) acquire(ctx context.Context, g group.Group, triggerIntent string) bool {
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

func (d *groupDispatcher) release(id string) {
	d.mu.Lock()
	d.running[id]--
	if d.running[id] == 0 {
		delete(d.running, id)
	}
	close(d.slotsChanged)
	d.slotsChanged = make(chan struct{})
	d.mu.Unlock()
}

func (d *groupDispatcher) runJob(job groupDispatchJob) {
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

	if strings.TrimSpace(member.PaneUID) == "" {
		_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, "member pane offline (reopen in Members/Manage)")
		return
	}
	d.mgr.mu.RLock()
	ws, p, rerr := d.mgr.mux().resolveTargetLocked(member.PaneUID)
	if rerr != nil || p == nil {
		d.mgr.mu.RUnlock()
		_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, "member pane offline (reopen in Members/Manage)")
		return
	}
	kind := p.Kind
	paneRef := p.ScopeRef(ws.ID)
	paneUID := p.UID
	agentCtrl := p.Agent
	var termSess *terminal.Session
	var ext *ExternalAgentStatus
	if kind == PaneTerminal {
		if t := p.ActiveTerminal(); t != nil && !t.IsExited() {
			termSess = t.ActiveSession()
		}
		ext = p.ExternalAgentStatus()
	}
	d.mgr.mu.RUnlock()

	if kind == PaneTerminal && termSess == nil {
		_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, "terminal session exited")
		return
	}
	if kind == PaneAgent && agentCtrl == nil {
		_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, "native agent controller unavailable")
		return
	}

	hasNativeStaticProtocol := false
	if kind == PaneAgent {
		hasNativeStaticProtocol = agentCtrl.ConfigureGroupSession(
			nativeGroupStaticProtocol(),
			buildGroupCompactionFocus(job.g, member),
			"1h",
		)
	}

	// Build incremental context envelope.
	gGen, mGen, pGen := d.sessionGeneration(job.g.ID, member.ID, member.PaneUID)
	envBuild := d.buildContextEnvelopeDetailed(job.g, members, member, job.trigger, job.dispatch, kind == PaneAgent, hasNativeStaticProtocol)
	envelope := envBuild.envelope
	if envelope == "" {
		_, _, _ = d.engine.MarkDispatchStatus(dispID, group.DispatchFailed, "discussion context unavailable or too large; increase the context budget")
		return
	}
	if envBuild.staticHash != "" || envBuild.decisionsHash != "" || envBuild.summariesHash != "" {
		defer func() {
			if cur, err := d.engine.Store().GetDispatch(dispID); err == nil && (cur.Status == group.DispatchReplied || cur.Status == group.DispatchSkipped) {
				d.recordSettledSessionIfUnchanged(job.g.ID, member.ID, member.PaneUID, envBuild.staticHash, envBuild.decisionsHash, envBuild.summariesHash, gGen, mGen, pGen)
			}
		}()
	}
	timeoutDur := time.Duration(job.g.Policy.Normalize().ReplyTimeoutSec) * time.Second

	codex := kind == PaneTerminal && member.AgentID == "codex"
	marked := codex || kind == PaneTerminal && member.AgentID == "agy"
	stopCh := make(chan string, 1)

	d.mu.Lock()
	approvalTimeout := d.terminals[member.ID].approvalTimeout
	if kind == PaneTerminal {
		d.hookStopSignals[dispID] = stopCh
	}
	d.mu.Unlock()
	if kind == PaneAgent {
		d.runNative(jobCtx, agentCtrl, job, envelope, timeoutDur)
		return
	}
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
	d.mgr.mu.RLock()
	if _, p2, err2 := d.mgr.mux().resolveTargetLocked(paneUID); err2 == nil && p2 != nil {
		ext = p2.ExternalAgentStatus()
	}
	d.mgr.mu.RUnlock()

	preCap, _ := d.mgr.mux().CapturePaneDomain(muxrpc.CaptureRequest{
		Target:          paneRef,
		ScrollbackLines: 400,
		JoinWrapped:     true,
	})
	preFeedSeq := termSess.CurrentFeedSeq()
	preCmdSeq := termSess.OSC133State().CmdSeq
	preEventSeq := d.mgr.events.CurrentSeq()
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
		d.setPendingGroupContextEntry(paneUID, dispID, "", true)
		payloadText = envelope
	} else if injectableHook {
		d.setPendingGroupContextEntry(paneUID, dispID, envelope, marked)
	} else if marked {
		// AGY runs in a sandbox that may not access ~/.dodo/groups/ctx outside the
		// workspace; deliver the marked-reply envelope inline and register for Stop markers.
		d.setPendingGroupContextEntry(paneUID, dispID, "", true)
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
			body, complete := parseMarkedGroupReply(dispID, preCap.Text, text)
			d.updateGroupPreview(paneUID, dispID, body)
			if body == "" {
				act := extractExternalLiveActivity(dispID, member.AgentID, preCap.Text, text)
				d.updateGroupActivity(paneUID, dispID, act)
			} else {
				d.updateGroupActivity(paneUID, dispID, "")
			}
			if complete {
				return true
			}
			_, passOK := parseMarkedGroupPassComplete(dispID, preCap.Text, text)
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
		afterCap, cerr := d.mgr.mux().CapturePaneDomain(muxrpc.CaptureRequest{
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
		waitDone := make(chan muxrpc.WaitResult, 1)
		waitErrCh := make(chan error, 1)
		go func() {
			wr, we := d.mgr.mux().waitPaneWithOutput(waitCtx, muxrpc.WaitRequest{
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
				if wr.BlockInfo != nil && strings.TrimSpace(wr.BlockInfo.Summary) != "" {
					summary = wr.BlockInfo.Summary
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
						if cap, err := d.mgr.mux().CapturePaneDomain(muxrpc.CaptureRequest{Target: paneUID, ScrollbackLines: 400, JoinWrapped: true}); err == nil && hasMarkedGroupOutcome(dispID, preCap.Text, cap.Text) {
							d.settleFromPTYCapture(dispID, preCap.Text, cap.Text, captureMarker, true)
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
				afterText := ""
				if wr.Capture != nil {
					afterText = wr.Capture.Text
				}
				if afterText == "" || (marked && !hasMarkedGroupOutcome(dispID, preCap.Text, afterText)) {
					if ac, cerr := d.mgr.mux().CapturePaneDomain(muxrpc.CaptureRequest{Target: paneRef, ScrollbackLines: 400, JoinWrapped: true}); cerr == nil {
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

func (d *groupDispatcher) settleMarkedOrHook(ctx context.Context, id, hookMsg string, marked bool) bool {
	if marked {
		if body := markedGroupReply(id, "", hookMsg); strings.TrimSpace(body) != "" {
			d.settleHook(ctx, id, body, true)
			return true
		}
		if reason, ok := parseMarkedGroupPass(id, "", hookMsg); ok {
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

func (d *groupDispatcher) settleHook(ctx context.Context, id, text string, marked bool) {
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

func (d *groupDispatcher) runNative(ctx context.Context, a *AgentController, job groupDispatchJob, envelope string, remaining time.Duration) {
	id := job.dispatch.ID
	if _, changed, err := d.engine.MarkDispatchStatus(id, group.DispatchWorking, ""); err != nil || !changed || ctx.Err() != nil {
		return
	}
	result := make(chan agentctrl.TurnResult, 1)
	var focusPaths []string
	if job.trigger.SenderType == group.SenderHuman {
		focusPaths = groupFocusPathsWithRanges(d.workspaceRootForMember(job.dispatch.PaneUID), job.trigger.Attachments)
	}
	keywordQuery := strings.TrimSpace(job.trigger.Body)
	skipHints := job.trigger.Intent == "summary" ||
		job.trigger.Intent == group.IntentCritique ||
		job.trigger.Intent == group.IntentCallback ||
		keywordQuery == ""
	if err := a.SendTurnWithOptions(ctx, envelope, contract.PromptOptions{
		FocusPaths:       focusPaths,
		KeywordQuery:     keywordQuery,
		SkipTaskGuide:    skipHints,
		SkipRelatedFiles: skipHints,
	}, nil, result); err != nil {
		_, _, _ = d.engine.MarkDispatchStatus(id, group.DispatchFailed, err.Error())
		return
	}
	ticker := time.NewTicker(150 * time.Millisecond)
	defer ticker.Stop()
	last := time.Now()
	blocked := false
	for {
		select {
		case <-ctx.Done():
			return
		case r := <-result:
			if r.Err == nil {
				if cur, cerr := d.engine.Store().GetDispatch(id); cerr == nil && group.IsTerminalDispatchStatus(cur.Status) {
					return
				}
				_, _, _, r.Err = d.engine.SettleReply(group.SettleInput{DispatchID: id, Body: r.Text, CaptureSource: group.CaptureNativeTurn})
			}
			if r.Err != nil {
				_, _, _ = d.engine.MarkDispatchStatus(id, group.DispatchFailed, r.Err.Error())
			}
			return
		case now := <-ticker.C:
			if !blocked {
				remaining -= now.Sub(last)
			}
			last = now
			if remaining <= 0 {
				_, _, _ = d.engine.MarkDispatchStatus(id, group.DispatchTimeout, "reply timed out")
				return
			}
			if waiting := len(a.Summary().Permissions) > 0; waiting != blocked {
				blocked = waiting
				status := group.DispatchWorking
				if blocked {
					status = group.DispatchPermission
				}
				_, _, _ = d.engine.MarkDispatchStatus(id, status, "")
			}
		}
	}
}

// A nil hook distinguishes resuming the turn from an empty Stop event,
// which requests PTY capture. Never let a pending Stop lose to the deadline.
func (d *groupDispatcher) waitWhileBlocked(ctx context.Context, paneRef, agentID string, timeout time.Duration, stopCh <-chan string) (hook *string, timedOut bool) {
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

func (d *groupDispatcher) groupStillBlocked(paneRef, agentID string) bool {
	capInfo, err := d.mgr.mux().CapturePaneDomain(muxrpc.CaptureRequest{Target: paneRef})
	if err != nil || capInfo.Exited {
		return false
	}
	if capInfo.Blocked || capInfo.ExternalAgentState == "permission" {
		return true
	}
	if capInfo.Kind == string(PaneTerminal) && capInfo.Idle != nil && !*capInfo.Idle {
		detAgent := agentID
		if capInfo.DetectedAgent != nil && capInfo.DetectedAgent.ID != "" {
			detAgent = capInfo.DetectedAgent.ID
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
			if _, menu := codexComposerState(capInfo.Lines); menu {
				return true
			}
		}
	}
	return false
}

func (d *groupDispatcher) settleFromPTYCapture(dispID, beforeText, afterText, triggerLine string, marked bool) {
	var delta string
	if marked {
		delta = markedGroupReply(dispID, beforeText, afterText)
		if strings.TrimSpace(delta) == "" {
			if reason, ok := parseMarkedGroupPass(dispID, beforeText, afterText); ok {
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

func (d *groupDispatcher) writeContextFile(dispID, content string) (string, error) {
	dir := filepath.Join(filepath.Dir(d.svc.groupDBPath()), "ctx")
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", err
	}
	path := filepath.Join(dir, dispID+".md")
	if err := os.WriteFile(path, []byte(content), 0600); err != nil {
		return "", err
	}
	return path, nil
}
