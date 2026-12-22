package harness

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

// GoalStatus represents the lifecycle state of an autonomous /goal run.
type GoalStatus string

const (
	GoalIdle      GoalStatus = ""
	GoalRunning   GoalStatus = "running"
	GoalPaused    GoalStatus = "paused"
	GoalCompleted GoalStatus = "completed"
	GoalBlocked   GoalStatus = "blocked"
	GoalFailed    GoalStatus = "failed"
	GoalCancelled GoalStatus = "cancelled"
)

const (
	maxGoalNoProgressIters = 3
	maxGoalAuditRejections = 2
)

// GoalConfig configures one autonomous /goal run.
type GoalConfig struct {
	Objective      string        `json:"objective"`
	VerifyCmd      string        `json:"verifyCmd,omitempty"`
	MaxIterations  int           `json:"maxIterations,omitempty"`
	MaxCostUSD     float64       `json:"maxCostUsd,omitempty"`
	Timeout        time.Duration `json:"timeout,omitempty"`
	VerifySubagent bool          `json:"verifySubagent,omitempty"`
}

// GoalState holds persisted progress for a session's active or recent Goal.
type GoalState struct {
	ID              string                `json:"id"`
	Config          GoalConfig            `json:"config"`
	Status          GoalStatus            `json:"status"`
	Iteration       int                   `json:"iteration"`
	Criteria        []tools.GoalCriterion `json:"criteria,omitempty"`
	Summary         string                `json:"summary,omitempty"`
	BlockerReason   string                `json:"blockerReason,omitempty"`
	BlockerQuestion string                `json:"blockerQuestion,omitempty"`
	LastVerifyOut   string                `json:"lastVerifyOut,omitempty"`
	StartedAt       time.Time             `json:"startedAt"`
	UpdatedAt       time.Time             `json:"updatedAt"`
	TotalCostNano   int64                 `json:"totalCostNano,omitempty"`
	NoProgressCount int                   `json:"noProgressCount,omitempty"`
	AuditRejections int                   `json:"auditRejections,omitempty"`
}

// IsActive reports whether the Goal is currently executing.
func (g *GoalState) IsActive() bool {
	return g != nil && g.Status == GoalRunning
}

// IsResumable reports whether the Goal can be continued with /goal resume.
func (g *GoalState) IsResumable() bool {
	return g != nil && (g.Status == GoalPaused || g.Status == GoalBlocked)
}

func cloneGoalState(g *GoalState) *GoalState {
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

// GoalCommand is the parsed representation of a `/goal ...` slash command.
type GoalCommand struct {
	Action     string // "start" | "status" | "pause" | "resume" | "stop"
	Config     GoalConfig
	ExtraIters int
}

// tokenizeCommandArgs splits a command argument string respecting single/double quotes and backslash escapes.
func tokenizeCommandArgs(raw string) ([]string, error) {
	var tokens []string
	var cur strings.Builder
	inToken := false
	var quote byte
	for i := 0; i < len(raw); i++ {
		ch := raw[i]
		if quote != 0 {
			if ch == quote {
				quote = 0
				continue
			}
			if quote == '"' && ch == '\\' && i+1 < len(raw) {
				next := raw[i+1]
				if next == '"' || next == '\\' || next == '$' || next == '`' {
					cur.WriteByte(next)
					i++
					continue
				}
			}
			cur.WriteByte(ch)
			continue
		}
		switch ch {
		case ' ', '\t', '\r', '\n':
			if inToken {
				tokens = append(tokens, cur.String())
				cur.Reset()
				inToken = false
			}
		case '"', '\'':
			quote = ch
			inToken = true
		case '\\':
			inToken = true
			if i+1 < len(raw) {
				i++
				cur.WriteByte(raw[i])
			} else {
				cur.WriteByte('\\')
			}
		default:
			inToken = true
			cur.WriteByte(ch)
		}
	}
	if quote != 0 {
		return nil, errors.New("unterminated quote in command arguments")
	}
	if inToken {
		tokens = append(tokens, cur.String())
	}
	return tokens, nil
}

// ParseGoalCommand parses arguments to `/goal ...`.
func ParseGoalCommand(raw string, defaultMaxIters int) (GoalCommand, error) {
	if defaultMaxIters <= 0 {
		defaultMaxIters = config.DefaultGoalMaxIterations
	}
	tokens, err := tokenizeCommandArgs(strings.TrimSpace(raw))
	if err != nil {
		return GoalCommand{}, err
	}
	if len(tokens) == 0 {
		return GoalCommand{Action: "status"}, nil
	}
	switch strings.ToLower(tokens[0]) {
	case "status":
		return GoalCommand{Action: "status"}, nil
	case "pause":
		return GoalCommand{Action: "pause"}, nil
	case "stop", "cancel", "clear":
		return GoalCommand{Action: "stop"}, nil
	case "resume", "continue":
		cmd := GoalCommand{Action: "resume"}
		for i := 1; i < len(tokens); i++ {
			tok := tokens[i]
			switch {
			case tok == "--max" && i+1 < len(tokens):
				i++
				n, perr := strconv.Atoi(tokens[i])
				if perr != nil || n < 1 || n > config.MaxGoalIterationsLimit {
					return GoalCommand{}, fmt.Errorf("--max must be between 1 and %d", config.MaxGoalIterationsLimit)
				}
				cmd.ExtraIters = n
			case strings.HasPrefix(tok, "--max="):
				n, perr := strconv.Atoi(strings.TrimPrefix(tok, "--max="))
				if perr != nil || n < 1 || n > config.MaxGoalIterationsLimit {
					return GoalCommand{}, fmt.Errorf("--max must be between 1 and %d", config.MaxGoalIterationsLimit)
				}
				cmd.ExtraIters = n
			default:
				return GoalCommand{}, fmt.Errorf("unexpected flag/argument %q for /goal resume", tok)
			}
		}
		return cmd, nil
	}

	cfg := GoalConfig{MaxIterations: defaultMaxIters}
	var objParts []string
	parsingFlags := true
	for i := 0; i < len(tokens); i++ {
		tok := tokens[i]
		if parsingFlags && tok == "--" {
			parsingFlags = false
			continue
		}
		if parsingFlags && strings.HasPrefix(tok, "--") && len(objParts) == 0 {
			switch {
			case tok == "--max" && i+1 < len(tokens):
				i++
				n, perr := strconv.Atoi(tokens[i])
				if perr != nil || n < 1 || n > config.MaxGoalIterationsLimit {
					return GoalCommand{}, fmt.Errorf("--max must be between 1 and %d", config.MaxGoalIterationsLimit)
				}
				cfg.MaxIterations = n
			case strings.HasPrefix(tok, "--max="):
				n, perr := strconv.Atoi(strings.TrimPrefix(tok, "--max="))
				if perr != nil || n < 1 || n > config.MaxGoalIterationsLimit {
					return GoalCommand{}, fmt.Errorf("--max must be between 1 and %d", config.MaxGoalIterationsLimit)
				}
				cfg.MaxIterations = n
			case tok == "--verify" && i+1 < len(tokens):
				i++
				cfg.VerifyCmd = strings.TrimSpace(tokens[i])
			case strings.HasPrefix(tok, "--verify="):
				cfg.VerifyCmd = strings.TrimSpace(strings.TrimPrefix(tok, "--verify="))
			case tok == "--timeout" && i+1 < len(tokens):
				i++
				d, perr := time.ParseDuration(tokens[i])
				if perr != nil || d <= 0 {
					return GoalCommand{}, fmt.Errorf("invalid --timeout %q (example: 30m, 2h)", tokens[i])
				}
				cfg.Timeout = d
			case strings.HasPrefix(tok, "--timeout="):
				rawDur := strings.TrimPrefix(tok, "--timeout=")
				d, perr := time.ParseDuration(rawDur)
				if perr != nil || d <= 0 {
					return GoalCommand{}, fmt.Errorf("invalid --timeout %q (example: 30m, 2h)", rawDur)
				}
				cfg.Timeout = d
			case tok == "--budget" && i+1 < len(tokens):
				i++
				b, perr := strconv.ParseFloat(tokens[i], 64)
				if perr != nil || b <= 0 || b > 1000 {
					return GoalCommand{}, fmt.Errorf("--budget must be between 0 and 1000 USD")
				}
				cfg.MaxCostUSD = b
			case strings.HasPrefix(tok, "--budget="):
				rawB := strings.TrimPrefix(tok, "--budget=")
				b, perr := strconv.ParseFloat(rawB, 64)
				if perr != nil || b <= 0 || b > 1000 {
					return GoalCommand{}, fmt.Errorf("--budget must be between 0 and 1000 USD")
				}
				cfg.MaxCostUSD = b
			case tok == "--audit":
				cfg.VerifySubagent = true
			default:
				return GoalCommand{}, fmt.Errorf("unknown /goal flag %q (supported: --max, --verify, --timeout, --budget, --audit)", tok)
			}
			continue
		}
		parsingFlags = false
		objParts = append(objParts, tok)
	}
	cfg.Objective = strings.TrimSpace(strings.Join(objParts, " "))
	if cfg.Objective == "" {
		return GoalCommand{}, errors.New("goal objective is required (usage: /goal [--max N] [--verify \"cmd\"] [--timeout 30m] [--budget usd] [--audit] <objective>)")
	}
	return GoalCommand{Action: "start", Config: cfg}, nil
}

func formatActiveGoalDirective(g *GoalState) string {
	var sb strings.Builder
	fmt.Fprintf(&sb, "<active_goal id=%q iteration=\"%d/%d\" status=%q>\n", g.ID, g.Iteration, g.Config.MaxIterations, g.Status)
	fmt.Fprintf(&sb, "Objective: %s\n", g.Config.Objective)
	if g.Config.VerifyCmd != "" {
		fmt.Fprintf(&sb, "Required verification command: %s\n", g.Config.VerifyCmd)
	}
	if len(g.Criteria) > 0 {
		sb.WriteString("Acceptance criteria:\n")
		for _, c := range g.Criteria {
			ev := ""
			if c.Evidence != "" {
				ev = " — " + safeUTF8Prefix(c.Evidence, 120)
			}
			fmt.Fprintf(&sb, "- [%s] %s: %s%s\n", c.Status, c.ID, c.Text, ev)
		}
	}
	sb.WriteString("Autonomous Goal Protocol:\n")
	sb.WriteString("1. On the first iteration, decompose concrete acceptance criteria via goal_update(action=\"set_criteria\", criteria=[...]).\n")
	sb.WriteString("2. Work methodically, update criterion statuses with evidence as each is verified.\n")
	sb.WriteString("3. Only call goal_update(action=\"complete\", summary=..., evidence=[...]) when ALL criteria are verified and checks pass. The harness enforces completion gates and will reject premature completion.\n")
	sb.WriteString("4. If blocked on missing credentials, ambiguity, or an external dependency that requires human action, call goal_update(action=\"block\", reason=..., question=...).\n")
	sb.WriteString("</active_goal>")
	return sb.String()
}

// GoalState returns a snapshot of the session's current Goal state, if any.
func (s *Session) GoalState() *GoalState {
	s.mu.Lock()
	defer s.mu.Unlock()
	return cloneGoalState(s.goalState)
}

// RequestPauseGoal requests the running Goal to pause cleanly after the current
// step/iteration (or immediately cancels the in-flight step if cancelStep is true).
func (s *Session) RequestPauseGoal(cancelStep bool) bool {
	s.mu.Lock()
	if s.goalState == nil || s.goalState.Status != GoalRunning {
		s.mu.Unlock()
		return false
	}
	s.goalPauseReq = true
	cancel := s.activeCancel
	s.mu.Unlock()
	if cancelStep && cancel != nil {
		cancel()
	}
	return true
}

// StopGoal clears/cancels any active or paused Goal state and persists the transition.
func (s *Session) StopGoal() *GoalState {
	s.mu.Lock()
	if s.goalState == nil {
		s.mu.Unlock()
		return nil
	}
	s.goalPauseReq = true
	if s.goalState.Status == GoalRunning || s.goalState.Status == GoalPaused || s.goalState.Status == GoalBlocked {
		s.goalState.Status = GoalCancelled
		s.goalState.UpdatedAt = time.Now().UTC()
	}
	cp := cloneGoalState(s.goalState)
	cancel := s.activeCancel
	s.mu.Unlock()
	if cancel != nil {
		cancel()
	}
	s.persistGoalState(cp)
	s.emit(Event{Kind: EventGoalUpdate, Goal: cp})
	return cp
}

func (s *Session) persistGoalState(g *GoalState) {
	if g == nil || s.Store() == nil {
		return
	}
	cp := cloneGoalState(g)
	_, _ = s.Store().Append(SessionNode{
		Kind:     NodeMeta,
		MetaKind: "goal_state",
		Goal:     cp,
	})
}

func (s *Session) handleGoalUpdate(
	ctx context.Context,
	turnID, mode string,
	cfgSnap config.NativeAgentConfig,
	checks *verification,
	stop *permissionStop,
	req tools.GoalUpdateRequest,
) (tools.GoalUpdateResult, error) {
	s.mu.Lock()
	gs := s.goalState
	if gs == nil || gs.Status != GoalRunning {
		s.mu.Unlock()
		return tools.GoalUpdateResult{}, errors.New("no active /goal run in this session")
	}
	switch req.Action {
	case "set_criteria":
		prevVerified := countVerifiedCriteria(gs.Criteria)
		gs.Criteria = append([]tools.GoalCriterion(nil), req.Criteria...)
		gs.UpdatedAt = time.Now().UTC()
		nextVerified := countVerifiedCriteria(gs.Criteria)
		if nextVerified > prevVerified {
			s.goalIterProgressed = true
		}
		cp := cloneGoalState(gs)
		s.mu.Unlock()
		s.persistGoalState(cp)
		s.emit(Event{Kind: EventGoalUpdate, TurnID: turnID, Goal: cp})
		return tools.GoalUpdateResult{
			Accepted: true,
			Title:    fmt.Sprintf("Goal criteria (%d/%d verified)", nextVerified, len(cp.Criteria)),
			Message:  fmt.Sprintf("Acceptance criteria updated: %d/%d verified.", nextVerified, len(cp.Criteria)),
		}, nil

	case "block":
		gs.Status = GoalBlocked
		gs.BlockerReason = req.Reason
		gs.BlockerQuestion = req.Question
		gs.UpdatedAt = time.Now().UTC()
		s.goalIterOutcome = "blocked"
		cp := cloneGoalState(gs)
		s.mu.Unlock()
		s.persistGoalState(cp)
		s.emit(Event{Kind: EventGoalUpdate, TurnID: turnID, Goal: cp})
		return tools.GoalUpdateResult{
			Accepted: true,
			Title:    "Goal paused (blocked)",
			Message:  "Goal marked blocked and paused for human input: " + req.Reason,
		}, nil

	case "complete":
		snapshot := cloneGoalState(gs)
		s.mu.Unlock()
		accepted, message := s.evaluateGoalCompletion(ctx, turnID, mode, cfgSnap, checks, stop, snapshot, req)
		if !accepted {
			return tools.GoalUpdateResult{
				Accepted: false,
				Title:    "Goal gate rejected",
				Message:  message,
			}, nil
		}
		s.mu.Lock()
		if s.goalState != nil {
			s.goalState.Status = GoalCompleted
			s.goalState.Summary = req.Summary
			s.goalState.UpdatedAt = time.Now().UTC()
			s.goalIterOutcome = "completed"
			snapshot = cloneGoalState(s.goalState)
		}
		s.mu.Unlock()
		s.persistGoalState(snapshot)
		s.emit(Event{Kind: EventGoalUpdate, TurnID: turnID, Goal: snapshot})
		return tools.GoalUpdateResult{
			Accepted: true,
			Title:    "Goal completed",
			Message:  "Completion gates passed. Goal marked completed.",
		}, nil

	default:
		s.mu.Unlock()
		return tools.GoalUpdateResult{}, fmt.Errorf("unsupported goal_update action %q", req.Action)
	}
}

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
		cfg.MaxIterations = s.runtimeConfigSnapshot().EffectiveGoalMaxIterations()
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
		state.Config.MaxIterations = min(config.MaxGoalIterationsLimit, state.Iteration+s.runtimeConfigSnapshot().EffectiveGoalMaxIterations())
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

		stopReason, turnErr := s.promptSingleTurn(ctx, iterPrompt, nil, iterFocus, nil, false)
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
			ok, out, denied := s.runGoalVerifyCmd(ctx, s.Mode(), s.runtimeConfigSnapshot(), state.Config.VerifyCmd, nil)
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
