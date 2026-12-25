package group

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

func (e *Engine) routeAgentMentionsTx(tx *sql.Tx, g *Group, msg Message, targets []Member, currentHop, hopLimit int, now time.Time) ([]Dispatch, *Message, error) {
	nextHop := currentHop + 1
	budgetErr := checkBudget(tx, *g, msg.RoundSeq, len(targets))
	if budgetErr != nil && !errors.Is(budgetErr, ErrRoundFull) && !errors.Is(budgetErr, ErrRoundExpired) {
		return nil, nil, budgetErr
	}
	paused := g.LoopGuard.ForRound(msg.RoundSeq)
	if paused.Paused || nextHop > hopLimit || budgetErr != nil {
		aliases := make([]string, 0, len(targets))
		var bindings []PendingTarget
		for _, t := range targets {
			bindings = append(bindings, PendingTarget{MemberID: t.ID, PaneUID: t.PaneUID})
			aliases = append(aliases, t.Alias)
		}
		g.LoopGuard.ConsecutiveHops = max(g.LoopGuard.ConsecutiveHops, currentHop)
		g.LoopGuard.Paused = true
		g.LoopGuard.PauseReason = fmt.Sprintf("reached %d consecutive agent-to-agent hops", hopLimit)
		if paused.Paused {
			g.LoopGuard.PauseReason = paused.PauseReason
		}
		if budgetErr != nil {
			g.LoopGuard.PauseReason = budgetErr.Error()
		}
		g.LoopGuard.Pending = append(g.LoopGuard.Pending, PendingTrigger{
			TriggerMsgSeq:  msg.GroupSeq,
			TriggerMsgCode: msg.Code,
			SenderAlias:    msg.SenderAlias,
			TargetAliases:  aliases,
			Targets:        bindings,
			RoundSeq:       msg.RoundSeq,
			Reason:         g.LoopGuard.PauseReason,
			HopDepth:       currentHop,
		})
		if _, err := tx.Exec(
			`UPDATE groups SET consecutive_hops = ?, loop_paused = 1, loop_pause_reason = ?, pending_json = ?, updated_at = ? WHERE id = ?`,
			g.LoopGuard.ConsecutiveHops, g.LoopGuard.PauseReason, marshalJSONOr(g.LoopGuard.Pending, "[]"), now.UnixMilli(), g.ID,
		); err != nil {
			return nil, nil, err
		}
		tagged := make([]string, 0, len(aliases))
		for _, a := range aliases {
			tagged = append(tagged, "@"+a)
		}
		notice, err := e.store.appendMessageTx(tx, Message{
			GroupID:     g.ID,
			SenderType:  SenderSystem,
			SenderAlias: "system",
			ReplyToSeq:  msg.GroupSeq, ReplyToCode: msg.Code,
			Body:          fmt.Sprintf("Loop Guard paused (%s). Pending: %s.", g.LoopGuard.PauseReason, strings.Join(tagged, ", ")),
			CaptureSource: CaptureSystem,
			HopDepth:      currentHop,
			CreatedAt:     now,
		})
		if err != nil {
			return nil, nil, err
		}
		return nil, &notice, nil
	}

	if nextHop > g.LoopGuard.ConsecutiveHops {
		g.LoopGuard.ConsecutiveHops = nextHop
	}
	if _, err := tx.Exec(
		`UPDATE groups SET consecutive_hops = ?, updated_at = ? WHERE id = ?`,
		g.LoopGuard.ConsecutiveHops, now.UnixMilli(), g.ID,
	); err != nil {
		return nil, nil, err
	}
	var dispatches []Dispatch
	for _, tgt := range targets {
		d, err := e.store.insertDispatchTx(tx, Dispatch{
			GroupID:        g.ID,
			TriggerMsgSeq:  msg.GroupSeq,
			TriggerMsgCode: msg.Code,
			MemberID:       tgt.ID,
			MemberAlias:    tgt.Alias,
			PaneUID:        tgt.PaneUID,
			Status:         DispatchQueued,
			HopDepth:       nextHop,
			CreatedAt:      now,
		}, hopLimit)
		if err != nil {
			return nil, nil, err
		}
		dispatches = append(dispatches, d)
	}
	return dispatches, nil, nil
}

// ContinueRound resumes one discussion. An unqualified resume is only safe
// when there is exactly one paused round.
func (e *Engine) ContinueRound(groupRef, ref string, extraHops int) (PostResult, error) {
	if extraHops <= 0 {
		extraHops = DefaultMaxHops
	}
	extraHops = min(extraHops, MaxAllowedHops)
	type batch struct {
		trigger    Message
		dispatches []Dispatch
	}
	var batches []batch
	var updatedGroup Group
	var noticeMsg Message
	var allDispatches []Dispatch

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
			return ErrGroupArchived
		}
		members, err := e.store.listMembersLocked(tx, g.ID)
		if err != nil {
			return err
		}
		byID := make(map[string]Member, len(members))
		for _, m := range members {
			byID[m.ID] = m
		}
		var root int64
		if ref != "" {
			root, err = e.store.roundRootTx(tx, g.ID, ref)
			if err != nil {
				return err
			}
		} else {
			for _, p := range g.LoopGuard.Pending {
				if root != 0 && p.RoundSeq != root {
					return errors.New("multiple rounds paused; select a round first")
				}
				root = p.RoundSeq
			}
		}
		pending := g.LoopGuard.ForRound(root).Pending
		if root == 0 || len(pending) == 0 {
			return errors.New("no pending handoff for this round")
		}
		if err = applyRoundPolicy(tx, &g, root); err != nil {
			return err
		}
		now := time.Now()
		if err = discardPending(tx, &g, root, ""); err != nil {
			return err
		}
		for _, p := range pending {
			trig, err := scanMessage(tx.QueryRow(`SELECT `+msgSelectCols+` FROM group_messages WHERE group_id = ? AND group_seq = ?`, g.ID, p.TriggerMsgSeq))
			if err != nil || trig.Code != p.TriggerMsgCode || trig.RoundSeq != root || len(p.Targets) == 0 {
				return errors.New("handoff is stale; send a new request")
			}
			if !g.Policy.AllowAgentMentions || g.Policy.DispatchMode == DispatchModeIndependent {
				return errors.New("handoffs disabled for this group")
			}
			if err := checkBudget(tx, g, trig.RoundSeq, len(p.Targets)); err != nil {
				return err
			}
			var ds []Dispatch
			for _, target := range p.Targets {
				m, ok := byID[target.MemberID]
				if !ok || m.PaneUID != target.PaneUID {
					return errors.New("handoff target changed; send a new request")
				}
				d, err := e.store.insertDispatchTx(tx, Dispatch{
					GroupID:        g.ID,
					TriggerMsgSeq:  trig.GroupSeq,
					TriggerMsgCode: trig.Code,
					MemberID:       m.ID,
					MemberAlias:    m.Alias,
					PaneUID:        m.PaneUID,
					Status:         DispatchQueued,
					HopDepth:       0,
					CreatedAt:      now,
				}, extraHops)
				if err != nil {
					return err
				}
				// If resuming a paused delegation callback batch, reactivate it and extend wave limit.
				if trig.Intent == IntentCallback {
					_, _ = tx.Exec(
						`UPDATE group_delegation_batches
					 SET status=?, callback_dispatch_id=?, max_waves=MAX(max_waves, wave + ?), updated_at=?
					 WHERE callback_msg_code=? AND status=?`,
						BatchStatusReviewing, d.ID, max(1, extraHops/2), now.UnixMilli(), trig.Code, BatchStatusPaused,
					)
					_, _ = tx.Exec(
						`UPDATE group_goals
					 SET status=?, max_waves=MAX(max_waves, (SELECT COALESCE(MAX(max_waves), max_waves) FROM group_delegation_batches WHERE group_id=? AND round_seq=?)), updated_at=?
					 WHERE group_id=? AND round_seq=? AND status IN (?,?)`,
						GroupGoalActive, g.ID, root, now.UnixMilli(), g.ID, root, GroupGoalActive, GroupGoalPaused,
					)
				} else {
					// Unblock paused non-callback batches (e.g. child handoff back to coordinator hit hop cap).
					_, _ = tx.Exec(
						`UPDATE group_delegation_batches
					 SET status=?, updated_at=?
					 WHERE group_id=? AND round_seq=? AND status=? AND callback_msg_code='' AND coordinator_member_id=?`,
						BatchStatusSuperseded, now.UnixMilli(), g.ID, root, BatchStatusPaused, m.ID,
					)
					_, _ = tx.Exec(
						`UPDATE group_delegation_batches
					 SET status=?, updated_at=?
					 WHERE group_id=? AND round_seq=? AND status=? AND callback_msg_code='' AND coordinator_member_id!=?`,
						BatchStatusWaiting, now.UnixMilli(), g.ID, root, BatchStatusPaused, m.ID,
					)
					_, _ = tx.Exec(
						`UPDATE group_goals SET status=?, updated_at=? WHERE group_id=? AND round_seq=? AND status=?`,
						GroupGoalActive, now.UnixMilli(), g.ID, root, GroupGoalPaused,
					)
				}
				ds = append(ds, d)
				allDispatches = append(allDispatches, d)
			}
			if len(ds) > 0 {
				batches = append(batches, batch{trigger: trig, dispatches: ds})
			}
		}

		text := fmt.Sprintf("Loop Guard resumed (%d pending dispatch(es), budget %d hops).", len(allDispatches), extraHops)
		noticeMsg, err = e.store.appendMessageTx(tx, Message{
			GroupID:       g.ID,
			SenderType:    SenderSystem,
			SenderAlias:   "system",
			Body:          text,
			ReplyToSeq:    pending[0].TriggerMsgSeq,
			ReplyToCode:   pending[0].TriggerMsgCode,
			CaptureSource: CaptureSystem,
			CreatedAt:     now,
		})
		if err != nil {
			return err
		}
		updatedGroup = g

		if err := tx.Commit(); err != nil {
			return err
		}
		e.store.bumpVersion()
		return nil
	}()
	if err != nil {
		return PostResult{}, err
	}

	e.emit("group.message", updatedGroup.ID, "system", noticeMsg.Code, noticeMsg.Body)
	if e.rt != nil {
		for _, b := range batches {
			e.rt.EnqueueDispatches(updatedGroup, b.trigger, b.dispatches)
		}
	}
	return PostResult{
		Group:      updatedGroup,
		Message:    noticeMsg,
		Dispatches: allDispatches,
	}, nil
}

// memberRoundHopTx returns the hop depth and limit for member in roundSeq.
// It considers both active and already-replied dispatches so settling a
// dispatch before posting a follow-up in the same round cannot reset hop_depth
// to 0, while preferring an active dispatch (e.g. after ContinueRound).
func memberRoundHopTx(tx *sql.Tx, groupID string, roundSeq int64, memberID, paneUID string, defaultHop, defaultLimit int) (int, int) {
	var hop, limit int
	err := tx.QueryRow(
		`SELECT d.hop_depth, s.hop_limit
		 FROM group_dispatches d
		 JOIN group_dispatch_state s ON s.dispatch_id = d.id
		 JOIN group_messages t ON t.code = d.trigger_msg_code AND t.group_id = d.group_id
		 WHERE d.group_id = ? AND t.round_seq = ? AND d.member_id = ? AND d.pane_uid = ?
		   AND d.status IN (?, ?, ?, ?, ?)
		 ORDER BY CASE WHEN d.status IN (?, ?, ?, ?) THEN 0 ELSE 1 END, d.rowid DESC
		 LIMIT 1`,
		groupID, roundSeq, memberID, paneUID,
		DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission, DispatchReplied,
		DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
	).Scan(&hop, &limit)
	if err == nil {
		return hop, limit
	}
	return defaultHop, defaultLimit
}

// activeNonDelegatingIntentTx reports whether (memberID, paneUID) currently
// holds an active summary, critique, discuss, or frozen non-delegating dispatch
// in groupID.
func activeNonDelegatingIntentTx(tx *sql.Tx, groupID, memberID, paneUID string) (string, error) {
	rows, err := tx.Query(
		`SELECT m.intent, p.policy_json
		 FROM group_dispatches d
		 JOIN group_messages m ON m.code = d.trigger_msg_code AND m.group_id = d.group_id
		 JOIN group_messages root ON root.group_id = m.group_id AND root.group_seq = m.round_seq
		 LEFT JOIN group_round_policy p ON p.root_code = root.code
		 WHERE d.group_id = ? AND d.member_id = ? AND d.pane_uid = ?
		   AND d.status IN (?, ?, ?, ?)
		 ORDER BY d.created_at ASC`,
		groupID, memberID, paneUID,
		DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
	)
	if err != nil {
		return "", err
	}
	defer rows.Close()
	for rows.Next() {
		var intent string
		var rawPolicy []byte
		if serr := rows.Scan(&intent, &rawPolicy); serr != nil {
			return "", serr
		}
		if intent == "summary" || intent == IntentCritique || intent == "discuss" {
			return intent, nil
		}
		if len(rawPolicy) > 0 {
			rp := DefaultPolicy()
			if json.Unmarshal(rawPolicy, &rp) == nil {
				rp = rp.Normalize()
				if !rp.AllowAgentMentions || rp.DispatchMode == DispatchModeIndependent {
					return "non-delegating round", nil
				}
			}
		}
	}
	return "", rows.Err()
}
