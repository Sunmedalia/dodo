package server

import (
	"strings"

	"dodo/internal/appport"
	"dodo/internal/config"
)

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
		if strings.EqualFold(next.Theme.Background, "opaque") {
			if err := config.SaveThemeBackground(cfgPath, "opaque"); err != nil {
				return err
			}
		}
	}
	if req.ThemeMode != nil {
		var patches []config.JSONCPatch
		if next.Theme.Mode == "" {
			patches = append(patches, config.JSONCPatch{Path: []string{"theme", "mode"}, Delete: true})
		} else {
			patches = append(patches, config.JSONCPatch{Path: []string{"theme", "mode"}, Value: next.Theme.Mode})
		}
		if (next.Theme.Mode == "dark" || next.Theme.Mode == "light") && req.ThemeName == nil {
			patches = append(patches, config.JSONCPatch{Path: []string{"theme", "name"}, Delete: true})
		}
		if err := config.PatchSettings(cfgPath, patches); err != nil {
			return err
		}
	}
	if req.ThemeDark != nil || req.ThemeLight != nil {
		if next.Theme.Dark != "" || next.Theme.Light != "" {
			if err := config.SaveThemeAutoPair(cfgPath, next.Theme.Dark, next.Theme.Light); err != nil {
				return err
			}
		}
		var delPatches []config.JSONCPatch
		if req.ThemeDark != nil && next.Theme.Dark == "" {
			delPatches = append(delPatches, config.JSONCPatch{Path: []string{"theme", "dark"}, Delete: true})
		}
		if req.ThemeLight != nil && next.Theme.Light == "" {
			delPatches = append(delPatches, config.JSONCPatch{Path: []string{"theme", "light"}, Delete: true})
		}
		if len(delPatches) > 0 {
			if err := config.PatchSettings(cfgPath, delPatches); err != nil {
				return err
			}
		}
	}
	if req.ThemeBackground != nil {
		if err := config.SaveThemeBackground(cfgPath, next.Theme.Background); err != nil {
			return err
		}
	}
	if req.ThemeForeground != nil {
		if err := config.SaveThemeColorOverride(cfgPath, "foreground", next.Theme.Foreground); err != nil {
			return err
		}
	}
	if req.ThemeAccent != nil {
		if err := config.SaveThemeColorOverride(cfgPath, "accent", next.Theme.Accent); err != nil {
			return err
		}
	}
	if req.ThemeSyntax != nil {
		if err := config.SaveThemeColorOverride(cfgPath, "syntax", next.Theme.Syntax); err != nil {
			return err
		}
	}
	if req.ResetThemeOverrides {
		if err := config.PatchSettings(cfgPath, []config.JSONCPatch{
			{Path: []string{"theme", "background"}, Delete: true},
			{Path: []string{"theme", "foreground"}, Delete: true},
			{Path: []string{"theme", "accent"}, Delete: true},
			{Path: []string{"theme", "syntax"}, Delete: true},
			{Path: []string{"theme", "overrides"}, Delete: true},
		}); err != nil {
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
	if req.SidebarLayout != nil {
		if err := config.SaveSidebarLayout(cfgPath, next.SidebarLayout); err != nil {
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
	if req.TerminalNotificationsInbox != nil {
		if err := config.PatchSettings(cfgPath, []config.JSONCPatch{
			{Path: []string{"terminalNotificationsInbox"}, Value: *req.TerminalNotificationsInbox},
		}); err != nil {
			return err
		}
	}
	if req.TerminalScrollback != nil {
		if err := config.SaveTerminalScrollback(cfgPath, next.TerminalScrollback); err != nil {
			return err
		}
	}
	if req.SessionRestore != nil {
		if err := config.PatchSettings(cfgPath, []config.JSONCPatch{
			{Path: []string{"sessionRestore"}, Value: next.SessionRestore},
		}); err != nil {
			return err
		}
	}
	if req.ReviewDefaultViewMode != nil {
		op := config.JSONCPatch{Path: []string{"agentReview", "defaultViewMode"}, Value: next.AgentReview.DefaultViewMode}
		if next.AgentReview.DefaultViewMode == "" {
			op = config.JSONCPatch{Path: []string{"agentReview", "defaultViewMode"}, Delete: true}
		}
		if err := config.PatchSettings(cfgPath, []config.JSONCPatch{op}); err != nil {
			return err
		}
	}
	if req.SecretBackend != nil {
		if err := config.SaveSecretBackend(cfgPath, next.SecretBackend); err != nil {
			return err
		}
	}
	if req.Shell != nil {
		if err := config.SaveShell(cfgPath, next.Shell); err != nil {
			return err
		}
	}
	if req.ShellArgs != nil {
		if err := config.SaveShellArgs(cfgPath, next.ShellArgs); err != nil {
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
