package app

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/panes/group"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

type opsViewKind uint8

const (
	opsNone opsViewKind = iota
	opsTasks
	opsRestore
	opsDiagnostics
	opsScripts
	opsProjects
	opsWorktrees
	opsTodos
	opsToasts
)

type opsState struct {
	modal   *kit.Modal
	kind    opsViewKind
	sel     int
	scroll  int
	loading bool
	errText string

	// Tasks / Runs
	runs          []appport.RunSummary
	lastDiffRunID string
	lastDiffHash  string
	lastDiffText  string
	showDiff      bool

	// Session Restore
	restore appport.RestoreStatus

	// Diagnostics
	diag appport.DiagnosticsSummary

	// Scripts & Ports
	scripts appport.ScriptsListResult
	ports   appport.PortsListResult

	// Live badge & sidebar data
	inboxUnread      int
	inboxReturnTabID int
	inboxReturnWSID  int
	userName         string
	lastUserToastAt  time.Time
	sidebarGroups    []appport.GroupSummary
	pendingGroupID   string

	// Wave D ecosystem modals, zen mode & transient shutdown/lock state
	zenMode           bool
	pauseEventSub     bool
	lockedPendingKeys []*tcell.EventKey
	toastLog          []toastRecord
	toastFilter       string
	toastFiltering    bool
	projects          []ProjectEntry
	worktrees         []appport.WorktreeInfo
	wtPorts           []appport.PortInfo
	todos             []todoEntry
}

type opsRunsLoadedMsg struct {
	runs []appport.RunSummary
	err  error
}

type opsTaskActionMsg struct {
	op       string
	summary  string
	treeHash string
	output   string
	showDiff bool
	err      error
}

type opsRestoreLoadedMsg struct {
	status appport.RestoreStatus
	notice string
	err    error
}

type opsDiagLoadedMsg struct {
	diag appport.DiagnosticsSummary
	err  error
}

type opsScriptsLoadedMsg struct {
	scripts appport.ScriptsListResult
	ports   appport.PortsListResult
	err     error
}

type opsScriptRunMsg struct {
	res appport.RunScriptResult
	err error
}

type opsInboxUnreadMsg struct {
	unread int
	err    error
}

type opsInboxSentMsg struct {
	err error
}

type opsGroupsLoadedMsg struct {
	groups []appport.GroupSummary
	err    error
}

type opsGroupCreatedMsg struct {
	grp appport.GroupSummary
	err error
}

func (m *WorkbenchModel) initOpsModal() {
	mod := kit.NewModal("workbench:ops", "Workbench")
	mod.WidthPct = 82
	mod.HeightPct = 78
	mod.MaxWidth = 112
	mod.MaxHeight = 36
	m.ops.modal = mod
}

func (m *WorkbenchModel) handleOpsMsg(msg runtime.Msg) (runtime.Cmd, bool) {
	switch ev := msg.(type) {
	case opsRunsLoadedMsg:
		if m.ops.kind == opsTasks {
			m.ops.loading = false
		}
		if ev.err != nil {
			if m.ops.kind == opsTasks {
				m.ops.errText = ev.err.Error()
			}
			return m.pushToast(kit.ToastError, "Tasks", ev.err.Error()), true
		}
		if m.ops.kind == opsTasks {
			m.ops.errText = ""
		}
		m.ops.runs = ev.runs
		return nil, true

	case opsTaskActionMsg:
		if ev.err != nil {
			return m.pushToast(kit.ToastError, "Tasks", ev.err.Error()), true
		}
		if ev.treeHash != "" {
			m.ops.lastDiffHash = ev.treeHash
		}
		if ev.showDiff {
			m.ops.lastDiffText = ev.output
			m.ops.showDiff = true
			m.ops.scroll = 0
		}
		var cmds []runtime.Cmd
		if ev.summary != "" {
			cmds = append(cmds, m.pushToast(kit.ToastSuccess, "Tasks", ev.summary))
		}
		if m.overlay == overlayOps && m.ops.kind == opsTasks {
			cmds = append(cmds, m.loadOpsTasksCmd())
		}
		return runtime.Batch(cmds...), true

	case opsRestoreLoadedMsg:
		if m.ops.kind == opsRestore {
			m.ops.loading = false
		}
		if ev.err != nil {
			if m.ops.kind == opsRestore {
				m.ops.errText = ev.err.Error()
			}
			return m.pushToast(kit.ToastError, "Restore", ev.err.Error()), true
		}
		if m.ops.kind == opsRestore {
			m.ops.errText = ""
		}
		m.ops.restore = ev.status
		if ev.notice != "" {
			return m.pushToast(kit.ToastSuccess, "Restore", ev.notice), true
		}
		return nil, true

	case opsDiagLoadedMsg:
		if m.ops.kind == opsDiagnostics {
			m.ops.loading = false
		}
		if ev.err != nil {
			if m.ops.kind == opsDiagnostics {
				m.ops.errText = ev.err.Error()
			}
			return m.pushToast(kit.ToastError, "Diagnostics", ev.err.Error()), true
		}
		if m.ops.kind == opsDiagnostics {
			m.ops.errText = ""
		}
		m.ops.diag = ev.diag
		return nil, true

	case opsScriptsLoadedMsg:
		if m.ops.kind == opsScripts {
			m.ops.loading = false
		}
		if ev.err != nil {
			if m.ops.kind == opsScripts {
				m.ops.errText = ev.err.Error()
			}
			return m.pushToast(kit.ToastError, "Scripts", ev.err.Error()), true
		}
		if m.ops.kind == opsScripts {
			m.ops.errText = ""
		}
		m.ops.scripts = ev.scripts
		m.ops.ports = ev.ports
		return nil, true

	case opsScriptRunMsg:
		if ev.err != nil {
			return m.pushToast(kit.ToastError, "Script", ev.err.Error()), true
		}
		if m.overlay == overlayOps && m.ops.kind == opsScripts {
			m.closeOverlay()
		}
		return runtime.Batch(
			m.pushToast(kit.ToastSuccess, "Script", "Started "+ev.res.Script.Name),
			store.RefreshCmd(m.opts.Client, m.store.NextRefreshSeq()),
		), true

	case opsInboxUnreadMsg:
		if ev.err == nil {
			m.ops.inboxUnread = ev.unread
		}
		return nil, true

	case opsInboxSentMsg:
		if ev.err != nil {
			return m.pushToast(kit.ToastError, "Inbox", ev.err.Error()), true
		}
		return runtime.Batch(
			m.pushToast(kit.ToastSuccess, "Inbox", "Sent inbox message"),
			m.refreshInboxUnreadCmd(),
		), true

	case opsGroupsLoadedMsg:
		if ev.err == nil {
			m.ops.sidebarGroups = ev.groups
		}
		return nil, true

	case opsGroupCreatedMsg:
		if ev.err != nil {
			return m.pushToast(kit.ToastError, "Group", ev.err.Error()), true
		}
		return runtime.Batch(
			m.pushToast(kit.ToastSuccess, "Group", "Created #"+ev.grp.Name),
			m.loadSidebarGroupsCmd(),
			m.openGroupPaneWithID(ev.grp.ID),
		), true
	}
	if cmd, ok := m.handleOpsEcoMsg(msg); ok {
		return cmd, true
	}
	return nil, false
}

// --- Modal Openers ---

func (m *WorkbenchModel) openTasksModal() runtime.Cmd {
	m.ops.kind = opsTasks
	m.ops.sel = 0
	m.ops.scroll = 0
	m.ops.showDiff = false
	m.ops.errText = ""
	m.ops.loading = true
	m.ops.modal.Title = "Orchestration Runs & Tasks"
	m.ops.modal.FooterHints = []kit.KeyHint{
		{Key: "j/k", Label: "Nav"},
		{Key: "d", Label: "Diff"},
		{Key: "i", Label: "Integrate"},
		{Key: "v", Label: "Verify"},
		{Key: "g", Label: "Gate"},
		{Key: "r/x", Label: "Retry/Stop"},
		{Key: "Esc", Label: "Close"},
	}
	m.overlay = overlayOps
	return m.loadOpsTasksCmd()
}

func (m *WorkbenchModel) openRestoreModal() runtime.Cmd {
	m.ops.kind = opsRestore
	m.ops.sel = 0
	m.ops.scroll = 0
	m.ops.errText = ""
	m.ops.loading = true
	m.ops.modal.Title = "Session Restore Report"
	m.ops.modal.FooterHints = []kit.KeyHint{
		{Key: "j/k", Label: "Scroll"},
		{Key: "r", Label: "Retry Failed"},
		{Key: "K", Label: "Keep & Resume"},
		{Key: "b", Label: "Backup & Clear"},
		{Key: "Esc", Label: "Close"},
	}
	m.overlay = overlayOps
	return m.loadOpsRestoreCmd()
}

func (m *WorkbenchModel) openDiagnosticsModal() runtime.Cmd {
	m.ops.kind = opsDiagnostics
	m.ops.scroll = 0
	m.ops.errText = ""
	m.ops.loading = true
	m.ops.modal.Title = "Workbench & Daemon Diagnostics"
	m.ops.modal.FooterHints = []kit.KeyHint{
		{Key: "j/k", Label: "Scroll"},
		{Key: "y", Label: "Copy Report"},
		{Key: "r", Label: "Refresh"},
		{Key: "t", Label: "Tasks"},
		{Key: "s", Label: "Restore"},
		{Key: "Esc", Label: "Close"},
	}
	m.overlay = overlayOps
	return m.loadOpsDiagnosticsCmd()
}

func (m *WorkbenchModel) openScriptsModal() runtime.Cmd {
	m.ops.kind = opsScripts
	m.ops.sel = 0
	m.ops.scroll = 0
	m.ops.errText = ""
	m.ops.loading = true
	m.ops.modal.Title = "Workspace Scripts & Ports"
	m.ops.modal.FooterHints = []kit.KeyHint{
		{Key: "Enter", Label: "Run in Pane"},
		{Key: "p", Label: "Run Popup"},
		{Key: "r", Label: "Restart"},
		{Key: "o", Label: "Open Port"},
		{Key: "Esc", Label: "Close"},
	}
	m.overlay = overlayOps
	return m.loadOpsScriptsCmd()
}

func (m *WorkbenchModel) openInboxQuickSend() {
	m.openInboxQuickSendTo("")
}

func (m *WorkbenchModel) openCreateGroupForm() {
	m.formModal.Open("Create Group Channel", "Create", []kit.FormField{
		{ID: "name", Label: "Group Name", Kind: kit.FieldText, Required: true, Placeholder: "e.g. architecture, review"},
		{ID: "topic", Label: "Topic (optional)", Kind: kit.FieldText, Placeholder: "Channel purpose"},
	}, formNewGroup)
	m.overlay = overlayForm
}

// --- Ops Modal Input Handling ---

func (m *WorkbenchModel) handleOpsKey(ev *tcell.EventKey) runtime.Cmd {
	name := kit.NormalizeKey(ev)
	if m.ops.kind == opsToasts && m.ops.toastFiltering {
		return m.handleOpsToastsKeyEvent(ev, name)
	}
	if name == "escape" || name == "q" {
		if m.ops.kind == opsTasks && m.ops.showDiff {
			m.ops.showDiff = false
			m.ops.scroll = 0
			return nil
		}
		m.closeOverlay()
		return nil
	}
	switch m.ops.kind {
	case opsTasks:
		return m.handleOpsTasksKey(name)
	case opsRestore:
		return m.handleOpsRestoreKey(name)
	case opsDiagnostics:
		return m.handleOpsDiagKey(name)
	case opsScripts:
		return m.handleOpsScriptsKey(name)
	case opsProjects:
		return m.handleOpsProjectsKey(name)
	case opsWorktrees:
		return m.handleOpsWorktreesKey(name)
	case opsTodos:
		return m.handleOpsTodosKey(name)
	case opsToasts:
		return m.handleOpsToastsKeyEvent(ev, name)
	}
	return nil
}

func (m *WorkbenchModel) handleOpsMouse(ev *tcell.EventMouse) runtime.Cmd {
	if m.ops.modal != nil && m.ops.modal.HandleMouse(ev, m.hits) {
		m.closeOverlay()
		return nil
	}
	btns := ev.Buttons()
	if btns&tcell.WheelDown != 0 {
		m.ops.scroll += 3
	} else if btns&tcell.WheelUp != 0 {
		m.ops.scroll = max(0, m.ops.scroll-3)
	}
	return nil
}

type taskEntryRef struct {
	run  appport.RunSummary
	task *appport.TaskSummary
}

func (m *WorkbenchModel) flatTaskEntries() []taskEntryRef {
	var out []taskEntryRef
	for _, run := range m.ops.runs {
		out = append(out, taskEntryRef{run: run})
		for i := range run.Tasks {
			t := run.Tasks[i]
			out = append(out, taskEntryRef{run: run, task: &t})
		}
	}
	return out
}

func (m *WorkbenchModel) handleOpsTasksKey(name string) runtime.Cmd {
	if m.ops.showDiff {
		switch name {
		case "j", "down":
			m.ops.scroll++
		case "k", "up":
			m.ops.scroll = max(0, m.ops.scroll-1)
		case "pagedown":
			m.ops.scroll += 10
		case "pageup":
			m.ops.scroll = max(0, m.ops.scroll-10)
		}
		return nil
	}
	entries := m.flatTaskEntries()
	switch name {
	case "j", "down":
		if m.ops.sel < len(entries)-1 {
			m.ops.sel++
		}
	case "k", "up":
		if m.ops.sel > 0 {
			m.ops.sel--
		}
	case "ctrl+r":
		m.ops.loading = true
		return m.loadOpsTasksCmd()
	case "enter":
		if m.ops.sel >= 0 && m.ops.sel < len(entries) && entries[m.ops.sel].task != nil {
			if uid := entries[m.ops.sel].task.PaneUID; uid != "" {
				m.closeOverlay()
				return m.focusPaneByTarget(uid)
			}
		}
	case "d":
		if m.ops.sel >= 0 && m.ops.sel < len(entries) {
			m.ops.lastDiffRunID = entries[m.ops.sel].run.ID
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
	case "g":
		if m.ops.sel >= 0 && m.ops.sel < len(entries) && entries[m.ops.sel].task != nil {
			for _, g := range entries[m.ops.sel].task.Gates {
				if g.Resolution == "" {
					choice := "approve"
					if len(g.Options) > 0 {
						choice = g.Options[0]
					}
					return m.resolveGateCmd(g.ID, choice)
				}
			}
		}
	case "r":
		if m.ops.sel >= 0 && m.ops.sel < len(entries) && entries[m.ops.sel].task != nil {
			t := entries[m.ops.sel].task
			return m.retryTaskCmd(entries[m.ops.sel].run.ID, t.ID, t.Agent)
		}
	case "x":
		if m.ops.sel >= 0 && m.ops.sel < len(entries) && entries[m.ops.sel].task != nil {
			if wid := entries[m.ops.sel].task.WorkerID; wid != "" {
				return m.stopWorkerCmd(wid)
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

func (m *WorkbenchModel) handleOpsRestoreKey(name string) runtime.Cmd {
	switch name {
	case "j", "down":
		m.ops.scroll++
	case "k", "up":
		m.ops.scroll = max(0, m.ops.scroll-1)
	case "K", "shift+k":
		return m.disposeSessionCmd("keep_and_resume")
	case "r":
		return m.retryRestoreCmd()
	case "b":
		return m.disposeSessionCmd("backup_and_clear")
	case "ctrl+r":
		m.ops.loading = true
		return m.loadOpsRestoreCmd()
	}
	return nil
}

func (m *WorkbenchModel) handleOpsDiagKey(name string) runtime.Cmd {
	switch name {
	case "j", "down":
		m.ops.scroll++
	case "k", "up":
		m.ops.scroll = max(0, m.ops.scroll-1)
	case "y", "c":
		txt := strings.Join(m.formatDiagnosticsLines(), "\n")
		return m.copyText(txt)
	case "r", "ctrl+r":
		m.ops.loading = true
		return m.loadOpsDiagnosticsCmd()
	case "t":
		return m.openTasksModal()
	case "s":
		return m.openRestoreModal()
	}
	return nil
}

func (m *WorkbenchModel) handleOpsScriptsKey(name string) runtime.Cmd {
	nScripts := len(m.ops.scripts.Scripts)
	total := nScripts + len(m.ops.ports.Ports)
	switch name {
	case "j", "down":
		if m.ops.sel < total-1 {
			m.ops.sel++
		}
	case "k", "up":
		if m.ops.sel > 0 {
			m.ops.sel--
		}
	case "ctrl+r":
		m.ops.loading = true
		return m.loadOpsScriptsCmd()
	case "enter", "p", "r":
		if m.ops.sel >= 0 && m.ops.sel < nScripts {
			sc := m.ops.scripts.Scripts[m.ops.sel]
			popup := name == "p"
			restart := name == "r"
			if !m.ops.scripts.WorkspaceTrusted && !sc.Trusted {
				m.confirmModal.Open(
					"Untrusted Workspace Script",
					fmt.Sprintf("Run %q (%s) in untrusted workspace?", sc.Name, sc.Cmd),
					[]string{"Workspace is not marked trusted in Settings. Confirm to run anyway."},
					confirmPayload{kind: confirmUntrustedScript, wsRef: m.activeWorkspaceRef(), tabRef: sc.Name, isWorktree: popup, wsRoot: boolStr(restart)},
					kit.ConfirmOption{ID: "run", Key: "y", Label: "Run Anyway", Tone: kit.ToneWarning, Primary: true},
					kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
				)
				m.overlay = overlayConfirm
				return nil
			}
			return m.runScriptCmd(appport.RunScriptRequest{
				Workspace: m.activeWorkspaceRef(),
				Name:      sc.Name,
				Popup:     popup,
				InPane:    !popup,
				Restart:   restart,
			})
		}
	case "o":
		if m.ops.sel >= nScripts && m.ops.sel < total {
			pt := m.ops.ports.Ports[m.ops.sel-nScripts]
			u := pt.URL
			if u == "" && pt.Port > 0 {
				u = fmt.Sprintf("http://127.0.0.1:%d", pt.Port)
			}
			if u != "" {
				return m.openExternalURL(u)
			}
		}
	}
	return nil
}

func boolStr(b bool) string {
	if b {
		return "true"
	}
	return ""
}

// --- Cross-Pane Navigation & Theme Helpers ---

func (m *WorkbenchModel) focusPaneByTarget(target string) runtime.Cmd {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil
	}
	for _, p := range m.store.Snapshot.Panes {
		if p.UID == target || strings.EqualFold(p.Ref, target) {
			if p.Collapsed {
				m.pendingFocusUID = p.UID
				return store.ShowPaneCmd(m.opts.Client, p.UID)
			}
			return m.focusPaneByUID(p.UID)
		}
	}
	return m.focusPaneByUID(target)
}

func (m *WorkbenchModel) applyThemeLive(name string) {
	m.setThemeName(name)
}

func (m *WorkbenchModel) openGroupPaneWithID(groupID string) runtime.Cmd {
	for _, p := range m.activeTabAllPanes() {
		if canonicalKind(p.Kind) == "group" {
			var cmds []runtime.Cmd
			if cmd := m.focusPaneByUID(p.UID); cmd != nil {
				cmds = append(cmds, cmd)
			}
			if groupID != "" {
				if cmd := m.forwardToPaneUID(p.UID, group.SelectGroupMsg{PaneUID: p.UID, GroupID: groupID}); cmd != nil {
					cmds = append(cmds, cmd)
				}
			}
			return runtime.Batch(cmds...)
		}
	}
	m.ops.pendingGroupID = groupID
	return m.splitFocused("right", "group")
}

func (m *WorkbenchModel) flushPendingGroupSelect() runtime.Cmd {
	if m.ops.pendingGroupID == "" {
		return nil
	}
	for _, p := range m.store.VisiblePanes() {
		if canonicalKind(p.Kind) == "group" {
			gid := m.ops.pendingGroupID
			m.ops.pendingGroupID = ""
			return m.forwardToPaneUID(p.UID, group.SelectGroupMsg{PaneUID: p.UID, GroupID: gid})
		}
	}
	return nil
}
