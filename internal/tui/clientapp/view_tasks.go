package clientapp

import (
	"context"
	"fmt"
	"strconv"
	"strings"
	"sync"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

// tasksView is a cohesive, independently testable sub-view for orchestration
// runs, tasks, workers, and decision gates depending strictly on appport.TaskPort.
type tasksView struct {
	mu           sync.RWMutex
	port         appport.TaskPort
	cb           viewCallbacks
	onRefresh    func(context.Context) error
	minSeq       uint64
	runs         []appport.RunSummary
	selectedRun  int
	selectedTask int
	scroll       int
}

func newTasksView(port appport.TaskPort, cb viewCallbacks, onRefresh func(context.Context) error) *tasksView {
	return &tasksView{
		port:      port,
		cb:        cb,
		onRefresh: onRefresh,
	}
}

func (v *tasksView) refreshAfterMutation(ctx context.Context) error {
	if v.onRefresh != nil {
		return v.onRefresh(ctx)
	}
	return v.Refresh(ctx, 0)
}

// Runs returns a thread-safe copy of cached orchestration runs.
func (v *tasksView) Runs() []appport.RunSummary {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return append([]appport.RunSummary(nil), v.runs...)
}

// Selection returns the currently selected run and task indices.
func (v *tasksView) Selection() (runIdx, taskIdx int) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.selectedRun, v.selectedTask
}

// BeginFocus records the minimum refresh sequence eligible to overwrite runs.
func (v *tasksView) BeginFocus(seq uint64) {
	v.mu.Lock()
	if seq > v.minSeq {
		v.minSeq = seq
	}
	v.mu.Unlock()
}

// Refresh reloads orchestration runs via appport.TaskPort.
func (v *tasksView) Refresh(ctx context.Context, seq uint64) error {
	if v.port == nil {
		return nil
	}
	runs, err := v.port.ListRuns(ctx)
	if err != nil {
		return err
	}
	v.mu.Lock()
	if seq != 0 && seq < v.minSeq {
		v.mu.Unlock()
		return nil
	}
	v.runs = runs
	if len(runs) == 0 {
		v.selectedRun = 0
		v.selectedTask = 0
	} else {
		if v.selectedRun >= len(runs) {
			v.selectedRun = len(runs) - 1
		}
		tasks := runs[v.selectedRun].Tasks
		if len(tasks) == 0 {
			v.selectedTask = 0
		} else if v.selectedTask >= len(tasks) {
			v.selectedTask = len(tasks) - 1
		}
	}
	v.mu.Unlock()
	return nil
}

// SelectedRun returns the currently highlighted RunSummary.
func (v *tasksView) SelectedRun() (appport.RunSummary, bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.selectedRun < 0 || v.selectedRun >= len(v.runs) {
		return appport.RunSummary{}, false
	}
	return v.runs[v.selectedRun], true
}

// SelectedTask returns the currently highlighted RunSummary and TaskSummary.
func (v *tasksView) SelectedTask() (appport.RunSummary, appport.TaskSummary, bool) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	if v.selectedRun < 0 || v.selectedRun >= len(v.runs) {
		return appport.RunSummary{}, appport.TaskSummary{}, false
	}
	run := v.runs[v.selectedRun]
	if v.selectedTask < 0 || v.selectedTask >= len(run.Tasks) {
		return run, appport.TaskSummary{}, false
	}
	return run, run.Tasks[v.selectedTask], true
}

// CreateRun creates a new orchestration run and refreshes.
func (v *tasksView) CreateRun(ctx context.Context, title string) (string, error) {
	if v.port == nil {
		return "", appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	id, err := v.port.CreateRun(ctx, title)
	if err != nil {
		v.cb.err(err)
		return "", err
	}
	v.cb.clearErr()
	v.cb.persistentNotice("Created run " + id)
	_ = v.refreshAfterMutation(ctx)
	return id, nil
}

// CreateTask creates a new task inside the selected run.
func (v *tasksView) CreateTask(ctx context.Context, title, spec, agent string) (appport.RunActionResult, error) {
	if v.port == nil {
		return appport.RunActionResult{}, appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	run, ok := v.SelectedRun()
	if !ok {
		return appport.RunActionResult{}, appport.NewError(appport.CodeNotFound, "no run selected")
	}
	return v.CreateTaskForRun(ctx, run.ID, title, spec, agent)
}

// CreateTaskForRun creates a new task inside the explicitly identified runID.
func (v *tasksView) CreateTaskForRun(ctx context.Context, runID, title, spec, agent string) (appport.RunActionResult, error) {
	if v.port == nil {
		return appport.RunActionResult{}, appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	if strings.TrimSpace(agent) == "" {
		agent = "dodo"
	}
	res, err := v.port.CreateTask(ctx, appport.CreateTaskRequest{
		RunID: runID,
		Title: title,
		Spec:  spec,
		Agent: agent,
	})
	if err != nil {
		v.cb.err(err)
		return res, err
	}
	v.cb.clearErr()
	v.cb.persistentNotice("Created task " + res.TaskID)
	_ = v.refreshAfterMutation(ctx)
	return res, nil
}

// StartSelectedWorker launches a worker for the currently selected task.
func (v *tasksView) StartSelectedWorker(ctx context.Context) (appport.RunActionResult, error) {
	if v.port == nil {
		return appport.RunActionResult{}, appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	run, task, ok := v.SelectedTask()
	if !ok {
		return appport.RunActionResult{}, appport.NewError(appport.CodeNotFound, "no task selected")
	}
	res, err := v.port.StartWorker(ctx, appport.StartWorkerRequest{
		RunID:    run.ID,
		TaskID:   task.ID,
		Agent:    task.Agent,
		Worktree: task.Worktree,
	})
	if err != nil {
		v.cb.err(err)
		return res, err
	}
	v.cb.clearErr()
	v.cb.persistentNotice("Started worker " + res.WorkerID)
	_ = v.refreshAfterMutation(ctx)
	return res, nil
}

// StopSelectedWorker stops the active worker for the selected task.
func (v *tasksView) StopSelectedWorker(ctx context.Context) error {
	if v.port == nil {
		return appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	_, task, ok := v.SelectedTask()
	if !ok || task.WorkerID == "" {
		return appport.NewError(appport.CodeNotFound, "selected task has no active worker")
	}
	if err := v.port.StopWorker(ctx, task.WorkerID); err != nil {
		v.cb.err(err)
		return err
	}
	v.cb.clearErr()
	v.cb.persistentNotice("Stopped worker " + task.WorkerID)
	return v.refreshAfterMutation(ctx)
}

// RetrySelectedTask retries the selected task inside its run.
func (v *tasksView) RetrySelectedTask(ctx context.Context) error {
	if v.port == nil {
		return appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	run, task, ok := v.SelectedTask()
	if !ok {
		return appport.NewError(appport.CodeNotFound, "no task selected")
	}
	if err := v.port.RetryTask(ctx, run.ID, task.ID, task.Agent); err != nil {
		v.cb.err(err)
		return err
	}
	v.cb.clearErr()
	v.cb.persistentNotice("Retried task " + task.ID)
	return v.refreshAfterMutation(ctx)
}

// ResolveSelectedGate resolves the first open decision gate on the selected task.
func (v *tasksView) ResolveSelectedGate(ctx context.Context, choice string) error {
	if v.port == nil {
		return appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	_, task, ok := v.SelectedTask()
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
		v.cb.prompt("resolve_gate", "Answer gate "+openGate.ID, promptBinding{gate: *openGate, lines: lines})
		return nil
	}
	return v.ResolveGate(ctx, *openGate, choice)
}

// ResolveGate resolves gate with the validated 1-based choice or freeform answer.
func (v *tasksView) ResolveGate(ctx context.Context, gate appport.GateSummary, choice string) error {
	if v.port == nil {
		return appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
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
			v.cb.err(err)
			return err
		}
		choice = strconv.Itoa(n)
	}
	if err := v.port.ResolveGate(ctx, gate.ID, choice); err != nil {
		v.cb.err(err)
		return err
	}
	v.cb.clearErr()
	v.cb.persistentNotice(fmt.Sprintf("Resolved gate %s: %s", gate.ID, choice))
	return v.refreshAfterMutation(ctx)
}

// PreviewIntegration loads the integration diff fingerprint and opens the confirmation prompt.
func (v *tasksView) PreviewIntegration(ctx context.Context) {
	run, ok := v.SelectedRun()
	if !ok || v.port == nil {
		return
	}
	diff, err := v.port.DiffRun(ctx, run.ID)
	if err != nil {
		v.cb.err(err)
		return
	}
	if diff.TreeHash == "" {
		v.cb.err(appport.NewError(appport.CodeUnsupported, "daemon did not return a review fingerprint"))
		return
	}
	v.cb.prompt("integrate_run", "Review integration "+run.ID, promptBinding{
		runID:    run.ID,
		treeHash: diff.TreeHash,
		lines:    []string{diff.Output},
	})
}

// IntegrateRun integrates runID using its reviewed tree hash.
func (v *tasksView) IntegrateRun(ctx context.Context, runID, hash string) (appport.RunActionResult, error) {
	if v.port == nil {
		return appport.RunActionResult{}, appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	res, err := v.port.IntegrateRun(ctx, runID, hash)
	if err != nil {
		v.cb.err(err)
		return res, err
	}
	v.cb.clearErr()
	v.cb.persistentNotice("Integrated run " + runID)
	_ = v.refreshAfterMutation(ctx)
	return res, nil
}

// VerifySelectedRun executes safe checks or confirmed project tests on the selected run.
func (v *tasksView) VerifySelectedRun(ctx context.Context, testCmd string, confirmed bool) (appport.RunActionResult, error) {
	if v.port == nil {
		return appport.RunActionResult{}, appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	run, ok := v.SelectedRun()
	if !ok {
		return appport.RunActionResult{}, appport.NewError(appport.CodeNotFound, "no run selected")
	}
	return v.VerifyRun(ctx, run.ID, testCmd, confirmed)
}

// VerifyRun executes verification for an explicitly identified runID.
func (v *tasksView) VerifyRun(ctx context.Context, runID, testCmd string, confirmed bool) (appport.RunActionResult, error) {
	if v.port == nil {
		return appport.RunActionResult{}, appport.NewError(appport.CodeUnavailable, "task port unavailable")
	}
	res, err := v.port.VerifyRun(ctx, appport.VerifyRunRequest{
		RunID:       runID,
		TestCommand: strings.TrimSpace(testCmd),
		Confirmed:   confirmed,
	})
	if err != nil {
		v.cb.err(err)
		_ = v.refreshAfterMutation(ctx)
		return res, err
	}
	v.cb.clearErr()
	v.cb.persistentNotice("Verified run " + runID)
	_ = v.refreshAfterMutation(ctx)
	return res, nil
}

// HandleKey processes single-rune shortcuts for the Tasks view.
func (v *tasksView) HandleKey(ctx context.Context, str string) bool {
	switch str {
	case "c":
		v.cb.prompt("create_run", "New Orchestration Run Title", promptBinding{})
		return true
	case "t":
		if run, ok := v.SelectedRun(); ok {
			v.cb.prompt("create_task", "New task for "+run.ID, promptBinding{runID: run.ID})
		}
		return true
	case "s":
		_, _ = v.StartSelectedWorker(ctx)
		return true
	case "x":
		_ = v.StopSelectedWorker(ctx)
		return true
	case "R":
		_ = v.RetrySelectedTask(ctx)
		return true
	case "g":
		_ = v.ResolveSelectedGate(ctx, "")
		return true
	case "I":
		v.PreviewIntegration(ctx)
		return true
	case "V":
		if run, ok := v.SelectedRun(); ok {
			v.cb.prompt("verify_run", "Verify "+run.ID, promptBinding{
				runID: run.ID,
				lines: []string{run.Integration, "Enter a test command or leave blank for whitespace checks."},
			})
		}
		return true
	}
	return false
}

// MoveSelection moves the selected task or advances across runs.
func (v *tasksView) MoveSelection(delta int) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if len(v.runs) == 0 {
		return
	}
	run := v.runs[v.selectedRun]
	if delta > 0 && v.selectedTask+1 < len(run.Tasks) {
		v.selectedTask = min(len(run.Tasks)-1, v.selectedTask+delta)
	} else if delta < 0 && v.selectedTask > 0 {
		v.selectedTask = max(0, v.selectedTask+delta)
	} else {
		step := 1
		if delta < 0 {
			step = -1
		}
		nextRun := max(0, min(len(v.runs)-1, v.selectedRun+step))
		if nextRun != v.selectedRun {
			v.selectedRun = nextRun
			v.selectedTask = 0
		}
	}
}

// Draw renders the orchestration runs and tasks list into r.
func (v *tasksView) Draw(scr tcell.Screen, r Rect, th Theme) {
	if scr == nil || r.H <= 0 || r.W <= 0 {
		return
	}
	v.mu.RLock()
	runs := append([]appport.RunSummary(nil), v.runs...)
	selRun := v.selectedRun
	selTask := v.selectedTask
	v.mu.RUnlock()
	if th.Name == "" {
		th = DarkTheme()
	}

	drawClippedText(scr, r.X, r.Y, r.W,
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
		cur, st := "  ", th.Base
		if i == selRun {
			cur, st = "> ", th.Selected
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
				tMark, tStyle := "    ", th.Base
				if ti == selTask {
					tMark, tStyle = "  ▶ ", th.Base.Bold(true)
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
	v.mu.Lock()
	scroll := v.scroll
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
	v.scroll = scroll
	v.mu.Unlock()

	y := r.Y + 1
	for idx := scroll; idx < len(rows) && y < r.Y+r.H; idx++ {
		row := rows[idx]
		drawClippedText(scr, r.X+row.indent, y, max(0, r.W-row.indent), row.text, row.style)
		y++
	}
}
