package server

import (
	"context"
	"strings"

	"dodo/internal/core"
	"dodo/internal/server/muxrpc"
)

// --- Kill Pane (with Busy Safety Guard) ---

func (d *ControlDispatcher) KillPaneDomain(req muxrpc.TargetRequest) (muxrpc.OKResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.OKResult{}, err
	}
	rp, err := d.k.ClosePaneTarget(req.Target, req.Force)
	if err != nil {
		return muxrpc.OKResult{}, err
	}
	return muxrpc.OKResult{OK: true, WorkspaceID: rp.WorkspaceID, PaneID: rp.PaneID}, nil
}

// --- Hide / Show / Toggle (Dodo Keep-Alive Companion Feature) ---

func (d *ControlDispatcher) HidePaneDomain(req muxrpc.TargetRequest) (muxrpc.OKResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.OKResult{}, err
	}
	rp, err := d.k.HidePaneTarget(req.Target)
	if err != nil {
		return muxrpc.OKResult{}, err
	}
	return muxrpc.OKResult{OK: true, WorkspaceID: rp.WorkspaceID, PaneID: rp.PaneID}, nil
}

func (d *ControlDispatcher) ShowPaneDomain(req muxrpc.TargetRequest) (muxrpc.OKResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.OKResult{}, err
	}
	rp, err := d.k.ShowPaneTarget(req.Target)
	if err != nil {
		return muxrpc.OKResult{}, err
	}
	return muxrpc.OKResult{OK: true, WorkspaceID: rp.WorkspaceID, PaneID: rp.PaneID}, nil
}

func (d *ControlDispatcher) TogglePaneDomain(req muxrpc.ToggleRequest) (muxrpc.OKResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.OKResult{}, err
	}
	kind, ok := core.NormalizePaneKind(strings.ToLower(strings.TrimSpace(req.Kind)))
	if !ok {
		return muxrpc.OKResult{}, invalidControl("unknown pane kind " + req.Kind)
	}
	rp, action, err := d.k.TogglePaneKind(req.Workspace, kind)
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
		Message:      action,
	}, nil
}

func (d *ControlDispatcher) RenamePaneDomain(req muxrpc.RenameRequest) (muxrpc.OKResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.OKResult{}, err
	}
	rp, err := d.k.RenamePaneTarget(req.Target, req.Title)
	if err != nil {
		return muxrpc.OKResult{}, err
	}
	return muxrpc.OKResult{OK: true, WorkspaceID: rp.WorkspaceID, PaneID: rp.PaneID}, nil
}

func (d *ControlDispatcher) RespawnPaneDomain(req muxrpc.TargetRequest) (muxrpc.OKResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.OKResult{}, err
	}
	rp, err := d.k.RespawnPaneTarget(req.Target, req.Force)
	if err != nil {
		return muxrpc.OKResult{}, err
	}
	return muxrpc.OKResult{OK: true, WorkspaceID: rp.WorkspaceID, PaneID: rp.PaneID}, nil
}

func (d *ControlDispatcher) SwapPaneDomain(req muxrpc.SwapPaneRequest) (muxrpc.OKResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.OKResult{}, err
	}
	rp, err := d.k.SwapPaneTargets(req.Source, req.Target)
	if err != nil {
		return muxrpc.OKResult{}, err
	}
	return muxrpc.OKResult{OK: true, WorkspaceID: rp.WorkspaceID, PaneID: rp.PaneID}, nil
}

// --- Open File in Files Pane ---

func (d *ControlDispatcher) OpenFileDomain(ctx context.Context, req muxrpc.OpenFileRequest) (muxrpc.OpenFileResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.OpenFileResult{}, err
	}
	rp, relPath, err := d.k.OpenFileInPane(ctx, req.Target, req.Path)
	if err != nil {
		return muxrpc.OpenFileResult{}, err
	}
	return muxrpc.OpenFileResult{
		OK:          true,
		WorkspaceID: rp.WorkspaceID,
		PaneID:      rp.PaneID,
		Path:        relPath,
		Line:        req.Line,
	}, nil
}

// --- Sync Input / Floating Popup ---

func (d *ControlDispatcher) SyncInputDomain(req muxrpc.SyncInputRequest) (muxrpc.SyncInputResult, error) {
	return d.SyncInputTabDomain(req.Target, req.Tab, req.Mode)
}

func (d *ControlDispatcher) SyncInputTabDomain(workspace, tab, mode string) (muxrpc.SyncInputResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.SyncInputResult{}, err
	}
	wsID, tabID, enabled, err := d.k.SetSyncInputTab(workspace, tab, mode)
	if err != nil {
		return muxrpc.SyncInputResult{}, err
	}
	return muxrpc.SyncInputResult{
		OK:          true,
		WorkspaceID: wsID,
		TabID:       tabID,
		SyncInput:   enabled,
	}, nil
}

func (d *ControlDispatcher) PopupDomain(req muxrpc.PopupRequest) (muxrpc.PopupResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.PopupResult{}, err
	}
	pop, err := d.k.Popup(core.KernelPopupOptions{
		Target:      req.Target,
		Close:       req.Close,
		Cmd:         req.Cmd,
		Dir:         req.Dir,
		Title:       req.Title,
		WidthPct:    req.WidthPct,
		HeightPct:   req.HeightPct,
		CloseOnExit: req.CloseOnExit,
		Toggle:      req.Toggle,
	})
	if err != nil {
		return muxrpc.PopupResult{}, err
	}
	resp := muxrpc.PopupResult{
		OK:          true,
		WorkspaceID: pop.WorkspaceID,
		Visible:     pop.Visible,
	}
	if pop.PaneID > 0 {
		resp.Pane = &muxrpc.PaneInfo{
			PaneID:      pop.PaneID,
			UID:         pop.PaneUID,
			WorkspaceID: pop.WorkspaceID,
			Kind:        string(core.PaneTerminal),
			Title:       pop.Title,
			Width:       pop.Width,
			Height:      pop.Height,
		}
	}
	return resp, nil
}
