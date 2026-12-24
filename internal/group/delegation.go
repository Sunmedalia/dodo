package group

import (
	"database/sql"
	"errors"
	"strings"
	"time"

	"dodo/internal/textutil"
)

func truncateUTF8Bytes(s string, maxBytes int) string {
	return textutil.TruncateBytes(s, maxBytes)
}

func NewBatchID() string { return genHexID("gbat_") }

type callbackLaunch struct {
	group    Group
	trigger  Message
	dispatch Dispatch
}

const batchSelectCols = `id, group_id, round_seq, parent_batch_id,
	coordinator_member_id, coordinator_alias, coordinator_pane_uid, coordinator_dispatch_id,
	trigger_msg_code, wave, max_waves, status, callback_msg_code, callback_dispatch_id,
	created_at, updated_at`

func scanDelegationBatch(row interface{ Scan(...any) error }) (DelegationBatch, error) {
	var b DelegationBatch
	var createdMs, updatedMs int64
	if err := row.Scan(
		&b.ID, &b.GroupID, &b.RoundSeq, &b.ParentBatchID,
		&b.CoordinatorMemberID, &b.CoordinatorAlias, &b.CoordinatorPaneUID, &b.CoordinatorDispatchID,
		&b.TriggerMsgCode, &b.Wave, &b.MaxWaves, &b.Status, &b.CallbackMsgCode, &b.CallbackDispatchID,
		&createdMs, &updatedMs,
	); err != nil {
		return DelegationBatch{}, err
	}
	if createdMs > 0 {
		b.CreatedAt = time.UnixMilli(createdMs)
	}
	if updatedMs > 0 {
		b.UpdatedAt = time.UnixMilli(updatedMs)
	}
	return b, nil
}

const goalSelectCols = `root_code, group_id, round_seq, coordinator_member_id, coordinator_alias,
	objective, max_waves, current_wave, status, summary, created_at, updated_at`

func scanGroupGoal(row interface{ Scan(...any) error }) (GroupGoal, error) {
	var g GroupGoal
	var createdMs, updatedMs int64
	if err := row.Scan(
		&g.RootCode, &g.GroupID, &g.RoundSeq, &g.CoordinatorMemberID, &g.CoordinatorAlias,
		&g.Objective, &g.MaxWaves, &g.CurrentWave, &g.Status, &g.Summary,
		&createdMs, &updatedMs,
	); err != nil {
		return GroupGoal{}, err
	}
	if createdMs > 0 {
		g.CreatedAt = time.UnixMilli(createdMs)
	}
	if updatedMs > 0 {
		g.UpdatedAt = time.UnixMilli(updatedMs)
	}
	return g, nil
}

func activeGroupGoalTx(tx *sql.Tx, groupID string, roundSeq int64) (GroupGoal, bool, error) {
	g, err := scanGroupGoal(tx.QueryRow(
		`SELECT `+goalSelectCols+` FROM group_goals WHERE group_id=? AND round_seq=? AND status=? LIMIT 1`,
		groupID, roundSeq, GroupGoalActive,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return GroupGoal{}, false, nil
	}
	if err != nil {
		return GroupGoal{}, false, err
	}
	return g, true, nil
}

func groupGoalByRoundTx(tx *sql.Tx, groupID string, roundSeq int64) (*GroupGoal, error) {
	g, err := scanGroupGoal(tx.QueryRow(
		`SELECT `+goalSelectCols+` FROM group_goals WHERE group_id=? AND round_seq=? LIMIT 1`,
		groupID, roundSeq,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &g, nil
}

func isRoundCoordinatorTx(tx *sql.Tx, groupID string, roundSeq int64, memberID string) (GroupGoal, bool, error) {
	if roundSeq <= 0 || memberID == "" {
		return GroupGoal{}, false, nil
	}
	g, ok, err := activeGroupGoalTx(tx, groupID, roundSeq)
	if err != nil || !ok {
		return GroupGoal{}, false, err
	}
	if g.CoordinatorMemberID != memberID {
		return GroupGoal{}, false, nil
	}
	return g, true, nil
}

// GetGroupGoal returns the GroupGoal associated with a round, if any.
func (s *Store) GetGroupGoal(groupRef, roundRef string) (*GroupGoal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.beginReadTx()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	g, err := s.getGroupLocked(tx, groupRef)
	if err != nil {
		return nil, err
	}
	root, err := s.roundRootTx(tx, g.ID, roundRef)
	if err != nil {
		return nil, err
	}
	return groupGoalByRoundTx(tx, g.ID, root)
}

// ActiveGroupGoal returns the active GroupGoal for the given round, if any.
func (s *Store) ActiveGroupGoal(groupID string, roundSeq int64) (*GroupGoal, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.beginReadTx()
	if err != nil {
		return nil, err
	}
	defer func() { _ = tx.Rollback() }()
	gg, ok, err := activeGroupGoalTx(tx, groupID, roundSeq)
	if err != nil || !ok {
		return nil, err
	}
	return &gg, nil
}

// DelegationBatchByCallbackMsg looks up a batch and all its items by callback trigger message code.
func (s *Store) DelegationBatchByCallbackMsg(callbackMsgCode string) (*DelegationBatch, []DelegationItem, error) {
	if strings.TrimSpace(callbackMsgCode) == "" {
		return nil, nil, nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	b, err := scanDelegationBatch(s.db.QueryRow(
		`SELECT `+batchSelectCols+` FROM group_delegation_batches WHERE callback_msg_code=? LIMIT 1`,
		callbackMsgCode,
	))
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	rows, err := s.db.Query(
		`SELECT batch_id, dispatch_id, task_id, member_id, member_alias, item_status, result_msg_code
		 FROM group_delegation_items WHERE batch_id=? ORDER BY rowid ASC`,
		b.ID,
	)
	if err != nil {
		return nil, nil, err
	}
	defer rows.Close()
	var items []DelegationItem
	for rows.Next() {
		var it DelegationItem
		if serr := rows.Scan(&it.BatchID, &it.DispatchID, &it.TaskID, &it.MemberID, &it.MemberAlias, &it.ItemStatus, &it.ResultMsgCode); serr != nil {
			return nil, nil, serr
		}
		items = append(items, it)
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	return &b, items, nil
}

func cancelDelegationScopeTx(tx *sql.Tx, groupID string, root int64, memberID string, now time.Time) error {
	nowMs := now.UnixMilli()
	if root == 0 && memberID == "" {
		if _, err := tx.Exec(`UPDATE group_delegation_batches SET status=?, updated_at=? WHERE group_id=? AND status IN (?,?,?)`,
			BatchStatusCancelled, nowMs, groupID, BatchStatusWaiting, BatchStatusReviewing, BatchStatusPaused); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE group_goals SET status=?, updated_at=? WHERE group_id=? AND status IN (?,?)`,
			GroupGoalCancelled, nowMs, groupID, GroupGoalActive, GroupGoalPaused); err != nil {
			return err
		}
		return nil
	}
	if root != 0 && memberID == "" {
		if _, err := tx.Exec(`UPDATE group_delegation_batches SET status=?, updated_at=? WHERE group_id=? AND round_seq=? AND status IN (?,?,?)`,
			BatchStatusCancelled, nowMs, groupID, root, BatchStatusWaiting, BatchStatusReviewing, BatchStatusPaused); err != nil {
			return err
		}
		if _, err := tx.Exec(`UPDATE group_goals SET status=?, updated_at=? WHERE group_id=? AND round_seq=? AND status IN (?,?)`,
			GroupGoalCancelled, nowMs, groupID, root, GroupGoalActive, GroupGoalPaused); err != nil {
			return err
		}
		return nil
	}
	if memberID != "" {
		q := `UPDATE group_delegation_batches SET status=?, updated_at=? WHERE group_id=? AND coordinator_member_id=? AND status IN (?,?,?)`
		args := []any{BatchStatusCancelled, nowMs, groupID, memberID, BatchStatusWaiting, BatchStatusReviewing, BatchStatusPaused}
		if root != 0 {
			q += ` AND round_seq=?`
			args = append(args, root)
		}
		if _, err := tx.Exec(q, args...); err != nil {
			return err
		}
	}
	return nil
}

func isRoundNonDelegableTx(tx *sql.Tx, groupID string, roundSeq int64, triggerIntent string) (bool, error) {
	switch triggerIntent {
	case "discuss", IntentAny, "summary", IntentCritique, IntentCouncil:
		return true, nil
	}
	var rootIntent string
	err := tx.QueryRow(`SELECT intent FROM group_messages WHERE group_id=? AND group_seq=?`, groupID, roundSeq).Scan(&rootIntent)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return false, nil
		}
		return false, err
	}
	switch rootIntent {
	case "discuss", IntentAny, "summary", IntentCritique, IntentCouncil:
		return true, nil
	}
	return false, nil
}

func dispatchIsTerminalTx(tx *sql.Tx, dispatchID string) (bool, error) {
	if dispatchID == "" {
		return true, nil
	}
	var st string
	err := tx.QueryRow(`SELECT status FROM group_dispatches WHERE id=?`, dispatchID).Scan(&st)
	if errors.Is(err, sql.ErrNoRows) {
		return true, nil
	}
	if err != nil {
		return false, err
	}
	return IsTerminalDispatchStatus(st), nil
}

// registerDelegationTx creates or coalesces a DelegationBatch when an agent
// dispatches child work, applying Reply-Back deduplication so explicit child
// handoffs back to their coordinator never create duplicate or reverse barriers.
func registerDelegationTx(
	tx *sql.Tx,
	g Group,
	sender Member,
	parentDispatchID string,
	triggerMsg Message,
	childDispatches []Dispatch,
	reportBackOpt *bool,
	now time.Time,
) (batchID string, wave int, err error) {
	if len(childDispatches) == 0 {
		return "", 0, nil
	}
	if g.Policy.DispatchMode == DispatchModeIndependent || !g.Policy.AllowAgentMentions {
		return "", 0, nil
	}
	if reportBackOpt != nil && !*reportBackOpt {
		return "", 0, nil
	}
	nonDel, err := isRoundNonDelegableTx(tx, g.ID, triggerMsg.RoundSeq, triggerMsg.Intent)
	if err != nil || nonDel {
		return "", 0, err
	}
	goal, hasGoal, err := activeGroupGoalTx(tx, g.ID, triggerMsg.RoundSeq)
	if err != nil {
		return "", 0, err
	}
	if !hasGoal && (!g.Policy.ReportBackOnHandoff || g.Policy.MaxReportBackWaves <= 0) {
		return "", 0, nil
	}

	// Find any waiting batch where parentDispatchID is a child item (for Reply-Back dedup & nesting).
	var parentBatch *DelegationBatch
	if parentDispatchID != "" {
		pb, perr := scanDelegationBatch(tx.QueryRow(
			`SELECT `+batchSelectCols+` FROM group_delegation_batches b
			 JOIN group_delegation_items i ON i.batch_id = b.id
			 WHERE i.dispatch_id=? AND b.status=?
			 ORDER BY b.created_at DESC LIMIT 1`,
			parentDispatchID, BatchStatusWaiting,
		))
		if perr == nil {
			parentBatch = &pb
		} else if !errors.Is(perr, sql.ErrNoRows) {
			return "", 0, perr
		}
	}

	// Reply-Back deduplication: if child exclusively hands off back to its own
	// batch coordinator, treat it as returning control instead of creating a
	// reverse supervision batch (keeps ping-pong & legacy tests exact).
	if parentBatch != nil {
		allToCoord := true
		for _, cd := range childDispatches {
			if cd.MemberID != parentBatch.CoordinatorMemberID {
				allToCoord = false
				break
			}
		}
		if allToCoord {
			var otherActive int
			if err := tx.QueryRow(
				`SELECT count(*) FROM group_delegation_items i
				 JOIN group_dispatches d ON d.id = i.dispatch_id
				 WHERE i.batch_id=? AND i.dispatch_id != ? AND d.status IN (?,?,?,?)`,
				parentBatch.ID, parentDispatchID,
				DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
			).Scan(&otherActive); err != nil {
				return "", 0, err
			}
			var openTasks int
			if err := tx.QueryRow(
				`SELECT count(*) FROM group_delegation_items WHERE batch_id=? AND task_id != '' AND item_status = ''`,
				parentBatch.ID,
			).Scan(&openTasks); err != nil {
				return "", 0, err
			}
			if otherActive == 0 && openTasks == 0 {
				if _, err := tx.Exec(`UPDATE group_delegation_batches SET status=?, updated_at=? WHERE id=? AND status=?`,
					BatchStatusSuperseded, now.UnixMilli(), parentBatch.ID, BatchStatusWaiting); err != nil {
					return "", 0, err
				}
			}
			return "", 0, nil
		}
	}

	// Same-turn coalescing: if coordinator is still executing parentDispatchID
	// (e.g. multiple standalone GroupPost/group send calls in one turn), merge into
	// the existing waiting batch so all children fan in together.
	if parentDispatchID != "" {
		activeCoord, aerr := dispatchIsTerminalTx(tx, parentDispatchID)
		if aerr != nil {
			return "", 0, aerr
		}
		if !activeCoord {
			existing, eerr := scanDelegationBatch(tx.QueryRow(
				`SELECT `+batchSelectCols+` FROM group_delegation_batches
				 WHERE group_id=? AND round_seq=? AND coordinator_member_id=? AND coordinator_dispatch_id=? AND status=?
				 ORDER BY created_at DESC LIMIT 1`,
				g.ID, triggerMsg.RoundSeq, sender.ID, parentDispatchID, BatchStatusWaiting,
			))
			if eerr == nil {
				for _, cd := range childDispatches {
					if _, err := tx.Exec(
						`INSERT OR IGNORE INTO group_delegation_items (batch_id, dispatch_id, task_id, member_id, member_alias)
						 VALUES (?, ?, '', ?, ?)`,
						existing.ID, cd.ID, cd.MemberID, cd.MemberAlias,
					); err != nil {
						return "", 0, err
					}
				}
				_, _ = tx.Exec(`UPDATE group_delegation_batches SET updated_at=? WHERE id=?`, now.UnixMilli(), existing.ID)
				return existing.ID, existing.Wave, nil
			} else if !errors.Is(eerr, sql.ErrNoRows) {
				return "", 0, eerr
			}
		}
	}

	// Determine wave number: if coordinator is replying from a reviewing callback batch, advance wave.
	wave = 1
	maxWaves := g.Policy.MaxReportBackWaves
	if hasGoal && goal.MaxWaves > maxWaves {
		maxWaves = goal.MaxWaves
	}
	parentBatchID := ""
	if parentBatch != nil {
		parentBatchID = parentBatch.ID
	}

	if parentDispatchID != "" {
		prevB, perr := scanDelegationBatch(tx.QueryRow(
			`SELECT `+batchSelectCols+` FROM group_delegation_batches
			 WHERE callback_dispatch_id=? AND status=? LIMIT 1`,
			parentDispatchID, BatchStatusReviewing,
		))
		if perr == nil {
			if _, err := tx.Exec(`UPDATE group_delegation_batches SET status=?, updated_at=? WHERE id=? AND status=?`,
				BatchStatusCompleted, now.UnixMilli(), prevB.ID, BatchStatusReviewing); err != nil {
				return "", 0, err
			}
			wave = prevB.Wave + 1
			if prevB.MaxWaves > maxWaves {
				maxWaves = prevB.MaxWaves
			}
			if parentBatchID == "" && prevB.ParentBatchID != "" {
				parentBatchID = prevB.ParentBatchID
			}
		} else if !errors.Is(perr, sql.ErrNoRows) {
			return "", 0, perr
		}
	}

	if maxWaves <= 0 {
		return "", 0, nil
	}

	batchID = NewBatchID()
	nowMs := now.UnixMilli()
	if _, err := tx.Exec(
		`INSERT INTO group_delegation_batches (
			id, group_id, round_seq, parent_batch_id,
			coordinator_member_id, coordinator_alias, coordinator_pane_uid, coordinator_dispatch_id,
			trigger_msg_code, wave, max_waves, status, callback_msg_code, callback_dispatch_id,
			created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, '', '', ?, ?)`,
		batchID, g.ID, triggerMsg.RoundSeq, parentBatchID,
		sender.ID, sender.Alias, sender.PaneUID, parentDispatchID,
		triggerMsg.Code, wave, maxWaves, BatchStatusWaiting,
		nowMs, nowMs,
	); err != nil {
		return "", 0, err
	}
	for _, cd := range childDispatches {
		if _, err := tx.Exec(
			`INSERT OR IGNORE INTO group_delegation_items (batch_id, dispatch_id, task_id, member_id, member_alias)
			 VALUES (?, ?, '', ?, ?)`,
			batchID, cd.ID, cd.MemberID, cd.MemberAlias,
		); err != nil {
			return "", 0, err
		}
	}
	if hasGoal && wave > goal.CurrentWave {
		_, _ = tx.Exec(`UPDATE group_goals SET current_wave=?, updated_at=? WHERE root_code=?`, wave, nowMs, goal.RootCode)
	}
	return batchID, wave, nil
}
