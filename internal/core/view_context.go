package core

// TabViewRef identifies a (workspace, workspace-tab) currently viewed by an
// attached client in grouped-session independent view mode.
type TabViewRef struct {
	WorkspaceID int
	TabID       int
}

// SetVisibleViews updates the set of (workspace, tab) pairs currently displayed
// across all attached TUI clients in independent-view mode. Passing nil/empty
// reverts visibility gating to the single active workspace & tab.
func (m *WorkspaceManager) SetVisibleViews(views []TabViewRef) {
	if m == nil {
		return
	}
	m.mu.Lock()
	if len(views) == 0 {
		m.visibleViews = nil
	} else {
		m.visibleViews = append(m.visibleViews[:0], views...)
	}
	m.mu.Unlock()
	m.termDrain.NudgeIfStarted()
}

// ActiveViewContext returns the currently selected (workspaceID, tabID).
func (q *WorkspaceQueryService) ActiveViewContext() (wsID, tabID int) {
	if q == nil || q.mgr == nil {
		return 0, 0
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		return 0, 0
	}
	if ws.WorkspaceTab != nil {
		return ws.ID, ws.WorkspaceTab.ID
	}
	return ws.ID, 0
}

// ActiveViewContext returns the currently selected (workspaceID, tabID).
func (m *WorkspaceManager) ActiveViewContext() (wsID, tabID int) {
	return m.Queries().ActiveViewContext()
}

// ViewSnapshot holds a read-only resolved (workspace, tab) context captured
// under m.mu.RLock() so TUI rendering and independent multi-client views never
// mutate shared m.activeWSID/ws.WorkspaceTab or read ws.WorkspaceTab unlocked.
type ViewSnapshot struct {
	WS           *Workspace
	Tab          *WorkspaceTab
	WSID         int
	TabID        int
	Layout       *LayoutNode
	LeafIDs      []int
	ActivePaneID int
	ZoomedPaneID int
	SyncInput    bool
	ActivePane   *Pane
	Floating     *FloatingPane
}

// ViewSnapshotFor resolves (wsID, tabID) read-only under m.mu.RLock(), falling
// back to the manager's active workspace/tab when wsID <= 0 or no longer exists.
func (q *WorkspaceQueryService) ViewSnapshotFor(wsID, tabID int) ViewSnapshot {
	if q == nil || q.mgr == nil {
		return ViewSnapshot{}
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()

	var ws *Workspace
	if wsID > 0 {
		for _, cand := range m.workspaces {
			if cand.ID == wsID {
				ws = cand
				break
			}
		}
	}
	if ws == nil {
		ws = m.activeWorkspaceLocked()
	}
	if ws == nil {
		return ViewSnapshot{}
	}
	var tab *WorkspaceTab
	if tabID > 0 {
		for _, t := range ws.tabs {
			if t.ID == tabID {
				tab = t
				break
			}
		}
	}
	if tab == nil {
		tab = ws.WorkspaceTab
	}
	if tab == nil && len(ws.tabs) > 0 {
		tab = ws.tabs[0]
	}
	var fpCopy *FloatingPane
	if ws.Floating != nil {
		cp := *ws.Floating
		fpCopy = &cp
	}
	snap := ViewSnapshot{
		WS:       ws,
		Tab:      tab,
		WSID:     ws.ID,
		Floating: fpCopy,
	}
	if tab != nil {
		snap.TabID = tab.ID
		snap.Layout = tab.Layout
		snap.LeafIDs = tab.Layout.LeafIDs()
		snap.ActivePaneID = tab.ActivePaneID
		snap.ZoomedPaneID = tab.ZoomedPaneID
		snap.SyncInput = tab.SyncInput
		if p := ws.Panes[tab.ActivePaneID]; p != nil {
			snap.ActivePane = p
		} else {
			for _, id := range snap.LeafIDs {
				if p := ws.Panes[id]; p != nil {
					snap.ActivePane = p
					snap.ActivePaneID = id
					break
				}
			}
		}
	}
	return snap
}

// ViewSnapshotFor resolves (wsID, tabID) read-only under m.mu.RLock().
func (m *WorkspaceManager) ViewSnapshotFor(wsID, tabID int) ViewSnapshot {
	return m.Queries().ViewSnapshotFor(wsID, tabID)
}

// WorkspaceTabsFor returns the tab status strip for wsID, marking activeTabID
// as Active read-only without mutating ws.WorkspaceTab.
func (q *WorkspaceQueryService) WorkspaceTabsFor(wsID, activeTabID int) (int, []WorkspaceTabStatus) {
	if q == nil || q.mgr == nil {
		return 0, nil
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()

	var ws *Workspace
	if wsID > 0 {
		for _, cand := range m.workspaces {
			if cand.ID == wsID {
				ws = cand
				break
			}
		}
	}
	if ws == nil {
		ws = m.activeWorkspaceLocked()
	}
	if ws == nil {
		return 0, nil
	}
	effectiveTab := ws.WorkspaceTab
	if activeTabID > 0 {
		for _, t := range ws.tabs {
			if t.ID == activeTabID {
				effectiveTab = t
				break
			}
		}
	}
	tabs := make([]WorkspaceTabStatus, 0, len(ws.tabs))
	for i, tab := range ws.tabs {
		ts := tabStatusLocked(ws, tab, i)
		ts.Active = tab == effectiveTab
		tabs = append(tabs, ts)
	}
	return ws.ID, tabs
}

// WorkspaceIDAtSlot returns the workspace ID for a 1-based slot index (Alt+1..9)
// read-only without mutating m.activeWSID.
func (q *WorkspaceQueryService) WorkspaceIDAtSlot(slot int) int {
	if q == nil || q.mgr == nil {
		return 0
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	idx := slot - 1
	if idx < 0 || idx >= len(m.workspaces) {
		return 0
	}
	return m.workspaces[idx].ID
}

// LivePaneIDs returns the set of all currently alive pane IDs across every
// workspace (including hidden panes and floating popups) safely under m.mu.RLock().
func (q *WorkspaceQueryService) LivePaneIDs() map[int]struct{} {
	if q == nil || q.mgr == nil {
		return nil
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	live := make(map[int]struct{})
	for _, ws := range m.workspaces {
		for id := range ws.Panes {
			live[id] = struct{}{}
		}
		if ws.Floating != nil && ws.Floating.Pane != nil {
			live[ws.Floating.Pane.ID] = struct{}{}
		}
	}
	return live
}

// isTabVisibleLocked reports whether tab is currently rendered on screen across
// all 4 visibility layers: active workspace (or any client's viewed workspace
// tab in independent-view mode), active workspace tab, non-hidden BSP leaf not
// occluded by zoom, and active terminal sub-tab.
func (m *WorkspaceManager) isTabVisibleLocked(ws *Workspace, p *Pane, tab *TerminalTab) bool {
	if ws == nil || p == nil || tab == nil {
		return false
	}
	if len(m.visibleViews) > 0 {
		matchedWS := false
		matchedTab := false
		for _, v := range m.visibleViews {
			if v.WorkspaceID == ws.ID {
				matchedWS = true
				if p.tab != nil && (v.TabID == 0 || v.TabID == p.tab.ID) {
					matchedTab = true
					break
				}
			}
		}
		if !matchedWS {
			return false
		}
		if ws.Floating != nil && ws.Floating.Pane == p {
			return ws.Floating.Visible && p.ActiveTerminal() == tab
		}
		if !matchedTab || p.tab == nil {
			return false
		}
	} else {
		if ws.ID != m.activeWSID {
			return false
		}
		if ws.Floating != nil && ws.Floating.Pane == p {
			return ws.Floating.Visible && p.ActiveTerminal() == tab
		}
		if p.tab == nil || p.tab != ws.WorkspaceTab {
			return false
		}
	}
	if p.tab.hiddenIndex(p.ID) >= 0 {
		return false
	}
	if p.tab.Layout == nil || p.tab.Layout.FindLeaf(p.ID) == nil {
		return false
	}
	if p.tab.ZoomedPaneID > 0 && p.tab.ZoomedPaneID != p.ID {
		return false
	}
	return p.ActiveTerminal() == tab
}
