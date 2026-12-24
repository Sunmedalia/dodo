package runtime

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"

	"dodo/internal/acp"
	"dodo/internal/agent/harness"
)

// Send executes one synchronous prompt turn and guarantees a single confirmed
// terminal TurnResult and EventTurnFinished.
func (s *Session) Send(ctx context.Context, prompt string, opts harness.PromptOptions) (TurnResult, error) {
	ch, err := s.StartTurn(ctx, prompt, opts)
	if err != nil {
		return TurnResult{}, err
	}
	res := <-ch
	return res, res.Err
}

// StartTurn starts one prompt turn asynchronously, allowing callers to inspect
// subscriptions, approve/deny tools, or cancel concurrently.
func (s *Session) StartTurn(ctx context.Context, prompt string, opts harness.PromptOptions) (<-chan TurnResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	prompt = strings.TrimSpace(prompt)
	if prompt == "" && len(opts.Images) == 0 {
		return nil, errors.New("prompt is empty")
	}
	turnID, turnCtx, cancel, err := s.beginTurn(ctx)
	if err != nil {
		return nil, err
	}
	outCh := make(chan TurnResult, 1)
	var finishOnce sync.Once
	finish := func(res TurnResult) {
		finishOnce.Do(func() {
			cancel()
			cp := res
			// Publish EventTurnFinished BEFORE signaling turnDone so Close()
			// guarantees subscribers observe EventTurnFinished before EventSessionClosed.
			s.publish(RuntimeEvent{
				TurnID:     turnID,
				Kind:       EventTurnFinished,
				TurnResult: &cp,
			})
			s.endTurn(turnID, &res)
			outCh <- res
			close(outCh)
		})
	}

	s.publish(RuntimeEvent{
		TurnID: turnID,
		Kind:   EventTurnStarted,
		Text:   prompt,
	})

	go func() {
		finished := false
		defer func() {
			if !finished {
				r := recover()
				errMsg := "panic in turn execution"
				if r != nil {
					errMsg = fmt.Sprintf("panic in turn execution: %v", r)
				}
				finish(TurnResult{
					TurnID:     turnID,
					SessionID:  s.SessionID(),
					InstanceID: s.instanceID,
					Status:     TurnFailed,
					Error:      errMsg,
					Err:        errors.New(errMsg),
				})
				if r != nil {
					panic(r)
				}
			}
		}()
		stopReason, runErr := s.sess.PromptWithOptions(turnCtx, prompt, opts)
		status := classifyTurnStatus(turnCtx, stopReason, runErr)
		tot, _, _ := s.sess.Telemetry()
		s.mu.Lock()
		text := s.activeTextBuf.String()
		s.mu.Unlock()
		res := TurnResult{
			TurnID:     turnID,
			SessionID:  s.SessionID(),
			InstanceID: s.instanceID,
			Status:     status,
			StopReason: stopReason,
			Text:       text,
			Usage:      tot,
			Err:        runErr,
		}
		if runErr != nil {
			res.Error = runErr.Error()
		}
		finished = true
		finish(res)
	}()
	return outCh, nil
}

// RunGoal runs an autonomous goal loop with a single confirmed terminal state.
func (s *Session) RunGoal(ctx context.Context, cfg harness.GoalConfig) (harness.GoalState, TurnResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	turnID, turnCtx, cancel, err := s.beginTurn(ctx)
	if err != nil {
		return harness.GoalState{}, TurnResult{}, err
	}
	finished := false
	defer func() {
		cancel()
		if !finished {
			s.endTurn(turnID, &TurnResult{Status: TurnFailed, Error: "panic in goal execution"})
		}
	}()

	s.publish(RuntimeEvent{TurnID: turnID, Kind: EventTurnStarted})
	gState, gErr := s.sess.RunGoal(turnCtx, cfg, nil)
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
	finished = true
	s.endTurn(turnID, &res)
	return gState, res, gErr
}

// RunLoop runs a scheduled/conditional loop with a single confirmed terminal state.
func (s *Session) RunLoop(ctx context.Context, cfg harness.LoopConfig) (harness.LoopState, TurnResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	turnID, turnCtx, cancel, err := s.beginTurn(ctx)
	if err != nil {
		return harness.LoopState{}, TurnResult{}, err
	}
	finished := false
	defer func() {
		cancel()
		if !finished {
			s.endTurn(turnID, &TurnResult{Status: TurnFailed, Error: "panic in loop execution"})
		}
	}()

	s.publish(RuntimeEvent{TurnID: turnID, Kind: EventTurnStarted})
	lState, lErr := harness.RunLoop(turnCtx, s.sess, cfg, nil)
	status := TurnFailed
	stopReason := string(lState.Status)
	if lState.LastOutcome == "timeout" || errors.Is(turnCtx.Err(), context.DeadlineExceeded) {
		status = TurnIncomplete
		if lState.LastOutcome == "timeout" {
			stopReason = "timeout"
		}
	} else {
		switch lState.Status {
		case harness.LoopCompleted:
			status = TurnCompleted
		case harness.LoopCancelled:
			status = TurnCancelled
		case harness.LoopPaused:
			status = TurnIncomplete
		default:
			if errors.Is(turnCtx.Err(), context.Canceled) {
				status = TurnCancelled
			}
		}
	}
	tot, _, _ := s.sess.Telemetry()
	text := strings.TrimSpace(lState.LastSummary)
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
		Err:        lErr,
	}
	if lErr != nil {
		res.Error = lErr.Error()
	}
	cp := res
	s.publish(RuntimeEvent{TurnID: turnID, Kind: EventTurnFinished, TurnResult: &cp})
	finished = true
	s.endTurn(turnID, &res)
	return lState, res, lErr
}

func (s *Session) beginTurn(parent context.Context) (string, context.Context, context.CancelFunc, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", nil, nil, errors.New("session is closed")
	}
	if s.activeTurn {
		return "", nil, nil, errors.New("a turn is already active")
	}
	s.turnSeq++
	turnID := fmt.Sprintf("%s:turn-%d", s.instanceID, s.turnSeq)
	turnCtx, cancel := context.WithCancel(parent)
	s.activeTurn = true
	s.activeTurnID = turnID
	s.turnCancel = cancel
	s.turnDone = make(chan struct{})
	s.state = "running"
	s.lastError = ""
	s.activeTextBuf.Reset()
	return turnID, turnCtx, cancel, nil
}

func (s *Session) endTurn(turnID string, res *TurnResult) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.activeTurnID != turnID {
		return
	}
	doneCh := s.turnDone
	s.activeTurn = false
	s.activeTurnID = ""
	s.turnCancel = nil
	s.turnDone = nil
	s.activeTextBuf.Reset()
	if doneCh != nil {
		close(doneCh)
	}
	if s.closed {
		s.state = "closed"
		return
	}
	switch res.Status {
	case TurnCompleted:
		s.state = "ready"
	case TurnCancelled:
		s.state = "cancelled"
	case TurnFailed:
		s.state = "error"
		s.lastError = res.Error
	default:
		s.state = "ready"
	}
}

func classifyTurnStatus(ctx context.Context, stopReason string, err error) TurnStatus {
	if errors.Is(ctx.Err(), context.Canceled) || errors.Is(err, context.Canceled) || stopReason == acp.StopReasonCancelled {
		return TurnCancelled
	}
	if errors.Is(ctx.Err(), context.DeadlineExceeded) {
		return TurnIncomplete
	}
	if err != nil {
		return TurnFailed
	}
	switch stopReason {
	case acp.StopReasonEndTurn, "":
		return TurnCompleted
	case acp.StopReasonMaxTurnRequests, acp.StopReasonMaxTokens, acp.StopReasonRefusal:
		return TurnIncomplete
	default:
		return TurnFailed
	}
}
