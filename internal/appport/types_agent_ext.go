package appport

import "context"

// PlanEntryInfo describes one step in the Agent's active execution plan.
type PlanEntryInfo struct {
	Content  string `json:"content"`
	Priority string `json:"priority,omitempty"`
	Status   string `json:"status,omitempty"` // "pending" | "in_progress" | "completed"
}

// GoalCriterionInfo represents one verifiable acceptance criterion tracked during /goal mode.
type GoalCriterionInfo struct {
	ID       string `json:"id"`
	Text     string `json:"text"`
	Status   string `json:"status"` // "pending" | "in_progress" | "verified" | "blocked"
	Evidence string `json:"evidence,omitempty"`
}

// GoalModeInfo summarizes an autonomous /goal loop attached to an Agent session.
type GoalModeInfo struct {
	Objective       string              `json:"objective"`
	VerifyCmd       string              `json:"verifyCmd,omitempty"`
	Status          string              `json:"status"`
	Summary         string              `json:"summary,omitempty"`
	BlockerReason   string              `json:"blockerReason,omitempty"`
	BlockerQuestion string              `json:"blockerQuestion,omitempty"`
	Iteration       int                 `json:"iteration"`
	MaxIterations   int                 `json:"maxIterations"`
	Active          bool                `json:"active,omitempty"`
	Resumable       bool                `json:"resumable,omitempty"`
	Criteria        []GoalCriterionInfo `json:"criteria,omitempty"`
}

// LoopModeInfo summarizes a periodic or continuous /loop run attached to an Agent session.
type LoopModeInfo struct {
	Prompt        string `json:"prompt"`
	Kind          string `json:"kind"` // "continuous" | "periodic"
	Interval      string `json:"interval,omitempty"`
	UntilCmd      string `json:"untilCmd,omitempty"`
	UntilMatch    string `json:"untilMatch,omitempty"`
	Status        string `json:"status"`
	LastOutcome   string `json:"lastOutcome,omitempty"`
	LastError     string `json:"lastError,omitempty"`
	Iteration     int    `json:"iteration"`
	MaxIterations int    `json:"maxIterations"`
	Active        bool   `json:"active,omitempty"`
	Paused        bool   `json:"paused,omitempty"`
	NextRunAt     string `json:"nextRunAt,omitempty"`
}

// PromptAttachment carries an optional inline image (base64) or file attachment sent with a prompt.
type PromptAttachment struct {
	MimeType string `json:"mimeType,omitempty"`
	Data     string `json:"data,omitempty"` // base64-encoded image payload
	Path     string `json:"path,omitempty"`
	Label    string `json:"label,omitempty"`
}

// SlashCommandInfo describes one discoverable slash command (built-in, skill, or MCP prompt).
type SlashCommandInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source,omitempty"`
	Usage       string `json:"usage,omitempty"`
}

// AgentSessionSearchHit describes one full-text match across saved Agent sessions.
type AgentSessionSearchHit struct {
	SessionID    string `json:"sessionId"`
	Title        string `json:"title,omitempty"`
	Snippet      string `json:"snippet,omitempty"`
	UpdatedAt    string `json:"updatedAt,omitempty"`
	WorkspaceKey string `json:"workspaceKey,omitempty"`
}

// MCPServerStatusInfo summarizes the live connection state of one managed MCP server.
type MCPServerStatusInfo struct {
	Name      string `json:"name"`
	Transport string `json:"transport,omitempty"`
	Status    string `json:"status"`
	Error     string `json:"error,omitempty"`
	ToolCount int    `json:"toolCount,omitempty"`
}

// AgentRunModeRequest controls autonomous /goal and /loop execution on an Agent pane.
type AgentRunModeRequest struct {
	Target         string   `json:"target,omitempty"`
	Kind           string   `json:"kind"`   // "goal" | "loop"
	Action         string   `json:"action"` // "start" | "pause" | "resume" | "trigger" | "stop"
	Prompt         string   `json:"prompt,omitempty"`
	VerifyCmd      string   `json:"verifyCmd,omitempty"`
	Timeout        string   `json:"timeout,omitempty"`
	MaxCostUSD     float64  `json:"maxCostUsd,omitempty"`
	VerifySubagent bool     `json:"verifySubagent,omitempty"`
	LoopKind       string   `json:"loopKind,omitempty"` // "continuous" | "periodic"
	Interval       string   `json:"interval,omitempty"` // Go duration string e.g. "5m"
	MaxIterations  int      `json:"maxIterations,omitempty"`
	ExtraIters     int      `json:"extraIters,omitempty"`
	UntilCmd       string   `json:"untilCmd,omitempty"`
	UntilMatch     string   `json:"untilMatch,omitempty"`
	FreshContext   bool     `json:"freshContext,omitempty"`
	FocusPaths     []string `json:"focusPaths,omitempty"`
}

// RewindOptionsRequest rewinds an Agent session with explicit file-restore selection.
type RewindOptionsRequest struct {
	Target       string `json:"target,omitempty"`
	CheckpointID string `json:"checkpointId,omitempty"`
	RestoreFiles bool   `json:"restoreFiles"`
}

// AgentAdvancedPort is an optional segregated extension implemented by both local
// and remote WorkbenchClient.Agent adapters for Wave C Agent depth workflows.
type AgentAdvancedPort interface {
	SetAgentEffort(ctx context.Context, target, effort string) (AgentActionResult, error)
	SetAgentVerify(ctx context.Context, target, policy string) (AgentActionResult, error)
	SwitchAgentBackend(ctx context.Context, target, agentID string) (AgentActionResult, error)
	AgentRunMode(ctx context.Context, req AgentRunModeRequest) (AgentActionResult, error)
	RewindAgentWithOptions(ctx context.Context, req RewindOptionsRequest) (AgentActionResult, error)
	SearchAgentSessions(ctx context.Context, target, query string, allWorkspaces bool, limit int) ([]AgentSessionSearchHit, error)
	ListSlashCommands(ctx context.Context, target string) ([]SlashCommandInfo, error)
	MCPStatus(ctx context.Context, target string) ([]MCPServerStatusInfo, error)
	ReconnectMCPServer(ctx context.Context, target, serverID string) (AgentActionResult, error)
}

// AgentParityPort is an optional segregated extension implemented by both local
// and remote WorkbenchClient.Agent adapters for focus-path queueing, draft
// consumption, and live thinking display / toggle control.
type AgentParityPort interface {
	QueuePromptWithFocus(ctx context.Context, target, prompt string, focusPaths []string, followUp bool) (AgentActionResult, error)
	TakeDraft(ctx context.Context, target string) (string, error)
	SetThinkingDisplay(ctx context.Context, target, mode string) (AgentActionResult, error)
	ToggleLatestThinking(ctx context.Context, target string) (AgentActionResult, error)
}

// JoinPaneRequest moves Source pane into Target pane's tab along Axis.
type JoinPaneRequest struct {
	Source string  `json:"source"`
	Target string  `json:"target"`
	Axis   string  `json:"axis,omitempty"` // "horizontal" | "vertical"
	Ratio  float64 `json:"ratio,omitempty"`
	Before bool    `json:"before,omitempty"`
}

// RootSplitMoveRequest moves Source pane to a root-level edge split of a workspace tab.
type RootSplitMoveRequest struct {
	Source      string  `json:"source"`
	WorkspaceID int     `json:"workspaceId,omitempty"`
	TabID       int     `json:"tabId,omitempty"`
	Axis        string  `json:"axis"` // "horizontal" | "vertical"
	Ratio       float64 `json:"ratio,omitempty"`
	Before      bool    `json:"before,omitempty"`
}

// MergeTabRequest merges all panes of SrcTabID into DstTabID (onto DstPaneID or root when 0).
type MergeTabRequest struct {
	WorkspaceID int     `json:"workspaceId,omitempty"`
	SrcTabID    int     `json:"srcTabId"`
	DstTabID    int     `json:"dstTabId"`
	DstPaneID   int     `json:"dstPaneId,omitempty"`
	Axis        string  `json:"axis"` // "horizontal" | "vertical"
	Ratio       float64 `json:"ratio,omitempty"`
	Before      bool    `json:"before,omitempty"`
}

// SurfaceDragPort is an optional segregated extension implemented by both local
// and remote WorkbenchClient.Surface adapters for drag-and-drop pane & tab rearrangement.
type SurfaceDragPort interface {
	BreakPane(ctx context.Context, target, title string) (TabActionResult, error)
	JoinPane(ctx context.Context, req JoinPaneRequest) error
	MovePaneToRootSplit(ctx context.Context, req RootSplitMoveRequest) error
	MergeTabIntoPane(ctx context.Context, req MergeTabRequest) error
}
