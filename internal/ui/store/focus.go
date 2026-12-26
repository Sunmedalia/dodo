package store

import "dodo/internal/appport"

// FocusPane shifts client-local focus to uid (switching local workspace/tab if needed)
// without affecting other attached clients.
func (s *ClientStore) FocusPane(uid string) bool {
	if s == nil || uid == "" {
		return false
	}
	if p := s.PaneByUID(uid); p != nil {
		if p.Collapsed {
			return false
		}
		if s.FocusedPaneUID != "" && s.FocusedPaneUID != uid {
			s.LastFocusedPaneUID = s.FocusedPaneUID
		}
		if p.WorkspaceID > 0 && p.WorkspaceID != s.FocusedWorkspaceID {
			s.FocusedWorkspaceID = p.WorkspaceID
			s.LocalZoomPaneUID = ""
			s.LocalZoomExplicit = false
		}
		if p.TabID > 0 && p.TabID != s.FocusedTabID {
			s.FocusedTabID = p.TabID
			s.LocalZoomPaneUID = ""
			s.LocalZoomExplicit = false
		}
		// Focusing a different tiled pane in the same tab unzooms locally so the
		// newly focused pane becomes visible and subscribed.
		if s.LocalZoomPaneUID != "" && s.LocalZoomPaneUID != uid {
			s.LocalZoomPaneUID = ""
			s.LocalZoomExplicit = true
		}
		s.FocusedPaneUID = uid
		return true
	}
	for i := range s.Snapshot.Workspaces {
		ws := &s.Snapshot.Workspaces[i]
		if ws.Floating != nil && ws.Floating.Visible && s.visibleFloatingPaneUID(ws) == uid {
			if s.FocusedPaneUID != "" && s.FocusedPaneUID != uid {
				s.LastFocusedPaneUID = s.FocusedPaneUID
			}
			if ws.ID != s.FocusedWorkspaceID {
				s.FocusedWorkspaceID = ws.ID
				s.FocusedTabID = defaultTabID(ws)
				s.LocalZoomPaneUID = ""
			}
			s.FocusedPaneUID = uid
			return true
		}
	}
	return false
}

// FocusWorkspace switches client-local focus to wsID and selects a valid tab and pane within it.
func (s *ClientStore) FocusWorkspace(wsID int) bool {
	if s == nil || wsID <= 0 {
		return false
	}
	ws := s.workspaceByID(wsID)
	if ws == nil {
		return false
	}
	prevPane := s.FocusedPaneUID
	if s.FocusedWorkspaceID != ws.ID {
		s.LocalZoomPaneUID = ""
		s.LocalZoomExplicit = false
	}
	s.FocusedWorkspaceID = ws.ID
	s.FocusedTabID = defaultTabID(ws)

	nextPane := s.selectPaneInWorkspaceTab(ws, s.ActiveTab())
	if prevPane != "" && prevPane != nextPane && s.PaneByUID(prevPane) != nil {
		s.LastFocusedPaneUID = prevPane
	}
	s.FocusedPaneUID = nextPane
	return true
}

// FocusWorkspaceTab switches client-local focus explicitly to (wsID, tabID)
// so per-workspace tab ID collisions never resolve to the wrong workspace.
func (s *ClientStore) FocusWorkspaceTab(wsID, tabID int) bool {
	if s == nil || wsID <= 0 || tabID <= 0 {
		return false
	}
	ws := s.workspaceByID(wsID)
	if ws == nil {
		return false
	}
	var targetTab *appport.TabInfo
	for i := range ws.Tabs {
		if ws.Tabs[i].ID == tabID {
			cp := ws.Tabs[i]
			targetTab = &cp
			break
		}
	}
	if targetTab == nil {
		return false
	}
	prevPane := s.FocusedPaneUID
	if s.FocusedWorkspaceID != ws.ID || s.FocusedTabID != targetTab.ID {
		s.LocalZoomPaneUID = ""
		s.LocalZoomExplicit = false
	}
	s.FocusedWorkspaceID = ws.ID
	s.FocusedTabID = targetTab.ID

	nextPane := s.FocusedPaneUID
	if !s.isPaneValidInTab(nextPane, ws, targetTab) {
		nextPane = s.selectPaneInWorkspaceTab(ws, targetTab)
	}
	if prevPane != "" && prevPane != nextPane && s.PaneByUID(prevPane) != nil {
		s.LastFocusedPaneUID = prevPane
	}
	s.FocusedPaneUID = nextPane
	return true
}

// FocusTab switches client-local focus to tabID (searching the active workspace first,
// then all workspaces) and selects a valid pane within that tab.
func (s *ClientStore) FocusTab(tabID int) bool {
	if s == nil || tabID <= 0 {
		return false
	}
	var targetWS *appport.WorkspaceInfo
	var targetTab *appport.TabInfo
	if ws := s.ActiveWorkspace(); ws != nil {
		for i := range ws.Tabs {
			if ws.Tabs[i].ID == tabID {
				targetWS = ws
				cp := ws.Tabs[i]
				targetTab = &cp
				break
			}
		}
	}
	if targetTab == nil {
		for i := range s.Snapshot.Workspaces {
			ws := &s.Snapshot.Workspaces[i]
			for j := range ws.Tabs {
				if ws.Tabs[j].ID == tabID {
					wsCopy := *ws
					tabCopy := ws.Tabs[j]
					targetWS = &wsCopy
					targetTab = &tabCopy
					break
				}
			}
			if targetTab != nil {
				break
			}
		}
	}
	if targetWS == nil || targetTab == nil {
		return false
	}

	prevPane := s.FocusedPaneUID
	if s.FocusedWorkspaceID != targetWS.ID || s.FocusedTabID != targetTab.ID {
		s.LocalZoomPaneUID = ""
		s.LocalZoomExplicit = false
	}
	s.FocusedWorkspaceID = targetWS.ID
	s.FocusedTabID = targetTab.ID

	nextPane := s.FocusedPaneUID
	if !s.isPaneValidInTab(nextPane, targetWS, targetTab) {
		nextPane = s.selectPaneInWorkspaceTab(targetWS, targetTab)
	}
	if prevPane != "" && prevPane != nextPane && s.PaneByUID(prevPane) != nil {
		s.LastFocusedPaneUID = prevPane
	}
	s.FocusedPaneUID = nextPane
	return true
}

func (s *ClientStore) reconcileWorkspaceAndTab() {
	if len(s.Snapshot.Workspaces) == 0 {
		s.FocusedWorkspaceID = 0
		s.FocusedTabID = 0
		return
	}
	ws := s.workspaceByID(s.FocusedWorkspaceID)
	if ws == nil {
		ws = s.workspaceByID(s.Snapshot.ActiveWorkspaceID)
	}
	if ws == nil {
		for i := range s.Snapshot.Workspaces {
			if s.Snapshot.Workspaces[i].Active {
				cp := s.Snapshot.Workspaces[i]
				ws = &cp
				break
			}
		}
	}
	if ws == nil {
		cp := s.Snapshot.Workspaces[0]
		ws = &cp
	}
	s.FocusedWorkspaceID = ws.ID

	if len(ws.Tabs) == 0 {
		s.FocusedTabID = ws.ActiveTabID
		return
	}
	if s.FocusedTabID > 0 {
		for i := range ws.Tabs {
			if ws.Tabs[i].ID == s.FocusedTabID {
				return
			}
		}
	}
	s.FocusedTabID = defaultTabID(ws)
}

func (s *ClientStore) reconcileLocalZoom() {
	if s.LocalZoomPaneUID == "" {
		return
	}
	ws := s.ActiveWorkspace()
	if ws == nil {
		s.LocalZoomPaneUID = ""
		return
	}
	tiled := s.activeTabTiledUIDs(ws, s.ActiveTab())
	for _, uid := range tiled {
		if uid == s.LocalZoomPaneUID {
			return
		}
	}
	s.LocalZoomPaneUID = ""
}

func (s *ClientStore) reconcileFocusedPane(prevFocused string) {
	ws := s.ActiveWorkspace()
	tab := s.ActiveTab()

	if s.isPaneValidInTab(s.FocusedPaneUID, ws, tab) {
		if s.LastFocusedPaneUID == s.FocusedPaneUID || (s.LastFocusedPaneUID != "" && s.PaneByUID(s.LastFocusedPaneUID) == nil) {
			s.LastFocusedPaneUID = ""
		}
		return
	}

	next := ""
	if s.LastFocusedPaneUID != "" && s.isPaneValidInTab(s.LastFocusedPaneUID, ws, tab) {
		next = s.LastFocusedPaneUID
	}
	if next == "" {
		next = s.selectPaneInWorkspaceTab(ws, tab)
	}
	if next == "" {
		for _, p := range s.Snapshot.Panes {
			if !p.Collapsed && p.UID != "" {
				next = p.UID
				if p.WorkspaceID > 0 {
					s.FocusedWorkspaceID = p.WorkspaceID
				}
				if p.TabID > 0 {
					s.FocusedTabID = p.TabID
				}
				break
			}
		}
	}

	s.FocusedPaneUID = next
	if prevFocused != "" && prevFocused != next && s.PaneByUID(prevFocused) != nil {
		s.LastFocusedPaneUID = prevFocused
	}
	if s.LastFocusedPaneUID == s.FocusedPaneUID || (s.LastFocusedPaneUID != "" && s.PaneByUID(s.LastFocusedPaneUID) == nil) {
		s.LastFocusedPaneUID = ""
	}
}

func (s *ClientStore) isPaneValidInTab(uid string, ws *appport.WorkspaceInfo, tab *appport.TabInfo) bool {
	if uid == "" || ws == nil {
		return false
	}
	if s.visibleFloatingPaneUID(ws) == uid {
		return true
	}
	p := s.PaneByUID(uid)
	if p == nil || p.Collapsed {
		return false
	}
	if p.WorkspaceID > 0 && p.WorkspaceID != ws.ID {
		return false
	}
	if tab != nil && tab.ID > 0 && p.TabID > 0 && p.TabID != tab.ID {
		return false
	}
	// If the tab defines an explicit BSP layout, ensure the pane is actually present in it.
	if tab != nil && tab.Layout != nil {
		for _, tiledUID := range s.activeTabTiledUIDs(ws, tab) {
			if tiledUID == uid {
				return true
			}
		}
		return false
	}
	return true
}

func (s *ClientStore) selectPaneInWorkspaceTab(ws *appport.WorkspaceInfo, tab *appport.TabInfo) string {
	if ws == nil {
		return ""
	}
	if tab != nil && tab.ActivePaneID > 0 {
		if p := s.PaneByID(tab.ActivePaneID); p != nil && s.isPaneValidInTab(p.UID, ws, tab) {
			return p.UID
		}
	}
	if tiled := s.activeTabTiledUIDs(ws, tab); len(tiled) > 0 {
		return tiled[0]
	}
	if ws.ActivePaneUID != "" && s.isPaneValidInTab(ws.ActivePaneUID, ws, tab) {
		return ws.ActivePaneUID
	}
	if s.Snapshot.ActivePaneUID != "" && s.isPaneValidInTab(s.Snapshot.ActivePaneUID, ws, tab) {
		return s.Snapshot.ActivePaneUID
	}
	if popupUID := s.visibleFloatingPaneUID(ws); popupUID != "" {
		return popupUID
	}
	for _, p := range s.Snapshot.Panes {
		if !p.Collapsed && p.WorkspaceID == ws.ID && p.UID != "" {
			if tab == nil || tab.ID == 0 || p.TabID == 0 || p.TabID == tab.ID {
				return p.UID
			}
		}
	}
	return ""
}

func defaultTabID(ws *appport.WorkspaceInfo) int {
	if ws == nil || len(ws.Tabs) == 0 {
		return 0
	}
	if ws.ActiveTabID > 0 {
		for i := range ws.Tabs {
			if ws.Tabs[i].ID == ws.ActiveTabID {
				return ws.Tabs[i].ID
			}
		}
	}
	for i := range ws.Tabs {
		if ws.Tabs[i].Active {
			return ws.Tabs[i].ID
		}
	}
	return ws.Tabs[0].ID
}
