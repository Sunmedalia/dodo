package group

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// A round is the transitive reply tree rooted at one message. Group sequence
// numbers are stable within a group and make compact CLI and TUI references.
type Round struct {
	Root       int64      `json:"root"`
	Messages   []Message  `json:"messages"`
	Dispatches []Dispatch `json:"dispatches"`
	Budget     int        `json:"budget"`
	Replied    int        `json:"replied"`
	Active     int        `json:"active"`
	Failed     int        `json:"failed"`
	Deadline   time.Time  `json:"deadline"`
}

const roundFilter = `group_id=? AND trigger_msg_code IN (SELECT code FROM group_messages WHERE group_id=? AND round_seq=?)`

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

// Round returns a consistent snapshot by message number/code or the latest
// human-initiated discussion. Interleaved traffic in other rounds is omitted.
func (s *Store) Round(groupRef, ref string) (Round, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return Round{}, err
	}
	defer tx.Rollback()
	g, err := s.getGroupLocked(tx, groupRef)
	if err != nil {
		return Round{}, err
	}
	r := Round{Budget: g.Policy.MaxDispatchesPerRound}
	if ref == "" || ref == "latest" {
		err = tx.QueryRow("SELECT round_seq FROM group_messages WHERE group_id=? AND sender_type='human' ORDER BY group_seq DESC LIMIT 1", g.ID).Scan(&r.Root)
	} else {
		seq, _, e := s.resolveMsgRefLocked(tx, g.ID, ref)
		if e != nil {
			return Round{}, e
		}
		err = tx.QueryRow("SELECT round_seq FROM group_messages WHERE group_id=? AND group_seq=?", g.ID, seq).Scan(&r.Root)
	}
	if errors.Is(err, sql.ErrNoRows) {
		return Round{}, ErrMessageNotFound
	}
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
	r.Deadline = r.Messages[0].CreatedAt.Add(time.Duration(g.Policy.RoundTimeoutSec) * time.Second)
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
		case IsTerminalDispatchStatus(d.Status):
			r.Failed++
		default:
			r.Active++
		}
	}
	return r, rows.Err()
}

func (r Round) Status() string {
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
	return e.PostMessage(PostInput{GroupRef: groupRef, SenderType: SenderHuman, ReplyToRef: r.Messages[0].Code, Intent: "summary", Target: NormalizeAlias(alias), Body: fmt.Sprintf("@%s Summarize round #%d. Identify consensus, disagreements, evidence and open decisions. Flag missing answers. Do not delegate or change files.", NormalizeAlias(alias), r.Root)})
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
	if m.Intent == "summary" {
		intent = "summary"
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

// Handoff targets are structured data, never parsed from quoted conversation.
func handoffTargets(in SettleInput, members []Member, self Member, pol GroupPolicy, parsed ParseResult) ([]Member, error) {
	if in.DispatchID == "" || (in.CaptureSource != "" && in.CaptureSource != CaptureCLIReply && in.CaptureSource != CaptureNativeTool) {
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
	if len(in.HandoffTo) == 0 {
		if pol.AutoAgentMentions && (!parsed.Broadcast || pol.AllowAgentBroadcast) {
			return parsed.Targets, nil
		}
		return nil, nil
	}
	seen := map[string]bool{}
	var targets []Member
	for _, raw := range in.HandoffTo {
		alias := NormalizeAlias(raw)
		all := alias == "all" || alias == "everyone"
		if all && !pol.AllowAgentBroadcast {
			return nil, errors.New("agent broadcasts disabled")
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
			return nil, fmt.Errorf("%w: @%s", ErrMemberNotFound, alias)
		}
	}
	return targets, nil
}

// ContextMessages freezes independent reviews at the user's prompt. A summary
// replays the selected round even when the reviewer has already seen part of it.
func (s *Store) ContextMessages(id string, self Member, trigger Message, pol GroupPolicy) ([]Message, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	query := "SELECT " + msgSelectCols + " FROM group_messages WHERE group_id=?"
	args := []any{id}
	switch {
	case trigger.Intent == "summary" || trigger.ReplyToSeq != 0 && pol.DispatchMode != DispatchModeIndependent:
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
		query += " AND group_seq>?"
		args = append(args, self.LastSeenSeq)
		if pol.DispatchMode != DispatchModeSequential {
			query += " AND group_seq<?"
			args = append(args, trigger.GroupSeq)
		} else {
			query += " AND (group_seq<? OR round_seq=?)"
			args = append(args, trigger.GroupSeq, trigger.RoundSeq)
		}
	}
	query = "SELECT * FROM (" + query + " ORDER BY group_seq DESC LIMIT ?) ORDER BY group_seq"
	return readMessages(s.db.Query(query, append(args, pol.ContextWindowMsgs)...))
}
