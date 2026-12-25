package daemon

import "dodo/internal/appport"

const (
	ActionMuxDiagnostics = "mux.diagnostics"
)

type MuxDiagnosticsRequest struct{}

// Diagnostics wire DTO aliases keep daemon callers source-compatible while
// canonical pure-stdlib definitions live in dodo/internal/appport.
type (
	MuxSessionDiagnostics       = appport.SessionDiagnostics
	MuxEventDiagnostics         = appport.EventDiagnostics
	MuxInboxDiagnostics         = appport.InboxDiagnostics
	MuxBlockedTaskDiagnostic    = appport.BlockedTaskDiagnostic
	MuxOrchestrationDiagnostics = appport.OrchestrationDiagnostics
	MuxDiagnosticsResponse      = appport.DiagnosticsSummary
)
