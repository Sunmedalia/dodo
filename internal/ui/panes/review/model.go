package review

import (
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

const (
	defaultExpandLines = 15
	responsiveQueueMin = 64
	defaultHistLimit   = 50
	defaultGitExtLimit = 30
)

var _ pane.Model = (*Model)(nil)

type queueVisibility uint8

const (
	queueAuto queueVisibility = iota
	queueShown
	queueHidden
)

type focusSide uint8

const (
	focusQueue focusSide = iota
	focusDiff
)

type historySubTab uint8

const (
	histSubCommits historySubTab = iota
	histSubBranches
	histSubStashes
)

type historyPaneFocus uint8

const (
	histFocusList historyPaneFocus = iota
	histFocusFiles
	histFocusDiff
)

// Internal async messages produced by Model's runtime.Cmds.
type reviewListLoadedMsg struct {
	paneUID  string
	wsID     int
	seq      uint64
	snapshot appport.ReviewSnapshot
	err      error
}

type reviewDecisionDoneMsg struct {
	paneUID  string
	wsID     int
	path     string
	relPath  string
	revision uint64
	hunkIdx  int
	action   string
	result   appport.ReviewDecisionResult
	err      error
}

type reviewContextExpandedMsg struct {
	paneUID string
	wsID    int
	path    string
	rev     uint64
	hunkIdx int
	dir     string
	res     appport.ReviewHunkContext
	err     error
}

// Model implements pane.Model for the diff review pane, consuming strictly
// appport.ReviewPort plus pure internal/ui packages.
type Model struct {
	paneUID     string
	workspaceID int
	port        appport.ReviewPort
	gitPort     appport.GitPort

	activeTab            workbenchTab
	gitStatus            appport.GitStatusResult
	gitFilesFiltered     []appport.GitFileStatus
	gitLog               appport.GitLogResult
	gitBranches          appport.GitBranchesResult
	gitDiffStaged        bool
	historySub           historySubTab
	historyFocusBranches bool
	historyFocus         historyPaneFocus
	historyFilterEditing bool
	historyFilterInput   singleLineInput
	historyFilterQuery   string
	historyLimit         int
	changesFilterEditing bool
	changesFilterInput   singleLineInput
	changesFilterQuery   string
	gitFileList          *kit.VirtualList
	gitLogList           *kit.VirtualList
	gitBranchList        *kit.VirtualList
	gitStashList         *kit.VirtualList
	gitCommitFilesList   *kit.VirtualList
	gitModal             gitModalKind
	gitModalTarget       string
	gitForm              *kit.FormModal
	gitConfirm           *kit.ConfirmModal
	gitExt               gitExtState
	gitWorkspaceGen      uint64
	gitStatusSeq         uint64
	gitDiffSeq           uint64
	gitLogSeq            uint64
	gitBranchesSeq       uint64
	gitMutating          bool
	gitPushing           bool
	pendingGitHunk       int
	gitDiffBinary        bool
	lastDiffRect         layout.Rect

	initialized bool
	loading     bool
	loadSeq     uint64
	hasLoaded   bool

	snapshot appport.ReviewSnapshot
	allFiles []appport.ReviewFileSummary
	files    []appport.ReviewFileSummary
	selected int
	expanded map[string]expandedHunk

	fileList *kit.VirtualList
	diffView *kit.DiffView
	hits     *render.HitMap

	queueVis       queueVisibility
	focus          focusSide
	defaultMode    string
	manualDiffMode bool

	queueFilterEditing bool
	queueFilterInput   singleLineInput
	queueFilterQuery   string

	pendingAdvancePath string
	pendingAdvanceHunk int

	searchEditing bool
	searchInput   singleLineInput
	searchQuery   string

	bannerText  string
	bannerTone  kit.BadgeTone
	bannerStale bool

	decisionInFlight string
	expandingKey     string
	lastMouseBtns    tcell.ButtonMask

	lastWidth  int
	lastHeight int
}

// New constructs a Review pane backed strictly by appport.ReviewPort.
func New(paneUID string, workspaceID int, review appport.ReviewPort) *Model {
	idPrefix := paneUID
	if idPrefix == "" {
		idPrefix = "review"
	}
	fileList := kit.NewVirtualList(idPrefix + ":files")
	fileList.HitKind = render.HitSidebarItem
	fileList.ShowScrollbar = true

	diffView := kit.NewDiffView(idPrefix + ":diff")
	diffView.ShowLineNumbers = true
	diffView.ShowScrollbar = true
	diffView.ShowHunkActions = true

	gitFileList := kit.NewVirtualList(idPrefix + ":git_files")
	gitFileList.HitKind = render.HitSidebarItem
	gitFileList.ShowScrollbar = true

	gitLogList := kit.NewVirtualList(idPrefix + ":git_log")
	gitLogList.HitKind = render.HitSidebarItem
	gitLogList.ShowScrollbar = true

	gitBranchList := kit.NewVirtualList(idPrefix + ":git_branches")
	gitBranchList.HitKind = render.HitSidebarItem
	gitBranchList.ShowScrollbar = true

	gitStashList := kit.NewVirtualList(idPrefix + ":git_stashes")
	gitStashList.HitKind = render.HitSidebarItem
	gitStashList.ShowScrollbar = true

	gitCommitFilesList := kit.NewVirtualList(idPrefix + ":git_commit_files")
	gitCommitFilesList.HitKind = render.HitSidebarItem
	gitCommitFilesList.ShowScrollbar = true

	m := &Model{
		paneUID:            paneUID,
		workspaceID:        workspaceID,
		port:               review,
		expanded:           make(map[string]expandedHunk),
		fileList:           fileList,
		diffView:           diffView,
		gitFileList:        gitFileList,
		gitLogList:         gitLogList,
		gitBranchList:      gitBranchList,
		gitStashList:       gitStashList,
		gitCommitFilesList: gitCommitFilesList,
		historyLimit:       defaultHistLimit,
		hits:               render.NewHitMap(),
	}
	m.initGitExtWidgets(idPrefix)
	return m
}

// SetDefaultViewMode configures the initial/updated review diff mode ("unified"|"split").
func (m *Model) SetDefaultViewMode(mode string, force bool) {
	if m == nil || m.diffView == nil {
		return
	}
	clean := strings.ToLower(strings.TrimSpace(mode))
	if clean != "split" {
		clean = "unified"
	}
	m.defaultMode = clean
	if m.manualDiffMode && !force {
		return
	}
	want := kit.DiffModeUnified
	if clean == "split" {
		want = kit.DiffModeSplit
	}
	if m.diffView.Mode != want {
		m.diffView.SetMode(want)
	}
	if force {
		m.manualDiffMode = false
	}
}

// Init triggers the initial asynchronous review file list load.
func (m *Model) Init() runtime.Cmd {
	if m == nil {
		return nil
	}
	m.initialized = true
	return runtime.Batch(m.refreshCmd(m.workspaceID), m.gitStatusCmd(m.workspaceID))
}

// Kind returns the canonical pane kind ("diff").
func (m *Model) Kind() string {
	return string(layout.PaneDiff)
}

// PaneUID returns this pane's unique identifier.
func (m *Model) PaneUID() string {
	if m == nil {
		return ""
	}
	return m.paneUID
}

// Title returns the pane header title.
func (m *Model) Title() string {
	return "Review"
}

// Badge returns a compact pending-review count badge for pane chrome.
func (m *Model) Badge() string {
	if m == nil {
		return ""
	}
	pending := m.pendingCount()
	if pending > 0 {
		return fmt.Sprintf("%d pending", pending)
	}
	return ""
}

// AcceptsRawKeys reports whether the pane is actively capturing text input.
func (m *Model) AcceptsRawKeys() bool {
	if m == nil {
		return false
	}
	return m.searchEditing || m.queueFilterEditing || m.changesFilterEditing ||
		m.historyFilterEditing || m.gitExt.prSearchEditing || m.gitExt.issueSearchEditing ||
		m.gitModal != gitModalNone || m.hasGitExtModal()
}

// FooterHints returns contextual key hints for the workbench status bar.
func (m *Model) FooterHints() []pane.Hint {
	if m == nil {
		return nil
	}
	if m.queueFilterEditing || m.changesFilterEditing || m.historyFilterEditing {
		return []pane.Hint{
			{Key: "Enter", Label: "Apply"},
			{Key: "Esc", Label: "Clear"},
		}
	}
	if m.gitExt.prSearchEditing || m.gitExt.issueSearchEditing {
		return []pane.Hint{
			{Key: "Enter", Label: "Search"},
			{Key: "Esc", Label: "Clear"},
		}
	}
	if m.searchEditing {
		return []pane.Hint{
			{Key: "Enter", Label: "Find"},
			{Key: "Esc", Label: "Cancel"},
		}
	}
	if m.searchQuery != "" && (m.activeTab == tabReview || m.activeTab == tabGitChanges) {
		return []pane.Hint{
			{Key: "n/N", Label: "Match"},
			{Key: "]/[", Label: "Hunk"},
			{Key: "Esc", Label: "Clear search"},
		}
	}
	switch m.activeTab {
	case tabGitChanges:
		return []pane.Hint{
			{Key: "j/k", Label: "Nav"},
			{Key: "s/S/U", Label: "Stage"},
			{Key: "d", Label: "Staged"},
			{Key: "x", Label: "Discard"},
			{Key: "c", Label: "Commit"},
			{Key: "P/F/f", Label: "Push/Pull/Fetch"},
			{Key: "z", Label: "Stash"},
			{Key: "v/w", Label: "Split/Wrap"},
			{Key: "/", Label: "Filter"},
		}
	case tabGitHistory:
		switch m.historySub {
		case histSubBranches:
			return []pane.Hint{
				{Key: "j/k", Label: "Nav"},
				{Key: "Enter", Label: "Switch"},
				{Key: "n", Label: "New"},
				{Key: "m", Label: "Merge"},
				{Key: "R/D", Label: "Ren/Del"},
				{Key: "{/}", Label: "Subtab"},
				{Key: "/", Label: "Filter"},
			}
		case histSubStashes:
			return []pane.Hint{
				{Key: "j/k", Label: "Nav"},
				{Key: "s", Label: "Stash"},
				{Key: "p/a/d", Label: "Pop/Apply/Drop"},
				{Key: "{/}", Label: "Subtab"},
				{Key: "/", Label: "Filter"},
			}
		default:
			return []pane.Hint{
				{Key: "j/k", Label: "Nav"},
				{Key: "Tab/h/l", Label: "Focus"},
				{Key: "m", Label: "+50"},
				{Key: "{/}", Label: "Subtab"},
				{Key: "v/w", Label: "Split/Wrap"},
				{Key: "/", Label: "Filter"},
			}
		}
	case tabGitPRs:
		if m.gitExt.prShowDiff {
			return []pane.Hint{
				{Key: "j/k", Label: "Nav"},
				{Key: "Tab", Label: "Focus"},
				{Key: "]/[", Label: "File"},
				{Key: "v/w", Label: "Split/Wrap"},
				{Key: "d/Esc", Label: "Back"},
			}
		}
		return []pane.Hint{
			{Key: "j/k", Label: "Nav"},
			{Key: "Tab", Label: "Focus"},
			{Key: "d", Label: "Diff"},
			{Key: "r/M", Label: "Rev/Merge"},
			{Key: "C/c", Label: "Co/Branch"},
			{Key: "n", Label: "New"},
			{Key: "F//", Label: "State/Find"},
			{Key: "#/o", Label: "Jump/Web"},
		}
	case tabGitIssues:
		return []pane.Hint{
			{Key: "j/k", Label: "Nav"},
			{Key: "Tab", Label: "Focus"},
			{Key: "n", Label: "New"},
			{Key: "r/x", Label: "Comment/State"},
			{Key: "F//", Label: "State/Find"},
			{Key: "#/o", Label: "Jump/Web"},
			{Key: "y/A", Label: "URL/Agent"},
		}
	}
	return []pane.Hint{
		{Key: "j/k", Label: "Nav"},
		{Key: "Tab", Label: "Focus"},
		{Key: "]/[", Label: "Hunk"},
		{Key: "a/r", Label: "Hunk✓/✗"},
		{Key: "A/R", Label: "File✓/✗"},
		{Key: "v", Label: "Split"},
		{Key: "w", Label: "Wrap"},
		{Key: "o", Label: "Open"},
		{Key: "e", Label: "Ctx"},
	}
}

// DiffMode returns the active Unified or Split diff mode.
func (m *Model) DiffMode() kit.DiffMode {
	if m == nil || m.diffView == nil {
		return kit.DiffModeUnified
	}
	return m.diffView.Mode
}

// SelectedFile returns the currently selected ReviewFileSummary, if any.
func (m *Model) SelectedFile() (appport.ReviewFileSummary, bool) {
	if m == nil || m.selected < 0 || m.selected >= len(m.files) {
		return appport.ReviewFileSummary{}, false
	}
	return m.files[m.selected], true
}

// CurrentHunk returns the 0-based active hunk index in the current diff, or -1 if none.
func (m *Model) CurrentHunk() int {
	if m == nil || m.diffView == nil {
		return -1
	}
	return m.diffView.CurrentHunk()
}

// Banner returns the current in-pane status/error banner text and tone.
func (m *Model) Banner() (string, kit.BadgeTone) {
	if m == nil {
		return "", kit.ToneNeutral
	}
	return m.bannerText, m.bannerTone
}

// Update handles MVU messages and returns asynchronous commands.
func (m *Model) Update(msg runtime.Msg, ctx pane.Context) runtime.Cmd {
	if m == nil {
		return nil
	}
	if ctx.Width > 0 {
		m.lastWidth = ctx.Width
	}
	if ctx.Height > 0 {
		m.lastHeight = ctx.Height
	}

	var initCmd runtime.Cmd
	if ctx.WorkspaceID > 0 && ctx.WorkspaceID != m.workspaceID {
		m.workspaceID = ctx.WorkspaceID
		m.resetWorkspaceState()
		m.initialized = true
		wsReload := []runtime.Cmd{m.refreshCmd(m.workspaceID), m.gitStatusCmd(m.workspaceID)}
		switch m.activeTab {
		case tabGitHistory:
			wsReload = append(wsReload, m.gitLogCmd(m.workspaceID), m.gitBranchesCmd(m.workspaceID), m.gitListStashesCmd(m.workspaceID))
		case tabGitPRs:
			wsReload = append(wsReload, m.gitListPRsCmd(m.workspaceID))
		case tabGitIssues:
			wsReload = append(wsReload, m.gitListIssuesCmd(m.workspaceID))
		}
		initCmd = runtime.Batch(wsReload...)
	} else if !m.initialized {
		m.initialized = true
		wsID := m.effectiveWorkspaceID(ctx)
		initCmd = runtime.Batch(m.refreshCmd(wsID), m.gitStatusCmd(wsID))
	}

	if gitCmd, handled := m.handleGitMsg(msg, ctx); handled {
		return runtime.Batch(initCmd, gitCmd)
	}

	var cmd runtime.Cmd
	switch ev := msg.(type) {
	case reviewListLoadedMsg:
		if ev.paneUID == m.paneUID {
			cmd = m.handleListLoaded(ev, ctx)
		}
	case reviewDecisionDoneMsg:
		if ev.paneUID == m.paneUID {
			cmd = m.handleDecisionDone(ev, ctx)
		}
	case reviewContextExpandedMsg:
		if ev.paneUID == m.paneUID {
			cmd = m.handleContextExpanded(ev, ctx)
		}
	case store.EventEnvelopeMsg:
		cmd = m.handleEventEnvelope(ev.Event, ctx)
	case pane.FocusActionMsg:
		cmd = m.handleFocusAction(ev, ctx)
	case *pane.FocusActionMsg:
		if ev != nil {
			cmd = m.handleFocusAction(*ev, ctx)
		}
	case runtime.KeyMsg:
		if ev.EventKey != nil {
			cmd = m.handleKey(ev.EventKey, ctx)
		}
	case runtime.PasteMsg:
		if m.hasGitExtModal() && m.gitExt.form != nil {
			m.gitExt.form.HandlePaste(ev.Text)
		} else if m.gitModal != gitModalNone && m.gitForm != nil {
			m.gitForm.HandlePaste(ev.Text)
		} else if m.queueFilterEditing && m.queueFilterInput.Insert(ev.Text) {
			m.applyReviewQueueFilter(m.queueFilterInput.Value())
		} else if m.changesFilterEditing && m.changesFilterInput.Insert(ev.Text) {
			m.applyChangesFilter(m.changesFilterInput.Value())
		} else if m.historyFilterEditing && m.historyFilterInput.Insert(ev.Text) {
			m.historyFilterQuery = m.historyFilterInput.Value()
			m.clampHistorySelections()
			cmd = m.syncHistoryCommitFilesCmd(m.effectiveWorkspaceID(ctx))
		} else if m.gitExt.prSearchEditing && m.gitExt.prSearchInput.Insert(ev.Text) {
			// Wait for Enter in remote PR search
		} else if m.gitExt.issueSearchEditing && m.gitExt.issueSearchInput.Insert(ev.Text) {
			// Wait for Enter in remote Issue search
		} else if m.searchEditing && m.searchInput.Insert(ev.Text) {
			m.applySearch(m.searchInput.Value())
		}
	case runtime.MouseMsg:
		if ev.EventMouse != nil {
			cmd = m.handleMouse(ev.EventMouse, ctx)
		}
	case runtime.ResizeMsg:
		if ev.Width > 0 {
			m.lastWidth = ev.Width
		}
		if ev.Height > 0 {
			m.lastHeight = ev.Height
		}
	}

	return runtime.Batch(initCmd, cmd)
}

func (m *Model) effectiveWorkspaceID(ctx pane.Context) int {
	if ctx.WorkspaceID > 0 {
		return ctx.WorkspaceID
	}
	return m.workspaceID
}

func (m *Model) resetWorkspaceState() {
	m.loadSeq++
	m.loading = false
	m.decisionInFlight = ""
	m.expandingKey = ""
	m.snapshot = appport.ReviewSnapshot{WorkspaceID: m.workspaceID}
	m.allFiles = nil
	m.files = nil
	m.selected = -1
	clear(m.expanded)
	m.fileList.SetCount(0)
	m.diffView.SetUnifiedDiff("", "")
	m.bannerText = ""
	m.bannerStale = false
	m.queueFilterEditing = false
	m.queueFilterInput.Clear()
	m.queueFilterQuery = ""
	m.changesFilterEditing = false
	m.changesFilterInput.Clear()
	m.changesFilterQuery = ""
	m.historyFilterEditing = false
	m.historyFilterInput.Clear()
	m.historyFilterQuery = ""
	m.gitStatus = appport.GitStatusResult{}
	m.gitFilesFiltered = nil
	m.gitLog = appport.GitLogResult{}
	m.gitBranches = appport.GitBranchesResult{}
	m.gitFileList.SetCount(0)
	m.gitLogList.SetCount(0)
	m.gitBranchList.SetCount(0)
	if m.gitStashList != nil {
		m.gitStashList.SetCount(0)
	}
	if m.gitCommitFilesList != nil {
		m.gitCommitFilesList.SetCount(0)
	}
	m.gitModal = gitModalNone
	m.gitForm = nil
	m.gitConfirm = nil
	m.gitMutating = false
	m.gitPushing = false
	idPrefix := m.paneUID
	if idPrefix == "" {
		idPrefix = "review"
	}
	m.gitWorkspaceGen++
	m.gitExt = gitExtState{}
	m.initGitExtWidgets(idPrefix)
}

func (m *Model) handleEventEnvelope(ev appport.EventEnvelope, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	if ev.WorkspaceID != 0 && wsID > 0 && ev.WorkspaceID != wsID {
		return nil
	}
	if ev.NeedsResync() ||
		strings.HasPrefix(ev.Type, "review.") ||
		strings.HasPrefix(ev.Type, "file.") ||
		strings.HasPrefix(ev.Type, "git.") {
		return runtime.Batch(m.refreshCmd(wsID), m.gitStatusCmd(wsID))
	}
	return nil
}

func (m *Model) handleFocusAction(act pane.FocusActionMsg, ctx pane.Context) runtime.Cmd {
	if act.PaneUID != "" && m.paneUID != "" && act.PaneUID != m.paneUID {
		return nil
	}
	wsID := m.effectiveWorkspaceID(ctx)
	switch strings.ToLower(strings.TrimSpace(act.Action)) {
	case "toggle_diff_mode":
		m.toggleDiffMode(ctx)
	case "search":
		if m.activeTab == tabGitChanges {
			m.openChangesFilter()
		} else if m.activeTab == tabGitHistory {
			m.openHistoryFilter()
		} else if m.activeTab == tabGitPRs {
			m.openPRSearch()
		} else if m.activeTab == tabGitIssues {
			m.openIssueSearch()
		} else {
			m.openSearch()
		}
	case "tab:review", "review":
		return m.switchWorkbenchTab(tabReview, ctx)
	case "tab:changes", "changes":
		return m.switchWorkbenchTab(tabGitChanges, ctx)
	case "git.history":
		if m.gitPort != nil {
			return m.switchWorkbenchTab(tabGitHistory, ctx)
		}
	case "git.branches":
		if m.gitPort != nil {
			m.historySub = histSubBranches
			m.historyFocusBranches = true
			return m.switchWorkbenchTab(tabGitHistory, ctx)
		}
	case "git.pr":
		if m.gitAdv() != nil {
			return m.switchWorkbenchTab(tabGitPRs, ctx)
		}
	case "git.issues":
		if m.gitAdv() != nil {
			return m.switchWorkbenchTab(tabGitIssues, ctx)
		}
	case "git.commit":
		if m.gitPort != nil {
			if m.activeTab != tabGitChanges {
				cmd := m.switchWorkbenchTab(tabGitChanges, ctx)
				m.openCommitModal()
				return cmd
			}
			m.openCommitModal()
		}
	case "git.fetch":
		if m.gitAdv() != nil {
			return m.gitSyncCmdCtx(wsID, appport.GitSyncRequest{WorkspaceID: wsID, Op: "fetch"}, ctx)
		}
	case "git.pull":
		if m.gitAdv() != nil {
			return m.gitSyncCmdCtx(wsID, appport.GitSyncRequest{WorkspaceID: wsID, Op: "pull"}, ctx)
		}
	case "git.push":
		if m.gitAdv() != nil {
			m.openPushConfirmCtx(ctx)
		}
	case "git.stash":
		if m.gitAdv() != nil {
			m.openStashPushModal()
		}
	case "git.pr_create":
		if m.gitAdv() != nil {
			cmd := m.switchWorkbenchTab(tabGitPRs, ctx)
			m.openCreatePRModal()
			return cmd
		}
	case "git.issue_create":
		if m.gitAdv() != nil {
			cmd := m.switchWorkbenchTab(tabGitIssues, ctx)
			m.openCreateIssueModal()
			return cmd
		}
	}
	return nil
}
