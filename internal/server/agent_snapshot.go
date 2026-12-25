package server

import (
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core"
	"dodo/internal/core/agentctrl"
)

// AgentTranscriptSnapshot captures a structured, immutable transcript and
// pending-permission snapshot of the target agent pane without daemon DTOs.
func (d *ControlDispatcher) AgentTranscriptSnapshot(target string) (appport.AgentTranscriptSnapshot, error) {
	if err := d.requireReady(); err != nil {
		return appport.AgentTranscriptSnapshot{}, err
	}
	target = strings.TrimSpace(target)
	if target == "" {
		target = "agent"
	}
	ioPane, err := d.k.ResolvePaneForIO(target)
	if err != nil {
		return appport.AgentTranscriptSnapshot{}, err
	}
	if ioPane.Pane.Kind != core.PaneAgent || ioPane.Agent == nil {
		return appport.AgentTranscriptSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "target pane is not an agent pane")
	}
	return agentctrl.BuildTranscriptSnapshot(ioPane.Agent, d.k.DaemonID(), ioPane.Pane.WorkspaceID, ioPane.Pane.PaneID, ioPane.Pane.PaneUID), nil
}
