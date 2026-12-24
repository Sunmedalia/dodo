package core

import (
	"context"
	"os"
	"strings"

	"dodo/internal/core/session"
	"dodo/internal/daemon"
)

// SaveSession handles the `mux.save-session` RPC action at the daemon boundary,
// keeping SessionService free of daemon transport request/response DTOs.
func (s *SessionService) SaveSession(req daemon.MuxSessionSnapshotRequest) (daemon.MuxSessionSnapshotResponse, error) {
	path, snap, err := s.Save(req.Path, nil)
	if err != nil {
		return daemon.MuxSessionSnapshotResponse{}, invalidControl("save session failed: " + err.Error())
	}
	tabs, panes, hidden := 0, 0, 0
	for _, ws := range snap.Workspaces {
		tabs += len(ws.Tabs)
		for _, t := range ws.Tabs {
			panes += countLayoutLeaves(t.Layout)
			hidden += len(t.HiddenPanes)
		}
	}
	return daemon.MuxSessionSnapshotResponse{
		OK:          true,
		Path:        path,
		Workspaces:  len(snap.Workspaces),
		Tabs:        tabs,
		Panes:       panes,
		HiddenPanes: hidden,
	}, nil
}

// RestoreSession handles the `mux.restore-session` RPC action at the daemon
// boundary, keeping SessionService free of daemon transport DTOs.
func (s *SessionService) RestoreSession(ctx context.Context, req daemon.MuxSessionSnapshotRequest) (daemon.MuxSessionSnapshotResponse, error) {
	path := strings.TrimSpace(req.Path)
	if path == "" {
		path = s.Path()
	}
	snap, meta, err := session.LoadWithMigration(s.Repo(), path, s.clock.Now())
	if err != nil {
		if os.IsNotExist(err) {
			return daemon.MuxSessionSnapshotResponse{}, notFoundControl("no saved session snapshot found at " + path)
		}
		return daemon.MuxSessionSnapshotResponse{}, invalidControl(err.Error())
	}
	if !req.Force && s.wb != nil {
		if busy, reason := s.wb.CheckBusyForRestore(); busy {
			return daemon.MuxSessionSnapshotResponse{}, busyControl("cannot restore session while " + reason + " (pass force=true to override)")
		}
	}
	res, err := s.Restore(ctx, snap)
	if err != nil {
		return daemon.MuxSessionSnapshotResponse{}, invalidControl("restore session failed: " + err.Error())
	}
	res.Report.MigratedFrom = meta.MigratedFrom
	res.Report.MigrationBackup = meta.MigrationBackup
	s.setLastRestoreReport(&res.Report, nil)
	return daemon.MuxSessionSnapshotResponse{
		OK:          true,
		Path:        path,
		Workspaces:  res.Workspaces,
		Tabs:        res.Tabs,
		Panes:       res.Panes,
		HiddenPanes: res.HiddenPanes,
		Resumed:     res.ResumedAgent,
		Warnings:    res.Warnings,
	}, nil
}
