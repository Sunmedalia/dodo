package daemon

import (
	"encoding/json"

	"dodo/internal/appport"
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

type MuxZoomResponse = appport.ZoomPaneResult

type MuxResizeRequest struct {
	Target   string  `json:"target,omitempty"`
	ClientID string  `json:"clientId,omitempty"`
	Dir      string  `json:"dir,omitempty"` // "left" | "right" | "up" | "down"
	Step     float64 `json:"step,omitempty"`
	Cols     int     `json:"cols,omitempty"`
	Rows     int     `json:"rows,omitempty"`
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

type MuxNewTabRequest = appport.NewTabRequest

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

type MuxApproveRequest = appport.ApprovalDecision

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

// Agent control metadata aliases keep daemon callers source-compatible while
// canonical pure-stdlib definitions live in dodo/internal/appport.
type (
	MuxAgentCapabilities   = appport.AgentCapabilities
	MuxAgentSessionSummary = appport.AgentSessionSummary
	MuxAgentRewindPoint    = appport.RewindPointInfo
)

type MuxAgentRequest struct {
	Target        string                       `json:"target,omitempty"`
	Op            string                       `json:"op"` // "cancel" | "mode" | "model" | "switch" | "queue" | "clear" | "compact" | "rewind" | "resume" | "capabilities" | "list_sessions" | "list_rewinds" | "effort" | "verify" | "run_mode" | "search_sessions" | "slash_commands" | "mcp_status" | "mcp_reconnect"
	Value         string                       `json:"value,omitempty"`
	ProviderID    string                       `json:"providerId,omitempty"`
	FollowUp      bool                         `json:"followUp,omitempty"`
	RestoreFiles  *bool                        `json:"restoreFiles,omitempty"`
	RunMode       *appport.AgentRunModeRequest `json:"runMode,omitempty"`
	AllWorkspaces bool                         `json:"allWorkspaces,omitempty"`
	Limit         int                          `json:"limit,omitempty"`
}

type MuxAgentResponse struct {
	OK            bool                            `json:"ok"`
	WorkspaceID   int                             `json:"workspaceId"`
	PaneID        int                             `json:"paneId"`
	Op            string                          `json:"op"`
	Message       string                          `json:"message,omitempty"`
	Mode          string                          `json:"mode,omitempty"`
	Model         string                          `json:"model,omitempty"`
	AgentID       string                          `json:"agentId,omitempty"`
	Capabilities  *MuxAgentCapabilities           `json:"capabilities,omitempty"`
	Sessions      []MuxAgentSessionSummary        `json:"sessions,omitempty"`
	RewindPoints  []MuxAgentRewindPoint           `json:"rewindPoints,omitempty"`
	SearchHits    []appport.AgentSessionSearchHit `json:"searchHits,omitempty"`
	SlashCommands []appport.SlashCommandInfo      `json:"slashCommands,omitempty"`
	MCPServers    []appport.MCPServerStatusInfo   `json:"mcpServers,omitempty"`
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

// Session and layout schema aliases keep external daemon callers source-compatible
// while the canonical pure-stdlib definitions live in dodo/internal/appport.
type (
	MuxTerminalTabSpec = appport.MuxTerminalTabSpec
	MuxLayoutNodeSpec  = appport.MuxLayoutNodeSpec
	MuxHiddenPaneSpec  = appport.MuxHiddenPaneSpec
	MuxTabLayoutSpec   = appport.MuxTabLayoutSpec
	MuxLayoutSpec      = appport.MuxLayoutSpec
	WorkbenchSnapshot  = appport.WorkbenchSnapshot
)

type MuxSessionSnapshotRequest struct {
	Path  string `json:"path,omitempty"`
	Force bool   `json:"force,omitempty"`
}

// Session restore wire DTO aliases keep daemon callers source-compatible while
// canonical pure-stdlib definitions live in dodo/internal/appport.
type (
	MuxRestoreReportItem      = appport.RestoreReportItem
	MuxRestoreReport          = appport.RestoreReport
	MuxRestoreStatusResponse  = appport.RestoreStatus
	MuxSessionDisposeResponse = appport.SessionDisposeResult
)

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

type MuxSessionDisposeRequest struct {
	Action string `json:"action"` // "keep" | "resume_autosave" | "backup_and_clear"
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
	Tab    string `json:"tab,omitempty"`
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
	Kind             string   `json:"kind"` // "events" | "follow" | "terminal" | "agent"
	Target           string   `json:"target,omitempty"`
	ClientID         string   `json:"clientId,omitempty"`
	Types            []string `json:"types,omitempty"`
	Replay           bool     `json:"replay,omitempty"`
	SinceSeq         uint64   `json:"sinceSeq,omitempty"`
	SinceRevision    uint64   `json:"sinceRevision,omitempty"`
	ExpectedDaemonID string   `json:"expectedDaemonId,omitempty"`
	NoFollow         bool     `json:"noFollow,omitempty"`
	Limit            int      `json:"limit,omitempty"`
	ANSI             bool     `json:"ansi,omitempty"`
	ScrollbackLines  int      `json:"scrollbackLines,omitempty"`
	IncludeSnapshot  bool     `json:"includeSnapshot,omitempty"`
	Width            int      `json:"w,omitempty"`
	Height           int      `json:"h,omitempty"`
	MaxFPS           int      `json:"maxFps,omitempty"`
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
