package group

import (
	"database/sql"
	"errors"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	maxStoredRoundSummaryBytes = 4096
	defaultRoundSummariesLimit = 10
	maxRoundSummariesLimit     = 100
)

func truncateValidUTF8(s string, maxBytes int) string {
	s = strings.TrimSpace(strings.ToValidUTF8(s, ""))
	if maxBytes <= 0 || s == "" {
		return ""
	}
	if len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return strings.TrimSpace(s[:cut])
}

// UpsertRoundSummary inserts or updates a stored round summary for (groupID, roundSeq).
func (s *Store) UpsertRoundSummary(groupRef string, rec StoredRoundSummary) error {
	if rec.RoundSeq <= 0 {
		return errors.New("roundSeq must be positive")
	}
	summaryText := truncateValidUTF8(rec.SummaryText, maxStoredRoundSummaryBytes)
	if summaryText == "" {
		return errors.New("summaryText cannot be empty")
	}
	source := strings.TrimSpace(rec.Source)
	if source == "" {
		source = "auto"
	}
	updatedAt := rec.UpdatedAt
	if updatedAt.IsZero() {
		updatedAt = time.Now().UTC()
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return errors.New("group store is closed")
	}
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return err
	}
	if g.Archived {
		return ErrGroupArchived
	}
	if _, err := s.db.Exec(
		`INSERT INTO group_round_summaries (group_id, round_seq, source, summary_text, source_code, updated_at)
		 VALUES (?, ?, ?, ?, ?, ?)
		 ON CONFLICT(group_id, round_seq) DO UPDATE SET
		     source = excluded.source,
		     summary_text = excluded.summary_text,
		     source_code = excluded.source_code,
		     updated_at = excluded.updated_at`,
		g.ID, rec.RoundSeq, source, summaryText, strings.TrimSpace(rec.SourceCode), updatedAt.UnixMilli(),
	); err != nil {
		return err
	}
	s.bumpVersion()
	return nil
}

// GetRoundSummary returns the stored round summary for (groupRef, roundSeq), or (nil, nil) when not found.
func (s *Store) GetRoundSummary(groupRef string, roundSeq int64) (*StoredRoundSummary, error) {
	if roundSeq <= 0 {
		return nil, nil
	}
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
	var rec StoredRoundSummary
	var updatedMs int64
	err = tx.QueryRow(
		`SELECT group_id, round_seq, source, summary_text, source_code, updated_at
		 FROM group_round_summaries WHERE group_id = ? AND round_seq = ?`,
		g.ID, roundSeq,
	).Scan(&rec.GroupID, &rec.RoundSeq, &rec.Source, &rec.SummaryText, &rec.SourceCode, &updatedMs)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	rec.UpdatedAt = time.UnixMilli(updatedMs).UTC()
	return &rec, nil
}

// ListRecentRoundSummaries returns the latest limit stored round summaries (optionally
// strictly before beforeRoundSeq) ordered ascending by round_seq.
func (s *Store) ListRecentRoundSummaries(groupRef string, beforeRoundSeq int64, limit int) ([]StoredRoundSummary, error) {
	if limit <= 0 {
		limit = defaultRoundSummariesLimit
	}
	if limit > maxRoundSummariesLimit {
		limit = maxRoundSummariesLimit
	}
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
	where := "group_id = ?"
	args := []any{g.ID}
	if beforeRoundSeq > 0 {
		where += " AND round_seq < ?"
		args = append(args, beforeRoundSeq)
	}
	args = append(args, limit)
	rows, err := tx.Query(
		`SELECT group_id, round_seq, source, summary_text, source_code, updated_at
		 FROM (
		     SELECT group_id, round_seq, source, summary_text, source_code, updated_at
		     FROM group_round_summaries
		     WHERE `+where+`
		     ORDER BY round_seq DESC LIMIT ?
		 )
		 ORDER BY round_seq ASC`,
		args...,
	)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []StoredRoundSummary
	for rows.Next() {
		var rec StoredRoundSummary
		var updatedMs int64
		if err := rows.Scan(&rec.GroupID, &rec.RoundSeq, &rec.Source, &rec.SummaryText, &rec.SourceCode, &updatedMs); err != nil {
			return nil, err
		}
		rec.UpdatedAt = time.UnixMilli(updatedMs).UTC()
		out = append(out, rec)
	}
	return out, rows.Err()
}
