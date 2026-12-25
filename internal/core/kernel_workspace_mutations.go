package core

import (
	"context"
	"strings"

	"dodo/internal/appport"
)

// KernelCreateTabOptions configures creating a new workspace tab.
type KernelCreateTabOptions struct {
	Workspace string
	Kind      PaneKind
	Title     string
	Focus     *bool
	TermOpts  KernelTerminalSpawnOpts
}

// KernelCloseWorkspaceOptions configures closing a workspace and optional worktree removal.
type KernelCloseWorkspaceOptions struct {
	Force          bool
	RemoveWorktree bool
	NoTeardown     bool
}

// KernelPopupOptions configures opening, toggling, or closing a floating popup.
type KernelPopupOptions struct {
	Target      string
	Close       bool
	Cmd         string
	Dir         string
	Title       string
	WidthPct    int
	HeightPct   int
	CloseOnExit *bool
	Toggle      bool
	ExtraEnv    []string
}

// KernelPopupResult reports the resulting popup visibility and pane identity.
type KernelPopupResult struct {
	WorkspaceID int
	Visible     bool
	PaneID      int
	PaneUID     string
	Title       string
}

// --- Layout Presets, Balance, Sync Input, Popup ---

// ApplyLayoutPreset rebuilds the resolved tab's BSP layout using preset.
func (k *Kernel) ApplyLayoutPreset(wsSpec, tabSpec string, preset LayoutPreset) (wsID, tabID int, err error) {
	if err := k.requireManager(); err != nil {
		return 0, 0, err
	}
	m := k.m
	m.mu.Lock()
	ws, tab, err := k.resolveWorkspaceAndTabRLocked(wsSpec, tabSpec)
	if err != nil {
		m.mu.Unlock()
		return 0, 0, err
	}
	node, err := BuildPresetLayout(tab.Layout.LeafIDs(), preset)
	if err != nil {
		m.mu.Unlock()
		return 0, 0, appport.NewError(appport.CodeInvalidArgument, err.Error())
	}
	tab.Layout = node
	tab.ZoomedPaneID = 0
	wsID, tabID = ws.ID, tab.ID
	m.mu.Unlock()
	m.emitChange()
	return wsID, tabID, nil
}

// BalanceLayout equalizes split ratios in wsTarget's active tab.
func (k *Kernel) BalanceLayout(wsTarget string) (ResolvedPane, error) {
	if err := k.requireManager(); err != nil {
		return ResolvedPane{}, err
	}
	m := k.m
	m.mu.Lock()
	ws := k.findWorkspaceByTargetRLocked(wsTarget)
	if ws == nil || ws.WorkspaceTab == nil || ws.Layout == nil {
		m.mu.Unlock()
		return ResolvedPane{}, appport.NewError(appport.CodeNotFound, "workspace not found")
	}
	ws.Layout.BalanceRatios()
	ws.ZoomedPaneID = 0
	rp := k.resolvedPaneRLocked(ws, activePaneRLocked(ws))
	if rp.WorkspaceID == 0 {
		rp.WorkspaceID = ws.ID
		rp.WorkspaceRef = ws.ScopeRef()
		rp.TabID = ws.WorkspaceTab.ID
		rp.TabRef = TabRef(ws.ID, ws.WorkspaceTab.ID)
		rp.PaneID = ws.ActivePaneID
		rp.PaneRef = PaneRef(ws.ID, ws.WorkspaceTab.ID, ws.ActivePaneID)
	}
	m.mu.Unlock()
	m.emitChange()
	return rp, nil
}

// SetSyncInput enables, disables, or toggles broadcast input on wsTarget's active tab.
func (k *Kernel) SetSyncInput(wsTarget, mode string) (wsID, tabID int, enabled bool, err error) {
	if err := k.requireManager(); err != nil {
		return 0, 0, false, err
	}
	m := k.m
	m.mu.Lock()
	ws := k.findWorkspaceByTargetRLocked(wsTarget)
	if ws == nil || ws.WorkspaceTab == nil {
		m.mu.Unlock()
		return 0, 0, false, appport.NewError(appport.CodeNotFound, "workspace not found")
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "on", "true", "1", "enable":
		ws.WorkspaceTab.SyncInput = true
	case "off", "false", "0", "disable":
		ws.WorkspaceTab.SyncInput = false
	default:
		ws.WorkspaceTab.SyncInput = !ws.WorkspaceTab.SyncInput
	}
	wsID = ws.ID
	tabID = ws.WorkspaceTab.ID
	enabled = ws.WorkspaceTab.SyncInput
	m.mu.Unlock()
	m.emitChange()
	return wsID, tabID, enabled, nil
}

// Popup opens, toggles, or closes a floating terminal popup in opts.Target's workspace.
func (k *Kernel) Popup(opts KernelPopupOptions) (KernelPopupResult, error) {
	if err := k.requireManager(); err != nil {
		return KernelPopupResult{}, err
	}
	ws, err := k.ResolveWorkspaceTarget(opts.Target)
	if err != nil {
		return KernelPopupResult{}, err
	}
	if opts.Close {
		k.m.ClosePopup(ws.ID)
		return KernelPopupResult{WorkspaceID: ws.ID, Visible: false}, nil
	}
	fp, err := k.m.OpenOrTogglePopup(PopupOptions{
		WorkspaceID: ws.ID,
		Cmd:         opts.Cmd,
		Dir:         opts.Dir,
		Title:       opts.Title,
		WidthPct:    opts.WidthPct,
		HeightPct:   opts.HeightPct,
		CloseOnExit: opts.CloseOnExit,
		Toggle:      opts.Toggle,
		ExtraEnv:    append([]string(nil), opts.ExtraEnv...),
	})
	if err != nil {
		return KernelPopupResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
	}
	res := KernelPopupResult{
		WorkspaceID: ws.ID,
		Visible:     fp != nil && fp.Visible,
	}
	if fp != nil {
		res.Title = fp.Title
		if fp.Pane != nil {
			res.PaneID = fp.Pane.ID
			res.PaneUID = fp.Pane.UID
		}
	}
	return res, nil
}

// --- Tab & Workspace Mutations ---

// CreateTab adds a new tab in opts.Workspace and returns snapshots of the new tab and pane.
func (k *Kernel) CreateTab(opts KernelCreateTabOptions) (KernelTabInfo, KernelPaneInfo, error) {
	if err := k.requireManager(); err != nil {
		return KernelTabInfo{}, KernelPaneInfo{}, err
	}
	kind := opts.Kind
	if kind == "" {
		kind = PaneAgent
	}
	m := k.m
	m.mu.Lock()
	ws := k.findWorkspaceByTargetRLocked(opts.Workspace)
	if ws == nil {
		m.mu.Unlock()
		return KernelTabInfo{}, KernelPaneInfo{}, appport.NewError(appport.CodeNotFound, "workspace not found")
	}
	prevTab := ws.WorkspaceTab
	p := m.newWorkspaceTabWithOptsLocked(ws, kind, opts.TermOpts.toInternal())
	tab := p.tab
	if title := strings.TrimSpace(opts.Title); title != "" {
		tab.Title = title
	}
	if opts.Focus != nil && !*opts.Focus && prevTab != nil {
		ws.WorkspaceTab = prevTab
	}
	tabInfo := k.tabInfoRLocked(ws, tab)
	paneInfo := k.paneInfoRLocked(ws, p, true)
	m.mu.Unlock()

	m.emitChange()
	return tabInfo, paneInfo, nil
}

// SwitchTab activates the resolved (workspace, tab) pair.
func (k *Kernel) SwitchTab(wsSpec, tabSpec string) (ResolvedPane, error) {
	if err := k.requireManager(); err != nil {
		return ResolvedPane{}, err
	}
	m := k.m
	m.mu.Lock()
	ws, tab, err := k.resolveWorkspaceAndTabRLocked(wsSpec, tabSpec)
	if err != nil {
		m.mu.Unlock()
		return ResolvedPane{}, err
	}
	m.activeWSID = ws.ID
	ws.WorkspaceTab = tab
	ap := ws.Panes[tab.ActivePaneID]
	var rp ResolvedPane
	if ap != nil {
		rp = k.resolvedPaneRLocked(ws, ap)
	} else {
		rp = ResolvedPane{
			WorkspaceID:  ws.ID,
			WorkspaceRef: ws.ScopeRef(),
			TabID:        tab.ID,
			TabRef:       TabRef(ws.ID, tab.ID),
			PaneID:       tab.ActivePaneID,
			PaneRef:      PaneRef(ws.ID, tab.ID, tab.ActivePaneID),
		}
	}
	m.mu.Unlock()
	m.emitChange()
	return rp, nil
}

// RenameTab sets (or clears) the title of the resolved (workspace, tab) pair.
func (k *Kernel) RenameTab(wsSpec, tabSpec, title string) (wsID, tabID int, err error) {
	if err := k.requireManager(); err != nil {
		return 0, 0, err
	}
	m := k.m
	m.mu.Lock()
	ws, tab, err := k.resolveWorkspaceAndTabRLocked(wsSpec, tabSpec)
	if err != nil {
		m.mu.Unlock()
		return 0, 0, err
	}
	tab.Title = strings.TrimSpace(title)
	wsID, tabID = ws.ID, tab.ID
	m.mu.Unlock()
	m.emitChange()
	return wsID, tabID, nil
}

// CloseTab closes the resolved (workspace, tab) pair unless busy (when force=false).
func (k *Kernel) CloseTab(wsSpec, tabSpec string, force bool) (wsID, tabID int, err error) {
	if err := k.requireManager(); err != nil {
		return 0, 0, err
	}
	m := k.m
	m.mu.Lock()
	ws, tab, err := k.resolveWorkspaceAndTabRLocked(wsSpec, tabSpec)
	if err != nil {
		m.mu.Unlock()
		return 0, 0, err
	}
	if !force {
		for _, id := range tab.allPaneIDs() {
			if busy, reason := kernelPaneBusyRLocked(ws.Panes[id]); busy {
				m.mu.Unlock()
				return 0, 0, appport.NewError(appport.CodeBusy, reason)
			}
		}
	}
	wsID, tabID = ws.ID, tab.ID
	m.mu.Unlock()
	if err := m.CloseWorkspaceTab(wsID, tabID); err != nil {
		return 0, 0, appport.NewError(appport.CodeInvalidArgument, err.Error())
	}
	return wsID, tabID, nil
}

// RenameWorkspaceTarget sets (or clears) the display title of the resolved workspace.
func (k *Kernel) RenameWorkspaceTarget(target, title string) (int, error) {
	if err := k.requireManager(); err != nil {
		return 0, err
	}
	m := k.m
	m.mu.Lock()
	ws := k.findWorkspaceByTargetRLocked(target)
	if ws == nil {
		m.mu.Unlock()
		return 0, appport.NewError(appport.CodeNotFound, "workspace not found")
	}
	ws.Title = strings.TrimSpace(title)
	wsID := ws.ID
	m.mu.Unlock()
	m.emitChange()
	return wsID, nil
}

// CloseWorkspaceTarget closes the resolved workspace (checking busy panes when
// !Force) and optionally removes its git worktree outside WorkspaceManager.mu.
func (k *Kernel) CloseWorkspaceTarget(ctx context.Context, target string, opts KernelCloseWorkspaceOptions) (int, string, error) {
	if err := k.requireManager(); err != nil {
		return 0, "", err
	}
	m := k.m
	m.mu.Lock()
	ws := k.findWorkspaceByTargetRLocked(target)
	if ws == nil {
		m.mu.Unlock()
		return 0, "", appport.NewError(appport.CodeNotFound, "workspace not found")
	}
	if !opts.Force {
		for _, p := range ws.Panes {
			if busy, reason := kernelPaneBusyRLocked(p); busy {
				m.mu.Unlock()
				return 0, "", appport.NewError(appport.CodeBusy, reason)
			}
		}
	}
	wsID := ws.ID
	isWT := ws.IsWorktree
	wtRoot := ws.Root
	m.mu.Unlock()

	if err := m.CloseWorkspace(wsID); err != nil {
		return 0, "", appport.NewError(appport.CodeInvalidArgument, err.Error())
	}
	msg := ""
	if opts.RemoveWorktree && isWT {
		if err := m.RemoveWorktreeWithOptions(ctx, wtRoot, nil, WorktreeRemoveOptions{
			NoTeardown: opts.NoTeardown,
			Force:      opts.Force,
		}); err != nil {
			msg = err.Error()
		} else {
			msg = "worktree removed: " + wtRoot
		}
	}
	return wsID, msg, nil
}
