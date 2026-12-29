package server

import (
	"strings"

	"dodo/internal/core"
	"dodo/internal/server/muxrpc"
)

// --- Split ---

func (d *ControlDispatcher) SplitPaneDomain(req muxrpc.SplitRequest) (muxrpc.PaneInfo, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.PaneInfo{}, err
	}
	axis := core.SplitHorizontal
	if strings.EqualFold(strings.TrimSpace(req.Axis), "vertical") {
		axis = core.SplitVertical
	}
	kind := core.PaneTerminal
	if req.Kind != "" {
		k, ok := core.NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
		if !ok {
			return muxrpc.PaneInfo{}, invalidControl("unknown pane kind " + req.Kind)
		}
		kind = k
	}
	ratio := req.Ratio
	if ratio <= 0 {
		ratio = 0.50
	}

	termOpts := core.KernelTerminalSpawnOpts{
		Dir:   strings.TrimSpace(req.Dir),
		Title: strings.TrimSpace(req.Title),
		Cmd:   strings.TrimSpace(req.Cmd),
		BotID: strings.TrimSpace(req.BotID),
	}
	if req.Agent != "" {
		rp, err := d.k.ResolvePaneTarget(req.Target)
		if err != nil {
			return muxrpc.PaneInfo{}, err
		}
		if err := d.resolveHookedProgram(rp.WorkspaceRoot, d.k.ExtraPaths(), req.Agent, kind, &termOpts); err != nil {
			return muxrpc.PaneInfo{}, err
		}
	}

	info, err := d.k.SplitPane(core.KernelSplitOptions{
		Target:   req.Target,
		Axis:     axis,
		Kind:     kind,
		Ratio:    ratio,
		Before:   req.Before,
		Focus:    req.Focus,
		TermOpts: termOpts,
	})
	if err != nil {
		return muxrpc.PaneInfo{}, err
	}
	return kernelPaneToMuxRPC(info, true), nil
}

// --- Focus / Zoom / Resize / Layout ---

func (d *ControlDispatcher) FocusTargetDomain(req muxrpc.TargetRequest) (muxrpc.OKResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.OKResult{}, err
	}
	rp, err := d.k.FocusTarget(req.Target)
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

func (d *ControlDispatcher) ZoomPaneDomain(req muxrpc.ZoomRequest) (muxrpc.ZoomResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.ZoomResult{}, err
	}
	res, err := d.k.ZoomPane(req.Target, req.Mode)
	if err != nil {
		return muxrpc.ZoomResult{}, err
	}
	return muxrpc.ZoomResult{
		WorkspaceID:  res.WorkspaceID,
		PaneID:       res.PaneID,
		Zoomed:       res.Zoomed,
		ZoomedPaneID: res.ZoomedPaneID,
	}, nil
}

func (d *ControlDispatcher) ResizePaneDomain(req muxrpc.ResizeRequest) (muxrpc.OKResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.OKResult{}, err
	}
	if req.Cols != 0 || req.Rows != 0 {
		rp, err := d.k.ResizeTerminalPaneForClient(req.Target, req.ClientID, req.Cols, req.Rows)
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
	var dir core.NavDir
	switch strings.ToLower(strings.TrimSpace(req.Dir)) {
	case "left", "l":
		dir = core.DirLeft
	case "right", "r":
		dir = core.DirRight
	case "up", "u":
		dir = core.DirUp
	case "down", "d":
		dir = core.DirDown
	default:
		return muxrpc.OKResult{}, invalidControl("invalid resize direction " + req.Dir)
	}
	rp, ok, err := d.k.ResizePaneLayout(req.Target, dir, req.Step)
	if err != nil {
		return muxrpc.OKResult{}, err
	}
	return muxrpc.OKResult{
		OK:           ok,
		WorkspaceRef: rp.WorkspaceRef,
		TabRef:       rp.TabRef,
		PaneRef:      rp.PaneRef,
		PaneUID:      rp.PaneUID,
		WorkspaceID:  rp.WorkspaceID,
		TabID:        rp.TabID,
		PaneID:       rp.PaneID,
	}, nil
}

func (d *ControlDispatcher) ApplyLayoutPresetDomain(req muxrpc.LayoutPresetRequest) (muxrpc.OKResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.OKResult{}, err
	}
	preset := core.LayoutPreset(strings.ToLower(strings.TrimSpace(req.Preset)))
	switch preset {
	case "columns":
		preset = core.PresetEvenH
	case "rows":
		preset = core.PresetEvenV
	}
	wsID, tabID, err := d.k.ApplyLayoutPreset(req.Workspace, req.Tab, preset)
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

// --- Balance / Break / Join ---

func (d *ControlDispatcher) BalanceLayoutDomain(req muxrpc.TargetRequest) (muxrpc.OKResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.OKResult{}, err
	}
	rp, err := d.k.BalanceLayout(req.Target)
	if err != nil {
		return muxrpc.OKResult{}, err
	}
	return muxrpc.OKResult{
		OK:           true,
		WorkspaceRef: rp.WorkspaceRef,
		TabRef:       rp.TabRef,
		PaneRef:      rp.PaneRef,
		WorkspaceID:  rp.WorkspaceID,
		TabID:        rp.TabID,
		PaneID:       rp.PaneID,
	}, nil
}

func (d *ControlDispatcher) BreakPaneDomain(req muxrpc.BreakPaneRequest) (muxrpc.BreakPaneResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.BreakPaneResult{}, err
	}
	rp, err := d.k.ResolvePaneTarget(req.Target)
	if err != nil {
		return muxrpc.BreakPaneResult{}, err
	}
	newTab, err := d.m.Layouts().BreakPane(rp.PaneID, req.Title)
	if err != nil {
		return muxrpc.BreakPaneResult{}, invalidControl(err.Error())
	}
	tabInfo, paneInfo, err := d.k.SnapshotTabByID(rp.WorkspaceID, newTab.ID, rp.PaneID)
	if err != nil {
		return muxrpc.BreakPaneResult{}, err
	}
	return muxrpc.BreakPaneResult{
		OK:          true,
		WorkspaceID: rp.WorkspaceID,
		Tab:         kernelTabToMuxRPC(tabInfo),
		Pane:        kernelPaneToMuxRPC(paneInfo, false),
	}, nil
}

func (d *ControlDispatcher) JoinPaneDomain(req muxrpc.JoinPaneRequest) (muxrpc.OKResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.OKResult{}, err
	}
	if strings.TrimSpace(req.Source) == "" {
		return muxrpc.OKResult{}, invalidControl("source pane target is required")
	}
	src, err := d.k.ResolvePaneTarget(req.Source)
	if err != nil {
		return muxrpc.OKResult{}, err
	}
	dst, err := d.k.ResolvePaneTarget(req.Target)
	if err != nil {
		return muxrpc.OKResult{}, err
	}

	axis := core.SplitHorizontal
	switch strings.ToLower(strings.TrimSpace(req.Axis)) {
	case "vertical", "v", "down", "up", "rows":
		axis = core.SplitVertical
	}
	if err := d.m.Layouts().JoinPane(src.PaneID, dst.PaneID, axis, req.Ratio, req.Before); err != nil {
		return muxrpc.OKResult{}, invalidControl(err.Error())
	}
	paneRef := d.m.PaneRefByID(src.PaneID)
	tabID := 0
	if after, rErr := d.k.ResolvePaneByID(src.PaneID); rErr == nil {
		tabID = after.TabID
	}
	return muxrpc.OKResult{
		OK:           true,
		WorkspaceRef: core.WorkspaceRef(src.WorkspaceID),
		TabRef:       core.TabRef(src.WorkspaceID, tabID),
		PaneRef:      paneRef,
		PaneUID:      src.PaneUID,
		WorkspaceID:  src.WorkspaceID,
		TabID:        tabID,
		PaneID:       src.PaneID,
	}, nil
}
