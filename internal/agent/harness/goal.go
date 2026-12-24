package harness

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"
	"time"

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
