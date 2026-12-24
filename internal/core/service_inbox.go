package core

import (
	"fmt"
	"strings"
	"sync"
	"time"

	"dodo/internal/core/events"
	"dodo/internal/daemon"
	"dodo/internal/inbox"
)

// InboxPaneLocator is the narrow outbound port used by InboxService to resolve
// pane addresses without holding WorkspaceManager internals directly.
type InboxPaneLocator interface {
	ResolvePaneForInbox(target string) (wsID int, wsTitle, paneUID, paneRef, recipientName string, err error)
	WorkspaceTitle(wsID int) string
	LivePaneAddrs() map[string]bool
}

// InboxService encapsulates shared inbox persistence, scoping, notifications,
// and RPC handling behind narrow DIP ports.
type InboxService struct {
	store     *inbox.Store
	locator   InboxPaneLocator
	publisher events.Publisher
	onChange  func()

	panesMu    sync.Mutex
	ownedPanes map[string]bool
	mgr        *WorkspaceManager // optional back-reference for manager-backed RPC calls
}

// NewInboxService constructs a standalone InboxService suitable for pure TDD.
func NewInboxService(store *inbox.Store, locator InboxPaneLocator, pub events.Publisher, onChange func()) *InboxService {
	return &InboxService{
		store:      store,
		locator:    locator,
		publisher:  pub,
		onChange:   onChange,
		ownedPanes: make(map[string]bool),
	}
}

// Inbox returns the InboxService bound to this WorkspaceManager.
func (m *WorkspaceManager) Inbox() *InboxService {
	return &InboxService{
		store:     m.inbox,
		locator:   managerInboxLocator{m: m},
		publisher: m.events,
		onChange:  m.emitChange,
		mgr:       m,
	}
}

type managerInboxLocator struct{ m *WorkspaceManager }

func (l managerInboxLocator) ResolvePaneForInbox(target string) (int, string, string, string, string, error) {
	l.m.mu.RLock()
	defer l.m.mu.RUnlock()
	ws, p, err := l.m.resolveTargetLocked(inbox.NormalizeRecipient(target))
	if err != nil || p == nil {
		return 0, "", "", "", "", err
	}
	return ws.ID, ws.DisplayTitle(), p.UID, p.ScopeRef(ws.ID), inboxPaneRecipientName(p), nil
}

func (l managerInboxLocator) WorkspaceTitle(wsID int) string {
	l.m.mu.RLock()
	defer l.m.mu.RUnlock()
	if ws := l.m.workspaceByIDLocked(wsID); ws != nil {
		return ws.DisplayTitle()
	}
	return ""
}

func (l managerInboxLocator) LivePaneAddrs() map[string]bool {
	l.m.mu.RLock()
	defer l.m.mu.RUnlock()
	return l.m.livePaneAddrsLocked()
}

// Path returns the backing JSONL path (or "" for an in-memory store).
func (s *InboxService) Path() string {
	if s == nil || s.store == nil {
		return ""
	}
	return s.store.Path()
}

// Post appends a message to the inbox store, resolving pane addresses via locator
// and publishing an `inbox.message` domain event.
func (s *InboxService) Post(msg inbox.Message) inbox.Message {
	if s == nil {
		return msg
	}
	if s.mgr != nil {
		return s.mgr.PostInbox(msg)
	}
	saved, _ := s.postStandalone(msg)
	return saved
}

func (s *InboxService) postStandalone(msg inbox.Message) (inbox.Message, error) {
	if s == nil || s.store == nil {
		return msg, fmt.Errorf("shared inbox is unavailable")
	}
	if inbox.IsPaneAddress(msg.To) && s.locator != nil {
		wsID, wsTitle, uid, ref, recip, err := s.locator.ResolvePaneForInbox(msg.To)
		if err != nil {
			return msg, err
		}
		if uid == "" && ref == "" {
			return msg, fmt.Errorf("unknown inbox pane")
		}
		msg.WorkspaceID = wsID
		msg.Workspace = wsTitle
		msg.RecipientRef = ref
		msg.RecipientName = recip
		if uid != "" {
			msg.To = uid
		} else {
			msg.To = ref
		}
		s.noteOwned(msg.To, ref)
	}
	if msg.Workspace == "" && msg.WorkspaceID > 0 && s.locator != nil {
		msg.Workspace = s.locator.WorkspaceTitle(msg.WorkspaceID)
	}
	saved, err := s.store.Post(msg)
	if err != nil {
		return saved, err
	}
	if s.publisher != nil {
		s.publisher.Publish(events.Event{
			Type:           "inbox.message",
			TimestampMs:    time.Now().UnixMilli(),
			WorkspaceID:    saved.WorkspaceID,
			InboxFrom:      saved.From,
			InboxTo:        saved.To,
			InboxKind:      saved.Kind,
			InboxRecipient: saved.RecipientName,
			InboxRef:       saved.RecipientRef,
			InboxID:        saved.DisplayID(),
			Detail:         saved.Title,
			Text:           saved.Body,
		})
	}
	if s.onChange != nil {
		s.onChange()
	}
	return saved, nil
}

func (s *InboxService) noteOwned(addrs ...string) {
	s.panesMu.Lock()
	for _, a := range addrs {
		if a = strings.TrimSpace(a); a != "" {
			s.ownedPanes[a] = true
		}
	}
	s.panesMu.Unlock()
}

// List queries inbox messages matching filter.
func (s *InboxService) List(filter inbox.Filter) []inbox.Message {
	if s == nil {
		return nil
	}
	if s.mgr != nil {
		return s.mgr.ListInbox(filter)
	}
	if s.store == nil {
		return nil
	}
	return s.store.List(filter)
}

// Get retrieves a single inbox message by numeric ID.
func (s *InboxService) Get(id uint64) (inbox.Message, bool) {
	if s == nil {
		return inbox.Message{}, false
	}
	if s.mgr != nil {
		return s.mgr.GetInbox(id)
	}
	if s.store == nil {
		return inbox.Message{}, false
	}
	return s.store.Get(id)
}

// Ack marks inbox messages as read for reader and returns the updated count.
func (s *InboxService) Ack(reader string, upToID uint64, ids []uint64) int {
	if s == nil {
		return 0
	}
	if s.mgr != nil {
		return s.mgr.AckInbox(reader, upToID, ids)
	}
	if s.store == nil {
		return 0
	}
	n, _ := s.store.SetRead(inbox.ReadChange{Reader: reader, UpTo: upToID, IDs: ids})
	return n
}

// Unack marks inbox messages as unread for reader and returns the updated count.
func (s *InboxService) Unack(reader string, ids []uint64) int {
	if s == nil {
		return 0
	}
	if s.mgr != nil {
		return s.mgr.UnackInbox(reader, ids)
	}
	if s.store == nil {
		return 0
	}
	n, _ := s.store.Unack(reader, ids)
	return n
}

// Delete removes inbox messages by ID and returns the deleted count.
func (s *InboxService) Delete(ids []uint64) int {
	if s == nil {
		return 0
	}
	if s.mgr != nil {
		return s.mgr.DeleteInbox(ids)
	}
	if s.store == nil {
		return 0
	}
	n, _ := s.store.Delete(ids)
	return n
}

// Clear removes all inbox messages in workspaceID (0 for all) and returns the count.
func (s *InboxService) Clear(workspaceID int) int {
	if s == nil {
		return 0
	}
	if s.mgr != nil {
		return s.mgr.ClearInbox(workspaceID)
	}
	if s.store == nil {
		return 0
	}
	n, _ := s.store.Clear(workspaceID)
	return n
}

// LatestNotice returns the latest inbox notice ID and message pointer.
func (s *InboxService) LatestNotice() (uint64, *inbox.Message) {
	if s == nil {
		return 0, nil
	}
	if s.mgr != nil {
		return s.mgr.LatestInboxNotice()
	}
	if s.store == nil {
		return 0, nil
	}
	return s.store.LatestNotice()
}

// UnreadCount returns the number of unread inbox messages for reader/workspaceID.
func (s *InboxService) UnreadCount(reader string, workspaceID int) int {
	if s == nil {
		return 0
	}
	if s.mgr != nil {
		return s.mgr.UnreadInboxCount(reader, workspaceID)
	}
	if s.store == nil {
		return 0
	}
	return s.store.UnreadCount(reader, workspaceID)
}

// Version returns the store's monotonic mutation counter.
func (s *InboxService) Version() uint64 {
	if s == nil {
		return 0
	}
	if s.mgr != nil {
		return s.mgr.InboxVersion()
	}
	if s.store == nil {
		return 0
	}
	return s.store.Version()
}

// Inbox implements muxrpc.InboxControlService.
func (s *InboxService) Inbox(req daemon.MuxInboxRequest) (daemon.MuxInboxResponse, error) {
	if s == nil || s.mgr == nil {
		return daemon.MuxInboxResponse{}, invalidControl("inbox service unavailable")
	}
	return s.mgr.muxInbox(req)
}
