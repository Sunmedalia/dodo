package tools

import "sort"

// ToolNames returns sorted-order snapshots of currently active and deferred
// tool names registered in r for capability inspection before execution.
func (r *Registry) ToolNames() (active, deferred []string) {
	if r == nil {
		return nil, nil
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	for _, name := range r.order {
		if r.deferred[name] && !r.activated[name] {
			deferred = append(deferred, name)
		} else {
			active = append(active, name)
		}
	}
	sort.Strings(active)
	sort.Strings(deferred)
	return active, deferred
}
