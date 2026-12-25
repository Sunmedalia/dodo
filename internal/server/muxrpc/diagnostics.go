package muxrpc

import (
	"context"

	"dodo/internal/appport"
	"dodo/internal/daemon"
)

// DiagnosticsBackend supplies transport-free redacted local diagnostics snapshots.
type DiagnosticsBackend interface {
	DiagnosticsSnapshot(ctx context.Context) appport.DiagnosticsSummary
}

// DiagnosticsHandler translates DiagnosticsBackend snapshots into daemon RPC responses.
type DiagnosticsHandler struct {
	backend DiagnosticsBackend
}

// NewDiagnosticsHandler constructs a daemon wire adapter for diagnostics queries.
func NewDiagnosticsHandler(backend DiagnosticsBackend) *DiagnosticsHandler {
	return &DiagnosticsHandler{backend: backend}
}

// Diagnostics handles `mux.diagnostics`.
func (h *DiagnosticsHandler) Diagnostics(ctx context.Context, _ daemon.MuxDiagnosticsRequest) (daemon.MuxDiagnosticsResponse, error) {
	if h == nil || h.backend == nil {
		return daemon.MuxDiagnosticsResponse{}, InvalidControl("diagnostics service unavailable")
	}
	sum := h.backend.DiagnosticsSnapshot(ctx)
	blocked := make([]daemon.MuxBlockedTaskDiagnostic, 0, len(sum.Orchestration.BlockedTasks))
	for _, b := range sum.Orchestration.BlockedTasks {
		blocked = append(blocked, daemon.MuxBlockedTaskDiagnostic{
			RunID:      b.RunID,
			TaskID:     b.TaskID,
			DispatchID: b.DispatchID,
			WorkerID:   b.WorkerID,
			Agent:      b.Agent,
			Status:     b.Status,
			OpenGateID: b.OpenGateID,
		})
	}
	return daemon.MuxDiagnosticsResponse{
		CapturedAt:  sum.CapturedAt,
		Version:     sum.Version,
		BuildID:     sum.BuildID,
		DaemonID:    sum.DaemonID,
		ProjectName: sum.ProjectName,
		Workspaces:  sum.Workspaces,
		Session: daemon.MuxSessionDiagnostics{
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
		Events: daemon.MuxEventDiagnostics{
			CurrentSeq:        sum.Events.CurrentSeq,
			SeqGapCount:       sum.Events.SeqGapCount,
			DaemonChangeCount: sum.Events.DaemonChangeCount,
		},
		Inbox: daemon.MuxInboxDiagnostics{
			TotalMessages:          sum.Inbox.TotalMessages,
			UnreadCount:            sum.Inbox.UnreadCount,
			PendingScheduleRetries: append([]string(nil), sum.Inbox.PendingScheduleRetries...),
		},
		Orchestration: daemon.MuxOrchestrationDiagnostics{
			ActiveRuns:         sum.Orchestration.ActiveRuns,
			PendingNotices:     sum.Orchestration.PendingNotices,
			PausedIntegrations: append([]string(nil), sum.Orchestration.PausedIntegrations...),
			BlockedTasks:       blocked,
			ReadError:          sum.Orchestration.ReadError,
		},
	}, nil
}

// RegisterDiagnosticsHandlers registers local redacted diagnostics queries on r.
func RegisterDiagnosticsHandlers(r *Router, backend DiagnosticsBackend) {
	h := NewDiagnosticsHandler(backend)
	HandleTyped(r, daemon.ActionMuxDiagnostics, h.Diagnostics)
}
