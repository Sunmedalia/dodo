package appport

import "time"

// ReviewDiffLine is one line within a structured review diff hunk or expanded context block.
type ReviewDiffLine struct {
	Kind    string `json:"kind"` // "context" | "add" | "del"
	OldLine int    `json:"oldLine,omitempty"`
	NewLine int    `json:"newLine,omitempty"`
	Text    string `json:"text"`
}

// ReviewHunk describes one independently reviewable hunk inside a ReviewFileSummary.
type ReviewHunk struct {
	Index        int              `json:"index"`
	ID           string           `json:"id,omitempty"`
	Status       string           `json:"status"` // "pending" | "accepted"
	OldStart     int              `json:"oldStart"`
	OldCount     int              `json:"oldCount"`
	NewStart     int              `json:"newStart"`
	NewCount     int              `json:"newCount"`
	Added        int              `json:"added"`
	Removed      int              `json:"removed"`
	Header       string           `json:"header"`
	Lines        []ReviewDiffLine `json:"lines,omitempty"`
	ContextAbove int              `json:"contextAbove,omitempty"`
	ContextBelow int              `json:"contextBelow,omitempty"`
}

// ReviewContextRequest asks for additional unchanged context lines around a hunk.
type ReviewContextRequest struct {
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Path        string `json:"path"`
	HunkIndex   int    `json:"hunkIndex"`
	Direction   string `json:"direction"` // "up" | "down" | "both"
	Lines       int    `json:"lines,omitempty"`
	Offset      int    `json:"offset,omitempty"` // lines already expanded on that side
}

// ReviewHunkContext returns expanded unchanged context lines adjacent to a hunk.
type ReviewHunkContext struct {
	WorkspaceID    int              `json:"workspaceId"`
	Path           string           `json:"path"`
	HunkIndex      int              `json:"hunkIndex"`
	Direction      string           `json:"direction"`
	Above          []ReviewDiffLine `json:"above,omitempty"`
	Below          []ReviewDiffLine `json:"below,omitempty"`
	RemainingAbove int              `json:"remainingAbove"`
	RemainingBelow int              `json:"remainingBelow"`
}

// ReviewHunkDecision applies a hunk-level or file-level review decision with
// stale-revision and content-hash precondition checks.
type ReviewHunkDecision struct {
	WorkspaceID      int    `json:"workspaceId,omitempty"`
	Path             string `json:"path"`
	HunkIndex        int    `json:"hunkIndex,omitempty"`
	Action           string `json:"action"` // "accept_hunk" | "reject_hunk" | "undo_accept" | "accept_file" | "reject_file"
	ExpectedRevision uint64 `json:"expectedRevision,omitempty"`
	ExpectedHash     string `json:"expectedHash,omitempty"`
}

// VerificationSummary describes system-executed verification evidence on a run or worker result.
type VerificationSummary struct {
	Command          string    `json:"command,omitempty"`
	ExitCode         int       `json:"exitCode"`
	Passed           bool      `json:"passed"`
	WhitespaceOK     bool      `json:"whitespaceOk,omitempty"`
	Output           string    `json:"output,omitempty"`
	VerifiedTreeHash string    `json:"verifiedTreeHash,omitempty"`
	VerifiedAt       time.Time `json:"verifiedAt,omitempty"`
	Stale            bool      `json:"stale,omitempty"`
	StaleReason      string    `json:"staleReason,omitempty"`
}

// TaskResultSummary describes a worker's structured completion report.
type TaskResultSummary struct {
	Status         string               `json:"status"`
	Summary        string               `json:"summary"`
	BaseCommit     string               `json:"baseCommit,omitempty"`
	ChangedPaths   []string             `json:"changedPaths,omitempty"`
	TestCommand    string               `json:"testCommand,omitempty"`
	ExitCode       *int                 `json:"exitCode,omitempty"`
	Evidence       []string             `json:"evidence,omitempty"`
	Artifacts      []string             `json:"artifacts,omitempty"`
	Unresolved     []string             `json:"unresolved,omitempty"`
	SelfReported   bool                 `json:"selfReported,omitempty"`
	SystemVerified *VerificationSummary `json:"systemVerified,omitempty"`
}

// TaskEventSummary represents one immutable orchestration audit event.
type TaskEventSummary struct {
	Seq    int64     `json:"seq"`
	RunID  string    `json:"runId"`
	Type   string    `json:"type"`
	Detail string    `json:"detail"`
	Time   time.Time `json:"time"`
}

// CreateTaskRequest creates a new task inside an existing orchestration run.
type CreateTaskRequest struct {
	RunID    string   `json:"runId"`
	Title    string   `json:"title"`
	Spec     string   `json:"spec,omitempty"`
	Agent    string   `json:"agent,omitempty"`
	Worktree string   `json:"worktree,omitempty"`
	Depends  []string `json:"depends,omitempty"`
}

// StartWorkerRequest starts a worker for an existing task (when TaskID is set
// and Spec is empty) or creates and starts a new task (when Spec is provided).
type StartWorkerRequest struct {
	RunID    string `json:"runId"`
	TaskID   string `json:"taskId"`
	Title    string `json:"title,omitempty"`
	Spec     string `json:"spec,omitempty"`
	Agent    string `json:"agent,omitempty"`
	Worktree string `json:"worktree,omitempty"`
}

// VerifyRunRequest executes safe checks or confirmed project tests on an integrated run.
type VerifyRunRequest struct {
	RunID             string `json:"runId"`
	TestCommand       string `json:"testCommand,omitempty"`
	Confirmed         bool   `json:"confirmed,omitempty"`
	ConfirmedTreeHash string `json:"confirmedTreeHash,omitempty"`
}

// RunActionResult summarizes the result of creating a task, starting a worker,
// integrating a run, or verifying a run.
type RunActionResult struct {
	TreeHash     string               `json:"treeHash,omitempty"` // Fingerprint of the exact worker patches returned by run.diff.
	RunID        string               `json:"runId,omitempty"`
	TaskID       string               `json:"taskId,omitempty"`
	DispatchID   string               `json:"dispatchId,omitempty"`
	WorkerID     string               `json:"workerId,omitempty"`
	Output       string               `json:"output,omitempty"`
	Verification *VerificationSummary `json:"verification,omitempty"`
}
