package app

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

type toastRecord struct {
	At      time.Time
	Level   kit.ToastLevel
	Title   string
	Message string
}

type todoEntry struct {
	Category    string // "Approval" | "Review" | "Task"
	WorkspaceID int
	PaneUID     string
	Title       string
	Detail      string
}

type opsWorktreesLoadedMsg struct {
	worktrees []appport.WorktreeInfo
	ports     []appport.PortInfo
	err       error
}

type opsTodosLoadedMsg struct {
	runs []appport.RunSummary
	err  error
}

func (m *WorkbenchModel) recordToast(level kit.ToastLevel, title, message string, now time.Time) {
	if n := len(m.ops.toastLog); n > 0 {
		last := &m.ops.toastLog[n-1]
		if last.Level == level && last.Title == title && last.Message == message && now.Sub(last.At) < time.Second {
			last.At = now
			return
		}
	}
	m.ops.toastLog = append(m.ops.toastLog, toastRecord{
		At:      now,
		Level:   level,
		Title:   title,
		Message: message,
	})
	if len(m.ops.toastLog) > 50 {
		m.ops.toastLog = m.ops.toastLog[len(m.ops.toastLog)-50:]
	}
}

func (m *WorkbenchModel) toggleZenMode() runtime.Cmd {
	m.ops.zenMode = !m.ops.zenMode
	if m.ops.zenMode {
		m.sidebarFocused = false
		return runtime.Batch(
			m.syncPaneGeometries(false),
			m.pushToast(kit.ToastInfo, "Zen Mode", fmt.Sprintf("Enabled (%s to exit)", m.shortcut("toggle_zen", "^B Z"))),
		)
	}
	return runtime.Batch(
		m.syncPaneGeometries(false),
		m.pushToast(kit.ToastInfo, "Zen Mode", "Disabled"),
	)
}

func (m *WorkbenchModel) openProjectsModal() runtime.Cmd {
	m.ops.kind = opsProjects
	m.ops.sel = 0
	m.ops.scroll = 0
	m.ops.errText = ""
	m.ops.loading = false
	m.ops.projects = nil
	if m.opts.ListProjects != nil {
		m.ops.projects = m.opts.ListProjects()
	}
	m.ops.modal.Title = "Switch Project"
	m.ops.modal.FooterHints = []kit.KeyHint{
		{Key: "j/k", Label: "Nav"},
		{Key: "Enter", Label: "Switch"},
		{Key: "r", Label: "Refresh"},
		{Key: "Esc", Label: "Close"},
	}
	m.overlay = overlayOps
	return nil
}

func (m *WorkbenchModel) openWorktreesModal() runtime.Cmd {
	m.ops.kind = opsWorktrees
	m.ops.sel = 0
	m.ops.scroll = 0
	m.ops.errText = ""
	m.ops.loading = true
	m.ops.modal.Title = "Worktrees & Ports Dashboard"
	m.ops.modal.FooterHints = []kit.KeyHint{
		{Key: "j/k", Label: "Nav"},
		{Key: "Enter", Label: "Switch"},
		{Key: "n", Label: "New Worktree"},
		{Key: "r", Label: "Refresh"},
		{Key: "Esc", Label: "Close"},
	}
	m.overlay = overlayOps
	return m.loadOpsWorktreesCmd()
}

func (m *WorkbenchModel) openTodosModal() runtime.Cmd {
	m.ops.kind = opsTodos
	m.ops.sel = 0
	m.ops.scroll = 0
	m.ops.errText = ""
	m.ops.loading = false
	m.rebuildTodosFromSnapshot(nil)
	m.ops.modal.Title = "Workbench Todos & Attention"
	m.ops.modal.FooterHints = []kit.KeyHint{
		{Key: "j/k", Label: "Nav"},
		{Key: "Enter", Label: "Jump"},
		{Key: "Esc", Label: "Close"},
	}
	m.overlay = overlayOps
	return m.loadOpsTodosCmd()
}

func (m *WorkbenchModel) openToastsModal() runtime.Cmd {
	m.ops.kind = opsToasts
	m.ops.sel = 0
	m.ops.scroll = 0
	m.ops.toastFilter = ""
	m.ops.toastFiltering = false
	m.ops.errText = ""
	m.ops.loading = false
	m.ops.modal.Title = "Notification History"
	m.ops.modal.FooterHints = []kit.KeyHint{
		{Key: "j/k", Label: "Select"},
		{Key: "/", Label: "Filter"},
		{Key: "Enter", Label: "Copy One"},
		{Key: "y", Label: "Copy All"},
		{Key: "c", Label: "Clear"},
		{Key: "Esc", Label: "Close"},
	}
	m.overlay = overlayOps
	return nil
}

func (m *WorkbenchModel) filteredToastRecords() []toastRecord {
	q := strings.ToLower(strings.TrimSpace(m.ops.toastFilter))
	out := make([]toastRecord, 0, len(m.ops.toastLog))
	for i := len(m.ops.toastLog) - 1; i >= 0; i-- {
		r := m.ops.toastLog[i]
		if q != "" &&
			!strings.Contains(strings.ToLower(r.Title), q) &&
			!strings.Contains(strings.ToLower(r.Message), q) &&
			!strings.Contains(toastLevelLabel(r.Level), q) {
			continue
		}
		out = append(out, r)
	}
	return out
}

func toastLevelLabel(lvl kit.ToastLevel) string {
	switch lvl {
	case kit.ToastSuccess:
		return "ok"
	case kit.ToastWarning:
		return "warn"
	case kit.ToastError:
		return "error"
	default:
		return "info"
	}
}

func (m *WorkbenchModel) rebuildTodosFromSnapshot(runs []appport.RunSummary) {
	var out []todoEntry
	for _, p := range m.store.Snapshot.Panes {
		if p.PendingPermissions > 0 {
			out = append(out, todoEntry{
				Category:    "Approval",
				WorkspaceID: p.WorkspaceID,
				PaneUID:     p.UID,
				Title:       fmt.Sprintf("%s (%d pending)", displayPaneTitle(p, m.panes[p.UID]), p.PendingPermissions),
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
	for _, r := range runs {
		for _, t := range r.Tasks {
			if strings.EqualFold(t.Status, "done") || strings.EqualFold(t.Status, "completed") {
				continue
			}
			det := fmt.Sprintf("run %s · %s", r.ID, t.Status)
			for _, g := range t.Gates {
				if g.Resolution == "" {
					det = "GATE: " + g.Question
					break
				}
			}
			out = append(out, todoEntry{
				Category: "Task",
				PaneUID:  t.PaneUID,
				Title:    t.Title,
				Detail:   det,
			})
		}
	}
	m.ops.todos = out
}

func (m *WorkbenchModel) handleOpsEcoMsg(msg runtime.Msg) (runtime.Cmd, bool) {
	switch ev := msg.(type) {
	case opsWorktreesLoadedMsg:
		if m.ops.kind == opsWorktrees {
			m.ops.loading = false
		}
		if ev.err != nil {
			if m.ops.kind == opsWorktrees {
				m.ops.errText = ev.err.Error()
			}
			return nil, true
		}
		if m.ops.kind == opsWorktrees {
			m.ops.errText = ""
		}
		m.ops.worktrees = ev.worktrees
		m.ops.wtPorts = ev.ports
		return nil, true

	case opsTodosLoadedMsg:
		if ev.err == nil {
			m.rebuildTodosFromSnapshot(ev.runs)
		}
		return nil, true
	}
	return nil, false
}

func (m *WorkbenchModel) handleOpsProjectsKey(name string) runtime.Cmd {
	switch name {
	case "j", "down":
		if m.ops.sel < len(m.ops.projects)-1 {
			m.ops.sel++
		}
	case "k", "up":
		if m.ops.sel > 0 {
			m.ops.sel--
		}
	case "r", "ctrl+r":
		if m.opts.ListProjects != nil {
			m.ops.projects = m.opts.ListProjects()
		}
	case "enter":
		if m.ops.sel >= 0 && m.ops.sel < len(m.ops.projects) {
			p := m.ops.projects[m.ops.sel]
			m.closeOverlay()
			if p.Active || p.Root == "" {
				return nil
			}
			return runtime.Quit("switch:" + p.Root)
		}
	}
	return nil
}

func (m *WorkbenchModel) handleOpsWorktreesKey(name string) runtime.Cmd {
	switch name {
	case "j", "down":
		if m.ops.sel < len(m.ops.worktrees)-1 {
			m.ops.sel++
		}
	case "k", "up":
		if m.ops.sel > 0 {
			m.ops.sel--
		}
	case "n":
		m.closeOverlay()
		m.openNewWorkspaceForm(true)
	case "r", "ctrl+r":
		m.ops.loading = true
		return m.loadOpsWorktreesCmd()
	case "enter":
		if m.ops.sel >= 0 && m.ops.sel < len(m.ops.worktrees) {
			wt := m.ops.worktrees[m.ops.sel]
			m.closeOverlay()
			if wt.WorkspaceID > 0 {
				if ws := m.workspaceByID(wt.WorkspaceID); ws != nil {
					return m.switchToWorkspace(*ws)
				}
				return store.SwitchWorkspaceCmd(m.opts.Client, fmt.Sprintf("w%d", wt.WorkspaceID))
			}
		}
	}
	return nil
}

func (m *WorkbenchModel) handleOpsTodosKey(name string) runtime.Cmd {
	switch name {
	case "j", "down":
		if m.ops.sel < len(m.ops.todos)-1 {
			m.ops.sel++
		}
	case "k", "up":
		if m.ops.sel > 0 {
			m.ops.sel--
		}
	case "enter":
		if m.ops.sel >= 0 && m.ops.sel < len(m.ops.todos) {
			td := m.ops.todos[m.ops.sel]
			m.closeOverlay()
			if td.PaneUID != "" {
				return m.focusPaneByTarget(td.PaneUID)
			}
			if td.Category == "Review" {
				var cmds []runtime.Cmd
				if td.WorkspaceID > 0 {
					if ws := m.workspaceByID(td.WorkspaceID); ws != nil {
						if cur := m.store.ActiveWorkspace(); cur == nil || cur.ID != ws.ID {
							cmds = append(cmds, m.switchToWorkspace(*ws))
						}
					}
				}
				cmds = append(cmds, m.focusOrSplitKind("diff"))
				return runtime.Batch(cmds...)
			}
			return m.openTasksModal()
		}
	}
	return nil
}

func (m *WorkbenchModel) handleOpsToastsKeyEvent(ev *tcell.EventKey, name string) runtime.Cmd {
	if m.ops.toastFiltering {
		switch name {
		case "escape":
			m.ops.toastFiltering = false
			m.ops.toastFilter = ""
			m.ops.sel = 0
		case "enter":
			m.ops.toastFiltering = false
		case "backspace":
			if len(m.ops.toastFilter) > 0 {
				r := []rune(m.ops.toastFilter)
				m.ops.toastFilter = string(r[:len(r)-1])
				m.ops.sel = 0
			} else {
				m.ops.toastFiltering = false
			}
		case "space":
			m.ops.toastFilter += " "
			m.ops.sel = 0
		default:
			if ev != nil && ev.Key() == tcell.KeyRune && ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 && ev.Str() != "" {
				m.ops.toastFilter += ev.Str()
				m.ops.sel = 0
			}
		}
		return nil
	}
	recs := m.filteredToastRecords()
	switch name {
	case "/":
		m.ops.toastFiltering = true
	case "j", "down":
		if m.ops.sel < len(recs)-1 {
			m.ops.sel++
		}
	case "k", "up":
		if m.ops.sel > 0 {
			m.ops.sel--
		}
	case "c":
		m.ops.toastLog = nil
		m.ops.toastFilter = ""
		m.ops.sel = 0
		m.ops.scroll = 0
	case "enter":
		if m.ops.sel >= 0 && m.ops.sel < len(recs) {
			r := recs[m.ops.sel]
			return m.copyText(fmt.Sprintf("[%s] [%s] %s: %s", r.At.Format("15:04:05"), strings.ToUpper(toastLevelLabel(r.Level)), r.Title, r.Message))
		}
	case "y":
		var lines []string
		for _, r := range recs {
			lines = append(lines, fmt.Sprintf("[%s] [%s] %s: %s", r.At.Format("15:04:05"), strings.ToUpper(toastLevelLabel(r.Level)), r.Title, r.Message))
		}
		if len(lines) > 0 {
			return m.copyText(strings.Join(lines, "\n"))
		}
	}
	return nil
}

func (m *WorkbenchModel) loadOpsWorktreesCmd() runtime.Cmd {
	gitPort := m.opts.Client.Git
	scPort := m.opts.Client.Scripts
	wsRef := m.activeWorkspaceRef()
	wsID := 0
	if ws := m.store.ActiveWorkspace(); ws != nil {
		wsID = ws.ID
	}
	return func(ctx context.Context) runtime.Msg {
		if gitPort == nil {
			return opsWorktreesLoadedMsg{err: fmt.Errorf("git port unavailable")}
		}
		wtRes, err := gitPort.ListWorktrees(ctx, appport.GitTargetRequest{Workspace: wsRef, WorkspaceID: wsID})
		if err != nil {
			return opsWorktreesLoadedMsg{err: err}
		}
		var ports []appport.PortInfo
		if scPort != nil {
			if pRes, pErr := scPort.ListPorts(ctx, wsRef); pErr == nil {
				ports = pRes.Ports
			}
		}
		return opsWorktreesLoadedMsg{worktrees: wtRes.Worktrees, ports: ports}
	}
}

func (m *WorkbenchModel) loadOpsTodosCmd() runtime.Cmd {
	port := m.opts.Client.Tasks
	if port == nil {
		return nil
	}
	return func(ctx context.Context) runtime.Msg {
		runs, err := port.ListRuns(ctx)
		return opsTodosLoadedMsg{runs: runs, err: err}
	}
}
