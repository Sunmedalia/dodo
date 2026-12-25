package core

import "maps"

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

// WorkspaceQueryService owns cohesive, lock-safe readonly queries over
// workspace, tab, pane, visibility, activity, and branch state without leaking
// daemon transport DTOs.
type WorkspaceQueryService struct {
	mgr *WorkspaceManager
}

// Queries returns the readonly WorkspaceQueryService owned by this WorkspaceManager.
func (m *WorkspaceManager) Queries() *WorkspaceQueryService {
	if m == nil {
		return nil
	}
	if m.querySvc == nil {
		return &WorkspaceQueryService{mgr: m}
	}
	return m.querySvc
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
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make([]WorkspaceStatus, 0, len(m.workspaces))
	for _, ws := range m.workspaces {
		st := WorkspaceStatus{
			WorkspaceID: ws.ID,
			Title:       ws.DisplayTitle(),
			Branch:      ws.Branch,
			IsWorktree:  ws.IsWorktree,
			Active:      ws.ID == m.activeWSID,
			PaneCount:   len(ws.Panes),
			TabCount:    len(ws.tabs),
			Tabs:        make([]WorkspaceTabStatus, 0, len(ws.tabs)),
		}
		if ws.Review != nil {
			st.ReviewFiles = ws.Review.Summary().PendingFiles
		}
		for i, tab := range ws.tabs {
			ts := tabStatusLocked(ws, tab, i)
			st.RunningCount += ts.RunningCount
			st.PermCount += ts.PermCount
			if ts.HasError {
				st.HasError = true
			}
			st.Tabs = append(st.Tabs, ts)
		}
		out = append(out, st)
	}
	return out
}

func (q *WorkspaceQueryService) WorkspaceTabs() (workspaceID int, tabs []WorkspaceTabStatus) {
	if q == nil || q.mgr == nil {
		return 0, nil
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.activeWorkspaceLocked()
	if ws == nil {
		return 0, nil
	}
	tabs = make([]WorkspaceTabStatus, 0, len(ws.tabs))
	for i, tab := range ws.tabs {
		tabs = append(tabs, tabStatusLocked(ws, tab, i))
	}
	return ws.ID, tabs
}

func (q *WorkspaceQueryService) ActiveWorkspaceTabID() (workspaceID, tabID int) {
	if q == nil || q.mgr == nil {
		return 0, 0
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := m.activeWorkspaceLocked()
	if ws == nil || ws.WorkspaceTab == nil {
		return 0, 0
	}
	return ws.ID, ws.WorkspaceTab.ID
}

func (q *WorkspaceQueryService) WorkspaceBranch(ws *Workspace) string {
	if q == nil || q.mgr == nil {
		return ""
	}
	return q.mgr.WorkspaceBranch(ws)
}

// WorkspacePane looks up a pane while background group launches and mux
// requests may be changing the workspace's pane map.
func (q *WorkspaceQueryService) WorkspacePane(ws *Workspace, id int) *Pane {
	if q == nil || q.mgr == nil || ws == nil {
		return nil
	}
	q.mgr.mu.RLock()
	defer q.mgr.mu.RUnlock()
	return ws.Panes[id]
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

// PaneReferences captures the pane set while mux clients may be changing
// the layout. Only thread-safe agent status accessors may be read afterwards.
func (q *WorkspaceQueryService) PaneReferences() map[int]*Pane {
	if q == nil || q.mgr == nil {
		return nil
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	out := make(map[int]*Pane)
	for _, ws := range m.workspaces {
		for id, p := range ws.Panes {
			out[id] = p
		}
	}
	return out
}

// WorkspacePaneReferences snapshots membership for iteration outside the lock.
// Pane controllers and their live state are shared, as in PaneReferences.
func (q *WorkspaceQueryService) WorkspacePaneReferences(ws *Workspace) map[int]*Pane {
	if q == nil || q.mgr == nil || ws == nil {
		return nil
	}
	q.mgr.mu.RLock()
	defer q.mgr.mu.RUnlock()
	return maps.Clone(ws.Panes)
}

// CanClosePane reports whether paneID can currently be closed without closing
// the sole remaining pane in the workspace.
func (q *WorkspaceQueryService) CanClosePane(paneID int) bool {
	if q == nil || q.mgr == nil {
		return false
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil && p.tab != nil {
			if p.tab.hiddenIndex(paneID) >= 0 || len(p.tab.Layout.LeafIDs()) > 1 || len(ws.tabs) > 1 {
				return true
			}
			for _, h := range p.tab.Hidden {
				if h != nil && ws.Panes[h.PaneID] != nil {
					return true
				}
			}
			return false
		}
	}
	return false
}

// CanHidePane reports whether paneID is currently visible and can be hidden
// without leaving its tab with zero visible panes.
func (q *WorkspaceQueryService) CanHidePane(paneID int) bool {
	if q == nil || q.mgr == nil {
		return false
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil && p.tab != nil {
			return p.tab.hiddenIndex(paneID) < 0 && len(p.tab.Layout.LeafIDs()) > 1
		}
	}
	return false
}

// CanCloseWorkspaceTab reports whether closing tabID in workspaceID is allowed.
func (q *WorkspaceQueryService) CanCloseWorkspaceTab(workspaceID, tabID int) bool {
	if q == nil || q.mgr == nil {
		return false
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws, idx := m.findWorkspaceTabLocked(workspaceID, tabID)
	return idx >= 0 && len(ws.tabs) > 1
}

// PaneBusy reports whether closing paneID would stop a running agent turn or pending agent permission.
func (q *WorkspaceQueryService) PaneBusy(paneID int) bool {
	if q == nil || q.mgr == nil {
		return false
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			return paneBusy(p)
		}
	}
	return false
}

// TabActivity reports whether closing tabID would stop a running agent turn or pending permission.
func (q *WorkspaceQueryService) TabActivity(workspaceID, tabID int) bool {
	if q == nil || q.mgr == nil {
		return false
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if ws.ID != workspaceID {
			continue
		}
		for _, tab := range ws.tabs {
			if tab.ID == tabID {
				for _, id := range tab.allPaneIDs() {
					if paneBusy(ws.Panes[id]) {
						return true
					}
				}
			}
		}
	}
	return false
}

func (q *WorkspaceQueryService) GlobalStats() GlobalStats {
	if q == nil || q.mgr == nil {
		return GlobalStats{}
	}
	m := q.mgr
	m.mu.RLock()
	var g GlobalStats
	g.Workspaces = len(m.workspaces)
	for _, ws := range m.workspaces {
		g.TotalPanes += len(ws.Panes)
		if ws.Review != nil {
			g.PendingReviews += ws.Review.Summary().PendingFiles
		}
		for _, p := range ws.Panes {
			if p.Agent != nil {
				g.ActiveAgents++
				as := p.Agent.Summary()
				if as.TurnActive {
					g.RunningAgents++
				}
				g.PendingPermissions += len(as.Permissions)
			}
			if p.Kind == PaneTerminal {
				if ext := p.ExternalAgentStatus(); ext != nil {
					g.ActiveAgents++
					switch ext.State {
					case "running":
						g.RunningAgents++
					case "permission":
						g.PendingPermissions++
					}
				}
				g.Terminals += len(p.Terms)
			}
		}
	}
	inb := m.inbox
	m.mu.RUnlock()
	if inb != nil {
		g.UnreadInbox = inb.UnreadCount("human", 0)
	}
	return g
}

func (q *WorkspaceQueryService) StructuralRevision() uint64 {
	if q == nil || q.mgr == nil {
		return 0
	}
	return q.mgr.StructuralRevision()
}

// WorkspaceActivity reports whether closing the workspace would stop a running agent turn or pending permission.
func (q *WorkspaceQueryService) WorkspaceActivity(workspaceID int) bool {
	if q == nil || q.mgr == nil {
		return false
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if ws.ID == workspaceID {
			for _, p := range ws.Panes {
				if paneBusy(p) {
					return true
				}
			}
		}
	}
	return false
}

// PaneDisplayTitle returns the current display title of paneID (custom title if set, else auto title).
func (q *WorkspaceQueryService) PaneDisplayTitle(paneID int) string {
	if q == nil || q.mgr == nil || paneID <= 0 {
		return ""
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, ws := range m.workspaces {
		if p := ws.Panes[paneID]; p != nil {
			ps, _, _, _ := paneStatusLocked(p, false, false)
			return ps.Title
		}
	}
	return ""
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

// PaneTerminalTabsSnapshot returns a shallow copy of a pane's terminal tabs and
// active tab index under WorkspaceManager.mu so UI callers never race terminal
// tab add/close mutations.
func (q *WorkspaceQueryService) PaneTerminalTabsSnapshot(wsID, paneID int) ([]*TerminalTab, int) {
	if q == nil || q.mgr == nil || paneID <= 0 {
		return nil, 0
	}
	m := q.mgr
	m.mu.RLock()
	defer m.mu.RUnlock()
	p := m.findPaneLocked(wsID, paneID)
	if p == nil || len(p.Terms) == 0 {
		return nil, 0
	}
	tabs := append([]*TerminalTab(nil), p.Terms...)
	return tabs, p.ActiveTab
}
