package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"dodo/internal/acp"
	internalagent "dodo/internal/agent"
	"dodo/internal/agent/llm"
	agentrt "dodo/internal/agent/runtime"
	"dodo/internal/agent/tools"
	"dodo/internal/config"
)

// Session is a standalone Native Agent session embeddable by external Go
// applications without importing any Dodo internal packages.
type Session struct {
	rt *agentrt.Session
}

// NewSession creates a new standalone Native Agent session.
func NewSession(ctx context.Context, cfg Config) (*Session, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	opts, err := buildRuntimeOptions(cfg)
	if err != nil {
		return nil, err
	}
	rt, err := agentrt.NewSession(opts)
	if err != nil {
		return nil, err
	}
	return &Session{rt: rt}, nil
}

// ResumeSession resumes a persisted Native Agent session by ID in a fresh
// execution instance. Tool permissions are re-verified on resume and previous
// approvals are never reused.
func ResumeSession(ctx context.Context, cfg Config, sessionID string) (*Session, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, ctx.Err()
	}
	opts, err := buildRuntimeOptions(cfg)
	if err != nil {
		return nil, err
	}
	rt, err := agentrt.ResumeSession(opts, sessionID)
	if err != nil {
		return nil, err
	}
	return &Session{rt: rt}, nil
}

// ListSessions returns saved sessions for workspaceDir.
func ListSessions(sessionDir, workspaceDir string, limit int) ([]SessionSummary, error) {
	items, err := agentrt.ListSessions(sessionDir, workspaceDir, limit)
	if err != nil {
		return nil, err
	}
	out := make([]SessionSummary, 0, len(items))
	for _, it := range items {
		out = append(out, SessionSummary{
			SessionID: it.SessionID,
			Title:     it.Title,
			UpdatedAt: it.UpdatedAt,
		})
	}
	return out, nil
}

func buildRuntimeOptions(cfg Config) (agentrt.Options, error) {
	if cfg.AutoApprove && cfg.DenyAll {
		return agentrt.Options{}, errors.New("sdk/agent: AutoApprove and DenyAll are mutually exclusive")
	}
	if cfg.DenyAll && cfg.PermissionPolicy != nil {
		return agentrt.Options{}, errors.New("sdk/agent: DenyAll and PermissionPolicy are mutually exclusive")
	}
	mode := strings.TrimSpace(cfg.Mode)
	if mode == "" {
		mode = "auto"
	}
	switch strings.ToLower(mode) {
	case "auto", "plan", "ask", "bypass":
		mode = strings.ToLower(mode)
	default:
		return agentrt.Options{}, fmt.Errorf("sdk/agent: unsupported Mode %q (expected auto|plan|ask|bypass)", cfg.Mode)
	}

	loadedCfg := config.Default()
	if dir := strings.TrimSpace(cfg.ConfigDir); dir != "" {
		cfgPath := filepath.Join(dir, "config.json")
		if _, err := os.Stat(cfgPath); err == nil {
			loaded, loadErr := config.LoadWithOptions(config.LoadOptions{
				GlobalPath:    cfgPath,
				WorkspaceRoot: cfg.WorkspaceDir,
			})
			if loadErr != nil {
				return agentrt.Options{}, loadErr
			}
			loadedCfg = loaded
		}
	}
	na := loadedCfg.NativeAgent
	if cfg.MaxStepsPerTurn > 0 {
		na.MaxStepsPerTurn = cfg.MaxStepsPerTurn
	}
	if cfg.MaxCostUSDPerTurn > 0 {
		na.MaxCostUSDPerTurn = cfg.MaxCostUSDPerTurn
	}
	na.DefaultMode = mode

	var (
		provider    llm.Provider
		providerCfg config.LLMProviderConfig
		providerID  = strings.TrimSpace(cfg.Provider.ID)
		model       = strings.TrimSpace(cfg.Model)
	)
	if model == "" {
		model = strings.TrimSpace(cfg.Provider.Model)
	}
	if cfg.ModelProvider != nil {
		provider = &sdkProviderAdapter{p: cfg.ModelProvider}
		if providerID == "" {
			providerID = cfg.ModelProvider.ID()
		}
		if providerID == "" {
			providerID = "sdk-custom"
		}
		if model == "" {
			model = "sdk-model"
		}
	} else if strings.TrimSpace(cfg.Provider.Kind) != "" || strings.TrimSpace(cfg.Provider.BaseURL) != "" {
		kind := strings.TrimSpace(cfg.Provider.Kind)
		if kind == "" {
			kind = "openai_chat"
		}
		if providerID == "" {
			providerID = kind
		}
		if model == "" {
			return agentrt.Options{}, errors.New("sdk/agent: Config.Model (or Provider.Model) is required")
		}
		var headers map[string]string
		if len(cfg.Provider.Headers) > 0 {
			headers = maps.Clone(cfg.Provider.Headers)
		}
		providerCfg = config.LLMProviderConfig{
			Kind:    kind,
			BaseURL: strings.TrimSpace(cfg.Provider.BaseURL),
			Headers: headers,
		}
		p, err := llm.NewProvider(providerID, providerCfg, cfg.Provider.APIKey, "")
		if err != nil {
			return agentrt.Options{}, err
		}
		provider = p
	}

	sessionDir := strings.TrimSpace(cfg.SessionDir)
	if sessionDir == "" && strings.TrimSpace(cfg.ConfigDir) != "" {
		sessionDir = filepath.Join(cfg.ConfigDir, "sessions")
	}

	var activeTools []tools.Tool
	for _, t := range cfg.Tools {
		if t != nil {
			activeTools = append(activeTools, &sdkToolAdapter{t: t})
		}
	}

	var permFn func(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error)
	if cfg.PermissionPolicy != nil {
		policy := cfg.PermissionPolicy
		permFn = func(ctx context.Context, req acp.RequestPermissionParams) (acp.RequestPermissionResult, error) {
			canAlways := false
			for _, opt := range req.Options {
				if opt.Kind == acp.PermissionAllowAlways {
					canAlways = true
					break
				}
			}
			title := strings.TrimSpace(req.ToolCall.Title)
			if title == "" {
				title = "Permission Request"
			}
			detail := ""
			risk := ""
			if len(req.ToolCall.RawInput) > 0 {
				detail = string(req.ToolCall.RawInput)
				if len(detail) > 240 {
					detail = strings.ToValidUTF8(detail[:240], "") + "…"
				}
				var meta struct {
					Risk string `json:"risk"`
				}
				if json.Unmarshal(req.ToolCall.RawInput, &meta) == nil {
					risk = strings.TrimSpace(meta.Risk)
				}
			}
			decision, err := policy(ctx, PermissionRequest{
				ID:        req.ToolCall.ToolCallID,
				ToolName:  strings.TrimSpace(req.ToolCall.Kind),
				Title:     title,
				Detail:    detail,
				Risk:      risk,
				CanAlways: canAlways,
				CreatedAt: time.Now().UTC(),
			})
			if err != nil {
				return acp.RequestPermissionResult{}, err
			}
			norm := strings.ToLower(strings.TrimSpace(decision))
			if norm == "" {
				// Empty decision falls back to the broker's rules and interactive approval path.
				return acp.RequestPermissionResult{}, nil
			}
			var wantKinds []string
			switch norm {
			case "allow", "allow_once", "approve", "yes":
				wantKinds = []string{acp.PermissionAllowOnce}
			case "always", "allow_always":
				wantKinds = []string{acp.PermissionAllowAlways, acp.PermissionAllowOnce}
			case "cancel", "cancelled":
				return acp.RequestPermissionResult{Outcome: acp.PermissionOutcome{Outcome: "cancelled"}}, nil
			default: // "deny", "reject", "reject_once", "no", etc.
				wantKinds = []string{acp.PermissionRejectOnce, acp.PermissionRejectAlways}
			}
			for _, want := range wantKinds {
				for _, opt := range req.Options {
					if opt.Kind == want {
						return acp.RequestPermissionResult{
							Outcome: acp.PermissionOutcome{Outcome: "selected", OptionID: opt.OptionID},
						}, nil
					}
				}
			}
			return acp.RequestPermissionResult{Outcome: acp.PermissionOutcome{Outcome: "cancelled"}}, nil
		}
	}
	var onWrite func(out internalagent.WriteOutcome, agentName string)
	if cfg.OnWrite != nil {
		cb := cfg.OnWrite
		onWrite = func(out internalagent.WriteOutcome, agentName string) {
			cb(WriteOutcome{
				Path:      out.AbsPath,
				AgentName: agentName,
				Added:     out.Added,
				Removed:   out.Removed,
				Created:   !out.OldExists,
			})
		}
	}

	interactive := !cfg.AutoApprove && !cfg.DenyAll
	return agentrt.Options{
		WorkspaceRoot:     cfg.WorkspaceDir,
		ConfigDir:         cfg.ConfigDir,
		SessionDir:        sessionDir,
		Mode:              mode,
		ProviderID:        providerID,
		Model:             model,
		Config:            na,
		Secrets:           loadedCfg.AgentSecrets,
		MCPSecrets:        loadedCfg.AgentMCPSecrets,
		TrustedFolders:    loadedCfg.TrustedFolders,
		Interactive:       interactive,
		ReadOnly:          cfg.ReadOnly,
		AutoApprove:       cfg.AutoApprove,
		DenyAll:           cfg.DenyAll,
		Provider:          provider,
		ProviderCfg:       providerCfg,
		PermissionTimeout: cfg.PermissionTimeout,
		PermissionFn:      permFn,
		Host: agentrt.HostAdapters{
			ActiveTools: activeTools,
			OnWrite:     onWrite,
		},
	}, nil
}

// SessionID returns the persisted conversation session ID.
func (s *Session) SessionID() string { return s.rt.SessionID() }

// InstanceID returns the unique execution instance ID.
func (s *Session) InstanceID() string { return s.rt.InstanceID() }

// Capabilities returns available tools, supported modes, and host capabilities.
func (s *Session) Capabilities() Capabilities {
	return convertCapabilities(s.rt.Capabilities())
}

// Snapshot returns an immutable point-in-time view of session state.
func (s *Session) Snapshot() SessionSnapshot {
	snap := s.rt.Snapshot()
	return SessionSnapshot{
		InstanceID:         snap.InstanceID,
		SessionID:          snap.SessionID,
		WorkspaceDir:       snap.WorkspaceRoot,
		ProviderID:         snap.ProviderID,
		Model:              snap.Model,
		Mode:               snap.Mode,
		ActiveTurn:         snap.ActiveTurn,
		State:              snap.State,
		PendingPermissions: convertPermissions(snap.PendingPermissions),
		Usage:              convertUsage(snap.Usage),
		LastError:          snap.LastError,
		Capabilities:       convertCapabilities(snap.Capabilities),
	}
}

// Send submits a prompt synchronously and returns the single confirmed TurnResult.
func (s *Session) Send(ctx context.Context, prompt string, opts ...SendOption) (TurnResult, error) {
	so := collectSendOptions(opts)
	res, err := s.rt.Send(ctx, prompt, agentrt.PromptOptions{
		FocusPaths:   so.focusPaths,
		ExtraContext: so.extraContext,
	})
	return convertTurnResult(res), err
}

// StartTurn starts a prompt turn asynchronously so the caller can subscribe,
// inspect permissions, approve/deny, or cancel concurrently.
func (s *Session) StartTurn(ctx context.Context, prompt string, opts ...SendOption) (<-chan TurnResult, error) {
	so := collectSendOptions(opts)
	rtCh, err := s.rt.StartTurn(ctx, prompt, agentrt.PromptOptions{
		FocusPaths:   so.focusPaths,
		ExtraContext: so.extraContext,
	})
	if err != nil {
		return nil, err
	}
	out := make(chan TurnResult, 1)
	go func() {
		res := <-rtCh
		out <- convertTurnResult(res)
		close(out)
	}()
	return out, nil
}

// RunGoal executes an autonomous goal loop.
func (s *Session) RunGoal(ctx context.Context, req GoalRequest) (TurnResult, error) {
	_, res, err := s.rt.RunGoal(ctx, agentrt.GoalConfig{
		Objective:     req.Objective,
		VerifyCmd:     req.VerifyCommand,
		MaxIterations: req.MaxIterations,
		MaxCostUSD:    req.MaxCostUSD,
		Timeout:       req.Timeout,
	})
	return convertTurnResult(res), err
}

// RunLoop executes a scheduled/conditional loop.
func (s *Session) RunLoop(ctx context.Context, req LoopRequest) (TurnResult, error) {
	_, res, err := s.rt.RunLoop(ctx, agentrt.LoopConfig{
		Prompt:        req.Prompt,
		Interval:      req.Interval,
		MaxIterations: req.MaxIterations,
		UntilCmd:      req.UntilCommand,
		UntilMatch:    req.UntilMatch,
		FreshContext:  req.FreshContext,
		MaxCostUSD:    req.MaxCostUSD,
		Timeout:       req.Timeout,
	})
	return convertTurnResult(res), err
}

// Subscribe opens a bounded, non-blocking event stream. Slow subscribers never
// stall session execution or Close().
func (s *Session) Subscribe(bufSize int) (<-chan Event, func()) {
	if bufSize <= 0 {
		bufSize = 64
	}
	rtCh, unsub := s.rt.Subscribe(bufSize)
	out := make(chan Event, bufSize)
	var stopOnce sync.Once
	stopCh := make(chan struct{})
	cancel := func() {
		stopOnce.Do(func() {
			close(stopCh)
			unsub()
		})
	}
	go func() {
		defer close(out)
		var dropped uint64
		for {
			select {
			case <-stopCh:
				return
			case rev, ok := <-rtCh:
				if !ok {
					return
				}
				dropped += rev.Dropped
				ev, emit := translateEvent(rev)
				if !emit {
					continue
				}
				ev.Dropped = dropped
				select {
				case out <- ev:
					dropped = 0
				case <-stopCh:
					return
				default:
					dropped++
				}
			}
		}
	}()
	return out, cancel
}

// PendingPermissions lists currently waiting tool permission requests.
func (s *Session) PendingPermissions() []PermissionRequest {
	return convertPermissions(s.rt.PendingPermissions())
}

// Approve approves a pending tool permission request (once or always for this instance).
func (s *Session) Approve(permissionID string, always bool) PermissionResolution {
	dec := agentrt.DecisionAllowOnce
	if always {
		dec = agentrt.DecisionAllowAlways
	}
	return convertResolution(s.rt.ResolvePermission(permissionID, dec, "sdk"))
}

// Deny rejects a pending tool permission request.
func (s *Session) Deny(permissionID string) PermissionResolution {
	return convertResolution(s.rt.ResolvePermission(permissionID, agentrt.DecisionReject, "sdk"))
}

// SetMode changes the session permission/execution mode ("auto", "plan", "ask", or "bypass").
func (s *Session) SetMode(mode string) error { return s.rt.SetMode(mode) }

// Compact summarizes conversation history to free context window space.
func (s *Session) Compact(ctx context.Context, focus string) (string, error) {
	return s.rt.Compact(ctx, focus)
}

// Rewind rolls back workspace files and conversation history to checkpointID (or latest when empty).
func (s *Session) Rewind(ctx context.Context, checkpointID string) (string, error) {
	return s.rt.Rewind(ctx, checkpointID)
}

// Steer queues an urgent mid-turn steering message.
func (s *Session) Steer(text string) bool { return s.rt.Steer(text, nil, nil) }

// FollowUp queues a message to run immediately after the current turn settles.
func (s *Session) FollowUp(text string) bool { return s.rt.FollowUp(text, nil, nil) }

// PauseGoal requests pausing the active goal run.
func (s *Session) PauseGoal(cancelStep bool) error { return s.rt.PauseGoal(cancelStep) }

// ResumeGoal resumes a paused or blocked goal run asynchronously.
func (s *Session) ResumeGoal(ctx context.Context, extraIterations int) error {
	return s.rt.ResumeGoal(ctx, extraIterations)
}

// StopGoal stops the active goal run.
func (s *Session) StopGoal() error {
	_, err := s.rt.StopGoal()
	return err
}

// StartLoop starts a managed periodic or continuous loop in the background.
func (s *Session) StartLoop(req LoopRequest) error {
	return s.rt.StartLoop(agentrt.LoopConfig{
		Prompt:        req.Prompt,
		Interval:      req.Interval,
		MaxIterations: req.MaxIterations,
		MaxCostUSD:    req.MaxCostUSD,
		Timeout:       req.Timeout,
		UntilCmd:      req.UntilCommand,
		UntilMatch:    req.UntilMatch,
		FreshContext:  req.FreshContext,
	}, 0)
}

// PauseLoop pauses an active managed loop.
func (s *Session) PauseLoop() error { return s.rt.PauseLoop() }

// ResumeLoop resumes a paused managed loop.
func (s *Session) ResumeLoop() error { return s.rt.ResumeLoop() }

// TriggerLoopNow runs the next waiting or paused loop iteration immediately.
func (s *Session) TriggerLoopNow() error { return s.rt.TriggerLoopNow() }

// StopLoop stops any active managed loop.
func (s *Session) StopLoop() error { return s.rt.StopLoop() }

// ConnectMCP connects configured MCP servers and returns diagnostic notes.
func (s *Session) ConnectMCP(ctx context.Context) ([]string, error) {
	return s.rt.ConnectMCPServers(ctx)
}

// Cancel interrupts the active turn and cancels waiting permissions.
func (s *Session) Cancel() { s.rt.Cancel() }

// Close terminates the session and releases all underlying resources.
func (s *Session) Close() error { return s.rt.Close() }

func collectSendOptions(opts []SendOption) sendOptions {
	var so sendOptions
	for _, fn := range opts {
		if fn != nil {
			fn(&so)
		}
	}
	return so
}
