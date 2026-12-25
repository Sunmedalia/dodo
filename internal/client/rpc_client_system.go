package client

import (
	"context"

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
