package core

import (
	"encoding/json"
	"strings"

	"dodo/internal/agentport"
	"dodo/internal/config"
	"dodo/internal/core/agentctrl"
	"dodo/internal/workspace"
)

// Re-export AgentController, backend contracts, and tool formatting from
// internal/core/agentctrl for 100% API compatibility.
type (
	AgentBackendCapabilities = agentctrl.AgentBackendCapabilities
	AgentBackendEvent        = agentctrl.AgentBackendEvent
	AgentSessionCallbacks    = agentctrl.AgentSessionCallbacks
	AgentSessionRequest      = agentctrl.AgentSessionRequest
	AgentSession             = agentctrl.AgentSession
	AgentBackend             = agentctrl.AgentBackend
	PermissionResolveResult  = agentctrl.PermissionResolveResult
	ProviderFactoryFn        = agentctrl.ProviderFactoryFn
	AgentToolScope           = agentctrl.AgentToolScope
	AgentHostAdapters        = agentctrl.AgentHostAdapters
	AgentPromptTelemetry     = agentctrl.AgentPromptTelemetry
	AgentHistoryItem         = agentctrl.AgentHistoryItem
	SessionListingBackend    = agentctrl.SessionListingBackend
	ExternalLaunchSpec       = agentctrl.ExternalLaunchSpec
	ExternalLaunchBackend    = agentctrl.ExternalLaunchBackend
	ToolResolverPort         = agentctrl.ToolResolverPort
	RichTurnSession          = agentctrl.RichTurnSession
	QueueableSession         = agentctrl.QueueableSession
	RewindableSession        = agentctrl.RewindableSession
	GoalLoopSession          = agentctrl.GoalLoopSession
	ConfigurableSession      = agentctrl.ConfigurableSession
	MCPSession               = agentctrl.MCPSession
	TranscriptSession        = agentctrl.TranscriptSession
	PermissionBrokerSession  = agentctrl.PermissionBrokerSession
	SummaryBackend           = agentctrl.SummaryBackend
	SummaryRequest           = agentctrl.SummaryRequest
	CatalogBackend           = agentctrl.CatalogBackend
	AgentHostTool            = agentctrl.AgentHostTool
	HostToolContext          = agentctrl.HostToolContext
	HostToolOutput           = agentctrl.HostToolOutput

	ItemKind              = agentctrl.ItemKind
	TranscriptItem        = agentctrl.TranscriptItem
	PendingPermission     = agentctrl.PendingPermission
	AgentSnapshot         = agentctrl.AgentSnapshot
	ImageAttachment       = agentctrl.ImageAttachment
	AgentController       = agentctrl.AgentController
	NativeTurnActivity    = agentctrl.NativeTurnActivity
	AgentAttentionSummary = agentctrl.AgentAttentionSummary
	AgentKeyState         = agentctrl.AgentKeyState
	SlashCommand          = agentctrl.SlashCommand
	RewindPoint           = agentctrl.RewindPoint
)

const (
	ItemUser      = agentctrl.ItemUser
	ItemAssistant = agentctrl.ItemAssistant
	ItemThinking  = agentctrl.ItemThinking
	ItemToolCall  = agentctrl.ItemToolCall
	ItemSystem    = agentctrl.ItemSystem
	ItemError     = agentctrl.ItemError
)

func NewAgentController(root string, cfg config.Config, backend workspace.Backend, rev *ReviewController, notify func()) *AgentController {
	return agentctrl.NewAgentController(root, cfg, backend, rev, notify)
}

func ScopedDeferredToolNames(scope AgentToolScope) []string {
	return agentctrl.ScopedDeferredToolNames(scope)
}

func ExternalCLIBackendCapabilities(agentID string) AgentBackendCapabilities {
	return agentctrl.ExternalCLIBackendCapabilities(agentID)
}

func SetTestDefaultAgentBackend(b AgentBackend) {
	agentctrl.SetTestDefaultAgentBackend(b)
}

func FormatToolTitleFromInput(toolName string, rawInput json.RawMessage, workspaceRoot string) string {
	return agentctrl.FormatToolTitleFromInput(toolName, rawInput, workspaceRoot)
}

func NormalizeToolTitle(toolName, rawTitle string, rawInput json.RawMessage, workspaceRoot string, isError bool) string {
	return agentctrl.NormalizeToolTitle(toolName, rawTitle, rawInput, workspaceRoot, isError)
}

func SummarizeToolResult(toolName, rawText, termTail string, diffs []agentport.FileDiff, isError bool) (string, string) {
	return agentctrl.SummarizeToolResult(toolName, rawText, termTail, diffs, isError)
}

func cloneAgentBackendMap(in map[string]AgentBackend) map[string]AgentBackend {
	return agentctrl.CloneAgentBackendMap(in)
}

// AgentBackendFor returns the registered AgentBackend for agentID (defaulting
// to the native AgentBackend for "dodo"/"" or matching an external CLI adapter).
func (m *WorkspaceManager) AgentBackendFor(agentID string) AgentBackend {
	if m == nil {
		return nil
	}
	id := strings.ToLower(strings.TrimSpace(agentID))
	m.mu.RLock()
	defer m.mu.RUnlock()
	if id == "" || id == config.NativeAgentID {
		if m.agentBackend != nil {
			return m.agentBackend
		}
		return agentctrl.ResolveDefaultAgentBackend()
	}
	if b, ok := m.externalAgents[id]; ok && b != nil {
		return b
	}
	return nil
}

// AgentCapabilitiesFor returns honest AgentBackendCapabilities for agentID.
func (m *WorkspaceManager) AgentCapabilitiesFor(agentID string) AgentBackendCapabilities {
	if b := m.AgentBackendFor(agentID); b != nil {
		return b.Capabilities()
	}
	id := strings.ToLower(strings.TrimSpace(agentID))
	if id == "" || id == config.NativeAgentID {
		return AgentBackendCapabilities{
			Name: "none",
			Kind: "none",
		}
	}
	return ExternalCLIBackendCapabilities(id)
}
