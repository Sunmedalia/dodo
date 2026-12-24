package core

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/agent/tools"
	"dodo/internal/core/events"
	"dodo/internal/inbox"
)

func (m *WorkspaceManager) workspaceByIDLocked(id int) *Workspace {
	for _, ws := range m.workspaces {
		if ws.ID == id {
			return ws
		}
	}
	return nil
}

// InboxPath returns the backing JSONL file path of the shared inbox (or "" in-memory).
func (m *WorkspaceManager) InboxPath() string {
	if m == nil || m.inbox == nil {
		return ""
	}
	return m.inbox.Path()
}

// PostInbox appends a message to the shared inbox, emits an `inbox.message`
// mux event, and notifies attached UI clients.
func (m *WorkspaceManager) PostInbox(msg inbox.Message) inbox.Message {
	saved, _ := m.postInboxErr(msg)
	return saved
}

// inboxPaneRecipientName returns a stable per-pane recipient identity for
// pane-addressed messages. Unnamed terminal panes keep RecipientName empty so
// generic harness readers (e.g. "pi") cannot read or ack a sibling pane's mail.
func inboxPaneRecipientName(p *Pane) string {
	if p.Kind == PaneAgent {
		return "dodo"
	}
	if inbox.ValidIdentity(p.CustomTitle) {
		return inbox.NormalizeRecipient(p.CustomTitle)
	}
	return ""
}

// inboxPaneName is called with the workspace lock held. Named terminal
// instances (pi-1, pi-2) have independent mailboxes.
func inboxPaneName(p *Pane) string {
	if name := inboxPaneRecipientName(p); name != "" {
		return name
	}
	if det := p.DetectedAgentStatus(); det != nil && det.Agent != "" {
		return inbox.NormalizeRecipient(det.Agent)
	}
	if ext := p.ExternalAgentStatus(); ext != nil && ext.Agent != "" {
		return inbox.NormalizeRecipient(ext.Agent)
	}
	return ""
}

func (m *WorkspaceManager) postInboxErr(msg inbox.Message) (inbox.Message, error) {
	if m == nil || m.inbox == nil {
		return msg, fmt.Errorf("shared inbox is unavailable")
	}
	var notice func(string) error
	if kind, _, ok := strings.Cut(msg.To, ":"); ok && (kind == "task" || kind == "dispatch" || kind == "worker" || kind == "run") {
		e, err := m.engine()
		if err != nil {
			return msg, err
		}
		runID, target, err := e.ResolveRecipient(context.Background(), msg.To)
		if err != nil {
			return msg, err
		}
		m.mu.RLock()
		ws, _, err := m.resolveTargetLocked(target)
		if err == nil {
			msg.WorkspaceID = ws.ID
			msg.Workspace = ws.DisplayTitle()
		}
		m.mu.RUnlock()
		if err != nil {
			return msg, err
		}
		msg.To = target
		switch msg.Kind {
		case "question", "reply", "blocked", "dispatch", "handoff", "worker_done", "worker_failed":
			notice = func(id string) error { return e.NotifyMessage(runID, target, id, msg.Kind) }
		}
	}
	if inbox.IsPaneAddress(msg.To) {
		m.mu.RLock()
		ws, p, err := m.resolveTargetLocked(inbox.NormalizeRecipient(msg.To))
		if err == nil && p != nil {
			msg.WorkspaceID, msg.Workspace = ws.ID, ws.DisplayTitle()
			msg.RecipientRef, msg.RecipientName = p.ScopeRef(ws.ID), inboxPaneRecipientName(p)
			msg.To = p.UID
			if msg.To == "" {
				msg.To = msg.RecipientRef
			}
		}
		m.mu.RUnlock()
		if err == nil && p != nil {
			m.noteInboxPanes(msg.To, msg.RecipientRef)
		}
		if err != nil {
			return msg, err
		}
		if p == nil {
			return msg, fmt.Errorf("unknown inbox pane")
		}
	}
	if msg.Workspace == "" && msg.WorkspaceID > 0 {
		m.mu.RLock()
		if ws := m.workspaceByIDLocked(msg.WorkspaceID); ws != nil {
			msg.Workspace = ws.DisplayTitle()
		}
		m.mu.RUnlock()
	}
	if msg.PaneRef == "" && msg.PaneID > 0 {
		msg.PaneRef = m.PaneRefByID(msg.PaneID)
	}
	saved, err := m.inbox.Post(msg)
	if err != nil {
		return inbox.Message{}, err
	}
	if notice != nil {
		if err := notice(saved.DisplayID()); err != nil {
			return saved, fmt.Errorf("stored %s but scheduling notification failed: %w", saved.DisplayID(), err)
		}
	}
	detail := saved.From
	if saved.To != "" && saved.To != "*" {
		detail += "->" + saved.To
	}
	if saved.Kind != "" {
		detail += ":" + saved.Kind
	}
	m.publishEvent(events.Event{
		Type:      "inbox.message",
		InboxFrom: saved.From, InboxTo: saved.To, InboxKind: saved.Kind, InboxRecipient: saved.RecipientName, InboxRef: saved.RecipientRef, InboxID: saved.DisplayID(),
		WorkspaceID: saved.WorkspaceID,
		PaneID:      saved.PaneID,
		PaneRef:     saved.PaneRef,
		Detail:      detail,
		Text:        saved.Summary(),
	})
	m.emitChange()
	return saved, nil
}

// ListInbox returns inbox messages matching filter in ascending ID order.
func (m *WorkspaceManager) ListInbox(f inbox.Filter) []inbox.Message {
	if m == nil || m.inbox == nil {
		return nil
	}
	return m.inbox.List(f)
}

// ListInboxWithMeta returns matching inbox messages plus total matching count and truncation flag.
func (m *WorkspaceManager) ListInboxWithMeta(f inbox.Filter) ([]inbox.Message, int, bool) {
	if m == nil || m.inbox == nil {
		return nil, 0, false
	}
	return m.inbox.ListWithMeta(f)
}

// AckInbox marks messages as read for reader and notifies attached UI clients.
func (m *WorkspaceManager) AckInbox(reader string, upToID uint64, ids []uint64) int {
	n, _ := m.ackInboxErr(reader, upToID, ids)
	return n
}

func (m *WorkspaceManager) ackInboxErr(reader string, upToID uint64, ids []uint64) (int, error) {
	if m == nil || m.inbox == nil {
		return 0, fmt.Errorf("shared inbox is unavailable")
	}
	var changed []uint64
	n, err := m.inbox.SetRead(inbox.ReadChange{Reader: reader, UpTo: upToID, IDs: ids, Changed: &changed})
	if err != nil {
		return 0, err
	}
	if n > 0 {
		m.publishAckEvents(reader, changed)
		m.emitChange()
	}
	return n, nil
}

// GetInbox retrieves a single inbox message by ID.
func (m *WorkspaceManager) GetInbox(id uint64) (inbox.Message, bool) {
	if m == nil || m.inbox == nil {
		return inbox.Message{}, false
	}
	return m.inbox.Get(id)
}

// ResolveInboxID resolves a generated message code ("msg_...") or numeric ID to its internal ID.
func (m *WorkspaceManager) ResolveInboxID(ref string) (uint64, error) {
	if m == nil || m.inbox == nil {
		return 0, fmt.Errorf("shared inbox is unavailable")
	}
	return m.inbox.ResolveID(ref)
}

// ResolveInboxIDs resolves generated message codes or numeric IDs to internal IDs.
func (m *WorkspaceManager) ResolveInboxIDs(refs []string) ([]uint64, error) {
	if m == nil || m.inbox == nil {
		return nil, fmt.Errorf("shared inbox is unavailable")
	}
	return m.inbox.ResolveIDs(refs)
}

// UnackInbox marks the specified message IDs as unread for reader.
func (m *WorkspaceManager) UnackInbox(reader string, ids []uint64) int {
	if m == nil || m.inbox == nil {
		return 0
	}
	n, err := m.inbox.Unack(reader, ids)
	if err == nil && n > 0 {
		m.emitChange()
	}
	return n
}

// DeleteInbox deletes specific inbox messages by ID and notifies UI clients.
func (m *WorkspaceManager) DeleteInbox(ids []uint64) int {
	n, _ := m.deleteInboxErr(ids)
	return n
}

func (m *WorkspaceManager) deleteInboxErr(ids []uint64) (int, error) {
	if m == nil || m.inbox == nil {
		return 0, fmt.Errorf("shared inbox is unavailable")
	}
	n, err := m.inbox.Delete(ids)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		m.emitChange()
	}
	return n, nil
}

// ClearInbox removes inbox messages (all when workspaceID <= 0, or scoped to workspaceID).
func (m *WorkspaceManager) ClearInbox(workspaceID int) int {
	n, _ := m.clearInboxErr(workspaceID)
	return n
}

func (m *WorkspaceManager) clearInboxErr(workspaceID int) (int, error) {
	if m == nil || m.inbox == nil {
		return 0, fmt.Errorf("shared inbox is unavailable")
	}
	n, err := m.inbox.Clear(workspaceID)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		m.emitChange()
	}
	return n, nil
}

// UnreadInboxCount returns unread messages for reader across all or one workspace.
func (m *WorkspaceManager) UnreadInboxCount(reader string, workspaceID int) int {
	if m == nil || m.inbox == nil {
		return 0
	}
	return m.inbox.UnreadCount(reader, workspaceID)
}

// InboxVersion returns the in-process mutation counter for the shared inbox.
func (m *WorkspaceManager) InboxVersion() uint64 {
	if m == nil || m.inbox == nil {
		return 0
	}
	return m.inbox.Version()
}

// LatestInboxNotice returns the latest message ID and copy for TUI toast triggers.
func (m *WorkspaceManager) LatestInboxNotice() (uint64, *inbox.Message) {
	if m == nil || m.inbox == nil {
		return 0, nil
	}
	return m.inbox.LatestNotice()
}

// handleAgentInboxTool executes a built-in native agent's Inbox tool request
// through WorkspaceManager so sent messages publish mux events and update TUI.
func (m *WorkspaceManager) handleAgentInboxTool(_ context.Context, wsID, paneID int, agentName string, req tools.InboxRequest) (string, error) {
	if m == nil || m.inbox == nil {
		return "", fmt.Errorf("shared inbox is unavailable")
	}
	if req.Action == "send" {
		if err := inbox.ValidateContent(req.Title, req.Message); err != nil {
			return "", err
		}
		body := strings.TrimSpace(req.Message)
		title := strings.TrimSpace(req.Title)
		if body == "" && title == "" {
			return "", fmt.Errorf("Inbox send requires message or title")
		}
		if title == "" {
			title = body
			if nl := strings.IndexByte(title, '\n'); nl >= 0 {
				title = title[:nl]
			}
		}
		from := inbox.NormalizeRecipient(agentName)
		if from == "" {
			from = "dodo"
		}
		kind, kerr := inbox.ValidateKind(req.Kind)
		if kerr != nil {
			return "", kerr
		}
		saved, err := m.postInboxErr(inbox.Message{
			WorkspaceID:    wsID,
			PaneID:         paneID,
			ReplyTo:        req.ReplyTo,
			ReplyToCode:    strings.TrimSpace(req.ReplyToRef),
			Supersedes:     req.Supersedes,
			SupersedesCode: strings.TrimSpace(req.SupersedesRef),
			From:           from,
			To:             req.To,
			Kind:           kind,
			Title:          title,
			Body:           body,
		})
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Posted inbox %s (%s -> %s): %s", saved.DisplayID(), saved.From, saved.To, saved.Summary()), nil
	}
	wsTitle := ""
	var aliases []string
	m.mu.RLock()
	if ws := m.workspaceByIDLocked(wsID); ws != nil {
		wsTitle = ws.DisplayTitle()
		if paneID > 0 {
			if p := ws.Panes[paneID]; p != nil {
				if ref := p.ScopeRef(ws.ID); ref != "" {
					aliases = append(aliases, ref)
				}
				if p.UID != "" {
					aliases = append(aliases, p.UID)
				}
			}
		}
	}
	m.mu.RUnlock()
	out, err := tools.ExecuteInboxRequestWithAliases(m.inbox, agentName, aliases, wsID, wsTitle, paneID, req)
	if err == nil && (req.Action == "ack" || req.Action == "unack" || req.Action == "delete") {
		m.emitChange()
	}
	return out, err
}

// FocusPaneByID switches to the workspace & tab containing paneID and focuses it.
func (m *WorkspaceManager) FocusPaneByID(paneID int) (*Workspace, *Pane) {
	if paneID <= 0 {
		return nil, nil
	}
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			m.focusPaneLocked(ws, p)
			if p.tab != nil {
				p.tab.ZoomedPaneID = 0
			}
			m.mu.Unlock()
			m.emitChange()
			return ws, p
		}
	}
	m.mu.Unlock()
	return nil, nil
}
