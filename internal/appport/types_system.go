package appport

import (
	"context"
	"time"
)

// SessionDiagnostics captures redacted snapshot persistence health.
type SessionDiagnostics struct {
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

// EventDiagnostics reports bus sequence progress and detected resync gaps.
type EventDiagnostics struct {
	CurrentSeq        uint64 `json:"currentSeq"`
	SeqGapCount       uint64 `json:"seqGapCount"`
	DaemonChangeCount uint64 `json:"daemonChangeCount"`
}

// InboxDiagnostics summarizes inbox backlog and pending schedule retries using
// strictly IDs and counts (never message bodies or credentials).
type InboxDiagnostics struct {
	TotalMessages          int      `json:"totalMessages"`
	UnreadCount            int      `json:"unreadCount"`
	PendingScheduleRetries []string `json:"pendingScheduleRetries,omitempty"`
}

// BlockedTaskDiagnostic summarizes one blocked or unknown orchestration task.
type BlockedTaskDiagnostic struct {
	RunID      string `json:"runId"`
	TaskID     string `json:"taskId"`
	DispatchID string `json:"dispatchId,omitempty"`
	WorkerID   string `json:"workerId,omitempty"`
	Agent      string `json:"agent,omitempty"`
	Status     string `json:"status"`
	OpenGateID string `json:"openGateId,omitempty"`
}

// OrchestrationDiagnostics summarizes active runs, notices, and blocked tasks.
type OrchestrationDiagnostics struct {
	ActiveRuns         int                     `json:"activeRuns"`
	PendingNotices     bool                    `json:"pendingNotices"`
	PausedIntegrations []string                `json:"pausedIntegrations,omitempty"`
	BlockedTasks       []BlockedTaskDiagnostic `json:"blockedTasks,omitempty"`
	ReadError          string                  `json:"readError,omitempty"`
}

// DiagnosticsSummary is a safe-by-default redacted local health report.
type DiagnosticsSummary struct {
	CapturedAt    time.Time                `json:"capturedAt"`
	Version       string                   `json:"version,omitempty"`
	BuildID       string                   `json:"buildId,omitempty"`
	DaemonID      string                   `json:"daemonId,omitempty"`
	ProjectName   string                   `json:"projectName,omitempty"`
	Workspaces    int                      `json:"workspaces"`
	Session       SessionDiagnostics       `json:"session"`
	Events        EventDiagnostics         `json:"events"`
	Inbox         InboxDiagnostics         `json:"inbox"`
	Orchestration OrchestrationDiagnostics `json:"orchestration"`
}

// RestoreReportItem classifies one restored, skipped, failed, or verification-
// required element across layout, agent session, PTY, and worker boundaries.
type RestoreReportItem struct {
	Category    string `json:"category"`
	ID          string `json:"id"`
	Label       string `json:"label"`
	Status      string `json:"status"`
	Detail      string `json:"detail,omitempty"`
	Retryable   bool   `json:"retryable,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	PaneID      int    `json:"paneId,omitempty"`
	SessionID   string `json:"sessionId,omitempty"`
	FilePath    string `json:"filePath,omitempty"`
}

// RestoreReport summarizes restoration outcomes and migration metadata.
type RestoreReport struct {
	Items              []RestoreReportItem `json:"items,omitempty"`
	Succeeded          int                 `json:"succeeded"`
	Skipped            int                 `json:"skipped"`
	Failed             int                 `json:"failed"`
	NeedsVerifyWorkers int                 `json:"needsVerifyWorkers"`
	MigratedFrom       int                 `json:"migratedFrom,omitempty"`
	MigrationBackup    string              `json:"migrationBackup,omitempty"`
}

// RestoreStatus describes the latest session snapshot restore report and active
// disposal guidance.
type RestoreStatus struct {
	Path              string         `json:"path,omitempty"`
	PauseAutoSave     bool           `json:"pauseAutoSave,omitempty"`
	SnapshotErrorKind string         `json:"snapshotErrorKind,omitempty"`
	DisposalOptions   []string       `json:"disposalOptions,omitempty"`
	MigratedFrom      int            `json:"migratedFrom,omitempty"`
	MigrationBackup   string         `json:"migrationBackup,omitempty"`
	Report            *RestoreReport `json:"report,omitempty"`
}

// SessionDisposeResult reports the outcome of a user-confirmed snapshot disposal action.
type SessionDisposeResult struct {
	OK            bool   `json:"ok"`
	Action        string `json:"action"`
	Path          string `json:"path,omitempty"`
	BackupPath    string `json:"backupPath,omitempty"`
	PauseAutoSave bool   `json:"pauseAutoSave"`
	Message       string `json:"message,omitempty"`
}

// DiagnosticsPort queries redacted local workbench & daemon health summaries.
type DiagnosticsPort interface {
	Diagnostics(ctx context.Context) (DiagnosticsSummary, error)
}

// SessionRestorePort inspects session restore reports, executes snapshot
// restore, retries failed items, and executes snapshot disposal decisions.
type SessionRestorePort interface {
	RestoreReport(ctx context.Context) (RestoreStatus, error)
	RestoreSession(ctx context.Context) (RestoreStatus, error)
	RetryFailedRestore(ctx context.Context) (RestoreStatus, error)
	DisposeSession(ctx context.Context, action string) (SessionDisposeResult, error)
}
