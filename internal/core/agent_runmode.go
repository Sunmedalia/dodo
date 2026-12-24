package core

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/harness"
	"dodo/internal/agent/tools"
)

type agentLoopController struct {
	ctx    context.Context
	cancel context.CancelFunc
	pause  chan struct{}
	resume chan struct{}
	now    chan struct{}
	done   chan struct{}
}

func cloneHarnessGoal(g *harness.GoalState) *harness.GoalState {
	if g == nil {
		return nil
	}
	cp := *g
	if len(g.Criteria) > 0 {
		cp.Criteria = make([]tools.GoalCriterion, len(g.Criteria))
		copy(cp.Criteria, g.Criteria)
	}
	return &cp
}

func cloneHarnessLoop(l *harness.LoopState) *harness.LoopState {
	if l == nil {
		return nil
	}
	cp := *l
	return &cp
}

func (a *AgentController) signalTurnDoneLocked() {
	if a.turnDoneCh != nil {
		close(a.turnDoneCh)
		a.turnDoneCh = nil
	}
}

func (a *AgentController) waitTurnIdle(ctx context.Context) bool {
	for {
		a.mu.Lock()
		if a.closed {
			a.mu.Unlock()
			return false
		}
		if !a.turnActive && !a.switching {
			a.mu.Unlock()
			return true
		}
		if a.turnDoneCh == nil {
			a.turnDoneCh = make(chan struct{})
		}
		ch := a.turnDoneCh
		a.mu.Unlock()
		select {
		case <-ctx.Done():
			return false
		case <-ch:
		}
	}
}

func (a *AgentController) stopLoopController(wait bool) {
	a.mu.Lock()
	lc := a.loopCtrl
	a.loopCtrl = nil
	if a.loopState != nil && a.loopState.IsActive() {
		cp := *a.loopState
		cp.Status = harness.LoopCancelled
		cp.LastOutcome = "cancelled"
		cp.NextRunAt = time.Time{}
		a.loopState = &cp
	}
	nr, _ := a.runner.(*nativeRunner)
	a.mu.Unlock()
	if nr != nil && nr.sess != nil {
		nr.sess.SetLoopState(nil)
	}
	if lc != nil {
		lc.cancel()
		if wait {
			<-lc.done
		}
	}
}

func (a *AgentController) ensureNativeRunnerReady(ctx context.Context) (*nativeRunner, error) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil, errors.New("agent controller is closed")
	}
	if !a.isNative {
		a.mu.Unlock()
		return nil, errors.New("goal/loop modes require the built-in dodo agent")
	}
	if a.agentBackend != nil {
		a.mu.Unlock()
		return nil, errors.New("goal/loop modes are not supported by the active custom agent backend")
	}
	if nr, ok := a.runner.(*nativeRunner); ok && nr != nil && nr.sess != nil {
		a.mu.Unlock()
		return nr, nil
	}
	onSession := a.onNewGroupSession
	a.mu.Unlock()

	init, err := a.initNativeRunner()
	if err != nil {
		return nil, err
	}
	if !a.installNativeRunner(ctx, init, nil) {
		return nil, context.Canceled
	}
	if onSession != nil {
		onSession(init.runner.sess.SessionID())
	}
	return init.runner, nil
}

// StartGoal begins an autonomous /goal run on the built-in dodo session.
func (a *AgentController) StartGoal(cfg harness.GoalConfig, focusPaths []string) error {
	cfg.Objective = strings.TrimSpace(cfg.Objective)
	if cfg.Objective == "" {
		return errors.New("goal objective cannot be empty")
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return errors.New("agent controller is closed")
	}
	if !a.isNative {
		a.mu.Unlock()
		return errors.New("goal/loop modes require the built-in dodo agent")
	}
	if a.turnActive || a.switching {
		a.mu.Unlock()
		return errors.New("wait for the active turn before starting /goal")
	}
	if a.loopState != nil && a.loopState.IsActive() {
		a.mu.Unlock()
		return errors.New("stop the active /loop run before starting /goal")
	}
	if a.goalState != nil && a.goalState.IsActive() {
		a.mu.Unlock()
		return errors.New("a /goal run is already active; use /goal pause or /goal stop first")
	}
	if cfg.MaxIterations <= 0 {
		cfg.MaxIterations = a.cfg.NativeAgent.EffectiveGoalMaxIterations()
	}
	ctx, cancel := context.WithCancel(context.Background())
	now := time.Now().UTC()
	a.cancel = cancel
	a.turnActive = true
	a.turnStartedAt = now
	a.goalState = &harness.GoalState{
		Config:    cfg,
		Status:    harness.GoalRunning,
		StartedAt: now,
		UpdatedAt: now,
	}
	a.state = "thinking"
	a.lastError = ""
	a.appendItemLocked(TranscriptItem{
		Kind:      ItemSystem,
		Text:      fmt.Sprintf("Started goal (max %d iters): %s", cfg.MaxIterations, cfg.Objective),
		CreatedAt: time.Now(),
	})
	a.mu.Unlock()
	a.emitNotify()
	a.emitMuxEvent("agent.turn_start", "goal")

	go func() {
		defer cancel()
		nr, err := a.ensureNativeRunnerReady(ctx)
		if err != nil {
			a.finishGoalTurn(ctx, nil, err)
			return
		}
		st, gerr := nr.sess.RunGoal(ctx, cfg, focusPaths)
		a.finishGoalTurn(ctx, &st, gerr)
	}()
	return nil
}

// ResumeGoal resumes a paused or blocked /goal run.
func (a *AgentController) ResumeGoal(extraIters int) error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return errors.New("agent controller is closed")
	}
	if !a.isNative {
		a.mu.Unlock()
		return errors.New("goal/loop modes require the built-in dodo agent")
	}
	if a.turnActive || a.switching {
		a.mu.Unlock()
		return errors.New("wait for the active turn before resuming /goal")
	}
	if a.loopState != nil && a.loopState.IsActive() {
		a.mu.Unlock()
		return errors.New("stop the active /loop run before resuming /goal")
	}
	if a.goalState == nil || !a.goalState.IsResumable() {
		a.mu.Unlock()
		return errors.New("no paused or blocked goal to resume")
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.cancel = cancel
	a.turnActive = true
	a.turnStartedAt = time.Now()
	cp := cloneHarnessGoal(a.goalState)
	cp.Status = harness.GoalRunning
	cp.UpdatedAt = time.Now().UTC()
	a.goalState = cp
	a.state = "thinking"
	a.lastError = ""
	a.appendItemLocked(TranscriptItem{Kind: ItemSystem, Text: "Resuming goal…", CreatedAt: time.Now()})
	a.mu.Unlock()
	a.emitNotify()
	a.emitMuxEvent("agent.turn_start", "goal-resume")

	go func() {
		defer cancel()
		nr, err := a.ensureNativeRunnerReady(ctx)
		if err != nil {
			a.finishGoalTurn(ctx, nil, err)
			return
		}
		st, gerr := nr.sess.ResumeGoal(ctx, extraIters)
		a.finishGoalTurn(ctx, &st, gerr)
	}()
	return nil
}

func (a *AgentController) finishGoalTurn(ctx context.Context, st *harness.GoalState, err error) {
	a.mu.Lock()
	if st != nil {
		a.goalState = cloneHarnessGoal(st)
	} else if a.goalState != nil && a.goalState.Status == harness.GoalRunning {
		cp := cloneHarnessGoal(a.goalState)
		if ctx.Err() != nil {
			cp.Status = harness.GoalCancelled
		} else {
			cp.Status = harness.GoalFailed
		}
		cp.UpdatedAt = time.Now().UTC()
		a.goalState = cp
	}
	a.finishOpenThinkingLocked(a.cfg.NativeAgent.UI)
	a.turnActive = false
	a.cancel = nil
	a.signalTurnDoneLocked()
	rebuildNative, _ := a.runner.(*nativeRunner)
	needSync := rebuildNative != nil && (a.pendingProviderRebuild || a.appliedCfgVersion != a.cfgVersion)
	switch {
	case err != nil && !errors.Is(err, context.Canceled):
		a.state = "error"
		a.lastError = err.Error()
		a.appendItemLocked(TranscriptItem{Kind: ItemError, Text: a.lastError, CreatedAt: time.Now()})
	case st != nil && st.Status == harness.GoalCompleted:
		a.state = "completed"
		a.completedAt = time.Now()
		msg := fmt.Sprintf("Goal completed in %d/%d iteration(s).", st.Iteration, st.Config.MaxIterations)
		if st.Summary != "" {
			msg += " " + st.Summary
		}
		a.appendSystemLocked(msg)
	case st != nil && (st.Status == harness.GoalPaused || st.Status == harness.GoalBlocked):
		a.state = "paused"
		if st.BlockerReason != "" {
			a.appendSystemLocked("Goal " + string(st.Status) + ": " + st.BlockerReason)
		}
	case ctx.Err() != nil || (st != nil && st.Status == harness.GoalCancelled):
		a.state = "cancelled"
	default:
		a.state = "ready"
	}
	a.mu.Unlock()
	if needSync {
		a.syncNativeRunnerConfig(rebuildNative)
	}
	a.emitNotify()
	a.emitMuxEvent("agent.turn_end", "goal")
	if a.review != nil {
		go func() { _ = a.review.RefreshFromGit(context.Background()) }()
	}
}

// PauseGoal requests the active /goal run to pause cleanly.
func (a *AgentController) PauseGoal() error {
	a.mu.RLock()
	nr, _ := a.runner.(*nativeRunner)
	active := a.goalState != nil && a.goalState.IsActive()
	a.mu.RUnlock()
	if !active || nr == nil || nr.sess == nil {
		return errors.New("no active /goal run to pause")
	}
	if !nr.sess.RequestPauseGoal(true) {
		return errors.New("goal is not currently running")
	}
	a.AppendSystem("Pausing goal…")
	return nil
}

// StopGoal cancels any active or paused /goal run.
func (a *AgentController) StopGoal() error {
	a.mu.Lock()
	if a.goalState == nil {
		a.mu.Unlock()
		return errors.New("no /goal run in this session")
	}
	nr, _ := a.runner.(*nativeRunner)
	if a.goalState.IsActive() && a.cancel != nil {
		a.cancel()
	}
	a.mu.Unlock()
	if nr != nil && nr.sess != nil {
		if st := nr.sess.StopGoal(); st != nil {
			a.mu.Lock()
			a.goalState = cloneHarnessGoal(st)
			a.mu.Unlock()
		}
	} else {
		a.mu.Lock()
		if a.goalState != nil {
			cp := *a.goalState
			cp.Status = harness.GoalCancelled
			a.goalState = &cp
		}
		a.mu.Unlock()
	}
	a.AppendSystem("Goal stopped.")
	return nil
}

// StartLoop starts a continuous or periodic /loop controller on this AgentController.
// Periodic loops stay idle between ticks so normal manual Send() calls work freely;
// if a tick arrives during a manual turn, it defers until the manual turn finishes.
func (a *AgentController) StartLoop(cfg harness.LoopConfig) error {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return errors.New("agent controller is closed")
	}
	if !a.isNative {
		a.mu.Unlock()
		return errors.New("goal/loop modes require the built-in dodo agent")
	}
	if a.goalState != nil && a.goalState.IsActive() {
		a.mu.Unlock()
		return errors.New("stop the active /goal run before starting /loop")
	}
	if a.loopState != nil && a.loopState.IsActive() {
		a.mu.Unlock()
		return errors.New("a /loop run is already active; use /loop pause or /loop stop first")
	}
	norm, err := harness.NormalizeLoopConfig(cfg, a.cfg.NativeAgent.EffectiveLoopDefaultMaxIterations())
	if err != nil {
		a.mu.Unlock()
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	lc := &agentLoopController{
		ctx:    ctx,
		cancel: cancel,
		pause:  make(chan struct{}, 1),
		resume: make(chan struct{}, 1),
		now:    make(chan struct{}, 1),
		done:   make(chan struct{}),
	}
	state := &harness.LoopState{
		ID:        fmt.Sprintf("loop-%d", time.Now().UnixNano()),
		Config:    norm,
		Status:    harness.LoopRunning,
		StartedAt: time.Now().UTC(),
	}
	a.loopCtrl = lc
	a.loopState = cloneHarnessLoop(state)
	desc := fmt.Sprintf("Started continuous loop (max %d): %s", norm.MaxIterations, norm.Prompt)
	if norm.Kind == harness.LoopKindPeriodic {
		if norm.MaxIterations > 0 {
			desc = fmt.Sprintf("Started periodic loop (every %s, max %d): %s", norm.Interval, norm.MaxIterations, norm.Prompt)
		} else {
			desc = fmt.Sprintf("Started periodic loop (every %s): %s", norm.Interval, norm.Prompt)
		}
	}
	a.appendSystemLocked(desc)
	a.mu.Unlock()
	a.emitNotify()

	go a.runManagedLoop(lc, *state)
	return nil
}

func (a *AgentController) runManagedLoop(lc *agentLoopController, state harness.LoopState) {
	defer close(lc.done)
	defer func() {
		a.mu.Lock()
		if a.loopCtrl == lc {
			a.loopCtrl = nil
		}
		nr, _ := a.runner.(*nativeRunner)
		a.mu.Unlock()
		if nr != nil && nr.sess != nil {
			nr.sess.SetLoopState(nil)
		}
	}()

	var deadline <-chan time.Time
	var timeoutTimer *time.Timer
	if state.Config.Timeout > 0 {
		timeoutTimer = time.NewTimer(state.Config.Timeout)
		defer timeoutTimer.Stop()
		deadline = timeoutTimer.C
	}

	publish := func() {
		a.mu.Lock()
		a.loopState = cloneHarnessLoop(&state)
		nr, _ := a.runner.(*nativeRunner)
		a.mu.Unlock()
		if nr != nil && nr.sess != nil {
			if state.Status == harness.LoopRunning {
				nr.sess.SetLoopState(&state)
			} else {
				nr.sess.SetLoopState(nil)
			}
		}
		a.emitNotify()
	}

	finish := func(status harness.LoopStatus, outcome, note string) {
		state.Status = status
		if outcome != "" {
			state.LastOutcome = outcome
		}
		state.NextRunAt = time.Time{}
		if note != "" {
			a.AppendSystem(note)
		}
		publish()
	}

	var baselineLeaf string
	baselineCaptured := false
	paused := false

	drainLoopSignals := func(ch chan struct{}) {
		for {
			select {
			case <-ch:
			default:
				return
			}
		}
	}

	for {
		// Wait while paused.
		if paused {
			drainLoopSignals(lc.resume)
			drainLoopSignals(lc.now)
		}
		for paused {
			select {
			case <-lc.ctx.Done():
				finish(harness.LoopCancelled, "cancelled", "")
				return
			case <-deadline:
				finish(harness.LoopCompleted, "timeout", "Loop completed: timeout reached.")
				return
			case <-lc.resume:
				paused = false
				drainLoopSignals(lc.pause)
			case <-lc.now:
				paused = false
				drainLoopSignals(lc.pause)
			}
		}

		// Defer cleanly if a manual user turn is currently active.
		if !a.waitTurnIdle(lc.ctx) {
			finish(harness.LoopCancelled, "cancelled", "")
			return
		}
		select {
		case <-lc.ctx.Done():
			finish(harness.LoopCancelled, "cancelled", "")
			return
		case <-deadline:
			finish(harness.LoopCompleted, "timeout", "Loop completed: timeout reached.")
			return
		case <-lc.pause:
			paused = true
			state.Status = harness.LoopPaused
			state.NextRunAt = time.Time{}
			publish()
			continue
		default:
		}

		if state.Config.MaxCostUSD > 0 && float64(state.TotalCostNano)/1e9 >= state.Config.MaxCostUSD {
			paused = true
			state.Status = harness.LoopPaused
			state.LastError = fmt.Sprintf("loop cost budget reached ($%.2f)", state.Config.MaxCostUSD)
			a.AppendSystem("Loop paused: " + state.LastError)
			publish()
			continue
		}

		nr, err := a.ensureNativeRunnerReady(lc.ctx)
		if err != nil {
			if lc.ctx.Err() != nil {
				finish(harness.LoopCancelled, "cancelled", "")
				return
			}
			state.ConsecutiveErrors++
			state.LastError = err.Error()
			state.LastOutcome = "error"
			a.AppendSystem("Loop error: " + err.Error())
			if state.ConsecutiveErrors >= 3 {
				paused = true
				state.Status = harness.LoopPaused
				publish()
				continue
			}
			publish()
		} else {
			if !baselineCaptured && nr.sess.Store() != nil {
				baselineLeaf = nr.sess.Store().LeafID()
				baselineCaptured = true
			}
			state.Iteration++
			state.Status = harness.LoopRunning
			state.LastRunAt = time.Now().UTC()
			state.NextRunAt = time.Time{}
			publish()

			if state.Iteration > 1 && state.Config.FreshContext {
				nr.sess.ResetForFreshLoopIteration(baselineLeaf)
			}

			iterPrompt := harness.BuildLoopIterationPrompt(state)
			beforeUsage, _, _ := nr.sess.Telemetry()
			resCh := make(chan agentTurnResult, 1)
			sendErr := a.sendTurn(lc.ctx, iterPrompt, nil, nil, resCh)
			if sendErr != nil {
				if lc.ctx.Err() != nil {
					finish(harness.LoopCancelled, "cancelled", "")
					return
				}
				a.mu.RLock()
				closed := a.closed
				a.mu.RUnlock()
				if closed {
					finish(harness.LoopCancelled, "cancelled", "")
					return
				}
				// Race with a manual turn starting right after waitTurnIdle; defer and retry.
				if strings.Contains(sendErr.Error(), "busy") || strings.Contains(sendErr.Error(), "progress") {
					state.Iteration--
					state.Status = harness.LoopWaiting
					publish()
					if !a.waitTurnIdle(lc.ctx) {
						finish(harness.LoopCancelled, "cancelled", "")
						return
					}
					continue
				}
				state.ConsecutiveErrors++
				state.LastOutcome = "error"
				state.LastError = sendErr.Error()
				if state.ConsecutiveErrors >= 3 {
					paused = true
					state.Status = harness.LoopPaused
					a.AppendSystem(fmt.Sprintf("Loop paused after %d consecutive errors: %s", state.ConsecutiveErrors, state.LastError))
					publish()
					continue
				}
				publish()
				continue
			}
			var res agentTurnResult
			select {
			case res = <-resCh:
			case <-lc.ctx.Done():
				finish(harness.LoopCancelled, "cancelled", "")
				return
			}
			afterUsage, _, _ := nr.sess.Telemetry()
			if deltaCost := afterUsage.EstimatedCostNano - beforeUsage.EstimatedCostNano; deltaCost > 0 {
				state.TotalCostNano += deltaCost
			}

			if lc.ctx.Err() != nil {
				finish(harness.LoopCancelled, "cancelled", "")
				return
			}

			if res.err != nil {
				if errors.Is(res.err, context.Canceled) {
					paused = true
					state.Status = harness.LoopPaused
					state.LastOutcome = "cancelled"
					publish()
					continue
				}
				state.ConsecutiveErrors++
				state.LastOutcome = "error"
				state.LastError = res.err.Error()
				if state.ConsecutiveErrors >= 3 {
					paused = true
					state.Status = harness.LoopPaused
					a.AppendSystem(fmt.Sprintf("Loop paused after %d consecutive errors: %s", state.ConsecutiveErrors, state.LastError))
					publish()
					continue
				}
			} else {
				state.ConsecutiveErrors = 0
				state.LastError = ""
				state.LastOutcome = "ok"
				replyText := strings.TrimSpace(res.text)
				if replyText == "" {
					replyText = nr.sess.LastAssistantText()
				}
				summary := replyText
				if len(summary) > 600 {
					summary = tailUTF8(summary, 600)
				}
				state.LastSummary = summary

				if state.Config.UntilMatch != "" && harness.EvaluateLoopUntilMatch(state.Config.UntilMatch, replyText) {
					finish(harness.LoopCompleted, "until_met", fmt.Sprintf("Loop completed at iteration %d: matched stop condition.", state.Iteration))
					return
				}
				if state.Config.UntilCmd != "" {
					met, out, denied := nr.sess.EvaluateLoopUntilCmd(lc.ctx, state.Config.UntilCmd)
					state.LastUntilOut = truncateUTF8(out, 1200)
					if denied {
						paused = true
						state.Status = harness.LoopPaused
						state.LastError = "until command denied by permission policy"
						a.AppendSystem("Loop paused: " + state.LastError)
						publish()
						continue
					}
					if met {
						finish(harness.LoopCompleted, "until_met", fmt.Sprintf("Loop completed at iteration %d: %q passed.", state.Iteration, state.Config.UntilCmd))
						return
					}
				}
			}
		}

		if state.Config.MaxIterations > 0 && state.Iteration >= state.Config.MaxIterations {
			finish(harness.LoopCompleted, state.LastOutcome, fmt.Sprintf("Loop completed (%d/%d iteration(s)).", state.Iteration, state.Config.MaxIterations))
			return
		}

		waitDur := state.Config.Cooldown
		if state.Config.Kind == harness.LoopKindPeriodic {
			waitDur = state.Config.Interval
		} else if waitDur <= 0 {
			waitDur = time.Second
		}
		state.Status = harness.LoopWaiting
		state.NextRunAt = time.Now().UTC().Add(waitDur)
		publish()

		timer := time.NewTimer(waitDur)
		select {
		case <-timer.C:
		case <-lc.now:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
		case <-lc.pause:
			if !timer.Stop() {
				select {
				case <-timer.C:
				default:
				}
			}
			paused = true
			state.Status = harness.LoopPaused
			state.NextRunAt = time.Time{}
			publish()
		case <-deadline:
			timer.Stop()
			finish(harness.LoopCompleted, "timeout", "Loop completed: timeout reached.")
			return
		case <-lc.ctx.Done():
			timer.Stop()
			finish(harness.LoopCancelled, "cancelled", "")
			return
		}
	}
}

// PauseLoop pauses an active /loop run (stopping the timer until /loop resume or /loop now).
func (a *AgentController) PauseLoop() error {
	a.mu.Lock()
	lc := a.loopCtrl
	st := a.loopState
	a.mu.Unlock()
	if lc == nil || st == nil {
		return errors.New("no active /loop run to pause")
	}
	if st.Status == harness.LoopPaused {
		return errors.New("loop is already paused")
	}
	if st.Status != harness.LoopRunning && st.Status != harness.LoopWaiting {
		return errors.New("no active /loop run to pause")
	}
	select {
	case lc.pause <- struct{}{}:
	default:
	}
	return nil
}

// ResumeLoop resumes a paused /loop run.
func (a *AgentController) ResumeLoop() error {
	a.mu.Lock()
	lc := a.loopCtrl
	st := a.loopState
	a.mu.Unlock()
	if lc == nil || st == nil {
		return errors.New("no active /loop run to resume")
	}
	if st.Status != harness.LoopPaused {
		return errors.New("loop is not paused")
	}
	select {
	case lc.resume <- struct{}{}:
	default:
	}
	return nil
}

// TriggerLoopNow triggers the next waiting/paused /loop iteration immediately.
func (a *AgentController) TriggerLoopNow() error {
	a.mu.Lock()
	lc := a.loopCtrl
	st := a.loopState
	a.mu.Unlock()
	if lc == nil || st == nil {
		return errors.New("no active /loop run to trigger")
	}
	if st.Status != harness.LoopWaiting && st.Status != harness.LoopPaused {
		return errors.New("loop is already running an iteration")
	}
	select {
	case lc.now <- struct{}{}:
	default:
	}
	return nil
}

// StopLoop stops any active /loop run and waits for its background goroutine to finish.
func (a *AgentController) StopLoop() error {
	a.mu.Lock()
	has := a.loopCtrl != nil || (a.loopState != nil && a.loopState.IsActive())
	a.mu.Unlock()
	if !has {
		return errors.New("no active /loop run to stop")
	}
	a.stopLoopController(true)
	a.AppendSystem("Loop stopped.")
	return nil
}

// Ensure stopLoopIfStoppedStatus helper keeps IDE references clear for acp stop reasons.
var _ = acp.StopReasonEndTurn
