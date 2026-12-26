package client

import (
	"context"
	"encoding/json"
	"errors"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

func (c *RPCClient) Diagnostics(ctx context.Context) (appport.DiagnosticsSummary, error) {
	var raw daemon.MuxDiagnosticsResponse
	if err := c.control(ctx, daemon.ActionMuxDiagnostics, daemon.MuxDiagnosticsRequest{}, &raw); err != nil {
		return appport.DiagnosticsSummary{}, mapRPCErr(err)
	}
	if raw.Orchestration.BlockedTasks == nil {
		raw.Orchestration.BlockedTasks = []appport.BlockedTaskDiagnostic{}
	}
	return raw, nil
}

func (c *RPCClient) RestoreReport(ctx context.Context) (appport.RestoreStatus, error) {
	var raw daemon.MuxRestoreStatusResponse
	if err := c.control(ctx, daemon.ActionMuxRestoreReport, struct{}{}, &raw); err != nil {
		return appport.RestoreStatus{}, mapRPCErr(err)
	}
	return raw, nil
}

func (c *RPCClient) RestoreSession(ctx context.Context) (appport.RestoreStatus, error) {
	var raw daemon.MuxSessionSnapshotResponse
	if err := c.control(ctx, daemon.ActionMuxRestoreSession, daemon.MuxSessionSnapshotRequest{}, &raw); err != nil {
		var ce *daemon.ControlError
		if errors.As(err, &ce) && len(ce.Payload) > 0 {
			var payload daemon.MuxSessionSnapshotResponse
			if json.Unmarshal(ce.Payload, &payload) == nil {
				return sessionRespToRestoreStatus(payload), mapRPCErr(err)
			}
		}
		return appport.RestoreStatus{}, mapRPCErr(err)
	}
	if st, rErr := c.RestoreReport(ctx); rErr == nil {
		return st, nil
	}
	return sessionRespToRestoreStatus(raw), nil
}

func sessionRespToRestoreStatus(r daemon.MuxSessionSnapshotResponse) appport.RestoreStatus {
	var migratedFrom int
	var migrationBackup string
	if r.Report != nil {
		migratedFrom = r.Report.MigratedFrom
		migrationBackup = r.Report.MigrationBackup
	}
	return appport.RestoreStatus{
		Path:              r.Path,
		PauseAutoSave:     r.PauseAutoSave,
		SnapshotErrorKind: r.SnapshotErrorKind,
		DisposalOptions:   append([]string(nil), r.DisposalOptions...),
		MigratedFrom:      migratedFrom,
		MigrationBackup:   migrationBackup,
		Report:            r.Report,
	}
}

func (c *RPCClient) RetryFailedRestore(ctx context.Context) (appport.RestoreStatus, error) {
	var raw daemon.MuxRestoreStatusResponse
	if err := c.control(ctx, daemon.ActionMuxRetryRestore, struct{}{}, &raw); err != nil {
		return appport.RestoreStatus{}, mapRPCErr(err)
	}
	return raw, nil
}

func (c *RPCClient) DisposeSession(ctx context.Context, action string) (appport.SessionDisposeResult, error) {
	var raw daemon.MuxSessionDisposeResponse
	if err := c.control(ctx, daemon.ActionMuxSessionDispose, daemon.MuxSessionDisposeRequest{Action: action}, &raw); err != nil {
		return appport.SessionDisposeResult{}, mapRPCErr(err)
	}
	return raw, nil
}
