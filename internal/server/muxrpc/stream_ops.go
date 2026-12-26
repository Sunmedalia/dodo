package muxrpc

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

// TerminalStreamOpsBackend exposes transport-free terminal scrollback, mouse,
// focus, terminal sub-tab lifecycle, and exact split-ratio control operations.
type TerminalStreamOpsBackend interface {
	FetchTerminalScrollbackDomain(req appport.TerminalScrollbackRequest) (appport.TerminalScrollbackPage, error)
	SendTerminalMouseDomain(req appport.TerminalMouseRequest) error
	SendTerminalFocusDomain(target string, focused bool) error
	ListTerminalTabsDomain(target string) ([]appport.TerminalTabInfo, error)
	NewTerminalTabDomain(target, title string) (appport.TerminalTabInfo, error)
	SwitchTerminalTabDomain(target string, tabIndex int) error
	CloseTerminalTabDomain(target string, tabIndex int) error
	RestartTerminalTabDomain(target string) error
	SetSplitRatioDomain(req appport.SetSplitRatioRequest) error
	MoveTabDomain(req appport.MoveTabRequest) error
	MovePaneToRootSplitDomain(req appport.RootSplitMoveRequest) error
	MergeTabIntoPaneDomain(req appport.MergeTabRequest) error
}

// StreamOpsHandler adapts daemon terminal stream & surface control RPCs to TerminalStreamOpsBackend.
type StreamOpsHandler struct {
	backend TerminalStreamOpsBackend
}

// NewStreamOpsHandler constructs a daemon wire adapter for stream & surface control RPCs.
func NewStreamOpsHandler(backend TerminalStreamOpsBackend) *StreamOpsHandler {
	return &StreamOpsHandler{backend: backend}
}

func (h *StreamOpsHandler) Scrollback(req daemon.MuxTerminalScrollbackRequest) (daemon.MuxTerminalScrollbackPage, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxTerminalScrollbackPage{}, InvalidControl("terminal stream service unavailable")
	}
	page, err := h.backend.FetchTerminalScrollbackDomain(req)
	if err != nil {
		return daemon.MuxTerminalScrollbackPage{}, MapDomainError(err)
	}
	return page, nil
}

func (h *StreamOpsHandler) Mouse(req daemon.MuxTerminalMouseRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("terminal stream service unavailable")
	}
	if err := h.backend.SendTerminalMouseDomain(req); err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return daemon.MuxOKResponse{OK: true}, nil
}

func (h *StreamOpsHandler) Focus(req daemon.MuxTerminalFocusRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("terminal stream service unavailable")
	}
	if err := h.backend.SendTerminalFocusDomain(req.Target, req.Focused); err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return daemon.MuxOKResponse{OK: true}, nil
}

func (h *StreamOpsHandler) ListTabs(req daemon.MuxTerminalTabsRequest) (daemon.MuxTerminalTabsResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxTerminalTabsResponse{}, InvalidControl("terminal stream service unavailable")
	}
	tabs, err := h.backend.ListTerminalTabsDomain(req.Target)
	if err != nil {
		return daemon.MuxTerminalTabsResponse{}, MapDomainError(err)
	}
	if tabs == nil {
		tabs = []appport.TerminalTabInfo{}
	}
	return daemon.MuxTerminalTabsResponse{Tabs: tabs}, nil
}

func (h *StreamOpsHandler) NewTab(req daemon.MuxTerminalTabsRequest) (daemon.MuxTerminalNewTabResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxTerminalNewTabResponse{}, InvalidControl("terminal stream service unavailable")
	}
	tab, err := h.backend.NewTerminalTabDomain(req.Target, req.Title)
	if err != nil {
		return daemon.MuxTerminalNewTabResponse{}, MapDomainError(err)
	}
	return daemon.MuxTerminalNewTabResponse{Tab: tab}, nil
}

func (h *StreamOpsHandler) SwitchTab(req daemon.MuxTerminalTabsRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("terminal stream service unavailable")
	}
	if err := h.backend.SwitchTerminalTabDomain(req.Target, req.TabIndex); err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return daemon.MuxOKResponse{OK: true}, nil
}

func (h *StreamOpsHandler) CloseTab(req daemon.MuxTerminalTabsRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("terminal stream service unavailable")
	}
	if err := h.backend.CloseTerminalTabDomain(req.Target, req.TabIndex); err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return daemon.MuxOKResponse{OK: true}, nil
}

func (h *StreamOpsHandler) RestartTab(req daemon.MuxTerminalTabsRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("terminal stream service unavailable")
	}
	if err := h.backend.RestartTerminalTabDomain(req.Target); err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return daemon.MuxOKResponse{OK: true}, nil
}

func (h *StreamOpsHandler) SetSplitRatio(req daemon.MuxSetSplitRatioRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("surface service unavailable")
	}
	if err := h.backend.SetSplitRatioDomain(req); err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return daemon.MuxOKResponse{OK: true}, nil
}

func (h *StreamOpsHandler) MoveTab(req daemon.MuxMoveTabRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("surface service unavailable")
	}
	if err := h.backend.MoveTabDomain(req); err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return daemon.MuxOKResponse{OK: true}, nil
}

func (h *StreamOpsHandler) MovePaneToRootSplit(req daemon.MuxRootSplitMoveRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("surface service unavailable")
	}
	if err := h.backend.MovePaneToRootSplitDomain(req); err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return daemon.MuxOKResponse{OK: true}, nil
}

func (h *StreamOpsHandler) MergeTabIntoPane(req daemon.MuxMergeTabRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("surface service unavailable")
	}
	if err := h.backend.MergeTabIntoPaneDomain(req); err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return daemon.MuxOKResponse{OK: true}, nil
}

// RegisterStreamHandlers registers terminal stream and surface control actions on r.
func RegisterStreamHandlers(r *Router, backend TerminalStreamOpsBackend) {
	h := NewStreamOpsHandler(backend)
	HandleTyped(r, daemon.ActionMuxTermScrollback, func(_ context.Context, req daemon.MuxTerminalScrollbackRequest) (daemon.MuxTerminalScrollbackPage, error) {
		return h.Scrollback(req)
	})
	HandleTyped(r, daemon.ActionMuxTermMouse, func(_ context.Context, req daemon.MuxTerminalMouseRequest) (daemon.MuxOKResponse, error) {
		return h.Mouse(req)
	})
	HandleTyped(r, daemon.ActionMuxTermFocus, func(_ context.Context, req daemon.MuxTerminalFocusRequest) (daemon.MuxOKResponse, error) {
		return h.Focus(req)
	})
	HandleTyped(r, daemon.ActionMuxTermTabs, func(_ context.Context, req daemon.MuxTerminalTabsRequest) (daemon.MuxTerminalTabsResponse, error) {
		return h.ListTabs(req)
	})
	HandleTyped(r, daemon.ActionMuxTermNewTab, func(_ context.Context, req daemon.MuxTerminalTabsRequest) (daemon.MuxTerminalNewTabResponse, error) {
		return h.NewTab(req)
	})
	HandleTyped(r, daemon.ActionMuxTermSwitchTab, func(_ context.Context, req daemon.MuxTerminalTabsRequest) (daemon.MuxOKResponse, error) {
		return h.SwitchTab(req)
	})
	HandleTyped(r, daemon.ActionMuxTermCloseTab, func(_ context.Context, req daemon.MuxTerminalTabsRequest) (daemon.MuxOKResponse, error) {
		return h.CloseTab(req)
	})
	HandleTyped(r, daemon.ActionMuxTermRestartTab, func(_ context.Context, req daemon.MuxTerminalTabsRequest) (daemon.MuxOKResponse, error) {
		return h.RestartTab(req)
	})
	HandleTyped(r, daemon.ActionMuxSetSplitRatio, func(_ context.Context, req daemon.MuxSetSplitRatioRequest) (daemon.MuxOKResponse, error) {
		return h.SetSplitRatio(req)
	})
	HandleTyped(r, daemon.ActionMuxMoveTab, func(_ context.Context, req daemon.MuxMoveTabRequest) (daemon.MuxOKResponse, error) {
		return h.MoveTab(req)
	})
	HandleTyped(r, daemon.ActionMuxMovePaneRoot, func(_ context.Context, req daemon.MuxRootSplitMoveRequest) (daemon.MuxOKResponse, error) {
		return h.MovePaneToRootSplit(req)
	})
	HandleTyped(r, daemon.ActionMuxMergeTab, func(_ context.Context, req daemon.MuxMergeTabRequest) (daemon.MuxOKResponse, error) {
		return h.MergeTabIntoPane(req)
	})
}
