package bot

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/llm"
)

const (
	maxStoredMessages  = 80
	maxLLMHistoryMsgs  = 40
	maxToolResultBytes = 16 * 1024
)

// ProviderFactory constructs an llm.Provider from BotConfig and resolved API key.
type ProviderFactory func(cfg config.BotConfig, apiKey string) (llm.Provider, error)

// Options configures a Dodo Bot Session.
type Options struct {
	BotID           string
	Ops             WorkbenchOps
	ProfileProvider func() (config.BotProfile, string) // optional: returns active BotProfile + stored key
	ConfigProvider  func() (config.BotConfig, string)  // legacy fallback when ProfileProvider is nil
	ProviderFactory ProviderFactory                    // optional override for tests
	OnEvent         func(Event)                        // optional event callback
}

// Session manages a single persistent Dodo Operator Bot conversation (LLM or Harness).
type Session struct {
	botID           string
	ops             WorkbenchOps
	profProvider    func() (config.BotProfile, string)
	providerFactory ProviderFactory
	onEvent         func(Event)

	toolsByName map[string]botTool
	toolsOrder  []botTool

	idSeq atomic.Uint64

	mu              sync.Mutex
	messages        []appport.BotMessage
	llmHistory      []llm.Message
	busy            bool
	lastError       string
	revision        uint64
	permissionMode  string // "" means inherit from profile.EffectivePermissionMode() (default bypass)
	selfPaneUID     string
	selfPaneRef     string
	backingPaneUID  string
	backingPaneRef  string
	backingPrompted bool
	cancelTurn      context.CancelFunc
	turnDone        chan struct{}
	pendingConfirm  *appport.BotPendingConfirm
	confirmCh       chan bool
	closed          bool
}

// NewSession creates a lightweight Dodo Operator Bot session backed by ops.
func NewSession(opts Options) *Session {
	profProvider := opts.ProfileProvider
	if profProvider == nil {
		if opts.ConfigProvider != nil {
			profProvider = func() (config.BotProfile, string) {
				cfg, key := opts.ConfigProvider()
				return profileFromLegacyBotConfig(opts.BotID, cfg), key
			}
		} else {
			profProvider = func() (config.BotProfile, string) {
				return profileFromLegacyBotConfig(opts.BotID, config.DefaultBotConfig()), ""
			}
		}
	}
	s := &Session{
		botID:           strings.TrimSpace(opts.BotID),
		ops:             opts.Ops,
		profProvider:    profProvider,
		providerFactory: opts.ProviderFactory,
		onEvent:         opts.OnEvent,
		toolsByName:     make(map[string]botTool),
	}
	if s.botID == "" {
		s.botID = config.DefaultBotID
	}
	if s.providerFactory == nil {
		s.providerFactory = defaultProviderFactory
	}
	if opts.Ops != nil {
		all := make([]botTool, 0, 52)
		all = append(all, registerMuxTools(opts.Ops, s.selfPane)...)
		all = append(all, registerOrchTools(opts.Ops)...)
		all = append(all, registerCollabTools(opts.Ops)...)
		all = append(all, registerObserveTools(opts.Ops)...)
		for _, t := range all {
			s.toolsByName[t.Name] = t
			s.toolsOrder = append(s.toolsOrder, t)
		}
	}
	return s
}

func profileFromLegacyBotConfig(botID string, cfg config.BotConfig) config.BotProfile {
	id := strings.TrimSpace(botID)
	if id == "" {
		id = config.DefaultBotID
	}
	return config.BotProfile{
		ID:                 id,
		Name:               "Dodo Bot",
		Driver:             config.BotDriverLLM,
		Enabled:            cfg.Enabled,
		Kind:               cfg.Kind,
		BaseURL:            cfg.BaseURL,
		APIKeyEnv:          cfg.APIKeyEnv,
		Model:              cfg.Model,
		Headers:            cfg.Headers,
		AllowInsecureHTTP:  cfg.AllowInsecureHTTP,
		MaxSteps:           cfg.MaxSteps,
		TimeoutSec:         cfg.TimeoutSec,
		PermissionMode:     cfg.EffectivePermissionMode(),
		ConfirmDestructive: cfg.ConfirmDestructive,
	}
}

func (s *Session) selfPane() (string, string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.selfPaneUID, s.selfPaneRef
}

func (s *Session) nextID(prefix string) string {
	return fmt.Sprintf("%s_%d", prefix, s.idSeq.Add(1))
}

func (s *Session) emit(ev Event) {
	if s == nil || s.onEvent == nil {
		return
	}
	if ev.BotID == "" {
		ev.BotID = s.botID
	}
	s.onEvent(ev)
}

func (s *Session) currentProfile() (config.BotProfile, config.BotConfig, string, string, bool) {
	prof, storedKey := s.profProvider()
	if prof.ID == "" {
		prof.ID = s.botID
	}
	if prof.Name == "" {
		prof.Name = "Dodo Bot"
	}
	cfg := prof.ToBotConfig()
	if prof.EffectiveDriver() == config.BotDriverHarness {
		configured := prof.IsEnabled() && prof.EffectiveHarness() != ""
		return prof, cfg, "", "harness", configured
	}
	key, keySrc := config.ResolveBotAPIKey(cfg, storedKey)
	configured := cfg.IsEnabled() && strings.TrimSpace(cfg.Model) != "" && (key != "" || keySrc == "local" || keySrc == "headers")
	return prof, cfg, key, keySrc, configured
}

func (s *Session) effectivePermissionModeLocked(prof config.BotProfile) string {
	if s.permissionMode != "" {
		return config.NormalizeBotPermissionMode(s.permissionMode)
	}
	return prof.EffectivePermissionMode()
}

func resolveTurnPermissionMode(req appport.BotSendRequest, sessionMode string, prof config.BotProfile) string {
	if raw := strings.TrimSpace(req.PermissionMode); raw != "" {
		return config.NormalizeBotPermissionMode(raw)
	}
	if req.ReadOnly {
		return config.BotPermReadOnly
	}
	if req.AutoApprove {
		return config.BotPermBypass
	}
	if sessionMode != "" {
		return config.NormalizeBotPermissionMode(sessionMode)
	}
	return prof.EffectivePermissionMode()
}

// Summary builds a lightweight sidebar/list summary without cloning all messages.
func (s *Session) Summary(isDefault bool) appport.BotSummary {
	prof, cfg, _, _, configured := s.currentProfile()
	s.mu.Lock()
	defer s.mu.Unlock()
	return appport.BotSummary{
		ID:             prof.ID,
		Name:           prof.Name,
		Driver:         prof.EffectiveDriver(),
		Harness:        prof.EffectiveHarness(),
		Kind:           cfg.EffectiveKind(),
		Model:          strings.TrimSpace(cfg.Model),
		PermissionMode: s.effectivePermissionModeLocked(prof),
		Enabled:        prof.IsEnabled(),
		Configured:     configured,
		Default:        isDefault,
		Busy:           s.busy,
		BackingPaneUID: s.backingPaneUID,
		BackingPaneRef: s.backingPaneRef,
		SelfPaneUID:    s.selfPaneUID,
		SelfPaneRef:    s.selfPaneRef,
		LastError:      s.lastError,
	}
}

// Snapshot returns an immutable copy of the current Bot conversation state.
func (s *Session) Snapshot() appport.BotSnapshot {
	prof, cfg, _, _, configured := s.currentProfile()
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.snapshotLocked(prof, cfg, configured)
}

func (s *Session) snapshotLocked(prof config.BotProfile, cfg config.BotConfig, configured bool) appport.BotSnapshot {
	msgs := make([]appport.BotMessage, len(s.messages))
	for i, m := range s.messages {
		cp := m
		if len(m.Tools) > 0 {
			cp.Tools = append([]appport.BotToolCall(nil), m.Tools...)
		}
		msgs[i] = cp
	}
	var pc *appport.BotPendingConfirm
	if s.pendingConfirm != nil {
		cp := *s.pendingConfirm
		pc = &cp
	}
	return appport.BotSnapshot{
		BotID:          prof.ID,
		Name:           prof.Name,
		Driver:         prof.EffectiveDriver(),
		Harness:        prof.EffectiveHarness(),
		Configured:     configured,
		Enabled:        prof.IsEnabled(),
		Kind:           cfg.EffectiveKind(),
		Model:          strings.TrimSpace(cfg.Model),
		PermissionMode: s.effectivePermissionModeLocked(prof),
		Busy:           s.busy,
		LastError:      s.lastError,
		Revision:       s.revision,
		SelfPaneUID:    s.selfPaneUID,
		SelfPaneRef:    s.selfPaneRef,
		BackingPaneUID: s.backingPaneUID,
		BackingPaneRef: s.backingPaneRef,
		Messages:       msgs,
		PendingConfirm: pc,
	}
}

// BindPane records the PaneBot UI pane coordinates presenting this session.
func (s *Session) BindPane(uid, ref string) appport.BotActionResult {
	s.mu.Lock()
	changed := false
	if uid = strings.TrimSpace(uid); uid != "" && uid != s.selfPaneUID {
		s.selfPaneUID = uid
		changed = true
	}
	if ref = strings.TrimSpace(ref); ref != "" && ref != s.selfPaneRef {
		s.selfPaneRef = ref
		changed = true
	}
	if changed {
		s.revision++
	}
	s.mu.Unlock()
	if changed {
		s.emit(Event{Type: "bot.updated", Detail: "bind_pane"})
	}
	snap := s.Snapshot()
	return appport.BotActionResult{OK: true, Busy: snap.Busy, Message: "bound", Snapshot: &snap}
}

// SetPermissionMode updates the session's active permission mode (bypass/confirm/read-only).
func (s *Session) SetPermissionMode(mode string) appport.BotActionResult {
	norm := config.NormalizeBotPermissionMode(mode)
	var closeUID string
	s.mu.Lock()
	prev := s.permissionMode
	s.permissionMode = norm
	if prev != norm {
		s.revision++
		if !s.busy && s.backingPaneUID != "" {
			closeUID = s.backingPaneUID
			s.backingPaneUID = ""
			s.backingPaneRef = ""
			s.backingPrompted = false
		}
	}
	s.mu.Unlock()
	if closeUID != "" && s.ops != nil {
		_ = s.ops.CloseBotBackingPane(context.Background(), closeUID)
	}
	s.emit(Event{Type: "bot.updated", Detail: "mode:" + norm})
	snap := s.Snapshot()
	return appport.BotActionResult{OK: true, Busy: snap.Busy, Message: norm, Snapshot: &snap}
}

// Send starts a Bot operator turn asynchronously and returns the updated snapshot.
func (s *Session) Send(ctx context.Context, req appport.BotSendRequest) (appport.BotActionResult, error) {
	prompt := strings.TrimSpace(req.Prompt)
	if prompt == "" {
		return appport.BotActionResult{}, appport.NewError(appport.CodeInvalidArgument, "prompt is required")
	}
	if s.ops == nil {
		return appport.BotActionResult{}, appport.NewError(appport.CodeUnavailable, "workbench operations unavailable")
	}
	prof, cfg, apiKey, keySrc, configured := s.currentProfile()
	if !prof.IsEnabled() {
		return appport.BotActionResult{}, appport.NewError(appport.CodeUnavailable, fmt.Sprintf("Bot %q is disabled in settings", prof.Name))
	}

	driver := prof.EffectiveDriver()
	var provider llm.Provider
	if driver == config.BotDriverHarness {
		if prof.EffectiveHarness() == "" {
			return appport.BotActionResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("Bot %q has driver=harness but no harness selected", prof.Name))
		}
	} else {
		if strings.TrimSpace(cfg.Model) == "" {
			return appport.BotActionResult{}, appport.NewError(appport.CodeUnavailable, "Dodo Bot model is not configured (open Settings -> Bot or set bot.model in config.json)")
		}
		if apiKey == "" && keySrc != "local" && keySrc != "headers" {
			envName := cfg.APIKeyEnv
			if envName == "" {
				envName = config.DefaultBotAPIKeyEnv(cfg.EffectiveKind())
			}
			return appport.BotActionResult{}, appport.NewError(appport.CodeUnavailable, fmt.Sprintf("Dodo Bot API key missing (run 'dodo config bot-key set' or set %s)", envName))
		}
		var err error
		provider, err = s.providerFactory(cfg, apiKey)
		if err != nil {
			return appport.BotActionResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("init bot provider: %v", err))
		}
	}

	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()
		return appport.BotActionResult{}, appport.NewError(appport.CodeUnavailable, "Dodo Bot session is closed")
	}
	if s.busy {
		s.mu.Unlock()
		return appport.BotActionResult{}, appport.NewError(appport.CodeBusy, "Dodo Bot is already running a turn; cancel or wait first")
	}
	if uid := strings.TrimSpace(req.SelfPaneUID); uid != "" {
		s.selfPaneUID = uid
	}
	if ref := strings.TrimSpace(req.SelfPaneRef); ref != "" {
		s.selfPaneRef = ref
	}
	turnMode := resolveTurnPermissionMode(req, s.permissionMode, prof)
	turnCtx, cancel := context.WithCancel(context.Background())
	_ = ctx
	done := make(chan struct{})
	s.busy = true
	s.lastError = ""
	s.cancelTurn = cancel
	s.turnDone = done
	s.pendingConfirm = nil
	s.confirmCh = nil

	now := time.Now()
	userMsg := appport.BotMessage{
		ID:        s.nextID("bm"),
		Role:      "user",
		Text:      prompt,
		CreatedAt: now,
		Finished:  true,
	}
	assistMsg := appport.BotMessage{
		ID:        s.nextID("bm"),
		Role:      "assistant",
		CreatedAt: now,
		Finished:  false,
	}
	s.messages = append(s.messages, userMsg, assistMsg)
	s.trimMessagesLocked()
	if driver == config.BotDriverLLM {
		s.llmHistory = append(s.llmHistory, llm.Message{
			Role:  llm.RoleUser,
			Parts: []llm.ContentPart{{Type: "text", Text: prompt}},
		})
		s.trimHistoryLocked()
	}
	s.revision++
	snap := s.snapshotLocked(prof, cfg, configured)
	assistID := assistMsg.ID
	s.mu.Unlock()

	s.emit(Event{Type: "bot.updated", TurnID: assistID, Detail: "started"})

	if driver == config.BotDriverHarness {
		go s.runHarnessTurn(turnCtx, done, prof, req, turnMode, assistID)
	} else {
		go s.runTurn(turnCtx, done, provider, prof, cfg, req, turnMode, assistID)
	}

	return appport.BotActionResult{
		OK:       true,
		Busy:     true,
		Message:  "started",
		Snapshot: &snap,
	}, nil
}

// WaitIdle waits until any currently executing Bot turn finishes (useful for tests/shutdown).
func (s *Session) WaitIdle(ctx context.Context) error {
	s.mu.Lock()
	done := s.turnDone
	busy := s.busy
	s.mu.Unlock()
	if !busy || done == nil {
		return nil
	}
	select {
	case <-done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Cancel aborts an in-flight Bot turn and denies any pending destructive confirmation.
func (s *Session) Cancel() appport.BotActionResult {
	s.mu.Lock()
	cancel := s.cancelTurn
	ch := s.confirmCh
	s.confirmCh = nil
	s.pendingConfirm = nil
	wasBusy := s.busy
	s.revision++
	s.mu.Unlock()

	if ch != nil {
		select {
		case ch <- false:
		default:
		}
	}
	if cancel != nil {
		cancel()
	}
	if wasBusy {
		s.emit(Event{Type: "bot.updated", Detail: "cancelling"})
	}
	snap := s.Snapshot()
	return appport.BotActionResult{OK: true, Busy: snap.Busy, Message: "cancelled", Snapshot: &snap}
}

// Clear resets the Bot conversation history (cancelling any active turn first
// and tearing down any backing harness PTY so context starts fresh).
func (s *Session) Clear(ctx context.Context) (appport.BotActionResult, error) {
	if err := s.stopAndReset(ctx, true); err != nil {
		return appport.BotActionResult{}, err
	}
	s.emit(Event{Type: "bot.updated", Detail: "cleared"})
	snap := s.Snapshot()
	return appport.BotActionResult{OK: true, Message: "cleared", Snapshot: &snap}, nil
}

// Restart cancels any active turn, closes any backing harness PTY, and leaves
// the Bot ready to launch a clean session on the next message.
func (s *Session) Restart(ctx context.Context) (appport.BotActionResult, error) {
	if err := s.stopAndReset(ctx, false); err != nil {
		return appport.BotActionResult{}, err
	}
	s.emit(Event{Type: "bot.updated", Detail: "restarted"})
	snap := s.Snapshot()
	return appport.BotActionResult{OK: true, Message: "restarted", Snapshot: &snap}, nil
}

func (s *Session) stopAndReset(ctx context.Context, clearHistory bool) error {
	if ctx == nil {
		ctx = context.Background()
	}
	var closeUID string
	for {
		s.mu.Lock()
		if !s.busy {
			if clearHistory {
				s.messages = nil
			}
			s.llmHistory = nil
			s.lastError = ""
			s.pendingConfirm = nil
			s.confirmCh = nil
			closeUID = s.backingPaneUID
			s.backingPaneUID = ""
			s.backingPaneRef = ""
			s.backingPrompted = false
			s.revision++
			s.mu.Unlock()
			break
		}
		cancel := s.cancelTurn
		ch := s.confirmCh
		done := s.turnDone
		s.confirmCh = nil
		s.pendingConfirm = nil
		s.revision++
		s.mu.Unlock()
		if ch != nil {
			select {
			case ch <- false:
			default:
			}
		}
		if cancel != nil {
			cancel()
		}
		if done != nil {
			select {
			case <-done:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
	}
	if closeUID != "" && s.ops != nil {
		_ = s.ops.CloseBotBackingPane(ctx, closeUID)
	}
	return nil
}

// Confirm approves or denies the pending destructive tool call matching req.ConfirmID.
func (s *Session) Confirm(req appport.BotConfirmRequest) (appport.BotActionResult, error) {
	s.mu.Lock()
	pc := s.pendingConfirm
	ch := s.confirmCh
	if pc == nil || ch == nil {
		s.mu.Unlock()
		return appport.BotActionResult{}, appport.NewError(appport.CodeNotFound, "no pending confirmation")
	}
	if id := strings.TrimSpace(req.ConfirmID); id != "" && id != pc.ID {
		s.mu.Unlock()
		return appport.BotActionResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("confirmation id mismatch: got %q, want %q", id, pc.ID))
	}
	s.pendingConfirm = nil
	s.confirmCh = nil
	s.revision++
	s.mu.Unlock()

	select {
	case ch <- req.Allow:
	default:
	}
	detail := "denied"
	if req.Allow {
		detail = "allowed"
	}
	s.emit(Event{Type: "bot.updated", Detail: "confirm:" + detail})
	snap := s.Snapshot()
	return appport.BotActionResult{OK: true, Busy: snap.Busy, Message: detail, Snapshot: &snap}, nil
}

// Close cancels any running turn, closes any backing PTY, and prevents future turns.
func (s *Session) Close() {
	s.mu.Lock()
	s.closed = true
	cancel := s.cancelTurn
	ch := s.confirmCh
	s.confirmCh = nil
	s.pendingConfirm = nil
	closeUID := s.backingPaneUID
	s.backingPaneUID = ""
	s.backingPaneRef = ""
	s.backingPrompted = false
	s.mu.Unlock()
	if ch != nil {
		select {
		case ch <- false:
		default:
		}
	}
	if cancel != nil {
		cancel()
	}
	if closeUID != "" && s.ops != nil {
		_ = s.ops.CloseBotBackingPane(context.Background(), closeUID)
	}
}

func (s *Session) finishTurn(assistID string, finalErr error) {
	s.mu.Lock()
	if idx := s.findMessageIndexLocked(assistID); idx >= 0 {
		s.messages[idx].Finished = true
		if finalErr != nil && s.messages[idx].Text == "" && !errors.Is(finalErr, context.Canceled) {
			s.messages[idx].Text = "Error: " + finalErr.Error()
		}
	}
	if finalErr != nil && !errors.Is(finalErr, context.Canceled) {
		s.lastError = finalErr.Error()
	}
	s.busy = false
	s.cancelTurn = nil
	s.pendingConfirm = nil
	s.confirmCh = nil
	s.revision++
	s.mu.Unlock()

	if finalErr != nil {
		s.emit(Event{Type: "bot.error", TurnID: assistID, Detail: finalErr.Error(), Text: finalErr.Error()})
	} else {
		s.emit(Event{Type: "bot.done", TurnID: assistID, Detail: "completed"})
	}
}

func (s *Session) runTurn(ctx context.Context, done chan struct{}, provider llm.Provider, prof config.BotProfile, cfg config.BotConfig, req appport.BotSendRequest, turnMode string, assistID string) {
	defer close(done)
	var finalErr error
	defer func() {
		if r := recover(); r != nil {
			finalErr = fmt.Errorf("bot panic: %v", r)
		}
		s.finishTurn(assistID, finalErr)
	}()

	var wsSnap *appport.WorkspaceSnapshot
	if snap, err := s.ops.ListWorkspaces(ctx); err == nil {
		wsSnap = &snap
	}
	selfUID, selfRef := s.selfPane()
	readOnly := turnMode == config.BotPermReadOnly
	sysPrompt := buildSystemPrompt(promptContext{
		BotID:           prof.ID,
		BotName:         prof.Name,
		PermissionMode:  turnMode,
		SelfPaneUID:     selfUID,
		SelfPaneRef:     selfRef,
		ActiveWorkspace: req.Workspace,
		Snapshot:        wsSnap,
	})
	toolSpecs := s.toolSpecs(readOnly)
	maxSteps := cfg.EffectiveMaxSteps()

	for step := 0; step < maxSteps; step++ {
		if ctx.Err() != nil {
			finalErr = ctx.Err()
			return
		}
		s.mu.Lock()
		histCopy := make([]llm.Message, len(s.llmHistory))
		copy(histCopy, s.llmHistory)
		s.mu.Unlock()

		var stepText strings.Builder
		var thinkingBlocks []llm.ContentPart
		type pendingCall struct {
			id        string
			name      string
			args      json.RawMessage
			signature string
			invalid   bool
			errMsg    string
		}
		var calls []pendingCall

		streamReq := llm.StreamRequest{
			Model:          strings.TrimSpace(cfg.Model),
			SystemSections: []llm.SystemSection{{Text: sysPrompt, CachePoint: true}},
			Messages:       histCopy,
			Tools:          toolSpecs,
		}
		_, _, err := provider.Stream(ctx, streamReq, func(ev llm.StreamEvent) {
			switch ev.Kind {
			case llm.EventTextDelta:
				if ev.Text == "" {
					return
				}
				stepText.WriteString(ev.Text)
				s.mu.Lock()
				if idx := s.findMessageIndexLocked(assistID); idx >= 0 {
					s.messages[idx].Text += ev.Text
				}
				s.revision++
				s.mu.Unlock()
				s.emit(Event{Type: "bot.delta", TurnID: assistID, Text: ev.Text})
			case llm.EventThinkingBlockDone:
				if ev.Block != nil {
					thinkingBlocks = append(thinkingBlocks, *ev.Block)
				}
			case llm.EventToolCallDone:
				calls = append(calls, pendingCall{
					id:        ev.ToolCallID,
					name:      ev.ToolName,
					args:      ev.Args,
					signature: ev.Signature,
					invalid:   ev.ArgsInvalid,
					errMsg:    ev.ArgsError,
				})
			}
		})
		if err != nil {
			finalErr = err
			return
		}

		assistParts := append([]llm.ContentPart(nil), thinkingBlocks...)
		if txt := stepText.String(); txt != "" {
			assistParts = append(assistParts, llm.ContentPart{Type: "text", Text: txt})
		}
		for i := range calls {
			if calls[i].id == "" {
				calls[i].id = s.nextID("tc")
			}
			assistParts = append(assistParts, llm.ContentPart{
				Type:       "tool_use",
				ToolCallID: calls[i].id,
				ToolName:   calls[i].name,
				Input:      calls[i].args,
				Signature:  calls[i].signature,
			})
		}
		if len(calls) == 0 {
			if len(assistParts) > 0 {
				s.mu.Lock()
				s.llmHistory = append(s.llmHistory, llm.Message{Role: llm.RoleAssistant, Parts: assistParts})
				s.trimHistoryLocked()
				s.mu.Unlock()
			}
			return
		}
		if ctx.Err() != nil {
			finalErr = ctx.Err()
			return
		}

		// Execute all calls, guaranteeing every tool_use gets a paired tool_result
		// even if cancelled mid-loop or if a tool handler panics.
		resultParts := make([]llm.ContentPart, 0, len(calls))
		for _, c := range calls {
			if ctx.Err() != nil {
				finalErr = ctx.Err()
				resultParts = append(resultParts, llm.ContentPart{
					Type:       "tool_result",
					ToolCallID: c.id,
					ToolName:   c.name,
					Text:       "cancelled: " + ctx.Err().Error(),
					IsError:    true,
				})
				continue
			}
			outText, isErr := s.executeToolCall(ctx, turnMode, assistID, c.id, c.name, c.args, c.invalid, c.errMsg)
			resultParts = append(resultParts, llm.ContentPart{
				Type:       "tool_result",
				ToolCallID: c.id,
				ToolName:   c.name,
				Text:       outText,
				IsError:    isErr,
			})
		}

		s.mu.Lock()
		s.llmHistory = append(s.llmHistory,
			llm.Message{Role: llm.RoleAssistant, Parts: assistParts},
			llm.Message{Role: llm.RoleTool, Parts: resultParts},
		)
		s.trimHistoryLocked()
		s.mu.Unlock()
		if finalErr != nil {
			return
		}
	}

	limitNote := fmt.Sprintf("\n[Stopped after reaching max steps limit (%d).]", maxSteps)
	s.mu.Lock()
	if idx := s.findMessageIndexLocked(assistID); idx >= 0 {
		s.messages[idx].Text += limitNote
	}
	s.revision++
	s.mu.Unlock()
	s.emit(Event{Type: "bot.delta", TurnID: assistID, Text: limitNote})
}

func (s *Session) executeToolCall(
	ctx context.Context,
	turnMode string,
	assistID, callID, name string,
	args json.RawMessage,
	invalid bool,
	invalidReason string,
) (string, bool) {
	if callID == "" {
		callID = s.nextID("tc")
	}
	rec := appport.BotToolCall{
		ID:     callID,
		Name:   name,
		Args:   truncateText(string(args), 512),
		Status: "running",
	}
	s.upsertToolCall(assistID, rec)
	s.emit(Event{Type: "bot.tool", TurnID: assistID, Detail: name, Tool: &rec})

	if invalid {
		return s.finishToolCall(assistID, rec, time.Now(), "invalid tool arguments: "+invalidReason, true, "error")
	}
	tool, ok := s.toolsByName[name]
	if !ok {
		return s.finishToolCall(assistID, rec, time.Now(), fmt.Sprintf("unknown tool %q (Dodo Bot only operates the Dodo workbench)", name), true, "error")
	}
	if turnMode == config.BotPermReadOnly && !tool.ReadOnly {
		return s.finishToolCall(assistID, rec, time.Now(), fmt.Sprintf("tool %q is disabled in read-only mode", name), true, "denied")
	}

	if turnMode == config.BotPermConfirm && tool.Destructive != nil {
		if needs, summary, detail := tool.Destructive(args); needs {
			allowed, err := s.awaitConfirmation(ctx, assistID, rec, name, summary, detail)
			if err != nil {
				return s.finishToolCall(assistID, rec, time.Now(), "confirmation cancelled: "+err.Error(), true, "denied")
			}
			if !allowed {
				return s.finishToolCall(assistID, rec, time.Now(), `{"denied":true,"reason":"user declined destructive operation"}`, true, "denied")
			}
			rec.Status = "running"
			s.upsertToolCall(assistID, rec)
			s.emit(Event{Type: "bot.tool", TurnID: assistID, Detail: name, Tool: &rec})
		}
	}
	if ctx.Err() != nil {
		return s.finishToolCall(assistID, rec, time.Now(), "cancelled: "+ctx.Err().Error(), true, "denied")
	}

	start := time.Now()
	val, err := safeExecuteTool(ctx, tool, args)
	if err != nil {
		return s.finishToolCall(assistID, rec, start, err.Error(), true, "error")
	}
	raw, mErr := json.Marshal(val)
	if mErr != nil {
		return s.finishToolCall(assistID, rec, start, fmt.Sprintf("marshal tool result: %v", mErr), true, "error")
	}
	return s.finishToolCall(assistID, rec, start, truncateText(string(raw), maxToolResultBytes), false, "done")
}

func (s *Session) awaitConfirmation(ctx context.Context, assistID string, rec appport.BotToolCall, toolName, summary, detail string) (bool, error) {
	ch := make(chan bool, 1)
	confirmID := s.nextID("cf")
	if assistID != "" {
		confirmID = assistID + ":" + confirmID
	}
	pc := appport.BotPendingConfirm{
		ID:        confirmID,
		ToolName:  toolName,
		Summary:   summary,
		Detail:    truncateText(detail, 512),
		CreatedAt: time.Now(),
	}
	rec.Status = "pending_confirm"

	s.mu.Lock()
	if ctx.Err() != nil {
		s.mu.Unlock()
		return false, ctx.Err()
	}
	s.pendingConfirm = &pc
	s.confirmCh = ch
	s.upsertToolCallLocked(assistID, rec)
	s.revision++
	s.mu.Unlock()

	s.emit(Event{Type: "bot.confirm", TurnID: assistID, Detail: pc.ID, Text: pc.Summary, Tool: &rec, Confirm: &pc})

	select {
	case allow := <-ch:
		return allow, nil
	case <-ctx.Done():
		s.mu.Lock()
		if s.pendingConfirm != nil && s.pendingConfirm.ID == pc.ID {
			s.pendingConfirm = nil
			s.confirmCh = nil
			s.revision++
		}
		s.mu.Unlock()
		return false, ctx.Err()
	}
}

func (s *Session) finishToolCall(assistID string, rec appport.BotToolCall, started time.Time, text string, isErr bool, status string) (string, bool) {
	rec.Status = status
	rec.IsError = isErr
	rec.DurationMs = time.Since(started).Milliseconds()
	rec.Result = truncateText(text, 600)
	s.upsertToolCall(assistID, rec)
	s.emit(Event{Type: "bot.tool", TurnID: assistID, Detail: rec.Name, Tool: &rec})
	return text, isErr
}

func (s *Session) toolSpecs(readOnly bool) []llm.ToolSpec {
	specs := make([]llm.ToolSpec, 0, len(s.toolsOrder))
	for _, t := range s.toolsOrder {
		if readOnly && !t.ReadOnly {
			continue
		}
		specs = append(specs, llm.ToolSpec{
			Name:        t.Name,
			Description: t.Description,
			InputSchema: t.Schema,
		})
	}
	return specs
}

func (s *Session) findMessageIndexLocked(id string) int {
	for i := len(s.messages) - 1; i >= 0; i-- {
		if s.messages[i].ID == id {
			return i
		}
	}
	return -1
}

func (s *Session) upsertToolCall(assistID string, tc appport.BotToolCall) {
	s.mu.Lock()
	s.upsertToolCallLocked(assistID, tc)
	s.revision++
	s.mu.Unlock()
}

func (s *Session) upsertToolCallLocked(assistID string, tc appport.BotToolCall) {
	idx := s.findMessageIndexLocked(assistID)
	if idx < 0 {
		return
	}
	tools := s.messages[idx].Tools
	for i := range tools {
		if tools[i].ID == tc.ID {
			tools[i] = tc
			return
		}
	}
	s.messages[idx].Tools = append(tools, tc)
}

func (s *Session) trimMessagesLocked() {
	if len(s.messages) > maxStoredMessages {
		s.messages = append([]appport.BotMessage(nil), s.messages[len(s.messages)-maxStoredMessages:]...)
	}
}

func (s *Session) trimHistoryLocked() {
	if len(s.llmHistory) <= maxLLMHistoryMsgs {
		return
	}
	lastUser := -1
	for i := len(s.llmHistory) - 1; i >= 0; i-- {
		if s.llmHistory[i].Role == llm.RoleUser {
			lastUser = i
			break
		}
	}
	if lastUser <= 0 {
		return // Never slice inside the active turn's tool_use/tool_result pairs.
	}
	cut := min(len(s.llmHistory)-maxLLMHistoryMsgs, lastUser)
	for cut < lastUser && s.llmHistory[cut].Role != llm.RoleUser {
		cut++
	}
	if cut > 0 && cut <= lastUser && s.llmHistory[cut].Role == llm.RoleUser {
		s.llmHistory = append([]llm.Message(nil), s.llmHistory[cut:]...)
	}
}
