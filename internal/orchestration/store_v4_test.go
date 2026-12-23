package orchestration

import (
	"context"
	"database/sql"
	"encoding/json"
	"path/filepath"
	"strings"
	"sync"
	"testing"
)

func TestV3ToV4StatusColumnMigrationAndConcurrentReads(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "orch.db")

	// Seed a v3 SQLite database (no runs.status column).
	rawDB, err := sql.Open("sqlite", sqliteDSN(dbPath))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := rawDB.Exec(`
		CREATE TABLE runs(id TEXT PRIMARY KEY, body BLOB NOT NULL);
		CREATE INDEX runs_status ON runs(json_extract(CAST(body AS TEXT), '$.status'));
		CREATE TABLE requests(id TEXT PRIMARY KEY, hash BLOB, response BLOB);
		CREATE TABLE events(seq INTEGER PRIMARY KEY, run TEXT, kind TEXT, detail TEXT, stamp INTEGER);
		CREATE TABLE schedules(id TEXT PRIMARY KEY, interval_ns INTEGER, due INTEGER, spec BLOB);
		CREATE TABLE notices(seq INTEGER PRIMARY KEY, run TEXT, pane TEXT, body TEXT, due INTEGER, state TEXT);
		ALTER TABLE notices ADD COLUMN batch TEXT NOT NULL DEFAULT '';
		CREATE INDEX notices_batch ON notices(batch);
		CREATE INDEX notices_state ON notices(state, seq);
		CREATE TABLE run_refs(kind TEXT, ref TEXT, run TEXT, PRIMARY KEY(kind, ref, run)) WITHOUT ROWID;
		PRAGMA user_version = 3;
	`); err != nil {
		rawDB.Close()
		t.Fatal(err)
	}
	runBody, _ := json.Marshal(Run{ID: "run_legacy", Title: "legacy", Status: "running"})
	if _, err := rawDB.Exec(`INSERT INTO runs(id, body) VALUES(?, ?)`, "run_legacy", runBody); err != nil {
		rawDB.Close()
		t.Fatal(err)
	}
	if err := rawDB.Close(); err != nil {
		t.Fatal(err)
	}

	st, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open v4 migration failed: %v", err)
	}
	defer st.Close()

	var status string
	if err := st.db.QueryRow(`SELECT status FROM runs WHERE id = 'run_legacy'`).Scan(&status); err != nil {
		t.Fatalf("read migrated status column: %v", err)
	}
	if status != "running" {
		t.Fatalf("migrated status = %q, want running", status)
	}

	// Verify activeRuns query uses runs_status_col index.
	rows, err := st.readPool().Query(`EXPLAIN QUERY PLAN SELECT body FROM runs ` + activeRuns)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var plan strings.Builder
	for rows.Next() {
		var id, parent, notused int
		var detail string
		if err := rows.Scan(&id, &parent, &notused, &detail); err != nil {
			t.Fatal(err)
		}
		plan.WriteString(detail)
		plan.WriteByte('\n')
	}
	if !strings.Contains(plan.String(), "runs_status_col") {
		t.Fatalf("expected activeRuns query to use runs_status_col index, got:\n%s", plan.String())
	}

	ctx := context.Background()
	out, err := st.Do(ctx, Request{Op: "run.active"})
	if err != nil || len(out.Runs) != 1 || out.Runs[0].ID != "run_legacy" {
		t.Fatalf("unexpected run.active after migration: %+v err=%v", out.Runs, err)
	}

	// Concurrent readers & writers under -race.
	var wg sync.WaitGroup
	done := make(chan struct{})
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-done:
					return
				default:
					_, _ = st.Do(ctx, Request{Op: "run.active"})
					_, _ = st.Do(ctx, Request{Op: "run.list"})
				}
			}
		}()
	}
	for i := 0; i < 10; i++ {
		if _, err := st.Do(ctx, Request{Op: "run.create", Title: "c", Coordinator: "coord"}); err != nil {
			close(done)
			wg.Wait()
			t.Fatalf("run.create failed: %v", err)
		}
	}
	close(done)
	wg.Wait()
}
