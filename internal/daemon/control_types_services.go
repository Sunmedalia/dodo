package daemon

import (
	"fmt"
	"strings"
	"time"
)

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
