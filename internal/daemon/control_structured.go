package daemon

import (
	"time"

	"dodo/internal/appport"
)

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

// Orchestration verification & result aliases match appport & orchestration JSON contracts.
type (
	MuxOrchestrationVerification = appport.VerificationSummary
	MuxOrchestrationResult       = appport.TaskResultSummary
)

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
	ID                  string                     `json:"taskId"`
	Title               string                     `json:"title"`
	Spec                string                     `json:"spec,omitempty"`
	Status              string                     `json:"status"`
	Agent               string                     `json:"agent"`
	Worktree            string                     `json:"worktree,omitempty"`
	Reason              string                     `json:"reason,omitempty"`
	SourceGroupID       string                     `json:"sourceGroupId,omitempty"`
	SourceGroupRootCode string                     `json:"sourceGroupRootCode,omitempty"`
	Attempts            []MuxOrchestrationDispatch `json:"attempts,omitempty"`
	Gates               []MuxOrchestrationGate     `json:"gates,omitempty"`
}

type MuxOrchestrationRun struct {
	ID           string                        `json:"runId"`
	Title        string                        `json:"title"`
	Coordinator  string                        `json:"coordinator,omitempty"`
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

// Structured transcript and review wire DTO aliases keep daemon callers
// source-compatible while canonical pure-stdlib definitions live in dodo/internal/appport.
type (
	MuxTranscriptItem        = appport.TranscriptItem
	MuxAgentSnapshotResponse = appport.AgentTranscriptSnapshot
)

type MuxReviewListRequest struct {
	FileOffset       int    `json:"fileOffset,omitempty"`
	ByteOffset       int    `json:"byteOffset,omitempty"`
	ExpectedStateGen uint64 `json:"expectedStateGen,omitempty"`
	WorkspaceID      int    `json:"workspaceId,omitempty"`
}

type (
	MuxReviewDiffLine = appport.ReviewDiffLine
	MuxReviewHunk     = appport.ReviewHunk
	MuxReviewFile     = appport.ReviewFileSummary
	MuxReviewIssue    = appport.ReviewIssue
)

type MuxReviewListResponse struct {
	NextFile int `json:"nextFile,omitempty"`
	NextByte int `json:"nextByte,omitempty"`
	// FileChunk is a fragment of a single oversized MuxReviewFile JSON value.
	FileChunk   []byte           `json:"fileChunk,omitempty"`
	WorkspaceID int              `json:"workspaceId"`
	StateGen    uint64           `json:"stateGen"`
	Reloading   bool             `json:"reloading,omitempty"`
	Issues      []MuxReviewIssue `json:"issues,omitempty"`
	Files       []MuxReviewFile  `json:"files,omitempty"`
}

type (
	MuxReviewContextRequest  = appport.ReviewContextRequest
	MuxReviewContextResponse = appport.ReviewHunkContext
	MuxReviewDecideRequest   = appport.ReviewHunkDecision
)

type MuxReviewDecideResponse struct {
	OK      bool   `json:"ok"`
	Path    string `json:"path"`
	Action  string `json:"action"`
	Stale   bool   `json:"stale,omitempty"`
	Message string `json:"message,omitempty"`
}
