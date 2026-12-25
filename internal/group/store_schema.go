package group

import (
	"database/sql"
	"fmt"
)

const schemaVersion = 11

func migrateGroupDB(db *sql.DB) error {
	var ver int
	if err := db.QueryRow("PRAGMA user_version").Scan(&ver); err != nil {
		return fmt.Errorf("read group database version: %w", err)
	}
	if ver > schemaVersion {
		return fmt.Errorf("unsupported group database version %d (this build supports up to %d); upgrade Dodo", ver, schemaVersion)
	}

	_, err := db.Exec(`PRAGMA journal_mode=WAL;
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
	return err
}
