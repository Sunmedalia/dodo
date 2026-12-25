package runtime

import (
	"context"
	"sort"
	"sync"
)

type activeSub struct {
	gen    uint64
	cancel context.CancelFunc
}

// SubManager reconciles keyed background subscriptions returned by Model.Subs().
// Sync and StopAll must be invoked from the UI goroutine; subscription goroutines
// are tracked via WaitGroup so StopAll guarantees zero goroutine leaks on shutdown.
// If a subscription exits on its own, its active slot is automatically cleared so
// subsequent Sync calls can re-establish it when still requested.
type SubManager struct {
	parentCtx context.Context
	deliver   func(subCtx context.Context, msg Msg)
	onPanic   func(r any)
	mu        sync.Mutex
	nextGen   uint64
	active    map[string]activeSub
	wg        sync.WaitGroup
}

// NewSubManager constructs a SubManager bound to parentCtx and a message delivery callback.
func NewSubManager(parentCtx context.Context, deliver func(subCtx context.Context, msg Msg)) *SubManager {
	if parentCtx == nil {
		parentCtx = context.Background()
	}
	return &SubManager{
		parentCtx: parentCtx,
		deliver:   deliver,
		active:    make(map[string]activeSub),
	}
}

// SetPanicHandler registers a callback invoked if a subscription goroutine panics.
func (m *SubManager) SetPanicHandler(fn func(r any)) {
	if m == nil {
		return
	}
	m.mu.Lock()
	m.onPanic = fn
	m.mu.Unlock()
}

// Sync reconciles active subscriptions against next:
//   - Keys missing from next (or mapped to nil) are canceled and removed.
//   - New non-nil keys (or keys whose previous goroutine exited) are started with a dedicated child context.
//   - Existing running keys remain uninterrupted.
func (m *SubManager) Sync(next SubSet) {
	if m == nil {
		return
	}
	m.mu.Lock()
	// Cancel removed or nilled subscriptions.
	for key, entry := range m.active {
		if fn, ok := next[key]; !ok || fn == nil {
			entry.cancel()
			delete(m.active, key)
		}
	}
	// Start newly added subscriptions (unless parent is already canceled).
	if m.parentCtx.Err() != nil {
		m.mu.Unlock()
		return
	}
	for key, fn := range next {
		if fn == nil {
			continue
		}
		if _, exists := m.active[key]; exists {
			continue
		}
		subCtx, cancel := context.WithCancel(m.parentCtx)
		m.nextGen++
		gen := m.nextGen
		m.active[key] = activeSub{gen: gen, cancel: cancel}
		subKey := key
		subFn := fn
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			defer cancel()
			defer func() {
				m.mu.Lock()
				if cur, ok := m.active[subKey]; ok && cur.gen == gen {
					delete(m.active, subKey)
				}
				panicHandler := m.onPanic
				m.mu.Unlock()
				if r := recover(); r != nil && panicHandler != nil {
					panicHandler(r)
				}
			}()
			send := func(msg Msg) {
				if msg == nil || subCtx.Err() != nil || m.deliver == nil {
					return
				}
				m.deliver(subCtx, msg)
			}
			subFn(subCtx, send)
		}()
	}
	m.mu.Unlock()
}

// StopAll cancels all remaining subscriptions and blocks until every started
// subscription goroutine (including previously removed ones) has exited.
func (m *SubManager) StopAll() {
	if m == nil {
		return
	}
	m.mu.Lock()
	for key, entry := range m.active {
		entry.cancel()
		delete(m.active, key)
	}
	m.mu.Unlock()
	m.wg.Wait()
}

// ActiveKeys returns the sorted list of currently active subscription keys.
func (m *SubManager) ActiveKeys() []string {
	if m == nil {
		return nil
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.active) == 0 {
		return nil
	}
	keys := make([]string, 0, len(m.active))
	for k := range m.active {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

// ActiveCount returns the number of active subscription keys.
func (m *SubManager) ActiveCount() int {
	if m == nil {
		return 0
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.active)
}
