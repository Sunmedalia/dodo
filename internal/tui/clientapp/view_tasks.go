package clientapp

import (
	"context"
	"fmt"
	"strconv"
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
	a.setPersistentNoticeLocked("Created run " + id)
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
	return a.createTask(ctx, run.ID, title, spec, agent)
}

func (a *App) createTask(ctx context.Context, runID, title, spec, agent string) (appport.RunActionResult, error) {
	if a.client.Tasks == nil {
		return appport.RunActionResult{}, appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	if strings.TrimSpace(agent) == "" {
		agent = "dodo"
	}
	res, err := a.client.Tasks.CreateTask(ctx, appport.CreateTaskRequest{
		RunID: runID,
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
	a.setPersistentNoticeLocked("Created task " + res.TaskID)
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
	a.setPersistentNoticeLocked("Started worker " + res.WorkerID)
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
	a.setPersistentNoticeLocked("Stopped worker " + task.WorkerID)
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
	a.setPersistentNoticeLocked("Retried task " + task.ID)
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
	if choice == "" {
		lines := []string{openGate.Question}
		for i, opt := range openGate.Options {
			lines = append(lines, fmt.Sprintf("%d. %s", i+1, opt))
		}
		a.openPrompt("resolve_gate", "Answer gate "+openGate.ID, promptBinding{gate: *openGate, lines: lines})
		return nil
	}
	return a.resolveGate(ctx, *openGate, choice)
}

func (a *App) resolveGate(ctx context.Context, gate appport.GateSummary, choice string) error {
	if len(gate.Options) > 0 {
		n, err := strconv.Atoi(choice)
		if err != nil {
			for i, opt := range gate.Options {
				if strings.EqualFold(strings.TrimSpace(opt), choice) {
					n = i + 1
					break
				}
			}
		}
		if n < 1 || n > len(gate.Options) {
			err := appport.NewError(appport.CodeInvalidArgument, "choose one of the listed gate options")
			a.setError(err)
			return err
		}
		choice = strconv.Itoa(n)
	}
	if err := a.client.Tasks.ResolveGate(ctx, gate.ID, choice); err != nil {
		a.setError(err)
		return err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.setPersistentNoticeLocked(fmt.Sprintf("Resolved gate %s: %s", gate.ID, choice))
	a.mu.Unlock()
	return a.RefreshFocused(ctx)
}

func (a *App) previewIntegration(ctx context.Context) {
	run, ok := a.selectedRun()
	if !ok || a.client.Tasks == nil {
		return
	}
	diff, err := a.client.Tasks.DiffRun(ctx, run.ID)
	if err != nil {
		a.setError(err)
		return
	}
	if diff.TreeHash == "" {
		a.setError(appport.NewError(appport.CodeUnsupported, "daemon did not return a review fingerprint"))
		return
	}
	a.openPrompt("integrate_run", "Review integration "+run.ID, promptBinding{runID: run.ID, treeHash: diff.TreeHash, lines: []string{diff.Output}})
}

func (a *App) integrateRun(ctx context.Context, runID, hash string) (appport.RunActionResult, error) {
	res, err := a.client.Tasks.IntegrateRun(ctx, runID, hash)
	if err != nil {
		a.setError(err)
		return res, err
	}
	a.mu.Lock()
	a.lastErr = ""
	a.setPersistentNoticeLocked("Integrated run " + runID)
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
	return a.verifyRun(ctx, run.ID, testCmd, confirmed)
}

func (a *App) verifyRun(ctx context.Context, runID, testCmd string, confirmed bool) (appport.RunActionResult, error) {
	if a.client.Tasks == nil {
		return appport.RunActionResult{}, appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	res, err := a.client.Tasks.VerifyRun(ctx, appport.VerifyRunRequest{
		RunID:       runID,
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
	a.setPersistentNoticeLocked("Verified run " + runID)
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
	th := a.theme
	a.mu.RUnlock()
	if th.Name == "" {
		th = DarkTheme()
	}

	if r.H <= 0 || r.W <= 0 {
		return
	}
	drawClippedText(a.screen, r.X, r.Y, r.W,
		fmt.Sprintf("Orchestration runs (%d) — c:run t:task s:start x:stop R:retry g:gate I:integrate V:verify", len(runs)),
		th.TitleActive)
	if r.H < 2 {
		return
	}

	type taskRow struct {
		indent   int
		text     string
		style    tcell.Style
		selected bool
	}
	var rows []taskRow
	selRowIdx := 0
	for i, run := range runs {
		cur := "  "
		st := th.Base
		if i == selRun {
			cur = "> "
			st = th.Selected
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
		if i == selRun && len(run.Tasks) == 0 {
			selRowIdx = len(rows)
		}
		rows = append(rows, taskRow{
			text:     fmt.Sprintf("%s%s · %s [%s] (%d tasks)%s", cur, run.ID, run.Title, run.Status, len(run.Tasks), vBadge),
			style:    st,
			selected: i == selRun && len(run.Tasks) == 0,
		})
		if i == selRun {
			for ti, tk := range run.Tasks {
				tMark := "    "
				tStyle := th.Base
				if ti == selTask {
					tMark = "  ▶ "
					tStyle = th.Base.Bold(true)
					selRowIdx = len(rows)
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
				rows = append(rows, taskRow{
					text:     fmt.Sprintf("%s%s · %s [%s/%s]%s", tMark, tk.ID, tk.Title, tk.Status, tk.Agent, extra),
					style:    tStyle,
					selected: ti == selTask,
				})
				if ti == selTask && tk.Result != nil {
					summary := tk.Result.Summary
					if tk.Result.TestCommand != "" {
						summary += " · test=" + tk.Result.TestCommand
					}
					if len(tk.Result.Unresolved) > 0 {
						summary += " · unresolved=" + strings.Join(tk.Result.Unresolved, "; ")
					}
					rows = append(rows, taskRow{indent: 6, text: summary, style: th.Muted})
				}
			}
		}
	}

	bodyH := r.H - 1
	a.mu.Lock()
	scroll := a.taskScroll
	if selRowIdx < scroll {
		scroll = selRowIdx
	} else if selRowIdx >= scroll+bodyH {
		scroll = selRowIdx - bodyH + 1
	}
	maxScroll := max(0, len(rows)-bodyH)
	if scroll > maxScroll {
		scroll = maxScroll
	}
	if scroll < 0 {
		scroll = 0
	}
	a.taskScroll = scroll
	a.mu.Unlock()

	y := r.Y + 1
	for idx := scroll; idx < len(rows) && y < r.Y+r.H; idx++ {
		row := rows[idx]
		drawClippedText(a.screen, r.X+row.indent, y, max(0, r.W-row.indent), row.text, row.style)
		y++
	}
}
