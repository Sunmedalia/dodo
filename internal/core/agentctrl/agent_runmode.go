package agentctrl

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dodo/internal/agent/contract"
)

func (a *AgentController) signalTurnDoneLocked() {
	if a.turnDoneCh != nil {
		close(a.turnDoneCh)
		a.turnDoneCh = nil
	}
}

func (a *AgentController) stopLoopController(_ bool) {
	a.mu.Lock()
	cr, _ := a.runner.(*customBackendRunner)
	if a.loopState != nil && a.loopState.IsActive() {
		cp := *a.loopState
		cp.Status = contract.LoopCancelled
		cp.LastOutcome = "cancelled"
		cp.NextRunAt = time.Time{}
		a.loopState = &cp
	}
	a.mu.Unlock()
	if cr != nil && cr.sess != nil {
		if gl, ok := cr.sess.(GoalLoopSession); ok {
			_ = gl.StopLoop()
		}
	}
}

func (a *AgentController) ensureGoalLoopSessionReady(ctx context.Context) (*customBackendRunner, GoalLoopSession, error) {
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return nil, nil, errors.New("agent controller is closed")
	}
	if !a.isNative {
		a.mu.Unlock()
		return nil, nil, errors.New("goal/loop modes require the built-in dodo agent")
	}
	if cr, ok := a.runner.(*customBackendRunner); ok && cr != nil && cr.sess != nil {
		a.mu.Unlock()
		gl, ok := cr.sess.(GoalLoopSession)
		if !ok {
			return nil, nil, errors.New("goal/loop modes are not supported by the active agent backend")
		}
		return cr, gl, nil
	}
	onSession := a.onNewGroupSession
	a.mu.Unlock()

	init, err := a.openBackendRunner(ctx, "")
	if err != nil {
		return nil, nil, err
	}
	gl, ok := init.runner.sess.(GoalLoopSession)
	if !ok {
		init.runner.Close()
		return nil, nil, errors.New("goal/loop modes are not supported by the active agent backend")
	}
	if !a.installBackendRunner(ctx, init, nil) {
		return nil, nil, context.Canceled
	}
	if onSession != nil {
		onSession(init.runner.sess.SessionID())
	}
	return init.runner, gl, nil
}

// StartGoal begins an autonomous /goal run through the active GoalLoopSession.
func (a *AgentController) StartGoal(cfg contract.GoalConfig, focusPaths []string) error {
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
	a.goalState = &contract.GoalState{
		Config:    cfg,
		Status:    contract.GoalRunning,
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
		_, gl, err := a.ensureGoalLoopSessionReady(ctx)
		if err != nil {
			a.finishGoalTurn(ctx, nil, err)
			return
		}
		st, gerr := gl.RunGoal(ctx, cfg, focusPaths)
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
	cp := contract.CloneGoalState(a.goalState)
	cp.Status = contract.GoalRunning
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
		_, gl, err := a.ensureGoalLoopSessionReady(ctx)
		if err != nil {
			a.finishGoalTurn(ctx, nil, err)
			return
		}
		st, gerr := gl.ResumeGoal(ctx, extraIters)
		a.finishGoalTurn(ctx, &st, gerr)
	}()
	return nil
}

func (a *AgentController) finishGoalTurn(ctx context.Context, st *contract.GoalState, err error) {
	a.mu.Lock()
	if st != nil {
		a.goalState = contract.CloneGoalState(st)
	} else if a.goalState != nil && a.goalState.Status == contract.GoalRunning {
		cp := contract.CloneGoalState(a.goalState)
		if ctx.Err() != nil {
			cp.Status = contract.GoalCancelled
		} else {
			cp.Status = contract.GoalFailed
		}
		cp.UpdatedAt = time.Now().UTC()
		a.goalState = cp
	}
	a.finishOpenThinkingLocked(a.cfg.NativeAgent.UI)
	a.turnActive = false
	a.cancel = nil
	a.signalTurnDoneLocked()
	rebuildCR, _ := a.runner.(*customBackendRunner)
	needSync := rebuildCR != nil && (a.pendingProviderRebuild || a.appliedCfgVersion != a.cfgVersion)
	switch {
	case err != nil && !errors.Is(err, context.Canceled):
		a.state = "error"
		a.lastError = err.Error()
		a.appendItemLocked(TranscriptItem{Kind: ItemError, Text: a.lastError, CreatedAt: time.Now()})
	case st != nil && st.Status == contract.GoalCompleted:
		a.state = "completed"
		a.completedAt = time.Now()
		msg := fmt.Sprintf("Goal completed in %d/%d iteration(s).", st.Iteration, st.Config.MaxIterations)
		if st.Summary != "" {
			msg += " " + st.Summary
		}
		a.appendSystemLocked(msg)
	case st != nil && (st.Status == contract.GoalPaused || st.Status == contract.GoalBlocked):
		a.state = "paused"
		if st.BlockerReason != "" {
			a.appendSystemLocked("Goal " + string(st.Status) + ": " + st.BlockerReason)
		}
	case ctx.Err() != nil || (st != nil && st.Status == contract.GoalCancelled):
		a.state = "cancelled"
	default:
		a.state = "ready"
	}
	a.mu.Unlock()
	if needSync {
		a.syncBackendRunnerConfig(rebuildCR)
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
	cr, _ := a.runner.(*customBackendRunner)
	active := a.goalState != nil && a.goalState.IsActive()
	a.mu.RUnlock()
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
	cr, _ := a.runner.(*customBackendRunner)
	if a.goalState.IsActive() && a.cancel != nil {
		a.cancel()
	}
	a.mu.Unlock()
	if cr != nil && cr.sess != nil {
		if gl, ok := cr.sess.(GoalLoopSession); ok {
			if st, _ := gl.StopGoal(); st != nil {
				a.mu.Lock()
				a.goalState = contract.CloneGoalState(st)
				a.mu.Unlock()
			}
			a.AppendSystem("Goal stopped.")
			return nil
		}
	}
	a.mu.Lock()
	if a.goalState != nil {
		cp := *a.goalState
		cp.Status = contract.GoalCancelled
		a.goalState = &cp
	}
	a.mu.Unlock()
	a.AppendSystem("Goal stopped.")
	return nil
}

// StartLoop delegates continuous or periodic /loop execution to the unified runtime GoalLoopSession.
func (a *AgentController) StartLoop(cfg contract.LoopConfig) error {
	a.mu.RLock()
	if a.closed {
		a.mu.RUnlock()
		return errors.New("agent controller is closed")
	}
	if !a.isNative {
		a.mu.RUnlock()
		return errors.New("goal/loop modes require the built-in dodo agent")
	}
	if a.goalState != nil && a.goalState.IsActive() {
		a.mu.RUnlock()
		return errors.New("stop the active /goal run before starting /loop")
	}
	if a.loopState != nil && a.loopState.IsActive() {
		a.mu.RUnlock()
		return errors.New("a /loop run is already active; use /loop pause or /loop stop first")
	}
	defaultMax := a.cfg.NativeAgent.EffectiveLoopDefaultMaxIterations()
	a.mu.RUnlock()

	_, gl, err := a.ensureGoalLoopSessionReady(context.Background())
	if err != nil {
		return err
	}
	if err := gl.StartLoop(cfg, defaultMax); err != nil {
		return err
	}
	if st := gl.LoopState(); st != nil {
		a.mu.Lock()
		a.loopState = contract.CloneLoopState(st)
		desc := fmt.Sprintf("Started continuous loop (max %d): %s", st.Config.MaxIterations, st.Config.Prompt)
		if st.Config.Kind == contract.LoopKindPeriodic {
			if st.Config.MaxIterations > 0 {
				desc = fmt.Sprintf("Started periodic loop (every %s, max %d): %s", st.Config.Interval, st.Config.MaxIterations, st.Config.Prompt)
			} else {
				desc = fmt.Sprintf("Started periodic loop (every %s): %s", st.Config.Interval, st.Config.Prompt)
			}
		}
		a.appendSystemLocked(desc)
		a.mu.Unlock()
		a.emitNotify()
	}
	return nil
}

// PauseLoop pauses an active /loop run.
func (a *AgentController) PauseLoop() error {
	a.mu.RLock()
	cr, _ := a.runner.(*customBackendRunner)
	a.mu.RUnlock()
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
func (a *AgentController) ResumeLoop() error {
	a.mu.RLock()
	cr, _ := a.runner.(*customBackendRunner)
	a.mu.RUnlock()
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
func (a *AgentController) TriggerLoopNow() error {
	a.mu.RLock()
	cr, _ := a.runner.(*customBackendRunner)
	a.mu.RUnlock()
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
func (a *AgentController) StopLoop() error {
	a.mu.RLock()
	cr, _ := a.runner.(*customBackendRunner)
	has := a.loopState != nil && a.loopState.IsActive()
	a.mu.RUnlock()
	if cr != nil && cr.sess != nil {
		if gl, ok := cr.sess.(GoalLoopSession); ok {
			if err := gl.StopLoop(); err != nil && !has {
				return err
			}
			a.mu.Lock()
			if st := gl.LoopState(); st != nil {
				a.loopState = contract.CloneLoopState(st)
			}
			a.mu.Unlock()
			a.AppendSystem("Loop stopped.")
			return nil
		}
	}
	if !has {
		return errors.New("no active /loop run to stop")
	}
	a.stopLoopController(true)
	a.AppendSystem("Loop stopped.")
	return nil
}
