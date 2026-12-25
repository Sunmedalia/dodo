// Package grouporch implements multi-agent group room orchestration behind
// narrow host port interfaces, completely decoupled from WorkspaceManager,
// daemon transport, TUI, and CLI layers.
package grouporch

import (
	"context"
	"strings"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/agentctrl"
	"dodo/internal/core/events"
	o "dodo/internal/orchestration"
	"dodo/internal/terminal"
	"dodo/internal/textutil"
	"dodo/internal/toolpath"
)

// PaneKind identifies the kind of workbench pane referenced by group orchestration.
type PaneKind string

const (
	PaneKindAgent    PaneKind = "agent"
	PaneKindTerminal PaneKind = "terminal"
	PaneKindGroup    PaneKind = "group"
	PaneKindOther    PaneKind = "other"
)

// ExternalAgentInfo is a plain, transport-free snapshot of external CLI hook
// telemetry attached to a terminal pane.
type ExternalAgentInfo struct {
	Agent           string
	State           string
	Tool            string
	Message         string
	SessionID       string
	Model           string
	ReasoningEffort string
	UpdatedAt       time.Time
}

// DetectedAgentInfo is a plain snapshot of foreground terminal agent detection.
type DetectedAgentInfo struct {
	Agent         string
	AgentName     string
	CommandActive bool
	Running       bool
	ScreenBlocked bool
	PromptLine    string
}

// PaneInfo carries a thread-safe snapshot of a resolved workbench pane.
type PaneInfo struct {
	ID              int
	UID             string
	Ref             string
	WorkspaceID     int
	WorkspaceUID    string
	WorkspaceRoot   string
	Kind            PaneKind
	CustomTitle     string
	OwnerGroupID    string
	GroupID         string
	Hidden          bool
	Agent           *agentctrl.AgentController
	TerminalExited  bool
	TerminalSession *terminal.Session
	External        *ExternalAgentInfo
	Detected        *DetectedAgentInfo
}

// CandidatePaneInfo describes an existing live pane discoverable for joining a group.
type CandidatePaneInfo struct {
	Kind            PaneKind
	AgentID         string
	DisplayName     string
	SuggestedAlias  string
	PaneUID         string
	PaneRef         string
	WorkspaceRef    string
	WorkspaceTitle  string
	Branch          string
	State           string
	SupportsHook    bool
	Hooked          bool
	TerminalSession *terminal.Session
}

// RestoredPane describes a pane restored from a session snapshot that may need
// group ownership markers and native session hooks rebound.
type RestoredPane struct {
	UID   string
	Kind  PaneKind
	Agent *agentctrl.AgentController
}

// MemberWorkspaceRequest specifies how to locate or create a workspace for a
// newly spawned group member.
type MemberWorkspaceRequest struct {
	WorkspaceUID     string
	GroupWorkspaceID int
	WorktreeMode     string
	WorktreeName     string
}

// MemberWorkspaceInfo describes the resolved target workspace for a member pane.
type MemberWorkspaceInfo struct {
	ID   int
	UID  string
	Root string
}

// MemberPaneSpawnRequest carries all launch configuration needed by PaneHost
// to create and initialize a native or external-CLI group member pane.
type MemberPaneSpawnRequest struct {
	WorkspaceID      int
	GroupID          string
	PaneUID          string
	Title            string
	Kind             PaneKind
	ExtraEnv         []string
	Program          string
	ProgramArgs      []string
	CleanupProgram   func()
	ManagedHidden    bool
	Admin            bool
	ProviderOverride string
	ModelOverride    string
	ReasoningEffort  string
	PrivilegeMode    string
	AgentID          string
}

// PaneCaptureRequest configures a transport-free pane screen/scrollback capture.
type PaneCaptureRequest struct {
	Target          string
	ScrollbackLines int
	JoinWrapped     bool
}

// PaneCaptureResult carries the captured screen state for a target pane.
type PaneCaptureResult struct {
	Text               string
	Lines              []string
	Kind               PaneKind
	Exited             bool
	Blocked            bool
	Idle               *bool
	ExternalAgent      string
	ExternalAgentState string
	DetectedAgentID    string
}

// PaneWaitRequest configures a transport-free wait on pane state or output.
type PaneWaitRequest struct {
	Target               string
	Idle                 bool
	Blocked              bool
	Error                bool
	Exit                 bool
	TimeoutMs            int
	Capture              bool
	ScrollbackLines      int
	JoinWrapped          bool
	AfterSend            bool
	PreFeedSeq           uint64
	PreCmdSeq            uint64
	PreExternalUpdatedMs int64
	PreEventSeq          uint64
	HasPreEventSeq       bool
}

// PaneWaitResult carries the outcome of waiting on a pane.
type PaneWaitResult struct {
	State        string
	BlockSummary string
	ErrorMessage string
	CaptureText  string
}

// HookRequest carries the narrow external hook payload fields needed for
// pending group context injection.
type HookRequest struct {
	Message   string
	SessionID string
	Payload   map[string]any
}

// WorkspaceHost provides narrow workspace, config, backend, and worktree
// operations needed by group orchestration.
type WorkspaceHost interface {
	Root() string
	InboxPath() string
	IsClosed() bool
	Config() config.Config
	EffectiveUserName() string
	ActiveWorkspaceID() int
	WorkspaceRootForPane(paneUID string) string
	TargetOS() string
	ResolveToolPath(req toolpath.ResolveRequest) (string, error)
	ResolveExternalLaunch(ctx context.Context, agentID, model, effort string) (agentctrl.ExternalLaunchSpec, bool, error)
	SummarizeWithNativeBackend(ctx context.Context, req agentctrl.SummaryRequest) (string, bool, error)
	ResolveOrCreateMemberWorkspace(ctx context.Context, req MemberWorkspaceRequest) (MemberWorkspaceInfo, error)
}

// PaneHost provides narrow pane lookup, lifecycle, visibility, and metadata
// operations without exposing WorkspaceManager or layout mutexes.
type PaneHost interface {
	ResolvePane(ref string) (PaneInfo, bool)
	ListCandidatePanes() []CandidatePaneInfo
	SpawnMemberPane(ctx context.Context, req MemberPaneSpawnRequest) (PaneInfo, error)
	ClosePane(paneID int, onlyIfClosable bool) error
	CloseGroupOwnedPanes(groupID string)
	SetPaneCustomTitle(paneUID, title string)
	ClearPaneOwnerGroup(paneUID, groupID string)
	BindGroupPane(paneID int, groupID, title string) bool
	GroupPaneID(paneID int) string
	GroupSessionOwnerID(paneID int) string
	HideGroupSession(paneID int, groupID, groupTitle string) error
	MarkRestoredMemberPane(paneUID, groupID string, managedHidden bool)
}

// TerminalIOHost abstracts pane capture, wait-with-output, live VT screen
// reads, external session clearing, and terminal shell PID mapping.
type TerminalIOHost interface {
	CapturePane(req PaneCaptureRequest) (PaneCaptureResult, error)
	WaitPaneWithOutput(ctx context.Context, req PaneWaitRequest, onOutput func(string) bool) (PaneWaitResult, error)
	CaptureTerminalScreen(paneUID string, session *terminal.Session) ([]string, bool)
	ClearExternalSessionID(paneUID string, prevUpdatedAt time.Time, prevSessionID string)
	TerminalShellPIDs() map[int]string
}

// RuntimeHost provides event publishing, background scheduling, PID liveness,
// pane UID generation, and orchestration workflow integration.
type RuntimeHost interface {
	PublishEvent(ev events.Event)
	EmitChange()
	EmitStreamPaint()
	CurrentEventSeq() uint64
	SpawnBG(fn func(context.Context))
	ProcessAlive(pid int) bool
	NewPaneUID() string
	Orchestrate(ctx context.Context, req o.Request) (o.Response, error)
	WorkerDiffStat(ctx context.Context, root, base string) string
}

// Options wires the narrow host ports into Service.
type Options struct {
	Workspace  WorkspaceHost
	Panes      PaneHost
	TerminalIO TerminalIOHost
	Runtime    RuntimeHost
}

func normalizeHookAgentKey(name string) string {
	s := strings.ToLower(strings.TrimSpace(name))
	if s == "" {
		return ""
	}
	if id, err := config.NormalizeHookAgentID(s); err == nil {
		return id
	}
	return s
}

func sameNormalizedHookAgent(a, b string) bool {
	na, nb := normalizeHookAgentKey(a), normalizeHookAgentKey(b)
	return na != "" && na == nb
}

func supportsHookContextInjection(agentName string) bool {
	switch strings.ToLower(strings.TrimSpace(agentName)) {
	case "claude", "gemini", "codex", "agy":
		return true
	default:
		return false
	}
}

func truncateUTF8(s string, maxBytes int) string {
	return textutil.TruncateBytesEllipsis(s, maxBytes, "...")
}
