package muxrpc

import (
	"context"
	"math"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

func sanitizeFinite(v float64) float64 {
	if math.IsNaN(v) || math.IsInf(v, 0) {
		return 0
	}
	return v
}

// AgentOpRequest describes a transport-free agent control command.
type AgentOpRequest struct {
	Target        string
	Op            string
	Value         string
	ProviderID    string
	FollowUp      bool
	RestoreFiles  *bool
	RunMode       *appport.AgentRunModeRequest
	AllWorkspaces bool
	Limit         int
}

// AgentOpResult summarizes the outcome of a transport-free agent control command.
type AgentOpResult struct {
	OK            bool
	WorkspaceID   int
	PaneID        int
	Op            string
	Message       string
	Mode          string
	Model         string
	AgentID       string
	Capabilities  *appport.AgentCapabilities
	Sessions      []appport.AgentSessionSummary
	RewindPoints  []appport.RewindPointInfo
	SearchHits    []appport.AgentSessionSearchHit
	SlashCommands []appport.SlashCommandInfo
	MCPServers    []appport.MCPServerStatusInfo
}

// AgentBackend exposes transport-free agent permission, control, and snapshot operations.
type AgentBackend interface {
	ListPermissions(target string) ([]appport.PermissionItem, error)
	ResolveApproval(req appport.ApprovalDecision) (appport.ApprovalResult, error)
	ExecuteAgentOp(ctx context.Context, req AgentOpRequest) (AgentOpResult, error)
	AgentTranscriptSnapshot(target string) (appport.AgentTranscriptSnapshot, error)
}

// AgentHandler translates AgentBackend domain operations to daemon wire DTOs.
type AgentHandler struct {
	backend AgentBackend
}

// NewAgentHandler constructs a daemon wire adapter for agent control and snapshot RPCs.
func NewAgentHandler(backend AgentBackend) *AgentHandler {
	return &AgentHandler{backend: backend}
}

func permissionItemToDTO(p appport.PermissionItem) daemon.MuxPermissionInfo {
	var opts []daemon.MuxPermissionOption
	if len(p.Options) > 0 {
		opts = make([]daemon.MuxPermissionOption, 0, len(p.Options))
		for _, o := range p.Options {
			opts = append(opts, daemon.MuxPermissionOption{
				ID:   o.ID,
				Kind: o.Kind,
				Name: o.Name,
			})
		}
	}
	return daemon.MuxPermissionInfo{
		ID:          p.ID,
		InstanceID:  p.InstanceID,
		WorkspaceID: p.WorkspaceID,
		PaneID:      p.PaneID,
		AgentName:   p.AgentName,
		ToolName:    p.ToolName,
		Title:       p.Title,
		Detail:      p.Detail,
		FullDetail:  p.FullDetail,
		Risk:        p.Risk,
		CanAlways:   p.CanAlways,
		Options:     opts,
		CreatedAt:   p.CreatedAt,
	}
}

// Permissions handles `mux.permissions`.
func (h *AgentHandler) Permissions(req daemon.MuxPermissionsRequest) (daemon.MuxPermissionsResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxPermissionsResponse{}, InvalidControl("agent service unavailable")
	}
	perms, err := h.backend.ListPermissions(req.Target)
	if err != nil {
		return daemon.MuxPermissionsResponse{}, MapDomainError(err)
	}
	var out []daemon.MuxPermissionInfo
	if len(perms) > 0 {
		out = make([]daemon.MuxPermissionInfo, 0, len(perms))
		for _, p := range perms {
			out = append(out, permissionItemToDTO(p))
		}
	}
	return daemon.MuxPermissionsResponse{Permissions: out}, nil
}

// Approve handles `mux.approve`.
func (h *AgentHandler) Approve(req daemon.MuxApproveRequest) (daemon.MuxApproveResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxApproveResponse{}, InvalidControl("agent service unavailable")
	}
	res, err := h.backend.ResolveApproval(appport.ApprovalDecision{
		Target:       req.Target,
		PermissionID: req.PermissionID,
		Decision:     req.Decision,
		ClientID:     req.ClientID,
	})
	if err != nil {
		return daemon.MuxApproveResponse{}, MapDomainError(err)
	}
	return daemon.MuxApproveResponse{
		OK:              res.Applied,
		WorkspaceID:     res.WorkspaceID,
		PaneID:          res.PaneID,
		PermissionID:    res.PermissionID,
		InstanceID:      res.InstanceID,
		Decision:        res.Decision,
		ResolvedBy:      res.ResolvedBy,
		AlreadyResolved: res.AlreadyResolved,
		Reason:          res.Reason,
	}, nil
}

// Agent handles `mux.agent`.
func (h *AgentHandler) Agent(ctx context.Context, req daemon.MuxAgentRequest) (daemon.MuxAgentResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxAgentResponse{}, InvalidControl("agent service unavailable")
	}
	res, err := h.backend.ExecuteAgentOp(ctx, AgentOpRequest{
		Target:        req.Target,
		Op:            req.Op,
		Value:         req.Value,
		ProviderID:    req.ProviderID,
		FollowUp:      req.FollowUp,
		RestoreFiles:  req.RestoreFiles,
		RunMode:       req.RunMode,
		AllWorkspaces: req.AllWorkspaces,
		Limit:         req.Limit,
	})
	if err != nil {
		return daemon.MuxAgentResponse{}, MapDomainError(err)
	}
	resp := daemon.MuxAgentResponse{
		OK:            res.OK,
		WorkspaceID:   res.WorkspaceID,
		PaneID:        res.PaneID,
		Op:            res.Op,
		Message:       res.Message,
		Mode:          res.Mode,
		Model:         res.Model,
		AgentID:       res.AgentID,
		SearchHits:    res.SearchHits,
		SlashCommands: res.SlashCommands,
		MCPServers:    res.MCPServers,
	}
	if res.Capabilities != nil {
		c := res.Capabilities
		resp.Capabilities = &daemon.MuxAgentCapabilities{
			Name:                    c.Name,
			Kind:                    c.Kind,
			SupportsResume:          c.SupportsResume,
			SupportsApproval:        c.SupportsApproval,
			SupportsRewind:          c.SupportsRewind,
			SupportsCompact:         c.SupportsCompact,
			SupportsGoal:            c.SupportsGoal,
			SupportsLoop:            c.SupportsLoop,
			SupportsStreamingEvents: c.SupportsStreamingEvents,
			HostInbox:               c.HostInbox,
			HostGroup:               c.HostGroup,
			HostOrchestration:       c.HostOrchestration,
		}
	}
	if len(res.Sessions) > 0 {
		resp.Sessions = make([]daemon.MuxAgentSessionSummary, 0, len(res.Sessions))
		for _, s := range res.Sessions {
			resp.Sessions = append(resp.Sessions, daemon.MuxAgentSessionSummary{
				ID:           s.ID,
				Title:        s.Title,
				ProviderID:   s.ProviderID,
				Model:        s.Model,
				MessageCount: s.MessageCount,
				UpdatedAt:    s.UpdatedAt,
			})
		}
	}
	if len(res.RewindPoints) > 0 {
		resp.RewindPoints = make([]daemon.MuxAgentRewindPoint, 0, len(res.RewindPoints))
		for _, pt := range res.RewindPoints {
			resp.RewindPoints = append(resp.RewindPoints, daemon.MuxAgentRewindPoint{
				ID:           pt.ID,
				CheckpointID: pt.CheckpointID,
				BeforeNodeID: pt.BeforeNodeID,
				Prompt:       pt.Prompt,
				CreatedAt:    pt.CreatedAt,
				FilesCount:   pt.FilesCount,
				Files:        append([]string(nil), pt.Files...),
			})
		}
	}
	return resp, nil
}

// AgentSnapshot handles `mux.agent.snapshot`.
func (h *AgentHandler) AgentSnapshot(req daemon.MuxAgentSnapshotRequest) (daemon.MuxAgentSnapshotResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxAgentSnapshotResponse{}, InvalidControl("agent service unavailable")
	}
	snap, err := h.backend.AgentTranscriptSnapshot(req.Target)
	if err != nil {
		return daemon.MuxAgentSnapshotResponse{}, MapDomainError(err)
	}
	items := make([]daemon.MuxTranscriptItem, 0, len(snap.Items))
	for _, it := range snap.Items {
		items = append(items, daemon.MuxTranscriptItem{
			ID:         it.ID,
			Kind:       it.Kind,
			Text:       it.Text,
			Title:      it.Title,
			ToolName:   it.ToolName,
			ToolStatus: it.ToolStatus,
			Args:       it.Args,
			Summary:    it.Summary,
			Detail:     it.Detail,
			IsDiff:     it.IsDiff,
			DurationMs: it.DurationMs,
			Collapsed:  it.Collapsed,
			Finished:   it.Finished,
			CreatedAt:  it.CreatedAt,
		})
	}
	perms := make([]daemon.MuxPermissionInfo, 0, len(snap.Permissions))
	for _, perm := range snap.Permissions {
		perms = append(perms, permissionItemToDTO(perm))
	}
	return daemon.MuxAgentSnapshotResponse{
		DaemonID:              snap.DaemonID,
		WorkspaceID:           snap.WorkspaceID,
		PaneID:                snap.PaneID,
		PaneUID:               snap.PaneUID,
		SessionID:             snap.SessionID,
		InstanceID:            snap.InstanceID,
		AgentID:               snap.AgentID,
		IsNative:              snap.IsNative,
		ProviderID:            snap.ProviderID,
		Model:                 snap.Model,
		Mode:                  snap.Mode,
		ReasoningEffort:       snap.ReasoningEffort,
		State:                 snap.State,
		TurnActive:            snap.TurnActive,
		LastError:             snap.LastError,
		InputTokens:           snap.InputTokens,
		OutputTokens:          snap.OutputTokens,
		LastPromptTokens:      snap.LastPromptTokens,
		ContextWindow:         snap.ContextWindow,
		FallbackWindow:        snap.FallbackWindow,
		PromptEstimated:       snap.PromptEstimated,
		LastCacheRead:         snap.LastCacheRead,
		HasPricing:            snap.HasPricing,
		CostUSD:               sanitizeFinite(snap.CostUSD),
		OutputTokensPerSecond: sanitizeFinite(snap.OutputTokensPerSecond),
		SpeedEstimated:        snap.SpeedEstimated,
		Revision:              snap.Revision,
		TurnStartedAt:         snap.TurnStartedAt,
		ThinkingDisplay:       snap.ThinkingDisplay,
		Verification:          snap.Verification,
		Draft:                 snap.Draft,
		Queued:                snap.Queued,
		Plan:                  snap.Plan,
		Goal:                  snap.Goal,
		Loop:                  snap.Loop,
		Items:                 items,
		Permissions:           perms,
	}, nil
}

// RegisterAgentHandlers registers agent permission, control, and snapshot RPC actions on r.
func RegisterAgentHandlers(r *Router, backend AgentBackend) {
	h := NewAgentHandler(backend)
	HandleTyped(r, daemon.ActionMuxPermissions, func(_ context.Context, req daemon.MuxPermissionsRequest) (daemon.MuxPermissionsResponse, error) {
		return h.Permissions(req)
	})
	HandleTyped(r, daemon.ActionMuxApprove, func(_ context.Context, req daemon.MuxApproveRequest) (daemon.MuxApproveResponse, error) {
		return h.Approve(req)
	})
	HandleTyped(r, daemon.ActionMuxAgent, h.Agent)
	HandleTyped(r, daemon.ActionMuxAgentSnapshot, func(_ context.Context, req daemon.MuxAgentSnapshotRequest) (daemon.MuxAgentSnapshotResponse, error) {
		return h.AgentSnapshot(req)
	})
}
