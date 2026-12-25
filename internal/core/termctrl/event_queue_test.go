package termctrl

import (
	"sync"
	"testing"
)

func TestEventQueuePriorityAndDropCounters(t *testing.T) {
	q := NewEventQueue()
	defer q.Stop()

	release := make(chan struct{})
	entered := make(chan struct{})
	q.Enqueue(func() {
		close(entered)
		<-release
	})
	<-entered

	var mu sync.Mutex
	var order []string
	record := func(tag string) func() {
		return func() {
			mu.Lock()
			order = append(order, tag)
			mu.Unlock()
		}
	}

	for i := 0; i < 300; i++ {
		q.Enqueue(record("low"))
	}
	q.EnqueueHigh(record("high-1"))
	q.EnqueueHigh(record("high-2"))

	close(release)
	q.Stop()
	// Double Stop must be safe.
	q.Stop()

	highDrops, lowDrops := q.Drops()
	if highDrops != 0 {
		t.Fatalf("highDrops = %d, want 0", highDrops)
	}
	if lowDrops == 0 {
		t.Fatal("expected lowDrops > 0 after overflowing low-priority queue")
	}
	if len(order) < 2 || order[0] != "high-1" || order[1] != "high-2" {
		t.Fatalf("expected high-priority events first, got prefix %v", order[:min(5, len(order))])
	}
}

func TestEventQueueHighOverflowAndNilSafe(t *testing.T) {
	var nilQ *EventQueue
	nilQ.Enqueue(func() {})
	nilQ.EnqueueHigh(func() {})
	nilQ.Stop()
	if h, l := nilQ.Drops(); h != 0 || l != 0 {
		t.Fatalf("nil Drops = (%d,%d), want (0,0)", h, l)
	}

	q := NewEventQueue()
	release := make(chan struct{})
	entered := make(chan struct{})
	q.EnqueueHigh(func() {
		close(entered)
		<-release
	})
	<-entered

	for i := 0; i < 300; i++ {
		q.EnqueueHigh(func() {})
	}
	close(release)
	q.Stop()

	highDrops, _ := q.Drops()
	if highDrops == 0 {
		t.Fatal("expected highDrops > 0 after overflowing high-priority queue")
	}
}
