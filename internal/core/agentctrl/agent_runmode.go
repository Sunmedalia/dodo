package agentctrl

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dodo/internal/agent/contract"
)

func (t *turnTracker) stopLoopController(_ bool) {
	t.ctrl.mu.Lock()
	cr, _ := t.ctrl.runner.(*customBackendRunner)
	if t.loopState != nil && t.loopState.IsActive() {
		cp := *t.loopState
		cp.Status = contract.LoopCancelled
		cp.LastOutcome = "cancelled"
		cp.NextRunAt = time.Time{}
		t.loopState = &cp
	}
	t.ctrl.mu.Unlock()
	if cr != nil && cr.sess != nil {
		if gl, ok := cr.sess.(GoalLoopSession); ok {
			_ = gl.StopLoop()
		}
	}
}

func (t *turnTracker) ensureGoalLoopSessionReady(ctx context.Context) (*customBackendRunner, GoalLoopSession, error) {
	t.ctrl.mu.Lock()
	if t.ctrl.closed {
		t.ctrl.mu.Unlock()
		return nil, nil, errors.New("agent controller is closed")
	}
	if !t.ctrl.sessionConfig.isNative {
		t.ctrl.mu.Unlock()
		return nil, nil, errors.New("goal/loop modes require the built-in dodo agent")
	}
	if cr, ok := t.ctrl.runner.(*customBackendRunner); ok && cr != nil && cr.sess != nil {
		t.ctrl.mu.Unlock()
		gl, ok := cr.sess.(GoalLoopSession)
		if !ok {
			return nil, nil, errors.New("goal/loop modes are not supported by the active agent backend")
		}
		return cr, gl, nil
	}
	onSession := t.ctrl.sessionConfig.onNewGroupSession
	t.ctrl.mu.Unlock()

	init, err := t.ctrl.openBackendRunner(ctx, "")
	if err != nil {
		return nil, nil, err
	}
	gl, ok := init.runner.sess.(GoalLoopSession)
	if !ok {
		init.runner.Close()
		return nil, nil, errors.New("goal/loop modes are not supported by the active agent backend")
	}
	if !t.ctrl.sessionConfig.installBackendRunner(ctx, init, nil) {
		return nil, nil, context.Canceled
	}
	if onSession != nil {
		onSession(init.runner.sess.SessionID())
	}
	return init.runner, gl, nil
}

// StartGoal begins an autonomous /goal run through the active GoalLoopSession.
func (t *turnTracker) StartGoal(cfg contract.GoalConfig, focusPaths []string) error {
	cfg.Objective = strings.TrimSpace(cfg.Objective)
	if cfg.Objective == "" {
		return errors.New("goal objective cannot be empty")
	}
	t.ctrl.mu.Lock()
	if t.ctrl.closed {
		t.ctrl.mu.Unlock()
		return errors.New("agent controller is closed")
	}
	if !t.ctrl.sessionConfig.isNative {
		t.ctrl.mu.Unlock()
		return errors.New("goal/loop modes require the built-in dodo agent")
	}
	if t.turnActive || t.ctrl.switching {
		t.ctrl.mu.Unlock()
		return errors.New("wait for the active turn before starting /goal")
	}
	if t.loopState != nil && t.loopState.IsActive() {
		t.ctrl.mu.Unlock()
		return errors.New("stop the active /loop run before starting /goal")
	}
	if t.goalState != nil && t.goalState.IsActive() {
		t.ctrl.mu.Unlock()
		return errors.New("a /goal run is already active; use /goal pause or /goal stop first")
	}
	if cfg.MaxIterations <= 0 {
		cfg.MaxIterations = t.ctrl.sessionConfig.cfg.NativeAgent.EffectiveGoalMaxIterations()
	}
	ctx, cancel := context.WithCancel(context.Background())
	now := time.Now().UTC()
	t.cancel = cancel
	t.turnActive = true
	t.turnStartedAt = now
	t.goalState = &contract.GoalState{
		Config:    cfg,
		Status:    contract.GoalRunning,
		StartedAt: now,
		UpdatedAt: now,
	}
	t.state = "thinking"
	t.lastError = ""
	t.ctrl.transcriptStore.appendSystemLocked(fmt.Sprintf("Started goal (max %d iters): %s", cfg.MaxIterations, cfg.Objective))
	t.ctrl.mu.Unlock()
	t.ctrl.emitNotify()
	t.ctrl.emitMuxEvent("agent.turn_start", "goal")

	go func() {
		defer cancel()
		_, gl, err := t.ensureGoalLoopSessionReady(ctx)
		if err != nil {
			t.finishGoalTurn(ctx, nil, err)
			return
		}
		st, gerr := gl.RunGoal(ctx, cfg, focusPaths)
		t.finishGoalTurn(ctx, &st, gerr)
	}()
	return nil
}

// ResumeGoal resumes a paused or blocked /goal run.
func (t *turnTracker) ResumeGoal(extraIters int) error {
	t.ctrl.mu.Lock()
	if t.ctrl.closed {
		t.ctrl.mu.Unlock()
		return errors.New("agent controller is closed")
	}
	if !t.ctrl.sessionConfig.isNative {
		t.ctrl.mu.Unlock()
		return errors.New("goal/loop modes require the built-in dodo agent")
	}
	if t.turnActive || t.ctrl.switching {
		t.ctrl.mu.Unlock()
		return errors.New("wait for the active turn before resuming /goal")
	}
	if t.loopState != nil && t.loopState.IsActive() {
		t.ctrl.mu.Unlock()
		return errors.New("stop the active /loop run before resuming /goal")
	}
	if t.goalState == nil || !t.goalState.IsResumable() {
		t.ctrl.mu.Unlock()
		return errors.New("no paused or blocked goal to resume")
	}
	ctx, cancel := context.WithCancel(context.Background())
	t.cancel = cancel
	t.turnActive = true
	t.turnStartedAt = time.Now()
	cp := contract.CloneGoalState(t.goalState)
	cp.Status = contract.GoalRunning
	cp.UpdatedAt = time.Now().UTC()
	t.goalState = cp
	t.state = "thinking"
	t.lastError = ""
	t.ctrl.transcriptStore.appendSystemLocked("Resuming goal…")
	t.ctrl.mu.Unlock()
	t.ctrl.emitNotify()
	t.ctrl.emitMuxEvent("agent.turn_start", "goal-resume")

	go func() {
		defer cancel()
		_, gl, err := t.ensureGoalLoopSessionReady(ctx)
		if err != nil {
			t.finishGoalTurn(ctx, nil, err)
			return
		}
		st, gerr := gl.ResumeGoal(ctx, extraIters)
		t.finishGoalTurn(ctx, &st, gerr)
	}()
	return nil
}

func (t *turnTracker) finishGoalTurn(ctx context.Context, st *contract.GoalState, err error) {
	t.ctrl.mu.Lock()
	if st != nil {
		t.goalState = contract.CloneGoalState(st)
	} else if t.goalState != nil && t.goalState.Status == contract.GoalRunning {
		cp := contract.CloneGoalState(t.goalState)
		if ctx.Err() != nil {
			cp.Status = contract.GoalCancelled
		} else {
			cp.Status = contract.GoalFailed
		}
		cp.UpdatedAt = time.Now().UTC()
		t.goalState = cp
	}
	t.ctrl.transcriptStore.finishOpenThinkingLocked(t.ctrl.sessionConfig.cfg.NativeAgent.UI)
	t.turnActive = false
	t.cancel = nil
	t.signalTurnDoneLocked()
	rebuildCR, _ := t.ctrl.runner.(*customBackendRunner)
	needSync := rebuildCR != nil && t.ctrl.sessionConfig.needsRunnerConfigSyncLocked()
	switch {
	case err != nil && !errors.Is(err, context.Canceled):
		t.state = "error"
		t.lastError = err.Error()
		t.ctrl.transcriptStore.appendErrorLocked(t.lastError)
	case st != nil && st.Status == contract.GoalCompleted:
		t.state = "completed"
		t.completedAt = time.Now()
		msg := fmt.Sprintf("Goal completed in %d/%d iteration(s).", st.Iteration, st.Config.MaxIterations)
		if st.Summary != "" {
			msg += " " + st.Summary
		}
		t.ctrl.transcriptStore.appendSystemLocked(msg)
	case st != nil && (st.Status == contract.GoalPaused || st.Status == contract.GoalBlocked):
		t.state = "paused"
		if st.BlockerReason != "" {
			t.ctrl.transcriptStore.appendSystemLocked("Goal " + string(st.Status) + ": " + st.BlockerReason)
		}
	case ctx.Err() != nil || (st != nil && st.Status == contract.GoalCancelled):
		t.state = "cancelled"
	default:
		t.state = "ready"
	}
	t.ctrl.mu.Unlock()
	if needSync {
		t.ctrl.sessionConfig.syncBackendRunnerConfig(rebuildCR)
	}
	t.ctrl.emitNotify()
	t.ctrl.emitMuxEvent("agent.turn_end", "goal")
	if t.ctrl.review != nil {
		go func() { _ = t.ctrl.review.RefreshFromGit(context.Background()) }()
	}
}

// PauseGoal requests the active /goal run to pause cleanly.
func (t *turnTracker) PauseGoal() error {
	t.ctrl.mu.RLock()
	cr, _ := t.ctrl.runner.(*customBackendRunner)
	active := t.goalState != nil && t.goalState.IsActive()
	t.ctrl.mu.RUnlock()
	if !active || cr == nil || cr.sess == nil {
		return errors.New("no active /goal run to pause")
	}
	gl, ok := cr.sess.(GoalLoopSession)
	if !ok {
		return errors.New("active agent backend does not support goal pause")
	}
	if err := gl.PauseGoal(true); err != nil {
		return err
	}
	t.ctrl.transcriptStore.AppendSystem("Pausing goal…")
	return nil
}

// StopGoal cancels any active or paused /goal run.
func (t *turnTracker) StopGoal() error {
	t.ctrl.mu.Lock()
	if t.goalState == nil {
		t.ctrl.mu.Unlock()
		return errors.New("no /goal run in this session")
	}
	cr, _ := t.ctrl.runner.(*customBackendRunner)
	if t.goalState.IsActive() && t.cancel != nil {
		t.cancel()
	}
	t.ctrl.mu.Unlock()
	if cr != nil && cr.sess != nil {
		if gl, ok := cr.sess.(GoalLoopSession); ok {
			if st, _ := gl.StopGoal(); st != nil {
				t.ctrl.mu.Lock()
				t.goalState = contract.CloneGoalState(st)
				t.ctrl.mu.Unlock()
			}
			t.ctrl.transcriptStore.AppendSystem("Goal stopped.")
			return nil
		}
	}
	t.ctrl.mu.Lock()
	if t.goalState != nil {
		cp := *t.goalState
		cp.Status = contract.GoalCancelled
		t.goalState = &cp
	}
	t.ctrl.mu.Unlock()
	t.ctrl.transcriptStore.AppendSystem("Goal stopped.")
	return nil
}

// StartLoop delegates continuous or periodic /loop execution to the unified runtime GoalLoopSession.
func (t *turnTracker) StartLoop(cfg contract.LoopConfig) error {
	t.ctrl.mu.RLock()
	if t.ctrl.closed {
		t.ctrl.mu.RUnlock()
		return errors.New("agent controller is closed")
	}
	if !t.ctrl.sessionConfig.isNative {
		t.ctrl.mu.RUnlock()
		return errors.New("goal/loop modes require the built-in dodo agent")
	}
	if t.goalState != nil && t.goalState.IsActive() {
		t.ctrl.mu.RUnlock()
		return errors.New("stop the active /goal run before starting /loop")
	}
	if t.loopState != nil && t.loopState.IsActive() {
		t.ctrl.mu.RUnlock()
		return errors.New("a /loop run is already active; use /loop pause or /loop stop first")
	}
	defaultMax := t.ctrl.sessionConfig.cfg.NativeAgent.EffectiveLoopDefaultMaxIterations()
	t.ctrl.mu.RUnlock()

	_, gl, err := t.ensureGoalLoopSessionReady(context.Background())
	if err != nil {
		return err
	}
	if err := gl.StartLoop(cfg, defaultMax); err != nil {
		return err
	}
	if st := gl.LoopState(); st != nil {
		t.ctrl.mu.Lock()
		t.loopState = contract.CloneLoopState(st)
		desc := fmt.Sprintf("Started continuous loop (max %d): %s", st.Config.MaxIterations, st.Config.Prompt)
		if st.Config.Kind == contract.LoopKindPeriodic {
			if st.Config.MaxIterations > 0 {
				desc = fmt.Sprintf("Started periodic loop (every %s, max %d): %s", st.Config.Interval, st.Config.MaxIterations, st.Config.Prompt)
			} else {
				desc = fmt.Sprintf("Started periodic loop (every %s): %s", st.Config.Interval, st.Config.Prompt)
			}
		}
		t.ctrl.transcriptStore.appendSystemLocked(desc)
		t.ctrl.mu.Unlock()
		t.ctrl.emitNotify()
	}
	return nil
}

// PauseLoop pauses an active /loop run.
func (t *turnTracker) PauseLoop() error {
	t.ctrl.mu.RLock()
	cr, _ := t.ctrl.runner.(*customBackendRunner)
	t.ctrl.mu.RUnlock()
	if cr == nil || cr.sess == nil {
		return errors.New("no active /loop run to pause")
	}
	gl, ok := cr.sess.(GoalLoopSession)
	if !ok {
		return errors.New("active agent backend does not support loop")
	}
	return gl.PauseLoop()
}

// ResumeLoop resumes a paused /loop run.
func (t *turnTracker) ResumeLoop() error {
	t.ctrl.mu.RLock()
	cr, _ := t.ctrl.runner.(*customBackendRunner)
	t.ctrl.mu.RUnlock()
	if cr == nil || cr.sess == nil {
		return errors.New("no active /loop run to resume")
	}
	gl, ok := cr.sess.(GoalLoopSession)
	if !ok {
		return errors.New("active agent backend does not support loop")
	}
	return gl.ResumeLoop()
}

// TriggerLoopNow triggers the next waiting or paused /loop iteration immediately.
func (t *turnTracker) TriggerLoopNow() error {
	t.ctrl.mu.RLock()
	cr, _ := t.ctrl.runner.(*customBackendRunner)
	t.ctrl.mu.RUnlock()
	if cr == nil || cr.sess == nil {
		return errors.New("no active /loop run to trigger")
	}
	gl, ok := cr.sess.(GoalLoopSession)
	if !ok {
		return errors.New("active agent backend does not support loop")
	}
	return gl.TriggerLoopNow()
}

// StopLoop stops any active /loop run and waits for cleanup.
func (t *turnTracker) StopLoop() error {
	t.ctrl.mu.RLock()
	cr, _ := t.ctrl.runner.(*customBackendRunner)
	has := t.loopState != nil && t.loopState.IsActive()
	t.ctrl.mu.RUnlock()
	if cr != nil && cr.sess != nil {
		if gl, ok := cr.sess.(GoalLoopSession); ok {
			if err := gl.StopLoop(); err != nil && !has {
				return err
			}
			t.ctrl.mu.Lock()
			if st := gl.LoopState(); st != nil {
				t.loopState = contract.CloneLoopState(st)
			}
			t.ctrl.mu.Unlock()
			t.ctrl.transcriptStore.AppendSystem("Loop stopped.")
			return nil
		}
	}
	if !has {
		return errors.New("no active /loop run to stop")
	}
	t.stopLoopController(true)
	t.ctrl.transcriptStore.AppendSystem("Loop stopped.")
	return nil
}
