package daemon

import "time"

const (
	ActionMuxAgentSnapshot = "mux.agent.snapshot"
	ActionMuxReviewList    = "mux.review.list"
	ActionMuxReviewDecide  = "mux.review.decide"
)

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
