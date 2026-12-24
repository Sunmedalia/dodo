package orchestration

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// RecoveryAction describes the deterministic startup transition taken for one
// persisted task/dispatch when a daemon restarts.
type RecoveryAction string

const (
	RecoveryRequeue      RecoveryAction = "requeue"
	RecoveryMarkUnknown  RecoveryAction = "mark_unknown"
	RecoveryKeepRunning  RecoveryAction = "keep_running"
	RecoveryKeepBlocked  RecoveryAction = "keep_blocked"
	RecoveryKeepUnknown  RecoveryAction = "keep_unknown"
	RecoveryKeepTerminal RecoveryAction = "keep_terminal"
)

// RecoveryDecision records the auditable restart classification for one task.
type RecoveryDecision struct {
	RunID       string         `json:"runId"`
	TaskID      string         `json:"taskId"`
	DispatchID  string         `json:"dispatchId,omitempty"`
	FromStatus  string         `json:"fromStatus"`
	ToStatus    string         `json:"toStatus"`
	Action      RecoveryAction `json:"action"`
	Reason      string         `json:"reason,omitempty"`
	HasOpenGate bool           `json:"hasOpenGate,omitempty"`
}

// ClassifyRecovery implements the explicit restart recovery transition table
// for running, dispatching, blocked, gate-waiting, unknown, and terminal tasks.
func ClassifyRecovery(runID string, t *Task, d *Dispatch, alive bool) RecoveryDecision {
	dec := RecoveryDecision{
		RunID:       runID,
		TaskID:      t.ID,
		FromStatus:  t.Status,
		ToStatus:    t.Status,
		HasOpenGate: t.openGate() != nil,
	}
	if d != nil {
		dec.DispatchID = d.ID
	}

	switch {
	case Terminal(t.Status):
		dec.Action = RecoveryKeepTerminal
		dec.Reason = "terminal state is immutable"
		return dec

	case t.Status == "unknown":
		dec.Action = RecoveryKeepUnknown
		dec.Reason = "awaiting operator verification, retry, or cancel"
		return dec

	case t.Status == "pending" || t.Status == "ready":
		dec.Action = RecoveryRequeue
		dec.Reason = "task pending dispatch; scheduler will evaluate readiness"
		return dec

	case d == nil:
		dec.Action = RecoveryRequeue
		dec.Reason = "no active dispatch; scheduler will evaluate readiness"
		return dec

	case d.Status == "dispatching":
		if d.Pane != "" {
			dec.Action = RecoveryMarkUnknown
			dec.ToStatus = "unknown"
			dec.Reason = "startup receipt missing after pane bind; verify worker before retry"
		} else {
			dec.Action = RecoveryRequeue
			dec.Reason = "dispatch crashed before pane bind; safe to launch"
		}
		return dec

	case d.Status == "running":
		if alive {
			dec.Action = RecoveryKeepRunning
			dec.Reason = "bound worker confirmed alive"
		} else {
			dec.Action = RecoveryMarkUnknown
			dec.ToStatus = "unknown"
			dec.Reason = "worker disappeared across restart; verify before retry or cancel"
		}
		return dec

	case d.Status == "blocked":
		if d.Pane != "" && !alive {
			dec.Action = RecoveryMarkUnknown
			dec.ToStatus = "unknown"
			if dec.HasOpenGate {
				dec.Reason = "worker lost while decision gate open; resolve gate and verify before retry"
			} else {
				dec.Reason = "blocked worker disappeared across restart; verify before retry"
			}
			return dec
		}
		dec.Action = RecoveryKeepBlocked
		if dec.HasOpenGate {
			dec.Reason = "open decision gate preserved across restart"
		} else {
			dec.Reason = "blocked state preserved"
		}
		return dec

	default:
		dec.Action = RecoveryKeepTerminal
		return dec
	}
}

// RecoverOnStartup audits all persisted non-terminal runs against the live
// runtime using ClassifyRecovery, marking lost workers as unknown while
// preserving open decision gates and immutable terminal results.
func (e *Engine) RecoverOnStartup(ctx context.Context) ([]RecoveryDecision, error) {
	out, err := e.Do(ctx, Request{Op: "run.active"})
	if err != nil {
		return nil, err
	}
	var decisions []RecoveryDecision
	needsSchedule := false
	for _, r := range out.Runs {
		for _, t := range r.Tasks {
			d := t.Current()
			alive := false
			if d != nil && d.Pane != "" && !Terminal(d.Status) && e.rt != nil {
				alive, _, _ = e.rt.Inspect(d.Location)
			}
			dec := ClassifyRecovery(r.ID, t, d, alive)
			decisions = append(decisions, dec)
			if dec.Action == RecoveryRequeue {
				needsSchedule = true
			}
			if dec.Action == RecoveryMarkUnknown && d != nil {
				reason := dec.Reason
				if err := e.update(r.ID, t.ID, d.ID, "recovery.mark_unknown", func(tx *sql.Tx, run *Run, task *Task, disp *Dispatch) error {
					if Terminal(disp.Status) || disp.Status == "unknown" {
						return errors.New("already recovered or terminal")
					}
					disp.Status = "unknown"
					task.Status = "unknown"
					task.Reason = reason
					return notify(tx, run, run.Coordinator, fmt.Sprintf("%s %s", task.ID, reason), 0)
				}); err == nil {
					e.notifyChange()
				}
			}
		}
	}
	if needsSchedule {
		e.Signal()
	}
	return decisions, nil
}

// LaunchTask synchronously executes one task launch through the engine's
// standard bind-and-start path (useful for deterministic orchestration tests).
func (e *Engine) LaunchTask(ctx context.Context, r *Run, t *Task) {
	if e == nil || r == nil || t == nil || t.Current() == nil {
		return
	}
	e.launch(ctx, r, t)
}

func firstNonEmpty(a, b string) string {
	if strings.TrimSpace(a) != "" {
		return a
	}
	return b
}

// RecordVerification persists a system-executed verification record on a run
// (and optionally a specific task's current attempt result) so code changes can
// later detect staleness against VerifiedTreeHash.
func (s *Store) RecordVerification(runID, taskID string, rec VerificationRecord) error {
	return s.writeVerification(runID, taskID, "", nil, rec)
}

// MarkVerificationStaleIfCurrent updates only the exact verification and
// dispatch observed before inspecting the worktree outside the transaction.
func (s *Store) MarkVerificationStaleIfCurrent(runID, taskID, dispatchID string, observed VerificationRecord, reason string) error {
	stale := observed
	stale.Stale = true
	stale.StaleReason = reason
	return s.writeVerification(runID, taskID, dispatchID, &observed, stale)
}

func (s *Store) writeVerification(runID, taskID, dispatchID string, observed *VerificationRecord, rec VerificationRecord) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw []byte
	var r Run
	if err = tx.QueryRow("SELECT body FROM runs WHERE id=?", runID).Scan(&raw); err != nil {
		return err
	}
	if err = json.Unmarshal(raw, &r); err != nil {
		return err
	}
	cp := rec
	if taskID == "" {
		if observed != nil && (r.Verification == nil || *r.Verification != *observed) {
			return nil
		}
		r.Verification = &cp
	} else {
		t := r.task(taskID)
		if t == nil || t.Current() == nil {
			return errors.New("unknown task or dispatch for verification")
		}
		d := t.Current()
		if observed != nil && (d.ID != dispatchID || d.Result == nil || d.Result.SystemVerified == nil || *d.Result.SystemVerified != *observed) {
			return nil
		}
		if d.Result == nil {
			d.Result = &Result{Status: d.Status}
		}
		d.Result.SystemVerified = &cp
	}
	if err = save(tx, &r, "run.verify", fmt.Sprintf("passed=%v exit=%d hash=%s", rec.Passed, rec.ExitCode, rec.VerifiedTreeHash)); err != nil {
		return err
	}
	return tx.Commit()
}

// MarkVerificationStale marks an existing verification record stale when the
// current tree hash differs from VerifiedTreeHash.
func MarkVerificationStale(rec *VerificationRecord, currentTreeHash, reason string) bool {
	if rec == nil || rec.VerifiedTreeHash == "" || currentTreeHash == "" {
		return false
	}
	if rec.VerifiedTreeHash == currentTreeHash {
		return false
	}
	rec.Stale = true
	if reason == "" {
		reason = "code changed after verification"
	}
	rec.StaleReason = reason
	return true
}
