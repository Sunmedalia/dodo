package core

import (
	"strings"

	"dodo/internal/core/events"
)

func (m *WorkspaceManager) publishEvent(ev events.Event) {
	if m != nil && m.events != nil {
		if ev.WorkspaceRef == "" && ev.WorkspaceID > 0 {
			ev.WorkspaceRef = WorkspaceRef(ev.WorkspaceID)
		}
		if ev.TabRef == "" && ev.WorkspaceID > 0 && ev.TabID > 0 {
			ev.TabRef = TabRef(ev.WorkspaceID, ev.TabID)
		}
		if ev.PaneRef == "" && ev.WorkspaceID > 0 && ev.TabID > 0 && ev.PaneID > 0 {
			ev.PaneRef = PaneRef(ev.WorkspaceID, ev.TabID, ev.PaneID)
		}
		m.events.Publish(ev)
		if ev.Type == "pane.closed" && ev.PaneUID != "" {
			m.Groups().notifyGroupPaneClosed(ev.PaneUID)
		}
		if ev.Type == "pane.created" && m.inbox != nil {
			// Panes created by this process are owned by it (every new
			// workspace/tab creates its panes through pane.created).
			m.Inbox().NoteOwnedPanes(ev.PaneUID, ev.PaneRef)
		}
		if strings.HasSuffix(ev.Type, ".closed") && m.inbox != nil {
			// Callers often hold m.mu; sweep asynchronously once it is released.
			go m.Inbox().SweepDeadPanes()
		}
	}
}
