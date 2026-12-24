package events

import (
	"fmt"
	"sync"
	"testing"
	"time"
)

func TestBusClockAndReplayIsolation(t *testing.T) {
	t.Parallel()
	fixed := time.UnixMilli(1700000123456)
	bus := NewBus(
		WithClock(func() time.Time { return fixed }),
		WithHistoryCapacity(3, 2),
	)

	bus.Publish(Event{Type: "pane.created", PaneID: 1, Detail: "p1"})
	bus.Publish(Event{Type: "pane.output", PaneID: 1, Text: "o1"})
	bus.Publish(Event{Type: "pane.output", PaneID: 1, Text: "o2"})
	bus.Publish(Event{Type: "pane.output", PaneID: 1, Text: "o3"}) // evicts o1 only
	bus.Publish(Event{Type: "pane.closed", PaneID: 2, Detail: "p2"})

	if bus.CurrentSeq() != 5 {
		t.Fatalf("CurrentSeq = %d, want 5", bus.CurrentSeq())
	}

	lifeOnly, _, cancel1 := bus.SubscribeWithReplay(0, 8, 0, true, false)
	defer cancel1()
	if len(lifeOnly) != 2 {
		t.Fatalf("lifeOnly len = %d, want 2: %+v", len(lifeOnly), lifeOnly)
	}
	if lifeOnly[0].Seq != 1 || lifeOnly[1].Seq != 5 {
		t.Fatalf("lifeOnly seqs = [%d %d], want [1 5]", lifeOnly[0].Seq, lifeOnly[1].Seq)
	}
	if lifeOnly[0].TimestampMs != fixed.UnixMilli() {
		t.Fatalf("TimestampMs = %d, want %d", lifeOnly[0].TimestampMs, fixed.UnixMilli())
	}

	withOut, _, cancel2 := bus.SubscribeWithReplay(0, 8, 1, true, true)
	defer cancel2()
	wantSeqs := []uint64{3, 4, 5}
	if len(withOut) != len(wantSeqs) {
		t.Fatalf("withOut len = %d, want %d: %+v", len(withOut), len(wantSeqs), withOut)
	}
	for i, w := range wantSeqs {
		if withOut[i].Seq != w {
			t.Fatalf("withOut[%d].Seq = %d, want %d", i, withOut[i].Seq, w)
		}
	}
}

func TestBusRingWrapAndPaneFilter(t *testing.T) {
	t.Parallel()
	bus := NewBus(WithHistoryCapacity(3, 2))
	for i := 1; i <= 5; i++ {
		bus.Publish(Event{Type: "ws.event", PaneID: i%2 + 1, Detail: fmt.Sprintf("e%d", i)})
	}
	replayed, _, cancel := bus.SubscribeWithReplay(2, 4, 0, true, false)
	defer cancel()
	// Buffer retains seq 3 (pane 2), 4 (pane 1), 5 (pane 2).
	if len(replayed) != 2 || replayed[0].Seq != 3 || replayed[1].Seq != 5 {
		t.Fatalf("filtered replay = %+v, want seqs [3,5]", replayed)
	}
}

func TestBusSlowSubscriberDropsOldest(t *testing.T) {
	t.Parallel()
	bus := NewBus()
	ch, cancel := bus.Subscribe(0, 2)
	defer cancel()

	bus.Publish(Event{Type: "a"})
	bus.Publish(Event{Type: "b"})
	bus.Publish(Event{Type: "c"})

	got1 := <-ch
	got2 := <-ch
	if got1.Type != "b" || got2.Type != "c" {
		t.Fatalf("got [%s, %s], want [b, c]", got1.Type, got2.Type)
	}
}

func TestBusConcurrentPublishSubscribe(t *testing.T) {
	t.Parallel()
	bus := NewBus(WithHistoryCapacity(64, 32))
	var wg sync.WaitGroup
	for s := 0; s < 4; s++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			_, ch, cancel := bus.SubscribeWithReplay(id%2, 16, 0, true, id%2 == 0)
			defer cancel()
			for i := 0; i < 40; i++ {
				select {
				case <-ch:
				default:
				}
			}
		}(s)
	}
	for p := 0; p < 4; p++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for i := 0; i < 50; i++ {
				typ := "pane.lifecycle"
				if i%2 == 0 {
					typ = "pane.output"
				}
				bus.Publish(Event{Type: typ, PaneID: id%2 + 1})
			}
		}(p)
	}
	wg.Wait()
	if bus.CurrentSeq() != 200 {
		t.Fatalf("CurrentSeq = %d, want 200", bus.CurrentSeq())
	}
}
