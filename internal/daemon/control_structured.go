package daemon

import "time"

const (
	ActionMuxAgentSnapshot = "mux.agent.snapshot"
	ActionMuxReviewList    = "mux.review.list"
	ActionMuxReviewDecide  = "mux.review.decide"
	ActionOrchestrate      = "orchestrate"
)

// Pure-stdlib wire DTOs matching internal/orchestration JSON contracts so
// independent clients (internal/client, cmd/dodo-tui) never transitively link
// server-side SQLite or internal/orchestration implementations.
type MuxOrchestrationRequest struct {
	Op     string `json:"op"`
	Run    string `json:"run,omitempty"`
	ID     string `json:"id,omitempty"`
	Title  string `json:"title,omitempty"`
	Agent  string `json:"agent,omitempty"`
	Choice string `json:"choice,omitempty"`
}

type MuxOrchestrationGate struct {
	ID         string   `json:"id"`
	Question   string   `json:"question"`
	Options    []string `json:"options,omitempty"`
	Resolution string   `json:"resolution,omitempty"`
}

type MuxOrchestrationDispatch struct {
	ID     string `json:"id"`
	Worker string `json:"worker"`
	Pane   string `json:"pane,omitempty"`
}

type MuxOrchestrationTask struct {
	ID       string                     `json:"id"`
	Title    string                     `json:"title"`
	Status   string                     `json:"status"`
	Agent    string                     `json:"agent"`
	Reason   string                     `json:"reason,omitempty"`
	Attempts []MuxOrchestrationDispatch `json:"attempts,omitempty"`
	Gates    []MuxOrchestrationGate     `json:"gates,omitempty"`
}

type MuxOrchestrationRun struct {
	ID     string                 `json:"id"`
	Title  string                 `json:"title"`
	Status string                 `json:"status"`
	Tasks  []MuxOrchestrationTask `json:"tasks,omitempty"`
}

type MuxOrchestrationResponse struct {
	RunID string                `json:"runId,omitempty"`
	Runs  []MuxOrchestrationRun `json:"runs,omitempty"`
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
	WorkspaceID int `json:"workspaceId,omitempty"`
}

type MuxReviewFile struct {
	Path        string `json:"path"`
	RelPath     string `json:"relPath"`
	Status      string `json:"status"`
	Added       int    `json:"added"`
	Removed     int    `json:"removed"`
	Revision    uint64 `json:"revision"`
	ContentHash string `json:"contentHash,omitempty"`
	Diff        string `json:"diff,omitempty"`
}

type MuxReviewListResponse struct {
	WorkspaceID int             `json:"workspaceId"`
	StateGen    uint64          `json:"stateGen"`
	Files       []MuxReviewFile `json:"files,omitempty"`
}

type MuxReviewDecideRequest struct {
	WorkspaceID      int    `json:"workspaceId,omitempty"`
	Path             string `json:"path"`
	Action           string `json:"action"` // "accept" | "reject"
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
