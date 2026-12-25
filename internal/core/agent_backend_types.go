package core

import (
	"sync/atomic"

	"dodo/internal/agentport"
)

type (
	ProviderFactoryFn       = agentport.ProviderFactoryFn
	AgentToolScope          = agentport.ToolScope
	AgentHostAdapters       = agentport.HostAdapters
	AgentPromptTelemetry    = agentport.PromptTelemetry
	AgentHistoryItem        = agentport.HistoryItem
	SessionListingBackend   = agentport.SessionListingBackend
	ExternalLaunchSpec      = agentport.ExternalLaunchSpec
	ExternalLaunchBackend   = agentport.ExternalLaunchBackend
	ToolResolverPort        = agentport.ToolResolverPort
	RichTurnSession         = agentport.RichTurnSession
	QueueableSession        = agentport.QueueableSession
	RewindableSession       = agentport.RewindableSession
	GoalLoopSession         = agentport.GoalLoopSession
	ConfigurableSession     = agentport.ConfigurableSession
	MCPSession              = agentport.MCPSession
	TranscriptSession       = agentport.TranscriptSession
	PermissionBrokerSession = agentport.PermissionBrokerSession
	SummaryBackend          = agentport.SummaryBackend
	SummaryRequest          = agentport.SummaryRequest
	CatalogBackend          = agentport.CatalogBackend
	AgentHostTool           = agentport.HostTool
	HostToolContext         = agentport.HostToolContext
	HostToolOutput          = agentport.HostToolOutput
)

// ScopedDeferredToolNames returns the deferred tool names active for scope.
func ScopedDeferredToolNames(scope AgentToolScope) []string {
	return agentport.ScopedDeferredToolNames(scope)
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

func resolveDefaultAgentBackend() AgentBackend {
	if h := testDefaultAgentBackend.Load(); h != nil {
		return h.b
	}
	return nil
}
