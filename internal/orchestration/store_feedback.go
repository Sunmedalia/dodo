package orchestration

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"strings"
)

// GroupFeedbackCandidate describes a group-linked task whose current terminal
// or blocked state has not yet been posted back to its source group.
type GroupFeedbackCandidate struct {
	RunID    string
	Task     *Task
	Key      string
	Terminal bool
}

// GroupFeedbackState returns the idempotency key and terminality for a task
// status that should be reported back to its source group. ok is false for
// non-group tasks or non-reportable states (pending, ready, dispatching, running).
func GroupFeedbackState(t *Task) (key string, terminal bool, ok bool) {
	if t == nil || t.SourceGroupID == "" {
		return "", false, false
	}
	attempt := 0
	if d := t.Current(); d != nil {
		attempt = d.Attempt
	}
	switch {
	case Terminal(t.Status):
		return fmt.Sprintf("%d:%s", attempt, t.Status), true, true
	case t.Status == "blocked":
		if g := t.OpenGate(); g != nil {
			return fmt.Sprintf("%d:blocked:%s", attempt, g.ID), false, true
		}
		if reason := strings.TrimSpace(t.Reason); reason != "" {
			return fmt.Sprintf("%d:blocked:%s", attempt, reason), false, true
		}
		return fmt.Sprintf("%d:blocked", attempt), false, true
	case t.Status == "unknown":
		return fmt.Sprintf("%d:unknown", attempt), false, true
	default:
		return "", false, false
	}
}

// HasPendingNotices reports whether any orchestration notice is awaiting delivery.
func (s *Store) HasPendingNotices(ctx context.Context) bool {
	if ctx != nil && ctx.Err() != nil {
		return false
	}
	s.mu.RLock()
	defer s.mu.RUnlock()
	var pending bool
	// Use a non-cancellable context for the short local query so cancelling the
	// caller's context never leaves database/sql tearing down a read handle async.
	if err := s.readPool().QueryRowContext(context.Background(), "SELECT EXISTS(SELECT 1 FROM notices WHERE state='pending')").Scan(&pending); err != nil {
		return false
	}
	return pending
}

// PendingGroupFeedback returns all group-linked tasks currently in a terminal
// or blocked state whose feedback has not yet been claimed/posted.
func (s *Store) PendingGroupFeedback() ([]GroupFeedbackCandidate, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.readPool().BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	runs, err := load(tx, `WHERE id IN (SELECT DISTINCT run FROM run_refs WHERE kind='sourceGroupId')`)
	if err != nil {
		return nil, err
	}
	var out []GroupFeedbackCandidate
	for _, r := range runs {
		for _, t := range r.Tasks {
			key, terminal, ok := GroupFeedbackState(t)
			if !ok {
				continue
			}
			if (terminal && t.GroupFeedbackPosted) || t.GroupFeedbackStatus == key {
				continue
			}
			out = append(out, GroupFeedbackCandidate{
				RunID:    r.ID,
				Task:     t,
				Key:      key,
				Terminal: terminal,
			})
		}
	}
	return out, nil
}

// ClaimGroupFeedback atomically marks a task's current feedback state as
// claimed so concurrent watchers or daemon restarts never post duplicates.
// If claimed is true, task is the authoritative snapshot to format and post.
func (s *Store) ClaimGroupFeedback(runID, taskID string) (task *Task, key string, terminal bool, claimed bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return nil, "", false, false, err
	}
	defer tx.Rollback()
	var raw []byte
	var r Run
	if err = tx.QueryRow("SELECT body FROM runs WHERE id=?", runID).Scan(&raw); err != nil {
		return nil, "", false, false, err
	}
	if err = json.Unmarshal(raw, &r); err != nil {
		return nil, "", false, false, err
	}
	t := r.Task(taskID)
	if t == nil {
		return nil, "", false, false, nil
	}
	var ok bool
	key, terminal, ok = GroupFeedbackState(t)
	if !ok {
		return nil, "", false, false, nil
	}
	if (terminal && t.GroupFeedbackPosted) || t.GroupFeedbackStatus == key {
		return nil, "", false, false, nil
	}
	t.GroupFeedbackStatus = key
	if terminal {
		t.GroupFeedbackPosted = true
	}
	if err = save(tx, &r, "group.feedback", t.ID+" "+key); err != nil {
		return nil, "", false, false, err
	}
	if err = tx.Commit(); err != nil {
		return nil, "", false, false, err
	}
	return t, key, terminal, true, nil
}

// ReleaseGroupFeedback reverts a claimed feedback marker after a transient
// posting error, leaving it eligible for retry on the next scan or restart.
func (s *Store) ReleaseGroupFeedback(runID, taskID, key string, terminal bool) error {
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
	t := r.Task(taskID)
	if t == nil || t.GroupFeedbackStatus != key {
		return nil
	}
	t.GroupFeedbackStatus = ""
	if terminal {
		t.GroupFeedbackPosted = false
	}
	b, err := json.Marshal(&r)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("UPDATE runs SET body=? WHERE id=?", b, r.ID); err != nil {
		return err
	}
	return tx.Commit()
}
