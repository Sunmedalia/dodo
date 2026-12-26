package inbox

import (
	"context"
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
	responsiveSplitMin = 72
	defaultListLimit   = 300
)

var _ pane.Model = (*Model)(nil)

type filterCategory uint8

const (
	catAll filterCategory = iota
	catUnread
	catPerm
	catErr
	catDone
	catMsg
)

var filterCategories = []struct {
	cat   filterCategory
	label string
}{
	{catAll, "All"},
	{catUnread, "Unread"},
	{catPerm, "Perm"},
	{catErr, "Err"},
	{catDone, "Done"},
	{catMsg, "Msg"},
}

type focusSide uint8

const (
	focusList focusSide = iota
	focusDetail
)

type inboxLoadedMsg struct {
	paneUID string
	seq     uint64
	res     appport.InboxListResult
	err     error
}

type inboxDeliveryLoadedMsg struct {
	paneUID string
	msgID   uint64
	res     appport.InboxDeliveryResult
	err     error
}

type inboxActionDoneMsg struct {
	paneUID string
	op      string
	summary string
	err     error
}

// Model implements pane.Model for Dodo's shared multi-harness Inbox pane,
// backed strictly by appport.InboxPort.
type Model struct {
	paneUID     string
	workspaceID int
	port        appport.InboxPort

	initialized bool
	loading     bool
	hasLoaded   bool
	loadSeq     uint64

	allWorkspaces bool
	category      filterCategory
	searchQuery   string
	searchEditing bool
	searchInput   *kit.FormModal // unused; see simple search buffer below
	searchRunes   []rune
	searchCursor  int

	messages  []appport.InboxMessage
	filtered  []appport.InboxMessage
	unread    int
	total     int
	truncated bool

	deliveries map[uint64]*appport.InboxDeliveryRecord

	list             *kit.VirtualList
	detailScroll     int
	detailTotalLines int
	detailViewH      int
	detailScrollRect layout.Rect
	focus            focusSide
	narrowDetail     bool
	hits             *render.HitMap
	lastMouseBtns    tcell.ButtonMask

	composeModal *kit.FormModal
	replyToID    uint64
	confirmModal *kit.ConfirmModal

	noticeText string
	noticeTone kit.BadgeTone

	lastWidth  int
	lastHeight int
	leftRect   layout.Rect
	rightRect  layout.Rect
}

// New constructs an Inbox pane backed strictly by appport.InboxPort.
func New(paneUID string, workspaceID int, port appport.InboxPort) *Model {
	prefix := paneUID
	if prefix == "" {
		prefix = "inbox"
	}
	list := kit.NewVirtualList(prefix + ":list")
	list.HitKind = render.HitSidebarItem
	list.ShowScrollbar = true

	return &Model{
		paneUID:       paneUID,
		workspaceID:   workspaceID,
		port:          port,
		allWorkspaces: true,
		deliveries:    make(map[uint64]*appport.InboxDeliveryRecord),
		list:          list,
		hits:          render.NewHitMap(),
	}
}

// Init triggers the initial asynchronous inbox fetch.
func (m *Model) Init() runtime.Cmd {
	if m == nil {
		return nil
	}
	m.initialized = true
	return m.refreshCmd()
}

// Kind returns "inbox".
func (m *Model) Kind() string { return "inbox" }

// PaneUID returns this pane's unique identifier.
func (m *Model) PaneUID() string {
	if m == nil {
		return ""
	}
	return m.paneUID
}

// Title returns the pane title.
func (m *Model) Title() string { return "Inbox" }

// Badge returns a compact unread count badge when unread messages exist.
func (m *Model) Badge() string {
	if m == nil || m.unread <= 0 {
		return ""
	}
	return fmt.Sprintf("%d unread", m.unread)
}

// UnreadCount returns the latest known unread inbox message count.
func (m *Model) UnreadCount() int {
	if m == nil {
		return 0
	}
	return m.unread
}

// AcceptsRawKeys reports whether an inline search bar or modal captures raw keys.
func (m *Model) AcceptsRawKeys() bool {
	if m == nil {
		return false
	}
	return m.searchEditing || m.composeModal != nil || m.confirmModal != nil
}

// FooterHints returns concise key hints for the StatusBar.
func (m *Model) FooterHints() []pane.Hint {
	if m == nil {
		return nil
	}
	if m.searchEditing {
		return []pane.Hint{
			{Key: "↑/↓", Label: "Move"},
			{Key: "Enter", Label: "Apply"},
			{Key: "Esc", Label: "Clear"},
		}
	}
	if m.composeModal != nil {
		return []pane.Hint{
			{Key: "Tab", Label: "Field"},
			{Key: "Ctrl+S", Label: "Send"},
			{Key: "Esc", Label: "Cancel"},
		}
	}
	return []pane.Hint{
		{Key: "1-6/f", Label: "Filter"},
		{Key: "/", Label: "Search"},
		{Key: "r/n", Label: "Reply/New"},
		{Key: "a/A", Label: "Read/All"},
		{Key: "o/F", Label: "Jump/File"},
		{Key: "y/d/C", Label: "Copy/Del/Clr"},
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
	if ctx.WorkspaceID > 0 && ctx.WorkspaceID != m.workspaceID {
		m.workspaceID = ctx.WorkspaceID
		if !m.allWorkspaces {
			m.initialized = true
			initCmd = m.refreshCmd()
		}
	} else if !m.initialized {
		m.initialized = true
		initCmd = m.refreshCmd()
	}

	var cmd runtime.Cmd
	switch ev := msg.(type) {
	case inboxLoadedMsg:
		if ev.paneUID == m.paneUID {
			cmd = m.handleLoaded(ev, ctx)
		}
	case inboxDeliveryLoadedMsg:
		if ev.paneUID == m.paneUID && ev.err == nil && ev.res.Delivery != nil {
			d := *ev.res.Delivery
			m.deliveries[ev.msgID] = &d
		}
	case inboxActionDoneMsg:
		if ev.paneUID == m.paneUID {
			cmd = m.handleActionDone(ev, ctx)
		}
	case store.EventEnvelopeMsg:
		if ev.Event.NeedsResync() || strings.HasPrefix(ev.Event.Type, "inbox.") {
			cmd = m.refreshCmd()
		}
	case pane.FocusActionMsg:
		if ev.PaneUID == "" || ev.PaneUID == m.paneUID {
			switch strings.ToLower(strings.TrimSpace(ev.Action)) {
			case "search":
				m.enterSearch()
			case "compose":
				m.openComposeModal(nil)
			}
		}
	case runtime.KeyMsg:
		if ev.EventKey != nil {
			cmd = m.handleKey(ev.EventKey, ctx)
		}
	case runtime.PasteMsg:
		if m.composeModal != nil {
			m.composeModal.HandlePaste(ev.Text)
		} else if m.searchEditing {
			m.insertSearchText(ev.Text)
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

func (m *Model) isNarrow(width int) bool {
	if width <= 0 {
		width = m.lastWidth
	}
	return width > 0 && width < responsiveSplitMin
}

func (m *Model) selectedMessage() (appport.InboxMessage, bool) {
	if m.list == nil {
		return appport.InboxMessage{}, false
	}
	idx := m.list.Selection
	if idx < 0 || idx >= len(m.filtered) {
		return appport.InboxMessage{}, false
	}
	return m.filtered[idx], true
}

func (m *Model) handleLoaded(msg inboxLoadedMsg, ctx pane.Context) runtime.Cmd {
	if msg.seq != 0 && msg.seq < m.loadSeq {
		return nil
	}
	m.loading = false
	m.hasLoaded = true
	if msg.err != nil {
		m.setNotice(kit.ToneError, "Inbox load failed: "+msg.err.Error(), ctx)
		return nil
	}
	prevID := uint64(0)
	if cur, ok := m.selectedMessage(); ok {
		prevID = cur.ID
	}
	msgs := append([]appport.InboxMessage(nil), msg.res.Messages...)
	// ListInbox returns oldest-first (ascending ID); present newest-first.
	if len(msgs) > 1 && msgs[0].ID < msgs[len(msgs)-1].ID {
		for i, j := 0, len(msgs)-1; i < j; i, j = i+1, j-1 {
			msgs[i], msgs[j] = msgs[j], msgs[i]
		}
	}
	m.messages = msgs
	m.unread = msg.res.Unread
	m.total = msg.res.Total
	m.truncated = msg.res.Truncated
	m.rebuildFiltered(prevID)
	if cur, ok := m.selectedMessage(); ok {
		return m.fetchDeliveryCmd(cur.ID, cur.Code)
	}
	return nil
}

func (m *Model) handleActionDone(msg inboxActionDoneMsg, ctx pane.Context) runtime.Cmd {
	if msg.err != nil {
		m.setNotice(kit.ToneError, fmt.Sprintf("Inbox %s failed: %v", msg.op, msg.err), ctx)
		return nil
	}
	if msg.summary != "" {
		m.setNotice(kit.ToneSuccess, msg.summary, ctx)
	}
	return m.refreshCmd()
}

func (m *Model) canRetryDelivery(id uint64) bool {
	if m == nil || id == 0 {
		return false
	}
	d := m.deliveries[id]
	return d != nil && (d.State == "schedule_failed" || d.State == "retry_pending")
}

func (m *Model) rebuildFiltered(preserveID uint64) {
	prevSelID := uint64(0)
	if cur, ok := m.selectedMessage(); ok {
		prevSelID = cur.ID
	}
	q := strings.ToLower(strings.TrimSpace(m.searchQuery))
	out := make([]appport.InboxMessage, 0, len(m.messages))
	for _, msg := range m.messages {
		if !matchesCategory(msg, m.category) {
			continue
		}
		if q != "" && !matchesQuery(msg, q) {
			continue
		}
		out = append(out, msg)
	}
	m.filtered = out
	m.list.SetCount(len(out))
	if len(out) == 0 {
		m.detailScroll = 0
		return
	}
	nextIdx := 0
	if preserveID != 0 {
		for i, msg := range out {
			if msg.ID == preserveID {
				nextIdx = i
				break
			}
		}
	}
	m.list.Select(nextIdx)
	if out[nextIdx].ID != prevSelID {
		m.detailScroll = 0
	}
}

func isUnreadMessage(msg appport.InboxMessage) bool {
	if msg.Expired {
		return false
	}
	for reader := range msg.ReadBy {
		if strings.EqualFold(strings.TrimSpace(reader), "human") {
			return false
		}
	}
	return true
}

func matchesCategory(msg appport.InboxMessage, cat filterCategory) bool {
	kind := strings.ToLower(strings.TrimSpace(msg.Kind))
	ev := strings.ToLower(strings.TrimSpace(msg.Event))
	switch cat {
	case catAll:
		return true
	case catUnread:
		return isUnreadMessage(msg)
	case catPerm:
		return strings.Contains(kind, "perm") || strings.Contains(kind, "approval") || strings.Contains(ev, "perm")
	case catErr:
		return strings.Contains(kind, "err") || strings.Contains(kind, "fail") || strings.Contains(ev, "error")
	case catDone:
		return strings.Contains(kind, "done") || strings.Contains(kind, "complete") || strings.Contains(ev, "done") || strings.Contains(ev, "finished")
	case catMsg:
		return kind == "" || kind == "msg" || kind == "message" || kind == "handoff" || kind == "note" || kind == "schedule"
	default:
		return true
	}
}

func matchesQuery(msg appport.InboxMessage, q string) bool {
	return strings.Contains(strings.ToLower(msg.Title), q) ||
		strings.Contains(strings.ToLower(msg.Body), q) ||
		strings.Contains(strings.ToLower(msg.From), q) ||
		strings.Contains(strings.ToLower(msg.To), q) ||
		strings.Contains(strings.ToLower(msg.RecipientName), q) ||
		strings.Contains(strings.ToLower(msg.RecipientRef), q) ||
		strings.Contains(strings.ToLower(msg.Workspace), q) ||
		strings.Contains(strings.ToLower(msg.PaneRef), q) ||
		strings.Contains(strings.ToLower(msg.PaneTag), q) ||
		strings.Contains(strings.ToLower(msg.FilePath), q) ||
		strings.Contains(strings.ToLower(msg.Code), q) ||
		strings.Contains(strings.ToLower(msg.Kind), q) ||
		strings.Contains(strings.ToLower(msg.Event), q) ||
		strings.Contains(strings.ToLower(msg.ReplyToCode), q) ||
		strings.Contains(strings.ToLower(msg.SupersedesCode), q) ||
		strings.Contains(fmt.Sprintf("#%d", msg.ID), q)
}

func formatCopyMessage(msg appport.InboxMessage, userName string) string {
	from := displayParticipant(msg.From, userName)
	to := displayParticipant(msg.To, userName)
	route := from
	if to != "" && to != "*" {
		route += " → " + to
	}
	title := strings.TrimSpace(msg.Title)
	body := strings.TrimSpace(msg.Body)
	header := fmt.Sprintf("[%s]", route)
	if title != "" {
		header += " " + title
	}
	if body == "" || body == title {
		return header
	}
	return header + "\n\n" + body
}

func displayParticipant(raw, userName string) string {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "system"
	}
	if strings.EqualFold(s, "human") {
		if u := strings.TrimSpace(userName); u != "" {
			return u
		}
		return "human"
	}
	return s
}

func parseComposeAtAgent(to, rawBody string) (recip, body, errMsg string) {
	recip = strings.TrimSpace(to)
	body = strings.TrimSpace(rawBody)
	if body == "" {
		return recip, "", "Message cannot be empty"
	}
	if recip == "" && strings.HasPrefix(body, "@") {
		sp := strings.IndexAny(body, " \t\r\n")
		if sp < 0 {
			name := strings.TrimSpace(strings.TrimPrefix(body, "@"))
			if name == "" {
				return "", "", "Enter @agent followed by a message"
			}
			return "", "", fmt.Sprintf("Enter a message after @%s", name)
		}
		name := strings.TrimSpace(strings.TrimPrefix(body[:sp], "@"))
		rest := strings.TrimSpace(body[sp+1:])
		if name == "" {
			return "", "", "Enter @agent followed by a message"
		}
		if rest == "" {
			return "", "", fmt.Sprintf("Enter a message after @%s", name)
		}
		return name, rest, ""
	}
	return recip, body, ""
}

func (m *Model) fetchDeliveryCmd(id uint64, ref string) runtime.Cmd {
	if m.port == nil || (id == 0 && ref == "") {
		return nil
	}
	paneUID := m.paneUID
	port := m.port
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.InboxDelivery(ctx, id, ref)
		return inboxDeliveryLoadedMsg{paneUID: paneUID, msgID: id, res: res, err: err}
	}
}

func (m *Model) sendMsgCmd(req appport.InboxSendRequest) runtime.Cmd {
	if m.port == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.port
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := port.SendInboxMessage(ctx, req)
		return inboxActionDoneMsg{paneUID: paneUID, op: "send", summary: "Sent inbox message", err: err}
	}
}

func (m *Model) ackCmd(ids []uint64, unread, all bool) runtime.Cmd {
	if m.port == nil {
		return nil
	}
	wsID := m.workspaceID
	if m.allWorkspaces || len(ids) > 0 {
		wsID = 0
	}
	req := appport.InboxAckRequest{
		Reader:      "human",
		Unread:      unread,
		AllMessages: all,
		WorkspaceID: wsID,
		IDs:         append([]uint64(nil), ids...),
	}
	summary := "Marked read"
	if all {
		summary = "Marked all read"
	} else if unread {
		summary = "Marked unread"
	}
	paneUID := m.paneUID
	port := m.port
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := port.AckInbox(ctx, req)
		return inboxActionDoneMsg{paneUID: paneUID, op: "ack", summary: summary, err: err}
	}
}

func (m *Model) deleteCmd(id uint64, ref string) runtime.Cmd {
	if m.port == nil {
		return nil
	}
	req := appport.InboxDeleteRequest{IDs: []uint64{id}}
	if id == 0 && ref != "" {
		req.MessageRefs = []string{ref}
	}
	paneUID := m.paneUID
	port := m.port
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := port.DeleteInbox(ctx, req)
		return inboxActionDoneMsg{paneUID: paneUID, op: "delete", summary: "Deleted message", err: err}
	}
}

func (m *Model) clearCmd() runtime.Cmd {
	if m.port == nil {
		return nil
	}
	wsID := m.workspaceID
	all := m.allWorkspaces
	paneUID := m.paneUID
	port := m.port
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := port.ClearInbox(ctx, wsID, all)
		return inboxActionDoneMsg{paneUID: paneUID, op: "clear", summary: "Cleared inbox", err: err}
	}
}

func (m *Model) retryScheduleCmd(id uint64, ref string) runtime.Cmd {
	if m.port == nil {
		return nil
	}
	paneUID := m.paneUID
	port := m.port
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		_, err := port.RetryInboxSchedule(ctx, id, ref)
		return inboxActionDoneMsg{paneUID: paneUID, op: "retry", summary: "Retried delivery", err: err}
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

func formatAge(ts time.Time) string {
	if ts.IsZero() {
		return ""
	}
	d := time.Since(ts)
	if d < time.Minute {
		return "now"
	}
	if d < time.Hour {
		return fmt.Sprintf("%dm", int(d.Minutes()))
	}
	if d < 24*time.Hour {
		return fmt.Sprintf("%dh", int(d.Hours()))
	}
	return fmt.Sprintf("%dd", int(d.Hours()/24))
}
