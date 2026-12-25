package tui

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/core"
	"dodo/internal/inbox"
	"github.com/gdamore/tcell/v3"
)

type inboxPaneView struct {
	selected       int
	selectedID     uint64 // stable message ID so new incoming messages never shift selection
	scroll         int    // index of first visible message in the filtered list
	detailID       uint64
	detailScroll   int
	filterKind     string // "" | "unread" | "permission" | "error" | "done" | "message"
	search         string
	searchInput    TextInput
	searching      bool
	composing      bool
	composeTo      string
	composeReplyTo uint64
	composePrompt  string
	composeInput   string
	composeEditor  TextInput
	returnTabID    int
	listRect       core.Rect
	detailRect     core.Rect
}

func (v *inboxPaneView) syncSelection(filtered []inbox.Message) {
	if len(filtered) == 0 {
		v.selected = 0
		v.selectedID = 0
		return
	}
	if v.selectedID != 0 {
		for i, m := range filtered {
			if m.ID == v.selectedID {
				v.selected = i
				return
			}
		}
	}
	if v.selected < 0 {
		v.selected = 0
	}
	if v.selected >= len(filtered) {
		v.selected = len(filtered) - 1
	}
	v.selectedID = filtered[v.selected].ID
}

func (v *inboxPaneView) setSelectedIndex(filtered []inbox.Message, idx int) {
	if len(filtered) == 0 {
		v.selected = 0
		v.selectedID = 0
		return
	}
	idx = max(0, min(len(filtered)-1, idx))
	v.selected = idx
	v.selectedID = filtered[idx].ID
}

var inboxFilterKinds = []struct {
	key   string
	label string
}{
	{"", "All"},
	{"unread", "Unread"},
	{"permission", "Perm"},
	{"error", "Err"},
	{"done", "Done"},
	{"message", "Msg"},
}

// openInboxPane opens or focuses the Agent Inbox as its own workspace tab
// (or focuses an existing Inbox pane in the current workspace), remembering
// the previous tab so Esc returns cleanly.
func (c *inboxController) openInboxPane() {
	a := c.a
	if a.navPort() == nil {
		return
	}
	wsID, tabID := a.viewScope()
	p, targetTabID, prevTabID, _ := a.navPort().FocusOrOpenTabWithKindIn(wsID, tabID, core.PaneInbox, !a.viewOverride)
	if a.viewOverride && targetTabID > 0 {
		a.viewTabID = targetTabID
	}
	if p != nil {
		v := a.inboxView(a.currentView().ActivePaneID)
		if prevTabID != 0 {
			v.returnTabID = prevTabID
		}
	}
	a.SyncFocusWithActivePane()
}

func (c *inboxController) closeInboxPane(p *core.Pane, v *inboxPaneView) {
	a := c.a
	if p == nil || a.layoutPort() == nil || a.workspaceQueryPort() == nil {
		return
	}
	vs := a.currentView()
	if len(vs.LeafIDs) > 1 {
		a.closePane(vs.ActivePaneID)
		return
	}
	wsID, tabID := vs.WSID, vs.TabID
	if a.workspaceQueryPort().CanCloseWorkspaceTab(wsID, tabID) {
		returnTabID := 0
		if v != nil {
			returnTabID = v.returnTabID
		}
		a.closeWorkspaceTabThen(wsID, tabID, func() {
			if returnTabID != 0 && returnTabID != tabID {
				a.switchWorkspaceTab(wsID, returnTabID)
			}
		})
	}
}

func (c *inboxController) inboxAllNewestFirst() []inbox.Message {
	a := c.a
	if a.inboxPort() == nil {
		return nil
	}
	raw := a.inboxPort().List(inbox.Filter{Limit: inbox.DefaultMaxMessages})
	n := len(raw)
	out := make([]inbox.Message, n)
	for i := 0; i < n; i++ {
		out[i] = raw[n-1-i]
	}
	return out
}

func filterInboxMessages(newestFirst []inbox.Message, filterKind, search string) []inbox.Message {
	q := strings.ToLower(strings.TrimSpace(search))
	out := make([]inbox.Message, 0, len(newestFirst))
	for _, m := range newestFirst {
		switch filterKind {
		case "":
		case "unread":
			if m.IsReadBy("human") {
				continue
			}
		default:
			if m.Kind != filterKind {
				continue
			}
		}
		if q != "" {
			if !inboxMatchesQuery(m, q) {
				continue
			}
		}
		out = append(out, m)
	}
	return out
}

func inboxMatchesQuery(m inbox.Message, lowQ string) bool {
	if strings.Contains(strings.ToLower(m.Title), lowQ) ||
		strings.Contains(strings.ToLower(m.Body), lowQ) ||
		strings.Contains(strings.ToLower(m.From), lowQ) ||
		strings.Contains(strings.ToLower(m.To), lowQ) ||
		strings.Contains(strings.ToLower(m.Kind), lowQ) ||
		strings.Contains(strings.ToLower(m.Event), lowQ) ||
		strings.Contains(strings.ToLower(m.PaneRef), lowQ) ||
		strings.Contains(strings.ToLower(m.PaneTag), lowQ) ||
		strings.Contains(strings.ToLower(m.Workspace), lowQ) ||
		strings.Contains(strings.ToLower(m.FilePath), lowQ) ||
		strings.Contains(strings.ToLower(m.DisplayID()), lowQ) ||
		strings.Contains(strings.ToLower(m.ReplyDisplayID()), lowQ) ||
		strings.Contains(strings.ToLower(m.SupersedesDisplayID()), lowQ) ||
		strings.Contains(strings.ToLower(m.SupersededByDisplayID()), lowQ) {
		return true
	}
	return strings.Contains(fmt.Sprintf("#%d", m.ID), lowQ)
}

func findInboxMessageByID(msgs []inbox.Message, id uint64) (inbox.Message, bool) {
	for _, m := range msgs {
		if m.ID == id {
			return m, true
		}
	}
	return inbox.Message{}, false
}

func (c *inboxController) inboxKindColor(kind string) tcell.Color {
	a := c.a
	switch kind {
	case "permission":
		return a.palette.Warning
	case "error":
		return a.palette.Danger
	case "done":
		return a.palette.Success
	case "message":
		return a.palette.Info
	default:
		return a.palette.Accent
	}
}

func formatInboxTime(ts time.Time) string {
	if ts.IsZero() {
		return ""
	}
	loc := ts.Local()
	now := time.Now()
	if loc.Year() == now.Year() && loc.YearDay() == now.YearDay() {
		return loc.Format("15:04:05")
	}
	return loc.Format("01-02 15:04")
}

func inboxRouteLabel(m inbox.Message) string {
	from := strings.TrimSpace(m.From)
	if from == "" {
		from = "agent"
	}
	if m.IsBroadcast() {
		return from
	}
	return from + "→@" + m.To
}

func (c *inboxController) inboxParticipantLabel(raw string) string {
	a := c.a
	s := strings.TrimSpace(raw)
	if s == "" {
		return "agent"
	}
	if inbox.NormalizeRecipient(s) == "human" {
		return a.cfg.EffectiveUserName()
	}
	return s
}

func (c *inboxController) inboxRouteDisplay(m inbox.Message) string {
	a := c.a
	from := c.inboxParticipantLabel(m.From)
	if m.IsBroadcast() {
		return from
	}
	return from + a.arrowRight() + "@" + c.inboxParticipantLabel(m.To)
}

func (c *inboxController) openInboxDetail(v *inboxPaneView, msg inbox.Message) {
	a := c.a
	if v == nil {
		return
	}
	if !msg.IsReadBy("human") && a.inboxPort() != nil {
		a.inboxPort().Ack("human", 0, []uint64{msg.ID})
	}
	v.detailID = msg.ID
	v.detailScroll = 0
}

func (c *inboxController) inboxPaneLabel(msg inbox.Message) string {
	a := c.a
	if msg.PaneID > 0 && a.workspaceQueryPort() != nil {
		if ref := a.workspaceQueryPort().PaneRefByID(msg.PaneID); ref != "" {
			return ref
		}
	}
	if msg.PaneRef != "" {
		return msg.PaneRef
	}
	if msg.PaneTag != "" {
		return msg.PaneTag
	}
	if msg.PaneID > 0 {
		return fmt.Sprintf("p%d", msg.PaneID)
	}
	return ""
}

func (c *inboxController) jumpToInboxPane(msg inbox.Message) {
	a := c.a
	if a.inboxPort() == nil || a.layoutPort() == nil {
		return
	}
	if !msg.IsReadBy("human") {
		a.inboxPort().Ack("human", 0, []uint64{msg.ID})
	}
	if msg.PaneID <= 0 {
		a.Toast("This message is not linked to a specific pane")
		return
	}
	if a.focusNotificationPane(msg.PaneID) {
		a.Toast(fmt.Sprintf("Focused %s [%s]", c.inboxPaneLabel(msg), msg.From))
		return
	}
	a.Toast(fmt.Sprintf("Source pane %s is no longer open", c.inboxPaneLabel(msg)))
}

func (c *inboxController) startInboxCompose(v *inboxPaneView, replyTo string) {
	c.startInboxComposeReply(v, replyTo, 0)
}

func (c *inboxController) startInboxComposeReply(v *inboxPaneView, replyTo string, replyToID uint64) {
	a := c.a
	if v == nil {
		return
	}
	v.searching = false
	v.composing = true
	v.composeInput = ""
	v.composeReplyTo = replyToID
	replyTo = inbox.NormalizeRecipient(replyTo)
	if replyTo != "" && replyTo != "human" {
		v.composeTo = replyTo
		if replyToID > 0 {
			parentLbl := inbox.FormatMessageID(replyToID)
			if parent, ok := a.inboxPort().Get(replyToID); ok {
				parentLbl = parent.DisplayID()
			}
			v.composePrompt = fmt.Sprintf("Reply to @%s (%s)", replyTo, parentLbl)
		} else {
			v.composePrompt = "Reply to @" + replyTo
		}
	} else {
		v.composeTo = ""
		v.composePrompt = "Send to Agent Inbox"
	}
}

func (c *inboxController) toggleInboxMessageRead(msg inbox.Message) {
	a := c.a
	if a.inboxPort() == nil || msg.ID == 0 {
		return
	}
	if msg.IsReadBy("human") {
		a.inboxPort().Unack("human", []uint64{msg.ID})
		a.Toast("Marked " + msg.DisplayID() + " unread")
	} else {
		a.inboxPort().Ack("human", 0, []uint64{msg.ID})
		a.Toast("Marked " + msg.DisplayID() + " read")
	}
}

func (c *inboxController) deleteInboxMessage(v *inboxPaneView, msg inbox.Message) {
	a := c.a
	if a.inboxPort() == nil || msg.ID == 0 {
		return
	}
	if a.inboxPort().Delete([]uint64{msg.ID}) > 0 {
		if v != nil && v.detailID == msg.ID {
			v.detailID = 0
			v.detailScroll = 0
		}
		if v != nil && v.selectedID == msg.ID {
			v.selectedID = 0
		}
		a.Toast("Deleted inbox message " + msg.DisplayID())
	}
}

func (c *inboxController) confirmClearInbox() {
	a := c.a
	if a.inboxPort() == nil {
		return
	}
	a.modalCtrl.openConfirmModal(
		"Clear Agent Inbox?",
		"All messages in the shared inbox will be removed",
		"Clear inbox",
		func() {
			n := a.inboxPort().Clear(0)
			a.Toast(fmt.Sprintf("Cleared %d inbox message(s)", n))
		},
	)
}

func (c *inboxController) copyInboxMessage(msg inbox.Message) {
	a := c.a
	var sb strings.Builder
	fmt.Fprintf(&sb, "[%s] %s", inboxRouteLabel(msg), msg.Summary())
	if body := strings.TrimSpace(msg.Body); body != "" && body != strings.TrimSpace(msg.Title) {
		sb.WriteString("\n\n")
		sb.WriteString(body)
	}
	a.copyToClipboard(sb.String(), fmt.Sprintf("message %s", msg.DisplayID()))
}

func (c *inboxController) retryInboxScheduleNotification(msg inbox.Message) {
	a := c.a
	ip := a.inboxPort()
	if ip == nil || msg.ID == 0 {
		return
	}
	dispID := msg.DisplayID()
	a.spawnBG(func(ctx context.Context) {
		callCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
		defer cancel()
		rec, err := ip.RetryScheduleNotification(callCtx, dispID)
		a.Post(func() {
			if err != nil {
				a.Toast("Retry schedule failed: " + err.Error())
				return
			}
			a.Toast(fmt.Sprintf("Message %s delivery state: %s (attempts=%d)", rec.DisplayID, rec.State, rec.Attempts))
		})
	})
}

func (c *inboxController) drawInboxPane(ws *core.Workspace, p *core.Pane, r core.Rect, focused bool) {
	a := c.a
	if p == nil {
		return
	}
	paneID := a.paneDesc(p).ID
	v := a.inboxView(paneID)
	all := c.inboxAllNewestFirst()
	unread := 0
	for _, m := range all {
		if !m.IsReadBy("human") {
			unread++
		}
	}

	var detailMsg inbox.Message
	inDetail := false
	if v.detailID != 0 {
		if m, ok := findInboxMessageByID(all, v.detailID); ok {
			detailMsg = m
			inDetail = true
		} else {
			v.detailID = 0
			v.detailScroll = 0
		}
	}

	mark := "✉"
	sep := "›"
	if a.ascii {
		mark = "M"
		sep = ">"
	}
	title := mark + " Inbox"
	badge := "Esc close"
	if inDetail {
		title = fmt.Sprintf("%s Inbox %s %s", mark, sep, detailMsg.DisplayID())
		badge = "Esc back"
	} else if unread > 0 {
		title = fmt.Sprintf("%s Inbox (%d unread)", mark, unread)
	}
	if v.composing {
		badge = "Esc cancel"
	} else if v.searching {
		badge = "Esc clear"
	}

	inner := a.drawWorkbenchPaneFrame(r, title, badge, a.styles.Muted, focused, true, paneID)
	if inner.W < 8 || inner.H < 4 {
		return
	}

	if inDetail {
		c.drawInboxDetailView(paneID, v, all, detailMsg, inner, focused)
	} else {
		c.drawInboxListView(paneID, v, all, unread, inner, focused)
	}
}
