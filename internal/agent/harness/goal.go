package harness

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"dodo/internal/agent/contract"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

// GoalStatus represents the lifecycle state of an autonomous /goal run.
type GoalStatus = contract.GoalStatus

const (
	GoalIdle      = contract.GoalIdle
	GoalRunning   = contract.GoalRunning
	GoalPaused    = contract.GoalPaused
	GoalCompleted = contract.GoalCompleted
	GoalBlocked   = contract.GoalBlocked
	GoalFailed    = contract.GoalFailed
	GoalCancelled = contract.GoalCancelled
)

const (
	maxGoalNoProgressIters = 3
	maxGoalAuditRejections = 2
)

// GoalConfig configures one autonomous /goal run.
type GoalConfig = contract.GoalConfig

// GoalState holds persisted progress for a session's active or recent Goal.
type GoalState = contract.GoalState

func cloneGoalState(g *GoalState) *GoalState {
	return contract.CloneGoalState(g)
}

// GoalCommand is the parsed representation of a `/goal ...` slash command.
type GoalCommand = contract.GoalCommand

// ParseGoalCommand parses arguments to `/goal ...`.
func ParseGoalCommand(raw string, defaultMaxIters int) (GoalCommand, error) {
	return contract.ParseGoalCommand(raw, defaultMaxIters)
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
