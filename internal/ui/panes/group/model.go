package group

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
	defaultMessagesLimit = 120
	membersRailMinWidth  = 84
)

var _ pane.Model = (*Model)(nil)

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

type modalKind uint8

const (
	modalNone modalKind = iota
	modalSwitchGroup
	modalAddMember
	modalCreateGroup
	modalEditTopic
	modalConfirmClear
	modalConfirmDelete
)

type groupsLoadedMsg struct {
	paneUID string
	seq     uint64
	res     appport.GroupListResult
	err     error
}

type groupDetailLoadedMsg struct {
	paneUID string
	seq     uint64
	res     appport.GroupDetailResult
	err     error
}

type groupCandidatesLoadedMsg struct {
	paneUID string
	cands   []appport.GroupCandidate
	err     error
}

type groupActionDoneMsg struct {
	paneUID       string
	op            string
	notice        string
	selectGroupID string
	reloadList    bool
	err           error
}

type groupSlashSpec struct {
	cmd  string
	args string
	desc string
}

var groupSlashCommands = []groupSlashSpec{
	{"/discuss", "<prompt>", "Start multi-agent discussion round"},
	{"/stop", "", "Stop active group dispatch"},
	{"/clear", "", "Clear group message history"},
	{"/topic", "<text>", "Update group topic"},
	{"/add", "", "Add agent member to group"},
	{"/remove", "<alias>", "Remove member from group"},
	{"/wake", "[alias]", "Wake offline member(s)"},
	{"/hide", "[alias]", "Hide online member pane(s)"},
	{"/filter", "[alias]", "Filter timeline by sender alias"},
	{"/search", "[query]", "Search messages in timeline"},
	{"/new", "", "Create a new group"},
	{"/switch", "", "Switch active group"},
	{"/archive", "", "Archive active group"},
	{"/delete", "", "Delete active group"},
}

type popupItem struct {
	label  string
	detail string
	insert string
}

// Model implements pane.Model for Dodo's multi-agent @mention Group chat pane,
// consuming strictly appport.GroupPort and appport.GroupMemberPort.
type Model struct {
	paneUID     string
	workspaceID int
	groupsPort  appport.GroupPort
	membersPort appport.GroupMemberPort
	filesPort   appport.FilesPort

	initialized bool
	loading     bool
	hasLoaded   bool
	listSeq     uint64
	detailSeq   uint64

	groups        []appport.GroupSummary
	activeGroupID string
	activeGroup   appport.GroupSummary
	members       []appport.GroupMemberSummary
	messages      []appport.GroupMessageSummary
	filtered      []appport.GroupMessageSummary
	candidates    []appport.GroupCandidate

	filterSender string
	searchQuery  string
	replyToCode  string

	membersPref    int // 0=auto, 1=shown, -1=hidden
	focus          focusArea
	timelineScroll int
	followBottom   bool
	selectedMsg    int
	memberList     *kit.VirtualList
	composer       *kit.MultilineComposer
	mdCache        *kit.MarkdownCache

	// Autocomplete popup for @alias / /command inside composer.
	popupOpen     bool
	popupKind     rune
	popupItems    []popupItem
	popupSelected int

	// Modals.
	activeModal  modalKind
	picker       *kit.FuzzyPicker
	formModal    *kit.FormModal
	confirmModal *kit.ConfirmModal

	noticeText    string
	noticeTone    kit.BadgeTone
	hits          *render.HitMap
	lastMouseBtns tcell.ButtonMask
	lastWidth     int
	lastHeight    int
	timelineRect  layout.Rect
	membersRect   layout.Rect
	composerRect  layout.Rect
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
	comp.Placeholder = "Message group · @alias or @all · /discuss, /add, /stop…"
	comp.Focused = true
	comp.ZIndex = 10

	return &Model{
		paneUID:      paneUID,
		workspaceID:  workspaceID,
		groupsPort:   groups,
		membersPort:  members,
		filesPort:    files,
		memberList:   ml,
		composer:     comp,
		mdCache:      kit.NewMarkdownCache(256),
		followBottom: true,
		selectedMsg:  -1,
		hits:         render.NewHitMap(),
	}
}

// Init triggers the initial asynchronous group list fetch.
func (m *Model) Init() runtime.Cmd {
	if m == nil {
		return nil
	}
	m.initialized = true
	return m.loadGroupsCmd()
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

// Badge returns a compact member count badge for pane chrome.
func (m *Model) Badge() string {
	if m == nil || len(m.members) == 0 {
		return ""
	}
	return fmt.Sprintf("%d", len(m.members))
}

// AcceptsRawKeys reports whether the composer or an active modal owns keystrokes.
func (m *Model) AcceptsRawKeys() bool {
	if m == nil {
		return false
	}
	return m.focus == focusComposer || m.activeModal != modalNone
}

// FooterHints returns concise key hints for the StatusBar.
func (m *Model) FooterHints() []pane.Hint {
	if m == nil {
		return nil
	}
	if m.focus == focusComposer {
		return []pane.Hint{
			{Key: "Enter", Label: "Send"},
			{Key: "@", Label: "Mention"},
			{Key: "/", Label: "Commands"},
			{Key: "Esc", Label: "Browse"},
		}
	}
	return []pane.Hint{
		{Key: "i", Label: "Compose"},
		{Key: "j/k", Label: "Scroll"},
		{Key: "Tab", Label: "Members"},
		{Key: "a", Label: "Add"},
		{Key: "g/n", Label: "Switch/New"},
	}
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

	var initCmd runtime.Cmd
	if !m.initialized {
		m.initialized = true
		initCmd = m.loadGroupsCmd()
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
	case groupCandidatesLoadedMsg:
		if ev.paneUID == m.paneUID {
			m.handleCandidatesLoaded(ev, ctx)
		}
	case groupActionDoneMsg:
		if ev.paneUID == m.paneUID {
			cmd = m.handleActionDone(ev, ctx)
		}
	case SelectGroupMsg:
		if (ev.PaneUID == "" || ev.PaneUID == m.paneUID) && ev.GroupID != "" {
			m.resetGroupViewState()
			m.activeGroupID = ev.GroupID
			cmd = m.loadDetailCmd(ev.GroupID)
		}
	case pane.InsertTextMsg:
		if ev.PaneUID == "" || ev.PaneUID == m.paneUID {
			m.focus = focusComposer
			m.composer.Focused = true
			if ins := strings.TrimSpace(ev.Text); ins != "" {
				m.composer.Insert(ins + " ")
				m.syncTriggers()
			}
		}
	case store.EventEnvelopeMsg:
		if ev.Event.NeedsResync() || strings.HasPrefix(ev.Event.Type, "group.") {
			if m.activeGroupID != "" {
				cmd = runtime.Batch(m.loadGroupsCmd(), m.loadDetailCmd(m.activeGroupID))
			} else {
				cmd = m.loadGroupsCmd()
			}
		}
	case pane.FocusActionMsg:
		if ev.PaneUID == "" || ev.PaneUID == m.paneUID {
			switch strings.ToLower(strings.TrimSpace(ev.Action)) {
			case "focus_composer":
				m.focus = focusComposer
				m.composer.Focused = true
			case "search":
				m.focus = focusComposer
				m.composer.Focused = true
				m.composer.SetValue("/search ")
				m.syncTriggers()
			}
		}
	case runtime.KeyMsg:
		if ev.EventKey != nil {
			cmd = m.handleKey(ev.EventKey, ctx)
		}
	case runtime.PasteMsg:
		switch m.activeModal {
		case modalCreateGroup, modalEditTopic:
			if m.formModal != nil {
				m.formModal.HandlePaste(ev.Text)
			}
		case modalSwitchGroup, modalAddMember:
			if m.picker != nil && m.picker.Input.Insert(ev.Text) {
				m.picker.Refilter()
			}
		case modalNone:
			if m.focus == focusComposer {
				m.composer.HandlePaste(ev.Text)
				m.syncTriggers()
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

func (m *Model) showMembersRail(width int) bool {
	if width <= 0 {
		width = m.lastWidth
	}
	if m.membersPref < 0 {
		return false
	}
	if m.membersPref > 0 {
		return width >= 54
	}
	return width >= membersRailMinWidth
}

func (m *Model) handleGroupsLoaded(msg groupsLoadedMsg, ctx pane.Context) runtime.Cmd {
	if msg.seq != 0 && msg.seq < m.listSeq {
		return nil
	}
	m.loading = false
	m.hasLoaded = true
	if msg.err != nil {
		m.setNotice(kit.ToneError, "Groups load failed: "+msg.err.Error(), ctx)
		return nil
	}
	m.groups = append([]appport.GroupSummary(nil), msg.res.Groups...)
	if len(m.groups) == 0 {
		m.activeGroupID = ""
		m.activeGroup = appport.GroupSummary{}
		m.members = nil
		m.messages = nil
		m.filtered = nil
		m.memberList.SetCount(0)
		return nil
	}
	found := false
	for _, g := range m.groups {
		if g.ID == m.activeGroupID || strings.EqualFold(g.Name, m.activeGroupID) {
			m.activeGroupID = g.ID
			m.activeGroup = g
			found = true
			break
		}
	}
	if !found {
		m.activeGroupID = m.groups[0].ID
		m.activeGroup = m.groups[0]
	}
	return m.loadDetailCmd(m.activeGroupID)
}

func (m *Model) resetGroupViewState() {
	m.replyToCode = ""
	m.filterSender = ""
	m.searchQuery = ""
	m.selectedMsg = -1
	m.timelineScroll = 0
	m.followBottom = true
}

func (m *Model) handleDetailLoaded(msg groupDetailLoadedMsg, ctx pane.Context) runtime.Cmd {
	if msg.seq != 0 && msg.seq < m.detailSeq {
		return nil
	}
	if msg.err != nil {
		m.setNotice(kit.ToneError, "Group detail failed: "+msg.err.Error(), ctx)
		return nil
	}
	m.activeGroup = msg.res.Group
	if msg.res.Group.ID != "" {
		m.activeGroupID = msg.res.Group.ID
	}
	m.members = append([]appport.GroupMemberSummary(nil), msg.res.Members...)
	m.memberList.SetCount(len(m.members))
	m.messages = append([]appport.GroupMessageSummary(nil), msg.res.Messages...)
	m.rebuildFiltered()
	return nil
}

func (m *Model) handleActionDone(msg groupActionDoneMsg, ctx pane.Context) runtime.Cmd {
	if msg.err != nil {
		m.setNotice(kit.ToneError, fmt.Sprintf("Group %s failed: %v", msg.op, msg.err), ctx)
		return nil
	}
	if msg.notice != "" {
		m.setNotice(kit.ToneSuccess, msg.notice, ctx)
	}
	if msg.op == "delete" {
		m.activeGroupID = ""
		m.resetGroupViewState()
	}
	if msg.selectGroupID != "" {
		m.resetGroupViewState()
		m.activeGroupID = msg.selectGroupID
	}
	var cmds []runtime.Cmd
	if msg.reloadList || m.activeGroupID == "" {
		cmds = append(cmds, m.loadGroupsCmd())
	}
	if m.activeGroupID != "" {
		cmds = append(cmds, m.loadDetailCmd(m.activeGroupID))
	}
	return runtime.Batch(cmds...)
}

func (m *Model) rebuildFiltered() {
	sender := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(m.filterSender, "@")))
	q := strings.ToLower(strings.TrimSpace(m.searchQuery))
	out := make([]appport.GroupMessageSummary, 0, len(m.messages))
	for _, msg := range m.messages {
		if sender != "" && !strings.EqualFold(msg.SenderAlias, sender) {
			continue
		}
		if q != "" &&
			!strings.Contains(strings.ToLower(msg.Body), q) &&
			!strings.Contains(strings.ToLower(msg.SenderAlias), q) &&
			!strings.Contains(strings.ToLower(msg.Code), q) {
			continue
		}
		out = append(out, msg)
	}
	m.filtered = out
	if len(out) == 0 {
		m.selectedMsg = -1
		m.timelineScroll = 0
		return
	}
	if m.selectedMsg < 0 || m.selectedMsg >= len(out) {
		m.selectedMsg = len(out) - 1
	}
}

func (m *Model) setNotice(tone kit.BadgeTone, text string, ctx pane.Context) {
	m.noticeTone = tone
	m.noticeText = text
	if ctx.Notify != nil && text != "" {
		kind := "info"
		switch tone {
		case kit.ToneSuccess:
			kind = "success"
		case kit.ToneWarning:
			kind = "warning"
		case kit.ToneError:
			kind = "error"
		}
		ctx.Notify(kind, text)
	}
}
