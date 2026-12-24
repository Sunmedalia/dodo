package daemon

import (
	"encoding/json"
	"fmt"
	"strings"
	"time"
)

type MuxSplitRequest struct {
	Agent  string  `json:"agent,omitempty"`
	Target string  `json:"target,omitempty"`
	Axis   string  `json:"axis,omitempty"` // "horizontal" | "vertical"
	Kind   string  `json:"kind,omitempty"` // "terminal" | "agent" | "files" | "diff"
	Dir    string  `json:"dir,omitempty"`
	Cmd    string  `json:"cmd,omitempty"`
	Title  string  `json:"title,omitempty"`
	Ratio  float64 `json:"ratio,omitempty"`
	Before bool    `json:"before,omitempty"`
	Focus  *bool   `json:"focus,omitempty"`
}

type MuxSplitResponse struct {
	Pane MuxPaneInfo `json:"pane"`
}

type MuxNewWorkspaceRequest struct {
	Title     string `json:"title,omitempty"`
	Worktree  string `json:"worktree,omitempty"`
	AgentID   string `json:"agentId,omitempty"`
	Kind      string `json:"kind,omitempty"` // optional initial pane kind
	NoSetup   bool   `json:"noSetup,omitempty"`
	WaitSetup bool   `json:"waitSetup,omitempty"`
}

type MuxNewWorkspaceResponse struct {
	Workspace MuxWorkspaceInfo `json:"workspace"`
}

type MuxTargetRequest struct {
	Target         string `json:"target,omitempty"`
	Force          bool   `json:"force,omitempty"`
	RemoveWorktree bool   `json:"removeWorktree,omitempty"`
	NoTeardown     bool   `json:"noTeardown,omitempty"`
}

type MuxZoomRequest struct {
	Target string `json:"target,omitempty"`
	Mode   string `json:"mode,omitempty"` // "toggle" | "on" | "off"
}

type MuxZoomResponse struct {
	WorkspaceID  int  `json:"workspaceId"`
	PaneID       int  `json:"paneId"`
	Zoomed       bool `json:"zoomed"`
	ZoomedPaneID int  `json:"zoomedPaneId,omitempty"`
}

type MuxResizeRequest struct {
	Target string  `json:"target,omitempty"`
	Dir    string  `json:"dir,omitempty"` // "left" | "right" | "up" | "down"
	Step   float64 `json:"step,omitempty"`
	Cols   int     `json:"cols,omitempty"`
	Rows   int     `json:"rows,omitempty"`
}

type MuxLayoutRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Tab       string `json:"tab,omitempty"`
	Preset    string `json:"preset"` // "main-left" | "columns" | "rows" | "grid"
}

type MuxToggleRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Kind      string `json:"kind"`
}

type MuxNewTabRequest struct {
	Agent     string `json:"agent,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Kind      string `json:"kind,omitempty"`
	Title     string `json:"title,omitempty"`
	Focus     *bool  `json:"focus,omitempty"`
}

type MuxNewTabResponse struct {
	Tab  MuxTabInfo  `json:"tab"`
	Pane MuxPaneInfo `json:"pane"`
}

type MuxListTabsRequest struct {
	Workspace string `json:"workspace,omitempty"`
}

type MuxListTabsResponse struct {
	WorkspaceID int          `json:"workspaceId"`
	Tabs        []MuxTabInfo `json:"tabs"`
}

type MuxSwitchTabRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Tab       string `json:"tab"` // canonical tab ref (t<N>, w<N>:t<N>), UID (tb_<hex>), title, "next", or "prev"
}

type MuxRenameRequest struct {
	Target    string `json:"target,omitempty"`
	Workspace string `json:"workspace,omitempty"`
	Tab       string `json:"tab,omitempty"`
	Title     string `json:"title"`
}

type MuxKillTabRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Tab       string `json:"tab,omitempty"`
	Force     bool   `json:"force,omitempty"`
}

type MuxSwapPaneRequest struct {
	Source string `json:"source,omitempty"`
	Target string `json:"target"`
}

type MuxPermissionsRequest struct {
	Target string `json:"target,omitempty"`
}

type MuxPermissionsResponse struct {
	Permissions []MuxPermissionInfo `json:"permissions"`
}

type MuxApproveRequest struct {
	Target       string `json:"target,omitempty"`
	PermissionID string `json:"permissionId,omitempty"`
	Decision     string `json:"decision"` // "allow_once" | "allow_always" | "reject" | "cancel"
	ClientID     string `json:"clientId,omitempty"`
}

type MuxApproveResponse struct {
	OK              bool   `json:"ok"`
	WorkspaceID     int    `json:"workspaceId"`
	PaneID          int    `json:"paneId"`
	PermissionID    string `json:"permissionId"`
	InstanceID      string `json:"instanceId,omitempty"`
	Decision        string `json:"decision"`
	ResolvedBy      string `json:"resolvedBy,omitempty"`
	AlreadyResolved bool   `json:"alreadyResolved,omitempty"`
	Reason          string `json:"reason,omitempty"`
}

type MuxAgentCapabilities struct {
	Name                    string `json:"name"`
	Kind                    string `json:"kind"` // "native" | "external_cli" | "mock"
	SupportsResume          bool   `json:"supportsResume"`
	SupportsApproval        bool   `json:"supportsApproval"`
	SupportsRewind          bool   `json:"supportsRewind"`
	SupportsCompact         bool   `json:"supportsCompact"`
	SupportsGoal            bool   `json:"supportsGoal"`
	SupportsLoop            bool   `json:"supportsLoop"`
	SupportsStreamingEvents bool   `json:"supportsStreamingEvents"`
	HostInbox               bool   `json:"hostInbox"`
	HostGroup               bool   `json:"hostGroup"`
	HostOrchestration       bool   `json:"hostOrchestration"`
}

type MuxAgentSessionSummary struct {
	ID           string `json:"id"`
	Title        string `json:"title,omitempty"`
	ProviderID   string `json:"providerId,omitempty"`
	Model        string `json:"model,omitempty"`
	MessageCount int    `json:"messageCount,omitempty"`
	UpdatedAt    string `json:"updatedAt,omitempty"`
}

type MuxAgentRewindPoint struct {
	ID           string   `json:"id"`
	CheckpointID string   `json:"checkpointId,omitempty"`
	BeforeNodeID string   `json:"beforeNodeId,omitempty"`
	Prompt       string   `json:"prompt,omitempty"`
	CreatedAt    string   `json:"createdAt,omitempty"`
	FilesCount   int      `json:"filesCount,omitempty"`
	Files        []string `json:"files,omitempty"`
}

type MuxAgentRequest struct {
	Target     string `json:"target,omitempty"`
	Op         string `json:"op"` // "cancel" | "mode" | "model" | "switch" | "queue" | "clear" | "compact" | "rewind" | "resume" | "capabilities" | "list_sessions" | "list_rewinds" | "effort" | "verify"
	Value      string `json:"value,omitempty"`
	ProviderID string `json:"providerId,omitempty"`
	FollowUp   bool   `json:"followUp,omitempty"`
}

type MuxAgentResponse struct {
	OK           bool                     `json:"ok"`
	WorkspaceID  int                      `json:"workspaceId"`
	PaneID       int                      `json:"paneId"`
	Op           string                   `json:"op"`
	Message      string                   `json:"message,omitempty"`
	Mode         string                   `json:"mode,omitempty"`
	Model        string                   `json:"model,omitempty"`
	AgentID      string                   `json:"agentId,omitempty"`
	Capabilities *MuxAgentCapabilities    `json:"capabilities,omitempty"`
	Sessions     []MuxAgentSessionSummary `json:"sessions,omitempty"`
	RewindPoints []MuxAgentRewindPoint    `json:"rewindPoints,omitempty"`
}

type MuxOpenRequest struct {
	Target string `json:"target,omitempty"`
	Path   string `json:"path"`
	Line   int    `json:"line,omitempty"`
}

type MuxOpenResponse struct {
	OK          bool   `json:"ok"`
	WorkspaceID int    `json:"workspaceId"`
	PaneID      int    `json:"paneId"`
	Path        string `json:"path"`
	Line        int    `json:"line,omitempty"`
}

type MuxTerminalTabSpec struct {
	Title       string `json:"title,omitempty"`
	CustomTitle bool   `json:"customTitle,omitempty"`
	Dir         string `json:"dir,omitempty"`
	Active      bool   `json:"active,omitempty"`
}

type MuxLayoutNodeSpec struct {
	NodeID int                `json:"nodeId,omitempty"`
	PaneID int                `json:"paneId,omitempty"` // preserved stable numeric ID for session resurrection
	UID    string             `json:"uid,omitempty"`    // preserved opaque pane UID
	Axis   string             `json:"axis,omitempty"`   // "horizontal" | "vertical"
	Ratio  float64            `json:"ratio,omitempty"`
	Left   *MuxLayoutNodeSpec `json:"left,omitempty"`
	Right  *MuxLayoutNodeSpec `json:"right,omitempty"`
	// Leaf fields:
	Kind           string               `json:"kind,omitempty"` // "agent" | "terminal" | "files" | "diff" | "config" | "inbox" | "group"
	GroupID        string               `json:"groupId,omitempty"`
	Title          string               `json:"title,omitempty"`
	Dir            string               `json:"dir,omitempty"`
	TerminalCWD    string               `json:"terminalCWD,omitempty"`
	Terms          []MuxTerminalTabSpec `json:"terms,omitempty"`
	Cmd            string               `json:"cmd,omitempty"`
	AgentID        string               `json:"agentId,omitempty"`
	AgentSessionID string               `json:"agentSessionId,omitempty"`
	ProviderID     string               `json:"providerId,omitempty"`
	Model          string               `json:"model,omitempty"`
	Mode           string               `json:"mode,omitempty"`
	File           string               `json:"file,omitempty"`
	Focused        bool                 `json:"focused,omitempty"`
	Hidden         bool                 `json:"hidden,omitempty"`
}

type MuxHiddenPaneSpec struct {
	GroupManaged bool              `json:"groupManaged,omitempty"`
	Pane         MuxLayoutNodeSpec `json:"pane"`
	Siblings     []int             `json:"siblings,omitempty"` // references visible leaf NodeIDs
	Axis         string            `json:"axis,omitempty"`
	Ratio        float64           `json:"ratio,omitempty"`
	First        bool              `json:"first,omitempty"`
}

type MuxTabLayoutSpec struct {
	TabID       int                 `json:"tabId,omitempty"`
	UID         string              `json:"uid,omitempty"`
	Title       string              `json:"title,omitempty"`
	Active      bool                `json:"active,omitempty"`
	ZoomedNode  int                 `json:"zoomedNode,omitempty"`
	SyncInput   bool                `json:"syncInput,omitempty"`
	Layout      *MuxLayoutNodeSpec  `json:"layout"`
	HiddenPanes []MuxHiddenPaneSpec `json:"hiddenPanes,omitempty"`
}

type MuxLayoutSpec struct {
	Version     int                `json:"version"`
	WorkspaceID int                `json:"workspaceId,omitempty"`
	UID         string             `json:"uid,omitempty"`
	NextTabID   int                `json:"nextTabId,omitempty"`
	Workspace   string             `json:"workspace,omitempty"`
	Root        string             `json:"root,omitempty"`
	IsWorktree  bool               `json:"isWorktree,omitempty"`
	Worktree    string             `json:"worktree,omitempty"`
	BaseRef     string             `json:"baseRef,omitempty"`
	Tabs        []MuxTabLayoutSpec `json:"tabs"`
}

type WorkbenchSnapshot struct {
	Version         int             `json:"version"`
	SavedAt         time.Time       `json:"savedAt"`
	ProjectRoot     string          `json:"projectRoot"`
	ActiveWorkspace int             `json:"activeWorkspace"`
	NextWSID        int             `json:"nextWorkspaceId,omitempty"`
	NextPaneID      int             `json:"nextPaneId,omitempty"`
	SidebarOpen     *bool           `json:"sidebarOpen,omitempty"`
	SidebarWidth    int             `json:"sidebarWidth,omitempty"`
	Workspaces      []MuxLayoutSpec `json:"workspaces"`
}

type MuxSessionSnapshotRequest struct {
	Path  string `json:"path,omitempty"`
	Force bool   `json:"force,omitempty"`
}

type MuxRestoreReportItem struct {
	Category    string `json:"category"` // "layout" | "session" | "pty" | "worker"
	ID          string `json:"id"`
	Label       string `json:"label"`
	Status      string `json:"status"` // "succeeded" | "skipped" | "failed" | "needs_verify"
	Detail      string `json:"detail,omitempty"`
	Retryable   bool   `json:"retryable,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	PaneID      int    `json:"paneId,omitempty"`
	SessionID   string `json:"sessionId,omitempty"`
	FilePath    string `json:"filePath,omitempty"`
}

type MuxRestoreReport struct {
	Items              []MuxRestoreReportItem `json:"items,omitempty"`
	Succeeded          int                    `json:"succeeded"`
	Skipped            int                    `json:"skipped"`
	Failed             int                    `json:"failed"`
	NeedsVerifyWorkers int                    `json:"needsVerifyWorkers"`
	MigratedFrom       int                    `json:"migratedFrom,omitempty"`
	MigrationBackup    string                 `json:"migrationBackup,omitempty"`
}

type MuxSessionSnapshotResponse struct {
	OK                bool              `json:"ok"`
	Path              string            `json:"path,omitempty"`
	Workspaces        int               `json:"workspaces"`
	Tabs              int               `json:"tabs"`
	Panes             int               `json:"panes"`
	HiddenPanes       int               `json:"hiddenPanes,omitempty"`
	Resumed           int               `json:"resumedAgents,omitempty"`
	Warnings          []string          `json:"warnings,omitempty"`
	Report            *MuxRestoreReport `json:"report,omitempty"`
	PauseAutoSave     bool              `json:"pauseAutoSave,omitempty"`
	DisposalOptions   []string          `json:"disposalOptions,omitempty"`
	SnapshotErrorKind string            `json:"snapshotErrorKind,omitempty"`
}

type MuxRestoreStatusResponse struct {
	Path              string            `json:"path,omitempty"`
	PauseAutoSave     bool              `json:"pauseAutoSave,omitempty"`
	SnapshotErrorKind string            `json:"snapshotErrorKind,omitempty"`
	DisposalOptions   []string          `json:"disposalOptions,omitempty"`
	Report            *MuxRestoreReport `json:"report,omitempty"`
}

type MuxSessionDisposeRequest struct {
	Action string `json:"action"` // "keep" | "resume_autosave" | "backup_and_clear"
}

type MuxSessionDisposeResponse struct {
	OK            bool   `json:"ok"`
	Action        string `json:"action"`
	Path          string `json:"path,omitempty"`
	BackupPath    string `json:"backupPath,omitempty"`
	PauseAutoSave bool   `json:"pauseAutoSave"`
	Message       string `json:"message,omitempty"`
}

type MuxBreakPaneRequest struct {
	Target string `json:"target,omitempty"`
	Title  string `json:"title,omitempty"`
}

type MuxBreakPaneResponse struct {
	OK          bool        `json:"ok"`
	WorkspaceID int         `json:"workspaceId"`
	Tab         MuxTabInfo  `json:"tab"`
	Pane        MuxPaneInfo `json:"pane"`
}

type MuxJoinPaneRequest struct {
	Source string  `json:"source"`
	Target string  `json:"target,omitempty"`
	Axis   string  `json:"axis,omitempty"` // "horizontal" | "vertical"
	Ratio  float64 `json:"ratio,omitempty"`
	Before bool    `json:"before,omitempty"`
}

type MuxSyncInputRequest struct {
	Target string `json:"target,omitempty"`
	Mode   string `json:"mode,omitempty"` // "toggle" (default) | "on" | "off"
}

type MuxSyncInputResponse struct {
	OK          bool `json:"ok"`
	WorkspaceID int  `json:"workspaceId"`
	TabID       int  `json:"tabId"`
	SyncInput   bool `json:"syncInput"`
}

type MuxPopupRequest struct {
	Target      string `json:"target,omitempty"`
	Cmd         string `json:"cmd,omitempty"`
	Dir         string `json:"dir,omitempty"`
	Title       string `json:"title,omitempty"`
	WidthPct    int    `json:"widthPct,omitempty"`
	HeightPct   int    `json:"heightPct,omitempty"`
	CloseOnExit *bool  `json:"closeOnExit,omitempty"`
	Toggle      bool   `json:"toggle,omitempty"`
	Close       bool   `json:"close,omitempty"`
}

type MuxPopupResponse struct {
	OK          bool         `json:"ok"`
	WorkspaceID int          `json:"workspaceId"`
	Visible     bool         `json:"visible"`
	Pane        *MuxPaneInfo `json:"pane,omitempty"`
}

type MuxApplyLayoutRequest struct {
	Workspace    string        `json:"workspace,omitempty"`
	NewWorkspace bool          `json:"newWorkspace,omitempty"`
	Force        bool          `json:"force,omitempty"`
	Spec         MuxLayoutSpec `json:"spec"`
}

type MuxApplyLayoutResponse struct {
	OK        bool             `json:"ok"`
	Workspace MuxWorkspaceInfo `json:"workspace"`
}

type MuxBatchItem struct {
	Action  string          `json:"action"`
	Payload json.RawMessage `json:"payload,omitempty"`
}

type MuxBatchRequest struct {
	Items       []MuxBatchItem `json:"items"`
	StopOnError bool           `json:"stopOnError,omitempty"`
}

type MuxBatchResult struct {
	Index  int             `json:"index"`
	Action string          `json:"action"`
	OK     bool            `json:"ok"`
	Code   string          `json:"code,omitempty"`
	Error  string          `json:"error,omitempty"`
	Result json.RawMessage `json:"result,omitempty"`
}

type MuxBatchResponse struct {
	OK      bool             `json:"ok"`
	Results []MuxBatchResult `json:"results"`
}

type MuxSubscribeRequest struct {
	Kind             string   `json:"kind"` // "events" | "follow"
	Target           string   `json:"target,omitempty"`
	Types            []string `json:"types,omitempty"`
	Replay           bool     `json:"replay,omitempty"`
	SinceSeq         uint64   `json:"sinceSeq,omitempty"`
	ExpectedDaemonID string   `json:"expectedDaemonId,omitempty"`
	NoFollow         bool     `json:"noFollow,omitempty"`
	Limit            int      `json:"limit,omitempty"`
	ANSI             bool     `json:"ansi,omitempty"`
	ScrollbackLines  int      `json:"scrollbackLines,omitempty"`
	IncludeSnapshot  bool     `json:"includeSnapshot,omitempty"`
	CallerPaneUID    string   `json:"callerPaneUid,omitempty"`
	CallerPaneRef    string   `json:"callerPaneRef,omitempty"`
}

type MuxEvent struct {
	InboxFrom      string `json:"inboxFrom,omitempty"`
	InboxTo        string `json:"inboxTo,omitempty"`
	InboxKind      string `json:"inboxKind,omitempty"`
	InboxRecipient string `json:"inboxRecipient,omitempty"`
	InboxRef       string `json:"inboxRef,omitempty"`
	InboxID        string `json:"inboxId,omitempty"`
	GroupID        string `json:"groupId,omitempty"`
	GroupAlias     string `json:"groupAlias,omitempty"`
	Seq            uint64 `json:"seq"`
	Type           string `json:"type"`
	DaemonID       string `json:"daemonId,omitempty"`
	ResyncRequired bool   `json:"resyncRequired,omitempty"`
	ResyncReason   string `json:"resyncReason,omitempty"`
	TimestampMs    int64  `json:"timestampMs"`
	WorkspaceRef   string `json:"workspaceRef,omitempty"`
	TabRef         string `json:"tabRef,omitempty"`
	PaneRef        string `json:"paneRef,omitempty"`
	PaneUID        string `json:"paneUid,omitempty"`
	WorkspaceID    int    `json:"workspaceId,omitempty"`
	TabID          int    `json:"tabId,omitempty"`
	PaneID         int    `json:"paneId,omitempty"`
	ExitCode       *int   `json:"exitCode,omitempty"`
	Detail         string `json:"detail,omitempty"`
	Text           string `json:"text,omitempty"`
}

type MuxOKResponse struct {
	OK           bool   `json:"ok"`
	Message      string `json:"message,omitempty"`
	WorkspaceRef string `json:"workspaceRef,omitempty"`
	TabRef       string `json:"tabRef,omitempty"`
	PaneRef      string `json:"paneRef,omitempty"`
	PaneUID      string `json:"paneUid,omitempty"`
	WorkspaceID  int    `json:"workspaceId,omitempty"`
	PaneID       int    `json:"paneId,omitempty"`
	TabID        int    `json:"tabId,omitempty"`
}

// PiPolicyInput is separate from the telemetry payload. Only matching
// PreToolUse hooks receive fields explicitly authorized by the Pi user.
type PiPolicyInput struct {
	Fields     map[string]any `json:"fields,omitempty"`
	Incomplete bool           `json:"incomplete,omitempty"`
}

// MuxHookRequest carries an external CLI agent lifecycle event (e.g. Claude Code,
// Codex, Gemini CLI, OpenCode) forwarded via `dodo hook` / `dodo mux hook`.
type MuxHookRequest struct {
	PiPolicy          *PiPolicyInput `json:"piPolicy,omitempty"`
	Target            string         `json:"target,omitempty"`
	TargetFromEnv     bool           `json:"targetFromEnv,omitempty"`
	RequireAgentMatch bool           `json:"requireAgentMatch,omitempty"`
	Agent             string         `json:"agent,omitempty"`
	Event             string         `json:"event"`
	Tool              string         `json:"tool,omitempty"`
	Message           string         `json:"message,omitempty"`
	FilePath          string         `json:"filePath,omitempty"`
	SessionID         string         `json:"sessionId,omitempty"`
	CWD               string         `json:"cwd,omitempty"`
	DeliverInbox      *bool          `json:"deliverInbox,omitempty"`
	AcceptContext     *bool          `json:"acceptContext,omitempty"`
	FromHook          bool           `json:"fromHook,omitempty"`
	Payload           map[string]any `json:"payload,omitempty"`
}

// MuxHookResponse acknowledges an external agent hook event and optionally
// returns a policy decision when configured dodo hooks evaluated the event,
// plus optional targeted unread inbox context for the calling harness.
type MuxHookResponse struct {
	PiPolicyChecked   bool   `json:"piPolicyChecked,omitempty"`
	OK                bool   `json:"ok"`
	WorkspaceID       int    `json:"workspaceId,omitempty"`
	PaneID            int    `json:"paneId,omitempty"`
	Agent             string `json:"agent,omitempty"`
	State             string `json:"state,omitempty"`
	Decision          string `json:"decision,omitempty"` // "allow" | "deny" | "ask"
	Reason            string `json:"reason,omitempty"`
	Feedback          string `json:"feedback,omitempty"`
	InboxID           uint64 `json:"inboxId,omitempty"`
	AdditionalContext string `json:"additionalContext,omitempty"`
}

// MuxInboxRequest operates on Dodo's shared multi-harness inbox.
type MuxInboxRequest struct {
	SkipInvalid       bool     `json:"skipInvalid,omitempty"`
	AllMessages       bool     `json:"allMessages,omitempty"`
	SenderPane        string   `json:"senderPane,omitempty"`
	Action            string   `json:"action"` // "list" | "get" | "send" | "ack" | "unack" | "delete" | "clear" | "path"
	Target            string   `json:"target,omitempty"`
	WorkspaceID       int      `json:"workspaceId,omitempty"`
	AllWorkspaces     bool     `json:"allWorkspaces,omitempty"`
	From              string   `json:"from,omitempty"`
	To                string   `json:"to,omitempty"`
	DirectOnly        bool     `json:"directOnly,omitempty"`
	Kind              string   `json:"kind,omitempty"`
	Event             string   `json:"event,omitempty"`
	Title             string   `json:"title,omitempty"`
	Body              string   `json:"body,omitempty"`
	FilePath          string   `json:"filePath,omitempty"`
	ReplyTo           uint64   `json:"replyTo,omitempty"`
	ReplyToRef        string   `json:"replyToRef,omitempty"`
	Supersedes        uint64   `json:"supersedes,omitempty"`
	SupersedesRef     string   `json:"supersedesRef,omitempty"`
	IncludeSuperseded bool     `json:"includeSuperseded,omitempty"`
	MessageID         uint64   `json:"messageId,omitempty"`
	MessageRef        string   `json:"messageRef,omitempty"`
	Reader            string   `json:"reader,omitempty"`
	UnreadOnly        bool     `json:"unreadOnly,omitempty"`
	SinceID           uint64   `json:"sinceId,omitempty"`
	SinceRef          string   `json:"sinceRef,omitempty"`
	UpToID            uint64   `json:"upToId,omitempty"`
	UpToRef           string   `json:"upToRef,omitempty"`
	IDs               []uint64 `json:"ids,omitempty"`
	MessageRefs       []string `json:"messageRefs,omitempty"`
	Limit             int      `json:"limit,omitempty"`
}

// MuxInboxDeliveryRecord describes the 4-state delivery lifecycle of a message.
type MuxInboxDeliveryRecord struct {
	MessageID uint64    `json:"messageId"`
	DisplayID string    `json:"displayId"`
	State     string    `json:"state"` // "stored" | "scheduled" | "schedule_failed" | "acked" | "completed"
	RunID     string    `json:"runId,omitempty"`
	Target    string    `json:"target,omitempty"`
	Kind      string    `json:"kind,omitempty"`
	LastError string    `json:"lastError,omitempty"`
	Attempts  int       `json:"attempts"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// MuxInboxMessage is the transport wire DTO for a shared inbox message,
// decoupling daemon/client protocol types from internal/inbox storage.
type MuxInboxMessage struct {
	ID               uint64           `json:"id"`
	Code             string           `json:"code,omitempty"`
	Timestamp        time.Time        `json:"timestamp"`
	WorkspaceID      int              `json:"workspaceId,omitempty"`
	Workspace        string           `json:"workspace,omitempty"`
	PaneID           int              `json:"paneId,omitempty"`
	PaneRef          string           `json:"paneRef,omitempty"`
	PaneTag          string           `json:"paneTag,omitempty"`
	ReplyTo          uint64           `json:"replyTo,omitempty"`
	ReplyToCode      string           `json:"replyToCode,omitempty"`
	Supersedes       uint64           `json:"supersedes,omitempty"`
	SupersedesCode   string           `json:"supersedesCode,omitempty"`
	SupersededBy     uint64           `json:"supersededBy,omitempty"`
	SupersededByCode string           `json:"supersededByCode,omitempty"`
	From             string           `json:"from"`
	To               string           `json:"to,omitempty"`
	Kind             string           `json:"kind"`
	Event            string           `json:"event,omitempty"`
	Title            string           `json:"title,omitempty"`
	Body             string           `json:"body,omitempty"`
	FilePath         string           `json:"filePath,omitempty"`
	RecipientName    string           `json:"recipientName,omitempty"`
	RecipientRef     string           `json:"recipientRef,omitempty"`
	InjectedBy       map[string]int64 `json:"injectedBy,omitempty"`
	InjectCount      map[string]int   `json:"injectCount,omitempty"`
	Expired          bool             `json:"expired,omitempty"`
	ExpiredReason    string           `json:"expiredReason,omitempty"`
	RepliedBy        map[string]int64 `json:"repliedBy,omitempty"`
	ReadBy           map[string]int64 `json:"readBy,omitempty"`
}

// DisplayID returns the canonical wire message identifier (Code or legacy M001).
func (m MuxInboxMessage) DisplayID() string {
	if s := strings.TrimSpace(m.Code); s != "" {
		return s
	}
	if m.ID == 0 {
		return ""
	}
	return fmt.Sprintf("M%03d", m.ID)
}

// ReplyDisplayID returns the canonical wire parent message identifier when replying.
func (m MuxInboxMessage) ReplyDisplayID() string {
	if s := strings.TrimSpace(m.ReplyToCode); s != "" {
		return s
	}
	if m.ReplyTo == 0 {
		return ""
	}
	return fmt.Sprintf("M%03d", m.ReplyTo)
}

// MuxInboxResponse returns inbox items, mutation counts, delivery status, or the backing JSONL path.
type MuxInboxResponse struct {
	Skipped    []string                 `json:"skipped,omitempty"`
	Identity   string                   `json:"identity,omitempty"`
	OK         bool                     `json:"ok"`
	Path       string                   `json:"path,omitempty"`
	Message    *MuxInboxMessage         `json:"message,omitempty"`
	Messages   []MuxInboxMessage        `json:"messages,omitempty"`
	Total      int                      `json:"total,omitempty"`
	Truncated  bool                     `json:"truncated,omitempty"`
	Unread     int                      `json:"unread,omitempty"`
	Affected   int                      `json:"affected"`
	Delivery   *MuxInboxDeliveryRecord  `json:"delivery,omitempty"`
	Deliveries []MuxInboxDeliveryRecord `json:"deliveries,omitempty"`
	// Warning flags a send that was stored but will likely not be delivered
	// automatically (e.g. the recipient pane has no Dodo hook reporting).
	Warning string `json:"warning,omitempty"`
}

type MuxScriptInfo struct {
	Name        string            `json:"name"`
	Cmd         string            `json:"cmd"`
	CWD         string            `json:"cwd,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Mode        string            `json:"mode"` // "once" | "service" | "popup"
	Title       string            `json:"title,omitempty"`
	Description string            `json:"description,omitempty"`
	Source      string            `json:"source"` // "config" | "package.json" | "Makefile"
	Trusted     bool              `json:"trusted"`
}

type MuxScriptsRequest struct {
	Workspace         string `json:"workspace,omitempty"`
	IncludeDiscovered *bool  `json:"includeDiscovered,omitempty"`
}

type MuxScriptsResponse struct {
	WorkspaceRef     string          `json:"workspaceRef,omitempty"`
	WorkspaceID      int             `json:"workspaceId"`
	WorkspaceRoot    string          `json:"workspaceRoot"`
	WorkspaceTrusted bool            `json:"workspaceTrusted"`
	Scripts          []MuxScriptInfo `json:"scripts"`
}

type MuxRunScriptRequest struct {
	Workspace         string `json:"workspace,omitempty"`
	Name              string `json:"name"`
	Restart           bool   `json:"restart,omitempty"`
	Popup             bool   `json:"popup,omitempty"`
	InPane            bool   `json:"inPane,omitempty"`
	Wait              bool   `json:"wait,omitempty"`
	TimeoutMs         int    `json:"timeoutMs,omitempty"`
	AllowDiscovered   *bool  `json:"allowDiscovered,omitempty"`
	AllowUntrustedRun bool   `json:"allowUntrustedRun,omitempty"`
}

type MuxRunScriptResponse struct {
	OK           bool          `json:"ok"`
	WorkspaceRef string        `json:"workspaceRef,omitempty"`
	WorkspaceID  int           `json:"workspaceId"`
	PaneRef      string        `json:"paneRef,omitempty"`
	PaneUID      string        `json:"paneUid,omitempty"`
	PaneID       int           `json:"paneId,omitempty"`
	Script       MuxScriptInfo `json:"script"`
	Reused       bool          `json:"reused,omitempty"`
	Popup        bool          `json:"popup,omitempty"`
	ExitCode     *int          `json:"exitCode,omitempty"`
	Output       string        `json:"output,omitempty"`
	ElapsedMs    int64         `json:"elapsedMs,omitempty"`
}

type MuxPortInfo struct {
	WorkspaceRef   string `json:"workspaceRef,omitempty"`
	WorkspaceID    int    `json:"workspaceId"`
	WorkspaceTitle string `json:"workspaceTitle,omitempty"`
	PaneRef        string `json:"paneRef,omitempty"`
	PaneUID        string `json:"paneUid,omitempty"`
	PaneID         int    `json:"paneId"`
	PaneTitle      string `json:"paneTitle,omitempty"`
	Proto          string `json:"proto"` // "tcp" | "tcp6"
	Address        string `json:"address"`
	Port           int    `json:"port"`
	PID            int    `json:"pid"`
	Process        string `json:"process,omitempty"`
	URL            string `json:"url,omitempty"`
}

type MuxPortsRequest struct {
	Workspace string `json:"workspace,omitempty"`
}

type MuxPortsResponse struct {
	DaemonID string        `json:"daemonId,omitempty"`
	Root     string        `json:"root,omitempty"`
	Ports    []MuxPortInfo `json:"ports"`
}

type MuxWorkspacePSInfo struct {
	DaemonID           string        `json:"daemonId,omitempty"`
	Ref                string        `json:"ref"`
	UID                string        `json:"uid,omitempty"`
	ID                 int           `json:"id"`
	Title              string        `json:"title"`
	Active             bool          `json:"active"`
	Worktree           bool          `json:"worktree,omitempty"`
	Root               string        `json:"root"`
	Branch             string        `json:"branch,omitempty"`
	BaseBranch         string        `json:"baseBranch,omitempty"`
	Dirty              bool          `json:"dirty,omitempty"`
	DirtyFiles         int           `json:"dirtyFiles,omitempty"`
	Ahead              int           `json:"ahead,omitempty"`
	Behind             int           `json:"behind,omitempty"`
	MergeConflicts     bool          `json:"mergeConflicts,omitempty"`
	PendingReviews     int           `json:"pendingReviews,omitempty"`
	AgentState         string        `json:"agentState"` // "blocked" | "error" | "running" | "idle"
	ActiveAgents       int           `json:"activeAgents,omitempty"`
	RunningAgents      int           `json:"runningAgents,omitempty"`
	PendingPermissions int           `json:"pendingPermissions,omitempty"`
	BlockedPaneRef     string        `json:"blockedPaneRef,omitempty"`
	BlockSource        string        `json:"blockSource,omitempty"`
	BlockSummary       string        `json:"blockSummary,omitempty"`
	SetupState         string        `json:"setupState,omitempty"`
	TabCount           int           `json:"tabCount"`
	PaneCount          int           `json:"paneCount"`
	Ports              []MuxPortInfo `json:"ports,omitempty"`
	LastActivityMs     int64         `json:"lastActivityMs,omitempty"`
}

type MuxPSRequest struct {
	Workspace    string `json:"workspace,omitempty"`
	IncludePorts *bool  `json:"includePorts,omitempty"`
	NoCache      bool   `json:"noCache,omitempty"`
}

type MuxPSResponse struct {
	DaemonID   string               `json:"daemonId,omitempty"`
	Root       string               `json:"root"`
	Workspaces []MuxWorkspacePSInfo `json:"workspaces"`
}
