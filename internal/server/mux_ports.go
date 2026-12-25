package server

import (
	"sort"

	"dodo/internal/appport"
	"dodo/internal/terminal"
)

// ListListeningPorts scans the process trees of live terminal panes in the
// target workspace (or all workspaces when wsTarget is empty) and attributes
// each listening TCP port to its owning workspace and pane.
func (d *ControlDispatcher) ListListeningPorts(wsTarget string) (appport.PortsListResult, error) {
	if err := d.requireReady(); err != nil {
		return appport.PortsListResult{}, err
	}
	daemonID, root, entries, err := d.k.TerminalShellPIDs(wsTarget)
	if err != nil {
		return appport.PortsListResult{}, err
	}
	rootPIDs := make([]int, 0, len(entries))
	for _, ent := range entries {
		rootPIDs = append(rootPIDs, ent.ShellPID)
	}

	byRoot := terminal.ListeningPortsForPIDTrees(rootPIDs)
	var ports []appport.PortInfo
	for _, ent := range entries {
		for _, lp := range byRoot[ent.ShellPID] {
			ports = append(ports, appport.PortInfo{
				WorkspaceRef:   ent.WorkspaceRef,
				WorkspaceID:    ent.WorkspaceID,
				WorkspaceTitle: ent.WorkspaceTitle,
				PaneRef:        ent.PaneRef,
				PaneUID:        ent.PaneUID,
				PaneID:         ent.PaneID,
				PaneTitle:      ent.PaneTitle,
				Proto:          lp.Proto,
				Address:        lp.Address,
				Port:           lp.Port,
				PID:            lp.PID,
				Process:        lp.Process,
				URL:            lp.URL,
			})
		}
	}
	sort.Slice(ports, func(i, j int) bool {
		if ports[i].WorkspaceID != ports[j].WorkspaceID {
			return ports[i].WorkspaceID < ports[j].WorkspaceID
		}
		if ports[i].Port != ports[j].Port {
			return ports[i].Port < ports[j].Port
		}
		return ports[i].PaneID < ports[j].PaneID
	})
	return appport.PortsListResult{
		DaemonID: daemonID,
		Root:     root,
		Ports:    ports,
	}, nil
}
