package agentctrl

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"fmt"
	"strings"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/contract"
	"dodo/internal/agentport"
	"dodo/internal/config"
)

func newControllerInstanceID() string {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return "cinst_" + hex.EncodeToString(b[:])
}

type customBackendRunner struct {
	sess AgentSession
	ctrl *AgentController
}

func (r *customBackendRunner) Send(ctx context.Context, prompt string, focusPaths []string) error {
	return r.sess.Send(ctx, prompt, focusPaths)
}

func (r *customBackendRunner) SendWithOptions(ctx context.Context, prompt string, opts contract.PromptOptions) error {
	if rich, ok := r.sess.(RichTurnSession); ok {
		return rich.SendWithOptions(ctx, prompt, opts)
	}
	return r.sess.Send(ctx, prompt, opts.FocusPaths)
}

func (r *customBackendRunner) SendWithImages(ctx context.Context, prompt string, focusPaths []string, images []ImageAttachment) error {
	if rich, ok := r.sess.(RichTurnSession); ok {
		return rich.SendWithOptions(ctx, prompt, contract.PromptOptions{
			FocusPaths: focusPaths,
			Images:     imageAttachmentsToParts(images),
		})
	}
	return r.sess.Send(ctx, prompt, focusPaths)
}

func (r *customBackendRunner) Cancel() { r.sess.Cancel() }

func (r *customBackendRunner) SetMode(mode string) error { return r.sess.SetMode(mode) }

func (r *customBackendRunner) Rewind(ctx context.Context, checkpointID string) (string, error) {
	return r.sess.Rewind(ctx, checkpointID)
}

func (r *customBackendRunner) Compact(ctx context.Context, focus string) (string, error) {
	return r.sess.Compact(ctx, focus)
}

func (r *customBackendRunner) Close() { r.sess.Close() }

// SetAgentBackend injects a pluggable AgentBackend into this AgentController.
func (a *AgentController) SetAgentBackend(b AgentBackend) {
	if a == nil {
		return
	}
	a.sessionConfig.setAgentBackend(b)
}

// BackendCapabilities returns the declared capabilities of this controller's
// active execution backend.
func (a *AgentController) BackendCapabilities() AgentBackendCapabilities {
	if a == nil {
		return AgentBackendCapabilities{}
	}
	return a.sessionConfig.backendCapabilities()
}

// InstanceID returns the current execution instance identifier for permission scoping.
func (a *AgentController) InstanceID() string {
	if a == nil {
		return ""
	}
	return a.permissionBroker.instanceIDValue()
}

// LookupResolvedPermission reports whether permID was already resolved on this
// controller instance so late replies from other clients can be deduplicated.
func (a *AgentController) LookupResolvedPermission(permID string) (PermissionResolveResult, bool) {
	if a == nil {
		return PermissionResolveResult{}, false
	}
	return a.permissionBroker.lookupResolved(permID)
}

// SessionExists reports whether sessionID exists in this controller's active
// execution backend.
func (a *AgentController) SessionExists(sessionID string) (bool, error) {
	if a == nil {
		return false, nil
	}
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return false, nil
	}
	a.mu.RLock()
	b := a.sessionConfig.activeAgentBackendLocked()
	root := a.root
	a.mu.RUnlock()
	if b == nil {
		return false, fmt.Errorf("agent backend is not configured")
	}
	return b.SessionExists(root, sessionID)
}

type backendRunnerInit struct {
	runner     *customBackendRunner
	cfgVersion uint64
	providerID string
	model      string
	mode       string
	effort     string
}

func (a *AgentController) openBackendRunner(ctx context.Context, sessionID string) (backendRunnerInit, error) {
	a.mu.RLock()
	b := a.sessionConfig.activeAgentBackendLocked()
	initVer := a.sessionConfig.cfgVersion
	root := a.root
	mode := a.sessionConfig.mode
	modelOverridden := a.sessionConfig.modelOverridden
	overrideProv := a.sessionConfig.providerID
	overrideModel := a.sessionConfig.model
	cfg := a.sessionConfig.cfg
	wsBackend := a.backend
	rev := a.review
	inboxHandler := a.sessionConfig.inboxHandler
	orchTools := append([]AgentHostTool(nil), a.sessionConfig.orchestrationTools...)
	scope := a.sessionConfig.effectiveToolScopeLocked()
	muxEnv := append([]string(nil), a.sessionConfig.muxEnv...)
	onCommandPID := a.sessionConfig.onCommandPID
	staticExt := a.sessionConfig.staticSystemExt
	compFocus := a.sessionConfig.compactionFocus
	msgTTL := a.sessionConfig.messageCacheTTL
	mcpRT := a.sessionConfig.mcpHTTPTransport
	factory := a.sessionConfig.providerFactory
	a.mu.RUnlock()

	if b == nil {
		return backendRunnerInit{}, fmt.Errorf("agent backend is not configured")
	}
	sess, err := b.OpenSession(ctx, AgentSessionRequest{
		WorkspaceRoot:    root,
		SessionID:        sessionID,
		Mode:             mode,
		ModelOverridden:  modelOverridden,
		OverrideProvider: overrideProv,
		OverrideModel:    overrideModel,
		Config:           cfg,
		Backend:          wsBackend,
		Host: AgentHostAdapters{
			InboxHandler:          inboxHandler,
			OrchestrationTools:    orchTools,
			ToolScope:             scope,
			ExtraEnv:              muxEnv,
			OnCommandPID:          onCommandPID,
			StaticSystemExtension: staticExt,
			CompactionFocus:       compFocus,
			MessageCacheTTL:       msgTTL,
			MCPHTTPTransport:      mcpRT,
			ProviderFactory:       factory,
			ConnectMCPAsync:       true,
			WarmupAsync:           true,
		},
		Callbacks: AgentSessionCallbacks{
			OnEvent: a.HandleBackendEvent,
			OnPermission: func(pctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
				return a.permissionBroker.RequestPermission(pctx, req)
			},
			OnWrite: func(out agent.WriteOutcome, agentName string) {
				if rev != nil {
					rev.RecordWriteOutcome(out, agentName)
				}
			},
		},
	})
	if err != nil {
		return backendRunnerInit{}, err
	}
	provID := overrideProv
	mod := overrideModel
	effort := cfg.NativeAgent.ReasoningEffort
	if cs, ok := sess.(ConfigurableSession); ok {
		if pid := cs.ProviderID(); pid != "" {
			provID = pid
		}
		if m := cs.Model(); m != "" {
			mod = m
		}
		if e := cs.ReasoningEffort(); e != "" {
			effort = e
		}
	} else if b.Capabilities().Kind != "native" {
		if id := strings.TrimSpace(b.ID()); id != "" {
			provID = id
		}
		if name := strings.TrimSpace(b.Capabilities().Name); name != "" {
			mod = name
		}
	}
	effMode := mode
	if sm := strings.TrimSpace(sess.Mode()); sm != "" {
		effMode = sm
	}
	return backendRunnerInit{
		runner:     &customBackendRunner{sess: sess, ctrl: a},
		cfgVersion: initVer,
		providerID: provID,
		model:      mod,
		mode:       effMode,
		effort:     effort,
	}, nil
}

// OpenDetachedSession opens a backend AgentSession configured with this
// controller's current tool scope and host adapters without installing it.
// Callers own closing the returned session.
func (a *AgentController) OpenDetachedSession(ctx context.Context, sessionID string) (AgentSession, error) {
	init, err := a.openBackendRunner(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	return init.runner.sess, nil
}

// OpenAndInstallSession opens a backend AgentSession and installs it as this
// controller's active runner.
func (a *AgentController) OpenAndInstallSession(ctx context.Context, sessionID string) (AgentSession, error) {
	init, err := a.openBackendRunner(ctx, sessionID)
	if err != nil {
		return nil, err
	}
	if !a.sessionConfig.installBackendRunner(ctx, init, nil) {
		return nil, fmt.Errorf("agent controller is closed or cancelled")
	}
	return init.runner.sess, nil
}

// SlashCommand describes one discoverable slash command for TUI autocomplete.
type SlashCommand = agentport.SlashCommand

// AvailableSlashCommands returns Harness commands, discovered skills, and MCP prompts.
func (a *AgentController) AvailableSlashCommands() []SlashCommand {
	a.mu.RLock()
	isNative := a.sessionConfig.isNative
	cr, _ := a.runner.(*customBackendRunner)
	a.mu.RUnlock()
	if !isNative {
		return nil
	}
	if cr != nil && cr.sess != nil {
		if ms, ok := cr.sess.(MCPSession); ok {
			ctx, cancel := context.WithTimeout(context.Background(), 300*time.Millisecond)
			defer cancel()
			return ms.AvailableSlashCommands(ctx)
		}
	}
	return defaultBuiltinSlashCommands()
}

func defaultBuiltinSlashCommands() []SlashCommand {
	return []SlashCommand{
		{Name: "/help", Description: "Show available commands"},
		{Name: "/clear", Description: "Start a fresh conversation"},
		{Name: "/compact", Description: "Summarize conversation to free context window"},
		{Name: "/rewind", Description: "Rewind files and/or conversation to an earlier checkpoint"},
		{Name: "/resume", Description: "Resume a previous saved session"},
		{Name: "/model", Description: "Switch active model"},
		{Name: "/mode", Description: "Switch permission mode (auto|plan|ask|bypass)"},
		{Name: "/effort", Description: "Set reasoning effort (off|low|medium|high|max)"},
		{Name: "/verify", Description: "Set post-edit auto-verify policy"},
		{Name: "/goal", Description: "Run an autonomous goal loop"},
		{Name: "/loop", Description: "Run a periodic or continuous prompt loop"},
		{Name: "/mcp", Description: "Inspect or reconnect MCP servers"},
	}
}

// ListSessions returns saved Agent sessions for this workspace (newest first).
func (a *AgentController) ListSessions(limit int) ([]contract.SessionSummary, error) {
	a.mu.RLock()
	root := a.root
	b := a.sessionConfig.activeAgentBackendLocked()
	a.mu.RUnlock()
	if b == nil {
		return nil, nil
	}
	if lb, ok := b.(SessionListingBackend); ok {
		return lb.ListSessions(root, limit)
	}
	return nil, nil
}

// SearchSessions performs full-text search across saved Agent sessions
// in this workspace (or across all workspaces when opts.AllWorkspaces is true).
func (a *AgentController) SearchSessions(opts contract.SessionSearchOptions) ([]contract.SessionSearchHit, error) {
	a.mu.RLock()
	if !opts.AllWorkspaces && strings.TrimSpace(opts.WorkspaceKey) == "" {
		opts.WorkspaceKey = a.root
	}
	b := a.sessionConfig.activeAgentBackendLocked()
	a.mu.RUnlock()
	if b == nil {
		return nil, nil
	}
	if lb, ok := b.(SessionListingBackend); ok {
		return lb.SearchSessions(opts)
	}
	return nil, nil
}

// ResumeSession switches this Agent controller to a previously saved session ID.
// The previous active runner is kept intact until the target session initializes
// cleanly, and concurrent lifecycle operations are gated while the switch is in flight.
func (a *AgentController) ResumeSession(sessionID string) error {
	sessionID = strings.TrimSpace(sessionID)
	if sessionID == "" {
		return fmt.Errorf("empty session ID")
	}
	a.mu.Lock()
	if a.closed {
		a.mu.Unlock()
		return fmt.Errorf("agent controller is closed")
	}
	if a.turnTracker.turnActive {
		a.mu.Unlock()
		return fmt.Errorf("wait for the active turn before switching sessions")
	}
	if a.switching {
		a.mu.Unlock()
		return fmt.Errorf("session switch already in progress")
	}
	a.switching = true
	root := a.root
	backend := a.sessionConfig.activeAgentBackendLocked()
	a.mu.Unlock()

	clearedSwitching := false
	defer func() {
		if !clearedSwitching {
			a.mu.Lock()
			a.switching = false
			a.mu.Unlock()
		}
	}()

	if backend == nil {
		return fmt.Errorf("agent backend is not configured")
	}
	exists, err := backend.SessionExists(root, sessionID)
	if err != nil {
		return err
	}
	if !exists {
		return fmt.Errorf("session %q not found", sessionID)
	}

	init, err := a.openBackendRunner(context.Background(), sessionID)
	if err != nil {
		return err
	}
	var history []AgentHistoryItem
	if ts, ok := init.runner.sess.(TranscriptSession); ok {
		history = ts.ReplayTranscript()
	}
	var telemetry *AgentPromptTelemetry
	if cs, ok := init.runner.sess.(ConfigurableSession); ok {
		t := cs.PromptTelemetry()
		telemetry = &t
	}

	installed := a.sessionConfig.installBackendRunner(context.Background(), init, func(cr *customBackendRunner) {
		a.switching = false
		clearedSwitching = true
		if cr.sess.Capabilities().Kind == "native" {
			a.sessionConfig.isNative = true
			a.sessionConfig.agentID, a.sessionConfig.agentName = config.NativeAgentID, config.NativeAgentID
		}
		if m := strings.TrimSpace(cr.sess.Mode()); m != "" {
			a.sessionConfig.mode = m
		}
		if _, hasGL := cr.sess.(GoalLoopSession); !hasGL {
			a.turnTracker.goalState = nil
		}
		a.turnTracker.loopState = nil
		a.sessionConfig.mcpStatuses = nil
		instID := ""
		if pb, ok := cr.sess.(PermissionBrokerSession); ok {
			instID = pb.InstanceID()
		}
		a.permissionBroker.resetPermissionsLocked(instID)
		a.turnTracker.resetUsageLocked()
		a.transcriptStore.clearLocked()
		a.turnTracker.draft = ""
		a.turnTracker.state = "ready"
		a.turnTracker.lastError = ""
		if len(history) > 0 {
			showArgs := a.sessionConfig.cfg.NativeAgent.UI.EffectiveShowToolArgs()
			a.transcriptStore.replayHistoryLocked(history, a.root, showArgs)
		}
		a.transcriptStore.appendSystemLocked("Resumed session " + sessionID)
		if telemetry != nil {
			knownWin := a.sessionConfig.resolveKnownWindowForActiveModelLocked()
			a.turnTracker.applyTelemetryLocked(*telemetry, knownWin)
		}
	})
	if !installed {
		return fmt.Errorf("agent controller is closed")
	}
	a.mu.RLock()
	onFullCompact := a.sessionConfig.onFullCompact
	a.mu.RUnlock()
	if onFullCompact != nil {
		onFullCompact()
	}
	a.emitNotify()
	return nil
}

// ResumeLatestSession resumes the most recently updated saved Agent session
// in this workspace (skipping the currently active empty session if needed).
func (a *AgentController) ResumeLatestSession() (string, error) {
	sessions, err := a.ListSessions(10)
	if err != nil {
		return "", err
	}
	if len(sessions) == 0 {
		return "", fmt.Errorf("no saved sessions in this workspace")
	}
	curID := a.SessionID()
	target := sessions[0].SessionID
	if target == curID && len(sessions) > 1 {
		target = sessions[1].SessionID
	}
	if err := a.ResumeSession(target); err != nil {
		return "", err
	}
	return target, nil
}
