package group

import (
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"

	_ "modernc.org/sqlite"
)

const memberSelectCols = `id, group_id, alias, agent_id, display_name, role, source,
	pane_uid, workspace_uid, worktree_mode, managed_hidden,
	provider_override, model_override, reasoning_effort, privilege_mode, is_admin, skip_history, last_seen_seq, joined_at`

func scanMember(row interface{ Scan(...any) error }) (Member, error) {
	var m Member
	var hiddenInt, adminInt, skipInt int
	var joinedMs int64
	if err := row.Scan(
		&m.ID, &m.GroupID, &m.Alias, &m.AgentID, &m.DisplayName, &m.Role, &m.Source,
		&m.PaneUID, &m.WorkspaceUID, &m.WorktreeMode, &hiddenInt,
		&m.ProviderOverride, &m.ModelOverride, &m.ReasoningEffort, &m.PrivilegeMode, &adminInt, &skipInt, &m.LastSeenSeq, &joinedMs,
	); err != nil {
		return Member{}, err
	}
	m.ManagedHidden = hiddenInt != 0
	m.Admin = adminInt != 0
	m.SkipHistory = skipInt != 0
	m.JoinedAt = time.UnixMilli(joinedMs)
	return m, nil
}

func (s *Store) listMembersLocked(tx *sql.Tx, groupID string) ([]Member, error) {
	var rows *sql.Rows
	var err error
	if tx != nil {
		rows, err = tx.Query(`SELECT `+memberSelectCols+` FROM group_members WHERE group_id = ? ORDER BY joined_at ASC, alias ASC`, groupID)
	} else {
		rows, err = s.db.Query(`SELECT `+memberSelectCols+` FROM group_members WHERE group_id = ? ORDER BY joined_at ASC, alias ASC`, groupID)
	}
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// ListMembers returns all members in a group ordered by join time.
func (s *Store) ListMembers(groupRef string) ([]Member, error) {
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
	return s.listMembersLocked(tx, g.ID)
}

// FindMembersByPaneUID returns all group memberships bound to paneUID.
func (s *Store) FindMembersByPaneUID(paneUID string) ([]Member, error) {
	if strings.TrimSpace(paneUID) == "" {
		return nil, nil
	}
	s.closeMu.RLock()
	defer s.closeMu.RUnlock()
	if s.closed {
		return nil, errors.New("group store is closed")
	}
	rows, err := s.readConn().Query(`SELECT `+memberSelectCols+` FROM group_members WHERE pane_uid = ? ORDER BY joined_at ASC`, paneUID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []Member
	for rows.Next() {
		m, err := scanMember(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, m)
	}
	return out, rows.Err()
}

// AddMember inserts a member into a group. If autoSuffix is true and the desired
// alias collides, it picks alias-2, alias-3, etc.
func (s *Store) AddMember(m Member, autoSuffix bool) (Member, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, m.GroupID)
	if err != nil {
		return Member{}, err
	}
	if g.Archived {
		return Member{}, ErrGroupArchived
	}
	m.GroupID = g.ID
	if m.ID == "" {
		m.ID = NewMemberID()
	}
	baseAlias := NormalizeAlias(m.Alias)
	if baseAlias == "" {
		baseAlias = SanitizeAlias(m.AgentID)
	}
	if !ValidAlias(baseAlias) {
		return Member{}, fmt.Errorf("invalid alias %q (use letters/digits/._- and avoid reserved words like all, human, system)", m.Alias)
	}
	if m.Source != SourceAttached {
		m.Source = SourceSpawned
	}
	if m.WorktreeMode != WorktreeIsolated {
		m.WorktreeMode = WorktreeShared
	}
	if m.DisplayName == "" {
		m.DisplayName = m.AgentID
	}
	if m.JoinedAt.IsZero() {
		m.JoinedAt = time.Now()
	}

	tx, err := s.beginWriteTx()
	if err != nil {
		return Member{}, err
	}
	defer func() { _ = tx.Rollback() }()

	existing, err := s.listMembersLocked(tx, g.ID)
	if err != nil {
		return Member{}, err
	}
	taken := make(map[string]bool, len(existing))
	for _, em := range existing {
		if m.PaneUID != "" && em.PaneUID == m.PaneUID {
			return Member{}, fmt.Errorf("pane already joined as @%s", em.Alias)
		}
		taken[NormalizeAlias(em.Alias)] = true
	}
	alias := baseAlias
	if taken[alias] {
		if !autoSuffix {
			return Member{}, fmt.Errorf("%w: @%s", ErrAliasTaken, alias)
		}
		found := false
		for i := 2; i <= 99; i++ {
			suf := fmt.Sprintf("-%d", i)
			cand := baseAlias
			if len(cand)+len(suf) > 32 {
				cand = strings.TrimRight(cand[:32-len(suf)], "-")
			}
			cand += suf
			if !taken[cand] && ValidAlias(cand) {
				alias = cand
				found = true
				break
			}
		}
		if !found {
			return Member{}, fmt.Errorf("%w: @%s", ErrAliasTaken, baseAlias)
		}
	}
	m.Alias = alias

	// Initialize LastSeenSeq to current latest message so newly added members
	// don't inherit unbounded old history unless explicitly read.
	var maxSeq int64
	if err := tx.QueryRow(`SELECT COALESCE(MAX(group_seq), 0) FROM group_messages WHERE group_id = ?`, g.ID).Scan(&maxSeq); err != nil {
		return Member{}, err
	}
	if m.LastSeenSeq == 0 {
		m.LastSeenSeq = maxSeq
	}

	hiddenInt := 0
	if m.ManagedHidden {
		hiddenInt = 1
	}
	adminInt := 0
	if m.Admin {
		adminInt = 1
	}
	skipInt := 0
	if m.SkipHistory {
		skipInt = 1
	}
	if _, err := tx.Exec(
		`INSERT INTO group_members (`+memberSelectCols+`) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)`,
		m.ID, m.GroupID, m.Alias, m.AgentID, m.DisplayName, m.Role, m.Source,
		m.PaneUID, m.WorkspaceUID, m.WorktreeMode, hiddenInt,
		m.ProviderOverride, m.ModelOverride, m.ReasoningEffort, m.PrivilegeMode, adminInt, skipInt, m.LastSeenSeq, m.JoinedAt.UnixMilli(),
	); err != nil {
		return Member{}, err
	}
	if _, err := tx.Exec(`INSERT INTO group_member_memory(member_id,joined_seq) VALUES (?,?)`, m.ID, maxSeq); err != nil {
		return Member{}, err
	}
	_, _ = tx.Exec(`UPDATE groups SET updated_at = ? WHERE id = ?`, time.Now().UnixMilli(), g.ID)
	if err := tx.Commit(); err != nil {
		return Member{}, err
	}
	s.bumpVersion()
	return m, nil
}

// SetMemberHistoryByAdmin checks the caller's current membership in the same
// statement that changes the target. No other member fields can be updated.
func (s *Store) SetMemberHistoryByAdmin(ref, callerUID, alias string, enabled bool) (Member, error) {
	if strings.TrimSpace(callerUID) == "" {
		return Member{}, ErrUnauthorized
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return Member{}, errors.New("group store is closed")
	}
	tx, err := s.beginWriteTx()
	if err != nil {
		return Member{}, err
	}
	defer func() { _ = tx.Rollback() }()
	g, err := s.getGroupLocked(tx, ref)
	if err != nil {
		return Member{}, err
	}
	if g.Archived {
		return Member{}, ErrGroupArchived
	}
	skipInt := 0
	if !enabled {
		skipInt = 1
	}
	mem, err := scanMember(tx.QueryRow(`UPDATE group_members SET skip_history=?
 WHERE group_id=? AND alias=? AND EXISTS (
 SELECT 1 FROM group_members AS admin WHERE admin.group_id=? AND admin.pane_uid=? AND admin.is_admin=1
 ) RETURNING `+memberSelectCols, skipInt, g.ID, NormalizeAlias(alias), g.ID, callerUID))
	if errors.Is(err, sql.ErrNoRows) {
		var isAdmin bool
		if qerr := tx.QueryRow(`SELECT EXISTS(SELECT 1 FROM group_members WHERE group_id=? AND pane_uid=? AND is_admin=1)`, g.ID, callerUID).Scan(&isAdmin); qerr == nil && isAdmin {
			return Member{}, ErrMemberNotFound
		}
		return Member{}, ErrUnauthorized
	}
	if err != nil {
		return Member{}, err
	}
	if err := tx.Commit(); err != nil {
		return Member{}, err
	}
	s.bumpVersion()
	return mem, nil
}

// UpdateMember updates alias, role, source, pane binding, launch overrides, or last seen sequence.
func (s *Store) UpdateMember(groupRef, alias string, fn func(*Member) error) (Member, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, groupRef)
	if err != nil {
		return Member{}, err
	}
	if g.Archived {
		return Member{}, ErrGroupArchived
	}
	norm := NormalizeAlias(alias)
	m, err := scanMember(s.db.QueryRow(`SELECT `+memberSelectCols+` FROM group_members WHERE group_id = ? AND (alias = ? OR id = ?) LIMIT 1`, g.ID, norm, strings.TrimSpace(alias)))
	if errors.Is(err, sql.ErrNoRows) {
		return Member{}, ErrMemberNotFound
	}
	if err != nil {
		return Member{}, err
	}
	oldAlias := m.Alias
	if err := fn(&m); err != nil {
		return Member{}, err
	}
	m.Alias = NormalizeAlias(m.Alias)
	if !ValidAlias(m.Alias) {
		return Member{}, fmt.Errorf("invalid alias %q", m.Alias)
	}
	hiddenInt := 0
	if m.ManagedHidden {
		hiddenInt = 1
	}
	adminInt := 0
	if m.Admin {
		adminInt = 1
	}
	skipInt := 0
	if m.SkipHistory {
		skipInt = 1
	}
	if _, err := s.db.Exec(
		`UPDATE group_members
		 SET alias = ?, display_name = ?, role = ?, source = ?, pane_uid = ?, workspace_uid = ?,
		     worktree_mode = ?, managed_hidden = ?, provider_override = ?, model_override = ?, reasoning_effort = ?, privilege_mode = ?, is_admin = ?, skip_history = ?, last_seen_seq = ?
		 WHERE id = ?`,
		m.Alias, m.DisplayName, m.Role, m.Source, m.PaneUID, m.WorkspaceUID,
		m.WorktreeMode, hiddenInt, m.ProviderOverride, m.ModelOverride, m.ReasoningEffort, m.PrivilegeMode, adminInt, skipInt, m.LastSeenSeq, m.ID,
	); err != nil {
		if m.Alias != oldAlias && strings.Contains(strings.ToLower(err.Error()), "unique") {
			return Member{}, fmt.Errorf("%w: @%s", ErrAliasTaken, m.Alias)
		}
		return Member{}, err
	}
	s.bumpVersion()
	return m, nil
}

const advanceMemberCursor = `UPDATE group_members SET last_seen_seq = MAX(last_seen_seq, ?) WHERE id = ? AND pane_uid = ?`

// UpdateMemberLastSeen advances member.last_seen_seq monotonically.
func (s *Store) UpdateMemberLastSeen(memberID, paneUID string, seq int64) error {
	if memberID == "" || seq <= 0 {
		return nil
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(advanceMemberCursor, seq, memberID, paneUID)
	return err
}

type memberStopMode uint8

// StopResult carries the resolved identities so the runtime can also cancel
// native turns which have already posted their answer.
type StopResult struct {
	GroupID    string
	Root       int64
	Member     Member
	Dispatches []Dispatch
	WasWorking map[string]bool
}

func (s *Store) stopDispatches(groupRef, ref, alias, memberID, matchPaneUID string, discard bool, mode memberStopMode) (StopResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.beginWriteTx()
	if err != nil {
		return StopResult{}, err
	}
	defer tx.Rollback()
	g, err := s.getGroupLocked(tx, groupRef)
	if err != nil {
		return StopResult{}, err
	}
	r := StopResult{GroupID: g.ID}
	query := "SELECT " + dispatchSelectCols + " FROM group_dispatches WHERE group_id=? AND status IN (?,?,?,?)"
	args := []any{g.ID, DispatchQueued, DispatchDelivering, DispatchWorking, DispatchPermission}
	if ref != "" {
		if mode != memberStopKeep {
			return StopResult{}, errors.New("member removal requires group scope")
		}
		r.Root, err = s.roundRootTx(tx, g.ID, ref)
		if err != nil {
			return StopResult{}, err
		}
		query += " AND " + roundFilter
		args = append(args, g.ID, g.ID, r.Root)
	}
	if alias != "" || mode != memberStopKeep {
		if memberID != "" {
			r.Member, err = scanMember(tx.QueryRow("SELECT "+memberSelectCols+" FROM group_members WHERE group_id=? AND id=?", g.ID, memberID))
		} else {
			r.Member, err = scanMember(tx.QueryRow("SELECT "+memberSelectCols+" FROM group_members WHERE group_id=? AND (alias=? OR id=?)", g.ID, NormalizeAlias(alias), strings.TrimSpace(alias)))
		}
		if errors.Is(err, sql.ErrNoRows) {
			return StopResult{}, ErrMemberNotFound
		}
		if err != nil {
			return StopResult{}, err
		}
		if mode == memberStopDetach && matchPaneUID != "" && r.Member.PaneUID != matchPaneUID {
			// Guard against a stale pane.closed event arriving after the member
			// has already been rebound to a newly reopened pane.
			return StopResult{}, nil
		}
		query += " AND member_id=?"
		args = append(args, r.Member.ID)
	}
	rows, err := tx.Query(query, args...)
	if err != nil {
		return StopResult{}, err
	}
	defer rows.Close()
	for rows.Next() {
		d, err := scanDispatch(rows)
		if err != nil {
			return StopResult{}, err
		}
		r.Dispatches = append(r.Dispatches, d)
	}
	if err = rows.Err(); err != nil {
		return StopResult{}, err
	}
	errText := "cancelled by user"
	if mode == memberStopDetach {
		errText = "pane closed"
	}
	now := time.Now()
	for i := range r.Dispatches {
		d := &r.Dispatches[i]
		if d.Status == DispatchWorking {
			if r.WasWorking == nil {
				r.WasWorking = map[string]bool{}
			}
			r.WasWorking[d.ID] = true
		}
		d.FinishedAt, d.Status, d.ErrorText = now, DispatchCancelled, errText
		if _, err = tx.Exec("UPDATE group_dispatches SET status=?,error_text=?,finished_at=? WHERE id=?", d.Status, d.ErrorText, now.UnixMilli(), d.ID); err != nil {
			return StopResult{}, err
		}
	}
	if discard && len(g.LoopGuard.Pending) > 0 {
		if err = discardPending(tx, &g, r.Root, r.Member.ID); err != nil {
			return StopResult{}, err
		}
	}
	if discard {
		if err = cancelDelegationScopeTx(tx, g.ID, r.Root, r.Member.ID, now); err != nil {
			return StopResult{}, err
		}
	}
	switch mode {
	case memberStopDetach:
		if _, err = tx.Exec("UPDATE group_members SET pane_uid='' WHERE id=?", r.Member.ID); err != nil {
			return StopResult{}, err
		}
		if _, err = tx.Exec("UPDATE groups SET updated_at=? WHERE id=?", now.UnixMilli(), g.ID); err != nil {
			return StopResult{}, err
		}
		r.Member.PaneUID = ""
	case memberStopRemove:
		if _, err = tx.Exec("DELETE FROM group_members WHERE id=?", r.Member.ID); err != nil {
			return StopResult{}, err
		}
		if _, err = tx.Exec("UPDATE groups SET updated_at=? WHERE id=?", now.UnixMilli(), g.ID); err != nil {
			return StopResult{}, err
		}
	}
	if err = tx.Commit(); err != nil {
		return StopResult{}, err
	}
	s.bumpVersion()
	return r, nil
}
