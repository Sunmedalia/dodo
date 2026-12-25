package core

import (
	"strings"

	"dodo/internal/appport"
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

// AgentTranscriptSnapshot captures a structured, immutable transcript and
// pending-permission snapshot of the target agent pane without daemon DTOs.
func (mx *muxService) AgentTranscriptSnapshot(target string) (appport.AgentTranscriptSnapshot, error) {
	m := mx.m
	target = strings.TrimSpace(target)
	if target == "" {
		target = "agent"
	}
	m.mu.RLock()
	ws, p, err := mx.resolveTargetLocked(target)
	if err != nil {
		m.mu.RUnlock()
		return appport.AgentTranscriptSnapshot{}, err
	}
	if p == nil || p.Kind != PaneAgent || p.Agent == nil {
		m.mu.RUnlock()
		return appport.AgentTranscriptSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "target pane is not an agent pane")
	}
	ag := p.Agent
	wsID, paneID, paneUID, daemonID := ws.ID, p.ID, p.UID, m.daemonID
	m.mu.RUnlock()

	snap := ag.Snapshot()
	items := make([]appport.TranscriptItem, 0, len(snap.Items))
	for _, it := range snap.Items {
		items = append(items, appport.TranscriptItem{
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
	perms := make([]appport.PermissionItem, 0, len(snap.Permissions))
	for _, perm := range snap.Permissions {
		perms = append(perms, permissionToAppPort(wsID, paneID, perm))
	}
	return appport.AgentTranscriptSnapshot{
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
