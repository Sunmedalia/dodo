package server

import (
	"context"
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/textutil"
)

func mergeRedactedMapUpdate(prev, next map[string]string) map[string]string {
	if len(next) == 0 {
		return nil
	}
	out := make(map[string]string, len(next))
	for k, v := range next {
		key := strings.TrimSpace(k)
		if key == "" {
			continue
		}
		val := strings.TrimSpace(v)
		if val == redactedHeaderValue {
			if orig, ok := prev[key]; ok {
				val = orig
			} else {
				for pk, pv := range prev {
					if strings.EqualFold(pk, key) {
						val = pv
						break
					}
				}
			}
		}
		out[key] = val
	}
	return out
}

func uniqueHookCommandsSummary(entries []config.RemovedHookEntry) string {
	var cmds []string
	seen := map[string]bool{}
	for _, e := range entries {
		c := strings.TrimSpace(e.Command)
		if c == "" || seen[c] {
			continue
		}
		seen[c] = true
		cmds = append(cmds, c)
	}
	if len(cmds) == 0 {
		return ""
	}
	if len(cmds) == 1 {
		return cmds[0]
	}
	return fmt.Sprintf("%s (+%d more)", cmds[0], len(cmds)-1)
}

func collectExternalHarnessInfos(root string, extraPaths []string) []appport.EcosystemExternalHarnessInfo {
	var out []appport.EcosystemExternalHarnessInfo
	scopes := []struct {
		name    string
		project bool
	}{
		{"user", false},
	}
	if strings.TrimSpace(root) != "" {
		scopes = append(scopes, struct {
			name    string
			project bool
		}{"project", true})
	}
	for _, sc := range scopes {
		statuses := config.DetectExternalHarnesses(config.HarnessDetectOptions{
			ProjectDir: root,
			Project:    sc.project,
			ExtraPaths: extraPaths,
		})
		for _, st := range statuses {
			info := appport.EcosystemExternalHarnessInfo{
				ID:           st.ID,
				Name:         st.Name,
				Scope:        sc.name,
				Detected:     st.Detected,
				BinaryPath:   st.BinaryPath,
				SupportsHook: st.SupportsHook,
				Hooked:       st.Hooked,
				NeedsRepair:  st.NeedsRepair,
				HookEvents:   append([]string(nil), st.HookEvents...),
				HookIssues:   append([]string(nil), st.HookIssues...),
				SettingsPath: st.SettingsPath,
				Note:         st.Note,
			}
			if st.SupportsHook && st.Hooked && st.SettingsPath != "" {
				if plan, err := config.PlanUninstallExternalHook(st.ID, st.SettingsPath); err == nil {
					info.UninstallRemoved = plan.Removed
					info.UninstallEvents = append([]string(nil), plan.RemovedEvents...)
					info.UninstallCommand = uniqueHookCommandsSummary(plan.RemovedEntries)
					info.UninstallPreservedUser = plan.PreservedUser
					info.UninstallSkippedCombined = plan.SkippedCombined
				}
			}
			out = append(out, info)
		}
	}
	return out
}

func (s *WorkbenchDomainService) mutateEcosystemExtended(_ context.Context, op string, req appport.EcosystemMutationRequest, cfg config.Config, next *config.Config) (bool, error) {
	root := s.k.Root()
	switch op {
	case "install_ext_hook", "uninstall_ext_hook":
		agentID := strings.TrimSpace(req.Key)
		scope := strings.ToLower(strings.TrimSpace(req.Secondary))
		if scope == "" {
			scope = "user"
		}
		statuses := config.DetectExternalHarnesses(config.HarnessDetectOptions{
			ProjectDir: root,
			Project:    scope == "project",
			ExtraPaths: cfg.ExtraPaths,
		})
		var target *config.ExternalHarnessStatus
		for i := range statuses {
			if strings.EqualFold(statuses[i].ID, agentID) {
				target = &statuses[i]
				break
			}
		}
		if target == nil {
			return true, appport.NewError(appport.CodeNotFound, "external harness not found: "+agentID)
		}
		if !target.SupportsHook || target.SettingsPath == "" {
			return true, appport.NewError(appport.CodeInvalidArgument, target.Name+" does not support automatic hooks")
		}
		if op == "install_ext_hook" {
			bin, _ := config.ResolveHookBinary(target.ID, "")
			_, err := config.InstallExternalHook(target.ID, target.SettingsPath, bin, false)
			return true, err
		}
		_, err := config.UninstallExternalHook(target.ID, target.SettingsPath)
		return true, err

	case "install_all_ext_hooks", "repair_all_ext_hooks", "uninstall_all_ext_hooks":
		scope := strings.ToLower(strings.TrimSpace(req.Secondary))
		if scope == "" {
			scope = "user"
		}
		statuses := config.DetectExternalHarnesses(config.HarnessDetectOptions{
			ProjectDir: root,
			Project:    scope == "project",
			ExtraPaths: cfg.ExtraPaths,
		})
		for _, st := range statuses {
			if !st.SupportsHook || st.SettingsPath == "" {
				continue
			}
			switch op {
			case "install_all_ext_hooks":
				if st.Detected && !st.Hooked {
					bin, _ := config.ResolveHookBinary(st.ID, "")
					if _, err := config.InstallExternalHook(st.ID, st.SettingsPath, bin, false); err != nil {
						return true, err
					}
				}
			case "repair_all_ext_hooks":
				if st.Hooked && st.NeedsRepair {
					bin, _ := config.ResolveHookBinary(st.ID, "")
					if _, err := config.InstallExternalHook(st.ID, st.SettingsPath, bin, false); err != nil {
						return true, err
					}
				}
			case "uninstall_all_ext_hooks":
				if st.Hooked {
					if _, err := config.UninstallExternalHook(st.ID, st.SettingsPath); err != nil {
						return true, err
					}
				}
			}
		}
		return true, nil

	case "update_hook":
		if req.Index < 0 || req.Index >= len(next.Hooks) {
			return true, appport.NewError(appport.CodeInvalidArgument, "hook index out of range")
		}
		ev := strings.TrimSpace(req.Key)
		cmdStr := strings.TrimSpace(req.Value)
		args := append([]string(nil), req.Args...)
		if len(args) == 0 && cmdStr != "" {
			if bin, splitArgs := textutil.SplitShellCommand(cmdStr); bin != "" {
				cmdStr = bin
				args = splitArgs
			}
		}
		if !isValidHookEvent(ev) || cmdStr == "" {
			return true, appport.NewError(appport.CodeInvalidArgument, "valid hook event and command are required")
		}
		target := next.Hooks[req.Index]
		updated := target
		updated.Event = ev
		matchTool := strings.TrimSpace(req.Secondary)
		if matchTool == "*" {
			matchTool = ""
		}
		updated.MatchTool = matchTool
		updated.Command = cmdStr
		updated.Args = args
		if rawTO := strings.TrimSpace(req.Tertiary); rawTO != "" {
			sec, err := strconv.Atoi(rawTO)
			if err != nil || sec < 0 || sec > 120 {
				return true, appport.NewError(appport.CodeInvalidArgument, "hook timeout must be an integer between 0 and 120 seconds")
			}
			updated.TimeoutSec = sec
		}
		if cfg.FilePath != "" {
			if err := config.UpdateHooksConfig(cfg.FilePath, func(hooks *[]config.AgentHookConfig) error {
				idx := findMatchingHook(*hooks, req.Index, target)
				if idx < 0 {
					return appport.NewError(appport.CodeNotFound, "hook is defined in project config")
				}
				cp := append([]config.AgentHookConfig(nil), (*hooks)...)
				cp[idx] = updated
				*hooks = cp
				return nil
			}); err != nil {
				return true, err
			}
		}
		hooks := append([]config.AgentHookConfig(nil), next.Hooks...)
		hooks[req.Index] = updated
		next.Hooks = hooks
		return true, nil

	case "set_tool", "delete_tool":
		toolName := strings.TrimSpace(req.Key)
		if toolName == "" {
			return true, appport.NewError(appport.CodeInvalidArgument, "tool name is required")
		}
		val := strings.TrimSpace(req.Value)
		deleting := op == "delete_tool" || val == ""
		if !deleting {
			if err := config.ValidateTools(map[string]string{toolName: val}); err != nil {
				return true, appport.NewError(appport.CodeInvalidArgument, err.Error())
			}
		}
		tools := make(map[string]string, len(next.Tools)+1)
		maps.Copy(tools, next.Tools)
		if deleting {
			delete(tools, toolName)
		} else {
			tools[toolName] = val
		}
		if cfg.FilePath != "" {
			if err := config.UpdateToolsConfig(cfg.FilePath, func(m map[string]string) error {
				if deleting {
					delete(m, toolName)
				} else {
					m[toolName] = val
				}
				return nil
			}); err != nil {
				return true, appport.NewError(appport.CodeInvalidArgument, err.Error())
			}
		}
		next.Tools = tools
		return true, nil

	case "add_trusted_folder", "remove_trusted_folder":
		dir := strings.TrimSpace(req.Value)
		if dir == "" {
			return true, appport.NewError(appport.CodeInvalidArgument, "folder path is required")
		}
		if dir == "~" || strings.HasPrefix(dir, "~/") || strings.HasPrefix(dir, `~\`) {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				if dir == "~" {
					dir = home
				} else {
					dir = filepath.Join(home, dir[2:])
				}
			}
		}
		clean := filepath.Clean(dir)
		if !filepath.IsAbs(clean) {
			return true, appport.NewError(appport.CodeInvalidArgument, "trusted folder must be an absolute path")
		}
		resolvedClean := clean
		if eval, err := filepath.EvalSymlinks(clean); err == nil {
			resolvedClean = filepath.Clean(eval)
		}
		folders := append([]string(nil), next.TrustedFolders...)
		if op == "add_trusted_folder" {
			if !config.IsLocalFolderTrusted(folders, clean) {
				folders = append(folders, clean)
			}
		} else {
			filtered := make([]string, 0, len(folders))
			for _, f := range folders {
				cf := filepath.Clean(f)
				if cf == "~" || strings.HasPrefix(cf, "~/") || strings.HasPrefix(cf, `~\`) {
					if home, err := os.UserHomeDir(); err == nil && home != "" {
						if cf == "~" {
							cf = home
						} else {
							cf = filepath.Join(home, cf[2:])
						}
					}
				}
				rf := cf
				if eval, err := filepath.EvalSymlinks(cf); err == nil {
					rf = filepath.Clean(eval)
				}
				if cf != clean && rf != resolvedClean {
					filtered = append(filtered, f)
				}
			}
			folders = filtered
		}
		if cfg.FilePath != "" {
			if err := config.SaveTrustedFolders(cfg.FilePath, folders); err != nil {
				return true, err
			}
		}
		next.TrustedFolders = folders
		return true, nil

	case "set_theme_bg":
		bg := strings.ToLower(strings.TrimSpace(req.Value))
		if bg != "" && bg != "transparent" && bg != "opaque" {
			norm, ok := config.NormalizeHexColor(bg)
			if !ok {
				return true, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("invalid theme background %q", req.Value))
			}
			bg = norm
		}
		if cfg.FilePath != "" {
			if err := config.SaveThemeBackground(cfg.FilePath, bg); err != nil {
				return true, err
			}
		}
		next.Theme.Background = bg
		if len(next.Theme.Overrides) > 0 {
			for k := range next.Theme.Overrides {
				if canon, ok := config.CanonicalThemeOverrideKey(k); ok && canon == "background" {
					delete(next.Theme.Overrides, k)
				}
			}
		}
		return true, nil

	case "set_theme_override":
		field := strings.ToLower(strings.TrimSpace(req.Key))
		val := strings.TrimSpace(req.Value)
		if val != "" && field != "syntax" {
			if field == "background" && (strings.EqualFold(val, "transparent") || strings.EqualFold(val, "opaque")) {
				val = strings.ToLower(val)
			} else {
				norm, ok := config.NormalizeHexColor(val)
				if !ok {
					return true, appport.NewError(appport.CodeInvalidArgument, "color must be #rrggbb hex or blank")
				}
				val = norm
			}
		}
		switch field {
		case "background":
			if cfg.FilePath != "" {
				if err := config.SaveThemeBackground(cfg.FilePath, val); err != nil {
					return true, err
				}
			}
			next.Theme.Background = val
			if len(next.Theme.Overrides) > 0 {
				for k := range next.Theme.Overrides {
					if canon, ok := config.CanonicalThemeOverrideKey(k); ok && canon == "background" {
						delete(next.Theme.Overrides, k)
					}
				}
			}
		case "foreground":
			if cfg.FilePath != "" {
				if err := config.SaveThemeColorOverride(cfg.FilePath, field, val); err != nil {
					return true, err
				}
			}
			next.Theme.Foreground = val
		case "accent":
			if cfg.FilePath != "" {
				if err := config.SaveThemeColorOverride(cfg.FilePath, field, val); err != nil {
					return true, err
				}
			}
			next.Theme.Accent = val
		case "syntax":
			if cfg.FilePath != "" {
				if err := config.SaveThemeColorOverride(cfg.FilePath, field, val); err != nil {
					return true, err
				}
			}
			next.Theme.Syntax = val
		default:
			canon, ok := config.CanonicalThemeOverrideKey(field)
			if !ok {
				return true, appport.NewError(appport.CodeInvalidArgument, "unknown theme override field "+req.Key)
			}
			if cfg.FilePath != "" {
				patch := config.JSONCPatch{Path: []string{"theme", "overrides", canon}, Value: val}
				if val == "" {
					patch = config.JSONCPatch{Path: []string{"theme", "overrides", canon}, Delete: true}
				}
				if err := config.PatchSettings(cfg.FilePath, []config.JSONCPatch{patch}); err != nil {
					return true, err
				}
			}
			ov := maps.Clone(next.Theme.Overrides)
			if ov == nil {
				ov = map[string]string{}
			}
			if val == "" {
				delete(ov, canon)
			} else {
				ov[canon] = val
			}
			next.Theme.Overrides = ov
		}
		return true, nil

	case "reset_theme_overrides":
		if cfg.FilePath != "" {
			if err := config.PatchSettings(cfg.FilePath, []config.JSONCPatch{
				{Path: []string{"theme", "background"}, Delete: true},
				{Path: []string{"theme", "foreground"}, Delete: true},
				{Path: []string{"theme", "accent"}, Delete: true},
				{Path: []string{"theme", "syntax"}, Delete: true},
				{Path: []string{"theme", "overrides"}, Delete: true},
			}); err != nil {
				return true, err
			}
		}
		next.Theme.Background = ""
		next.Theme.Foreground = ""
		next.Theme.Accent = ""
		next.Theme.Syntax = ""
		next.Theme.Overrides = nil
		return true, nil

	case "set_theme_auto_pair":
		d := strings.TrimSpace(req.Key)
		l := strings.TrimSpace(req.Value)
		if d != "" {
			if _, ok := config.FindThemeInConfig(cfg.FilePath, d); !ok || strings.EqualFold(d, "auto") {
				return true, appport.NewError(appport.CodeInvalidArgument, "unknown dark theme "+d)
			}
		}
		if l != "" {
			if _, ok := config.FindThemeInConfig(cfg.FilePath, l); !ok || strings.EqualFold(l, "auto") {
				return true, appport.NewError(appport.CodeInvalidArgument, "unknown light theme "+l)
			}
		}
		if cfg.FilePath != "" {
			if err := config.SaveThemeAutoPair(cfg.FilePath, d, l); err != nil {
				return true, err
			}
		}
		if d != "" {
			next.Theme.Dark = d
		}
		if l != "" {
			next.Theme.Light = l
		}
		return true, nil
	}
	return false, nil
}
