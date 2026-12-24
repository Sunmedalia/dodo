package core

import (
	"context"
	"fmt"
	"strings"
	"time"

	"dodo/internal/daemon"
)

// --- AI-Agent Native Control Plane ---

func (m *WorkspaceManager) muxPermissions(req daemon.MuxPermissionsRequest) (daemon.MuxPermissionsResponse, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []daemon.MuxPermissionInfo
	if strings.TrimSpace(req.Target) != "" {
		ws, p, err := m.resolveTargetLocked(req.Target)
		if err != nil {
			return daemon.MuxPermissionsResponse{}, err
		}
		if p.Agent != nil {
			for _, perm := range p.Agent.Snapshot().Permissions {
				out = append(out, permissionToDTO(ws.ID, p.ID, perm))
			}
		}
		return daemon.MuxPermissionsResponse{Permissions: out}, nil
	}
	for _, ws := range m.workspaces {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				if p := ws.Panes[id]; p != nil && p.Agent != nil {
					for _, perm := range p.Agent.Snapshot().Permissions {
						out = append(out, permissionToDTO(ws.ID, p.ID, perm))
					}
				}
			}
		}
	}
	return daemon.MuxPermissionsResponse{Permissions: out}, nil
}

func (m *WorkspaceManager) muxApprove(req daemon.MuxApproveRequest) (daemon.MuxApproveResponse, error) {
	decision := strings.ToLower(strings.TrimSpace(req.Decision))
	switch decision {
	case "allow", "allow_once", "once", "yes", "y":
		decision = "allow_once"
	case "always", "allow_always":
		decision = "allow_always"
	case "deny", "reject", "no", "n":
		decision = "reject"
	case "cancel":
		decision = "cancel"
	default:
		return daemon.MuxApproveResponse{}, invalidControl("invalid decision " + req.Decision + " (use allow|always|deny|cancel)")
	}

	m.mu.RLock()
	var targetWS *Workspace
	var targetPane *Pane
	var permID string

	if strings.TrimSpace(req.Target) != "" {
		ws, p, err := m.resolveTargetLocked(req.Target)
		if err != nil {
			m.mu.RUnlock()
			return daemon.MuxApproveResponse{}, err
		}
		targetWS, targetPane = ws, p
	} else {
		// Search for matching permission ID or first pending permission across all workspaces.
		for _, ws := range m.workspaces {
			for _, tab := range ws.tabs {
				for _, id := range tab.allPaneIDs() {
					p := ws.Panes[id]
					if p == nil || p.Agent == nil {
						continue
					}
					for _, perm := range p.Agent.Snapshot().Permissions {
						if req.PermissionID == "" || perm.ID == req.PermissionID {
							targetWS, targetPane, permID = ws, p, perm.ID
							break
						}
					}
					if targetPane != nil {
						break
					}
				}
				if targetPane != nil {
					break
				}
			}
			if targetPane != nil {
				break
			}
		}
	}
	if targetPane == nil && strings.TrimSpace(req.PermissionID) != "" {
		// Check whether another client already resolved this exact permission ID
		// so late approvals return structured AlreadyResolved instead of not_found.
		pid := strings.TrimSpace(req.PermissionID)
		reqInst, _, hasScope := strings.Cut(pid, ":perm-")
		hasMatchingInst := false
		hasAnyAgent := false
		for _, ws := range m.workspaces {
			for _, tab := range ws.tabs {
				for _, id := range tab.allPaneIDs() {
					p := ws.Panes[id]
					if p == nil || p.Agent == nil {
						continue
					}
					hasAnyAgent = true
					if hasScope && p.Agent.InstanceID() == reqInst {
						hasMatchingInst = true
					}
					if prev, ok := p.Agent.LookupResolvedPermission(pid); ok {
						wsID, paneID := ws.ID, p.ID
						m.mu.RUnlock()
						return daemon.MuxApproveResponse{
							OK:              false,
							WorkspaceID:     wsID,
							PaneID:          paneID,
							PermissionID:    prev.PermissionID,
							InstanceID:      prev.InstanceID,
							Decision:        prev.Decision,
							ResolvedBy:      prev.ResolvedBy,
							AlreadyResolved: true,
							Reason:          "already_resolved",
						}, nil
					}
				}
			}
		}
		if hasScope && hasAnyAgent && !hasMatchingInst {
			m.mu.RUnlock()
			return daemon.MuxApproveResponse{}, staleControl("permission belongs to a different execution instance (stale)")
		}
	}
	if targetPane == nil || targetPane.Agent == nil {
		m.mu.RUnlock()
		return daemon.MuxApproveResponse{}, notFoundControl("no agent pane with pending permission found")
	}
	agentCtrl := targetPane.Agent
	wsID, paneID := targetWS.ID, targetPane.ID
	if permID == "" {
		permID = strings.TrimSpace(req.PermissionID)
		if permID == "" {
			if perms := agentCtrl.Snapshot().Permissions; len(perms) > 0 {
				permID = perms[0].ID
			}
		}
	}
	m.mu.RUnlock()

	actor := strings.TrimSpace(req.ClientID)
	if actor == "" {
		actor = "rpc"
	}
	res := agentCtrl.ResolvePermissionWithResult(permID, decision, actor)
	if res.AlreadyResolved {
		return daemon.MuxApproveResponse{
			OK:              false,
			WorkspaceID:     wsID,
			PaneID:          paneID,
			PermissionID:    res.PermissionID,
			InstanceID:      res.InstanceID,
			Decision:        res.Decision,
			ResolvedBy:      res.ResolvedBy,
			AlreadyResolved: true,
			Reason:          res.Reason,
		}, nil
	}
	if !res.Applied {
		switch res.Reason {
		case "not_found":
			return daemon.MuxApproveResponse{}, notFoundControl("pending permission not found")
		case "instance_mismatch":
			return daemon.MuxApproveResponse{}, staleControl("permission belongs to a different execution instance (stale)")
		default:
			return daemon.MuxApproveResponse{}, invalidControl("could not resolve permission (" + res.Reason + ")")
		}
	}
	return daemon.MuxApproveResponse{
		OK:           true,
		WorkspaceID:  wsID,
		PaneID:       paneID,
		PermissionID: res.PermissionID,
		InstanceID:   res.InstanceID,
		Decision:     res.Decision,
		ResolvedBy:   res.ResolvedBy,
	}, nil
}

func (m *WorkspaceManager) muxAgent(ctx context.Context, req daemon.MuxAgentRequest) (daemon.MuxAgentResponse, error) {
	target := strings.TrimSpace(req.Target)
	if target == "" {
		target = "agent"
	}
	op := strings.ToLower(strings.TrimSpace(req.Op))

	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxAgentResponse{}, err
	}
	wsID, paneID := ws.ID, p.ID
	if op == "capabilities" {
		var caps AgentBackendCapabilities
		var agentID string
		if p.Kind == PaneAgent && p.Agent != nil {
			caps = p.Agent.BackendCapabilities()
			agentID = p.Agent.Snapshot().AgentID
		} else if ext := p.ExternalAgentStatus(); ext != nil && strings.TrimSpace(ext.Agent) != "" {
			agentID = ext.Agent
			m.mu.RUnlock()
			caps = m.AgentCapabilitiesFor(agentID)
			return daemon.MuxAgentResponse{
				OK:          true,
				WorkspaceID: wsID,
				PaneID:      paneID,
				Op:          op,
				AgentID:     agentID,
				Capabilities: &daemon.MuxAgentCapabilities{
					Name:                    caps.Name,
					Kind:                    caps.Kind,
					SupportsResume:          caps.SupportsResume,
					SupportsApproval:        caps.SupportsApproval,
					SupportsRewind:          caps.SupportsRewind,
					SupportsCompact:         caps.SupportsCompact,
					SupportsGoal:            caps.SupportsGoal,
					SupportsLoop:            caps.SupportsLoop,
					SupportsStreamingEvents: caps.SupportsStreamingEvents,
					HostInbox:               caps.HostInbox,
					HostGroup:               caps.HostGroup,
					HostOrchestration:       caps.HostOrchestration,
				},
			}, nil
		} else {
			m.mu.RUnlock()
			return daemon.MuxAgentResponse{}, invalidControl(fmt.Sprintf("pane p%d is not an agent pane", p.ID))
		}
		m.mu.RUnlock()
		return daemon.MuxAgentResponse{
			OK:          true,
			WorkspaceID: wsID,
			PaneID:      paneID,
			Op:          op,
			AgentID:     agentID,
			Capabilities: &daemon.MuxAgentCapabilities{
				Name:                    caps.Name,
				Kind:                    caps.Kind,
				SupportsResume:          caps.SupportsResume,
				SupportsApproval:        caps.SupportsApproval,
				SupportsRewind:          caps.SupportsRewind,
				SupportsCompact:         caps.SupportsCompact,
				SupportsGoal:            caps.SupportsGoal,
				SupportsLoop:            caps.SupportsLoop,
				SupportsStreamingEvents: caps.SupportsStreamingEvents,
				HostInbox:               caps.HostInbox,
				HostGroup:               caps.HostGroup,
				HostOrchestration:       caps.HostOrchestration,
			},
		}, nil
	}
	if p.Kind != PaneAgent || p.Agent == nil {
		m.mu.RUnlock()
		return daemon.MuxAgentResponse{}, invalidControl(fmt.Sprintf("pane p%d is not an agent pane", p.ID))
	}
	ag := p.Agent
	m.mu.RUnlock()

	resp := daemon.MuxAgentResponse{
		OK:          true,
		WorkspaceID: wsID,
		PaneID:      paneID,
		Op:          op,
	}
	switch op {
	case "cancel":
		ag.Cancel()
		resp.Message = "cancelled"
	case "mode":
		if strings.TrimSpace(req.Value) == "" {
			return daemon.MuxAgentResponse{}, invalidControl("mode value is required (auto|plan|ask|review|bypass)")
		}
		if err := ag.SetMode(strings.TrimSpace(req.Value)); err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.Mode = ag.Snapshot().Mode
	case "model":
		provID := strings.TrimSpace(req.ProviderID)
		model := strings.TrimSpace(req.Value)
		if provID == "" && strings.Contains(model, "/") {
			if p0, m0, ok := strings.Cut(model, "/"); ok {
				provID, model = strings.TrimSpace(p0), strings.TrimSpace(m0)
			}
		}
		if model == "" {
			return daemon.MuxAgentResponse{}, invalidControl("model value is required (e.g. provider/model or model-id)")
		}
		if provID == "" {
			provID = ag.Snapshot().ProviderID
		}
		if err := ag.SetNativeProviderModel(provID, model); err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		snap := ag.Snapshot()
		resp.Model = snap.Model
	case "switch":
		if strings.TrimSpace(req.Value) == "" {
			return daemon.MuxAgentResponse{}, invalidControl("agent id is required")
		}
		if err := ag.SwitchAgent(strings.TrimSpace(req.Value)); err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.AgentID = ag.Snapshot().AgentID
	case "queue":
		if strings.TrimSpace(req.Value) == "" {
			return daemon.MuxAgentResponse{}, invalidControl("queue prompt is required")
		}
		if err := ag.Queue(req.Value, nil, req.FollowUp); err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.Message = "queued"
	case "clear":
		if err := ag.Clear(); err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.Message = "cleared"
	case "compact":
		msg, err := ag.CompactWithFocus(ctx, req.Value)
		if err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.Message = msg
	case "rewind":
		msg, err := ag.RewindTo(ctx, req.Value)
		if err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.Message = msg
	case "resume":
		sid := strings.TrimSpace(req.Value)
		if sid == "" {
			return daemon.MuxAgentResponse{}, invalidControl("session id is required for resume")
		}
		if err := ag.ResumeSession(sid); err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.Message = "resumed " + sid
	case "list_sessions":
		sessions, err := ag.ListSessions(30)
		if err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		out := make([]daemon.MuxAgentSessionSummary, 0, len(sessions))
		for _, s := range sessions {
			updated := ""
			if !s.UpdatedAt.IsZero() {
				updated = s.UpdatedAt.UTC().Format(time.RFC3339)
			}
			out = append(out, daemon.MuxAgentSessionSummary{
				ID:           s.SessionID,
				Title:        s.Title,
				ProviderID:   s.Provider,
				Model:        s.Model,
				MessageCount: s.MessageCount,
				UpdatedAt:    updated,
			})
		}
		resp.Sessions = out
	case "list_rewinds":
		pts := ag.ListRewindPoints()
		out := make([]daemon.MuxAgentRewindPoint, 0, len(pts))
		for _, pt := range pts {
			created := ""
			if !pt.CreatedAt.IsZero() {
				created = pt.CreatedAt.UTC().Format(time.RFC3339)
			}
			out = append(out, daemon.MuxAgentRewindPoint{
				ID:           pt.ID,
				CheckpointID: pt.CheckpointID,
				BeforeNodeID: pt.BeforeNodeID,
				Prompt:       pt.Prompt,
				CreatedAt:    created,
				FilesCount:   pt.FilesCount,
				Files:        append([]string(nil), pt.Files...),
			})
		}
		resp.RewindPoints = out
	case "effort":
		if err := ag.SetReasoningEffort(strings.TrimSpace(req.Value)); err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.Message = ag.Snapshot().ReasoningEffort
	case "verify":
		if err := ag.SetAutoVerify(strings.TrimSpace(req.Value)); err != nil {
			return daemon.MuxAgentResponse{}, invalidControl(err.Error())
		}
		resp.Message = strings.TrimSpace(req.Value)
	default:
		return daemon.MuxAgentResponse{}, invalidControl("unknown agent op " + req.Op + " (use cancel|mode|model|switch|queue|clear|compact|rewind|resume|capabilities|list_sessions|list_rewinds|effort|verify)")
	}
	return resp, nil
}
