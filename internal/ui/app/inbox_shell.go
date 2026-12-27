package app

import (
	"fmt"
	"strings"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
)

func (m *WorkbenchModel) isDedicatedInboxTab() bool {
	panes := m.activeTabAllPanes()
	if len(panes) != 1 {
		return false
	}
	return canonicalKind(panes[0].Kind) == "inbox"
}

// openOrToggleInboxTab opens or focuses a dedicated Inbox tab (or switches back
// to inboxReturnTabID if the user is already viewing the dedicated Inbox tab).
func (m *WorkbenchModel) openOrToggleInboxTab() runtime.Cmd {
	ws := m.store.ActiveWorkspace()
	curTab := m.store.ActiveTab()

	// Toggle back if already on a dedicated Inbox tab and return tab still exists.
	if m.isDedicatedInboxTab() && ws != nil && m.ops.inboxReturnTabID > 0 {
		if m.ops.inboxReturnWSID == 0 || m.ops.inboxReturnWSID == ws.ID {
			for _, tab := range ws.Tabs {
				if tab.ID == m.ops.inboxReturnTabID && (curTab == nil || tab.ID != curTab.ID) {
					m.ops.inboxReturnTabID = 0
					m.ops.inboxReturnWSID = 0
					return m.switchToTab(ws, tab)
				}
			}
		}
	}

	// Focus an existing Inbox pane in the active workspace if present.
	if ws != nil {
		for _, p := range m.store.Snapshot.Panes {
			if p.WorkspaceID == ws.ID && canonicalKind(p.Kind) == "inbox" {
				if curTab != nil && p.TabID != curTab.ID {
					m.ops.inboxReturnTabID = curTab.ID
					m.ops.inboxReturnWSID = ws.ID
				}
				return m.focusPaneByTarget(p.UID)
			}
		}
		if curTab != nil {
			m.ops.inboxReturnTabID = curTab.ID
			m.ops.inboxReturnWSID = ws.ID
		}
		focus := true
		return store.NewTabCmd(m.opts.Client, appport.NewTabRequest{
			Workspace: m.activeWorkspaceRef(),
			Kind:      "inbox",
			Title:     "Inbox",
			Focus:     &focus,
		})
	}
	return m.openOrFocusTabKind("inbox", "Inbox")
}

func (m *WorkbenchModel) closeInboxTabOrPane(paneUID string) runtime.Cmd {
	ws := m.store.ActiveWorkspace()
	curTab := m.store.ActiveTab()
	if ws != nil && curTab != nil && m.isDedicatedInboxTab() && len(ws.Tabs) > 1 {
		// Capture the Inbox workspace/tab refs BEFORE switching focus back so we
		// close the Inbox tab instead of the user's working return tab.
		inboxWSRef := m.activeWorkspaceRef()
		inboxTabRef := m.activeTabRef()
		var returnCmd runtime.Cmd
		if m.ops.inboxReturnTabID > 0 && m.ops.inboxReturnTabID != curTab.ID &&
			(m.ops.inboxReturnWSID == 0 || m.ops.inboxReturnWSID == ws.ID) {
			for _, tab := range ws.Tabs {
				if tab.ID == m.ops.inboxReturnTabID {
					returnCmd = m.switchToTab(ws, tab)
					break
				}
			}
		}
		m.ops.inboxReturnTabID = 0
		m.ops.inboxReturnWSID = 0
		closeCmd := store.CloseTabCmd(m.opts.Client, inboxWSRef, inboxTabRef, false)
		if returnCmd != nil {
			return runtime.Sequence(returnCmd, closeCmd)
		}
		return closeCmd
	}
	return m.closePaneDirect(paneUID)
}

func (m *WorkbenchModel) handleAgentOpenInbox(to, body string) runtime.Cmd {
	if strings.TrimSpace(body) == "" {
		return m.openOrToggleInboxTab()
	}
	wsID := 0
	if ws := m.store.ActiveWorkspace(); ws != nil {
		wsID = ws.ID
	}
	return m.sendInboxQuickCmd(appport.InboxSendRequest{
		From:        "human",
		SenderPane:  "",
		WorkspaceID: wsID,
		To:          strings.TrimSpace(to),
		Kind:        "message",
		Body:        strings.TrimSpace(body),
	})
}

func (m *WorkbenchModel) openInboxQuickSendTo(to string) {
	m.formModal.Open("Send Inbox Message", "Send", []kit.FormField{
		{ID: "to", Label: "To (agent/pane/alias, optional)", Kind: kit.FieldText, Value: strings.TrimSpace(to), Placeholder: "Leave blank for broadcast"},
		{ID: "kind", Label: "Kind", Kind: kit.FieldSelect, Options: []string{"message", "handoff", "status"}, Value: "message"},
		{ID: "title", Label: "Title", Kind: kit.FieldText, Placeholder: "Subject"},
		{ID: "body", Label: "Message", Kind: kit.FieldMultiline, Required: true, Placeholder: "Message body…"},
	}, formInboxSend)
	m.overlay = overlayForm
}

func (m *WorkbenchModel) handleInboxMessageEvent(ev appport.EventEnvelope) runtime.Cmd {
	from := strings.TrimSpace(ev.InboxFrom)
	if strings.EqualFold(from, "human") {
		return nil
	}
	if from == "" {
		from = "agent"
	}
	route := from
	to := strings.TrimSpace(ev.InboxRecipient)
	if to == "" {
		to = strings.TrimSpace(ev.InboxTo)
	}
	if to != "" && to != "*" {
		if strings.EqualFold(to, "human") && strings.TrimSpace(m.ops.userName) != "" {
			to = strings.TrimSpace(m.ops.userName)
		}
		route += " " + m.asciiGlyph("→", "->") + " " + to
	}
	summary := strings.TrimSpace(ev.Text)
	if summary == "" {
		summary = strings.TrimSpace(ev.Detail)
	}
	if summary == "" {
		summary = "New inbox message"
	}

	level := kit.ToastInfo
	icon := m.asciiGlyph("✉", "@")
	kind := strings.ToLower(strings.TrimSpace(ev.InboxKind))
	switch {
	case strings.Contains(kind, "perm") || strings.Contains(kind, "approval"):
		level = kit.ToastWarning
		icon = m.asciiGlyph("⚠", "!")
	case strings.Contains(kind, "err") || strings.Contains(kind, "fail"):
		level = kit.ToastError
		icon = m.asciiGlyph("✗", "x")
	case strings.Contains(kind, "done") || strings.Contains(kind, "complete"):
		level = kit.ToastSuccess
		icon = m.asciiGlyph("✓", "+")
	}

	title := fmt.Sprintf("%s [%s]", icon, route)
	now := m.now()
	// Avoid clobbering a user-initiated toast emitted within the last 500ms; still log it.
	if !m.ops.lastUserToastAt.IsZero() && now.Sub(m.ops.lastUserToastAt) < 500*time.Millisecond {
		m.recordToast(level, title, summary, now)
		return nil
	}
	return m.pushNotification(level, title, summary)
}

// pushToast shows a short-lived status-bar toast for user-initiated feedback.
// Only warnings and errors are recorded in Notification History so routine
// confirmations do not drown out real alerts and async notifications.
func (m *WorkbenchModel) pushToast(level kit.ToastLevel, title, message string) runtime.Cmd {
	record := level == kit.ToastWarning || level == kit.ToastError
	return m.pushToastInternal(level, title, message, true, record)
}

// pushNotification shows a status-bar toast for async/system notifications and
// always logs it to Notification History.
func (m *WorkbenchModel) pushNotification(level kit.ToastLevel, title, message string) runtime.Cmd {
	return m.pushToastInternal(level, title, message, false, true)
}

func (m *WorkbenchModel) pushToastInternal(level kit.ToastLevel, title, message string, userInitiated, recordHistory bool) runtime.Cmd {
	if strings.TrimSpace(title) == "" && strings.TrimSpace(message) == "" {
		return nil
	}
	now := m.now()
	if userInitiated {
		m.ops.lastUserToastAt = now
	}
	dur := m.toasts.DefaultDuration
	if dur <= 0 {
		dur = 4 * time.Second
	}
	m.toasts.Push(level, title, message, now, dur)
	if recordHistory {
		m.recordToast(level, title, message, now)
	}
	return runtime.After(dur+50*time.Millisecond, func(t time.Time) runtime.Msg {
		return toastExpireMsg{Now: t}
	})
}

func (m *WorkbenchModel) focusedPaneAcceptsRawKeys() bool {
	if m.sidebarFocused {
		return false
	}
	fp := m.store.FocusedPane()
	if fp == nil {
		return false
	}
	pm := m.ensurePane(*fp)
	return pm != nil && pm.AcceptsRawKeys()
}
