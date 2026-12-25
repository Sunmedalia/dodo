package group

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	_ "modernc.org/sqlite"
)

func sqliteDSN(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	slashed := filepath.ToSlash(path)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	u := &url.URL{
		Scheme:   "file",
		Path:     slashed,
		RawQuery: "_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)&_pragma=foreign_keys(ON)",
	}
	return u.String()
}

func isSQLiteBusy(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "sqlite_busy") ||
		strings.Contains(msg, "database is locked") ||
		strings.Contains(msg, "database table is locked")
}

func (s *Store) beginWriteTx() (*sql.Tx, error) {
	backoff := 10 * time.Millisecond
	for attempt := 0; ; attempt++ {
		tx, err := s.db.Begin()
		if err == nil || !isSQLiteBusy(err) || attempt >= 5 {
			return tx, err
		}
		time.Sleep(backoff)
		backoff *= 2
	}
}

func sqliteReadDSN(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}
	slashed := filepath.ToSlash(path)
	if !strings.HasPrefix(slashed, "/") {
		slashed = "/" + slashed
	}
	u := &url.URL{
		Scheme:   "file",
		Path:     slashed,
		RawQuery: "mode=ro&_pragma=busy_timeout(5000)&_pragma=query_only(ON)",
	}
	return u.String()
}

func (s *Store) readConn() *sql.DB {
	if s.readDB != nil {
		return s.readDB
	}
	return s.db
}

func (s *Store) beginReadTx() (*sql.Tx, error) {
	return s.readConn().BeginTx(context.Background(), &sql.TxOptions{ReadOnly: true})
}

// Store persists groups, members, messages, and dispatches in SQLite (WAL mode).
type Store struct {
	db      *sql.DB
	readDB  *sql.DB
	mu      sync.Mutex   // serializes write transactions and engine mutations
	closeMu sync.RWMutex // RLock held by concurrent WAL readers; Lock only in Close()
	path    string
	owner   string
	closed  bool
	ver     atomic.Uint64
}

// Version returns a monotonically increasing counter bumped after every
// committed store mutation (used by TUI caches to avoid redundant per-frame reads).
func (s *Store) Version() uint64 {
	if s == nil {
		return 0
	}
	return s.ver.Load()
}

func (s *Store) bumpVersion() {
	if s != nil {
		s.ver.Add(1)
	}
}

// Open opens (or initializes) a group SQLite database at path with 0600 perms.
func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	_ = f.Close()
	_ = os.Chmod(path, 0600)

	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)

	if err := migrateGroupDB(db); err != nil {
		_ = db.Close()
		return nil, err
	}
	var readDB *sql.DB
	if rdb, rerr := sql.Open("sqlite", sqliteReadDSN(path)); rerr == nil {
		rdb.SetMaxOpenConns(4)
		readDB = rdb
	}
	return &Store{db: db, readDB: readDB, path: path, owner: genHexID("store_")}, nil
}

// Path returns the SQLite database path.
func (s *Store) Path() string { return s.path }

// Close closes the underlying SQLite connection.
func waitDBPoolsDrained(dbs ...*sql.DB) {
	deadline := time.Now().Add(2 * time.Second)
	for {
		open := 0
		for _, db := range dbs {
			if db != nil {
				open += db.Stats().OpenConnections
			}
		}
		if open == 0 || !time.Now().Before(deadline) {
			return
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func (s *Store) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closeMu.Lock()
	defer s.closeMu.Unlock()
	if s.closed {
		return nil
	}
	s.closed = true
	// Do not invalidate another manager's work in the same project database.
	_, err := s.db.Exec(`UPDATE group_dispatches SET status = 'failed', error_text = 'manager closed', finished_at = ?
        WHERE status IN ('queued','delivering','working','permission')
        AND id IN (SELECT dispatch_id FROM group_dispatch_state WHERE owner = ?)`, time.Now().UnixMilli(), s.owner)
	if s.readDB != nil {
		err = errors.Join(err, s.readDB.Close(), s.db.Close())
	} else {
		err = errors.Join(err, s.db.Close())
	}
	waitDBPoolsDrained(s.readDB, s.db)
	return err
}

// Recover handles legacy rows and work abandoned by previous processes.
// Sharing a project database between live managers must not invalidate their turns.
func (s *Store) Recover() error { return s.RecoverWithLiveness(nil) }

func (s *Store) RecoverWithLiveness(alive func(int) bool) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	rows, err := s.db.Query(`SELECT d.id, COALESCE(st.pid,0) FROM group_dispatches d
        LEFT JOIN group_dispatch_state st ON st.dispatch_id = d.id
        WHERE d.status IN ('queued','delivering','working','permission')`)
	if err != nil {
		return err
	}
	defer rows.Close()
	var stale []string
	for rows.Next() {
		var id string
		var pid int
		if err := rows.Scan(&id, &pid); err != nil {
			return err
		}
		if pid == os.Getpid() || (pid > 0 && alive != nil && alive(pid)) {
			continue
		}
		stale = append(stale, id)
	}
	if err := rows.Err(); err != nil {
		return err
	}
	for _, id := range stale {
		if _, err := s.db.Exec(`UPDATE group_dispatches SET status='failed', error_text='daemon restarted', finished_at=?
            WHERE id=? AND status IN ('queued','delivering','working','permission')`, time.Now().UnixMilli(), id); err != nil {
			return err
		}
	}
	nowMs := time.Now().UnixMilli()
	// Mark orphaned waiting/reviewing batches cancelled and active goals paused after restart recovery.
	_, _ = s.db.Exec(`UPDATE group_delegation_batches SET status='cancelled', updated_at=?
		WHERE status IN ('waiting','reviewing')
		  AND NOT EXISTS (
			SELECT 1 FROM group_delegation_items i
			JOIN group_dispatches d ON d.id = i.dispatch_id
			WHERE i.batch_id = group_delegation_batches.id
			  AND i.dispatch_id != ''
			  AND d.status IN ('queued','delivering','working','permission')
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM group_delegation_items i
			WHERE i.batch_id = group_delegation_batches.id
			  AND i.task_id != ''
			  AND i.item_status = ''
		  )`, nowMs)
	_, _ = s.db.Exec(`UPDATE group_goals SET status='paused', updated_at=?
		WHERE status = 'active'
		  AND NOT EXISTS (
			SELECT 1 FROM group_dispatches d
			JOIN group_messages m ON m.code = d.trigger_msg_code AND m.group_id = d.group_id
			WHERE d.group_id = group_goals.group_id
			  AND m.round_seq = group_goals.round_seq
			  AND d.status IN ('queued','delivering','working','permission')
		  )
		  AND NOT EXISTS (
			SELECT 1 FROM group_delegation_batches b
			JOIN group_delegation_items i ON i.batch_id = b.id
			WHERE b.group_id = group_goals.group_id
			  AND b.round_seq = group_goals.round_seq
			  AND i.task_id != ''
			  AND i.item_status = ''
		  )`, nowMs)
	return nil
}

func scanGroup(row interface{ Scan(...any) error }) (Group, error) {
	var g Group
	var policyRaw, pendingRaw []byte
	var pausedInt, archivedInt int
	var createdMs, updatedMs int64
	if err := row.Scan(
		&g.ID, &g.Name, &g.Topic, &g.WorkspaceID, &policyRaw,
		&g.LoopGuard.ConsecutiveHops, &pausedInt, &g.LoopGuard.PauseReason, &pendingRaw,
		&archivedInt, &createdMs, &updatedMs,
	); err != nil {
		return Group{}, err
	}
	g.LoopGuard.Paused = pausedInt != 0
	g.Archived = archivedInt != 0
	g.CreatedAt = time.UnixMilli(createdMs)
	g.UpdatedAt = time.UnixMilli(updatedMs)
	g.Policy = DefaultPolicy()
	if len(policyRaw) > 0 {
		_ = json.Unmarshal(policyRaw, &g.Policy)
		g.Policy = g.Policy.Normalize()
	}
	if len(pendingRaw) > 0 {
		_ = json.Unmarshal(pendingRaw, &g.LoopGuard.Pending)
	}
	return g, nil
}

const groupSelectCols = `id, name, topic, workspace_id, policy_json,
	consecutive_hops, loop_paused, loop_pause_reason, pending_json,
	archived, created_at, updated_at`

func (s *Store) getGroupLocked(tx *sql.Tx, ref string) (Group, error) {
	r := strings.TrimSpace(ref)
	if r == "" {
		return Group{}, ErrGroupNotFound
	}
	normName := NormalizeGroupName(r)
	var row *sql.Row
	if tx != nil {
		row = tx.QueryRow(`SELECT `+groupSelectCols+` FROM groups WHERE id = ? OR name = ? LIMIT 1`, r, normName)
	} else {
		row = s.db.QueryRow(`SELECT `+groupSelectCols+` FROM groups WHERE id = ? OR name = ? LIMIT 1`, r, normName)
	}
	g, err := scanGroup(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Group{}, ErrGroupNotFound
	}
	return g, err
}

// CreateGroup creates a new group channel.
func (s *Store) CreateGroup(name, topic string, workspaceID int, policy GroupPolicy) (Group, error) {
	normName := NormalizeGroupName(name)
	if !ValidGroupName(normName) {
		return Group{}, fmt.Errorf("invalid group name %q (use letters, digits, '.', '_', '-')", name)
	}
	topic = strings.TrimSpace(topic)
	if len(topic) > MaxTopicBytes {
		topic = strings.ToValidUTF8(topic[:MaxTopicBytes], "")
	}
	policy = policy.Normalize()
	now := time.Now()
	nowMs := now.UnixMilli()
	g := Group{
		ID:          NewGroupID(),
		Name:        normName,
		Topic:       topic,
		WorkspaceID: workspaceID,
		Policy:      policy,
		CreatedAt:   now,
		UpdatedAt:   now,
	}

	s.mu.Lock()
	defer s.mu.Unlock()
	_, err := s.db.Exec(
		`INSERT INTO groups (`+groupSelectCols+`) VALUES (?, ?, ?, ?, ?, 0, 0, '', '[]', 0, ?, ?)`,
		g.ID, g.Name, g.Topic, g.WorkspaceID, marshalJSONOr(g.Policy, "{}"), nowMs, nowMs,
	)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			return Group{}, ErrGroupNameTaken
		}
		return Group{}, err
	}
	s.bumpVersion()
	return g, nil
}

// EnsureDefaultGroup returns the existing "general" group (or first non-archived group),
// creating "general" if no groups exist yet.
func (s *Store) EnsureDefaultGroup(workspaceID int) (Group, error) {
	groups, err := s.ListGroups()
	if err != nil {
		return Group{}, err
	}
	for _, g := range groups {
		if g.Name == DefaultGroupName {
			return g, nil
		}
	}
	if len(groups) > 0 {
		return groups[0], nil
	}
	g, err := s.CreateGroup(DefaultGroupName, "Default agent group channel", workspaceID, DefaultPolicy())
	if errors.Is(err, ErrGroupNameTaken) {
		existing, gerr := s.GetGroup(DefaultGroupName)
		if gerr == nil && !existing.Archived {
			return existing, nil
		}
		for i := 2; i < 1000; i++ {
			candidate := fmt.Sprintf("%s-%d", DefaultGroupName, i)
			alt, aerr := s.CreateGroup(candidate, "Default agent group channel", workspaceID, DefaultPolicy())
			if aerr == nil {
				return alt, nil
			}
			if !errors.Is(aerr, ErrGroupNameTaken) {
				return Group{}, aerr
			}
			if existingAlt, egerr := s.GetGroup(candidate); egerr == nil && !existingAlt.Archived {
				return existingAlt, nil
			}
		}
	}
	return g, err
}

// ListGroups returns all non-archived groups with member and message counts.
func (s *Store) ListGroups() ([]Group, error) {
	return s.ListGroupsWithOptions(false)
}

// GetGroup retrieves a group by ID or name slug.
func (s *Store) GetGroup(ref string) (Group, error) {
	s.closeMu.RLock()
	defer s.closeMu.RUnlock()
	if s.closed {
		return Group{}, errors.New("group store is closed")
	}
	tx, err := s.beginReadTx()
	if err != nil {
		return Group{}, err
	}
	defer func() { _ = tx.Rollback() }()
	g, err := s.getGroupLocked(tx, ref)
	if err != nil {
		return Group{}, err
	}
	_ = tx.QueryRow(`SELECT COUNT(*) FROM group_members WHERE group_id = ?`, g.ID).Scan(&g.MemberCount)
	_ = tx.QueryRow(`SELECT COUNT(*) FROM group_messages WHERE group_id = ?`, g.ID).Scan(&g.MsgCount)
	return g, nil
}

// UpdateGroupTopic updates a group's topic.
func (s *Store) UpdateGroupTopic(ref, topic string) (Group, error) {
	topic = strings.TrimSpace(topic)
	if len(topic) > MaxTopicBytes {
		topic = strings.ToValidUTF8(topic[:MaxTopicBytes], "")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, ref)
	if err != nil {
		return Group{}, err
	}
	if g.Archived {
		return Group{}, ErrGroupArchived
	}
	now := time.Now()
	if _, err := s.db.Exec(`UPDATE groups SET topic = ?, updated_at = ? WHERE id = ?`, topic, now.UnixMilli(), g.ID); err != nil {
		return Group{}, err
	}
	g.Topic = topic
	g.UpdatedAt = now
	s.bumpVersion()
	return g, nil
}

// UpdateGroupPolicy updates a group's routing and Loop Guard policy.
func (s *Store) UpdateGroupPolicy(ref string, policy GroupPolicy) (Group, error) {
	policy = policy.Normalize()
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, ref)
	if err != nil {
		return Group{}, err
	}
	if g.Archived {
		return Group{}, ErrGroupArchived
	}
	now := time.Now()
	if _, err := s.db.Exec(`UPDATE groups SET policy_json = ?, updated_at = ? WHERE id = ?`, marshalJSONOr(policy, "{}"), now.UnixMilli(), g.ID); err != nil {
		return Group{}, err
	}
	g.Policy = policy
	g.UpdatedAt = now
	s.bumpVersion()
	return g, nil
}

// DeleteGroup permanently deletes a group and cascades members, messages, and dispatches.
func (s *Store) DeleteGroup(ref string) (Group, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	g, err := s.getGroupLocked(nil, ref)
	if err != nil {
		return Group{}, err
	}
	if _, err := s.db.Exec(`DELETE FROM groups WHERE id = ?`, g.ID); err != nil {
		return Group{}, err
	}
	s.bumpVersion()
	return g, nil
}

const (
	memberStopKeep memberStopMode = iota
	memberStopDetach
	memberStopRemove
)
