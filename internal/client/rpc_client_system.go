package client

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

func muxRestoreReportToAppPort(r *daemon.MuxRestoreReport) *appport.RestoreReport {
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

func (c *RPCClient) Diagnostics(ctx context.Context) (appport.DiagnosticsSummary, error) {
	var raw daemon.MuxDiagnosticsResponse
	if err := c.control(ctx, daemon.ActionMuxDiagnostics, daemon.MuxDiagnosticsRequest{}, &raw); err != nil {
		return appport.DiagnosticsSummary{}, mapRPCErr(err)
	}
	blocked := make([]appport.BlockedTaskDiagnostic, 0, len(raw.Orchestration.BlockedTasks))
	for _, b := range raw.Orchestration.BlockedTasks {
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
		CapturedAt:  raw.CapturedAt,
		Version:     raw.Version,
		BuildID:     raw.BuildID,
		DaemonID:    raw.DaemonID,
		ProjectName: raw.ProjectName,
		Workspaces:  raw.Workspaces,
		Session: appport.SessionDiagnostics{
			SnapshotPath:         raw.Session.SnapshotPath,
			LastSaveAt:           raw.Session.LastSaveAt,
			LastSaveError:        raw.Session.LastSaveError,
			LastExitOperation:    raw.Session.LastExitOperation,
			LastExitError:        raw.Session.LastExitError,
			LastExitHint:         raw.Session.LastExitHint,
			PauseAutoSave:        raw.Session.PauseAutoSave,
			DisposalOptionsCount: raw.Session.DisposalOptionsCount,
			MigratedFrom:         raw.Session.MigratedFrom,
			RestoreSucceeded:     raw.Session.RestoreSucceeded,
			RestoreSkipped:       raw.Session.RestoreSkipped,
			RestoreFailed:        raw.Session.RestoreFailed,
			NeedsVerifyWorkers:   raw.Session.NeedsVerifyWorkers,
		},
		Events: appport.EventDiagnostics{
			CurrentSeq:        raw.Events.CurrentSeq,
			SeqGapCount:       raw.Events.SeqGapCount,
			DaemonChangeCount: raw.Events.DaemonChangeCount,
		},
		Inbox: appport.InboxDiagnostics{
			TotalMessages:          raw.Inbox.TotalMessages,
			UnreadCount:            raw.Inbox.UnreadCount,
			PendingScheduleRetries: append([]string(nil), raw.Inbox.PendingScheduleRetries...),
		},
		Orchestration: appport.OrchestrationDiagnostics{
			ActiveRuns:         raw.Orchestration.ActiveRuns,
			PendingNotices:     raw.Orchestration.PendingNotices,
			PausedIntegrations: append([]string(nil), raw.Orchestration.PausedIntegrations...),
			BlockedTasks:       blocked,
			ReadError:          raw.Orchestration.ReadError,
		},
	}, nil
}

func (c *RPCClient) RestoreReport(ctx context.Context) (appport.RestoreStatus, error) {
	var raw daemon.MuxRestoreStatusResponse
	if err := c.control(ctx, daemon.ActionMuxRestoreReport, struct{}{}, &raw); err != nil {
		return appport.RestoreStatus{}, mapRPCErr(err)
	}
	return appport.RestoreStatus{
		Path:              raw.Path,
		PauseAutoSave:     raw.PauseAutoSave,
		SnapshotErrorKind: raw.SnapshotErrorKind,
		DisposalOptions:   append([]string(nil), raw.DisposalOptions...),
		Report:            muxRestoreReportToAppPort(raw.Report),
	}, nil
}

func (c *RPCClient) RetryFailedRestore(ctx context.Context) (appport.RestoreStatus, error) {
	var raw daemon.MuxRestoreStatusResponse
	if err := c.control(ctx, daemon.ActionMuxRetryRestore, struct{}{}, &raw); err != nil {
		return appport.RestoreStatus{}, mapRPCErr(err)
	}
	return appport.RestoreStatus{
		Path:              raw.Path,
		PauseAutoSave:     raw.PauseAutoSave,
		SnapshotErrorKind: raw.SnapshotErrorKind,
		DisposalOptions:   append([]string(nil), raw.DisposalOptions...),
		Report:            muxRestoreReportToAppPort(raw.Report),
	}, nil
}

func (c *RPCClient) DisposeSession(ctx context.Context, action string) (appport.SessionDisposeResult, error) {
	var raw daemon.MuxSessionDisposeResponse
	if err := c.control(ctx, daemon.ActionMuxSessionDispose, daemon.MuxSessionDisposeRequest{Action: action}, &raw); err != nil {
		return appport.SessionDisposeResult{}, mapRPCErr(err)
	}
	return appport.SessionDisposeResult{
		OK:            raw.OK,
		Action:        raw.Action,
		Path:          raw.Path,
		BackupPath:    raw.BackupPath,
		PauseAutoSave: raw.PauseAutoSave,
		Message:       raw.Message,
	}, nil
}
