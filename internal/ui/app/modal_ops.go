package app

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/render"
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
	runs           []appport.RunSummary
	tasksMode      opsTasksViewMode
	tasksRunID     string
	tasksTaskID    string
	tasksGateID    string
	tasksEvents    []appport.TaskEventSummary
	tasksFilter    string
	tasksFiltering bool
	lastDiffRunID  string
	lastDiffHash   string
	lastDiffText   string
	showDiff       bool

	// Session Restore
	restore appport.RestoreStatus

	// Diagnostics
	diag appport.DiagnosticsSummary

	// Scripts & Ports
	scripts appport.ScriptsListResult
	ports   appport.PortsListResult

	// Live badge & sidebar data
	inboxUnread           int
	inboxReturnTabID      int
	inboxReturnWSID       int
	userName              string
	lastUserToastAt       time.Time
	sidebarGroups         []appport.GroupSummary
	groupPresets          []appport.GroupPresetInfo
	showArchivedGroups    bool
	pendingGroupID        string
	pendingGroupAction    string
	pendingConfigSection  string
	pendingAgentAction    string
	sidebarGroupTarget    string
	sidebarScrollRect     layout.Rect
	sidebarScrollTotal    int
	sidebarScrollVisible  int
	draggingSidebarScroll bool
	gitStatusWSID         int
	gitAhead              int
	gitBehind             int

	// Wave D ecosystem modals, zen mode & transient shutdown/lock state
	zenMode           bool
	pauseEventSub     bool
	lockedPendingKeys []*tcell.EventKey
	toastLog          []toastRecord
	toastFilter       string
	toastFiltering    bool
	projects          []ProjectEntry
	projFilter        string
	projFiltering     bool
	worktrees         []appport.WorktreeInfo
	psRows            []appport.WorkspacePSInfo
	wtFilter          string
	wtFiltering       bool
	wtPorts           []appport.PortInfo
	returnToOps       bool
	todos             []todoEntry
	todoOffline       []string
	todoFilter        string
	todoFiltering     bool
	todoProjFilter    string
	todoCatFilter     string
	todoAgentFilter   string
	launchTools       launchToolsState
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
	case launchToolsLoadedMsg:
		m.handleLaunchToolsLoaded(ev)
		return nil, true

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
		m.handleRunsLoadedPreserveSel(ev.runs)
		return nil, true

	case opsTasksTickMsg:
		if m.overlay == overlayOps && m.ops.kind == opsTasks {
			return m.loadOpsTasksSilentCmd(), true
		}
		return nil, true

	case opsTaskEventsLoadedMsg:
		if ev.err != nil {
			return m.pushToast(kit.ToastError, "Task Events", ev.err.Error()), true
		}
		m.ops.tasksEvents = ev.events
		return nil, true

	case opsVerifyFingerprintMsg:
		if ev.err != nil {
			return m.pushToast(kit.ToastWarning, "Verify Worktree", ev.err.Error()), true
		}
		m.ops.returnToOps = true
		m.confirmModal.Open(
			"Run Confirmed Project Tests?",
			fmt.Sprintf("Execute %q in integration worktree %s?", ev.testCmd, ev.root),
			nil,
			confirmPayload{kind: confirmVerifyTaskTests, runID: ev.runID, testCmd: ev.testCmd, treeHash: ev.hash},
			kit.ConfirmOption{ID: "verify", Key: "y", Label: "Run Tests", Tone: kit.ToneWarning, Primary: true},
			kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
		)
		m.overlay = overlayConfirm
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
			m.ops.tasksMode = opsTasksModeDiff
			m.ops.scroll = 0
		}
		var cmds []runtime.Cmd
		if ev.summary != "" {
			cmds = append(cmds, m.pushToast(kit.ToastSuccess, "Tasks", ev.summary))
		}
		if m.overlay == overlayOps && m.ops.kind == opsTasks {
			cmds = append(cmds, m.loadOpsTasksSilentCmd())
		}
		return runtime.Batch(cmds...), true

	case opsRestoreLoadedMsg:
		if m.ops.kind == opsRestore {
			m.ops.loading = false
		}
		if ev.status.Path != "" || ev.status.Report != nil || len(ev.status.DisposalOptions) > 0 || ev.status.SnapshotErrorKind != "" {
			m.ops.restore = ev.status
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
		var cmds []runtime.Cmd
		if ev.notice != "" {
			cmds = append(cmds, m.pushToast(kit.ToastSuccess, "Restore", ev.notice))
		}
		if ev.refresh {
			cmds = append(cmds, store.RefreshCmd(m.opts.Client, m.store.NextRefreshSeq()))
		}
		return runtime.Batch(cmds...), true

	case startupRestoreCheckedMsg:
		if ev.err == nil {
			m.ops.restore = ev.status
			if shouldPromptStartupRestore(ev.status) && m.overlay == overlayNone {
				m.openRestoreModalWithStatus(ev.status)
			}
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
			if ev.silent {
				return nil, true
			}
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

	case opsGroupPresetsLoadedMsg:
		if ev.err == nil {
			m.ops.groupPresets = ev.presets
			if m.overlay == overlayForm && m.formModal != nil {
				if kind, ok := m.formModal.Data.(formActionKind); ok && kind == formNewGroup {
					m.refreshCreateGroupFormPresets()
				}
			}
		}
		return nil, true

	case opsProjectActionMsg:
		if ev.err != nil {
			return m.pushToast(kit.ToastError, "Projects", ev.err.Error()), true
		}
		if m.opts.ListProjects != nil {
			m.ops.projects = m.opts.ListProjects()
		}
		return m.pushToast(kit.ToastSuccess, "Projects", nonEmptyStr(ev.notice, "Updated projects")), true

	case opsGitStatusLoadedMsg:
		if ev.err == nil && ev.wsID > 0 {
			m.ops.gitStatusWSID = ev.wsID
			m.ops.gitAhead = ev.ahead
			m.ops.gitBehind = ev.behind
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
	if cmd, ok := m.handleOpsGroupMsg(msg); ok {
		return cmd, true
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
	m.ops.tasksMode = opsTasksModeList
	m.ops.tasksRunID = ""
	m.ops.tasksTaskID = ""
	m.ops.tasksFilter = ""
	m.ops.tasksFiltering = false
	m.ops.errText = ""
	m.ops.loading = true
	m.ops.modal.Title = "Orchestration Runs & Tasks"
	m.ops.modal.FooterHints = []kit.KeyHint{
		{Key: "j/k", Label: "Nav"},
		{Key: "/", Label: "Filter"},
		{Key: "Enter", Label: "Detail"},
		{Key: "d", Label: "Diff"},
		{Key: "i", Label: "Integrate"},
		{Key: "v/V", Label: "Verify"},
		{Key: "a", Label: "Events"},
		{Key: "Esc", Label: "Close"},
	}
	m.overlay = overlayOps
	return m.loadOpsTasksCmd()
}

func shouldPromptStartupRestore(st appport.RestoreStatus) bool {
	if st.PauseAutoSave || len(st.DisposalOptions) > 0 {
		return true
	}
	if st.Report != nil && (st.Report.Failed > 0 || st.Report.NeedsVerifyWorkers > 0) {
		return true
	}
	return false
}

func (m *WorkbenchModel) configureRestoreModalHints() {
	hints := []kit.KeyHint{
		{Key: "j/k", Label: "Scroll"},
		{Key: "R", Label: "Restore"},
		{Key: "K", Label: "Keep"},
		{Key: "b", Label: "Backup+Clear"},
		{Key: "u", Label: "Resume"},
		{Key: "r", Label: "Retry"},
	}
	if m.ops.restore.Report != nil && m.ops.restore.Report.NeedsVerifyWorkers > 0 {
		hints = append(hints, kit.KeyHint{Key: "t", Label: "Tasks"})
	}
	hints = append(hints, kit.KeyHint{Key: "Esc", Label: "Close"})
	m.ops.modal.FooterHints = hints
}

func (m *WorkbenchModel) openRestoreModalWithStatus(st appport.RestoreStatus) {
	m.ops.kind = opsRestore
	m.ops.sel = 0
	m.ops.scroll = 0
	m.ops.errText = ""
	m.ops.loading = false
	m.ops.restore = st
	m.ops.modal.Title = "Session Restore Report"
	m.configureRestoreModalHints()
	m.overlay = overlayOps
}

func (m *WorkbenchModel) openRestoreModal() runtime.Cmd {
	m.ops.kind = opsRestore
	m.ops.sel = 0
	m.ops.scroll = 0
	m.ops.errText = ""
	m.ops.loading = true
	m.ops.modal.Title = "Session Restore Report"
	m.configureRestoreModalHints()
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

func (m *WorkbenchModel) openCreateGroupForm() runtime.Cmd {
	presetOpts := []string{"(none)"}
	presetByID := make(map[string]appport.GroupPresetInfo, len(m.ops.groupPresets))
	for _, p := range m.ops.groupPresets {
		if strings.TrimSpace(p.ID) == "" {
			continue
		}
		presetOpts = append(presetOpts, p.ID)
		presetByID[p.ID] = p
	}
	m.formModal.Open("Create Group Channel", "Create", []kit.FormField{
		{ID: "name", Label: "Group Name", Kind: kit.FieldText, Required: true, Placeholder: "e.g. architecture, review"},
		{ID: "preset", Label: "Preset", Kind: kit.FieldSelect, Value: "(none)", Options: presetOpts},
		{ID: "topic", Label: "Topic (optional)", Kind: kit.FieldText, Placeholder: "Channel purpose"},
		{ID: "max_hops", Label: "Max Agent Hops (0-10)", Kind: kit.FieldText, Value: "3", Placeholder: "3"},
		{ID: "dispatch_mode", Label: "Dispatch Mode", Kind: kit.FieldSelect, Value: "parallel", Options: []string{"parallel", "sequential", "independent"}},
	}, formNewGroup)
	m.bindCreateGroupPresetSync(presetByID)
	m.overlay = overlayForm
	if len(m.ops.groupPresets) == 0 {
		return m.loadGroupPresetsCmd()
	}
	return nil
}

func (m *WorkbenchModel) bindCreateGroupPresetSync(presetByID map[string]appport.GroupPresetInfo) {
	if m.formModal == nil {
		return
	}
	m.formModal.Validate = func(values map[string]string, _ map[string]bool) string {
		if raw := strings.TrimSpace(values["max_hops"]); raw != "" {
			n, err := strconv.Atoi(raw)
			if err != nil || n < 0 || n > 10 {
				return "Max Agent Hops must be an integer between 0 and 10"
			}
		}
		return ""
	}
	m.formModal.OnChange = func(fieldID string, f *kit.FormModal) {
		if fieldID != "preset" {
			return
		}
		sel := f.FieldValue("preset")
		if sel == "" || sel == "(none)" {
			f.SetFieldValue("topic", "")
			f.SetFieldValue("max_hops", "3")
			f.SetFieldValue("dispatch_mode", "parallel")
			return
		}
		p, ok := presetByID[sel]
		if !ok {
			return
		}
		f.SetFieldValue("topic", p.Topic)
		hops := 3
		mode := "parallel"
		if p.Policy != nil {
			if p.Policy.MaxAgentHops != nil && *p.Policy.MaxAgentHops >= 0 {
				hops = *p.Policy.MaxAgentHops
			}
			if p.Policy.DispatchMode != nil && strings.TrimSpace(*p.Policy.DispatchMode) != "" {
				mode = strings.TrimSpace(*p.Policy.DispatchMode)
			}
		}
		f.SetFieldValue("max_hops", strconv.Itoa(hops))
		f.SetFieldValue("dispatch_mode", mode)
	}
}

func (m *WorkbenchModel) refreshCreateGroupFormPresets() {
	if m.formModal == nil {
		return
	}
	presetOpts := []string{"(none)"}
	presetByID := make(map[string]appport.GroupPresetInfo, len(m.ops.groupPresets))
	for _, p := range m.ops.groupPresets {
		if strings.TrimSpace(p.ID) == "" {
			continue
		}
		presetOpts = append(presetOpts, p.ID)
		presetByID[p.ID] = p
	}
	for i := range m.formModal.Fields {
		if m.formModal.Fields[i].ID == "preset" {
			m.formModal.Fields[i].Options = presetOpts
			break
		}
	}
	m.bindCreateGroupPresetSync(presetByID)
}

// --- Ops Modal Input Handling ---

func (m *WorkbenchModel) handleOpsPaste(clean string) {
	if clean == "" {
		return
	}
	switch m.ops.kind {
	case opsTasks:
		if m.ops.tasksFiltering {
			m.ops.tasksFilter += clean
			m.ops.sel = 0
		}
	case opsProjects:
		if m.ops.projFiltering {
			m.ops.projFilter += clean
			m.ops.sel = 0
		}
	case opsWorktrees:
		if m.ops.wtFiltering {
			m.ops.wtFilter += clean
			m.ops.sel = 0
		}
	case opsTodos:
		if m.ops.todoFiltering {
			m.ops.todoFilter += clean
			m.ops.sel = 0
		}
	case opsToasts:
		if m.ops.toastFiltering {
			m.ops.toastFilter += clean
			m.ops.sel = 0
		}
	}
}

func (m *WorkbenchModel) handleOpsKey(ev *tcell.EventKey) runtime.Cmd {
	name := kit.NormalizeKey(ev)
	if m.ops.kind == opsTasks && m.ops.tasksFiltering {
		return m.handleOpsTasksFilterKey(ev, name)
	}
	if m.ops.kind == opsProjects && m.ops.projFiltering {
		return m.handleOpsProjectsKeyEvent(ev, name)
	}
	if m.ops.kind == opsToasts && m.ops.toastFiltering {
		return m.handleOpsToastsKeyEvent(ev, name)
	}
	if m.ops.kind == opsWorktrees && m.ops.wtFiltering {
		return m.handleOpsWorktreesKeyEvent(ev, name)
	}
	if m.ops.kind == opsTodos && m.ops.todoFiltering {
		return m.handleOpsTodosKeyEvent(ev, name)
	}
	if name == "escape" || name == "q" || (name == "backspace" && m.ops.kind == opsTasks && m.ops.tasksMode != opsTasksModeList) {
		if m.ops.kind == opsTasks && m.handleOpsTasksBack() {
			return nil
		}
		if name != "backspace" {
			m.closeOverlay()
		}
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
		return m.handleOpsProjectsKeyEvent(ev, name)
	case opsWorktrees:
		return m.handleOpsWorktreesKeyEvent(ev, name)
	case opsTodos:
		return m.handleOpsTodosKeyEvent(ev, name)
	case opsToasts:
		return m.handleOpsToastsKeyEvent(ev, name)
	}
	return nil
}

func (m *WorkbenchModel) opsListItemCount() (int, bool) {
	switch m.ops.kind {
	case opsTasks:
		if m.ops.tasksMode == opsTasksModeList && !m.ops.showDiff {
			return len(m.flatTaskEntries()), true
		}
		return 0, false
	case opsScripts:
		return len(m.ops.scripts.Scripts) + len(m.ops.ports.Ports), true
	case opsProjects:
		return len(m.opsProjectRows()), true
	case opsWorktrees:
		return len(m.filteredWorktreeRows()), true
	case opsTodos:
		return len(m.filteredTodos()), true
	case opsToasts:
		return len(m.filteredToastRecords()), true
	default:
		return 0, false
	}
}

func (m *WorkbenchModel) handleOpsMouse(ev *tcell.EventMouse) runtime.Cmd {
	if m.ops.modal != nil && m.ops.modal.HandleMouse(ev, m.hits) {
		m.closeOverlay()
		return nil
	}
	btns := ev.Buttons()
	if btns&tcell.WheelDown != 0 {
		if count, isList := m.opsListItemCount(); isList {
			if count > 0 {
				m.ops.sel = min(count-1, m.ops.sel+3)
			}
		} else {
			m.ops.scroll += 3
		}
		return nil
	}
	if btns&tcell.WheelUp != 0 {
		if _, isList := m.opsListItemCount(); isList {
			m.ops.sel = max(0, m.ops.sel-3)
		} else {
			m.ops.scroll = max(0, m.ops.scroll-3)
		}
		return nil
	}
	if btns&tcell.ButtonPrimary != 0 && m.hits != nil {
		x, y := ev.Position()
		if tgt, ok := m.hits.Hit(x, y); ok && tgt.Kind == render.HitButton && strings.HasPrefix(tgt.ID, "ops:row:") {
			idx := tgt.Index
			if count, isList := m.opsListItemCount(); isList && idx >= 0 && idx < count {
				wasSel := m.ops.sel == idx
				m.ops.sel = idx
				if wasSel || m.isDoubleClick(tgt.ID) {
					return m.handleOpsKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
				}
			}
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
	case "pagedown":
		m.ops.scroll += 10
	case "pageup":
		m.ops.scroll = max(0, m.ops.scroll-10)
	case "K", "shift+k":
		return m.disposeSessionCmd("keep")
	case "R", "shift+r":
		return m.restoreSessionNowCmd()
	case "r":
		return m.retryRestoreCmd()
	case "b":
		return m.disposeSessionCmd("backup_and_clear")
	case "u":
		return m.disposeSessionCmd("resume_autosave")
	case "t":
		return m.openTasksModal()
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
	case "pagedown":
		m.ops.scroll += 10
	case "pageup":
		m.ops.scroll = max(0, m.ops.scroll-10)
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
	case "pagedown":
		if total > 0 {
			m.ops.sel = min(total-1, m.ops.sel+10)
		}
	case "pageup":
		m.ops.sel = max(0, m.ops.sel-10)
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

func (m *WorkbenchModel) findPaneByTarget(target string) *appport.PaneInfo {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil
	}
	for i := range m.store.Snapshot.Panes {
		p := &m.store.Snapshot.Panes[i]
		if p.UID == target || strings.EqualFold(p.Ref, target) ||
			(p.PaneID > 0 && strings.EqualFold(fmt.Sprintf("p%d", p.PaneID), target)) ||
			strings.EqualFold(p.Title, target) {
			return p
		}
	}
	return nil
}

func (m *WorkbenchModel) focusPaneByTarget(target string) runtime.Cmd {
	target = strings.TrimSpace(target)
	if target == "" {
		return nil
	}
	if p := m.findPaneByTarget(target); p != nil {
		if p.Collapsed {
			m.pendingFocusUID = p.UID
			return store.ShowPaneCmd(m.opts.Client, p.UID)
		}
		return m.focusPaneByUID(p.UID)
	}
	return m.focusPaneByUID(target)
}

func (m *WorkbenchModel) applyThemeLive(name string) {
	m.setThemeName(name)
}
