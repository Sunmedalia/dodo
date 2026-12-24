package tui

import (
	"context"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
)

// WorkspaceOpsPort is the narrow consumer-owned port for workspace/tab/pane
// mutations, project scripts, process overview, and visible-view tracking.
type WorkspaceOpsPort interface {
	SwitchWorkspaceByID(id int) bool
	SwitchWorkspaceByIndex(slot int) bool
	CloseWorkspace(wsID int) error
	ResetLastWorkspace(wsID int) error
	RenameWorkspace(wsID int, title string) bool
	CreateSharedWorkspaceIn(title string, initialKind core.PaneKind, activate bool) (*core.Workspace, *core.Pane)
	CreateWorktreeWorkspaceIn(ctx context.Context, name, baseRef string, initialKind core.PaneKind, activate bool) (*core.Workspace, *core.Pane, error)
	NewWorkspaceTabIn(wsID int, kind core.PaneKind, activateGlobal bool) (*core.Pane, int)
	NewProgramTabIn(wsID int, path, title string, activateGlobal bool) (*core.Pane, int)
	SplitProgramIn(wsID, tabID int, axis core.SplitAxis, path, title string) (*core.Pane, error)
	SwitchWorkspaceTab(workspaceID, tabID int) bool
	CycleWorkspaceTab(delta int) bool
	CloseWorkspaceTab(workspaceID, tabID int) error
	MoveWorkspaceTab(workspaceID, tabID, newIndex int) bool
	RenameWorkspaceTabIn(wsID, tabID int, title string)
	RenamePane(paneID int, title string) bool
	SetVisibleViews(views []core.TabViewRef)
	ListProjectScripts(wsTarget string, includeDiscovered bool) (daemon.MuxScriptsResponse, error)
	RunProjectScript(ctx context.Context, req daemon.MuxRunScriptRequest) (daemon.MuxRunScriptResponse, error)
	WorkspacePSOverview(ctx context.Context, req daemon.MuxPSRequest) (daemon.MuxPSResponse, error)
}

// TerminalControlPort is the narrow consumer-owned port for terminal tab
// control, pane output notifications, and PTY drain loops.
type TerminalControlPort interface {
	AddTerminalTabIn(wsID, tabID int) *core.TerminalTab
	SetActiveTerminalTab(paneID, idx int) bool
	CloseActiveTerminalTab(paneID int) error
	RestartActiveTerminalTab(paneID int)
	PublishPaneOutput(wsID, wsTabID, paneID int)
	DrainAllTerminals(maxBytesPerTab int) bool
	DrainReadyTab(tab *core.TerminalTab) (bool, bool)
}

// NavigationPort is the narrow consumer-owned port for jumping to pending
// permissions, inbox tabs, and group rooms.
type NavigationPort interface {
	JumpToPendingPermissionIn(mutateGlobal bool) (*core.Workspace, int, *core.Pane, *core.PendingPermission)
	FocusOrOpenTabWithKindIn(wsID, tabID int, kind core.PaneKind, activateGlobal bool) (*core.Pane, int, int, bool)
	FocusOrOpenGroupIn(wsID, tabID int, groupID string, activateGlobal bool) (*core.Pane, int, int, bool)
}

// BranchSyncPort is the narrow consumer-owned port for synchronizing workspace
// git branches and coordinating branch/checkout transitions.
type BranchSyncPort interface {
	RefreshWorkspaceBranches() bool
	SetWorkspaceBranch(wsID int, branch string)
	BeginBranchSwitch(root string) (func(ctx context.Context, name string) error, error)
	BeginCheckoutOp(root string) (func(ctx context.Context, fallbackBranch string, op func(context.Context) error) error, error)
}

// RuntimeConfigPort is the narrow consumer-owned port for live config and
// terminal color palette propagation.
type RuntimeConfigPort interface {
	UpdateConfig(cfg config.Config)
	SetTerminalThemeColors(tc core.TerminalThemeColors)
	UpdateConfigWithTerminalColors(cfg config.Config, tc core.TerminalThemeColors)
	ReloadConfigWithTerminalColors(cfg config.Config, tc core.TerminalThemeColors)
}

// HostLifecyclePort is the narrow consumer-owned port for host/daemon UI hook
// registration and client attachment state.
type HostLifecyclePort interface {
	SetReadyTabHandler(fn func(*core.TerminalTab))
	SetUIAttached(attached bool)
	UpdateClientToolEnv(env map[string]string) bool
	SetUIStateProvider(fn func() *core.WorkbenchUIState)
	SetClipboardHandler(fn func(string))
	SetLastPaneExitedHandler(fn func())
}

// Compile-time assertions confirming *core.WorkspaceManager satisfies the
// narrow consumer-owned TUI ports (wired solely via compat_manager.go).
var (
	_ WorkspaceOpsPort    = (*core.WorkspaceManager)(nil)
	_ TerminalControlPort = (*core.WorkspaceManager)(nil)
	_ NavigationPort      = (*core.WorkspaceManager)(nil)
	_ BranchSyncPort      = (*core.WorkspaceManager)(nil)
	_ RuntimeConfigPort   = (*core.WorkspaceManager)(nil)
	_ HostLifecyclePort   = (*core.WorkspaceManager)(nil)
)

func (a *App) wsOpsPort() WorkspaceOpsPort {
	if a.wsOps != nil {
		return a.wsOps
	}
	return compatWorkspaceOps(a.mgr)
}

func (a *App) termCtrlPort() TerminalControlPort {
	if a.termCtrl != nil {
		return a.termCtrl
	}
	return compatTermCtrl(a.mgr)
}

func (a *App) navPort() NavigationPort {
	if a.nav != nil {
		return a.nav
	}
	return compatNav(a.mgr)
}

func (a *App) branchSyncPort() BranchSyncPort {
	if a.branchSync != nil {
		return a.branchSync
	}
	return compatBranchSync(a.mgr)
}

func (a *App) runtimeCfgPort() RuntimeConfigPort {
	if a.runtimeCfg != nil {
		return a.runtimeCfg
	}
	return compatRuntimeCfg(a.mgr)
}

func (a *App) hostLifePort() HostLifecyclePort {
	if a.hostLife != nil {
		return a.hostLife
	}
	return compatHostLife(a.mgr)
}
