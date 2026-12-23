package group

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A round is the transitive reply tree rooted at one message. Group sequence
// numbers are stable within a group and make compact CLI and TUI references.
type Round struct {
	Mode       string         `json:"mode"`
	LoopGuard  LoopGuardState `json:"loopGuard"`
	Root       int64          `json:"root"`
	Goal       *GroupGoal     `json:"goal,omitempty"`
	Messages   []Message      `json:"messages"`
	Dispatches []Dispatch     `json:"dispatches"`
	Budget     int            `json:"budget"`
	Replied    int            `json:"replied"`
	Skipped    int            `json:"skipped,omitempty"`
	Active     int            `json:"active"`
	Failed     int            `json:"failed"`
	Deadline   time.Time      `json:"deadline"`
}

// RoundSummary is a lightweight overview of a round for pickers and listings.
type RoundSummary struct {
	RootSeq       int64     `json:"rootSeq"`
	RootCode      string    `json:"rootCode"`
	Intent        string    `json:"intent,omitempty"`
	SenderType    string    `json:"senderType"`
	SenderAlias   string    `json:"senderAlias"`
	Body          string    `json:"body"`
	CreatedAt     time.Time `json:"createdAt"`
	MessageCount  int       `json:"messageCount"`
	DecisionCount int       `json:"decisionCount"`
	Replied       int       `json:"replied"`
	Active        int       `json:"active"`
	Failed        int       `json:"failed"`
}

// ListRecentRounds returns summaries of the most recent rounds in descending
// root sequence order without loading full conversation histories.
func (s *Store) ListRecentRounds(groupRef string, limit int) ([]RoundSummary, error) {
	if limit <= 0 {
		limit = 30
	}
	if limit > 200 {
		limit = 200
	}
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

	// Pick the latest `limit` rounds via idx_group_round without a full-group CASE GROUP BY scan.
	rootRows, err := tx.Query(`
		SELECT DISTINCT round_seq
		FROM group_messages
		WHERE group_id = ? AND round_seq > 0
		ORDER BY round_seq DESC
		LIMIT ?
	`, g.ID, limit)
	if err != nil {
		return nil, err
	}
	var roundSeqs []int64
	for rootRows.Next() {
		var rseq int64
		if err := rootRows.Scan(&rseq); err != nil {
			_ = rootRows.Close()
			return nil, err
		}
		roundSeqs = append(roundSeqs, rseq)
	}
	if err := rootRows.Err(); err != nil {
		_ = rootRows.Close()
		return nil, err
	}
	_ = rootRows.Close()
	if len(roundSeqs) == 0 {
		return nil, nil
	}

	placeholders := make([]string, len(roundSeqs))
	rArgs := make([]any, 0, len(roundSeqs)+2)
	rArgs = append(rArgs, g.ID)
	for i, rseq := range roundSeqs {
		placeholders[i] = "?"
		rArgs = append(rArgs, rseq)
	}
	inClause := strings.Join(placeholders, ",")

	rows, err := tx.Query(fmt.Sprintf(`
		WITH agg AS (
			SELECT
				round_seq AS rseq,
				MIN(group_seq) AS first_seq,
				COUNT(*) AS msg_count,
				SUM(CASE WHEN sender_type = 'human' AND intent = 'decision' THEN 1 ELSE 0 END) AS dec_count
			FROM group_messages
			WHERE group_id = ? AND round_seq IN (%s)
			GROUP BY round_seq
		)
		SELECT
			agg.rseq,
			root.code,
			root.intent,
			root.sender_type,
			root.sender_alias,
			root.body,
			root.created_at,
			agg.msg_count,
			agg.dec_count
		FROM agg
		JOIN group_messages root ON root.group_id = ? AND root.group_seq = agg.first_seq
		ORDER BY agg.rseq DESC
	`, inClause), append(rArgs, g.ID)...)
	if err != nil {
		return nil, err
	}
	var out []RoundSummary
	idxByRoot := make(map[int64]int)
	for rows.Next() {
		var rs RoundSummary
		var createdMs int64
		if err := rows.Scan(
			&rs.RootSeq,
			&rs.RootCode,
			&rs.Intent,
			&rs.SenderType,
			&rs.SenderAlias,
			&rs.Body,
			&createdMs,
			&rs.MessageCount,
			&rs.DecisionCount,
		); err != nil {
			_ = rows.Close()
			return nil, err
		}
		rs.CreatedAt = time.UnixMilli(createdMs).UTC()
		idxByRoot[rs.RootSeq] = len(out)
		out = append(out, rs)
	}
	if err := rows.Err(); err != nil {
		_ = rows.Close()
		return nil, err
	}
	_ = rows.Close()

	if len(out) == 0 {
		return out, nil
	}

	dQuery := fmt.Sprintf(`
		SELECT
			m.round_seq AS rseq,
			SUM(CASE WHEN d.status = '%s' THEN 1 ELSE 0 END) AS replied_cnt,
			SUM(CASE WHEN d.status IN ('%s','%s','%s','%s') THEN 1 ELSE 0 END) AS active_cnt,
			SUM(CASE WHEN d.status IN ('%s','%s') THEN 1 ELSE 0 END) AS failed_cnt
		FROM group_messages m
		JOIN group_dispatches d ON d.group_id = m.group_id AND d.trigger_msg_code = m.code
		WHERE m.group_id = ? AND m.round_seq IN (%s)
		GROUP BY m.round_seq
	`, DispatchReplied, DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission, DispatchFailed, DispatchTimeout, inClause)
	dRows, err := tx.Query(dQuery, rArgs...)
	if err != nil {
		return nil, err
	}
	for dRows.Next() {
		var rseq int64
		var replied, active, failed int
		if err := dRows.Scan(&rseq, &replied, &active, &failed); err != nil {
			_ = dRows.Close()
			return nil, err
		}
		if idx, ok := idxByRoot[rseq]; ok {
			out[idx].Replied = replied
			out[idx].Active = active
			out[idx].Failed = failed
		}
	}
	if err := dRows.Err(); err != nil {
		_ = dRows.Close()
		return nil, err
	}
	_ = dRows.Close()
	return out, nil
}

const roundFilter = `group_id=? AND trigger_msg_code IN (SELECT code FROM group_messages WHERE group_id=? AND round_seq=?)`

// Freeze the mode and wall-clock deadline at the root. Later policy changes
// can tighten handoff permissions, but cannot grant them retroactively in
// independent or handoff-disabled rounds (e.g. /discuss). In ordinary
// parallel/sequential rounds that began with handoffs enabled, operator changes
// to AllowAgentBroadcast and AutoAgentMentions take effect immediately.
// Operators may still adjust the group concurrency cap and invocation budget.
func applyRoundPolicy(tx *sql.Tx, g *Group, seq int64) error {
	var rootSeq int64
	var raw []byte
	err := tx.QueryRow(`SELECT root.group_seq, p.policy_json FROM group_messages m
	JOIN group_messages root ON root.group_id=m.group_id AND root.group_seq=m.round_seq
	JOIN group_round_policy p ON p.root_code=root.code
	WHERE m.group_id=? AND m.group_seq=?`, g.ID, seq).Scan(&rootSeq, &raw)
	if err != nil {
		return err
	}
	initial := DefaultPolicy()
	if err = json.Unmarshal(raw, &initial); err != nil {
		return err
	}
	initial = initial.Normalize()
	p := &g.Policy
	if p.DispatchMode != DispatchModeIndependent {
		p.DispatchMode = initial.DispatchMode
	}
	p.RoundTimeoutSec = initial.RoundTimeoutSec
	goal, gerr := groupGoalByRoundTx(tx, g.ID, rootSeq)
	isGoalRound := gerr == nil && goal != nil && (goal.Status == GroupGoalActive || goal.Status == GroupGoalPaused)
	if isGoalRound && p.DispatchMode != DispatchModeIndependent {
		// Preserve elevated /goal round budgets and delegation/report-back flags across waves.
		p.MaxDispatchesPerRound = max(p.MaxDispatchesPerRound, initial.MaxDispatchesPerRound)
		p.MaxAgentHops = max(p.MaxAgentHops, initial.MaxAgentHops)
		p.MaxReportBackWaves = max(p.MaxReportBackWaves, initial.MaxReportBackWaves)
		p.AllowAgentMentions = initial.AllowAgentMentions
		p.ReportBackOnHandoff = initial.ReportBackOnHandoff
		p.AllowAgentPass = p.AllowAgentPass && initial.AllowAgentPass
	} else {
		p.AllowAgentMentions = p.AllowAgentMentions && initial.AllowAgentMentions
		p.AllowAgentPass = p.AllowAgentPass && initial.AllowAgentPass
		p.ReportBackOnHandoff = p.ReportBackOnHandoff && initial.ReportBackOnHandoff
		if initial.MaxReportBackWaves < p.MaxReportBackWaves {
			p.MaxReportBackWaves = initial.MaxReportBackWaves
		}
	}
	if p.DispatchMode == DispatchModeIndependent {
		p.AllowAgentPass = false
		p.ReportBackOnHandoff = false
	}
	if p.DispatchMode == DispatchModeIndependent || !p.AllowAgentMentions {
		p.AllowAgentBroadcast = false
		p.AutoAgentMentions = false
		p.ReportBackOnHandoff = false
	}
	return nil
}

func checkBudget(tx *sql.Tx, g Group, root int64, n int) error {
	if n == 0 {
		return nil
	}
	var used int
	var started int64
	if err := tx.QueryRow("SELECT created_at FROM group_messages WHERE group_id=? AND group_seq=?", g.ID, root).Scan(&started); err != nil {
		return err
	}
	if time.Since(time.UnixMilli(started)) >= time.Duration(g.Policy.RoundTimeoutSec)*time.Second {
		return ErrRoundExpired
	}
	if err := tx.QueryRow("SELECT count(*) FROM group_dispatches WHERE "+roundFilter, g.ID, g.ID, root).Scan(&used); err != nil {
		return err
	}
	if used+n > g.Policy.MaxDispatchesPerRound {
		return ErrRoundFull
	}
	return nil
}

var (
	ErrRoundFull    = errors.New("round dispatch limit reached; start a new round or raise the limit")
	ErrRoundExpired = errors.New("round deadline reached; start a new round")
)

func readMessages(rows *sql.Rows, err error) ([]Message, error) {
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var msgs []Message
	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, err
		}
		msgs = append(msgs, m)
	}
	return msgs, rows.Err()
}

func (s *Store) allMessages(id string) ([]Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return readMessages(s.db.Query("SELECT "+msgSelectCols+" FROM group_messages WHERE group_id=? ORDER BY group_seq", id))
}

func (s *Store) roundRootTx(tx *sql.Tx, id, ref string) (int64, error) {
	var root int64
	var err error
	if ref == "" || ref == "latest" {
		err = tx.QueryRow("SELECT round_seq FROM group_messages WHERE group_id=? AND sender_type='human' ORDER BY group_seq DESC LIMIT 1", id).Scan(&root)
	} else {
		seq, _, e := s.resolveMsgRefLocked(tx, id, ref)
		if e != nil {
			return 0, e
		}
		err = tx.QueryRow("SELECT round_seq FROM group_messages WHERE group_id=? AND group_seq=?", id, seq).Scan(&root)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return 0, ErrMessageNotFound
	}
	return root, err
}

func (l LoopGuardState) forRound(root int64) LoopGuardState {
	var r LoopGuardState
	for _, p := range l.Pending {
		if p.RoundSeq == root {
			r.Paused = true
			r.PauseReason = p.Reason
			r.ConsecutiveHops = max(r.ConsecutiveHops, p.HopDepth)
			r.Pending = append(r.Pending, p)
		}
	}
	return r
}

// discardPending keeps unrelated rounds and recipients intact.
func discardPending(tx *sql.Tx, g *Group, root int64, memberID string) error {
	var keep LoopGuardState
	for _, p := range g.LoopGuard.Pending {
		if root == 0 || p.RoundSeq == root {
			if memberID == "" {
				continue
			}
			// A member-scoped stop cannot identify legacy recipients by alias.
			if len(p.Targets) == 0 {
				keep.Pending = append(keep.Pending, p)
				continue
			}
			var targets []PendingTarget
			var aliases []string
			for i, t := range p.Targets {
				if t.MemberID != memberID {
					targets = append(targets, t)
					if i < len(p.TargetAliases) {
						aliases = append(aliases, p.TargetAliases[i])
					}
				}
			}
			if len(targets) == 0 {
				continue
			}
			p.Targets, p.TargetAliases = targets, aliases
		}
		keep.Pending = append(keep.Pending, p)
	}
	if n := len(keep.Pending); n > 0 {
		keep.Paused = true
		keep.PauseReason = keep.Pending[n-1].Reason
	}
	for _, p := range keep.Pending {
		keep.ConsecutiveHops = max(keep.ConsecutiveHops, p.HopDepth)
	}
	g.LoopGuard = keep
	_, err := tx.Exec(`UPDATE groups SET consecutive_hops=?,loop_paused=?,loop_pause_reason=?,pending_json=?,updated_at=? WHERE id=?`, keep.ConsecutiveHops, keep.Paused, keep.PauseReason, marshalJSONOr(keep.Pending, "[]"), time.Now().UnixMilli(), g.ID)
	return err
}

// Round returns a consistent snapshot by message number/code or the latest
// human-initiated discussion. Interleaved traffic in other rounds is omitted.
func (s *Store) Round(groupRef, ref string) (Round, error) {
	s.closeMu.RLock()
	defer s.closeMu.RUnlock()
	if s.closed {
		return Round{}, errors.New("group store is closed")
	}
	tx, err := s.beginReadTx()
	if err != nil {
		return Round{}, err
	}
	defer tx.Rollback()
	g, err := s.getGroupLocked(tx, groupRef)
	if err != nil {
		return Round{}, err
	}
	r := Round{Budget: g.Policy.MaxDispatchesPerRound}
	r.Root, err = s.roundRootTx(tx, g.ID, ref)
	if err != nil {
		return Round{}, err
	}
	r.Messages, err = readMessages(tx.Query("SELECT "+msgSelectCols+" FROM group_messages WHERE group_id=? AND round_seq=? ORDER BY group_seq", g.ID, r.Root))
	if err != nil {
		return Round{}, err
	}
	if len(r.Messages) == 0 {
		return Round{}, ErrMessageNotFound
	}
	if err = applyRoundPolicy(tx, &g, r.Root); err != nil {
		return Round{}, err
	}
	r.Mode = g.Policy.DispatchMode
	r.LoopGuard = g.LoopGuard.forRound(r.Root)
	r.Deadline = r.Messages[0].CreatedAt.Add(time.Duration(g.Policy.RoundTimeoutSec) * time.Second)
	if gg, gerr := groupGoalByRoundTx(tx, g.ID, r.Root); gerr == nil {
		r.Goal = gg
	}
	rows, err := tx.Query("SELECT "+dispatchSelectCols+" FROM group_dispatches WHERE "+roundFilter+" ORDER BY created_at,rowid", g.ID, g.ID, r.Root)
	if err != nil {
		return Round{}, err
	}
	defer rows.Close()
	for rows.Next() {
		d, err := scanDispatch(rows)
		if err != nil {
			return Round{}, err
		}
		r.Dispatches = append(r.Dispatches, d)
		switch {
		case d.Status == DispatchReplied:
			r.Replied++
		case d.Status == DispatchSkipped:
			r.Skipped++
		case IsTerminalDispatchStatus(d.Status):
			r.Failed++
		default:
			r.Active++
			r.LoopGuard.ConsecutiveHops = max(r.LoopGuard.ConsecutiveHops, d.HopDepth)
		}
	}
	return r, rows.Err()
}

func (r Round) Status() string {
	if r.Skipped > 0 {
		return fmt.Sprintf("Round #%d · %d/%d replied · %d passed · %d active · %d unsuccessful · budget %d/%d", r.Root, r.Replied, len(r.Dispatches), r.Skipped, r.Active, r.Failed, len(r.Dispatches), r.Budget)
	}
	return fmt.Sprintf("Round #%d · %d/%d replied · %d active · %d unsuccessful · budget %d/%d", r.Root, r.Replied, len(r.Dispatches), r.Active, r.Failed, len(r.Dispatches), r.Budget)
}

// Summarize addresses exactly one chosen member and preserves the original round.
func (e *Engine) Summarize(groupRef, ref, alias string) (PostResult, error) {
	r, err := e.store.Round(groupRef, ref)
	if err != nil {
		return PostResult{}, err
	}
	if !ValidAlias(alias) {
		return PostResult{}, ErrMemberNotFound
	}
	target := NormalizeAlias(alias)
	body := fmt.Sprintf("@%s Summarize round #%d. Identify consensus, disagreements, evidence and open decisions. Flag missing answers. Do not delegate or change files.", target, r.Root)
	if len(SplitRoundStages(r, 0).Critiques) > 0 {
		body = fmt.Sprintf("@%s Summarize round #%d across all three council stages (initial reviews, cross-critiques, and final synthesis). Produce: consensus, disagreements, refuted false positives, a P0-P3 prioritized final checklist with evidence locations, and open decisions. Flag missing answers. Do not delegate or change files.", target, r.Root)
	}
	return e.PostMessage(PostInput{GroupRef: groupRef, SenderType: SenderHuman, ReplyToRef: r.Messages[0].Code, Intent: "summary", Target: target, Body: body})
}

// Retry repeats only the original operator's request for one failed member.
// The transaction in PostMessage rejects a stale confirmation or a rebound alias.
func (e *Engine) Retry(dispatchID string) (PostResult, error) {
	d, err := e.store.GetDispatch(dispatchID)
	if err != nil {
		return PostResult{}, err
	}
	m, err := e.store.GetMessageByRef(d.GroupID, d.TriggerMsgCode)
	if err != nil {
		return PostResult{}, err
	}
	if m.SenderType != SenderHuman {
		return PostResult{}, errors.New("start a new request to retry a peer handoff")
	}
	intent := "retry"
	if m.Intent == "summary" || m.Intent == IntentCritique {
		intent = m.Intent
	}
	return e.PostMessage(PostInput{GroupRef: d.GroupID, ReplyToRef: m.Code, Target: d.MemberAlias,
		SenderType: SenderHuman, Intent: intent, Body: m.Body, retryID: d.ID})
}

func checkRetry(tx *sql.Tx, msg Message, member Member, id string) error {
	var lastID, status string
	err := tx.QueryRow("SELECT id,status FROM group_dispatches WHERE "+roundFilter+" AND member_id=? AND pane_uid=? ORDER BY rowid DESC LIMIT 1",
		msg.GroupID, msg.GroupID, msg.RoundSeq, member.ID, member.PaneUID).Scan(&lastID, &status)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	if id != lastID || (status != DispatchTimeout && status != DispatchFailed) {
		return errors.New("retry requires the same member and a latest failed or timed-out dispatch")
	}
	return nil
}

// resolveExplicitHandoffTargets validates explicit handoff target aliases (or
// "all"/"everyone" when allowBroadcast is true), excluding self and deduplicating.
func resolveExplicitHandoffTargets(handoffTo []string, members []Member, self Member, allowBroadcast bool) ([]Member, error) {
	seen := map[string]bool{}
	var targets []Member
	sawAll := false
	for _, raw := range handoffTo {
		alias := NormalizeAlias(raw)
		all := alias == "all" || alias == "everyone"
		if all {
			sawAll = true
			if !allowBroadcast {
				return nil, errors.New("agent broadcasts disabled")
			}
		}
		if !all && (!ValidAlias(alias) || alias == self.Alias || strings.TrimSpace(raw) == "") {
			return nil, fmt.Errorf("invalid handoff target %q", raw)
		}
		found := false
		for _, m := range members {
			if (all || m.Alias == alias) && m.ID != self.ID {
				found = true
				if !seen[m.ID] {
					targets = append(targets, m)
					seen[m.ID] = true
				}
			}
		}
		if !found {
			if all && sawAll {
				return nil, errors.New("no other members in group to broadcast to")
			}
			return nil, fmt.Errorf("%w: @%s", ErrMemberNotFound, alias)
		}
	}
	return targets, nil
}

// isExplicitReplyCapture reports whether in comes from an explicit reply
// channel. Marked-envelope (BEGIN/END) active-dispatch captures via hook_stop or
// pty_capture qualify; unmarked fallback captures (hook_stop, pty_capture,
// native_turn) never auto-dispatch.
func isExplicitReplyCapture(in SettleInput) bool {
	if in.CaptureSource == "" || in.CaptureSource == CaptureCLIReply || in.CaptureSource == CaptureNativeTool {
		return true
	}
	return in.MarkedEnvelope && in.DispatchID != "" &&
		(in.CaptureSource == CaptureHookStop || in.CaptureSource == CapturePTYCapture)
}

// Handoff targets are structured data, never parsed from quoted conversation.
// Group admins may dispatch from standalone posts, auto-route body mentions
// (unless suppressed with an explicit empty handoff_to: []), and broadcast @all.
// Marked-envelope (BEGIN/END) active-dispatch captures also qualify as explicit
// captures, while unmarked fallback captures (hook_stop, pty_capture,
// native_turn) never auto-dispatch.
func handoffTargets(in SettleInput, members []Member, self Member, pol GroupPolicy, parsed ParseResult) ([]Member, error) {
	return handoffTargetsWithRole(in, members, self, pol, parsed, false)
}

func handoffTargetsWithRole(in SettleInput, members []Member, self Member, pol GroupPolicy, parsed ParseResult, isCoordinator bool) ([]Member, error) {
	isExplicitCapture := isExplicitReplyCapture(in)
	privileged := self.Admin || isCoordinator
	if !isExplicitCapture {
		if len(in.HandoffTo) > 0 {
			return nil, ErrUnauthorized
		}
		return nil, nil
	}
	if in.DispatchID == "" && !privileged {
		if len(in.HandoffTo) > 0 {
			return nil, ErrUnauthorized
		}
		return nil, nil
	}
	if !pol.AllowAgentMentions || pol.DispatchMode == DispatchModeIndependent {
		if len(in.HandoffTo) > 0 {
			return nil, errors.New("handoffs disabled for this group")
		}
		return nil, nil
	}
	allowBroadcast := pol.AllowAgentBroadcast || privileged
	if len(in.HandoffTo) == 0 {
		if in.HandoffExplicit {
			return nil, nil
		}
		if (pol.AutoAgentMentions || privileged) && (!parsed.Broadcast || allowBroadcast) {
			return parsed.Targets, nil
		}
		return nil, nil
	}
	return resolveExplicitHandoffTargets(in.HandoffTo, members, self, allowBroadcast)
}

// ContextMessagesOptions controls incremental context retrieval for a member turn.
type ContextMessagesOptions struct {
	WarmSession bool
}

// ContextMessages freezes independent reviews at the user's prompt. A summary
// replays the selected round even when the reviewer has already seen part of it.
func (s *Store) ContextMessages(id string, self Member, trigger Message, pol GroupPolicy) ([]Message, error) {
	return s.ContextMessagesWithOptions(id, self, trigger, pol, ContextMessagesOptions{})
}

// ContextMessagesWithOptions retrieves relevant round messages, optionally
// omitting already-seen round root and trigger history for warm live sessions.
func (s *Store) ContextMessagesWithOptions(id string, self Member, trigger Message, pol GroupPolicy, opts ContextMessagesOptions) ([]Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	query := "SELECT " + msgSelectCols + " FROM group_messages WHERE group_id=?"
	args := []any{id}
	switch {
	case trigger.Intent == "summary" || trigger.Intent == IntentCritique:
		query += " AND round_seq=? AND group_seq<?"
		args = append(args, trigger.RoundSeq, trigger.GroupSeq)
	case pol.DispatchMode == DispatchModeIndependent:
		query += " AND group_seq<? AND sender_type='human'"
		args = append(args, trigger.GroupSeq)
		if trigger.ReplyToSeq != 0 {
			query += " AND round_seq=?"
			args = append(args, trigger.RoundSeq)
		}
	default:
		query += " AND ((group_seq<?"
		args = append(args, trigger.GroupSeq)
		if trigger.ReplyToSeq != 0 {
			var lastRepliedSeq int64
			_ = s.db.QueryRow(`SELECT COALESCE(MAX(d.trigger_msg_seq), 0) FROM group_dispatches d
				JOIN group_messages t ON t.code=d.trigger_msg_code AND t.group_id=d.group_id
				WHERE d.group_id=? AND t.round_seq=? AND d.member_id=? AND d.pane_uid=?
				AND d.status=? AND d.trigger_msg_seq<?`,
				id, trigger.RoundSeq, self.ID, self.PaneUID, DispatchReplied, trigger.GroupSeq,
			).Scan(&lastRepliedSeq)

			warmRound := opts.WarmSession && lastRepliedSeq > 0
			if warmRound {
				// Live uncompacted session already received the round root and
				// messages up to lastRepliedSeq; deliver only newer messages.
				query += ` AND round_seq=? AND group_seq>?`
				args = append(args, trigger.RoundSeq, lastRepliedSeq)
			} else {
				// Replay the root and the referenced message, plus changes since
				// this pane last answered *this* round. A group-wide read cursor
				// may have advanced past a different, interleaved discussion.
				query += ` AND round_seq=? AND (group_seq IN (?,?) OR group_seq>?)`
				args = append(args, trigger.RoundSeq, trigger.RoundSeq, trigger.ReplyToSeq, lastRepliedSeq)
			}
			roundSequential := pol.DispatchMode == DispatchModeSequential
			var rawPolicy []byte
			if qerr := s.db.QueryRow(`SELECT p.policy_json FROM group_messages root
				JOIN group_round_policy p ON p.root_code=root.code
				WHERE root.group_id=? AND root.group_seq=?`, id, trigger.RoundSeq).Scan(&rawPolicy); qerr == nil {
				rp := DefaultPolicy()
				if json.Unmarshal(rawPolicy, &rp) == nil {
					roundSequential = rp.Normalize().DispatchMode == DispatchModeSequential
				}
			}
			if roundSequential {
				// Avoid re-sending earlier peer replies this pane already saw in
				// an earlier sequential turn unless explicitly referenced.
				if !warmRound || trigger.ReplyToSeq > lastRepliedSeq {
					query += ` AND (group_seq=? OR group_seq NOT IN (
                SELECT p.reply_msg_seq FROM group_dispatches p
                JOIN group_dispatches me ON me.group_id=p.group_id AND me.trigger_msg_code=p.trigger_msg_code
                WHERE me.group_id=? AND me.member_id=? AND me.pane_uid=? AND me.status=?
                AND p.status=? AND p.reply_msg_seq>0 AND p.reply_msg_seq<me.reply_msg_seq))`
					args = append(args, trigger.ReplyToSeq, id, self.ID, self.PaneUID, DispatchReplied, DispatchReplied)
				} else {
					query += ` AND group_seq NOT IN (
                SELECT p.reply_msg_seq FROM group_dispatches p
                JOIN group_dispatches me ON me.group_id=p.group_id AND me.trigger_msg_code=p.trigger_msg_code
                WHERE me.group_id=? AND me.member_id=? AND me.pane_uid=? AND me.status=?
                AND p.status=? AND p.reply_msg_seq>0 AND p.reply_msg_seq<me.reply_msg_seq)`
					args = append(args, id, self.ID, self.PaneUID, DispatchReplied, DispatchReplied)
				}
			}
		} else if trigger.Intent == "discuss" {
			// A new discussion is self-contained. Include only answers to
			// this request in the sequential branch below.
			query += " AND 0"
		} else {
			query += " AND group_seq>?"
			args = append(args, self.LastSeenSeq)
		}
		query += ")"
		if pol.DispatchMode == DispatchModeSequential {
			// Earlier reviewers' answers belong to this request regardless
			// of whether a different round has advanced our read cursor.
			query += " OR group_seq IN (SELECT reply_msg_seq FROM group_dispatches WHERE group_id=? AND trigger_msg_code=? AND status=?)"
			args = append(args, id, trigger.Code, DispatchReplied)
		}
		query += ")"
	}
	if trigger.ReplyToSeq != 0 && trigger.Intent != "summary" && trigger.Intent != IntentCritique {
		query += " ORDER BY (group_seq=?) DESC, (group_seq=?) DESC, group_seq DESC"
		args = append(args, trigger.ReplyToSeq, trigger.RoundSeq)
	} else {
		query += " ORDER BY group_seq DESC"
	}
	query = "SELECT * FROM (" + query + " LIMIT ?) ORDER BY group_seq"
	return readMessages(s.db.Query(query, append(args, pol.ContextWindowMsgs)...))
}
