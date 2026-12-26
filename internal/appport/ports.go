package appport

import (
	"context"
	"time"
)

// --- Immutable Query Snapshots ---

// WorkspaceInfo describes one workspace in a WorkbenchSnapshot.
type WorkspaceInfo struct {
	ID             int               `json:"id"`
	Ref            string            `json:"ref"`
	UID            string            `json:"uid,omitempty"`
	Title          string            `json:"title"`
	Root           string            `json:"root"`
	Branch         string            `json:"branch,omitempty"`
	IsWorktree     bool              `json:"isWorktree,omitempty"`
	Active         bool              `json:"active,omitempty"`
	ActiveTabID    int               `json:"activeTabId,omitempty"`
	ActivePaneID   int               `json:"activePaneId,omitempty"`
	ActivePaneUID  string            `json:"activePaneUid,omitempty"`
	ZoomedPaneID   int               `json:"zoomedPaneId,omitempty"`
	SetupState     string            `json:"setupState,omitempty"`
	SetupMessage   string            `json:"setupMessage,omitempty"`
	PendingReviews int               `json:"pendingReviews,omitempty"`
	Floating       *FloatingPaneInfo `json:"floating,omitempty"`
	Tabs           []TabInfo         `json:"tabs,omitempty"`
}

// PaneInfo describes one pane inside a workspace snapshot.
type PaneInfo struct {
	WorkspaceID        int               `json:"workspaceId"`
	WorkspaceTitle     string            `json:"workspaceTitle,omitempty"`
	TabID              int               `json:"tabId,omitempty"`
	TabIndex           int               `json:"tabIndex,omitempty"`
	TabTitle           string            `json:"tabTitle,omitempty"`
	PaneID             int               `json:"paneId"`
	Ref                string            `json:"ref"`
	UID                string            `json:"uid"`
	Kind               string            `json:"kind"`
	GroupID            string            `json:"groupId,omitempty"`
	OwnerGroupID       string            `json:"ownerGroupId,omitempty"`
	Title              string            `json:"title"`
	Branch             string            `json:"branch,omitempty"`
	CWD                string            `json:"cwd,omitempty"`
	Width              int               `json:"width,omitempty"`
	Height             int               `json:"height,omitempty"`
	Focused            bool              `json:"focused,omitempty"`
	Zoomed             bool              `json:"zoomed,omitempty"`
	Collapsed          bool              `json:"collapsed,omitempty"`
	Foreground         string            `json:"foreground,omitempty"`
	AltScreen          bool              `json:"altScreen,omitempty"`
	Exited             bool              `json:"exited,omitempty"`
	ExitCode           int               `json:"exitCode,omitempty"`
	ExitErr            string            `json:"exitErr,omitempty"`
	State              string            `json:"state,omitempty"`
	AgentID            string            `json:"agentId,omitempty"`
	AgentState         string            `json:"agentState,omitempty"`
	AgentTurnActive    bool              `json:"agentTurnActive,omitempty"`
	ExternalAgent      string            `json:"externalAgent,omitempty"`
	ExternalState      string            `json:"externalState,omitempty"`
	ExternalTool       string            `json:"externalTool,omitempty"`
	PendingPermissions int               `json:"pendingPermissions,omitempty"`
	Blocked            bool              `json:"blocked,omitempty"`
	BlockSource        string            `json:"blockSource,omitempty"`
	BlockSummary       string            `json:"blockSummary,omitempty"`
	ActiveTermTab      int               `json:"activeTermTab,omitempty"`
	TermTabs           []TerminalTabInfo `json:"termTabs,omitempty"`
}

// WorkspaceSnapshot is an immutable point-in-time view of workspaces & panes.
type WorkspaceSnapshot struct {
	DaemonID          string          `json:"daemonId,omitempty"`
	Version           uint64          `json:"version"`
	AttachedClients   int             `json:"attachedClients,omitempty"`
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
	Args       string    `json:"args,omitempty"`
	Summary    string    `json:"summary,omitempty"`
	Detail     string    `json:"detail,omitempty"`
	IsDiff     bool      `json:"isDiff,omitempty"`
	DurationMs int64     `json:"durationMs,omitempty"`
	Collapsed  bool      `json:"collapsed,omitempty"`
	Finished   bool      `json:"finished,omitempty"`
	CreatedAt  time.Time `json:"createdAt,omitempty"`
}

// PermissionOption describes one selectable choice on a permission request.
type PermissionOption struct {
	ID   string `json:"id"`
	Kind string `json:"kind"`
	Name string `json:"name,omitempty"`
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
	FullDetail  string             `json:"fullDetail,omitempty"`
	Risk        string             `json:"risk,omitempty"`
	CanAlways   bool               `json:"canAlways,omitempty"`
	Options     []PermissionOption `json:"options,omitempty"`
	CreatedAt   time.Time          `json:"createdAt,omitempty"`
}

// AgentTranscriptSnapshot is an immutable structured view of one Agent pane.
type AgentTranscriptSnapshot struct {
	DaemonID              string           `json:"daemonId,omitempty"`
	WorkspaceID           int              `json:"workspaceId"`
	PaneID                int              `json:"paneId"`
	PaneUID               string           `json:"paneUid,omitempty"`
	SessionID             string           `json:"sessionId,omitempty"`
	InstanceID            string           `json:"instanceId,omitempty"`
	AgentID               string           `json:"agentId,omitempty"`
	IsNative              bool             `json:"isNative,omitempty"`
	ProviderID            string           `json:"providerId,omitempty"`
	Model                 string           `json:"model,omitempty"`
	Mode                  string           `json:"mode,omitempty"`
	ReasoningEffort       string           `json:"reasoningEffort,omitempty"`
	State                 string           `json:"state,omitempty"`
	TurnActive            bool             `json:"turnActive,omitempty"`
	LastError             string           `json:"lastError,omitempty"`
	InputTokens           int              `json:"inputTokens,omitempty"`
	OutputTokens          int              `json:"outputTokens,omitempty"`
	LastPromptTokens      int              `json:"lastPromptTokens,omitempty"`
	ContextWindow         int              `json:"contextWindow,omitempty"`
	FallbackWindow        int              `json:"fallbackWindow,omitempty"`
	PromptEstimated       bool             `json:"promptEstimated,omitempty"`
	LastCacheRead         int              `json:"lastCacheRead,omitempty"`
	HasPricing            bool             `json:"hasPricing,omitempty"`
	CostUSD               float64          `json:"costUsd,omitempty"`
	OutputTokensPerSecond float64          `json:"outputTokensPerSecond,omitempty"`
	SpeedEstimated        bool             `json:"speedEstimated,omitempty"`
	Revision              uint64           `json:"revision"`
	TurnStartedAt         time.Time        `json:"turnStartedAt,omitempty"`
	ThinkingDisplay       string           `json:"thinkingDisplay,omitempty"`
	Verification          string           `json:"verification,omitempty"`
	Draft                 string           `json:"draft,omitempty"`
	Queued                []string         `json:"queued,omitempty"`
	Plan                  []PlanEntryInfo  `json:"plan,omitempty"`
	Goal                  *GoalModeInfo    `json:"goal,omitempty"`
	Loop                  *LoopModeInfo    `json:"loop,omitempty"`
	Items                 []TranscriptItem `json:"items,omitempty"`
	Permissions           []PermissionItem `json:"permissions,omitempty"`
}

// PromptRequest submits a user prompt to a target Agent pane.
type PromptRequest struct {
	Target      string             `json:"target"`
	Prompt      string             `json:"prompt"`
	FocusPaths  []string           `json:"focusPaths,omitempty"`
	Attachments []PromptAttachment `json:"attachments,omitempty"`
	Wait        bool               `json:"wait,omitempty"`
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
	Path          string       `json:"path"`
	RelPath       string       `json:"relPath"`
	Status        string       `json:"status"` // "pending" | "accepted" | "rejected"
	Added         int          `json:"added"`
	Removed       int          `json:"removed"`
	Revision      uint64       `json:"revision"`
	ContentHash   string       `json:"contentHash,omitempty"`
	Diff          string       `json:"diff,omitempty"`
	Hunks         []ReviewHunk `json:"hunks,omitempty"`
	TotalOldLines int          `json:"totalOldLines,omitempty"`
	TotalNewLines int          `json:"totalNewLines,omitempty"`
	CanUndo       bool         `json:"canUndo,omitempty"`
}

// ReviewIssue describes one changed file excluded from review (or a status read failure).
type ReviewIssue struct {
	Path   string `json:"path,omitempty"`
	Reason string `json:"reason"`
}

// ReviewSnapshot is an immutable snapshot of pending file reviews for one workspace.
type ReviewSnapshot struct {
	WorkspaceID int                 `json:"workspaceId"`
	StateGen    uint64              `json:"stateGen"`
	Reloading   bool                `json:"reloading,omitempty"`
	Issues      []ReviewIssue       `json:"issues,omitempty"`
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
	Target    string  `json:"target,omitempty"`
	Direction string  `json:"direction,omitempty"` // "right" | "down"
	Kind      string  `json:"kind,omitempty"`      // "terminal" | "agent" | "files" | "diff"
	Agent     string  `json:"agent,omitempty"`
	Cmd       string  `json:"cmd,omitempty"`
	Dir       string  `json:"dir,omitempty"`
	Title     string  `json:"title,omitempty"`
	Ratio     float64 `json:"ratio,omitempty"`
	Before    bool    `json:"before,omitempty"`
	Focus     *bool   `json:"focus,omitempty"`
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
	ID                  string             `json:"id"`
	Title               string             `json:"title"`
	Spec                string             `json:"spec,omitempty"`
	Status              string             `json:"status"`
	Agent               string             `json:"agent,omitempty"`
	Worktree            string             `json:"worktree,omitempty"`
	Reason              string             `json:"reason,omitempty"`
	WorkerID            string             `json:"workerId,omitempty"`
	PaneUID             string             `json:"paneUid,omitempty"`
	StartedAt           time.Time          `json:"startedAt,omitempty"`
	FinishedAt          *time.Time         `json:"finishedAt,omitempty"`
	SourceGroupID       string             `json:"sourceGroupId,omitempty"`
	SourceGroupRootCode string             `json:"sourceGroupRootCode,omitempty"`
	Result              *TaskResultSummary `json:"result,omitempty"`
	Gates               []GateSummary      `json:"gates,omitempty"`
}

// RunSummary describes one orchestration run.
type RunSummary struct {
	ID           string               `json:"id"`
	Title        string               `json:"title"`
	Coordinator  string               `json:"coordinator,omitempty"`
	Status       string               `json:"status"`
	Integration  string               `json:"integration,omitempty"`
	Conflict     string               `json:"conflict,omitempty"`
	Verification *VerificationSummary `json:"verification,omitempty"`
	Tasks        []TaskSummary        `json:"tasks,omitempty"`
}

// TerminalCapture holds captured terminal screen lines and metadata from a pane.
type TerminalCapture struct {
	WorkspaceID   int      `json:"workspaceId"`
	PaneID        int      `json:"paneId"`
	PaneUID       string   `json:"paneUid,omitempty"`
	Width         int      `json:"width,omitempty"`
	Height        int      `json:"height,omitempty"`
	CursorX       int      `json:"cursorX,omitempty"`
	CursorY       int      `json:"cursorY,omitempty"`
	CursorVisible bool     `json:"cursorVisible,omitempty"`
	AltScreen     bool     `json:"altScreen,omitempty"`
	Exited        bool     `json:"exited,omitempty"`
	ExitCode      int      `json:"exitCode,omitempty"`
	FeedSeq       uint64   `json:"feedSeq,omitempty"`
	Foreground    string   `json:"foreground,omitempty"`
	ANSI          bool     `json:"ansi,omitempty"`
	Text          string   `json:"text,omitempty"`
	Lines         []string `json:"lines"`
}

// SubscribeRequest configures an incremental event stream subscription.
type SubscribeRequest struct {
	SinceSeq         uint64   `json:"sinceSeq,omitempty"`
	ExpectedDaemonID string   `json:"expectedDaemonId,omitempty"`
	Target           string   `json:"target,omitempty"`
	Types            []string `json:"types,omitempty"`
	Replay           bool     `json:"replay,omitempty"`
}

// Canonical event resync type and reason constants shared by local and remote streams.
const (
	EventTypeResyncRequired    = "events.resync_required"
	ResyncReasonDaemonChanged  = "daemon_changed"
	ResyncReasonSeqGap         = "seq_gap"
	ResyncReasonBufferOverflow = "client_buffer_overflow"
)

// EventEnvelope is an immutable server event carrying instance, target, and sequence metadata.
type EventEnvelope struct {
	DaemonID       string `json:"daemonId,omitempty"`
	Seq            uint64 `json:"seq"`
	Type           string `json:"type"`
	TimestampMs    int64  `json:"timestampMs,omitempty"`
	WorkspaceID    int    `json:"workspaceId,omitempty"`
	WorkspaceRef   string `json:"workspaceRef,omitempty"`
	TabID          int    `json:"tabId,omitempty"`
	PaneID         int    `json:"paneId,omitempty"`
	PaneRef        string `json:"paneRef,omitempty"`
	PaneUID        string `json:"paneUid,omitempty"`
	ExitCode       *int   `json:"exitCode,omitempty"`
	Detail         string `json:"detail,omitempty"`
	Text           string `json:"text,omitempty"`
	InboxFrom      string `json:"inboxFrom,omitempty"`
	InboxTo        string `json:"inboxTo,omitempty"`
	InboxKind      string `json:"inboxKind,omitempty"`
	InboxRecipient string `json:"inboxRecipient,omitempty"`
	InboxRef       string `json:"inboxRef,omitempty"`
	InboxID        string `json:"inboxId,omitempty"`
	GroupID        string `json:"groupId,omitempty"`
	GroupAlias     string `json:"groupAlias,omitempty"`
	ResyncRequired bool   `json:"resyncRequired,omitempty"`
	ResyncReason   string `json:"resyncReason,omitempty"`
}

// NeedsResync reports whether this event instructs the client to re-fetch snapshots
// before resuming incremental processing.
func (e EventEnvelope) NeedsResync() bool {
	return e.ResyncRequired || e.Type == EventTypeResyncRequired
}

// --- Purpose-Segregated Application Ports ---

// WorkspaceQueryPort provides immutable workspace/pane/branch queries.
type WorkspaceQueryPort interface {
	ListWorkspaces(ctx context.Context) (WorkspaceSnapshot, error)
}

// TabActionResult reports the resolved target identifiers after a tab mutation.
type TabActionResult struct {
	OK           bool   `json:"ok"`
	WorkspaceRef string `json:"workspaceRef,omitempty"`
	TabRef       string `json:"tabRef,omitempty"`
	PaneRef      string `json:"paneRef,omitempty"`
	PaneUID      string `json:"paneUid,omitempty"`
	WorkspaceID  int    `json:"workspaceId,omitempty"`
	TabID        int    `json:"tabId,omitempty"`
	PaneID       int    `json:"paneId,omitempty"`
}

// AgentActionResult reports resolved metadata after an agent control operation.
type AgentActionResult struct {
	OK          bool   `json:"ok"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	PaneID      int    `json:"paneId,omitempty"`
	Op          string `json:"op,omitempty"`
	Mode        string `json:"mode,omitempty"`
	Model       string `json:"model,omitempty"`
	AgentID     string `json:"agentId,omitempty"`
	Message     string `json:"message,omitempty"`
}

// WorkspaceCommandPort performs explicit workspace lifecycle mutations.
type WorkspaceCommandPort interface {
	NewWorkspace(ctx context.Context, title string) (WorkspaceInfo, error)
	SwitchWorkspace(ctx context.Context, target string) error
	KillWorkspace(ctx context.Context, target string, removeWorktree bool) error
	RenameWorkspace(ctx context.Context, target, title string) error
}

// TabCommandPort performs explicit workspace tab lifecycle mutations.
type TabCommandPort interface {
	NewTab(ctx context.Context, req NewTabRequest) (NewTabResult, error)
	SwitchTab(ctx context.Context, workspace, tab string) (TabActionResult, error)
	CloseTab(ctx context.Context, workspace, tab string, force bool) (TabActionResult, error)
	RenameTab(ctx context.Context, workspace, tab, title string) (TabActionResult, error)
}

// PaneLayoutCommandPort performs explicit pane split, focus, resize, zoom,
// visibility, rename, and layout arrangement mutations.
type PaneLayoutCommandPort interface {
	SplitPane(ctx context.Context, req SplitRequest) (PaneInfo, error)
	FocusPane(ctx context.Context, target string) error
	ClosePane(ctx context.Context, target string) error
	ResizePane(ctx context.Context, req ResizePaneRequest) error
	ZoomPane(ctx context.Context, target, mode string) (ZoomPaneResult, error)
	SwapPane(ctx context.Context, source, target string) error
	ApplyLayoutPreset(ctx context.Context, workspace, tab, preset string) error
	BalanceLayout(ctx context.Context, target string) error
	HidePane(ctx context.Context, target string) error
	ShowPane(ctx context.Context, target string) error
	RenamePane(ctx context.Context, target, title string) error
	RespawnPane(ctx context.Context, target string) error
}

// LayoutCommandPort composes workspace, tab, and pane layout command ports
// with an identical method set for backward compatibility.
type LayoutCommandPort interface {
	WorkspaceCommandPort
	TabCommandPort
	PaneLayoutCommandPort
}

// AgentSessionPort reads structured Agent snapshots and issues turn commands.
type AgentSessionPort interface {
	AgentSnapshot(ctx context.Context, target string) (AgentTranscriptSnapshot, error)
	SendPrompt(ctx context.Context, req PromptRequest) error
	CancelAgent(ctx context.Context, target string) (AgentActionResult, error)
	SetAgentMode(ctx context.Context, target, mode string) (AgentActionResult, error)
	SetAgentModel(ctx context.Context, target, providerID, model string) (AgentActionResult, error)
	QueuePrompt(ctx context.Context, target, prompt string, followUp bool) (AgentActionResult, error)
	ClearAgent(ctx context.Context, target string) (AgentActionResult, error)
	CompactAgent(ctx context.Context, target, focus string) (AgentActionResult, error)
	ListRewindPoints(ctx context.Context, target string) ([]RewindPointInfo, error)
	RewindAgent(ctx context.Context, target, checkpointID string) (AgentActionResult, error)
	ListAgentSessions(ctx context.Context, target string) ([]AgentSessionSummary, error)
	ResumeAgentSession(ctx context.Context, target, sessionID string) (AgentActionResult, error)
	AgentCapabilities(ctx context.Context, target string) (AgentCapabilities, error)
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
	ExpandReviewContext(ctx context.Context, req ReviewContextRequest) (ReviewHunkContext, error)
	DecideReviewHunk(ctx context.Context, dec ReviewHunkDecision) (ReviewDecisionResult, error)
}

// TaskPort inspects orchestration runs and performs task/gate control actions.
type TaskPort interface {
	ListRuns(ctx context.Context) ([]RunSummary, error)
	CreateRun(ctx context.Context, title string) (string, error)
	CreateTask(ctx context.Context, req CreateTaskRequest) (RunActionResult, error)
	StartWorker(ctx context.Context, req StartWorkerRequest) (RunActionResult, error)
	RunEvents(ctx context.Context, runID string, since int64) ([]TaskEventSummary, error)
	DiffRun(ctx context.Context, runID string) (RunActionResult, error)
	IntegrateRun(ctx context.Context, runID, confirmedTreeHash string) (RunActionResult, error)
	VerifyRun(ctx context.Context, req VerifyRunRequest) (RunActionResult, error)
	ResolveGate(ctx context.Context, gateID, choice string) error
	StopWorker(ctx context.Context, workerID string) error
	RetryTask(ctx context.Context, runID, taskID, agent string) error
}

// TerminalIOPort captures terminal content and sends keyboard input.
type TerminalIOPort interface {
	CapturePane(ctx context.Context, target string, lines int) (TerminalCapture, error)
	CapturePaneANSI(ctx context.Context, target string, lines int) (TerminalCapture, error)
	SendTerminalInput(ctx context.Context, target, text string, enter bool) error
	SendTerminalKeys(ctx context.Context, req TerminalSendRequest) error
	ResizeTerminal(ctx context.Context, target string, cols, rows int) error
	FollowPane(ctx context.Context, req TerminalFollowRequest) (<-chan EventEnvelope, func(), error)
}

// EventStreamPort subscribes to ordered, resumable server events.
type EventStreamPort interface {
	SubscribeEvents(ctx context.Context, req SubscribeRequest) (<-chan EventEnvelope, func(), error)
}

// WorkbenchClient bundles the purpose-segregated application ports implemented
// identically by local in-process adapters and remote RPC clients.
type WorkbenchClient struct {
	Queries        WorkspaceQueryPort
	Layout         LayoutCommandPort
	Agent          AgentSessionPort
	Approvals      ApprovalPort
	Review         ReviewPort
	Tasks          TaskPort
	Terminal       TerminalIOPort
	Events         EventStreamPort
	Diagnostics    DiagnosticsPort
	Restore        SessionRestorePort
	Inbox          InboxPort
	Groups         GroupPort
	GroupMembers   GroupMemberPort
	Scripts        ScriptsPort
	Files          FilesPort
	Git            GitPort
	Config         ConfigPort
	TerminalStream TerminalStreamPort
	AgentStream    AgentStreamPort
	Surface        WorkbenchSurfacePort
}

// MissingPorts returns the names of any nil sub-port fields on WorkbenchClient
// in declaration order, or nil when all 20 sub-ports are populated.
func (c WorkbenchClient) MissingPorts() []string {
	var missing []string
	if c.Queries == nil {
		missing = append(missing, "Queries")
	}
	if c.Layout == nil {
		missing = append(missing, "Layout")
	}
	if c.Agent == nil {
		missing = append(missing, "Agent")
	}
	if c.Approvals == nil {
		missing = append(missing, "Approvals")
	}
	if c.Review == nil {
		missing = append(missing, "Review")
	}
	if c.Tasks == nil {
		missing = append(missing, "Tasks")
	}
	if c.Terminal == nil {
		missing = append(missing, "Terminal")
	}
	if c.Events == nil {
		missing = append(missing, "Events")
	}
	if c.Diagnostics == nil {
		missing = append(missing, "Diagnostics")
	}
	if c.Restore == nil {
		missing = append(missing, "Restore")
	}
	if c.Inbox == nil {
		missing = append(missing, "Inbox")
	}
	if c.Groups == nil {
		missing = append(missing, "Groups")
	}
	if c.GroupMembers == nil {
		missing = append(missing, "GroupMembers")
	}
	if c.Scripts == nil {
		missing = append(missing, "Scripts")
	}
	if c.Files == nil {
		missing = append(missing, "Files")
	}
	if c.Git == nil {
		missing = append(missing, "Git")
	}
	if c.Config == nil {
		missing = append(missing, "Config")
	}
	if c.TerminalStream == nil {
		missing = append(missing, "TerminalStream")
	}
	if c.AgentStream == nil {
		missing = append(missing, "AgentStream")
	}
	if c.Surface == nil {
		missing = append(missing, "Surface")
	}
	return missing
}

// Complete reports whether all 20 sub-ports on WorkbenchClient are populated.
func (c WorkbenchClient) Complete() bool {
	return len(c.MissingPorts()) == 0
}
