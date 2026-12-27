package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

type opsTasksViewMode uint8

const (
	opsTasksModeList opsTasksViewMode = iota
	opsTasksModeDiff
	opsTasksModeRunDetail
	opsTasksModeTaskDetail
	opsTasksModeEvents
)

type opsTasksTickMsg struct {
	Now time.Time
}

type opsTaskEventsLoadedMsg struct {
	runID  string
	events []appport.TaskEventSummary
	err    error
}

type opsVerifyFingerprintMsg struct {
	runID   string
	testCmd string
	root    string
	hash    string
	err     error
}

func (m *WorkbenchModel) openTasksModalAtTask(runID, taskID string) runtime.Cmd {
	cmd := m.openTasksModal()
	m.ops.tasksRunID = runID
	m.ops.tasksTaskID = taskID
	m.ops.tasksMode = opsTasksModeTaskDetail
	m.ops.scroll = 0
	return cmd
}

func (m *WorkbenchModel) currentTasksRunAndTask() (*appport.RunSummary, *appport.TaskSummary) {
	if m.ops.tasksRunID == "" {
		return nil, nil
	}
	for ri := range m.ops.runs {
		if m.ops.runs[ri].ID == m.ops.tasksRunID {
			r := &m.ops.runs[ri]
			if m.ops.tasksTaskID != "" {
				for ti := range r.Tasks {
					if r.Tasks[ti].ID == m.ops.tasksTaskID {
						return r, &r.Tasks[ti]
					}
				}
			}
			return r, nil
		}
	}
	return nil, nil
}

func (m *WorkbenchModel) loadOpsTasksSilentCmd() runtime.Cmd {
	port := m.opts.Client.Tasks
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		runs, err := port.ListRuns(ctx)
		return opsRunsLoadedMsg{runs: runs, err: err}
	}
}

func (m *WorkbenchModel) loadRunEventsCmd(runID string) runtime.Cmd {
	port := m.opts.Client.Tasks
	if port == nil || runID == "" {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		evs, err := port.RunEvents(ctx, runID, 0)
		return opsTaskEventsLoadedMsg{runID: runID, events: evs, err: err}
	}
}

func (m *WorkbenchModel) inspectVerifyFingerprintCmd(runID, testCmd, root string) runtime.Cmd {
	gitPort := m.opts.Client.Git
	return func(ctx context.Context) runtime.Msg {
		hash := ""
		var err error
		if safety, ok := gitPort.(appport.WorktreeSafetyPort); ok && root != "" {
			hash, err = safety.VerifyTreeFingerprint(ctx, "run:"+runID)
		}
		return opsVerifyFingerprintMsg{runID: runID, testCmd: testCmd, root: root, hash: hash, err: err}
	}
}

func (m *WorkbenchModel) verifyRunCustomCmd(runID, testCmd, treeHash string) runtime.Cmd {
	port := m.opts.Client.Tasks
	if port == nil || runID == "" {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		res, err := port.VerifyRun(ctx, appport.VerifyRunRequest{
			RunID:             runID,
			TestCommand:       testCmd,
			Confirmed:         true,
			ConfirmedTreeHash: treeHash,
		})
		msg := fmt.Sprintf("Verified %s (%q)", runID, nonEmptyStr(testCmd, "default checks"))
		if res.Verification != nil && !res.Verification.Passed {
			msg = fmt.Sprintf("Verify failed (exit %d)", res.Verification.ExitCode)
		}
		return opsTaskActionMsg{op: "verify", summary: msg, err: err}
	}
}

func (m *WorkbenchModel) handleRunsLoadedPreserveSel(runs []appport.RunSummary) {
	entries := m.flatTaskEntries()
	var prevRunID, prevTaskID string
	if m.ops.sel >= 0 && m.ops.sel < len(entries) {
		prevRunID = entries[m.ops.sel].run.ID
		if entries[m.ops.sel].task != nil {
			prevTaskID = entries[m.ops.sel].task.ID
		}
	}
	m.ops.runs = runs
	if prevRunID != "" {
		nextEntries := m.flatTaskEntries()
		for i, ent := range nextEntries {
			tid := ""
			if ent.task != nil {
				tid = ent.task.ID
			}
			if ent.run.ID == prevRunID && tid == prevTaskID {
				m.ops.sel = i
				break
			}
		}
	}
}

func taskElapsedStr(t *appport.TaskSummary, now time.Time) string {
	if t == nil || t.StartedAt.IsZero() {
		return ""
	}
	end := now
	if t.FinishedAt != nil && !t.FinishedAt.IsZero() {
		end = *t.FinishedAt
	}
	d := end.Sub(t.StartedAt)
	if d < 0 {
		d = 0
	}
	return d.Round(time.Second).String()
}

func (m *WorkbenchModel) handleOpsTasksKeyExt(name string) (runtime.Cmd, bool) {
	switch m.ops.tasksMode {
	case opsTasksModeDiff:
		switch name {
		case "j", "down":
			m.ops.scroll++
		case "k", "up":
			m.ops.scroll = max(0, m.ops.scroll-1)
		case "pagedown":
			m.ops.scroll += 10
		case "pageup":
			m.ops.scroll = max(0, m.ops.scroll-10)
		case "i":
			if m.ops.lastDiffRunID != "" {
				return m.integrateRunCmd(m.ops.lastDiffRunID, m.ops.lastDiffHash), true
			}
		}
		return nil, true

	case opsTasksModeEvents:
		switch name {
		case "j", "down":
			m.ops.scroll++
		case "k", "up":
			m.ops.scroll = max(0, m.ops.scroll-1)
		case "pagedown":
			m.ops.scroll += 10
		case "pageup":
			m.ops.scroll = max(0, m.ops.scroll-10)
		case "r", "ctrl+r":
			return m.loadRunEventsCmd(m.ops.tasksRunID), true
		}
		return nil, true

	case opsTasksModeRunDetail:
		r, _ := m.currentTasksRunAndTask()
		if r == nil {
			m.ops.tasksMode = opsTasksModeList
			return nil, true
		}
		switch name {
		case "j", "down":
			m.ops.scroll++
		case "k", "up":
			m.ops.scroll = max(0, m.ops.scroll-1)
		case "pagedown":
			m.ops.scroll += 10
		case "pageup":
			m.ops.scroll = max(0, m.ops.scroll-10)
		case "d":
			m.ops.lastDiffRunID = r.ID
			m.ops.tasksMode = opsTasksModeDiff
			m.ops.scroll = 0
			return m.diffRunCmd(r.ID), true
		case "i":
			treeHash := ""
			if m.ops.lastDiffRunID == r.ID {
				treeHash = m.ops.lastDiffHash
			}
			return m.integrateRunCmd(r.ID, treeHash), true
		case "v":
			return m.verifyRunCmd(r.ID), true
		case "V", "shift+v":
			if strings.TrimSpace(r.Integration) == "" {
				return m.pushToast(kit.ToastWarning, "Tasks", "Integrate run before running project tests"), true
			}
			m.ops.returnToOps = true
			m.formModal.Open("Project Test Command for "+r.ID, "Inspect", []kit.FormField{
				{ID: "cmd", Label: "Test Command", Kind: kit.FieldText, Required: true, Placeholder: "e.g. go test ./..."},
			}, formVerifyTaskTests)
			m.ops.tasksRunID = r.ID
			m.overlay = overlayForm
			return nil, true
		case "a":
			m.ops.tasksRunID = r.ID
			m.ops.tasksMode = opsTasksModeEvents
			m.ops.scroll = 0
			return m.loadRunEventsCmd(r.ID), true
		}
		return nil, true

	case opsTasksModeTaskDetail:
		r, t := m.currentTasksRunAndTask()
		if r == nil || t == nil {
			m.ops.tasksMode = opsTasksModeList
			return nil, true
		}
		switch name {
		case "j", "down":
			m.ops.scroll++
		case "k", "up":
			m.ops.scroll = max(0, m.ops.scroll-1)
		case "pagedown":
			m.ops.scroll += 10
		case "pageup":
			m.ops.scroll = max(0, m.ops.scroll-10)
		case "enter":
			if t.PaneUID == "" {
				return m.pushToast(kit.ToastWarning, "Tasks", fmt.Sprintf("No worker pane recorded (worktree: %s)", t.Worktree)), true
			}
			if p := m.findPaneByTarget(t.PaneUID); p == nil {
				return m.pushToast(kit.ToastWarning, "Tasks", fmt.Sprintf("Target pane %s was closed (worktree: %s)", t.PaneUID, t.Worktree)), true
			}
			uid := t.PaneUID
			m.closeOverlay()
			return m.focusPaneByTarget(uid), true
		case "w":
			if t.PaneUID == "" {
				return m.pushToast(kit.ToastWarning, "Tasks", "No worker pane recorded for diff review"), true
			}
			p := m.findPaneByTarget(t.PaneUID)
			if p == nil {
				return m.pushToast(kit.ToastWarning, "Tasks", fmt.Sprintf("Target pane %s was closed (worktree: %s)", t.PaneUID, t.Worktree)), true
			}
			m.closeOverlay()
			return runtime.Batch(m.focusPaneByTarget(p.UID), m.focusOrSplitKind("diff")), true
		case "m":
			target := strings.TrimSpace(t.PaneUID)
			if target == "" && t.WorkerID != "" {
				target = "worker:" + t.WorkerID
			}
			if target == "" {
				target = strings.TrimSpace(t.Agent)
			}
			m.closeOverlay()
			m.openInboxQuickSendTo(target)
			return nil, true
		case "x":
			if t.WorkerID == "" {
				return nil, true
			}
			m.ops.returnToOps = true
			m.confirmModal.Open(
				"Stop Worker?",
				fmt.Sprintf("Stop worker %s on task %q?", t.WorkerID, t.Title),
				nil,
				confirmPayload{kind: confirmStopWorker, workerID: t.WorkerID},
				kit.ConfirmOption{ID: "stop", Key: "y", Label: "Stop Worker", Tone: kit.ToneError, Primary: true},
				kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
			)
			m.overlay = overlayConfirm
			return nil, true
		case "r":
			agents := []string{"codex", "claude", "dodo", "gemini"}
			idx := 0
			for i, ag := range agents {
				if strings.EqualFold(ag, t.Agent) {
					idx = i
					break
				}
			}
			m.ops.returnToOps = true
			m.formModal.Open("Retry Task with Agent", "Next", []kit.FormField{
				{ID: "agent", Label: "Worker Agent", Kind: kit.FieldSelect, Options: agents, OptionIdx: idx},
			}, formRetryTaskAgent)
			m.ops.tasksRunID = r.ID
			m.ops.tasksTaskID = t.ID
			m.overlay = overlayForm
			return nil, true
		case "b":
			if t.SourceGroupID != "" {
				gid := t.SourceGroupID
				m.closeOverlay()
				return m.openGroupPaneWithID(gid), true
			}
		case "g":
			for _, g := range t.Gates {
				if g.Resolution == "" {
					return m.openGatePrompt(g), true
				}
			}
		}
		return nil, true
	}
	return nil, false
}

func (m *WorkbenchModel) openGatePrompt(g appport.GateSummary) runtime.Cmd {
	m.ops.returnToOps = true
	if len(g.Options) > 0 {
		m.ops.tasksGateID = g.ID
		m.formModal.Open("Resolve Gate", "Resolve", []kit.FormField{
			{ID: "choice", Label: g.Question, Kind: kit.FieldSelect, Options: append([]string(nil), g.Options...), OptionIdx: 0},
		}, formResolveGateSelect)
		m.overlay = overlayForm
		return nil
	}
	m.ops.tasksGateID = g.ID
	m.formModal.Open("Answer Gate Question", "Submit", []kit.FormField{
		{ID: "choice", Label: g.Question, Kind: kit.FieldText, Required: true},
	}, formResolveGateText)
	m.overlay = overlayForm
	return nil
}

func (m *WorkbenchModel) executeTasksConfirmResult(payload confirmPayload, res kit.ConfirmResult) (runtime.Cmd, bool) {
	switch payload.kind {
	case confirmSwitchBranch:
		if res.OptionID == "switch" {
			return m.switchGitBranchCmd(payload.wsID, payload.tabRef), true
		}
		return nil, true
	case confirmStopWorker:
		if res.OptionID == "stop" {
			return m.stopWorkerCmd(payload.workerID), true
		}
		return nil, true
	case confirmRetryTask:
		if res.OptionID == "retry" {
			return m.retryTaskCmd(payload.runID, payload.taskID, payload.agent), true
		}
		return nil, true
	case confirmVerifyTaskTests:
		if res.OptionID == "verify" {
			return m.verifyRunCustomCmd(payload.runID, payload.testCmd, payload.treeHash), true
		}
		return nil, true
	}
	return nil, false
}

func (m *WorkbenchModel) executeTasksFormResult(kind formActionKind, res kit.FormResult) (runtime.Cmd, bool) {
	switch kind {
	case formCreateBranch:
		return m.executeBranchFormResult(res), true
	case formVerifyTaskTests:
		cmdStr := strings.TrimSpace(res.Values["cmd"])
		if cmdStr == "" {
			return nil, true
		}
		r, _ := m.currentTasksRunAndTask()
		root := ""
		if r != nil {
			root = r.Integration
		}
		return m.inspectVerifyFingerprintCmd(m.ops.tasksRunID, cmdStr, root), true
	case formRetryTaskAgent:
		ag := strings.TrimSpace(res.Values["agent"])
		if ag == "" {
			return nil, true
		}
		m.ops.returnToOps = true
		m.confirmModal.Open(
			"Retry Task?",
			fmt.Sprintf("Retry task %s with agent %q? Verify previous worker has stopped first.", m.ops.tasksTaskID, ag),
			nil,
			confirmPayload{kind: confirmRetryTask, runID: m.ops.tasksRunID, taskID: m.ops.tasksTaskID, agent: ag},
			kit.ConfirmOption{ID: "retry", Key: "y", Label: "Retry Task", Tone: kit.ToneWarning, Primary: true},
			kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
		)
		m.overlay = overlayConfirm
		return nil, true
	case formResolveGateText:
		ans := strings.TrimSpace(res.Values["choice"])
		if ans == "" {
			return nil, true
		}
		return m.resolveGateCmd(m.ops.tasksGateID, ans), true
	case formResolveGateSelect:
		chosen := res.Values["choice"]
		idx := 1
		_, t := m.currentTasksRunAndTask()
		if t != nil {
			for _, g := range t.Gates {
				if g.ID == m.ops.tasksGateID {
					for i, opt := range g.Options {
						if opt == chosen {
							idx = i + 1
							break
						}
					}
					break
				}
			}
		}
		return m.resolveGateCmd(m.ops.tasksGateID, fmt.Sprintf("%d", idx)), true
	}
	return nil, false
}

func (m *WorkbenchModel) handleOpsTasksBack() bool {
	if m.ops.tasksMode != opsTasksModeList {
		m.ops.tasksMode = opsTasksModeList
		m.ops.showDiff = false
		m.ops.scroll = 0
		return true
	}
	if m.ops.showDiff {
		m.ops.showDiff = false
		m.ops.scroll = 0
		return true
	}
	return false
}

func (m *WorkbenchModel) formatRunDetailLines(r *appport.RunSummary) []string {
	lines := []string{
		fmt.Sprintf("Run: %s · %s [%s]", r.ID, r.Title, r.Status),
	}
	if r.Coordinator != "" {
		lines = append(lines, "Coordinator: "+r.Coordinator)
	}
	if r.Integration != "" {
		lines = append(lines, "Integration Worktree: "+r.Integration)
	}
	if r.Conflict != "" {
		lines = append(lines, "⚠ CONFLICT: "+r.Conflict)
	}
	if r.Verification != nil {
		v := r.Verification
		st := fmt.Sprintf("Verification: passed=%v exit=%d whitespace_ok=%v cmd=%q", v.Passed, v.ExitCode, v.WhitespaceOK, v.Command)
		if v.Stale {
			st += " [STALE: " + v.StaleReason + "]"
		}
		lines = append(lines, st)
		if v.Output != "" {
			lines = append(lines, "Output: "+v.Output)
		}
	}
	lines = append(lines, "")
	lines = append(lines, "Actions: [d] Diff · [i] Integrate · [v] Verify · [V] Custom Test Cmd · [a] Activity Events · [Esc] Back")
	lines = append(lines, "")
	lines = append(lines, fmt.Sprintf("Tasks (%d):", len(r.Tasks)))
	now := m.now()
	for _, t := range r.Tasks {
		el := taskElapsedStr(&t, now)
		lines = append(lines, fmt.Sprintf("  • %s [%s] %s (%s) %s", t.ID, t.Status, t.Title, t.Agent, el))
	}
	return lines
}

func (m *WorkbenchModel) formatTaskDetailLines(r *appport.RunSummary, t *appport.TaskSummary) []string {
	el := taskElapsedStr(t, m.now())
	lines := []string{
		fmt.Sprintf("Task: %s · %s [%s] %s", t.ID, t.Title, t.Status, el),
		fmt.Sprintf("Run: %s (%s)", r.ID, r.Title),
	}
	if t.Agent != "" || t.WorkerID != "" {
		lines = append(lines, fmt.Sprintf("Agent: %s  Worker: %s  Pane: %s", t.Agent, t.WorkerID, t.PaneUID))
	}
	if t.Worktree != "" {
		lines = append(lines, "Worktree: "+t.Worktree)
	}
	if t.Spec != "" {
		lines = append(lines, "Spec: "+t.Spec)
	}
	if t.Reason != "" {
		lines = append(lines, "Reason: "+t.Reason)
	}
	if t.Result != nil {
		res := t.Result
		lines = append(lines, "Result Summary: "+res.Summary)
		if res.BaseCommit != "" {
			lines = append(lines, "Base Commit: "+res.BaseCommit)
		}
		if len(res.ChangedPaths) > 0 {
			lines = append(lines, "Changed Paths: "+strings.Join(res.ChangedPaths, ", "))
		}
		if res.TestCommand != "" || res.ExitCode != nil {
			exitStr := ""
			if res.ExitCode != nil {
				exitStr = fmt.Sprintf(" exit=%d", *res.ExitCode)
			}
			lines = append(lines, fmt.Sprintf("Worker Test: cmd=%q%s", res.TestCommand, exitStr))
		}
		if res.SelfReported && res.SystemVerified == nil {
			lines = append(lines, "Verification: worker self-reported only (not yet system-verified)")
		}
		if res.SystemVerified != nil {
			sv := res.SystemVerified
			lines = append(lines, fmt.Sprintf("System Verify: passed=%v exit=%d whitespace_ok=%v stale=%v", sv.Passed, sv.ExitCode, sv.WhitespaceOK, sv.Stale))
		}
		if len(res.Unresolved) > 0 {
			lines = append(lines, "Unresolved: "+strings.Join(res.Unresolved, "; "))
		}
		lines = append(lines, res.Evidence...)
		lines = append(lines, res.Artifacts...)
	}
	for _, g := range t.Gates {
		if g.Resolution == "" {
			lines = append(lines, fmt.Sprintf("⚠ Open Gate (%s): %s  Options: %v", g.ID, g.Question, g.Options))
		}
	}
	if t.SourceGroupID != "" {
		lbl := t.SourceGroupID
		if t.SourceGroupRootCode != "" {
			lbl += " (" + t.SourceGroupRootCode + ")"
		}
		lines = append(lines, "Source Group: "+lbl)
	}
	lines = append(lines, "")
	acts := []string{"[Enter] Jump Worker", "[w] Review Diff", "[m] Message", "[x] Stop", "[r] Retry Agent", "[g] Resolve Gate"}
	if t.SourceGroupID != "" {
		acts = append(acts, "[b] Back to Group")
	}
	acts = append(acts, "[Esc] Back")
	lines = append(lines, strings.Join(acts, " · "))
	return lines
}

func (m *WorkbenchModel) renderOpsTasksScreen(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	switch m.ops.tasksMode {
	case opsTasksModeDiff:
		lines := strings.Split(strings.ReplaceAll(m.ops.lastDiffText, "\r\n", "\n"), "\n")
		if len(lines) == 0 || (len(lines) == 1 && lines[0] == "") {
			lines = []string{"(no diff output for this run)"}
		}
		m.renderOpsLinesBody(c, rect, lines)
		return
	case opsTasksModeEvents:
		var lines []string
		if len(m.ops.tasksEvents) == 0 {
			lines = []string{"(no orchestration activity events recorded)"}
		} else {
			for _, ev := range m.ops.tasksEvents {
				lines = append(lines, fmt.Sprintf("%s  #%d  %-16s  %s", ev.Time.Format("15:04:05"), ev.Seq, ev.Type, ev.Detail))
			}
		}
		m.renderOpsLinesBody(c, rect, lines)
		return
	case opsTasksModeRunDetail:
		if r, _ := m.currentTasksRunAndTask(); r != nil {
			m.renderOpsLinesBody(c, rect, m.formatRunDetailLines(r))
			return
		}
	case opsTasksModeTaskDetail:
		if r, t := m.currentTasksRunAndTask(); r != nil && t != nil {
			m.renderOpsLinesBody(c, rect, m.formatTaskDetailLines(r, t))
			return
		}
	}
	m.renderOpsTasksBody(c, hm, rect)
}

type taskEntryRef struct {
	run  appport.RunSummary
	task *appport.TaskSummary
}

func (m *WorkbenchModel) flatTaskEntries() []taskEntryRef {
	q := strings.ToLower(strings.TrimSpace(m.ops.tasksFilter))
	var out []taskEntryRef
	for _, run := range m.ops.runs {
		runHay := strings.ToLower(run.ID + " " + run.Status + " " + run.Title + " " + run.Conflict)
		runMatches := q == "" || strings.Contains(runHay, q)
		var matchedTasks []appport.TaskSummary
		for i := range run.Tasks {
			t := run.Tasks[i]
			if runMatches {
				matchedTasks = append(matchedTasks, t)
				continue
			}
			tHay := strings.ToLower(t.ID + " " + t.Status + " " + t.Title + " " + t.Agent + " " + t.Reason)
			if strings.Contains(tHay, q) {
				matchedTasks = append(matchedTasks, t)
			}
		}
		if runMatches || len(matchedTasks) > 0 {
			out = append(out, taskEntryRef{run: run})
			for i := range matchedTasks {
				t := matchedTasks[i]
				out = append(out, taskEntryRef{run: run, task: &t})
			}
		}
	}
	return out
}

func (m *WorkbenchModel) handleOpsTasksFilterKey(ev *tcell.EventKey, name string) runtime.Cmd {
	switch name {
	case "escape":
		m.ops.tasksFiltering = false
		m.ops.tasksFilter = ""
		m.ops.sel = 0
	case "enter":
		m.ops.tasksFiltering = false
	case "backspace":
		if len(m.ops.tasksFilter) > 0 {
			r := []rune(m.ops.tasksFilter)
			m.ops.tasksFilter = string(r[:len(r)-1])
			m.ops.sel = 0
		} else {
			m.ops.tasksFiltering = false
		}
	case "space":
		m.ops.tasksFilter += " "
		m.ops.sel = 0
	default:
		if ev != nil && ev.Key() == tcell.KeyRune && ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 && ev.Str() != "" {
			m.ops.tasksFilter += ev.Str()
			m.ops.sel = 0
		}
	}
	return nil
}

func (m *WorkbenchModel) handleOpsTasksKey(name string) runtime.Cmd {
	if cmd, handled := m.handleOpsTasksKeyExt(name); handled {
		return cmd
	}
	entries := m.flatTaskEntries()
	switch name {
	case "/":
		m.ops.tasksFiltering = true
	case "j", "down":
		if m.ops.sel < len(entries)-1 {
			m.ops.sel++
		}
	case "k", "up":
		if m.ops.sel > 0 {
			m.ops.sel--
		}
	case "pagedown":
		if len(entries) > 0 {
			m.ops.sel = min(len(entries)-1, m.ops.sel+10)
		}
	case "pageup":
		m.ops.sel = max(0, m.ops.sel-10)
	case "ctrl+r":
		m.ops.loading = true
		return m.loadOpsTasksCmd()
	case "enter":
		if m.ops.sel >= 0 && m.ops.sel < len(entries) {
			ent := entries[m.ops.sel]
			m.ops.tasksRunID = ent.run.ID
			m.ops.scroll = 0
			if ent.task != nil {
				m.ops.tasksTaskID = ent.task.ID
				m.ops.tasksMode = opsTasksModeTaskDetail
			} else {
				m.ops.tasksTaskID = ""
				m.ops.tasksMode = opsTasksModeRunDetail
			}
			return nil
		}
	case "a":
		if m.ops.sel >= 0 && m.ops.sel < len(entries) {
			m.ops.tasksRunID = entries[m.ops.sel].run.ID
			m.ops.tasksMode = opsTasksModeEvents
			m.ops.scroll = 0
			return m.loadRunEventsCmd(m.ops.tasksRunID)
		}
	case "d":
		if m.ops.sel >= 0 && m.ops.sel < len(entries) {
			m.ops.lastDiffRunID = entries[m.ops.sel].run.ID
			m.ops.tasksMode = opsTasksModeDiff
			return m.diffRunCmd(entries[m.ops.sel].run.ID)
		}
	case "i":
		if m.ops.sel >= 0 && m.ops.sel < len(entries) {
			runID := entries[m.ops.sel].run.ID
			treeHash := ""
			if m.ops.lastDiffRunID == runID {
				treeHash = m.ops.lastDiffHash
			}
			return m.integrateRunCmd(runID, treeHash)
		}
	case "v":
		if m.ops.sel >= 0 && m.ops.sel < len(entries) {
			return m.verifyRunCmd(entries[m.ops.sel].run.ID)
		}
	case "V", "shift+v":
		if m.ops.sel >= 0 && m.ops.sel < len(entries) {
			r := entries[m.ops.sel].run
			if strings.TrimSpace(r.Integration) == "" {
				return m.pushToast(kit.ToastWarning, "Tasks", "Integrate run before running project tests")
			}
			m.ops.returnToOps = true
			m.formModal.Open("Project Test Command for "+r.ID, "Inspect", []kit.FormField{
				{ID: "cmd", Label: "Test Command", Kind: kit.FieldText, Required: true, Placeholder: "e.g. go test ./..."},
			}, formVerifyTaskTests)
			m.ops.tasksRunID = r.ID
			m.overlay = overlayForm
			return nil
		}
	case "g":
		if m.ops.sel >= 0 && m.ops.sel < len(entries) && entries[m.ops.sel].task != nil {
			ent := entries[m.ops.sel]
			for _, g := range ent.task.Gates {
				if g.Resolution == "" {
					m.ops.tasksRunID = ent.run.ID
					m.ops.tasksTaskID = ent.task.ID
					return m.openGatePrompt(g)
				}
			}
		}
	case "r":
		if m.ops.sel >= 0 && m.ops.sel < len(entries) && entries[m.ops.sel].task != nil {
			ent := entries[m.ops.sel]
			t := ent.task
			agents := []string{"codex", "claude", "dodo", "gemini"}
			idx := 0
			for i, ag := range agents {
				if strings.EqualFold(ag, t.Agent) {
					idx = i
					break
				}
			}
			m.ops.returnToOps = true
			m.ops.tasksRunID = ent.run.ID
			m.ops.tasksTaskID = t.ID
			m.formModal.Open("Retry Task with Agent", "Next", []kit.FormField{
				{ID: "agent", Label: "Worker Agent", Kind: kit.FieldSelect, Options: agents, OptionIdx: idx},
			}, formRetryTaskAgent)
			m.overlay = overlayForm
			return nil
		}
	case "x":
		if m.ops.sel >= 0 && m.ops.sel < len(entries) && entries[m.ops.sel].task != nil {
			t := entries[m.ops.sel].task
			if wid := t.WorkerID; wid != "" {
				m.ops.returnToOps = true
				m.confirmModal.Open(
					"Stop Worker?",
					fmt.Sprintf("Stop worker %s on task %q?", wid, t.Title),
					nil,
					confirmPayload{kind: confirmStopWorker, workerID: wid},
					kit.ConfirmOption{ID: "stop", Key: "y", Label: "Stop Worker", Tone: kit.ToneError, Primary: true},
					kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
				)
				m.overlay = overlayConfirm
				return nil
			}
		}
	case "m":
		if m.ops.sel >= 0 && m.ops.sel < len(entries) && entries[m.ops.sel].task != nil {
			t := entries[m.ops.sel].task
			target := strings.TrimSpace(t.PaneUID)
			if target == "" {
				target = strings.TrimSpace(t.Agent)
			}
			m.closeOverlay()
			m.openInboxQuickSendTo(target)
			return nil
		}
	}
	return nil
}
