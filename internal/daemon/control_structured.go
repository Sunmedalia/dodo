package daemon

import "time"

const (
	ActionMuxAgentSnapshot = "mux.agent.snapshot"
	ActionMuxReviewList    = "mux.review.list"
	ActionMuxReviewDecide  = "mux.review.decide"
	ActionMuxReviewContext = "mux.review.context"
	ActionOrchestrate      = "mux.orchestration"
)

// Pure-stdlib wire DTOs matching internal/orchestration JSON contracts so
// independent clients (internal/client, cmd/dodo-tui) never transitively link
// server-side SQLite or internal/orchestration implementations.
type MuxOrchestrationRequest struct {
	Op                string   `json:"Op"`
	Run               string   `json:"Run,omitempty"`
	ID                string   `json:"ID,omitempty"`
	Title             string   `json:"Title,omitempty"`
	Spec              string   `json:"Spec,omitempty"`
	Agent             string   `json:"Agent,omitempty"`
	Worktree          string   `json:"Worktree,omitempty"`
	Choice            string   `json:"Choice,omitempty"`
	Status            string   `json:"Status,omitempty"`
	Summary           string   `json:"Summary,omitempty"`
	Depends           []string `json:"Depends,omitempty"`
	TestCommand       string   `json:"testCommand,omitempty"`
	Confirmed         bool     `json:"confirmed,omitempty"`
	ConfirmedTreeHash string   `json:"confirmedTreeHash,omitempty"`
	Since             int64    `json:"Since,omitempty"`
}

type MuxOrchestrationVerification struct {
	Command          string    `json:"command,omitempty"`
	ExitCode         int       `json:"exitCode"`
	Passed           bool      `json:"passed"`
	WhitespaceOK     bool      `json:"whitespaceOk,omitempty"`
	Output           string    `json:"output,omitempty"`
	VerifiedTreeHash string    `json:"verifiedTreeHash,omitempty"`
	VerifiedAt       time.Time `json:"verifiedAt"`
	Stale            bool      `json:"stale,omitempty"`
	StaleReason      string    `json:"staleReason,omitempty"`
}

type MuxOrchestrationResult struct {
	Status         string                        `json:"status"`
	Summary        string                        `json:"summary"`
	BaseCommit     string                        `json:"baseCommit,omitempty"`
	ChangedPaths   []string                      `json:"changedPaths,omitempty"`
	TestCommand    string                        `json:"testCommand,omitempty"`
	ExitCode       *int                          `json:"exitCode,omitempty"`
	Evidence       []string                      `json:"evidence,omitempty"`
	Artifacts      []string                      `json:"artifacts,omitempty"`
	Unresolved     []string                      `json:"unresolved,omitempty"`
	SelfReported   bool                          `json:"selfReported,omitempty"`
	SystemVerified *MuxOrchestrationVerification `json:"systemVerified,omitempty"`
}

type MuxOrchestrationGate struct {
	ID         string   `json:"gateId"`
	Question   string   `json:"question"`
	Options    []string `json:"options,omitempty"`
	Resolution string   `json:"resolution,omitempty"`
}

type MuxOrchestrationDispatch struct {
	ID       string                  `json:"dispatchId"`
	Worker   string                  `json:"workerId"`
	Agent    string                  `json:"agent,omitempty"`
	Pane     string                  `json:"paneUid,omitempty"`
	Root     string                  `json:"root,omitempty"`
	Base     string                  `json:"base,omitempty"`
	Status   string                  `json:"status,omitempty"`
	Started  time.Time               `json:"started,omitempty"`
	Finished *time.Time              `json:"finished,omitempty"`
	Result   *MuxOrchestrationResult `json:"result,omitempty"`
}

type MuxOrchestrationTask struct {
	ID       string                     `json:"taskId"`
	Title    string                     `json:"title"`
	Spec     string                     `json:"spec,omitempty"`
	Status   string                     `json:"status"`
	Agent    string                     `json:"agent"`
	Worktree string                     `json:"worktree,omitempty"`
	Reason   string                     `json:"reason,omitempty"`
	Attempts []MuxOrchestrationDispatch `json:"attempts,omitempty"`
	Gates    []MuxOrchestrationGate     `json:"gates,omitempty"`
}

type MuxOrchestrationRun struct {
	ID           string                        `json:"runId"`
	Title        string                        `json:"title"`
	Status       string                        `json:"status"`
	Integration  string                        `json:"integration,omitempty"`
	Conflict     string                        `json:"integrationBlocked,omitempty"`
	Verification *MuxOrchestrationVerification `json:"verification,omitempty"`
	Tasks        []MuxOrchestrationTask        `json:"tasks,omitempty"`
}

type MuxOrchestrationEvent struct {
	Seq    int64     `json:"seq"`
	Run    string    `json:"runId"`
	Type   string    `json:"type"`
	Detail string    `json:"detail"`
	Time   time.Time `json:"time"`
}

type MuxOrchestrationResponse struct {
	TreeHash     string                        `json:"treeHash,omitempty"` // Fingerprint of the exact worker patches returned by run.diff.
	RunID        string                        `json:"runId,omitempty"`
	TaskID       string                        `json:"taskId,omitempty"`
	DispatchID   string                        `json:"dispatchId,omitempty"`
	WorkerID     string                        `json:"workerId,omitempty"`
	Runs         []MuxOrchestrationRun         `json:"runs,omitempty"`
	Events       []MuxOrchestrationEvent       `json:"events,omitempty"`
	Output       string                        `json:"output,omitempty"`
	Verification *MuxOrchestrationVerification `json:"verification,omitempty"`
}

type MuxAgentSnapshotRequest struct {
	Target string `json:"target,omitempty"`
}

type MuxTranscriptItem struct {
	ID         string    `json:"id,omitempty"`
	Kind       string    `json:"kind"`
	Text       string    `json:"text,omitempty"`
	Title      string    `json:"title,omitempty"`
	ToolName   string    `json:"toolName,omitempty"`
	ToolStatus string    `json:"toolStatus,omitempty"`
	Summary    string    `json:"summary,omitempty"`
	Detail     string    `json:"detail,omitempty"`
	Finished   bool      `json:"finished,omitempty"`
	CreatedAt  time.Time `json:"createdAt,omitempty"`
}

type MuxAgentSnapshotResponse struct {
	DaemonID     string              `json:"daemonId,omitempty"`
	WorkspaceID  int                 `json:"workspaceId"`
	PaneID       int                 `json:"paneId"`
	PaneUID      string              `json:"paneUid,omitempty"`
	SessionID    string              `json:"sessionId,omitempty"`
	InstanceID   string              `json:"instanceId,omitempty"`
	AgentID      string              `json:"agentId,omitempty"`
	ProviderID   string              `json:"providerId,omitempty"`
	Model        string              `json:"model,omitempty"`
	Mode         string              `json:"mode,omitempty"`
	State        string              `json:"state,omitempty"`
	TurnActive   bool                `json:"turnActive,omitempty"`
	LastError    string              `json:"lastError,omitempty"`
	InputTokens  int                 `json:"inputTokens,omitempty"`
	OutputTokens int                 `json:"outputTokens,omitempty"`
	CostUSD      float64             `json:"costUsd,omitempty"`
	Revision     uint64              `json:"revision"`
	Items        []MuxTranscriptItem `json:"items,omitempty"`
	Permissions  []MuxPermissionInfo `json:"permissions,omitempty"`
}

type MuxReviewListRequest struct {
	FileOffset       int    `json:"fileOffset,omitempty"`
	ByteOffset       int    `json:"byteOffset,omitempty"`
	ExpectedStateGen uint64 `json:"expectedStateGen,omitempty"`
	WorkspaceID      int    `json:"workspaceId,omitempty"`
}

type MuxReviewDiffLine struct {
	Kind    string `json:"kind"` // "context" | "add" | "del"
	OldLine int    `json:"oldLine,omitempty"`
	NewLine int    `json:"newLine,omitempty"`
	Text    string `json:"text"`
}

type MuxReviewHunk struct {
	Index        int                 `json:"index"`
	ID           string              `json:"id,omitempty"`
	Status       string              `json:"status"` // "pending" | "accepted"
	OldStart     int                 `json:"oldStart"`
	OldCount     int                 `json:"oldCount"`
	NewStart     int                 `json:"newStart"`
	NewCount     int                 `json:"newCount"`
	Added        int                 `json:"added"`
	Removed      int                 `json:"removed"`
	Header       string              `json:"header"`
	Lines        []MuxReviewDiffLine `json:"lines,omitempty"`
	ContextAbove int                 `json:"contextAbove,omitempty"`
	ContextBelow int                 `json:"contextBelow,omitempty"`
}

type MuxReviewFile struct {
	Path          string          `json:"path"`
	RelPath       string          `json:"relPath"`
	Status        string          `json:"status"`
	Added         int             `json:"added"`
	Removed       int             `json:"removed"`
	Revision      uint64          `json:"revision"`
	ContentHash   string          `json:"contentHash,omitempty"`
	Diff          string          `json:"diff,omitempty"`
	Hunks         []MuxReviewHunk `json:"hunks,omitempty"`
	TotalOldLines int             `json:"totalOldLines,omitempty"`
	TotalNewLines int             `json:"totalNewLines,omitempty"`
	CanUndo       bool            `json:"canUndo,omitempty"`
}

type MuxReviewListResponse struct {
	NextFile int `json:"nextFile,omitempty"`
	NextByte int `json:"nextByte,omitempty"`
	// FileChunk is a fragment of a single oversized MuxReviewFile JSON value.
	FileChunk   []byte          `json:"fileChunk,omitempty"`
	WorkspaceID int             `json:"workspaceId"`
	StateGen    uint64          `json:"stateGen"`
	Files       []MuxReviewFile `json:"files,omitempty"`
}

type MuxReviewContextRequest struct {
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Path        string `json:"path"`
	HunkIndex   int    `json:"hunkIndex"`
	Direction   string `json:"direction"` // "up" | "down" | "both"
	Lines       int    `json:"lines,omitempty"`
	Offset      int    `json:"offset,omitempty"`
}

type MuxReviewContextResponse struct {
	WorkspaceID    int                 `json:"workspaceId"`
	Path           string              `json:"path"`
	HunkIndex      int                 `json:"hunkIndex"`
	Direction      string              `json:"direction"`
	Above          []MuxReviewDiffLine `json:"above,omitempty"`
	Below          []MuxReviewDiffLine `json:"below,omitempty"`
	RemainingAbove int                 `json:"remainingAbove"`
	RemainingBelow int                 `json:"remainingBelow"`
}

type MuxReviewDecideRequest struct {
	WorkspaceID      int    `json:"workspaceId,omitempty"`
	Path             string `json:"path"`
	HunkIndex        int    `json:"hunkIndex,omitempty"`
	Action           string `json:"action"` // "accept" | "reject" | "accept_file" | "reject_file" | "accept_hunk" | "reject_hunk" | "undo_accept"
	ExpectedRevision uint64 `json:"expectedRevision,omitempty"`
	ExpectedHash     string `json:"expectedHash,omitempty"`
}

type MuxReviewDecideResponse struct {
	OK      bool   `json:"ok"`
	Path    string `json:"path"`
	Action  string `json:"action"`
	Stale   bool   `json:"stale,omitempty"`
	Message string `json:"message,omitempty"`
}
