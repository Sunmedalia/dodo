package group

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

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
		if roundPaused := g.LoopGuard.ForRound(b.RoundSeq); roundPaused.Paused {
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
			if g.LoopGuard.ForRound(b.RoundSeq).Paused {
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
