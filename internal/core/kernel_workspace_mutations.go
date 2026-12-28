package core

import (
	"context"
	"fmt"
	"math"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/events"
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
	Width       int
	Height      int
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

// SetSyncInput enables, disables, or toggles broadcast input on wsTarget's active tab
// (or on the specific tab when wsTarget is a scoped tab ref or tab UID).
func (k *Kernel) SetSyncInput(wsTarget, mode string) (wsID, tabID int, enabled bool, err error) {
	return k.SetSyncInputTab(wsTarget, "", mode)
}

// SetSyncInputTab enables, disables, or toggles broadcast input on the resolved (workspace, tab).
func (k *Kernel) SetSyncInputTab(wsSpec, tabSpec, mode string) (wsID, tabID int, enabled bool, err error) {
	if err := k.requireManager(); err != nil {
		return 0, 0, false, err
	}
	m := k.m
	m.mu.Lock()
	wsTrim := strings.TrimSpace(wsSpec)
	tabTrim := strings.TrimSpace(tabSpec)
	if tabTrim == "" && wsTrim != "" {
		if ValidEntityUID(wsTrim, UIDPrefixTab) {
			wsTrim, tabTrim = "", wsTrim
		} else if ref, ok := ParseScopedRef(wsTrim); ok && ref.Kind == ScopedRefTab {
			wsTrim, tabTrim = "", wsTrim
		}
	}
	ws, tab, rErr := k.resolveWorkspaceAndTabRLocked(wsTrim, tabTrim)
	if rErr != nil {
		m.mu.Unlock()
		return 0, 0, false, rErr
	}
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "on", "true", "1", "enable":
		tab.SyncInput = true
	case "off", "false", "0", "disable":
		tab.SyncInput = false
	default:
		tab.SyncInput = !tab.SyncInput
	}
	wsID = ws.ID
	tabID = tab.ID
	enabled = tab.SyncInput
	m.mu.Unlock()
	m.emitChange()
	return wsID, tabID, enabled, nil
}

// SetSplitRatio sets the exact split ratio (clamped to [0.15, 0.85]) on the BSP
// divider separating LeftPaneID/RightPaneID or the matching ancestor split of
// req.Target along req.Axis.
func (k *Kernel) SetSplitRatio(req appport.SetSplitRatioRequest) error {
	if err := k.requireManager(); err != nil {
		return err
	}
	var wantAxis SplitAxis
	hasAxis := false
	switch strings.ToLower(strings.TrimSpace(req.Axis)) {
	case "":
	case "horizontal", "h":
		wantAxis = SplitHorizontal
		hasAxis = true
	case "vertical", "v":
		wantAxis = SplitVertical
		hasAxis = true
	default:
		return appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("invalid split axis %q (expected horizontal or vertical)", req.Axis))
	}

	target := strings.TrimSpace(req.Target)
	if target != "" {
		target = k.PreResolveAgentTarget(target)
	}

	m := k.m
	m.mu.Lock()
	var ws *Workspace
	var tab *WorkspaceTab
	var splitNode *LayoutNode

	if req.LeftPaneID > 0 && req.RightPaneID > 0 {
		if strings.TrimSpace(req.Workspace) != "" || strings.TrimSpace(req.Tab) != "" {
			var err error
			ws, tab, err = k.resolveWorkspaceAndTabRLocked(req.Workspace, req.Tab)
			if err != nil {
				m.mu.Unlock()
				return err
			}
			splitNode = findSeparatingSplitNode(tab.Layout, req.LeftPaneID, req.RightPaneID)
		} else {
			for _, candWS := range m.workspaces {
				for _, candTab := range candWS.tabs {
					if candTab == nil || candTab.Layout == nil {
						continue
					}
					if n := findSeparatingSplitNode(candTab.Layout, req.LeftPaneID, req.RightPaneID); n != nil {
						ws = candWS
						tab = candTab
						splitNode = n
						break
					}
				}
				if splitNode != nil {
					break
				}
			}
		}
	} else if target != "" {
		var p *Pane
		var err error
		ws, p, err = k.resolveTargetRLocked(target)
		if err != nil {
			m.mu.Unlock()
			return err
		}
		if p == nil || p.tab == nil || p.tab.Layout == nil {
			m.mu.Unlock()
			return appport.NewError(appport.CodeNotFound, "target pane has no split layout")
		}
		tab = p.tab
		splitNode = findAncestorSplitNode(tab.Layout, p.ID, hasAxis, wantAxis)
	} else {
		var err error
		ws, tab, err = k.resolveWorkspaceAndTabRLocked(req.Workspace, req.Tab)
		if err != nil {
			m.mu.Unlock()
			return err
		}
		if tab.Layout != nil && !tab.Layout.IsLeaf() {
			if !hasAxis || tab.Layout.Axis == wantAxis {
				splitNode = tab.Layout
			} else if tab.ActivePaneID > 0 {
				splitNode = findAncestorSplitNode(tab.Layout, tab.ActivePaneID, true, wantAxis)
			}
		}
	}

	if splitNode == nil || ws == nil || tab == nil {
		m.mu.Unlock()
		return appport.NewError(appport.CodeNotFound, "matching split divider not found")
	}
	ratio := req.Ratio
	if math.IsNaN(ratio) || math.IsInf(ratio, 0) {
		m.mu.Unlock()
		return appport.NewError(appport.CodeInvalidArgument, "split ratio must be a finite number")
	}
	clamped := clampRatio(ratio)
	splitNode.Ratio = clamped
	wsID, tabID := ws.ID, tab.ID
	m.mu.Unlock()

	m.publishEvent(events.Event{
		Type:        "layout.changed",
		WorkspaceID: wsID,
		TabID:       tabID,
		Detail:      fmt.Sprintf("split_ratio=%.4f", clamped),
	})
	m.emitChange()
	return nil
}

// MoveTab reorders req.TabID within the resolved workspace to 0-based req.NewIndex.
func (k *Kernel) MoveTab(req appport.MoveTabRequest) error {
	if err := k.requireManager(); err != nil {
		return err
	}
	if req.TabID <= 0 {
		return appport.NewError(appport.CodeInvalidArgument, "tabId must be positive")
	}
	m := k.m
	wsID := req.WorkspaceID
	m.mu.RLock()
	if wsID <= 0 {
		ws, _, err := k.resolveWorkspaceAndTabRLocked(req.Workspace, "")
		if err != nil {
			m.mu.RUnlock()
			return err
		}
		wsID = ws.ID
	}
	_, oldIdx := m.findWorkspaceTabLocked(wsID, req.TabID)
	m.mu.RUnlock()
	if oldIdx < 0 {
		return appport.NewError(appport.CodeNotFound, fmt.Sprintf("tab %d not found in workspace %d", req.TabID, wsID))
	}
	if !m.MoveWorkspaceTab(wsID, req.TabID, req.NewIndex) {
		return nil
	}
	m.publishEvent(events.Event{
		Type:        "tab.moved",
		WorkspaceID: wsID,
		TabID:       req.TabID,
		Detail:      fmt.Sprintf("index=%d", req.NewIndex),
	})
	return nil
}

func findSeparatingSplitNode(root *LayoutNode, leftPaneID, rightPaneID int) *LayoutNode {
	if root == nil || root.IsLeaf() {
		return nil
	}
	leftHasL := root.Left.FindLeaf(leftPaneID) != nil
	rightHasR := root.Right.FindLeaf(rightPaneID) != nil
	if leftHasL && rightHasR {
		return root
	}
	leftHasR := root.Left.FindLeaf(rightPaneID) != nil
	rightHasL := root.Right.FindLeaf(leftPaneID) != nil
	if leftHasR && rightHasL {
		return root
	}
	if n := findSeparatingSplitNode(root.Left, leftPaneID, rightPaneID); n != nil {
		return n
	}
	return findSeparatingSplitNode(root.Right, leftPaneID, rightPaneID)
}

func findAncestorSplitNode(root *LayoutNode, paneID int, filterAxis bool, axis SplitAxis) *LayoutNode {
	if root == nil || paneID <= 0 {
		return nil
	}
	var path []*LayoutNode
	var walk func(*LayoutNode) bool
	walk = func(cur *LayoutNode) bool {
		if cur == nil {
			return false
		}
		path = append(path, cur)
		if cur.IsLeaf() {
			if cur.PaneID == paneID {
				return true
			}
			path = path[:len(path)-1]
			return false
		}
		if walk(cur.Left) || walk(cur.Right) {
			return true
		}
		path = path[:len(path)-1]
		return false
	}
	if !walk(root) {
		return nil
	}
	for i := len(path) - 2; i >= 0; i-- {
		if !filterAxis || path[i].Axis == axis {
			return path[i]
		}
	}
	return nil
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
		res.Width = fp.WidthPct
		res.Height = fp.HeightPct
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
		kind = PaneTerminal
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
