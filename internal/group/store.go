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

const schemaVersion = 11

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

	var ver int
	if err := db.QueryRow("PRAGMA user_version").Scan(&ver); err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("read group database version: %w", err)
	}
	if ver > schemaVersion {
		_ = db.Close()
		return nil, fmt.Errorf("unsupported group database version %d (this build supports up to %d); upgrade Dodo", ver, schemaVersion)
	}

	_, err = db.Exec(`PRAGMA journal_mode=WAL;
PRAGMA busy_timeout=5000;
PRAGMA foreign_keys=ON;
BEGIN IMMEDIATE;
CREATE TABLE IF NOT EXISTS groups (
    id                TEXT PRIMARY KEY,
    name              TEXT NOT NULL UNIQUE,
    topic             TEXT NOT NULL DEFAULT '',
    workspace_id      INTEGER NOT NULL DEFAULT 0,
    policy_json       BLOB NOT NULL,
    consecutive_hops  INTEGER NOT NULL DEFAULT 0,
    loop_paused       INTEGER NOT NULL DEFAULT 0,
    loop_pause_reason TEXT NOT NULL DEFAULT '',
    pending_json      BLOB NOT NULL DEFAULT '[]',
    archived          INTEGER NOT NULL DEFAULT 0,
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL
);

CREATE TABLE IF NOT EXISTS group_members (
    id                TEXT PRIMARY KEY,
    group_id          TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    alias             TEXT NOT NULL,
    agent_id          TEXT NOT NULL,
    display_name      TEXT NOT NULL,
    role              TEXT NOT NULL DEFAULT '',
    source            TEXT NOT NULL,
    pane_uid          TEXT NOT NULL DEFAULT '',
    workspace_uid     TEXT NOT NULL DEFAULT '',
    worktree_mode     TEXT NOT NULL DEFAULT 'shared',
    managed_hidden    INTEGER NOT NULL DEFAULT 1,
    provider_override TEXT NOT NULL DEFAULT '',
    model_override    TEXT NOT NULL DEFAULT '',
    reasoning_effort  TEXT NOT NULL DEFAULT '',
    privilege_mode    TEXT NOT NULL DEFAULT '',
    is_admin          INTEGER NOT NULL DEFAULT 0,
    skip_history      INTEGER NOT NULL DEFAULT 0,
    last_seen_seq     INTEGER NOT NULL DEFAULT 0,
    joined_at         INTEGER NOT NULL,
    UNIQUE(group_id, alias)
);
CREATE INDEX IF NOT EXISTS idx_group_members_pane ON group_members(pane_uid);

CREATE TABLE IF NOT EXISTS group_member_memory (
    member_id      TEXT PRIMARY KEY REFERENCES group_members(id) ON DELETE CASCADE,
    joined_seq     INTEGER NOT NULL,
    native_session TEXT NOT NULL DEFAULT ''
);

CREATE TABLE IF NOT EXISTS group_messages (
    seq              INTEGER PRIMARY KEY AUTOINCREMENT,
    code             TEXT NOT NULL UNIQUE,
    group_id         TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    group_seq        INTEGER NOT NULL,
    sender_type      TEXT NOT NULL,
    sender_alias     TEXT NOT NULL,
    sender_agent_id  TEXT NOT NULL DEFAULT '',
    sender_pane_uid  TEXT NOT NULL DEFAULT '',
    reply_to_seq     INTEGER NOT NULL DEFAULT 0,
    reply_to_code    TEXT NOT NULL DEFAULT '',
    mentions_json    BLOB NOT NULL DEFAULT '[]',
    attachments_json BLOB NOT NULL DEFAULT '[]',
    body             TEXT NOT NULL,
    capture_source   TEXT NOT NULL,
    hop_depth        INTEGER NOT NULL DEFAULT 0,
    created_at       INTEGER NOT NULL,
    UNIQUE(group_id, group_seq)
);
CREATE INDEX IF NOT EXISTS idx_group_messages_group ON group_messages(group_id, group_seq);

CREATE TABLE IF NOT EXISTS group_dispatches (
    id               TEXT PRIMARY KEY,
    group_id         TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
    trigger_msg_seq  INTEGER NOT NULL,
    trigger_msg_code TEXT NOT NULL,
    member_id        TEXT NOT NULL,
    member_alias     TEXT NOT NULL,
    pane_uid         TEXT NOT NULL,
    status           TEXT NOT NULL,
    hop_depth        INTEGER NOT NULL DEFAULT 0,
    reply_msg_seq    INTEGER NOT NULL DEFAULT 0,
    capture_source   TEXT NOT NULL DEFAULT '',
    error_text       TEXT NOT NULL DEFAULT '',
    created_at       INTEGER NOT NULL,
    started_at       INTEGER NOT NULL DEFAULT 0,
    finished_at      INTEGER NOT NULL DEFAULT 0
);
CREATE INDEX IF NOT EXISTS idx_group_dispatches_active ON group_dispatches(group_id, status);
CREATE INDEX IF NOT EXISTS idx_group_dispatches_trigger ON group_dispatches(group_id, trigger_msg_seq);
CREATE TABLE IF NOT EXISTS group_dispatch_state (
    dispatch_id TEXT PRIMARY KEY REFERENCES group_dispatches(id) ON DELETE CASCADE,
    owner TEXT NOT NULL,
    pid INTEGER NOT NULL,
    hop_limit INTEGER NOT NULL
);
`)
	if err == nil {
		err = db.QueryRow("PRAGMA user_version").Scan(&ver)
	}
	if err == nil && ver < 2 {
		_, err = db.Exec(`ALTER TABLE group_messages ADD COLUMN round_seq INTEGER NOT NULL DEFAULT 0;
ALTER TABLE group_messages ADD COLUMN intent TEXT NOT NULL DEFAULT '';
CREATE INDEX idx_group_round ON group_messages(group_id,round_seq,group_seq);
CREATE INDEX idx_group_parent ON group_messages(group_id,reply_to_seq);
WITH RECURSIVE tree(code,group_id,group_seq,root) AS (
 SELECT code,group_id,group_seq,group_seq FROM group_messages WHERE reply_to_seq=0
 UNION ALL SELECT m.code,m.group_id,m.group_seq,t.root FROM group_messages m JOIN tree t
 ON m.group_id=t.group_id AND m.reply_to_seq=t.group_seq AND m.group_seq>t.group_seq
)
UPDATE group_messages SET round_seq=COALESCE((SELECT root FROM tree WHERE tree.code=group_messages.code),group_seq);
PRAGMA user_version=2;`)
	}
	if err == nil && ver < 3 {
		// Existing rounds inherit the current policy once. Old pending aliases
		// have no verifiable identity and must never be routed to new members.
		_, err = db.Exec(`CREATE TABLE IF NOT EXISTS group_round_policy (
			root_code TEXT PRIMARY KEY REFERENCES group_messages(code) ON DELETE CASCADE,
			policy_json BLOB NOT NULL
		);
		INSERT OR IGNORE INTO group_round_policy SELECT m.code,g.policy_json
			FROM group_messages m JOIN groups g ON g.id=m.group_id WHERE m.group_seq=m.round_seq;
		UPDATE groups SET loop_pause_reason='Legacy handoff without member IDs. Stop this round and resend.',
			pending_json=(SELECT json_group_array(json_set(x.value,
				'$.roundSeq', m.round_seq, '$.targets', json('[]'),
				'$.reason', 'Legacy handoff without member IDs. Stop this round and resend.'))
				FROM json_each(CAST(groups.pending_json AS TEXT)) x
				LEFT JOIN group_messages m ON m.group_id=groups.id AND m.code=json_extract(x.value,'$.triggerMsgCode'))
			WHERE loop_paused=1;
		PRAGMA user_version=3;`)
	}
	if err == nil && ver < 4 {
		// A database restored with an older user_version may already have the column.
		var hasCol bool
		err = db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('group_members')
			WHERE name = 'reasoning_effort')`).Scan(&hasCol)
		if err == nil && !hasCol {
			_, err = db.Exec(`ALTER TABLE group_members ADD COLUMN reasoning_effort TEXT NOT NULL DEFAULT ''`)
		}
		if err == nil {
			_, err = db.Exec(`PRAGMA user_version=4`)
		}
	}
	if err == nil && ver < 5 {
		// Legacy sessions inherit the CLI policy until explicitly edited.
		var exists bool
		err = db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('group_members') WHERE name='privilege_mode')`).Scan(&exists)
		if err == nil && !exists {
			_, err = db.Exec(`ALTER TABLE group_members ADD COLUMN privilege_mode TEXT NOT NULL DEFAULT ''`)
		}
		if err == nil {
			_, err = db.Exec(`PRAGMA user_version=5`)
		}
	}
	if err == nil && ver < 6 {
		var exists bool
		err = db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('group_members') WHERE name='is_admin')`).Scan(&exists)
		if err == nil && !exists {
			_, err = db.Exec(`ALTER TABLE group_members ADD COLUMN is_admin INTEGER NOT NULL DEFAULT 0`)
		}
		if err == nil {
			_, err = db.Exec(`PRAGMA user_version=6`)
		}
	}
	if err == nil && ver < 7 {
		_, err = db.Exec(`CREATE TABLE IF NOT EXISTS group_trigger_claims (
			trigger_msg_code TEXT PRIMARY KEY REFERENCES group_messages(code) ON DELETE CASCADE,
			group_id         TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
			dispatch_id      TEXT NOT NULL REFERENCES group_dispatches(id) ON DELETE CASCADE,
			member_id        TEXT NOT NULL,
			member_alias     TEXT NOT NULL,
			claimed_at       INTEGER NOT NULL
		);
		PRAGMA user_version=7;`)
	}
	if err == nil && ver < 8 {
		_, err = db.Exec(`CREATE TABLE IF NOT EXISTS group_delegation_batches (
			id                      TEXT PRIMARY KEY,
			group_id                TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
			round_seq               INTEGER NOT NULL,
			parent_batch_id         TEXT NOT NULL DEFAULT '',
			coordinator_member_id   TEXT NOT NULL,
			coordinator_alias       TEXT NOT NULL,
			coordinator_pane_uid    TEXT NOT NULL DEFAULT '',
			coordinator_dispatch_id TEXT NOT NULL DEFAULT '',
			trigger_msg_code        TEXT NOT NULL,
			wave                    INTEGER NOT NULL DEFAULT 1,
			max_waves               INTEGER NOT NULL DEFAULT 3,
			status                  TEXT NOT NULL DEFAULT 'waiting',
			callback_msg_code       TEXT NOT NULL DEFAULT '',
			callback_dispatch_id    TEXT NOT NULL DEFAULT '',
			created_at              INTEGER NOT NULL,
			updated_at              INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_group_del_batches_round ON group_delegation_batches(group_id, round_seq, status);

		CREATE TABLE IF NOT EXISTS group_delegation_items (
			batch_id        TEXT NOT NULL REFERENCES group_delegation_batches(id) ON DELETE CASCADE,
			dispatch_id     TEXT NOT NULL DEFAULT '',
			task_id         TEXT NOT NULL DEFAULT '',
			member_id       TEXT NOT NULL DEFAULT '',
			member_alias    TEXT NOT NULL DEFAULT '',
			item_status     TEXT NOT NULL DEFAULT '',
			result_msg_code TEXT NOT NULL DEFAULT '',
			PRIMARY KEY (batch_id, dispatch_id, task_id)
		);
		CREATE INDEX IF NOT EXISTS idx_group_del_items_dispatch ON group_delegation_items(dispatch_id);
		CREATE INDEX IF NOT EXISTS idx_group_del_items_task ON group_delegation_items(task_id);

		CREATE TABLE IF NOT EXISTS group_goals (
			root_code             TEXT PRIMARY KEY REFERENCES group_messages(code) ON DELETE CASCADE,
			group_id              TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
			round_seq             INTEGER NOT NULL,
			coordinator_member_id TEXT NOT NULL,
			coordinator_alias     TEXT NOT NULL,
			objective             TEXT NOT NULL,
			max_waves             INTEGER NOT NULL DEFAULT 6,
			current_wave          INTEGER NOT NULL DEFAULT 0,
			status                TEXT NOT NULL DEFAULT 'active',
			summary               TEXT NOT NULL DEFAULT '',
			created_at            INTEGER NOT NULL,
			updated_at            INTEGER NOT NULL
		);
		CREATE INDEX IF NOT EXISTS idx_group_goals_group ON group_goals(group_id, status);
		PRAGMA user_version=8;`)
	}
	if err == nil && ver < 9 {
		_, err = db.Exec(`CREATE INDEX IF NOT EXISTS idx_group_dispatches_trigger_code ON group_dispatches(group_id, trigger_msg_code);
		CREATE INDEX IF NOT EXISTS idx_group_dispatches_pane_status ON group_dispatches(pane_uid, status);
		PRAGMA user_version=9;`)
	}
	if err == nil && ver < 10 {
		var exists bool
		err = db.QueryRow(`SELECT EXISTS(SELECT 1 FROM pragma_table_info('group_members') WHERE name='skip_history')`).Scan(&exists)
		if err == nil && !exists {
			_, err = db.Exec(`ALTER TABLE group_members ADD COLUMN skip_history INTEGER NOT NULL DEFAULT 0`)
		}
		if err == nil {
			_, err = db.Exec(`PRAGMA user_version=10`)
		}
	}
	if err == nil && ver < 11 {
		_, err = db.Exec(`CREATE TABLE IF NOT EXISTS group_decision_supersedes (
			decision_code   TEXT NOT NULL REFERENCES group_messages(code) ON DELETE CASCADE,
			supersedes_code TEXT NOT NULL REFERENCES group_messages(code) ON DELETE CASCADE,
			group_id        TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
			created_at      INTEGER NOT NULL,
			PRIMARY KEY (decision_code, supersedes_code)
		);
		CREATE INDEX IF NOT EXISTS idx_group_dec_sup_target ON group_decision_supersedes(group_id, supersedes_code);

		CREATE TABLE IF NOT EXISTS group_round_summaries (
			group_id     TEXT NOT NULL REFERENCES groups(id) ON DELETE CASCADE,
			round_seq    INTEGER NOT NULL,
			source       TEXT NOT NULL DEFAULT 'auto',
			summary_text TEXT NOT NULL,
			source_code  TEXT NOT NULL DEFAULT '',
			updated_at   INTEGER NOT NULL,
			PRIMARY KEY (group_id, round_seq)
		);
		CREATE INDEX IF NOT EXISTS idx_group_round_summaries_group ON group_round_summaries(group_id, round_seq DESC);

		PRAGMA user_version=11;`)
	}
	if err == nil {
		_, err = db.Exec("COMMIT")
	} else {
		_, _ = db.Exec("ROLLBACK")
	}
	if err != nil {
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
