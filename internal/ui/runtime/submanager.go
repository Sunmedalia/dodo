package runtime

import (
	"context"
	"sort"
	"sync"
)

type activeSub struct {
	cancel context.CancelFunc
}

// SubManager reconciles keyed background subscriptions returned by Model.Subs().
// Sync and StopAll must be invoked from the UI goroutine; subscription goroutines
// are tracked via WaitGroup so StopAll guarantees zero goroutine leaks on shutdown.
type SubManager struct {
	parentCtx context.Context
	deliver   func(subCtx context.Context, msg Msg)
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

// Sync reconciles active subscriptions against next:
//   - Keys missing from next (or mapped to nil) are canceled and removed.
//   - New non-nil keys are started with a dedicated child context.
//   - Existing unchanged keys remain running uninterrupted.
func (m *SubManager) Sync(next SubSet) {
	if m == nil {
		return
	}
	// Cancel removed or nilled subscriptions.
	for key, entry := range m.active {
		if fn, ok := next[key]; !ok || fn == nil {
			entry.cancel()
			delete(m.active, key)
		}
	}
	// Start newly added subscriptions (unless parent is already canceled).
	if m.parentCtx.Err() != nil {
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
		m.active[key] = activeSub{cancel: cancel}
		subFn := fn
		m.wg.Add(1)
		go func() {
			defer m.wg.Done()
			defer cancel()
			send := func(msg Msg) {
				if msg == nil || subCtx.Err() != nil || m.deliver == nil {
					return
				}
				m.deliver(subCtx, msg)
			}
			subFn(subCtx, send)
		}()
	}
}

// StopAll cancels all remaining subscriptions and blocks until every started
// subscription goroutine (including previously removed ones) has exited.
func (m *SubManager) StopAll() {
	if m == nil {
		return
	}
	for key, entry := range m.active {
		entry.cancel()
		delete(m.active, key)
	}
	m.wg.Wait()
}

// ActiveKeys returns the sorted list of currently active subscription keys.
func (m *SubManager) ActiveKeys() []string {
	if m == nil || len(m.active) == 0 {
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
	return len(m.active)
}
