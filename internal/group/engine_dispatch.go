package group

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// SettlePass marks an active dispatch as skipped after the agent thoughtfully
// chooses not to reply. When all dispatches for a trigger finish with zero
// replies and at least one pass, a concise system notice is appended.
func (e *Engine) SettlePass(in PassInput) (PassResult, error) {
	id := strings.TrimSpace(in.DispatchID)
	if id == "" {
		return PassResult{}, ErrDispatchNotFound
	}
	capture := strings.TrimSpace(in.CaptureSource)
	if capture == "" {
		capture = CaptureCLIReply
	}
	reason := cleanPassReason(in.Reason)

	var disp Dispatch
	var noticeMsg *Message
	var allPassed bool
	var groupID string
	var cbLaunches []callbackLaunch
	var cbNotices []Message

	var earlyPass *PassResult
	err := func() error {
		e.store.mu.Lock()
		defer e.store.mu.Unlock()
		tx, err := e.store.beginWriteTx()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()

		disp, err = scanDispatch(tx.QueryRow(`SELECT `+dispatchSelectCols+` FROM group_dispatches WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrDispatchNotFound
		}
		if err != nil {
			return err
		}
		if (in.MemberID != "" && in.MemberID != disp.MemberID) || (in.PaneUID != "" && in.PaneUID != disp.PaneUID) {
			return ErrUnauthorized
		}
		if in.GroupRef != "" {
			claimed, gerr := e.store.getGroupLocked(tx, in.GroupRef)
			if gerr != nil || claimed.ID != disp.GroupID {
				return ErrUnauthorized
			}
		}
		if IsTerminalDispatchStatus(disp.Status) {
			earlyPass = &PassResult{Dispatch: disp, Settled: false}
			return nil
		}

		g, err := e.store.getGroupLocked(tx, disp.GroupID)
		if err != nil {
			return err
		}
		if g.Archived {
			return ErrGroupArchived
		}
		groupID = g.ID

		members, err := e.store.listMembersLocked(tx, g.ID)
		if err != nil {
			return err
		}
		member, foundMember := findMemberForDispatch(members, true, disp.MemberID, in.MemberID, in.MemberAlias, in.PaneUID)
		if !foundMember {
			return ErrMemberNotFound
		}

		if err = applyRoundPolicy(tx, &g, disp.TriggerMsgSeq); err != nil {
			return err
		}
		trig, err := scanMessage(tx.QueryRow(`SELECT `+msgSelectCols+` FROM group_messages WHERE group_id = ? AND code = ?`, g.ID, disp.TriggerMsgCode))
		if err != nil {
			return err
		}
		if !CanPassDispatch(g.Policy, trig) {
			return errors.New("passing is disabled for this dispatch")
		}

		now := time.Now()
		res, err := tx.Exec(
			`UPDATE group_dispatches
		 SET status = ?, capture_source = ?, error_text = ?, finished_at = ?
		 WHERE id = ? AND status IN (?, ?, ?, ?)`,
			DispatchSkipped, capture, reason, now.UnixMilli(), disp.ID,
			DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
		)
		if err != nil {
			return err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			earlyPass = &PassResult{Dispatch: disp, Settled: false}
			return nil
		}
		if _, err := tx.Exec(advanceMemberCursor, disp.TriggerMsgSeq, disp.MemberID, disp.PaneUID); err != nil {
			return err
		}

		disp.Status = DispatchSkipped
		disp.CaptureSource = capture
		disp.ErrorText = reason
		disp.FinishedAt = now

		// Check sibling outcomes for the same trigger message.
		rows, err := tx.Query(
			`SELECT status, member_alias FROM group_dispatches WHERE group_id = ? AND trigger_msg_code = ? ORDER BY rowid`,
			g.ID, disp.TriggerMsgCode,
		)
		if err != nil {
			return err
		}
		var total, active, replied, skipped int
		var skippedAliases []string
		for rows.Next() {
			var st, alias string
			if serr := rows.Scan(&st, &alias); serr != nil {
				_ = rows.Close()
				return serr
			}
			total++
			switch st {
			case DispatchReplied:
				replied++
			case DispatchSkipped:
				skipped++
				skippedAliases = append(skippedAliases, "@"+alias)
			case DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission:
				active++
			}
		}
		if err := rows.Close(); err != nil {
			return err
		}
		if err := rows.Err(); err != nil {
			return err
		}

		if active == 0 && replied == 0 && skipped > 0 {
			allPassed = true
			var text string
			switch {
			case skipped == total && total == 1:
				if reason != "" {
					text = fmt.Sprintf("@%s passed: %s", member.Alias, reason)
				} else {
					text = fmt.Sprintf("@%s passed.", member.Alias)
				}
			case skipped == total:
				text = fmt.Sprintf("All mentioned members passed (%s).", strings.Join(skippedAliases, ", "))
			default:
				text = fmt.Sprintf("No member replied (%s passed).", strings.Join(skippedAliases, ", "))
			}
			notice, nerr := e.store.appendMessageTx(tx, Message{
				GroupID:       g.ID,
				SenderType:    SenderSystem,
				SenderAlias:   "system",
				ReplyToSeq:    trig.GroupSeq,
				ReplyToCode:   trig.Code,
				Body:          text,
				CaptureSource: CaptureSystem,
				CreatedAt:     now,
			})
			if nerr != nil {
				return nerr
			}
			noticeMsg = &notice
		}

		cbLaunches, cbNotices, err = e.evaluateDelegationBatchesTx(tx, &g, disp.ID, "", DispatchSkipped, "", now)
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
		return PassResult{}, err
	}
	if earlyPass != nil {
		return *earlyPass, nil
	}

	e.emit("group.dispatch", groupID, disp.MemberAlias, disp.Status, disp.ErrorText)
	if noticeMsg != nil {
		e.emit("group.message", groupID, noticeMsg.SenderAlias, noticeMsg.Code, noticeMsg.Body)
	}
	for _, n := range cbNotices {
		e.emit("group.message", groupID, n.SenderAlias, n.Code, n.Body)
	}
	for _, l := range cbLaunches {
		if e.rt != nil {
			e.rt.EnqueueDispatches(l.group, l.trigger, []Dispatch{l.dispatch})
		}
	}
	return PassResult{
		Dispatch:      disp,
		Settled:       true,
		AllPassed:     allPassed,
		NoticeMessage: noticeMsg,
	}, nil
}

// ClaimDispatch atomically acquires the single-responder lock for an /any
// dispatch and cancels all sibling dispatches for the same trigger message.
func (e *Engine) ClaimDispatch(in ClaimInput) (ClaimResult, error) {
	id := strings.TrimSpace(in.DispatchID)
	if id == "" {
		return ClaimResult{}, ErrDispatchNotFound
	}

	var disp Dispatch
	var winnerAlias string
	var claimed bool
	var cancelled []Dispatch
	var wasWorking map[string]bool
	var groupID string

	var earlyClaim *ClaimResult
	loseChanged := false
	err := func() error {
		e.store.mu.Lock()
		defer e.store.mu.Unlock()
		tx, err := e.store.beginWriteTx()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()

		disp, err = scanDispatch(tx.QueryRow(`SELECT `+dispatchSelectCols+` FROM group_dispatches WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrDispatchNotFound
		}
		if err != nil {
			return err
		}
		if (in.MemberID != "" && in.MemberID != disp.MemberID) || (in.PaneUID != "" && in.PaneUID != disp.PaneUID) {
			return ErrUnauthorized
		}
		if in.GroupRef != "" {
			claimedG, gerr := e.store.getGroupLocked(tx, in.GroupRef)
			if gerr != nil || claimedG.ID != disp.GroupID {
				return ErrUnauthorized
			}
		}

		g, err := e.store.getGroupLocked(tx, disp.GroupID)
		if err != nil {
			return err
		}
		if g.Archived {
			return ErrGroupArchived
		}
		groupID = g.ID

		members, err := e.store.listMembersLocked(tx, g.ID)
		if err != nil {
			return err
		}
		member, foundMember := findMemberForDispatch(members, true, disp.MemberID, in.MemberID, in.MemberAlias, in.PaneUID)
		if !foundMember {
			return ErrMemberNotFound
		}

		trig, err := scanMessage(tx.QueryRow(`SELECT `+msgSelectCols+` FROM group_messages WHERE group_id = ? AND code = ?`, g.ID, disp.TriggerMsgCode))
		if err != nil {
			return err
		}
		if trig.Intent != IntentAny {
			return errors.New("claim is only supported for /any single-responder requests")
		}

		now := time.Now()
		var existingDispID, existingAlias string
		cerr := tx.QueryRow(`SELECT dispatch_id, member_alias FROM group_trigger_claims WHERE trigger_msg_code = ?`, trig.Code).Scan(&existingDispID, &existingAlias)
		switch {
		case cerr == nil && existingDispID == disp.ID:
			if IsTerminalDispatchStatus(disp.Status) {
				return errors.New("dispatch is already finished")
			}
			earlyClaim = &ClaimResult{Claimed: true, WinnerAlias: member.Alias, Dispatch: disp}
			return nil
		case cerr == nil && existingDispID != disp.ID:
			winnerAlias = existingAlias
			changed := false
			if !IsTerminalDispatchStatus(disp.Status) {
				disp.Status = DispatchCancelled
				disp.ErrorText = "claimed by @" + existingAlias
				disp.FinishedAt = now
				if _, err := tx.Exec(
					`UPDATE group_dispatches SET status = ?, error_text = ?, finished_at = ?
				 WHERE id = ? AND status IN (?, ?, ?, ?)`,
					disp.Status, disp.ErrorText, now.UnixMilli(), disp.ID,
					DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
				); err != nil {
					return err
				}
				changed = true
			}
			if changed {
				if err := tx.Commit(); err != nil {
					return err
				}
				e.store.bumpVersion()
				loseChanged = true
			}
			earlyClaim = &ClaimResult{Claimed: false, WinnerAlias: winnerAlias, Dispatch: disp}
			return nil
		case errors.Is(cerr, sql.ErrNoRows):
			if IsTerminalDispatchStatus(disp.Status) {
				return errors.New("dispatch is already finished")
			}
			if _, err := tx.Exec(
				`INSERT INTO group_trigger_claims (trigger_msg_code, group_id, dispatch_id, member_id, member_alias, claimed_at)
			 VALUES (?, ?, ?, ?, ?, ?)`,
				trig.Code, g.ID, disp.ID, member.ID, member.Alias, now.UnixMilli(),
			); err != nil {
				return err
			}
			cancelled, wasWorking, err = cancelSiblingDispatchesTx(tx, g.ID, trig.Code, disp.ID, "claimed by @"+member.Alias, now)
			if err != nil {
				return err
			}
			claimed = true
			winnerAlias = member.Alias
		default:
			return cerr
		}

		if err := tx.Commit(); err != nil {
			return err
		}
		e.store.bumpVersion()
		return nil
	}()
	if err != nil {
		return ClaimResult{}, err
	}
	if earlyClaim != nil {
		if loseChanged {
			e.emit("group.dispatch", groupID, earlyClaim.Dispatch.MemberAlias, earlyClaim.Dispatch.Status, earlyClaim.Dispatch.ID)
		}
		return *earlyClaim, nil
	}

	aliases := make([]string, 0, len(cancelled))
	for _, c := range cancelled {
		aliases = append(aliases, c.MemberAlias)
	}
	e.emit("group.dispatch", groupID, disp.MemberAlias, "claimed", disp.ID)
	if len(cancelled) > 0 {
		e.emitCancelled(cancelled)
		if e.rt != nil {
			e.rt.CancelOwnedDispatches(cancelled, wasWorking)
		}
	}
	return ClaimResult{
		Claimed:          claimed,
		WinnerAlias:      winnerAlias,
		Dispatch:         disp,
		Cancelled:        cancelled,
		CancelledAliases: aliases,
	}, nil
}

// MarkDispatchStatus transitions an active dispatch and emits group.dispatch.
// When entering a terminal status (failed, timeout, cancelled), it atomically
// evaluates any waiting delegation batches so coordinators are still woken up.
func (e *Engine) MarkDispatchStatus(dispatchID, status, errText string) (Dispatch, bool, error) {
	if !IsTerminalDispatchStatus(status) {
		d, changed, err := e.store.UpdateDispatchStatus(dispatchID, status, errText)
		if err != nil || !changed {
			return d, changed, err
		}
		e.emit("group.dispatch", d.GroupID, d.MemberAlias, d.Status, d.ErrorText)
		return d, true, nil
	}

	var d Dispatch
	var changed bool
	var launches []callbackLaunch
	var notices []Message

	var earlyDisp *Dispatch
	err := func() error {
		e.store.mu.Lock()
		defer e.store.mu.Unlock()
		tx, err := e.store.beginWriteTx()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()

		cur, err := scanDispatch(tx.QueryRow(`SELECT `+dispatchSelectCols+` FROM group_dispatches WHERE id = ?`, dispatchID))
		if errors.Is(err, sql.ErrNoRows) {
			return ErrDispatchNotFound
		}
		if err != nil {
			return err
		}
		if IsTerminalDispatchStatus(cur.Status) {
			earlyDisp = &cur
			return nil
		}
		now := time.Now()
		nowMs := now.UnixMilli()
		if _, err := tx.Exec(
			`UPDATE group_dispatches SET status=?, error_text=?, finished_at=? WHERE id=? AND status IN (?,?,?,?)`,
			status, errText, nowMs, dispatchID,
			DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
		); err != nil {
			return err
		}
		cur.Status = status
		cur.ErrorText = errText
		cur.FinishedAt = now
		d = cur
		changed = true

		g, gerr := e.store.getGroupLocked(tx, d.GroupID)
		if gerr == nil && !g.Archived {
			launches, notices, err = e.evaluateDelegationBatchesTx(tx, &g, d.ID, "", status, "", now)
			if err != nil {
				return err
			}
		}
		if err := tx.Commit(); err != nil {
			return err
		}
		e.store.bumpVersion()
		return nil
	}()
	if err != nil {
		return Dispatch{}, false, err
	}
	if earlyDisp != nil {
		return *earlyDisp, false, nil
	}

	e.emit("group.dispatch", d.GroupID, d.MemberAlias, d.Status, d.ErrorText)
	for _, n := range notices {
		e.emit("group.message", d.GroupID, n.SenderAlias, n.Code, n.Body)
	}
	for _, l := range launches {
		if e.rt != nil {
			e.rt.EnqueueDispatches(l.group, l.trigger, []Dispatch{l.dispatch})
		}
	}
	return d, changed, nil
}

func (e *Engine) emitCancelled(ds []Dispatch) {
	for _, d := range ds {
		e.emit("group.dispatch", d.GroupID, d.MemberAlias, d.Status, d.ID)
	}
}

func (e *Engine) Stop(groupRef, roundRef, alias string, remove bool) (StopResult, error) {
	mode := memberStopKeep
	if remove {
		mode = memberStopRemove
	}
	r, err := e.store.stopDispatches(groupRef, roundRef, alias, "", "", true, mode)
	if err != nil {
		return StopResult{}, err
	}
	e.emitCancelled(r.Dispatches)
	return r, nil
}

// RemoveMemberByID pins a pending confirmation or pane-close event to the
// original membership even when another agent has taken over its alias.
func (e *Engine) RemoveMemberByID(groupRef, id string) (StopResult, error) {
	if id == "" {
		return StopResult{}, ErrMemberNotFound
	}
	r, err := e.store.stopDispatches(groupRef, "", "", id, "", true, memberStopRemove)
	if err == nil {
		e.emitCancelled(r.Dispatches)
	}
	return r, err
}

// DetachMemberPaneByID clears a closed pane binding while keeping the member
// configuration intact so it can be reopened later. When paneUID is non-empty,
// it verifies the member is still bound to that exact pane to ignore stale events.
func (e *Engine) DetachMemberPaneByID(groupRef, id, paneUID string) (StopResult, error) {
	if id == "" {
		return StopResult{}, ErrMemberNotFound
	}
	r, err := e.store.stopDispatches(groupRef, "", "", id, paneUID, true, memberStopDetach)
	if err == nil && r.Member.ID != "" {
		e.emitCancelled(r.Dispatches)
	}
	return r, err
}
