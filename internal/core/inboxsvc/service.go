package inboxsvc

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"dodo/internal/agentport"
	"dodo/internal/appport"
	"dodo/internal/core/events"
	"dodo/internal/core/layout"
	"dodo/internal/inbox"
)

// InboxStore is the narrow persistence port required by InboxService.
// *inbox.Store satisfies this interface directly.
type InboxStore interface {
	Path() string
	Post(msg inbox.Message) (inbox.Message, error)
	List(f inbox.Filter) []inbox.Message
	ListWithMeta(f inbox.Filter) ([]inbox.Message, int, bool)
	Get(id uint64) (inbox.Message, bool)
	ResolveID(ref string) (uint64, error)
	ResolveIDs(refs []string) ([]uint64, error)
	SetRead(change inbox.ReadChange) (int, error)
	Unack(reader string, ids []uint64) (int, error)
	Delete(ids []uint64) (int, error)
	DeleteAvailable(refs []string) (int, []string, error)
	Clear(workspaceID int) (int, error)
	UnreadCount(reader string, workspaceID int) int
	Version() uint64
	LatestNotice() (uint64, *inbox.Message)
	ExpireRecipient(aliases []string, reason string) (int, error)
}

var _ InboxStore = (*inbox.Store)(nil)

// InboxPaneInfo carries immutable pane/workspace identity metadata resolved by
// InboxPaneLocator without exposing *WorkspaceManager or *Pane pointers.
type InboxPaneInfo struct {
	WorkspaceID   int
	WorkspaceName string
	PaneID        int
	PaneUID       string
	PaneRef       string
	PaneKind      layout.PaneKind
	RecipientName string // stable per-pane identity ("dodo" or CustomTitle; "" for unnamed terminal)
	PaneName      string // RecipientName fallback to detected/external agent name
	ExternalAgent string
	ExternalStale bool
}

// InboxPaneLocator is the narrow outbound port used by InboxService to resolve
// workspace/pane identities and liveness without coupling to WorkspaceManager.
type InboxPaneLocator interface {
	ResolvePane(target string) (InboxPaneInfo, error)
	WorkspaceTitle(wsID int) string
	PaneRefByID(paneID int) string
	PaneAliases(wsID, paneID int) (wsTitle string, aliases []string)
	ActiveTarget() (wsID int, wsTitle string, paneID int)
	LivePaneAddrs() map[string]bool
	MatchingAgentPanes(name string) []InboxPaneInfo
}

// InboxOrchestrationResolver resolves task/dispatch/worker/run inbox recipients
// and delivers post-persist orchestration notifications.
type InboxOrchestrationResolver interface {
	ResolveRecipient(ctx context.Context, addr string) (runID, target string, err error)
	NotifyMessage(runID, target, msgID, kind string) error
}

// InboxMessageLookup identifies one inbox message across numeric ID, display code,
// or single-element list parameters accepted by CLI/RPC callers.
type InboxMessageLookup struct {
	MessageID   uint64
	MessageRef  string
	IDs         []uint64
	MessageRefs []string
}

// InboxListOutcome returns raw inbox domain messages plus pagination/unread counts.
type InboxListOutcome struct {
	Messages  []inbox.Message
	Total     int
	Truncated bool
	Unread    int
}

// InboxSendOutcome returns the persisted inbox message, optional delivery state,
// and any auto-delivery advisory warning.
type InboxSendOutcome struct {
	Message  inbox.Message
	Delivery *appport.InboxDeliveryRecord
	Warning  string
}

// InboxAckInput carries transport-free ack/unack parameters including legacy
// singular messageId/messageRef selectors.
type InboxAckInput struct {
	appport.InboxAckRequest
	MessageID  uint64
	MessageRef string
}

// InboxDeleteInput carries transport-free delete parameters including legacy
// singular messageId/messageRef selectors.
type InboxDeleteInput struct {
	appport.InboxDeleteRequest
	MessageID  uint64
	MessageRef string
}

// InboxServiceOptions configures a unified single-path InboxService.
type InboxServiceOptions struct {
	Store         InboxStore
	Locator       InboxPaneLocator
	Orchestration InboxOrchestrationResolver
	Publisher     events.Publisher
	OnChange      func()
}

// InboxService is the single source of truth for shared inbox delivery,
// acknowledgment, event emission, RPC handling, and native Inbox tool execution.
type InboxService struct {
	store     InboxStore
	locator   InboxPaneLocator
	orch      InboxOrchestrationResolver
	publisher events.Publisher
	onChange  func()

	panesMu    sync.Mutex
	ownedPanes map[string]bool

	deliveryMu sync.RWMutex
	persistMu  sync.Mutex
	deliveries map[uint64]InboxDeliveryRecord
	notifying  map[uint64]bool
}

// NewInboxService constructs an InboxService backed by injected ports.
func NewInboxService(opts InboxServiceOptions) *InboxService {
	svc := &InboxService{
		store:      opts.Store,
		locator:    opts.Locator,
		orch:       opts.Orchestration,
		publisher:  opts.Publisher,
		onChange:   opts.OnChange,
		ownedPanes: make(map[string]bool),
		deliveries: make(map[uint64]InboxDeliveryRecord),
		notifying:  make(map[uint64]bool),
	}
	svc.loadDeliverySidecar()
	return svc
}

func workspaceRef(wsID int) string {
	if wsID <= 0 {
		return ""
	}
	return fmt.Sprintf("w%d", wsID)
}

func (s *InboxService) emitChange() {
	if s != nil && s.onChange != nil {
		s.onChange()
	}
}

func (s *InboxService) publishEvent(ev events.Event) {
	if s == nil || s.publisher == nil {
		return
	}
	if ev.WorkspaceRef == "" && ev.WorkspaceID > 0 {
		ev.WorkspaceRef = workspaceRef(ev.WorkspaceID)
	}
	s.publisher.Publish(ev)
}

// SetOrchestrationForTest replaces the orchestration resolver for cross-package tests.
func (s *InboxService) SetOrchestrationForTest(orch InboxOrchestrationResolver) {
	if s == nil {
		return
	}
	s.orch = orch
}

// RecordDeliveryForTest seeds a delivery lifecycle record for cross-package tests.
func (s *InboxService) RecordDeliveryForTest(rec InboxDeliveryRecord) {
	s.recordDelivery(rec)
}

// Path returns the backing JSONL path (or "" for an in-memory store).
func (s *InboxService) Path() string {
	if s == nil || s.store == nil {
		return ""
	}
	return s.store.Path()
}

// Post appends msg through the unified delivery path, ignoring errors.
func (s *InboxService) Post(msg inbox.Message) inbox.Message {
	saved, _ := s.PostErr(msg)
	return saved
}

// PostErr executes the single unified inbox delivery pipeline:
// 1. Resolve orchestration (task:/dispatch:/worker:/run:) and pane recipients.
// 2. Persist to InboxStore (on failure, emit zero events and zero UI change).
// 3. Notify orchestration scheduler if applicable.
// 4. Publish exactly one inbox.message event and notify UI observers.
func (s *InboxService) PostErr(msg inbox.Message) (inbox.Message, error) {
	if s == nil || s.store == nil {
		return msg, fmt.Errorf("shared inbox is unavailable")
	}
	var schedRunID, schedTarget string
	if inbox.IsOrchestrationAddress(msg.To) {
		if s.orch == nil {
			return msg, fmt.Errorf("orchestration recipient resolver is unavailable")
		}
		runID, target, err := s.orch.ResolveRecipient(context.Background(), msg.To)
		if err != nil {
			return msg, err
		}
		if s.locator != nil {
			info, err := s.locator.ResolvePane(target)
			if err != nil {
				return msg, err
			}
			msg.WorkspaceID = info.WorkspaceID
			msg.Workspace = info.WorkspaceName
		}
		msg.To = target
		switch msg.Kind {
		case "question", "reply", "blocked", "dispatch", "handoff", "worker_done", "worker_failed":
			schedRunID, schedTarget = runID, target
		}
	}
	if inbox.IsPaneAddress(msg.To) {
		if s.locator == nil {
			return msg, fmt.Errorf("unknown inbox pane")
		}
		info, err := s.locator.ResolvePane(inbox.NormalizeRecipient(msg.To))
		if err != nil {
			return msg, err
		}
		if info.PaneID == 0 && info.PaneUID == "" && info.PaneRef == "" {
			return msg, fmt.Errorf("unknown inbox pane")
		}
		msg.WorkspaceID = info.WorkspaceID
		msg.Workspace = info.WorkspaceName
		msg.RecipientRef = info.PaneRef
		msg.RecipientName = info.RecipientName
		msg.To = info.PaneUID
		if msg.To == "" {
			msg.To = info.PaneRef
		}
		s.NoteOwnedPanes(msg.To, msg.RecipientRef)
	}
	if msg.Workspace == "" && msg.WorkspaceID > 0 && s.locator != nil {
		msg.Workspace = s.locator.WorkspaceTitle(msg.WorkspaceID)
	}
	if msg.PaneRef == "" && msg.PaneID > 0 && s.locator != nil {
		msg.PaneRef = s.locator.PaneRefByID(msg.PaneID)
	}
	saved, err := s.store.Post(msg)
	if err != nil {
		return inbox.Message{}, err
	}
	// Persistence commits delivery. A scheduler failure must not hide it
	// from subscribers or cause the caller to retry an already stored post.
	var noticeErr error
	rec := InboxDeliveryRecord{
		MessageID: saved.ID,
		DisplayID: saved.DisplayID(),
		State:     DeliveryStored,
		RunID:     schedRunID,
		Target:    schedTarget,
		Kind:      saved.Kind,
		UpdatedAt: time.Now().UTC(),
	}
	// A worker can acknowledge, finish, or delete the message as soon as the
	// scheduler is notified. Publish the routing metadata before that handoff.
	s.recordDelivery(rec)
	if schedRunID != "" {
		if _, err := s.notifyDelivery(rec); err != nil {
			noticeErr = fmt.Errorf("stored %s but scheduling notification failed: %w", saved.DisplayID(), err)
		}
	}
	detail := saved.From
	if saved.To != "" && saved.To != "*" {
		detail += "->" + saved.To
	}
	if saved.Kind != "" {
		detail += ":" + saved.Kind
	}
	s.publishEvent(events.Event{
		Type:           "inbox.message",
		InboxFrom:      saved.From,
		InboxTo:        saved.To,
		InboxKind:      saved.Kind,
		InboxRecipient: saved.RecipientName,
		InboxRef:       saved.RecipientRef,
		InboxID:        saved.DisplayID(),
		WorkspaceID:    saved.WorkspaceID,
		PaneID:         saved.PaneID,
		PaneRef:        saved.PaneRef,
		Detail:         detail,
		Text:           saved.Summary(),
	})
	s.emitChange()
	return saved, noticeErr
}

// List returns inbox messages matching filter in ascending ID order.
func (s *InboxService) List(filter inbox.Filter) []inbox.Message {
	if s == nil || s.store == nil {
		return nil
	}
	return s.store.List(filter)
}

// ListWithMeta returns matching inbox messages, total match count, and truncation flag.
func (s *InboxService) ListWithMeta(filter inbox.Filter) ([]inbox.Message, int, bool) {
	if s == nil || s.store == nil {
		return nil, 0, false
	}
	return s.store.ListWithMeta(filter)
}

// Get retrieves a single inbox message by numeric ID.
func (s *InboxService) Get(id uint64) (inbox.Message, bool) {
	if s == nil || s.store == nil {
		return inbox.Message{}, false
	}
	return s.store.Get(id)
}

// ResolveID resolves a message code or numeric ID string to its numeric ID.
func (s *InboxService) ResolveID(ref string) (uint64, error) {
	if s == nil || s.store == nil {
		return 0, fmt.Errorf("shared inbox is unavailable")
	}
	return s.store.ResolveID(ref)
}

// ResolveIDs resolves multiple message codes or numeric IDs.
func (s *InboxService) ResolveIDs(refs []string) ([]uint64, error) {
	if s == nil || s.store == nil {
		return nil, fmt.Errorf("shared inbox is unavailable")
	}
	return s.store.ResolveIDs(refs)
}

// SetReadWithEvents updates read/unread state and emits inbox.acked events only
// for messages whose read state actually changed when emitAck is true.
func (s *InboxService) SetReadWithEvents(change inbox.ReadChange, emitAck bool) (int, error) {
	if s == nil || s.store == nil {
		return 0, fmt.Errorf("shared inbox is unavailable")
	}
	n, err := s.commitRead(change, emitAck)
	if n > 0 {
		s.emitChange()
	}
	return n, err
}

// commitRead publishes receipts for just this durable write. A split RPC
// can coalesce UI updates even if a later write fails.
func (s *InboxService) commitRead(change inbox.ReadChange, emitAck bool) (int, error) {
	var changed []uint64
	out := change.Changed
	change.Changed = &changed
	n, err := s.store.SetRead(change)
	if err != nil {
		return 0, err
	}
	if out != nil {
		*out = append(*out, changed...)
	}
	if n > 0 && emitAck && !change.Unread {
		s.recordDeliveryAcked(change.Reader, change.Aliases, changed)
		s.publishAckEvents(change.Reader, changed)
	} else if n > 0 && change.Unread {
		s.publishEvent(events.Event{
			Type:        "inbox.unacked",
			WorkspaceID: change.WorkspaceID,
			Detail:      change.Reader,
		})
	}
	return n, nil
}

// Ack marks messages read for reader and returns the changed count.
func (s *InboxService) Ack(reader string, upToID uint64, ids []uint64) int {
	n, _ := s.AckErr(reader, upToID, ids)
	return n
}

// AckErr marks messages read for reader, emitting inbox.acked only for changed IDs.
func (s *InboxService) AckErr(reader string, upToID uint64, ids []uint64) (int, error) {
	return s.SetReadWithEvents(inbox.ReadChange{Reader: reader, UpTo: upToID, IDs: ids}, true)
}

// Unack marks specific message IDs unread for reader.
func (s *InboxService) Unack(reader string, ids []uint64) int {
	if s == nil || s.store == nil {
		return 0
	}
	n, err := s.store.Unack(reader, ids)
	if err == nil && n > 0 {
		s.publishEvent(events.Event{
			Type:   "inbox.unacked",
			Detail: reader,
		})
		s.emitChange()
	}
	return n
}

// Delete removes messages by numeric ID.
func (s *InboxService) Delete(ids []uint64) int {
	n, _ := s.DeleteErr(ids)
	return n
}

// DeleteErr removes messages by numeric ID and notifies UI on changes.
func (s *InboxService) DeleteErr(ids []uint64) (int, error) {
	if s == nil || s.store == nil {
		return 0, fmt.Errorf("shared inbox is unavailable")
	}
	n, err := s.store.Delete(ids)
	if err != nil {
		return 0, err
	}
	if len(ids) > 0 {
		s.pruneDeliveries(ids)
	}
	if n > 0 {
		s.publishEvent(events.Event{
			Type:   "inbox.deleted",
			Detail: fmt.Sprintf("%d", n),
		})
		s.emitChange()
	}
	return n, nil
}

// Clear removes messages for workspaceID (<=0 clears all workspaces).
func (s *InboxService) Clear(workspaceID int) int {
	n, _ := s.ClearErr(workspaceID)
	return n
}

// ClearErr removes messages for workspaceID and notifies UI on changes.
func (s *InboxService) ClearErr(workspaceID int) (int, error) {
	if s == nil || s.store == nil {
		return 0, fmt.Errorf("shared inbox is unavailable")
	}
	n, err := s.store.Clear(workspaceID)
	if err != nil {
		return 0, err
	}
	if n > 0 {
		s.pruneMissingDeliveries(workspaceID <= 0)
		s.publishEvent(events.Event{
			Type:        "inbox.cleared",
			WorkspaceID: workspaceID,
			Detail:      fmt.Sprintf("%d", n),
		})
		s.emitChange()
	}
	return n, nil
}

// Count returns the total number of stored messages (including superseded).
func (s *InboxService) Count() int {
	if s == nil || s.store == nil {
		return 0
	}
	if counter, ok := s.store.(interface{ Count() int }); ok {
		return counter.Count()
	}
	return len(s.store.List(inbox.Filter{IncludeSuperseded: true}))
}

// UnreadCount returns unread messages for reader across all or one workspace.
func (s *InboxService) UnreadCount(reader string, workspaceID int) int {
	if s == nil || s.store == nil {
		return 0
	}
	return s.store.UnreadCount(reader, workspaceID)
}

// Version returns the monotonic mutation counter of the store.
func (s *InboxService) Version() uint64 {
	if s == nil || s.store == nil {
		return 0
	}
	return s.store.Version()
}

// LatestNotice returns the latest inbox notice ID and message copy.
func (s *InboxService) LatestNotice() (uint64, *inbox.Message) {
	if s == nil || s.store == nil {
		return 0, nil
	}
	return s.store.LatestNotice()
}

// NoteOwnedPanes records pane addresses owned by this process so closing them
// later expires only this process's pane-addressed mail.
func (s *InboxService) NoteOwnedPanes(addrs ...string) {
	if s == nil {
		return
	}
	s.panesMu.Lock()
	defer s.panesMu.Unlock()
	if s.ownedPanes == nil {
		s.ownedPanes = map[string]bool{}
	}
	for _, a := range addrs {
		if a = inbox.NormalizeRecipient(a); a != "" && inbox.IsPaneAddress(a) {
			s.ownedPanes[a] = true
		}
	}
}

// SweepDeadPanes expires mail addressed to owned panes that are no longer live.
func (s *InboxService) SweepDeadPanes() int {
	if s == nil || s.store == nil || s.locator == nil {
		return 0
	}
	live := s.locator.LivePaneAddrs()
	s.panesMu.Lock()
	var dead []string
	for addr := range s.ownedPanes {
		if !live[addr] {
			dead = append(dead, addr)
			delete(s.ownedPanes, addr)
		}
	}
	s.panesMu.Unlock()
	if len(dead) == 0 {
		return 0
	}
	n, err := s.store.ExpireRecipient(dead, "recipient pane closed")
	if err != nil {
		return 0
	}
	if n > 0 {
		s.publishEvent(events.Event{
			Type:   "inbox.expired",
			Detail: fmt.Sprintf("%d", n),
		})
		s.emitChange()
	}
	return n
}

// HandleAgentTool executes a built-in native agent's Inbox tool request through
// the exact same delivery, ack, event-publishing, and change-notification path
// used by CLI RPC and TUI.
func (s *InboxService) HandleAgentTool(_ context.Context, wsID, paneID int, agentName string, req agentport.InboxRequest) (string, error) {
	if s == nil || s.store == nil {
		return "", fmt.Errorf("shared inbox is unavailable")
	}
	reader := inbox.NormalizeRecipient(agentName)
	if reader == "" {
		reader = "dodo"
	}
	var aliases []string
	if s.locator != nil {
		_, aliases = s.locator.PaneAliases(wsID, paneID)
	}
	switch req.Action {
	case "send":
		title, body, kind, err := inbox.PrepareToolSend(req.Title, req.Message, req.Kind)
		if err != nil {
			return "", err
		}
		saved, err := s.PostErr(inbox.Message{
			WorkspaceID:    wsID,
			PaneID:         paneID,
			ReplyTo:        req.ReplyTo,
			ReplyToCode:    strings.TrimSpace(req.ReplyToRef),
			Supersedes:     req.Supersedes,
			SupersedesCode: strings.TrimSpace(req.SupersedesRef),
			From:           reader,
			To:             req.To,
			Kind:           kind,
			Title:          title,
			Body:           body,
		})
		if err != nil {
			if saved.ID != 0 {
				return err.Error(), nil
			}
			return "", err
		}
		return fmt.Sprintf("Posted inbox %s (%s -> %s): %s", saved.DisplayID(), saved.From, saved.To, saved.Summary()), nil

	case "ack":
		ids, upToID, err := inbox.ResolveToolTargets(s, req.IDs, req.IDRefs, req.UpToID, req.UpToRef, req.MessageID, req.MessageRef)
		if err != nil {
			return "", err
		}
		n, err := s.SetReadWithEvents(inbox.ReadChange{
			Reader:      reader,
			Aliases:     aliases,
			WorkspaceID: wsID,
			UpTo:        upToID,
			IDs:         ids,
		}, true)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Marked %d message(s) read for %s (%d remaining unread)", n, reader, s.UnreadCount(reader, wsID)), nil

	case "unack":
		ids, _, err := inbox.ResolveToolTargets(s, req.IDs, req.IDRefs, 0, "", req.MessageID, req.MessageRef)
		if err != nil {
			return "", err
		}
		if len(ids) == 0 {
			return "", fmt.Errorf("Inbox unack requires ids or message_id")
		}
		n, err := s.SetReadWithEvents(inbox.ReadChange{
			Reader:      reader,
			Aliases:     aliases,
			WorkspaceID: wsID,
			IDs:         ids,
			Unread:      true,
		}, false)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Marked %d message(s) unread for %s (%d unread)", n, reader, s.UnreadCount(reader, wsID)), nil

	case "delete":
		ids, _, err := inbox.ResolveToolTargets(s, req.IDs, req.IDRefs, 0, "", req.MessageID, req.MessageRef)
		if err != nil {
			return "", err
		}
		if len(ids) == 0 {
			return "", fmt.Errorf("Inbox delete requires ids or message_id")
		}
		n, err := s.DeleteErr(ids)
		if err != nil {
			return "", err
		}
		return fmt.Sprintf("Deleted %d inbox message(s)", n), nil

	case "list":
		f, normReader, err := inbox.BuildToolListFilter(s, inbox.ToolListParams{
			Reader:            reader,
			Aliases:           aliases,
			WorkspaceID:       wsID,
			AllWorkspaces:     req.AllWorkspaces,
			To:                req.To,
			Kind:              req.Kind,
			UnreadOnly:        req.UnreadOnly,
			IncludeBroadcasts: req.IncludeBroadcasts,
			IncludeSuperseded: req.IncludeSuperseded,
			SinceID:           req.SinceID,
			SinceRef:          req.SinceRef,
			Limit:             req.Limit,
		})
		if err != nil {
			return "", err
		}
		msgs, total, truncated := s.ListWithMeta(f)
		return inbox.FormatToolList(normReader, msgs, total, truncated), nil

	case "get":
		id, err := inbox.ResolveToolGetID(s, req.MessageID, req.MessageRef, req.IDs, req.IDRefs)
		if err != nil {
			return "", err
		}
		m, ok := s.Get(id)
		if !ok {
			return "", fmt.Errorf("inbox message %s not found", inbox.FormatMessageID(id))
		}
		return inbox.FormatToolMessage(m), nil

	default:
		return "", fmt.Errorf("unknown Inbox action %q (expected list|get|send|ack|unack|delete)", req.Action)
	}
}
