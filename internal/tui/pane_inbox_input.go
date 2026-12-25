package tui

import (
	"fmt"
	"strings"

	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
)

func (c *inboxController) drawInboxComposeBar(v *inboxPaneView, r core.Rect, focused bool) {
	a := c.a
	if r.H < 3 || r.W < 10 {
		return
	}
	g := a.glyphs()
	a.put(r.X, r.Y, r.W, strings.Repeat(g.h, r.W), a.styles.BorderFocus)
	hdrR := core.Rect{X: r.X, Y: r.Y + 1, W: r.W, H: 1}
	a.fill(hdrR, a.styles.Raised)
	prompt := v.composePrompt
	if prompt == "" {
		prompt = "Send to Agent Inbox"
	}
	editMark := "✎ "
	if a.ascii {
		editMark = "* "
	}
	a.put(r.X+1, r.Y+1, max(0, r.W-2), a.fit(editMark+prompt+" (Enter send"+a.dotSep()+"Esc cancel)", max(0, r.W-2)), a.styles.Raised.Foreground(a.palette.Accent).Bold(true))

	inR := core.Rect{X: r.X, Y: r.Y + 2, W: r.W, H: 1}
	a.fill(inR, a.styles.Surface)
	px := r.X + 1
	px += a.put(px, r.Y+2, 2, "> ", a.styles.Surface.Foreground(a.palette.Accent).Bold(true))
	placeholder := "@codex please review (or plain text to broadcast)" + a.ellipsis()
	if v.composeTo != "" {
		toPrefix := "@" + v.composeTo + " "
		maxPrefix := max(0, r.X+r.W-px-6)
		px += a.put(px, r.Y+2, maxPrefix, a.fit(toPrefix, maxPrefix), a.styles.Surface.Foreground(a.palette.Info).Bold(true))
		placeholder = "Type reply message" + a.ellipsis()
	}
	inW := max(1, r.X+r.W-px-1)
	v.composeEditor.SyncFrom(v.composeInput)
	cx := v.composeEditor.Render(
		a,
		px, r.Y+2, inW,
		a.styles.Surface.Foreground(a.palette.FG),
		a.styles.Surface.Foreground(a.palette.Muted),
		placeholder,
		false,
	)
	if focused && a.screen != nil && a.modal == nil {
		a.screen.ShowCursor(cx, r.Y+2)
	}
}

func (c *inboxController) handleInboxKey(e *tcell.EventKey, name string) {
	a := c.a
	vs := a.currentView()
	ws := vs.WS
	if ws == nil {
		return
	}
	p := vs.ActivePane
	pDesc := a.paneDesc(p)
	if p == nil || pDesc.Kind != core.PaneInbox {
		return
	}
	v := a.inboxView(pDesc.ID)

	// 1. Inline compose / reply input.
	if v.composing {
		switch name {
		case "escape":
			v.composing = false
			v.composeTo = ""
			v.composeReplyTo = 0
			v.composeInput = ""
			v.composeEditor.Clear()
		case "enter":
			body := strings.TrimSpace(v.composeInput)
			if v.composeTo != "" {
				if body == "" {
					a.Toast("Reply message cannot be empty")
					return
				}
				if !a.modalCtrl.postHumanInboxMessageWithReply(v.composeTo, body, v.composeReplyTo) {
					return
				}
			} else {
				if !a.modalCtrl.postHumanInboxText(body) {
					return
				}
			}
			v.composing = false
			v.composeTo = ""
			v.composeReplyTo = 0
			v.composeInput = ""
			v.composeEditor.Clear()
		default:
			v.composeEditor.SyncFrom(v.composeInput)
			if handled, changed := v.composeEditor.HandleKey(e, name); handled && changed {
				v.composeInput = v.composeEditor.Value()
			}
		}
		return
	}

	all := c.inboxAllNewestFirst()

	// 2. Detail view controls.
	if v.detailID != 0 {
		msg, ok := findInboxMessageByID(all, v.detailID)
		if !ok {
			v.detailID = 0
			v.detailScroll = 0
			return
		}
		switch name {
		case "escape", "backspace", "h", "left", "q":
			v.detailID = 0
			v.detailScroll = 0
		case "j", "down":
			v.detailScroll++
		case "k", "up":
			v.detailScroll = max(0, v.detailScroll-1)
		case "pagedown", "ctrl+d":
			v.detailScroll += max(1, v.detailRect.H-2)
		case "pageup", "ctrl+u":
			v.detailScroll = max(0, v.detailScroll-max(1, v.detailRect.H-2))
		case "home":
			v.detailScroll = 0
		case "shift+g", "end":
			v.detailScroll += 10000
		case "g":
			if e.Str() == "G" {
				v.detailScroll += 10000
			} else {
				c.jumpToInboxPane(msg)
			}
		case "o", "enter":
			c.jumpToInboxPane(msg)
		case "r":
			if e.Str() == "R" {
				c.retryInboxScheduleNotification(msg)
			} else {
				c.startInboxComposeReply(v, msg.From, msg.ID)
			}
		case "shift+r":
			c.retryInboxScheduleNotification(msg)
		case "m":
			c.toggleInboxMessageRead(msg)
		case "d", "delete":
			c.deleteInboxMessage(v, msg)
		case "n":
			c.startInboxCompose(v, "")
		case "y":
			c.copyInboxMessage(msg)
		case "[":
			for i, m := range all {
				if m.ID == msg.ID && i > 0 {
					c.openInboxDetail(v, all[i-1])
					break
				}
			}
		case "]":
			for i, m := range all {
				if m.ID == msg.ID && i+1 < len(all) {
					c.openInboxDetail(v, all[i+1])
					break
				}
			}
		}
		return
	}

	filtered := filterInboxMessages(all, v.filterKind, v.search)

	// 3. Live search input.
	if v.searching {
		v.syncSelection(filtered)
		switch name {
		case "escape":
			v.searching = false
			v.search = ""
			v.searchInput.Clear()
			v.selected = 0
			v.selectedID = 0
			v.scroll = 0
		case "enter":
			v.searching = false
		case "up", "ctrl+p":
			v.setSelectedIndex(filtered, v.selected-1)
		case "down", "ctrl+n":
			v.setSelectedIndex(filtered, v.selected+1)
		case "backspace":
			v.searchInput.SyncFrom(v.search)
			if v.searchInput.Empty() {
				v.searching = false
			} else if v.searchInput.Backspace() {
				v.search = v.searchInput.Value()
				v.selected = 0
				v.selectedID = 0
				v.scroll = 0
			}
		default:
			v.searchInput.SyncFrom(v.search)
			if handled, changed := v.searchInput.HandleKey(e, name); handled && changed {
				v.search = v.searchInput.Value()
				v.selected = 0
				v.selectedID = 0
				v.scroll = 0
			}
		}
		return
	}

	// 4. List navigation & actions (keep selection anchored by stable message ID).
	v.syncSelection(filtered)
	switch name {
	case "escape":
		if v.search != "" {
			v.search = ""
			v.searchInput.Clear()
			v.selected = 0
			v.selectedID = 0
			v.scroll = 0
			return
		}
		c.closeInboxPane(p, v)
	case "/":
		v.searching = true
	case "j", "down", "ctrl+n":
		v.setSelectedIndex(filtered, v.selected+1)
	case "k", "up":
		v.setSelectedIndex(filtered, v.selected-1)
	case "pagedown":
		v.setSelectedIndex(filtered, v.selected+5)
	case "pageup":
		v.setSelectedIndex(filtered, v.selected-5)
	case "home":
		v.setSelectedIndex(filtered, 0)
		v.scroll = 0
	case "g":
		if e.Str() == "G" {
			v.setSelectedIndex(filtered, len(filtered)-1)
		} else {
			v.setSelectedIndex(filtered, 0)
			v.scroll = 0
		}
	case "shift+g", "end":
		v.setSelectedIndex(filtered, len(filtered)-1)
	case "enter", "space", "l", "right":
		if v.selected >= 0 && v.selected < len(filtered) {
			c.openInboxDetail(v, filtered[v.selected])
		}
	case "o":
		if v.selected >= 0 && v.selected < len(filtered) {
			c.jumpToInboxPane(filtered[v.selected])
		}
	case "n":
		c.startInboxCompose(v, "")
	case "r":
		if e.Str() == "R" && v.selected >= 0 && v.selected < len(filtered) {
			c.retryInboxScheduleNotification(filtered[v.selected])
			return
		}
		if v.selected >= 0 && v.selected < len(filtered) {
			c.startInboxComposeReply(v, filtered[v.selected].From, filtered[v.selected].ID)
		} else {
			c.startInboxCompose(v, "")
		}
	case "shift+r":
		if v.selected >= 0 && v.selected < len(filtered) {
			c.retryInboxScheduleNotification(filtered[v.selected])
		}
	case "m":
		if v.selected >= 0 && v.selected < len(filtered) {
			c.toggleInboxMessageRead(filtered[v.selected])
		}
	case "d", "delete":
		if v.selected >= 0 && v.selected < len(filtered) {
			c.deleteInboxMessage(v, filtered[v.selected])
		}
	case "y":
		if v.selected >= 0 && v.selected < len(filtered) {
			c.copyInboxMessage(filtered[v.selected])
		}
	case "a":
		n := a.inboxPort().Ack("human", 0, nil)
		if n > 0 {
			a.Toast(fmt.Sprintf("Marked %d inbox message(s) read", n))
		} else {
			a.Toast("All inbox messages are already read")
		}
	case "f", "tab":
		cur := 0
		for i, fk := range inboxFilterKinds {
			if fk.key == v.filterKind {
				cur = i
				break
			}
		}
		v.filterKind = inboxFilterKinds[(cur+1)%len(inboxFilterKinds)].key
		v.selected = 0
		v.selectedID = 0
		v.scroll = 0
	case "shift+tab":
		cur := 0
		for i, fk := range inboxFilterKinds {
			if fk.key == v.filterKind {
				cur = i
				break
			}
		}
		v.filterKind = inboxFilterKinds[(cur-1+len(inboxFilterKinds))%len(inboxFilterKinds)].key
		v.selected = 0
		v.selectedID = 0
		v.scroll = 0
	case "shift+c":
		if len(all) > 0 {
			c.confirmClearInbox()
		}
	case "c":
		if e.Str() == "C" && len(all) > 0 {
			c.confirmClearInbox()
		}
	}
}
