package orchestration

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"strings"
	"sync"
	"time"
)

// Runtime bridges the journal to the host. Launch must bind the intended
// pane before delivering a prompt, including for instantly finishing agents.
type Runtime interface {
	Launch(context.Context, *Run, *Task, func(Location) error) (Location, error)
	Inspect(Location) (alive, permission bool, session string)
	Stop(Location)
	Wake(context.Context, string, string) bool
}

type Engine struct {
	*Store
	rt         Runtime
	kick       chan struct{}
	onChangeMu sync.RWMutex
	onChange   func()
}

func New(s *Store, rt Runtime) *Engine {
	return &Engine{Store: s, rt: rt, kick: make(chan struct{}, 1)}
}

// SetOnChange registers an optional callback invoked when the engine updates
// persisted run/task state (including launch failures and observed blocks).
func (e *Engine) SetOnChange(fn func()) {
	e.onChangeMu.Lock()
	e.onChange = fn
	e.onChangeMu.Unlock()
}

func (e *Engine) notifyChange() {
	e.onChangeMu.RLock()
	fn := e.onChange
	e.onChangeMu.RUnlock()
	if fn != nil {
		fn()
	}
}

func (e *Engine) Signal() {
	select {
	case e.kick <- struct{}{}:
	default:
	}
}

func (e *Engine) Execute(ctx context.Context, q Request) (Response, error) {
	out, err := e.Do(ctx, q)
	if err == nil {
		if q.Op == "worker.stop" && len(out.Tasks) > 0 {
			e.rt.Stop(out.Tasks[0].Current().Location)
		}
		if out.RunID != "" && q.Op != "task.show" {
			e.Signal()
			e.notifyChange()
		}
	}
	return out, err
}

func (s *Store) update(run, task, dispatch, op string, fn func(*sql.Tx, *Run, *Task, *Dispatch) error) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	tx, err := s.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var b []byte
	var r Run
	if err = tx.QueryRow("SELECT body FROM runs WHERE id=?", run).Scan(&b); err != nil {
		return err
	}
	if err = json.Unmarshal(b, &r); err != nil {
		return err
	}
	t := r.Task(task)
	if t == nil {
		return errors.New("stale dispatch")
	}
	d := t.Current()
	if d == nil || d.ID != dispatch || Terminal(d.Status) {
		return errors.New("stale dispatch")
	}
	if err = fn(tx, &r, t, d); err != nil {
		return err
	}
	r.Schedule("")
	if err = save(tx, &r, op, task+" "+dispatch); err != nil {
		return err
	}
	return tx.Commit()
}

func (e *Engine) launch(ctx context.Context, r *Run, t *Task) {
	id := t.Current().ID
	bind := func(loc Location) error {
		return e.update(r.ID, t.ID, id, "worker.bound", func(_ *sql.Tx, _ *Run, _ *Task, d *Dispatch) error {
			if d.Status != "dispatching" || d.Pane != "" || loc.Pane == "" {
				return errors.New("dispatch inactive or already bound")
			}
			d.Location = loc
			return nil
		})
	}
	loc, err := e.rt.Launch(ctx, r, t, bind)
	if ctx.Err() != nil {
		return
	}
	op := "worker.started"
	if err != nil {
		op = "worker.start_failed"
	}
	updateErr := e.update(r.ID, t.ID, id, op, func(tx *sql.Tx, r *Run, t *Task, d *Dispatch) error {
		if d.Status != "dispatching" {
			return nil
		}
		if err != nil {
			if loc.Delivery == "unknown" {
				d.Status, t.Status, t.Reason = "unknown", "unknown", err.Error()
				return notify(tx, r, r.Coordinator, t.ID+" "+err.Error(), 0)
			}
			return finish(tx, r, t, d, Result{Status: "failed", Summary: err.Error()})
		}
		d.Location = loc
		d.Status, t.Status = "running", "running"
		return nil
	})
	if updateErr != nil && loc.Pane != "" {
		// Cancellation may race with starting the PTY after its target was bound.
		out, getErr := e.Do(ctx, Request{Op: "task.show", Run: r.ID, ID: t.ID})
		if getErr == nil {
			for _, attempt := range out.Tasks[0].Attempts {
				if attempt.ID == id && attempt.Status == "cancelled" {
					e.rt.Stop(loc)
				}
			}
		}
	}
	e.Signal()
	e.notifyChange()
}

func (e *Engine) markUnconfirmed(run, task, id string) {
	if err := e.update(run, task, id, "worker.unconfirmed", func(tx *sql.Tx, r *Run, t *Task, d *Dispatch) error {
		if d.Status != "dispatching" || d.Pane == "" {
			return errors.New("dispatch no longer awaiting receipt")
		}
		t.Status, d.Status, t.Reason = "unknown", "unknown", "startup receipt missing; verify worker before retry"
		return notify(tx, r, r.Coordinator, t.ID+" "+t.Reason, 0)
	}); err == nil {
		e.notifyChange()
	}
}

const (
	serveActiveTickInterval = time.Second
	serveIdleTickInterval   = 5 * time.Second
)

func (e *Engine) Serve(ctx context.Context) {
	var wg sync.WaitGroup
	defer wg.Wait()
	_, _ = e.RecoverOnStartup(ctx)
	curInterval := serveActiveTickInterval
	tick := time.NewTicker(curInterval)
	defer tick.Stop()
	launched := map[string]bool{}
	done := make(chan string)
	e.Signal()
	for {
		select {
		case <-ctx.Done():
			return
		case id := <-done:
			delete(launched, id)
		case <-e.kick:
		case <-tick.C:
		}
		out, err := e.Do(ctx, Request{Op: "run.active"})
		if err != nil {
			continue
		}
		for _, r := range out.Runs {
			for _, t := range r.Tasks {
				d := t.Current()
				if d == nil || launched[d.ID] {
					continue
				}
				switch d.Status {
				case "dispatching":
					// A persisted binding is our point of no return. A failed receipt
					// write must never send the prompt again, even on the next scan.
					if d.Pane != "" {
						e.markUnconfirmed(r.ID, t.ID, d.ID)
						continue
					}
					launched[d.ID] = true
					wg.Add(1)
					go func() {
						defer wg.Done()
						e.launch(ctx, r, t)
						select {
						case done <- d.ID:
						case <-ctx.Done():
						}
					}()
				case "running", "blocked":
					e.observe(r, t, d)
				}
			}
		}
		e.deliver(ctx)
		nextInterval := serveIdleTickInterval
		if len(out.Runs) > 0 || len(launched) > 0 || e.HasPendingNotices(ctx) {
			nextInterval = serveActiveTickInterval
		}
		if nextInterval != curInterval {
			tick.Reset(nextInterval)
			curInterval = nextInterval
		}
	}
}

func (s *Store) Resolve(ctx context.Context, address string) (string, error) {
	_, pane, err := s.ResolveRecipient(ctx, address)
	return pane, err
}

func (s *Store) ResolveRecipient(ctx context.Context, address string) (string, string, error) {
	norm := strings.TrimPrefix(strings.TrimSpace(address), "@")
	kind, id, _ := strings.Cut(norm, ":")
	kind = strings.ToLower(strings.TrimSpace(kind))
	id = strings.TrimSpace(id)
	s.mu.RLock()
	defer s.mu.RUnlock()
	tx, err := s.readPool().BeginTx(ctx, &sql.TxOptions{ReadOnly: true})
	if err != nil {
		return "", "", err
	}
	defer tx.Rollback()
	var runs []*Run
	if kind == "run" {
		runs, err = load(tx, "WHERE id=?", id)
	} else {
		runs, err = referencedRuns(tx, kind+"Id", id)
	}
	if err != nil {
		return "", "", err
	}
	var matches []string
	var runID string
	for _, r := range runs {
		if kind == "run" && r.ID == id && r.Coordinator != "" {
			runID = r.ID
			matches = append(matches, r.Coordinator)
		}
		for _, t := range r.Tasks {
			for _, d := range t.Attempts {
				if (kind == "task" && t.ID == id && t.Current() == d) || (kind == "dispatch" && d.ID == id) || (kind == "worker" && d.Worker == id) {
					if d.Pane != "" {
						runID = r.ID
						matches = append(matches, d.Pane)
					}
				}
			}
		}
	}
	if len(matches) != 1 {
		return "", "", errors.New("no unique bound recipient")
	}
	return runID, matches[0], nil
}

// NotifyMessage enqueues an orchestration notice for an inbox message
// idempotently inside a transaction so post-persist retries never duplicate rows.
func (e *Engine) NotifyMessage(runID, pane, id, kind string) error {
	body := "Inbox " + kind + " " + id + ": read with dodo inbox get " + id
	e.mu.Lock()
	tx, err := e.db.Begin()
	if err != nil {
		e.mu.Unlock()
		return err
	}
	var exists bool
	if err := tx.QueryRow("SELECT EXISTS(SELECT 1 FROM notices WHERE run=? AND pane=? AND body=?)", runID, pane, body).Scan(&exists); err != nil {
		_ = tx.Rollback()
		e.mu.Unlock()
		return err
	}
	if exists {
		_ = tx.Rollback()
		e.mu.Unlock()
		return nil
	}
	if _, err := tx.Exec("INSERT INTO notices(run,pane,body,due,state) VALUES(?,?,?,?,'pending')", runID, pane, body, time.Now().UnixMilli()); err != nil {
		_ = tx.Rollback()
		e.mu.Unlock()
		return err
	}
	err = tx.Commit()
	e.mu.Unlock()
	if err == nil {
		e.Signal()
	}
	return err
}

func (e *Engine) observe(r *Run, t *Task, d *Dispatch) {
	alive, permission, session := e.rt.Inspect(d.Location)
	permissionChanged := (t.Reason == "" || t.Reason == "permission") && permission != (t.Reason == "permission")
	if !alive || (session != "" && session != d.Session) || permissionChanged {
		if err := e.update(r.ID, t.ID, d.ID, "worker.observed", func(tx *sql.Tx, r *Run, t *Task, d *Dispatch) error {
			if !alive {
				t.Status, d.Status, t.Reason = "unknown", "unknown", "worker disappeared without report"
				return notify(tx, r, r.Coordinator, t.ID+" "+t.Reason, 0)
			}
			if session != "" {
				d.Session = session
			}
			if permission && t.Reason == "" {
				t.Status, d.Status, t.Reason = "blocked", "blocked", "permission"
				return notify(tx, r, r.Coordinator, t.ID+" requires permission", 0)
			}
			if !permission && t.Reason == "permission" {
				t.Status, d.Status, t.Reason = "running", "running", ""
				t.GroupFeedbackStatus = ""
			}
			return nil
		}); err == nil {
			e.notifyChange()
		}
	}
}
