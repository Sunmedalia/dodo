package termctrl

import (
	"sync"
	"sync/atomic"
)

// EventQueue serializes asynchronous terminal side-effect callbacks
// (clipboard, notifications, command completion, bells, progress) on a bounded
// worker goroutine, prioritizing high-priority lifecycle events over low-priority
// progress/bell bursts so VT.Write never blocks.
type EventQueue struct {
	once        sync.Once
	stopOnce    sync.Once
	started     atomic.Bool
	closed      atomic.Bool
	highCh      chan func()
	lowCh       chan func()
	highDropped atomic.Uint64
	lowDropped  atomic.Uint64
	stopCh      chan struct{}
	doneCh      chan struct{}
}

// NewEventQueue creates a bounded two-priority terminal callback queue.
func NewEventQueue() *EventQueue {
	return &EventQueue{
		highCh: make(chan func(), 256),
		lowCh:  make(chan func(), 256),
		stopCh: make(chan struct{}),
		doneCh: make(chan struct{}),
	}
}

func (q *EventQueue) start() {
	q.once.Do(func() {
		q.started.Store(true)
		go q.run()
	})
}

// EnqueueHigh schedules a high-priority lifecycle callback ahead of queued
// low-priority callbacks, dropping newest if the queue is saturated.
func (q *EventQueue) EnqueueHigh(fn func()) {
	if q == nil || fn == nil || q.closed.Load() {
		return
	}
	if q.highCh == nil {
		q.Enqueue(fn)
		return
	}
	q.start()
	select {
	case q.highCh <- fn:
	default:
		// Bounded queue: drop newest under extreme notification flood so VT.Write never blocks.
		q.highDropped.Add(1)
	}
}

// Enqueue schedules a low-priority terminal side-effect callback, dropping
// newest if the queue is saturated.
func (q *EventQueue) Enqueue(fn func()) {
	if q == nil || fn == nil || q.closed.Load() {
		return
	}
	q.start()
	select {
	case q.lowCh <- fn:
	default:
		// Bounded queue: drop newest under extreme notification flood so VT.Write never blocks.
		q.lowDropped.Add(1)
	}
}

// Drops returns the cumulative counts of dropped high- and low-priority callbacks.
func (q *EventQueue) Drops() (high, low uint64) {
	if q == nil {
		return 0, 0
	}
	return q.highDropped.Load(), q.lowDropped.Load()
}

func (q *EventQueue) run() {
	defer close(q.doneCh)
	drainRemaining := func() {
		for {
			select {
			case fn := <-q.highCh:
				if fn != nil {
					fn()
				}
			default:
				for {
					select {
					case fn := <-q.lowCh:
						if fn != nil {
							fn()
						}
					default:
						return
					}
				}
			}
		}
	}
	for {
		// Always service queued high-priority lifecycle events ahead of bell/progress bursts.
		select {
		case fn := <-q.highCh:
			if fn != nil {
				fn()
			}
			continue
		default:
		}
		select {
		case <-q.stopCh:
			drainRemaining()
			return
		case fn := <-q.highCh:
			if fn != nil {
				fn()
			}
		case fn := <-q.lowCh:
			if fn != nil {
				fn()
			}
		}
	}
}

// Stop closes the queue, drains already-enqueued callbacks, and waits for the
// worker goroutine to exit.
func (q *EventQueue) Stop() {
	if q == nil {
		return
	}
	q.closed.Store(true)
	q.stopOnce.Do(func() {
		close(q.stopCh)
	})
	if q.started.Load() {
		<-q.doneCh
	}
}
