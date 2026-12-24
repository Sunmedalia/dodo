package appport

import (
	"context"
	"time"
)

// --- Immutable Query Snapshots ---

// WorkspaceInfo describes one workspace in a WorkbenchSnapshot.
type WorkspaceInfo struct {
	ID             int    `json:"id"`
	Ref            string `json:"ref"`
	UID            string `json:"uid,omitempty"`
	Title          string `json:"title"`
	Root           string `json:"root"`
	Branch         string `json:"branch,omitempty"`
	IsWorktree     bool   `json:"isWorktree,omitempty"`
	Active         bool   `json:"active,omitempty"`
	ActivePaneID   int    `json:"activePaneId,omitempty"`
	ActivePaneUID  string `json:"activePaneUid,omitempty"`
	PendingReviews int    `json:"pendingReviews,omitempty"`
}

// PaneInfo describes one pane inside a workspace snapshot.
type PaneInfo struct {
	WorkspaceID        int    `json:"workspaceId"`
	WorkspaceTitle     string `json:"workspaceTitle,omitempty"`
	TabID              int    `json:"tabId,omitempty"`
	PaneID             int    `json:"paneId"`
	Ref                string `json:"ref"`
	UID                string `json:"uid"`
	Kind               string `json:"kind"`
	Title              string `json:"title"`
	Branch             string `json:"branch,omitempty"`
	CWD                string `json:"cwd,omitempty"`
	Focused            bool   `json:"focused,omitempty"`
	Zoomed             bool   `json:"zoomed,omitempty"`
	State              string `json:"state,omitempty"`
	AgentID            string `json:"agentId,omitempty"`
	AgentState         string `json:"agentState,omitempty"`
	AgentTurnActive    bool   `json:"agentTurnActive,omitempty"`
	PendingPermissions int    `json:"pendingPermissions,omitempty"`
	Blocked            bool   `json:"blocked,omitempty"`
	BlockSummary       string `json:"blockSummary,omitempty"`
}

// WorkspaceSnapshot is an immutable point-in-time view of workspaces & panes.
type WorkspaceSnapshot struct {
	DaemonID          string          `json:"daemonId,omitempty"`
	Version           uint64          `json:"version"`
	ActiveWorkspaceID int             `json:"activeWorkspaceId"`
	ActivePaneUID     string          `json:"activePaneUid,omitempty"`
	Workspaces        []WorkspaceInfo `json:"workspaces"`
	Panes             []PaneInfo      `json:"panes"`
}

// --- Agent Conversation & Approval Models ---

// TranscriptItem is an immutable rendered entry in an Agent conversation.
type TranscriptItem struct {
	ID         string    `json:"id,omitempty"`
	Kind       string    `json:"kind"` // "user" | "assistant" | "thinking" | "tool" | "system" | "error"
	Text       string    `json:"text,omitempty"`
	Title      string    `json:"title,omitempty"`
	ToolName   string    `json:"toolName,omitempty"`
	ToolStatus string    `json:"toolStatus,omitempty"`
	Summary    string    `json:"summary,omitempty"`
	Detail     string    `json:"detail,omitempty"`
	Finished   bool      `json:"finished,omitempty"`
	CreatedAt  time.Time `json:"createdAt,omitempty"`
}

// PermissionOption describes one selectable choice on a permission request.
type PermissionOption struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name"`
}

// PermissionItem is an immutable pending tool approval request.
type PermissionItem struct {
	ID          string             `json:"id"`
	InstanceID  string             `json:"instanceId,omitempty"`
	WorkspaceID int                `json:"workspaceId"`
	PaneID      int                `json:"paneId"`
	AgentName   string             `json:"agentName,omitempty"`
	ToolName    string             `json:"toolName,omitempty"`
	Title       string             `json:"title"`
	Detail      string             `json:"detail,omitempty"`
	Risk        string             `json:"risk,omitempty"`
	CanAlways   bool               `json:"canAlways,omitempty"`
	Options     []PermissionOption `json:"options,omitempty"`
}

// AgentTranscriptSnapshot is an immutable structured view of one Agent pane.
type AgentTranscriptSnapshot struct {
	DaemonID     string           `json:"daemonId,omitempty"`
	WorkspaceID  int              `json:"workspaceId"`
	PaneID       int              `json:"paneId"`
	PaneUID      string           `json:"paneUid"`
	SessionID    string           `json:"sessionId,omitempty"`
	InstanceID   string           `json:"instanceId,omitempty"`
	AgentID      string           `json:"agentId,omitempty"`
	ProviderID   string           `json:"providerId,omitempty"`
	Model        string           `json:"model,omitempty"`
	Mode         string           `json:"mode,omitempty"`
	State        string           `json:"state,omitempty"`
	TurnActive   bool             `json:"turnActive,omitempty"`
	LastError    string           `json:"lastError,omitempty"`
	InputTokens  int              `json:"inputTokens,omitempty"`
	OutputTokens int              `json:"outputTokens,omitempty"`
	CostUSD      float64          `json:"costUsd,omitempty"`
	Revision     uint64           `json:"revision"`
	Items        []TranscriptItem `json:"items,omitempty"`
	Permissions  []PermissionItem `json:"permissions,omitempty"`
}

// PromptRequest submits a user prompt to a target Agent pane.
type PromptRequest struct {
	Target     string   `json:"target"`
	Prompt     string   `json:"prompt"`
	FocusPaths []string `json:"focusPaths,omitempty"`
	Wait       bool     `json:"wait,omitempty"`
}

// ApprovalDecision submits a client's permission decision for a pending tool call.
type ApprovalDecision struct {
	Target       string `json:"target,omitempty"`
	PermissionID string `json:"permissionId,omitempty"`
	Decision     string `json:"decision"` // "allow_once" | "allow_always" | "reject" | "cancel"
	ClientID     string `json:"clientId,omitempty"`
}

// ApprovalResult reports the deduplicated server-side approval result.
type ApprovalResult struct {
	WorkspaceID     int    `json:"workspaceId"`
	PaneID          int    `json:"paneId"`
	PermissionID    string `json:"permissionId"`
	InstanceID      string `json:"instanceId,omitempty"`
	Decision        string `json:"decision,omitempty"`
	ResolvedBy      string `json:"resolvedBy,omitempty"`
	Applied         bool   `json:"applied"`
	AlreadyResolved bool   `json:"alreadyResolved,omitempty"`
	Reason          string `json:"reason,omitempty"`
}

// --- Review Models ---

// ReviewFileSummary describes one file in a workspace's review queue.
type ReviewFileSummary struct {
	Path        string `json:"path"`
	RelPath     string `json:"relPath"`
	Status      string `json:"status"` // "pending" | "accepted" | "rejected"
	Added       int    `json:"added"`
	Removed     int    `json:"removed"`
	Revision    uint64 `json:"revision"`
	ContentHash string `json:"contentHash,omitempty"`
	Diff        string `json:"diff,omitempty"`
}

// ReviewSnapshot is an immutable snapshot of pending file reviews for one workspace.
type ReviewSnapshot struct {
	WorkspaceID int                 `json:"workspaceId"`
	StateGen    uint64              `json:"stateGen"`
	Files       []ReviewFileSummary `json:"files,omitempty"`
}

// ReviewDecision accepts or rejects a reviewed file with stale-content precondition checks.
type ReviewDecision struct {
	WorkspaceID      int    `json:"workspaceId"`
	Path             string `json:"path"`
	Action           string `json:"action"` // "accept" | "reject"
	ExpectedRevision uint64 `json:"expectedRevision,omitempty"`
	ExpectedHash     string `json:"expectedHash,omitempty"`
}

// ReviewDecisionResult reports the outcome of a ReviewDecision.
type ReviewDecisionResult struct {
	Applied bool   `json:"applied"`
	Path    string `json:"path"`
	Action  string `json:"action"`
	Message string `json:"message,omitempty"`
}

// --- Layout, Task, Terminal & Event Models ---

// SplitRequest splits an existing pane.
type SplitRequest struct {
	Target    string `json:"target,omitempty"`
	Direction string `json:"direction,omitempty"` // "right" | "down"
	Kind      string `json:"kind,omitempty"`      // "terminal" | "agent" | "files" | "diff"
}

// GateSummary describes an open human decision gate on a task.
type GateSummary struct {
	ID         string   `json:"id"`
	Question   string   `json:"question"`
	Options    []string `json:"options,omitempty"`
	Resolution string   `json:"resolution,omitempty"`
}

// TaskSummary describes one orchestrated task inside a run.
type TaskSummary struct {
	ID       string        `json:"id"`
	Title    string        `json:"title"`
	Status   string        `json:"status"`
	Agent    string        `json:"agent,omitempty"`
	Reason   string        `json:"reason,omitempty"`
	WorkerID string        `json:"workerId,omitempty"`
	PaneUID  string        `json:"paneUid,omitempty"`
	Gates    []GateSummary `json:"gates,omitempty"`
}

// RunSummary describes one orchestration run.
type RunSummary struct {
	ID     string        `json:"id"`
	Title  string        `json:"title"`
	Status string        `json:"status"`
	Tasks  []TaskSummary `json:"tasks,omitempty"`
}

// TerminalCapture holds captured terminal screen lines from a pane.
type TerminalCapture struct {
	WorkspaceID int      `json:"workspaceId"`
	PaneID      int      `json:"paneId"`
	PaneUID     string   `json:"paneUid,omitempty"`
	Lines       []string `json:"lines"`
}

// SubscribeRequest configures an incremental event stream subscription.
type SubscribeRequest struct {
	SinceSeq         uint64   `json:"sinceSeq,omitempty"`
	ExpectedDaemonID string   `json:"expectedDaemonId,omitempty"`
	Target           string   `json:"target,omitempty"`
	Types            []string `json:"types,omitempty"`
	Replay           bool     `json:"replay,omitempty"`
}

// EventEnvelope is an immutable server event carrying instance, target, and sequence metadata.
type EventEnvelope struct {
	DaemonID       string `json:"daemonId,omitempty"`
	Seq            uint64 `json:"seq"`
	Type           string `json:"type"`
	TimestampMs    int64  `json:"timestampMs,omitempty"`
	WorkspaceID    int    `json:"workspaceId,omitempty"`
	TabID          int    `json:"tabId,omitempty"`
	PaneID         int    `json:"paneId,omitempty"`
	PaneRef        string `json:"paneRef,omitempty"`
	PaneUID        string `json:"paneUid,omitempty"`
	Detail         string `json:"detail,omitempty"`
	Text           string `json:"text,omitempty"`
	ResyncRequired bool   `json:"resyncRequired,omitempty"`
	ResyncReason   string `json:"resyncReason,omitempty"`
}

// --- Purpose-Segregated Application Ports ---

// WorkspaceQueryPort provides immutable workspace/pane/branch queries.
type WorkspaceQueryPort interface {
	ListWorkspaces(ctx context.Context) (WorkspaceSnapshot, error)
}

// LayoutCommandPort performs explicit workspace, tab, and pane layout mutations.
type LayoutCommandPort interface {
	NewWorkspace(ctx context.Context, title string) (WorkspaceInfo, error)
	SplitPane(ctx context.Context, req SplitRequest) (PaneInfo, error)
	FocusPane(ctx context.Context, target string) error
	ClosePane(ctx context.Context, target string) error
}

// AgentSessionPort reads structured Agent snapshots and issues turn commands.
type AgentSessionPort interface {
	AgentSnapshot(ctx context.Context, target string) (AgentTranscriptSnapshot, error)
	SendPrompt(ctx context.Context, req PromptRequest) error
	CancelAgent(ctx context.Context, target string) error
	SetAgentMode(ctx context.Context, target, mode string) error
}

// ApprovalPort inspects and atomically resolves pending tool permissions.
type ApprovalPort interface {
	ListPermissions(ctx context.Context, target string) ([]PermissionItem, error)
	ResolvePermission(ctx context.Context, dec ApprovalDecision) (ApprovalResult, error)
}

// ReviewPort inspects workspace file reviews and applies precondition-checked decisions.
type ReviewPort interface {
	ListReviewFiles(ctx context.Context, workspaceID int) (ReviewSnapshot, error)
	DecideReviewFile(ctx context.Context, dec ReviewDecision) (ReviewDecisionResult, error)
}

// TaskPort inspects orchestration runs and performs task/gate control actions.
type TaskPort interface {
	ListRuns(ctx context.Context) ([]RunSummary, error)
	CreateRun(ctx context.Context, title string) (string, error)
	ResolveGate(ctx context.Context, gateID, choice string) error
	StopWorker(ctx context.Context, workerID string) error
	RetryTask(ctx context.Context, runID, taskID, agent string) error
}

// TerminalIOPort captures terminal content and sends keyboard input.
type TerminalIOPort interface {
	CapturePane(ctx context.Context, target string, lines int) (TerminalCapture, error)
	SendTerminalInput(ctx context.Context, target, text string, enter bool) error
}

// EventStreamPort subscribes to ordered, resumable server events.
type EventStreamPort interface {
	SubscribeEvents(ctx context.Context, req SubscribeRequest) (<-chan EventEnvelope, func(), error)
}

// WorkbenchClient bundles the purpose-segregated application ports implemented
// identically by local in-process adapters and remote RPC clients.
type WorkbenchClient struct {
	Queries   WorkspaceQueryPort
	Layout    LayoutCommandPort
	Agent     AgentSessionPort
	Approvals ApprovalPort
	Review    ReviewPort
	Tasks     TaskPort
	Terminal  TerminalIOPort
	Events    EventStreamPort
}
