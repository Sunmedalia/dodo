package muxrpc

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

// Compatibility wire aliases preserved so *core.WorkspaceManager continues
// satisfying internal/tui.WorkspaceOpsPort without importing internal/daemon.
type (
	PSRequestDTO  = daemon.MuxPSRequest
	PSResponseDTO = daemon.MuxPSResponse
)

// PSRequest describes a transport-free cross-worktree status query.
type PSRequest struct {
	Workspace    string
	IncludePorts *bool
	NoCache      bool
}

// WorkspacePSInfo summarizes one workspace's git, review, agent, and port health.
type WorkspacePSInfo struct {
	DaemonID           string
	Ref                string
	UID                string
	ID                 int
	Title              string
	Active             bool
	Worktree           bool
	Root               string
	Branch             string
	BaseBranch         string
	Dirty              bool
	DirtyFiles         int
	Ahead              int
	Behind             int
	MergeConflicts     bool
	PendingReviews     int
	AgentState         string
	ActiveAgents       int
	RunningAgents      int
	PendingPermissions int
	BlockedPaneRef     string
	BlockSource        string
	BlockSummary       string
	SetupState         string
	TabCount           int
	PaneCount          int
	Ports              []appport.PortInfo
	LastActivityMs     int64
}

// PSResult holds the transport-free cross-worktree status overview.
type PSResult struct {
	DaemonID   string
	Root       string
	Workspaces []WorkspacePSInfo
}

// PSBackend supplies transport-free cross-worktree status overviews.
type PSBackend interface {
	WorkspacePSDomain(ctx context.Context, req PSRequest) (PSResult, error)
}

// PSHandler translates PSBackend snapshots into daemon.MuxPSResponse wire DTOs.
type PSHandler struct {
	backend PSBackend
}

// NewPSHandler constructs a daemon wire adapter for `mux.ps`.
func NewPSHandler(backend PSBackend) *PSHandler {
	return &PSHandler{backend: backend}
}

func portInfoToDTO(p appport.PortInfo) daemon.MuxPortInfo {
	return daemon.MuxPortInfo{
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
	}
}

// PS handles `mux.ps`.
func (h *PSHandler) PS(ctx context.Context, req daemon.MuxPSRequest) (daemon.MuxPSResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxPSResponse{}, InvalidControl("ps service unavailable")
	}
	res, err := h.backend.WorkspacePSDomain(ctx, PSRequest{
		Workspace:    req.Workspace,
		IncludePorts: req.IncludePorts,
		NoCache:      req.NoCache,
	})
	if err != nil {
		return daemon.MuxPSResponse{}, MapDomainError(err)
	}
	out := make([]daemon.MuxWorkspacePSInfo, len(res.Workspaces))
	for i, ws := range res.Workspaces {
		var ports []daemon.MuxPortInfo
		if len(ws.Ports) > 0 {
			ports = make([]daemon.MuxPortInfo, 0, len(ws.Ports))
			for _, pt := range ws.Ports {
				ports = append(ports, portInfoToDTO(pt))
			}
		}
		out[i] = daemon.MuxWorkspacePSInfo{
			DaemonID:           ws.DaemonID,
			Ref:                ws.Ref,
			UID:                ws.UID,
			ID:                 ws.ID,
			Title:              ws.Title,
			Active:             ws.Active,
			Worktree:           ws.Worktree,
			Root:               ws.Root,
			Branch:             ws.Branch,
			BaseBranch:         ws.BaseBranch,
			Dirty:              ws.Dirty,
			DirtyFiles:         ws.DirtyFiles,
			Ahead:              ws.Ahead,
			Behind:             ws.Behind,
			MergeConflicts:     ws.MergeConflicts,
			PendingReviews:     ws.PendingReviews,
			AgentState:         ws.AgentState,
			ActiveAgents:       ws.ActiveAgents,
			RunningAgents:      ws.RunningAgents,
			PendingPermissions: ws.PendingPermissions,
			BlockedPaneRef:     ws.BlockedPaneRef,
			BlockSource:        ws.BlockSource,
			BlockSummary:       ws.BlockSummary,
			SetupState:         ws.SetupState,
			TabCount:           ws.TabCount,
			PaneCount:          ws.PaneCount,
			Ports:              ports,
			LastActivityMs:     ws.LastActivityMs,
		}
	}
	return daemon.MuxPSResponse{
		DaemonID:   res.DaemonID,
		Root:       res.Root,
		Workspaces: out,
	}, nil
}

// RegisterPSHandlers registers `mux.ps` on r.
func RegisterPSHandlers(r *Router, backend PSBackend) {
	h := NewPSHandler(backend)
	HandleTyped(r, daemon.ActionMuxPS, h.PS)
}
