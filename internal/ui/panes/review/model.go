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
	gitLog               appport.GitLogResult
	gitBranches          appport.GitBranchesResult
	gitDiffStaged        bool
	historyFocusBranches bool
	gitFileList          *kit.VirtualList
	gitLogList           *kit.VirtualList
	gitBranchList        *kit.VirtualList
	gitModal             gitModalKind
	gitModalTarget       string
	gitForm              *kit.FormModal
	gitConfirm           *kit.ConfirmModal
	gitExt               gitExtState

	initialized bool
	loading     bool
	loadSeq     uint64
	hasLoaded   bool

	snapshot appport.ReviewSnapshot
	files    []appport.ReviewFileSummary
	selected int
	expanded map[string]expandedHunk

	fileList *kit.VirtualList
	diffView *kit.DiffView
	hits     *render.HitMap

	queueVis queueVisibility
	focus    focusSide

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

	return &Model{
		paneUID:       paneUID,
		workspaceID:   workspaceID,
		port:          review,
		expanded:      make(map[string]expandedHunk),
		fileList:      fileList,
		diffView:      diffView,
		gitFileList:   gitFileList,
		gitLogList:    gitLogList,
		gitBranchList: gitBranchList,
		hits:          render.NewHitMap(),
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
	return m.searchEditing || m.gitModal != gitModalNone || m.hasGitExtModal()
}

// FooterHints returns contextual key hints for the workbench status bar.
func (m *Model) FooterHints() []pane.Hint {
	if m == nil {
		return nil
	}
	if m.searchEditing {
		return []pane.Hint{
			{Key: "Enter", Label: "Find"},
			{Key: "Esc", Label: "Cancel"},
		}
	}
	if m.searchQuery != "" {
		return []pane.Hint{
			{Key: "n/N", Label: "Match"},
			{Key: "]/[", Label: "Hunk"},
			{Key: "Esc", Label: "Clear search"},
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
		initCmd = runtime.Batch(m.refreshCmd(m.workspaceID), m.gitStatusCmd(m.workspaceID))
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
	m.files = nil
	m.selected = -1
	clear(m.expanded)
	m.fileList.SetCount(0)
	m.diffView.SetUnifiedDiff("", "")
	m.bannerText = ""
	m.bannerStale = false
	m.gitStatus = appport.GitStatusResult{}
	m.gitLog = appport.GitLogResult{}
	m.gitBranches = appport.GitBranchesResult{}
	m.gitFileList.SetCount(0)
	m.gitLogList.SetCount(0)
	m.gitBranchList.SetCount(0)
	m.gitModal = gitModalNone
	m.gitForm = nil
	m.gitConfirm = nil
	m.gitExt = gitExtState{}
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
	switch strings.ToLower(strings.TrimSpace(act.Action)) {
	case "toggle_diff_mode":
		m.toggleDiffMode(ctx)
	case "search":
		m.openSearch()
	}
	return nil
}

func (m *Model) handleListLoaded(msg reviewListLoadedMsg, ctx pane.Context) runtime.Cmd {
	if msg.seq != 0 && msg.seq < m.loadSeq {
		return nil
	}
	curWS := m.effectiveWorkspaceID(ctx)
	if curWS > 0 {
		if msg.wsID > 0 && msg.wsID != curWS {
			return nil
		}
		if msg.snapshot.WorkspaceID > 0 && msg.snapshot.WorkspaceID != curWS {
			return nil
		}
	}
	m.loading = false
	m.hasLoaded = true
	if msg.err != nil {
		m.setBanner(kit.ToneError, "Review load failed: "+msg.err.Error(), false, ctx)
		return nil
	}

	prevPath := ""
	prevHunk := m.diffView.CurrentHunk()
	prevScrollY := m.diffView.ScrollY
	if cur, ok := m.SelectedFile(); ok {
		prevPath = cur.Path
	}

	m.snapshot = msg.snapshot
	m.files = append([]appport.ReviewFileSummary(nil), msg.snapshot.Files...)
	m.pruneExpanded()
	m.fileList.SetCount(len(m.files))

	if len(m.files) == 0 {
		m.selected = -1
		if m.activeTab == tabReview {
			m.diffView.SetUnifiedDiff("", "")
		}
		return nil
	}

	nextIdx := m.selected
	if prevPath != "" {
		for i, f := range m.files {
			if f.Path == prevPath {
				nextIdx = i
				break
			}
		}
	}
	if nextIdx < 0 {
		nextIdx = 0
	}
	if nextIdx >= len(m.files) {
		nextIdx = len(m.files) - 1
	}
	sameFile := prevPath != "" && m.files[nextIdx].Path == prevPath
	m.selected = nextIdx
	m.fileList.Select(nextIdx)
	targetHunk := prevHunk
	if m.pendingAdvancePath != "" {
		advPath := m.pendingAdvancePath
		advHunk := m.pendingAdvanceHunk
		m.pendingAdvancePath = ""
		m.pendingAdvanceHunk = -1
		if sameFile && m.files[nextIdx].Path == advPath {
			if nextH := nextPendingHunkIndex(m.files[nextIdx], advHunk); nextH >= 0 {
				targetHunk = nextH
			}
		}
	}
	if m.activeTab == tabReview {
		m.syncDiffView(sameFile, targetHunk, prevScrollY)
	}
	return nil
}

func nextPendingHunkIndex(f appport.ReviewFileSummary, decidedIdx int) int {
	if len(f.Hunks) == 0 {
		return -1
	}
	if decidedIdx >= 0 && decidedIdx < len(f.Hunks) {
		st := strings.ToLower(strings.TrimSpace(f.Hunks[decidedIdx].Status))
		if st != "accepted" && st != "rejected" {
			return -1
		}
	}
	for i := decidedIdx + 1; i < len(f.Hunks); i++ {
		st := strings.ToLower(strings.TrimSpace(f.Hunks[i].Status))
		if st != "accepted" && st != "rejected" {
			return i
		}
	}
	for i := 0; i < len(f.Hunks); i++ {
		st := strings.ToLower(strings.TrimSpace(f.Hunks[i].Status))
		if st != "accepted" && st != "rejected" {
			return i
		}
	}
	return -1
}

func (m *Model) pruneExpanded() {
	if len(m.expanded) == 0 {
		return
	}
	valid := make(map[string]struct{}, len(m.files)*2)
	for _, f := range m.files {
		if len(f.Hunks) > 0 {
			for hi := range f.Hunks {
				valid[expandKey(f.Path, f.Revision, hi)] = struct{}{}
			}
		} else {
			prefix := fmt.Sprintf("%s#%d#", f.Path, f.Revision)
			for k := range m.expanded {
				if strings.HasPrefix(k, prefix) {
					valid[k] = struct{}{}
				}
			}
		}
	}
	for k := range m.expanded {
		if _, ok := valid[k]; !ok {
			delete(m.expanded, k)
		}
	}
}

func (m *Model) handleDecisionDone(msg reviewDecisionDoneMsg, ctx pane.Context) runtime.Cmd {
	decKey := fmt.Sprintf("%s#%d", msg.path, msg.revision)
	if m.decisionInFlight == decKey {
		m.decisionInFlight = ""
	}
	curWS := m.effectiveWorkspaceID(ctx)
	if msg.wsID > 0 && curWS > 0 && msg.wsID != curWS {
		return nil
	}
	if msg.err != nil {
		if appport.IsCode(msg.err, appport.CodeStalePrecondition) {
			text := fmt.Sprintf("Stale review precondition (%s): %s — refreshed", msg.relPath, msg.err.Error())
			m.setBanner(kit.ToneWarning, text, true, ctx)
			return m.refreshCmd(msg.wsID)
		}
		m.setBanner(kit.ToneError, fmt.Sprintf("Review %s failed: %s", msg.action, msg.err.Error()), false, ctx)
		return nil
	}

	if !msg.result.Applied {
		detail := msg.result.Message
		if detail == "" {
			detail = "change not applied"
		}
		m.setBanner(kit.ToneWarning, fmt.Sprintf("Review %s: %s", msg.action, detail), false, ctx)
		return m.refreshCmd(msg.wsID)
	}

	label := msg.relPath
	if label == "" {
		label = msg.path
	}
	var notice string
	switch msg.action {
	case "accept":
		notice = "Accepted file " + label
	case "reject":
		notice = "Rejected file " + label
	case "accept_hunk":
		notice = fmt.Sprintf("Accepted hunk #%d in %s", msg.hunkIdx+1, label)
		m.pendingAdvancePath = msg.path
		m.pendingAdvanceHunk = msg.hunkIdx
	case "reject_hunk":
		notice = fmt.Sprintf("Rejected hunk #%d in %s", msg.hunkIdx+1, label)
		m.pendingAdvancePath = msg.path
		m.pendingAdvanceHunk = msg.hunkIdx
	case "undo_accept":
		notice = "Undid accept for " + label
	default:
		notice = fmt.Sprintf("Applied %s on %s", msg.action, label)
	}
	m.setBanner(kit.ToneSuccess, notice, false, ctx)
	return m.refreshCmd(msg.wsID)
}

func (m *Model) handleContextExpanded(msg reviewContextExpandedMsg, ctx pane.Context) runtime.Cmd {
	key := expandKey(msg.path, msg.rev, msg.hunkIdx)
	if m.expandingKey == key {
		m.expandingKey = ""
	}
	curWS := m.effectiveWorkspaceID(ctx)
	if msg.wsID > 0 && curWS > 0 && msg.wsID != curWS {
		return nil
	}
	if msg.err != nil {
		m.setBanner(kit.ToneError, "Expand context failed: "+msg.err.Error(), false, ctx)
		return nil
	}
	cur := m.expanded[key]
	if len(msg.res.Above) > 0 {
		mergedAbove := make([]appport.ReviewDiffLine, 0, len(msg.res.Above)+len(cur.Above))
		mergedAbove = append(mergedAbove, msg.res.Above...)
		mergedAbove = append(mergedAbove, cur.Above...)
		cur.Above = mergedAbove
	}
	if len(msg.res.Below) > 0 {
		mergedBelow := make([]appport.ReviewDiffLine, 0, len(cur.Below)+len(msg.res.Below))
		mergedBelow = append(mergedBelow, cur.Below...)
		mergedBelow = append(mergedBelow, msg.res.Below...)
		cur.Below = mergedBelow
	}
	if msg.dir == "up" || msg.dir == "both" {
		cur.RemainingAbove = msg.res.RemainingAbove
		cur.HasAbove = true
	}
	if msg.dir == "down" || msg.dir == "both" {
		cur.RemainingBelow = msg.res.RemainingBelow
		cur.HasBelow = true
	}
	m.expanded[key] = cur

	if m.activeTab == tabReview {
		if f, ok := m.SelectedFile(); ok && f.Path == msg.path && f.Revision == msg.rev {
			prevScroll := m.diffView.ScrollY
			m.syncDiffView(true, msg.hunkIdx, prevScroll)
		}
	}
	m.setBanner(
		kit.ToneInfo,
		fmt.Sprintf("Expanded context (+%d above / +%d below)", len(msg.res.Above), len(msg.res.Below)),
		false,
		ctx,
	)
	return nil
}
