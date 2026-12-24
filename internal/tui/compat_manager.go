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
		a.groups = mgr.Groups()
	}
	if a.git == nil {
		a.git = mgr.Git()
	}
	if a.inbox == nil {
		a.inbox = mgr.Inbox()
	}
	if a.orch == nil {
		a.orch = mgr.Orchestration()
	}
	if a.catalog == nil {
		a.catalog = mgr.Catalog()
	}
	if a.wsQuery == nil {
		a.wsQuery = mgr.Queries()
	}
	if a.layout == nil {
		a.layout = mgr.Layouts()
	}
	if a.sessions == nil {
		a.sessions = mgr.Sessions()
	}
	if a.diagnostics == nil {
		a.diagnostics = mgr.Diagnostics()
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
	return mgr.Groups()
}

func compatGit(mgr *core.WorkspaceManager) GitPort {
	if mgr == nil {
		return nil
	}
	return mgr.Git()
}

func compatInbox(mgr *core.WorkspaceManager) InboxPort {
	if mgr == nil {
		return nil
	}
	return mgr.Inbox()
}

func compatOrch(mgr *core.WorkspaceManager) OrchestrationPort {
	if mgr == nil {
		return nil
	}
	return mgr.Orchestration()
}

func compatCatalog(mgr *core.WorkspaceManager) CatalogPort {
	if mgr == nil {
		return nil
	}
	return mgr.Catalog()
}

func compatQueries(mgr *core.WorkspaceManager) WorkspaceQueryPort {
	if mgr == nil {
		return nil
	}
	return mgr.Queries()
}

func compatLayouts(mgr *core.WorkspaceManager) LayoutCommandPort {
	if mgr == nil {
		return nil
	}
	return mgr.Layouts()
}

func compatSessions(mgr *core.WorkspaceManager) SessionPort {
	if mgr == nil {
		return nil
	}
	return mgr.Sessions()
}

func compatDiagnostics(mgr *core.WorkspaceManager) DiagnosticsPort {
	if mgr == nil {
		return nil
	}
	return mgr.Diagnostics()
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
