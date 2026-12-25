package server

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core/events"
)

// --- Config & Model Catalog Domain Operations ---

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
	themes := make([]string, 0, len(presets)+1)
	seenTheme := make(map[string]bool, len(presets)+1)
	for _, p := range presets {
		if p.Theme.Name != "" && !seenTheme[p.Theme.Name] {
			seenTheme[p.Theme.Name] = true
			themes = append(themes, p.Theme.Name)
		}
	}
	if !seenTheme["auto"] {
		themes = append(themes, "auto")
	}

	provIDs := config.SortedProviderIDs(cfg.NativeAgent.Providers)
	providers := make([]appport.ProviderSummary, 0, len(provIDs))
	models := make([]appport.ModelSummary, 0, len(provIDs)*2)
	for _, pid := range provIDs {
		p := cfg.NativeAgent.Providers[pid]
		pModels := cfg.NativeAgent.ModelsForProvider(pid)
		hasKey := strings.TrimSpace(cfg.AgentSecrets[pid]) != "" ||
			(strings.TrimSpace(p.APIKeyEnv) != "" && strings.TrimSpace(os.Getenv(p.APIKeyEnv)) != "")
		providers = append(providers, appport.ProviderSummary{
			ID:         pid,
			Name:       p.EffectiveName(pid),
			Kind:       p.Kind,
			BaseURL:    p.BaseURL,
			APIKeyEnv:  p.APIKeyEnv,
			HasAPIKey:  hasKey,
			Disabled:   p.Disabled,
			ModelCount: len(pModels),
		})
		for _, mc := range pModels {
			isDef := strings.EqualFold(pid, cfg.NativeAgent.DefaultProvider) &&
				strings.EqualFold(mc.ID, cfg.NativeAgent.DefaultModel)
			models = append(models, appport.ModelSummary{
				ProviderID:       pid,
				ModelID:          mc.ID,
				Name:             mc.EffectiveName(),
				ContextWindow:    mc.ContextWindow,
				MaxOutputTokens:  mc.MaxOutputTokens,
				SupportsThinking: mc.SupportsThinking != nil && *mc.SupportsThinking,
				SupportsTools:    mc.SupportsTools == nil || *mc.SupportsTools,
				Disabled:         mc.Disabled || p.Disabled,
				IsDefault:        isDef,
			})
		}
	}

	return appport.ConfigSnapshot{
		ConfigPath:           cfg.FilePath,
		ProjectConfigPath:    cfg.ProjectFilePath,
		UserName:             cfg.EffectiveUserName(),
		DefaultAgent:         cfg.DefaultAgent,
		DefaultProvider:      cfg.NativeAgent.DefaultProvider,
		DefaultModel:         cfg.NativeAgent.DefaultModel,
		DefaultMode:          cfg.NativeAgent.EffectiveMode(),
		ReasoningEffort:      cfg.NativeAgent.ReasoningEffort,
		ThemeName:            cfg.Theme.Name,
		ThemeMode:            cfg.Theme.Mode,
		MouseCapture:         cfg.MouseCapture,
		SidebarShowPanes:     cfg.SidebarShowPanes,
		ActivityIcons:        cfg.ActivityIcons,
		DesktopNotifications: cfg.EffectiveDesktopNotifications(),
		TerminalScrollback:   cfg.TerminalScrollback,
		SessionRestore:       cfg.SessionRestore,
		Shell:                cfg.Shell,
		WorkspaceRoot:        root,
		WorkspaceTrusted:     config.IsLocalFolderTrusted(cfg.TrustedFolders, root),
		AvailableThemes:      themes,
		Providers:            providers,
		Models:               models,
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
	next := cfg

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
		if preset, ok := config.FindThemeInConfig(cfg.FilePath, name); ok {
			next.Theme = preset.Theme
			if strings.EqualFold(name, "auto") {
				next.Theme.Mode = "auto"
			}
		} else {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("unknown theme %q", name))
		}
	}
	if req.ThemeMode != nil {
		mode := strings.ToLower(strings.TrimSpace(*req.ThemeMode))
		switch mode {
		case "", "auto", "dark", "light":
			next.Theme.Mode = mode
		default:
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "themeMode must be auto, dark, or light")
		}
	}
	if req.MouseCapture != nil {
		next.MouseCapture = *req.MouseCapture
	}
	if req.SidebarShowPanes != nil {
		next.SidebarShowPanes = *req.SidebarShowPanes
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
	if req.TerminalScrollback != nil {
		lines := *req.TerminalScrollback
		if lines < 500 || lines > 100000 {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "terminalScrollback must be between 500 and 100000")
		}
		next.TerminalScrollback = lines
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
			filtered := make([]string, 0, len(folders))
			for _, f := range folders {
				if filepath.Clean(f) != cleanRoot {
					filtered = append(filtered, f)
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
	s.k.PublishEvent(events.Event{Type: "config.updated", Detail: "updated"})
	return s.WorkbenchGetConfig(ctx)
}

func persistWorkbenchConfigUpdate(cfgPath string, req appport.ConfigUpdateRequest, next config.Config) error {
	if req.UserName != nil {
		if err := config.SaveUserName(cfgPath, next.UserName); err != nil {
			return err
		}
	}
	if req.ThemeName != nil {
		if err := config.SaveTheme(cfgPath, next.Theme.Name); err != nil {
			return err
		}
	}
	if req.ThemeMode != nil {
		op := config.JSONCPatch{Path: []string{"theme", "mode"}, Value: next.Theme.Mode}
		if next.Theme.Mode == "" {
			op = config.JSONCPatch{Path: []string{"theme", "mode"}, Delete: true}
		}
		if err := config.PatchSettings(cfgPath, []config.JSONCPatch{op}); err != nil {
			return err
		}
	}
	if req.MouseCapture != nil {
		if err := config.SaveMouseCapture(cfgPath, next.MouseCapture); err != nil {
			return err
		}
	}
	if req.SidebarShowPanes != nil {
		if err := config.SaveSidebarShowPanes(cfgPath, next.SidebarShowPanes); err != nil {
			return err
		}
	}
	if req.ActivityIcons != nil {
		if err := config.SaveActivityIcons(cfgPath, next.ActivityIcons); err != nil {
			return err
		}
	}
	if req.DesktopNotifications != nil {
		if err := config.SaveDesktopNotifications(cfgPath, next.DesktopNotifications); err != nil {
			return err
		}
	}
	if req.TerminalScrollback != nil {
		if err := config.SaveTerminalScrollback(cfgPath, next.TerminalScrollback); err != nil {
			return err
		}
	}
	if req.TrustWorkspace != nil {
		if err := config.SaveTrustedFolders(cfgPath, next.TrustedFolders); err != nil {
			return err
		}
	}
	if req.DefaultProvider != nil || req.DefaultModel != nil || req.DefaultMode != nil || req.ReasoningEffort != nil {
		if err := config.UpdateNativeAgentConfig(cfgPath, func(na *config.NativeAgentConfig) error {
			if req.DefaultProvider != nil {
				na.DefaultProvider = next.NativeAgent.DefaultProvider
			}
			if req.DefaultModel != nil {
				na.DefaultModel = next.NativeAgent.DefaultModel
			}
			if req.DefaultMode != nil {
				na.DefaultMode = next.NativeAgent.DefaultMode
			}
			if req.ReasoningEffort != nil {
				na.ReasoningEffort = next.NativeAgent.ReasoningEffort
			}
			return nil
		}); err != nil {
			return err
		}
	}
	return nil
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
	s.k.PublishEvent(events.Event{Type: "config.updated", Detail: "reloaded"})
	return s.WorkbenchGetConfig(ctx)
}
