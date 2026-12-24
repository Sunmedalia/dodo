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
	"sync/atomic"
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

func convertCapabilities(c agentrt.Capabilities) Capabilities {
	return Capabilities{
		InstanceID:        c.InstanceID,
		SessionID:         c.SessionID,
		WorkspaceDir:      c.WorkspaceRoot,
		Mode:              c.Mode,
		ProviderID:        c.ProviderID,
		Model:             c.Model,
		AvailableTools:    append([]string(nil), c.AvailableTools...),
		DeferredTools:     append([]string(nil), c.DeferredTools...),
		SupportedRunModes: append([]string(nil), c.SupportedRunModes...),
		Host: HostCapabilities{
			Inbox:         c.Host.Inbox,
			Group:         c.Host.Group,
			Orchestration: c.Host.Orchestration,
			Interactive:   c.Host.Interactive,
			ReadOnly:      c.Host.ReadOnly,
			AutoApprove:   c.Host.AutoApprove,
		},
	}
}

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

func convertUsage(u llm.Usage) Usage {
	return Usage{
		InputTokens:      u.InputTokens,
		OutputTokens:     u.OutputTokens,
		CacheReadTokens:  u.CacheReadTokens,
		CacheWriteTokens: u.CacheWriteTokens,
		EstimatedCostUSD: u.EstimatedCostUSD(),
	}
}

func convertPermissions(in []agentrt.PermissionRequest) []PermissionRequest {
	if len(in) == 0 {
		return nil
	}
	out := make([]PermissionRequest, 0, len(in))
	for _, p := range in {
		out = append(out, PermissionRequest{
			ID:         p.ID,
			InstanceID: p.InstanceID,
			ToolName:   p.ToolName,
			Title:      p.Title,
			Detail:     p.Detail,
			Risk:       p.Risk,
			CanAlways:  p.CanAlways(),
			CreatedAt:  p.CreatedAt,
		})
	}
	return out
}

func convertResolution(r agentrt.PermissionResolution) PermissionResolution {
	return PermissionResolution{
		PermissionID:    r.PermissionID,
		InstanceID:      r.InstanceID,
		Decision:        string(r.Decision),
		ResolvedBy:      r.ResolvedBy,
		Applied:         r.Applied,
		AlreadyResolved: r.AlreadyResolved,
		Reason:          r.Reason,
	}
}

func convertTurnResult(r agentrt.TurnResult) TurnResult {
	return TurnResult{
		TurnID:     r.TurnID,
		SessionID:  r.SessionID,
		InstanceID: r.InstanceID,
		Status:     TurnStatus(r.Status),
		StopReason: r.StopReason,
		Text:       r.Text,
		Error:      r.Error,
		Err:        r.Err,
		Usage:      convertUsage(r.Usage),
	}
}

func translateEvent(rev agentrt.RuntimeEvent) (Event, bool) {
	base := Event{
		Seq:        rev.Seq,
		InstanceID: rev.InstanceID,
		SessionID:  rev.SessionID,
		TurnID:     rev.TurnID,
		Dropped:    rev.Dropped,
		Timestamp:  rev.Timestamp,
	}
	switch rev.Kind {
	case agentrt.EventTurnStarted:
		base.Kind = EventTurnStarted
		return base, true
	case agentrt.EventTurnFinished:
		base.Kind = EventTurnFinished
		if rev.TurnResult != nil {
			tr := convertTurnResult(*rev.TurnResult)
			base.TurnResult = &tr
		}
		return base, true
	case agentrt.EventPermissionRequested:
		base.Kind = EventPermissionRequested
		if rev.Permission != nil {
			pr := convertPermissions([]agentrt.PermissionRequest{*rev.Permission})[0]
			base.Permission = &pr
		}
		return base, true
	case agentrt.EventPermissionResolved:
		base.Kind = EventPermissionResolved
		if rev.Resolution != nil {
			rr := convertResolution(*rev.Resolution)
			base.Resolution = &rr
		}
		return base, true
	case agentrt.EventGoalUpdated:
		base.Kind = EventGoalUpdated
		if rev.GoalState != nil {
			base.Status = string(rev.GoalState.Status)
			base.Summary = rev.GoalState.Summary
		}
		return base, true
	case agentrt.EventLoopUpdated:
		base.Kind = EventLoopUpdated
		if rev.LoopState != nil {
			base.Status = string(rev.LoopState.Status)
			base.Summary = rev.LoopState.LastSummary
		}
		return base, true
	case agentrt.EventSubscriberResyncHint:
		base.Kind = EventSubscriberDropped
		return base, true
	case agentrt.EventSessionClosed:
		base.Kind = EventSessionClosed
		return base, true
	case agentrt.EventHarness:
		if rev.HarnessEvent == nil {
			return Event{}, false
		}
		switch rev.HarnessEvent.Kind {
		case agentrt.HarnessEventTextDelta:
			base.Kind = EventTextDelta
			base.Text = rev.HarnessEvent.Text
			return base, true
		case agentrt.HarnessEventThinkingDelta:
			base.Kind = EventThinkingDelta
			base.Text = rev.HarnessEvent.Text
			return base, true
		case agentrt.HarnessEventToolStart:
			base.Kind = EventToolStarted
			base.ToolName = rev.HarnessEvent.ToolName
			base.Title = rev.HarnessEvent.Title
			return base, true
		case agentrt.HarnessEventToolDone:
			base.Kind = EventToolFinished
			base.ToolName = rev.HarnessEvent.ToolName
			base.Title = rev.HarnessEvent.Title
			base.IsError = rev.HarnessEvent.IsError
			return base, true
		case agentrt.HarnessEventPlanUpdate:
			base.Kind = EventPlanUpdated
			if len(rev.HarnessEvent.Plan) > 0 {
				base.Plan = make([]PlanEntry, 0, len(rev.HarnessEvent.Plan))
				var parts []string
				for _, pe := range rev.HarnessEvent.Plan {
					base.Plan = append(base.Plan, PlanEntry{
						Content:  pe.Content,
						Status:   pe.Status,
						Priority: pe.Priority,
					})
					if pe.Content != "" {
						parts = append(parts, fmt.Sprintf("[%s] %s", pe.Status, pe.Content))
					}
				}
				base.Text = strings.Join(parts, "\n")
			} else {
				base.Text = rev.HarnessEvent.Text
			}
			return base, true
		case agentrt.HarnessEventUsageUpdate:
			base.Kind = EventUsageUpdated
			if rev.HarnessEvent.TotalUsage != nil {
				u := convertUsage(*rev.HarnessEvent.TotalUsage)
				base.Usage = &u
			}
			return base, true
		case agentrt.HarnessEventCompacted:
			base.Kind = EventCompacted
			base.Text = rev.HarnessEvent.Text
			return base, true
		case agentrt.HarnessEventMCPStatusChanged:
			base.Kind = EventMCPStatusChanged
			if len(rev.HarnessEvent.MCPServers) > 0 {
				base.MCPServers = make([]MCPServerStatus, 0, len(rev.HarnessEvent.MCPServers))
				var parts []string
				for _, srv := range rev.HarnessEvent.MCPServers {
					name := srv.ID
					if name == "" {
						name = srv.ServerName
					}
					connected := strings.EqualFold(srv.State, "ready") || strings.EqualFold(srv.State, "connected")
					base.MCPServers = append(base.MCPServers, MCPServerStatus{
						Name:      name,
						Connected: connected,
						ToolCount: len(srv.Tools),
						Error:     srv.LastError,
					})
					st := srv.State
					if st == "" {
						st = "disconnected"
					}
					if connected {
						st = fmt.Sprintf("%s (%d tools)", st, len(srv.Tools))
					} else if srv.LastError != "" {
						st = "error: " + srv.LastError
					}
					parts = append(parts, name+": "+st)
				}
				base.Text = strings.Join(parts, "; ")
			} else {
				base.Text = rev.HarnessEvent.Text
			}
			return base, true
		}
	}
	return Event{}, false
}

// --- Internal bridges keeping public SDK API free of internal/* types ---

type sdkProviderAdapter struct {
	p       ModelProvider
	callSeq atomic.Uint64
}

func (a *sdkProviderAdapter) ID() string   { return a.p.ID() }
func (a *sdkProviderAdapter) Kind() string { return "sdk" }
func (a *sdkProviderAdapter) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsTools: true}
}

func (a *sdkProviderAdapter) Stream(ctx context.Context, req llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
	var sysParts []string
	for _, s := range req.SystemSections {
		if strings.TrimSpace(s.Text) != "" {
			sysParts = append(sysParts, s.Text)
		}
	}
	msgs := make([]ModelMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		for _, p := range m.Parts {
			switch p.Type {
			case "text":
				msgs = append(msgs, ModelMessage{Role: string(m.Role), Text: p.Text})
			case "tool_use":
				msgs = append(msgs, ModelMessage{
					Role:       string(m.Role),
					ToolCallID: p.ToolCallID,
					ToolName:   p.ToolName,
					ToolInput:  p.Input,
				})
			case "tool_result":
				msgs = append(msgs, ModelMessage{
					Role:       string(m.Role),
					Text:       p.Text,
					ToolCallID: p.ToolCallID,
					ToolName:   p.ToolName,
					IsError:    p.IsError,
				})
			}
		}
	}
	tDefs := make([]ToolDefinition, 0, len(req.Tools))
	for _, td := range req.Tools {
		tDefs = append(tDefs, ToolDefinition{
			Name:        td.Name,
			Description: td.Description,
			InputSchema: td.InputSchema,
		})
	}
	streamedText := false
	resp, err := a.p.Generate(ctx, ModelRequest{
		Model:    req.Model,
		System:   strings.Join(sysParts, "\n\n"),
		Messages: msgs,
		Tools:    tDefs,
	}, func(delta string) {
		if delta != "" {
			streamedText = true
			onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: delta})
		}
	})
	if err != nil {
		return llm.Usage{}, "", err
	}
	if !streamedText && resp.Text != "" {
		onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: resp.Text})
	}
	for _, tc := range resp.ToolCalls {
		id := tc.ID
		if id == "" {
			id = fmt.Sprintf("sdk-tc-%d", a.callSeq.Add(1))
		}
		args := tc.Args
		if len(args) == 0 {
			args = []byte(`{}`)
		}
		onEvent(llm.StreamEvent{
			Kind:       llm.EventToolCallDone,
			ToolCallID: id,
			ToolName:   tc.Name,
			Args:       args,
		})
	}
	stop := resp.StopReason
	if stop == "" {
		if len(resp.ToolCalls) > 0 {
			stop = "tool_use"
		} else {
			stop = acp.StopReasonEndTurn
		}
	}
	usage := llm.Usage{
		InputTokens:      resp.Usage.InputTokens,
		OutputTokens:     resp.Usage.OutputTokens,
		CacheReadTokens:  resp.Usage.CacheReadTokens,
		CacheWriteTokens: resp.Usage.CacheWriteTokens,
	}
	onEvent(llm.StreamEvent{Kind: llm.EventDone, StopReason: stop, Usage: &usage})
	return usage, stop, nil
}

type sdkToolAdapter struct {
	t Tool
}

func (a *sdkToolAdapter) Name() string            { return a.t.Name() }
func (a *sdkToolAdapter) Description() string     { return a.t.Description() }
func (a *sdkToolAdapter) Kind() string            { return "other" }
func (a *sdkToolAdapter) ReadOnly() bool          { return a.t.ReadOnly() }
func (a *sdkToolAdapter) Schema() json.RawMessage { return a.t.Schema() }

func (a *sdkToolAdapter) Execute(ctx context.Context, ec *tools.ExecContext, rawInput json.RawMessage) tools.ToolOutput {
	tc := ToolContext{
		WorkspaceDir: ec.Host.WorkspaceRoot(),
		ReadOnly:     ec.Host.ReadOnly(),
		RequestPermission: func(pctx context.Context, prompt PermissionPrompt) (bool, error) {
			opts := []acp.PermissionOption{
				{OptionID: "allow_once", Name: "Allow once", Kind: acp.PermissionAllowOnce},
			}
			if prompt.AllowAlways {
				opts = append(opts, acp.PermissionOption{OptionID: "allow_always", Name: "Allow always", Kind: acp.PermissionAllowAlways})
			}
			opts = append(opts, acp.PermissionOption{OptionID: "reject_once", Name: "Reject", Kind: acp.PermissionRejectOnce})
			toolName := strings.TrimSpace(prompt.ToolName)
			if toolName == "" {
				toolName = a.t.Name()
			}
			res, err := ec.Host.RequestPermission(pctx, acp.RequestPermissionParams{
				ToolCall: acp.ToolCallSummary{
					ToolCallID: prompt.ToolCallID,
					Title:      prompt.Title,
					Kind:       toolName,
					RawInput:   prompt.RawInput,
				},
				Options: opts,
			})
			if err != nil {
				return false, err
			}
			approved := res.Outcome.Outcome == "selected" && (res.Outcome.OptionID == "allow_once" || res.Outcome.OptionID == "allow_always")
			return approved, nil
		},
	}
	res := a.t.Execute(ctx, tc, rawInput)
	return tools.ToolOutput{
		Text:    res.Text,
		Title:   res.Title,
		IsError: res.IsError,
	}
}
