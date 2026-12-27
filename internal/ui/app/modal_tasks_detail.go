package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/runtime"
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
