package tui

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"dodo/internal/core"
	"dodo/internal/daemon"
	o "dodo/internal/orchestration"
)

// TodoCategory classifies actionable cross-project items.
type TodoCategory string

const (
	TodoApproval TodoCategory = "approval"
	TodoUnknown  TodoCategory = "unknown"
	TodoBlocked  TodoCategory = "blocked"
	TodoReview   TodoCategory = "review"
)

// TodoItem represents one deduplicated, stably-identified cross-project todo
// linking project -> group decision -> run -> task -> dispatch -> pane/worktree.
type TodoItem struct {
	Key           string // stable composite key: projectRoot + "\x00" + runID + "\x00" + taskID
	ProjectRoot   string
	ProjectName   string
	ProjectOnline bool
	LastSyncedAt  time.Time
	Category      TodoCategory
	Status        string
	Assignee      string
	Title         string
	Detail        string
	RunID         string
	TaskID        string
	DispatchID    string
	WorkerID      string
	PaneUID       string
	WorktreeRoot  string
	GroupID       string
	DecisionRef   string
	GateID        string
	Run           *o.Run
	Task          *o.Task
}

// TodoFilter narrows cross-project todos by project, assignee, and status/category.
type TodoFilter struct {
	Project  string // matches ProjectRoot or ProjectName (case-insensitive)
	Assignee string // matches agent/assignee (case-insensitive)
	Status   string // matches Category or Task.Status (case-insensitive)
}

// AggregateProjectTodos flattens per-project snapshots into a deterministic,
// deduplicated list of actionable todos while preserving project isolation even
// when multiple projects contain tasks with identical titles or IDs.
func AggregateProjectTodos(snaps []ProjectTodoSnapshot) (items []TodoItem, offline []ProjectTodoSnapshot) {
	seen := make(map[string]bool)
	for _, snap := range snaps {
		if !snap.Online {
			offline = append(offline, snap)
			continue
		}
		projName := strings.TrimSpace(snap.ProjectName)
		if projName == "" {
			projName = filepath.Base(snap.ProjectRoot)
		}
		for _, r := range snap.Runs {
			if r == nil {
				continue
			}
			for _, t := range r.Tasks {
				if t == nil {
					continue
				}
				cat, detail, ok := classifyTaskTodo(r, t)
				if !ok {
					continue
				}
				key := snap.ProjectRoot + "\x00" + r.ID + "\x00" + t.ID
				if seen[key] {
					continue
				}
				seen[key] = true
				item := TodoItem{
					Key:           key,
					ProjectRoot:   snap.ProjectRoot,
					ProjectName:   projName,
					ProjectOnline: true,
					LastSyncedAt:  snap.LastSyncedAt,
					Category:      cat,
					Status:        t.Status,
					Assignee:      t.Agent,
					Title:         t.Title,
					Detail:        detail,
					RunID:         r.ID,
					TaskID:        t.ID,
					GroupID:       t.SourceGroupID,
					DecisionRef:   t.SourceGroupRootCode,
					Run:           r,
					Task:          t,
				}
				if g := t.OpenGate(); g != nil {
					item.GateID = g.ID
				}
				if d := t.Current(); d != nil {
					item.DispatchID = d.ID
					item.WorkerID = d.Worker
					item.PaneUID = d.Pane
					item.WorktreeRoot = d.Root
				}
				items = append(items, item)
			}
		}
	}
	priority := map[TodoCategory]int{
		TodoApproval: 0,
		TodoUnknown:  1,
		TodoBlocked:  2,
		TodoReview:   3,
	}
	sort.SliceStable(items, func(i, j int) bool {
		if priority[items[i].Category] != priority[items[j].Category] {
			return priority[items[i].Category] < priority[items[j].Category]
		}
		if items[i].ProjectName != items[j].ProjectName {
			return items[i].ProjectName < items[j].ProjectName
		}
		return items[i].Key < items[j].Key
	})
	return items, offline
}

func classifyTaskTodo(r *o.Run, t *o.Task) (TodoCategory, string, bool) {
	if g := t.OpenGate(); g != nil {
		return TodoApproval, "Decision needed: " + g.Question, true
	}
	if t.Status == "unknown" {
		reason := t.Reason
		if reason == "" {
			reason = "worker status unknown; verify, retry, or cancel"
		}
		return TodoUnknown, reason, true
	}
	if t.Status == "blocked" {
		reason := t.Reason
		if reason == "" {
			reason = "blocked"
		}
		return TodoBlocked, reason, true
	}
	if t.Status == "succeeded" {
		detail := "ready for review"
		if d := t.Current(); d != nil && d.Result != nil {
			if d.Result.SystemVerified != nil {
				if d.Result.SystemVerified.Stale {
					detail = "verified (STALE: " + d.Result.SystemVerified.StaleReason + ")"
				} else if d.Result.SystemVerified.Passed {
					detail = "system-verified · ready to integrate"
				} else {
					detail = fmt.Sprintf("verification failed (exit %d)", d.Result.SystemVerified.ExitCode)
				}
			} else if d.Result.SelfReported {
				detail = "self-reported · pending verification"
			}
		}
		if r != nil && r.Conflict != "" {
			detail = "integration paused: " + r.Conflict
		}
		return TodoReview, detail, true
	}
	return "", "", false
}

// FilterTodos applies project, assignee, and status/category filters cleanly.
func FilterTodos(items []TodoItem, f TodoFilter) []TodoItem {
	proj := strings.ToLower(strings.TrimSpace(f.Project))
	assignee := strings.ToLower(strings.TrimSpace(f.Assignee))
	status := strings.ToLower(strings.TrimSpace(f.Status))
	if proj == "" && assignee == "" && status == "" {
		return append([]TodoItem(nil), items...)
	}
	out := make([]TodoItem, 0, len(items))
	for _, it := range items {
		if proj != "" && !strings.EqualFold(it.ProjectRoot, proj) && !strings.EqualFold(it.ProjectName, proj) {
			continue
		}
		if assignee != "" && !strings.EqualFold(it.Assignee, assignee) {
			continue
		}
		if status != "" && !strings.EqualFold(string(it.Category), status) && !strings.EqualFold(it.Status, status) {
			continue
		}
		out = append(out, it)
	}
	return out
}

func (a *App) fetchCrossProjectTodos(ctx context.Context) []ProjectTodoSnapshot {
	if a.crossTodos != nil {
		return a.crossTodos.FetchProjectTodos(ctx)
	}
	now := time.Now()
	curRoot := a.activeWorkspaceRoot()
	var snaps []ProjectTodoSnapshot

	// Always include current project via injected OrchestrationPort.
	if op := a.orchPort(); op != nil {
		res, err := op.Orchestrate(ctx, o.Request{Op: "run.list"})
		snap := ProjectTodoSnapshot{
			ProjectRoot:  curRoot,
			ProjectName:  filepath.Base(curRoot),
			Online:       err == nil,
			LastSyncedAt: now,
			Runs:         res.Runs,
		}
		if err != nil {
			snap.SyncError = err.Error()
		}
		snaps = append(snaps, snap)
	}
	if a.daemon == nil || a.daemon.ConfigPath() == "" {
		return snaps
	}
	rows, err := daemon.Projects(a.daemon.ConfigPath())
	if err != nil {
		return snaps
	}
	var others []daemon.Project
	for _, row := range rows {
		if row.Root == "" || row.Root == curRoot {
			continue
		}
		others = append(others, row)
	}
	if len(others) == 0 {
		return snaps
	}
	remote := make([]ProjectTodoSnapshot, len(others))
	var wg sync.WaitGroup
	for i, row := range others {
		wg.Add(1)
		go func(idx int, proj daemon.Project) {
			defer wg.Done()
			name := a.projects.name(proj.Root)
			if proj.Socket == "" || proj.Unavailable {
				remote[idx] = ProjectTodoSnapshot{
					ProjectRoot:  proj.Root,
					ProjectName:  name,
					Online:       false,
					LastSyncedAt: now,
					SyncError:    "project daemon offline",
				}
				return
			}
			cctx, cancel := context.WithTimeout(ctx, 2*time.Second)
			defer cancel()
			var resp o.Response
			if err := daemon.Control(cctx, proj.Socket, o.Action, o.Request{Op: "run.list"}, &resp); err != nil {
				remote[idx] = ProjectTodoSnapshot{
					ProjectRoot:  proj.Root,
					ProjectName:  name,
					Online:       false,
					LastSyncedAt: now,
					SyncError:    err.Error(),
				}
				return
			}
			remote[idx] = ProjectTodoSnapshot{
				ProjectRoot:  proj.Root,
				ProjectName:  name,
				Online:       true,
				LastSyncedAt: time.Now(),
				Runs:         resp.Runs,
			}
		}(i, row)
	}
	wg.Wait()
	return append(snaps, remote...)
}

// openCrossProjectTodos opens the unified cross-project todo modal with
// optional project/assignee/status filtering.
func (a *App) openCrossProjectTodos(filter TodoFilter) {
	m := &Modal{
		Title:       "Cross-Project Todos",
		Placeholder: "Filter by project, agent, status, or task…",
		Hint:        "Enter open/jump · Esc close",
		Filterable:  true,
		Wide:        true,
		Loading:     true,
		mouseSelect: true,
	}
	a.openModal(m)
	a.spawnBG(func(ctx context.Context) {
		snaps := a.fetchCrossProjectTodos(ctx)
		if ctx.Err() != nil {
			return
		}
		a.Post(func() {
			if a.modal != m {
				return
			}
			a.populateCrossProjectTodosModal(m, snaps, filter)
		})
	})
}

func (a *App) populateCrossProjectTodosModal(m *Modal, snaps []ProjectTodoSnapshot, filter TodoFilter) {
	m.Loading = false
	allItems, offline := AggregateProjectTodos(snaps)
	filtered := FilterTodos(allItems, filter)
	m.Items = nil
	m.BodyLines = nil

	if len(offline) > 0 {
		names := make([]string, 0, len(offline))
		for _, off := range offline {
			label := off.ProjectName
			if label == "" {
				label = filepath.Base(off.ProjectRoot)
			}
			names = append(names, label+" (offline)")
		}
		m.BodyLines = append(m.BodyLines, "Offline projects (other projects remain actionable): "+strings.Join(names, ", "))
	}
	for _, it := range filtered {
		item := it
		syncLabel := item.LastSyncedAt.Local().Format("15:04:05")
		detail := fmt.Sprintf("[%s] @%s · %s · synced %s", item.ProjectName, item.Assignee, item.Detail, syncLabel)
		if item.DecisionRef != "" {
			detail += " · decision " + item.DecisionRef
		}
		m.Items = append(m.Items, ModalItem{
			Label:  fmt.Sprintf("%s · %s", item.Title, item.TaskID),
			Detail: detail,
			Badge:  string(item.Category),
			Value:  strings.Join([]string{item.ProjectName, item.Assignee, string(item.Category), item.Status, item.Title, item.TaskID, item.RunID, item.DecisionRef}, " "),
			Action: func() { a.openTodoItemAction(item) },
		})
	}
	if len(m.Items) == 0 {
		m.BodyLines = append(m.BodyLines, "No pending approvals, blocked, unknown, or review-ready tasks.")
	}
	m.refilter()
}

func (a *App) openTodoItemAction(item TodoItem) {
	curRoot := a.activeWorkspaceRoot()
	if curRoot != "" && item.ProjectRoot != "" && item.ProjectRoot != curRoot {
		a.switchProject(item.ProjectRoot)
		return
	}
	if item.Run != nil && item.Task != nil {
		a.taskActions(item.Run, item.Task)
		return
	}
	a.jumpToTodoPaneByUID(item, false)
}

// jumpToTodoPaneByUID locates a task's bound pane strictly by stable PaneUID.
// If the target pane was closed/deleted, it reports the exact reason instead
// of jumping to an unrelated same-named pane.
func (a *App) jumpToTodoPaneByUID(item TodoItem, openDiff bool) bool {
	q := a.workspaceQueryPort()
	if q == nil || strings.TrimSpace(item.PaneUID) == "" {
		a.ToastWarn(fmt.Sprintf("Task %s has no bound pane (worktree: %s)", item.TaskID, item.WorktreeRoot))
		return false
	}
	id := q.WorkerPaneID(item.PaneUID)
	if id == 0 {
		a.ToastWarn(fmt.Sprintf("Target pane %s was deleted or closed; not jumping to same-named panes", item.PaneUID))
		return false
	}
	a.focusAgentPane(id)
	if openDiff {
		a.focusKind(core.PaneDiff)
		a.SyncFocusWithActivePane()
	}
	return true
}
