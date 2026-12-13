package tui

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/inbox"
)

// syncInboxNotice pops a bottom-bar Toast whenever a new high-signal message
// arrives in the shared inbox (e.g. from an external agent hook or peer harness).
func (a *App) syncInboxNotice() {
	if a.mgr == nil {
		return
	}
	id, msg := a.mgr.LatestInboxNotice()
	if id == 0 || id <= a.lastInboxNoticeID || msg == nil {
		return
	}
	a.lastInboxNoticeID = id
	if inbox.NormalizeRecipient(msg.From) == "human" {
		return
	}
	icon := a.inboxKindIcon(msg.Kind)
	route := msg.From
	if !msg.IsBroadcast() {
		route += "→@" + msg.To
	}
	a.toast = fmt.Sprintf("%s [%s] %s", icon, route, msg.Summary())
	a.toastUntil = time.Now().Add(5 * time.Second)
}

func (a *App) inboxKindIcon(kind string) string {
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

func (a *App) openSendInboxModal() {
	a.openModal(&Modal{
		Title:       "Send to Agent Inbox",
		Placeholder: "@codex review auth.go  (or plain text to broadcast to all harnesses)…",
		Hint:        "Prefix @agent for direct delivery · Enter sends · Esc cancels",
		OnSubmit: func(raw string) {
			a.postHumanInboxText(raw)
		},
	})
}

func (a *App) postHumanInboxText(raw string) {
	text := strings.TrimSpace(raw)
	if text == "" || a.mgr == nil {
		return
	}
	to := "*"
	body := text
	if strings.HasPrefix(text, "@") {
		if sp := strings.IndexAny(text, " \t"); sp > 1 {
			to = strings.TrimPrefix(text[:sp], "@")
			body = strings.TrimSpace(text[sp+1:])
		}
	}
	if body == "" {
		return
	}
	wsID, wsTitle, paneID := 0, "", 0
	if ws := a.mgr.ActiveWorkspace(); ws != nil {
		wsID = ws.ID
		wsTitle = ws.DisplayTitle()
		if p := ws.ActivePane(); p != nil {
			paneID = p.ID
		}
	}
	saved := a.mgr.PostInbox(inbox.Message{
		WorkspaceID: wsID,
		Workspace:   wsTitle,
		PaneID:      paneID,
		From:        "human",
		To:          to,
		Kind:        "message",
		Title:       body,
		Body:        body,
	})
	dest := "all harnesses"
	if !saved.IsBroadcast() {
		dest = "@" + saved.To
	}
	a.Toast(fmt.Sprintf("Sent inbox #%d to %s", saved.ID, dest))
}
