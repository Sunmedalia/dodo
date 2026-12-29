package server

import (
	"context"
	"fmt"
	"maps"
	"strings"
	"sync"

	"dodo/internal/appport"
	"dodo/internal/bot"
	"dodo/internal/config"
	"dodo/internal/core/events"
	"dodo/internal/server/muxrpc"
)

var (
	_ muxrpc.BotBackend = (*BotService)(nil)
	_ bot.WorkbenchOps  = (*botWorkbenchAdapter)(nil)
)

// BotService owns the multi-bot Manager on the server/daemon and exposes
// muxrpc.BotBackend + appport.BotPort backed exclusively by Dodo's framework
// control services.
type BotService struct {
	disp       *ControlDispatcher
	mgr        *bot.Manager
	profileMu  sync.Mutex // serialize profile mutations and in-memory publication
	mu         sync.RWMutex
	memBotKeys map[string]string
	stopCh     chan struct{}
	stopOnce   sync.Once
}

// NewBotService creates a BotService attached to disp.
func NewBotService(disp *ControlDispatcher) *BotService {
	return newBotService(disp, nil)
}

// NewBotServiceWithProviderFactory creates a BotService using a custom LLM
// provider factory (intended for deterministic server tests).
func NewBotServiceWithProviderFactory(disp *ControlDispatcher, factory bot.ProviderFactory) *BotService {
	return newBotService(disp, factory)
}

func newBotService(disp *ControlDispatcher, factory bot.ProviderFactory) *BotService {
	if disp == nil || disp.m == nil || disp.k == nil {
		return &BotService{disp: disp}
	}
	svc := &BotService{
		disp:       disp,
		memBotKeys: make(map[string]string),
		stopCh:     make(chan struct{}),
	}
	adapter := &botWorkbenchAdapter{
		disp:  disp,
		local: &localAppClient{m: disp.m, disp: disp},
	}
	svc.mgr = bot.NewManager(bot.ManagerOptions{
		Ops:              adapter,
		ProfilesProvider: svc.loadBotProfiles,
		ProviderFactory:  factory,
		OnEvent:          svc.publishEvent,
	})
	svc.watchEvents()
	return svc
}

func (s *BotService) watchEvents() {
	if s == nil || s.disp == nil || s.disp.k == nil || s.disp.k.Events() == nil {
		return
	}
	_, evCh, unsub := s.disp.k.Events().SubscribeWithReplay(0, 32, 0, false, false)
	go func() {
		defer unsub()
		for {
			select {
			case <-s.stopCh:
				return
			case ev, ok := <-evCh:
				if !ok {
					return
				}
				if ev.Type == "pane.exited" && ev.BotID != "" && s.mgr != nil {
					code := 0
					if ev.ExitCode != nil {
						code = *ev.ExitCode
					}
					s.mgr.NotifyBackingPaneExited(ev.BotID, ev.PaneUID, code)
				}
			}
		}
	}()
}

func (s *BotService) loadBotProfiles() ([]config.BotProfile, map[string]string, string) {
	if s == nil || s.disp == nil || s.disp.k == nil {
		def := config.DefaultBotConfig().ToProfile(config.DefaultBotID)
		return []config.BotProfile{def}, nil, def.ID
	}
	cfg := s.disp.k.Config()
	profs := cfg.EffectiveBots()
	keys := make(map[string]string)
	// A deleted credential must never reappear from a stale config snapshot.
	if strings.TrimSpace(cfg.FilePath) == "" {
		maps.Copy(keys, cfg.BotAPIKeys)
	} else if diskKeys, err := config.LoadBotAPIKeys(cfg.FilePath); err == nil {
		maps.Copy(keys, diskKeys)
	}
	if s.disp.wb != nil {
		if defKey := s.disp.wb.storedBotAPIKey(cfg.FilePath); defKey != "" {
			keys[config.DefaultBotID] = defKey
		} else if cfg.FilePath != "" {
			delete(keys, config.DefaultBotID)
		}
	}
	s.mu.RLock()
	for id, v := range s.memBotKeys {
		if v == "" {
			delete(keys, id)
		} else {
			keys[id] = v
		}
	}
	s.mu.RUnlock()
	return profs, keys, config.DefaultBotID
}

func (s *BotService) publishEvent(ev bot.Event) {
	if s == nil || s.disp == nil || s.disp.k == nil {
		return
	}
	detail := ev.Detail
	text := ev.Text
	switch ev.Type {
	case "bot.delta", "bot.done", "bot.error":
		if ev.TurnID != "" {
			detail = ev.TurnID
		}
	case "bot.tool":
		if ev.Tool != nil {
			detail = ev.Tool.Name + ":" + ev.Tool.Status
			if text == "" {
				if ev.Tool.Result != "" {
					text = ev.Tool.Result
				} else {
					text = ev.Tool.Args
				}
			}
		}
	}
	s.disp.k.PublishEvent(events.Event{
		Type:   ev.Type,
		BotID:  ev.BotID,
		Detail: detail,
		Text:   text,
	})
}

func (s *BotService) requireManager() error {
	if s == nil || s.mgr == nil {
		return appport.NewError(appport.CodeUnavailable, "Dodo Bot service unavailable")
	}
	return nil
}

// BotList returns summaries for all configured Bots.
func (s *BotService) BotList(ctx context.Context) (appport.BotListResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotListResult{}, mapControlErr(ctx.Err())
	}
	if err := s.requireManager(); err != nil {
		return appport.BotListResult{}, err
	}
	return s.mgr.List(), nil
}

// BotSnapshot returns the requested Bot session snapshot (default Bot when botID is empty).
func (s *BotService) BotSnapshot(ctx context.Context, botID string) (appport.BotSnapshot, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotSnapshot{}, mapControlErr(ctx.Err())
	}
	if err := s.requireManager(); err != nil {
		return appport.BotSnapshot{}, err
	}
	snap, err := s.mgr.Snapshot(botID)
	return snap, mapControlErr(err)
}

// BotSend starts a new asynchronous turn on the selected Bot.
func (s *BotService) BotSend(ctx context.Context, req appport.BotSendRequest) (appport.BotActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotActionResult{}, mapControlErr(ctx.Err())
	}
	if err := s.requireManager(); err != nil {
		return appport.BotActionResult{}, err
	}
	// Do not start a turn between publishing a profile and clearing the
	// session's previous permission override.
	s.profileMu.Lock()
	defer s.profileMu.Unlock()
	res, err := s.mgr.Send(ctx, req)
	return res, mapControlErr(err)
}

// BotCancel aborts any active turn on the selected Bot.
func (s *BotService) BotCancel(ctx context.Context, botID string) (appport.BotActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotActionResult{}, mapControlErr(ctx.Err())
	}
	if err := s.requireManager(); err != nil {
		return appport.BotActionResult{}, err
	}
	res, err := s.mgr.Cancel(botID)
	return res, mapControlErr(err)
}

// BotClear resets the selected Bot's conversation history and backing session.
func (s *BotService) BotClear(ctx context.Context, botID string) (appport.BotActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotActionResult{}, mapControlErr(ctx.Err())
	}
	if err := s.requireManager(); err != nil {
		return appport.BotActionResult{}, err
	}
	res, err := s.mgr.Clear(ctx, botID)
	return res, mapControlErr(err)
}

// BotRestart restarts the selected Bot's backing PTY/session while keeping transcript history.
func (s *BotService) BotRestart(ctx context.Context, botID string) (appport.BotActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotActionResult{}, mapControlErr(ctx.Err())
	}
	if err := s.requireManager(); err != nil {
		return appport.BotActionResult{}, err
	}
	res, err := s.mgr.Restart(ctx, botID)
	return res, mapControlErr(err)
}

// BotConfirm approves or denies a pending destructive Bot action.
func (s *BotService) BotConfirm(ctx context.Context, req appport.BotConfirmRequest) (appport.BotActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotActionResult{}, mapControlErr(ctx.Err())
	}
	if err := s.requireManager(); err != nil {
		return appport.BotActionResult{}, err
	}
	res, err := s.mgr.Confirm(req)
	return res, mapControlErr(err)
}

// BotSetMode changes the Bot's permission mode and optionally persists it to config.
func (s *BotService) BotSetMode(ctx context.Context, req appport.BotSetModeRequest) (appport.BotActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotActionResult{}, mapControlErr(ctx.Err())
	}
	if err := s.requireManager(); err != nil {
		return appport.BotActionResult{}, err
	}
	s.profileMu.Lock()
	defer s.profileMu.Unlock()
	if !config.ValidBotPermissionMode(req.PermissionMode) {
		return appport.BotActionResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("bot permissionMode must be bypass, confirm, or read-only (got %q)", req.PermissionMode))
	}
	norm := config.NormalizeBotPermissionMode(req.PermissionMode)
	// Resolve by name once. Persist before changing the live session so a
	// failed write cannot relax permissions or terminate its backing process.
	if req.Persist {
		snap, err := s.mgr.Snapshot(req.BotID)
		if err != nil {
			return appport.BotActionResult{}, mapControlErr(err)
		}
		req.BotID = snap.BotID
		if err := s.persistBotMode(ctx, req.BotID, norm); err != nil {
			return appport.BotActionResult{}, mapControlErr(err)
		}
	}
	req.PermissionMode = norm
	res, err := s.mgr.SetMode(req)
	return res, mapControlErr(err)
}

func (s *BotService) persistBotMode(ctx context.Context, id, mode string) error {
	if s.disp == nil || s.disp.k == nil {
		return appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	next := s.disp.k.Config()
	if strings.TrimSpace(next.FilePath) == "" {
		return appport.NewError(appport.CodeUnavailable, "cannot persist bot mode without a config path")
	}
	if id == config.DefaultBotID && s.disp.wb != nil {
		_, err := s.disp.wb.WorkbenchUpdateBotConfig(ctx, appport.BotConfigUpdateRequest{PermissionMode: &mode, Persist: true})
		return err
	}
	if id == config.DefaultBotID {
		next.Bot.PermissionMode = mode
		next.Bot.ConfirmDestructive = config.BoolPtr(mode == config.BotPermConfirm)
		if err := config.UpdateBotConfig(next.FilePath, func(b *config.BotConfig) error { b.PermissionMode = mode; return nil }); err != nil {
			return err
		}
	} else {
		next.Bots = append([]config.BotProfile(nil), next.Bots...)
		found := false
		for i := range next.Bots {
			p := &next.Bots[i]
			if !strings.EqualFold(p.ID, id) {
				continue
			}
			p.PermissionMode = mode
			p.ConfirmDestructive = config.BoolPtr(mode == config.BotPermConfirm)
			if err := config.UpdateBotProfile(next.FilePath, id, func(global *config.BotProfile, exists bool) error {
				if !exists {
					return fmt.Errorf("bot %q has no global profile to update", id)
				}
				global.PermissionMode = mode
				global.ConfirmDestructive = config.BoolPtr(mode == config.BotPermConfirm)
				return nil
			}); err != nil {
				return err
			}
			found = true
			break
		}
		if !found {
			return appport.NewError(appport.CodeNotFound, "bot profile not found")
		}
	}
	s.disp.k.UpdateConfig(next)
	notifySiblingDaemonsConfigChanged(next.FilePath, s.disp.k.DaemonID())
	return nil
}

// BotBindPane binds a PaneBot UI pane UID/Ref to a Bot session for self-pane awareness.
func (s *BotService) BotBindPane(ctx context.Context, req appport.BotBindPaneRequest) (appport.BotActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotActionResult{}, mapControlErr(ctx.Err())
	}
	if err := s.requireManager(); err != nil {
		return appport.BotActionResult{}, err
	}
	res, err := s.mgr.BindPane(req)
	return res, mapControlErr(err)
}

// The creation form omits the ID. A normalized display name is only a
// suggestion: non-ASCII names and truncated names can share the same slug.
func availableBotID(name string, profiles []config.BotProfile) string {
	base := config.NormalizeBotID(name)
	if base == "" || base == config.DefaultBotID {
		base = "bot"
	}
	used := make(map[string]bool, len(profiles))
	for _, p := range profiles {
		used[config.NormalizeBotID(p.ID)] = true
	}
	id := base
	for n := 2; used[id]; n++ {
		suffix := fmt.Sprintf("-%d", n)
		id = strings.TrimRight(base[:min(len(base), 32-len(suffix))], "-_") + suffix
	}
	return id
}

// BotUpsertProfile creates or updates a named Bot profile (and optional sidecar secret).
func (s *BotService) BotUpsertProfile(ctx context.Context, req appport.BotProfileUpsertRequest) (appport.BotListResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotListResult{}, mapControlErr(ctx.Err())
	}
	if err := s.requireManager(); err != nil {
		return appport.BotListResult{}, err
	}
	s.profileMu.Lock()
	defer s.profileMu.Unlock()
	cfg := s.disp.k.Config()
	name := strings.TrimSpace(req.Name)
	create := strings.TrimSpace(req.ID) == ""
	id := config.NormalizeBotID(req.ID)
	if create {
		id = availableBotID(name, cfg.EffectiveBots())
	}
	if !config.ValidBotID(id) {
		return appport.BotListResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("invalid bot id %q", req.ID))
	}
	if !config.ValidBotDriver(req.Driver) {
		return appport.BotListResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("bot driver must be llm or harness (got %q)", req.Driver))
	}
	driver := config.NormalizeBotDriver(req.Driver)
	harness := strings.ToLower(strings.TrimSpace(req.Harness))
	if driver == config.BotDriverHarness {
		if harness == "" {
			return appport.BotListResult{}, appport.NewError(appport.CodeInvalidArgument, "harness id is required when driver is harness")
		}
		if norm, err := config.NormalizeHookAgentID(harness); err == nil {
			harness = norm
		}
	}
	if !config.ValidBotPermissionMode(req.PermissionMode) {
		return appport.BotListResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("bot permissionMode must be bypass, confirm, or read-only (got %q)", req.PermissionMode))
	}

	if !config.ValidBotProviderKind(req.Kind) {
		return appport.BotListResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("invalid LLM provider kind %q", req.Kind))
	}
	if !config.ValidBotPromptCacheTTL(req.PromptCacheTTL) {
		return appport.BotListResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("bot promptCacheTTL must be auto, 5m, 1h, or 24h (got %q)", req.PromptCacheTTL))
	}
	if !config.ValidBotMessageCacheTTL(req.MessageCacheTTL) {
		return appport.BotListResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("bot messageCacheTTL must be 5m or 1h (got %q)", req.MessageCacheTTL))
	}

	existing := config.DefaultBotConfig().ToProfile(id)
	for _, p := range cfg.EffectiveBots() {
		if strings.EqualFold(p.ID, id) {
			existing = p.Clone()
			break
		}
	}
	patch := func(existing *config.BotProfile) {
		if name != "" {
			existing.Name = name
		} else if existing.Name == "" {
			existing.Name = id
		}
		existing.ID = id
		existing.Driver = driver
		existing.Harness = harness
		if driver == config.BotDriverLLM && req.Kind != "" {
			existing.Kind = (config.BotConfig{Kind: req.Kind}).EffectiveKind()
		}
		if req.BaseURL != "" {
			existing.BaseURL = strings.TrimSpace(req.BaseURL)
		}
		if req.APIKeyEnv != "" {
			existing.APIKeyEnv = strings.TrimSpace(req.APIKeyEnv)
		}
		if req.Model != "" || driver == config.BotDriverHarness {
			existing.Model = strings.TrimSpace(req.Model)
		}
		if req.ReasoningLevelSet || strings.TrimSpace(req.ReasoningLevel) != "" {
			existing.ReasoningEffort = strings.TrimSpace(req.ReasoningLevel)
		}
		if len(req.ExtraArgs) > 0 {
			existing.ExtraArgs = append([]string(nil), req.ExtraArgs...)
		}
		if strings.TrimSpace(req.PermissionMode) != "" {
			existing.PermissionMode = config.NormalizeBotPermissionMode(req.PermissionMode)
			existing.ConfirmDestructive = config.BoolPtr(existing.PermissionMode == config.BotPermConfirm)
		}
		if req.Enabled != nil {
			v := *req.Enabled
			existing.Enabled = &v
		}
		if req.MaxSteps > 0 {
			existing.MaxSteps = req.MaxSteps
		}
		if req.TimeoutSec > 0 {
			existing.TimeoutSec = req.TimeoutSec
		}
		if req.HeadersSet || req.Headers != nil {
			existing.Headers = mergeRedactedMapUpdate(existing.Headers, req.Headers)
		}
		if strings.TrimSpace(req.PromptCacheTTL) != "" {
			existing.PromptCacheTTL = strings.ToLower(strings.TrimSpace(req.PromptCacheTTL))
		}
		if strings.TrimSpace(req.MessageCacheTTL) != "" {
			existing.MessageCacheTTL = strings.ToLower(strings.TrimSpace(req.MessageCacheTTL))
		}
		if req.PromptCacheKey != nil {
			v := *req.PromptCacheKey
			existing.PromptCacheKey = &v
		}
	}
	patch(&existing)
	next := cfg
	if strings.TrimSpace(cfg.FilePath) != "" {
		if err := config.UpdateBotProfile(cfg.FilePath, id, func(global *config.BotProfile, exists bool) error {
			if create && exists {
				return fmt.Errorf("bot ID %q already exists; reload and retry", id)
			}
			patch(global)
			return nil
		}); err != nil {
			return appport.BotListResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		if req.ClearAPIKey {
			if err := config.DeleteBotAPIKeyFor(cfg.FilePath, id); err != nil {
				return appport.BotListResult{}, appport.NewError(appport.CodeUnavailable, fmt.Sprintf("clear API key for bot %q: %v", id, err))
			}
		} else if strings.TrimSpace(req.APIKey) != "" {
			if err := config.SaveBotAPIKeyFor(cfg.FilePath, id, req.APIKey); err != nil {
				return appport.BotListResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
			}
		}
		notifySiblingDaemonsConfigChanged(cfg.FilePath, s.disp.k.DaemonID())
	} else {
		s.mu.Lock()
		if req.ClearAPIKey {
			s.memBotKeys[id] = ""
		} else if strings.TrimSpace(req.APIKey) != "" {
			s.memBotKeys[id] = strings.TrimSpace(req.APIKey)
		}
		s.mu.Unlock()
	}

	if id == config.DefaultBotID {
		next.Bot = existing.ToBotConfig()
	} else {
		next.Bots = append([]config.BotProfile(nil), cfg.Bots...)
		replaced := false
		for i := range next.Bots {
			if strings.EqualFold(next.Bots[i].ID, id) {
				next.Bots[i] = existing
				replaced = true
				break
			}
		}
		if !replaced {
			next.Bots = append(next.Bots, existing)
		}
	}
	if next.BotAPIKeys == nil {
		next.BotAPIKeys = make(map[string]string)
	} else {
		next.BotAPIKeys = maps.Clone(next.BotAPIKeys)
	}
	if req.ClearAPIKey {
		delete(next.BotAPIKeys, id)
	} else if strings.TrimSpace(req.APIKey) != "" {
		next.BotAPIKeys[id] = strings.TrimSpace(req.APIKey)
	}
	if id == config.DefaultBotID && (req.ClearAPIKey || strings.TrimSpace(req.APIKey) != "") {
		next.BotAPIKey = next.BotAPIKeys[id]
		if s.disp.wb != nil {
			s.disp.wb.clearMemBotAPIKeyOverride()
		}
	}
	s.disp.k.UpdateConfig(next)
	if strings.TrimSpace(req.PermissionMode) != "" {
		if _, err := s.mgr.SetMode(appport.BotSetModeRequest{BotID: id, PermissionMode: existing.PermissionMode, Persist: true}); err != nil {
			return appport.BotListResult{}, mapControlErr(err)
		}
	}
	s.mgr.SyncProfiles("profile_upsert:" + id)
	return s.mgr.List(), nil
}

// BotDeleteProfile removes a non-default Bot profile and closes its live session.
func (s *BotService) BotDeleteProfile(ctx context.Context, botID string) (appport.BotListResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotListResult{}, mapControlErr(ctx.Err())
	}
	if err := s.requireManager(); err != nil {
		return appport.BotListResult{}, err
	}
	s.profileMu.Lock()
	defer s.profileMu.Unlock()
	id := config.NormalizeBotID(botID)
	if id == "" || id == config.DefaultBotID {
		return appport.BotListResult{}, appport.NewError(appport.CodeInvalidArgument, "cannot delete default bot")
	}
	cfg := s.disp.k.Config()
	if strings.TrimSpace(cfg.FilePath) != "" {
		if err := config.DeleteBotProfile(cfg.FilePath, id); err != nil {
			return appport.BotListResult{}, appport.NewError(appport.CodeNotFound, err.Error())
		}
		notifySiblingDaemonsConfigChanged(cfg.FilePath, s.disp.k.DaemonID())
	}
	next := cfg
	filtered := make([]config.BotProfile, 0, len(cfg.Bots))
	found := false
	for _, b := range cfg.Bots {
		if strings.EqualFold(config.NormalizeBotID(b.ID), id) {
			found = true
			continue
		}
		filtered = append(filtered, b)
	}
	if !found && strings.TrimSpace(cfg.FilePath) == "" {
		return appport.BotListResult{}, appport.NewError(appport.CodeNotFound, fmt.Sprintf("bot %q not found", botID))
	}
	next.Bots = filtered
	if next.BotAPIKeys != nil {
		next.BotAPIKeys = maps.Clone(next.BotAPIKeys)
		delete(next.BotAPIKeys, id)
	}
	s.mu.Lock()
	delete(s.memBotKeys, id)
	s.mu.Unlock()
	s.disp.k.UpdateConfig(next)
	s.mgr.SyncProfiles("profile_delete:" + id)
	return s.mgr.List(), nil
}

// WaitIdle blocks until any in-flight Bot turn finishes.
func (s *BotService) WaitIdle(ctx context.Context) error {
	if s == nil || s.mgr == nil {
		return nil
	}
	return s.mgr.WaitIdle(ctx, "")
}

// Close cancels active work, stops event watches, and closes all Bot sessions.
func (s *BotService) Close() {
	if s == nil {
		return
	}
	if s.stopCh != nil {
		s.stopOnce.Do(func() { close(s.stopCh) })
	}
	if s.mgr != nil {
		s.mgr.Close()
	}
}
