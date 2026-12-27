package app

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

type toastRecord struct {
	At      time.Time
	Level   kit.ToastLevel
	Title   string
	Message string
}

type todoEntry struct {
	Category     string // "Approval" | "Unknown" | "Blocked" | "Failed" | "Review"
	ProjectRoot  string
	ProjectName  string
	Assignee     string
	Status       string
	WorkspaceID  int
	PaneUID      string
	RunID        string
	TaskID       string
	Title        string
	Detail       string
	CrossProject bool
}

type opsWorktreesLoadedMsg struct {
	worktrees []appport.WorktreeInfo
	psRows    []appport.WorkspacePSInfo
	ports     []appport.PortInfo
	err       error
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

func (m *WorkbenchModel) exitZenMode() {
	if !m.ops.zenMode {
		return
	}
	m.ops.zenMode = false
	for _, t := range m.toasts.Active(m.now()) {
		if t.Title == "Zen Mode" {
			m.toasts.Dismiss(t.ID)
		}
	}
}

func (m *WorkbenchModel) toggleZenMode() runtime.Cmd {
	if m.ops.zenMode {
		m.exitZenMode()
		return m.syncPaneGeometries(false)
	}
	m.ops.zenMode = true
	m.sidebarFocused = false
	return runtime.Batch(
		m.syncPaneGeometries(false),
		m.pushToast(kit.ToastInfo, "Zen Mode", fmt.Sprintf("Enabled (%s to exit)", m.shortcut("toggle_zen", "^B Z"))),
	)
}

func (m *WorkbenchModel) openProjectsModal() runtime.Cmd {
	m.ops.kind = opsProjects
	m.ops.sel = 0
	m.ops.scroll = 0
	m.ops.projFilter = ""
	m.ops.projFiltering = false
	m.ops.errText = ""
	m.ops.loading = false
	m.ops.projects = nil
	if m.opts.ListProjects != nil {
		m.ops.projects = m.opts.ListProjects()
	}
	m.ops.modal.Title = "Switch Project"
	m.ops.modal.FooterHints = []kit.KeyHint{
		{Key: "↑↓", Label: "Nav"},
		{Key: "/", Label: "Filter"},
		{Key: "Enter", Label: "Switch"},
		{Key: "o", Label: "Open Dir"},
		{Key: "^X", Label: "Stop/Remove"},
		{Key: "r", Label: "Refresh"},
		{Key: "Esc", Label: "Close"},
	}
	m.overlay = overlayOps
	return nil
}

type opsProjectRow struct {
	isOpenAction bool
	entry        ProjectEntry
	displayName  string
}

func (m *WorkbenchModel) opsProjectRows() []opsProjectRow {
	nameCounts := make(map[string]int, len(m.ops.projects))
	for _, p := range m.ops.projects {
		n := nonEmptyStr(p.Name, filepath.Base(p.Root))
		nameCounts[strings.ToLower(n)]++
	}
	q := strings.ToLower(strings.TrimSpace(m.ops.projFilter))
	rows := make([]opsProjectRow, 0, len(m.ops.projects)+1)
	for _, p := range m.ops.projects {
		name := nonEmptyStr(p.Name, filepath.Base(p.Root))
		qual := strings.TrimSpace(p.Qualifier)
		if qual == "" && nameCounts[strings.ToLower(name)] > 1 && p.Root != "" {
			parent := filepath.Base(filepath.Dir(filepath.Clean(p.Root)))
			if parent != "" && parent != "." && parent != string(filepath.Separator) {
				qual = parent
			}
		}
		disp := name
		if qual != "" {
			disp += " (" + qual + ")"
		}
		if q != "" {
			hay := strings.ToLower(disp + " " + p.Root + " " + qual)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		rows = append(rows, opsProjectRow{entry: p, displayName: disp})
	}
	if q == "" || strings.Contains("open project directory", q) {
		rows = append(rows, opsProjectRow{isOpenAction: true, displayName: "+ Open Project…"})
	}
	return rows
}

func (m *WorkbenchModel) openProjectDirForm() {
	startVal := ""
	if root := m.activeWorkspaceRoot(); root != "" {
		parent := filepath.Dir(filepath.Clean(root))
		if parent != "" && parent != "." {
			startVal = parent + string(filepath.Separator)
		}
	}
	m.formModal.Open("Open Project Directory", "Open", []kit.FormField{
		{ID: "path", Label: "Directory Path (Tab completes)", Kind: kit.FieldText, Value: startVal, Placeholder: "/path/to/project", Required: true},
	}, formOpenProjectDir)
	m.prefixArmed = false
	m.overlay = overlayForm
	if m.primaryDown {
		m.ignoreBackdropUntilRelease = true
	}
}

func completeProjectDirInput(raw string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return raw
	}
	expanded := s
	homePrefix := false
	home := ""
	if strings.HasPrefix(s, "~/") || s == "~" {
		if h, err := os.UserHomeDir(); err == nil && h != "" {
			home = h
			homePrefix = true
			if s == "~" {
				expanded = h + string(filepath.Separator)
			} else {
				expanded = filepath.Join(h, s[2:])
				if strings.HasSuffix(s, "/") {
					expanded += string(filepath.Separator)
				}
			}
		}
	}
	dir := filepath.Dir(expanded)
	base := filepath.Base(expanded)
	if strings.HasSuffix(expanded, string(filepath.Separator)) {
		dir = expanded
		base = ""
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return raw
	}
	var matches []string
	lowBase := strings.ToLower(base)
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		name := e.Name()
		if base == "" && strings.HasPrefix(name, ".") {
			continue
		}
		if strings.HasPrefix(strings.ToLower(name), lowBase) {
			matches = append(matches, name)
		}
	}
	if len(matches) == 0 {
		return raw
	}
	sort.Strings(matches)
	common := matches[0]
	for _, cand := range matches[1:] {
		i := 0
		for i < len(common) && i < len(cand) && common[i] == cand[i] {
			i++
		}
		common = common[:i]
	}
	if common == "" {
		return raw
	}
	completed := filepath.Join(dir, common)
	if len(matches) == 1 {
		completed += string(filepath.Separator)
	}
	if homePrefix && home != "" {
		if rel, err := filepath.Rel(home, completed); err == nil && !strings.HasPrefix(rel, "..") {
			res := "~/" + rel
			if strings.HasSuffix(completed, string(filepath.Separator)) && !strings.HasSuffix(res, "/") {
				res += "/"
			}
			return res
		}
	}
	return completed
}

func (m *WorkbenchModel) stopProjectByRootCmd(root string, force bool) runtime.Cmd {
	if root == "" {
		return nil
	}
	if m.opts.StopProject == nil {
		return m.pushToast(kit.ToastWarning, "Projects", "Stopping other project daemons is unavailable in this mode")
	}
	fn := m.opts.StopProject
	return func(ctx context.Context) runtime.Msg {
		err := fn(ctx, root, force)
		return opsProjectActionMsg{notice: "Stopped " + filepath.Base(root), err: err}
	}
}

func (m *WorkbenchModel) removeRecentProjectCmd(root string) runtime.Cmd {
	if root == "" {
		return nil
	}
	if m.opts.RemoveRecentProject == nil {
		return m.pushToast(kit.ToastWarning, "Projects", "Removing recent projects is unavailable in this mode")
	}
	fn := m.opts.RemoveRecentProject
	return func(context.Context) runtime.Msg {
		err := fn(root)
		return opsProjectActionMsg{notice: "Removed " + filepath.Base(root) + " from recent projects", err: err}
	}
}

func (m *WorkbenchModel) openWorktreesModal() runtime.Cmd {
	m.ops.kind = opsWorktrees
	m.ops.sel = 0
	m.ops.scroll = 0
	m.ops.wtFilter = ""
	m.ops.wtFiltering = false
	m.ops.errText = ""
	m.ops.loading = true
	m.ops.modal.Title = "Worktrees & Ports Dashboard"
	m.ops.modal.FooterHints = []kit.KeyHint{
		{Key: "j/k", Label: "Nav"},
		{Key: "/", Label: "Filter"},
		{Key: "Enter", Label: "Switch"},
		{Key: "n", Label: "New"},
		{Key: "x", Label: "Remove"},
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
	m.ops.todoFilter = ""
	m.ops.todoFiltering = false
	m.ops.todoProjFilter = ""
	m.ops.todoCatFilter = ""
	m.ops.todoAgentFilter = ""
	m.ops.errText = ""
	m.ops.loading = false
	m.rebuildTodosFromSnapshots(nil)
	m.ops.modal.Title = "Workbench Todos & Attention"
	m.ops.modal.FooterHints = []kit.KeyHint{
		{Key: "j/k", Label: "Nav"},
		{Key: "/", Label: "Filter"},
		{Key: "p/s/a", Label: "Proj/St/Ag"},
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
		m.ops.psRows = ev.psRows
		m.ops.wtPorts = ev.ports
		return nil, true

	case opsTodosLoadedMsg:
		if m.ops.kind == opsTodos {
			m.ops.loading = false
		}
		if ev.err == nil {
			m.rebuildTodosFromSnapshots(ev.snaps)
		}
		return nil, true
	}
	return nil, false
}

func (m *WorkbenchModel) handleOpsProjectsKeyEvent(ev *tcell.EventKey, name string) runtime.Cmd {
	if m.ops.projFiltering {
		switch name {
		case "escape":
			m.ops.projFiltering = false
			m.ops.projFilter = ""
			m.ops.sel = 0
		case "enter":
			m.ops.projFiltering = false
		case "backspace":
			if len(m.ops.projFilter) > 0 {
				r := []rune(m.ops.projFilter)
				m.ops.projFilter = string(r[:len(r)-1])
				m.ops.sel = 0
			} else {
				m.ops.projFiltering = false
			}
		case "space":
			m.ops.projFilter += " "
			m.ops.sel = 0
		default:
			if ev != nil && ev.Key() == tcell.KeyRune && ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 && ev.Str() != "" {
				m.ops.projFilter += ev.Str()
				m.ops.sel = 0
			}
		}
		return nil
	}
	rows := m.opsProjectRows()
	switch name {
	case "/":
		m.ops.projFiltering = true
	case "o":
		m.closeOverlay()
		m.openProjectDirForm()
	case "j", "down":
		if m.ops.sel < len(rows)-1 {
			m.ops.sel++
		}
	case "k", "up":
		if m.ops.sel > 0 {
			m.ops.sel--
		}
	case "pagedown":
		if len(rows) > 0 {
			m.ops.sel = min(len(rows)-1, m.ops.sel+10)
		}
	case "pageup":
		m.ops.sel = max(0, m.ops.sel-10)
	case "r", "ctrl+r":
		if m.opts.ListProjects != nil {
			m.ops.projects = m.opts.ListProjects()
		}
	case "ctrl+x":
		if m.ops.sel >= 0 && m.ops.sel < len(rows) && !rows[m.ops.sel].isOpenAction {
			p := rows[m.ops.sel].entry
			if p.Active {
				m.closeOverlay()
				m.openQuitModal()
				return nil
			}
			if p.Running {
				m.ops.returnToOps = true
				m.confirmModal.Open(
					"Stop Project Daemon?",
					fmt.Sprintf("Stop background daemon for %q?", rows[m.ops.sel].displayName),
					[]string{"Path: " + p.Root},
					confirmPayload{kind: confirmStopProject, wsRoot: p.Root},
					kit.ConfirmOption{ID: "stop", Key: "s", Label: "Stop Graceful", Tone: kit.ToneWarning, Primary: true},
					kit.ConfirmOption{ID: "force", Key: "f", Label: "Force Stop", Tone: kit.ToneError},
					kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
				)
				m.overlay = overlayConfirm
				return nil
			}
			return m.removeRecentProjectCmd(p.Root)
		}
	case "enter":
		if m.ops.sel >= 0 && m.ops.sel < len(rows) {
			row := rows[m.ops.sel]
			m.closeOverlay()
			if row.isOpenAction {
				m.openProjectDirForm()
				return nil
			}
			p := row.entry
			if p.Active || p.Root == "" {
				return nil
			}
			return runtime.Quit("switch:" + p.Root)
		}
	}
	return nil
}

func (m *WorkbenchModel) handleOpsProjectsKey(name string) runtime.Cmd {
	return m.handleOpsProjectsKeyEvent(nil, name)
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
	case "pagedown":
		if len(recs) > 0 {
			m.ops.sel = min(len(recs)-1, m.ops.sel+10)
		}
	case "pageup":
		m.ops.sel = max(0, m.ops.sel-10)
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
