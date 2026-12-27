package server

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"dodo/internal/agent/contract"
	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core/events"
	"dodo/internal/daemon"
)

// --- Config & Model Catalog Domain Operations ---

const redactedHeaderValue = "[REDACTED]"

func isSensitiveHeaderName(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if low == "" {
		return false
	}
	if low == "authorization" || low == "proxy-authorization" || low == "cookie" || low == "set-cookie" {
		return true
	}
	return low == "key" || strings.HasSuffix(low, "_key") || strings.HasSuffix(low, "-key") ||
		strings.Contains(low, "api-key") || strings.Contains(low, "apikey") ||
		strings.Contains(low, "api_key") || strings.Contains(low, "password") ||
		strings.Contains(low, "passwd") || strings.Contains(low, "credential") ||
		strings.Contains(low, "private") || strings.Contains(low, "token") ||
		strings.Contains(low, "secret") || strings.Contains(low, "auth")
}

func isPlaceholderHeaderValue(v string) bool {
	t := strings.TrimSpace(v)
	return (strings.HasPrefix(t, "${env:") && strings.HasSuffix(t, "}")) ||
		(strings.HasPrefix(t, "${secret:") && strings.HasSuffix(t, "}"))
}

func redactProviderHeaders(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		if isSensitiveHeaderName(k) && strings.TrimSpace(v) != "" && !isPlaceholderHeaderValue(v) {
			out[k] = redactedHeaderValue
		} else {
			out[k] = v
		}
	}
	return out
}

func reloadSecretsFromStore(cfgPath, backend string, fallbackProviders map[string]string, fallbackMCP map[string]config.BoundMCPSecret) (map[string]string, map[string]config.BoundMCPSecret) {
	if strings.TrimSpace(cfgPath) == "" {
		return fallbackProviders, fallbackMCP
	}
	config.InvalidateSecretStoreCache()
	store, _ := config.OpenSecretStore(cfgPath, backend)
	if bundle, _, err := store.Load(); err == nil {
		return bundle.Providers, bundle.MCPSecrets
	}
	return fallbackProviders, fallbackMCP
}

func notifySiblingDaemonsConfigChanged(cfgPath, excludeDaemonID string) {
	if strings.TrimSpace(cfgPath) == "" {
		return
	}
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		daemon.NotifyConfigChanged(ctx, cfgPath, strings.TrimSpace(excludeDaemonID))
	}()
}

func (s *WorkbenchDomainService) WorkbenchGetConfig(ctx context.Context) (appport.ConfigSnapshot, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.ConfigSnapshot{}, ctx.Err()
	}
	if s == nil || s.k == nil {
		return appport.ConfigSnapshot{}, appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	cfg := s.k.Config()
	root := s.k.Root()

	presets := config.AllThemePresets(cfg.FilePath)
	if len(presets) == 0 {
		presets = config.ThemePresets()
	}
	featuredSet := make(map[string]bool)
	for _, fn := range config.FeaturedThemeNames() {
		featuredSet[strings.ToLower(fn)] = true
	}
	themes := make([]string, 0, len(presets)+1)
	presetSummaries := make([]appport.ThemePresetSummary, 0, len(presets))
	seenTheme := make(map[string]bool, len(presets)+1)
	for _, p := range presets {
		key := strings.ToLower(strings.TrimSpace(p.Theme.Name))
		if key != "" && !seenTheme[key] {
			seenTheme[key] = true
			themes = append(themes, p.Theme.Name)
			presetSummaries = append(presetSummaries, appport.ThemePresetSummary{
				Name:        p.Theme.Name,
				Label:       p.Label,
				Description: p.Description,
				Tone:        p.Tone(),
				Custom:      p.Custom,
				Featured:    featuredSet[key],
			})
		}
	}
	if !seenTheme["auto"] {
		themes = append(themes, "auto")
	}

	if cfg.FilePath != "" && s.m != nil && s.m.Catalog() != nil {
		s.m.Catalog().WarmMetadataCache(filepath.Dir(cfg.FilePath))
	}

	provIDs := config.SortedProviderIDs(cfg.NativeAgent.Providers)
	providers := make([]appport.ProviderSummary, 0, len(provIDs))
	models := make([]appport.ModelSummary, 0, len(provIDs)*2)
	for _, pid := range provIDs {
		p := cfg.NativeAgent.Providers[pid]
		pModels := cfg.NativeAgent.ModelsForProvider(pid)
		resolvedKey, keySrc := config.ResolveProviderAPIKey(pid, p, cfg.AgentSecrets)
		hdrs := redactProviderHeaders(p.Headers)
		providers = append(providers, appport.ProviderSummary{
			ID:                pid,
			Name:              p.EffectiveName(pid),
			Kind:              p.Kind,
			BaseURL:           p.BaseURL,
			APIKeyEnv:         p.APIKeyEnv,
			HasAPIKey:         strings.TrimSpace(resolvedKey) != "",
			KeySource:         keySrc,
			IsLocal:           config.ProviderIsLocal(p),
			NeedsAPIKey:       config.ProviderNeedsAPIKey(p),
			AllowInsecureHTTP: p.AllowInsecureHTTP,
			TimeoutSec:        p.TimeoutSec,
			ContextWindow:     p.ContextWindow,
			MaxInputTokens:    p.MaxInputTokens,
			MaxOutputTokens:   p.MaxOutputTokens,
			Headers:           hdrs,
			Disabled:          p.Disabled,
			ModelCount:        len(pModels),
		})
		for _, mc := range pModels {
			isDef := strings.EqualFold(pid, cfg.NativeAgent.DefaultProvider) &&
				strings.EqualFold(mc.ID, cfg.NativeAgent.DefaultModel)
			thinkMode := ""
			if mc.SupportsThinking != nil {
				if *mc.SupportsThinking {
					thinkMode = "on"
				} else {
					thinkMode = "off"
				}
			}
			var eff contract.ModelInfo
			if s.m != nil && s.m.Catalog() != nil {
				eff = s.m.Catalog().ResolveModelInfoFull(pid, mc.ID, p, cfg.NativeAgent.ContextWindow, cfg.NativeAgent.MaxInputTokens, cfg.NativeAgent.MaxOutputTokens)
			} else {
				eff = contract.ResolveModelInfoFull(pid, mc.ID, p, cfg.NativeAgent.ContextWindow, cfg.NativeAgent.MaxInputTokens, cfg.NativeAgent.MaxOutputTokens)
			}
			models = append(models, appport.ModelSummary{
				ProviderID:                pid,
				ModelID:                   mc.ID,
				Name:                      mc.EffectiveName(),
				ContextWindow:             mc.ContextWindow,
				MaxInputTokens:            mc.MaxInputTokens,
				MaxOutputTokens:           mc.MaxOutputTokens,
				EffectiveContextWindow:    eff.ContextWindow,
				EffectiveMaxInputTokens:   eff.EffectiveMaxInputTokens(),
				EffectiveMaxOutputTokens:  eff.MaxOutputTokens,
				SupportsThinking:          mc.SupportsThinking != nil && *mc.SupportsThinking,
				EffectiveSupportsThinking: eff.SupportsThinking,
				ThinkingMode:              thinkMode,
				SupportsTools:             mc.SupportsTools == nil || *mc.SupportsTools,
				InputPricePerMTok:         eff.InputPricePerMTok,
				OutputPricePerMTok:        eff.OutputPricePerMTok,
				MetadataSource:            eff.MetadataSource,
				Disabled:                  mc.Disabled || p.Disabled,
				IsDefault:                 isDef,
			})
		}
	}

	var themeOverrides map[string]string
	if len(cfg.Theme.Overrides) > 0 {
		themeOverrides = make(map[string]string, len(cfg.Theme.Overrides))
		maps.Copy(themeOverrides, cfg.Theme.Overrides)
	}
	var tools map[string]string
	if len(cfg.Tools) > 0 {
		tools = make(map[string]string, len(cfg.Tools))
		maps.Copy(tools, cfg.Tools)
	}
	var sources map[string]string
	if len(cfg.Sources) > 0 {
		sources = make(map[string]string, len(cfg.Sources))
		for k, v := range cfg.Sources {
			sources[k] = string(v)
		}
	}
	var kb map[string]string
	if len(cfg.Keybindings) > 0 {
		kb = make(map[string]string, len(cfg.Keybindings))
		maps.Copy(kb, cfg.Keybindings)
	}
	termInbox := cfg.TerminalNotificationsInbox == nil || *cfg.TerminalNotificationsInbox
	secretBackend := strings.TrimSpace(cfg.SecretBackend)
	if secretBackend == "" {
		secretBackend = "file"
	}

	trusted, trustDirect, trustParent := workspaceTrustDetail(cfg.TrustedFolders, root)
	return appport.ConfigSnapshot{
		ConfigPath:                 cfg.FilePath,
		ProjectConfigPath:          cfg.ProjectFilePath,
		ConfigWatchError:           s.k.ConfigWatchError(),
		UserName:                   cfg.EffectiveUserName(),
		UserNameConfigured:         cfg.HasConfiguredUserName(),
		DefaultAgent:               cfg.DefaultAgent,
		DefaultProvider:            cfg.NativeAgent.DefaultProvider,
		DefaultModel:               cfg.NativeAgent.DefaultModel,
		DefaultMode:                cfg.NativeAgent.EffectiveMode(),
		ReasoningEffort:            cfg.NativeAgent.ReasoningEffort,
		ThemeName:                  cfg.Theme.Name,
		ThemeMode:                  cfg.Theme.Mode,
		ThemeDark:                  cfg.Theme.EffectiveDark(),
		ThemeLight:                 cfg.Theme.EffectiveLight(),
		ThemeBackground:            cfg.Theme.Background,
		ThemeForeground:            cfg.Theme.Foreground,
		ThemeAccent:                cfg.Theme.Accent,
		ThemeSyntax:                cfg.Theme.Syntax,
		ThemeOverrides:             themeOverrides,
		MouseCapture:               cfg.MouseCapture,
		SidebarShowPanes:           cfg.SidebarShowPanes,
		SidebarLayout:              cfg.EffectiveSidebarLayout(),
		ActivityIcons:              cfg.ActivityIcons,
		DesktopNotifications:       cfg.EffectiveDesktopNotifications(),
		TerminalNotificationsInbox: termInbox,
		TerminalScrollback:         cfg.TerminalScrollback,
		SessionRestore:             cfg.SessionRestore,
		ReviewDefaultViewMode:      cfg.AgentReview.EffectiveViewMode(),
		SecretBackend:              secretBackend,
		Shell:                      cfg.Shell,
		ShellArgs:                  append([]string(nil), cfg.ShellArgs...),
		WorkspaceRoot:              root,
		WorkspaceTrusted:           trusted,
		WorkspaceTrustDirect:       trustDirect,
		WorkspaceTrustParent:       trustParent,
		TrustedFolders:             append([]string(nil), cfg.TrustedFolders...),
		Tools:                      tools,
		SettingSources:             sources,
		Keybindings:                kb,
		AvailableThemes:            themes,
		ThemePresets:               presetSummaries,
		Providers:                  providers,
		Models:                     models,
	}, nil
}

func (s *WorkbenchDomainService) WorkbenchUpdateConfig(ctx context.Context, req appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.ConfigSnapshot{}, ctx.Err()
	}
	if s == nil || s.k == nil {
		return appport.ConfigSnapshot{}, appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	cfg := s.k.Config()
	root := s.k.Root()

	// Single-setting reset to default path (e.g. "userName", "theme.accent", "shell").
	if key := strings.TrimSpace(req.ResetSettingKey); key != "" {
		if req.Persist && strings.TrimSpace(cfg.FilePath) != "" {
			path := strings.Split(key, ".")
			if err := config.DeleteSettingPath(cfg.FilePath, path); err != nil {
				return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
			}
			snap, err := s.WorkbenchReloadConfig(ctx)
			if err == nil {
				notifySiblingDaemonsConfigChanged(cfg.FilePath, s.k.DaemonID())
			}
			return snap, err
		}
		return s.WorkbenchGetConfig(ctx)
	}

	next := cfg
	next.Theme = cfg.Theme.Clone()

	if req.UserName != nil {
		if err := config.ValidateUserName(*req.UserName); err != nil {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		val := config.SanitizeUserName(*req.UserName)
		if val == "" {
			val = config.DefaultUserName
		}
		next.UserName = val
	}
	if req.ThemeName != nil {
		name := strings.TrimSpace(*req.ThemeName)
		if name == "" {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "themeName cannot be empty")
		}
		preset, ok := config.FindThemeInConfig(cfg.FilePath, name)
		if !ok {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("unknown theme %q", name))
		}
		// Preserve user's auto pairs, transparent/opaque background choice, and fine-grained overrides.
		prevDark, prevLight := next.Theme.Dark, next.Theme.Light
		prevBG := next.Theme.Background
		prevOverrides := next.Theme.Overrides
		next.Theme = preset.Theme.Clone()
		next.Theme.Dark = prevDark
		next.Theme.Light = prevLight
		if strings.EqualFold(prevBG, "transparent") || strings.EqualFold(prevBG, "none") || strings.EqualFold(prevBG, "opaque") {
			next.Theme.Background = prevBG
		}
		next.Theme.Overrides = prevOverrides
		if strings.EqualFold(name, "auto") {
			next.Theme.Mode = "auto"
		} else {
			next.Theme.Mode = ""
		}
	}
	if req.ThemeMode != nil {
		mode := strings.ToLower(strings.TrimSpace(*req.ThemeMode))
		switch mode {
		case "", "auto":
			next.Theme.Mode = mode
		case "dark", "light":
			next.Theme.Mode = mode
			if req.ThemeName == nil {
				next.Theme.Name = ""
			}
		case "high-contrast", "hc":
			if preset, ok := config.FindThemeInConfig(cfg.FilePath, "high-contrast"); ok {
				prevDark, prevLight := next.Theme.Dark, next.Theme.Light
				prevBG := next.Theme.Background
				prevOverrides := next.Theme.Overrides
				next.Theme = preset.Theme.Clone()
				next.Theme.Dark = prevDark
				next.Theme.Light = prevLight
				if strings.EqualFold(prevBG, "transparent") || strings.EqualFold(prevBG, "none") || strings.EqualFold(prevBG, "opaque") {
					next.Theme.Background = prevBG
				}
				next.Theme.Overrides = prevOverrides
				next.Theme.Mode = ""
				hc := "high-contrast"
				req.ThemeName = &hc
				req.ThemeMode = nil
			}
		default:
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "themeMode must be auto, dark, or light")
		}
	}
	if req.ThemeDark != nil {
		d := strings.TrimSpace(*req.ThemeDark)
		if d != "" {
			if _, ok := config.FindThemeInConfig(cfg.FilePath, d); !ok || strings.EqualFold(d, "auto") {
				return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("unknown theme.dark %q", d))
			}
		}
		next.Theme.Dark = d
	}
	if req.ThemeLight != nil {
		l := strings.TrimSpace(*req.ThemeLight)
		if l != "" {
			if _, ok := config.FindThemeInConfig(cfg.FilePath, l); !ok || strings.EqualFold(l, "auto") {
				return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("unknown theme.light %q", l))
			}
		}
		next.Theme.Light = l
	}
	if req.ThemeBackground != nil {
		bg := strings.TrimSpace(*req.ThemeBackground)
		if bg != "" && !strings.EqualFold(bg, "transparent") && !strings.EqualFold(bg, "none") && !strings.EqualFold(bg, "opaque") {
			norm, ok := config.NormalizeHexColor(bg)
			if !ok {
				return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "themeBackground must be #rrggbb, transparent, opaque, or empty")
			}
			bg = norm
		}
		next.Theme.Background = strings.ToLower(bg)
		if len(next.Theme.Overrides) > 0 {
			for k := range next.Theme.Overrides {
				if canon, ok := config.CanonicalThemeOverrideKey(k); ok && canon == "background" {
					delete(next.Theme.Overrides, k)
				}
			}
		}
	}
	if req.ThemeForeground != nil {
		fg := strings.TrimSpace(*req.ThemeForeground)
		if fg != "" {
			norm, ok := config.NormalizeHexColor(fg)
			if !ok {
				return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "themeForeground must be #rrggbb or empty")
			}
			fg = norm
		}
		next.Theme.Foreground = fg
	}
	if req.ThemeAccent != nil {
		ac := strings.TrimSpace(*req.ThemeAccent)
		if ac != "" {
			norm, ok := config.NormalizeHexColor(ac)
			if !ok {
				return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "themeAccent must be #rrggbb or empty")
			}
			ac = norm
		}
		next.Theme.Accent = ac
	}
	if req.ThemeSyntax != nil {
		next.Theme.Syntax = strings.TrimSpace(*req.ThemeSyntax)
	}
	if req.ResetThemeOverrides {
		next.Theme.Background = ""
		next.Theme.Foreground = ""
		next.Theme.Accent = ""
		next.Theme.Syntax = ""
		next.Theme.Overrides = nil
		if preset, ok := config.FindThemeInConfig(cfg.FilePath, next.Theme.Name); ok {
			d, l, m := next.Theme.Dark, next.Theme.Light, next.Theme.Mode
			next.Theme = preset.Theme.Clone()
			next.Theme.Dark, next.Theme.Light, next.Theme.Mode = d, l, m
		}
	}
	if req.MouseCapture != nil {
		next.MouseCapture = *req.MouseCapture
	}
	if req.SidebarShowPanes != nil {
		next.SidebarShowPanes = *req.SidebarShowPanes
	}
	if req.SidebarLayout != nil {
		mode := strings.ToLower(strings.TrimSpace(*req.SidebarLayout))
		if mode == "" {
			mode = config.SidebarLayoutStacked
		}
		if !config.ValidSidebarLayout(mode) {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "sidebarLayout must be stacked or tabs")
		}
		next.SidebarLayout = mode
	}
	if req.ActivityIcons != nil {
		mode := strings.ToLower(strings.TrimSpace(*req.ActivityIcons))
		if !config.ValidActivityIconMode(mode) {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "activityIcons must be auto, nerd, unicode, or ascii")
		}
		next.ActivityIcons = mode
	}
	if req.DesktopNotifications != nil {
		mode := strings.ToLower(strings.TrimSpace(*req.DesktopNotifications))
		if !config.ValidDesktopNotificationMode(mode) {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "desktopNotifications must be auto, always, or off")
		}
		if mode == "" {
			mode = "auto"
		}
		next.DesktopNotifications = mode
	}
	if req.TerminalNotificationsInbox != nil {
		v := *req.TerminalNotificationsInbox
		next.TerminalNotificationsInbox = &v
	}
	if req.TerminalScrollback != nil {
		lines := *req.TerminalScrollback
		if lines < 500 || lines > 100000 {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "terminalScrollback must be between 500 and 100000")
		}
		next.TerminalScrollback = lines
	}
	if req.SessionRestore != nil {
		sr := strings.ToLower(strings.TrimSpace(*req.SessionRestore))
		if sr == "" {
			sr = "prompt"
		}
		if sr != "prompt" && sr != "auto" && sr != "off" {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "sessionRestore must be prompt, auto, or off")
		}
		next.SessionRestore = sr
	}
	if req.ReviewDefaultViewMode != nil {
		vm := strings.ToLower(strings.TrimSpace(*req.ReviewDefaultViewMode))
		if vm != "" && vm != "unified" && vm != "split" {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "reviewDefaultViewMode must be unified or split")
		}
		next.AgentReview.DefaultViewMode = vm
	}
	if req.SecretBackend != nil {
		sb := strings.ToLower(strings.TrimSpace(*req.SecretBackend))
		if sb != "" && sb != "file" && sb != "keychain" {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "secretBackend must be file or keychain")
		}
		if sb == "keychain" {
			if avail, detail := config.KeychainAvailable(); !avail {
				return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "keychain unavailable: "+detail)
			}
		}
		next.SecretBackend = sb
		next.AgentSecrets, next.AgentMCPSecrets = reloadSecretsFromStore(cfg.FilePath, sb, next.AgentSecrets, next.AgentMCPSecrets)
	}
	if req.Shell != nil {
		next.Shell = strings.TrimSpace(*req.Shell)
	}
	if req.ShellArgs != nil {
		next.ShellArgs = append([]string(nil), (*req.ShellArgs)...)
	}
	if req.DefaultProvider != nil {
		pid := strings.TrimSpace(*req.DefaultProvider)
		if pid != "" && len(cfg.NativeAgent.Providers) > 0 {
			if _, ok := cfg.NativeAgent.Providers[pid]; !ok {
				return appport.ConfigSnapshot{}, appport.NewError(appport.CodeNotFound, "provider not found: "+pid)
			}
		}
		next.NativeAgent.DefaultProvider = pid
	}
	if req.DefaultModel != nil {
		next.NativeAgent.DefaultModel = strings.TrimSpace(*req.DefaultModel)
	}
	if req.DefaultMode != nil {
		mode, ok := config.NormalizeAgentMode(*req.DefaultMode)
		if !ok {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("invalid agent mode %q", *req.DefaultMode))
		}
		next.NativeAgent.DefaultMode = mode
	}
	if req.ReasoningEffort != nil {
		eff, ok := config.NormalizeReasoningEffort(*req.ReasoningEffort)
		if !ok {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("invalid reasoning effort %q", *req.ReasoningEffort))
		}
		next.NativeAgent.ReasoningEffort = eff
	}
	if req.TrustWorkspace != nil && root != "" {
		cleanRoot := filepath.Clean(root)
		folders := append([]string(nil), next.TrustedFolders...)
		if *req.TrustWorkspace {
			if !config.IsLocalFolderTrusted(folders, cleanRoot) {
				folders = append(folders, cleanRoot)
			}
		} else {
			canonRoot := canonicalCleanPath(cleanRoot)
			filtered := make([]string, 0, len(folders))
			removedDirect := false
			for _, f := range folders {
				if canonicalCleanPath(f) == canonRoot {
					removedDirect = true
					continue
				}
				filtered = append(filtered, f)
			}
			if !removedDirect {
				if trusted, _, parent := workspaceTrustDetail(filtered, cleanRoot); trusted && parent != "" {
					return appport.ConfigSnapshot{}, appport.NewError(
						appport.CodeInvalidArgument,
						fmt.Sprintf("workspace is trusted via parent folder %q; remove it in Trusted Folders", parent),
					)
				}
			}
			folders = filtered
		}
		next.TrustedFolders = folders
	}

	if req.Persist && strings.TrimSpace(cfg.FilePath) != "" {
		if err := persistWorkbenchConfigUpdate(cfg.FilePath, req, next); err != nil {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
	}

	s.k.UpdateConfig(next)
	if req.Persist && strings.TrimSpace(cfg.FilePath) != "" {
		notifySiblingDaemonsConfigChanged(cfg.FilePath, s.k.DaemonID())
	}
	s.k.PublishEvent(events.Event{Type: "config.updated", Detail: "updated"})
	return s.WorkbenchGetConfig(ctx)
}

func (s *WorkbenchDomainService) WorkbenchReloadConfig(ctx context.Context) (appport.ConfigSnapshot, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.ConfigSnapshot{}, ctx.Err()
	}
	if s == nil || s.k == nil {
		return appport.ConfigSnapshot{}, appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	cfg := s.k.Config()
	root := s.k.Root()
	if strings.TrimSpace(cfg.FilePath) != "" {
		config.InvalidateExternalThemeCache()
		fresh, err := config.LoadWithOptions(config.LoadOptions{
			GlobalPath:    cfg.FilePath,
			WorkspaceRoot: root,
		})
		if err != nil {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
		s.k.ReloadConfig(fresh)
	} else {
		s.k.ReloadConfig(cfg)
	}
	// ReloadConfig already emits config.updated via WorkspaceManager.updateConfig.
	return s.WorkbenchGetConfig(ctx)
}

func canonicalCleanPath(p string) string {
	p = strings.TrimSpace(p)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, `~\`) {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				p = home
			} else {
				p = filepath.Join(home, p[2:])
			}
		}
	}
	if abs, err := filepath.Abs(p); err == nil {
		p = abs
	}
	p = filepath.Clean(p)
	if real, err := filepath.EvalSymlinks(p); err == nil {
		p = filepath.Clean(real)
	}
	return p
}

func workspaceTrustDetail(trustedFolders []string, wsRoot string) (trusted, direct bool, parent string) {
	if strings.TrimSpace(wsRoot) == "" {
		return false, false, ""
	}
	if !config.IsLocalFolderTrusted(trustedFolders, wsRoot) {
		return false, false, ""
	}
	canonWS := canonicalCleanPath(wsRoot)
	for _, tf := range trustedFolders {
		canonTF := canonicalCleanPath(tf)
		if canonTF == canonWS {
			return true, true, ""
		}
		if rel, err := filepath.Rel(canonTF, canonWS); err == nil && rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
			if parent == "" || len(canonTF) > len(canonicalCleanPath(parent)) {
				parent = tf
			}
		}
	}
	return true, false, parent
}

var _ = os.Getenv
var _ = slices.Clone[[]string]
