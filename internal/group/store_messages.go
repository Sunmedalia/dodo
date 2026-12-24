package group

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const msgSelectCols = `seq, code, group_id, group_seq, sender_type, sender_alias,
	sender_agent_id, sender_pane_uid, reply_to_seq, reply_to_code,
	mentions_json, attachments_json, body, capture_source, hop_depth, created_at, round_seq, intent`

func scanMessage(row interface{ Scan(...any) error }) (Message, error) {
	var msg Message
	var mentionsRaw, attachRaw []byte
	var createdMs int64
	if err := row.Scan(
		&msg.Seq, &msg.Code, &msg.GroupID, &msg.GroupSeq, &msg.SenderType, &msg.SenderAlias,
		&msg.SenderAgentID, &msg.SenderPaneUID, &msg.ReplyToSeq, &msg.ReplyToCode,
		&mentionsRaw, &attachRaw, &msg.Body, &msg.CaptureSource, &msg.HopDepth, &createdMs, &msg.RoundSeq, &msg.Intent,
	); err != nil {
		return Message{}, err
	}
	msg.CreatedAt = time.UnixMilli(createdMs)
	if len(mentionsRaw) > 0 {
		_ = json.Unmarshal(mentionsRaw, &msg.Mentions)
	}
	if len(attachRaw) > 0 {
		_ = json.Unmarshal(attachRaw, &msg.Attachments)
	}
	return msg, nil
}

func (s *Store) resolveMsgRefLocked(tx *sql.Tx, groupID, ref string) (seq int64, code string, err error) {
	r := strings.TrimSpace(ref)
	if r == "" {
		return 0, "", nil
	}
	if strings.HasPrefix(strings.ToLower(r), "gmsg_") {
		err = tx.QueryRow(`SELECT group_seq, code FROM group_messages WHERE group_id = ? AND code = ? LIMIT 1`, groupID, strings.ToLower(r)).Scan(&seq, &code)
		if errors.Is(err, sql.ErrNoRows) {
			return 0, "", ErrMessageNotFound
		}
		return seq, code, err
	}
	n, perr := strconv.ParseInt(strings.TrimPrefix(r, "#"), 10, 64)
	if perr != nil || n <= 0 {
		return 0, "", ErrMessageNotFound
	}
	err = tx.QueryRow(`SELECT group_seq, code FROM group_messages WHERE group_id = ? AND group_seq = ? LIMIT 1`, groupID, n).Scan(&seq, &code)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, "", ErrMessageNotFound
	}
	return seq, code, err
}

func (s *Store) appendMessageTx(tx *sql.Tx, msg Message) (Message, error) {
	if msg.Code == "" {
		msg.Code = NewMessageCode()
	}
	if msg.CreatedAt.IsZero() {
		msg.CreatedAt = time.Now()
	}
	var nextSeq int64
	if err := tx.QueryRow(`SELECT COALESCE(MAX(group_seq), 0) + 1 FROM group_messages WHERE group_id = ?`, msg.GroupID).Scan(&nextSeq); err != nil {
		return Message{}, err
	}
	msg.GroupSeq = nextSeq
	msg.RoundSeq = nextSeq
	if msg.ReplyToSeq != 0 {
		if err := tx.QueryRow("SELECT round_seq FROM group_messages WHERE group_id=? AND group_seq=?", msg.GroupID, msg.ReplyToSeq).Scan(&msg.RoundSeq); err != nil {
			return Message{}, err
		}
	}
	res, err := tx.Exec(
		`INSERT INTO group_messages (
			code, group_id, group_seq, sender_type, sender_alias,
			sender_agent_id, sender_pane_uid, reply_to_seq, reply_to_code,
			mentions_json, attachments_json, body, capture_source, hop_depth, created_at, round_seq, intent
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		msg.Code, msg.GroupID, msg.GroupSeq, msg.SenderType, msg.SenderAlias,
		msg.SenderAgentID, msg.SenderPaneUID, msg.ReplyToSeq, msg.ReplyToCode,
		marshalJSONOr(msg.Mentions, "[]"), marshalJSONOr(msg.Attachments, "[]"),
		msg.Body, msg.CaptureSource, msg.HopDepth, msg.CreatedAt.UnixMilli(), msg.RoundSeq, msg.Intent,
	)
	if err != nil {
		return Message{}, err
	}
	msg.Seq, _ = res.LastInsertId()
	if msg.RoundSeq == msg.GroupSeq {
		if _, err := tx.Exec("INSERT INTO group_round_policy SELECT ?, policy_json FROM groups WHERE id=?", msg.Code, msg.GroupID); err != nil {
			return Message{}, err
		}
	}
	_, _ = tx.Exec(`UPDATE groups SET updated_at = ? WHERE id = ?`, msg.CreatedAt.UnixMilli(), msg.GroupID)
	return msg, nil
}

// ListMessages returns messages in ascending group_seq order.
// When sinceSeq == 0 and limit > 0, it returns the latest `limit` messages.
func (s *Store) ListMessages(groupRef string, sinceSeq int64, limit int) ([]Message, error) {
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
	if limit <= 0 {
		limit = 100
	}
	if limit > 500 {
		limit = 500
	}
	var rows *sql.Rows
	if sinceSeq > 0 {
		rows, err = tx.Query(
			`SELECT `+msgSelectCols+` FROM group_messages
			 WHERE group_id = ? AND group_seq > ?
			 ORDER BY group_seq ASC LIMIT ?`,
			g.ID, sinceSeq, limit,
		)
	} else {
		rows, err = tx.Query(
			`SELECT `+msgSelectCols+` FROM (
				SELECT `+msgSelectCols+` FROM group_messages
				WHERE group_id = ?
				ORDER BY group_seq DESC LIMIT ?
			) ORDER BY group_seq ASC`,
			g.ID, limit,
		)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Message
	for rows.Next() {
		msg, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, msg)
	}
	return out, rows.Err()
}

// GetMessageByRef retrieves a message by code (gmsg_...) or group_seq.
func (s *Store) GetMessageByRef(groupRef, msgRef string) (Message, error) {
	s.closeMu.RLock()
	defer s.closeMu.RUnlock()
	if s.closed {
		return Message{}, errors.New("group store is closed")
	}
	tx, err := s.beginReadTx()
	if err != nil {
		return Message{}, err
	}
	defer func() { _ = tx.Rollback() }()
	g, err := s.getGroupLocked(tx, groupRef)
	if err != nil {
		return Message{}, err
	}
	seq, _, err := s.resolveMsgRefLocked(tx, g.ID, msgRef)
	if err != nil {
		return Message{}, err
	}
	msg, err := scanMessage(tx.QueryRow(`SELECT `+msgSelectCols+` FROM group_messages WHERE group_id = ? AND group_seq = ?`, g.ID, seq))
	if errors.Is(err, sql.ErrNoRows) {
		return Message{}, ErrMessageNotFound
	}
	return msg, err
}

// ClearMessages removes all messages and dispatches in a group and resets loop state.
func (s *Store) ClearMessages(groupRef string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return err
	}
	if g.Archived {
		return ErrGroupArchived
	}
	tx, err := s.beginWriteTx()
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`DELETE FROM group_trigger_claims WHERE group_id = ?`, g.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM group_delegation_items WHERE batch_id IN (SELECT id FROM group_delegation_batches WHERE group_id = ?)`, g.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM group_delegation_batches WHERE group_id = ?`, g.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM group_goals WHERE group_id = ?`, g.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM group_dispatches WHERE group_id = ?`, g.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM group_decision_supersedes WHERE group_id = ?`, g.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM group_round_summaries WHERE group_id = ?`, g.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`DELETE FROM group_messages WHERE group_id = ?`, g.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE group_member_memory SET joined_seq=0,native_session=''
		WHERE member_id IN (SELECT id FROM group_members WHERE group_id=?)`, g.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE group_members SET last_seen_seq = 0 WHERE group_id = ?`, g.ID); err != nil {
		return err
	}
	if _, err := tx.Exec(`UPDATE groups SET consecutive_hops = 0, loop_paused = 0, loop_pause_reason = '', pending_json = '[]', updated_at = ? WHERE id = ?`, time.Now().UnixMilli(), g.ID); err != nil {
		return err
	}
	if err := tx.Commit(); err != nil {
		return err
	}
	s.bumpVersion()
	return nil
}

const dispatchSelectCols = `id, group_id, trigger_msg_seq, trigger_msg_code, member_id,
	member_alias, pane_uid, status, hop_depth, reply_msg_seq, capture_source,
	error_text, created_at, started_at, finished_at`

func scanDispatch(row interface{ Scan(...any) error }) (Dispatch, error) {
	var d Dispatch
	var createdMs, startedMs, finishedMs int64
	if err := row.Scan(
		&d.ID, &d.GroupID, &d.TriggerMsgSeq, &d.TriggerMsgCode, &d.MemberID,
		&d.MemberAlias, &d.PaneUID, &d.Status, &d.HopDepth, &d.ReplyMsgSeq, &d.CaptureSource,
		&d.ErrorText, &createdMs, &startedMs, &finishedMs,
	); err != nil {
		return Dispatch{}, err
	}
	if createdMs > 0 {
		d.CreatedAt = time.UnixMilli(createdMs)
	}
	if startedMs > 0 {
		d.StartedAt = time.UnixMilli(startedMs)
	}
	if finishedMs > 0 {
		d.FinishedAt = time.UnixMilli(finishedMs)
	}
	return d, nil
}

func (s *Store) insertDispatchTx(tx *sql.Tx, d Dispatch, hopLimit int) (Dispatch, error) {
	if d.ID == "" {
		d.ID = NewDispatchID()
	}
	if d.Status == "" {
		d.Status = DispatchQueued
	}
	if d.CreatedAt.IsZero() {
		d.CreatedAt = time.Now()
	}
	var startedMs, finishedMs int64
	if !d.StartedAt.IsZero() {
		startedMs = d.StartedAt.UnixMilli()
	}
	if !d.FinishedAt.IsZero() {
		finishedMs = d.FinishedAt.UnixMilli()
	}
	if _, err := tx.Exec(
		`INSERT INTO group_dispatches (`+dispatchSelectCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		d.ID, d.GroupID, d.TriggerMsgSeq, d.TriggerMsgCode, d.MemberID,
		d.MemberAlias, d.PaneUID, d.Status, d.HopDepth, d.ReplyMsgSeq, d.CaptureSource,
		d.ErrorText, d.CreatedAt.UnixMilli(), startedMs, finishedMs,
	); err != nil {
		return Dispatch{}, err
	}
	if _, err := tx.Exec("INSERT INTO group_dispatch_state(dispatch_id,owner,pid,hop_limit) VALUES (?,?,?,?)", d.ID, s.owner, os.Getpid(), hopLimit); err != nil {
		return Dispatch{}, err
	}
	return d, nil
}

// GetDispatch fetches a dispatch by ID.
func (s *Store) GetDispatch(id string) (Dispatch, error) {
	s.closeMu.RLock()
	defer s.closeMu.RUnlock()
	if s.closed {
		return Dispatch{}, errors.New("group store is closed")
	}
	d, err := scanDispatch(s.readConn().QueryRow(`SELECT `+dispatchSelectCols+` FROM group_dispatches WHERE id = ?`, strings.TrimSpace(id)))
	if errors.Is(err, sql.ErrNoRows) {
		return Dispatch{}, ErrDispatchNotFound
	}
	return d, err
}

// ActiveDispatches returns non-terminal dispatches for a group (or all groups if groupRef == "").
func (s *Store) ActiveDispatches(groupRef string) ([]Dispatch, error) {
	s.closeMu.RLock()
	defer s.closeMu.RUnlock()
	if s.closed {
		return nil, errors.New("group store is closed")
	}
	var rows *sql.Rows
	var err error
	if strings.TrimSpace(groupRef) != "" {
		tx, terr := s.beginReadTx()
		if terr != nil {
			return nil, terr
		}
		defer func() { _ = tx.Rollback() }()
		g, gerr := s.getGroupLocked(tx, groupRef)
		if gerr != nil {
			return nil, gerr
		}
		rows, err = tx.Query(
			`SELECT `+dispatchSelectCols+` FROM group_dispatches
			 WHERE group_id = ? AND status IN (?, ?, ?, ?)
			 ORDER BY created_at ASC`,
			g.ID, DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
		)
	} else {
		rows, err = s.readConn().Query(
			`SELECT `+dispatchSelectCols+` FROM group_dispatches
			 WHERE status IN (?, ?, ?, ?)
			 ORDER BY created_at ASC`,
			DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
		)
	}
	return readDispatches(rows, err)
}

// DispatchesForMessages returns attempts in insertion order for a contiguous
// message window. Include successful and pending attempts to supersede failures.
func (s *Store) DispatchesForMessages(groupID string, first, last int64) ([]Dispatch, error) {
	s.closeMu.RLock()
	defer s.closeMu.RUnlock()
	if s.closed {
		return nil, errors.New("group store is closed")
	}
	return readDispatches(s.readConn().Query(`SELECT `+dispatchSelectCols+` FROM group_dispatches
		WHERE group_id = ? AND trigger_msg_seq BETWEEN ? AND ? ORDER BY rowid`, groupID, first, last))
}

// DispatchesForTrigger returns all dispatches triggered by triggerCode in insertion order.
func (s *Store) DispatchesForTrigger(groupID, triggerCode string) ([]Dispatch, error) {
	if strings.TrimSpace(groupID) == "" || strings.TrimSpace(triggerCode) == "" {
		return nil, nil
	}
	s.closeMu.RLock()
	defer s.closeMu.RUnlock()
	if s.closed {
		return nil, errors.New("group store is closed")
	}
	return readDispatches(s.readConn().Query(`SELECT `+dispatchSelectCols+` FROM group_dispatches
		WHERE group_id = ? AND trigger_msg_code = ? ORDER BY rowid`, groupID, triggerCode))
}

func readDispatches(rows *sql.Rows, err error) ([]Dispatch, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Dispatch
	for rows.Next() {
		d, err := scanDispatch(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, d)
	}
	return out, rows.Err()
}

// FindActiveDispatchForPane returns the oldest in-flight dispatch targeting paneUID.
func (s *Store) FindActiveDispatchForPane(paneUID string) (Dispatch, bool, error) {
	if strings.TrimSpace(paneUID) == "" {
		return Dispatch{}, false, nil
	}
	s.closeMu.RLock()
	defer s.closeMu.RUnlock()
	if s.closed {
		return Dispatch{}, false, errors.New("group store is closed")
	}
	d, err := scanDispatch(s.readConn().QueryRow(
		`SELECT `+dispatchSelectCols+` FROM group_dispatches
		 WHERE pane_uid = ? AND status IN (?, ?, ?, ?)
		 ORDER BY CASE status WHEN 'working' THEN 0 WHEN 'permission' THEN 1 WHEN 'delivering' THEN 2 ELSE 3 END, created_at ASC
		 LIMIT 1`,
		paneUID, DispatchWorking, DispatchPermission, DispatchDelivering, DispatchQueued,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return Dispatch{}, false, nil
	}
	if err != nil {
		return Dispatch{}, false, err
	}
	return d, true, nil
}

// FindActiveDispatchForPaneInGroup returns the oldest in-flight dispatch targeting paneUID in groupID.
func (s *Store) FindActiveDispatchForPaneInGroup(groupID, paneUID string) (Dispatch, bool, error) {
	if strings.TrimSpace(groupID) == "" || strings.TrimSpace(paneUID) == "" {
		return Dispatch{}, false, nil
	}
	s.closeMu.RLock()
	defer s.closeMu.RUnlock()
	if s.closed {
		return Dispatch{}, false, errors.New("group store is closed")
	}
	d, err := scanDispatch(s.readConn().QueryRow(
		`SELECT `+dispatchSelectCols+` FROM group_dispatches
		 WHERE group_id = ? AND pane_uid = ? AND status IN (?, ?, ?, ?)
		 ORDER BY CASE status WHEN 'working' THEN 0 WHEN 'permission' THEN 1 WHEN 'delivering' THEN 2 ELSE 3 END, created_at ASC
		 LIMIT 1`,
		groupID, paneUID, DispatchWorking, DispatchPermission, DispatchDelivering, DispatchQueued,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return Dispatch{}, false, nil
	}
	if err != nil {
		return Dispatch{}, false, err
	}
	return d, true, nil
}

// UpdateDispatchStatus updates a non-terminal dispatch's status and timestamps.
func (s *Store) UpdateDispatchStatus(dispatchID, status, errText string) (Dispatch, bool, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	now := time.Now()
	nowMs := now.UnixMilli()
	d, err := scanDispatch(s.db.QueryRow(`SELECT `+dispatchSelectCols+` FROM group_dispatches WHERE id = ?`, dispatchID))
	if errors.Is(err, sql.ErrNoRows) {
		return Dispatch{}, false, ErrDispatchNotFound
	}
	if err != nil {
		return Dispatch{}, false, err
	}
	if IsTerminalDispatchStatus(d.Status) {
		return d, false, nil
	}
	var startedMs, finishedMs int64
	if !d.StartedAt.IsZero() {
		startedMs = d.StartedAt.UnixMilli()
	}
	if (status == DispatchDelivering || status == DispatchWorking || status == DispatchPermission) && startedMs == 0 {
		startedMs = nowMs
		d.StartedAt = now
	}
	if IsTerminalDispatchStatus(status) {
		finishedMs = nowMs
		d.FinishedAt = now
	}
	res, err := s.db.Exec(
		`UPDATE group_dispatches
		 SET status = ?, error_text = ?, started_at = ?, finished_at = ?
		 WHERE id = ? AND status IN (?, ?, ?, ?)`,
		status, errText, startedMs, finishedMs, dispatchID,
		DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
	)
	if err != nil {
		return Dispatch{}, false, err
	}
	n, _ := res.RowsAffected()
	if n == 0 {
		return d, false, nil
	}
	s.bumpVersion()
	d.Status = status
	d.ErrorText = errText
	return d, true, nil
}

// ExportMarkdown renders a group's full conversation log as clean Markdown.
func (s *Store) ExportMarkdown(groupRef string) (string, error) {
	g, err := s.GetGroup(groupRef)
	if err != nil {
		return "", err
	}
	members, err := s.ListMembers(g.ID)
	if err != nil {
		return "", err
	}
	msgs, err := s.allMessages(g.ID)
	if err != nil {
		return "", err
	}
	var b strings.Builder
	fmt.Fprintf(&b, "# #%s\n\n", g.Name)
	if g.Topic != "" {
		fmt.Fprintf(&b, "> %s\n\n", g.Topic)
	}
	if len(members) > 0 {
		b.WriteString("## Members\n\n")
		for _, m := range members {
			line := fmt.Sprintf("- **@%s** (`%s`, %s)", m.Alias, m.AgentID, m.Source)
			if m.Role != "" {
				line += " — " + m.Role
			}
			b.WriteString(line + "\n")
		}
		b.WriteString("\n")
	}
	fmt.Fprintf(&b, "## Messages (%d)\n\n", len(msgs))
	for _, msg := range msgs {
		ts := msg.CreatedAt.Local().Format("2006-01-02 15:04:05")
		header := fmt.Sprintf("### %s · %s (`%s`)", ts, msg.SenderAlias, msg.Code)
		header += fmt.Sprintf(" · Round #%d", msg.RoundSeq)
		if msg.Intent != "" {
			header += " · " + msg.Intent
		}
		if msg.CaptureSource != "" && msg.CaptureSource != CaptureHuman && msg.CaptureSource != CaptureSystem {
			header += fmt.Sprintf(" _[%s]_", msg.CaptureSource)
		}
		b.WriteString(header + "\n\n")
		if msg.ReplyToCode != "" {
			fmt.Fprintf(&b, "> Replying to `%s`\n\n", msg.ReplyToCode)
		}
		b.WriteString(msg.Body + "\n\n")
	}
	return b.String(), nil
}

// MemberModels returns a short list of model overrides used by this agent.
func (s *Store) MemberModels(agent string) ([]string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT model_override FROM group_members WHERE agent_id=? AND model_override<>'' GROUP BY model_override ORDER BY MAX(joined_at) DESC LIMIT 20`, agent)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var ids []string
	for rows.Next() {
		var id string
		if err := rows.Scan(&id); err != nil {
			return nil, err
		}
		ids = append(ids, id)
	}
	return ids, rows.Err()
}
