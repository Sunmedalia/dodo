package appport

import (
	"context"
	"time"
)

// --- Shared Inbox Port Models ---

// InboxMessage is the immutable, transport-agnostic view of one shared inbox entry.
type InboxMessage struct {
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
	Expired          bool             `json:"expired,omitempty"`
	ExpiredReason    string           `json:"expiredReason,omitempty"`
	ReadBy           map[string]int64 `json:"readBy,omitempty"`
}

// InboxDeliveryRecord reports the 4-state delivery tracking record for an inbox message.
type InboxDeliveryRecord struct {
	MessageID uint64    `json:"messageId"`
	DisplayID string    `json:"displayId"`
	State     string    `json:"state"`
	RunID     string    `json:"runId,omitempty"`
	Target    string    `json:"target,omitempty"`
	Kind      string    `json:"kind,omitempty"`
	LastError string    `json:"lastError,omitempty"`
	Attempts  int       `json:"attempts"`
	UpdatedAt time.Time `json:"updatedAt"`
}

// InboxListRequest queries shared inbox messages.
type InboxListRequest struct {
	Target            string `json:"target,omitempty"`
	WorkspaceID       int    `json:"workspaceId,omitempty"`
	AllWorkspaces     bool   `json:"allWorkspaces,omitempty"`
	From              string `json:"from,omitempty"`
	To                string `json:"to,omitempty"`
	DirectOnly        bool   `json:"directOnly,omitempty"`
	Kind              string `json:"kind,omitempty"`
	Reader            string `json:"reader,omitempty"`
	UnreadOnly        bool   `json:"unreadOnly,omitempty"`
	IncludeSuperseded bool   `json:"includeSuperseded,omitempty"`
	SinceID           uint64 `json:"sinceId,omitempty"`
	SinceRef          string `json:"sinceRef,omitempty"`
	Limit             int    `json:"limit,omitempty"`
}

// InboxListResult returns matching inbox messages and counts.
type InboxListResult struct {
	Path      string         `json:"path,omitempty"`
	Messages  []InboxMessage `json:"messages"`
	Total     int            `json:"total"`
	Truncated bool           `json:"truncated,omitempty"`
	Unread    int            `json:"unread"`
}

// InboxSendRequest posts a new shared inbox message.
type InboxSendRequest struct {
	SenderPane    string `json:"senderPane,omitempty"`
	Target        string `json:"target,omitempty"`
	WorkspaceID   int    `json:"workspaceId,omitempty"`
	From          string `json:"from,omitempty"`
	To            string `json:"to,omitempty"`
	Kind          string `json:"kind,omitempty"`
	Event         string `json:"event,omitempty"`
	Title         string `json:"title,omitempty"`
	Body          string `json:"body,omitempty"`
	FilePath      string `json:"filePath,omitempty"`
	ReplyTo       uint64 `json:"replyTo,omitempty"`
	ReplyToRef    string `json:"replyToRef,omitempty"`
	Supersedes    uint64 `json:"supersedes,omitempty"`
	SupersedesRef string `json:"supersedesRef,omitempty"`
}

// InboxMessageResult returns one inbox message with optional delivery metadata.
type InboxMessageResult struct {
	Path     string               `json:"path,omitempty"`
	Message  *InboxMessage        `json:"message,omitempty"`
	Delivery *InboxDeliveryRecord `json:"delivery,omitempty"`
	Warning  string               `json:"warning,omitempty"`
}

// InboxAckRequest marks inbox messages read or unread.
type InboxAckRequest struct {
	Unread      bool     `json:"unread,omitempty"`
	AllMessages bool     `json:"allMessages,omitempty"`
	SenderPane  string   `json:"senderPane,omitempty"`
	Target      string   `json:"target,omitempty"`
	WorkspaceID int      `json:"workspaceId,omitempty"`
	Reader      string   `json:"reader,omitempty"`
	UpToID      uint64   `json:"upToId,omitempty"`
	UpToRef     string   `json:"upToRef,omitempty"`
	IDs         []uint64 `json:"ids,omitempty"`
	MessageRefs []string `json:"messageRefs,omitempty"`
}

// InboxDeleteRequest deletes inbox messages by ID/ref.
type InboxDeleteRequest struct {
	SkipInvalid bool     `json:"skipInvalid,omitempty"`
	IDs         []uint64 `json:"ids,omitempty"`
	MessageRefs []string `json:"messageRefs,omitempty"`
}

// InboxMutationResult reports inbox mutation counts and skipped refs.
type InboxMutationResult struct {
	Path     string   `json:"path,omitempty"`
	Identity string   `json:"identity,omitempty"`
	Affected int      `json:"affected"`
	Unread   int      `json:"unread,omitempty"`
	Skipped  []string `json:"skipped,omitempty"`
}

// InboxDeliveryResult returns delivery tracking metadata for one inbox message.
type InboxDeliveryResult struct {
	Path     string               `json:"path,omitempty"`
	Delivery *InboxDeliveryRecord `json:"delivery,omitempty"`
	Affected int                  `json:"affected,omitempty"`
}

// InboxPendingRetriesResult returns pending schedule-notification retries and inbox path.
type InboxPendingRetriesResult struct {
	Path       string                `json:"path,omitempty"`
	Deliveries []InboxDeliveryRecord `json:"deliveries"`
}

// InboxPort operates on Dodo's shared multi-harness inbox without importing internal/inbox.
type InboxPort interface {
	ListInbox(ctx context.Context, req InboxListRequest) (InboxListResult, error)
	GetInboxMessage(ctx context.Context, id uint64, ref string) (InboxMessageResult, error)
	SendInboxMessage(ctx context.Context, req InboxSendRequest) (InboxMessageResult, error)
	AckInbox(ctx context.Context, req InboxAckRequest) (InboxMutationResult, error)
	DeleteInbox(ctx context.Context, req InboxDeleteRequest) (InboxMutationResult, error)
	ClearInbox(ctx context.Context, workspaceID int, allWorkspaces bool) (InboxMutationResult, error)
	InboxPath(ctx context.Context) (string, error)
	InboxDelivery(ctx context.Context, id uint64, ref string) (InboxDeliveryResult, error)
	PendingInboxRetries(ctx context.Context) (InboxPendingRetriesResult, error)
	RetryInboxSchedule(ctx context.Context, id uint64, ref string) (InboxDeliveryResult, error)
	CompleteInboxDelivery(ctx context.Context, id uint64, ref string) (InboxDeliveryResult, error)
}

// --- Multi-Agent Group Port Models ---

// GroupSummary describes one multi-agent group channel.
type GroupSummary struct {
	ID          string              `json:"id"`
	Name        string              `json:"name"`
	Topic       string              `json:"topic,omitempty"`
	WorkspaceID int                 `json:"workspaceId,omitempty"`
	Policy      GroupPolicy         `json:"policy"`
	LoopGuard   GroupLoopGuardState `json:"loopGuard"`
	Archived    bool                `json:"archived,omitempty"`
	MemberCount int                 `json:"memberCount,omitempty"`
	MsgCount    int                 `json:"msgCount,omitempty"`
	CreatedAt   time.Time           `json:"createdAt"`
	UpdatedAt   time.Time           `json:"updatedAt"`
}

// GroupMemberSummary describes one member in a multi-agent group.
type GroupMemberSummary struct {
	ID               string    `json:"id"`
	GroupID          string    `json:"groupId"`
	Alias            string    `json:"alias"`
	AgentID          string    `json:"agentId"`
	DisplayName      string    `json:"displayName"`
	Role             string    `json:"role,omitempty"`
	Source           string    `json:"source,omitempty"`
	PaneUID          string    `json:"paneUid,omitempty"`
	PaneRef          string    `json:"paneRef,omitempty"`
	WorkspaceUID     string    `json:"workspaceUid,omitempty"`
	WorktreeMode     string    `json:"worktreeMode,omitempty"`
	ManagedHidden    bool      `json:"managedHidden,omitempty"`
	ProviderOverride string    `json:"providerOverride,omitempty"`
	ModelOverride    string    `json:"modelOverride,omitempty"`
	PrivilegeMode    string    `json:"privilegeMode,omitempty"`
	ReasoningEffort  string    `json:"reasoningEffort,omitempty"`
	SkipHistory      bool      `json:"skipHistory,omitempty"`
	LastSeenSeq      int64     `json:"lastSeenSeq,omitempty"`
	JoinedAt         time.Time `json:"joinedAt,omitempty"`
	LaunchWarning    string    `json:"launchWarning,omitempty"`
	SessionResumed   bool      `json:"sessionResumed,omitempty"`
	EffectiveModel   string    `json:"effectiveModel,omitempty"`
	EffectiveEffort  string    `json:"effectiveEffort,omitempty"`
	Hidden           bool      `json:"hidden,omitempty"`
	Status           string    `json:"status,omitempty"`
	Tool             string    `json:"tool,omitempty"`
	InputTokens      int       `json:"inputTokens,omitempty"`
	OutputTokens     int       `json:"outputTokens,omitempty"`
	Hooked           bool      `json:"hooked,omitempty"`
	Admin            bool      `json:"admin,omitempty"`
}

// GroupMessageSummary describes one message in a group's timeline.
type GroupMessageSummary struct {
	Seq           int64          `json:"seq"`
	GroupSeq      int64          `json:"groupSeq"`
	RoundSeq      int64          `json:"roundSeq,omitempty"`
	Code          string         `json:"code"`
	GroupID       string         `json:"groupId"`
	Intent        string         `json:"intent,omitempty"`
	SenderType    string         `json:"senderType"`
	SenderAlias   string         `json:"senderAlias"`
	SenderAgentID string         `json:"senderAgentId,omitempty"`
	SenderPaneUID string         `json:"senderPaneUid,omitempty"`
	ReplyToSeq    int64          `json:"replyToSeq,omitempty"`
	ReplyToCode   string         `json:"replyToCode,omitempty"`
	Mentions      []string       `json:"mentions,omitempty"`
	Attachments   []GroupFileRef `json:"attachments,omitempty"`
	Body          string         `json:"body"`
	CaptureSource string         `json:"captureSource,omitempty"`
	HopDepth      int            `json:"hopDepth,omitempty"`
	CreatedAt     time.Time      `json:"createdAt"`
}

// GroupListResult lists project groups.
type GroupListResult struct {
	Groups []GroupSummary `json:"groups"`
}

// GroupDetailResult returns a group's metadata, members, active dispatches, and recent messages.
type GroupDetailResult struct {
	Group      GroupSummary          `json:"group"`
	Members    []GroupMemberSummary  `json:"members,omitempty"`
	Dispatches []GroupDispatch       `json:"dispatches,omitempty"`
	Messages   []GroupMessageSummary `json:"messages,omitempty"`
	HasMore    bool                  `json:"hasMore,omitempty"`
}

// GroupCreateRequest creates a new group channel (optionally from a preset or policy).
type GroupCreateRequest struct {
	Name        string            `json:"name"`
	Topic       string            `json:"topic,omitempty"`
	Preset      string            `json:"preset,omitempty"`
	WorkspaceID int               `json:"workspaceId,omitempty"`
	Policy      *GroupPolicy      `json:"policy,omitempty"`
	PolicyPatch *GroupPolicyPatch `json:"policyPatch,omitempty"`
}

// GroupPostRequest posts a message into a group.
type GroupPostRequest struct {
	Group           string   `json:"group"`
	Body            string   `json:"body"`
	ReplyTo         string   `json:"replyTo,omitempty"`
	Targets         []string `json:"targets,omitempty"`
	Discuss         bool     `json:"discuss,omitempty"`
	Any             bool     `json:"any,omitempty"`
	HandoffTo       []string `json:"handoffTo,omitempty"`
	HandoffExplicit bool     `json:"handoffExplicit,omitempty"`
	ReportBack      *bool    `json:"reportBack,omitempty"`
}

// GroupPostResult reports the posted group message, updated group state, dispatches, and routing feedback.
type GroupPostResult struct {
	Group           *GroupSummary        `json:"group,omitempty"`
	Message         *GroupMessageSummary `json:"message,omitempty"`
	NoticeMessage   *GroupMessageSummary `json:"noticeMessage,omitempty"`
	Dispatches      []GroupDispatch      `json:"dispatches,omitempty"`
	LoopPaused      bool                 `json:"loopPaused,omitempty"`
	PauseReason     string               `json:"pauseReason,omitempty"`
	Warning         string               `json:"warning,omitempty"`
	UnknownMentions []string             `json:"unknownMentions,omitempty"`
	BatchID         string               `json:"batchId,omitempty"`
	Wave            int                  `json:"wave,omitempty"`
}

// GroupPort queries and interacts with multi-agent group channels without importing SQLite/internal/group.
type GroupPort interface {
	ListGroups(ctx context.Context, includeArchived bool) (GroupListResult, error)
	GetGroup(ctx context.Context, groupRef string, limit int) (GroupDetailResult, error)
	CreateGroup(ctx context.Context, req GroupCreateRequest) (GroupSummary, error)
	PostGroupMessage(ctx context.Context, req GroupPostRequest) (GroupPostResult, error)
	StopGroup(ctx context.Context, groupRef string) (int, error)
	ClearGroup(ctx context.Context, groupRef string) (int, error)
}

// --- Scripts & Ports Models ---

// ScriptInfo describes one runnable workspace script.
type ScriptInfo struct {
	Name        string            `json:"name"`
	Cmd         string            `json:"cmd"`
	CWD         string            `json:"cwd,omitempty"`
	Env         map[string]string `json:"env,omitempty"`
	Mode        string            `json:"mode"`
	Title       string            `json:"title,omitempty"`
	Description string            `json:"description,omitempty"`
	Source      string            `json:"source"`
	Trusted     bool              `json:"trusted"`
}

// ScriptsListResult returns discovered and configured workspace scripts.
type ScriptsListResult struct {
	WorkspaceRef     string       `json:"workspaceRef,omitempty"`
	WorkspaceID      int          `json:"workspaceId"`
	WorkspaceRoot    string       `json:"workspaceRoot"`
	WorkspaceTrusted bool         `json:"workspaceTrusted"`
	Scripts          []ScriptInfo `json:"scripts"`
}

// RunScriptRequest launches a workspace script.
type RunScriptRequest struct {
	Workspace         string `json:"workspace,omitempty"`
	Name              string `json:"name"`
	Restart           bool   `json:"restart,omitempty"`
	Popup             bool   `json:"popup,omitempty"`
	InPane            bool   `json:"inPane,omitempty"`
	Wait              bool   `json:"wait,omitempty"`
	TimeoutMs         int    `json:"timeoutMs,omitempty"`
	AllowUntrustedRun bool   `json:"allowUntrustedRun,omitempty"`
}

// RunScriptResult reports the result of launching a workspace script.
type RunScriptResult struct {
	OK           bool       `json:"ok"`
	WorkspaceRef string     `json:"workspaceRef,omitempty"`
	WorkspaceID  int        `json:"workspaceId"`
	PaneRef      string     `json:"paneRef,omitempty"`
	PaneUID      string     `json:"paneUid,omitempty"`
	PaneID       int        `json:"paneId,omitempty"`
	Script       ScriptInfo `json:"script"`
	Reused       bool       `json:"reused,omitempty"`
	Popup        bool       `json:"popup,omitempty"`
	ExitCode     *int       `json:"exitCode,omitempty"`
	Output       string     `json:"output,omitempty"`
	ElapsedMs    int64      `json:"elapsedMs,omitempty"`
}

// PortInfo describes one listening TCP port associated with a workspace pane.
type PortInfo struct {
	WorkspaceRef   string `json:"workspaceRef,omitempty"`
	WorkspaceID    int    `json:"workspaceId"`
	WorkspaceTitle string `json:"workspaceTitle,omitempty"`
	PaneRef        string `json:"paneRef,omitempty"`
	PaneUID        string `json:"paneUid,omitempty"`
	PaneID         int    `json:"paneId"`
	PaneTitle      string `json:"paneTitle,omitempty"`
	Proto          string `json:"proto"`
	Address        string `json:"address"`
	Port           int    `json:"port"`
	PID            int    `json:"pid"`
	Process        string `json:"process,omitempty"`
	URL            string `json:"url,omitempty"`
}

// PortsListResult lists listening ports for a workspace or daemon.
type PortsListResult struct {
	DaemonID string     `json:"daemonId,omitempty"`
	Root     string     `json:"root,omitempty"`
	Ports    []PortInfo `json:"ports"`
}

// ScriptsPort inspects and runs workspace scripts and listening ports.
type ScriptsPort interface {
	ListScripts(ctx context.Context, workspace string) (ScriptsListResult, error)
	RunScript(ctx context.Context, req RunScriptRequest) (RunScriptResult, error)
	ListPorts(ctx context.Context, workspace string) (PortsListResult, error)
}
