package tui

import "dodo/internal/core"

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
	if a.inbox == nil {
		a.inbox = compatInbox(mgr)
	}
	if a.orch == nil {
		a.orch = compatOrch(mgr)
	}
	if a.catalog == nil {
		a.catalog = compatCatalog(mgr)
	}
	if a.wsQuery == nil {
		a.wsQuery = compatQueries(mgr)
	}
	if a.layout == nil {
		a.layout = compatLayouts(mgr)
	}
	if a.sessions == nil {
		a.sessions = compatSessions(mgr)
	}
	if a.diagnostics == nil {
		a.diagnostics = compatDiagnostics(mgr)
	}
	if a.wsOps == nil {
		a.wsOps = mgr
	}
	if a.termCtrl == nil {
		a.termCtrl = mgr
	}
	if a.nav == nil {
		a.nav = mgr
	}
	if a.branchSync == nil {
		a.branchSync = mgr
	}
	if a.runtimeCfg == nil {
		a.runtimeCfg = mgr
	}
	if a.hostLife == nil {
		a.hostLife = mgr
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
	if svc := mgr.Diagnostics(); svc != nil {
		return svc
	}
	return nil
}

func compatWorkspaceOps(mgr *core.WorkspaceManager) WorkspaceOpsPort {
	if mgr == nil {
		return nil
	}
	return mgr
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
