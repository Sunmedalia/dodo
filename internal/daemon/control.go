package daemon

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"time"

	"dodo/internal/appport"
)

const (
	ActionMuxList            = "mux.list"
	ActionMuxCapture         = "mux.capture"
	ActionMuxSend            = "mux.send"
	ActionMuxWait            = "mux.wait"
	ActionMuxExec            = "mux.exec"
	ActionMuxSplit           = "mux.split"
	ActionMuxNewWorkspace    = "mux.new_workspace"
	ActionMuxFocus           = "mux.focus"
	ActionMuxZoom            = "mux.zoom"
	ActionMuxResize          = "mux.resize"
	ActionMuxLayout          = "mux.layout"
	ActionMuxKillPane        = "mux.kill_pane"
	ActionMuxKillWorkspace   = "mux.kill_workspace"
	ActionMuxHide            = "mux.hide"
	ActionMuxShow            = "mux.show"
	ActionMuxToggle          = "mux.toggle"
	ActionMuxNewTab          = "mux.new_tab"
	ActionMuxListTabs        = "mux.list_tabs"
	ActionMuxSwitchTab       = "mux.switch_tab"
	ActionMuxRenameTab       = "mux.rename_tab"
	ActionMuxKillTab         = "mux.kill_tab"
	ActionMuxRenameWorkspace = "mux.rename_workspace"
	ActionMuxRenamePane      = "mux.rename_pane"
	ActionMuxRespawnPane     = "mux.respawn_pane"
	ActionMuxSwapPane        = "mux.swap_pane"
	ActionMuxPermissions     = "mux.permissions"
	ActionMuxApprove         = "mux.approve"
	ActionMuxAgent           = "mux.agent"
	ActionMuxOpen            = "mux.open"
	ActionMuxDumpLayout      = "mux.dump_layout"
	ActionMuxApplyLayout     = "mux.apply_layout"
	ActionMuxBatch           = "mux.batch"
	ActionMuxHook            = "mux.hook"
	ActionMuxInbox           = "mux.inbox"
	ActionMuxGroup           = "mux.group"
	ActionMuxSaveSession     = "mux.save_session"
	ActionMuxRestoreSession  = "mux.restore_session"
	ActionMuxRestoreReport   = "mux.restore_report"
	ActionMuxRetryRestore    = "mux.retry_restore"
	ActionMuxSessionDispose  = "mux.session_dispose"
	ActionMuxBalanceLayout   = "mux.balance_layout"
	ActionMuxBreakPane       = "mux.break_pane"
	ActionMuxJoinPane        = "mux.join_pane"
	ActionMuxSyncInput       = "mux.sync_input"
	ActionMuxPopup           = "mux.popup"
	ActionMuxScripts         = "mux.scripts"
	ActionMuxRunScript       = "mux.run_script"
	ActionMuxPrompt          = "mux.prompt"
	ActionMuxPorts           = "mux.ports"
	ActionMuxPS              = "mux.ps"
)

// ControlError is returned by Control handlers and clients to carry a machine
// readable error code (e.g., CodeControlTimeout, CodeControlNotFound).
type ControlError struct {
	Code    string
	Message string
	Payload json.RawMessage
}

func (e *ControlError) Error() string {
	if e == nil {
		return ""
	}
	if e.Message != "" {
		return e.Message
	}
	return e.Code
}

// ControlCode returns the wire error code and human message so transport-agnostic
// error mappers (such as appport.MapControlError) can translate ControlError
// without importing internal/daemon.
func (e *ControlError) ControlCode() (code, message string, ok bool) {
	if e == nil {
		return "", "", false
	}
	return e.Code, e.Message, true
}

type MuxAgentBadge struct {
	Completed bool   `json:"completed,omitempty"`
	ID        string `json:"id"`
	Name      string `json:"name"`
	Running   bool   `json:"running,omitempty"`
}

type MuxCursorInfo struct {
	X       int  `json:"x"`
	Y       int  `json:"y"`
	Visible bool `json:"visible"`
}

type MuxPaneInfo struct {
	Ref                string         `json:"ref,omitempty"`          // canonical scoped stable handle, e.g. "w1:t1:p2"
	UID                string         `json:"uid,omitempty"`          // opaque persistent pane UID, e.g. "pn_9f2a8c1b"
	WorkspaceRef       string         `json:"workspaceRef,omitempty"` // canonical workspace handle, e.g. "w1"
	TabRef             string         `json:"tabRef,omitempty"`       // canonical tab handle, e.g. "w1:t1"
	PaneID             int            `json:"paneId"`
	WorkspaceID        int            `json:"workspaceId"`
	WorkspaceTitle     string         `json:"workspaceTitle"`
	TabID              int            `json:"tabId,omitempty"`
	TabIndex           int            `json:"tabIndex,omitempty"`
	TabTitle           string         `json:"tabTitle,omitempty"`
	Kind               string         `json:"kind"` // "agent" | "terminal" | "files" | "diff" | "config" | "inbox" | "group"
	GroupID            string         `json:"groupId,omitempty"`
	OwnerGroupID       string         `json:"ownerGroupId,omitempty"`
	Title              string         `json:"title"`
	Focused            bool           `json:"focused"`
	Zoomed             bool           `json:"zoomed,omitempty"`
	Collapsed          bool           `json:"collapsed,omitempty"`
	Width              int            `json:"width"`
	Height             int            `json:"height"`
	CWD                string         `json:"cwd,omitempty"`
	Branch             string         `json:"branch,omitempty"`
	Worktree           bool           `json:"worktree,omitempty"`
	Foreground         string         `json:"foreground,omitempty"`
	DetectedAgent      *MuxAgentBadge `json:"detectedAgent,omitempty"`
	Idle               *bool          `json:"idle,omitempty"`
	AltScreen          bool           `json:"altScreen,omitempty"`
	Exited             bool           `json:"exited,omitempty"`
	ExitCode           int            `json:"exitCode,omitempty"`
	ExitErr            string         `json:"exitErr,omitempty"`
	FeedSeq            uint64         `json:"feedSeq,omitempty"`
	ShellState         string         `json:"shellState,omitempty"`
	LastExitCode       *int           `json:"lastExitCode,omitempty"`
	AgentID            string         `json:"agentId,omitempty"`
	AgentState         string         `json:"agentState,omitempty"`
	AgentTurnActive    bool           `json:"agentTurnActive,omitempty"`
	PendingPermissions int            `json:"pendingPermissions,omitempty"`
	ExternalAgent      string         `json:"externalAgent,omitempty"`
	ExternalAgentState string         `json:"externalAgentState,omitempty"`
	ExternalAgentTool  string         `json:"externalAgentTool,omitempty"`
	ExternalAgentMsg   string         `json:"externalAgentMessage,omitempty"`
	// ExternalAgentStale is true when the cached hook state is contradicted by
	// the live terminal (shell prompt, exited, or another foreground program);
	// the unified State then ignores ExternalAgentState, matching `mux wait`.
	ExternalAgentStale bool                      `json:"externalAgentStale,omitempty"`
	State              string                    `json:"state,omitempty"` // unified pane state: "idle" | "busy" | "running" | "completed" | "blocked" | "error" | "exited"
	Blocked            bool                      `json:"blocked,omitempty"`
	BlockSource        string                    `json:"blockSource,omitempty"` // "native" | "hook" | "screen"
	BlockKind          string                    `json:"blockKind,omitempty"`   // "permission" | "confirm" | "question" | "input"
	BlockSummary       string                    `json:"blockSummary,omitempty"`
	ActiveTermTab      int                       `json:"activeTermTab,omitempty"`
	TermTabs           []appport.TerminalTabInfo `json:"termTabs,omitempty"`
}

type MuxTabInfo struct {
	Ref           string             `json:"ref,omitempty"`           // canonical scoped tab handle, e.g. "w1:t2"
	UID           string             `json:"uid,omitempty"`           // opaque persistent tab UID, e.g. "tb_3d7e10a4"
	WorkspaceRef  string             `json:"workspaceRef,omitempty"`  // canonical workspace handle, e.g. "w1"
	ActivePaneRef string             `json:"activePaneRef,omitempty"` // canonical active pane handle, e.g. "w1:t2:p5"
	ID            int                `json:"id"`
	WorkspaceID   int                `json:"workspaceId"`
	Index         int                `json:"index"`
	Title         string             `json:"title"`
	Active        bool               `json:"active"`
	SyncInput     bool               `json:"syncInput,omitempty"`
	ActivePaneID  int                `json:"activePaneId"`
	ZoomedPaneID  int                `json:"zoomedPaneId,omitempty"`
	PaneCount     int                `json:"paneCount"`
	HiddenCount   int                `json:"hiddenCount,omitempty"`
	Layout        *MuxLayoutNodeSpec `json:"layout,omitempty"`
}

type MuxWorkspaceInfo struct {
	Ref            string               `json:"ref,omitempty"` // canonical workspace handle, e.g. "w1"
	UID            string               `json:"uid,omitempty"` // opaque persistent workspace UID, e.g. "ws_a1b2c3d4"
	ID             int                  `json:"id"`
	Title          string               `json:"title"`
	Active         bool                 `json:"active"`
	Worktree       bool                 `json:"worktree,omitempty"`
	WorkRoot       string               `json:"workRoot,omitempty"`
	Branch         string               `json:"branch,omitempty"`
	SetupState     string               `json:"setupState,omitempty"`   // "" | "running" | "ok" | "failed" | "skipped_untrusted"
	SetupMessage   string               `json:"setupMessage,omitempty"` // human summary of last copy/setup outcome
	CopiedFiles    []string             `json:"copiedFiles,omitempty"`  // relative paths copied into the worktree
	ActiveTabID    int                  `json:"activeTabId,omitempty"`
	ActivePaneID   int                  `json:"activePaneId"`
	ZoomedPaneID   int                  `json:"zoomedPaneId,omitempty"`
	PendingReviews int                  `json:"pendingReviews,omitempty"`
	Floating       *MuxFloatingPaneInfo `json:"floating,omitempty"`
	Tabs           []MuxTabInfo         `json:"tabs,omitempty"`
	Panes          []MuxPaneInfo        `json:"panes"`
}

type MuxListRequest struct {
	Workspace string `json:"workspace,omitempty"`
	Kind      string `json:"kind,omitempty"`
}

type MuxListResponse struct {
	DaemonID           string             `json:"daemonId,omitempty"`
	Root               string             `json:"root"`
	AttachedClients    int                `json:"attachedClients,omitempty"`
	ActiveWSID         int                `json:"activeWorkspaceId"`
	ActivePaneID       int                `json:"activePaneId"`
	EventSeq           uint64             `json:"eventSeq,omitempty"`
	StructuralRevision uint64             `json:"structuralRevision,omitempty"`
	Workspaces         []MuxWorkspaceInfo `json:"workspaces"`
	TotalPanes         int                `json:"totalPanes"`
	TotalTerminals     int                `json:"totalTerminals"`
	TotalAgents        int                `json:"totalAgents"`
}

type MuxCaptureRequest struct {
	Target          string `json:"target,omitempty"`
	ScrollbackLines int    `json:"scrollbackLines,omitempty"`
	LastLines       int    `json:"lastLines,omitempty"`
	ANSI            bool   `json:"ansi,omitempty"`
	Raw             bool   `json:"raw,omitempty"`
	JoinWrapped     bool   `json:"joinWrapped,omitempty"`
	LastCommand     bool   `json:"lastCommand,omitempty"`
	Full            bool   `json:"full,omitempty"`
	SinceHash       string `json:"sinceHash,omitempty"`
	SinceSeq        uint64 `json:"sinceSeq,omitempty"`
}

// Permission wire DTO aliases keep daemon callers source-compatible while
// canonical pure-stdlib definitions live in dodo/internal/appport.
type (
	MuxPermissionOption = appport.PermissionOption
	MuxPermissionInfo   = appport.PermissionItem
)

type MuxAgentToolCallInfo struct {
	ID         string `json:"id,omitempty"`
	Name       string `json:"name,omitempty"`
	Title      string `json:"title,omitempty"`
	Status     string `json:"status,omitempty"`
	DurationMs int64  `json:"durationMs,omitempty"`
}

type MuxAgentCapture struct {
	AgentID           string                 `json:"agentId,omitempty"`
	AgentName         string                 `json:"agentName,omitempty"`
	ProviderID        string                 `json:"providerId,omitempty"`
	Model             string                 `json:"model,omitempty"`
	Mode              string                 `json:"mode,omitempty"`
	State             string                 `json:"state,omitempty"`
	TurnActive        bool                   `json:"turnActive"`
	LastAssistantText string                 `json:"lastAssistantText,omitempty"`
	ToolCalls         []MuxAgentToolCallInfo `json:"toolCalls,omitempty"`
	Permissions       []MuxPermissionInfo    `json:"permissions,omitempty"`
	InputTokens       int                    `json:"inputTokens,omitempty"`
	OutputTokens      int                    `json:"outputTokens,omitempty"`
	CostUSD           float64                `json:"costUsd,omitempty"`
	Verification      string                 `json:"verification,omitempty"`
	LastError         string                 `json:"lastError,omitempty"`
	Queued            []string               `json:"queued,omitempty"`
}

type MuxCaptureResponse struct {
	DaemonID               string           `json:"daemonId,omitempty"`
	WorkspaceRef           string           `json:"workspaceRef,omitempty"`
	TabRef                 string           `json:"tabRef,omitempty"`
	PaneRef                string           `json:"paneRef,omitempty"`
	PaneUID                string           `json:"paneUid,omitempty"`
	WorkspaceID            int              `json:"workspaceId"`
	WorkspaceTitle         string           `json:"workspaceTitle"`
	TabID                  int              `json:"tabId,omitempty"`
	PaneID                 int              `json:"paneId"`
	Kind                   string           `json:"kind"`
	Focused                bool             `json:"focused"`
	Width                  int              `json:"width"`
	Height                 int              `json:"height"`
	Cursor                 *MuxCursorInfo   `json:"cursor,omitempty"`
	AltScreen              bool             `json:"altScreen,omitempty"`
	BracketedPaste         bool             `json:"bracketedPaste,omitempty"`
	CWD                    string           `json:"cwd,omitempty"`
	Title                  string           `json:"title,omitempty"`
	Foreground             string           `json:"foreground,omitempty"`
	DetectedAgent          *MuxAgentBadge   `json:"detectedAgent,omitempty"`
	Idle                   *bool            `json:"idle,omitempty"`
	Exited                 bool             `json:"exited,omitempty"`
	ExitCode               int              `json:"exitCode,omitempty"`
	ScrollbackLen          int              `json:"scrollbackLen,omitempty"`
	FeedSeq                uint64           `json:"feedSeq,omitempty"`
	ShellState             string           `json:"shellState,omitempty"`
	CmdSeq                 uint64           `json:"cmdSeq,omitempty"`
	LastExitCode           *int             `json:"lastExitCode,omitempty"`
	AgentID                string           `json:"agentId,omitempty"`
	AgentState             string           `json:"agentState,omitempty"`
	AgentTurnActive        bool             `json:"agentTurnActive,omitempty"`
	PendingPermissions     int              `json:"pendingPermissions,omitempty"`
	Blocked                bool             `json:"blocked,omitempty"`
	BlockSource            string           `json:"blockSource,omitempty"`
	BlockKind              string           `json:"blockKind,omitempty"`
	BlockSummary           string           `json:"blockSummary,omitempty"`
	ExternalAgent          string           `json:"externalAgent,omitempty"`
	ExternalAgentState     string           `json:"externalAgentState,omitempty"`
	ExternalAgentUpdatedMs int64            `json:"externalAgentUpdatedMs,omitempty"`
	State                  string           `json:"state,omitempty"`
	Agent                  *MuxAgentCapture `json:"agent,omitempty"`
	Hash                   string           `json:"hash"`
	Changed                bool             `json:"changed"`
	Text                   string           `json:"text"`
	Lines                  []string         `json:"lines"`
}

type MuxBlockInfo struct {
	Source       string `json:"source"`         // "native" | "hook" | "screen"
	Kind         string `json:"kind,omitempty"` // "permission" | "confirm" | "question" | "input"
	Summary      string `json:"summary,omitempty"`
	PermissionID string `json:"permissionId,omitempty"`
}

type MuxStallInfo struct {
	SilentMs    int64  `json:"silentMs"`
	LastFeedSeq uint64 `json:"lastFeedSeq,omitempty"`
	Foreground  string `json:"foreground,omitempty"`
}

type MuxWaitRequest struct {
	Target               string `json:"target,omitempty"`
	Match                string `json:"match,omitempty"`
	Idle                 bool   `json:"idle,omitempty"`
	Permission           bool   `json:"permission,omitempty"`
	Blocked              bool   `json:"blocked,omitempty"`
	StallMs              int    `json:"stallMs,omitempty"`
	Error                bool   `json:"error,omitempty"`
	StableMs             int    `json:"stableMs,omitempty"`
	Exit                 bool   `json:"exit,omitempty"`
	ExternalState        string `json:"externalState,omitempty"`      // comma/pipe-separated: idle|completed|turn-end|ready|running|permission|error
	ExternalAgentReady   bool   `json:"externalAgentReady,omitempty"` // wait for hooked external agent in idle/completed state
	PreExternalUpdatedMs int64  `json:"preExternalUpdatedMs,omitempty"`
	IntervalMs           int    `json:"intervalMs,omitempty"`
	TimeoutMs            int    `json:"timeoutMs,omitempty"`
	Capture              bool   `json:"capture,omitempty"`
	ScrollbackLines      int    `json:"scrollbackLines,omitempty"`
	LastLines            int    `json:"lastLines,omitempty"`
	JoinWrapped          bool   `json:"joinWrapped,omitempty"`
	LastCommand          bool   `json:"lastCommand,omitempty"`
	AfterSend            bool   `json:"afterSend,omitempty"`
	WaitForCommand       bool   `json:"waitForCommand,omitempty"`
	PreFeedSeq           uint64 `json:"preFeedSeq,omitempty"`
	PreCmdSeq            uint64 `json:"preCmdSeq,omitempty"`
	PreEventSeq          uint64 `json:"preEventSeq,omitempty"`
	HasPreEventSeq       bool   `json:"hasPreEventSeq,omitempty"`
}

type MuxWaitResponse struct {
	PaneRef            string              `json:"paneRef,omitempty"`
	PaneUID            string              `json:"paneUid,omitempty"`
	WorkspaceRef       string              `json:"workspaceRef,omitempty"`
	PaneID             int                 `json:"paneId"`
	WorkspaceID        int                 `json:"workspaceId"`
	Matched            bool                `json:"matched"`
	State              string              `json:"state,omitempty"` // "completed" | "idle" | "running" | "blocked" | "stalled" | "error" | "exited" | "matched" | "timeout"
	Reason             string              `json:"reason"`          // "match" | "idle" | "stable" | "exit" | "permission" | "blocked" | "stalled" | "error" | "external_state" | "external_agent_ready" | "timeout"
	ExternalAgent      string              `json:"externalAgent,omitempty"`
	ExternalAgentState string              `json:"externalAgentState,omitempty"`
	MatchedLine        string              `json:"matchedLine,omitempty"`
	ErrorMessage       string              `json:"errorMessage,omitempty"`
	BlockInfo          *MuxBlockInfo       `json:"blockInfo,omitempty"`
	StallInfo          *MuxStallInfo       `json:"stallInfo,omitempty"`
	ElapsedMs          int64               `json:"elapsedMs"`
	Capture            *MuxCaptureResponse `json:"capture,omitempty"`
}

type MuxPromptRequest struct {
	Target          string                     `json:"target,omitempty"`
	Prompt          string                     `json:"prompt"`
	FocusPaths      []string                   `json:"focusPaths,omitempty"`
	Attachments     []appport.PromptAttachment `json:"attachments,omitempty"`
	Wait            bool                       `json:"wait,omitempty"`
	TimeoutMs       int                        `json:"timeoutMs,omitempty"`
	StallMs         int                        `json:"stallMs,omitempty"`
	Capture         bool                       `json:"capture,omitempty"`
	ScrollbackLines int                        `json:"scrollbackLines,omitempty"`
	LastLines       int                        `json:"lastLines,omitempty"`
	JoinWrapped     bool                       `json:"joinWrapped,omitempty"`
}

type MuxPromptResponse struct {
	OK           bool                `json:"ok"`
	WorkspaceRef string              `json:"workspaceRef,omitempty"`
	PaneRef      string              `json:"paneRef,omitempty"`
	PaneUID      string              `json:"paneUid,omitempty"`
	WorkspaceID  int                 `json:"workspaceId"`
	PaneID       int                 `json:"paneId"`
	Kind         string              `json:"kind"`            // "agent" | "terminal"
	State        string              `json:"state,omitempty"` // "sent" | "completed" | "blocked" | "stalled" | "error" | "exited" | "timeout"
	ElapsedMs    int64               `json:"elapsedMs,omitempty"`
	BlockInfo    *MuxBlockInfo       `json:"blockInfo,omitempty"`
	StallInfo    *MuxStallInfo       `json:"stallInfo,omitempty"`
	ErrorMessage string              `json:"errorMessage,omitempty"`
	Reply        string              `json:"reply,omitempty"`
	Wait         *MuxWaitResponse    `json:"wait,omitempty"`
	Capture      *MuxCaptureResponse `json:"capture,omitempty"`
}

type MuxSendRequest struct {
	Target            string   `json:"target,omitempty"`
	Args              []string `json:"args,omitempty"`
	Literal           bool     `json:"literal,omitempty"`
	Paste             bool     `json:"paste,omitempty"`
	Enter             bool     `json:"enter,omitempty"`
	DelayMs           int      `json:"delayMs,omitempty"`
	WaitMatch         string   `json:"waitMatch,omitempty"`
	WaitIdle          bool     `json:"waitIdle,omitempty"`
	WaitPermission    bool     `json:"waitPermission,omitempty"`
	WaitExternalState string   `json:"waitExternalState,omitempty"`
	StableMs          int      `json:"stableMs,omitempty"`
	WaitExit          bool     `json:"waitExit,omitempty"`
	TimeoutMs         int      `json:"timeoutMs,omitempty"`
	Capture           bool     `json:"capture,omitempty"`
	ScrollbackLines   int      `json:"scrollbackLines,omitempty"`
	LastLines         int      `json:"lastLines,omitempty"`
	JoinWrapped       bool     `json:"joinWrapped,omitempty"`
	LastCommand       bool     `json:"lastCommand,omitempty"`
}

type MuxSendResponse struct {
	PaneRef      string              `json:"paneRef,omitempty"`
	PaneUID      string              `json:"paneUid,omitempty"`
	WorkspaceRef string              `json:"workspaceRef,omitempty"`
	PaneID       int                 `json:"paneId"`
	WorkspaceID  int                 `json:"workspaceId"`
	Kind         string              `json:"kind"`
	SentActions  int                 `json:"sentActions"`
	EventSeq     uint64              `json:"eventSeq,omitempty"`
	Wait         *MuxWaitResponse    `json:"wait,omitempty"`
	Capture      *MuxCaptureResponse `json:"capture,omitempty"`
}

type MuxExecRequest struct {
	Target    string `json:"target,omitempty"`
	Command   string `json:"command"`
	TimeoutMs int    `json:"timeoutMs,omitempty"`
	Create    bool   `json:"create,omitempty"`
	InPane    bool   `json:"inPane,omitempty"`
}

type MuxExecResponse struct {
	PaneRef      string `json:"paneRef,omitempty"`
	WorkspaceRef string `json:"workspaceRef,omitempty"`
	PaneID       int    `json:"paneId"`
	WorkspaceID  int    `json:"workspaceId"`
	ExitCode     int    `json:"exitCode"`
	Output       string `json:"output"`
	ElapsedMs    int64  `json:"elapsedMs"`
	InPane       bool   `json:"inPane,omitempty"`
}

// Control sends a single ModeControl RPC to a running Dodo daemon socket and
// decodes its JSON response into resp (when resp is non-nil).
func Control(ctx context.Context, sockPath, action string, req any, resp any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var payload json.RawMessage
	if req != nil {
		b, err := json.Marshal(req)
		if err != nil {
			return err
		}
		payload = b
	}
	conn, err := DialEndpoint(ctx, sockPath, 3*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()

	// Cancel blocked read immediately if ctx expires or is canceled.
	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.SetDeadline(time.Now())
		case <-done:
		}
	}()
	defer close(done)

	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	hello := HelloRequest{
		ProtocolVersion: ProtocolVersion,
		Mode:            ModeControl,
		ControlChunks:   action == ActionOrchestrate,
		ControlAction:   action,
		ControlPayload:  payload,
	}
	if err := WriteJSONFrame(conn, FrameHello, hello); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	typ, raw, err := ReadFrame(conn)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if typ != FrameWelcome {
		return fmt.Errorf("unexpected control response frame %d", typ)
	}
	var welcome WelcomeResponse
	if err := DecodeJSONFrame(raw, &welcome); err != nil {
		return err
	}
	if !welcome.OK {
		if welcome.Code != "" {
			return &ControlError{
				Code:    welcome.Code,
				Message: welcome.Error,
				Payload: welcome.ControlResult,
			}
		}
		if welcome.Error != "" {
			return errors.New(welcome.Error)
		}
		return errors.New("daemon control request failed")
	}
	if n := welcome.ControlResultBytes; n != 0 {
		if !hello.ControlChunks || n < 0 || n > maxControlResultBytes || len(welcome.ControlResult) != 0 {
			return errors.New("invalid chunked control response")
		}
		welcome.ControlResult, err = readControlChunks(conn, n)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			return err
		}
	}
	if resp != nil && len(welcome.ControlResult) > 0 {
		if err := json.Unmarshal(welcome.ControlResult, resp); err != nil {
			return err
		}
	}
	return nil
}

// Decode the response only after receiving the entire announced snapshot.
func readControlChunks(r io.Reader, size int) (json.RawMessage, error) {
	result := make(json.RawMessage, 0, size)
	for len(result) < size {
		typ, chunk, err := ReadFrame(r)
		if err != nil {
			return nil, err
		}
		if typ != FrameControlChunk || len(chunk) == 0 || len(chunk) > size-len(result) {
			return nil, errors.New("invalid control result chunk")
		}
		result = append(result, chunk...)
	}
	return result, nil
}

// Subscribe opens a streaming ModeSubscribe connection to a running Dodo daemon
// and invokes onEvent for every FrameEvent pushed by the server until ctx is
// canceled, the server closes the stream, or onEvent returns an error.
func Subscribe(ctx context.Context, sockPath string, req MuxSubscribeRequest, onEvent func(json.RawMessage) error) error {
	return SubscribeWithReady(ctx, sockPath, req, nil, onEvent)
}

// SubscribeWithReady behaves like Subscribe and invokes onReady immediately
// after the server confirms the FrameWelcome handshake so callers can return
// connection, protocol, or target-validation errors synchronously.
func SubscribeWithReady(ctx context.Context, sockPath string, req MuxSubscribeRequest, onReady func(), onEvent func(json.RawMessage) error) error {
	if ctx == nil {
		ctx = context.Background()
	}
	payload, err := json.Marshal(req)
	if err != nil {
		return err
	}
	conn, err := DialEndpoint(ctx, sockPath, 3*time.Second)
	if err != nil {
		return err
	}
	defer conn.Close()

	done := make(chan struct{})
	go func() {
		select {
		case <-ctx.Done():
			_ = conn.SetDeadline(time.Now())
		case <-done:
		}
	}()
	defer close(done)

	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	hello := HelloRequest{
		ProtocolVersion: ProtocolVersion,
		Mode:            ModeSubscribe,
		ControlPayload:  payload,
	}
	if err := WriteJSONFrame(conn, FrameHello, hello); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	typ, raw, err := ReadFrame(conn)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return err
	}
	if typ != FrameWelcome {
		return fmt.Errorf("unexpected subscribe handshake frame %d", typ)
	}
	var welcome WelcomeResponse
	if err := DecodeJSONFrame(raw, &welcome); err != nil {
		return err
	}
	if !welcome.OK {
		if welcome.Code != "" {
			return &ControlError{
				Code:    welcome.Code,
				Message: welcome.Error,
				Payload: welcome.ControlResult,
			}
		}
		if welcome.Error != "" {
			return errors.New(welcome.Error)
		}
		return errors.New("daemon subscribe request failed")
	}

	// Clear handshake deadline; streaming continues until ctx is canceled or server closes.
	_ = conn.SetDeadline(time.Time{})
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	if onReady != nil {
		onReady()
	}
	if ctx.Err() != nil {
		return nil
	}

	for {
		typ, evRaw, err := ReadFrame(conn)
		if err != nil {
			if ctx.Err() != nil {
				return nil
			}
			var netErr net.Error
			if errors.As(err, &netErr) && netErr.Timeout() {
				if _, hasDeadline := ctx.Deadline(); hasDeadline {
					return context.DeadlineExceeded
				}
			}
			if errors.Is(err, io.EOF) || errors.Is(err, net.ErrClosed) {
				return nil
			}
			return err
		}
		switch typ {
		case FrameEvent:
			if onEvent != nil {
				if err := onEvent(evRaw); err != nil {
					return err
				}
			}
		case FrameDetach:
			return nil
		}
	}
}
