package native

import (
	"context"
	"fmt"
	"net/http"
	"strings"

	"dodo/internal/agent/contract"
	agentrt "dodo/internal/agent/runtime"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
	"dodo/internal/core"
)

type nativeSession struct {
	rt *agentrt.Session
}

var (
	_ core.AgentSession            = (*nativeSession)(nil)
	_ core.RichTurnSession         = (*nativeSession)(nil)
	_ core.QueueableSession        = (*nativeSession)(nil)
	_ core.RewindableSession       = (*nativeSession)(nil)
	_ core.GoalLoopSession         = (*nativeSession)(nil)
	_ core.ConfigurableSession     = (*nativeSession)(nil)
	_ core.MCPSession              = (*nativeSession)(nil)
	_ core.TranscriptSession       = (*nativeSession)(nil)
	_ core.PermissionBrokerSession = (*nativeSession)(nil)
)

func (s *nativeSession) SessionID() string { return s.rt.SessionID() }
func (s *nativeSession) Mode() string      { return s.rt.Snapshot().Mode }
func (s *nativeSession) Cancel()           { s.rt.Cancel() }
func (s *nativeSession) Close()            { _ = s.rt.Close() }

func (s *nativeSession) SetMode(mode string) error { return s.rt.SetMode(mode) }

func (s *nativeSession) Send(ctx context.Context, prompt string, focusPaths []string) error {
	_, err := s.rt.Send(ctx, prompt, contract.PromptOptions{FocusPaths: focusPaths})
	return err
}

func (s *nativeSession) SendWithOptions(ctx context.Context, prompt string, opts contract.PromptOptions) error {
	_, err := s.rt.Send(ctx, prompt, opts)
	return err
}

func (s *nativeSession) Rewind(ctx context.Context, checkpointID string) (string, error) {
	return s.rt.Rewind(ctx, checkpointID)
}

func (s *nativeSession) Compact(ctx context.Context, focus string) (string, error) {
	summary, err := s.rt.Compact(ctx, focus)
	if err != nil {
		return "", err
	}
	if strings.TrimSpace(summary) == "" {
		return "Conversation compacted.", nil
	}
	return "Conversation compacted: " + summary, nil
}

func (s *nativeSession) Capabilities() core.AgentBackendCapabilities {
	rc := s.rt.Capabilities()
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
		HostInbox:               rc.Host.Inbox,
		HostGroup:               rc.Host.Group,
		HostOrchestration:       rc.Host.Orchestration,
	}
}

// --- QueueableSession ---

func (s *nativeSession) SteerInput(in contract.QueuedInput) bool    { return s.rt.SteerInput(in) }
func (s *nativeSession) FollowUpInput(in contract.QueuedInput) bool { return s.rt.FollowUpInput(in) }
func (s *nativeSession) ClearQueues() ([]contract.QueuedInput, []contract.QueuedInput) {
	return s.rt.ClearQueues()
}

// --- RewindableSession ---

func (s *nativeSession) ListRewindPoints() []core.RewindPoint {
	src := s.rt.ListRewindPoints()
	out := make([]core.RewindPoint, 0, len(src))
	for _, pt := range src {
		out = append(out, core.RewindPoint{
			ID:           pt.ID,
			CheckpointID: pt.CheckpointID,
			BeforeNodeID: pt.BeforeNodeID,
			Prompt:       pt.Prompt,
			CreatedAt:    pt.CreatedAt,
			FilesCount:   pt.FilesCount,
			Files:        append([]string(nil), pt.Files...),
		})
	}
	return out
}

func (s *nativeSession) RewindToPoint(ctx context.Context, pt core.RewindPoint, restoreFiles bool) (string, bool, error) {
	return s.rt.RewindToPoint(ctx, agentrt.RewindPoint{
		ID:           pt.ID,
		CheckpointID: pt.CheckpointID,
		BeforeNodeID: pt.BeforeNodeID,
		Prompt:       pt.Prompt,
		CreatedAt:    pt.CreatedAt,
		FilesCount:   pt.FilesCount,
		Files:        pt.Files,
	}, restoreFiles)
}

// --- GoalLoopSession ---

func (s *nativeSession) RunGoal(ctx context.Context, cfg contract.GoalConfig, focusPaths []string) (contract.GoalState, error) {
	return s.rt.RunGoalSync(ctx, cfg, focusPaths)
}
func (s *nativeSession) ResumeGoal(ctx context.Context, extraIters int) (contract.GoalState, error) {
	return s.rt.ResumeGoalSync(ctx, extraIters)
}
func (s *nativeSession) PauseGoal(cancelStep bool) error        { return s.rt.PauseGoal(cancelStep) }
func (s *nativeSession) StopGoal() (*contract.GoalState, error) { return s.rt.StopGoal() }
func (s *nativeSession) GoalState() *contract.GoalState         { return s.rt.GoalState() }
func (s *nativeSession) StartLoop(cfg contract.LoopConfig, defaultMaxIters int) error {
	return s.rt.StartLoop(cfg, defaultMaxIters)
}
func (s *nativeSession) PauseLoop() error               { return s.rt.PauseLoop() }
func (s *nativeSession) ResumeLoop() error              { return s.rt.ResumeLoop() }
func (s *nativeSession) TriggerLoopNow() error          { return s.rt.TriggerLoopNow() }
func (s *nativeSession) StopLoop() error                { return s.rt.StopLoop() }
func (s *nativeSession) LoopState() *contract.LoopState { return s.rt.LoopState() }

// --- ConfigurableSession ---

func (s *nativeSession) ProviderID() string      { return s.rt.Snapshot().ProviderID }
func (s *nativeSession) Model() string           { return s.rt.Snapshot().Model }
func (s *nativeSession) ReasoningEffort() string { return s.rt.ReasoningEffort() }

func (s *nativeSession) SetProviderModel(providerID, model string, cfg config.Config, factory core.ProviderFactoryFn) (string, string, error) {
	return s.rt.SetProviderModel(providerID, model, cfg.NativeAgent, cfg.AgentSecrets, factory)
}

func (s *nativeSession) UpdateConfig(ctx context.Context, cfg config.Config, overrideProv, overrideMod string, modeOverridden bool, factory core.ProviderFactoryFn) (string, string, string, error) {
	pid, mod, err := s.rt.UpdateRuntimeConfig(ctx, cfg.NativeAgent, cfg.AgentSecrets, cfg.AgentMCPSecrets, cfg.TrustedFolders, overrideProv, overrideMod, factory)
	mode := s.rt.Snapshot().Mode
	if !modeOverridden {
		if want := cfg.NativeAgent.EffectiveMode(); want != "" && want != mode {
			if mErr := s.rt.SetMode(want); mErr == nil {
				mode = want
			}
		}
	}
	return pid, mod, mode, err
}

func (s *nativeSession) ApplyLivePolicy(cfg config.Config) {
	s.rt.ApplyLivePolicy(cfg.NativeAgent, cfg.AgentSecrets)
}

func (s *nativeSession) SetAutoVerify(policy string) bool      { return s.rt.SetAutoVerify(policy) }
func (s *nativeSession) SetReasoningEffort(level string) error { return s.rt.SetReasoningEffort(level) }
func (s *nativeSession) SetStaticSystemExtension(ext string)   { s.rt.SetStaticSystemExtension(ext) }
func (s *nativeSession) SetCompactionFocus(focus string)       { s.rt.SetCompactionFocus(focus) }
func (s *nativeSession) SetMessageCacheTTL(ttl string)         { s.rt.SetMessageCacheTTL(ttl) }
func (s *nativeSession) ActivateDeferredTools(names ...string) { s.rt.ActivateDeferredTools(names...) }
func (s *nativeSession) ToolNames() ([]string, []string) {
	c := s.rt.Capabilities()
	return c.AvailableTools, c.DeferredTools
}
func (s *nativeSession) SetExtraEnv(env []string) { s.rt.SetExtraEnv(env) }

func (s *nativeSession) PromptTelemetry() core.AgentPromptTelemetry {
	pt := s.rt.PromptTelemetry()
	return core.AgentPromptTelemetry{
		InputTokens:         pt.TotalUsage.TotalPromptTokens(),
		OutputTokens:        pt.TotalUsage.OutputTokens,
		CacheReadTokens:     pt.TotalUsage.CacheReadTokens,
		CacheWriteTokens:    pt.TotalUsage.CacheWriteTokens,
		CostUSD:             pt.TotalUsage.EstimatedCostUSD(),
		LastPromptTokens:    pt.LastPromptTokens,
		LastCacheReadTokens: pt.LastCacheReadTokens,
		ContextWindow:       pt.ContextWindow,
		ContextExplicit:     pt.ContextExplicit,
		PromptEstimated:     pt.PromptEstimated,
	}
}

// --- MCPSession ---

func (s *nativeSession) MCPStatus() []tools.MCPServerStatus { return s.rt.MCPStatus() }

func (s *nativeSession) ReconnectMCPServer(ctx context.Context, serverID string) (string, error) {
	return s.rt.ReconnectMCPServer(ctx, serverID)
}

func (s *nativeSession) AllocateMCPRevision() uint64 {
	return s.rt.AllocateMCPRevision()
}

func (s *nativeSession) ReconcileMCPWithRevision(ctx context.Context, rev uint64, cfg config.Config) ([]string, []tools.MCPServerStatus, bool, error) {
	trusted := config.IsLocalFolderTrusted(cfg.TrustedFolders, s.rt.Snapshot().WorkspaceRoot)
	notes, applied, err := s.rt.ReconcileMCPServersWithRevision(ctx, rev, cfg.NativeAgent, cfg.AgentMCPSecrets, trusted)
	return notes, s.rt.MCPStatus(), applied, err
}

func (s *nativeSession) ReconcileMCP(ctx context.Context, cfg config.Config) ([]string, []tools.MCPServerStatus, error) {
	notes, statuses, _, err := s.ReconcileMCPWithRevision(ctx, 0, cfg)
	return notes, statuses, err
}

func (s *nativeSession) SetMCPHTTPTransport(rt http.RoundTripper) { s.rt.SetMCPHTTPTransport(rt) }

func (s *nativeSession) AvailableSlashCommands(ctx context.Context) []core.SlashCommand {
	src := s.rt.AvailableSlashCommands(ctx)
	out := make([]core.SlashCommand, 0, len(src))
	for _, c := range src {
		out = append(out, core.SlashCommand{Name: c.Name, Description: c.Description})
	}
	return out
}

// --- TranscriptSession ---

func (s *nativeSession) ReplayTranscript() []core.AgentHistoryItem {
	src := s.rt.ReplayTranscript()
	out := make([]core.AgentHistoryItem, 0, len(src))
	for _, h := range src {
		out = append(out, core.AgentHistoryItem{
			Kind:       h.Kind,
			Text:       h.Text,
			ToolCallID: h.ToolCallID,
			ToolName:   h.ToolName,
			RawInput:   h.RawInput,
			IsError:    h.IsError,
			Redacted:   h.Redacted,
			CreatedAt:  h.CreatedAt,
		})
	}
	return out
}

// --- PermissionBrokerSession ---

func (s *nativeSession) InstanceID() string { return s.rt.InstanceID() }

func (s *nativeSession) ResolvePermission(permID, decision, actor string) core.PermissionResolveResult {
	var dec agentrt.PermissionDecision
	switch strings.ToLower(strings.TrimSpace(decision)) {
	case "allow_once":
		dec = agentrt.DecisionAllowOnce
	case "allow_always":
		dec = agentrt.DecisionAllowAlways
	case "reject":
		dec = agentrt.DecisionReject
	case "cancel":
		dec = agentrt.DecisionCancel
	default:
		return core.PermissionResolveResult{
			PermissionID: permID,
			InstanceID:   s.rt.InstanceID(),
			Applied:      false,
			Reason:       "invalid_decision",
		}
	}
	res := s.rt.ResolvePermission(permID, dec, actor)
	return core.PermissionResolveResult{
		PermissionID:    res.PermissionID,
		InstanceID:      res.InstanceID,
		Decision:        string(res.Decision),
		ResolvedBy:      res.ResolvedBy,
		Applied:         res.Applied,
		AlreadyResolved: res.AlreadyResolved,
		Reason:          res.Reason,
	}
}

func (s *nativeSession) LookupResolvedPermission(permID string) (core.PermissionResolveResult, bool) {
	res, ok := s.rt.Broker().LookupResolved(permID)
	if !ok {
		return core.PermissionResolveResult{}, false
	}
	return core.PermissionResolveResult{
		PermissionID:    res.PermissionID,
		InstanceID:      res.InstanceID,
		Decision:        string(res.Decision),
		ResolvedBy:      res.ResolvedBy,
		Applied:         res.Applied,
		AlreadyResolved: res.AlreadyResolved,
		Reason:          res.Reason,
	}, true
}

func (s *nativeSession) CancelAllPermissions() {
	s.rt.Broker().CancelAll("controller:cancel")
}

// Ensure fmt stays linked if needed.
var _ = fmt.Sprintf
