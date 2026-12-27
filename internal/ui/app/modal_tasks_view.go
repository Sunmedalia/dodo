package app

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"

	"github.com/gdamore/tcell/v3"
)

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
