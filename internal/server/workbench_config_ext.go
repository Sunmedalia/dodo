package server

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core/events"
)

func (s *WorkbenchDomainService) storedBotAPIKey(cfgPath string) string {
	s.botKeyMu.RLock()
	if s.memBotKeySet || strings.TrimSpace(cfgPath) == "" {
		v := s.memBotKey
		s.botKeyMu.RUnlock()
		return v
	}
	s.botKeyMu.RUnlock()
	if key, err := config.LoadBotAPIKey(cfgPath); err == nil {
		return key
	}
	return ""
}

func (s *WorkbenchDomainService) clearMemBotAPIKeyOverride() {
	s.botKeyMu.Lock()
	s.memBotKey = ""
	s.memBotKeySet = false
	s.botKeyMu.Unlock()
}

func (s *WorkbenchDomainService) setStoredBotAPIKey(cfgPath, apiKey string, persist bool) error {
	key := strings.TrimSpace(apiKey)
	if !persist || strings.TrimSpace(cfgPath) == "" {
		s.botKeyMu.Lock()
		s.memBotKey = key
		s.memBotKeySet = true
		s.botKeyMu.Unlock()
		return nil
	}
	if err := config.SaveBotAPIKey(cfgPath, key); err != nil {
		return err
	}
	s.clearMemBotAPIKeyOverride()
	return nil
}

func (s *WorkbenchDomainService) deleteStoredBotAPIKey(cfgPath string, persist bool) error {
	if !persist || strings.TrimSpace(cfgPath) == "" {
		s.botKeyMu.Lock()
		s.memBotKey = ""
		s.memBotKeySet = true
		s.botKeyMu.Unlock()
		return nil
	}
	if err := config.DeleteBotAPIKey(cfgPath); err != nil {
		return err
	}
	s.clearMemBotAPIKeyOverride()
	return nil
}

func (s *WorkbenchDomainService) buildBotConfigInfo(cfg config.Config) appport.BotConfigInfo {
	storedKey := s.storedBotAPIKey(cfg.FilePath)
	resolvedKey, keySrc := config.ResolveBotAPIKey(cfg.Bot, storedKey)
	var cacheKey *bool
	if cfg.Bot.PromptCacheKey != nil {
		v := *cfg.Bot.PromptCacheKey
		cacheKey = &v
	}
	return appport.BotConfigInfo{
		Enabled:            cfg.Bot.IsEnabled(),
		Kind:               cfg.Bot.EffectiveKind(),
		BaseURL:            strings.TrimSpace(cfg.Bot.BaseURL),
		APIKeyEnv:          strings.TrimSpace(cfg.Bot.APIKeyEnv),
		Model:              strings.TrimSpace(cfg.Bot.Model),
		HasAPIKey:          strings.TrimSpace(resolvedKey) != "" || keySrc == "headers",
		KeySource:          keySrc,
		Headers:            redactHeaders(cfg.Bot.Headers),
		AllowInsecureHTTP:  cfg.Bot.AllowInsecureHTTP,
		MaxSteps:           cfg.Bot.EffectiveMaxSteps(),
		TimeoutSec:         cfg.Bot.EffectiveTimeoutSec(),
		PermissionMode:     cfg.Bot.EffectivePermissionMode(),
		ConfirmDestructive: cfg.Bot.EffectiveConfirmDestructive(),
		PromptCacheTTL:     cfg.Bot.EffectivePromptCacheTTL(),
		MessageCacheTTL:    cfg.Bot.EffectiveMessageCacheTTL(),
		PromptCacheKey:     cacheKey,
	}
}

func applyBotConfigPatch(dst *config.BotConfig, req appport.BotConfigUpdateRequest) error {
	if req.Enabled != nil {
		v := *req.Enabled
		dst.Enabled = &v
	}
	if req.Kind != nil {
		k := strings.TrimSpace(*req.Kind)
		if !config.ValidBotProviderKind(k) {
			return fmt.Errorf("bot.kind must be openai-chat, openai-responses, anthropic, or gemini (got %q)", k)
		}
		dst.Kind = config.BotConfig{Kind: k}.EffectiveKind()
	}
	if req.BaseURL != nil {
		raw := strings.TrimSpace(*req.BaseURL)
		if raw != "" {
			u, err := url.Parse(raw)
			if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
				return fmt.Errorf("bot.baseURL %q must be a valid http(s) URL", raw)
			}
		}
		dst.BaseURL = raw
	}
	if req.APIKeyEnv != nil {
		dst.APIKeyEnv = strings.TrimSpace(*req.APIKeyEnv)
	}
	if req.Model != nil {
		dst.Model = strings.TrimSpace(*req.Model)
	}
	if req.HeadersSet || req.Headers != nil {
		dst.Headers = mergeRedactedMapUpdate(dst.Headers, req.Headers)
	}
	if req.AllowInsecureHTTP != nil {
		dst.AllowInsecureHTTP = *req.AllowInsecureHTTP
	}
	if req.MaxSteps != nil {
		n := *req.MaxSteps
		if n < 0 || n > config.MaxBotStepsLimit {
			return fmt.Errorf("bot.maxSteps must be between 0 and %d", config.MaxBotStepsLimit)
		}
		dst.MaxSteps = n
	}
	if req.TimeoutSec != nil {
		n := *req.TimeoutSec
		if n < 0 || n > 600 {
			return fmt.Errorf("bot.timeoutSec must be between 0 and 600")
		}
		dst.TimeoutSec = n
	}
	if req.PermissionMode != nil {
		rawMode := strings.TrimSpace(*req.PermissionMode)
		if !config.ValidBotPermissionMode(rawMode) {
			return fmt.Errorf("bot.permissionMode must be bypass, confirm, or read-only (got %q)", rawMode)
		}
		mode := config.NormalizeBotPermissionMode(rawMode)
		dst.PermissionMode = mode
		if req.ConfirmDestructive == nil {
			v := mode == config.BotPermConfirm
			dst.ConfirmDestructive = &v
		}
	}
	if req.ConfirmDestructive != nil {
		v := *req.ConfirmDestructive
		dst.ConfirmDestructive = &v
		if req.PermissionMode == nil {
			if v {
				dst.PermissionMode = config.BotPermConfirm
			} else if dst.PermissionMode == "" || dst.PermissionMode == config.BotPermConfirm {
				dst.PermissionMode = config.BotPermBypass
			}
		}
	}
	if req.PromptCacheTTL != nil {
		ttl := strings.ToLower(strings.TrimSpace(*req.PromptCacheTTL))
		if !config.ValidBotPromptCacheTTL(ttl) {
			return fmt.Errorf("bot.promptCacheTTL must be auto, 5m, 1h, or 24h (got %q)", *req.PromptCacheTTL)
		}
		dst.PromptCacheTTL = ttl
	}
	if req.MessageCacheTTL != nil {
		ttl := strings.ToLower(strings.TrimSpace(*req.MessageCacheTTL))
		if !config.ValidBotMessageCacheTTL(ttl) {
			return fmt.Errorf("bot.messageCacheTTL must be 5m or 1h (got %q)", *req.MessageCacheTTL)
		}
		dst.MessageCacheTTL = ttl
	}
	if req.PromptCacheKey != nil {
		v := *req.PromptCacheKey
		dst.PromptCacheKey = &v
	}
	return nil
}

func (s *WorkbenchDomainService) applyBotAPIKeyUpdate(cfgPath string, req appport.BotConfigUpdateRequest, persist bool) error {
	if req.ClearAPIKey {
		return s.deleteStoredBotAPIKey(cfgPath, persist)
	}
	if req.APIKey != nil {
		return s.setStoredBotAPIKey(cfgPath, *req.APIKey, persist)
	}
	return nil
}

func (s *WorkbenchDomainService) WorkbenchGetBotConfig(ctx context.Context) (appport.BotConfigInfo, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotConfigInfo{}, ctx.Err()
	}
	if s == nil || s.k == nil {
		return appport.BotConfigInfo{}, appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	return s.buildBotConfigInfo(s.k.Config()), nil
}

func (s *WorkbenchDomainService) WorkbenchUpdateBotConfig(ctx context.Context, req appport.BotConfigUpdateRequest) (appport.BotConfigInfo, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotConfigInfo{}, ctx.Err()
	}
	if s == nil || s.k == nil {
		return appport.BotConfigInfo{}, appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	cfg := s.k.Config()
	next := cfg
	next.Bot = cfg.Bot.Clone()

	if err := applyBotConfigPatch(&next.Bot, req); err != nil {
		return appport.BotConfigInfo{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
	}
	if req.Persist && strings.TrimSpace(cfg.FilePath) != "" {
		if err := config.UpdateBotConfig(cfg.FilePath, func(b *config.BotConfig) error {
			return applyBotConfigPatch(b, req)
		}); err != nil {
			return appport.BotConfigInfo{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
	}
	if err := s.applyBotAPIKeyUpdate(cfg.FilePath, req, req.Persist); err != nil {
		return appport.BotConfigInfo{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
	}
	next.BotAPIKey = s.storedBotAPIKey(cfg.FilePath)

	s.k.UpdateConfig(next)
	if req.Persist && strings.TrimSpace(cfg.FilePath) != "" {
		notifySiblingDaemonsConfigChanged(cfg.FilePath, s.k.DaemonID())
	}
	s.k.PublishEvent(events.Event{Type: "config.updated", Detail: "bot:updated"})
	s.k.PublishEvent(events.Event{Type: "bot.updated", Detail: "config"})
	return s.buildBotConfigInfo(next), nil
}

func (s *WorkbenchDomainService) WorkbenchSetBotAPIKey(ctx context.Context, apiKey string) (appport.BotConfigInfo, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotConfigInfo{}, ctx.Err()
	}
	if s == nil || s.k == nil {
		return appport.BotConfigInfo{}, appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	cfg := s.k.Config()
	if err := s.setStoredBotAPIKey(cfg.FilePath, apiKey, true); err != nil {
		return appport.BotConfigInfo{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
	}
	next := cfg
	next.BotAPIKey = s.storedBotAPIKey(cfg.FilePath)
	s.k.UpdateConfig(next)
	notifySiblingDaemonsConfigChanged(cfg.FilePath, s.k.DaemonID())
	s.k.PublishEvent(events.Event{Type: "config.updated", Detail: "bot:key_set"})
	s.k.PublishEvent(events.Event{Type: "bot.updated", Detail: "key_set"})
	return s.buildBotConfigInfo(next), nil
}

func (s *WorkbenchDomainService) WorkbenchDeleteBotAPIKey(ctx context.Context) (appport.BotConfigInfo, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.BotConfigInfo{}, ctx.Err()
	}
	if s == nil || s.k == nil {
		return appport.BotConfigInfo{}, appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	cfg := s.k.Config()
	if err := s.deleteStoredBotAPIKey(cfg.FilePath, true); err != nil {
		return appport.BotConfigInfo{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
	}
	next := cfg
	next.BotAPIKey = s.storedBotAPIKey(cfg.FilePath)
	s.k.UpdateConfig(next)
	notifySiblingDaemonsConfigChanged(cfg.FilePath, s.k.DaemonID())
	s.k.PublishEvent(events.Event{Type: "config.updated", Detail: "bot:key_deleted"})
	s.k.PublishEvent(events.Event{Type: "bot.updated", Detail: "key_deleted"})
	return s.buildBotConfigInfo(next), nil
}

func (s *WorkbenchDomainService) WorkbenchInspectEcosystem(ctx context.Context) (appport.EcosystemSnapshot, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.EcosystemSnapshot{}, ctx.Err()
	}
	if s == nil || s.k == nil {
		return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	cfg := s.k.Config()
	root := s.k.Root()
	_, trustDirect, trustParent := workspaceTrustDetail(cfg.TrustedFolders, root)

	hookSrc := "global"
	if cfg.Sources["hooks"] == config.SourceProject {
		hookSrc = "project"
	}
	hooks := make([]appport.EcosystemHookInfo, 0, len(cfg.Hooks))
	for i, h := range cfg.Hooks {
		hooks = append(hooks, appport.EcosystemHookInfo{
			Index:      i,
			Event:      h.Event,
			MatchTool:  h.MatchTool,
			Command:    h.Command,
			Args:       append([]string(nil), h.Args...),
			TimeoutSec: h.EffectiveTimeoutSec(),
			Disabled:   h.Disabled,
			Source:     hookSrc,
		})
	}

	secretsPath := ""
	secretsOK := true
	secretsWarn := ""
	if cfg.FilePath != "" {
		p, ok := config.CheckBotSecretPermissions(cfg.FilePath)
		secretsPath = p
		secretsOK = ok
		if !ok {
			secretsWarn = fmt.Sprintf("%s has overly permissive permissions; tighten to 0600", p)
		}
	}

	kb := make(map[string]string, len(cfg.Keybindings))
	maps.Copy(kb, cfg.Keybindings)
	tools := make(map[string]string, len(cfg.Tools))
	maps.Copy(tools, cfg.Tools)

	extHarnesses := collectExternalHarnessInfos(root, cfg.ExtraPaths)

	return appport.EcosystemSnapshot{
		Hooks:                hooks,
		ExternalHarnesses:    extHarnesses,
		Bot:                  s.buildBotConfigInfo(cfg),
		ExtraPaths:           append([]string(nil), cfg.ExtraPaths...),
		Tools:                tools,
		TrustedFolders:       append([]string(nil), cfg.TrustedFolders...),
		WorkspaceTrustDirect: trustDirect,
		WorkspaceTrustParent: trustParent,
		DaemonActive:         strings.TrimSpace(s.k.DaemonID()) != "",
		Keybindings:          kb,
		SecretsPath:          secretsPath,
		SecretsModeOK:        secretsOK,
		SecretsWarning:       secretsWarn,
		ThemeAccentOverride:  cfg.Theme.Accent,
		ThemeBackground:      cfg.Theme.Background,
		ThemeForeground:      cfg.Theme.Foreground,
		ThemeSyntax:          cfg.Theme.Syntax,
		ThemeDark:            cfg.Theme.EffectiveDark(),
		ThemeLight:           cfg.Theme.EffectiveLight(),
	}, nil
}
