package muxrpc

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

// PortsBackend scans live listening TCP ports attributed to workspaces and panes.
type PortsBackend interface {
	ListListeningPorts(workspace string) (appport.PortsListResult, error)
}

// PortsHandler translates PortsBackend snapshots into daemon.MuxPortsResponse.
type PortsHandler struct {
	backend PortsBackend
}

// NewPortsHandler constructs a daemon wire adapter for listening-port queries.
func NewPortsHandler(backend PortsBackend) *PortsHandler {
	return &PortsHandler{backend: backend}
}

// Ports handles `mux.ports`.
func (h *PortsHandler) Ports(req daemon.MuxPortsRequest) (daemon.MuxPortsResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxPortsResponse{}, InvalidControl("ports service unavailable")
	}
	res, err := h.backend.ListListeningPorts(req.Workspace)
	if err != nil {
		return daemon.MuxPortsResponse{}, MapDomainError(err)
	}
	var ports []daemon.MuxPortInfo
	if len(res.Ports) > 0 {
		ports = make([]daemon.MuxPortInfo, 0, len(res.Ports))
		for _, p := range res.Ports {
			ports = append(ports, daemon.MuxPortInfo{
				WorkspaceRef:   p.WorkspaceRef,
				WorkspaceID:    p.WorkspaceID,
				WorkspaceTitle: p.WorkspaceTitle,
				PaneRef:        p.PaneRef,
				PaneUID:        p.PaneUID,
				PaneID:         p.PaneID,
				PaneTitle:      p.PaneTitle,
				Proto:          p.Proto,
				Address:        p.Address,
				Port:           p.Port,
				PID:            p.PID,
				Process:        p.Process,
				URL:            p.URL,
			})
		}
	}
	return daemon.MuxPortsResponse{
		DaemonID: res.DaemonID,
		Root:     res.Root,
		Ports:    ports,
	}, nil
}

// RegisterPortsHandlers registers listening port inspection actions on r.
func RegisterPortsHandlers(r *Router, backend PortsBackend) {
	h := NewPortsHandler(backend)
	HandleTyped(r, daemon.ActionMuxPorts, func(_ context.Context, req daemon.MuxPortsRequest) (daemon.MuxPortsResponse, error) {
		return h.Ports(req)
	})
}
