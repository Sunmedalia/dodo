package group

import (
	"database/sql"
	"errors"
	"fmt"
	"slices"
	"strings"
	"time"
)

const (
	DefaultDecisionsLimit = 20
	maxDecisionsLimit     = 500
)

const activeDecisionNotSupersededBeforeSQL = `
AND NOT EXISTS (
	SELECT 1 FROM group_decision_supersedes sup
	JOIN group_messages newer ON newer.code = sup.decision_code AND newer.group_id = sup.group_id
	WHERE sup.group_id = group_messages.group_id
	  AND sup.supersedes_code = group_messages.code
	  AND newer.group_seq < ?
)`

const activeDecisionNotSupersededSQL = `
AND NOT EXISTS (
	SELECT 1 FROM group_decision_supersedes sup
	WHERE sup.group_id = group_messages.group_id
	  AND sup.supersedes_code = group_messages.code
)`

func (s *Store) resolveDecisionRefTx(tx *sql.Tx, groupID, ref string) (Message, error) {
	trimmed := strings.TrimSpace(ref)
	if trimmed == "" {
		return Message{}, errors.New("decision reference cannot be empty")
	}
	seq, _, err := s.resolveMsgRefLocked(tx, groupID, trimmed)
	if err != nil {
		return Message{}, fmt.Errorf("decision ref %q: %w", trimmed, err)
	}
	msg, err := scanMessage(tx.QueryRow(
		`SELECT `+msgSelectCols+` FROM group_messages WHERE group_id = ? AND group_seq = ?`,
		groupID, seq,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, fmt.Errorf("decision ref %q: %w", trimmed, ErrMessageNotFound)
	}
	if err != nil {
		return Message{}, err
	}
	if msg.Intent != "decision" || msg.SenderType != SenderHuman {
		return Message{}, fmt.Errorf("message %s (#%d) is not a confirmed human decision", msg.Code, msg.GroupSeq)
	}
	return msg, nil
}

// ValidateDecisionRefs resolves each reference in the group, ensures every target
// is an existing confirmed human decision, and returns deduplicated messages in order.
func (s *Store) ValidateDecisionRefs(groupRef string, refs []string) ([]Message, error) {
	s.closeMu.RLock()
	defer s.closeMu.RUnlock()
	if s.closed {
		return nil, errors.New("group store is closed")
	}
	tx, err := s.beginReadTx()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	g, err := s.getGroupLocked(tx, groupRef)
	if err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(refs))
	out := make([]Message, 0, len(refs))
	for _, ref := range refs {
		msg, err := s.resolveDecisionRefTx(tx, g.ID, ref)
		if err != nil {
			return nil, err
		}
		if seen[msg.Code] {
			continue
		}
		seen[msg.Code] = true
		out = append(out, msg)
	}
	return out, nil
}

// RecordDecisionSupersedes validates decisionCode and targetRefs in the group,
// records supersede edges for strictly earlier confirmed human decisions, and
// returns the resolved target codes in deterministic order.
func (s *Store) RecordDecisionSupersedes(groupRef, decisionCode string, targetRefs []string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return nil, errors.New("group store is closed")
	}
	tx, err := s.beginWriteTx()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	g, err := s.getGroupLocked(tx, groupRef)
	if err != nil {
		return nil, err
	}
	if g.Archived {
		return nil, ErrGroupArchived
	}
	decMsg, err := s.resolveDecisionRefTx(tx, g.ID, decisionCode)
	if err != nil {
		return nil, err
	}
	if len(targetRefs) == 0 {
		return nil, nil
	}
	seen := make(map[string]bool, len(targetRefs))
	targets := make([]Message, 0, len(targetRefs))
	for _, ref := range targetRefs {
		target, err := s.resolveDecisionRefTx(tx, g.ID, ref)
		if err != nil {
			return nil, err
		}
		if target.GroupSeq >= decMsg.GroupSeq {
			return nil, fmt.Errorf("cannot supersede decision %s (#%d): target must precede %s (#%d)", target.Code, target.GroupSeq, decMsg.Code, decMsg.GroupSeq)
		}
		if seen[target.Code] {
			continue
		}
		seen[target.Code] = true
		targets = append(targets, target)
	}
	slices.SortFunc(targets, func(a, b Message) int {
		if a.GroupSeq < b.GroupSeq {
			return -1
		}
		if a.GroupSeq > b.GroupSeq {
			return 1
		}
		return strings.Compare(a.Code, b.Code)
	})
	nowMs := time.Now().UnixMilli()
	codes := make([]string, 0, len(targets))
	for _, target := range targets {
		if _, err := tx.Exec(
			`INSERT OR IGNORE INTO group_decision_supersedes (decision_code, supersedes_code, group_id, created_at) VALUES (?, ?, ?, ?)`,
			decMsg.Code, target.Code, g.ID, nowMs,
		); err != nil {
			return nil, err
		}
		codes = append(codes, target.Code)
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}
	s.bumpVersion()
	return codes, nil
}

// ListDecisions returns the most recent active (non-superseded) messages with
// intent='decision' in ascending group_seq order. When roundSeq > 0, results are
// scoped to that round. When limit <= 0, DefaultDecisionsLimit is used.
func (s *Store) ListDecisions(groupRef string, roundSeq int64, limit int) ([]Message, error) {
	return s.ListDecisionsWithOptions(groupRef, roundSeq, limit, false)
}

// ListDecisionsWithOptions returns confirmed human decisions in ascending group_seq
// order, optionally including superseded decisions when includeSuperseded is true.
func (s *Store) ListDecisionsWithOptions(groupRef string, roundSeq int64, limit int, includeSuperseded bool) ([]Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = DefaultDecisionsLimit
	}
	if limit > maxDecisionsLimit {
		limit = maxDecisionsLimit
	}
	where := "group_id = ? AND intent = 'decision' AND sender_type = ?"
	args := []any{g.ID, SenderHuman}
	if roundSeq > 0 {
		where += " AND round_seq = ?"
		args = append(args, roundSeq)
	}
	if !includeSuperseded {
		where += activeDecisionNotSupersededSQL
	}
	query := "SELECT " + msgSelectCols + " FROM (SELECT " + msgSelectCols +
		" FROM group_messages WHERE " + where +
		" ORDER BY group_seq DESC LIMIT ?) ORDER BY group_seq ASC"
	args = append(args, limit)
	return readMessages(s.db.Query(query, args...))
}

// PinnedDecisions returns the most recent confirmed human decisions strictly
// before beforeSeq in ascending group_seq order (excluding decisions superseded
// strictly before beforeSeq), along with the total active count before beforeSeq.
func (s *Store) PinnedDecisions(groupRef string, beforeSeq int64, limit int) ([]Message, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return nil, 0, err
	}
	if limit <= 0 {
		limit = DefaultDecisionsLimit
	}
	if limit > maxDecisionsLimit {
		limit = maxDecisionsLimit
	}
	where := "group_id = ? AND intent = 'decision' AND sender_type = ? AND group_seq < ?" + activeDecisionNotSupersededBeforeSQL
	var total int
	if err := s.db.QueryRow(
		"SELECT COUNT(*) FROM group_messages WHERE "+where,
		g.ID, SenderHuman, beforeSeq, beforeSeq,
	).Scan(&total); err != nil {
		return nil, 0, err
	}
	if total == 0 {
		return nil, 0, nil
	}
	query := "SELECT " + msgSelectCols + " FROM (SELECT " + msgSelectCols +
		" FROM group_messages WHERE " + where +
		" ORDER BY group_seq DESC LIMIT ?) ORDER BY group_seq ASC"
	msgs, err := readMessages(s.db.Query(query, g.ID, SenderHuman, beforeSeq, beforeSeq, limit))
	if err != nil {
		return nil, 0, err
	}
	return msgs, total, nil
}

// CountDecisions returns the number of active (non-superseded) human decision
// messages recorded in a group.
func (s *Store) CountDecisions(groupRef string) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return 0, err
	}
	var count int
	if err := s.db.QueryRow(
		`SELECT COUNT(*) FROM group_messages WHERE group_id = ? AND intent = 'decision' AND sender_type = ?`+activeDecisionNotSupersededSQL,
		g.ID, SenderHuman,
	).Scan(&count); err != nil {
		return 0, err
	}
	return count, nil
}
