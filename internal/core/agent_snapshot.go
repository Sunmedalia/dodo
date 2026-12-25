package core

import (
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/agentctrl"
)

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

	return agentctrl.BuildTranscriptSnapshot(ag, daemonID, wsID, paneID, paneUID), nil
}
