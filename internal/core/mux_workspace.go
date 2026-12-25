package core

import (
	"context"
	"strings"

	"dodo/internal/config"
	"dodo/internal/core/muxrpc"
	"dodo/internal/terminal"
	"dodo/internal/toolpath"
)

// Resolve only registered agent IDs on the daemon host without holding m.mu.
// Never treat the ID as shell input.
func (mx *muxService) resolveHookedProgram(root string, extraPaths []string, agent string, kind PaneKind, opts *terminalSpawnOpts) error {
	m := mx.m
	if agent == "" {
		return nil
	}
	if kind != PaneTerminal || opts.Cmd != "" {
		return invalidControl("--agent requires a terminal and cannot be combined with a command")
	}
	id, err := config.NormalizeHookAgentID(agent)
	if err != nil {
		return invalidControl(err.Error())
	}
	var resolver *toolpath.Resolver
	if m.backend != nil {
		resolver = m.backend.ToolResolver()
	}
	for _, h := range config.LaunchableHarnesses(root, extraPaths, resolver, nil) {
		if h.ID != id {
			continue
		}
		opts.program = h.BinaryPath
		if opts.Title == "" {
			opts.Title = h.Name
		}
		return nil
	}
	return invalidControl("cannot launch " + id + ": check the CLI installation and dodo hook status")
}

// --- New Workspace / Kill Workspace ---

func (mx *muxService) NewWorkspaceDomain(ctx context.Context, req muxrpc.NewWorkspaceRequest) (muxrpc.WorkspaceInfo, error) {
	m := mx.m
	kind := PaneAgent
	if req.Kind != "" {
		k, ok := NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
		if !ok {
			return muxrpc.WorkspaceInfo{}, invalidControl("unknown pane kind " + req.Kind)
		}
		kind = k
	}
	if req.AgentID != "" {
		m.mu.RLock()
		allowed := config.SelectsNativeAgent(m.cfg.Agents, req.AgentID)
		m.mu.RUnlock()
		if !allowed {
			return muxrpc.WorkspaceInfo{}, invalidControl("external ACP agents are disabled; built-in dodo agent is active")
		}
	}
	var ws *Workspace
	var err error
	if strings.TrimSpace(req.Worktree) != "" {
		ws, _, err = m.CreateWorktreeWorkspaceWithOptions(ctx, WorktreeCreateOptions{
			Name:        req.Worktree,
			InitialKind: kind,
			Activate:    true,
			NoSetup:     req.NoSetup,
			WaitSetup:   req.WaitSetup,
		})
		if err != nil {
			return muxrpc.WorkspaceInfo{}, invalidControl(err.Error())
		}
		if title := strings.TrimSpace(req.Title); title != "" {
			m.RenameWorkspace(ws.ID, title)
		}
	} else {
		ws, _ = m.CreateSharedWorkspace(req.Title, kind)
	}
	if req.AgentID != "" {
		if ag := ws.PrimaryAgent(); ag != nil {
			if err := ag.SwitchAgent(req.AgentID); err != nil {
				return muxrpc.WorkspaceInfo{}, invalidControl(err.Error())
			}
		}
	}
	m.mu.RLock()
	wi, tasks := mx.wsInfoWithInspectLocked(ws)
	m.mu.RUnlock()
	applyInspectTasks([]*muxrpc.WorkspaceInfo{&wi}, tasks)
	return wi, nil
}

func (mx *muxService) KillWorkspaceDomain(ctx context.Context, req muxrpc.TargetRequest) (muxrpc.OKResult, error) {
	m := mx.m
	m.mu.Lock()
	ws := mx.findWorkspaceByTargetLocked(req.Target)
	if ws == nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, notFoundControl("workspace not found")
	}
	if !req.Force {
		for _, p := range ws.Panes {
			if busy, reason := paneBusyForMuxLocked(p); busy {
				m.mu.Unlock()
				return muxrpc.OKResult{}, busyControl(reason)
			}
		}
	}
	wsID := ws.ID
	isWT := ws.IsWorktree
	wtRoot := ws.Root
	m.mu.Unlock()

	if err := m.CloseWorkspace(wsID); err != nil {
		return muxrpc.OKResult{}, invalidControl(err.Error())
	}
	msg := ""
	if req.RemoveWorktree && isWT {
		if err := m.RemoveWorktreeWithOptions(ctx, wtRoot, nil, WorktreeRemoveOptions{
			NoTeardown: req.NoTeardown,
			Force:      req.Force,
		}); err != nil {
			msg = err.Error()
		} else {
			msg = "worktree removed: " + wtRoot
		}
	}
	return muxrpc.OKResult{OK: true, WorkspaceRef: WorkspaceRef(wsID), WorkspaceID: wsID, Message: msg}, nil
}

// --- Tabs (3-Tier Model Parity) ---

func (mx *muxService) NewTabDomain(req muxrpc.NewTabRequest) (muxrpc.NewTabResult, error) {
	m := mx.m
	kind := PaneAgent
	if req.Agent != "" {
		kind = PaneTerminal
	}
	if req.Kind != "" {
		k, ok := NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
		if !ok {
			return muxrpc.NewTabResult{}, invalidControl("unknown pane kind " + req.Kind)
		}
		kind = k
	}
	var opts terminalSpawnOpts
	if req.Agent != "" {
		m.mu.RLock()
		ws := mx.findWorkspaceByTargetLocked(req.Workspace)
		if ws == nil {
			m.mu.RUnlock()
			return muxrpc.NewTabResult{}, notFoundControl("workspace not found")
		}
		root := ws.Root
		extraPaths := append([]string(nil), m.cfg.ExtraPaths...)
		m.mu.RUnlock()
		if err := mx.resolveHookedProgram(root, extraPaths, req.Agent, kind, &opts); err != nil {
			return muxrpc.NewTabResult{}, err
		}
	}
	m.mu.Lock()
	ws := mx.findWorkspaceByTargetLocked(req.Workspace)
	if ws == nil {
		m.mu.Unlock()
		return muxrpc.NewTabResult{}, notFoundControl("workspace not found")
	}
	prevTab := ws.WorkspaceTab
	p := m.newWorkspaceTabWithOptsLocked(ws, kind, opts)
	tab := p.tab
	if title := strings.TrimSpace(req.Title); title != "" {
		tab.Title = title
	}
	if req.Focus != nil && !*req.Focus && prevTab != nil {
		ws.WorkspaceTab = prevTab
	}
	paneInfo, meta := mx.paneInfoLocked(ws, p)
	tabIdx := len(ws.tabs)
	tabInfo := muxrpc.TabInfo{
		Ref:           TabRef(ws.ID, tab.ID),
		UID:           tab.UID,
		WorkspaceRef:  WorkspaceRef(ws.ID),
		ActivePaneRef: PaneRef(ws.ID, tab.ID, tab.ActivePaneID),
		ID:            tab.ID,
		WorkspaceID:   ws.ID,
		Index:         tabIdx,
		Title:         tabTitleLocked(ws, tab),
		Active:        tab == ws.WorkspaceTab,
		ActivePaneID:  tab.ActivePaneID,
		ZoomedPaneID:  tab.ZoomedPaneID,
		PaneCount:     len(tab.allPaneIDs()),
		HiddenCount:   len(tab.Hidden),
	}
	m.mu.Unlock()

	if meta != nil {
		insp := terminal.InspectSnapshot(*meta)
		paneInfo.Foreground = insp.Foreground
		if insp.Agent != "" {
			paneInfo.DetectedAgent = &muxrpc.AgentBadge{ID: insp.Agent, Name: insp.AgentName}
		}
	}
	m.emitChange()
	return muxrpc.NewTabResult{Tab: tabInfo, Pane: paneInfo}, nil
}

func (mx *muxService) ListTabsDomain(req muxrpc.ListTabsRequest) (muxrpc.ListTabsResult, error) {
	m := mx.m
	m.mu.RLock()
	defer m.mu.RUnlock()
	ws := mx.findWorkspaceByTargetLocked(req.Workspace)
	if ws == nil {
		return muxrpc.ListTabsResult{}, notFoundControl("workspace not found")
	}
	return muxrpc.ListTabsResult{
		WorkspaceID: ws.ID,
		Tabs:        mx.wsTabsInfoLocked(ws),
	}, nil
}

func (mx *muxService) SwitchTabDomain(req muxrpc.SwitchTabRequest) (muxrpc.OKResult, error) {
	m := mx.m
	m.mu.Lock()
	ws, tab, err := mx.resolveWorkspaceAndTabLocked(req.Workspace, req.Tab)
	if err != nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, err
	}
	m.activeWSID = ws.ID
	ws.WorkspaceTab = tab
	wsID, tabID, paneID := ws.ID, tab.ID, tab.ActivePaneID
	paneUID := ""
	if ap := ws.Panes[paneID]; ap != nil {
		paneUID = ap.UID
	}
	m.mu.Unlock()
	m.emitChange()
	return muxrpc.OKResult{
		OK:           true,
		WorkspaceRef: WorkspaceRef(wsID),
		TabRef:       TabRef(wsID, tabID),
		PaneRef:      PaneRef(wsID, tabID, paneID),
		PaneUID:      paneUID,
		WorkspaceID:  wsID,
		TabID:        tabID,
		PaneID:       paneID,
	}, nil
}

func (mx *muxService) RenameTabDomain(req muxrpc.RenameRequest) (muxrpc.OKResult, error) {
	m := mx.m
	m.mu.Lock()
	ws, tab, err := mx.resolveWorkspaceAndTabLocked(req.Workspace, req.Tab)
	if err != nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, err
	}
	tab.Title = strings.TrimSpace(req.Title)
	wsID, tabID := ws.ID, tab.ID
	m.mu.Unlock()
	m.emitChange()
	return muxrpc.OKResult{
		OK:           true,
		WorkspaceRef: WorkspaceRef(wsID),
		TabRef:       TabRef(wsID, tabID),
		WorkspaceID:  wsID,
		TabID:        tabID,
	}, nil
}

func (mx *muxService) KillTabDomain(req muxrpc.KillTabRequest) (muxrpc.OKResult, error) {
	m := mx.m
	m.mu.Lock()
	ws, tab, err := mx.resolveWorkspaceAndTabLocked(req.Workspace, req.Tab)
	if err != nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, err
	}
	if !req.Force {
		for _, id := range tab.allPaneIDs() {
			if busy, reason := paneBusyForMuxLocked(ws.Panes[id]); busy {
				m.mu.Unlock()
				return muxrpc.OKResult{}, busyControl(reason)
			}
		}
	}
	wsID, tabID := ws.ID, tab.ID
	m.mu.Unlock()
	if err := m.CloseWorkspaceTab(wsID, tabID); err != nil {
		return muxrpc.OKResult{}, invalidControl(err.Error())
	}
	return muxrpc.OKResult{
		OK:           true,
		WorkspaceRef: WorkspaceRef(wsID),
		TabRef:       TabRef(wsID, tabID),
		WorkspaceID:  wsID,
		TabID:        tabID,
	}, nil
}

// --- Rename Workspace ---

func (mx *muxService) RenameWorkspaceDomain(req muxrpc.RenameRequest) (muxrpc.OKResult, error) {
	m := mx.m
	target := req.Workspace
	if target == "" {
		target = req.Target
	}
	m.mu.Lock()
	ws := mx.findWorkspaceByTargetLocked(target)
	if ws == nil {
		m.mu.Unlock()
		return muxrpc.OKResult{}, notFoundControl("workspace not found")
	}
	ws.Title = strings.TrimSpace(req.Title)
	wsID := ws.ID
	m.mu.Unlock()
	m.emitChange()
	return muxrpc.OKResult{OK: true, WorkspaceID: wsID}, nil
}
