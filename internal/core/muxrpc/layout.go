package muxrpc

import (
	"context"

	"dodo/internal/core/session"
	"dodo/internal/daemon"
)

// ApplyLayoutInput describes applying a layout spec onto an existing or new workspace.
type ApplyLayoutInput struct {
	Workspace    string
	NewWorkspace bool
	Force        bool
	Spec         session.LayoutSpec
}

// LayoutBackend manages transport-free live workspace layout dump and apply operations.
type LayoutBackend interface {
	DumpLayoutSpec(target string) (session.LayoutSpec, error)
	ApplyLayoutSpec(ctx context.Context, req ApplyLayoutInput) (WorkspaceInfo, error)
}

// LayoutHandler translates daemon layout RPC DTOs to LayoutBackend.
type LayoutHandler struct {
	backend LayoutBackend
}

// NewLayoutHandler constructs a daemon wire adapter for live layout RPCs.
func NewLayoutHandler(backend LayoutBackend) *LayoutHandler {
	return &LayoutHandler{backend: backend}
}

func (h *LayoutHandler) DumpLayout(req daemon.MuxTargetRequest) (daemon.MuxLayoutSpec, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxLayoutSpec{}, InvalidControl("layout service unavailable")
	}
	spec, err := h.backend.DumpLayoutSpec(req.Target)
	if err != nil {
		return daemon.MuxLayoutSpec{}, MapDomainError(err)
	}
	return spec, nil
}

func (h *LayoutHandler) ApplyLayout(ctx context.Context, req daemon.MuxApplyLayoutRequest) (daemon.MuxApplyLayoutResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxApplyLayoutResponse{}, InvalidControl("layout service unavailable")
	}
	ws, err := h.backend.ApplyLayoutSpec(ctx, ApplyLayoutInput{
		Workspace:    req.Workspace,
		NewWorkspace: req.NewWorkspace,
		Force:        req.Force,
		Spec:         req.Spec,
	})
	if err != nil {
		return daemon.MuxApplyLayoutResponse{}, MapDomainError(err)
	}
	return daemon.MuxApplyLayoutResponse{
		OK:        true,
		Workspace: workspaceInfoToDTO(ws),
	}, nil
}

// RegisterLayoutHandlers registers live layout operations on r.
func RegisterLayoutHandlers(r *Router, backend LayoutBackend) {
	h := NewLayoutHandler(backend)
	HandleTyped(r, daemon.ActionMuxDumpLayout, func(_ context.Context, req daemon.MuxTargetRequest) (daemon.MuxLayoutSpec, error) {
		return h.DumpLayout(req)
	})
	HandleTyped(r, daemon.ActionMuxApplyLayout, h.ApplyLayout)
}
