package group

import (
	"database/sql"
	"strings"
)

const (
	DefaultHistoryPageSize = 100
	DefaultSearchLimit     = 30
	maxTimelineQueryLimit  = 500
)

// escapeLikePattern escapes SQLite LIKE wildcards ('%', '_', and '\') using '\'
// as the ESCAPE character so user queries are matched literally.
func escapeLikePattern(q string) string {
	var b strings.Builder
	b.Grow(len(q))
	for i := 0; i < len(q); i++ {
		c := q[i]
		if c == '\\' || c == '%' || c == '_' {
			b.WriteByte('\\')
		}
		b.WriteByte(c)
	}
	return b.String()
}

// ListMessagesBefore returns up to limit messages strictly before beforeSeq
// (or the latest page when beforeSeq <= 0) in ascending group_seq order, along
// with hasMore reporting whether even earlier messages exist in the group.
func (s *Store) ListMessagesBefore(groupRef string, beforeSeq int64, limit int) (msgs []Message, hasMore bool, err error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return nil, false, err
	}
	if limit <= 0 {
		limit = DefaultHistoryPageSize
	}
	if limit > maxTimelineQueryLimit {
		limit = maxTimelineQueryLimit
	}
	var rows *sql.Rows
	if beforeSeq > 0 {
		rows, err = s.db.Query(
			`SELECT `+msgSelectCols+` FROM group_messages
			 WHERE group_id = ? AND group_seq < ?
			 ORDER BY group_seq DESC LIMIT ?`,
			g.ID, beforeSeq, limit+1,
		)
	} else {
		rows, err = s.db.Query(
			`SELECT `+msgSelectCols+` FROM group_messages
			 WHERE group_id = ?
			 ORDER BY group_seq DESC LIMIT ?`,
			g.ID, limit+1,
		)
	}
	desc, err := readMessages(rows, err)
	if err != nil {
		return nil, false, err
	}
	if len(desc) > limit {
		hasMore = true
		desc = desc[:limit]
	}
	// Reverse into ascending group_seq order for timeline display.
	for i, j := 0, len(desc)-1; i < j; i, j = i+1, j-1 {
		desc[i], desc[j] = desc[j], desc[i]
	}
	return desc, hasMore, nil
}

// SearchMessages searches a group's messages by body, sender_alias, or code.
// LIKE wildcards ('%', '_', '\') are escaped strictly. Results are returned
// newest first (descending group_seq).
func (s *Store) SearchMessages(groupRef, query string, limit int) ([]Message, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = DefaultSearchLimit
	}
	if limit > maxTimelineQueryLimit {
		limit = maxTimelineQueryLimit
	}
	pattern := "%" + escapeLikePattern(q) + "%"
	rows, err := s.db.Query(
		`SELECT `+msgSelectCols+` FROM group_messages
		 WHERE group_id = ? AND (
		     body LIKE ? ESCAPE '\' OR
		     sender_alias LIKE ? ESCAPE '\' OR
		     code LIKE ? ESCAPE '\'
		 )
		 ORDER BY group_seq DESC LIMIT ?`,
		g.ID, pattern, pattern, pattern, limit,
	)
	return readMessages(rows, err)
}
