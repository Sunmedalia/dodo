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

	e.store.mu.Lock()
	tx, err := e.store.db.Begin()
	if err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	g, err := e.store.getGroupLocked(tx, in.GroupRef)
	if err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	members, err := e.store.listMembersLocked(tx, g.ID)
	if err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	replySeq, replyCode, err := e.store.resolveMsgRefLocked(tx, g.ID, in.ReplyToRef)
	if err != nil && !errors.Is(err, ErrMessageNotFound) {
		e.store.mu.Unlock()
		return PostResult{}, err
	}

	parsed := ParseMentions(body, members, senderAlias)
	targets := parsed.Targets
	if len(targets) == 0 && senderType == SenderHuman && (!g.Policy.RequireMention || in.BypassRequireMention) {
		for _, m := range members {
			if NormalizeAlias(m.Alias) != NormalizeAlias(senderAlias) {
				targets = append(targets, m)
			}
		}
	}

	msg, err := e.store.appendMessageTx(tx, Message{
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
		HopDepth:      in.HopDepth,
	})
	if err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	triggerMsg = msg

	// Route targets according to sender type and Loop Guard.
	now := time.Now()
	if senderType == SenderHuman {
		g.LoopGuard.ConsecutiveHops = 0
		g.LoopGuard.Paused = false
		g.LoopGuard.PauseReason = ""
		g.LoopGuard.Pending = nil
		if _, err := tx.Exec(
			`UPDATE groups SET consecutive_hops = 0, loop_paused = 0, loop_pause_reason = '', pending_json = '[]', updated_at = ? WHERE id = ?`,
			now.UnixMilli(), g.ID,
		); err != nil {
			e.store.mu.Unlock()
			return PostResult{}, err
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
			})
			if err != nil {
				e.store.mu.Unlock()
				return PostResult{}, err
			}
			createdDispatches = append(createdDispatches, d)
		}
	} else if senderType == SenderAgent && len(targets) > 0 && g.Policy.AllowAgentMentions {
		createdDispatches, noticeMsg, err = e.routeAgentMentionsTx(tx, &g, msg, targets, in.HopDepth, now)
		if err != nil {
			e.store.mu.Unlock()
			return PostResult{}, err
		}
	}
	updatedGroup = g

	if err := tx.Commit(); err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	e.store.mu.Unlock()

	result = PostResult{
		Group:           updatedGroup,
		Message:         triggerMsg,
		Dispatches:      createdDispatches,
		LoopPaused:      noticeMsg != nil,
		NoticeMessage:   noticeMsg,
		UnknownMentions: parsed.UnknownMentions,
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

func (e *Engine) routeAgentMentionsTx(tx *sql.Tx, g *Group, msg Message, targets []Member, currentHop int, now time.Time) ([]Dispatch, *Message, error) {
	nextHop := currentHop + 1
	if g.Policy.MaxAgentHops >= 0 && nextHop > g.Policy.MaxAgentHops {
		aliases := make([]string, 0, len(targets))
		for _, t := range targets {
			aliases = append(aliases, t.Alias)
		}
		g.LoopGuard.ConsecutiveHops = currentHop
		g.LoopGuard.Paused = true
		g.LoopGuard.PauseReason = fmt.Sprintf("reached %d consecutive agent-to-agent hops", g.Policy.MaxAgentHops)
		g.LoopGuard.Pending = append(g.LoopGuard.Pending, PendingTrigger{
			TriggerMsgSeq:  msg.GroupSeq,
			TriggerMsgCode: msg.Code,
			SenderAlias:    msg.SenderAlias,
			TargetAliases:  aliases,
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
			GroupID:       g.ID,
			SenderType:    SenderSystem,
			SenderAlias:   "system",
			Body:          fmt.Sprintf("Loop Guard paused after %d consecutive agent-to-agent hops. Pending: %s. Use /continue to resume.", g.Policy.MaxAgentHops, strings.Join(tagged, ", ")),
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
		})
		if err != nil {
			return nil, nil, err
		}
		dispatches = append(dispatches, d)
	}
	return dispatches, nil, nil
}

// ContinueLoop resets the Loop Guard pause state and dispatches any pending @mentions.
func (e *Engine) ContinueLoop(groupRef string, extraHops int) (PostResult, error) {
	if extraHops <= 0 {
		extraHops = DefaultMaxHops
	}
	type batch struct {
		trigger    Message
		dispatches []Dispatch
	}
	var batches []batch
	var updatedGroup Group
	var noticeMsg Message

	e.store.mu.Lock()
	tx, err := e.store.db.Begin()
	if err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	defer func() { _ = tx.Rollback() }()

	g, err := e.store.getGroupLocked(tx, groupRef)
	if err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	members, err := e.store.listMembersLocked(tx, g.ID)
	if err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	byAlias := make(map[string]Member, len(members))
	for _, m := range members {
		byAlias[NormalizeAlias(m.Alias)] = m
	}

	pending := g.LoopGuard.Pending
	g.LoopGuard.ConsecutiveHops = 0
	g.LoopGuard.Paused = false
	g.LoopGuard.PauseReason = ""
	g.LoopGuard.Pending = nil
	now := time.Now()
	if _, err := tx.Exec(
		`UPDATE groups SET consecutive_hops = 0, loop_paused = 0, loop_pause_reason = '', pending_json = '[]', updated_at = ? WHERE id = ?`,
		now.UnixMilli(), g.ID,
	); err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}

	var allDispatches []Dispatch
	for _, p := range pending {
		trig, err := scanMessage(tx.QueryRow(`SELECT `+msgSelectCols+` FROM group_messages WHERE group_id = ? AND group_seq = ?`, g.ID, p.TriggerMsgSeq))
		if err != nil {
			continue
		}
		var ds []Dispatch
		for _, alias := range p.TargetAliases {
			m, ok := byAlias[NormalizeAlias(alias)]
			if !ok {
				continue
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
			})
			if err != nil {
				e.store.mu.Unlock()
				return PostResult{}, err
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
		CaptureSource: CaptureSystem,
		CreatedAt:     now,
	})
	if err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	updatedGroup = g

	if err := tx.Commit(); err != nil {
		e.store.mu.Unlock()
		return PostResult{}, err
	}
	e.store.mu.Unlock()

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

// SettleReply atomically settles an active dispatch (if present) and posts the
// agent's reply exactly once. If the specified dispatch was already settled,
// it returns (Message{}, false, nil) so lower-tier capture never double-posts.
func (e *Engine) SettleReply(in SettleInput) (Message, Dispatch, bool, error) {
	body, err := validateBody(in.Body)
	if err != nil {
		return Message{}, Dispatch{}, false, err
	}
	capture := strings.TrimSpace(in.CaptureSource)
	if capture == "" {
		capture = CaptureCLIReply
	}

	var savedMsg Message
	var settledDispatch Dispatch
	var nextDispatches []Dispatch
	var noticeMsg *Message
	var updatedGroup Group
	var hasDispatch bool

	e.store.mu.Lock()
	tx, err := e.store.db.Begin()
	if err != nil {
		e.store.mu.Unlock()
		return Message{}, Dispatch{}, false, err
	}
	defer func() { _ = tx.Rollback() }()

	// Locate target dispatch (explicit ID or oldest active for member/pane).
	var disp Dispatch
	if id := strings.TrimSpace(in.DispatchID); id != "" {
		d, err := scanDispatch(tx.QueryRow(`SELECT `+dispatchSelectCols+` FROM group_dispatches WHERE id = ?`, id))
		if errors.Is(err, sql.ErrNoRows) {
			e.store.mu.Unlock()
			return Message{}, Dispatch{}, false, ErrDispatchNotFound
		}
		if err != nil {
			e.store.mu.Unlock()
			return Message{}, Dispatch{}, false, err
		}
		if IsTerminalDispatchStatus(d.Status) {
			// Already settled by a higher-priority tier (e.g. CLI reply before Hook Stop).
			e.store.mu.Unlock()
			return Message{}, d, false, nil
		}
		disp = d
		hasDispatch = true
	} else {
		var row *sql.Row
		if in.MemberID != "" && in.GroupRef != "" {
			g, gerr := e.store.getGroupLocked(tx, in.GroupRef)
			if gerr != nil {
				e.store.mu.Unlock()
				return Message{}, Dispatch{}, false, gerr
			}
			row = tx.QueryRow(
				`SELECT `+dispatchSelectCols+` FROM group_dispatches
				 WHERE group_id = ? AND member_id = ? AND status IN (?, ?, ?, ?)
				 ORDER BY CASE status WHEN 'working' THEN 0 WHEN 'permission' THEN 1 WHEN 'delivering' THEN 2 ELSE 3 END, created_at ASC
				 LIMIT 1`,
				g.ID, in.MemberID, DispatchWorking, DispatchPermission, DispatchDelivering, DispatchQueued,
			)
		} else if in.PaneUID != "" {
			row = tx.QueryRow(
				`SELECT `+dispatchSelectCols+` FROM group_dispatches
				 WHERE pane_uid = ? AND status IN (?, ?, ?, ?)
				 ORDER BY CASE status WHEN 'working' THEN 0 WHEN 'permission' THEN 1 WHEN 'delivering' THEN 2 ELSE 3 END, created_at ASC
				 LIMIT 1`,
				in.PaneUID, DispatchWorking, DispatchPermission, DispatchDelivering, DispatchQueued,
			)
		}
		if row != nil {
			d, err := scanDispatch(row)
			if err == nil {
				disp = d
				hasDispatch = true
			} else if !errors.Is(err, sql.ErrNoRows) {
				e.store.mu.Unlock()
				return Message{}, Dispatch{}, false, err
			}
		}
	}

	groupRef := in.GroupRef
	if hasDispatch {
		groupRef = disp.GroupID
	}
	g, err := e.store.getGroupLocked(tx, groupRef)
	if err != nil {
		e.store.mu.Unlock()
		return Message{}, Dispatch{}, false, err
	}
	members, err := e.store.listMembersLocked(tx, g.ID)
	if err != nil {
		e.store.mu.Unlock()
		return Message{}, Dispatch{}, false, err
	}

	var member Member
	foundMember := false
	for _, m := range members {
		if (hasDispatch && m.ID == disp.MemberID) ||
			(in.MemberID != "" && m.ID == in.MemberID) ||
			(in.MemberAlias != "" && NormalizeAlias(m.Alias) == NormalizeAlias(in.MemberAlias)) ||
			(in.PaneUID != "" && m.PaneUID == in.PaneUID) {
			member = m
			foundMember = true
			break
		}
	}
	if !foundMember {
		e.store.mu.Unlock()
		return Message{}, Dispatch{}, false, ErrMemberNotFound
	}

	var replySeq int64
	var replyCode string
	if strings.TrimSpace(in.ReplyToRef) != "" {
		replySeq, replyCode, _ = e.store.resolveMsgRefLocked(tx, g.ID, in.ReplyToRef)
	} else if hasDispatch {
		replySeq, replyCode = disp.TriggerMsgSeq, disp.TriggerMsgCode
	}

	now := time.Now()
	if hasDispatch {
		// Conditional atomic transition prevents race double-posting across capture tiers.
		res, err := tx.Exec(
			`UPDATE group_dispatches
			 SET status = ?, capture_source = ?, finished_at = ?
			 WHERE id = ? AND status IN (?, ?, ?, ?)`,
			DispatchReplied, capture, now.UnixMilli(), disp.ID,
			DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission,
		)
		if err != nil {
			e.store.mu.Unlock()
			return Message{}, Dispatch{}, false, err
		}
		if n, _ := res.RowsAffected(); n == 0 {
			e.store.mu.Unlock()
			return Message{}, disp, false, nil
		}
	}

	parsed := ParseMentions(body, members, member.Alias)
	savedMsg, err = e.store.appendMessageTx(tx, Message{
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
		HopDepth:      disp.HopDepth,
		CreatedAt:     now,
	})
	if err != nil {
		e.store.mu.Unlock()
		return Message{}, Dispatch{}, false, err
	}

	if hasDispatch {
		if _, err := tx.Exec(`UPDATE group_dispatches SET reply_msg_seq = ? WHERE id = ?`, savedMsg.GroupSeq, disp.ID); err != nil {
			e.store.mu.Unlock()
			return Message{}, Dispatch{}, false, err
		}
		disp.Status = DispatchReplied
		disp.CaptureSource = capture
		disp.ReplyMsgSeq = savedMsg.GroupSeq
		disp.FinishedAt = now
		settledDispatch = disp
	}

	_, _ = tx.Exec(`UPDATE group_members SET last_seen_seq = MAX(last_seen_seq, ?) WHERE id = ?`, savedMsg.GroupSeq, member.ID)

	if len(parsed.Targets) > 0 && g.Policy.AllowAgentMentions {
		nextDispatches, noticeMsg, err = e.routeAgentMentionsTx(tx, &g, savedMsg, parsed.Targets, disp.HopDepth, now)
		if err != nil {
			e.store.mu.Unlock()
			return Message{}, Dispatch{}, false, err
		}
	}
	updatedGroup = g

	if err := tx.Commit(); err != nil {
		e.store.mu.Unlock()
		return Message{}, Dispatch{}, false, err
	}
	e.store.mu.Unlock()

	e.emit("group.message", updatedGroup.ID, savedMsg.SenderAlias, savedMsg.Code, savedMsg.Body)
	if hasDispatch {
		e.emit("group.dispatch", updatedGroup.ID, settledDispatch.MemberAlias, settledDispatch.Status, settledDispatch.ID)
	}
	if noticeMsg != nil {
		e.emit("group.loop_paused", updatedGroup.ID, "", updatedGroup.LoopGuard.PauseReason, noticeMsg.Body)
	}
	if len(nextDispatches) > 0 && e.rt != nil {
		e.rt.EnqueueDispatches(updatedGroup, savedMsg, nextDispatches)
	}
	return savedMsg, settledDispatch, true, nil
}

// MarkDispatchStatus transitions an active dispatch and emits group.dispatch.
func (e *Engine) MarkDispatchStatus(dispatchID, status, errText string) (Dispatch, bool, error) {
	d, changed, err := e.store.UpdateDispatchStatus(dispatchID, status, errText)
	if err != nil || !changed {
		return d, changed, err
	}
	e.emit("group.dispatch", d.GroupID, d.MemberAlias, d.Status, d.ErrorText)
	return d, true, nil
}

// CancelDispatches cancels all active dispatches in a group (optionally filtered by alias).
func (e *Engine) CancelDispatches(groupRef, alias string) ([]Dispatch, error) {
	active, err := e.store.ActiveDispatches(groupRef)
	if err != nil {
		return nil, err
	}
	want := NormalizeAlias(alias)
	var cancelled []Dispatch
	for _, d := range active {
		if want != "" && NormalizeAlias(d.MemberAlias) != want {
			continue
		}
		updated, changed, err := e.store.UpdateDispatchStatus(d.ID, DispatchCancelled, "cancelled by user")
		if err == nil && changed {
			cancelled = append(cancelled, updated)
			e.emit("group.dispatch", updated.GroupID, updated.MemberAlias, updated.Status, updated.ID)
		}
	}
	return cancelled, nil
}

// DecodeGroupEventJSON is a helper unused internally but ensures json import stays clean if needed.
var _ = json.Valid
