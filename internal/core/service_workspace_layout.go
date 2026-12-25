package core

import "errors"

var errLayoutUnavailable = errors.New("workspace layout manager unavailable")

// LayoutCommandService owns pane layout, visibility, focus, split, zoom,
// drag-drop rearrangement, and popup command logic backed by WorkspaceManager's
// underlying workspace/pane state. It carries zero transport or UI dependencies.
type LayoutCommandService struct {
	m *WorkspaceManager
}

// Layouts returns the pane layout command service owned by this WorkspaceManager.
func (m *WorkspaceManager) Layouts() *LayoutCommandService {
	if m == nil {
		return nil
	}
	if m.layoutSvc == nil {
		return &LayoutCommandService{m: m}
	}
	return m.layoutSvc
}

func (s *LayoutCommandService) ClosePane(paneID int) error {
	if s == nil || s.m == nil {
		return errLayoutUnavailable
	}
	return s.m.ClosePane(paneID)
}

func (s *LayoutCommandService) FocusPane(paneID int) bool {
	if s == nil || s.m == nil {
		return false
	}
	return s.m.FocusPane(paneID)
}

// FocusPaneByID switches to the workspace & tab containing paneID and focuses it.
func (s *LayoutCommandService) FocusPaneByID(paneID int) (*Workspace, *Pane) {
	if s == nil || s.m == nil || paneID <= 0 {
		return nil, nil
	}
	m := s.m
	m.mu.Lock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			m.focusPaneLocked(ws, p)
			if p.tab != nil {
				p.tab.ZoomedPaneID = 0
			}
			m.mu.Unlock()
			m.emitChange()
			return ws, p
		}
	}
	m.mu.Unlock()
	return nil, nil
}

func (s *LayoutCommandService) OpenOrTogglePopup(opts PopupOptions) (*FloatingPane, error) {
	if s == nil || s.m == nil {
		return nil, errLayoutUnavailable
	}
	return s.m.OpenOrTogglePopup(opts)
}

func (s *LayoutCommandService) HidePopup(wsID int) bool {
	if s == nil || s.m == nil {
		return false
	}
	return s.m.HidePopup(wsID)
}

func (s *LayoutCommandService) ClosePopup(wsID int) bool {
	if s == nil || s.m == nil {
		return false
	}
	return s.m.ClosePopup(wsID)
}

// SetPaneRect updates a pane's cached layout rect under WorkspaceManager.mu so
// concurrent RPC readers (e.g. mux list / target resolution) never race UI frames.
func (s *LayoutCommandService) SetPaneRect(wsID, paneID int, rect Rect) {
	if s == nil || s.m == nil || paneID <= 0 {
		return
	}
	m := s.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.findPaneLocked(wsID, paneID); p != nil {
		p.Rect = rect
	}
}

// SetPaneBodyRect updates a pane's cached body rect under WorkspaceManager.mu.
func (s *LayoutCommandService) SetPaneBodyRect(wsID, paneID int, rect Rect) {
	if s == nil || s.m == nil || paneID <= 0 {
		return
	}
	m := s.m
	m.mu.Lock()
	defer m.mu.Unlock()
	if p := m.findPaneLocked(wsID, paneID); p != nil {
		p.BodyRect = rect
	}
}

// ClearHiddenPaneRects zeroes cached Rect/BodyRect for panes in wsID not in
// visible under WorkspaceManager.mu.
func (s *LayoutCommandService) ClearHiddenPaneRects(wsID int, visible map[int]Rect) {
	if s == nil || s.m == nil {
		return
	}
	m := s.m
	m.mu.Lock()
	defer m.mu.Unlock()
	ws := m.workspaceByIDOrActiveLocked(wsID)
	if ws == nil {
		return
	}
	for id, p := range ws.Panes {
		if p == nil {
			continue
		}
		if _, ok := visible[id]; !ok {
			p.Rect = Rect{}
			p.BodyRect = Rect{}
		}
	}
}

func (m *WorkspaceManager) findPaneLocked(wsID, paneID int) *Pane {
	if ws := m.workspaceByIDOrActiveLocked(wsID); ws != nil {
		if p := ws.Panes[paneID]; p != nil {
			return p
		}
		if ws.Floating != nil && ws.Floating.Pane != nil && ws.Floating.Pane.ID == paneID {
			return ws.Floating.Pane
		}
	}
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			return p
		}
		if ws.Floating != nil && ws.Floating.Pane != nil && ws.Floating.Pane.ID == paneID {
			return ws.Floating.Pane
		}
	}
	return nil
}

// --- Thin public compatibility entrypoints on WorkspaceManager ---

func (m *WorkspaceManager) HidePane(paneID int) error {
	return m.Layouts().HidePane(paneID)
}

func (m *WorkspaceManager) TogglePane(kind PaneKind) *Pane {
	return m.Layouts().TogglePane(kind)
}

func (m *WorkspaceManager) FocusKind(kind PaneKind) *Pane {
	return m.Layouts().FocusKind(kind)
}

func (m *WorkspaceManager) FocusPaneInTab(paneID int) bool {
	return m.Layouts().FocusPaneInTab(paneID)
}

func (m *WorkspaceManager) SplitActiveIn(wsID, tabID int, axis SplitAxis, kind PaneKind) (*Pane, error) {
	return m.Layouts().SplitActiveIn(wsID, tabID, axis, kind)
}

func (m *WorkspaceManager) ToggleSyncInput() bool {
	return m.Layouts().ToggleSyncInputIn(0, 0)
}
