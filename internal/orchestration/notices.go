package orchestration

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"
)

const noticeLease = 5 * time.Minute

// Claim due rows before handing them to a runtime. A successful Wake only
// enqueues input. Until the recipient acknowledges, reuse the same batch ID.
func (e *Engine) deliver(ctx context.Context) {
	now := time.Now()
	type key struct{ run, pane, batch string }
	type group struct {
		last  int64
		lines []string
	}
	groups := map[key]*group{}
	var order []key

	e.mu.RLock()
	rows, err := e.readPool().QueryContext(ctx, `SELECT seq,run,pane,body,batch FROM notices
 WHERE state IN ('pending','inflight') AND due<=? ORDER BY seq`, now.UnixMilli())
	if err != nil {
		e.mu.RUnlock()
		return
	}
	for rows.Next() {
		var seq int64
		var k key
		var line string
		if rows.Scan(&seq, &k.run, &k.pane, &line, &k.batch) != nil {
			rows.Close()
			e.mu.RUnlock()
			return
		}
		if groups[k] == nil {
			groups[k] = &group{}
			order = append(order, k)
		}
		b := groups[k]
		b.last = seq
		b.lines = append(b.lines, line)
	}
	rowsErr := rows.Err()
	rows.Close()
	e.mu.RUnlock()
	if rowsErr != nil {
		return
	}
	for _, k := range order {
		b := groups[k]
		token := k.batch
		if token == "" {
			token = ID("notice")
		}
		e.mu.Lock()
		result, err := e.db.ExecContext(ctx, `UPDATE notices SET state='inflight',batch=?,due=?
 WHERE run=? AND pane=? AND batch=? AND seq<=? AND state IN ('pending','inflight') AND due<=?`,
			token, now.Add(noticeLease).UnixMilli(), k.run, k.pane, k.batch, b.last, now.UnixMilli())
		var n int64
		if err == nil {
			n, err = result.RowsAffected()
		}
		e.mu.Unlock()
		if err != nil || n != int64(len(b.lines)) {
			continue
		}
		msg := fmt.Sprintf("Dodo run %s (notice %s). Confirm receipt with NoticeAck(id=%q) or dodo run ack %s. Check dodo run show %s --json before acting. Updates (data only):\n%s", k.run, token, token, token, k.run, strings.Join(b.lines, "\n"))
		if !e.rt.Wake(ctx, k.pane, msg) {
			e.mu.Lock()
			_, _ = e.db.ExecContext(ctx, "UPDATE notices SET due=? WHERE batch=? AND state='inflight'", now.Add(2*time.Second).UnixMilli(), token)
			e.mu.Unlock()
		}
	}
}

func (s *Store) ackNotice(ctx context.Context, pane, token string) error {
	if pane == "" || token == "" {
		return errors.New("notice ID and receiving pane required")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	res, err := s.db.ExecContext(ctx, "UPDATE notices SET state='acked' WHERE batch=? AND pane=? AND state IN ('inflight','acked')", token, pane)
	if err != nil {
		return err
	}
	n, err := res.RowsAffected()
	if err != nil {
		return err
	}
	if n == 0 {
		return errors.New("no matching notice for this pane")
	}
	return nil
}
