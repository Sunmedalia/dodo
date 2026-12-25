package inboxsvc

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
		// Preserve corrupt sidecar for inspection instead of silently overwriting
		// pending retry metadata on the next Post/Ack.
		backup := fmt.Sprintf("%s.corrupt.%d", path, time.Now().UTC().UnixNano())
		_ = atomicfile.Rename(path, backup)
		return
	}
	var valid []InboxDeliveryRecord
	for _, rec := range doc.Records {
		if rec.MessageID == 0 {
			continue
		}
		if s.store != nil {
			if _, ok := s.store.Get(rec.MessageID); !ok {
				continue
			}
		}
		// A restart can interrupt the first notification after the message
		// was stored. The scheduler deduplicates retries by message ID.
		if rec.State == DeliveryStored && rec.RunID != "" && rec.Target != "" {
			rec.State = DeliveryScheduleFailed
			rec.LastError = "scheduler notification interrupted by restart"
		}
		valid = append(valid, rec)
	}
	s.deliveryMu.Lock()
	for _, rec := range valid {
		s.deliveries[rec.MessageID] = rec
	}
	s.deliveryMu.Unlock()
}

// snapshotDeliverySidecarLocked builds a sorted copy of sidecar records that
// carry durable scheduler/completion state (plain stored/acked records are
// already durable in inbox.jsonl). Caller must hold s.deliveryMu.
func (s *InboxService) snapshotDeliverySidecarLocked() []InboxDeliveryRecord {
	var records []InboxDeliveryRecord
	for _, rec := range s.deliveries {
		if rec.MessageID == 0 {
			continue
		}
		if rec.RunID == "" && rec.LastError == "" && rec.State != DeliveryCompleted && rec.State != DeliveryScheduleFailed && rec.State != DeliveryScheduled {
			continue
		}
		records = append(records, rec)
	}
	sort.Slice(records, func(i, j int) bool { return records[i].MessageID < records[j].MessageID })
	return records
}

func (s *InboxService) persistDeliverySidecar() {
	path := s.deliverySidecarPath()
	if path == "" {
		return
	}
	s.persistMu.Lock()
	defer s.persistMu.Unlock()
	// Snapshot only after serializing writers. An earlier update can reach
	// this point after a later one has already been flushed.
	s.deliveryMu.RLock()
	records := s.snapshotDeliverySidecarLocked()
	s.deliveryMu.RUnlock()
	if len(records) == 0 {
		_ = os.Remove(path)
		return
	}
	raw, err := json.Marshal(inboxDeliverySidecar{Version: 1, Records: records})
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
	if rec.State == DeliveryStored && rec.RunID != "" {
		s.notifying[rec.MessageID] = true
	}
	if current, ok := s.deliveries[rec.MessageID]; ok && (current.State == DeliveryAcked || current.State == DeliveryCompleted) {
		rec.State = current.State
	}
	s.deliveries[rec.MessageID] = rec
	// Bound in-memory tracking map to prevent unbounded growth across retention cycles.
	if len(s.deliveries) > inbox.DefaultMaxMessages*2 {
		var oldestID uint64
		for id := range s.deliveries {
			if oldestID == 0 || id < oldestID {
				oldestID = id
			}
		}
		if oldestID != 0 && oldestID != rec.MessageID {
			delete(s.deliveries, oldestID)
		}
	}
	s.deliveryMu.Unlock()
	s.persistDeliverySidecar()
}

func matchesDeliveryReader(reader string, aliases []string, target string) bool {
	normTarget := inbox.NormalizeRecipient(target)
	if normTarget == "" {
		return true
	}
	if inbox.NormalizeRecipient(reader) == normTarget {
		return true
	}
	for _, a := range aliases {
		if inbox.NormalizeRecipient(a) == normTarget {
			return true
		}
	}
	return false
}

func (s *InboxService) recordDeliveryAcked(reader string, aliases []string, ids []uint64) {
	if s == nil || len(ids) == 0 {
		return
	}
	// Resolve message metadata outside deliveryMu to avoid lock ordering inversion with store.mu.
	msgMeta := make(map[uint64]inbox.Message, len(ids))
	if s.store != nil {
		for _, id := range ids {
			if msg, exists := s.store.Get(id); exists {
				msgMeta[id] = msg
			}
		}
	}
	now := time.Now().UTC()
	s.deliveryMu.Lock()
	changed := false
	for _, id := range ids {
		rec, ok := s.deliveries[id]
		if !ok {
			dispID := inbox.FormatMessageID(id)
			kind := ""
			if msg, exists := msgMeta[id]; exists {
				dispID = msg.DisplayID()
				kind = msg.Kind
			}
			rec = InboxDeliveryRecord{MessageID: id, DisplayID: dispID, Kind: kind}
		}
		if rec.State == DeliveryCompleted {
			continue
		}
		// Never let an unrelated reader (such as "human" opening detail view in TUI)
		// clobber a failed or pending orchestration delivery to acked.
		if rec.RunID != "" || rec.State == DeliveryScheduleFailed {
			if rec.State == DeliveryScheduleFailed && !matchesDeliveryReader(reader, aliases, rec.Target) {
				continue
			}
			if rec.RunID != "" && inbox.NormalizeRecipient(reader) == "human" && !matchesDeliveryReader(reader, aliases, rec.Target) {
				continue
			}
		}
		rec.State = DeliveryAcked
		rec.UpdatedAt = now
		s.deliveries[id] = rec
		changed = true
	}
	s.deliveryMu.Unlock()
	if changed {
		s.persistDeliverySidecar()
	}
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
	s.deliveryMu.Unlock()
	if changed {
		s.persistDeliverySidecar()
	}
}

func (s *InboxService) pruneMissingDeliveries(clearAll bool) {
	if s == nil {
		return
	}
	var missing []uint64
	if !clearAll && s.store != nil {
		s.deliveryMu.RLock()
		ids := make([]uint64, 0, len(s.deliveries))
		for id := range s.deliveries {
			ids = append(ids, id)
		}
		s.deliveryMu.RUnlock()
		for _, id := range ids {
			if _, ok := s.store.Get(id); !ok {
				missing = append(missing, id)
			}
		}
	}
	s.deliveryMu.Lock()
	changed := false
	if clearAll {
		if len(s.deliveries) > 0 {
			clear(s.deliveries)
			changed = true
		}
	} else {
		for _, id := range missing {
			if _, ok := s.deliveries[id]; ok {
				delete(s.deliveries, id)
				changed = true
			}
		}
	}
	s.deliveryMu.Unlock()
	if changed {
		s.persistDeliverySidecar()
	}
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
	if s.notifying[id] {
		s.deliveryMu.Unlock()
		return rec, fmt.Errorf("message %s schedule notification retry already in flight", msgRef)
	}
	s.notifying[id] = true
	s.deliveryMu.Unlock()
	result, err := s.notifyDelivery(rec)
	if err == nil {
		s.emitChange()
	}
	return result, err
}

// notifyDelivery commits a scheduler response only to a still-live message,
// preserving any acknowledgment or completion received during the call.
func (s *InboxService) notifyDelivery(rec InboxDeliveryRecord) (InboxDeliveryRecord, error) {
	id := rec.MessageID
	defer func() {
		s.deliveryMu.Lock()
		delete(s.notifying, id)
		s.deliveryMu.Unlock()
	}()

	err := s.orch.NotifyMessage(rec.RunID, rec.Target, rec.DisplayID, rec.Kind)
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
	s.persistDeliverySidecar()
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
	msg, exists := s.store.Get(id)
	s.deliveryMu.Lock()
	rec, ok := s.deliveries[id]
	if !ok {
		if !exists {
			s.deliveryMu.Unlock()
			return false
		}
		rec = InboxDeliveryRecord{MessageID: msg.ID, DisplayID: msg.DisplayID(), Kind: msg.Kind}
	}
	rec.State = DeliveryCompleted
	rec.LastError = ""
	rec.UpdatedAt = time.Now().UTC()
	s.deliveries[id] = rec
	s.deliveryMu.Unlock()
	s.persistDeliverySidecar()
	return true
}

// MarkRunTargetDeliveriesCompleted transitions tracked scheduled/acked
// orchestration messages for runID and targetPane to DeliveryCompleted once the
// associated worker succeeds. Never wipes undelivered schedule_failed retries.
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
		if targetPane != "" && rec.Target != targetPane {
			continue
		}
		if rec.State == DeliveryCompleted || rec.State == DeliveryScheduleFailed {
			continue
		}
		rec.State = DeliveryCompleted
		rec.LastError = ""
		rec.UpdatedAt = now
		s.deliveries[id] = rec
		n++
	}
	s.deliveryMu.Unlock()
	if n > 0 {
		s.persistDeliverySidecar()
		s.emitChange()
	}
	return n
}
