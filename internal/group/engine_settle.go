package group

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

func findMemberForDispatch(members []Member, hasDispatch bool, dispMemberID, memberID, memberAlias, paneUID string) (Member, bool) {
	normAlias := NormalizeAlias(memberAlias)
	for _, m := range members {
		if hasDispatch && m.ID != dispMemberID {
			continue
		}
		if !hasDispatch && memberID == "" && paneUID == "" {
			continue
		}
		if memberID != "" && m.ID != memberID {
			continue
		}
		if memberAlias != "" && NormalizeAlias(m.Alias) != normAlias {
			continue
		}
		if paneUID != "" && m.PaneUID != paneUID {
			continue
		}
		return m, true
	}
	return Member{}, false
}

// SettleReply atomically settles an active dispatch (if present) and posts the
// agent's reply exactly once. If the specified dispatch was already settled,
// it returns (Message{}, Dispatch{}, false, nil) so lower-tier capture never double-posts.
func (e *Engine) SettleReply(in SettleInput) (Message, Dispatch, bool, error) {
	res, err := e.SettleReplyDetailed(in)
	return res.Message, res.Dispatch, res.Settled, err
}

// SettleReplyDetailed settles an active dispatch (if present), posts the reply,
// and returns any downstream handoff/admin dispatches, Loop Guard pause info,
// and actionable routing warnings.
func (e *Engine) SettleReplyDetailed(in SettleInput) (SettleResult, error) {
	body, err := validateBody(in.Body)
	if err != nil {
		return SettleResult{}, err
	}
	capture := strings.TrimSpace(in.CaptureSource)
	if capture == "" {
		capture = CaptureCLIReply
	}

	var savedMsg Message
	var settledDispatch Dispatch
	var nextDispatches []Dispatch
	var cancelledSiblings []Dispatch
	var cancelledWasWorking map[string]bool
	var lostRace bool
	var noticeMsg *Message
	var updatedGroup Group
	var hasDispatch bool
	var warning string
	var batchID string
	var wave int
	var cbLaunches []callbackLaunch
	var cbNotices []Message

	var earlySettle *SettleResult
	lostRaceCommitted := false
	err = func() error {
		e.store.mu.Lock()
		defer e.store.mu.Unlock()
		tx, err := e.store.beginWriteTx()
		if err != nil {
			return err
		}
		defer func() { _ = tx.Rollback() }()

		// Locate target dispatch (explicit ID or oldest active for member/pane).
		var disp Dispatch
		if id := strings.TrimSpace(in.DispatchID); id != "" {
			d, err := scanDispatch(tx.QueryRow(`SELECT `+dispatchSelectCols+` FROM group_dispatches WHERE id = ?`, id))
			if errors.Is(err, sql.ErrNoRows) {
				return ErrDispatchNotFound
			}
			if err != nil {
				return err
			}
			if (in.MemberID != "" && in.MemberID != d.MemberID) || (in.PaneUID != "" && in.PaneUID != d.PaneUID) {
				return ErrUnauthorized
			}
			if in.GroupRef != "" {
				claimed, err := e.store.getGroupLocked(tx, in.GroupRef)
				if err != nil || claimed.ID != d.GroupID {
					return ErrUnauthorized
				}
			}
			if IsTerminalDispatchStatus(d.Status) {
				// Already settled by a higher-priority tier (e.g. CLI reply before Hook Stop).
				var warn string
				if d.Status == DispatchCancelled && strings.TrimSpace(d.ErrorText) != "" {
					warn = d.ErrorText
				}
				earlySettle = &SettleResult{Dispatch: d, Settled: false, Warning: warn}
				return nil
			}
			disp = d
			hasDispatch = true
		}

		groupRef := in.GroupRef
		if hasDispatch {
			groupRef = disp.GroupID
		}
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

		member, foundMember := findMemberForDispatch(members, hasDispatch, disp.MemberID, in.MemberID, in.MemberAlias, in.PaneUID)
		if !foundMember {
			return ErrMemberNotFound
		}

		var replySeq int64
		var replyCode string
		if strings.TrimSpace(in.ReplyToRef) != "" {
			replySeq, replyCode, err = e.store.resolveMsgRefLocked(tx, g.ID, in.ReplyToRef)
			if err != nil || (hasDispatch && replySeq != disp.TriggerMsgSeq) {
				return ErrMessageNotFound
			}
		} else if hasDispatch {
			replySeq, replyCode = disp.TriggerMsgSeq, disp.TriggerMsgCode
		}

		now := time.Now()
		var triggerIntent string
		if hasDispatch {
			if err := tx.QueryRow("SELECT intent FROM group_messages WHERE code=?", disp.TriggerMsgCode).Scan(&triggerIntent); err != nil {
				return err
			}
			if triggerIntent == IntentAny {
				var existingDispID, existingAlias string
				cerr := tx.QueryRow(`SELECT dispatch_id, member_alias FROM group_trigger_claims WHERE trigger_msg_code = ?`, disp.TriggerMsgCode).Scan(&existingDispID, &existingAlias)
				switch {
				case cerr == nil && existingDispID != disp.ID:
					disp.Status = DispatchCancelled
					disp.ErrorText = "already handled by @" + existingAlias
					disp.FinishedAt = now
					if _, err := tx.Exec(
						`UPDATE group_dispatches SET status = ?, error_text = ?, finished_at = ?
					 WHERE id = ? AND status IN (?, ?, ?, ?)`,
						disp.Status, disp.ErrorText, now.UnixMilli(), disp.ID,
						DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
					); err != nil {
						return err
					}
					settledDispatch = disp
					warning = fmt.Sprintf("already handled by @%s", existingAlias)
					lostRace = true
				case errors.Is(cerr, sql.ErrNoRows):
					if _, err := tx.Exec(
						`INSERT INTO group_trigger_claims (trigger_msg_code, group_id, dispatch_id, member_id, member_alias, claimed_at)
					 VALUES (?, ?, ?, ?, ?, ?)`,
						disp.TriggerMsgCode, g.ID, disp.ID, member.ID, member.Alias, now.UnixMilli(),
					); err != nil {
						return err
					}
					cancelledSiblings, cancelledWasWorking, err = cancelSiblingDispatchesTx(tx, g.ID, disp.TriggerMsgCode, disp.ID, "answered by @"+member.Alias, now)
					if err != nil {
						return err
					}
				case cerr == nil && existingDispID == disp.ID:
					cancelledSiblings, cancelledWasWorking, err = cancelSiblingDispatchesTx(tx, g.ID, disp.TriggerMsgCode, disp.ID, "answered by @"+member.Alias, now)
					if err != nil {
						return err
					}
				default:
					return cerr
				}
			}
			if lostRace {
				if err := tx.Commit(); err != nil {
					return err
				}
				e.store.bumpVersion()
				lostRaceCommitted = true
				earlySettle = &SettleResult{Dispatch: settledDispatch, Settled: false, Warning: warning}
				return nil
			}
			// Conditional atomic transition prevents race double-posting across capture tiers.
			res, err := tx.Exec(
				`UPDATE group_dispatches
			 SET status = ?, capture_source = ?, finished_at = ?
			 WHERE id = ? AND status IN (?, ?, ?, ?)`,
				DispatchReplied, capture, now.UnixMilli(), disp.ID,
				DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
			)
			if err != nil {
				return err
			}
			if n, _ := res.RowsAffected(); n == 0 {
				earlySettle = &SettleResult{Dispatch: disp, Settled: false}
				return nil
			}
		}

		if hasDispatch {
			if err = applyRoundPolicy(tx, &g, disp.TriggerMsgSeq); err != nil {
				return err
			}
		} else if replySeq != 0 {
			if err = applyRoundPolicy(tx, &g, replySeq); err != nil {
				return err
			}
		}
		parsed := ParseMentions(body, members, member.Alias)
		var isRoundCoord bool
		checkRoundSeq := int64(0)
		if hasDispatch {
			_ = tx.QueryRow(`SELECT round_seq FROM group_messages WHERE code=?`, disp.TriggerMsgCode).Scan(&checkRoundSeq)
		} else if replySeq != 0 {
			_ = tx.QueryRow(`SELECT round_seq FROM group_messages WHERE group_id=? AND group_seq=?`, g.ID, replySeq).Scan(&checkRoundSeq)
		}
		if checkRoundSeq != 0 {
			_, isRoundCoord, _ = isRoundCoordinatorTx(tx, g.ID, checkRoundSeq, member.ID)
		}
		targets, err := handoffTargetsWithRole(in, members, member, g.Policy, parsed, isRoundCoord)
		if err != nil {
			return err
		}
		parentCode := disp.TriggerMsgCode
		if !hasDispatch {
			parentCode = replyCode
		}
		parentBlocked := false
		if parentCode != "" {
			var parentIntent string
			if err := tx.QueryRow("SELECT intent FROM group_messages WHERE code=?", parentCode).Scan(&parentIntent); err != nil {
				return err
			}
			if parentIntent == "summary" || parentIntent == IntentCritique {
				if len(in.HandoffTo) > 0 {
					return fmt.Errorf("%s cannot delegate", parentIntent)
				}
				// Quoting a reviewer in a summary or critique never schedules more work.
				targets = nil
				parentBlocked = true
			}
		}
		if !parentBlocked && !hasDispatch && member.Admin {
			if nonDel, ndErr := activeNonDelegatingIntentTx(tx, g.ID, member.ID, member.PaneUID); ndErr != nil {
				return ndErr
			} else if nonDel != "" {
				if len(in.HandoffTo) > 0 {
					return fmt.Errorf("%s cannot delegate", nonDel)
				}
				targets = nil
				parentBlocked = true
			}
		}
		if !hasDispatch && member.Admin && replySeq == 0 && len(targets) > 0 && g.LoopGuard.Paused {
			return errors.New("group is paused by Loop Guard; wait for operator to /continue or /stop before starting a new admin dispatch")
		}
		// Keep warning generation restricted to tool/CLI callers; marked-envelope
		// replies do not consume SettleResult.Warning or handoff_to flags.
		isExplicitCapture := in.CaptureSource == "" || in.CaptureSource == CaptureCLIReply || in.CaptureSource == CaptureNativeTool
		if !parentBlocked && isExplicitCapture && len(targets) == 0 && !in.HandoffExplicit && (len(parsed.Targets) > 0 || parsed.Broadcast) {
			switch {
			case !g.Policy.AllowAgentMentions || g.Policy.DispatchMode == DispatchModeIndependent:
				warning = "mentions were not dispatched because handoffs are disabled in this round"
			case !hasDispatch && !member.Admin:
				warning = fmt.Sprintf("mentions were not dispatched: standalone posts require group admin (use active dispatch with handoff_to, or ask operator for /admin @%s)", member.Alias)
			case parsed.Broadcast && !g.Policy.AllowAgentBroadcast && !member.Admin:
				warning = fmt.Sprintf("@all was not dispatched: agent broadcasts are disabled (pass explicit peer aliases in handoff_to, or ask operator to run /admin @%s or enable agentBroadcast)", member.Alias)
			case !g.Policy.AutoAgentMentions && !member.Admin:
				warning = "mentions in body were not dispatched because autoAgentMentions is off; pass handoff_to: [aliases] to wake peers"
			}
		}
		intent := ""
		if len(targets) > 0 {
			intent = "handoff"
			parsed.MentionAliases = nil
			for _, target := range targets {
				parsed.MentionAliases = append(parsed.MentionAliases, target.Alias)
			}
		}
		msgHopDepth := disp.HopDepth
		hopLimit := g.Policy.MaxAgentHops
		if hasDispatch {
			if err := tx.QueryRow("SELECT hop_limit FROM group_dispatch_state WHERE dispatch_id=?", disp.ID).Scan(&hopLimit); err != nil {
				return err
			}
		} else if replySeq != 0 {
			var parentRoundSeq int64
			if err := tx.QueryRow("SELECT round_seq FROM group_messages WHERE group_id=? AND group_seq=?", g.ID, replySeq).Scan(&parentRoundSeq); err != nil {
				return err
			}
			msgHopDepth, hopLimit = memberRoundHopTx(tx, g.ID, parentRoundSeq, member.ID, member.PaneUID, 0, hopLimit)
		} else if member.Admin && len(targets) > 0 && g.LoopGuard.ConsecutiveHops > msgHopDepth {
			msgHopDepth = g.LoopGuard.ConsecutiveHops
		}
		savedMsg, err = e.store.appendMessageTx(tx, Message{
			Intent:        intent,
			GroupID:       g.ID,
			SenderType:    SenderAgent,
			SenderAlias:   member.Alias,
			SenderAgentID: member.AgentID,
			SenderPaneUID: member.PaneUID,
			ReplyToSeq:    replySeq,
			ReplyToCode:   replyCode,
			Mentions:      parsed.MentionAliases,
			Attachments:   parsed.FileRefs,
			Body:          body,
			CaptureSource: capture,
			HopDepth:      msgHopDepth,
			CreatedAt:     now,
		})
		if err != nil {
			return err
		}

		if hasDispatch {
			if _, err := tx.Exec(`UPDATE group_dispatches SET reply_msg_seq = ? WHERE id = ?`, savedMsg.GroupSeq, disp.ID); err != nil {
				return err
			}
			// Native delivery is asynchronous. Commit the cursor with the reply
			// (including explicit GroupPost), never on queueing or runner failure.
			if capture == CaptureNativeTurn || capture == CaptureNativeTool {
				if _, err := tx.Exec(advanceMemberCursor, disp.TriggerMsgSeq, disp.MemberID, disp.PaneUID); err != nil {
					return err
				}
			}
			disp.Status = DispatchReplied
			disp.CaptureSource = capture
			disp.ReplyMsgSeq = savedMsg.GroupSeq
			disp.FinishedAt = now
			settledDispatch = disp
		}

		if len(targets) > 0 {
			nextDispatches, noticeMsg, err = e.routeAgentMentionsTx(tx, &g, savedMsg, targets, msgHopDepth, hopLimit, now)
			if err != nil {
				return err
			}
			if len(nextDispatches) > 0 {
				parentDispID := disp.ID
				if parentDispID == "" {
					_ = tx.QueryRow(
						`SELECT d.id FROM group_dispatches d
					 JOIN group_messages m ON m.code = d.trigger_msg_code AND m.group_id = d.group_id
					 WHERE d.group_id=? AND m.round_seq=? AND d.member_id=? AND d.status IN (?,?,?,?)
					 ORDER BY d.created_at DESC LIMIT 1`,
						g.ID, savedMsg.RoundSeq, member.ID,
						DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
					).Scan(&parentDispID)
				}
				batchID, wave, err = registerDelegationTx(tx, g, member, parentDispID, savedMsg, nextDispatches, in.ReportBack, now)
				if err != nil {
					return err
				}
			}
		}
		if hasDispatch {
			cbLaunches, cbNotices, err = e.evaluateDelegationBatchesTx(tx, &g, disp.ID, "", DispatchReplied, body, now)
			if err != nil {
				return err
			}
		}
		updatedGroup = g

		if err := tx.Commit(); err != nil {
			return err
		}
		e.store.bumpVersion()
		return nil
	}()
	if err != nil {
		return SettleResult{}, err
	}
	if earlySettle != nil {
		if lostRaceCommitted {
			e.emit("group.dispatch", earlySettle.Dispatch.GroupID, earlySettle.Dispatch.MemberAlias, earlySettle.Dispatch.Status, earlySettle.Dispatch.ID)
		}
		return *earlySettle, nil
	}

	e.emit("group.message", updatedGroup.ID, savedMsg.SenderAlias, savedMsg.Code, savedMsg.Body)
	if hasDispatch {
		e.emit("group.dispatch", updatedGroup.ID, settledDispatch.MemberAlias, settledDispatch.Status, settledDispatch.ID)
	}
	for _, n := range cbNotices {
		e.emit("group.message", updatedGroup.ID, n.SenderAlias, n.Code, n.Body)
	}
	if len(cancelledSiblings) > 0 {
		e.emitCancelled(cancelledSiblings)
		if e.rt != nil {
			e.rt.CancelOwnedDispatches(cancelledSiblings, cancelledWasWorking)
		}
	}
	if noticeMsg != nil {
		e.emit("group.loop_paused", updatedGroup.ID, "", updatedGroup.LoopGuard.PauseReason, noticeMsg.Body)
	}
	if len(nextDispatches) > 0 && e.rt != nil {
		e.rt.EnqueueDispatches(updatedGroup, savedMsg, nextDispatches)
	}
	for _, l := range cbLaunches {
		if e.rt != nil {
			e.rt.EnqueueDispatches(l.group, l.trigger, []Dispatch{l.dispatch})
		}
	}
	pauseReason := ""
	if noticeMsg != nil {
		pauseReason = updatedGroup.LoopGuard.PauseReason
	}
	return SettleResult{
		Message:       savedMsg,
		Dispatch:      settledDispatch,
		Settled:       true,
		Dispatches:    nextDispatches,
		LoopPaused:    noticeMsg != nil,
		PauseReason:   pauseReason,
		NoticeMessage: noticeMsg,
		Warning:       warning,
		BatchID:       batchID,
		Wave:          wave,
	}, nil
}

// cancelSiblingDispatchesTx cancels all other active dispatches sharing triggerCode.
// Rows are read completely before issuing UPDATEs to stay safe on single-conn SQLite.
func cancelSiblingDispatchesTx(tx *sql.Tx, groupID, triggerCode, excludeDispID, reason string, now time.Time) ([]Dispatch, map[string]bool, error) {
	rows, err := tx.Query(
		`SELECT `+dispatchSelectCols+` FROM group_dispatches
		 WHERE group_id = ? AND trigger_msg_code = ? AND id != ? AND status IN (?, ?, ?, ?)`,
		groupID, triggerCode, excludeDispID,
		DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
	)
	if err != nil {
		return nil, nil, err
	}
	var cancelled []Dispatch
	for rows.Next() {
		d, serr := scanDispatch(rows)
		if serr != nil {
			_ = rows.Close()
			return nil, nil, serr
		}
		cancelled = append(cancelled, d)
	}
	if err := rows.Close(); err != nil {
		return nil, nil, err
	}
	if err := rows.Err(); err != nil {
		return nil, nil, err
	}
	var wasWorking map[string]bool
	nowMs := now.UnixMilli()
	for i := range cancelled {
		d := &cancelled[i]
		if d.Status == DispatchWorking || d.Status == DispatchPermission {
			if wasWorking == nil {
				wasWorking = map[string]bool{}
			}
			wasWorking[d.ID] = true
		}
		d.Status = DispatchCancelled
		d.ErrorText = reason
		d.FinishedAt = now
		if _, err := tx.Exec(
			`UPDATE group_dispatches SET status = ?, error_text = ?, finished_at = ? WHERE id = ?`,
			d.Status, d.ErrorText, nowMs, d.ID,
		); err != nil {
			return nil, nil, err
		}
	}
	return cancelled, wasWorking, nil
}

func cleanPassReason(raw string) string {
	s := strings.TrimSpace(strings.ToValidUTF8(raw, ""))
	s = strings.ReplaceAll(s, "\r\n", " ")
	s = strings.ReplaceAll(s, "\n", " ")
	const maxBytes = 240
	if len(s) > maxBytes {
		end := maxBytes - 3
		for end > 0 && !utf8.RuneStart(s[end]) {
			end--
		}
		s = strings.TrimSpace(s[:end]) + "..."
	}
	return s
}
