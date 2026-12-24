package core

// LayoutCommandService exposes purpose-segregated pane layout, visibility,
// focus, split, zoom, and popup commands backed by WorkspaceManager.
// It carries zero transport or UI dependencies.
type LayoutCommandService struct {
	m *WorkspaceManager
}

// Layouts returns the pane layout command service for this WorkspaceManager.
func (m *WorkspaceManager) Layouts() *LayoutCommandService {
	if m == nil {
		return nil
	}
	return &LayoutCommandService{m: m}
}

func (s *LayoutCommandService) HidePane(paneID int) error {
	return s.m.HidePane(paneID)
}

func (s *LayoutCommandService) HideActivePaneIn(wsID, tabID int) error {
	return s.m.HideActivePaneIn(wsID, tabID)
}

func (s *LayoutCommandService) RestorePane(paneID int) bool {
	return s.m.RestorePane(paneID)
}

func (s *LayoutCommandService) RestorePaneInTab(paneID int) bool {
	return s.m.RestorePaneInTab(paneID)
}

func (s *LayoutCommandService) ClosePane(paneID int) error {
	return s.m.ClosePane(paneID)
}

func (s *LayoutCommandService) FocusPane(paneID int) bool {
	return s.m.FocusPane(paneID)
}

func (s *LayoutCommandService) FocusPaneInTab(paneID int) bool {
	return s.m.FocusPaneInTab(paneID)
}

func (s *LayoutCommandService) FocusPaneByIDIn(paneID int, mutateGlobal, zoom bool) (*Workspace, int, *Pane) {
	return s.m.FocusPaneByIDIn(paneID, mutateGlobal, zoom)
}

func (s *LayoutCommandService) FocusKindIn(wsID, tabID int, kind PaneKind, compact ...bool) *Pane {
	return s.m.FocusKindIn(wsID, tabID, kind, compact...)
}

func (s *LayoutCommandService) TogglePaneIn(wsID, tabID int, kind PaneKind, compact ...bool) *Pane {
	return s.m.TogglePaneIn(wsID, tabID, kind, compact...)
}

func (s *LayoutCommandService) TogglePaneVisibilityIn(wsID, tabID int, kind PaneKind, compact ...bool) *Pane {
	return s.m.TogglePaneVisibilityIn(wsID, tabID, kind, compact...)
}

func (s *LayoutCommandService) ToggleZoomIn(wsID, tabID int) bool {
	return s.m.ToggleZoomIn(wsID, tabID)
}

func (s *LayoutCommandService) NavigateIn(wsID, tabID int, dir NavDir, canvas Rect) bool {
	return s.m.NavigateIn(wsID, tabID, dir, canvas)
}

func (s *LayoutCommandService) ResizeActiveIn(wsID, tabID int, dir NavDir, delta float64) bool {
	return s.m.ResizeActiveIn(wsID, tabID, dir, delta)
}

func (s *LayoutCommandService) SplitActiveIn(wsID, tabID int, axis SplitAxis, kind PaneKind) (*Pane, error) {
	return s.m.SplitActiveIn(wsID, tabID, axis, kind)
}

func (s *LayoutCommandService) ApplyLayoutPresetIn(wsID, tabID int, preset LayoutPreset) error {
	return s.m.ApplyLayoutPresetIn(wsID, tabID, preset)
}

func (s *LayoutCommandService) BalanceLayoutIn(wsID, tabID int) bool {
	return s.m.BalanceLayoutIn(wsID, tabID)
}

func (s *LayoutCommandService) SwapActivePaneCycleIn(wsID, tabID int, delta int) bool {
	return s.m.SwapActivePaneCycleIn(wsID, tabID, delta)
}

func (s *LayoutCommandService) SwapPanes(paneAID, paneBID int) error {
	return s.m.SwapPanes(paneAID, paneBID)
}

func (s *LayoutCommandService) BreakPaneIn(paneID int, tabTitle string, activateGlobal bool) (*WorkspaceTab, error) {
	return s.m.BreakPaneIn(paneID, tabTitle, activateGlobal)
}

func (s *LayoutCommandService) JoinPaneIn(srcPaneID, dstPaneID int, axis SplitAxis, ratio float64, before bool, activateGlobal bool) (int, error) {
	return s.m.JoinPaneIn(srcPaneID, dstPaneID, axis, ratio, before, activateGlobal)
}

func (s *LayoutCommandService) MovePaneToRootSplitIn(srcPaneID, dstWSID, dstTabID int, axis SplitAxis, ratio float64, before bool, activateGlobal bool) (int, error) {
	return s.m.MovePaneToRootSplitIn(srcPaneID, dstWSID, dstTabID, axis, ratio, before, activateGlobal)
}

func (s *LayoutCommandService) MergeTabIntoPaneIn(wsID, srcTabID, dstTabID, dstPaneID int, axis SplitAxis, ratio float64, before bool, activateGlobal bool) (int, error) {
	return s.m.MergeTabIntoPaneIn(wsID, srcTabID, dstTabID, dstPaneID, axis, ratio, before, activateGlobal)
}

func (s *LayoutCommandService) ToggleSyncInputIn(wsID, tabID int) bool {
	return s.m.ToggleSyncInputIn(wsID, tabID)
}

func (s *LayoutCommandService) OpenOrTogglePopup(opts PopupOptions) (*FloatingPane, error) {
	return s.m.OpenOrTogglePopup(opts)
}

func (s *LayoutCommandService) HidePopup(wsID int) bool {
	return s.m.HidePopup(wsID)
}

func (s *LayoutCommandService) ClosePopup(wsID int) bool {
	return s.m.ClosePopup(wsID)
}
