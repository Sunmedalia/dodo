package muxrpc

import (
	"context"
	"encoding/json"

	"dodo/internal/daemon"
)

// ListRequest filters a workspace/pane listing.
type ListRequest struct {
	Workspace string
	Kind      string
}

// ListResult summarizes live workspaces, tabs, panes, and event/structural revisions.
type ListResult struct {
	DaemonID           string
	Root               string
	AttachedClients    int
	ActiveWSID         int
	ActivePaneID       int
	EventSeq           uint64
	StructuralRevision uint64
	Workspaces         []WorkspaceInfo
	TotalPanes         int
	TotalTerminals     int
	TotalAgents        int
}

// NewWorkspaceRequest describes a shared or worktree workspace creation request.
type NewWorkspaceRequest struct {
	Title     string
	Worktree  string
	AgentID   string
	Kind      string
	NoSetup   bool
	WaitSetup bool
}

// NewTabRequest describes creating a new tab inside a workspace.
type NewTabRequest struct {
	Agent     string
	BotID     string
	Workspace string
	Kind      string
	Title     string
	Focus     *bool
}

// NewTabResult returns the newly created tab and its initial pane.
type NewTabResult struct {
	Tab  TabInfo
	Pane PaneInfo
}

// ListTabsRequest filters tab listing to a target workspace.
type ListTabsRequest struct {
	Workspace string
}

// ListTabsResult returns tabs belonging to WorkspaceID.
type ListTabsResult struct {
	WorkspaceID int
	Tabs        []TabInfo
}

// SwitchTabRequest switches focus to another workspace tab.
type SwitchTabRequest struct {
	Workspace string
	Tab       string
}

// KillTabRequest closes a workspace tab.
type KillTabRequest struct {
	Workspace string
	Tab       string
	Force     bool
}

// WorkspaceBackend exposes transport-free workspace and tab inspection/lifecycle operations.
type WorkspaceBackend interface {
	ListWorkspacesDomain(req ListRequest) ListResult
	NewWorkspaceDomain(ctx context.Context, req NewWorkspaceRequest) (WorkspaceInfo, error)
	KillWorkspaceDomain(ctx context.Context, req TargetRequest) (OKResult, error)
	RenameWorkspaceDomain(req RenameRequest) (OKResult, error)
	NewTabDomain(req NewTabRequest) (NewTabResult, error)
	ListTabsDomain(req ListTabsRequest) (ListTabsResult, error)
	SwitchTabDomain(req SwitchTabRequest) (OKResult, error)
	RenameTabDomain(req RenameRequest) (OKResult, error)
	KillTabDomain(req KillTabRequest) (OKResult, error)
}

// WorkspaceHandler translates daemon workspace/tab RPC DTOs to WorkspaceBackend.
type WorkspaceHandler struct {
	backend WorkspaceBackend
}

// NewWorkspaceHandler constructs a daemon wire adapter for workspace and tab RPCs.
func NewWorkspaceHandler(backend WorkspaceBackend) *WorkspaceHandler {
	return &WorkspaceHandler{backend: backend}
}

func (h *WorkspaceHandler) List(req daemon.MuxListRequest) daemon.MuxListResponse {
	if h == nil || h.backend == nil {
		return daemon.MuxListResponse{}
	}
	res := h.backend.ListWorkspacesDomain(ListRequest{
		Workspace: req.Workspace,
		Kind:      req.Kind,
	})
	var workspaces []daemon.MuxWorkspaceInfo
	if len(res.Workspaces) > 0 {
		workspaces = make([]daemon.MuxWorkspaceInfo, 0, len(res.Workspaces))
		for _, ws := range res.Workspaces {
			workspaces = append(workspaces, workspaceInfoToDTO(ws))
		}
	}
	return daemon.MuxListResponse{
		DaemonID:           res.DaemonID,
		Root:               res.Root,
		AttachedClients:    res.AttachedClients,
		ActiveWSID:         res.ActiveWSID,
		ActivePaneID:       res.ActivePaneID,
		EventSeq:           res.EventSeq,
		StructuralRevision: res.StructuralRevision,
		Workspaces:         workspaces,
		TotalPanes:         res.TotalPanes,
		TotalTerminals:     res.TotalTerminals,
		TotalAgents:        res.TotalAgents,
	}
}

func (h *WorkspaceHandler) NewWorkspace(ctx context.Context, req daemon.MuxNewWorkspaceRequest) (daemon.MuxNewWorkspaceResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxNewWorkspaceResponse{}, InvalidControl("workspace service unavailable")
	}
	ws, err := h.backend.NewWorkspaceDomain(ctx, NewWorkspaceRequest{
		Title:     req.Title,
		Worktree:  req.Worktree,
		AgentID:   req.AgentID,
		Kind:      req.Kind,
		NoSetup:   req.NoSetup,
		WaitSetup: req.WaitSetup,
	})
	if err != nil {
		return daemon.MuxNewWorkspaceResponse{}, MapDomainError(err)
	}
	return daemon.MuxNewWorkspaceResponse{Workspace: workspaceInfoToDTO(ws)}, nil
}

func (h *WorkspaceHandler) KillWorkspace(ctx context.Context, req daemon.MuxTargetRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("workspace service unavailable")
	}
	res, err := h.backend.KillWorkspaceDomain(ctx, targetFromDTO(req))
	if err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return okResultToDTO(res), nil
}

func (h *WorkspaceHandler) RenameWorkspace(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("workspace service unavailable")
	}
	res, err := h.backend.RenameWorkspaceDomain(RenameRequest{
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

func (h *WorkspaceHandler) NewTab(req daemon.MuxNewTabRequest) (daemon.MuxNewTabResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxNewTabResponse{}, InvalidControl("workspace service unavailable")
	}
	res, err := h.backend.NewTabDomain(NewTabRequest{
		Agent:     req.Agent,
		BotID:     req.BotID,
		Workspace: req.Workspace,
		Kind:      req.Kind,
		Title:     req.Title,
		Focus:     req.Focus,
	})
	if err != nil {
		return daemon.MuxNewTabResponse{}, MapDomainError(err)
	}
	return daemon.MuxNewTabResponse{
		Tab:  tabInfoToDTO(res.Tab),
		Pane: paneInfoToDTO(res.Pane),
	}, nil
}

func (h *WorkspaceHandler) ListTabs(req daemon.MuxListTabsRequest) (daemon.MuxListTabsResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxListTabsResponse{}, InvalidControl("workspace service unavailable")
	}
	res, err := h.backend.ListTabsDomain(ListTabsRequest{Workspace: req.Workspace})
	if err != nil {
		return daemon.MuxListTabsResponse{}, MapDomainError(err)
	}
	tabs := make([]daemon.MuxTabInfo, 0, len(res.Tabs))
	for _, t := range res.Tabs {
		tabs = append(tabs, tabInfoToDTO(t))
	}
	return daemon.MuxListTabsResponse{
		WorkspaceID: res.WorkspaceID,
		Tabs:        tabs,
	}, nil
}

func (h *WorkspaceHandler) SwitchTab(req daemon.MuxSwitchTabRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("workspace service unavailable")
	}
	res, err := h.backend.SwitchTabDomain(SwitchTabRequest{
		Workspace: req.Workspace,
		Tab:       req.Tab,
	})
	if err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return okResultToDTO(res), nil
}

func (h *WorkspaceHandler) RenameTab(req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("workspace service unavailable")
	}
	res, err := h.backend.RenameTabDomain(RenameRequest{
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

func (h *WorkspaceHandler) KillTab(req daemon.MuxKillTabRequest) (daemon.MuxOKResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxOKResponse{}, InvalidControl("workspace service unavailable")
	}
	res, err := h.backend.KillTabDomain(KillTabRequest{
		Workspace: req.Workspace,
		Tab:       req.Tab,
		Force:     req.Force,
	})
	if err != nil {
		return daemon.MuxOKResponse{}, MapDomainError(err)
	}
	return okResultToDTO(res), nil
}

// RegisterWorkspaceHandlers registers workspace and tab actions on r.
func RegisterWorkspaceHandlers(r *Router, backend WorkspaceBackend) {
	h := NewWorkspaceHandler(backend)
	// Older clients can send incompatible filter types. Keep the fields
	// that decoded successfully, as the original mux.list handler did.
	r.Handle(daemon.ActionMuxList, func(_ context.Context, payload json.RawMessage) (json.RawMessage, error) {
		var req daemon.MuxListRequest
		_ = DecodeOptionalJSON(payload, &req)
		return MarshalControl(h.List(req))
	})
	HandleTyped(r, daemon.ActionMuxNewWorkspace, h.NewWorkspace)
	HandleTyped(r, daemon.ActionMuxKillWorkspace, h.KillWorkspace)
	HandleTyped(r, daemon.ActionMuxRenameWorkspace, func(_ context.Context, req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
		return h.RenameWorkspace(req)
	})
	HandleTyped(r, daemon.ActionMuxNewTab, func(_ context.Context, req daemon.MuxNewTabRequest) (daemon.MuxNewTabResponse, error) {
		return h.NewTab(req)
	})
	HandleTyped(r, daemon.ActionMuxListTabs, func(_ context.Context, req daemon.MuxListTabsRequest) (daemon.MuxListTabsResponse, error) {
		return h.ListTabs(req)
	})
	HandleTyped(r, daemon.ActionMuxSwitchTab, func(_ context.Context, req daemon.MuxSwitchTabRequest) (daemon.MuxOKResponse, error) {
		return h.SwitchTab(req)
	})
	HandleTyped(r, daemon.ActionMuxRenameTab, func(_ context.Context, req daemon.MuxRenameRequest) (daemon.MuxOKResponse, error) {
		return h.RenameTab(req)
	})
	HandleTyped(r, daemon.ActionMuxKillTab, func(_ context.Context, req daemon.MuxKillTabRequest) (daemon.MuxOKResponse, error) {
		return h.KillTab(req)
	})
}
