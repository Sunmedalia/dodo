package files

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
	responsiveSplitMin     = 56
	defaultTreeLimit       = 2000
	defaultSearchLimit     = 200
	defaultPreviewMaxBytes = 1 << 20
)

var _ pane.Model = (*Model)(nil)

// OpenFileMsg instructs the Files pane to open a workspace file preview and
// optionally jump to a 1-based line number inside kit.CodeView.
type OpenFileMsg struct {
	PaneUID string
	Path    string
	Line    int
}

type inputMode uint8

const (
	inputNone inputMode = iota
	inputFilter
	inputSearch
	inputPreviewSearch
)

type focusSide uint8

const (
	focusTree focusSide = iota
	focusPreview
)

// Internal async messages produced by Model's runtime.Cmds.
type treeLoadedMsg struct {
	paneUID string
	wsID    int
	seq     uint64
	result  appport.FilesTreeResult
	err     error
}

type previewLoadedMsg struct {
	paneUID        string
	wsID           int
	seq            uint64
	path           string
	jumpLine       int
	preserveScroll bool
	result         appport.FilePreviewResult
	err            error
}

type searchLoadedMsg struct {
	paneUID string
	wsID    int
	seq     uint64
	query   string
	result  appport.FileSearchResult
	err     error
}

// Model implements pane.Model for the workspace Files Explorer & Code Preview
// pane, consuming strictly appport.FilesPort plus pure internal/ui packages.
type Model struct {
	paneUID     string
	workspaceID int
	port        appport.FilesPort

	initialized bool
	loadingTree bool
	hasTree     bool
	treeSeq     uint64
	previewSeq  uint64
	searchSeq   uint64

	tree       appport.FilesTreeResult
	expanded   map[string]bool
	treeList   *kit.VirtualList
	searchList *kit.VirtualList
	codeView   *kit.CodeView
	mdView     *kit.MarkdownView
	hits       *render.HitMap

	preview               appport.FilePreviewResult
	previewLoaded         bool
	previewLoading        bool
	previewJumpLine       int
	previewErr            string
	markdownRaw           bool
	markdownAutoRawSearch bool
	previewSearchQuery    string

	filterQuery   string
	searchQuery   string
	searchResult  appport.FileSearchResult
	showingSearch bool

	inputMode inputMode
	input     singleLineInput

	focus         focusSide
	narrowPreview bool
	leftRect      layout.Rect
	rightRect     layout.Rect

	noticeText    string
	noticeTone    kit.BadgeTone
	lastMouseBtns tcell.ButtonMask

	lastWidth  int
	lastHeight int
}

// New constructs a Files Explorer pane backed strictly by appport.FilesPort.
func New(paneUID string, workspaceID int, files appport.FilesPort) *Model {
	prefix := paneUID
	if prefix == "" {
		prefix = "files"
	}
	treeList := kit.NewVirtualList(prefix + ":tree")
	treeList.HitKind = render.HitSidebarItem
	treeList.ShowScrollbar = true

	searchList := kit.NewVirtualList(prefix + ":search")
	searchList.HitKind = render.HitSidebarItem
	searchList.ShowScrollbar = true

	codeView := kit.NewCodeView(prefix + ":code")
	codeView.ShowLineNumbers = true
	codeView.ShowScrollbar = true
	codeView.ShowCursor = true

	mdView := kit.NewMarkdownView(prefix+":md", nil)
	mdView.ShowScrollbar = true
	mdView.Opts.AllowFrontmatter = true
	mdView.Opts.ShowCodeLineNums = true

	return &Model{
		paneUID:     paneUID,
		workspaceID: workspaceID,
		port:        files,
		expanded:    make(map[string]bool),
		treeList:    treeList,
		searchList:  searchList,
		codeView:    codeView,
		mdView:      mdView,
		hits:        render.NewHitMap(),
	}
}

// Init triggers the initial asynchronous workspace file tree load.
func (m *Model) Init() runtime.Cmd {
	if m == nil {
		return nil
	}
	m.initialized = true
	return m.loadTreeCmd(m.workspaceID)
}

// OpenFile returns a runtime.Cmd that loads path into CodeView and jumps to
// the 1-based line number (if line > 0).
func (m *Model) OpenFile(filePath string, line int) runtime.Cmd {
	if m == nil || strings.TrimSpace(filePath) == "" {
		return nil
	}
	if m.isNarrow(m.lastWidth) {
		m.narrowPreview = true
	}
	return m.loadPreviewCmd(m.workspaceID, filePath, line)
}

// Kind returns the canonical pane kind ("files").
func (m *Model) Kind() string {
	return string(layout.PaneFiles)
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
	return "Files"
}

// Badge returns a concise entry/hit count badge for pane chrome.
func (m *Model) Badge() string {
	if m == nil {
		return ""
	}
	if m.showingSearch {
		return fmt.Sprintf("%d hits", len(m.searchResult.Hits))
	}
	if m.filterQuery != "" {
		return fmt.Sprintf("%d match", len(m.tree.Entries))
	}
	if len(m.tree.Entries) > 0 {
		return fmt.Sprintf("%d", len(m.tree.Entries))
	}
	return ""
}

// AcceptsRawKeys reports whether an inline filter or workspace search input is active.
func (m *Model) AcceptsRawKeys() bool {
	if m == nil {
		return false
	}
	return m.inputMode != inputNone
}

// FooterHints returns contextual key hints for the workbench status bar.
func (m *Model) FooterHints() []pane.Hint {
	if m == nil {
		return nil
	}
	switch m.inputMode {
	case inputFilter:
		return []pane.Hint{
			{Key: "Enter", Label: "Apply"},
			{Key: "Esc", Label: "Clear"},
		}
	case inputSearch:
		return []pane.Hint{
			{Key: "Enter", Label: "Search"},
			{Key: "Esc", Label: "Cancel"},
		}
	case inputPreviewSearch:
		return []pane.Hint{
			{Key: "Enter", Label: "Find"},
			{Key: "Esc", Label: "Clear"},
		}
	}
	if (m.isNarrow(m.lastWidth) && m.narrowPreview) || (!m.isNarrow(m.lastWidth) && m.focus == focusPreview) {
		hints := []pane.Hint{
			{Key: "j/k", Label: "Move"},
			{Key: "/", Label: "Find"},
			{Key: "v", Label: "Select"},
			{Key: "w", Label: "Wrap"},
			{Key: "@", Label: "Agent"},
			{Key: "y/Y", Label: "Copy"},
		}
		if isMarkdownFile(previewDisplayPath(m.preview)) {
			hints = append(hints, pane.Hint{Key: "m", Label: "Raw/MD"})
		}
		if m.isNarrow(m.lastWidth) {
			hints = append(hints, pane.Hint{Key: "Esc", Label: "Tree"})
		}
		return hints
	}
	if m.showingSearch {
		return []pane.Hint{
			{Key: "j/k", Label: "Hit"},
			{Key: "Enter", Label: "Jump"},
			{Key: "y", Label: "Copy path"},
			{Key: "Esc", Label: "Tree"},
		}
	}
	return []pane.Hint{
		{Key: "j/k", Label: "Move"},
		{Key: "Enter", Label: "Open"},
		{Key: "f", Label: "Filter"},
		{Key: "F", Label: "Search"},
		{Key: "y", Label: "Copy path"},
	}
}

// PreviewScrollY returns the current vertical scroll line of the CodeView preview.
func (m *Model) PreviewScrollY() int {
	if m == nil || m.codeView == nil {
		return 0
	}
	return m.codeView.ScrollY
}

// PreviewPath returns the currently loaded preview relative or absolute path.
func (m *Model) PreviewPath() string {
	if m == nil {
		return ""
	}
	return previewDisplayPath(m.preview)
}

// ShowingNarrowPreview reports whether the narrow single-column preview is active.
func (m *Model) ShowingNarrowPreview() bool {
	if m == nil {
		return false
	}
	return m.narrowPreview
}

// ShowingSearch reports whether workspace ripgrep search results are displayed.
func (m *Model) ShowingSearch() bool {
	if m == nil {
		return false
	}
	return m.showingSearch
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
		initCmd = m.loadTreeCmd(m.workspaceID)
	} else if !m.initialized {
		m.initialized = true
		initCmd = m.loadTreeCmd(m.effectiveWorkspaceID(ctx))
	}

	var cmd runtime.Cmd
	switch ev := msg.(type) {
	case treeLoadedMsg:
		if ev.paneUID == m.paneUID {
			cmd = m.handleTreeLoaded(ev, ctx)
		}
	case previewLoadedMsg:
		if ev.paneUID == m.paneUID {
			cmd = m.handlePreviewLoaded(ev, ctx)
		}
	case searchLoadedMsg:
		if ev.paneUID == m.paneUID {
			cmd = m.handleSearchLoaded(ev, ctx)
		}
	case OpenFileMsg:
		cmd = m.handleOpenFileMsg(ev, ctx)
	case *OpenFileMsg:
		if ev != nil {
			cmd = m.handleOpenFileMsg(*ev, ctx)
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
		if m.inputMode != inputNone && m.input.Insert(ev.Text) {
			if m.inputMode == inputFilter {
				m.filterQuery = m.input.Value()
				m.showingSearch = false
				cmd = m.loadTreeCmd(m.effectiveWorkspaceID(ctx))
			} else if m.inputMode == inputPreviewSearch {
				m.previewSearchQuery = m.input.Value()
				m.codeView.SetSearch(m.previewSearchQuery)
				m.mdView.SetSearch(m.previewSearchQuery, thForPreview(ctx.Theme))
			}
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

func (m *Model) isNarrow(width int) bool {
	if width <= 0 {
		width = m.lastWidth
	}
	return width > 0 && width < responsiveSplitMin
}

func (m *Model) resetWorkspaceState() {
	m.treeSeq++
	m.previewSeq++
	m.searchSeq++
	m.loadingTree = false
	m.previewLoading = false
	m.tree = appport.FilesTreeResult{WorkspaceID: m.workspaceID}
	clear(m.expanded)
	m.treeList.SetCount(0)
	m.searchList.SetCount(0)
	m.preview = appport.FilePreviewResult{}
	m.previewLoaded = false
	m.previewErr = ""
	m.previewJumpLine = 0
	m.markdownRaw = false
	m.markdownAutoRawSearch = false
	m.previewSearchQuery = ""
	m.codeView.StartLine = 1
	m.codeView.SetContent("", "")
	m.mdView.SetContent("", "")
	m.filterQuery = ""
	m.searchQuery = ""
	m.searchResult = appport.FileSearchResult{}
	m.showingSearch = false
	m.inputMode = inputNone
	m.input.Clear()
	m.narrowPreview = false
	m.noticeText = ""
}

func (m *Model) handleEventEnvelope(ev appport.EventEnvelope, ctx pane.Context) runtime.Cmd {
	wsID := m.effectiveWorkspaceID(ctx)
	if ev.WorkspaceID != 0 && wsID > 0 && ev.WorkspaceID != wsID {
		return nil
	}
	if ev.NeedsResync() ||
		strings.HasPrefix(ev.Type, "file.") ||
		strings.HasPrefix(ev.Type, "review.") {
		treeCmd := m.loadTreeCmd(wsID)
		var prevCmd runtime.Cmd
		if p := previewDisplayPath(m.preview); p != "" && m.previewLoaded {
			prevCmd = m.loadPreviewOptsCmd(wsID, p, 0, true)
		}
		return runtime.Batch(treeCmd, prevCmd)
	}
	return nil
}

func (m *Model) handleFocusAction(act pane.FocusActionMsg, _ pane.Context) runtime.Cmd {
	if act.PaneUID != "" && m.paneUID != "" && act.PaneUID != m.paneUID {
		return nil
	}
	if strings.EqualFold(strings.TrimSpace(act.Action), "search") {
		m.enterSearchInput()
	}
	return nil
}

func (m *Model) handleOpenFileMsg(msg OpenFileMsg, ctx pane.Context) runtime.Cmd {
	if msg.PaneUID != "" && m.paneUID != "" && msg.PaneUID != m.paneUID {
		return nil
	}
	target := strings.TrimSpace(msg.Path)
	if target == "" {
		return nil
	}
	// Highlight matching entry in tree if currently visible.
	for i, ent := range m.tree.Entries {
		if ent.RelPath == target || ent.Path == target {
			m.treeList.Select(i)
			break
		}
	}
	if m.isNarrow(ctx.Width) {
		m.narrowPreview = true
	} else {
		m.focus = focusPreview
	}
	return m.loadPreviewCmd(m.effectiveWorkspaceID(ctx), target, msg.Line)
}

func (m *Model) handleTreeLoaded(msg treeLoadedMsg, ctx pane.Context) runtime.Cmd {
	if msg.seq != 0 && msg.seq < m.treeSeq {
		return nil
	}
	curWS := m.effectiveWorkspaceID(ctx)
	if curWS > 0 {
		if msg.wsID > 0 && msg.wsID != curWS {
			return nil
		}
		if msg.result.WorkspaceID > 0 && msg.result.WorkspaceID != curWS {
			return nil
		}
	}
	m.loadingTree = false
	m.hasTree = true
	if msg.err != nil {
		m.setNotice(kit.ToneError, "Files load failed: "+msg.err.Error(), ctx)
		return nil
	}

	prevKey := ""
	if ent, ok := m.selectedTreeEntry(); ok {
		prevKey = entryKey(ent)
	}

	m.tree = msg.result
	m.tree.Entries = append([]appport.FilesTreeEntry(nil), msg.result.Entries...)
	m.treeList.SetCount(len(m.tree.Entries))

	if len(m.tree.Entries) == 0 {
		return nil
	}

	nextIdx := m.treeList.Selection
	if prevKey != "" {
		for i, ent := range m.tree.Entries {
			if entryKey(ent) == prevKey {
				nextIdx = i
				break
			}
		}
	}
	if nextIdx < 0 {
		nextIdx = 0
	}
	if nextIdx >= len(m.tree.Entries) {
		nextIdx = len(m.tree.Entries) - 1
	}
	m.treeList.Select(nextIdx)

	// In wide mode, auto-preview the first file if nothing is loaded yet.
	if !m.previewLoaded && !m.previewLoading && !m.showingSearch && !m.isNarrow(ctx.Width) {
		if ent, ok := m.selectedTreeEntry(); ok && !ent.Dir {
			return m.loadPreviewCmd(m.effectiveWorkspaceID(ctx), entryKey(ent), 0)
		}
	}
	return nil
}

func (m *Model) handlePreviewLoaded(msg previewLoadedMsg, ctx pane.Context) runtime.Cmd {
	if msg.seq != 0 && msg.seq < m.previewSeq {
		return nil
	}
	curWS := m.effectiveWorkspaceID(ctx)
	if curWS > 0 {
		if msg.wsID > 0 && msg.wsID != curWS {
			return nil
		}
		if msg.result.WorkspaceID > 0 && msg.result.WorkspaceID != curWS {
			return nil
		}
	}
	m.previewLoading = false
	if msg.err != nil {
		m.preview = appport.FilePreviewResult{Path: msg.path, RelPath: msg.path}
		m.previewLoaded = false
		m.previewErr = msg.err.Error()
		m.setNotice(kit.ToneError, "Preview failed: "+msg.err.Error(), ctx)
		return nil
	}
	prevPath := previewDisplayPath(m.preview)
	prevStartLine := max(1, m.preview.StartLine)
	prevScrollY := m.codeView.ScrollY
	prevTopLine := prevStartLine + prevScrollY
	m.preview = msg.result
	m.preview.Lines = append([]string(nil), msg.result.Lines...)
	m.previewLoaded = true
	m.previewErr = ""
	m.previewJumpLine = msg.jumpLine

	if m.preview.Binary {
		m.codeView.StartLine = 1
		m.codeView.SetContent("", "")
		m.mdView.SetContent("", "")
		return nil
	}

	langPath := previewDisplayPath(m.preview)
	content := strings.Join(m.preview.Lines, "\n")
	if prevPath != langPath {
		m.markdownRaw = msg.jumpLine > 0
		m.markdownAutoRawSearch = false
		m.previewSearchQuery = ""
	} else if msg.jumpLine > 0 {
		m.markdownRaw = true
		m.markdownAutoRawSearch = false
	}
	newStartLine := max(1, m.preview.StartLine)
	m.codeView.StartLine = newStartLine
	m.codeView.SetContent(langPath, content)
	if prevPath != "" && prevPath == langPath && prevStartLine != newStartLine && m.codeView.SelectActive {
		m.codeView.SelectAnchor = max(0, m.codeView.SelectAnchor+(prevStartLine-newStartLine))
	}
	if isMarkdownFile(langPath) {
		m.mdView.SetContent(langPath, content)
	} else {
		m.mdView.SetContent("", "")
	}

	var searchActive string
	if m.previewSearchQuery != "" {
		searchActive = m.previewSearchQuery
	} else if m.showingSearch && m.searchQuery != "" {
		searchActive = m.searchQuery
	}
	m.codeView.SetSearch(searchActive)
	m.mdView.SetSearch(searchActive, thForPreview(ctx.Theme))

	if msg.jumpLine > 0 {
		targetIdx := max(0, msg.jumpLine-newStartLine)
		m.codeView.ScrollToLine(targetIdx)
	} else if msg.preserveScroll && prevPath != "" && prevPath == langPath {
		m.codeView.ScrollY = max(0, prevTopLine-newStartLine)
		m.codeView.ClampScroll()
	} else {
		m.codeView.Top()
	}
	return nil
}

func (m *Model) handleSearchLoaded(msg searchLoadedMsg, ctx pane.Context) runtime.Cmd {
	if msg.seq != 0 && msg.seq < m.searchSeq {
		return nil
	}
	curWS := m.effectiveWorkspaceID(ctx)
	if curWS > 0 {
		if msg.wsID > 0 && msg.wsID != curWS {
			return nil
		}
		if msg.result.WorkspaceID > 0 && msg.result.WorkspaceID != curWS {
			return nil
		}
	}
	if msg.err != nil {
		m.setNotice(kit.ToneError, "Search failed: "+msg.err.Error(), ctx)
		return nil
	}
	m.searchQuery = msg.query
	m.searchResult = msg.result
	m.searchResult.Hits = append([]appport.FileSearchHit(nil), msg.result.Hits...)
	m.showingSearch = true
	m.searchList.SetCount(len(m.searchResult.Hits))
	if len(m.searchResult.Hits) > 0 {
		m.searchList.Top()
		first := m.searchResult.Hits[0]
		m.setNotice(kit.ToneInfo, fmt.Sprintf("Found %d match(es) for %q", len(m.searchResult.Hits), msg.query), ctx)
		return m.loadPreviewCmd(m.effectiveWorkspaceID(ctx), hitPath(first), first.Line)
	}
	m.setNotice(kit.ToneWarning, fmt.Sprintf("No matches for %q", msg.query), ctx)
	return nil
}
