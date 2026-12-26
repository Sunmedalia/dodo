package server

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core"
	"dodo/internal/core/agentctrl"
	"dodo/internal/server/muxrpc"
)

// ListPermissions lists pending agent approval requests for target (or across
// all workspaces when target is empty) in transport-free appport form.
func (d *ControlDispatcher) ListPermissions(target string) ([]appport.PermissionItem, error) {
	if err := d.requireReady(); err != nil {
		return nil, err
	}
	var out []appport.PermissionItem
	if strings.TrimSpace(target) != "" {
		ioPane, err := d.k.ResolvePaneForIO(target)
		if err != nil {
			return nil, err
		}
		if ioPane.Agent != nil {
			for _, perm := range ioPane.Agent.Snapshot().Permissions {
				out = append(out, core.PermissionToAppPort(ioPane.Pane.WorkspaceID, ioPane.Pane.PaneID, perm))
			}
		}
		return out, nil
	}
	for _, ap := range d.k.AgentPanes() {
		if ap.Agent == nil {
			continue
		}
		for _, perm := range ap.Agent.Snapshot().Permissions {
			out = append(out, core.PermissionToAppPort(ap.WorkspaceID, ap.PaneID, perm))
		}
	}
	return out, nil
}

// ResolveApproval applies a permission decision to a pending agent approval request.
func (d *ControlDispatcher) ResolveApproval(req appport.ApprovalDecision) (appport.ApprovalResult, error) {
	if err := d.requireReady(); err != nil {
		return appport.ApprovalResult{}, err
	}
	decision, ok := agentctrl.NormalizeApprovalDecision(req.Decision)
	if !ok {
		return appport.ApprovalResult{}, appport.NewError(appport.CodeInvalidArgument, "invalid decision "+req.Decision+" (use allow|always|deny|cancel)")
	}

	var targetWSID, targetPaneID int
	var targetAgent *core.AgentController
	var permID string

	if strings.TrimSpace(req.Target) != "" {
		ioPane, err := d.k.ResolvePaneForIO(req.Target)
		if err != nil {
			return appport.ApprovalResult{}, err
		}
		targetWSID, targetPaneID, targetAgent = ioPane.Pane.WorkspaceID, ioPane.Pane.PaneID, ioPane.Agent
	} else {
		allAgents := d.k.AgentPanes()
		for _, ap := range allAgents {
			if ap.Agent == nil {
				continue
			}
			for _, perm := range ap.Agent.Snapshot().Permissions {
				if req.PermissionID == "" || perm.ID == req.PermissionID {
					targetWSID, targetPaneID, targetAgent, permID = ap.WorkspaceID, ap.PaneID, ap.Agent, perm.ID
					break
				}
			}
			if targetAgent != nil {
				break
			}
		}
		if targetAgent == nil && strings.TrimSpace(req.PermissionID) != "" {
			pid := strings.TrimSpace(req.PermissionID)
			reqInst, _, hasScope := strings.Cut(pid, ":perm-")
			hasMatchingInst := false
			hasAnyAgent := false
			for _, ap := range allAgents {
				if ap.Agent == nil {
					continue
				}
				hasAnyAgent = true
				if hasScope && ap.Agent.InstanceID() == reqInst {
					hasMatchingInst = true
				}
				if prev, found := ap.Agent.LookupResolvedPermission(pid); found {
					return appport.ApprovalResult{
						Applied:         false,
						WorkspaceID:     ap.WorkspaceID,
						PaneID:          ap.PaneID,
						PermissionID:    prev.PermissionID,
						InstanceID:      prev.InstanceID,
						Decision:        prev.Decision,
						ResolvedBy:      prev.ResolvedBy,
						AlreadyResolved: true,
						Reason:          "already_resolved",
					}, nil
				}
			}
			if hasScope && hasAnyAgent && !hasMatchingInst {
				return appport.ApprovalResult{}, appport.NewError(appport.CodeStalePrecondition, "permission belongs to a different execution instance (stale)")
			}
		}
	}

	if targetAgent == nil {
		return appport.ApprovalResult{}, appport.NewError(appport.CodeNotFound, "no agent pane with pending permission found")
	}
	if permID == "" {
		permID = strings.TrimSpace(req.PermissionID)
		if permID == "" {
			if perms := targetAgent.Snapshot().Permissions; len(perms) > 0 {
				permID = perms[0].ID
			}
		}
	}

	actor := strings.TrimSpace(req.ClientID)
	if actor == "" {
		actor = "rpc"
	}
	res := targetAgent.ResolvePermissionWithResult(permID, decision, actor)
	if res.AlreadyResolved {
		return appport.ApprovalResult{
			Applied:         false,
			WorkspaceID:     targetWSID,
			PaneID:          targetPaneID,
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
		WorkspaceID:  targetWSID,
		PaneID:       targetPaneID,
		PermissionID: res.PermissionID,
		InstanceID:   res.InstanceID,
		Decision:     res.Decision,
		ResolvedBy:   res.ResolvedBy,
	}, nil
}

// ExecuteAgentOp runs a transport-free control operation against a target agent pane.
func (d *ControlDispatcher) ExecuteAgentOp(ctx context.Context, req muxrpc.AgentOpRequest) (muxrpc.AgentOpResult, error) {
	if err := d.requireReady(); err != nil {
		return muxrpc.AgentOpResult{}, err
	}
	target := strings.TrimSpace(req.Target)
	if target == "" {
		target = "agent"
	}
	op := strings.ToLower(strings.TrimSpace(req.Op))

	ioPane, err := d.k.ResolvePaneForIO(target)
	if err != nil {
		return muxrpc.AgentOpResult{}, err
	}
	wsID, paneID := ioPane.Pane.WorkspaceID, ioPane.Pane.PaneID
	if op == "capabilities" && (ioPane.Pane.Kind != core.PaneAgent || ioPane.Agent == nil) {
		if extAgent := strings.TrimSpace(ioPane.Pane.ExternalAgent); extAgent != "" {
			caps := d.m.AgentCapabilitiesFor(extAgent)
			return muxrpc.AgentOpResult{
				OK:           true,
				WorkspaceID:  wsID,
				PaneID:       paneID,
				Op:           op,
				AgentID:      extAgent,
				Capabilities: agentctrl.CapabilitiesToAppPort(caps),
			}, nil
		}
		return muxrpc.AgentOpResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("pane p%d is not an agent pane", paneID))
	}
	if ioPane.Pane.Kind != core.PaneAgent || ioPane.Agent == nil {
		return muxrpc.AgentOpResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("pane p%d is not an agent pane", paneID))
	}

	res, err := agentctrl.ExecuteOp(ctx, ioPane.Agent, wsID, paneID, agentctrl.OpRequest{
		Op:            op,
		Value:         req.Value,
		ProviderID:    req.ProviderID,
		FollowUp:      req.FollowUp,
		RestoreFiles:  req.RestoreFiles,
		RunMode:       req.RunMode,
		AllWorkspaces: req.AllWorkspaces,
		Limit:         req.Limit,
	})
	if err != nil {
		return muxrpc.AgentOpResult{}, err
	}
	return muxrpc.AgentOpResult{
		OK:            res.OK,
		WorkspaceID:   res.WorkspaceID,
		PaneID:        res.PaneID,
		Op:            res.Op,
		Message:       res.Message,
		Mode:          res.Mode,
		Model:         res.Model,
		AgentID:       res.AgentID,
		Capabilities:  res.Capabilities,
		Sessions:      res.Sessions,
		RewindPoints:  res.RewindPoints,
		SearchHits:    res.SearchHits,
		SlashCommands: res.SlashCommands,
		MCPServers:    res.MCPServers,
	}, nil
}
