package agentctrl

import (
	"context"
	"fmt"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/contract"
	"dodo/internal/agentport"
)

// RewindPoint describes one rewindable user turn or file checkpoint in the
// active Agent conversation lineage.
type RewindPoint = agentport.RewindPoint

// turnTracker owns active turn lifecycle, queued prompts (steering/follow-ups
// and undelivered draft), token/cost/context-window accounting, plan/goal/loop
// run-mode state, and rewind/compact bookkeeping.
//
// All *Locked methods require the caller to hold t.ctrl.mu.
type turnTracker struct {
	ctrl              *AgentController
	state             string
	turnActive        bool
	runtimeDrivenTurn bool
	turnStartedAt     time.Time
	completedAt       time.Time
	plan              []acp.PlanEntry
	goalState         *contract.GoalState
	loopState         *contract.LoopState
	turnDoneCh        chan struct{}
	cancel            context.CancelFunc
	inputTokens       int
	outputTokens      int
	outputRate        float64
	speedEstimated    bool
	lastError         string
	steering          []string
	followUps         []string
	draft             string
	lastPrompt        int
	contextWindow     int
	promptEstimated   bool
	lastCacheRead     int
	cacheReadTokens   int
	cacheWriteTokens  int
	costUSD           float64
	verification      string
}

func (t *turnTracker) init(ctrl *AgentController) {
	t.ctrl = ctrl
	t.state = "ready"
}

func (t *turnTracker) signalTurnDoneLocked() {
	if t.turnDoneCh != nil {
		close(t.turnDoneCh)
		t.turnDoneCh = nil
	}
}

func (t *turnTracker) resetUsageLocked() {
	t.promptEstimated = false
	t.outputRate, t.speedEstimated = 0, false
	t.inputTokens, t.outputTokens, t.lastPrompt, t.lastCacheRead, t.cacheReadTokens, t.cacheWriteTokens, t.contextWindow, t.costUSD = 0, 0, 0, 0, 0, 0, 0, 0
	t.verification = ""
	t.plan = nil
}

func (t *turnTracker) resetForSessionResetLocked() {
	t.resetUsageLocked()
	t.goalState = nil
	t.loopState = nil
	t.turnActive = false
	t.runtimeDrivenTurn = false
	t.draft = ""
	t.lastError = ""
	t.state = "ready"
}

func (t *turnTracker) drainClearedQueuesLocked(steer, follow []contract.QueuedInput) {
	for _, m := range append(steer, follow...) {
		if t.draft != "" {
			t.draft += "\n"
		}
		t.draft += m.Text
	}
	t.steering, t.followUps = nil, nil
}

func (t *turnTracker) applyOutputRateLocked(ev AgentBackendEvent) {
	if ev.OutputTokensPerSecond > 0 {
		t.outputRate = ev.OutputTokensPerSecond
		t.speedEstimated = ev.Kind != "usage"
	}
}

func (t *turnTracker) applyUsageEventLocked(ev AgentBackendEvent, knownWindow int) {
	if ev.AbsoluteUsage {
		t.inputTokens = ev.InputTokens
		t.outputTokens = ev.OutputTokens
		t.cacheReadTokens = ev.CacheReadTokens
		t.cacheWriteTokens = ev.CacheWriteTokens
		t.costUSD = ev.CostUSD
		t.lastPrompt = ev.LastPromptTokens
		t.promptEstimated = ev.PromptEstimated
		t.lastCacheRead = ev.LastCacheReadTokens
		if ev.ContextWindowExplicit || knownWindow > 0 {
			t.contextWindow = ev.ContextWindow
		} else {
			t.contextWindow = 0
		}
		return
	}
	t.inputTokens += ev.InputTokens
	t.outputTokens += ev.OutputTokens
	t.costUSD += ev.CostUSD
}

func (t *turnTracker) applyTelemetryLocked(telemetry AgentPromptTelemetry, knownWindow int) {
	t.inputTokens = telemetry.InputTokens
	t.cacheReadTokens = telemetry.CacheReadTokens
	t.cacheWriteTokens = telemetry.CacheWriteTokens
	t.outputTokens = telemetry.OutputTokens
	t.costUSD = telemetry.CostUSD
	t.lastPrompt = telemetry.LastPromptTokens
	t.lastCacheRead = telemetry.LastCacheReadTokens
	if telemetry.ContextExplicit || knownWindow > 0 {
		t.contextWindow = telemetry.ContextWindow
	} else {
		t.contextWindow = 0
	}
	t.promptEstimated = telemetry.PromptEstimated
}

func (t *turnTracker) handleUserInjectedLocked(systemKind string) {
	if systemKind == "follow_up" && len(t.followUps) > 0 {
		t.followUps = t.followUps[1:]
	} else if systemKind == "steering" && len(t.steering) > 0 {
		t.steering = t.steering[1:]
	}
	if systemKind == "follow_up" {
		t.plan = nil
		t.verification = ""
		t.state = "thinking"
	} else if systemKind == "steering" && t.state == "verifying" {
		t.state = "thinking"
	}
}

func (t *turnTracker) handleTurnDoneStatusLocked(stopReason string) string {
	switch stopReason {
	case acp.StopReasonCancelled:
		t.state = "cancelled"
	case acp.StopReasonEndTurn:
		t.state = "completed"
		t.completedAt = time.Now()
	case "error":
		t.state = "error"
	default:
		if stopReason != "" {
			t.state = "paused"
			return "Stopped · " + stopReason
		}
	}
	return ""
}

func (t *turnTracker) snapshotPlanLocked() []acp.PlanEntry {
	plan := make([]acp.PlanEntry, len(t.plan))
	copy(plan, t.plan)
	return plan
}

func (t *turnTracker) snapshotQueuedLocked() []string {
	return append(append([]string(nil), t.steering...), t.followUps...)
}

func (t *turnTracker) finishTurnError(err error) {
	t.ctrl.mu.Lock()
	t.turnActive = false
	t.cancel = nil
	t.signalTurnDoneLocked()
	t.state = "error"
	t.lastError = err.Error()
	t.ctrl.transcriptStore.appendErrorLocked(err.Error())
	t.ctrl.mu.Unlock()
	t.ctrl.emitNotify()
	t.ctrl.emitMuxEvent("agent.error", err.Error())
	t.ctrl.emitMuxEvent("agent.turn_end", "")
}

// TakeDraft transfers undelivered text once, without overwriting current typing.
func (t *turnTracker) TakeDraft() string {
	t.ctrl.mu.Lock()
	d := t.draft
	t.draft = ""
	t.ctrl.mu.Unlock()
	if d != "" {
		t.ctrl.rev.Add(1)
	}
	return d
}

// Queue enqueues a steering or follow-up prompt into the active turn.
func (t *turnTracker) Queue(prompt string, refs []string, follow bool) error {
	t.ctrl.mu.Lock()
	cr, ok := t.ctrl.runner.(*customBackendRunner)
	var qs QueueableSession
	if ok && cr != nil && cr.sess != nil {
		qs, _ = cr.sess.(QueueableSession)
	}
	if qs == nil || !t.turnActive {
		t.ctrl.mu.Unlock()
		return fmt.Errorf("agent not accepting messages yet")
	}
	in := contract.QueuedInput{Text: prompt, Labels: refs}
	var accepted bool
	if follow {
		accepted = qs.FollowUpInput(in)
	} else {
		accepted = qs.SteerInput(in)
	}
	if accepted {
		if follow {
			t.followUps = append(t.followUps, "Next · "+prompt)
		} else {
			t.steering = append(t.steering, "Steer · "+prompt)
		}
	}
	t.ctrl.mu.Unlock()
	if !accepted {
		return fmt.Errorf("turn closing; press Enter again to send")
	}
	t.ctrl.emitNotify()
	return nil
}

// ListRewindPoints returns rewindable turns/checkpoints in the active session ordered newest-first.
func (t *turnTracker) ListRewindPoints() []RewindPoint {
	t.ctrl.mu.RLock()
	cr, _ := t.ctrl.runner.(*customBackendRunner)
	t.ctrl.mu.RUnlock()
	if cr == nil || cr.sess == nil {
		return nil
	}
	if rs, ok := cr.sess.(RewindableSession); ok {
		return rs.ListRewindPoints()
	}
	return nil
}

// Rewind rolls back the last checkpoint.
func (t *turnTracker) Rewind(ctx context.Context) (string, error) {
	return t.RewindTo(ctx, "")
}

func (t *turnTracker) finishRewindReplay(sess AgentSession, msg string) {
	if sess != nil {
		if ts, hasTS := sess.(TranscriptSession); hasTS {
			history := ts.ReplayTranscript()
			t.ctrl.mu.Lock()
			t.ctrl.transcriptStore.clearLocked()
			t.draft = ""
			showArgs := t.ctrl.sessionConfig.cfg.NativeAgent.UI.EffectiveShowToolArgs()
			t.ctrl.transcriptStore.replayHistoryLocked(history, t.ctrl.root, showArgs)
			t.ctrl.transcriptStore.appendSystemLocked(msg)
			t.ctrl.mu.Unlock()
			t.notifyCompactCallbacks()
			return
		}
	}
	t.ctrl.transcriptStore.AppendSystem(msg)
	t.notifyCompactCallbacks()
}

func (t *turnTracker) notifyCompactCallbacks() {
	t.ctrl.mu.RLock()
	onCompact, onFullCompact := t.ctrl.sessionConfig.compactCallbacksLocked()
	t.ctrl.mu.RUnlock()
	if onCompact != nil {
		onCompact()
	}
	if onFullCompact != nil {
		onFullCompact()
	}
}

func (t *turnTracker) endExclusiveOp() {
	t.ctrl.mu.Lock()
	t.turnActive = false
	cr, _ := t.ctrl.runner.(*customBackendRunner)
	needSync := cr != nil && t.ctrl.sessionConfig.needsRunnerConfigSyncLocked()
	t.ctrl.mu.Unlock()
	if needSync {
		t.ctrl.sessionConfig.syncBackendRunnerConfig(cr)
	}
	t.ctrl.emitNotify()
}

// RewindTo rolls back the workspace and conversation to checkpointID (or latest if empty).
func (t *turnTracker) RewindTo(ctx context.Context, checkpointID string) (string, error) {
	t.ctrl.mu.Lock()
	if t.turnActive || t.ctrl.switching {
		t.ctrl.mu.Unlock()
		return "", fmt.Errorf("wait for the active turn before rewinding")
	}
	r := t.ctrl.runner
	if r == nil {
		t.ctrl.mu.Unlock()
		return "", fmt.Errorf("no active session to rewind")
	}
	t.turnActive = true
	t.ctrl.mu.Unlock()
	defer t.endExclusiveOp()

	msg, err := r.Rewind(ctx, checkpointID)
	if err != nil {
		return "", err
	}
	var sess AgentSession
	if cr, ok := r.(*customBackendRunner); ok && cr != nil {
		sess = cr.sess
	}
	t.finishRewindReplay(sess, msg)
	if t.ctrl.review != nil {
		_ = t.ctrl.review.RefreshFromGit(ctx)
	}
	return msg, nil
}

// RewindToPoint rolls back to a specific RewindPoint, optionally restoring
// modified files when restoreFiles is true and a checkpoint covers the turn.
func (t *turnTracker) RewindToPoint(ctx context.Context, pt RewindPoint, restoreFiles bool) (string, error) {
	t.ctrl.mu.Lock()
	if t.turnActive || t.ctrl.switching {
		t.ctrl.mu.Unlock()
		return "", fmt.Errorf("wait for the active turn before rewinding")
	}
	cr, _ := t.ctrl.runner.(*customBackendRunner)
	if cr == nil || cr.sess == nil {
		t.ctrl.mu.Unlock()
		return "", fmt.Errorf("no active session to rewind")
	}
	rs, ok := cr.sess.(RewindableSession)
	if !ok {
		t.ctrl.mu.Unlock()
		return "", fmt.Errorf("active agent backend does not support granular rewind")
	}
	t.turnActive = true
	t.ctrl.mu.Unlock()
	defer t.endExclusiveOp()

	msg, filesRestored, rewindErr := rs.RewindToPoint(ctx, pt, restoreFiles)
	if rewindErr != nil {
		return "", rewindErr
	}
	t.finishRewindReplay(cr.sess, msg)
	if filesRestored && t.ctrl.review != nil {
		_ = t.ctrl.review.RefreshFromGit(ctx)
	}
	return msg, nil
}

// Compact summarizes conversation history to free context window.
func (t *turnTracker) Compact(ctx context.Context) (string, error) {
	return t.CompactWithFocus(ctx, "")
}

// CompactWithFocus summarizes conversation history with optional focus instructions.
func (t *turnTracker) CompactWithFocus(ctx context.Context, focus string) (string, error) {
	t.ctrl.mu.Lock()
	if t.turnActive || t.ctrl.switching {
		t.ctrl.mu.Unlock()
		return "", fmt.Errorf("wait for the active turn before compacting")
	}
	r := t.ctrl.runner
	if r == nil {
		t.ctrl.mu.Unlock()
		return "", fmt.Errorf("no active session to compact")
	}
	t.turnActive = true
	t.ctrl.mu.Unlock()
	defer t.endExclusiveOp()

	msg, err := r.Compact(ctx, focus)
	if err != nil {
		return "", err
	}
	t.notifyCompactCallbacks()
	isNative := false
	if cr, ok := r.(*customBackendRunner); ok && cr != nil && cr.sess != nil {
		isNative = cr.sess.Capabilities().Kind == "native"
	}
	if !isNative {
		t.ctrl.transcriptStore.AppendSystem(msg)
	}
	return msg, nil
}
