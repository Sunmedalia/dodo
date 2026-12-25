package muxrpc

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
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

// SessionBackend exposes transport-free session persistence and recovery operations.
type SessionBackend interface {
	SaveSnapshot(path string) (SessionSaveResult, error)
	RestoreSnapshot(ctx context.Context, path string, force bool) (SessionRestoreResult, error)
	RestoreStatus() appport.RestoreStatus
	RetryRestoreStatus(ctx context.Context) (appport.RestoreStatus, error)
	DisposeSnapshot(action string) (appport.SessionDisposeResult, error)
}

// SessionHandler translates SessionBackend domain results into daemon session RPC DTOs.
type SessionHandler struct {
	backend SessionBackend
}

// NewSessionHandler constructs a daemon wire adapter for session snapshot actions.
func NewSessionHandler(backend SessionBackend) *SessionHandler {
	return &SessionHandler{backend: backend}
}

func restoreReportToDTO(r *appport.RestoreReport) *daemon.MuxRestoreReport {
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

// SaveSession handles `mux.save_session`.
func (h *SessionHandler) SaveSession(req daemon.MuxSessionSnapshotRequest) (daemon.MuxSessionSnapshotResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxSessionSnapshotResponse{}, InvalidControl("session service unavailable")
	}
	res, err := h.backend.SaveSnapshot(req.Path)
	if err != nil {
		return daemon.MuxSessionSnapshotResponse{}, MapDomainError(err)
	}
	return daemon.MuxSessionSnapshotResponse{
		OK:          true,
		Path:        res.Path,
		Workspaces:  res.Workspaces,
		Tabs:        res.Tabs,
		Panes:       res.Panes,
		HiddenPanes: res.HiddenPanes,
	}, nil
}

// RestoreSession handles `mux.restore_session`, attaching structured recovery
// payloads onto ControlError when loading or restoring fails.
func (h *SessionHandler) RestoreSession(ctx context.Context, req daemon.MuxSessionSnapshotRequest) (daemon.MuxSessionSnapshotResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxSessionSnapshotResponse{}, InvalidControl("session service unavailable")
	}
	res, err := h.backend.RestoreSnapshot(ctx, req.Path, req.Force)
	if err != nil {
		mapped := MapDomainError(err)
		if res.SnapshotErrorKind != "" || len(res.DisposalOptions) > 0 || res.PauseAutoSave {
			payload := daemon.MuxSessionSnapshotResponse{
				OK:                false,
				Path:              res.Path,
				PauseAutoSave:     res.PauseAutoSave,
				DisposalOptions:   append([]string(nil), res.DisposalOptions...),
				SnapshotErrorKind: res.SnapshotErrorKind,
			}
			code := daemon.CodeControlInvalid
			if ce, ok := mapped.(*daemon.ControlError); ok && ce != nil && ce.Code != "" {
				code = ce.Code
			}
			return daemon.MuxSessionSnapshotResponse{}, ControlErrorWithPayload(code, ErrorMessage(mapped), payload)
		}
		return daemon.MuxSessionSnapshotResponse{}, mapped
	}
	return daemon.MuxSessionSnapshotResponse{
		OK:          true,
		Path:        res.Path,
		Workspaces:  res.Workspaces,
		Tabs:        res.Tabs,
		Panes:       res.Panes,
		HiddenPanes: res.HiddenPanes,
		Resumed:     res.Resumed,
		Warnings:    append([]string(nil), res.Warnings...),
		Report:      restoreReportToDTO(res.Report),
	}, nil
}

// RestoreReport handles `mux.restore_report`.
func (h *SessionHandler) RestoreReport() (daemon.MuxRestoreStatusResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxRestoreStatusResponse{}, InvalidControl("session service unavailable")
	}
	st := h.backend.RestoreStatus()
	return daemon.MuxRestoreStatusResponse{
		Path:              st.Path,
		PauseAutoSave:     st.PauseAutoSave,
		SnapshotErrorKind: st.SnapshotErrorKind,
		DisposalOptions:   append([]string(nil), st.DisposalOptions...),
		Report:            restoreReportToDTO(st.Report),
	}, nil
}

// RetryRestore handles `mux.retry_restore`.
func (h *SessionHandler) RetryRestore(ctx context.Context) (daemon.MuxRestoreStatusResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxRestoreStatusResponse{}, InvalidControl("session service unavailable")
	}
	st, err := h.backend.RetryRestoreStatus(ctx)
	if err != nil {
		return daemon.MuxRestoreStatusResponse{}, MapDomainError(err)
	}
	return daemon.MuxRestoreStatusResponse{
		Path:              st.Path,
		PauseAutoSave:     st.PauseAutoSave,
		SnapshotErrorKind: st.SnapshotErrorKind,
		DisposalOptions:   append([]string(nil), st.DisposalOptions...),
		Report:            restoreReportToDTO(st.Report),
	}, nil
}

// DisposeSession handles `mux.session_dispose`.
func (h *SessionHandler) DisposeSession(req daemon.MuxSessionDisposeRequest) (daemon.MuxSessionDisposeResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxSessionDisposeResponse{}, InvalidControl("session service unavailable")
	}
	res, err := h.backend.DisposeSnapshot(req.Action)
	if err != nil {
		return daemon.MuxSessionDisposeResponse{}, MapDomainError(err)
	}
	return daemon.MuxSessionDisposeResponse{
		OK:            res.OK,
		Action:        res.Action,
		Path:          res.Path,
		BackupPath:    res.BackupPath,
		PauseAutoSave: res.PauseAutoSave,
		Message:       res.Message,
	}, nil
}

// RegisterSessionHandlers registers session snapshot actions on r.
func RegisterSessionHandlers(r *Router, backend SessionBackend) {
	h := NewSessionHandler(backend)
	HandleTyped(r, daemon.ActionMuxSaveSession, func(_ context.Context, req daemon.MuxSessionSnapshotRequest) (daemon.MuxSessionSnapshotResponse, error) {
		return h.SaveSession(req)
	})
	HandleTyped(r, daemon.ActionMuxRestoreSession, h.RestoreSession)
	HandleTyped(r, daemon.ActionMuxRestoreReport, func(_ context.Context, _ struct{}) (daemon.MuxRestoreStatusResponse, error) {
		return h.RestoreReport()
	})
	HandleTyped(r, daemon.ActionMuxRetryRestore, func(ctx context.Context, _ struct{}) (daemon.MuxRestoreStatusResponse, error) {
		return h.RetryRestore(ctx)
	})
	HandleTyped(r, daemon.ActionMuxSessionDispose, func(_ context.Context, req daemon.MuxSessionDisposeRequest) (daemon.MuxSessionDisposeResponse, error) {
		return h.DisposeSession(req)
	})
}
