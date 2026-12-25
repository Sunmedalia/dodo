package core

import "dodo/internal/core/termctrl"

// termEventQueue aliases termctrl.EventQueue for internal/core compatibility.
type termEventQueue = termctrl.EventQueue

func newTermEventQueue() *termEventQueue {
	return termctrl.NewEventQueue()
}

// TermEventDrops returns the counts of dropped high- and low-priority terminal events.
func (m *WorkspaceManager) TermEventDrops() (high, low uint64) {
	if m == nil {
		return 0, 0
	}
	return m.termEvents.Drops()
}
