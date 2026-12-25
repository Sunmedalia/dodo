package orchestration

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"
)

func isReadOnlyOp(op string) bool {
	switch op {
	case "run.active", "run.list", "run.show", "run.events",
		"task.list", "task.show", "worker.list", "gate.list":
		return true
	}
	return false
}

func (s *Store) Do(ctx context.Context, q Request) (Response, error) {
	if q.Op == "run.ack" {
		return Response{}, s.ackNotice(ctx, q.Caller, q.ID)
	}
	original := q
	var out Response
	var tx *sql.Tx
	var err error
	if q.RequestID == "" && isReadOnlyOp(q.Op) {
		s.mu.RLock()
		defer s.mu.RUnlock()
		tx, err = s.readPool().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	} else {
		s.mu.Lock()
		defer s.mu.Unlock()
		tx, err = s.db.BeginTx(ctx, nil)
	}
	if err != nil {
		return out, err
	}
	defer tx.Rollback()
	if q.RequestID != "" {
		data, _ := json.Marshal(q)
		hash := sha256.Sum256(data)
		var old, reply []byte
		err = tx.QueryRow("SELECT hash,response FROM requests WHERE id=?", q.RequestID).Scan(&old, &reply)
		if err == nil {
			if string(old) != string(hash[:]) {
				return out, errors.New("request ID conflict")
			}
			err = json.Unmarshal(reply, &out)
			return out, err
		}
		if !errors.Is(err, sql.ErrNoRows) {
			return out, err
		}
	}
	if q.Op == "run.events" {
		return readEvents(tx, q)
	}
	runs, err := requestRuns(tx, q)
	if err != nil {
		return out, err
	}
	var r *Run
	var t *Task
	var d *Dispatch
	var gate *Gate
	runID := q.Run
	if q.Op == "run.show" {
		runID = firstNonEmpty(q.ID, q.Run)
	}
	if q.Op == "run.show" && runID == "" {
		return out, errors.New("run ID required")
	}
	for _, a := range runs {
		if runID != "" && a.ID != runID {
			continue
		}
		if runID != "" {
			r = a
		}
		switch q.Op {
		case "run.active", "run.list", "run.show":
			out.Runs = append(out.Runs, a)
		case "task.list":
			out.Tasks = append(out.Tasks, a.Tasks...)
		}
		for _, b := range a.Tasks {
			if q.ID != "" && b.ID == q.ID && (q.Op == "task.show" || q.Op == "task.retry") {
				if t != nil {
					return out, errors.New("ambiguous task ID, specify --run")
				}
				r, t = a, b
			}
			for _, g := range b.Gates {
				if q.Op == "gate.list" && g.Resolution == "" {
					out.Gates = append(out.Gates, g)
				}
				if q.Op == "gate.resolve" && g.ID == q.ID {
					r, t, d, gate = a, b, b.Current(), g
				}
			}
			for _, c := range b.Attempts {
				if q.Op == "worker.list" {
					out.Workers = append(out.Workers, c)
				}
				if (q.Op == "worker.stop" && c.Worker == q.ID) || ((q.Op == "worker.done" || q.Op == "task.ask") && q.Dispatch != "" && c.ID == q.Dispatch) {
					r, t, d = a, b, c
				}
			}
		}
	}
	if runID != "" && r == nil {
		return out, errors.New("unknown run")
	}
	switch q.Op {
	case "run.active", "run.list", "run.show", "task.list", "worker.list", "gate.list":
		return out, nil
	case "task.show":
		if t == nil {
			return out, errors.New("unknown task")
		}
		out.Tasks = []*Task{t}
		out.RunID = r.ID
		return out, nil
	case "run.create", "worker.start", "task.create", "workflow.run":
		if q.Op == "task.create" && r == nil {
			return out, errors.New("--run required")
		}
		if q.Op == "workflow.run" && q.Workflow == nil {
			return out, errors.New("workflow required")
		}
		if q.Op == "run.create" || q.Op == "workflow.run" {
			r = nil
		}
		if r == nil {
			if q.Limit == 0 {
				q.Limit = 3
			}
			if q.Limit < 1 || q.Limit > 64 {
				return out, errors.New("max parallel must be 1..64")
			}
			if q.Coordinator == "" {
				q.Coordinator = q.Caller
			}
			r = &Run{ID: ID("run"), Title: q.Title, Coordinator: q.Coordinator, Limit: q.Limit}
		}
		if q.Op == "workflow.run" {
			if err = q.Workflow.Apply(r); err != nil {
				return out, err
			}
		} else if q.Op != "run.create" {
			if q.Op == "worker.start" && r != nil && q.ID != "" && strings.TrimSpace(q.Spec) == "" {
				if existing := r.Task(q.ID); existing != nil {
					if existing.OpenGate() != nil {
						return out, errors.New("resolve gate before starting worker")
					}
					if existing.Status == "running" || existing.Status == "dispatching" {
						return out, errors.New("task already running")
					}
					if existing.Status == "succeeded" {
						return out, errors.New("task already succeeded")
					}
					if q.Agent != "" {
						if !SupportsWorkerAgent(q.Agent) {
							return out, errors.New("unsupported agent")
						}
						existing.Agent = q.Agent
					}
					if q.Worktree != "" {
						existing.Worktree = q.Worktree
					}
					existing.Status, existing.Reason = "pending", ""
					existing.GroupFeedbackPosted, existing.GroupFeedbackStatus = false, ""
					t = existing
				}
			}
			if t == nil {
				t, err = r.AddTask(q)
				if err != nil {
					return out, err
				}
			}
		}
		if r.Title == "" && t != nil {
			r.Title = t.Title
		}
		if err = r.Validate(); err != nil {
			return out, err
		}
	case "task.retry":
		if t == nil || !(t.Status == "failed" || t.Status == "cancelled" || t.Status == "unknown") {
			return out, errors.New("retry requires failed, cancelled or verified unknown task")
		}
		if t.OpenGate() != nil {
			return out, errors.New("resolve gate before retry")
		}
		if q.Agent != "" {
			if !SupportsWorkerAgent(q.Agent) {
				return out, errors.New("unsupported agent")
			}
			t.Agent = q.Agent
		}
		t.Status, t.Reason = "pending", ""
		t.GroupFeedbackPosted, t.GroupFeedbackStatus = false, ""
	case "worker.done", "worker.stop", "task.ask", "gate.resolve":
		if d == nil || t.Current() != d || Terminal(d.Status) {
			if d != nil && q.Op == "worker.done" && d.Pane == q.Caller && q.Caller != "" {
				summary := q.Summary
				if runes := []rune(summary); len(runes) > 200 {
					summary = string(runes[:200])
				}
				detail := fmt.Sprintf("dispatch=%s status=%s req=%s summary=%s", d.ID, q.Status, q.RequestID, summary)
				if _, err = tx.Exec("INSERT INTO events(run,kind,detail,stamp) VALUES(?,?,?,?)", r.ID, "worker.late_report", detail, time.Now().UnixMilli()); err != nil {
					return out, err
				}
				if err = tx.Commit(); err != nil {
					return out, err
				}
			}

			return out, errors.New("no active matching dispatch")
		}
		if (q.Op == "worker.done" || q.Op == "task.ask") && (q.Caller == "" || q.Caller != d.Pane) {
			return out, errors.New("report from wrong worker pane")
		}
		gate, err = applyDispatch(tx, r, t, d, gate, q)
		if err != nil {
			return out, err
		}
	default:
		return out, fmt.Errorf("unsupported operation %q", q.Op)
	}
	r.Schedule(q.RequestID)
	out.RunID = r.ID
	if gate != nil {
		out.Gates = []*Gate{gate}
	}
	if t != nil {
		out.TaskID = t.ID
		out.Tasks = []*Task{t}
		if d == nil {
			d = t.Current()
		}
		if d != nil {
			out.DispatchID = d.ID
			out.WorkerID = d.Worker
		}
	}
	if err = save(tx, r, q.Op, out.TaskID+" "+out.DispatchID); err != nil {
		return out, err
	}
	if err = saveReceipt(tx, original, out); err != nil {
		return out, err
	}
	return out, tx.Commit()
}

func saveReceipt(tx *sql.Tx, q Request, out Response) error {
	if q.RequestID == "" {
		return nil
	}
	data, err := json.Marshal(q)
	if err != nil {
		return err
	}
	hash := sha256.Sum256(data)
	b, err := json.Marshal(out)
	if err != nil {
		return err
	}
	_, err = tx.Exec("INSERT INTO requests VALUES(?,?,?)", q.RequestID, hash[:], b)
	return err
}

func finish(tx *sql.Tx, r *Run, t *Task, d *Dispatch, res Result) error {
	now := time.Now().UTC()
	d.Finished = &now
	d.Result = &res
	d.Status, t.Status, t.Reason = res.Status, res.Status, ""
	for _, g := range t.Gates {
		if g.Resolution == "" {
			g.Resolution = "closed"
		}
	}
	delay := 2 * time.Second
	if res.Status == "failed" {
		delay = 0
		if t.Retries > 0 {
			t.Retries--
			t.Status = "pending"
		}
	}
	return notify(tx, r, r.Coordinator, fmt.Sprintf("%s %s: %.500s", t.ID, res.Status, res.Summary), delay)
}

func readEvents(tx *sql.Tx, q Request) (out Response, err error) {
	runID := firstNonEmpty(strings.TrimSpace(q.ID), strings.TrimSpace(q.Run))
	rows, e := tx.Query("SELECT seq,run,kind,detail,stamp FROM events WHERE seq>? AND (?='' OR run=?) ORDER BY seq LIMIT 500", q.Since, runID, runID)
	if e != nil {
		return out, e
	}
	defer rows.Close()
	for rows.Next() {
		var ev Event
		var ms int64
		if e = rows.Scan(&ev.Seq, &ev.Run, &ev.Type, &ev.Detail, &ms); e != nil {
			return out, e
		}
		ev.Time = time.UnixMilli(ms)
		out.Events = append(out.Events, ev)
	}
	return out, rows.Err()
}

func applyDispatch(tx *sql.Tx, r *Run, t *Task, d *Dispatch, gate *Gate, q Request) (*Gate, error) {
	var err error
	switch q.Op {
	case "worker.done", "worker.stop":
		if q.Op == "worker.stop" {
			q.Status = "cancelled"
		} else if q.Status != "succeeded" && q.Status != "failed" {
			return nil, errors.New("expected succeeded or failed")
		}
		if t.OpenGate() != nil && q.Status == "succeeded" {
			return nil, errors.New("resolve gate first")
		}
		changedPaths := q.ChangedPaths
		if len(changedPaths) == 0 && len(q.AutoChangedPaths) > 0 {
			changedPaths = q.AutoChangedPaths
		}
		err = finish(tx, r, t, d, Result{
			Status:       q.Status,
			Summary:      q.Summary,
			BaseCommit:   firstNonEmpty(q.BaseCommit, firstNonEmpty(q.AutoBaseCommit, d.Base)),
			ChangedPaths: changedPaths,
			TestCommand:  q.TestCommand,
			ExitCode:     q.ExitCode,
			Evidence:     q.Evidence,
			Artifacts:    q.Artifacts,
			Unresolved:   q.Unresolved,
			SelfReported: q.Op == "worker.done",
		})
	case "task.ask":
		if q.Question == "" || d.Status == "blocked" || t.OpenGate() != nil {
			return nil, errors.New("question required or already blocked")
		}
		gate = &Gate{ID: ID("gate"), Question: q.Question, Options: q.Options}
		t.Gates = append(t.Gates, gate)
		t.Status, d.Status, t.Reason = "blocked", "blocked", gate.ID
		err = notify(tx, r, r.Coordinator, gate.ID+" "+q.Question, 0)
	case "gate.resolve":
		if q.Choice == "" || t.OpenGate() != gate {
			return nil, errors.New("invalid gate or choice")
		}
		if len(gate.Options) > 0 {
			var i int
			if _, e := fmt.Sscan(q.Choice, &i); e != nil || i < 1 || i > len(gate.Options) {
				return nil, errors.New("choice must be a 1-based option number")
			}
			q.Choice = gate.Options[i-1]
		}
		gate.Resolution = q.Choice
		if d.Status == "unknown" {
			err = notify(tx, r, r.Coordinator, gate.ID+" resolved; verify worker before retry", 0)
		} else {
			t.Status, d.Status, t.Reason = "running", "running", ""
			err = notify(tx, r, d.Pane, gate.ID+" resolved: "+q.Choice, 0)
		}
	}

	return gate, err
}

func referencedRuns(tx *sql.Tx, kind, id string) ([]*Run, error) {
	return load(tx, "WHERE id IN (SELECT run FROM run_refs WHERE kind=? AND ref=?)", kind, id)
}

// Restrict decoding to the requested run or matching IDs. Task aliases may
// occur in several runs, so preserve ambiguity checks in the caller.
func requestRuns(tx *sql.Tx, q Request) ([]*Run, error) {
	switch q.Op {
	case "worker.start", "task.create", "workflow.run", "task.retry":
		if q.Caller != "" {
			var worker bool
			if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM run_refs WHERE kind='paneUid' AND ref=?)", q.Caller).Scan(&worker); err != nil {
				return nil, err
			}
			if worker {
				return nil, errors.New("worker delegation disabled")
			}
		}
	}
	if q.Op == "run.show" {
		return load(tx, "WHERE id=?", firstNonEmpty(q.ID, q.Run))
	}
	if q.Run != "" {
		return load(tx, "WHERE id=?", q.Run)
	}
	switch q.Op {
	case "run.active":
		return load(tx, activeRuns)
	case "task.show", "task.retry":
		return referencedRuns(tx, "taskId", q.ID)
	case "worker.stop":
		return referencedRuns(tx, "workerId", q.ID)
	case "gate.resolve":
		return referencedRuns(tx, "gateId", q.ID)
	case "worker.done", "task.ask":
		return referencedRuns(tx, "dispatchId", q.Dispatch)
	case "run.list", "task.list", "worker.list", "gate.list":
		return load(tx, "")
	}
	return nil, nil
}
