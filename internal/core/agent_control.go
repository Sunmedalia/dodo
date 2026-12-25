package core

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/agentctrl"
	"dodo/internal/core/muxrpc"
)

func permissionToAppPort(wsID, paneID int, p *PendingPermission) appport.PermissionItem {
	return agentctrl.PermissionToAppPort(wsID, paneID, p)
}

// ListPermissions lists pending agent approval requests for target (or across
// all workspaces when target is empty) in transport-free appport form.
func (mx *muxService) ListPermissions(target string) ([]appport.PermissionItem, error) {
	m := mx.m
	m.mu.RLock()
	defer m.mu.RUnlock()
	var out []appport.PermissionItem
	if strings.TrimSpace(target) != "" {
		ws, p, err := mx.resolveTargetLocked(target)
		if err != nil {
			return nil, err
		}
		if p.Agent != nil {
			for _, perm := range p.Agent.Snapshot().Permissions {
				out = append(out, agentctrl.PermissionToAppPort(ws.ID, p.ID, perm))
			}
		}
		return out, nil
	}
	for _, ws := range m.workspaces {
		for _, tab := range ws.tabs {
			for _, id := range tab.allPaneIDs() {
				if p := ws.Panes[id]; p != nil && p.Agent != nil {
					for _, perm := range p.Agent.Snapshot().Permissions {
						out = append(out, agentctrl.PermissionToAppPort(ws.ID, p.ID, perm))
					}
				}
			}
		}
	}
	return out, nil
}

// ResolveApproval applies a permission decision to a pending agent approval request.
func (mx *muxService) ResolveApproval(req appport.ApprovalDecision) (appport.ApprovalResult, error) {
	m := mx.m
	decision, ok := agentctrl.NormalizeApprovalDecision(req.Decision)
	if !ok {
		return appport.ApprovalResult{}, appport.NewError(appport.CodeInvalidArgument, "invalid decision "+req.Decision+" (use allow|always|deny|cancel)")
	}

	m.mu.RLock()
	var targetWS *Workspace
	var targetPane *Pane
	var permID string

	if strings.TrimSpace(req.Target) != "" {
		ws, p, err := mx.resolveTargetLocked(req.Target)
		if err != nil {
			m.mu.RUnlock()
			return appport.ApprovalResult{}, err
		}
		targetWS, targetPane = ws, p
	} else {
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
						return appport.ApprovalResult{
							Applied:         false,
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
			return appport.ApprovalResult{}, appport.NewError(appport.CodeStalePrecondition, "permission belongs to a different execution instance (stale)")
		}
	}
	if targetPane == nil || targetPane.Agent == nil {
		m.mu.RUnlock()
		return appport.ApprovalResult{}, appport.NewError(appport.CodeNotFound, "no agent pane with pending permission found")
	}
	ag := targetPane.Agent
	wsID, paneID := targetWS.ID, targetPane.ID
	if permID == "" {
		permID = strings.TrimSpace(req.PermissionID)
		if permID == "" {
			if perms := ag.Snapshot().Permissions; len(perms) > 0 {
				permID = perms[0].ID
			}
		}
	}
	m.mu.RUnlock()

	actor := strings.TrimSpace(req.ClientID)
	if actor == "" {
		actor = "rpc"
	}
	res := ag.ResolvePermissionWithResult(permID, decision, actor)
	if res.AlreadyResolved {
		return appport.ApprovalResult{
			Applied:         false,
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
			return appport.ApprovalResult{}, appport.NewError(appport.CodeNotFound, "pending permission not found")
		case "instance_mismatch":
			return appport.ApprovalResult{}, appport.NewError(appport.CodeStalePrecondition, "permission belongs to a different execution instance (stale)")
		default:
			return appport.ApprovalResult{}, appport.NewError(appport.CodeInvalidArgument, "could not resolve permission ("+res.Reason+")")
		}
	}
	return appport.ApprovalResult{
		Applied:      true,
		WorkspaceID:  wsID,
		PaneID:       paneID,
		PermissionID: res.PermissionID,
		InstanceID:   res.InstanceID,
		Decision:     res.Decision,
		ResolvedBy:   res.ResolvedBy,
	}, nil
}

// ExecuteAgentOp runs a transport-free control operation against a target agent pane.
func (mx *muxService) ExecuteAgentOp(ctx context.Context, req muxrpc.AgentOpRequest) (muxrpc.AgentOpResult, error) {
	m := mx.m
	target := strings.TrimSpace(req.Target)
	if target == "" {
		target = "agent"
	}
	op := strings.ToLower(strings.TrimSpace(req.Op))

	m.mu.RLock()
	ws, p, err := mx.resolveTargetLocked(target)
	if err != nil {
		m.mu.RUnlock()
		return muxrpc.AgentOpResult{}, err
	}
	wsID, paneID := ws.ID, p.ID
	if op == "capabilities" && (p.Kind != PaneAgent || p.Agent == nil) {
		if ext := p.ExternalAgentStatus(); ext != nil && strings.TrimSpace(ext.Agent) != "" {
			agentID := ext.Agent
			m.mu.RUnlock()
			caps := m.AgentCapabilitiesFor(agentID)
			return muxrpc.AgentOpResult{
				OK:           true,
				WorkspaceID:  wsID,
				PaneID:       paneID,
				Op:           op,
				AgentID:      agentID,
				Capabilities: agentctrl.CapabilitiesToAppPort(caps),
			}, nil
		}
		m.mu.RUnlock()
		return muxrpc.AgentOpResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("pane p%d is not an agent pane", p.ID))
	}
	if p.Kind != PaneAgent || p.Agent == nil {
		m.mu.RUnlock()
		return muxrpc.AgentOpResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("pane p%d is not an agent pane", p.ID))
	}
	ag := p.Agent
	m.mu.RUnlock()

	res, err := agentctrl.ExecuteOp(ctx, ag, wsID, paneID, agentctrl.OpRequest{
		Op:         op,
		Value:      req.Value,
		ProviderID: req.ProviderID,
		FollowUp:   req.FollowUp,
	})
	if err != nil {
		return muxrpc.AgentOpResult{}, err
	}
	return muxrpc.AgentOpResult{
		OK:           res.OK,
		WorkspaceID:  res.WorkspaceID,
		PaneID:       res.PaneID,
		Op:           res.Op,
		Message:      res.Message,
		Mode:         res.Mode,
		Model:        res.Model,
		AgentID:      res.AgentID,
		Capabilities: res.Capabilities,
		Sessions:     res.Sessions,
		RewindPoints: res.RewindPoints,
	}, nil
}
