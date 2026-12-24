package core

import (
	"strings"

	"dodo/internal/daemon"
)

func itemKindString(k ItemKind) string {
	switch k {
	case ItemUser:
		return "user"
	case ItemAssistant:
		return "assistant"
	case ItemThinking:
		return "thinking"
	case ItemToolCall:
		return "tool"
	case ItemSystem:
		return "system"
	case ItemError:
		return "error"
	default:
		return "system"
	}
}

func dumpLiveLayoutTreeLocked(ws *Workspace, n *LayoutNode) *daemon.MuxLayoutNodeSpec {
	if n == nil {
		return nil
	}
	if n.IsLeaf() {
		spec := &daemon.MuxLayoutNodeSpec{PaneID: n.PaneID}
		if ws != nil {
			if p := ws.Panes[n.PaneID]; p != nil {
				spec.UID = p.UID
				spec.Kind = string(p.Kind)
				spec.Title = p.CustomTitle
			}
		}
		return spec
	}
	axis := "horizontal"
	if n.Axis == SplitVertical {
		axis = "vertical"
	}
	return &daemon.MuxLayoutNodeSpec{
		Axis:  axis,
		Ratio: n.Ratio,
		Left:  dumpLiveLayoutTreeLocked(ws, n.Left),
		Right: dumpLiveLayoutTreeLocked(ws, n.Right),
	}
}

func (m *WorkspaceManager) muxAgentSnapshot(req daemon.MuxAgentSnapshotRequest) (daemon.MuxAgentSnapshotResponse, error) {
	target := strings.TrimSpace(req.Target)
	if target == "" {
		target = "agent"
	}
	m.mu.RLock()
	ws, p, err := m.resolveTargetLocked(target)
	if err != nil {
		m.mu.RUnlock()
		return daemon.MuxAgentSnapshotResponse{}, err
	}
	if p == nil || p.Kind != PaneAgent || p.Agent == nil {
		m.mu.RUnlock()
		return daemon.MuxAgentSnapshotResponse{}, invalidControl("target pane is not an agent pane")
	}
	ag := p.Agent
	wsID, paneID, paneUID, daemonID := ws.ID, p.ID, p.UID, m.daemonID
	m.mu.RUnlock()

	snap := ag.Snapshot()
	items := make([]daemon.MuxTranscriptItem, 0, len(snap.Items))
	for _, it := range snap.Items {
		items = append(items, daemon.MuxTranscriptItem{
			ID:         it.ID,
			Kind:       itemKindString(it.Kind),
			Text:       it.Text,
			Title:      it.Title,
			ToolName:   it.ToolName,
			ToolStatus: it.ToolStatus,
			Summary:    it.Summary,
			Detail:     it.Detail,
			Finished:   it.Finished,
			CreatedAt:  it.CreatedAt,
		})
	}
	perms := make([]daemon.MuxPermissionInfo, 0, len(snap.Permissions))
	for _, perm := range snap.Permissions {
		perms = append(perms, permissionToDTO(wsID, paneID, perm))
	}
	return daemon.MuxAgentSnapshotResponse{
		DaemonID:     daemonID,
		WorkspaceID:  wsID,
		PaneID:       paneID,
		PaneUID:      paneUID,
		SessionID:    snap.SessionID,
		InstanceID:   ag.InstanceID(),
		AgentID:      snap.AgentID,
		ProviderID:   snap.ProviderID,
		Model:        snap.Model,
		Mode:         snap.Mode,
		State:        snap.State,
		TurnActive:   snap.TurnActive,
		LastError:    snap.LastError,
		InputTokens:  snap.InputTokens,
		OutputTokens: snap.OutputTokens,
		CostUSD:      snap.CostUSD,
		Revision:     ag.Revision(),
		Items:        items,
		Permissions:  perms,
	}, nil
}
