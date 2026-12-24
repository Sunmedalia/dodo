package core

// PaneDisplaySummary is an immutable display snapshot of one pane and its
// owning workspace, suitable for TUI chrome, toolbars, and readonly tests.
type PaneDisplaySummary struct {
	WorkspaceID    int
	WorkspaceTitle string
	WorkspaceRoot  string
	Branch         string
	PaneID         int
	PaneUID        string
	PaneRef        string
	Kind           PaneKind
	CustomTitle    string
	Busy           bool
	CanClose       bool
	CanHide        bool
}

// BranchDisplaySummary is an immutable display snapshot of a workspace's Git branch metadata.
type BranchDisplaySummary struct {
	WorkspaceID int
	Title       string
	Root        string
	Branch      string
	IsWorktree  bool
	BaseRef     string
}

// WorkspaceQueryService exposes cohesive, lock-safe readonly queries over
// workspace, tab, pane, and branch state without leaking daemon transport DTOs.
type WorkspaceQueryService struct {
	mgr *WorkspaceManager
}

// Queries returns the readonly WorkspaceQueryService bound to this WorkspaceManager.
func (m *WorkspaceManager) Queries() *WorkspaceQueryService {
	if m == nil {
		return nil
	}
	return &WorkspaceQueryService{mgr: m}
}

func (q *WorkspaceQueryService) Root() string {
	if q == nil || q.mgr == nil {
		return ""
	}
	return q.mgr.Root()
}

func (q *WorkspaceQueryService) WorkspaceStatuses() []WorkspaceStatus {
	if q == nil || q.mgr == nil {
		return nil
	}
	return q.mgr.WorkspaceStatuses()
}

func (q *WorkspaceQueryService) WorkspaceTabs() (int, []WorkspaceTabStatus) {
	if q == nil || q.mgr == nil {
		return 0, nil
	}
	return q.mgr.WorkspaceTabs()
}

func (q *WorkspaceQueryService) WorkspaceTabsFor(wsID, activeTabID int) (int, []WorkspaceTabStatus) {
	if q == nil || q.mgr == nil {
		return 0, nil
	}
	return q.mgr.WorkspaceTabsFor(wsID, activeTabID)
}

func (q *WorkspaceQueryService) ActiveWorkspaceTabID() (int, int) {
	if q == nil || q.mgr == nil {
		return 0, 0
	}
	return q.mgr.ActiveWorkspaceTabID()
}

func (q *WorkspaceQueryService) WorkspaceBranch(ws *Workspace) string {
	if q == nil || q.mgr == nil {
		return ""
	}
	return q.mgr.WorkspaceBranch(ws)
}

func (q *WorkspaceQueryService) ViewSnapshotFor(wsID, tabID int) ViewSnapshot {
	if q == nil || q.mgr == nil {
		return ViewSnapshot{}
	}
	return q.mgr.ViewSnapshotFor(wsID, tabID)
}

func (q *WorkspaceQueryService) WorkspacePane(ws *Workspace, id int) *Pane {
	if q == nil || q.mgr == nil {
		return nil
	}
	return q.mgr.WorkspacePane(ws, id)
}

func (q *WorkspaceQueryService) ActiveWorkspace() *Workspace {
	if q == nil || q.mgr == nil {
		return nil
	}
	return q.mgr.ActiveWorkspace()
}

func (q *WorkspaceQueryService) Workspaces() []*Workspace {
	if q == nil || q.mgr == nil {
		return nil
	}
	return q.mgr.Workspaces()
}

func (q *WorkspaceQueryService) WorkerPaneID(uid string) int {
	if q == nil || q.mgr == nil {
		return 0
	}
	return q.mgr.WorkerPaneID(uid)
}

func (q *WorkspaceQueryService) PaneRefByID(paneID int) string {
	if q == nil || q.mgr == nil {
		return ""
	}
	return q.mgr.PaneRefByID(paneID)
}

func (q *WorkspaceQueryService) PaneCustomTitle(paneID int) string {
	if q == nil || q.mgr == nil {
		return ""
	}
	return q.mgr.PaneCustomTitle(paneID)
}

func (q *WorkspaceQueryService) PaneReferences() map[int]*Pane {
	if q == nil || q.mgr == nil {
		return nil
	}
	return q.mgr.PaneReferences()
}

func (q *WorkspaceQueryService) WorkspacePaneReferences(ws *Workspace) map[int]*Pane {
	if q == nil || q.mgr == nil {
		return nil
	}
	return q.mgr.WorkspacePaneReferences(ws)
}

func (q *WorkspaceQueryService) CanClosePane(paneID int) bool {
	if q == nil || q.mgr == nil {
		return false
	}
	return q.mgr.CanClosePane(paneID)
}

func (q *WorkspaceQueryService) CanHidePane(paneID int) bool {
	if q == nil || q.mgr == nil {
		return false
	}
	return q.mgr.CanHidePane(paneID)
}

func (q *WorkspaceQueryService) CanCloseWorkspaceTab(wsID, tabID int) bool {
	if q == nil || q.mgr == nil {
		return false
	}
	return q.mgr.CanCloseWorkspaceTab(wsID, tabID)
}

func (q *WorkspaceQueryService) PaneBusy(paneID int) bool {
	if q == nil || q.mgr == nil {
		return false
	}
	return q.mgr.PaneBusy(paneID)
}

func (q *WorkspaceQueryService) TabActivity(wsID, tabID int) bool {
	if q == nil || q.mgr == nil {
		return false
	}
	return q.mgr.TabActivity(wsID, tabID)
}

func (q *WorkspaceQueryService) GlobalStats() GlobalStats {
	if q == nil || q.mgr == nil {
		return GlobalStats{}
	}
	return q.mgr.GlobalStats()
}

func (q *WorkspaceQueryService) StructuralRevision() uint64 {
	if q == nil || q.mgr == nil {
		return 0
	}
	return q.mgr.StructuralRevision()
}

func (q *WorkspaceQueryService) WorkspaceActivity(workspaceID int) bool {
	if q == nil || q.mgr == nil {
		return false
	}
	return q.mgr.WorkspaceActivity(workspaceID)
}

func (q *WorkspaceQueryService) ActiveViewContext() (wsID, tabID int) {
	if q == nil || q.mgr == nil {
		return 0, 0
	}
	return q.mgr.ActiveViewContext()
}

func (q *WorkspaceQueryService) WorkspaceIDAtSlot(slot int) int {
	if q == nil || q.mgr == nil {
		return 0
	}
	return q.mgr.WorkspaceIDAtSlot(slot)
}

func (q *WorkspaceQueryService) LivePaneIDs() map[int]struct{} {
	if q == nil || q.mgr == nil {
		return nil
	}
	return q.mgr.LivePaneIDs()
}

func (q *WorkspaceQueryService) PaneDisplayTitle(paneID int) string {
	if q == nil || q.mgr == nil {
		return ""
	}
	return q.mgr.PaneDisplayTitle(paneID)
}

func (q *WorkspaceQueryService) PaneStateFor(wsID, tabID int, kind PaneKind) PaneVisibility {
	if q == nil || q.mgr == nil {
		return 0
	}
	return q.mgr.PaneStateFor(wsID, tabID, kind)
}

func (q *WorkspaceQueryService) HiddenPanesFor(wsID, tabID int) []HiddenPane {
	if q == nil || q.mgr == nil {
		return nil
	}
	return q.mgr.HiddenPanesFor(wsID, tabID)
}

// PaneSummary returns an immutable display snapshot for paneID under a single lock acquisition.
func (q *WorkspaceQueryService) PaneSummary(paneID int) (PaneDisplaySummary, bool) {
	if q == nil || q.mgr == nil || paneID <= 0 {
		return PaneDisplaySummary{}, false
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			out := PaneDisplaySummary{
				WorkspaceID:    ws.ID,
				WorkspaceTitle: ws.DisplayTitle(),
				WorkspaceRoot:  ws.Root,
				Branch:         ws.Branch,
				PaneID:         p.ID,
				PaneUID:        p.UID,
				Kind:           p.Kind,
				CustomTitle:    p.CustomTitle,
				Busy:           paneBusy(p),
			}
			if p.tab != nil {
				out.PaneRef = PaneRef(ws.ID, p.tab.ID, paneID)
				hiddenIdx := p.tab.hiddenIndex(paneID)
				leafCount := len(p.tab.Layout.LeafIDs())
				out.CanHide = hiddenIdx < 0 && leafCount > 1
				canClose := hiddenIdx >= 0 || leafCount > 1 || len(ws.tabs) > 1
				if !canClose {
					for _, h := range p.tab.Hidden {
						if h != nil && ws.Panes[h.PaneID] != nil {
							canClose = true
							break
						}
					}
				}
				out.CanClose = canClose
			}
			return out, true
		}
	}
	return PaneDisplaySummary{}, false
}

// BranchSummary returns an immutable branch display snapshot for wsID (or the active workspace when wsID <= 0).
func (q *WorkspaceQueryService) BranchSummary(wsID int) BranchDisplaySummary {
	if q == nil || q.mgr == nil {
		return BranchDisplaySummary{}
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	var target *Workspace
	for _, ws := range m.workspaces {
		if wsID > 0 && ws.ID == wsID {
			target = ws
			break
		}
		if wsID <= 0 && ws.ID == m.activeWSID {
			target = ws
			break
		}
	}
	if target == nil && len(m.workspaces) > 0 {
		target = m.workspaces[0]
	}
	if target == nil {
		return BranchDisplaySummary{}
	}
	return BranchDisplaySummary{
		WorkspaceID: target.ID,
		Title:       target.DisplayTitle(),
		Root:        target.Root,
		Branch:      target.Branch,
		IsWorktree:  target.IsWorktree,
		BaseRef:     target.BaseRef,
	}
}
