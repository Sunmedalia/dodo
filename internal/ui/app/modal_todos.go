package app

import (
	"context"
	"fmt"
	"path/filepath"
	"sort"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

func classifyTaskTodoSummary(r appport.RunSummary, t appport.TaskSummary) (string, string, bool) {
	for _, g := range t.Gates {
		if g.Resolution == "" {
			return "Approval", "Decision needed: " + g.Question, true
		}
	}
	switch strings.ToLower(strings.TrimSpace(t.Status)) {
	case "unknown":
		reason := t.Reason
		if reason == "" {
			reason = "worker status unknown; verify, retry, or cancel"
		}
		return "Unknown", reason, true
	case "blocked":
		reason := t.Reason
		if reason == "" {
			reason = "blocked"
		}
		return "Blocked", reason, true
	case "failed":
		reason := t.Reason
		if reason == "" && t.Result != nil && t.Result.Summary != "" {
			reason = t.Result.Summary
		}
		if reason == "" {
			reason = "task failed"
		}
		return "Failed", reason, true
	case "succeeded":
		ver := r.Verification
		if t.Result != nil && t.Result.SystemVerified != nil {
			ver = t.Result.SystemVerified
		}
		if r.Integration != "" && ver != nil && ver.Passed && !ver.Stale && r.Conflict == "" {
			return "", "", false
		}
		detail := "ready for review"
		if ver != nil {
			if ver.Stale {
				detail = "verified [STALE: " + ver.StaleReason + "]"
			} else if ver.Passed {
				detail = "system-verified · ready to integrate"
			} else {
				detail = fmt.Sprintf("verification failed (exit %d)", ver.ExitCode)
			}
		} else if t.Result != nil && t.Result.SelfReported {
			detail = "self-reported · pending verification"
		}
		if r.Conflict != "" {
			detail = "integration paused: " + r.Conflict
		}
		return "Review", detail, true
	}
	return "", "", false
}

func (m *WorkbenchModel) loadOpsTodosCmd() runtime.Cmd {
	cross := m.opts.ListCrossProjectTodos
	tasksPort := m.opts.Client.Tasks
	if cross != nil {
		return func(ctx context.Context) runtime.Msg {
			snaps, err := cross(ctx)
			return opsTodosLoadedMsg{snaps: snaps, err: err}
		}
	}
	if tasksPort == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		runs, err := tasksPort.ListRuns(ctx)
		return opsTodosLoadedMsg{
			snaps: []appport.ProjectTodoSnapshot{{
				Online: err == nil,
				Runs:   runs,
			}},
			err: err,
		}
	}
}

func (m *WorkbenchModel) activeProjectRootClean() string {
	for _, ws := range m.store.Snapshot.Workspaces {
		if r := strings.TrimSpace(ws.Root); r != "" {
			return filepath.Clean(r)
		}
	}
	return ""
}

func (m *WorkbenchModel) rebuildTodosFromSnapshots(snaps []appport.ProjectTodoSnapshot) {
	var out []todoEntry
	var offline []string
	curRoot := m.activeProjectRootClean()

	for _, p := range m.store.Snapshot.Panes {
		if n := paneApprovalCount(p); n > 0 {
			out = append(out, todoEntry{
				Category:    "Approval",
				WorkspaceID: p.WorkspaceID,
				PaneUID:     p.UID,
				Title:       fmt.Sprintf("%s (%d pending)", displayPaneTitle(p, m.panes[p.UID]), n),
				Detail:      p.BlockSummary,
			})
		}
	}
	for _, ws := range m.store.Snapshot.Workspaces {
		if ws.PendingReviews > 0 {
			out = append(out, todoEntry{
				Category:    "Review",
				WorkspaceID: ws.ID,
				Title:       fmt.Sprintf("%s: %d pending file review(s)", nonEmptyStr(ws.Title, ws.Ref), ws.PendingReviews),
				Detail:      ws.Branch,
			})
		}
	}

	seen := make(map[string]struct{})
	seenOffline := make(map[string]struct{})
	for _, snap := range snaps {
		projRoot := strings.TrimSpace(snap.ProjectRoot)
		if projRoot != "" {
			projRoot = filepath.Clean(projRoot)
		}
		projName := nonEmptyStr(snap.ProjectName, filepath.Base(projRoot))
		if !snap.Online {
			if _, ok := seenOffline[projRoot]; !ok {
				seenOffline[projRoot] = struct{}{}
				msg := nonEmptyStr(snap.Error, "offline")
				offline = append(offline, fmt.Sprintf("%s (%s)", nonEmptyStr(projName, projRoot), msg))
			}
			continue
		}
		isCross := projRoot != "" && curRoot != "" && projRoot != curRoot
		for _, r := range snap.Runs {
			for _, t := range r.Tasks {
				cat, det, ok := classifyTaskTodoSummary(r, t)
				if !ok {
					continue
				}
				key := projRoot + "\x00" + r.ID + "\x00" + t.ID
				if _, dup := seen[key]; dup {
					continue
				}
				seen[key] = struct{}{}
				out = append(out, todoEntry{
					Category:     cat,
					ProjectRoot:  projRoot,
					ProjectName:  projName,
					Assignee:     t.Agent,
					Status:       t.Status,
					PaneUID:      t.PaneUID,
					RunID:        r.ID,
					TaskID:       t.ID,
					Title:        t.Title,
					Detail:       det,
					CrossProject: isCross,
				})
			}
		}
	}

	prio := map[string]int{"Approval": 0, "Unknown": 1, "Blocked": 2, "Failed": 3, "Review": 4}
	sort.SliceStable(out, func(i, j int) bool {
		if prio[out[i].Category] != prio[out[j].Category] {
			return prio[out[i].Category] < prio[out[j].Category]
		}
		if out[i].ProjectName != out[j].ProjectName {
			return out[i].ProjectName < out[j].ProjectName
		}
		return out[i].Title < out[j].Title
	})
	m.ops.todos = out
	m.ops.todoOffline = offline
}

func (m *WorkbenchModel) filteredTodos() []todoEntry {
	q := strings.ToLower(strings.TrimSpace(m.ops.todoFilter))
	proj := strings.ToLower(strings.TrimSpace(m.ops.todoProjFilter))
	cat := strings.ToLower(strings.TrimSpace(m.ops.todoCatFilter))
	ass := strings.ToLower(strings.TrimSpace(m.ops.todoAgentFilter))
	if q == "" && proj == "" && cat == "" && ass == "" {
		return m.ops.todos
	}
	var out []todoEntry
	for _, td := range m.ops.todos {
		if proj != "" && strings.ToLower(td.ProjectName) != proj && strings.ToLower(td.ProjectRoot) != proj {
			continue
		}
		if cat != "" && strings.ToLower(td.Category) != cat {
			continue
		}
		if ass != "" && strings.ToLower(td.Assignee) != ass {
			continue
		}
		if q != "" {
			hay := strings.ToLower(td.Category + " " + td.ProjectName + " " + td.Assignee + " " + td.Title + " " + td.Detail)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, td)
	}
	return out
}

func cycleTodoFilterValue(cur string, vals []string) string {
	if len(vals) == 0 {
		return ""
	}
	if cur == "" {
		return vals[0]
	}
	for i, v := range vals {
		if strings.EqualFold(v, cur) {
			if i+1 >= len(vals) {
				return ""
			}
			return vals[i+1]
		}
	}
	return ""
}

func (m *WorkbenchModel) handleOpsTodosKeyEvent(ev *tcell.EventKey, name string) runtime.Cmd {
	if m.ops.todoFiltering {
		switch name {
		case "escape":
			m.ops.todoFiltering = false
			m.ops.todoFilter = ""
			m.ops.sel = 0
		case "enter":
			m.ops.todoFiltering = false
		case "backspace":
			if len(m.ops.todoFilter) > 0 {
				r := []rune(m.ops.todoFilter)
				m.ops.todoFilter = string(r[:len(r)-1])
				m.ops.sel = 0
			} else {
				m.ops.todoFiltering = false
			}
		case "space":
			m.ops.todoFilter += " "
			m.ops.sel = 0
		default:
			if ev != nil && ev.Key() == tcell.KeyRune && ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 && ev.Str() != "" {
				m.ops.todoFilter += ev.Str()
				m.ops.sel = 0
			}
		}
		return nil
	}

	items := m.filteredTodos()
	switch name {
	case "/":
		m.ops.todoFiltering = true
	case "c":
		m.ops.todoFilter = ""
		m.ops.todoProjFilter = ""
		m.ops.todoCatFilter = ""
		m.ops.todoAgentFilter = ""
		m.ops.sel = 0
	case "p":
		var projs []string
		seen := map[string]bool{}
		for _, td := range m.ops.todos {
			if td.ProjectName != "" && !seen[td.ProjectName] {
				seen[td.ProjectName] = true
				projs = append(projs, td.ProjectName)
			}
		}
		sort.Strings(projs)
		m.ops.todoProjFilter = cycleTodoFilterValue(m.ops.todoProjFilter, projs)
		m.ops.sel = 0
	case "s":
		m.ops.todoCatFilter = cycleTodoFilterValue(m.ops.todoCatFilter, []string{"Approval", "Blocked", "Failed", "Unknown", "Review"})
		m.ops.sel = 0
	case "a":
		var agents []string
		seen := map[string]bool{}
		for _, td := range m.ops.todos {
			if td.Assignee != "" && !seen[td.Assignee] {
				seen[td.Assignee] = true
				agents = append(agents, td.Assignee)
			}
		}
		sort.Strings(agents)
		m.ops.todoAgentFilter = cycleTodoFilterValue(m.ops.todoAgentFilter, agents)
		m.ops.sel = 0
	case "r", "ctrl+r":
		m.ops.loading = true
		return m.loadOpsTodosCmd()
	case "j", "down":
		if m.ops.sel < len(items)-1 {
			m.ops.sel++
		}
	case "k", "up":
		if m.ops.sel > 0 {
			m.ops.sel--
		}
	case "pagedown":
		if len(items) > 0 {
			m.ops.sel = min(len(items)-1, m.ops.sel+10)
		}
	case "pageup":
		m.ops.sel = max(0, m.ops.sel-10)
	case "enter":
		if m.ops.sel >= 0 && m.ops.sel < len(items) {
			td := items[m.ops.sel]
			m.closeOverlay()
			if td.CrossProject && td.ProjectRoot != "" {
				return runtime.Quit("switch:" + td.ProjectRoot)
			}
			if td.PaneUID != "" {
				if p := m.findPaneByTarget(td.PaneUID); p != nil {
					return m.focusPaneByTarget(p.UID)
				}
				if td.RunID != "" && td.TaskID != "" {
					cmd := m.openTasksModalAtTask(td.RunID, td.TaskID)
					return runtime.Batch(m.pushToast(kit.ToastWarning, "Todos", fmt.Sprintf("Target pane %s was closed — opening task detail", td.PaneUID)), cmd)
				}
				return m.pushToast(kit.ToastWarning, "Todos", fmt.Sprintf("Target pane %s was closed or deleted", td.PaneUID))
			}
			if td.Category == "Review" && td.WorkspaceID > 0 && td.RunID == "" {
				var cmds []runtime.Cmd
				if ws := m.workspaceByID(td.WorkspaceID); ws != nil {
					if cur := m.store.ActiveWorkspace(); cur == nil || cur.ID != ws.ID {
						cmds = append(cmds, m.switchToWorkspace(*ws))
					}
				}
				cmds = append(cmds, m.focusOrSplitKind("diff"))
				return runtime.Batch(cmds...)
			}
			if td.RunID != "" && td.TaskID != "" {
				return m.openTasksModalAtTask(td.RunID, td.TaskID)
			}
			return m.openTasksModal()
		}
	}
	return nil
}

func (m *WorkbenchModel) renderOpsTodosScreen(c *render.Canvas, hm *render.HitMap, rect layout.Rect) {
	th := m.theme
	bg := th.PopupBG()
	y := rect.Y
	h := rect.H

	if h >= 3 {
		var chips []string
		if m.ops.todoProjFilter != "" {
			chips = append(chips, "project:"+m.ops.todoProjFilter)
		} else {
			chips = append(chips, "p:project")
		}
		if m.ops.todoCatFilter != "" {
			chips = append(chips, "status:"+m.ops.todoCatFilter)
		} else {
			chips = append(chips, "s:status")
		}
		if m.ops.todoAgentFilter != "" {
			chips = append(chips, "agent:"+m.ops.todoAgentFilter)
		} else {
			chips = append(chips, "a:agent")
		}
		if m.ops.todoFiltering || m.ops.todoFilter != "" {
			cur := m.ops.todoFilter
			if m.ops.todoFiltering {
				cur += "▏"
			}
			chips = append(chips, "/:"+cur)
		} else {
			chips = append(chips, "/:filter")
		}
		c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), strings.Join(chips, " · "), tcell.StyleDefault.Foreground(th.TextMuted).Background(bg))
		y++
		h--
	}

	if len(m.ops.todoOffline) > 0 && h >= 2 {
		warn := "⚠ Offline projects: " + strings.Join(m.ops.todoOffline, ", ")
		c.DrawTextEllipsis(rect.X+1, y, max(1, rect.W-2), warn, tcell.StyleDefault.Foreground(th.Warning).Background(bg).Bold(true))
		y++
		h--
	}

	items := m.filteredTodos()
	if len(items) == 0 {
		msg := "All clear — no pending approvals, reviews, or attention items."
		if len(m.ops.todos) > 0 {
			msg = "No todos matching active filters. Press 'c' to clear filters."
		}
		c.DrawTextEllipsis(rect.X+1, y+1, max(1, rect.W-2), msg, tcell.StyleDefault.Foreground(th.Success).Background(bg))
		return
	}
	if m.ops.sel >= len(items) {
		m.ops.sel = len(items) - 1
	}
	if m.ops.sel < 0 {
		m.ops.sel = 0
	}
	start := opsListWindowStart(m.ops.sel, len(items), h)
	for row := 0; row < h && start+row < len(items); row++ {
		idx := start + row
		td := items[idx]
		st := tcell.StyleDefault.Foreground(th.TextPrimary).Background(bg)
		if idx == m.ops.sel {
			st = th.SelectionStyle()
		}
		ry := y + row
		rowRect := layout.Rect{X: rect.X, Y: ry, W: rect.W, H: 1}
		c.Fill(rowRect, ' ', st)
		m.addOpsRowHit(hm, rowRect, idx)
		prefix := ""
		if td.ProjectName != "" {
			prefix = td.ProjectName + " · "
		}
		agentSuffix := ""
		if td.Assignee != "" {
			agentSuffix = " (" + td.Assignee + ")"
		}
		line := fmt.Sprintf("[%-8s] %s%s%s", td.Category, prefix, td.Title, agentSuffix)
		if td.Detail != "" {
			line += " · " + td.Detail
		}
		c.DrawTextEllipsis(rect.X+1, ry, max(1, rect.W-2), line, st)
	}
}
