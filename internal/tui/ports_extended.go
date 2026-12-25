package tui

import (
	"context"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/daemon"
	gitservice "dodo/internal/git"
	"dodo/internal/review"
	"dodo/internal/terminal"
)

// WorkspaceLifecyclePort is the narrow port for switching, creating, renaming,
// resetting, and closing workspaces.
type WorkspaceLifecyclePort interface {
	SwitchWorkspaceByID(id int) bool
	SwitchWorkspaceByIndex(slot int) bool
	CloseWorkspace(wsID int) error
	ResetLastWorkspace(wsID int) error
	RenameWorkspace(wsID int, title string) bool
	CreateSharedWorkspaceIn(title string, initialKind core.PaneKind, activate bool) (*core.Workspace, *core.Pane)
	CreateWorktreeWorkspaceIn(ctx context.Context, name, baseRef string, initialKind core.PaneKind, activate bool) (*core.Workspace, *core.Pane, error)
}

// TabOpsPort is the narrow port for workspace tab creation, switching,
// reordering, renaming, pane renaming, and visible-view tracking.
type TabOpsPort interface {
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
}

// WorkspaceScriptPort is the narrow port for project script discovery,
// execution, and workspace process overviews.
type WorkspaceScriptPort interface {
	ListProjectScripts(wsTarget string, includeDiscovered bool) (daemon.MuxScriptsResponse, error)
	RunProjectScript(ctx context.Context, req daemon.MuxRunScriptRequest) (daemon.MuxRunScriptResponse, error)
	WorkspacePSOverview(ctx context.Context, req daemon.MuxPSRequest) (daemon.MuxPSResponse, error)
}

// WorkspaceOpsPort composes WorkspaceLifecyclePort, TabOpsPort, and
// WorkspaceScriptPort for backward compatibility.
type WorkspaceOpsPort interface {
	WorkspaceLifecyclePort
	TabOpsPort
	WorkspaceScriptPort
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

// FilesPort is the narrow consumer-owned port for workspace file tree browsing
// and read-only file preview snapshots.
type FilesPort interface {
	TreeRev() uint64
	TreeRowsWithRev(filter string) ([]core.TreeRow, bool, uint64)
	AllFiles() []string
	ToggleDirState(path string) uint64
	RefreshVisibleTreeWithGen(ctx context.Context, gen uint64) error
	RefreshTree(ctx context.Context) error
	NextOpenGen() uint64
	OpenFileWithGen(ctx context.Context, path string, gen uint64) error
	OpenFile(ctx context.Context, path string) error
	Snapshot() core.FilePreviewSnapshot
}

// ReviewPort is the narrow consumer-owned port for workspace review snapshots,
// git status queries, and hunk/file accept/reject/undo mutations.
type ReviewPort interface {
	Files() []*review.File
	Summary() review.SessionSummary
	Reloading() bool
	Issues() []core.ReviewIssue
	GitStatus() gitservice.Status
	GitFileStatus(relPath string) (gitservice.File, bool)
	RefreshFromGit(ctx context.Context) error
	AcceptHunkByPath(absPath string, expectedRev uint64, hunkIdx int) (bool, error)
	AcceptFileByPath(absPath string, expectedRev uint64) (bool, error)
	UndoAcceptByPath(absPath string, expectedRev uint64) (bool, error)
	RejectHunkByPath(absPath string, expectedRev uint64, hunkIdx int) error
	RejectFileByPath(absPath string, expectedRev uint64) error
}

// TerminalRenderPort is the narrow port for lock-safe terminal tab headers,
// lifecycle status, pending-output drain, and cell frame snapshots.
type TerminalRenderPort interface {
	ViewHeaderSnapshot(clearUnread bool) core.TermHeaderSnapshot
	TitleSnapshot() (title string, custom bool)
	ExitStatus() (exited bool, code int, err error)
	IsExited() bool
	IsDead() bool
	HasLiveSession() bool
	LiveSessionToken() any
	ResetScroll()
	DrainPendingOutput(maxBytes int) (drained int, more bool)
	RenderFrame(req core.TermRenderRequest, cellsBuf []terminal.SnapshotCell) core.TermRenderResult
}

// TerminalInputPort is the narrow port for forwarding keyboard, paste, wheel,
// mouse, hyperlink, and focus events to a terminal tab.
type TerminalInputPort interface {
	SendKey(key terminal.Key) bool
	SendPaste(text string) bool
	ScrollBy(delta int, respectAltScreen bool) bool
	HandleWheel(relX, relY, delta int, dir terminal.WheelDirection, mods terminal.MouseMod, shiftHeld, inContent bool)
	ForwardMouse(relX, relY int, btns, prevBtns terminal.MouseButtons, mods terminal.MouseMod) bool
	HyperlinkAt(col, row int) string
	FocusSession(token any)
	BlurSession(token any)
}

// TerminalCopyPort is the narrow port for viewport selection, Copy Mode
// navigation/search/extraction, and terminal hint snapshots.
type TerminalCopyPort interface {
	ExtractViewportSelection(r core.Rect, sx, sy, ex, ey int) (string, bool)
	CopyModeState() (core.TermCopyState, bool)
	ClampCopyCursor(absRow, col int) (nextRow, nextCol, scroll int, ok bool)
	CopyWordMotion(motion core.TermCopyWordMotion, absRow, col int) (nextRow, nextCol, scroll int, ok bool)
	ExtractCopySelection(mode terminal.CopySelectionMode, anchorAbsRow, anchorCol, cursorAbsRow, cursorCol int) string
	SearchCopyMode(query string, cursorAbsRow, cursorCol int, backward, incremental bool) core.TermCopySearchResult
	SnapshotHints(wsRoot string) (core.TermHintsSnapshot, bool)
}

// TerminalTabPort composes TerminalRenderPort, TerminalInputPort, and
// TerminalCopyPort for backward compatibility.
type TerminalTabPort interface {
	TerminalRenderPort
	TerminalInputPort
	TerminalCopyPort
}

// Compile-time assertions confirming core types satisfy the narrow consumer-owned
// TUI ports (manager ports wired solely via compat_manager.go).
var (
	_ WorkspaceLifecyclePort = (*core.WorkspaceManager)(nil)
	_ TabOpsPort             = (*core.WorkspaceManager)(nil)
	_ WorkspaceScriptPort    = (*core.WorkspaceManager)(nil)
	_ WorkspaceOpsPort       = (*core.WorkspaceManager)(nil)
	_ TerminalControlPort    = (*core.WorkspaceManager)(nil)
	_ NavigationPort         = (*core.WorkspaceManager)(nil)
	_ BranchSyncPort         = (*core.WorkspaceManager)(nil)
	_ RuntimeConfigPort      = (*core.WorkspaceManager)(nil)
	_ HostLifecyclePort      = (*core.WorkspaceManager)(nil)
	_ FilesPort              = (*core.FilesController)(nil)
	_ ReviewPort             = (*core.ReviewController)(nil)
	_ TerminalRenderPort     = (*core.TerminalTab)(nil)
	_ TerminalInputPort      = (*core.TerminalTab)(nil)
	_ TerminalCopyPort       = (*core.TerminalTab)(nil)
	_ TerminalTabPort        = (*core.TerminalTab)(nil)
)

func (a *App) wsOpsPort() WorkspaceOpsPort {
	if a.wsOps != nil {
		return a.wsOps
	}
	return compatWorkspaceOps(a.mgr)
}

func wsLifecyclePort(a *App) WorkspaceLifecyclePort {
	if a.wsLifecycle != nil {
		return a.wsLifecycle
	}
	return a.wsOpsPort()
}

func tabOpsPort(a *App) TabOpsPort {
	if a.tabOps != nil {
		return a.tabOps
	}
	return a.wsOpsPort()
}

func wsScriptPort(a *App) WorkspaceScriptPort {
	if a.wsScripts != nil {
		return a.wsScripts
	}
	return a.wsOpsPort()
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
