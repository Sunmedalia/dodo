package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

func countVerifiedCriteria(cs []tools.GoalCriterion) int {
	n := 0
	for _, c := range cs {
		if c.Status == "verified" {
			n++
		}
	}
	return n
}

func (s *Session) runGoalVerifyCmd(ctx context.Context, mode string, cfgSnap config.NativeAgentConfig, verifyCmd string, stop *permissionStop) (passed bool, output string, denied bool) {
	if strings.TrimSpace(verifyCmd) == "" {
		return true, "", false
	}
	if !config.IsWritableMode(mode) || s.host.ReadOnly() {
		return false, fmt.Sprintf("Cannot run verification command %q in read-only/plan mode (%s). Switch to auto or bypass mode before completing this goal.", verifyCmd, mode), false
	}
	s.mu.Lock()
	s.goalVerifyRanThisIter = true
	s.mu.Unlock()
	bypass := mode == "bypass"
	sensPolicy := cfgSnap.EffectiveSensitiveFilePolicy()
	reqPerm := cfgSnap.EffectiveRequireCommandPermission()
	if bypass {
		sensPolicy = "allow"
		reqPerm = false
	}
	ec := &tools.ExecContext{
		Host:                     s.host,
		Mode:                     mode,
		AgentName:                s.agentName,
		ScratchDir:               s.scratchDir,
		Reads:                    s.reads,
		BgProcs:                  s.bgProcs,
		SensitiveFilePolicy:      sensPolicy,
		RequireCommandPermission: reqPerm,
		BypassPermissions:        bypass,
		SandboxCommands:          cfgSnap.SandboxCommands,
	}
	raw, _ := json.Marshal(map[string]any{"command": verifyCmd})
	out := s.runToolGated(ctx, tools.BashTool{}, llmContentPartTool("Bash", raw), ec, nil)
	if permissionDenied(out) {
		if stop != nil {
			stop.observe(out)
		}
		return false, out.Text, true
	}
	shaped, _ := tools.ShapeOutput(out.Text, s.scratchDir, "goal-verify", 4*1024)
	if out.IsError {
		return false, shaped, false
	}
	return true, shaped, false
}

func (s *Session) evaluateGoalCompletion(
	ctx context.Context,
	turnID, mode string,
	cfgSnap config.NativeAgentConfig,
	checks *verification,
	stop *permissionStop,
	gs *GoalState,
	req tools.GoalUpdateRequest,
) (bool, string) {
	// Gate 1: All declared acceptance criteria must be verified.
	if len(gs.Criteria) > 0 {
		var unmet []string
		for _, c := range gs.Criteria {
			if c.Status != "verified" {
				unmet = append(unmet, fmt.Sprintf("%s (%s): %s", c.ID, c.Status, c.Text))
			}
		}
		if len(unmet) > 0 {
			return false, "Cannot complete goal: unmet acceptance criteria remain:\n- " + strings.Join(unmet, "\n- ")
		}
	}

	// Gate 2: No incomplete update_plan entries.
	if checks != nil && checks.hasIncompletePlan() {
		return false, "Cannot complete goal: update_plan still has incomplete steps. Finish them and mark every step completed first."
	}

	// Gate 3: Deterministic verification command (if configured).
	if strings.TrimSpace(gs.Config.VerifyCmd) != "" {
		ok, out, denied := s.runGoalVerifyCmd(ctx, mode, cfgSnap, gs.Config.VerifyCmd, stop)
		s.mu.Lock()
		if s.goalState != nil {
			s.goalState.LastVerifyOut = safeUTF8Prefix(out, 2000)
			if ok {
				s.goalIterProgressed = true
			}
		}
		s.mu.Unlock()
		if denied {
			return false, "Verification command was denied by permission policy: " + out
		}
		if !ok {
			return false, fmt.Sprintf("Cannot complete goal: verification command %q failed:\n%s", gs.Config.VerifyCmd, out)
		}
	}

	// Gate 4: Optional independent read-only verification subagent audit.
	if gs.Config.VerifySubagent {
		if gs.AuditRejections >= maxGoalAuditRejections {
			reason := fmt.Sprintf("independent verification audit rejected completion %d times; human review required", gs.AuditRejections)
			s.mu.Lock()
			var blockedSnap *GoalState
			if s.goalState != nil {
				s.goalState.Status = GoalBlocked
				s.goalState.BlockerReason = reason
				s.goalState.UpdatedAt = time.Now().UTC()
				s.goalIterOutcome = "blocked"
				blockedSnap = cloneGoalState(s.goalState)
			}
			s.mu.Unlock()
			if blockedSnap != nil {
				s.persistGoalState(blockedSnap)
				s.emit(Event{Kind: EventGoalUpdate, TurnID: turnID, Goal: blockedSnap})
			}
			return false, "Independent verification audit already rejected completion twice; pausing goal for human review."
		}
		auditPrompt := fmt.Sprintf(
			"Independently audit whether this goal is completely satisfied in the workspace.\nObjective: %s\nClaimed summary: %s\nReply with VERDICT: PASS if every requirement is verified with concrete evidence, or VERDICT: FAIL followed by specific missing items/defects.",
			gs.Config.Objective, req.Summary,
		)
		var res SubagentResult
		_, err := s.runSubagentWithStop(ctx, turnID, mode, cfgSnap, tools.SubagentRequest{
			Role:     "verify",
			Prompt:   auditPrompt,
			MaxSteps: 12,
		}, &res, stop)
		if err != nil && stop != nil && stop.reason.Load() != nil {
			return false, "Audit subagent stopped by permission denial."
		}
		report := strings.TrimSpace(res.Report)
		upper := strings.ToUpper(report)
		failedAudit := err != nil || res.Status != "completed" || strings.Contains(upper, "VERDICT: FAIL") || strings.Contains(upper, "VERDICT:FAIL")
		if failedAudit {
			s.mu.Lock()
			var blockedSnap *GoalState
			rejections := 0
			if s.goalState != nil {
				s.goalState.AuditRejections++
				rejections = s.goalState.AuditRejections
				if rejections >= maxGoalAuditRejections {
					s.goalState.Status = GoalBlocked
					s.goalState.BlockerReason = fmt.Sprintf("independent verification audit rejected completion %d times; human review required", rejections)
					s.goalState.UpdatedAt = time.Now().UTC()
					s.goalIterOutcome = "blocked"
					blockedSnap = cloneGoalState(s.goalState)
				}
			}
			s.mu.Unlock()
			if report == "" && err != nil {
				report = err.Error()
			}
			if blockedSnap != nil {
				s.persistGoalState(blockedSnap)
				s.emit(Event{Kind: EventGoalUpdate, TurnID: turnID, Goal: blockedSnap})
				return false, "Independent verification audit rejected completion twice; pausing goal for human review:\n" + safeUTF8Prefix(report, 3000)
			}
			return false, "Independent verification audit rejected completion:\n" + safeUTF8Prefix(report, 3000)
		}
	}
	return true, ""
}

// RunGoal starts a new autonomous /goal loop on this session.
func (s *Session) RunGoal(parent context.Context, cfg GoalConfig, focusPaths []string) (GoalState, error) {
	cfg.Objective = strings.TrimSpace(cfg.Objective)
	if cfg.Objective == "" {
		return GoalState{}, errors.New("goal objective cannot be empty")
	}
	if cfg.MaxIterations <= 0 {
		cfg.MaxIterations = s.runtimeConfig().EffectiveGoalMaxIterations()
	}
	if cfg.MaxIterations > config.MaxGoalIterationsLimit {
		cfg.MaxIterations = config.MaxGoalIterationsLimit
	}
	if !s.busy.CompareAndSwap(false, true) {
		return GoalState{}, ErrSessionBusy
	}
	defer s.busy.Store(false)

	now := time.Now().UTC()
	state := &GoalState{
		ID:        fmt.Sprintf("goal-%s", randomHex(4)),
		Config:    cfg,
		Status:    GoalRunning,
		StartedAt: now,
		UpdatedAt: now,
	}
	return s.executeGoalLoop(parent, state, focusPaths)
}

// ResumeGoal resumes a paused or blocked Goal on this session.
func (s *Session) ResumeGoal(parent context.Context, extraIters int) (GoalState, error) {
	if !s.busy.CompareAndSwap(false, true) {
		return GoalState{}, ErrSessionBusy
	}
	defer s.busy.Store(false)

	s.mu.Lock()
	if s.goalState == nil || !s.goalState.IsResumable() {
		s.mu.Unlock()
		return GoalState{}, errors.New("no paused or blocked goal to resume")
	}
	state := cloneGoalState(s.goalState)
	if extraIters > 0 {
		state.Config.MaxIterations = min(config.MaxGoalIterationsLimit, state.Iteration+extraIters)
	} else if state.Iteration >= state.Config.MaxIterations {
		state.Config.MaxIterations = min(config.MaxGoalIterationsLimit, state.Iteration+s.runtimeConfig().EffectiveGoalMaxIterations())
	}
	state.Status = GoalRunning
	state.NoProgressCount = 0
	state.BlockerReason = ""
	state.BlockerQuestion = ""
	state.UpdatedAt = time.Now().UTC()
	s.mu.Unlock()

	return s.executeGoalLoop(parent, state, nil)
}

func (s *Session) executeGoalLoop(parent context.Context, state *GoalState, focusPaths []string) (GoalState, error) {
	if s.registry != nil {
		s.registry.ActivateDeferred("goal_update")
	}
	ctx := parent
	var cancel context.CancelFunc
	if state.Config.Timeout > 0 {
		ctx, cancel = context.WithTimeout(parent, state.Config.Timeout)
	} else {
		ctx, cancel = context.WithCancel(parent)
	}
	defer cancel()

	s.mu.Lock()
	s.activeCancel = cancel
	s.goalState = cloneGoalState(state)
	s.goalPauseReq = false
	s.goalIterOutcome = ""
	s.goalIterProgressed = false
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		s.activeCancel = nil
		s.mu.Unlock()
	}()

	s.persistGoalState(state)
	s.emit(Event{Kind: EventGoalUpdate, Goal: cloneGoalState(state)})

	var lastErr error
	for state.Iteration < state.Config.MaxIterations {
		s.mu.Lock()
		pauseReq := s.goalPauseReq
		s.mu.Unlock()
		if pauseReq {
			if ctx.Err() != nil && state.Status == GoalCancelled {
				break
			}
			state.Status = GoalPaused
			state.UpdatedAt = time.Now().UTC()
			break
		}
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				state.Status = GoalPaused
				state.BlockerReason = fmt.Sprintf("goal timeout reached (%s)", state.Config.Timeout)
				s.emit(Event{Kind: EventSystemNotice, Text: "Goal paused: " + state.BlockerReason})
			} else {
				state.Status = GoalCancelled
			}
			state.UpdatedAt = time.Now().UTC()
			break
		}
		if state.Config.MaxCostUSD > 0 && float64(state.TotalCostNano)/1e9 >= state.Config.MaxCostUSD {
			state.Status = GoalPaused
			state.BlockerReason = fmt.Sprintf("goal cost budget reached ($%.2f)", state.Config.MaxCostUSD)
			state.UpdatedAt = time.Now().UTC()
			s.emit(Event{Kind: EventSystemNotice, Text: "Goal paused: " + state.BlockerReason})
			break
		}

		state.Iteration++
		state.UpdatedAt = time.Now().UTC()
		s.mu.Lock()
		s.goalState = cloneGoalState(state)
		s.goalIterOutcome = ""
		s.goalIterProgressed = false
		s.goalVerifyRanThisIter = false
		s.mu.Unlock()
		s.persistGoalState(state)
		s.emit(Event{Kind: EventGoalUpdate, Goal: cloneGoalState(state)})

		iterPrompt := buildGoalIterationPrompt(state)
		iterFocus := focusPaths
		if state.Iteration > 1 {
			iterFocus = nil
		}

		stopReason, turnErr := s.promptSingleTurn(ctx, iterPrompt, PromptOptions{FocusPaths: iterFocus}, false)
		turnCost := s.turnCostNano.Load()

		s.mu.Lock()
		if s.goalState != nil {
			state.Criteria = append([]tools.GoalCriterion(nil), s.goalState.Criteria...)
			state.Summary = s.goalState.Summary
			state.BlockerReason = s.goalState.BlockerReason
			state.BlockerQuestion = s.goalState.BlockerQuestion
			state.LastVerifyOut = s.goalState.LastVerifyOut
			state.AuditRejections = s.goalState.AuditRejections
			if s.goalState.Status == GoalCancelled {
				state.Status = GoalCancelled
			}
		}
		outcome := s.goalIterOutcome
		progressed := s.goalIterProgressed
		verifyRanThisIter := s.goalVerifyRanThisIter
		pauseReq = s.goalPauseReq
		s.goalState = cloneGoalState(state)
		s.mu.Unlock()

		state.TotalCostNano += turnCost

		if state.Status == GoalCancelled {
			break
		}
		if outcome == "completed" {
			state.Status = GoalCompleted
			state.UpdatedAt = time.Now().UTC()
			break
		}
		if outcome == "blocked" {
			state.Status = GoalBlocked
			state.UpdatedAt = time.Now().UTC()
			break
		}
		if pauseReq {
			state.Status = GoalPaused
			state.UpdatedAt = time.Now().UTC()
			break
		}
		if turnErr != nil {
			if errors.Is(turnErr, context.Canceled) || ctx.Err() != nil {
				if errors.Is(ctx.Err(), context.DeadlineExceeded) {
					state.Status = GoalPaused
					state.BlockerReason = fmt.Sprintf("goal timeout reached (%s)", state.Config.Timeout)
				} else {
					state.Status = GoalCancelled
				}
				state.UpdatedAt = time.Now().UTC()
				break
			}
			state.Status = GoalFailed
			state.BlockerReason = turnErr.Error()
			state.UpdatedAt = time.Now().UTC()
			lastErr = turnErr
			break
		}
		if stopReason == acp.StopReasonCancelled {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				state.Status = GoalPaused
				state.BlockerReason = fmt.Sprintf("goal timeout reached (%s)", state.Config.Timeout)
			} else {
				state.Status = GoalCancelled
			}
			state.UpdatedAt = time.Now().UTC()
			break
		}
		if stopReason == acp.StopReasonRefusal || stopReason == acp.StopReasonMaxTurnRequests || stopReason == acp.StopReasonMaxTokens {
			state.Status = GoalPaused
			state.BlockerReason = "iteration stopped: " + stopReason
			state.UpdatedAt = time.Now().UTC()
			s.emit(Event{Kind: EventSystemNotice, Text: "Goal paused (" + stopReason + "). Run /goal resume to continue."})
			break
		}

		if progressed {
			state.NoProgressCount = 0
		} else {
			state.NoProgressCount++
		}
		if state.NoProgressCount >= maxGoalNoProgressIters {
			state.Status = GoalPaused
			state.BlockerReason = fmt.Sprintf("paused after %d consecutive iterations without verified progress", state.NoProgressCount)
			state.UpdatedAt = time.Now().UTC()
			s.emit(Event{Kind: EventSystemNotice, Text: "Goal paused: " + state.BlockerReason + ". Send guidance or run /goal resume."})
			break
		}

		if state.Config.VerifyCmd != "" && state.Iteration < state.Config.MaxIterations && !verifyRanThisIter && progressed {
			ok, out, denied := s.runGoalVerifyCmd(ctx, s.Mode(), *s.runtimeConfig(), state.Config.VerifyCmd, nil)
			if denied {
				state.Status = GoalPaused
				state.BlockerReason = "verification command denied by permission policy"
				state.UpdatedAt = time.Now().UTC()
				break
			}
			state.LastVerifyOut = safeUTF8Prefix(out, 2000)
			if ok {
				state.NoProgressCount = 0
			}
		}
	}

	if state.Status == GoalRunning {
		state.Status = GoalPaused
		state.BlockerReason = fmt.Sprintf("reached max iterations (%d/%d)", state.Iteration, state.Config.MaxIterations)
		state.UpdatedAt = time.Now().UTC()
		s.emit(Event{Kind: EventSystemNotice, Text: "Goal paused: " + state.BlockerReason + ". Run /goal resume --max 5 to continue."})
	}

	s.mu.Lock()
	s.goalState = cloneGoalState(state)
	s.goalPauseReq = false
	s.goalIterOutcome = ""
	s.mu.Unlock()
	s.persistGoalState(state)
	s.emit(Event{Kind: EventGoalUpdate, Goal: cloneGoalState(state)})
	return *cloneGoalState(state), lastErr
}

func buildGoalIterationPrompt(state *GoalState) string {
	if state.Iteration == 1 && len(state.Criteria) == 0 {
		var sb strings.Builder
		fmt.Fprintf(&sb, "[Goal Mode · Iteration %d/%d]\nObjective: %s\n", state.Iteration, state.Config.MaxIterations, state.Config.Objective)
		if state.Config.VerifyCmd != "" {
			fmt.Fprintf(&sb, "Verification command: %s\n", state.Config.VerifyCmd)
		}
		sb.WriteString("Start by recording concrete verifiable acceptance criteria with goal_update(action=\"set_criteria\"), then execute and verify the work. Call goal_update(action=\"complete\") only when every criterion and check passes.")
		return sb.String()
	}
	var sb strings.Builder
	fmt.Fprintf(&sb, "[Dodo Goal Check · Iteration %d/%d]\nObjective: %s\n", state.Iteration, state.Config.MaxIterations, state.Config.Objective)
	if len(state.Criteria) > 0 {
		sb.WriteString("Remaining criteria:\n")
		for _, c := range state.Criteria {
			if c.Status != "verified" {
				fmt.Fprintf(&sb, "- [%s] %s: %s\n", c.Status, c.ID, c.Text)
			}
		}
	}
	if state.LastVerifyOut != "" {
		fmt.Fprintf(&sb, "Latest verify output:\n%s\n", safeUTF8Prefix(state.LastVerifyOut, 1200))
	}
	if state.NoProgressCount >= 2 {
		sb.WriteString("Warning: the last 2 iterations showed no verified progress. Step back, change strategy, or call goal_update(action=\"block\") if human input is needed.\n")
	}
	sb.WriteString("Continue working toward the objective. When all criteria and checks pass, call goal_update(action=\"complete\", summary=...).")
	return sb.String()
}
