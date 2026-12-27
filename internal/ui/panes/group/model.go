package group

import (
	"fmt"
	"strings"
	"time"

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
	defaultMessagesLimit = 120
	membersRailMinWidth  = 84
	railMinWidth         = 22
	railMaxWidth         = 56
	railMinChatWidth     = 34
)

var (
	_ pane.Model                   = (*Model)(nil)
	_ pane.StatusIndicatorProvider = (*Model)(nil)
)

// SelectGroupMsg asks a Group pane to switch to a specific group ID or name.
type SelectGroupMsg struct {
	PaneUID string
	GroupID string
}

type focusArea uint8

const (
	focusComposer focusArea = iota
	focusTimeline
	focusMembers
)

type scopeFilterKind uint8

const (
	scopeAll scopeFilterKind = iota
	scopeKey
	scopeTasks
)

func (s scopeFilterKind) label() string {
	switch s {
	case scopeKey:
		return "Key"
	case scopeTasks:
		return "Tasks"
	default:
		return "All"
	}
}

type railTabKind uint8

const (
	railTabMembers railTabKind = iota
	railTabManage
)

type modalKind uint8

const (
	modalNone modalKind = iota
	modalSwitchGroup
	modalAddMember
	modalAddMemberConfig
	modalEditMember
	modalCreateGroup
	modalEditTopic
	modalPolicy
	modalGoal
	modalCouncil
	modalTask
	modalRecordDecision
	modalDecisions
	modalSearch
	modalRounds
	modalPresets
	modalSummarize
	modalRetryPicker
	modalRemovePicker
	modalAdminPicker
	modalPausedRounds
	modalHelp
	modalManageMembers
	modalHistory
	modalPasteEdit
	modalConfirmClear
	modalConfirmArchive
	modalConfirmDelete
	modalConfirmRemoveMember
	modalConfirmRetryDispatch
	modalConfirmExportOverwrite
	modalConfirmTask
	modalContextMenu
)

type groupDraft struct {
	text           string
	replyToCode    string
	roundRef       string
	scope          scopeFilterKind
	filterSender   string
	searchQuery    string
	timelineScroll int
	followBottom   bool
	historyFromSeq int64
}

type popupItem struct {
	label     string
	detail    string
	category  string
	insert    string
	directRun bool
	filePath  string
	matches   []int
	section   bool
}

type groupCmdCategorySpec struct {
	key   string
	title string
}

var groupCmdCategories = []groupCmdCategorySpec{
	{"chat", "Chat & Dispatch"},
	{"review", "Review & Decisions"},
	{"members", "Members & Control"},
	{"group", "Group & History"},
}

type pendingTaskConfirm struct {
	agentID   string
	roundRoot int64
	rootCode  string
	spec      string
	decisions []appport.GroupMessageSummary
}

type groupSlashSpec struct {
	cmd       string
	args      string
	category  string
	desc      string
	directRun bool
	secondary bool
}

var groupSlashCommands = []groupSlashSpec{
	// Chat & Dispatch
	{"/goal", "[@lead [--max-waves N] <objective>]", "chat", "Delegate & verify goal with coordinator", true, false},
	{"/discuss", "@a @b <question>", "chat", "Start multi-agent discussion round", false, false},
	{"/any", "@a @b <question>", "chat", "First responder claims & answers", false, false},
	{"/task", "[@alias <instructions>]", "chat", "Launch worktree task linked to round", true, false},
	{"/stop", "[@alias]", "chat", "Stop active group or member dispatches", true, false},
	{"/retry", "[@alias [round]]", "chat", "Retry a failed or timed-out dispatch", true, false},
	{"/continue", "[hops]", "chat", "Resume Loop Guard paused round", true, false},
	// Review & Decisions
	{"/council", "[@a @b --chair @c <prompt>]", "review", "Run 3-stage anonymous council review", true, false},
	{"/critique", "[@a @b] [round] [--no-anonymous]", "review", "Critique responses in a round", true, false},
	{"/summarize", "[@alias [round]]", "review", "Ask a member to summarize a round", true, false},
	{"/decision", "[--supersede #ref] [outcome]", "review", "Record or inspect confirmed decisions", true, false},
	{"/decisions", "", "review", "Open confirmed decisions list", true, true},
	{"/tasks", "", "review", "Open orchestration tasks dashboard", true, true},
	// Members & Control
	{"/add", "", "members", "Add agent or pane member to group", true, false},
	{"/members", "", "members", "Open Manage members tab", true, false},
	{"/wake", "[@alias...]", "members", "Wake offline member(s)", true, false},
	{"/hide", "[@alias...]", "members", "Hide online member pane(s)", true, false},
	{"/reopen", "[@alias...]", "members", "Reopen offline member(s)", true, true},
	{"/admin", "[@alias [on|off]]", "members", "Grant or revoke member admin role", true, false},
	{"/remove", "[@alias]", "members", "Remove a member from group", true, false},
	{"/compact", "[@alias]", "members", "Compact member conversation context", true, false},
	// Group & History
	{"/round", "[seq|code|all]", "group", "Focus or pick a discussion round", true, false},
	{"/filter", "[all|key|tasks|@alias]", "group", "Filter timeline scope or sender", true, false},
	{"/search", "[query]", "group", "Search messages across group history", true, false},
	{"/switch", "", "group", "Switch active group channel", true, false},
	{"/new", "[name] [--preset id] [topic]", "group", "Create a new group channel", true, false},
	{"/topic", "[text]", "group", "Edit group topic", true, false},
	{"/policy", "", "group", "Configure routing & Loop Guard policy", true, false},
	{"/export", "[path]", "group", "Export group transcript as Markdown", true, false},
	{"/archive", "[unarchive|show]", "group", "Archive, restore, or list archived groups", true, false},
	{"/unarchive", "[name]", "group", "Restore an archived group", true, true},
	{"/archived", "", "group", "Toggle archived groups visibility", true, true},
	{"/clear", "", "group", "Clear group history & reset sessions", true, false},
	{"/presets", "", "group", "Browse group presets", true, true},
	{"/help", "", "group", "Show group keyboard & command reference", true, false},
	{"/delete", "", "group", "Permanently delete active group", true, true},
}

// Model implements pane.Model for Dodo's multi-agent @mention Group chat pane.
type Model struct {
	paneUID     string
	workspaceID int
	groupsPort  appport.GroupPort
	membersPort appport.GroupMemberPort
	filesPort   appport.FilesPort
	configPort  appport.ConfigPort

	initialized bool
	loading     bool
	hasLoaded   bool
	listSeq     uint64
	detailSeq   uint64
	searchSeq   uint64
	filesSeq    uint64

	boundGroupID    string
	groups          []appport.GroupSummary
	includeArchived bool
	activeGroupID   string
	activeGroup     appport.GroupSummary
	members         []appport.GroupMemberSummary
	messages        []appport.GroupMessageSummary
	filtered        []appport.GroupMessageSummary
	dispatches      []appport.GroupDispatch
	historyDisp     map[string][]appport.GroupDispatch
	liveStates      []appport.GroupDispatchLive
	livePollActive  bool
	lastLivePollAt  time.Time
	liveTickIdx     int
	candidates      []appport.GroupCandidate
	presets         []appport.GroupPresetInfo
	recentRounds    []appport.GroupRoundSummary
	decisions       []appport.GroupMessageSummary
	decisionsCount  int
	includeSup      bool
	searchResults   []appport.GroupMessageSummary
	modelCatalogs   map[string]appport.GroupMemberModelsResult
	nativeModels    []string

	hasMoreHistory bool
	loadingEarlier bool
	historyFromSeq int64
	anchorCode     string
	anchorMsgCode  string
	anchorRowDelta int
	restoreAnchor  bool

	scope           scopeFilterKind
	focusedRoundRef string
	focusedRound    *appport.GroupRound
	latestRound     *appport.GroupRound
	filterSender    string
	searchQuery     string
	replyToCode     string
	drafts          map[string]groupDraft
	lastSubmitted   string

	// Persistent composer history & clipboard.
	workspaceRoot   string
	historyPath     string
	historyScope    string
	historyLoaded   bool
	clipboardTextFn func() (string, error)
	pasteEditID     int

	// Workspace file autocomplete cache & MRU.
	fileEntries     []appport.FilesTreeEntry
	fileEntriesRoot string
	mruFiles        []string
	lastFileQuery   string

	// Right rail state.
	membersPref       int // 0=auto, 1=shown, -1=hidden
	railTab           railTabKind
	railWidth         int
	draggingRail      bool
	railDivX          int
	railFilter        string
	railFilterFocus   bool
	railListScroll    int
	railTotalH        int
	railViewH         int
	railScrollbarRect layout.Rect
	draggingRailSB    bool
	selectedManage    int

	focus                 focusArea
	timelineScroll        int
	lastTimelineTotal     int
	lastTimelineViewH     int
	timelineScrollbarRect layout.Rect
	draggingTimelineSB    bool
	followBottom          bool
	ensureSelVisible      bool
	selectedMsg           int
	memberList            *kit.VirtualList
	composer              *kit.MultilineComposer
	mdCache               *kit.MarkdownCache

	// Autocomplete popup for @alias / @file / /command inside composer.
	popupOpen     bool
	popupKind     rune
	popupItems    []popupItem
	popupSelected int

	// Modals & context menus.
	activeModal           modalKind
	picker                *kit.FuzzyPicker
	formModal             *kit.FormModal
	confirmModal          *kit.ConfirmModal
	contextMenu           *kit.ContextMenu
	pendingAddCand        *appport.GroupCandidate
	pendingEditMember     *appport.GroupMemberSummary
	pendingRemoveMember   *appport.GroupMemberSummary
	pendingRetryDispatch  *appport.GroupDispatch
	pendingRetryMsg       *appport.GroupMessageSummary
	pendingTask           *pendingTaskConfirm
	pendingExportPath     string
	pendingExportMarkdown string
	wakingGroups          map[string]bool
	autoCreatedDefault    bool
	reopenSwitcherPending bool

	noticeText    string
	noticeTone    kit.BadgeTone
	hits          *render.HitMap
	lastMouseBtns tcell.ButtonMask
	lastWidth     int
	lastHeight    int
	timelineRect  layout.Rect
	membersRect   layout.Rect
	composerRect  layout.Rect
	lastNow       time.Time
}

// New constructs a Group chat pane backed strictly by narrow appport interfaces.
func New(
	paneUID string,
	workspaceID int,
	groups appport.GroupPort,
	members appport.GroupMemberPort,
	files appport.FilesPort,
) *Model {
	prefix := paneUID
	if prefix == "" {
		prefix = "group"
	}
	ml := kit.NewVirtualList(prefix + ":members")
	ml.HitKind = render.HitSidebarItem
	ml.ShowScrollbar = true

	comp := kit.NewMultilineComposer(prefix + ":composer")
	comp.Prompt = "@ "
	comp.Placeholder = "Message group · @alias, @file, or /help…"
	comp.Focused = true
	comp.ZIndex = 10

	return &Model{
		paneUID:       paneUID,
		workspaceID:   workspaceID,
		groupsPort:    groups,
		membersPort:   members,
		filesPort:     files,
		memberList:    ml,
		composer:      comp,
		mdCache:       kit.NewMarkdownCache(256),
		contextMenu:   kit.NewContextMenu(prefix + ":menu"),
		drafts:        make(map[string]groupDraft),
		historyDisp:   make(map[string][]appport.GroupDispatch),
		modelCatalogs: make(map[string]appport.GroupMemberModelsResult),
		wakingGroups:  make(map[string]bool),
		followBottom:  true,
		selectedMsg:   -1,
		hits:          render.NewHitMap(),
	}
}

// SetConfigPort injects optional ConfigPort for native provider/model lookup in member forms.
func (m *Model) SetConfigPort(cfg appport.ConfigPort) {
	if m != nil {
		m.configPort = cfg
	}
}

// SetBoundGroupID records the server-persisted PaneInfo.GroupID for this group pane.
func (m *Model) SetBoundGroupID(groupID string) {
	if m == nil {
		return
	}
	groupID = strings.TrimSpace(groupID)
	m.boundGroupID = groupID
	if groupID != "" && m.activeGroupID == "" {
		m.activeGroupID = groupID
	}
}

// ActiveGroupID returns the currently active group ID displayed by this pane.
func (m *Model) ActiveGroupID() string {
	if m == nil {
		return ""
	}
	return m.activeGroupID
}

func (m *Model) advPort() appport.GroupAdvancedPort {
	if m == nil || m.groupsPort == nil {
		return nil
	}
	p, _ := m.groupsPort.(appport.GroupAdvancedPort)
	return p
}

func (m *Model) collabPort() appport.GroupCollabPort {
	if m == nil || m.groupsPort == nil {
		return nil
	}
	p, _ := m.groupsPort.(appport.GroupCollabPort)
	return p
}

// Init triggers the initial asynchronous group list fetch.
func (m *Model) Init() runtime.Cmd {
	if m == nil {
		return nil
	}
	m.initialized = true
	return runtime.Batch(m.loadGroupsCmd(), m.loadPresetsCmd(), m.loadWorkspaceRootCmd())
}

// Kind returns "group".
func (m *Model) Kind() string { return "group" }

// PaneUID returns this pane's unique identifier.
func (m *Model) PaneUID() string {
	if m == nil {
		return ""
	}
	return m.paneUID
}

// Title returns the active group's name or "Group".
func (m *Model) Title() string {
	if m != nil && strings.TrimSpace(m.activeGroup.Name) != "" {
		return "#" + strings.TrimSpace(m.activeGroup.Name)
	}
	return "Group"
}

// Badge returns a compact member/attention badge for pane chrome.
func (m *Model) Badge() string {
	if m == nil {
		return ""
	}
	if m.activeGroup.LoopGuard.Paused {
		return "paused"
	}
	if len(m.members) == 0 {
		return ""
	}
	return fmt.Sprintf("%d", len(m.members))
}

// StatusIndicator implements pane.StatusIndicatorProvider for workbench multi-pane headers.
func (m *Model) StatusIndicator() pane.StatusIndicator {
	if m == nil {
		return pane.StatusIndicator{}
	}
	for _, ls := range m.liveStates {
		if ls.Status == "permission" || ls.Phase == "permission" {
			return pane.StatusIndicator{Glyph: "⚠", Label: "perm", Tone: "warning"}
		}
	}
	for _, mem := range m.members {
		if strings.EqualFold(mem.Status, "permission") {
			return pane.StatusIndicator{Glyph: "⚠", Label: "perm", Tone: "warning"}
		}
	}
	if m.activeGroup.LoopGuard.Paused {
		return pane.StatusIndicator{Glyph: "⏸", Label: "paused", Tone: "warning"}
	}
	activeCount := len(m.liveStates)
	if activeCount == 0 {
		for _, d := range m.dispatches {
			if !isTerminalDispatch(d.Status) {
				activeCount++
			}
		}
	}
	if activeCount > 0 {
		return pane.StatusIndicator{Glyph: "●", Label: fmt.Sprintf("%d active", activeCount), Tone: "info"}
	}
	if m.activeGroup.Archived {
		return pane.StatusIndicator{Glyph: "◌", Label: "archived", Tone: ""}
	}
	return pane.StatusIndicator{Glyph: "#", Tone: "success"}
}

// AcceptsRawKeys reports whether composer, rail filter, or active modal owns keystrokes.
func (m *Model) AcceptsRawKeys() bool {
	if m == nil {
		return false
	}
	return m.focus == focusComposer || m.activeModal != modalNone || (m.focus == focusMembers && m.railFilterFocus)
}

// FooterHints returns concise key hints for the StatusBar.
func (m *Model) FooterHints() []pane.Hint {
	if m == nil {
		return nil
	}
	if m.focus == focusComposer {
		return []pane.Hint{
			{Key: "Enter", Label: "Send"},
			{Key: "@", Label: "Mention/File"},
			{Key: "/", Label: "Commands"},
			{Key: "Tab", Label: "Browse"},
			{Key: "Ctrl+R", Label: "History"},
		}
	}
	return []pane.Hint{
		{Key: "i", Label: "Write"},
		{Key: "f", Label: "Filter"},
		{Key: "/", Label: "Search"},
		{Key: "m", Label: "Members"},
		{Key: "a", Label: "Add"},
		{Key: "p", Label: "Policy"},
		{Key: "s", Label: "Switch"},
	}
}

// ClaimsCtrlP reports whether the Group pane currently owns Ctrl+P for an
// active autocomplete popup or modal picker (so shell Quick Open yields).
func (m *Model) ClaimsCtrlP() bool {
	if m == nil {
		return false
	}
	return m.popupOpen || m.activeModal != modalNone
}

// SelectionViewport returns the timeline viewport bounds above the composer
// and beside the members rail so shell drag-selection clips cleanly.
func (m *Model) SelectionViewport() layout.Rect {
	if m == nil {
		return layout.Rect{}
	}
	return m.timelineRect
}

// Update handles MVU messages and returns async commands.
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
	m.lastNow = time.Now()

	var initCmd runtime.Cmd
	if !m.initialized {
		m.initialized = true
		initCmd = runtime.Batch(m.loadGroupsCmd(), m.loadPresetsCmd(), m.loadWorkspaceRootCmd())
	}

	var cmd runtime.Cmd
	switch ev := msg.(type) {
	case groupsLoadedMsg:
		if ev.paneUID == m.paneUID {
			cmd = m.handleGroupsLoaded(ev, ctx)
		}
	case groupDetailLoadedMsg:
		if ev.paneUID == m.paneUID {
			cmd = m.handleDetailLoaded(ev, ctx)
		}
	case groupEarlierLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleEarlierLoaded(ev, ctx)
		}
	case groupDispatchesLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleDispatchesLoaded(ev)
		}
	case groupLiveStateLoadedMsg:
		if ev.paneUID == m.paneUID {
			cmd = m.handleLiveStateLoaded(ev)
		}
	case runtime.FrameTickMsg:
		cmd = m.handleFrameTick(ev.Now)
	case groupRoundLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleRoundLoaded(ev, ctx)
		}
	case groupLatestRoundLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleLatestRoundLoaded(ev)
		}
	case groupRetryRoundLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleRetryRoundLoaded(ev, ctx)
		}
	case groupTaskRoundLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleTaskRoundLoaded(ev, ctx)
		}
	case groupWorkspaceRootLoadedMsg:
		if ev.paneUID == m.paneUID && ev.root != "" {
			m.workspaceRoot = ev.root
		}
	case groupClipboardTextMsg:
		if ev.paneUID == m.paneUID {
			if ev.err != nil {
				m.setNotice(kit.ToneWarning, "Clipboard paste failed: "+ev.err.Error(), ctx)
			} else if ev.text != "" {
				m.composer.HandlePaste(ev.text)
				cmd = m.syncTriggersCmd()
			}
		}
	case groupWakeDoneMsg:
		if ev.paneUID == m.paneUID {
			cmd = m.handleWakeDone(ev, ctx)
		}
	case groupRecentRoundsLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleRecentRoundsLoaded(ev, ctx)
		}
	case groupSearchLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleSearchLoaded(ev, ctx)
		}
	case groupDecisionsLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleDecisionsLoaded(ev, ctx)
		}
	case groupPresetsLoadedMsg:
		if ev.paneUID == m.paneUID && ev.err == nil {
			m.presets = ev.presets
			m.refreshPresetsModalIfOpen()
		}
	case groupCandidatesLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleCandidatesLoaded(ev, ctx)
		}
	case groupMemberModelsLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleMemberModelsLoaded(ev)
		}
	case groupNativeModelsLoadedMsg:
		if ev.paneUID == m.paneUID && ev.err == nil {
			m.nativeModels = ev.models
			m.applyNativeModelsToOpenForm()
		}
	case groupFilesLoadedMsg:
		if ev.paneUID == m.paneUID && ev.seq == m.filesSeq && ev.err == nil {
			m.fileEntries = ev.res.Entries
			m.fileEntriesRoot = ev.res.Root
			if m.workspaceRoot == "" && ev.res.Root != "" {
				m.workspaceRoot = ev.res.Root
			}
			if m.focus == focusComposer {
				m.syncTriggers()
			}
		}
	case groupExportLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleExportLoaded(ev, ctx)
		}
	case groupActionDoneMsg:
		if ev.paneUID == m.paneUID {
			cmd = m.handleActionDone(ev, ctx)
		}
	case SelectGroupMsg:
		if (ev.PaneUID == "" || ev.PaneUID == m.paneUID) && ev.GroupID != "" {
			cmd = m.switchActiveGroup(ev.GroupID, ctx)
		}
	case pane.InsertTextMsg:
		if ev.PaneUID == "" || ev.PaneUID == m.paneUID {
			m.focus = focusComposer
			m.composer.Focused = true
			if ins := strings.TrimSpace(ev.Text); ins != "" {
				m.composer.Insert(ins + " ")
				cmd = m.syncTriggersCmd()
			}
		}
	case store.EventEnvelopeMsg:
		cmd = m.handleEventEnvelope(ev, ctx)
	case pane.FocusActionMsg:
		if ev.PaneUID == "" || ev.PaneUID == m.paneUID {
			cmd = m.handleFocusAction(ev.Action, ctx)
		}
	case runtime.KeyMsg:
		if ev.EventKey != nil {
			cmd = m.handleKey(ev.EventKey, ctx)
		}
	case runtime.PasteMsg:
		cmd = m.handlePaste(ev.Text)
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

func (m *Model) handleEventEnvelope(ev store.EventEnvelopeMsg, ctx pane.Context) runtime.Cmd {
	if !ev.Event.NeedsResync() && !strings.HasPrefix(ev.Event.Type, "group.") {
		return nil
	}
	t := ev.Event.Type
	gid := strings.TrimSpace(ev.Event.GroupID)
	needList := ev.Event.NeedsResync() || t == "group.created" || t == "group.deleted" || t == "group.updated" || t == "group.member" || gid == ""
	needDetail := m.activeGroupID != "" && (ev.Event.NeedsResync() || gid == "" || gid == m.activeGroupID)
	var cmds []runtime.Cmd
	if needList {
		cmds = append(cmds, m.loadGroupsCmdWith(needDetail))
	}
	if needDetail {
		cmds = append(cmds, m.loadDetailCmd(m.activeGroupID))
		if m.focusedRoundRef != "" {
			cmds = append(cmds, m.loadRoundCmd(m.activeGroupID, m.focusedRoundRef))
		}
		if t == "group.dispatch" || t == "group.message" {
			cmds = append(cmds, m.loadLiveStateCmd(m.activeGroupID))
		}
	}
	_ = ctx
	return runtime.Batch(cmds...)
}

func (m *Model) handleFocusAction(action string, ctx pane.Context) runtime.Cmd {
	switch strings.ToLower(strings.TrimSpace(action)) {
	case "focus_composer":
		m.focus = focusComposer
		m.composer.Focused = true
	case "search":
		return m.openSearchModalCmd("")
	case "members":
		return m.openManageMembersTab(ctx)
	case "policy":
		m.openPolicyModal(ctx)
	case "topic":
		m.openEditTopicModal()
	case "switch":
		m.openSwitchGroupPicker()
	case "add_member":
		return m.openAddMemberPickerCmd(ctx)
	case "decisions":
		return m.openDecisionsModalCmd()
	case "help":
		m.openHelpModal()
	}
	return nil
}

func (m *Model) handlePaste(text string) runtime.Cmd {
	switch m.activeModal {
	case modalCreateGroup, modalEditTopic, modalAddMemberConfig, modalEditMember, modalPolicy, modalGoal, modalCouncil, modalTask, modalRecordDecision, modalPasteEdit:
		if m.formModal != nil {
			m.formModal.HandlePaste(text)
		}
	case modalSwitchGroup, modalAddMember, modalSearch, modalRounds, modalDecisions, modalPresets, modalSummarize, modalRetryPicker, modalRemovePicker, modalAdminPicker, modalPausedRounds, modalHelp, modalManageMembers, modalHistory:
		if m.picker != nil && m.picker.Input.Insert(text) {
			if m.activeModal == modalSearch {
				return m.searchMessagesCmd(m.activeGroupID, m.picker.Input.Value())
			}
			m.picker.Refilter()
		}
	case modalNone:
		if m.focus == focusComposer {
			m.composer.HandlePaste(text)
			return m.syncTriggersCmd()
		}
	}
	return nil
}
