package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"

	"dodo/internal/agent/harness"
)

type loopController struct {
	ctx    context.Context
	cancel context.CancelFunc
	pause  chan struct{}
	resume chan struct{}
	now    chan struct{}
	done   chan struct{}
}

func cloneGoalState(g *harness.GoalState) *harness.GoalState {
	if g == nil {
		return nil
	}
	cp := *g
	return &cp
}

func cloneLoopState(l *harness.LoopState) *harness.LoopState {
	if l == nil {
		return nil
	}
	cp := *l
	return &cp
}

// GoalState returns a thread-safe snapshot copy of the current Goal run state.
func (s *Session) GoalState() *harness.GoalState {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	st := cloneGoalState(s.goalState)
	s.mu.Unlock()
	if st == nil && s.sess != nil {
		return cloneGoalState(s.sess.GoalState())
	}
	return st
}

// LoopState returns a thread-safe snapshot copy of the current Loop run state.
func (s *Session) LoopState() *harness.LoopState {
	if s == nil {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneLoopState(s.loopState)
}

// StartGoal begins an autonomous /goal run asynchronously on this session.
func (s *Session) StartGoal(ctx context.Context, cfg harness.GoalConfig, focusPaths []string) error {
	if s == nil || s.sess == nil {
		return errors.New("session is closed")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.loopState != nil && s.loopState.IsActive() {
		s.mu.Unlock()
		return errors.New("stop the active /loop run before starting /goal")
	}
	s.mu.Unlock()

	turnID, turnCtx, cancel, err := s.beginTurn(ctx)
	if err != nil {
		return err
	}
	s.publish(RuntimeEvent{TurnID: turnID, Kind: EventTurnStarted})
	go func() {
		defer cancel()
		gState, gErr := s.sess.RunGoal(turnCtx, cfg, focusPaths)
		s.finishGoalTurn(turnID, turnCtx, gState, gErr)
	}()
	return nil
}

// RunGoalSync runs an autonomous /goal loop synchronously with optional focusPaths.
func (s *Session) RunGoalSync(ctx context.Context, cfg harness.GoalConfig, focusPaths []string) (harness.GoalState, error) {
	if s == nil || s.sess == nil {
		return harness.GoalState{}, errors.New("session is closed")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	s.mu.Lock()
	if s.loopState != nil && s.loopState.IsActive() {
		s.mu.Unlock()
		return harness.GoalState{}, errors.New("stop the active /loop run before starting /goal")
	}
	s.mu.Unlock()
	turnID, turnCtx, cancel, err := s.beginTurn(ctx)
	if err != nil {
		return harness.GoalState{}, err
	}
	defer cancel()
	s.publish(RuntimeEvent{TurnID: turnID, Kind: EventTurnStarted})
	gState, gErr := s.sess.RunGoal(turnCtx, cfg, focusPaths)
	s.finishGoalTurn(turnID, turnCtx, gState, gErr)
	return gState, gErr
}

// ResumeGoalSync resumes a paused or blocked /goal run synchronously.
func (s *Session) ResumeGoalSync(ctx context.Context, extraIters int) (harness.GoalState, error) {
	if s == nil || s.sess == nil {
		return harness.GoalState{}, errors.New("session is closed")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	turnID, turnCtx, cancel, err := s.beginTurn(ctx)
	if err != nil {
		return harness.GoalState{}, err
	}
	defer cancel()
	s.publish(RuntimeEvent{TurnID: turnID, Kind: EventTurnStarted})
	gState, gErr := s.sess.ResumeGoal(turnCtx, extraIters)
	s.finishGoalTurn(turnID, turnCtx, gState, gErr)
	return gState, gErr
}

// ResumeGoal resumes a paused or blocked /goal run asynchronously.
func (s *Session) ResumeGoal(ctx context.Context, extraIters int) error {
	if s == nil || s.sess == nil {
		return errors.New("session is closed")
	}
	if ctx == nil {
		ctx = context.Background()
	}
	turnID, turnCtx, cancel, err := s.beginTurn(ctx)
	if err != nil {
		return err
	}
	s.publish(RuntimeEvent{TurnID: turnID, Kind: EventTurnStarted})
	go func() {
		defer cancel()
		gState, gErr := s.sess.ResumeGoal(turnCtx, extraIters)
		s.finishGoalTurn(turnID, turnCtx, gState, gErr)
	}()
	return nil
}

func (s *Session) finishGoalTurn(turnID string, turnCtx context.Context, gState harness.GoalState, gErr error) {
	status := TurnFailed
	stopReason := string(gState.Status)
	switch gState.Status {
	case harness.GoalCompleted:
		status = TurnCompleted
	case harness.GoalCancelled:
		status = TurnCancelled
	case harness.GoalPaused, harness.GoalBlocked:
		status = TurnIncomplete
	default:
		if errors.Is(turnCtx.Err(), context.Canceled) {
			status = TurnCancelled
		} else if errors.Is(turnCtx.Err(), context.DeadlineExceeded) {
			status = TurnIncomplete
		}
	}
	s.mu.Lock()
	s.goalState = cloneGoalState(&gState)
	s.mu.Unlock()
	gsCopy := cloneGoalState(&gState)
	s.publish(RuntimeEvent{TurnID: turnID, Kind: EventGoalUpdated, GoalState: gsCopy})

	tot, _, _ := s.sess.Telemetry()
	text := strings.TrimSpace(gState.Summary)
	if text == "" {
		text = strings.TrimSpace(s.sess.LastAssistantText())
	}
	res := TurnResult{
		TurnID:     turnID,
		SessionID:  s.SessionID(),
		InstanceID: s.instanceID,
		Status:     status,
		StopReason: stopReason,
		Text:       text,
		Usage:      tot,
		Err:        gErr,
	}
	if gErr != nil {
		res.Error = gErr.Error()
	}
	cp := res
	s.publish(RuntimeEvent{TurnID: turnID, Kind: EventTurnFinished, TurnResult: &cp})
	s.endTurn(turnID, &res)
}

// PauseGoal requests pausing the active /goal run (optionally cancelling the current step).
func (s *Session) PauseGoal(cancelStep bool) error {
	if s == nil || s.sess == nil {
		return errors.New("session is closed")
	}
	st := s.sess.GoalState()
	if st == nil || st.Status != harness.GoalRunning {
		return errors.New("no running /goal to pause")
	}
	s.sess.RequestPauseGoal(cancelStep)
	if cancelStep {
		s.Cancel()
	}
	return nil
}

// StopGoal stops the active /goal run and returns its final state.
func (s *Session) StopGoal() (*harness.GoalState, error) {
	if s == nil || s.sess == nil {
		return nil, errors.New("session is closed")
	}
	s.Cancel()
	st := s.sess.StopGoal()
	s.mu.Lock()
	if st != nil {
		s.goalState = cloneGoalState(st)
	} else if s.goalState != nil {
		cp := *s.goalState
		cp.Status = harness.GoalCancelled
		s.goalState = &cp
		st = cloneGoalState(s.goalState)
	}
	s.mu.Unlock()
	if st != nil {
		s.publish(RuntimeEvent{Kind: EventGoalUpdated, GoalState: cloneGoalState(st)})
	}
	return st, nil
}

// StartLoop starts a managed periodic or continuous /loop controller on this session.
func (s *Session) StartLoop(cfg harness.LoopConfig, defaultMaxIterations int) error {
	if s == nil || s.sess == nil {
		return errors.New("session is closed")
	}
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return errors.New("session is closed")
	}
	if s.goalState != nil && s.goalState.IsActive() {
		s.mu.Unlock()
		return errors.New("stop the active /goal run before starting /loop")
	}
	if s.loopState != nil && s.loopState.IsActive() {
		s.mu.Unlock()
		return errors.New("a /loop run is already active; pause or stop it first")
	}
	norm, err := harness.NormalizeLoopConfig(cfg, defaultMaxIterations)
	if err != nil {
		s.mu.Unlock()
		return err
	}
	ctx, cancel := context.WithCancel(context.Background())
	lc := &loopController{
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
	s.loopCtrl = lc
	s.loopState = cloneLoopState(state)
	s.mu.Unlock()

	s.publish(RuntimeEvent{Kind: EventLoopUpdated, LoopState: cloneLoopState(state)})
	go s.runManagedLoop(lc, *state)
	return nil
}

func (s *Session) waitTurnIdle(ctx context.Context) bool {
	for {
		s.mu.Lock()
		if s.closed {
			s.mu.Unlock()
			return false
		}
		if !s.activeTurn {
			s.mu.Unlock()
			return true
		}
		done := s.turnDone
		s.mu.Unlock()
		if done == nil {
			return true
		}
		select {
		case <-ctx.Done():
			return false
		case <-done:
		}
	}
}

func (s *Session) runManagedLoop(lc *loopController, state harness.LoopState) {
	defer close(lc.done)
	defer func() {
		s.mu.Lock()
		if s.loopCtrl == lc {
			s.loopCtrl = nil
		}
		s.mu.Unlock()
		if s.sess != nil {
			s.sess.SetLoopState(nil)
		}
	}()

	var deadline <-chan time.Time
	if state.Config.Timeout > 0 {
		t := time.NewTimer(state.Config.Timeout)
		defer t.Stop()
		deadline = t.C
	}

	publish := func() {
		s.mu.Lock()
		s.loopState = cloneLoopState(&state)
		s.mu.Unlock()
		if s.sess != nil {
			if state.Status == harness.LoopRunning {
				s.sess.SetLoopState(&state)
			} else {
				s.sess.SetLoopState(nil)
			}
		}
		s.publish(RuntimeEvent{Kind: EventLoopUpdated, LoopState: cloneLoopState(&state)})
	}

	finish := func(status harness.LoopStatus, outcome string) {
		state.Status = status
		if outcome != "" {
			state.LastOutcome = outcome
		}
		state.NextRunAt = time.Time{}
		publish()
	}

	drainSignals := func(ch chan struct{}) {
		for {
			select {
			case <-ch:
			default:
				return
			}
		}
	}

	var baselineLeaf string
	baselineCaptured := false
	paused := false

	for {
		if paused {
			drainSignals(lc.resume)
			drainSignals(lc.now)
		}
		for paused {
			select {
			case <-lc.ctx.Done():
				finish(harness.LoopCancelled, "cancelled")
				return
			case <-deadline:
				finish(harness.LoopCompleted, "timeout")
				return
			case <-lc.resume:
				paused = false
				drainSignals(lc.pause)
			case <-lc.now:
				paused = false
				drainSignals(lc.pause)
			}
		}

		if !s.waitTurnIdle(lc.ctx) {
			finish(harness.LoopCancelled, "cancelled")
			return
		}
		select {
		case <-lc.ctx.Done():
			finish(harness.LoopCancelled, "cancelled")
			return
		case <-deadline:
			finish(harness.LoopCompleted, "timeout")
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
			publish()
			continue
		}

		if !baselineCaptured && s.sess.Store() != nil {
			baselineLeaf = s.sess.Store().LeafID()
			baselineCaptured = true
		}
		state.Iteration++
		state.Status = harness.LoopRunning
		state.LastRunAt = time.Now().UTC()
		state.NextRunAt = time.Time{}
		publish()

		if state.Iteration > 1 && state.Config.FreshContext {
			s.sess.ResetForFreshLoopIteration(baselineLeaf)
		}

		iterPrompt := harness.BuildLoopIterationPrompt(state)
		beforeUsage, _, _ := s.sess.Telemetry()
		res, sendErr := s.Send(lc.ctx, iterPrompt, harness.PromptOptions{})
		if sendErr != nil && strings.Contains(sendErr.Error(), "already active") {
			state.Iteration--
			state.Status = harness.LoopWaiting
			publish()
			if !s.waitTurnIdle(lc.ctx) {
				finish(harness.LoopCancelled, "cancelled")
				return
			}
			continue
		}
		afterUsage, _, _ := s.sess.Telemetry()
		if deltaCost := afterUsage.EstimatedCostNano - beforeUsage.EstimatedCostNano; deltaCost > 0 {
			state.TotalCostNano += deltaCost
		}
		if lc.ctx.Err() != nil {
			finish(harness.LoopCancelled, "cancelled")
			return
		}
		if sendErr != nil {
			if errors.Is(sendErr, context.Canceled) {
				paused = true
				state.Status = harness.LoopPaused
				state.LastOutcome = "cancelled"
				publish()
				continue
			}
			state.ConsecutiveErrors++
			state.LastOutcome = "error"
			state.LastError = sendErr.Error()
			if state.ConsecutiveErrors >= 3 {
				paused = true
				state.Status = harness.LoopPaused
			}
			publish()
			if paused {
				continue
			}
		} else {
			state.ConsecutiveErrors = 0
			state.LastError = ""
			state.LastOutcome = "ok"
			replyText := strings.TrimSpace(res.Text)
			if replyText == "" {
				replyText = s.sess.LastAssistantText()
			}
			state.LastSummary = truncateTailUTF8(replyText, 600)
			if state.Config.UntilMatch != "" && harness.EvaluateLoopUntilMatch(state.Config.UntilMatch, replyText) {
				finish(harness.LoopCompleted, "until_met")
				return
			}
			if state.Config.UntilCmd != "" {
				met, out, denied := s.sess.EvaluateLoopUntilCmd(lc.ctx, state.Config.UntilCmd)
				state.LastUntilOut = truncateHeadUTF8(out, 1200)
				if denied {
					paused = true
					state.Status = harness.LoopPaused
					state.LastError = "until command denied by permission policy"
					publish()
					continue
				}
				if met {
					finish(harness.LoopCompleted, "until_met")
					return
				}
			}
		}

		if state.Config.MaxIterations > 0 && state.Iteration >= state.Config.MaxIterations {
			finish(harness.LoopCompleted, state.LastOutcome)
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
			finish(harness.LoopCompleted, "timeout")
			return
		case <-lc.ctx.Done():
			timer.Stop()
			finish(harness.LoopCancelled, "cancelled")
			return
		}
	}
}

// PauseLoop pauses an active managed /loop run.
func (s *Session) PauseLoop() error {
	s.mu.Lock()
	lc := s.loopCtrl
	st := s.loopState
	s.mu.Unlock()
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

// ResumeLoop resumes a paused managed /loop run.
func (s *Session) ResumeLoop() error {
	s.mu.Lock()
	lc := s.loopCtrl
	st := s.loopState
	s.mu.Unlock()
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

// TriggerLoopNow runs the next waiting or paused /loop iteration immediately.
func (s *Session) TriggerLoopNow() error {
	s.mu.Lock()
	lc := s.loopCtrl
	st := s.loopState
	s.mu.Unlock()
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

// StopLoop stops any active managed /loop run and waits for cleanup.
func (s *Session) StopLoop() error {
	s.mu.Lock()
	lc := s.loopCtrl
	has := lc != nil || (s.loopState != nil && s.loopState.IsActive())
	s.mu.Unlock()
	if !has {
		return errors.New("no active /loop run to stop")
	}
	s.stopManagedLoop(true)
	return nil
}

func (s *Session) stopManagedLoop(cancelActiveTurn bool) {
	s.mu.Lock()
	lc := s.loopCtrl
	s.mu.Unlock()
	if lc != nil {
		lc.cancel()
		if cancelActiveTurn {
			s.Cancel()
		}
		<-lc.done
		return
	}
	s.mu.Lock()
	if s.loopState != nil && s.loopState.IsActive() {
		cp := *s.loopState
		cp.Status = harness.LoopCancelled
		cp.NextRunAt = time.Time{}
		s.loopState = &cp
	}
	s.mu.Unlock()
}

func truncateHeadUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…"
}

func truncateTailUTF8(s string, maxBytes int) string {
	if len(s) <= maxBytes {
		return s
	}
	start := len(s) - maxBytes
	for start < len(s) && !utf8.RuneStart(s[start]) {
		start++
	}
	return "…" + s[start:]
}
