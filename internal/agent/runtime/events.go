package runtime

import (
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/agent/harness"
)

type subscriber struct {
	ch      chan RuntimeEvent
	dropped atomic.Uint64
	closed  bool
}

// Subscribe opens a bounded, non-blocking event stream. Slow subscribers never
// block agent execution or Close(); overflowing events increment Dropped on the
// next delivered event.
func (s *Session) Subscribe(bufSize int) (<-chan RuntimeEvent, func()) {
	if bufSize <= 0 {
		bufSize = 64
	}
	sub := &subscriber{ch: make(chan RuntimeEvent, bufSize)}
	s.subMu.Lock()
	if s.subsClosed {
		sub.closed = true
		close(sub.ch)
		s.subMu.Unlock()
		return sub.ch, func() {}
	}
	s.subID++
	id := s.subID
	s.subs[id] = sub
	s.subMu.Unlock()

	var once sync.Once
	cancel := func() {
		once.Do(func() {
			s.subMu.Lock()
			if cur, ok := s.subs[id]; ok {
				delete(s.subs, id)
				cur.closed = true
				close(cur.ch)
			}
			s.subMu.Unlock()
		})
	}
	return sub.ch, cancel
}

func (s *Session) publish(ev RuntimeEvent) {
	ev.Seq = s.seq.Add(1)
	ev.InstanceID = s.instanceID
	ev.SessionID = s.SessionID()
	if ev.TurnID == "" {
		s.mu.Lock()
		ev.TurnID = s.activeTurnID
		s.mu.Unlock()
	}
	if ev.Timestamp.IsZero() {
		ev.Timestamp = time.Now()
	}
	if s.onEvent != nil {
		s.onEvent(ev)
	}
	s.subMu.Lock()
	for _, sub := range s.subs {
		if sub.closed {
			continue
		}
		evCopy := ev
		if dropped := sub.dropped.Swap(0); dropped > 0 {
			evCopy.Dropped = dropped
		}
		select {
		case sub.ch <- evCopy:
		default:
			sub.dropped.Add(evCopy.Dropped + 1)
		}
	}
	s.subMu.Unlock()
}

func (s *Session) handleHarnessEvent(ev harness.Event) {
	s.mu.Lock()
	switch ev.Kind {
	case harness.EventStepReset:
		s.activeTextBuf.Reset()
	case harness.EventGoalUpdate:
		if ev.Goal != nil {
			s.goalState = cloneGoalState(ev.Goal)
		}
	case harness.EventTextDelta:
		if ev.Text != "" {
			// Cap in-memory buffer so long Goal/Loop runs cannot grow unboundedly.
			if s.activeTextBuf.Len() < 1<<20 {
				s.activeTextBuf.WriteString(ev.Text)
			}
		}
	}
	turnID := s.activeTurnID
	s.mu.Unlock()
	if turnID == "" {
		turnID = ev.TurnID
	}
	cp := ev
	s.publish(RuntimeEvent{
		TurnID:       turnID,
		Kind:         EventHarness,
		HarnessEvent: &cp,
	})
}
