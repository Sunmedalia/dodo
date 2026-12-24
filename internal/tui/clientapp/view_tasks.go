package clientapp

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

// CreateRun creates a new orchestration run and refreshes the task list.
func (a *App) CreateRun(ctx context.Context, title string) (string, error) {
	if a.client.Tasks == nil {
		return "", appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	id, err := a.client.Tasks.CreateRun(ctx, title)
	if err != nil {
		a.setError(err)
		return "", err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.StatusNotice = "Created run " + id
	a.mu.Unlock()
	_ = a.RefreshFocused(ctx)
	return id, nil
}

// CreateTask creates a new task inside the selected run.
func (a *App) CreateTask(ctx context.Context, title, spec, agent string) (appport.RunActionResult, error) {
	if a.client.Tasks == nil {
		return appport.RunActionResult{}, appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	run, ok := a.selectedRun()
	if !ok {
		return appport.RunActionResult{}, appport.NewError(appport.CodeNotFound, "no run selected")
	}
	if strings.TrimSpace(agent) == "" {
		agent = "dodo"
	}
	res, err := a.client.Tasks.CreateTask(ctx, appport.CreateTaskRequest{
		RunID: run.ID,
		Title: title,
		Spec:  spec,
		Agent: agent,
	})
	if err != nil {
		a.setError(err)
		return res, err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.StatusNotice = "Created task " + res.TaskID
	a.mu.Unlock()
	_ = a.RefreshFocused(ctx)
	return res, nil
}

// StartSelectedWorker launches a worker for the currently selected task.
func (a *App) StartSelectedWorker(ctx context.Context) (appport.RunActionResult, error) {
	if a.client.Tasks == nil {
		return appport.RunActionResult{}, appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	run, task, ok := a.selectedTask()
	if !ok {
		return appport.RunActionResult{}, appport.NewError(appport.CodeNotFound, "no task selected")
	}
	res, err := a.client.Tasks.StartWorker(ctx, appport.StartWorkerRequest{
		RunID:    run.ID,
		TaskID:   task.ID,
		Agent:    task.Agent,
		Worktree: task.Worktree,
	})
	if err != nil {
		a.setError(err)
		return res, err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.StatusNotice = "Started worker " + res.WorkerID
	a.mu.Unlock()
	_ = a.RefreshFocused(ctx)
	return res, nil
}

// StopSelectedWorker stops the active worker for the selected task.
func (a *App) StopSelectedWorker(ctx context.Context) error {
	if a.client.Tasks == nil {
		return appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	_, task, ok := a.selectedTask()
	if !ok || task.WorkerID == "" {
		return appport.NewError(appport.CodeNotFound, "selected task has no active worker")
	}
	if err := a.client.Tasks.StopWorker(ctx, task.WorkerID); err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.StatusNotice = "Stopped worker " + task.WorkerID
	a.mu.Unlock()
	return a.RefreshFocused(ctx)
}

// RetrySelectedTask retries the selected task inside its run.
func (a *App) RetrySelectedTask(ctx context.Context) error {
	if a.client.Tasks == nil {
		return appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	run, task, ok := a.selectedTask()
	if !ok {
		return appport.NewError(appport.CodeNotFound, "no task selected")
	}
	if err := a.client.Tasks.RetryTask(ctx, run.ID, task.ID, task.Agent); err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.StatusNotice = "Retried task " + task.ID
	a.mu.Unlock()
	return a.RefreshFocused(ctx)
}

// ResolveSelectedGate resolves the first open decision gate on the selected task.
func (a *App) ResolveSelectedGate(ctx context.Context, choice string) error {
	if a.client.Tasks == nil {
		return appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	_, task, ok := a.selectedTask()
	if !ok {
		return appport.NewError(appport.CodeNotFound, "no task selected")
	}
	var openGate *appport.GateSummary
	for i := range task.Gates {
		if task.Gates[i].Resolution == "" {
			openGate = &task.Gates[i]
			break
		}
	}
	if openGate == nil {
		return appport.NewError(appport.CodeNotFound, "no open gate on selected task")
	}
	choice = strings.TrimSpace(choice)
	if len(openGate.Options) > 0 {
		if choice == "" {
			choice = "1"
		} else {
			for i, opt := range openGate.Options {
				if strings.EqualFold(strings.TrimSpace(opt), choice) {
					choice = fmt.Sprintf("%d", i+1)
					break
				}
			}
		}
	} else if choice == "" {
		a.openPrompt("resolve_gate", "Resolve Gate: "+openGate.Question, "")
		return nil
	}
	if err := a.client.Tasks.ResolveGate(ctx, openGate.ID, choice); err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.StatusNotice = fmt.Sprintf("Resolved gate %s: %s", openGate.ID, choice)
	a.mu.Unlock()
	return a.RefreshFocused(ctx)
}

// IntegrateSelectedRun integrates completed task branches on the selected run.
func (a *App) IntegrateSelectedRun(ctx context.Context) (appport.RunActionResult, error) {
	if a.client.Tasks == nil {
		return appport.RunActionResult{}, appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	run, ok := a.selectedRun()
	if !ok {
		return appport.RunActionResult{}, appport.NewError(appport.CodeNotFound, "no run selected")
	}
	res, err := a.client.Tasks.IntegrateRun(ctx, run.ID)
	if err != nil {
		a.setError(err)
		return res, err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.StatusNotice = "Integrated run " + run.ID
	a.mu.Unlock()
	_ = a.RefreshFocused(ctx)
	return res, nil
}

// VerifySelectedRun executes safe checks or confirmed project tests on the selected run.
func (a *App) VerifySelectedRun(ctx context.Context, testCmd string, confirmed bool) (appport.RunActionResult, error) {
	if a.client.Tasks == nil {
		return appport.RunActionResult{}, appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	run, ok := a.selectedRun()
	if !ok {
		return appport.RunActionResult{}, appport.NewError(appport.CodeNotFound, "no run selected")
	}
	res, err := a.client.Tasks.VerifyRun(ctx, appport.VerifyRunRequest{
		RunID:       run.ID,
		TestCommand: strings.TrimSpace(testCmd),
		Confirmed:   confirmed,
	})
	if err != nil {
		a.setError(err)
		_ = a.RefreshFocused(ctx)
		return res, err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.view.StatusNotice = "Verified run " + run.ID
	a.mu.Unlock()
	_ = a.RefreshFocused(ctx)
	return res, nil
}

func (a *App) selectedRun() (appport.RunSummary, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.view.SelectedRunIdx < 0 || a.view.SelectedRunIdx >= len(a.runs) {
		return appport.RunSummary{}, false
	}
	return a.runs[a.view.SelectedRunIdx], true
}

func (a *App) selectedTask() (appport.RunSummary, appport.TaskSummary, bool) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	if a.view.SelectedRunIdx < 0 || a.view.SelectedRunIdx >= len(a.runs) {
		return appport.RunSummary{}, appport.TaskSummary{}, false
	}
	run := a.runs[a.view.SelectedRunIdx]
	if a.view.SelectedTaskIdx < 0 || a.view.SelectedTaskIdx >= len(run.Tasks) {
		return run, appport.TaskSummary{}, false
	}
	return run, run.Tasks[a.view.SelectedTaskIdx], true
}

func (a *App) drawTasksInRect(r Rect) {
	a.mu.RLock()
	runs := a.runs
	selRun := a.view.SelectedRunIdx
	selTask := a.view.SelectedTaskIdx
	a.mu.RUnlock()

	if r.H <= 0 || r.W <= 0 {
		return
	}
	drawClippedText(a.screen, r.X, r.Y, r.W,
		fmt.Sprintf("Orchestration runs (%d) — c:run t:task s:start x:stop R:retry g:gate I:integrate V:verify", len(runs)),
		tcell.StyleDefault.Bold(true))
	if r.H < 2 {
		return
	}

	y := r.Y + 1
	for i, run := range runs {
		if y >= r.Y+r.H {
			break
		}
		cur := "  "
		st := tcell.StyleDefault
		if i == selRun {
			cur = "> "
			st = st.Bold(true).Foreground(tcell.ColorAqua)
		}
		vBadge := ""
		if run.Verification != nil {
			switch {
			case run.Verification.Stale:
				vBadge = " [STALE]"
			case run.Verification.Passed:
				vBadge = " [VERIFIED]"
			default:
				vBadge = " [VERIFY FAILED]"
			}
		}
		if run.Conflict != "" {
			vBadge += " [CONFLICT]"
		}
		drawClippedText(a.screen, r.X, y, r.W, fmt.Sprintf("%s%s · %s [%s] (%d tasks)%s", cur, run.ID, run.Title, run.Status, len(run.Tasks), vBadge), st)
		y++
		if i == selRun {
			for ti, tk := range run.Tasks {
				if y >= r.Y+r.H {
					break
				}
				tMark := "    "
				tStyle := tcell.StyleDefault
				if ti == selTask {
					tMark = "  ▶ "
					tStyle = tStyle.Bold(true)
				}
				openGates := 0
				for _, g := range tk.Gates {
					if g.Resolution == "" {
						openGates++
					}
				}
				extra := ""
				if tk.WorkerID != "" {
					extra += " worker=" + tk.WorkerID
				}
				if openGates > 0 {
					extra += fmt.Sprintf(" [GATE:%d]", openGates)
				}
				if tk.Result != nil && tk.Result.SelfReported {
					extra += " [self-reported]"
				}
				drawClippedText(a.screen, r.X, y, r.W, fmt.Sprintf("%s%s · %s [%s/%s]%s", tMark, tk.ID, tk.Title, tk.Status, tk.Agent, extra), tStyle)
				y++
				if ti == selTask && tk.Result != nil && y < r.Y+r.H {
					summary := tk.Result.Summary
					if tk.Result.TestCommand != "" {
						summary += " · test=" + tk.Result.TestCommand
					}
					if len(tk.Result.Unresolved) > 0 {
						summary += " · unresolved=" + strings.Join(tk.Result.Unresolved, "; ")
					}
					drawClippedText(a.screen, r.X+6, y, r.W-6, summary, tcell.StyleDefault.Dim(true))
					y++
				}
			}
		}
	}
}
