package tui

import (
	"dodo/internal/core"
	"dodo/internal/server"
)

// compat_manager.go is the sole compatibility adapter in internal/tui permitted
// to reference (*core.WorkspaceManager) methods directly (enforced by
// cmd/archcheck rule tui-no-direct-manager). All business TUI files consume
// narrow consumer-owned ports from ports.go and ports_extended.go.

func wireManagerPorts(a *App, mgr *core.WorkspaceManager) {
	if a == nil || mgr == nil {
		return
	}
	if a.groups == nil {
		a.groups = compatGroups(mgr)
	}
	if a.git == nil {
		a.git = compatGit(mgr)
	}
	if a.inboxCtrl != nil && a.inboxCtrl.port == nil {
		a.inboxCtrl.port = compatInbox(mgr)
	}
	if a.agentCtrl != nil && a.agentCtrl.orch == nil {
		a.agentCtrl.orch = compatOrch(mgr)
	}
	if a.settingsCtrl != nil && a.settingsCtrl.catalog == nil {
		a.settingsCtrl.catalog = compatCatalog(mgr)
	}
	if a.ports.wsQuery == nil {
		a.ports.wsQuery = compatQueries(mgr)
	}
	if a.ports.layout == nil {
		a.ports.layout = compatLayouts(mgr)
	}
	if a.ports.sessions == nil {
		a.ports.sessions = compatSessions(mgr)
	}
	if a.ports.diagnostics == nil {
		a.ports.diagnostics = compatDiagnostics(mgr)
	}
	if a.ports.wsOps == nil {
		a.ports.wsOps = compatWorkspaceOps(mgr)
	}
	if a.termUI != nil && a.termUI.ctrl == nil {
		a.termUI.ctrl = mgr
	}
	if a.ports.nav == nil {
		a.ports.nav = mgr
	}
	if a.ports.branchSync == nil {
		a.ports.branchSync = mgr
	}
	if a.settingsCtrl != nil && a.settingsCtrl.runtimeCfg == nil {
		a.settingsCtrl.runtimeCfg = mgr
	}
	if a.ports.hostLife == nil {
		a.ports.hostLife = mgr
	}
	if a.ports.wsDescriptors == nil {
		a.ports.wsDescriptors = compatWorkspaceDescriptors(mgr, wsListPort(a))
	}
	if a.ports.paneDescriptors == nil {
		a.ports.paneDescriptors = compatPaneDescriptors(mgr, paneQueryPort(a))
	}
}

func compatGroups(mgr *core.WorkspaceManager) GroupPort {
	if mgr == nil {
		return nil
	}
	if svc := mgr.Groups(); svc != nil {
		return svc
	}
	return nil
}

func compatGit(mgr *core.WorkspaceManager) GitPort {
	if mgr == nil {
		return nil
	}
	if svc := mgr.Git(); svc != nil {
		return svc
	}
	return nil
}

func compatInbox(mgr *core.WorkspaceManager) InboxPort {
	if mgr == nil {
		return nil
	}
	if svc := mgr.Inbox(); svc != nil {
		return svc
	}
	return nil
}

func compatOrch(mgr *core.WorkspaceManager) OrchestrationPort {
	if mgr == nil {
		return nil
	}
	if svc := mgr.Orchestration(); svc != nil {
		return svc
	}
	return nil
}

func compatCatalog(mgr *core.WorkspaceManager) CatalogPort {
	if mgr == nil {
		return nil
	}
	if svc := mgr.Catalog(); svc != nil {
		return svc
	}
	return nil
}

func compatQueries(mgr *core.WorkspaceManager) WorkspaceQueryPort {
	if mgr == nil {
		return nil
	}
	if svc := mgr.Queries(); svc != nil {
		return svc
	}
	return nil
}

func compatLayouts(mgr *core.WorkspaceManager) LayoutCommandPort {
	if mgr == nil {
		return nil
	}
	if svc := mgr.Layouts(); svc != nil {
		return svc
	}
	return nil
}

func compatSessions(mgr *core.WorkspaceManager) SessionPort {
	if mgr == nil {
		return nil
	}
	if svc := mgr.Sessions(); svc != nil {
		return svc
	}
	return nil
}

func compatDiagnostics(mgr *core.WorkspaceManager) DiagnosticsPort {
	if mgr == nil {
		return nil
	}
	if svc := server.NewDiagnosticsService(mgr); svc != nil {
		return svc
	}
	return nil
}

type compatWorkspaceOpsAdapter struct {
	*core.WorkspaceManager
	*server.ControlDispatcher
}

func compatWorkspaceOps(mgr *core.WorkspaceManager) WorkspaceOpsPort {
	if mgr == nil {
		return nil
	}
	return compatWorkspaceOpsAdapter{
		WorkspaceManager:  mgr,
		ControlDispatcher: server.NewControlDispatcher(mgr),
	}
}

func compatTermCtrl(mgr *core.WorkspaceManager) TerminalControlPort {
	if mgr == nil {
		return nil
	}
	return mgr
}

func compatNav(mgr *core.WorkspaceManager) NavigationPort {
	if mgr == nil {
		return nil
	}
	return mgr
}

func compatBranchSync(mgr *core.WorkspaceManager) BranchSyncPort {
	if mgr == nil {
		return nil
	}
	return mgr
}

func compatRuntimeCfg(mgr *core.WorkspaceManager) RuntimeConfigPort {
	if mgr == nil {
		return nil
	}
	return mgr
}

func compatHostLife(mgr *core.WorkspaceManager) HostLifecyclePort {
	if mgr == nil {
		return nil
	}
	return mgr
}

func paneAgentPort(p *core.Pane) AgentPanePort {
	if p == nil || p.Agent == nil {
		return nil
	}
	return p.Agent
}

func workspacePrimaryAgentPort(ws *core.Workspace) AgentPanePort {
	if ws == nil {
		return nil
	}
	ag := ws.PrimaryAgent()
	if ag == nil {
		return nil
	}
	return ag
}

func paneFilesCtrl(ws *core.Workspace, p *core.Pane) FilesPort {
	if p != nil && p.Files != nil {
		return p.Files
	}
	if ws != nil && ws.Files != nil {
		return ws.Files
	}
	return nil
}

func workspaceFilesPort(ws *core.Workspace) FilesPort {
	if ws == nil || ws.Files == nil {
		return nil
	}
	return ws.Files
}

func workspaceReviewPort(ws *core.Workspace) ReviewPort {
	if ws == nil || ws.Review == nil {
		return nil
	}
	return ws.Review
}

func paneTerminalPort(p *core.Pane) TerminalTabPort {
	if p == nil {
		return nil
	}
	tab := p.ActiveTerminal()
	if tab == nil {
		return nil
	}
	return tab
}

func paneTermRenderPort(p *core.Pane) TerminalRenderPort {
	return paneTerminalPort(p)
}

func paneTermInputPort(p *core.Pane) TerminalInputPort {
	return paneTerminalPort(p)
}

func paneTermCopyPort(p *core.Pane) TerminalCopyPort {
	return paneTerminalPort(p)
}

func terminalTabPort(tab *core.TerminalTab) TerminalTabPort {
	if tab == nil {
		return nil
	}
	return tab
}

func compatDescribeWorkspace(ws *core.Workspace) WorkspaceDescriptor {
	if ws == nil {
		return WorkspaceDescriptor{}
	}
	var setupMsg string
	if st := ws.SetupStatus(); st != nil {
		setupMsg = st.Message
	}
	return WorkspaceDescriptor{
		ID:           ws.ID,
		Title:        ws.DisplayTitle(),
		Root:         ws.Root,
		Branch:       ws.Branch,
		IsWorktree:   ws.IsWorktree,
		ScopeRef:     ws.ScopeRef(),
		SetupMessage: setupMsg,
	}
}

func compatDescribePane(p *core.Pane) PaneDescriptor {
	if p == nil {
		return PaneDescriptor{}
	}
	return PaneDescriptor{
		ID:         p.ID,
		UID:        p.UID,
		Kind:       p.Kind,
		Rect:       p.Rect,
		BodyRect:   p.BodyRect,
		TermCount:  len(p.Terms),
		ActiveTerm: p.ActiveTab,
		External:   p.ExternalAgentStatus(),
		Detected:   p.DetectedAgentStatus(),
	}
}

func compatPaneLiveStatus(p *core.Pane) PaneLiveStatus {
	if p == nil {
		return PaneLiveStatus{State: "idle"}
	}
	out := PaneLiveStatus{
		PaneID:  p.ID,
		PaneUID: p.UID,
		State:   "idle",
	}
	if ag := paneAgentPort(p); ag != nil {
		sum := ag.AttentionSummary()
		label := sum.AgentName
		if label == "" {
			label = "dodo"
		}
		out.AgentLabel = label
		switch {
		case sum.PermissionCount > 0:
			out.State = "permission"
			out.Detail = sum.FirstPermissionTitle
		case sum.TurnActive:
			out.State = "running"
			out.Detail = sum.State
		case sum.State == "error":
			out.State = "error"
			out.Detail = sum.LastError
		case sum.State == "completed":
			out.State = "completed"
			out.Detail = "Turn completed"
			out.CompletedAt = sum.CompletedAt
		}
		return out
	}
	if ext := p.ExternalAgentStatus(); ext != nil {
		label := ext.Agent
		if label == "" {
			label = "agent"
		}
		detail := ext.Message
		if detail == "" {
			detail = ext.Tool
		}
		switch ext.State {
		case "permission", "running", "error":
			out.State = ext.State
			out.AgentLabel = label
			out.Detail = detail
		case "completed":
			out.State = "completed"
			out.AgentLabel = label
			out.Detail = detail
			out.CompletedAt = ext.UpdatedAt
		}
		return out
	}
	if det := p.DetectedAgentStatus(); det.CodexRunning() {
		out.State = "running"
		out.AgentLabel = "codex"
		return out
	} else if det.CodexDone() {
		out.State = "completed"
		out.AgentLabel = "codex"
		out.Detail = "Turn completed"
		out.CompletedAt = det.CompletedAt
		return out
	}
	return out
}

func findPaneInWorkspace(mgr *core.WorkspaceManager, wsID, paneID int) *core.Pane {
	if mgr == nil || paneID <= 0 {
		return nil
	}
	q := mgr.Queries()
	if wsID > 0 {
		snap := q.ViewSnapshotFor(wsID, 0)
		if snap.WS != nil && snap.WSID == wsID {
			if p := q.WorkspacePane(snap.WS, paneID); p != nil {
				return p
			}
			if snap.Floating != nil && snap.Floating.Pane != nil && snap.Floating.Pane.ID == paneID {
				return snap.Floating.Pane
			}
		}
	}
	for _, ws := range q.Workspaces() {
		if ws == nil {
			continue
		}
		if p := q.WorkspacePane(ws, paneID); p != nil {
			return p
		}
		snap := q.ViewSnapshotFor(ws.ID, 0)
		if snap.Floating != nil && snap.Floating.Pane != nil && snap.Floating.Pane.ID == paneID {
			return snap.Floating.Pane
		}
	}
	return nil
}

type compatWorkspaceDescriptorAdapter struct {
	mgr  *core.WorkspaceManager
	list WorkspaceListPort
}

func compatWorkspaceDescriptors(mgr *core.WorkspaceManager, list WorkspaceListPort) WorkspaceDescriptorPort {
	return compatWorkspaceDescriptorAdapter{mgr: mgr, list: list}
}

func (c compatWorkspaceDescriptorAdapter) DescribeWorkspace(wsID int) (WorkspaceDescriptor, bool) {
	if c.mgr != nil {
		q := c.mgr.Queries()
		snap := q.ViewSnapshotFor(wsID, 0)
		if snap.WS == nil || (wsID > 0 && snap.WSID != wsID) {
			return WorkspaceDescriptor{}, false
		}
		sum := q.BranchSummary(snap.WSID)
		var setupMsg string
		if st := snap.WS.SetupStatus(); st != nil {
			setupMsg = st.Message
		}
		return WorkspaceDescriptor{
			ID:           sum.WorkspaceID,
			Title:        sum.Title,
			Root:         sum.Root,
			Branch:       sum.Branch,
			IsWorktree:   sum.IsWorktree,
			ScopeRef:     core.WorkspaceRef(sum.WorkspaceID),
			SetupMessage: setupMsg,
		}, true
	}
	if c.list != nil {
		sum := c.list.BranchSummary(wsID)
		if sum.WorkspaceID > 0 || sum.Root != "" {
			id := sum.WorkspaceID
			if id == 0 {
				id = wsID
			}
			return WorkspaceDescriptor{
				ID:         id,
				Title:      sum.Title,
				Root:       sum.Root,
				Branch:     sum.Branch,
				IsWorktree: sum.IsWorktree,
				ScopeRef:   core.WorkspaceRef(id),
			}, true
		}
	}
	return WorkspaceDescriptor{}, false
}

func (c compatWorkspaceDescriptorAdapter) WorkspaceDescriptors() []WorkspaceDescriptor {
	if c.mgr != nil {
		q := c.mgr.Queries()
		wss := q.Workspaces()
		out := make([]WorkspaceDescriptor, 0, len(wss))
		for _, ws := range wss {
			if ws == nil {
				continue
			}
			sum := q.BranchSummary(ws.ID)
			var setupMsg string
			if st := ws.SetupStatus(); st != nil {
				setupMsg = st.Message
			}
			out = append(out, WorkspaceDescriptor{
				ID:           sum.WorkspaceID,
				Title:        sum.Title,
				Root:         sum.Root,
				Branch:       sum.Branch,
				IsWorktree:   sum.IsWorktree,
				ScopeRef:     core.WorkspaceRef(sum.WorkspaceID),
				SetupMessage: setupMsg,
			})
		}
		return out
	}
	if c.list != nil {
		statuses := c.list.WorkspaceStatuses()
		out := make([]WorkspaceDescriptor, 0, len(statuses))
		for _, st := range statuses {
			sum := c.list.BranchSummary(st.WorkspaceID)
			title := sum.Title
			if title == "" {
				title = st.Title
			}
			branch := sum.Branch
			if branch == "" {
				branch = st.Branch
			}
			out = append(out, WorkspaceDescriptor{
				ID:         st.WorkspaceID,
				Title:      title,
				Root:       sum.Root,
				Branch:     branch,
				IsWorktree: st.IsWorktree || sum.IsWorktree,
				ScopeRef:   core.WorkspaceRef(st.WorkspaceID),
			})
		}
		return out
	}
	return nil
}

func (c compatWorkspaceDescriptorAdapter) DescribeWorkspaceRef(ws *core.Workspace) WorkspaceDescriptor {
	if ws == nil {
		return WorkspaceDescriptor{}
	}
	if c.mgr != nil {
		if desc, ok := c.DescribeWorkspace(ws.ID); ok {
			return desc
		}
	}
	return compatDescribeWorkspace(ws)
}

type compatPaneDescriptorAdapter struct {
	mgr *core.WorkspaceManager
	pq  PaneQueryPort
}

func compatPaneDescriptors(mgr *core.WorkspaceManager, pq PaneQueryPort) PaneDescriptorPort {
	return compatPaneDescriptorAdapter{mgr: mgr, pq: pq}
}

func (c compatPaneDescriptorAdapter) DescribePane(wsID, paneID int) (PaneDescriptor, bool) {
	if p := findPaneInWorkspace(c.mgr, wsID, paneID); p != nil {
		return compatDescribePane(p), true
	}
	if c.pq != nil && paneID > 0 {
		if sum, ok := c.pq.PaneSummary(paneID); ok {
			return PaneDescriptor{
				ID:   sum.PaneID,
				UID:  sum.PaneUID,
				Kind: sum.Kind,
			}, true
		}
	}
	return PaneDescriptor{}, false
}

func (c compatPaneDescriptorAdapter) DescribePaneRef(p *core.Pane) PaneDescriptor {
	return compatDescribePane(p)
}

func (c compatPaneDescriptorAdapter) WorkspacePaneDescriptors(wsID int) []PaneDescriptor {
	if c.mgr == nil {
		return nil
	}
	q := c.mgr.Queries()
	snap := q.ViewSnapshotFor(wsID, 0)
	if snap.WS == nil || (wsID > 0 && snap.WSID != wsID) {
		return nil
	}
	refs := q.WorkspacePaneReferences(snap.WS)
	out := make([]PaneDescriptor, 0, len(refs))
	for _, p := range refs {
		if p != nil {
			out = append(out, compatDescribePane(p))
		}
	}
	return out
}

func (c compatPaneDescriptorAdapter) PaneTerminalTabs(wsID, paneID int) ([]PaneTermTabDescriptor, int) {
	if c.mgr == nil {
		return nil, 0
	}
	tabs, active := c.mgr.Queries().PaneTerminalTabsSnapshot(wsID, paneID)
	if len(tabs) == 0 {
		return nil, 0
	}
	out := make([]PaneTermTabDescriptor, 0, len(tabs))
	for i, t := range tabs {
		title := ""
		if tp := terminalTabPort(t); tp != nil {
			title, _ = tp.TitleSnapshot()
		}
		out = append(out, PaneTermTabDescriptor{
			Index:  i,
			Title:  title,
			Active: i == active,
		})
	}
	return out, active
}

func (c compatPaneDescriptorAdapter) AllPaneLiveStatuses() []PaneLiveStatus {
	if c.mgr == nil {
		return nil
	}
	refs := c.mgr.Queries().PaneReferences()
	out := make([]PaneLiveStatus, 0, len(refs))
	for _, p := range refs {
		if p != nil {
			out = append(out, compatPaneLiveStatus(p))
		}
	}
	return out
}

func (c compatPaneDescriptorAdapter) WorkspacePaneLiveStatuses(wsID int) []PaneLiveStatus {
	if c.mgr == nil {
		return nil
	}
	q := c.mgr.Queries()
	snap := q.ViewSnapshotFor(wsID, 0)
	if snap.WS == nil || (wsID > 0 && snap.WSID != wsID) {
		return nil
	}
	refs := q.WorkspacePaneReferences(snap.WS)
	out := make([]PaneLiveStatus, 0, len(refs))
	for _, p := range refs {
		if p != nil {
			out = append(out, compatPaneLiveStatus(p))
		}
	}
	return out
}

func (c compatPaneDescriptorAdapter) SetPaneRect(wsID, paneID int, rect core.Rect) {
	if c.mgr != nil {
		c.mgr.Layouts().SetPaneRect(wsID, paneID, rect)
	}
}

func (c compatPaneDescriptorAdapter) SetPaneBodyRect(wsID, paneID int, rect core.Rect) {
	if c.mgr != nil {
		c.mgr.Layouts().SetPaneBodyRect(wsID, paneID, rect)
	}
}

func (c compatPaneDescriptorAdapter) ClearHiddenPaneRects(wsID int, visible map[int]core.Rect) {
	if c.mgr != nil {
		c.mgr.Layouts().ClearHiddenPaneRects(wsID, visible)
	}
}
