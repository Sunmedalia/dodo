package muxrpc

import (
	"context"

	"dodo/internal/daemon"
)

// SplitRequest describes a transport-free pane split command.
type SplitRequest struct {
	Agent  string
	BotID  string
	Target string
	Axis   string
	Kind   string
	Dir    string
	Cmd    string
	Title  string
	Ratio  float64
	Before bool
	Focus  *bool
}

// TargetRequest identifies a pane or workspace target with optional force/teardown flags.
type TargetRequest struct {
	Target         string
	Force          bool
	RemoveWorktree bool
	NoTeardown     bool
}

// ZoomRequest controls pane zoom state.
type ZoomRequest struct {
	Target string
	Mode   string
}

// ZoomResult reports the resulting pane zoom state.
type ZoomResult struct {
	WorkspaceID  int
	PaneID       int
	Zoomed       bool
	ZoomedPaneID int
}

// ResizeRequest resizes either a split divider or terminal PTY dimensions.
type ResizeRequest struct {
	Target   string
	ClientID string
	Dir      string
	Step     float64
	Cols     int
	Rows     int
}

// LayoutPresetRequest applies a named layout preset to a workspace tab.
type LayoutPresetRequest struct {
	Workspace string
	Tab       string
	Preset    string
}

// ToggleRequest toggles visibility of a pane kind in a workspace.
type ToggleRequest struct {
	Workspace string
	Kind      string
}

// RenameRequest renames a workspace, tab, or pane.
type RenameRequest struct {
	Target    string
	Workspace string
	Tab       string
	Title     string
}

// SwapPaneRequest swaps two panes within a workspace.
type SwapPaneRequest struct {
	Source string
	Target string
}

// BreakPaneRequest breaks a pane out into a new tab.
type BreakPaneRequest struct {
	Target string
	Title  string
}

// BreakPaneResult describes the newly created tab and moved pane.
type BreakPaneResult struct {
	OK          bool
	WorkspaceID int
	Tab         TabInfo
	Pane        PaneInfo
}

// JoinPaneRequest joins a source pane into a target pane's tab.
type JoinPaneRequest struct {
	Source string
	Target string
	Axis   string
	Ratio  float64
	Before bool
}

// SyncInputRequest toggles or sets broadcast terminal input for a workspace tab.
type SyncInputRequest struct {
	Target string
	Tab    string
	Mode   string
}

// SyncInputResult reports the resulting broadcast input state.
type SyncInputResult struct {
	OK          bool
	WorkspaceID int
	TabID       int
	SyncInput   bool
}

// PopupRequest opens, toggles, or closes a workspace floating popup terminal.
type PopupRequest struct {
	Target      string
	Cmd         string
	Dir         string
	Title       string
	WidthPct    int
	HeightPct   int
	CloseOnExit *bool
	Toggle      bool
	Close       bool
}

// PopupResult reports floating popup visibility and backing pane info.
type PopupResult struct {
	OK          bool
	WorkspaceID int
	Visible     bool
	Pane        *PaneInfo
}

// OpenFileRequest opens a file inside a Files pane.
type OpenFileRequest struct {
	Target string
	Path   string
	Line   int
}

// OpenFileResult reports the opened file location and pane.
type OpenFileResult struct {
	OK          bool
	WorkspaceID int
	PaneID      int
	Path        string
	Line        int
}

// PaneBackend exposes transport-free pane layout, visibility, and lifecycle operations.
type PaneBackend interface {
	SplitPaneDomain(req SplitRequest) (PaneInfo, error)
	FocusTargetDomain(req TargetRequest) (OKResult, error)
	ZoomPaneDomain(req ZoomRequest) (ZoomResult, error)
	ResizePaneDomain(req ResizeRequest) (OKResult, error)
	ApplyLayoutPresetDomain(req LayoutPresetRequest) (OKResult, error)
	BalanceLayoutDomain(req TargetRequest) (OKResult, error)
	KillPaneDomain(req TargetRequest) (OKResult, error)
	HidePaneDomain(req TargetRequest) (OKResult, error)
	ShowPaneDomain(req TargetRequest) (OKResult, error)
	TogglePaneDomain(req ToggleRequest) (OKResult, error)
	RenamePaneDomain(req RenameRequest) (OKResult, error)
	RespawnPaneDomain(req TargetRequest) (OKResult, error)
	SwapPaneDomain(req SwapPaneRequest) (OKResult, error)
	BreakPaneDomain(req BreakPaneRequest) (BreakPaneResult, error)
	JoinPaneDomain(req JoinPaneRequest) (OKResult, error)
	SyncInputDomain(req SyncInputRequest) (SyncInputResult, error)
	PopupDomain(req PopupRequest) (PopupResult, error)
	OpenFileDomain(ctx context.Context, req OpenFileRequest) (OpenFileResult, error)
}

// PaneHandler translates daemon wire DTOs into PaneBackend domain operations.
type PaneHandler struct {
	backend PaneBackend
}

// NewPaneHandler constructs a daemon wire adapter for pane control RPCs.
func NewPaneHandler(backend PaneBackend) *PaneHandler {
	return &PaneHandler{backend: backend}
}

func (h *PaneHandler) Split(req daemon.MuxSplitRequest) (daemon.MuxSplitResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxSplitResponse{}, InvalidControl("pane service unavailable")
	}
	pane, err := h.backend.SplitPaneDomain(SplitRequest{
		Agent:  req.Agent,
		BotID:  req.BotID,
		Target: req.Target,
		Axis:   req.Axis,
		Kind:   req.Kind,
		Dir:    req.Dir,
		Cmd:    req.Cmd,
		Title:  req.Title,
		Ratio:  req.Ratio,
		Before: req.Before,
		Focus:  req.Focus,
	})
	if err != nil {
		return daemon.MuxSplitResponse{}, MapDomainError(err)
	}
	return daemon.MuxSplitResponse{Pane: paneInfoToDTO(pane)}, nil
}

func targetFromDTO(req daemon.MuxTargetRequest) TargetRequest {
	return TargetRequest{
		Target:         req.Target,
		Force:          req.Force,
		RemoveWorktree: req.RemoveWorktree,
		NoTeardown:     req.NoTeardown,
	}
}

func (h *PaneHandler) Focus(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("pane service unavailable")
	}
	res, err := h.backend.FocusTargetDomain(targetFromDTO(req))
	if err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return okResultToDTO(res), nil
}

func (h *PaneHandler) Zoom(req daemon.MuxZoomRequest) (daemon.MuxZoomResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxZoomResponse{}, InvalidControl("pane service unavailable")
	}
	res, err := h.backend.ZoomPaneDomain(ZoomRequest{Target: req.Target, Mode: req.Mode})
	if err != nil {
		return daemon.MuxZoomResponse{}, MapDomainError(err)
	}
	return daemon.MuxZoomResponse{
		WorkspaceID:  res.WorkspaceID,
		PaneID:       res.PaneID,
		Zoomed:       res.Zoomed,
		ZoomedPaneID: res.ZoomedPaneID,
	}, nil
}

func (h *PaneHandler) Resize(req daemon.MuxResizeRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("pane service unavailable")
	}
	res, err := h.backend.ResizePaneDomain(ResizeRequest{
		Target:   req.Target,
		ClientID: req.ClientID,
		Dir:      req.Dir,
		Step:     req.Step,
		Cols:     req.Cols,
		Rows:     req.Rows,
	})
	if err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return okResultToDTO(res), nil
}

func (h *PaneHandler) Layout(req daemon.MuxLayoutRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("pane service unavailable")
	}
	res, err := h.backend.ApplyLayoutPresetDomain(LayoutPresetRequest{
		Workspace: req.Workspace,
		Tab:       req.Tab,
		Preset:    req.Preset,
	})
	if err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return okResultToDTO(res), nil
}

func (h *PaneHandler) BalanceLayout(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("pane service unavailable")
	}
	res, err := h.backend.BalanceLayoutDomain(targetFromDTO(req))
	if err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return okResultToDTO(res), nil
}

func (h *PaneHandler) KillPane(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("pane service unavailable")
	}
	res, err := h.backend.KillPaneDomain(targetFromDTO(req))
	if err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return okResultToDTO(res), nil
}

func (h *PaneHandler) Hide(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("pane service unavailable")
	}
	res, err := h.backend.HidePaneDomain(targetFromDTO(req))
	if err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return okResultToDTO(res), nil
}

func (h *PaneHandler) Show(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("pane service unavailable")
	}
	res, err := h.backend.ShowPaneDomain(targetFromDTO(req))
	if err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return okResultToDTO(res), nil
}

func (h *PaneHandler) Toggle(req daemon.MuxToggleRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("pane service unavailable")
	}
	res, err := h.backend.TogglePaneDomain(ToggleRequest{Workspace: req.Workspace, Kind: req.Kind})
	if err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return okResultToDTO(res), nil
}

func (h *PaneHandler) RenamePane(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("pane service unavailable")
	}
	res, err := h.backend.RenamePaneDomain(RenameRequest{
		Target:    req.Target,
		Workspace: req.Workspace,
		Tab:       req.Tab,
		Title:     req.Title,
	})
	if err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return okResultToDTO(res), nil
}

func (h *PaneHandler) RespawnPane(req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("pane service unavailable")
	}
	res, err := h.backend.RespawnPaneDomain(targetFromDTO(req))
	if err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return okResultToDTO(res), nil
}

func (h *PaneHandler) SwapPane(req daemon.MuxSwapPaneRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("pane service unavailable")
	}
	res, err := h.backend.SwapPaneDomain(SwapPaneRequest{Source: req.Source, Target: req.Target})
	if err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return okResultToDTO(res), nil
}

func (h *PaneHandler) BreakPane(req daemon.MuxBreakPaneRequest) (daemon.MuxBreakPaneResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxBreakPaneResponse{}, InvalidControl("pane service unavailable")
	}
	res, err := h.backend.BreakPaneDomain(BreakPaneRequest{Target: req.Target, Title: req.Title})
	if err != nil {
		return daemon.MuxBreakPaneResponse{}, MapDomainError(err)
	}
	return daemon.MuxBreakPaneResponse{
		OK:          res.OK,
		WorkspaceID: res.WorkspaceID,
		Tab:         tabInfoToDTO(res.Tab),
		Pane:        paneInfoToDTO(res.Pane),
	}, nil
}

func (h *PaneHandler) JoinPane(req daemon.MuxJoinPaneRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("pane service unavailable")
	}
	res, err := h.backend.JoinPaneDomain(JoinPaneRequest{
		Source: req.Source,
		Target: req.Target,
		Axis:   req.Axis,
		Ratio:  req.Ratio,
		Before: req.Before,
	})
	if err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return okResultToDTO(res), nil
}

func (h *PaneHandler) SyncInput(req daemon.MuxSyncInputRequest) (daemon.MuxSyncInputResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxSyncInputResponse{}, InvalidControl("pane service unavailable")
	}
	res, err := h.backend.SyncInputDomain(SyncInputRequest{Target: req.Target, Tab: req.Tab, Mode: req.Mode})
	if err != nil {
		return daemon.MuxSyncInputResponse{}, MapDomainError(err)
	}
	return daemon.MuxSyncInputResponse{
		OK:          res.OK,
		WorkspaceID: res.WorkspaceID,
		TabID:       res.TabID,
		SyncInput:   res.SyncInput,
	}, nil
}

func (h *PaneHandler) Popup(req daemon.MuxPopupRequest) (daemon.MuxPopupResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxPopupResponse{}, InvalidControl("pane service unavailable")
	}
	res, err := h.backend.PopupDomain(PopupRequest{
		Target:      req.Target,
		Cmd:         req.Cmd,
		Dir:         req.Dir,
		Title:       req.Title,
		WidthPct:    req.WidthPct,
		HeightPct:   req.HeightPct,
		CloseOnExit: req.CloseOnExit,
		Toggle:      req.Toggle,
		Close:       req.Close,
	})
	if err != nil {
		return daemon.MuxPopupResponse{}, MapDomainError(err)
	}
	resp := daemon.MuxPopupResponse{
		OK:          res.OK,
		WorkspaceID: res.WorkspaceID,
		Visible:     res.Visible,
	}
	if res.Pane != nil {
		p := paneInfoToDTO(*res.Pane)
		resp.Pane = &p
	}
	return resp, nil
}

func (h *PaneHandler) Open(ctx context.Context, req daemon.MuxOpenRequest) (daemon.MuxOpenResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOpenResponse{}, InvalidControl("pane service unavailable")
	}
	res, err := h.backend.OpenFileDomain(ctx, OpenFileRequest{
		Target: req.Target,
		Path:   req.Path,
		Line:   req.Line,
	})
	if err != nil {
		return daemon.MuxOpenResponse{}, MapDomainError(err)
	}
	return daemon.MuxOpenResponse{
		OK:          res.OK,
		WorkspaceID: res.WorkspaceID,
		PaneID:      res.PaneID,
		Path:        res.Path,
		Line:        res.Line,
	}, nil
}

// RegisterPaneHandlers registers pane control actions on r.
func RegisterPaneHandlers(r *Router, backend PaneBackend) {
	h := NewPaneHandler(backend)
	HandleTyped(r, daemon.ActionMuxSplit, func(_ context.Context, req daemon.MuxSplitRequest) (daemon.MuxSplitResponse, error) {
		return h.Split(req)
	})
	HandleTyped(r, daemon.ActionMuxFocus, func(_ context.Context, req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
		return h.Focus(req)
	})
	HandleTyped(r, daemon.ActionMuxZoom, func(_ context.Context, req daemon.MuxZoomRequest) (daemon.MuxZoomResponse, error) {
		return h.Zoom(req)
	})
	HandleTyped(r, daemon.ActionMuxResize, func(_ context.Context, req daemon.MuxResizeRequest) (daemon.MuxOKResponse, error) {
		return h.Resize(req)
	})
	HandleTyped(r, daemon.ActionMuxLayout, func(_ context.Context, req daemon.MuxLayoutRequest) (daemon.MuxOKResponse, error) {
		return h.Layout(req)
	})
	HandleTyped(r, daemon.ActionMuxBalanceLayout, func(_ context.Context, req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
		return h.BalanceLayout(req)
	})
	HandleTyped(r, daemon.ActionMuxKillPane, func(_ context.Context, req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
		return h.KillPane(req)
	})
	HandleTyped(r, daemon.ActionMuxHide, func(_ context.Context, req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
		return h.Hide(req)
	})
	HandleTyped(r, daemon.ActionMuxShow, func(_ context.Context, req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
		return h.Show(req)
	})
	HandleTyped(r, daemon.ActionMuxToggle, func(_ context.Context, req daemon.MuxToggleRequest) (daemon.MuxOKResponse, error) {
		return h.Toggle(req)
	})
	HandleTyped(r, daemon.ActionMuxRenamePane, func(_ context.Context, req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
		return h.RenamePane(req)
	})
	HandleTyped(r, daemon.ActionMuxRespawnPane, func(_ context.Context, req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
		return h.RespawnPane(req)
	})
	HandleTyped(r, daemon.ActionMuxSwapPane, func(_ context.Context, req daemon.MuxSwapPaneRequest) (daemon.MuxOKResponse, error) {
		return h.SwapPane(req)
	})
	HandleTyped(r, daemon.ActionMuxBreakPane, func(_ context.Context, req daemon.MuxBreakPaneRequest) (daemon.MuxBreakPaneResponse, error) {
		return h.BreakPane(req)
	})
	HandleTyped(r, daemon.ActionMuxJoinPane, func(_ context.Context, req daemon.MuxJoinPaneRequest) (daemon.MuxOKResponse, error) {
		return h.JoinPane(req)
	})
	HandleTyped(r, daemon.ActionMuxSyncInput, func(_ context.Context, req daemon.MuxSyncInputRequest) (daemon.MuxSyncInputResponse, error) {
		return h.SyncInput(req)
	})
	HandleTyped(r, daemon.ActionMuxPopup, func(_ context.Context, req daemon.MuxPopupRequest) (daemon.MuxPopupResponse, error) {
		return h.Popup(req)
	})
	HandleTyped(r, daemon.ActionMuxOpen, h.Open)
}
