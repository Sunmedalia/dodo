package server

import (
	"context"
	"strings"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/server/muxrpc"
)

// Resolve only registered agent IDs on the daemon host without holding core locks.
// Never treat the ID as shell input.
func (d *ControlDispatcher) resolveHookedProgram(root string, extraPaths []string, agent string, kind core.PaneKind, opts *core.KernelTerminalSpawnOpts) error {
	if agent == "" {
		return nil
	}
	if kind != core.PaneTerminal || opts.Cmd != "" {
		return invalidControl("--agent requires a terminal and cannot be combined with a command")
	}
	id, err := config.NormalizeHookAgentID(agent)
	if err != nil {
		return invalidControl(err.Error())
	}
	resolver := d.k.ToolResolver()
	for _, h := range config.LaunchableHarnesses(root, extraPaths, resolver, nil) {
		if h.ID != id {
			continue
		}
		opts.Program = h.BinaryPath
		if opts.Title == "" {
			opts.Title = h.Name
		}
		return nil
	}
	return invalidControl("cannot launch " + id + ": check the CLI installation and dodo hook status")
}

// --- New Workspace / Kill Workspace ---

func (d *ControlDispatcher) NewWorkspaceDomain(ctx context.Context, req muxrpc.NewWorkspaceRequest) (muxrpc.WorkspaceInfo, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.WorkspaceInfo{}, err
	}
	kind := core.PaneTerminal
	if req.Kind != "" {
		k, ok := core.NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
		if !ok {
			return muxrpc.WorkspaceInfo{}, invalidControl("unknown pane kind " + req.Kind)
		}
		kind = k
	}
	agent := strings.TrimSpace(req.AgentID)
	if agent != "" {
		var checkOpts core.KernelTerminalSpawnOpts
		if err := d.resolveHookedProgram(d.k.Root(), d.k.ExtraPaths(), agent, kind, &checkOpts); err != nil {
			return muxrpc.WorkspaceInfo{}, err
		}
	}
	var ws *core.Workspace
	var err error
	if strings.TrimSpace(req.Worktree) != "" {
		ws, _, err = d.m.CreateWorktreeWorkspaceWithOptions(ctx, core.WorktreeCreateOptions{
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
			d.m.RenameWorkspace(ws.ID, title)
		}
	} else {
		ws, _ = d.m.CreateSharedWorkspace(req.Title, kind)
	}
	if agent != "" && ws != nil {
		var termOpts core.KernelTerminalSpawnOpts
		if err := d.resolveHookedProgram(ws.Root, d.k.ExtraPaths(), agent, kind, &termOpts); err == nil {
			prevUID := ""
			if prev := ws.ActivePane(); prev != nil {
				prevUID = prev.UID
			}
			focus := true
			if _, _, tabErr := d.k.CreateTab(core.KernelCreateTabOptions{
				Workspace: core.WorkspaceRef(ws.ID),
				Kind:      core.PaneTerminal,
				Title:     termOpts.Title,
				Focus:     &focus,
				TermOpts:  termOpts,
			}); tabErr == nil && prevUID != "" {
				_, _ = d.k.ClosePaneTarget(prevUID, true)
			}
		}
	}
	wi, err := d.k.SnapshotWorkspaceByID(ws.ID)
	if err != nil {
		return muxrpc.WorkspaceInfo{}, err
	}
	return kernelWorkspaceToMuxRPC(wi, true), nil
}

func (d *ControlDispatcher) KillWorkspaceDomain(ctx context.Context, req muxrpc.TargetRequest) (muxrpc.OKResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.OKResult{}, err
	}
	wsID, msg, err := d.k.CloseWorkspaceTarget(ctx, req.Target, core.KernelCloseWorkspaceOptions{
		Force:          req.Force,
		RemoveWorktree: req.RemoveWorktree,
		NoTeardown:     req.NoTeardown,
	})
	if err != nil {
		return muxrpc.OKResult{}, err
	}
	return muxrpc.OKResult{OK: true, WorkspaceRef: core.WorkspaceRef(wsID), WorkspaceID: wsID, Message: msg}, nil
}

// --- Tabs (3-Tier Model Parity) ---

func (d *ControlDispatcher) NewTabDomain(req muxrpc.NewTabRequest) (muxrpc.NewTabResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.NewTabResult{}, err
	}
	kind := core.PaneTerminal
	if req.Kind != "" {
		k, ok := core.NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
		if !ok {
			return muxrpc.NewTabResult{}, invalidControl("unknown pane kind " + req.Kind)
		}
		kind = k
	}
	var termOpts core.KernelTerminalSpawnOpts
	termOpts.BotID = strings.TrimSpace(req.BotID)
	if req.Agent != "" {
		ws, err := d.k.ResolveWorkspaceTarget(req.Workspace)
		if err != nil {
			return muxrpc.NewTabResult{}, err
		}
		if err := d.resolveHookedProgram(ws.Root, d.k.ExtraPaths(), req.Agent, kind, &termOpts); err != nil {
			return muxrpc.NewTabResult{}, err
		}
	}
	tabInfo, paneInfo, err := d.k.CreateTab(core.KernelCreateTabOptions{
		Workspace: req.Workspace,
		Kind:      kind,
		Title:     req.Title,
		Focus:     req.Focus,
		TermOpts:  termOpts,
	})
	if err != nil {
		return muxrpc.NewTabResult{}, err
	}
	return muxrpc.NewTabResult{
		Tab:  kernelTabToMuxRPC(tabInfo),
		Pane: kernelPaneToMuxRPC(paneInfo, true),
	}, nil
}

func (d *ControlDispatcher) ListTabsDomain(req muxrpc.ListTabsRequest) (muxrpc.ListTabsResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.ListTabsResult{}, err
	}
	wsID, tabs, err := d.k.SnapshotTabs(req.Workspace)
	if err != nil {
		return muxrpc.ListTabsResult{}, err
	}
	out := make([]muxrpc.TabInfo, 0, len(tabs))
	for _, t := range tabs {
		out = append(out, kernelTabToMuxRPC(t))
	}
	return muxrpc.ListTabsResult{
		WorkspaceID: wsID,
		Tabs:        out,
	}, nil
}

func (d *ControlDispatcher) SwitchTabDomain(req muxrpc.SwitchTabRequest) (muxrpc.OKResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.OKResult{}, err
	}
	rp, err := d.k.SwitchTab(req.Workspace, req.Tab)
	if err != nil {
		return muxrpc.OKResult{}, err
	}
	return muxrpc.OKResult{
		OK:           true,
		WorkspaceRef: rp.WorkspaceRef,
		TabRef:       rp.TabRef,
		PaneRef:      rp.PaneRef,
		PaneUID:      rp.PaneUID,
		WorkspaceID:  rp.WorkspaceID,
		TabID:        rp.TabID,
		PaneID:       rp.PaneID,
	}, nil
}

func (d *ControlDispatcher) RenameTabDomain(req muxrpc.RenameRequest) (muxrpc.OKResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.OKResult{}, err
	}
	wsID, tabID, err := d.k.RenameTab(req.Workspace, req.Tab, req.Title)
	if err != nil {
		return muxrpc.OKResult{}, err
	}
	return muxrpc.OKResult{
		OK:           true,
		WorkspaceRef: core.WorkspaceRef(wsID),
		TabRef:       core.TabRef(wsID, tabID),
		WorkspaceID:  wsID,
		TabID:        tabID,
	}, nil
}

func (d *ControlDispatcher) KillTabDomain(req muxrpc.KillTabRequest) (muxrpc.OKResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.OKResult{}, err
	}
	wsID, tabID, err := d.k.CloseTab(req.Workspace, req.Tab, req.Force)
	if err != nil {
		return muxrpc.OKResult{}, err
	}
	return muxrpc.OKResult{
		OK:           true,
		WorkspaceRef: core.WorkspaceRef(wsID),
		TabRef:       core.TabRef(wsID, tabID),
		WorkspaceID:  wsID,
		TabID:        tabID,
	}, nil
}

// --- Rename Workspace ---

func (d *ControlDispatcher) RenameWorkspaceDomain(req muxrpc.RenameRequest) (muxrpc.OKResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.OKResult{}, err
	}
	target := req.Workspace
	if target == "" {
		target = req.Target
	}
	wsID, err := d.k.RenameWorkspaceTarget(target, req.Title)
	if err != nil {
		return muxrpc.OKResult{}, err
	}
	return muxrpc.OKResult{OK: true, WorkspaceID: wsID}, nil
}
