package core

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"sort"
	"strings"
	"time"

	"dodo/internal/atomicfile"
	"dodo/internal/inbox"
)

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

type inboxDeliverySidecar struct {
	Version int                   `json:"version"`
	Records []InboxDeliveryRecord `json:"records,omitempty"`
}

func (s *InboxService) deliverySidecarPath() string {
	if s == nil || s.store == nil {
		return ""
	}
	p := strings.TrimSpace(s.store.Path())
	if p == "" {
		return ""
	}
	return p + ".delivery.json"
}

func (s *InboxService) loadDeliverySidecar() {
	path := s.deliverySidecarPath()
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return
	}
	var doc inboxDeliverySidecar
	if err := json.Unmarshal(raw, &doc); err != nil {
		return
	}
	s.deliveryMu.Lock()
	for _, rec := range doc.Records {
		if rec.MessageID == 0 {
			continue
		}
		if s.store != nil {
			if _, ok := s.store.Get(rec.MessageID); !ok {
				continue
			}
		}
		s.deliveries[rec.MessageID] = rec
	}
	s.deliveryMu.Unlock()
}

// persistDeliverySidecarLocked writes non-trivial delivery records atomically.
// Caller must hold s.deliveryMu.
func (s *InboxService) persistDeliverySidecarLocked() {
	path := s.deliverySidecarPath()
	if path == "" {
		return
	}
	doc := inboxDeliverySidecar{Version: 1}
	for _, rec := range s.deliveries {
		if rec.MessageID == 0 {
			continue
		}
		// Only persist records with scheduler/completion metadata beyond plain stored.
		if rec.State == DeliveryStored && rec.RunID == "" && rec.LastError == "" {
			continue
		}
		doc.Records = append(doc.Records, rec)
	}
	sort.Slice(doc.Records, func(i, j int) bool { return doc.Records[i].MessageID < doc.Records[j].MessageID })
	if len(doc.Records) == 0 {
		_ = os.Remove(path)
		return
	}
	raw, err := json.Marshal(doc)
	if err != nil {
		return
	}
	_ = atomicfile.WriteFile(path, raw, 0o600)
}

func (s *InboxService) recordDelivery(rec InboxDeliveryRecord) {
	if s == nil || rec.MessageID == 0 {
		return
	}
	s.deliveryMu.Lock()
	s.deliveries[rec.MessageID] = rec
	s.persistDeliverySidecarLocked()
	s.deliveryMu.Unlock()
}

func (s *InboxService) recordDeliveryAcked(ids []uint64) {
	if s == nil || len(ids) == 0 {
		return
	}
	now := time.Now().UTC()
	s.deliveryMu.Lock()
	changed := false
	for _, id := range ids {
		rec, ok := s.deliveries[id]
		if !ok {
			dispID := inbox.FormatMessageID(id)
			kind := ""
			if s.store != nil {
				if msg, exists := s.store.Get(id); exists {
					dispID = msg.DisplayID()
					kind = msg.Kind
				}
			}
			rec = InboxDeliveryRecord{MessageID: id, DisplayID: dispID, Kind: kind}
		}
		if rec.State != DeliveryCompleted {
			rec.State = DeliveryAcked
			rec.UpdatedAt = now
			s.deliveries[id] = rec
			changed = true
		}
	}
	if changed {
		s.persistDeliverySidecarLocked()
	}
	s.deliveryMu.Unlock()
}

func (s *InboxService) pruneDeliveries(ids []uint64) {
	if s == nil || len(ids) == 0 {
		return
	}
	s.deliveryMu.Lock()
	changed := false
	for _, id := range ids {
		if _, ok := s.deliveries[id]; ok {
			delete(s.deliveries, id)
			changed = true
		}
	}
	if changed {
		s.persistDeliverySidecarLocked()
	}
	s.deliveryMu.Unlock()
}

func (s *InboxService) pruneMissingDeliveries(clearAll bool) {
	if s == nil {
		return
	}
	s.deliveryMu.Lock()
	changed := false
	if clearAll {
		if len(s.deliveries) > 0 {
			clear(s.deliveries)
			changed = true
		}
	} else if s.store != nil {
		for id := range s.deliveries {
			if _, ok := s.store.Get(id); !ok {
				delete(s.deliveries, id)
				changed = true
			}
		}
	}
	if changed {
		s.persistDeliverySidecarLocked()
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
		sort.Slice(candidates, func(i, j int) bool { return candidates[i].MessageID < candidates[j].MessageID })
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
		s.pruneDeliveries(staleIDs)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].MessageID < out[j].MessageID })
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
	s.persistDeliverySidecarLocked()
	s.deliveryMu.Unlock()
	if err == nil {
		s.emitChange()
	}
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
	rec.LastError = ""
	rec.UpdatedAt = time.Now().UTC()
	s.deliveries[id] = rec
	s.persistDeliverySidecarLocked()
	return true
}

// MarkRunTargetDeliveriesCompleted transitions all tracked orchestration
// messages for runID (and optionally targetPane) to DeliveryCompleted once the
// associated worker reports completion.
func (s *InboxService) MarkRunTargetDeliveriesCompleted(runID, targetPane string) int {
	if s == nil || strings.TrimSpace(runID) == "" {
		return 0
	}
	runID = strings.TrimSpace(runID)
	targetPane = strings.TrimSpace(targetPane)
	now := time.Now().UTC()
	s.deliveryMu.Lock()
	n := 0
	for id, rec := range s.deliveries {
		if rec.RunID != runID {
			continue
		}
		if targetPane != "" && rec.Target != "" && rec.Target != targetPane {
			continue
		}
		if rec.State == DeliveryCompleted {
			continue
		}
		rec.State = DeliveryCompleted
		rec.LastError = ""
		rec.UpdatedAt = now
		s.deliveries[id] = rec
		n++
	}
	if n > 0 {
		s.persistDeliverySidecarLocked()
	}
	s.deliveryMu.Unlock()
	if n > 0 {
		s.emitChange()
	}
	return n
}
