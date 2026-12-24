package core

import (
	"context"
	"fmt"
	"strings"
	"sync"
	"time"

	"dodo/internal/agent/tools"
	"dodo/internal/core/events"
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
	PaneKind      PaneKind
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

// InboxServiceOptions configures a unified single-path InboxService.
type InboxServiceOptions struct {
	Store         InboxStore
	Locator       InboxPaneLocator
	Orchestration InboxOrchestrationResolver
	Publisher     events.Publisher
	OnChange      func()
}

// InboxDeliveryState distinguishes durable persistence, scheduler acceptance,
// recipient acknowledgment, and task completion.
type InboxDeliveryState string

const (
	DeliveryStored         InboxDeliveryState = "stored"
	DeliveryScheduled      InboxDeliveryState = "scheduled"
	DeliveryScheduleFailed InboxDeliveryState = "schedule_failed"
	DeliveryAcked          InboxDeliveryState = "acked"
	DeliveryCompleted      InboxDeliveryState = "completed"
)

// InboxDeliveryRecord tracks the delivery lifecycle of one persisted inbox message.
type InboxDeliveryRecord struct {
	MessageID uint64             `json:"messageId"`
	DisplayID string             `json:"displayId"`
	State     InboxDeliveryState `json:"state"`
	RunID     string             `json:"runId,omitempty"`
	Target    string             `json:"target,omitempty"`
	Kind      string             `json:"kind,omitempty"`
	LastError string             `json:"lastError,omitempty"`
	Attempts  int                `json:"attempts"`
	UpdatedAt time.Time          `json:"updatedAt"`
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
	deliveries map[uint64]InboxDeliveryRecord
	retrying   map[uint64]bool
}

// NewInboxService constructs an InboxService backed by injected ports.
func NewInboxService(opts InboxServiceOptions) *InboxService {
	return &InboxService{
		store:      opts.Store,
		locator:    opts.Locator,
		orch:       opts.Orchestration,
		publisher:  opts.Publisher,
		onChange:   opts.OnChange,
		ownedPanes: make(map[string]bool),
		deliveries: make(map[uint64]InboxDeliveryRecord),
		retrying:   make(map[uint64]bool),
	}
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
		ev.WorkspaceRef = WorkspaceRef(ev.WorkspaceID)
	}
	s.publisher.Publish(ev)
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
	var (
		notice      func(string) error
		schedRunID  string
		schedTarget string
	)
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
			notice = func(id string) error { return s.orch.NotifyMessage(runID, target, id, msg.Kind) }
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
	if notice != nil {
		rec.Attempts = 1
		if err := notice(saved.DisplayID()); err != nil {
			noticeErr = fmt.Errorf("stored %s but scheduling notification failed: %w", saved.DisplayID(), err)
			rec.State = DeliveryScheduleFailed
			rec.LastError = err.Error()
		} else {
			rec.State = DeliveryScheduled
		}
	}
	s.deliveryMu.Lock()
	s.deliveries[saved.ID] = rec
	s.deliveryMu.Unlock()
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
		s.recordDeliveryAcked(changed)
		s.publishAckEvents(change.Reader, changed)
	}
	return n, nil
}

func (s *InboxService) recordDeliveryAcked(ids []uint64) {
	if s == nil || len(ids) == 0 {
		return
	}
	now := time.Now().UTC()
	s.deliveryMu.Lock()
	for _, id := range ids {
		rec, ok := s.deliveries[id]
		if !ok {
			rec = InboxDeliveryRecord{MessageID: id, DisplayID: inbox.FormatMessageID(id)}
		}
		if rec.State != DeliveryCompleted {
			rec.State = DeliveryAcked
			rec.UpdatedAt = now
			s.deliveries[id] = rec
		}
	}
	s.deliveryMu.Unlock()
}

// DeliveryStatus returns the tracked lifecycle state (stored, scheduled,
// schedule_failed, acked, or completed) for msgRef.
func (s *InboxService) DeliveryStatus(msgRef string) (InboxDeliveryRecord, bool) {
	if s == nil || s.store == nil {
		return InboxDeliveryRecord{}, false
	}
	id, err := s.ResolveID(msgRef)
	if err != nil {
		return InboxDeliveryRecord{}, false
	}
	s.deliveryMu.RLock()
	rec, ok := s.deliveries[id]
	s.deliveryMu.RUnlock()
	if ok {
		return rec, true
	}
	msg, exists := s.store.Get(id)
	if !exists {
		return InboxDeliveryRecord{}, false
	}
	state := DeliveryStored
	// Store.Post auto-marks the sender in msg.ReadBy; only a non-sender reader
	// (or an explicit self-addressed ack) counts as acknowledged.
	sender := inbox.NormalizeRecipient(msg.From)
	for reader, readAt := range msg.ReadBy {
		if readAt <= 0 {
			continue
		}
		if inbox.NormalizeRecipient(reader) != sender {
			state = DeliveryAcked
			break
		}
	}
	return InboxDeliveryRecord{
		MessageID: msg.ID,
		DisplayID: msg.DisplayID(),
		State:     state,
		Kind:      msg.Kind,
		UpdatedAt: msg.Timestamp,
	}, true
}

// PendingScheduleRetries returns persisted messages whose post-persist
// scheduler notification failed and can be retried idempotently.
func (s *InboxService) PendingScheduleRetries() []InboxDeliveryRecord {
	if s == nil {
		return nil
	}
	s.deliveryMu.RLock()
	var candidates []InboxDeliveryRecord
	for _, rec := range s.deliveries {
		if rec.State == DeliveryScheduleFailed {
			candidates = append(candidates, rec)
		}
	}
	s.deliveryMu.RUnlock()
	if s.store == nil || len(candidates) == 0 {
		return candidates
	}
	out := make([]InboxDeliveryRecord, 0, len(candidates))
	var staleIDs []uint64
	for _, rec := range candidates {
		if _, ok := s.store.Get(rec.MessageID); ok {
			out = append(out, rec)
		} else {
			staleIDs = append(staleIDs, rec.MessageID)
		}
	}
	if len(staleIDs) > 0 {
		s.deliveryMu.Lock()
		for _, id := range staleIDs {
			delete(s.deliveries, id)
		}
		s.deliveryMu.Unlock()
	}
	return out
}

// RetryScheduleNotification retries the orchestration notification for a
// persisted message that failed scheduling. The scheduler side is idempotent.
func (s *InboxService) RetryScheduleNotification(_ context.Context, msgRef string) (InboxDeliveryRecord, error) {
	if s == nil || s.orch == nil {
		return InboxDeliveryRecord{}, fmt.Errorf("orchestration scheduler unavailable")
	}
	id, err := s.ResolveID(msgRef)
	if err != nil {
		return InboxDeliveryRecord{}, err
	}
	s.deliveryMu.Lock()
	rec, ok := s.deliveries[id]
	if !ok || rec.RunID == "" || rec.Target == "" {
		s.deliveryMu.Unlock()
		return InboxDeliveryRecord{}, fmt.Errorf("message %s has no pending orchestration notification", msgRef)
	}
	if rec.State == DeliveryScheduled || rec.State == DeliveryAcked || rec.State == DeliveryCompleted {
		s.deliveryMu.Unlock()
		return rec, nil
	}
	if s.retrying[id] {
		s.deliveryMu.Unlock()
		return rec, fmt.Errorf("message %s schedule notification retry already in flight", msgRef)
	}
	s.retrying[id] = true
	s.deliveryMu.Unlock()

	defer func() {
		s.deliveryMu.Lock()
		delete(s.retrying, id)
		s.deliveryMu.Unlock()
	}()

	err = s.orch.NotifyMessage(rec.RunID, rec.Target, rec.DisplayID, rec.Kind)
	s.deliveryMu.Lock()
	cur, stillPresent := s.deliveries[id]
	if !stillPresent {
		s.deliveryMu.Unlock()
		return rec, err
	}
	cur.Attempts++
	cur.UpdatedAt = time.Now().UTC()
	// Enforce monotonic state transitions: never downgrade acked/completed.
	if cur.State != DeliveryAcked && cur.State != DeliveryCompleted {
		if err != nil {
			cur.State = DeliveryScheduleFailed
			cur.LastError = err.Error()
		} else {
			cur.State = DeliveryScheduled
			cur.LastError = ""
		}
	}
	s.deliveries[id] = cur
	s.deliveryMu.Unlock()
	return cur, err
}

// MarkDeliveryCompleted marks a message's associated work as completed.
func (s *InboxService) MarkDeliveryCompleted(msgRef string) bool {
	if s == nil || s.store == nil {
		return false
	}
	id, err := s.ResolveID(msgRef)
	if err != nil {
		return false
	}
	s.deliveryMu.Lock()
	defer s.deliveryMu.Unlock()
	rec, ok := s.deliveries[id]
	if !ok {
		msg, exists := s.store.Get(id)
		if !exists {
			return false
		}
		rec = InboxDeliveryRecord{MessageID: msg.ID, DisplayID: msg.DisplayID(), Kind: msg.Kind}
	}
	rec.State = DeliveryCompleted
	rec.UpdatedAt = time.Now().UTC()
	s.deliveries[id] = rec
	return true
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
		s.deliveryMu.Lock()
		for _, id := range ids {
			delete(s.deliveries, id)
		}
		s.deliveryMu.Unlock()
	}
	if n > 0 {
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
		s.deliveryMu.Lock()
		if workspaceID <= 0 {
			clear(s.deliveries)
		} else {
			for id := range s.deliveries {
				if _, ok := s.store.Get(id); !ok {
					delete(s.deliveries, id)
				}
			}
		}
		s.deliveryMu.Unlock()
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
		s.emitChange()
	}
	return n
}

// HandleAgentTool executes a built-in native agent's Inbox tool request through
// the exact same delivery, ack, event-publishing, and change-notification path
// used by CLI RPC and TUI.
func (s *InboxService) HandleAgentTool(_ context.Context, wsID, paneID int, agentName string, req tools.InboxRequest) (string, error) {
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
