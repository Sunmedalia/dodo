package daemon

import "time"

const (
	ActionMuxDiagnostics = "mux.diagnostics"
)

type MuxDiagnosticsRequest struct{}

type MuxSessionDiagnostics struct {
	SnapshotPath         string    `json:"snapshotPath,omitempty"`
	LastSaveAt           time.Time `json:"lastSaveAt,omitempty"`
	LastSaveError        string    `json:"lastSaveError,omitempty"`
	LastExitOperation    string    `json:"lastExitOperation,omitempty"`
	LastExitError        string    `json:"lastExitError,omitempty"`
	LastExitHint         string    `json:"lastExitHint,omitempty"`
	PauseAutoSave        bool      `json:"pauseAutoSave,omitempty"`
	DisposalOptionsCount int       `json:"disposalOptionsCount,omitempty"`
	MigratedFrom         int       `json:"migratedFrom,omitempty"`
	RestoreSucceeded     int       `json:"restoreSucceeded,omitempty"`
	RestoreSkipped       int       `json:"restoreSkipped,omitempty"`
	RestoreFailed        int       `json:"restoreFailed,omitempty"`
	NeedsVerifyWorkers   int       `json:"needsVerifyWorkers,omitempty"`
}

type MuxEventDiagnostics struct {
	CurrentSeq        uint64 `json:"currentSeq"`
	SeqGapCount       uint64 `json:"seqGapCount"`
	DaemonChangeCount uint64 `json:"daemonChangeCount"`
}

type MuxInboxDiagnostics struct {
	TotalMessages          int      `json:"totalMessages"`
	UnreadCount            int      `json:"unreadCount"`
	PendingScheduleRetries []string `json:"pendingScheduleRetries,omitempty"`
}

type MuxBlockedTaskDiagnostic struct {
	RunID      string `json:"runId"`
	TaskID     string `json:"taskId"`
	DispatchID string `json:"dispatchId,omitempty"`
	WorkerID   string `json:"workerId,omitempty"`
	Agent      string `json:"agent,omitempty"`
	Status     string `json:"status"`
	OpenGateID string `json:"openGateId,omitempty"`
}

type MuxOrchestrationDiagnostics struct {
	ActiveRuns         int                        `json:"activeRuns"`
	PendingNotices     bool                       `json:"pendingNotices"`
	PausedIntegrations []string                   `json:"pausedIntegrations,omitempty"`
	BlockedTasks       []MuxBlockedTaskDiagnostic `json:"blockedTasks,omitempty"`
	ReadError          string                     `json:"readError,omitempty"`
}

type MuxDiagnosticsResponse struct {
	CapturedAt    time.Time                   `json:"capturedAt"`
	Version       string                      `json:"version,omitempty"`
	BuildID       string                      `json:"buildId,omitempty"`
	DaemonID      string                      `json:"daemonId,omitempty"`
	ProjectName   string                      `json:"projectName,omitempty"`
	Workspaces    int                         `json:"workspaces"`
	Session       MuxSessionDiagnostics       `json:"session"`
	Events        MuxEventDiagnostics         `json:"events"`
	Inbox         MuxInboxDiagnostics         `json:"inbox"`
	Orchestration MuxOrchestrationDiagnostics `json:"orchestration"`
}
