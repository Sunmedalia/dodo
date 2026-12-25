package tui

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/core"
	"dodo/internal/inbox"
)

// syncInboxNotice pops a bottom-bar Toast whenever a new high-signal message
// arrives in the shared inbox (e.g. from an external agent hook or peer harness).
func (c *modalController) syncInboxNotice() {
	a := c.a
	if a.inboxPort() == nil {
		return
	}
	ver := a.inboxPort().Version()
	if ver == a.inboxCtrl.lastVer && !a.inboxCtrl.lastPoll.IsZero() && time.Since(a.inboxCtrl.lastPoll) < 500*time.Millisecond {
		return
	}
	a.inboxCtrl.lastVer = ver
	a.inboxCtrl.lastPoll = time.Now()
	id, msg := a.inboxPort().LatestNotice()
	if id == 0 || id <= a.inboxCtrl.lastNoticeID || msg == nil {
		return
	}
	a.inboxCtrl.lastNoticeID = id
	if inbox.NormalizeRecipient(msg.From) == "human" {
		return
	}
	icon := c.inboxKindIcon(msg.Kind)
	route := msg.From
	if !msg.IsBroadcast() {
		route += a.arrowRight() + "@" + msg.To
	}
	level := ToastInfo
	switch msg.Kind {
	case "error":
		level = ToastError
	case "permission":
		level = ToastWarn
	case "done":
		level = ToastSuccess
	}
	text := fmt.Sprintf("%s [%s] %s", icon, route, msg.Summary())
	now := time.Now()
	// Avoid clobbering an interactive user-action toast set within the last 500ms,
	// while still recording every inbox alert in toast history.
	if a.toast != "" && !a.toastAt.IsZero() && now.Sub(a.toastAt) < 500*time.Millisecond {
		a.recordToastHistory(level, text, now)
		return
	}
	a.ToastWithLevel(level, text, 5*time.Second)
}

func (c *modalController) inboxKindIcon(kind string) string {
	a := c.a
	switch kind {
	case "permission":
		if a.ascii {
			return "!"
		}
		return "⚠"
	case "error":
		if a.ascii {
			return "x"
		}
		return "✕"
	case "done":
		if a.ascii {
			return "ok"
		}
		return "✓"
	default:
		if a.ascii {
			return "M"
		}
		return "✉"
	}
}

func (c *modalController) openSendInboxModal() {
	c.openModal(&Modal{
		Title:       "Send to Agent Inbox",
		Placeholder: "@codex review auth.go  (or plain text to broadcast to all harnesses)…",
		Hint:        "Prefix @agent for direct delivery · Enter sends · Esc cancels",
		OnSubmit: func(raw string) {
			c.postHumanInboxText(raw)
		},
	})
}

func parseHumanInboxInput(raw string) (to, body, errMsg string) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", "", "Message cannot be empty"
	}
	if strings.HasPrefix(text, "@") {
		sp := strings.IndexAny(text, " \t")
		if sp < 0 {
			recip := strings.TrimSpace(strings.TrimPrefix(text, "@"))
			if recip == "" {
				return "", "", "Enter @agent followed by a message"
			}
			return "", "", fmt.Sprintf("Enter a message after @%s", recip)
		}
		recip := strings.TrimSpace(strings.TrimPrefix(text[:sp], "@"))
		rest := strings.TrimSpace(text[sp+1:])
		if recip == "" {
			return "", "", "Enter @agent followed by a message"
		}
		if rest == "" {
			return "", "", fmt.Sprintf("Enter a message after @%s", recip)
		}
		return recip, rest, ""
	}
	return "*", text, ""
}

func (c *modalController) postHumanInboxText(raw string) bool {
	a := c.a
	to, body, errMsg := parseHumanInboxInput(raw)
	if errMsg != "" {
		a.Toast(errMsg)
		return false
	}
	return c.postHumanInboxMessage(to, body)
}

func (c *modalController) postHumanInboxMessage(to, body string) bool {
	return c.postHumanInboxMessageWithReply(to, body, 0)
}

func (c *modalController) postHumanInboxMessageWithReply(to, body string, replyTo uint64) bool {
	a := c.a
	body = strings.TrimSpace(body)
	if body == "" || a.inboxPort() == nil {
		if body == "" {
			a.Toast("Message cannot be empty")
		}
		return false
	}
	to = strings.TrimSpace(to)
	if to == "" {
		to = "*"
	}
	wsID, wsTitle, paneID := 0, "", 0
	if vs := a.currentView(); vs.WS != nil {
		wsID = vs.WSID
		wsTitle = a.workspaceDesc(vs.WS).Title
		if pDesc := a.paneDesc(vs.ActivePane); pDesc.ID > 0 && pDesc.Kind != core.PaneInbox {
			paneID = pDesc.ID
		}
	}
	if replyTo > 0 {
		if _, ok := a.inboxPort().Get(replyTo); !ok {
			replyTo = 0
		}
	}
	saved := a.inboxPort().Post(inbox.Message{
		WorkspaceID: wsID,
		Workspace:   wsTitle,
		PaneID:      paneID,
		ReplyTo:     replyTo,
		From:        "human",
		To:          to,
		Kind:        "message",
		Title:       body,
		Body:        body,
	})
	if saved.ID == 0 {
		a.Toast("Failed to send inbox message")
		return false
	}
	dest := "all harnesses"
	if !saved.IsBroadcast() {
		dest = "@" + saved.To
	}
	a.Toast(fmt.Sprintf("Sent inbox %s to %s", saved.DisplayID(), dest))
	return true
}
