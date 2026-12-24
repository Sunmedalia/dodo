package native

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"dodo/internal/agent/contract"
	"dodo/internal/agent/llm"
	agentrt "dodo/internal/agent/runtime"
	"dodo/internal/agent/tools"
	"dodo/internal/agentport"
	"dodo/internal/config"
)

// Options configures the Native Agent backend adapter.
type Options struct {
	SessionDir    string
	CheckpointDir string
	ScratchDir    string
}

// Backend implements agentport.Backend, agentport.SessionListingBackend, and
// agentport.SummaryBackend by driving Dodo's unified internal/agent/runtime.Session.
type Backend struct {
	opts Options
}

var (
	_ agentport.Backend               = (*Backend)(nil)
	_ agentport.SessionListingBackend = (*Backend)(nil)
	_ agentport.SummaryBackend        = (*Backend)(nil)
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

func (b *Backend) Capabilities() agentport.Capabilities {
	return agentport.Capabilities{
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

// Summarize executes a lightweight stateless summarization request through the
// configured LLM provider so Workbench Core never imports internal/agent/llm directly.
func (b *Backend) Summarize(ctx context.Context, req agentport.SummaryRequest) (string, error) {
	na := req.Config.NativeAgent
	cpID := strings.TrimSpace(req.ProviderID)
	model := strings.TrimSpace(req.Model)
	var provCfg config.LLMProviderConfig
	if cpID != "" {
		var ok bool
		provCfg, ok = na.EffectiveProviderConfig(cpID)
		if !ok || provCfg.Disabled {
			return "", fmt.Errorf("provider %q unavailable", cpID)
		}
		if model == "" {
			model = na.DefaultModelForProvider(cpID)
		}
	} else {
		var activeModel string
		cpID, provCfg, activeModel = config.ResolveActiveNativeProvider(na, req.Config.AgentSecrets)
		if model == "" {
			model = activeModel
		}
	}
	if cpID == "" || model == "" {
		return "", fmt.Errorf("no summary provider/model configured")
	}
	apiKey, _ := config.ResolveProviderAPIKey(cpID, provCfg, req.Config.AgentSecrets)
	prov, err := llm.NewProvider(cpID, config.ExpandProviderConfigHeaders(provCfg, req.Config.AgentSecrets), apiKey, "")
	if err != nil {
		return "", err
	}
	streamReq := llm.StreamRequest{
		Model: model,
		Messages: []llm.Message{{
			Role:  llm.RoleUser,
			Parts: []llm.ContentPart{{Type: "text", Text: req.UserPrompt}},
		}},
		MaxOutputTokens: req.MaxOutputTokens,
	}
	if sys := strings.TrimSpace(req.SystemPrompt); sys != "" {
		streamReq.SystemSections = []llm.SystemSection{{Text: sys}}
	}
	var out strings.Builder
	if _, _, err := prov.Stream(ctx, streamReq, func(ev llm.StreamEvent) {
		if ev.Kind == llm.EventTextDelta {
			out.WriteString(ev.Text)
		}
	}); err != nil {
		return "", err
	}
	return out.String(), nil
}

func (b *Backend) OpenSession(_ context.Context, req agentport.SessionRequest) (agentport.Session, error) {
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

	var onEvent func(agentport.Event)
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
			ActiveDeferredNames: agentport.ScopedDeferredToolNames(req.Host.ToolScope),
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
