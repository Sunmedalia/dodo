package group

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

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
	var goal GroupGoal

	err := func() error {
		e.store.mu.Lock()
		defer e.store.mu.Unlock()
		tx, err := e.store.beginWriteTx()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()

		g, err := e.store.getGroupLocked(tx, in.GroupRef)
		if err != nil {
			return err
		}
		if g.Archived {
			return ErrGroupArchived
		}
		if g.Policy.DispatchMode == DispatchModeIndependent {
			return errors.New("/goal requires a parallel or sequential group")
		}
		members, err := e.store.listMembersLocked(tx, g.ID)
		if err != nil {
			return err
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
			return fmt.Errorf("%w: @%s", ErrMemberNotFound, coordAlias)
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
			return err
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
			return err
		}

		goal = GroupGoal{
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
			return err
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
			return err
		}
		createdDispatches = []Dispatch{d}
		triggerMsg = msg
		g.Policy = roundPol
		updatedGroup = g

		if err := tx.Commit(); err != nil {
			return err
		}
		e.store.bumpVersion()
		return nil
	}()
	if err != nil {
		return GroupGoalResult{}, err
	}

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
	var batchID string
	err := func() error {
		e.store.mu.Lock()
		defer e.store.mu.Unlock()
		tx, err := e.store.beginWriteTx()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()

		g, err := e.store.getGroupLocked(tx, groupRef)
		if err != nil {
			return err
		}
		members, err := e.store.listMembersLocked(tx, g.ID)
		if err != nil {
			return err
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
			return ErrMemberNotFound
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
				return err
			}
			if hasGoal && wave > goal.CurrentWave {
				_, _ = tx.Exec(`UPDATE group_goals SET current_wave=?, updated_at=? WHERE root_code=?`, wave, nowMs, goal.RootCode)
			}
		} else {
			return eerr
		}

		if _, err := tx.Exec(
			`INSERT OR IGNORE INTO group_delegation_items (batch_id, dispatch_id, task_id, member_id, member_alias, item_status, result_msg_code)
		 VALUES (?, '', ?, '', ?, '', '')`,
			batchID, taskID, workerAgent,
		); err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		e.store.bumpVersion()
		return nil
	}()
	if err != nil {
		return "", err
	}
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

	archived := false
	err := func() error {
		e.store.mu.Lock()
		defer e.store.mu.Unlock()
		tx, err := e.store.beginWriteTx()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()

		g, err := e.store.getGroupLocked(tx, groupRef)
		if err != nil {
			return err
		}
		if g.Archived {
			archived = true
			return nil
		}
		groupID = g.ID
		if _, err := tx.Exec(
			`UPDATE group_delegation_items SET item_status=?, result_msg_code=? WHERE task_id=? AND item_status=''`,
			status, resultMsgCode, taskID,
		); err != nil {
			return err
		}
		now := time.Now()
		launches, notices, err = e.evaluateDelegationBatchesTx(tx, &g, "", taskID, status, "", now)
		if err != nil {
			return err
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		e.store.bumpVersion()
		return nil
	}()
	if err != nil {
		return err
	}
	if archived {
		return nil
	}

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
