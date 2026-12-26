package session

import (
	"context"
	"errors"
	"fmt"
	"os"
	"strings"

	"dodo/internal/appport"
)

// SessionSaveResult summarizes a persisted workbench snapshot without daemon DTOs.
type SessionSaveResult struct {
	Path        string
	Workspaces  int
	Tabs        int
	Panes       int
	HiddenPanes int
}

// SessionRestoreResult summarizes a session restore attempt, including recovery
// metadata populated when snapshot loading or restoration fails.
type SessionRestoreResult struct {
	OK                bool
	Path              string
	Workspaces        int
	Tabs              int
	Panes             int
	HiddenPanes       int
	Resumed           int
	Warnings          []string
	Report            *appport.RestoreReport
	PauseAutoSave     bool
	DisposalOptions   []string
	SnapshotErrorKind string
}

func restoreReportToAppPort(r *RestoreReport) *appport.RestoreReport {
	if r == nil {
		return nil
	}
	out := &appport.RestoreReport{
		Succeeded:          r.Succeeded,
		Skipped:            r.Skipped,
		Failed:             r.Failed,
		NeedsVerifyWorkers: r.NeedsVerifyWorkers,
		MigratedFrom:       r.MigratedFrom,
		MigrationBackup:    r.MigrationBackup,
	}
	if len(r.Items) > 0 {
		out.Items = make([]appport.RestoreReportItem, 0, len(r.Items))
		for _, it := range r.Items {
			out.Items = append(out.Items, appport.RestoreReportItem{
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

// SaveSnapshot persists the current workbench snapshot and returns transport-free layout counts.
func (s *SessionService) SaveSnapshot(path string) (SessionSaveResult, error) {
	savedPath, snap, err := s.Save(path, nil)
	if err != nil {
		return SessionSaveResult{}, appport.NewError(appport.CodeInvalidArgument, "save session failed: "+err.Error())
	}
	tabs, panes, hidden := CountSnapshotLayout(snap)
	return SessionSaveResult{
		Path:        savedPath,
		Workspaces:  len(snap.Workspaces),
		Tabs:        tabs,
		Panes:       panes,
		HiddenPanes: hidden,
	}, nil
}

// RestoreSnapshot loads, migrates, validates busy preconditions, and restores a
// persisted workbench snapshot, returning recovery guidance on failure.
func (s *SessionService) RestoreSnapshot(ctx context.Context, rawPath string, force bool) (SessionRestoreResult, error) {
	path := strings.TrimSpace(rawPath)
	isDefaultPath := path == "" || path == s.Path()
	if path == "" {
		path = s.Path()
	}
	snap, meta, err := LoadWithMigration(s.Repo(), path, s.clock.Now())
	if err != nil {
		if os.IsNotExist(err) {
			return SessionRestoreResult{}, appport.NewError(appport.CodeNotFound, "no saved session snapshot found at "+path)
		}
		errKind, disposals, _ := classifySnapshotLoadError(err, path, nil, s.clock.Now())
		if len(disposals) > 0 && isDefaultPath {
			s.setLastRestoreState(&RestoreReport{}, disposals, true, errKind)
		}
		return SessionRestoreResult{
			OK:                false,
			Path:              path,
			PauseAutoSave:     len(disposals) > 0 && isDefaultPath,
			DisposalOptions:   disposals,
			SnapshotErrorKind: errKind,
		}, appport.NewError(appport.CodeInvalidArgument, err.Error())
	}
	if !force && s.wb != nil {
		if busy, reason := s.wb.CheckBusyForRestore(); busy {
			return SessionRestoreResult{}, appport.NewError(appport.CodeBusy, "cannot restore session while "+reason+" (pass force=true to override)")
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
		return SessionRestoreResult{
			OK:                false,
			Path:              path,
			PauseAutoSave:     isDefaultPath,
			DisposalOptions:   disposals,
			SnapshotErrorKind: "restore_failed",
		}, appport.NewError(appport.CodeInvalidArgument, "restore session failed: "+err.Error())
	}
	res.Report.MigratedFrom = meta.MigratedFrom
	res.Report.MigrationBackup = meta.MigrationBackup
	s.setLastRestoreState(&res.Report, nil, false, "")
	return SessionRestoreResult{
		OK:          true,
		Path:        path,
		Workspaces:  res.Workspaces,
		Tabs:        res.Tabs,
		Panes:       res.Panes,
		HiddenPanes: res.HiddenPanes,
		Resumed:     res.ResumedAgent,
		Warnings:    res.Warnings,
		Report:      restoreReportToAppPort(&res.Report),
	}, nil
}

// RestoreStatus returns the latest restore report, auto-save pause state, and
// active disposal options in transport-free appport form.
func (s *SessionService) RestoreStatus() appport.RestoreStatus {
	report, disposals, paused, errKind := s.LastRestoreState()
	var migratedFrom int
	var migrationBackup string
	if report != nil {
		migratedFrom = report.MigratedFrom
		migrationBackup = report.MigrationBackup
	}
	return appport.RestoreStatus{
		Path:              s.Path(),
		PauseAutoSave:     paused,
		SnapshotErrorKind: errKind,
		DisposalOptions:   disposals,
		MigratedFrom:      migratedFrom,
		MigrationBackup:   migrationBackup,
		Report:            restoreReportToAppPort(report),
	}
}

// RestoreNowStatus executes snapshot restore and returns updated status
// alongside any restore error.
func (s *SessionService) RestoreNowStatus(ctx context.Context) (appport.RestoreStatus, error) {
	if s == nil {
		return appport.RestoreStatus{}, appport.NewError(appport.CodeUnavailable, "session service unavailable")
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return s.RestoreStatus(), appport.WrapError(appport.CodeTimeout, err.Error(), err)
			}
			if errors.Is(err, context.Canceled) {
				return s.RestoreStatus(), appport.WrapError(appport.CodeCancelled, err.Error(), err)
			}
			return s.RestoreStatus(), err
		}
	}
	_, err := s.RestoreSnapshot(ctx, "", false)
	st := s.RestoreStatus()
	if err != nil {
		return st, err
	}
	return st, nil
}

// RetryRestoreStatus re-attempts retryable failed items from the latest restore
// report and returns updated transport-free restore status.
func (s *SessionService) RetryRestoreStatus(ctx context.Context) (appport.RestoreStatus, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			if errors.Is(err, context.DeadlineExceeded) {
				return appport.RestoreStatus{}, appport.WrapError(appport.CodeTimeout, err.Error(), err)
			}
			if errors.Is(err, context.Canceled) {
				return appport.RestoreStatus{}, appport.WrapError(appport.CodeCancelled, err.Error(), err)
			}
			return appport.RestoreStatus{}, err
		}
	}
	updated, err := s.RetryFailedRestore(ctx)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return appport.RestoreStatus{}, appport.WrapError(appport.CodeTimeout, err.Error(), err)
		}
		if errors.Is(err, context.Canceled) {
			return appport.RestoreStatus{}, appport.WrapError(appport.CodeCancelled, err.Error(), err)
		}
		return appport.RestoreStatus{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
	}
	_, disposals, paused, errKind := s.LastRestoreState()
	return appport.RestoreStatus{
		Path:              s.Path(),
		PauseAutoSave:     paused,
		SnapshotErrorKind: errKind,
		DisposalOptions:   disposals,
		MigratedFrom:      updated.MigratedFrom,
		MigrationBackup:   updated.MigrationBackup,
		Report:            restoreReportToAppPort(&updated),
	}, nil
}

// DisposeSnapshot executes a user-confirmed disposal action and returns the
// transport-free result.
func (s *SessionService) DisposeSnapshot(action string) (appport.SessionDisposeResult, error) {
	backupPath, paused, err := s.Dispose(action)
	if err != nil {
		return appport.SessionDisposeResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
	}
	msg := fmt.Sprintf("disposal action %q applied", action)
	if backupPath != "" {
		msg += fmt.Sprintf(" (backup: %s)", backupPath)
	}
	return appport.SessionDisposeResult{
		OK:            true,
		Action:        action,
		Path:          s.Path(),
		BackupPath:    backupPath,
		PauseAutoSave: paused,
		Message:       msg,
	}, nil
}
