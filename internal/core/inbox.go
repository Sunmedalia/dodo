package core

import (
	"context"
	"strings"

	"dodo/internal/agent/tools"
	"dodo/internal/core/events"
	"dodo/internal/daemon"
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

// paneAnswersTo reports whether pane p receives turn-start injection for
// direct mail addressed to name: its instance name (pi-1), or the harness it
// runs (pi), matching the aliases used by hook injection.
func paneAnswersTo(p *Pane, name string) bool {
	if inboxPaneName(p) == name {
		return true
	}
	if ext := p.ExternalAgentStatus(); ext != nil && inbox.NormalizeRecipient(ext.Agent) == name {
		return true
	}
	if det := p.DetectedAgentStatus(); det != nil && inbox.NormalizeRecipient(det.Agent) == name {
		return true
	}
	return false
}

// managerInboxLocator adapts WorkspaceManager state to the narrow InboxPaneLocator port.
type managerInboxLocator struct{ m *WorkspaceManager }

func (l managerInboxLocator) paneInfoLocked(ws *Workspace, p *Pane) InboxPaneInfo {
	info := InboxPaneInfo{
		WorkspaceID:   ws.ID,
		WorkspaceName: ws.DisplayTitle(),
	}
	if p != nil {
		info.PaneID = p.ID
		info.PaneUID = p.UID
		info.PaneRef = p.ScopeRef(ws.ID)
		info.PaneKind = p.Kind
		info.RecipientName = inboxPaneRecipientName(p)
		info.PaneName = inboxPaneName(p)
		if ext := p.ExternalAgentStatus(); ext != nil {
			info.ExternalAgent = strings.TrimSpace(ext.Agent)
		}
	}
	return info
}

func (l managerInboxLocator) ResolvePane(target string) (InboxPaneInfo, error) {
	l.m.mu.RLock()
	ws, p, err := l.m.resolveTargetLocked(target)
	if err != nil || ws == nil {
		l.m.mu.RUnlock()
		return InboxPaneInfo{}, err
	}
	info := l.paneInfoLocked(ws, p)
	l.m.mu.RUnlock()
	if info.ExternalAgent != "" && info.PaneID > 0 {
		info.ExternalStale = l.m.paneExternalAgentStale(info.PaneID, info.ExternalAgent)
	}
	return info, nil
}

func (l managerInboxLocator) WorkspaceTitle(wsID int) string {
	l.m.mu.RLock()
	defer l.m.mu.RUnlock()
	if ws := l.m.workspaceByIDLocked(wsID); ws != nil {
		return ws.DisplayTitle()
	}
	return ""
}

func (l managerInboxLocator) PaneRefByID(paneID int) string {
	return l.m.PaneRefByID(paneID)
}

func (l managerInboxLocator) PaneAliases(wsID, paneID int) (string, []string) {
	l.m.mu.RLock()
	defer l.m.mu.RUnlock()
	ws := l.m.workspaceByIDLocked(wsID)
	if ws == nil {
		return "", nil
	}
	var aliases []string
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
	return ws.DisplayTitle(), aliases
}

func (l managerInboxLocator) ActiveTarget() (int, string, int) {
	l.m.mu.RLock()
	defer l.m.mu.RUnlock()
	ws := l.m.activeWorkspaceLocked()
	if ws == nil {
		return 0, "", 0
	}
	paneID := 0
	if p := ws.ActivePane(); p != nil {
		paneID = p.ID
	}
	return ws.ID, ws.DisplayTitle(), paneID
}

func (l managerInboxLocator) LivePaneAddrs() map[string]bool {
	l.m.mu.RLock()
	defer l.m.mu.RUnlock()
	live := map[string]bool{}
	for _, ws := range l.m.workspaces {
		for _, p := range ws.Panes {
			if p == nil {
				continue
			}
			if uid := inbox.NormalizeRecipient(p.UID); uid != "" {
				live[uid] = true
			}
			if ref := inbox.NormalizeRecipient(p.ScopeRef(ws.ID)); ref != "" {
				live[ref] = true
			}
		}
	}
	return live
}

func (l managerInboxLocator) MatchingAgentPanes(name string) []InboxPaneInfo {
	l.m.mu.RLock()
	var cands []InboxPaneInfo
	for _, ws := range l.m.workspaces {
		for _, p := range ws.Panes {
			if p == nil || !paneAnswersTo(p, name) {
				continue
			}
			cands = append(cands, l.paneInfoLocked(ws, p))
		}
	}
	l.m.mu.RUnlock()
	for i := range cands {
		if cands[i].ExternalAgent != "" && cands[i].PaneID > 0 {
			cands[i].ExternalStale = l.m.paneExternalAgentStale(cands[i].PaneID, cands[i].ExternalAgent)
		}
	}
	return cands
}

// managerInboxOrch adapts WorkspaceManager's lazy orchestration engine to InboxOrchestrationResolver.
type managerInboxOrch struct{ m *WorkspaceManager }

func (o managerInboxOrch) ResolveRecipient(ctx context.Context, addr string) (string, string, error) {
	e, err := o.m.engine()
	if err != nil {
		return "", "", err
	}
	return e.ResolveRecipient(ctx, addr)
}

func (o managerInboxOrch) NotifyMessage(runID, target, msgID, kind string) error {
	e, err := o.m.engine()
	if err != nil {
		return err
	}
	return e.NotifyMessage(runID, target, msgID, kind)
}

// managerInboxPublisher routes InboxService events through WorkspaceManager.publishEvent
// so standard workspace/tab/pane ref enrichment and bus delivery stay uniform.
type managerInboxPublisher struct{ m *WorkspaceManager }

func (p managerInboxPublisher) Publish(ev events.Event) { p.m.publishEvent(ev) }
func (p managerInboxPublisher) CurrentSeq() uint64      { return p.m.events.CurrentSeq() }

// Inbox returns the single InboxService owned by this WorkspaceManager.
func (m *WorkspaceManager) Inbox() *InboxService {
	if m == nil {
		return nil
	}
	return m.inboxSvc
}

// InboxPath returns the backing JSONL file path of the shared inbox (or "" in-memory).
func (m *WorkspaceManager) InboxPath() string { return m.Inbox().Path() }

// PostInbox appends a message via the unified InboxService delivery pipeline.
func (m *WorkspaceManager) PostInbox(msg inbox.Message) inbox.Message { return m.Inbox().Post(msg) }

func (m *WorkspaceManager) postInboxErr(msg inbox.Message) (inbox.Message, error) {
	return m.Inbox().PostErr(msg)
}

// ListInbox returns inbox messages matching filter in ascending ID order.
func (m *WorkspaceManager) ListInbox(f inbox.Filter) []inbox.Message { return m.Inbox().List(f) }

// ListInboxWithMeta returns matching inbox messages plus total matching count and truncation flag.
func (m *WorkspaceManager) ListInboxWithMeta(f inbox.Filter) ([]inbox.Message, int, bool) {
	return m.Inbox().ListWithMeta(f)
}

// AckInbox marks messages as read for reader and notifies attached UI clients.
func (m *WorkspaceManager) AckInbox(reader string, upToID uint64, ids []uint64) int {
	return m.Inbox().Ack(reader, upToID, ids)
}

func (m *WorkspaceManager) ackInboxErr(reader string, upToID uint64, ids []uint64) (int, error) {
	return m.Inbox().AckErr(reader, upToID, ids)
}

// GetInbox retrieves a single inbox message by ID.
func (m *WorkspaceManager) GetInbox(id uint64) (inbox.Message, bool) { return m.Inbox().Get(id) }

// ResolveInboxID resolves a generated message code ("msg_...") or numeric ID.
func (m *WorkspaceManager) ResolveInboxID(ref string) (uint64, error) {
	return m.Inbox().ResolveID(ref)
}

// ResolveInboxIDs resolves generated message codes or numeric IDs.
func (m *WorkspaceManager) ResolveInboxIDs(refs []string) ([]uint64, error) {
	return m.Inbox().ResolveIDs(refs)
}

// UnackInbox marks the specified message IDs as unread for reader.
func (m *WorkspaceManager) UnackInbox(reader string, ids []uint64) int {
	return m.Inbox().Unack(reader, ids)
}

// DeleteInbox deletes specific inbox messages by ID and notifies UI clients.
func (m *WorkspaceManager) DeleteInbox(ids []uint64) int { return m.Inbox().Delete(ids) }

func (m *WorkspaceManager) deleteInboxErr(ids []uint64) (int, error) {
	return m.Inbox().DeleteErr(ids)
}

// ClearInbox removes inbox messages (all when workspaceID <= 0, or scoped to workspaceID).
func (m *WorkspaceManager) ClearInbox(workspaceID int) int { return m.Inbox().Clear(workspaceID) }

func (m *WorkspaceManager) clearInboxErr(workspaceID int) (int, error) {
	return m.Inbox().ClearErr(workspaceID)
}

// UnreadInboxCount returns unread messages for reader across all or one workspace.
func (m *WorkspaceManager) UnreadInboxCount(reader string, workspaceID int) int {
	return m.Inbox().UnreadCount(reader, workspaceID)
}

// InboxVersion returns the in-process mutation counter for the shared inbox.
func (m *WorkspaceManager) InboxVersion() uint64 { return m.Inbox().Version() }

// LatestInboxNotice returns the latest message ID and copy for TUI toast triggers.
func (m *WorkspaceManager) LatestInboxNotice() (uint64, *inbox.Message) {
	return m.Inbox().LatestNotice()
}

func (m *WorkspaceManager) handleAgentInboxTool(ctx context.Context, wsID, paneID int, agentName string, req tools.InboxRequest) (string, error) {
	return m.Inbox().HandleAgentTool(ctx, wsID, paneID, agentName, req)
}

func (m *WorkspaceManager) muxInbox(req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, error) {
	return m.Inbox().HandleRPC(req)
}

func (m *WorkspaceManager) noteInboxPanes(addrs ...string) { m.Inbox().NoteOwnedPanes(addrs...) }

func (m *WorkspaceManager) sweepDeadPaneInbox() int { return m.Inbox().SweepDeadPanes() }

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
