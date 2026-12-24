package core

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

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

func (c *localAppClient) Diagnostics(ctx context.Context) (appport.DiagnosticsSummary, error) {
	if err := c.requireManager(); err != nil {
		return appport.DiagnosticsSummary{}, err
	}
	sum := c.m.DiagnosticsSummary(ctx, DiagnosticsOptions{})
	blocked := make([]appport.BlockedTaskDiagnostic, 0, len(sum.Orchestration.BlockedTasks))
	for _, b := range sum.Orchestration.BlockedTasks {
		blocked = append(blocked, appport.BlockedTaskDiagnostic{
			RunID:      b.RunID,
			TaskID:     b.TaskID,
			DispatchID: b.DispatchID,
			WorkerID:   b.WorkerID,
			Agent:      b.Agent,
			Status:     b.Status,
			OpenGateID: b.OpenGateID,
		})
	}
	return appport.DiagnosticsSummary{
		CapturedAt:  sum.CapturedAt,
		Version:     sum.Version,
		BuildID:     sum.BuildID,
		DaemonID:    sum.DaemonID,
		ProjectName: sum.ProjectName,
		Workspaces:  sum.Workspaces,
		Session: appport.SessionDiagnostics{
			SnapshotPath:         sum.Session.SnapshotPath,
			LastSaveAt:           sum.Session.LastSaveAt,
			LastSaveError:        sum.Session.LastSaveError,
			LastExitOperation:    sum.Session.LastExitOperation,
			LastExitError:        sum.Session.LastExitError,
			LastExitHint:         sum.Session.LastExitHint,
			PauseAutoSave:        sum.Session.PauseAutoSave,
			DisposalOptionsCount: sum.Session.DisposalOptionsCount,
			MigratedFrom:         sum.Session.MigratedFrom,
			RestoreSucceeded:     sum.Session.RestoreSucceeded,
			RestoreSkipped:       sum.Session.RestoreSkipped,
			RestoreFailed:        sum.Session.RestoreFailed,
			NeedsVerifyWorkers:   sum.Session.NeedsVerifyWorkers,
		},
		Events: appport.EventDiagnostics{
			CurrentSeq:        sum.Events.CurrentSeq,
			SeqGapCount:       sum.Events.SeqGapCount,
			DaemonChangeCount: sum.Events.DaemonChangeCount,
		},
		Inbox: appport.InboxDiagnostics{
			TotalMessages:          sum.Inbox.TotalMessages,
			UnreadCount:            sum.Inbox.UnreadCount,
			PendingScheduleRetries: append([]string(nil), sum.Inbox.PendingScheduleRetries...),
		},
		Orchestration: appport.OrchestrationDiagnostics{
			ActiveRuns:         sum.Orchestration.ActiveRuns,
			PendingNotices:     sum.Orchestration.PendingNotices,
			PausedIntegrations: append([]string(nil), sum.Orchestration.PausedIntegrations...),
			BlockedTasks:       blocked,
			ReadError:          sum.Orchestration.ReadError,
		},
	}, nil
}

func (c *localAppClient) RestoreReport(_ context.Context) (appport.RestoreStatus, error) {
	if err := c.requireManager(); err != nil {
		return appport.RestoreStatus{}, err
	}
	sess := c.m.Sessions()
	if sess == nil {
		return appport.RestoreStatus{}, appport.NewError(appport.CodeUnavailable, "session service unavailable")
	}
	rep, disposals, paused, errKind := sess.LastRestoreState()
	return appport.RestoreStatus{
		Path:              sess.Path(),
		PauseAutoSave:     paused,
		SnapshotErrorKind: errKind,
		DisposalOptions:   disposals,
		Report:            restoreReportToAppPort(rep),
	}, nil
}

func (c *localAppClient) RetryFailedRestore(ctx context.Context) (appport.RestoreStatus, error) {
	if err := c.requireManager(); err != nil {
		return appport.RestoreStatus{}, err
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return appport.RestoreStatus{}, mapControlErr(err)
		}
	}
	sess := c.m.Sessions()
	if sess == nil {
		return appport.RestoreStatus{}, appport.NewError(appport.CodeUnavailable, "session service unavailable")
	}
	resp, err := sess.RetryRestore(ctx)
	if err != nil {
		return appport.RestoreStatus{}, mapControlErr(err)
	}
	return appport.RestoreStatus{
		Path:              resp.Path,
		PauseAutoSave:     resp.PauseAutoSave,
		SnapshotErrorKind: resp.SnapshotErrorKind,
		DisposalOptions:   append([]string(nil), resp.DisposalOptions...),
		Report:            dtoRestoreReportToAppPort(resp.Report),
	}, nil
}

func dtoRestoreReportToAppPort(r *daemon.MuxRestoreReport) *appport.RestoreReport {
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

func (c *localAppClient) DisposeSession(ctx context.Context, action string) (appport.SessionDisposeResult, error) {
	if err := c.requireManager(); err != nil {
		return appport.SessionDisposeResult{}, err
	}
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return appport.SessionDisposeResult{}, mapControlErr(err)
		}
	}
	sess := c.m.Sessions()
	if sess == nil {
		return appport.SessionDisposeResult{}, appport.NewError(appport.CodeUnavailable, "session service unavailable")
	}
	resp, err := sess.DisposeSession(daemon.MuxSessionDisposeRequest{Action: action})
	if err != nil {
		return appport.SessionDisposeResult{}, mapControlErr(err)
	}
	return appport.SessionDisposeResult{
		OK:            resp.OK,
		Action:        resp.Action,
		Path:          resp.Path,
		BackupPath:    resp.BackupPath,
		PauseAutoSave: resp.PauseAutoSave,
		Message:       resp.Message,
	}, nil
}
