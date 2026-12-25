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
