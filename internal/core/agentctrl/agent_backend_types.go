package agentctrl

import (
	"strings"
	"sync/atomic"

	"dodo/internal/agentport"
)

// Re-export neutral execution-backend contracts from internal/agentport so
// callers in internal/core and internal/tui stay decoupled from backend adapters.
type (
	AgentBackendCapabilities = agentport.Capabilities
	AgentBackendEvent        = agentport.Event
	AgentSessionCallbacks    = agentport.Callbacks
	AgentSessionRequest      = agentport.SessionRequest
	AgentSession             = agentport.Session
	AgentBackend             = agentport.Backend
	PermissionResolveResult  = agentport.PermissionResolveResult
	ProviderFactoryFn        = agentport.ProviderFactoryFn
	AgentToolScope           = agentport.ToolScope
	AgentHostAdapters        = agentport.HostAdapters
	AgentPromptTelemetry     = agentport.PromptTelemetry
	AgentHistoryItem         = agentport.HistoryItem
	SessionListingBackend    = agentport.SessionListingBackend
	ExternalLaunchSpec       = agentport.ExternalLaunchSpec
	ExternalLaunchBackend    = agentport.ExternalLaunchBackend
	ToolResolverPort         = agentport.ToolResolverPort
	RichTurnSession          = agentport.RichTurnSession
	QueueableSession         = agentport.QueueableSession
	RewindableSession        = agentport.RewindableSession
	GoalLoopSession          = agentport.GoalLoopSession
	ConfigurableSession      = agentport.ConfigurableSession
	MCPSession               = agentport.MCPSession
	TranscriptSession        = agentport.TranscriptSession
	PermissionBrokerSession  = agentport.PermissionBrokerSession
	SummaryBackend           = agentport.SummaryBackend
	SummaryRequest           = agentport.SummaryRequest
	CatalogBackend           = agentport.CatalogBackend
	AgentHostTool            = agentport.HostTool
	HostToolContext          = agentport.HostToolContext
	HostToolOutput           = agentport.HostToolOutput
)

// ScopedDeferredToolNames returns the deferred tool names active for scope.
func ScopedDeferredToolNames(scope AgentToolScope) []string {
	return agentport.ScopedDeferredToolNames(scope)
}

// ExternalCLIBackendCapabilities returns honest capability declarations for
// external CLI agents hosted inside workbench terminals.
func ExternalCLIBackendCapabilities(agentID string) AgentBackendCapabilities {
	return agentport.ExternalCLICapabilities(agentID)
}

// CloneAgentBackendMap returns a normalized shallow copy of a backend registry.
func CloneAgentBackendMap(in map[string]AgentBackend) map[string]AgentBackend {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]AgentBackend, len(in))
	for k, v := range in {
		if v == nil {
			continue
		}
		out[strings.ToLower(strings.TrimSpace(k))] = v
	}
	return out
}

type defaultAgentBackendHolder struct {
	b AgentBackend
}

var testDefaultAgentBackend atomic.Pointer[defaultAgentBackendHolder]

// SetTestDefaultAgentBackend registers a default AgentBackend factory target
// for whitebox package tests (production entrypoints cmd/dodo and cmd/dodo-server
// inject AgentBackend explicitly via ManagerOptions).
func SetTestDefaultAgentBackend(b AgentBackend) {
	if b == nil {
		testDefaultAgentBackend.Store(nil)
		return
	}
	testDefaultAgentBackend.Store(&defaultAgentBackendHolder{b: b})
}

// ResolveDefaultAgentBackend returns the registered test default backend, if any.
func ResolveDefaultAgentBackend() AgentBackend {
	if h := testDefaultAgentBackend.Load(); h != nil {
		return h.b
	}
	return nil
}

func envVarValue(env []string, key string) string {
	prefix := key + "="
	for _, kv := range env {
		if strings.HasPrefix(kv, prefix) {
			return strings.TrimSpace(strings.TrimPrefix(kv, prefix))
		}
	}
	return ""
}
