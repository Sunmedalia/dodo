package group

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

func truncateUTF8Bytes(s string, maxBytes int) string {
	s = strings.ToValidUTF8(s, "")
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut]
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
	tx, err := s.db.Begin()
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
	tx, err := s.db.Begin()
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

// evaluateDelegationBatchesTx checks whether any delegation batches became ready
// after settledDispatchID or settledTaskID reached a terminal state, and either
// triggers a single callback dispatch to the coordinator, pauses on limits, or
// marks a completed GroupGoal.
func (e *Engine) evaluateDelegationBatchesTx(
	tx *sql.Tx,
	g *Group,
	settledDispatchID string,
	settledTaskID string,
	settledStatus string,
	replySummary string,
	now time.Time,
) ([]callbackLaunch, []Message, error) {
	nowMs := now.UnixMilli()
	var launches []callbackLaunch
	var notices []Message
	candidateIDs := make(map[string]bool)

	// 1. If settledDispatchID was a reviewing callback dispatch that spawned NO new child batch, complete it.
	completedReviewGoal := false
	if settledDispatchID != "" {
		revB, err := scanDelegationBatch(tx.QueryRow(
			`SELECT `+batchSelectCols+` FROM group_delegation_batches
			 WHERE callback_dispatch_id=? AND status=? LIMIT 1`,
			settledDispatchID, BatchStatusReviewing,
		))
		if err == nil {
			if _, err := tx.Exec(`UPDATE group_delegation_batches SET status=?, updated_at=? WHERE id=? AND status=?`,
				BatchStatusCompleted, nowMs, revB.ID, BatchStatusReviewing); err != nil {
				return nil, nil, err
			}
			if revB.ParentBatchID != "" {
				candidateIDs[revB.ParentBatchID] = true
			}
			if settledStatus == DispatchReplied {
				if goal, ok, gerr := activeGroupGoalTx(tx, g.ID, revB.RoundSeq); gerr == nil && ok {
					var remaining int
					if cerr := tx.QueryRow(
						`SELECT count(*) FROM group_delegation_batches WHERE group_id=? AND round_seq=? AND status IN (?,?)`,
						g.ID, revB.RoundSeq, BatchStatusWaiting, BatchStatusReviewing,
					).Scan(&remaining); cerr == nil && remaining == 0 {
						summary := truncateUTF8Bytes(strings.TrimSpace(replySummary), 1000)
						_, _ = tx.Exec(`UPDATE group_goals SET status=?, summary=?, updated_at=? WHERE root_code=?`,
							GroupGoalCompleted, summary, nowMs, goal.RootCode)
						completedReviewGoal = true
						notice, nerr := e.store.appendMessageTx(tx, Message{
							GroupID:       g.ID,
							SenderType:    SenderSystem,
							SenderAlias:   "system",
							ReplyToSeq:    goal.RoundSeq,
							ReplyToCode:   goal.RootCode,
							Intent:        IntentGoal,
							Body:          fmt.Sprintf("Goal #%d completed by @%s (wave %d/%d).", goal.RoundSeq, revB.CoordinatorAlias, revB.Wave, revB.MaxWaves),
							CaptureSource: CaptureSystem,
							CreatedAt:     now,
						})
						if nerr == nil {
							notices = append(notices, notice)
						}
					}
				}
			}
		} else if !errors.Is(err, sql.ErrNoRows) {
			return nil, nil, err
		}

		// Direct Goal completion / failure pause when coordinator ends a turn with no remaining batches or active dispatches.
		if !completedReviewGoal {
			var roundSeq int64
			var dispMemberID, dispMemberAlias string
			if derr := tx.QueryRow(
				`SELECT m.round_seq, d.member_id, d.member_alias
				 FROM group_dispatches d
				 JOIN group_messages m ON m.code = d.trigger_msg_code AND m.group_id = d.group_id
				 WHERE d.id=?`,
				settledDispatchID,
			).Scan(&roundSeq, &dispMemberID, &dispMemberAlias); derr == nil {
				if goal, ok, gerr := activeGroupGoalTx(tx, g.ID, roundSeq); gerr == nil && ok && goal.CoordinatorMemberID == dispMemberID {
					var remainingBatches, activeDisps int
					_ = tx.QueryRow(
						`SELECT count(*) FROM group_delegation_batches WHERE group_id=? AND round_seq=? AND status IN (?,?,?)`,
						g.ID, roundSeq, BatchStatusWaiting, BatchStatusReviewing, BatchStatusPaused,
					).Scan(&remainingBatches)
					_ = tx.QueryRow(
						`SELECT count(*) FROM group_dispatches d
						 JOIN group_messages m ON m.code = d.trigger_msg_code AND m.group_id = d.group_id
						 WHERE d.group_id=? AND m.round_seq=? AND d.id != ? AND d.status IN (?,?,?,?)`,
						g.ID, roundSeq, settledDispatchID, DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
					).Scan(&activeDisps)
					if remainingBatches == 0 && activeDisps == 0 {
						if settledStatus == DispatchReplied {
							summary := truncateUTF8Bytes(strings.TrimSpace(replySummary), 1000)
							_, _ = tx.Exec(`UPDATE group_goals SET status=?, summary=?, updated_at=? WHERE root_code=?`,
								GroupGoalCompleted, summary, nowMs, goal.RootCode)
							notice, nerr := e.store.appendMessageTx(tx, Message{
								GroupID:       g.ID,
								SenderType:    SenderSystem,
								SenderAlias:   "system",
								ReplyToSeq:    goal.RoundSeq,
								ReplyToCode:   goal.RootCode,
								Intent:        IntentGoal,
								Body:          fmt.Sprintf("Goal #%d completed by @%s.", goal.RoundSeq, dispMemberAlias),
								CaptureSource: CaptureSystem,
								CreatedAt:     now,
							})
							if nerr == nil {
								notices = append(notices, notice)
							}
						} else {
							summary := fmt.Sprintf("coordinator dispatch ended with status %s", settledStatus)
							_, _ = tx.Exec(`UPDATE group_goals SET status=?, summary=?, updated_at=? WHERE root_code=?`,
								GroupGoalPaused, summary, nowMs, goal.RootCode)
							notice, nerr := e.store.appendMessageTx(tx, Message{
								GroupID:       g.ID,
								SenderType:    SenderSystem,
								SenderAlias:   "system",
								ReplyToSeq:    goal.RoundSeq,
								ReplyToCode:   goal.RootCode,
								Intent:        IntentGoal,
								Body:          fmt.Sprintf("Goal #%d paused: coordinator @%s %s.", goal.RoundSeq, dispMemberAlias, settledStatus),
								CaptureSource: CaptureSystem,
								CreatedAt:     now,
							})
							if nerr == nil {
								notices = append(notices, notice)
							}
						}
					}
				}
			}
		}

		// Collect waiting batches referencing settledDispatchID as item or coordinator_dispatch_id.
		rows, err := tx.Query(
			`SELECT DISTINCT b.id FROM group_delegation_batches b
			 LEFT JOIN group_delegation_items i ON i.batch_id = b.id
			 WHERE b.status=? AND (i.dispatch_id=? OR b.coordinator_dispatch_id=?)`,
			BatchStatusWaiting, settledDispatchID, settledDispatchID,
		)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var bid string
			if serr := rows.Scan(&bid); serr != nil {
				_ = rows.Close()
				return nil, nil, serr
			}
			candidateIDs[bid] = true
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
	}

	if settledTaskID != "" {
		rows, err := tx.Query(
			`SELECT DISTINCT b.id FROM group_delegation_batches b
			 JOIN group_delegation_items i ON i.batch_id = b.id
			 WHERE b.status=? AND i.task_id=?`,
			BatchStatusWaiting, settledTaskID,
		)
		if err != nil {
			return nil, nil, err
		}
		for rows.Next() {
			var bid string
			if serr := rows.Scan(&bid); serr != nil {
				_ = rows.Close()
				return nil, nil, serr
			}
			candidateIDs[bid] = true
		}
		_ = rows.Close()
		if err := rows.Err(); err != nil {
			return nil, nil, err
		}
	}

	if len(candidateIDs) == 0 {
		return launches, notices, nil
	}

	members, err := e.store.listMembersLocked(tx, g.ID)
	if err != nil {
		return nil, nil, err
	}
	byID := make(map[string]Member, len(members))
	for _, m := range members {
		byID[m.ID] = m
	}

	for bid := range candidateIDs {
		b, err := scanDelegationBatch(tx.QueryRow(`SELECT `+batchSelectCols+` FROM group_delegation_batches WHERE id=?`, bid))
		if err != nil || b.Status != BatchStatusWaiting {
			continue
		}
		// Coordinator's own turn must be finished before firing report-back.
		coordDone, err := dispatchIsTerminalTx(tx, b.CoordinatorDispatchID)
		if err != nil {
			return nil, nil, err
		}
		if !coordDone {
			continue
		}
		// All child dispatches must be terminal.
		var activeDisps int
		if err := tx.QueryRow(
			`SELECT count(*) FROM group_delegation_items i
			 JOIN group_dispatches d ON d.id = i.dispatch_id
			 WHERE i.batch_id=? AND i.dispatch_id != '' AND d.status IN (?,?,?,?)`,
			b.ID, DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
		).Scan(&activeDisps); err != nil {
			return nil, nil, err
		}
		if activeDisps > 0 {
			continue
		}
		// All child /task items must have settled.
		var activeTasks int
		if err := tx.QueryRow(
			`SELECT count(*) FROM group_delegation_items WHERE batch_id=? AND task_id != '' AND item_status = ''`,
			b.ID,
		).Scan(&activeTasks); err != nil {
			return nil, nil, err
		}
		if activeTasks > 0 {
			continue
		}
		// All nested child batches must be terminal.
		var activeChildren int
		if err := tx.QueryRow(
			`SELECT count(*) FROM group_delegation_batches WHERE parent_batch_id=? AND status IN (?,?,?)`,
			b.ID, BatchStatusWaiting, BatchStatusReviewing, BatchStatusPaused,
		).Scan(&activeChildren); err != nil {
			return nil, nil, err
		}
		if activeChildren > 0 {
			continue
		}

		// Atomic single-fire transition.
		res, err := tx.Exec(`UPDATE group_delegation_batches SET status=?, updated_at=? WHERE id=? AND status=?`,
			BatchStatusReviewing, nowMs, b.ID, BatchStatusWaiting)
		if err != nil {
			return nil, nil, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			continue
		}

		// Apply round policy for accurate budget/hop checks.
		roundGroup := *g
		if err := applyRoundPolicy(tx, &roundGroup, b.RoundSeq); err != nil && !errors.Is(err, sql.ErrNoRows) {
			return nil, nil, err
		}

		coord, ok := byID[b.CoordinatorMemberID]
		if !ok {
			_, _ = tx.Exec(`UPDATE group_delegation_batches SET status=?, updated_at=? WHERE id=?`, BatchStatusCancelled, nowMs, b.ID)
			notice, nerr := e.store.appendMessageTx(tx, Message{
				GroupID:       g.ID,
				SenderType:    SenderSystem,
				SenderAlias:   "system",
				ReplyToSeq:    b.RoundSeq,
				ReplyToCode:   b.TriggerMsgCode,
				Intent:        IntentCallback,
				Body:          fmt.Sprintf("Wave %d/%d finished, but coordinator @%s was removed.", b.Wave, b.MaxWaves, b.CoordinatorAlias),
				CaptureSource: CaptureSystem,
				CreatedAt:     now,
			})
			if nerr == nil {
				notices = append(notices, notice)
			}
			continue
		}

		summaryCounts, err := summarizeBatchItemsTx(tx, b.ID)
		if err != nil {
			return nil, nil, err
		}

		if strings.TrimSpace(coord.PaneUID) == "" {
			_, _ = tx.Exec(`UPDATE group_delegation_batches SET status=?, updated_at=? WHERE id=?`, BatchStatusPaused, nowMs, b.ID)
			notice, nerr := e.store.appendMessageTx(tx, Message{
				GroupID:       g.ID,
				SenderType:    SenderSystem,
				SenderAlias:   "system",
				ReplyToSeq:    b.RoundSeq,
				ReplyToCode:   b.TriggerMsgCode,
				Intent:        IntentCallback,
				Body:          fmt.Sprintf("Wave %d/%d complete (%s), but coordinator @%s is offline. Reopen @%s to review.", b.Wave, b.MaxWaves, summaryCounts, coord.Alias, coord.Alias),
				CaptureSource: CaptureSystem,
				CreatedAt:     now,
			})
			if nerr == nil {
				notices = append(notices, notice)
			}
			continue
		}

		// Compute hop/wave/budget gates.
		var limitErr error
		if roundPaused := g.LoopGuard.forRound(b.RoundSeq); roundPaused.Paused {
			limitErr = errors.New(roundPaused.PauseReason)
		} else if b.Wave > b.MaxWaves {
			limitErr = fmt.Errorf("reached %d report-back waves", b.MaxWaves)
		} else {
			limitErr = checkBudget(tx, roundGroup, b.RoundSeq, 1)
		}
		hopLimit := roundGroup.Policy.MaxAgentHops
		coordHop := 0
		if b.CoordinatorDispatchID != "" {
			var h int
			if herr := tx.QueryRow(`SELECT hop_depth FROM group_dispatches WHERE id=?`, b.CoordinatorDispatchID).Scan(&h); herr == nil {
				coordHop = h
			}
		}
		// Use the highest hop depth reached by any child item in this batch (or settled item)
		// so report-back callbacks always monotonically advance the round's hop chain.
		var maxItemHop int
		_ = tx.QueryRow(
			`SELECT COALESCE(MAX(d.hop_depth), 0) FROM group_delegation_items i
			 JOIN group_dispatches d ON d.id = i.dispatch_id
			 WHERE i.batch_id=?`,
			b.ID,
		).Scan(&maxItemHop)
		baseHop := max(coordHop, maxItemHop)
		nextHop := baseHop + 1
		if limitErr == nil && nextHop > hopLimit {
			limitErr = fmt.Errorf("reached %d consecutive agent-to-agent hops", hopLimit)
		}

		if limitErr != nil {
			_, _ = tx.Exec(`UPDATE group_delegation_batches SET status=?, updated_at=? WHERE id=?`, BatchStatusPaused, nowMs, b.ID)
			// If Loop Guard already paused this round (e.g. child tried to hand back and hit hop cap),
			// do not append a duplicate pending trigger or callback notice.
			if g.LoopGuard.forRound(b.RoundSeq).Paused {
				continue
			}
			reason := limitErr.Error()
			g.LoopGuard.Paused = true
			g.LoopGuard.PauseReason = reason
			g.LoopGuard.ConsecutiveHops = max(g.LoopGuard.ConsecutiveHops, baseHop)
			cbMsg, cerr := e.store.appendMessageTx(tx, Message{
				GroupID:       g.ID,
				SenderType:    SenderSystem,
				SenderAlias:   "system",
				ReplyToSeq:    b.RoundSeq,
				ReplyToCode:   b.TriggerMsgCode,
				Intent:        IntentCallback,
				Body:          fmt.Sprintf("Delegation review paused (%s) after wave %d/%d (%s). Run /continue to wake @%s.", reason, b.Wave, b.MaxWaves, summaryCounts, coord.Alias),
				CaptureSource: CaptureSystem,
				CreatedAt:     now,
			})
			if cerr != nil {
				return nil, nil, cerr
			}
			g.LoopGuard.Pending = append(g.LoopGuard.Pending, PendingTrigger{
				TriggerMsgSeq:  cbMsg.GroupSeq,
				TriggerMsgCode: cbMsg.Code,
				SenderAlias:    "system",
				TargetAliases:  []string{coord.Alias},
				Targets:        []PendingTarget{{MemberID: coord.ID, PaneUID: coord.PaneUID}},
				RoundSeq:       b.RoundSeq,
				Reason:         reason,
				HopDepth:       coordHop,
			})
			if _, err := tx.Exec(
				`UPDATE groups SET consecutive_hops=?, loop_paused=1, loop_pause_reason=?, pending_json=?, updated_at=? WHERE id=?`,
				g.LoopGuard.ConsecutiveHops, g.LoopGuard.PauseReason, marshalJSONOr(g.LoopGuard.Pending, "[]"), nowMs, g.ID,
			); err != nil {
				return nil, nil, err
			}
			_, _ = tx.Exec(`UPDATE group_delegation_batches SET callback_msg_code=? WHERE id=?`, cbMsg.Code, b.ID)
			notices = append(notices, cbMsg)
			continue
		}

		// Create callback system message & dispatch to wake coordinator.
		cbMsg, cerr := e.store.appendMessageTx(tx, Message{
			GroupID:       g.ID,
			SenderType:    SenderSystem,
			SenderAlias:   "system",
			ReplyToSeq:    b.RoundSeq,
			ReplyToCode:   b.TriggerMsgCode,
			Intent:        IntentCallback,
			Body:          fmt.Sprintf("Wave %d/%d complete (%s) — waking @%s to review.", b.Wave, b.MaxWaves, summaryCounts, coord.Alias),
			CaptureSource: CaptureSystem,
			HopDepth:      nextHop,
			CreatedAt:     now,
		})
		if cerr != nil {
			return nil, nil, cerr
		}
		cbDisp, derr := e.store.insertDispatchTx(tx, Dispatch{
			GroupID:        g.ID,
			TriggerMsgSeq:  cbMsg.GroupSeq,
			TriggerMsgCode: cbMsg.Code,
			MemberID:       coord.ID,
			MemberAlias:    coord.Alias,
			PaneUID:        coord.PaneUID,
			Status:         DispatchQueued,
			HopDepth:       nextHop,
			CreatedAt:      now,
		}, hopLimit)
		if derr != nil {
			return nil, nil, derr
		}
		if _, err := tx.Exec(
			`UPDATE group_delegation_batches SET callback_msg_code=?, callback_dispatch_id=?, updated_at=? WHERE id=?`,
			cbMsg.Code, cbDisp.ID, nowMs, b.ID,
		); err != nil {
			return nil, nil, err
		}
		notices = append(notices, cbMsg)
		launches = append(launches, callbackLaunch{
			group:    roundGroup,
			trigger:  cbMsg,
			dispatch: cbDisp,
		})
	}
	return launches, notices, nil
}

func summarizeBatchItemsTx(tx *sql.Tx, batchID string) (string, error) {
	rows, err := tx.Query(
		`SELECT COALESCE(d.status, ''), i.task_id, i.item_status
		 FROM group_delegation_items i
		 LEFT JOIN group_dispatches d ON d.id = i.dispatch_id
		 WHERE i.batch_id=?`,
		batchID,
	)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	total, replied, skipped, failed := 0, 0, 0, 0
	for rows.Next() {
		var dispSt, taskID, itemSt string
		if serr := rows.Scan(&dispSt, &taskID, &itemSt); serr != nil {
			return "", serr
		}
		total++
		st := dispSt
		if taskID != "" {
			st = itemSt
		}
		switch st {
		case DispatchReplied, "succeeded":
			replied++
		case DispatchSkipped:
			skipped++
		default:
			failed++
		}
	}
	if err := rows.Err(); err != nil {
		return "", err
	}
	var parts []string
	if replied > 0 {
		parts = append(parts, fmt.Sprintf("%d/%d done", replied, total))
	}
	if skipped > 0 {
		parts = append(parts, fmt.Sprintf("%d skipped", skipped))
	}
	if failed > 0 {
		parts = append(parts, fmt.Sprintf("%d failed/timeout", failed))
	}
	if len(parts) == 0 {
		return fmt.Sprintf("%d item(s)", total), nil
	}
	return strings.Join(parts, ", "), nil
}

// StartGroupGoal creates a new /goal @coordinator round with elevated wave,
// dispatch, hop, and deadline budgets and round-scoped coordinator delegation rights.
func (e *Engine) StartGroupGoal(in GroupGoalInput) (GroupGoalResult, error) {
	objective := strings.TrimSpace(in.Objective)
	if objective == "" {
		return GroupGoalResult{}, errors.New("goal objective cannot be empty")
	}
	coordAlias := NormalizeAlias(in.Coordinator)
	if coordAlias == "" {
		return GroupGoalResult{}, errors.New("goal requires a @coordinator member")
	}
	maxWaves := in.MaxWaves
	if maxWaves <= 0 {
		maxWaves = DefaultGoalMaxWaves
	}
	if maxWaves > MaxAllowedReportBackWaves {
		maxWaves = MaxAllowedReportBackWaves
	}

	var result GroupGoalResult
	var triggerMsg Message
	var updatedGroup Group
	var createdDispatches []Dispatch

	e.store.mu.Lock()
	tx, err := e.store.db.Begin()
	if err != nil {
		e.store.mu.Unlock()
		return GroupGoalResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	g, err := e.store.getGroupLocked(tx, in.GroupRef)
	if err != nil {
		e.store.mu.Unlock()
		return GroupGoalResult{}, err
	}
	if g.Archived {
		e.store.mu.Unlock()
		return GroupGoalResult{}, ErrGroupArchived
	}
	if g.Policy.DispatchMode == DispatchModeIndependent {
		e.store.mu.Unlock()
		return GroupGoalResult{}, errors.New("/goal requires a parallel or sequential group")
	}
	members, err := e.store.listMembersLocked(tx, g.ID)
	if err != nil {
		e.store.mu.Unlock()
		return GroupGoalResult{}, err
	}
	var coord Member
	found := false
	for _, m := range members {
		if NormalizeAlias(m.Alias) == coordAlias {
			coord = m
			found = true
			break
		}
	}
	if !found {
		e.store.mu.Unlock()
		return GroupGoalResult{}, fmt.Errorf("%w: @%s", ErrMemberNotFound, coordAlias)
	}
	if coord.AgentID == "codex" || coord.AgentID == "agy" {
		e.store.mu.Unlock()
		return GroupGoalResult{}, fmt.Errorf("@%s (%s) uses marked-envelope capture which does not support peer delegation; choose a native dodo or explicit-reply CLI member as /goal coordinator", coord.Alias, coord.AgentID)
	}

	senderAlias := strings.TrimSpace(in.SenderAlias)
	if senderAlias == "" {
		senderAlias = "human"
	}
	now := time.Now()
	body := fmt.Sprintf("@%s [GOAL] %s", coord.Alias, objective)
	msg, err := e.store.appendMessageTx(tx, Message{
		Intent:        IntentGoal,
		GroupID:       g.ID,
		SenderType:    SenderHuman,
		SenderAlias:   senderAlias,
		Mentions:      []string{coord.Alias},
		Body:          body,
		CaptureSource: CaptureHuman,
		CreatedAt:     now,
	})
	if err != nil {
		e.store.mu.Unlock()
		return GroupGoalResult{}, err
	}

	roundPol := g.Policy.Normalize()
	roundPol.AllowAgentMentions = true
	roundPol.ReportBackOnHandoff = true
	roundPol.MaxReportBackWaves = maxWaves
	roundPol.MaxDispatchesPerRound = max(roundPol.MaxDispatchesPerRound, DefaultGoalMaxDispatches)
	if in.MaxDispatchesPerRound > 0 {
		roundPol.MaxDispatchesPerRound = min(128, in.MaxDispatchesPerRound)
	}
	roundPol.RoundTimeoutSec = max(roundPol.RoundTimeoutSec, DefaultGoalRoundTimeoutSec)
	if in.RoundTimeoutSec > 0 {
		roundPol.RoundTimeoutSec = min(86400, in.RoundTimeoutSec)
	}
	roundPol.MaxAgentHops = max(roundPol.MaxAgentHops, maxWaves*2+2)

	if _, err := tx.Exec(`UPDATE group_round_policy SET policy_json=? WHERE root_code=?`,
		marshalJSONOr(roundPol, "{}"), msg.Code); err != nil {
		e.store.mu.Unlock()
		return GroupGoalResult{}, err
	}

	goal := GroupGoal{
		RootCode:            msg.Code,
		GroupID:             g.ID,
		RoundSeq:            msg.RoundSeq,
		CoordinatorMemberID: coord.ID,
		CoordinatorAlias:    coord.Alias,
		Objective:           objective,
		MaxWaves:            maxWaves,
		CurrentWave:         0,
		Status:              GroupGoalActive,
		CreatedAt:           now,
		UpdatedAt:           now,
	}
	if _, err := tx.Exec(
		`INSERT INTO group_goals (
			root_code, group_id, round_seq, coordinator_member_id, coordinator_alias,
			objective, max_waves, current_wave, status, summary, created_at, updated_at
		) VALUES (?, ?, ?, ?, ?, ?, ?, 0, ?, '', ?, ?)`,
		goal.RootCode, goal.GroupID, goal.RoundSeq, goal.CoordinatorMemberID, goal.CoordinatorAlias,
		goal.Objective, goal.MaxWaves, goal.Status, now.UnixMilli(), now.UnixMilli(),
	); err != nil {
		e.store.mu.Unlock()
		return GroupGoalResult{}, err
	}

	d, err := e.store.insertDispatchTx(tx, Dispatch{
		GroupID:        g.ID,
		TriggerMsgSeq:  msg.GroupSeq,
		TriggerMsgCode: msg.Code,
		MemberID:       coord.ID,
		MemberAlias:    coord.Alias,
		PaneUID:        coord.PaneUID,
		Status:         DispatchQueued,
		HopDepth:       0,
		CreatedAt:      now,
	}, roundPol.MaxAgentHops)
	if err != nil {
		e.store.mu.Unlock()
		return GroupGoalResult{}, err
	}
	createdDispatches = []Dispatch{d}
	triggerMsg = msg
	g.Policy = roundPol
	updatedGroup = g

	if err := tx.Commit(); err != nil {
		e.store.mu.Unlock()
		return GroupGoalResult{}, err
	}
	e.store.bumpVersion()
	e.store.mu.Unlock()

	e.emit("group.message", updatedGroup.ID, triggerMsg.SenderAlias, triggerMsg.Code, triggerMsg.Body)
	if e.rt != nil {
		e.rt.EnqueueDispatches(updatedGroup, triggerMsg, createdDispatches)
	}
	result = GroupGoalResult{
		Group:      updatedGroup,
		Goal:       goal,
		Message:    triggerMsg,
		Dispatches: createdDispatches,
	}
	return result, nil
}

// RegisterDelegationTask attaches a /task worktree worker to the coordinator's
// delegation batch in a round (creating one if none exists yet).
func (e *Engine) RegisterDelegationTask(groupRef string, roundSeq int64, coordMemberID, taskID, workerAgent string) (string, error) {
	if strings.TrimSpace(taskID) == "" || strings.TrimSpace(coordMemberID) == "" {
		return "", nil
	}
	e.store.mu.Lock()
	tx, err := e.store.db.Begin()
	if err != nil {
		e.store.mu.Unlock()
		return "", err
	}
	defer func() { _ = tx.Rollback() }()

	g, err := e.store.getGroupLocked(tx, groupRef)
	if err != nil {
		e.store.mu.Unlock()
		return "", err
	}
	members, err := e.store.listMembersLocked(tx, g.ID)
	if err != nil {
		e.store.mu.Unlock()
		return "", err
	}
	var coord Member
	found := false
	for _, m := range members {
		if m.ID == coordMemberID {
			coord = m
			found = true
			break
		}
	}
	if !found {
		e.store.mu.Unlock()
		return "", ErrMemberNotFound
	}
	now := time.Now()
	nowMs := now.UnixMilli()

	// Reuse existing waiting batch for this coordinator in this round if present.
	existing, eerr := scanDelegationBatch(tx.QueryRow(
		`SELECT `+batchSelectCols+` FROM group_delegation_batches
		 WHERE group_id=? AND round_seq=? AND coordinator_member_id=? AND status=?
		 ORDER BY created_at DESC LIMIT 1`,
		g.ID, roundSeq, coord.ID, BatchStatusWaiting,
	))
	var batchID string
	if eerr == nil {
		batchID = existing.ID
	} else if errors.Is(eerr, sql.ErrNoRows) {
		goal, hasGoal, _ := activeGroupGoalTx(tx, g.ID, roundSeq)
		wave := 1
		maxWaves := g.Policy.MaxReportBackWaves
		if hasGoal {
			wave = max(1, goal.CurrentWave+1)
			maxWaves = max(maxWaves, goal.MaxWaves)
		}
		if maxWaves <= 0 {
			maxWaves = DefaultReportBackWaves
		}
		var rootCode string
		_ = tx.QueryRow(`SELECT code FROM group_messages WHERE group_id=? AND group_seq=?`, g.ID, roundSeq).Scan(&rootCode)
		batchID = NewBatchID()
		if _, err := tx.Exec(
			`INSERT INTO group_delegation_batches (
				id, group_id, round_seq, parent_batch_id,
				coordinator_member_id, coordinator_alias, coordinator_pane_uid, coordinator_dispatch_id,
				trigger_msg_code, wave, max_waves, status, callback_msg_code, callback_dispatch_id,
				created_at, updated_at
			) VALUES (?, ?, ?, '', ?, ?, ?, '', ?, ?, ?, ?, '', '', ?, ?)`,
			batchID, g.ID, roundSeq,
			coord.ID, coord.Alias, coord.PaneUID,
			rootCode, wave, maxWaves, BatchStatusWaiting,
			nowMs, nowMs,
		); err != nil {
			e.store.mu.Unlock()
			return "", err
		}
		if hasGoal && wave > goal.CurrentWave {
			_, _ = tx.Exec(`UPDATE group_goals SET current_wave=?, updated_at=? WHERE root_code=?`, wave, nowMs, goal.RootCode)
		}
	} else {
		e.store.mu.Unlock()
		return "", eerr
	}

	if _, err := tx.Exec(
		`INSERT OR IGNORE INTO group_delegation_items (batch_id, dispatch_id, task_id, member_id, member_alias, item_status, result_msg_code)
		 VALUES (?, '', ?, '', ?, '', '')`,
		batchID, taskID, workerAgent,
	); err != nil {
		e.store.mu.Unlock()
		return "", err
	}
	if err := tx.Commit(); err != nil {
		e.store.mu.Unlock()
		return "", err
	}
	e.store.bumpVersion()
	e.store.mu.Unlock()
	return batchID, nil
}

// SettleDelegationTask marks a linked /task worktree worker settled and triggers
// the coordinator report-back barrier if all batch items are now complete.
func (e *Engine) SettleDelegationTask(groupRef string, roundSeq int64, taskID, status, resultMsgCode string) error {
	if strings.TrimSpace(taskID) == "" {
		return nil
	}
	var launches []callbackLaunch
	var notices []Message
	var groupID string

	e.store.mu.Lock()
	tx, err := e.store.db.Begin()
	if err != nil {
		e.store.mu.Unlock()
		return err
	}
	defer func() { _ = tx.Rollback() }()

	g, err := e.store.getGroupLocked(tx, groupRef)
	if err != nil {
		e.store.mu.Unlock()
		return err
	}
	if g.Archived {
		e.store.mu.Unlock()
		return nil
	}
	groupID = g.ID
	if _, err := tx.Exec(
		`UPDATE group_delegation_items SET item_status=?, result_msg_code=? WHERE task_id=? AND item_status=''`,
		status, resultMsgCode, taskID,
	); err != nil {
		e.store.mu.Unlock()
		return err
	}
	now := time.Now()
	launches, notices, err = e.evaluateDelegationBatchesTx(tx, &g, "", taskID, status, "", now)
	if err != nil {
		e.store.mu.Unlock()
		return err
	}
	if err := tx.Commit(); err != nil {
		e.store.mu.Unlock()
		return err
	}
	e.store.bumpVersion()
	e.store.mu.Unlock()

	for _, n := range notices {
		e.emit("group.message", groupID, n.SenderAlias, n.Code, n.Body)
	}
	for _, l := range launches {
		if e.rt != nil {
			e.rt.EnqueueDispatches(l.group, l.trigger, []Dispatch{l.dispatch})
		}
	}
	_ = roundSeq
	return nil
}
