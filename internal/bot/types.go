package bot

import (
	"context"
	"encoding/json"
	"fmt"
	"unicode/utf8"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/llm"
)

// WaitPaneRequest configures waiting on a pane's state or screen text.
type WaitPaneRequest struct {
	Target               string `json:"target,omitempty"`
	Idle                 bool   `json:"idle,omitempty"`
	Blocked              bool   `json:"blocked,omitempty"`
	Error                bool   `json:"error,omitempty"`
	Match                string `json:"match,omitempty"`
	Exit                 bool   `json:"exit,omitempty"`
	ExternalState        string `json:"externalState,omitempty"`
	ExternalAgentReady   bool   `json:"externalAgentReady,omitempty"`
	StableMs             int    `json:"stableMs,omitempty"`
	StallMs              int    `json:"stallMs,omitempty"`
	AfterSend            bool   `json:"afterSend,omitempty"`
	PreFeedSeq           uint64 `json:"preFeedSeq,omitempty"`
	PreCmdSeq            uint64 `json:"preCmdSeq,omitempty"`
	PreExternalUpdatedMs int64  `json:"preExternalUpdatedMs,omitempty"`
	PreEventSeq          uint64 `json:"preEventSeq,omitempty"`
	HasPreEventSeq       bool   `json:"hasPreEventSeq,omitempty"`
	RequireOutput        bool   `json:"requireOutput,omitempty"`
	JoinWrapped          bool   `json:"joinWrapped,omitempty"`
	TimeoutMs            int    `json:"timeoutMs,omitempty"`
	LastLines            int    `json:"lastLines,omitempty"`
	ScrollbackLines      int    `json:"scrollbackLines,omitempty"`
}

// WaitPaneResult reports the outcome of waiting on a pane.
type WaitPaneResult struct {
	Matched            bool   `json:"matched"`
	TimedOut           bool   `json:"timedOut,omitempty"`
	Reason             string `json:"reason,omitempty"`
	PaneRef            string `json:"paneRef,omitempty"`
	PaneUID            string `json:"paneUid,omitempty"`
	State              string `json:"state,omitempty"`
	ExitCode           *int   `json:"exitCode,omitempty"`
	MatchedHit         string `json:"matchedHit,omitempty"`
	ExternalAgent      string `json:"externalAgent,omitempty"`
	ExternalAgentState string `json:"externalAgentState,omitempty"`
	BlockSource        string `json:"blockSource,omitempty"`
	BlockKind          string `json:"blockKind,omitempty"`
	BlockSummary       string `json:"blockSummary,omitempty"`
	ErrorMessage       string `json:"errorMessage,omitempty"`
	HookReply          string `json:"hookReply,omitempty"`
	DeltaText          string `json:"deltaText,omitempty"`
	TailText           string `json:"tailText,omitempty"`
}

// PromptPaneRequest sends a prompt to an interactive agent pane and optionally waits for reply.
type PromptPaneRequest struct {
	Target          string `json:"target"`
	Prompt          string `json:"prompt"`
	Wait            *bool  `json:"wait,omitempty"`
	TimeoutMs       int    `json:"timeoutMs,omitempty"`
	LastLines       int    `json:"lastLines,omitempty"`
	ScrollbackLines int    `json:"scrollbackLines,omitempty"`
}

// PromptPaneResult reports the outcome and extracted reply of prompting a pane.
type PromptPaneResult struct {
	OK           bool   `json:"ok"`
	PaneRef      string `json:"paneRef,omitempty"`
	PaneUID      string `json:"paneUid,omitempty"`
	State        string `json:"state,omitempty"`
	TimedOut     bool   `json:"timedOut,omitempty"`
	ElapsedMs    int64  `json:"elapsedMs,omitempty"`
	DeltaText    string `json:"deltaText,omitempty"`
	Reply        string `json:"reply,omitempty"`
	BlockSource  string `json:"blockSource,omitempty"`
	BlockKind    string `json:"blockKind,omitempty"`
	BlockSummary string `json:"blockSummary,omitempty"`
	ErrorMessage string `json:"errorMessage,omitempty"`
}

// ExecPaneRequest executes a shell command inside a terminal pane and returns stdout + exit code.
type ExecPaneRequest struct {
	Target    string `json:"target,omitempty"`
	Command   string `json:"command"`
	Create    bool   `json:"create,omitempty"`
	TimeoutMs int    `json:"timeoutMs,omitempty"`
}

// ExecPaneResult reports the output and exit status of an interactive pane command execution.
type ExecPaneResult struct {
	OK          bool   `json:"ok"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	PaneID      int    `json:"paneId,omitempty"`
	ExitCode    int    `json:"exitCode"`
	Output      string `json:"output,omitempty"`
	ElapsedMs   int64  `json:"elapsedMs,omitempty"`
}

// BotHarnessSpawnRequest configures spawning a hidden managed PTY for a Harness Bot.
type BotHarnessSpawnRequest struct {
	BotID          string
	BotName        string
	Harness        string
	Model          string
	ReasoningLevel string
	ExtraArgs      []string
	PermissionMode string
	Workspace      string
	SelfPaneUID    string
	SelfPaneRef    string
}

// BotHarnessPaneInfo identifies the newly spawned hidden backing PTY for a Harness Bot.
type BotHarnessPaneInfo struct {
	WorkspaceID int
	PaneID      int
	PaneUID     string
	PaneRef     string
	FeedSeq     uint64
}

// HarnessCaptureSnapshot captures pre-turn PTY screen text and monotonic
// sequence numbers aligned with WaitPaneStream parameters.
type HarnessCaptureSnapshot struct {
	Text              string
	FeedSeq           uint64
	CmdSeq            uint64
	EventSeq          uint64
	ExternalUpdatedMs int64
	BracketedPaste    bool
	AltScreen         bool
	Exited            bool
}

// WorkflowSummary describes one declarative orchestration workflow available in Dodo.
type WorkflowSummary struct {
	Name        string   `json:"name"`
	Description string   `json:"description,omitempty"`
	Source      string   `json:"source,omitempty"`
	Vars        []string `json:"vars,omitempty"`
}

// HarnessOps manages hidden backing PTYs and aligned snapshots for Harness Bots.
type HarnessOps interface {
	SpawnBotHarnessPane(ctx context.Context, req BotHarnessSpawnRequest) (BotHarnessPaneInfo, error)
	CloseBotBackingPane(ctx context.Context, paneUID string) error
	IsPaneAlive(ctx context.Context, paneUID string) (bool, appport.PaneInfo)
	CaptureHarnessSnapshot(ctx context.Context, paneUID string) (HarnessCaptureSnapshot, error)
}

// MuxOps exposes Dodo workspace, tab, pane, terminal, and script operations.
type MuxOps interface {
	ListWorkspaces(ctx context.Context) (appport.WorkspaceSnapshot, error)
	NewWorkspace(ctx context.Context, title, worktree, baseRef string, noSetup bool) (appport.WorkspaceInfo, error)
	KillWorkspace(ctx context.Context, target string, removeWorktree, force bool) error
	NewTab(ctx context.Context, req appport.NewTabRequest) (appport.NewTabResult, error)
	SplitPane(ctx context.Context, req appport.SplitRequest) (appport.PaneInfo, error)
	ClosePane(ctx context.Context, target string, force bool) error
	FocusPane(ctx context.Context, target string) error
	HidePane(ctx context.Context, target string) error
	ShowPane(ctx context.Context, target string) error
	SendKeys(ctx context.Context, req appport.TerminalSendRequest) error
	CapturePane(ctx context.Context, target string, lines int) (appport.TerminalCapture, error)
	WaitPane(ctx context.Context, req WaitPaneRequest) (WaitPaneResult, error)
	WaitPaneStream(ctx context.Context, req WaitPaneRequest, onOutput func(string) bool) (WaitPaneResult, error)
	PromptPane(ctx context.Context, req PromptPaneRequest) (PromptPaneResult, error)
	ExecPane(ctx context.Context, req ExecPaneRequest) (ExecPaneResult, error)
	ListScripts(ctx context.Context, workspace string) (appport.ScriptsListResult, error)
	RunScript(ctx context.Context, req appport.RunScriptRequest) (appport.RunScriptResult, error)
}

// OrchOps exposes Dodo multi-agent orchestration run/task/worker/gate/workflow operations.
type OrchOps interface {
	ListRuns(ctx context.Context) ([]appport.RunSummary, error)
	CreateRun(ctx context.Context, title string) (string, error)
	CreateTask(ctx context.Context, req appport.CreateTaskRequest) (appport.RunActionResult, error)
	StartWorker(ctx context.Context, req appport.StartWorkerRequest) (appport.RunActionResult, error)
	StopWorker(ctx context.Context, workerID string) error
	RetryTask(ctx context.Context, runID, taskID, agent string) error
	DiffRun(ctx context.Context, runID string) (appport.RunActionResult, error)
	IntegrateRun(ctx context.Context, runID, confirmedTreeHash string) (appport.RunActionResult, error)
	ResolveGate(ctx context.Context, gateID, choice string) error
	ListWorkflows(ctx context.Context) ([]WorkflowSummary, error)
	RunWorkflow(ctx context.Context, name string, vars map[string]string) (appport.RunActionResult, error)
}

// CollabOps exposes Dodo multi-agent group chat and shared inbox operations.
type CollabOps interface {
	ListGroups(ctx context.Context, includeArchived bool) (appport.GroupListResult, error)
	GetGroup(ctx context.Context, groupRef string, limit int) (appport.GroupDetailResult, error)
	CreateGroup(ctx context.Context, req appport.GroupCreateRequest) (appport.GroupSummary, error)
	ListGroupCandidates(ctx context.Context, groupRef string) ([]appport.GroupCandidate, error)
	AddGroupMember(ctx context.Context, req appport.GroupAddMemberRequest) (appport.GroupMemberSummary, error)
	RemoveGroupMember(ctx context.Context, req appport.GroupRemoveMemberRequest) (appport.GroupMemberSummary, error)
	PostGroupMessage(ctx context.Context, req appport.GroupPostRequest) (appport.GroupPostResult, error)
	GroupCritique(ctx context.Context, groupRef, targetRef string, aliases []string) (appport.GroupPostResult, error)
	GroupCouncil(ctx context.Context, groupRef, topic string, reviewers []string, summarizer string) (appport.GroupPostResult, error)
	GroupSummarize(ctx context.Context, groupRef, roundRef, alias string) (appport.GroupPostResult, error)
	GroupDecision(ctx context.Context, groupRef, body, replyTo string) (appport.GroupPostResult, error)
	StopGroup(ctx context.Context, groupRef string) (int, error)
	ListInbox(ctx context.Context, req appport.InboxListRequest) (appport.InboxListResult, error)
	SendInbox(ctx context.Context, req appport.InboxSendRequest) (appport.InboxMessageResult, error)
	AckInbox(ctx context.Context, req appport.InboxAckRequest) (appport.InboxMutationResult, error)
}

// ObserveOps exposes read-only Dodo workbench, git, process, port, and agent diagnostics.
type ObserveOps interface {
	GitStatus(ctx context.Context, workspace string) (appport.GitStatusResult, error)
	GitDiff(ctx context.Context, workspace, path string, staged bool) (appport.GitDiffResult, error)
	WorkspacePS(ctx context.Context, includePorts bool) (appport.WorkspacePSResult, error)
	ListPorts(ctx context.Context, workspace string) (appport.PortsListResult, error)
	Diagnostics(ctx context.Context) (appport.DiagnosticsSummary, error)
	ListExternalAgents(ctx context.Context) ([]appport.EcosystemExternalHarnessInfo, error)
}

// WorkbenchOps is the narrow Dodo-only execution boundary used by the Bot.
// It deliberately excludes source-file editing and arbitrary shell execution.
type WorkbenchOps interface {
	// Resolve aliases (including the active workspace) before matching a backing PTY.
	ResolveBotWorkspace(target string) (string, error)
	HarnessOps
	MuxOps
	OrchOps
	CollabOps
	ObserveOps
}

// Event describes one real-time Bot lifecycle update emitted to subscribers.
type Event struct {
	Type    string                     `json:"type"` // "bot.delta" | "bot.tool" | "bot.confirm" | "bot.done" | "bot.error" | "bot.updated"
	BotID   string                     `json:"botId,omitempty"`
	TurnID  string                     `json:"turnId,omitempty"`
	Detail  string                     `json:"detail,omitempty"`
	Text    string                     `json:"text,omitempty"`
	Tool    *appport.BotToolCall       `json:"tool,omitempty"`
	Confirm *appport.BotPendingConfirm `json:"confirm,omitempty"`
}

type botTool struct {
	Name        string
	Description string
	Schema      json.RawMessage
	ReadOnly    bool
	Destructive func(args json.RawMessage) (bool, string, string) // (needsConfirm, summary, detail)
	Execute     func(ctx context.Context, args json.RawMessage) (any, error)
}

func defaultProviderFactory(cfg config.BotConfig, apiKey string) (llm.Provider, error) {
	headers, expandedSecrets := config.ExpandBotHeadersWithSecrets(cfg.Headers, apiKey)
	pCfg := llm.ProviderConfig{
		Kind:              cfg.EffectiveKind(),
		BaseURL:           cfg.EffectiveBaseURL(),
		Headers:           headers,
		AllowInsecureHTTP: cfg.AllowInsecureHTTP,
		TimeoutSec:        cfg.EffectiveTimeoutSec(),
		DefaultModel:      cfg.Model,
		PromptCacheTTL:    cfg.PromptCacheTTL,
		MessageCacheTTL:   cfg.MessageCacheTTL,
		PromptCacheKey:    cfg.PromptCacheKey,
		ExpandedSecrets:   expandedSecrets,
	}
	return llm.NewProvider("dodo-bot", pCfg, apiKey, "")
}

func safeExecuteTool(ctx context.Context, tool botTool, args json.RawMessage) (val any, err error) {
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("tool %q panicked: %v", tool.Name, r)
		}
	}()
	return tool.Execute(ctx, args)
}

func unmarshalArgs(raw json.RawMessage, dst any) error {
	if len(raw) == 0 || string(raw) == "null" {
		return nil
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("invalid arguments: %w", err)
	}
	return nil
}

func truncateText(s string, maxBytes int) string {
	if len(s) <= maxBytes || maxBytes <= 0 {
		return s
	}
	n := maxBytes
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n] + "…(truncated)"
}
