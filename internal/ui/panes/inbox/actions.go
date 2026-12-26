package inbox

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"github.com/gdamore/tcell/v3"
)

func (m *Model) handleKey(ev *tcell.EventKey, ctx pane.Context) runtime.Cmd {
	if m.confirmModal != nil {
		res := m.confirmModal.HandleKey(ev)
		return m.handleConfirmResult(res)
	}
	if m.composeModal != nil {
		res := m.composeModal.HandleKey(ev)
		return m.handleComposeResult(res, ctx)
	}
	name := kit.NormalizeKey(ev)
	if m.searchEditing {
		return m.handleSearchKey(ev, name)
	}

	narrow := m.isNarrow(ctx.Width)

	// Category quick-switch 1..6 and [/].
	switch name {
	case "1", "2", "3", "4", "5", "6":
		idx := int(name[0] - '1')
		if idx >= 0 && idx < len(filterCategories) {
			m.category = filterCategories[idx].cat
			m.rebuildFiltered(0)
			if cur, ok := m.selectedMessage(); ok {
				return m.fetchDeliveryCmd(cur.ID, cur.Code)
			}
		}
		return nil
	case "[":
		m.category = filterCategory((int(m.category) + len(filterCategories) - 1) % len(filterCategories))
		m.rebuildFiltered(0)
		return nil
	case "]":
		m.category = filterCategory((int(m.category) + 1) % len(filterCategories))
		m.rebuildFiltered(0)
		return nil
	case "/":
		m.enterSearch()
		return nil
	case "w":
		m.allWorkspaces = !m.allWorkspaces
		scope := "workspace"
		if m.allWorkspaces {
			scope = "all workspaces"
		}
		m.setNotice(kit.ToneInfo, "Inbox scope: "+scope, ctx)
		return m.refreshCmd()
	case "n":
		m.openComposeModal(nil)
		return nil
	case "r":
		if cur, ok := m.selectedMessage(); ok {
			m.openComposeModal(&cur)
		} else {
			m.openComposeModal(nil)
		}
		return nil
	case "a":
		if cur, ok := m.selectedMessage(); ok {
			return m.ackCmd([]uint64{cur.ID}, !isUnreadMessage(cur), false)
		}
		return nil
	case "A", "shift+a":
		return m.ackCmd(nil, false, true)
	case "d", "delete":
		if cur, ok := m.selectedMessage(); ok {
			return m.deleteCmd(cur.ID, cur.Code)
		}
		return nil
	case "C", "shift+c":
		m.openClearConfirm()
		return nil
	case "R", "shift+r":
		if cur, ok := m.selectedMessage(); ok {
			return m.retryScheduleCmd(cur.ID, cur.Code)
		}
		return nil
	case "o":
		if cur, ok := m.selectedMessage(); ok {
			if cur.PaneRef != "" && ctx.FocusPane != nil {
				ctx.FocusPane(cur.PaneRef)
				return nil
			}
			if cur.FilePath != "" && ctx.OpenFile != nil {
				ctx.OpenFile(cur.FilePath, 1)
				return nil
			}
		}
		return nil
	case "y":
		if cur, ok := m.selectedMessage(); ok && ctx.CopyText != nil {
			txt := strings.TrimSpace(cur.Body)
			if txt == "" {
				txt = cur.Title
			}
			if txt != "" {
				ctx.CopyText(txt)
				m.setNotice(kit.ToneSuccess, "Copied message body", ctx)
			}
		}
		return nil
	case "ctrl+r":
		return m.refreshCmd()
	case "tab":
		if !narrow {
			if m.focus == focusList {
				m.focus = focusDetail
			} else {
				m.focus = focusList
			}
		}
		return nil
	}

	if narrow && m.narrowDetail {
		return m.handleDetailKey(name, true)
	}
	if !narrow && m.focus == focusDetail {
		return m.handleDetailKey(name, false)
	}
	return m.handleListKey(name, narrow)
}

func (m *Model) handleListKey(name string, narrow bool) runtime.Cmd {
	switch name {
	case "escape":
		if m.searchQuery != "" {
			m.searchQuery = ""
			m.searchRunes = nil
			m.searchCursor = 0
			m.rebuildFiltered(0)
		}
		m.noticeText = ""
		return nil
	case "j", "down":
		if m.list.SelectNext() {
			m.detailScroll = 0
			if cur, ok := m.selectedMessage(); ok {
				return m.fetchDeliveryCmd(cur.ID, cur.Code)
			}
		}
	case "k", "up":
		if m.list.SelectPrev() {
			m.detailScroll = 0
			if cur, ok := m.selectedMessage(); ok {
				return m.fetchDeliveryCmd(cur.ID, cur.Code)
			}
		}
	case "pageup":
		if m.list.PageUp() {
			m.detailScroll = 0
		}
	case "pagedown":
		if m.list.PageDown() {
			m.detailScroll = 0
		}
	case "home", "g":
		m.list.Top()
		m.detailScroll = 0
	case "end", "G", "shift+g":
		m.list.Bottom()
		m.detailScroll = 0
	case "enter", "space", "right", "l":
		cur, ok := m.selectedMessage()
		if !ok {
			return nil
		}
		if narrow {
			m.narrowDetail = true
		} else {
			m.focus = focusDetail
		}
		var cmds []runtime.Cmd
		cmds = append(cmds, m.fetchDeliveryCmd(cur.ID, cur.Code))
		if isUnreadMessage(cur) {
			cmds = append(cmds, m.ackCmd([]uint64{cur.ID}, false, false))
		}
		return runtime.Batch(cmds...)
	}
	return nil
}

func (m *Model) handleDetailKey(name string, narrow bool) runtime.Cmd {
	switch name {
	case "escape", "left", "h":
		if narrow {
			m.narrowDetail = false
		} else {
			m.focus = focusList
		}
	case "j", "down":
		m.detailScroll++
	case "k", "up":
		if m.detailScroll > 0 {
			m.detailScroll--
		}
	case "pagedown", "ctrl+d":
		m.detailScroll += max(1, m.lastHeight/2)
	case "pageup", "ctrl+u":
		m.detailScroll = max(0, m.detailScroll-max(1, m.lastHeight/2))
	case "home", "g":
		m.detailScroll = 0
	}
	return nil
}

func (m *Model) enterSearch() {
	m.searchEditing = true
	m.searchRunes = []rune(m.searchQuery)
	m.searchCursor = len(m.searchRunes)
}

func (m *Model) insertSearchText(s string) {
	clean := strings.ReplaceAll(strings.ReplaceAll(s, "\r", ""), "\n", " ")
	add := []rune(clean)
	if len(add) == 0 {
		return
	}
	next := make([]rune, 0, len(m.searchRunes)+len(add))
	next = append(next, m.searchRunes[:m.searchCursor]...)
	next = append(next, add...)
	next = append(next, m.searchRunes[m.searchCursor:]...)
	m.searchRunes = next
	m.searchCursor += len(add)
	m.searchQuery = string(m.searchRunes)
	m.rebuildFiltered(0)
}

func (m *Model) handleSearchKey(ev *tcell.EventKey, name string) runtime.Cmd {
	switch name {
	case "escape":
		m.searchEditing = false
		m.searchQuery = ""
		m.searchRunes = nil
		m.searchCursor = 0
		m.rebuildFiltered(0)
	case "enter":
		m.searchEditing = false
		m.searchQuery = string(m.searchRunes)
		m.rebuildFiltered(0)
	case "backspace":
		if m.searchCursor > 0 {
			m.searchRunes = append(m.searchRunes[:m.searchCursor-1], m.searchRunes[m.searchCursor:]...)
			m.searchCursor--
			m.searchQuery = string(m.searchRunes)
			m.rebuildFiltered(0)
		}
	case "ctrl+u":
		m.searchRunes = nil
		m.searchCursor = 0
		m.searchQuery = ""
		m.rebuildFiltered(0)
	case "left":
		if m.searchCursor > 0 {
			m.searchCursor--
		}
	case "right":
		if m.searchCursor < len(m.searchRunes) {
			m.searchCursor++
		}
	case "space":
		m.insertSearchText(" ")
	default:
		if ev.Key() == tcell.KeyRune && ev.Modifiers()&(tcell.ModCtrl|tcell.ModAlt) == 0 && ev.Str() != "" {
			m.insertSearchText(ev.Str())
		}
	}
	return nil
}

func (m *Model) openComposeModal(replyTo *appport.InboxMessage) {
	title := "New Inbox Message"
	toVal := ""
	subjVal := ""
	m.replyToID = 0
	if replyTo != nil {
		title = "Reply to " + replyTo.From
		if replyTo.Code != "" {
			title = fmt.Sprintf("Reply to %s (%s)", replyTo.From, replyTo.Code)
		}
		toVal = replyTo.From
		if replyTo.Title != "" {
			if strings.HasPrefix(strings.ToLower(replyTo.Title), "re:") {
				subjVal = replyTo.Title
			} else {
				subjVal = "Re: " + replyTo.Title
			}
		}
		m.replyToID = replyTo.ID
	}
	fm := kit.NewFormModal(m.paneUID+":compose", title)
	fm.Open(title, "Send", []kit.FormField{
		{ID: "to", Label: "To (agent/pane/alias, optional)", Kind: kit.FieldText, Value: toVal, Placeholder: "e.g. claude, codex, or leave blank for broadcast"},
		{ID: "kind", Label: "Kind", Kind: kit.FieldSelect, Options: []string{"message", "handoff", "status"}, Value: "message"},
		{ID: "title", Label: "Title", Kind: kit.FieldText, Value: subjVal, Placeholder: "Short subject"},
		{ID: "body", Label: "Message", Kind: kit.FieldMultiline, Required: true, Placeholder: "Write message body…"},
	}, nil)
	m.composeModal = fm
}

func (m *Model) handleComposeResult(res kit.FormResult, ctx pane.Context) runtime.Cmd {
	if res.Canceled {
		m.composeModal = nil
		m.replyToID = 0
		return nil
	}
	if !res.Submitted {
		return nil
	}
	body := strings.TrimSpace(res.Values["body"])
	if body == "" {
		return nil
	}
	req := appport.InboxSendRequest{
		SenderPane:  m.paneUID,
		WorkspaceID: m.workspaceID,
		To:          strings.TrimSpace(res.Values["to"]),
		Kind:        strings.TrimSpace(res.Values["kind"]),
		Title:       strings.TrimSpace(res.Values["title"]),
		Body:        body,
		ReplyTo:     m.replyToID,
	}
	m.composeModal = nil
	m.replyToID = 0
	return m.sendMsgCmd(req)
}

func (m *Model) openClearConfirm() {
	scope := "current workspace"
	if m.allWorkspaces {
		scope = "ALL workspaces"
	}
	m.confirmModal = kit.NewConfirmModal(
		m.paneUID+":clear",
		"Clear Inbox",
		"Permanently clear inbox messages in "+scope+"?",
		kit.ConfirmOption{ID: "clear", Key: "y", Label: "Clear Inbox", Tone: kit.ToneError, Primary: true},
		kit.ConfirmOption{ID: "cancel", Key: "n", Label: "Cancel", Tone: kit.ToneNeutral},
	)
}

func (m *Model) handleConfirmResult(res kit.ConfirmResult) runtime.Cmd {
	if res.Canceled {
		m.confirmModal = nil
		return nil
	}
	if res.OptionID == "" {
		return nil
	}
	m.confirmModal = nil
	if res.OptionID == "clear" {
		return m.clearCmd()
	}
	return nil
}

func (m *Model) handleMouse(ev *tcell.EventMouse, ctx pane.Context) runtime.Cmd {
	if m.confirmModal != nil {
		return m.handleConfirmResult(m.confirmModal.HandleMouse(ev, m.hits))
	}
	if m.composeModal != nil {
		return m.handleComposeResult(m.composeModal.HandleMouse(ev, m.hits), ctx)
	}
	btns := ev.Buttons()
	prev := m.lastMouseBtns
	m.lastMouseBtns = btns
	primaryPressed := btns&tcell.ButtonPrimary != 0 && prev&tcell.ButtonPrimary == 0
	isWheel := btns&(tcell.WheelUp|tcell.WheelDown) != 0
	narrow := m.isNarrow(ctx.Width)

	x, y := ev.Position()
	if !(narrow && m.narrowDetail) && (isWheel || primaryPressed) {
		if handled, idx := m.list.HandleMouse(ev, m.hits); handled {
			m.focus = focusList
			if idx >= 0 && idx < len(m.filtered) {
				m.detailScroll = 0
				cur := m.filtered[idx]
				if narrow {
					m.narrowDetail = true
				}
				var cmds []runtime.Cmd
				cmds = append(cmds, m.fetchDeliveryCmd(cur.ID, cur.Code))
				if isUnreadMessage(cur) {
					cmds = append(cmds, m.ackCmd([]uint64{cur.ID}, false, false))
				}
				return runtime.Batch(cmds...)
			}
			return nil
		}
	}

	if (!narrow || m.narrowDetail) && m.rightRect.Contains(x, y) && isWheel {
		m.focus = focusDetail
		if btns&tcell.WheelUp != 0 {
			m.detailScroll = max(0, m.detailScroll-3)
		} else if btns&tcell.WheelDown != 0 {
			m.detailScroll += 3
		}
		return nil
	}

	if !primaryPressed {
		return nil
	}
	target, ok := m.hits.Hit(x, y)
	if !ok || target.Kind != render.HitButton {
		return nil
	}
	if cat, ok := target.Data.(filterCategory); ok {
		m.category = cat
		m.rebuildFiltered(0)
		return nil
	}
	switch target.ID {
	case m.btnID("new"):
		m.openComposeModal(nil)
	case m.btnID("reply"):
		if cur, ok := m.selectedMessage(); ok {
			m.openComposeModal(&cur)
		}
	case m.btnID("ack_all"):
		return m.ackCmd(nil, false, true)
	case m.btnID("ack_one"):
		if cur, ok := m.selectedMessage(); ok {
			return m.ackCmd([]uint64{cur.ID}, !isUnreadMessage(cur), false)
		}
	case m.btnID("delete"):
		if cur, ok := m.selectedMessage(); ok {
			return m.deleteCmd(cur.ID, cur.Code)
		}
	case m.btnID("retry"):
		if cur, ok := m.selectedMessage(); ok {
			return m.retryScheduleCmd(cur.ID, cur.Code)
		}
	case m.btnID("jump"):
		if cur, ok := m.selectedMessage(); ok {
			if cur.PaneRef != "" && ctx.FocusPane != nil {
				ctx.FocusPane(cur.PaneRef)
			} else if cur.FilePath != "" && ctx.OpenFile != nil {
				ctx.OpenFile(cur.FilePath, 1)
			}
		}
	case m.btnID("back"):
		m.narrowDetail = false
		m.focus = focusList
	}
	return nil
}

func (m *Model) btnID(name string) string {
	prefix := m.paneUID
	if prefix == "" {
		prefix = "inbox"
	}
	return prefix + ":btn:" + name
}

// --- Async Port Commands ---

func (m *Model) refreshCmd() runtime.Cmd {
	if m.port == nil {
		return nil
	}
	m.loadSeq++
	seq := m.loadSeq
	m.loading = true
	req := appport.InboxListRequest{
		WorkspaceID:   m.workspaceID,
		AllWorkspaces: m.allWorkspaces,
		Limit:         defaultListLimit,
	}
	paneUID := m.paneUID
	port := m.port
	return func(ctx context.Context) runtime.Msg {
		if ctx == nil {
			ctx = context.Background()
		}
		res, err := port.ListInbox(ctx, req)
		return inboxLoadedMsg{paneUID: paneUID, seq: seq, res: res, err: err}
	}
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
	if all && m.allWorkspaces {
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
