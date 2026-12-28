package events

import (
	"sync"
	"sync/atomic"
	"time"
)

const (
	// DefaultLifecycleHistory is the default ring capacity for non-output events.
	DefaultLifecycleHistory = 2048
	// DefaultOutputHistory is the default ring capacity for high-frequency pane.output events.
	DefaultOutputHistory = 256
)

// Event is the transport-free domain event published by core workbench services.
// Its fields align 1-to-1 with daemon.MuxEvent so edge RPC adapters can serialize
// it losslessly without leaking daemon wire DTOs into domain files.
type Event struct {
	InboxFrom      string
	InboxTo        string
	InboxKind      string
	InboxRecipient string
	InboxRef       string
	InboxID        string
	GroupID        string
	GroupAlias     string
	BotID          string
	Seq            uint64
	Type           string
	TimestampMs    int64
	WorkspaceRef   string
	TabRef         string
	PaneRef        string
	PaneUID        string
	WorkspaceID    int
	TabID          int
	PaneID         int
	ExitCode       *int
	Detail         string
	Text           string
}

// Publisher emits domain events and exposes the current monotonic sequence number.
type Publisher interface {
	Publish(ev Event)
	CurrentSeq() uint64
}

// BusOption configures a Bus at construction time.
type BusOption func(*Bus)

// WithClock overrides the wall-clock source used when stamping events with zero TimestampMs.
func WithClock(now func() time.Time) BusOption {
	return func(b *Bus) {
		if now != nil {
			b.now = now
		}
	}
}

// WithHistoryCapacity overrides the lifecycle and output ring buffer capacities.
func WithHistoryCapacity(lifecycle, output int) BusOption {
	return func(b *Bus) {
		if lifecycle > 0 {
			b.lifecycleCap = lifecycle
		}
		if output > 0 {
			b.outputCap = output
		}
	}
}

type eventRing struct {
	buf         []Event
	cap         int
	start       int
	count       int
	evictedUpTo uint64
}

func newEventRing(capacity int) eventRing {
	if capacity <= 0 {
		capacity = 256
	}
	return eventRing{
		buf: make([]Event, capacity),
		cap: capacity,
	}
}

func (r *eventRing) append(ev Event) {
	if r.cap <= 0 {
		return
	}
	if r.count < r.cap {
		r.buf[(r.start+r.count)%r.cap] = ev
		r.count++
		return
	}
	if evicted := r.buf[r.start].Seq; evicted > r.evictedUpTo {
		r.evictedUpTo = evicted
	}
	r.buf[r.start] = ev
	r.start = (r.start + 1) % r.cap
}

func (r *eventRing) oldestSeq() uint64 {
	if r.count == 0 {
		return 0
	}
	return r.buf[r.start].Seq
}

func (r *eventRing) since(sinceSeq uint64, paneID int) []Event {
	if r.count == 0 {
		return nil
	}
	out := make([]Event, 0, min(r.count, 64))
	for i := 0; i < r.count; i++ {
		ev := r.buf[(r.start+i)%r.cap]
		if ev.Seq <= sinceSeq {
			continue
		}
		if paneID > 0 && ev.PaneID != paneID {
			continue
		}
		out = append(out, ev)
	}
	return out
}

type subscriber struct {
	paneID int // 0 = all panes; >0 = only events for this pane
	ch     chan Event
}

// Bus provides lightweight, non-blocking fan-out plus bounded replay history
// for domain lifecycle and output events. High-frequency pane.output events are
// stored in a separate ring buffer so they cannot evict lifecycle/hook events.
type Bus struct {
	mu            sync.RWMutex
	subs          map[uint64]*subscriber
	nextID        uint64
	seq           atomic.Uint64
	lifecycleCap  int
	outputCap     int
	history       eventRing
	outputHistory eventRing
	now           func() time.Time
}

// NewBus constructs a Bus configured by opts.
func NewBus(opts ...BusOption) *Bus {
	b := &Bus{
		subs:         make(map[uint64]*subscriber),
		lifecycleCap: DefaultLifecycleHistory,
		outputCap:    DefaultOutputHistory,
		now:          time.Now,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(b)
		}
	}
	b.history = newEventRing(b.lifecycleCap)
	b.outputHistory = newEventRing(b.outputCap)
	return b
}

// CurrentSeq returns the latest assigned event sequence number.
func (b *Bus) CurrentSeq() uint64 {
	if b == nil {
		return 0
	}
	return b.seq.Load()
}

// Publish records ev in the appropriate history ring and delivers it without
// blocking to every matching subscriber (dropping the oldest item for slow consumers).
func (b *Bus) Publish(ev Event) {
	if b == nil {
		return
	}
	if ev.TimestampMs == 0 {
		b.mu.RLock()
		nowFn := b.now
		b.mu.RUnlock()
		if nowFn == nil {
			nowFn = time.Now
		}
		ev.TimestampMs = nowFn().UnixMilli()
	}
	b.mu.Lock()
	ev.Seq = b.seq.Add(1)
	if ev.Type == "pane.output" {
		b.outputHistory.append(ev)
	} else {
		b.history.append(ev)
	}
	for _, sub := range b.subs {
		if sub.paneID > 0 && ev.PaneID != sub.paneID {
			continue
		}
		select {
		case sub.ch <- ev:
		default:
			select {
			case <-sub.ch:
			default:
			}
			select {
			case sub.ch <- ev:
			default:
			}
		}
	}
	b.mu.Unlock()
}

// Subscribe registers a live subscriber without history replay.
func (b *Bus) Subscribe(paneID, bufSize int) (<-chan Event, func()) {
	_, ch, cancel := b.SubscribeWithReplay(paneID, bufSize, 0, false, false)
	return ch, cancel
}

// ReplayMeta reports sequence boundary information observed when a subscriber
// resumes from sinceSeq, allowing callers to detect history eviction gaps.
type ReplayMeta struct {
	CurrentSeq uint64
	OldestSeq  uint64
	SeqGap     bool
}

// SubscribeWithReplay atomically snapshots buffered events with Seq > sinceSeq
// (when replay is true) and registers a live subscriber channel so no events
// are lost or duplicated between replay and live streaming.
func (b *Bus) SubscribeWithReplay(paneID, bufSize int, sinceSeq uint64, replay, includeOutput bool) ([]Event, <-chan Event, func()) {
	backfilled, _, ch, cancel := b.SubscribeWithReplayMeta(paneID, bufSize, sinceSeq, replay, includeOutput)
	return backfilled, ch, cancel
}

// SubscribeWithReplayMeta behaves like SubscribeWithReplay and also reports
// whether events after sinceSeq were evicted from the bounded ring buffer.
func (b *Bus) SubscribeWithReplayMeta(paneID, bufSize int, sinceSeq uint64, replay, includeOutput bool) ([]Event, ReplayMeta, <-chan Event, func()) {
	return b.SubscribeWithReplayScope(paneID, bufSize, sinceSeq, replay, true, includeOutput)
}

// SubscribeWithReplayScope atomically snapshots buffered events matching the
// requested lifecycle/output streams and detects ring-buffer eviction gaps
// strictly within those subscribed streams.
func (b *Bus) SubscribeWithReplayScope(paneID, bufSize int, sinceSeq uint64, replay, includeLifecycle, includeOutput bool) ([]Event, ReplayMeta, <-chan Event, func()) {
	if b == nil {
		ch := make(chan Event)
		close(ch)
		return nil, ReplayMeta{}, ch, func() {}
	}
	if bufSize <= 0 {
		bufSize = 64
	}
	sub := &subscriber{
		paneID: paneID,
		ch:     make(chan Event, bufSize),
	}
	b.mu.Lock()
	var backfilled []Event
	curSeq := b.seq.Load()
	var oldest uint64
	var evicted uint64
	if includeLifecycle {
		oldest = b.history.oldestSeq()
		evicted = b.history.evictedUpTo
	}
	if includeOutput {
		if outOld := b.outputHistory.oldestSeq(); outOld > 0 && (oldest == 0 || outOld < oldest) {
			oldest = outOld
		}
		if b.outputHistory.evictedUpTo > evicted {
			evicted = b.outputHistory.evictedUpTo
		}
	}
	gap := false
	if sinceSeq > 0 {
		if sinceSeq > curSeq || (evicted > 0 && sinceSeq < evicted) {
			gap = true
		}
	}
	if replay {
		switch {
		case includeLifecycle && includeOutput:
			life := b.history.since(sinceSeq, paneID)
			outEvs := b.outputHistory.since(sinceSeq, paneID)
			backfilled = mergeEventsBySeq(life, outEvs)
		case includeLifecycle:
			backfilled = b.history.since(sinceSeq, paneID)
		case includeOutput:
			backfilled = b.outputHistory.since(sinceSeq, paneID)
		}
	}
	b.nextID++
	id := b.nextID
	b.subs[id] = sub
	b.mu.Unlock()
	cancel := func() {
		b.mu.Lock()
		delete(b.subs, id)
		b.mu.Unlock()
	}
	return backfilled, ReplayMeta{CurrentSeq: curSeq, OldestSeq: oldest, SeqGap: gap}, sub.ch, cancel
}

func mergeEventsBySeq(a, b []Event) []Event {
	if len(a) == 0 {
		return b
	}
	if len(b) == 0 {
		return a
	}
	out := make([]Event, 0, len(a)+len(b))
	i, j := 0, 0
	for i < len(a) && j < len(b) {
		if a[i].Seq <= b[j].Seq {
			out = append(out, a[i])
			i++
		} else {
			out = append(out, b[j])
			j++
		}
	}
	out = append(out, a[i:]...)
	out = append(out, b[j:]...)
	return out
}
