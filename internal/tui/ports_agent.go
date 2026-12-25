package tui

import (
	"context"

	"dodo/internal/agent/contract"
	"dodo/internal/agentport"
	"dodo/internal/core"
)

// AgentQueryPort is the narrow readonly query port for an agent pane's
// transcript snapshot, key/attention state, slash commands, MCP status,
// saved sessions, and rewind points.
type AgentQueryPort interface {
	Snapshot() core.AgentSnapshot
	Revision() uint64
	SessionID() string
	KeyState() core.AgentKeyState
	AttentionSummary() core.AgentAttentionSummary
	AvailableSlashCommands() []core.SlashCommand
	AutoVerify() string
	MCPStatus() []agentport.MCPServerStatus
	ListSessions(limit int) ([]contract.SessionSummary, error)
	SearchSessions(opts contract.SessionSearchOptions) ([]contract.SessionSearchHit, error)
	ListRewindPoints() []core.RewindPoint
}

// AgentTurnPort is the narrow command port for submitting prompts, queueing,
// cancelling, clearing, resolving permissions, compacting, resuming, rewinding,
// and reconnecting MCP servers.
type AgentTurnPort interface {
	SendWithAttachments(prompt string, focusPaths []string, images []core.ImageAttachment) error
	Queue(prompt string, refs []string, follow bool) error
	Cancel()
	Clear() error
	TakeDraft() string
	AppendSystem(msg string)
	ResolvePermission(id, decision string) bool
	CompactWithFocus(ctx context.Context, focus string) (string, error)
	ResumeSession(sessionID string) error
	ResumeLatestSession() (string, error)
	RewindTo(ctx context.Context, checkpointID string) (string, error)
	RewindToPoint(ctx context.Context, pt core.RewindPoint, restoreFiles bool) (string, error)
	ReconnectMCPServer(ctx context.Context, serverID string) (string, error)
}

// AgentConfigPort is the narrow command port for toggling transcript items and
// configuring thinking display, execution mode, reasoning effort, auto-verify,
// and native provider/model selection.
type AgentConfigPort interface {
	ToggleItem(id string)
	ToggleLatestThinking() bool
	ToggleAllThinking() (expanded bool, count int)
	SetThinkingDisplay(mode string) error
	CycleMode() (string, error)
	SetMode(mode string) error
	SetReasoningEffort(effort string) error
	SetAutoVerify(policy string) error
	SetNativeProviderModel(providerID, model string) error
}

// AgentRunModePort is the narrow command port for autonomous Goal and Loop
// run-mode lifecycle actions.
type AgentRunModePort interface {
	StartGoal(cfg contract.GoalConfig, focusPaths []string) error
	PauseGoal() error
	ResumeGoal(extraIters int) error
	StopGoal() error
	StartLoop(cfg contract.LoopConfig) error
	PauseLoop() error
	ResumeLoop() error
	TriggerLoopNow() error
	StopLoop() error
}

// AgentPanePort composes the narrow agent query, turn, config, and run-mode
// ports so internal/tui never calls concrete (*core.AgentController) directly.
type AgentPanePort interface {
	AgentQueryPort
	AgentTurnPort
	AgentConfigPort
	AgentRunModePort
}

var (
	_ AgentQueryPort   = (*core.AgentController)(nil)
	_ AgentTurnPort    = (*core.AgentController)(nil)
	_ AgentConfigPort  = (*core.AgentController)(nil)
	_ AgentRunModePort = (*core.AgentController)(nil)
	_ AgentPanePort    = (*core.AgentController)(nil)
)
