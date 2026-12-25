package orchestration

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	_ "modernc.org/sqlite"
)

type Store struct {
	db     *sql.DB
	readDB *sql.DB
	mu     sync.RWMutex
	path   string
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

func (s *Store) readPool() *sql.DB {
	if s.readDB != nil {
		return s.readDB
	}
	return s.db
}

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
		RawQuery: "_txlock=immediate&_pragma=busy_timeout(5000)&_pragma=journal_mode(WAL)",
	}
	return u.String()
}

// OpenReadOnly opens an existing orchestration SQLite database strictly in
// read-only mode (no O_CREATE/O_RDWR, no WAL creation, no DDL migration).
// Intended for diagnostics and startup inspection.
func OpenReadOnly(path string) (*Store, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	rdb, err := sql.Open("sqlite", sqliteReadDSN(path))
	if err != nil {
		return nil, err
	}
	rdb.SetMaxOpenConns(2)
	return &Store{db: rdb, readDB: rdb, path: path}, nil
}

func Open(path string) (*Store, error) {
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return nil, err
	}
	f.Close()
	db, err := sql.Open("sqlite", sqliteDSN(path))
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	if err = migrateOrchestrationDB(db); err != nil {
		db.Close()
		return nil, err
	}
	var readDB *sql.DB
	if rdb, rerr := sql.Open("sqlite", sqliteReadDSN(path)); rerr == nil {
		rdb.SetMaxOpenConns(4)
		readDB = rdb
	}
	return &Store{db: db, readDB: readDB, path: path}, nil
}

func isSQLiteBusyError(err error) bool {
	if err == nil {
		return false
	}
	msg := strings.ToLower(err.Error())
	return strings.Contains(msg, "sqlite_busy") || strings.Contains(msg, "database is locked") || strings.Contains(msg, "database is busy")
}

func beginImmediateWithRetry(db *sql.DB) (*sql.Tx, error) {
	var err error
	for attempt := 0; attempt < 20; attempt++ {
		var tx *sql.Tx
		tx, err = db.Begin()
		if err == nil {
			return tx, nil
		}
		if !isSQLiteBusyError(err) {
			return nil, err
		}
		time.Sleep(time.Duration(attempt+1) * 15 * time.Millisecond)
	}
	return nil, err
}

func migrateOrchestrationDB(db *sql.DB) error {
	if _, err := db.Exec(`PRAGMA busy_timeout=5000`); err != nil && !isSQLiteBusyError(err) {
		return err
	}
	// Run version detection, table_info inspection, and all DDL inside a single
	// IMMEDIATE write transaction (sqliteDSN sets _txlock=immediate) so concurrent
	// openers serialize migrations instead of racing ALTER TABLE.
	tx, err := beginImmediateWithRetry(db)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()

	var version int
	if err := tx.QueryRow("PRAGMA user_version").Scan(&version); err != nil || version > 4 {
		return fmt.Errorf("unsupported orchestration database version %d (%v)", version, err)
	}
	if _, err := tx.Exec(`
		CREATE TABLE IF NOT EXISTS runs(id TEXT PRIMARY KEY,body BLOB NOT NULL,status TEXT NOT NULL DEFAULT '');
		CREATE INDEX IF NOT EXISTS runs_status ON runs(json_extract(CAST(body AS TEXT), '$.status'));
		CREATE TABLE IF NOT EXISTS requests(id TEXT PRIMARY KEY,hash BLOB,response BLOB);
		CREATE TABLE IF NOT EXISTS events(seq INTEGER PRIMARY KEY,run TEXT,kind TEXT,detail TEXT,stamp INTEGER);
		CREATE TABLE IF NOT EXISTS schedules(id TEXT PRIMARY KEY, interval_ns INTEGER,due INTEGER,spec BLOB);
		CREATE TABLE IF NOT EXISTS notices(seq INTEGER PRIMARY KEY,run TEXT,pane TEXT,body TEXT,due INTEGER,state TEXT);
		CREATE INDEX IF NOT EXISTS notices_state ON notices(state,seq);
	`); err != nil {
		return err
	}
	if version < 2 {
		if _, err := tx.Exec(`
			ALTER TABLE notices ADD COLUMN batch TEXT NOT NULL DEFAULT '';
			CREATE INDEX notices_batch ON notices(batch);
			CREATE TABLE run_refs(kind TEXT,ref TEXT,run TEXT,PRIMARY KEY(kind,ref,run)) WITHOUT ROWID;
			INSERT OR IGNORE INTO run_refs
			SELECT j.key,j.value,r.id FROM runs r,json_tree(CAST(r.body AS TEXT)) j
			WHERE j.key IN ('taskId','dispatchId','workerId','gateId','paneUid');
		`); err != nil {
			return err
		}
	}
	if version < 3 {
		if _, err := tx.Exec(`
			INSERT OR IGNORE INTO run_refs
			SELECT j.key,j.value,r.id FROM runs r,json_tree(CAST(r.body AS TEXT)) j
			WHERE j.key = 'sourceGroupId' AND j.value != '';
		`); err != nil {
			return err
		}
	}
	if version < 4 {
		if version > 0 {
			hasRunsStatus := false
			rows, qerr := tx.Query(`PRAGMA table_info(runs)`)
			if qerr != nil {
				return qerr
			}
			for rows.Next() {
				var cid, notnull, pk int
				var name, ctype string
				var dflt sql.NullString
				if err := rows.Scan(&cid, &name, &ctype, &notnull, &dflt, &pk); err != nil {
					_ = rows.Close()
					return err
				}
				if name == "status" {
					hasRunsStatus = true
				}
			}
			rerr := rows.Err()
			_ = rows.Close()
			if rerr != nil {
				return rerr
			}
			if !hasRunsStatus {
				if _, err := tx.Exec(`ALTER TABLE runs ADD COLUMN status TEXT NOT NULL DEFAULT ''`); err != nil {
					return err
				}
			}
			if _, err := tx.Exec(`UPDATE runs SET status = COALESCE(json_extract(CAST(body AS TEXT), '$.status'), '')`); err != nil {
				return err
			}
		}
		if _, err := tx.Exec(`CREATE INDEX IF NOT EXISTS runs_status_col ON runs(status)`); err != nil {
			return err
		}
		if _, err := tx.Exec(`PRAGMA user_version = 4`); err != nil {
			return err
		}
	}
	return tx.Commit()
}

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
	var err error
	if s.readDB != nil {
		err = errors.Join(s.readDB.Close(), s.db.Close())
	} else {
		err = s.db.Close()
	}
	waitDBPoolsDrained(s.readDB, s.db)
	return err
}
func load(tx *sql.Tx, where string, args ...any) ([]*Run, error) {
	rows, err := tx.Query("SELECT body FROM runs "+where+" ORDER BY rowid DESC", args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var runs []*Run
	for rows.Next() {
		var b []byte
		var r Run
		if err = rows.Scan(&b); err != nil {
			return nil, err
		}
		if err = json.Unmarshal(b, &r); err != nil {
			return nil, err
		}
		runs = append(runs, &r)
	}
	return runs, rows.Err()
}

func save(tx *sql.Tx, r *Run, kind, detail string) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO runs(id,body,status) VALUES(?,?,?) ON CONFLICT(id) DO UPDATE SET body=excluded.body, status=excluded.status", r.ID, b, r.Status); err != nil {
		return err
	}
	// Task, dispatch, gate, pane, and source-group identities are append-only,
	// including retries. Extract them directly in Go instead of json_tree scanning.
	type refPair struct{ kind, ref string }
	var refs []refPair
	seen := make(map[refPair]struct{})
	addRef := func(kind, ref string) {
		if ref == "" {
			return
		}
		p := refPair{kind: kind, ref: ref}
		if _, ok := seen[p]; !ok {
			seen[p] = struct{}{}
			refs = append(refs, p)
		}
	}
	for _, t := range r.Tasks {
		addRef("taskId", t.ID)
		addRef("sourceGroupId", t.SourceGroupID)
		for _, a := range t.Attempts {
			addRef("dispatchId", a.ID)
			addRef("workerId", a.Worker)
			addRef("paneUid", a.Pane)
		}
		for _, g := range t.Gates {
			addRef("gateId", g.ID)
		}
	}
	if len(refs) > 0 {
		stmt, perr := tx.Prepare(`INSERT OR IGNORE INTO run_refs(kind,ref,run) VALUES(?,?,?)`)
		if perr != nil {
			return perr
		}
		defer stmt.Close()
		for _, p := range refs {
			if _, err = stmt.Exec(p.kind, p.ref, r.ID); err != nil {
				return err
			}
		}
	}
	_, err = tx.Exec("INSERT INTO events(run,kind,detail,stamp) VALUES(?,?,?,?)", r.ID, kind, detail, time.Now().UnixMilli())
	return err
}

func notify(tx *sql.Tx, r *Run, pane, msg string, delay time.Duration) error {
	if pane == "" {
		return nil
	}
	_, err := tx.Exec("INSERT INTO notices(run,pane,body,due,state) VALUES(?,?,?,?,'pending')", r.ID, pane, msg, time.Now().Add(delay).UnixMilli())
	return err
}

func (s *Store) Recover() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	runs, err := load(tx, activeRuns)
	if err != nil {
		return err
	}
	for _, r := range runs {
		dirty := false
		for _, t := range r.Tasks {
			d := t.Current()
			if d != nil && (d.Status == "running" || d.Status == "dispatching" || d.Status == "blocked") {
				t.Status, d.Status, t.Reason = "unknown", "unknown", "daemon restarted; verify worker before retry"
				if err = notify(tx, r, r.Coordinator, t.ID+" "+t.Reason, 0); err != nil {
					return err
				}
				dirty = true
			}
		}
		if dirty {
			r.Schedule("")
			if err = save(tx, r, "recovery", "unconfirmed workers marked unknown"); err != nil {
				return err
			}
		}
	}
	return tx.Commit()
}

func (s *Store) RecordIntegration(id, root, reason string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var raw []byte
	var r Run
	if err = tx.QueryRow("SELECT body FROM runs WHERE id=?", id).Scan(&raw); err != nil {
		return err
	}
	if err = json.Unmarshal(raw, &r); err != nil {
		return err
	}
	r.Integration, r.Conflict = root, reason
	if err = save(tx, &r, "run.integrate", root+" "+reason); err != nil {
		return err
	}
	return tx.Commit()
}

const activeRuns = "WHERE status IN ('running','blocked')"
