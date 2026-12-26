package server

import (
	"context"

	"dodo/internal/appport"
)

func (c *localAppClient) Diagnostics(ctx context.Context) (appport.DiagnosticsSummary, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.DiagnosticsSummary{}, err
	}
	return c.disp.diag.DiagnosticsSnapshot(ctx), nil
}

func (c *localAppClient) RestoreReport(ctx context.Context) (appport.RestoreStatus, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.RestoreStatus{}, err
	}
	sess := c.m.Sessions()
	if sess == nil {
		return appport.RestoreStatus{}, appport.NewError(appport.CodeUnavailable, "session service unavailable")
	}
	return sess.RestoreStatus(), nil
}

func (c *localAppClient) RestoreSession(ctx context.Context) (appport.RestoreStatus, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.RestoreStatus{}, err
	}
	sess := c.m.Sessions()
	if sess == nil {
		return appport.RestoreStatus{}, appport.NewError(appport.CodeUnavailable, "session service unavailable")
	}
	st, err := sess.RestoreNowStatus(ctx)
	if err != nil {
		return st, mapControlErr(err)
	}
	return st, nil
}

func (c *localAppClient) RetryFailedRestore(ctx context.Context) (appport.RestoreStatus, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.RestoreStatus{}, err
	}
	sess := c.m.Sessions()
	if sess == nil {
		return appport.RestoreStatus{}, appport.NewError(appport.CodeUnavailable, "session service unavailable")
	}
	st, err := sess.RetryRestoreStatus(ctx)
	if err != nil {
		return appport.RestoreStatus{}, mapControlErr(err)
	}
	return st, nil
}

func (c *localAppClient) DisposeSession(ctx context.Context, action string) (appport.SessionDisposeResult, error) {
	if err := c.requireReady(ctx); err != nil {
		return appport.SessionDisposeResult{}, err
	}
	sess := c.m.Sessions()
	if sess == nil {
		return appport.SessionDisposeResult{}, appport.NewError(appport.CodeUnavailable, "session service unavailable")
	}
	res, err := sess.DisposeSnapshot(action)
	if err != nil {
		return appport.SessionDisposeResult{}, mapControlErr(err)
	}
	return res, nil
}
