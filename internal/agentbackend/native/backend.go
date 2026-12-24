package native

import (
	"context"
	"path/filepath"
	"strings"

	"dodo/internal/agent/contract"
	agentrt "dodo/internal/agent/runtime"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
	"dodo/internal/core"
)

// Options configures the Native Agent backend adapter.
type Options struct {
	SessionDir    string
	CheckpointDir string
	ScratchDir    string
}

// Backend implements core.AgentBackend and core.SessionListingBackend by
// driving Dodo's unified internal/agent/runtime.Session.
type Backend struct {
	opts Options
}

var (
	_ core.AgentBackend          = (*Backend)(nil)
	_ core.SessionListingBackend = (*Backend)(nil)
)

// New constructs a production Native Agent backend backed by internal/agent/runtime.
func New(opts ...Options) *Backend {
	var o Options
	if len(opts) > 0 {
		o = opts[0]
	}
	return &Backend{opts: o}
}

func (b *Backend) ID() string { return config.NativeAgentID }

func (b *Backend) Capabilities() core.AgentBackendCapabilities {
	return core.AgentBackendCapabilities{
		Name:                    config.NativeAgentID,
		Kind:                    "native",
		SupportsResume:          true,
		SupportsApproval:        true,
		SupportsRewind:          true,
		SupportsCompact:         true,
		SupportsGoal:            true,
		SupportsLoop:            true,
		SupportsStreamingEvents: true,
	}
}

func (b *Backend) SessionExists(workspaceRoot, sessionID string) (bool, error) {
	return agentrt.SessionExists(b.opts.SessionDir, workspaceRoot, sessionID)
}

func (b *Backend) ListSessions(workspaceRoot string, limit int) ([]contract.SessionSummary, error) {
	return agentrt.ListSessions(b.opts.SessionDir, workspaceRoot, limit)
}

func (b *Backend) SearchSessions(opts contract.SessionSearchOptions) ([]contract.SessionSearchHit, error) {
	if opts.BaseDir == "" && b.opts.SessionDir != "" {
		opts.BaseDir = b.opts.SessionDir
	}
	return agentrt.SearchSessions(opts)
}

func (b *Backend) OpenSession(_ context.Context, req core.AgentSessionRequest) (core.AgentSession, error) {
	configDir := ""
	if req.Config.FilePath != "" {
		configDir = filepath.Dir(req.Config.FilePath)
	}
	var overrideProv, overrideMod string
	if req.ModelOverridden {
		overrideProv = req.OverrideProvider
		overrideMod = req.OverrideModel
	}
	deferred := make([]tools.Tool, 0, len(req.Host.OrchestrationTools)+len(req.Host.GroupTools))
	deferred = append(deferred, req.Host.OrchestrationTools...)
	deferred = append(deferred, req.Host.GroupTools...)

	var onEvent func(core.AgentBackendEvent)
	if req.Callbacks.OnEvent != nil {
		onEvent = req.Callbacks.OnEvent
	}
	rtOpts := agentrt.Options{
		WorkspaceRoot:         req.WorkspaceRoot,
		ConfigDir:             configDir,
		SessionDir:            b.opts.SessionDir,
		CheckpointDir:         b.opts.CheckpointDir,
		ScratchDir:            b.opts.ScratchDir,
		SessionID:             strings.TrimSpace(req.SessionID),
		AgentName:             config.NativeAgentID,
		Mode:                  req.Mode,
		ProviderID:            overrideProv,
		Model:                 overrideMod,
		Config:                req.Config.NativeAgent,
		Secrets:               req.Config.AgentSecrets,
		MCPSecrets:            req.Config.AgentMCPSecrets,
		TrustedFolders:        req.Config.TrustedFolders,
		Interactive:           true,
		ProviderFactory:       req.Host.ProviderFactory,
		Backend:               req.Backend,
		StaticSystemExtension: req.Host.StaticSystemExtension,
		CompactionFocus:       req.Host.CompactionFocus,
		MessageCacheTTL:       req.Host.MessageCacheTTL,
		Host: agentrt.HostAdapters{
			InboxHandler:        req.Host.InboxHandler,
			DeferredTools:       deferred,
			ActiveDeferredNames: core.ScopedDeferredToolNames(req.Host.ToolScope),
			HasGroup:            req.Host.ToolScope.IsGroupMember,
			HasOrch:             req.Host.ToolScope.IsDispatchedWorker || len(req.Host.OrchestrationTools) > 0,
			OnWrite:             req.Callbacks.OnWrite,
			ExtraEnv:            req.Host.ExtraEnv,
			OnCommandPID:        req.Host.OnCommandPID,
			MCPHTTPTransport:    req.Host.MCPHTTPTransport,
			ConnectMCPAsync:     req.Host.ConnectMCPAsync,
			WarmupAsync:         req.Host.WarmupAsync,
		},
		OnEvent: func(rev agentrt.RuntimeEvent) {
			if onEvent == nil {
				return
			}
			for _, ev := range translateRuntimeEvent(rev) {
				onEvent(ev)
			}
		},
	}

	var (
		rt  *agentrt.Session
		err error
	)
	if strings.TrimSpace(req.SessionID) != "" {
		rt, err = agentrt.ResumeSession(rtOpts, req.SessionID)
	} else {
		rt, err = agentrt.NewSession(rtOpts)
	}
	if err != nil {
		return nil, err
	}
	return &nativeSession{rt: rt}, nil
}
