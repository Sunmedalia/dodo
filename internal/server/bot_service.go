package server

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"

	"dodo/internal/agentbackend/external"
	"dodo/internal/appport"
	"dodo/internal/bot"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/core/events"
	"dodo/internal/orchestration"
	"dodo/internal/server/muxrpc"
	"dodo/internal/toolpath"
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
	if len(cfg.BotAPIKeys) > 0 {
		maps.Copy(keys, cfg.BotAPIKeys)
	}
	if diskKeys, err := config.LoadBotAPIKeys(cfg.FilePath); err == nil {
		for k, v := range diskKeys {
			keys[k] = v
		}
	}
	if s.disp.wb != nil {
		if defKey := s.disp.wb.storedBotAPIKey(cfg.FilePath); defKey != "" {
			keys[config.DefaultBotID] = defKey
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
	if !config.ValidBotPermissionMode(req.PermissionMode) {
		return appport.BotActionResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("bot permissionMode must be bypass, confirm, or read-only (got %q)", req.PermissionMode))
	}
	norm := config.NormalizeBotPermissionMode(req.PermissionMode)
	res, err := s.mgr.SetMode(appport.BotSetModeRequest{
		BotID:          req.BotID,
		PermissionMode: norm,
		Persist:        req.Persist,
	})
	if err != nil {
		return appport.BotActionResult{}, mapControlErr(err)
	}
	targetID := ""
	if res.Snapshot != nil {
		targetID = res.Snapshot.BotID
	}
	if req.Persist && s.disp != nil && s.disp.k != nil {
		cfg := s.disp.k.Config()
		next := cfg
		confirmBool := norm == config.BotPermConfirm
		if targetID == "" || targetID == config.DefaultBotID {
			if s.disp.wb != nil {
				_, _ = s.disp.wb.WorkbenchUpdateBotConfig(ctx, appport.BotConfigUpdateRequest{
					PermissionMode: &norm,
					Persist:        true,
				})
			} else {
				next.Bot.PermissionMode = norm
				next.Bot.ConfirmDestructive = &confirmBool
				s.disp.k.UpdateConfig(next)
			}
		} else {
			updated := false
			next.Bots = append([]config.BotProfile(nil), cfg.Bots...)
			for i := range next.Bots {
				if strings.EqualFold(next.Bots[i].ID, targetID) {
					next.Bots[i].PermissionMode = norm
					next.Bots[i].ConfirmDestructive = &confirmBool
					if strings.TrimSpace(cfg.FilePath) != "" {
						_ = config.UpsertBotProfile(cfg.FilePath, next.Bots[i])
					}
					updated = true
					break
				}
			}
			if updated {
				s.disp.k.UpdateConfig(next)
				if strings.TrimSpace(cfg.FilePath) != "" {
					notifySiblingDaemonsConfigChanged(cfg.FilePath, s.disp.k.DaemonID())
				}
			}
		}
	}
	return res, nil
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

// BotUpsertProfile creates or updates a named Bot profile (and optional sidecar secret).
func (s *BotService) BotUpsertProfile(ctx context.Context, req appport.BotProfileUpsertRequest) (appport.BotListResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotListResult{}, mapControlErr(ctx.Err())
	}
	if err := s.requireManager(); err != nil {
		return appport.BotListResult{}, err
	}
	name := strings.TrimSpace(req.Name)
	id := config.NormalizeBotID(req.ID)
	if id == "" {
		id = config.NormalizeBotID(name)
		if id == "" || id == config.DefaultBotID {
			if strings.EqualFold(strings.TrimSpace(req.ID), config.DefaultBotID) {
				id = config.DefaultBotID
			} else if id == config.DefaultBotID {
				id = "custom-bot"
			} else {
				id = "bot"
			}
		}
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
	perm := config.NormalizeBotPermissionMode(req.PermissionMode)
	confirmBool := perm == config.BotPermConfirm

	if !config.ValidBotProviderKind(req.Kind) {
		return appport.BotListResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("invalid LLM provider kind %q", req.Kind))
	}

	cfg := s.disp.k.Config()
	existing := config.DefaultBotConfig().ToProfile(id)
	for _, p := range cfg.EffectiveBots() {
		if strings.EqualFold(p.ID, id) {
			existing = p.Clone()
			break
		}
	}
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
	existing.ReasoningEffort = strings.TrimSpace(req.ReasoningLevel)
	if len(req.ExtraArgs) > 0 {
		existing.ExtraArgs = append([]string(nil), req.ExtraArgs...)
	}
	existing.PermissionMode = perm
	existing.ConfirmDestructive = &confirmBool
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

	next := cfg
	if strings.TrimSpace(cfg.FilePath) != "" {
		if err := config.UpsertBotProfile(cfg.FilePath, existing); err != nil {
			return appport.BotListResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		if req.ClearAPIKey {
			_ = config.DeleteBotAPIKeyFor(cfg.FilePath, id)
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
	s.disp.k.UpdateConfig(next)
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

// botWorkbenchAdapter implements bot.WorkbenchOps strictly via Dodo's
// ControlDispatcher, WorkbenchDomainService, and core domain services.
type botWorkbenchAdapter struct {
	disp  *ControlDispatcher
	local *localAppClient
}

// --- MuxOps ---

func (a *botWorkbenchAdapter) ListWorkspaces(ctx context.Context) (appport.WorkspaceSnapshot, error) {
	return a.local.ListWorkspaces(ctx)
}

func (a *botWorkbenchAdapter) NewWorkspace(ctx context.Context, title, worktree, baseRef string, noSetup bool) (appport.WorkspaceInfo, error) {
	if wt := strings.TrimSpace(worktree); wt != "" {
		ws, err := a.disp.wb.WorkbenchCreateWorktree(ctx, appport.WorktreeCreateRequest{
			Name:        wt,
			BaseRef:     strings.TrimSpace(baseRef),
			InitialKind: string(core.PaneTerminal),
			NoSetup:     noSetup,
		})
		if err != nil {
			return appport.WorkspaceInfo{}, mapControlErr(err)
		}
		if t := strings.TrimSpace(title); t != "" {
			_ = a.local.RenameWorkspace(ctx, ws.Ref, t)
			ws.Title = t
		}
		return ws, nil
	}
	ws, err := a.disp.NewWorkspaceDomain(ctx, muxrpc.NewWorkspaceRequest{
		Title:   strings.TrimSpace(title),
		Kind:    string(core.PaneTerminal),
		NoSetup: noSetup,
	})
	if err != nil {
		return appport.WorkspaceInfo{}, mapControlErr(err)
	}
	return workspaceInfoToAppPort(ws), nil
}

func (a *botWorkbenchAdapter) KillWorkspace(ctx context.Context, target string, removeWorktree, force bool) error {
	_, err := a.disp.KillWorkspaceDomain(ctx, muxrpc.TargetRequest{
		Target:         target,
		RemoveWorktree: removeWorktree,
		Force:          force,
	})
	return mapControlErr(err)
}

func (a *botWorkbenchAdapter) NewTab(ctx context.Context, req appport.NewTabRequest) (appport.NewTabResult, error) {
	return a.local.NewTab(ctx, req)
}

func (a *botWorkbenchAdapter) SplitPane(ctx context.Context, req appport.SplitRequest) (appport.PaneInfo, error) {
	return a.local.SplitPane(ctx, req)
}

func (a *botWorkbenchAdapter) ClosePane(ctx context.Context, target string, force bool) error {
	if ctx != nil && ctx.Err() != nil {
		return mapControlErr(ctx.Err())
	}
	_, err := a.disp.KillPaneDomain(muxrpc.TargetRequest{Target: target, Force: force})
	return mapControlErr(err)
}

func (a *botWorkbenchAdapter) FocusPane(ctx context.Context, target string) error {
	return a.local.FocusPane(ctx, target)
}

func (a *botWorkbenchAdapter) HidePane(ctx context.Context, target string) error {
	return a.local.HidePane(ctx, target)
}

func (a *botWorkbenchAdapter) ShowPane(ctx context.Context, target string) error {
	return a.local.ShowPane(ctx, target)
}

func (a *botWorkbenchAdapter) SendKeys(ctx context.Context, req appport.TerminalSendRequest) error {
	return a.local.SendTerminalKeys(ctx, req)
}

func (a *botWorkbenchAdapter) CapturePane(ctx context.Context, target string, lines int) (appport.TerminalCapture, error) {
	return a.local.CapturePane(ctx, target, lines)
}

func (a *botWorkbenchAdapter) WaitPane(ctx context.Context, req bot.WaitPaneRequest) (bot.WaitPaneResult, error) {
	return a.waitPaneInternal(ctx, req, nil)
}

func (a *botWorkbenchAdapter) WaitPaneStream(ctx context.Context, req bot.WaitPaneRequest, onOutput func(string) bool) (bot.WaitPaneResult, error) {
	return a.waitPaneInternal(ctx, req, onOutput)
}

func (a *botWorkbenchAdapter) waitPaneInternal(ctx context.Context, req bot.WaitPaneRequest, onOutput func(string) bool) (bot.WaitPaneResult, error) {
	res, err := a.disp.k.WaitPane(ctx, core.KernelWaitRequest{
		Target:             req.Target,
		Idle:               req.Idle,
		Blocked:            req.Blocked,
		Error:              req.Error,
		Match:              req.Match,
		Exit:               req.Exit,
		ExternalState:      req.ExternalState,
		ExternalAgentReady: req.ExternalAgentReady,
		StableMs:           req.StableMs,
		StallMs:            req.StallMs,
		AfterSend:          req.AfterSend,
		PreFeedSeq:         req.PreFeedSeq,
		PreEventSeq:        req.PreEventSeq,
		HasPreEventSeq:     req.HasPreEventSeq,
		JoinWrapped:        req.JoinWrapped,
		TimeoutMs:          req.TimeoutMs,
		LastLines:          req.LastLines,
		ScrollbackLines:    req.ScrollbackLines,
		Capture:            true,
	}, onOutput)

	timedOut := false
	if err != nil {
		var wte *core.KernelWaitTimeoutError
		if errors.As(err, &wte) && wte != nil {
			res = wte.Result
			timedOut = true
			err = nil
		} else if appport.IsCode(err, appport.CodeTimeout) {
			timedOut = true
			err = nil
		} else {
			return bot.WaitPaneResult{}, mapControlErr(err)
		}
	}

	out := bot.WaitPaneResult{
		Matched:            res.Matched && !timedOut,
		TimedOut:           timedOut,
		Reason:             res.Reason,
		PaneRef:            res.PaneRef,
		PaneUID:            res.PaneUID,
		State:              res.State,
		MatchedHit:         res.MatchedLine,
		ExternalAgent:      res.ExternalAgent,
		ExternalAgentState: res.ExternalAgentState,
		ErrorMessage:       res.ErrorMessage,
	}
	if timedOut {
		if out.Reason == "" {
			out.Reason = "timeout"
		}
		if out.State == "" {
			out.State = "timeout"
		}
	}
	if res.BlockInfo != nil {
		out.BlockSource = res.BlockInfo.Source
		out.BlockKind = res.BlockInfo.Kind
		out.BlockSummary = res.BlockInfo.Summary
	}
	if res.Capture != nil {
		out.TailText = res.Capture.Text
		if out.TailText == "" && len(res.Capture.Lines) > 0 {
			out.TailText = strings.Join(res.Capture.Lines, "\n")
		}
		if res.Capture.Info.Exited {
			ec := res.Capture.Info.ExitCode
			out.ExitCode = &ec
		}
	}
	return out, nil
}

func (a *botWorkbenchAdapter) PromptPane(ctx context.Context, req bot.PromptPaneRequest) (bot.PromptPaneResult, error) {
	wait := true
	if req.Wait != nil {
		wait = *req.Wait
	}
	lines := req.LastLines
	if lines <= 0 {
		lines = 120
	}
	var beforeCap appport.TerminalCapture
	var haveBefore bool
	if c, cerr := a.CapturePane(ctx, req.Target, max(lines, 200)); cerr == nil {
		beforeCap = c
		haveBefore = true
	}

	res, err := a.disp.PromptPaneDomain(ctx, muxrpc.PromptRequest{
		Target:          req.Target,
		Prompt:          req.Prompt,
		Wait:            wait,
		TimeoutMs:       req.TimeoutMs,
		LastLines:       lines,
		ScrollbackLines: max(req.ScrollbackLines, lines*2),
		Capture:         true,
		JoinWrapped:     true,
	})
	if err != nil {
		return bot.PromptPaneResult{}, mapControlErr(err)
	}
	out := bot.PromptPaneResult{
		OK:           res.OK,
		PaneRef:      res.PaneRef,
		PaneUID:      res.PaneUID,
		State:        res.State,
		TimedOut:     res.State == "timeout",
		ElapsedMs:    res.ElapsedMs,
		Reply:        res.Reply,
		ErrorMessage: res.ErrorMessage,
	}
	if res.BlockInfo != nil {
		out.BlockSource = res.BlockInfo.Source
		out.BlockKind = res.BlockInfo.Kind
		out.BlockSummary = res.BlockInfo.Summary
	}
	if haveBefore && res.Capture != nil {
		rawText := res.Capture.Text
		if rawText == "" && len(res.Capture.Lines) > 0 {
			rawText = strings.Join(res.Capture.Lines, "\n")
		}
		delta := bot.ExtractHarnessReply(beforeCap.Text, rawText, req.Prompt)
		if delta == "" {
			delta = bot.ComputeDeltaText(beforeCap.Text, rawText)
		}
		out.DeltaText = delta
		if out.Reply == "" {
			out.Reply = delta
		}
	}
	return out, nil
}

func (a *botWorkbenchAdapter) ExecPane(ctx context.Context, req bot.ExecPaneRequest) (bot.ExecPaneResult, error) {
	res, err := a.disp.ExecCommandDomain(ctx, muxrpc.ExecRequest{
		Target:    req.Target,
		Command:   req.Command,
		Create:    req.Create,
		InPane:    true,
		TimeoutMs: req.TimeoutMs,
	})
	if err != nil {
		return bot.ExecPaneResult{}, mapControlErr(err)
	}
	return bot.ExecPaneResult{
		OK:          res.ExitCode == 0,
		WorkspaceID: res.WorkspaceID,
		PaneID:      res.PaneID,
		ExitCode:    res.ExitCode,
		Output:      res.Output,
		ElapsedMs:   res.ElapsedMs,
	}, nil
}

func (a *botWorkbenchAdapter) resolveHarnessBinary(ctx context.Context, harness, model, effort string) (string, []string, []string, error) {
	id := strings.ToLower(strings.TrimSpace(harness))
	if norm, err := config.NormalizeHookAgentID(id); err == nil {
		id = norm
	}
	if ext := a.disp.m.ExternalAgentFor(id); ext != nil {
		if resolver := a.disp.k.ToolResolver(); resolver != nil {
			spec, err := ext.ResolveLaunch(ctx, botToolResolverAdapter{r: resolver}, "", model, effort, nil)
			if err == nil && filepath.IsAbs(spec.Binary) {
				return spec.Binary, append([]string(nil), spec.Args...), append([]string(nil), spec.Env...), nil
			}
		}
	}
	req := toolpath.ResolveRequest{Primary: toolpath.Candidate{Command: id}, DisallowBatch: true}
	if bins := config.HarnessBinaries(id); len(bins) > 0 {
		req.Primary.Command = bins[0]
		for _, alt := range bins[1:] {
			req.Fallbacks = append(req.Fallbacks, toolpath.Candidate{Command: alt})
		}
	}
	if resolver := a.disp.k.ToolResolver(); resolver != nil {
		if res, err := resolver.Resolve(req); err == nil && filepath.IsAbs(res.Path) {
			args, err := external.BuildInteractiveArgs(id, model, effort)
			return res.Path, args, nil, err
		}
	}
	for _, cand := range append([]string{req.Primary.Command}, func() []string {
		var out []string
		for _, f := range req.Fallbacks {
			out = append(out, f.Command)
		}
		return out
	}()...) {
		if path, err := exec.LookPath(cand); err == nil && filepath.IsAbs(path) {
			args, err := external.BuildInteractiveArgs(id, model, effort)
			return path, args, nil, err
		}
	}
	return "", nil, nil, appport.NewError(appport.CodeNotFound, fmt.Sprintf("harness executable for %q not found", id))
}

type botToolResolverAdapter struct {
	r *toolpath.Resolver
}

func (a botToolResolverAdapter) ResolveCommand(command string) (string, error) {
	res, err := a.r.Resolve(toolpath.ResolveRequest{
		Primary:       toolpath.Candidate{Command: command},
		DisallowBatch: true,
	})
	if err != nil {
		return "", err
	}
	return res.Path, nil
}

func (a *botWorkbenchAdapter) SpawnBotHarnessPane(ctx context.Context, req bot.BotHarnessSpawnRequest) (bot.BotHarnessPaneInfo, error) {
	wsSpec := strings.TrimSpace(req.Workspace)
	ws, err := a.disp.k.ResolveWorkspaceTarget(wsSpec)
	if err != nil {
		return bot.BotHarnessPaneInfo{}, mapControlErr(err)
	}
	targetSpec := ws.Ref
	binPath, args, env, err := a.resolveHarnessBinary(ctx, req.Harness, req.Model, req.ReasoningLevel)
	if err != nil {
		return bot.BotHarnessPaneInfo{}, err
	}
	launchOpts := external.InteractiveLaunchOpts{
		Program:     binPath,
		ProgramArgs: append(args, req.ExtraArgs...),
		ExtraEnv:    env,
	}
	permMode := config.NormalizeBotPermissionMode(req.PermissionMode)
	external.ConfigureInteractiveLaunch(ctx, &launchOpts, req.Harness, permMode, ws.Root, req.Model)

	extraEnv := append([]string(nil), launchOpts.ExtraEnv...)
	extraEnv = append(extraEnv,
		"DODO_BOT_ID="+req.BotID,
		"DODO_BOT_NAME="+req.BotName,
		"DODO_PANE_ROLE=bot",
		"DODO_BOT_PERMISSION_MODE="+permMode,
	)
	if req.SelfPaneUID != "" {
		extraEnv = append(extraEnv, "DODO_BOT_CHAT_PANE_UID="+req.SelfPaneUID)
	}
	if req.SelfPaneRef != "" {
		extraEnv = append(extraEnv, "DODO_BOT_CHAT_PANE_REF="+req.SelfPaneRef)
	}

	title := strings.TrimSpace(req.BotName)
	if title == "" {
		title = req.Harness
	}
	info, err := a.disp.k.SplitPane(core.KernelSplitOptions{
		Target: targetSpec,
		Kind:   core.PaneTerminal,
		TermOpts: core.KernelTerminalSpawnOpts{
			Program:       launchOpts.Program,
			ProgramArgs:   launchOpts.ProgramArgs,
			Dir:           ws.Root,
			Title:         "Bot: " + title,
			ExtraEnv:      extraEnv,
			OwnerBotID:    req.BotID,
			ManagedHidden: true,
		},
	})
	if err != nil {
		return bot.BotHarnessPaneInfo{}, mapControlErr(err)
	}
	return bot.BotHarnessPaneInfo{
		WorkspaceID: info.WorkspaceID,
		PaneID:      info.PaneID,
		PaneUID:     info.UID,
		PaneRef:     info.Ref,
		FeedSeq:     info.FeedSeq,
	}, nil
}

func (a *botWorkbenchAdapter) CloseBotBackingPane(ctx context.Context, paneUID string) error {
	if strings.TrimSpace(paneUID) == "" {
		return nil
	}
	if ctx != nil && ctx.Err() != nil {
		ctx = context.Background()
	}
	_, err := a.disp.KillPaneDomain(muxrpc.TargetRequest{Target: paneUID, Force: true})
	if err != nil && appport.IsCode(mapControlErr(err), appport.CodeNotFound) {
		return nil
	}
	return mapControlErr(err)
}

func (a *botWorkbenchAdapter) IsPaneAlive(ctx context.Context, paneUID string) (bool, appport.PaneInfo) {
	if strings.TrimSpace(paneUID) == "" {
		return false, appport.PaneInfo{}
	}
	snap, err := a.local.ListWorkspaces(ctx)
	if err != nil {
		return false, appport.PaneInfo{}
	}
	for _, p := range snap.Panes {
		if p.UID == paneUID {
			return !p.Exited, p
		}
	}
	return false, appport.PaneInfo{}
}

func (a *botWorkbenchAdapter) ListScripts(ctx context.Context, workspace string) (appport.ScriptsListResult, error) {
	return a.local.ListScripts(ctx, workspace)
}

func (a *botWorkbenchAdapter) RunScript(ctx context.Context, req appport.RunScriptRequest) (appport.RunScriptResult, error) {
	return a.local.RunScript(ctx, req)
}

// --- OrchOps ---

func (a *botWorkbenchAdapter) ListRuns(ctx context.Context) ([]appport.RunSummary, error) {
	return a.local.ListRuns(ctx)
}

func (a *botWorkbenchAdapter) CreateRun(ctx context.Context, title string) (string, error) {
	return a.local.CreateRun(ctx, title)
}

func (a *botWorkbenchAdapter) CreateTask(ctx context.Context, req appport.CreateTaskRequest) (appport.RunActionResult, error) {
	return a.local.CreateTask(ctx, req)
}

func (a *botWorkbenchAdapter) StartWorker(ctx context.Context, req appport.StartWorkerRequest) (appport.RunActionResult, error) {
	return a.local.StartWorker(ctx, req)
}

func (a *botWorkbenchAdapter) StopWorker(ctx context.Context, workerID string) error {
	return a.local.StopWorker(ctx, workerID)
}

func (a *botWorkbenchAdapter) RetryTask(ctx context.Context, runID, taskID, agent string) error {
	return a.local.RetryTask(ctx, runID, taskID, agent)
}

func (a *botWorkbenchAdapter) DiffRun(ctx context.Context, runID string) (appport.RunActionResult, error) {
	return a.local.DiffRun(ctx, runID)
}

func (a *botWorkbenchAdapter) IntegrateRun(ctx context.Context, runID, confirmedTreeHash string) (appport.RunActionResult, error) {
	return a.local.IntegrateRun(ctx, runID, confirmedTreeHash)
}

func (a *botWorkbenchAdapter) ResolveGate(ctx context.Context, gateID, choice string) error {
	return a.local.ResolveGate(ctx, gateID, choice)
}

func (a *botWorkbenchAdapter) workflowSearchDirs() []struct {
	dir    string
	source string
} {
	var dirs []struct {
		dir    string
		source string
	}
	if root := strings.TrimSpace(a.disp.k.Root()); root != "" {
		dirs = append(dirs, struct {
			dir    string
			source string
		}{dir: filepath.Join(root, ".dodo", "workflows"), source: "project"})
	}
	if cfgPath := strings.TrimSpace(a.disp.k.Config().FilePath); cfgPath != "" {
		dirs = append(dirs, struct {
			dir    string
			source string
		}{dir: filepath.Join(filepath.Dir(cfgPath), "workflows"), source: "global"})
	}
	return dirs
}

func (a *botWorkbenchAdapter) ListWorkflows(ctx context.Context) ([]bot.WorkflowSummary, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, mapControlErr(ctx.Err())
	}
	seen := make(map[string]bool)
	var out []bot.WorkflowSummary
	for _, sc := range a.workflowSearchDirs() {
		entries, err := os.ReadDir(sc.dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(ent.Name()))
			if ext != ".yaml" && ext != ".yml" && ext != ".json" {
				continue
			}
			full := filepath.Join(sc.dir, ent.Name())
			raw, rErr := os.ReadFile(full)
			if rErr != nil {
				continue
			}
			wf, pErr := orchestration.ParseWorkflow(raw)
			if pErr != nil || wf == nil {
				continue
			}
			name := strings.TrimSpace(wf.Name)
			if name == "" {
				name = strings.TrimSuffix(ent.Name(), ext)
			}
			if seen[name] {
				continue
			}
			seen[name] = true
			out = append(out, bot.WorkflowSummary{
				Name:   name,
				Source: sc.source,
			})
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

func (a *botWorkbenchAdapter) RunWorkflow(ctx context.Context, name string, vars map[string]string) (appport.RunActionResult, error) {
	target := strings.TrimSpace(name)
	if target == "" {
		return appport.RunActionResult{}, appport.NewError(appport.CodeInvalidArgument, "workflow name is required")
	}
	var wf *orchestration.Workflow
	for _, sc := range a.workflowSearchDirs() {
		entries, err := os.ReadDir(sc.dir)
		if err != nil {
			continue
		}
		for _, ent := range entries {
			if ent.IsDir() {
				continue
			}
			ext := strings.ToLower(filepath.Ext(ent.Name()))
			if ext != ".yaml" && ext != ".yml" && ext != ".json" {
				continue
			}
			full := filepath.Join(sc.dir, ent.Name())
			raw, rErr := os.ReadFile(full)
			if rErr != nil {
				continue
			}
			parsed, pErr := orchestration.ParseWorkflow(raw)
			if pErr != nil || parsed == nil {
				continue
			}
			base := strings.TrimSuffix(ent.Name(), ext)
			if strings.EqualFold(parsed.Name, target) || strings.EqualFold(base, target) || strings.EqualFold(ent.Name(), target) {
				wf = parsed
				break
			}
		}
		if wf != nil {
			break
		}
	}
	if wf == nil {
		return appport.RunActionResult{}, appport.NewError(appport.CodeNotFound, fmt.Sprintf("workflow %q not found in .dodo/workflows", target))
	}
	if len(vars) > 0 && len(wf.Tasks) > 0 {
		for id, step := range wf.Tasks {
			p := step.Prompt
			for k, v := range vars {
				p = strings.ReplaceAll(p, "{{"+k+"}}", v)
			}
			step.Prompt = p
			wf.Tasks[id] = step
		}
	}
	resp, err := a.disp.m.Orchestration().Orchestrate(ctx, orchestration.Request{
		Op:       "workflow.run",
		Workflow: wf,
		Caller:   "dodo-bot",
	})
	if err != nil {
		return appport.RunActionResult{}, mapOrchLocalErr(err)
	}
	return convertOrchActionResult(resp), nil
}

// --- CollabOps ---

func (a *botWorkbenchAdapter) ListGroups(ctx context.Context, includeArchived bool) (appport.GroupListResult, error) {
	return a.local.ListGroups(ctx, includeArchived)
}

func (a *botWorkbenchAdapter) GetGroup(ctx context.Context, groupRef string, limit int) (appport.GroupDetailResult, error) {
	return a.local.GetGroup(ctx, groupRef, limit)
}

func (a *botWorkbenchAdapter) CreateGroup(ctx context.Context, req appport.GroupCreateRequest) (appport.GroupSummary, error) {
	return a.local.CreateGroup(ctx, req)
}

func (a *botWorkbenchAdapter) ListGroupCandidates(ctx context.Context, groupRef string) ([]appport.GroupCandidate, error) {
	return a.local.ListGroupCandidates(ctx, groupRef)
}

func (a *botWorkbenchAdapter) AddGroupMember(ctx context.Context, req appport.GroupAddMemberRequest) (appport.GroupMemberSummary, error) {
	return a.local.AddGroupMember(ctx, req)
}

func (a *botWorkbenchAdapter) RemoveGroupMember(ctx context.Context, req appport.GroupRemoveMemberRequest) (appport.GroupMemberSummary, error) {
	return a.local.RemoveGroupMember(ctx, req)
}

func (a *botWorkbenchAdapter) PostGroupMessage(ctx context.Context, req appport.GroupPostRequest) (appport.GroupPostResult, error) {
	return a.local.PostGroupMessage(ctx, req)
}

func (a *botWorkbenchAdapter) GroupCritique(ctx context.Context, groupRef, targetRef string, aliases []string) (appport.GroupPostResult, error) {
	return a.local.CritiqueGroupRound(ctx, appport.GroupCritiqueRequest{
		Group:    groupRef,
		RoundRef: targetRef,
		Targets:  append([]string(nil), aliases...),
	})
}

func (a *botWorkbenchAdapter) GroupCouncil(ctx context.Context, groupRef, topic string, reviewers []string, summarizer string) (appport.GroupPostResult, error) {
	res, err := a.local.StartGroupCouncil(ctx, appport.GroupCouncilRequest{
		Group:     groupRef,
		Body:      topic,
		Reviewers: append([]string(nil), reviewers...),
		Chair:     summarizer,
	})
	if err != nil {
		return appport.GroupPostResult{}, err
	}
	return appport.GroupPostResult{
		Group:      res.Group,
		Message:    res.Message,
		Dispatches: res.Dispatches,
	}, nil
}

func (a *botWorkbenchAdapter) GroupSummarize(ctx context.Context, groupRef, roundRef, alias string) (appport.GroupPostResult, error) {
	return a.local.SummarizeGroupRound(ctx, groupRef, roundRef, alias)
}

func (a *botWorkbenchAdapter) GroupDecision(ctx context.Context, groupRef, body, replyTo string) (appport.GroupPostResult, error) {
	res, err := a.local.PostGroupDecision(ctx, appport.GroupDecisionRequest{
		Group:    groupRef,
		Body:     body,
		RoundRef: replyTo,
	})
	if err != nil {
		return appport.GroupPostResult{}, err
	}
	g := res.Group
	return appport.GroupPostResult{
		Group:   &g,
		Message: res.Message,
	}, nil
}

func (a *botWorkbenchAdapter) StopGroup(ctx context.Context, groupRef string) (int, error) {
	return a.local.StopGroup(ctx, groupRef)
}

func (a *botWorkbenchAdapter) ListInbox(ctx context.Context, req appport.InboxListRequest) (appport.InboxListResult, error) {
	return a.local.ListInbox(ctx, req)
}

func (a *botWorkbenchAdapter) SendInbox(ctx context.Context, req appport.InboxSendRequest) (appport.InboxMessageResult, error) {
	return a.local.SendInboxMessage(ctx, req)
}

func (a *botWorkbenchAdapter) AckInbox(ctx context.Context, req appport.InboxAckRequest) (appport.InboxMutationResult, error) {
	return a.local.AckInbox(ctx, req)
}

// --- ObserveOps ---

func (a *botWorkbenchAdapter) GitStatus(ctx context.Context, workspace string) (appport.GitStatusResult, error) {
	return a.local.GitStatus(ctx, appport.GitTargetRequest{Workspace: workspace})
}

func (a *botWorkbenchAdapter) GitDiff(ctx context.Context, workspace, path string, staged bool) (appport.GitDiffResult, error) {
	return a.local.GitDiff(ctx, appport.GitDiffRequest{Workspace: workspace, Path: path, Staged: staged})
}

func (a *botWorkbenchAdapter) WorkspacePS(ctx context.Context, includePorts bool) (appport.WorkspacePSResult, error) {
	return a.local.WorkspacePS(ctx, includePorts, false)
}

func (a *botWorkbenchAdapter) ListPorts(ctx context.Context, workspace string) (appport.PortsListResult, error) {
	return a.local.ListPorts(ctx, workspace)
}

func (a *botWorkbenchAdapter) Diagnostics(ctx context.Context) (appport.DiagnosticsSummary, error) {
	return a.local.Diagnostics(ctx)
}

func (a *botWorkbenchAdapter) ListExternalAgents(ctx context.Context) ([]appport.EcosystemExternalHarnessInfo, error) {
	if ctx != nil && ctx.Err() != nil {
		return nil, mapControlErr(ctx.Err())
	}
	cfg := a.disp.k.Config()
	return collectExternalHarnessInfos(a.disp.k.Root(), cfg.ExtraPaths), nil
}
