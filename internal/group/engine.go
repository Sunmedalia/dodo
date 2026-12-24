package group

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
	"unicode/utf8"
)

// Runtime decouples the pure-Go group engine from WorkspaceManager PTY/Agent IO.
type Runtime interface {
	EnqueueDispatches(g Group, trigger Message, dispatches []Dispatch)
	CancelOwnedDispatches(dispatches []Dispatch, wasWorking map[string]bool)
	OnGroupEvent(evType, groupID, alias, detail, text string)
}

// Engine coordinates group messages, @mention routing, Loop Guard, and atomic
// dispatch settlement.
type Engine struct {
	store *Store
	rt    Runtime
}

// NewEngine creates an Engine backed by store and optional Runtime callbacks.
func NewEngine(store *Store, rt Runtime) *Engine {
	return &Engine{store: store, rt: rt}
}

// Store returns the underlying SQLite store.
func (e *Engine) Store() *Store { return e.store }

func (e *Engine) emit(evType, groupID, alias, detail, text string) {
	if e != nil && e.rt != nil {
		e.rt.OnGroupEvent(evType, groupID, alias, detail, text)
	}
}

func validateBody(raw string) (string, error) {
	if !utf8.ValidString(raw) {
		return "", errors.New("message body must be valid UTF-8")
	}
	body := strings.TrimSpace(raw)
	if body == "" {
		return "", errors.New("message body cannot be empty")
	}
	if len(body) > MaxMessageBytes {
		return "", fmt.Errorf("message body exceeds %d bytes", MaxMessageBytes)
	}
	return body, nil
}

// PostMessage appends a message, parses @mentions/@files, applies Loop Guard,
// and dispatches any triggered members.
func (e *Engine) PostMessage(in PostInput) (PostResult, error) {
	body, err := validateBody(in.Body)
	if err != nil {
		return PostResult{}, err
	}
	senderType := strings.ToLower(strings.TrimSpace(in.SenderType))
	switch senderType {
	case SenderHuman, SenderAgent, SenderSystem:
	default:
		senderType = SenderHuman
	}
	senderAlias := strings.TrimSpace(in.SenderAlias)
	if senderAlias == "" {
		switch senderType {
		case SenderHuman:
			senderAlias = "human"
		case SenderSystem:
			senderAlias = "system"
		default:
			senderAlias = "agent"
		}
	}
	capture := strings.TrimSpace(in.CaptureSource)
	if capture == "" {
		switch senderType {
		case SenderHuman:
			capture = CaptureHuman
		case SenderSystem:
			capture = CaptureSystem
		default:
			capture = CaptureCLIReply
		}
	}

	var result PostResult
	var triggerMsg Message
	var updatedGroup Group
	var createdDispatches []Dispatch
	var noticeMsg *Message
	var parsed ParseResult
	var postBatchID string
	var postWave int

	err = func() error {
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
		members, err := e.store.listMembersLocked(tx, g.ID)
		if err != nil {
			return err
		}
		replySeq, replyCode, err := e.store.resolveMsgRefLocked(tx, g.ID, in.ReplyToRef)
		if err != nil {
			return err
		}

		if replySeq != 0 {
			if err = applyRoundPolicy(tx, &g, replySeq); err != nil {
				return err
			}
		}
		parseSender := senderAlias
		if senderType == SenderHuman {
			parseSender = SenderHuman
		}
		parsed = ParseMentions(body, members, parseSender)
		targets := parsed.Targets
		if in.Discuss {
			// Only a new operator question can select this one-pass mode.
			if g.Policy.DispatchMode == DispatchModeIndependent {
				return errors.New("discussions require a parallel or sequential group")
			}
			if in.Any || senderType != SenderHuman || replySeq != 0 || in.Intent != "" || in.ForceIndependent || len(in.Targets) > 0 || len(in.HandoffTo) > 0 || in.Target != "" || len(targets) < 2 || len(parsed.UnknownMentions) > 0 {
				return errors.New("start a new discussion with at least two known @members or @all")
			}
			in.Intent = "discuss"
		}
		if in.Any {
			if senderType != SenderHuman {
				return errors.New("/any is only available to the operator")
			}
			if g.Policy.DispatchMode == DispatchModeIndependent {
				return errors.New("/any requires a parallel or sequential group")
			}
			if replySeq != 0 {
				var parentIntent string
				if err := tx.QueryRow("SELECT intent FROM group_messages WHERE code=?", replyCode).Scan(&parentIntent); err != nil {
					return err
				}
				if parentIntent == "summary" || parentIntent == IntentCritique {
					return fmt.Errorf("/any cannot reply to a %s message", parentIntent)
				}
			}
			if in.Discuss || in.ForceIndependent || in.Intent != "" || len(in.Targets) > 0 || len(in.HandoffTo) > 0 || in.Target != "" || len(targets) < 2 || len(parsed.UnknownMentions) > 0 {
				return errors.New("use /any with at least two known @members or @all")
			}
			in.Intent = IntentAny
		}
		if len(targets) == 0 && senderType == SenderHuman && (!g.Policy.RequireMention || in.BypassRequireMention) {
			targets = append(targets, members...)
		}

		if in.Intent == "decision" {
			targets = nil
		}
		if in.Target != "" {
			targets = nil
			for _, m := range members {
				if m.Alias == NormalizeAlias(in.Target) {
					targets = []Member{m}
					break
				}
			}
			if len(targets) == 0 {
				return ErrMemberNotFound
			}
			parsed.MentionAliases = []string{targets[0].Alias}
		} else if len(in.Targets) > 0 {
			targets = nil
			seen := make(map[string]bool, len(in.Targets))
			var aliases []string
			for _, raw := range in.Targets {
				norm := NormalizeAlias(raw)
				if norm == "" || seen[norm] {
					continue
				}
				var found *Member
				for i := range members {
					if NormalizeAlias(members[i].Alias) == norm {
						found = &members[i]
						break
					}
				}
				if found == nil {
					return fmt.Errorf("%w: @%s", ErrMemberNotFound, norm)
				}
				seen[norm] = true
				targets = append(targets, *found)
				aliases = append(aliases, found.Alias)
			}
			if len(targets) == 0 {
				return ErrMemberNotFound
			}
			parsed.MentionAliases = aliases
		} else if senderType == SenderHuman && in.Intent != "decision" && len(in.HandoffTo) > 0 {
			resolved, herr := resolveExplicitHandoffTargets(in.HandoffTo, members, Member{Alias: SenderHuman}, true)
			if herr != nil {
				return herr
			}
			if len(resolved) == 0 {
				return ErrMemberNotFound
			}
			targets = resolved
			aliases := make([]string, 0, len(resolved))
			for _, m := range resolved {
				aliases = append(aliases, m.Alias)
			}
			parsed.MentionAliases = aliases
		}
		var adminTargets []Member
		var adminMember *Member
		var parentDispIDForPost string
		var roundIsCoord bool
		msgIntent := in.Intent
		msgHopDepth := in.HopDepth
		adminHopLimit := g.Policy.MaxAgentHops
		if senderType == SenderAgent && in.Intent != "decision" {
			if strings.TrimSpace(in.SenderPaneUID) != "" {
				for i := range members {
					if members[i].PaneUID == in.SenderPaneUID {
						adminMember = &members[i]
						break
					}
				}
			} else {
				normSender := NormalizeAlias(senderAlias)
				for i := range members {
					if NormalizeAlias(members[i].Alias) == normSender {
						adminMember = &members[i]
						break
					}
				}
			}
			if adminMember != nil && replySeq != 0 {
				var pRoundSeq int64
				if err := tx.QueryRow("SELECT round_seq FROM group_messages WHERE group_id=? AND group_seq=?", g.ID, replySeq).Scan(&pRoundSeq); err == nil {
					_, roundIsCoord, _ = isRoundCoordinatorTx(tx, g.ID, pRoundSeq, adminMember.ID)
				}
			}
			if adminMember == nil || (!adminMember.Admin && !roundIsCoord) {
				if len(in.HandoffTo) > 0 {
					return errors.New("only group admins may dispatch via group send (use group reply --handoff for an active dispatch, or ask operator for /admin)")
				}
			} else {
				if !g.Policy.AllowAgentMentions || g.Policy.DispatchMode == DispatchModeIndependent {
					if len(in.HandoffTo) > 0 {
						return errors.New("handoffs disabled for this group")
					}
				} else {
					parentBlocked := false
					if replyCode != "" {
						var parentIntent string
						if err := tx.QueryRow("SELECT intent FROM group_messages WHERE code=?", replyCode).Scan(&parentIntent); err != nil {
							return err
						}
						if parentIntent == "summary" || parentIntent == IntentCritique {
							if len(in.HandoffTo) > 0 {
								return fmt.Errorf("%s cannot delegate", parentIntent)
							}
							parentBlocked = true
						}
					}
					if !parentBlocked {
						if nonDel, ndErr := activeNonDelegatingIntentTx(tx, g.ID, adminMember.ID, adminMember.PaneUID); ndErr != nil {
							return ndErr
						} else if nonDel != "" {
							if len(in.HandoffTo) > 0 {
								return fmt.Errorf("%s cannot delegate", nonDel)
							}
							parentBlocked = true
						}
					}
					if !parentBlocked {
						if len(in.HandoffTo) > 0 {
							var herr error
							adminTargets, herr = resolveExplicitHandoffTargets(in.HandoffTo, members, *adminMember, true)
							if herr != nil {
								return herr
							}
						} else if !in.HandoffExplicit {
							adminTargets = parsed.Targets
						}
					}
				}
				if len(adminTargets) > 0 && replySeq == 0 && g.LoopGuard.Paused {
					return errors.New("group is paused by Loop Guard; wait for operator to /continue or /stop before starting a new admin dispatch")
				}
				if replySeq != 0 {
					var parentRoundSeq int64
					if err := tx.QueryRow("SELECT round_seq FROM group_messages WHERE group_id=? AND group_seq=?", g.ID, replySeq).Scan(&parentRoundSeq); err != nil {
						return err
					}
					msgHopDepth, adminHopLimit = memberRoundHopTx(tx, g.ID, parentRoundSeq, adminMember.ID, adminMember.PaneUID, msgHopDepth, adminHopLimit)
				} else if len(adminTargets) > 0 && g.LoopGuard.ConsecutiveHops > msgHopDepth {
					msgHopDepth = g.LoopGuard.ConsecutiveHops
				}
				if len(adminTargets) > 0 {
					msgIntent = "handoff"
					parsed.MentionAliases = nil
					for _, target := range adminTargets {
						parsed.MentionAliases = append(parsed.MentionAliases, target.Alias)
					}
				}
			}
		}
		msg, err := e.store.appendMessageTx(tx, Message{
			Intent:        msgIntent,
			GroupID:       g.ID,
			SenderType:    senderType,
			SenderAlias:   senderAlias,
			SenderAgentID: in.SenderAgentID,
			SenderPaneUID: in.SenderPaneUID,
			ReplyToSeq:    replySeq,
			ReplyToCode:   replyCode,
			Mentions:      parsed.MentionAliases,
			Attachments:   parsed.FileRefs,
			Body:          body,
			CaptureSource: capture,
			HopDepth:      msgHopDepth,
		})
		if err != nil {
			return err
		}
		if (in.ForceIndependent || in.Discuss) && msg.RoundSeq == msg.GroupSeq {
			g.Policy.DispatchMode = DispatchModeIndependent
			if in.Discuss {
				g.Policy.DispatchMode = DispatchModeSequential
			}
			g.Policy.AllowAgentMentions = false
			g.Policy.AllowAgentBroadcast = false
			g.Policy.AutoAgentMentions = false
			if _, err := tx.Exec(`UPDATE group_round_policy SET policy_json=? WHERE root_code=?`, marshalJSONOr(g.Policy, "{}"), msg.Code); err != nil {
				return err
			}
		}
		triggerMsg = msg

		// Route targets according to sender type and Loop Guard.
		now := time.Now()
		if senderType == SenderHuman && in.Intent != "decision" {
			if in.retryID != "" {
				if err := checkRetry(tx, msg, targets[0], in.retryID); err != nil {
					return err
				}
			}
			// Test and reserve the summary/critique in the same transaction. Another caller
			// may have added a dispatch since the operator selected the round.
			if in.Intent == "summary" || in.Intent == IntentCritique {
				var busy bool
				err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM group_dispatches WHERE "+roundFilter+" AND status IN (?, ?, ?, ?))",
					g.ID, g.ID, msg.RoundSeq, DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission).Scan(&busy)
				if err != nil || busy {
					if err != nil {
						return err
					}
					if in.Intent == IntentCritique {
						return errors.New("wait for pending replies or stop the round before requesting critique")
					}
					return errors.New("wait for pending replies or stop the round before summarizing")
				}
				if in.Intent == IntentCritique {
					n, cerr := countInitialReviewersTx(tx, g.ID, msg.RoundSeq, msg.GroupSeq)
					if cerr != nil {
						return cerr
					}
					if n < MinCritiqueResponses {
						return fmt.Errorf("critique requires at least %d initial replies from distinct reviewers (got %d)", MinCritiqueResponses, n)
					}
				}
			}
			if err := checkBudget(tx, g, msg.RoundSeq, len(targets)); err != nil {
				return err
			}
			if len(targets) > 0 && !g.LoopGuard.Paused && g.LoopGuard.ConsecutiveHops != 0 {
				g.LoopGuard.ConsecutiveHops = 0
				if _, err := tx.Exec(`UPDATE groups SET consecutive_hops = 0 WHERE id = ?`, g.ID); err != nil {
					return err
				}
			}
			for _, tgt := range targets {
				d, err := e.store.insertDispatchTx(tx, Dispatch{
					GroupID:        g.ID,
					TriggerMsgSeq:  msg.GroupSeq,
					TriggerMsgCode: msg.Code,
					MemberID:       tgt.ID,
					MemberAlias:    tgt.Alias,
					PaneUID:        tgt.PaneUID,
					Status:         DispatchQueued,
					HopDepth:       0,
					CreatedAt:      now,
				}, g.Policy.MaxAgentHops)
				if err != nil {
					return err
				}
				createdDispatches = append(createdDispatches, d)
			}
		} else if len(adminTargets) > 0 && adminMember != nil {
			createdDispatches, noticeMsg, err = e.routeAgentMentionsTx(tx, &g, msg, adminTargets, msgHopDepth, adminHopLimit, now)
			if err != nil {
				return err
			}
			if len(createdDispatches) > 0 {
				// Check if coordinator currently holds an active dispatch in this round for coalescing.
				_ = tx.QueryRow(
					`SELECT d.id FROM group_dispatches d
				 JOIN group_messages m ON m.code = d.trigger_msg_code AND m.group_id = d.group_id
				 WHERE d.group_id=? AND m.round_seq=? AND d.member_id=? AND d.status IN (?,?,?,?)
				 ORDER BY d.created_at DESC LIMIT 1`,
					g.ID, msg.RoundSeq, adminMember.ID,
					DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
				).Scan(&parentDispIDForPost)
				postBatchID, postWave, err = registerDelegationTx(tx, g, *adminMember, parentDispIDForPost, msg, createdDispatches, in.ReportBack, now)
				if err != nil {
					return err
				}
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
		return PostResult{}, err
	}

	result = PostResult{
		Group:           updatedGroup,
		Message:         triggerMsg,
		Dispatches:      createdDispatches,
		LoopPaused:      noticeMsg != nil,
		NoticeMessage:   noticeMsg,
		UnknownMentions: parsed.UnknownMentions,
		BatchID:         postBatchID,
		Wave:            postWave,
	}

	e.emit("group.message", updatedGroup.ID, triggerMsg.SenderAlias, triggerMsg.Code, triggerMsg.Body)
	if noticeMsg != nil {
		e.emit("group.loop_paused", updatedGroup.ID, "", updatedGroup.LoopGuard.PauseReason, noticeMsg.Body)
	}
	if len(createdDispatches) > 0 && e.rt != nil {
		e.rt.EnqueueDispatches(updatedGroup, triggerMsg, createdDispatches)
	}
	return result, nil
}

func (e *Engine) routeAgentMentionsTx(tx *sql.Tx, g *Group, msg Message, targets []Member, currentHop, hopLimit int, now time.Time) ([]Dispatch, *Message, error) {
	nextHop := currentHop + 1
	budgetErr := checkBudget(tx, *g, msg.RoundSeq, len(targets))
	if budgetErr != nil && !errors.Is(budgetErr, ErrRoundFull) && !errors.Is(budgetErr, ErrRoundExpired) {
		return nil, nil, budgetErr
	}
	paused := g.LoopGuard.forRound(msg.RoundSeq)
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
		pending := g.LoopGuard.forRound(root).Pending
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
