package core

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"dodo/internal/core/session"
	"dodo/internal/daemon"
)

func restoreReportToDTO(r *RestoreReport) *daemon.MuxRestoreReport {
	if r == nil {
		return nil
	}
	out := &daemon.MuxRestoreReport{
		Succeeded:          r.Succeeded,
		Skipped:            r.Skipped,
		Failed:             r.Failed,
		NeedsVerifyWorkers: r.NeedsVerifyWorkers,
		MigratedFrom:       r.MigratedFrom,
		MigrationBackup:    r.MigrationBackup,
	}
	if len(r.Items) > 0 {
		out.Items = make([]daemon.MuxRestoreReportItem, 0, len(r.Items))
		for _, it := range r.Items {
			out.Items = append(out.Items, daemon.MuxRestoreReportItem{
				Category:    it.Category,
				ID:          it.ID,
				Label:       it.Label,
				Status:      it.Status,
				Detail:      it.Detail,
				Retryable:   it.Retryable,
				WorkspaceID: it.WorkspaceID,
				PaneID:      it.PaneID,
				SessionID:   it.SessionID,
				FilePath:    it.FilePath,
			})
		}
	}
	return out
}

// SaveSession handles the `mux.save_session` RPC action at the daemon boundary,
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

// RestoreSession handles the `mux.restore_session` RPC action at the daemon
// boundary, returning full restore report boundaries and disposal options on
// incompatible snapshots.
func (s *SessionService) RestoreSession(ctx context.Context, req daemon.MuxSessionSnapshotRequest) (daemon.MuxSessionSnapshotResponse, error) {
	path := strings.TrimSpace(req.Path)
	isDefaultPath := path == "" || path == s.Path()
	if path == "" {
		path = s.Path()
	}
	snap, meta, err := session.LoadWithMigration(s.Repo(), path, s.clock.Now())
	if err != nil {
		if os.IsNotExist(err) {
			return daemon.MuxSessionSnapshotResponse{}, notFoundControl("no saved session snapshot found at " + path)
		}
		errKind, disposals, _ := classifySnapshotLoadError(err, path, nil, s.clock.Now())
		if len(disposals) > 0 && isDefaultPath {
			s.setLastRestoreState(&RestoreReport{}, disposals, true, errKind)
		}
		resp := daemon.MuxSessionSnapshotResponse{
			OK:                false,
			Path:              path,
			PauseAutoSave:     len(disposals) > 0 && isDefaultPath,
			DisposalOptions:   disposals,
			SnapshotErrorKind: errKind,
		}
		ce := &daemon.ControlError{Code: daemon.CodeControlInvalid, Message: err.Error()}
		if raw, mErr := json.Marshal(resp); mErr == nil {
			ce.Payload = raw
		}
		return daemon.MuxSessionSnapshotResponse{}, ce
	}
	if !req.Force && s.wb != nil {
		if busy, reason := s.wb.CheckBusyForRestore(); busy {
			return daemon.MuxSessionSnapshotResponse{}, busyControl("cannot restore session while " + reason + " (pass force=true to override)")
		}
	}
	res, err := s.Restore(ctx, snap)
	if err != nil {
		disposals := []string{
			"Keep snapshot intact (auto-save paused)",
			"Retry restore after fixing missing workspace/layout",
			"Start fresh with --no-session",
		}
		if isDefaultPath {
			s.setLastRestoreState(&RestoreReport{}, disposals, true, "restore_failed")
		}
		resp := daemon.MuxSessionSnapshotResponse{
			OK:                false,
			Path:              path,
			PauseAutoSave:     isDefaultPath,
			DisposalOptions:   disposals,
			SnapshotErrorKind: "restore_failed",
		}
		ce := &daemon.ControlError{Code: daemon.CodeControlInvalid, Message: "restore session failed: " + err.Error()}
		if raw, mErr := json.Marshal(resp); mErr == nil {
			ce.Payload = raw
		}
		return daemon.MuxSessionSnapshotResponse{}, ce
	}
	res.Report.MigratedFrom = meta.MigratedFrom
	res.Report.MigrationBackup = meta.MigrationBackup
	s.setLastRestoreState(&res.Report, nil, false, "")
	return daemon.MuxSessionSnapshotResponse{
		OK:          true,
		Path:        path,
		Workspaces:  res.Workspaces,
		Tabs:        res.Tabs,
		Panes:       res.Panes,
		HiddenPanes: res.HiddenPanes,
		Resumed:     res.ResumedAgent,
		Warnings:    res.Warnings,
		Report:      restoreReportToDTO(&res.Report),
	}, nil
}

// RestoreReport handles `mux.restore_report`, returning the latest restore
// report, auto-save pause state, and active disposal options.
func (s *SessionService) RestoreReport() (daemon.MuxRestoreStatusResponse, error) {
	report, disposals, paused, errKind := s.LastRestoreState()
	return daemon.MuxRestoreStatusResponse{
		Path:              s.Path(),
		PauseAutoSave:     paused,
		SnapshotErrorKind: errKind,
		DisposalOptions:   disposals,
		Report:            restoreReportToDTO(report),
	}, nil
}

// RetryRestore handles `mux.retry_restore`, re-attempting retryable failed items
// from the latest restore report.
func (s *SessionService) RetryRestore(ctx context.Context) (daemon.MuxRestoreStatusResponse, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return daemon.MuxRestoreStatusResponse{}, &daemon.ControlError{Code: daemon.CodeControlTimeout, Message: err.Error()}
			}
			return daemon.MuxRestoreStatusResponse{}, err
		}
	}
	updated, err := s.RetryFailedRestore(ctx)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return daemon.MuxRestoreStatusResponse{}, &daemon.ControlError{Code: daemon.CodeControlTimeout, Message: err.Error()}
		}
		if errors.Is(err, context.Canceled) {
			return daemon.MuxRestoreStatusResponse{}, err
		}
		return daemon.MuxRestoreStatusResponse{}, invalidControl(err.Error())
	}
	_, disposals, paused, errKind := s.LastRestoreState()
	return daemon.MuxRestoreStatusResponse{
		Path:              s.Path(),
		PauseAutoSave:     paused,
		SnapshotErrorKind: errKind,
		DisposalOptions:   disposals,
		Report:            restoreReportToDTO(&updated),
	}, nil
}

// DisposeSession handles `mux.session_dispose`, executing a user-confirmed
// disposal action (keep, resume_autosave, or backup_and_clear).
func (s *SessionService) DisposeSession(req daemon.MuxSessionDisposeRequest) (daemon.MuxSessionDisposeResponse, error) {
	backupPath, paused, err := s.Dispose(req.Action)
	if err != nil {
		return daemon.MuxSessionDisposeResponse{}, invalidControl(err.Error())
	}
	msg := fmt.Sprintf("disposal action %q applied", req.Action)
	if backupPath != "" {
		msg += fmt.Sprintf(" (backup: %s)", backupPath)
	}
	return daemon.MuxSessionDisposeResponse{
		OK:            true,
		Action:        req.Action,
		Path:          s.Path(),
		BackupPath:    backupPath,
		PauseAutoSave: paused,
		Message:       msg,
	}, nil
}
