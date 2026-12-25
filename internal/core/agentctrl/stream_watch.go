package agentctrl

import "sync"

type changeWatchHub struct {
	mu     sync.Mutex
	nextID uint64
	subs   map[uint64]chan struct{}
}

func (h *changeWatchHub) subscribe() (<-chan struct{}, func()) {
	ch := make(chan struct{}, 1)
	h.mu.Lock()
	if h.subs == nil {
		h.subs = make(map[uint64]chan struct{})
	}
	h.nextID++
	id := h.nextID
	h.subs[id] = ch
	h.mu.Unlock()

	var once sync.Once
	unsub := func() {
		once.Do(func() {
			h.mu.Lock()
			delete(h.subs, id)
			h.mu.Unlock()
		})
	}
	return ch, unsub
}

func (h *changeWatchHub) notify() {
	h.mu.Lock()
	for _, ch := range h.subs {
		select {
		case ch <- struct{}{}:
		default:
		}
	}
	h.mu.Unlock()
}

// SubscribeChanges registers a lightweight coalesced wake-up channel notified
// whenever a's transcript, permissions, or turn metadata changes (including
// high-frequency streaming text/thinking/tool deltas).
func SubscribeChanges(a *AgentController) (<-chan struct{}, func()) {
	if a == nil {
		ch := make(chan struct{})
		close(ch)
		return ch, func() {}
	}
	return a.transcriptStore.watchers.subscribe()
}
