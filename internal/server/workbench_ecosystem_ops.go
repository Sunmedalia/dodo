package server

import (
	"fmt"
	"maps"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/config"
)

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
			out = append(out, appport.EcosystemExternalHarnessInfo{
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
			})
		}
	}
	return out
}

func reconcileDefaultAfterProviderChange(na *config.NativeAgentConfig, deletedProvider string) {
	if na == nil {
		return
	}
	if strings.EqualFold(strings.TrimSpace(na.DefaultProvider), strings.TrimSpace(deletedProvider)) {
		na.DefaultProvider = ""
		na.DefaultModel = ""
		for _, pid := range config.SortedProviderIDs(na.Providers) {
			p := na.Providers[pid]
			if p.Disabled {
				continue
			}
			for _, m := range p.Models {
				if !m.Disabled && strings.TrimSpace(m.ID) != "" {
					na.DefaultProvider = pid
					na.DefaultModel = m.ID
					return
				}
			}
		}
	}
}

func (s *WorkbenchDomainService) mutateEcosystemExtended(op string, req appport.EcosystemMutationRequest, cfg config.Config, next *config.Config) (bool, error) {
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

	case "update_hook":
		if req.Index < 0 || req.Index >= len(next.NativeAgent.Hooks) {
			return true, appport.NewError(appport.CodeInvalidArgument, "hook index out of range")
		}
		ev := strings.TrimSpace(req.Key)
		cmdStr := strings.TrimSpace(req.Value)
		if !isValidHookEvent(ev) || cmdStr == "" {
			return true, appport.NewError(appport.CodeInvalidArgument, "valid hook event and command are required")
		}
		target := next.NativeAgent.Hooks[req.Index]
		updated := target
		updated.Event = ev
		updated.MatchTool = strings.TrimSpace(req.Secondary)
		updated.Command = cmdStr
		if req.Tertiary != "" {
			if sec, err := strconv.Atoi(strings.TrimSpace(req.Tertiary)); err == nil && sec >= 0 && sec <= 120 {
				updated.TimeoutSec = sec
			}
		}
		if cfg.FilePath != "" {
			if err := config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
				idx := findMatchingHook(na.Hooks, req.Index, target)
				if idx < 0 {
					return appport.NewError(appport.CodeNotFound, "hook is defined in project config")
				}
				hooks := append([]config.AgentHookConfig(nil), na.Hooks...)
				hooks[idx] = updated
				na.Hooks = hooks
				return nil
			}); err != nil {
				return true, err
			}
		}
		hooks := append([]config.AgentHookConfig(nil), next.NativeAgent.Hooks...)
		hooks[req.Index] = updated
		next.NativeAgent.Hooks = hooks
		return true, nil

	case "upsert_mcp":
		id := strings.TrimSpace(req.Key)
		if id == "" {
			return true, appport.NewError(appport.CodeInvalidArgument, "MCP server id is required")
		}
		transport := strings.ToLower(strings.TrimSpace(req.Secondary))
		if transport != "http" {
			transport = "stdio"
		}
		srv := next.NativeAgent.MCPServers[id]
		srv.Transport = transport
		if transport == "http" {
			srv.URL = strings.TrimSpace(req.Value)
			srv.Command = ""
			srv.Args = nil
		} else {
			srv.Command = strings.TrimSpace(req.Value)
			srv.Args = append([]string(nil), req.Args...)
			srv.URL = ""
		}
		if strings.TrimSpace(req.Value) == "" {
			return true, appport.NewError(appport.CodeInvalidArgument, "command or URL is required")
		}
		if cfg.FilePath != "" {
			if err := config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
				cp := make(map[string]config.MCPServerConfig, len(na.MCPServers)+1)
				maps.Copy(cp, na.MCPServers)
				cp[id] = srv
				na.MCPServers = cp
				return nil
			}); err != nil {
				return true, err
			}
		}
		cp := make(map[string]config.MCPServerConfig, len(next.NativeAgent.MCPServers)+1)
		maps.Copy(cp, next.NativeAgent.MCPServers)
		cp[id] = srv
		next.NativeAgent.MCPServers = cp
		return true, nil

	case "delete_mcp":
		id := strings.TrimSpace(req.Key)
		if id == "" {
			return true, appport.NewError(appport.CodeInvalidArgument, "MCP server id is required")
		}
		if cfg.FilePath != "" {
			if err := config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
				if _, ok := na.MCPServers[id]; !ok {
					return appport.NewError(appport.CodeNotFound, "global MCP server not found: "+id)
				}
				cp := make(map[string]config.MCPServerConfig, len(na.MCPServers))
				maps.Copy(cp, na.MCPServers)
				delete(cp, id)
				na.MCPServers = cp
				return nil
			}); err != nil {
				return true, err
			}
		}
		cp := make(map[string]config.MCPServerConfig, len(next.NativeAgent.MCPServers))
		maps.Copy(cp, next.NativeAgent.MCPServers)
		delete(cp, id)
		next.NativeAgent.MCPServers = cp
		return true, nil

	case "set_skills_compat":
		v := req.BoolVal
		if cfg.FilePath != "" {
			if err := config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
				na.Skills.DisableCompatDirs = v
				return nil
			}); err != nil {
				return true, err
			}
		}
		next.NativeAgent.Skills.DisableCompatDirs = v
		return true, nil

	case "add_skills_dir":
		dir := strings.TrimSpace(req.Value)
		if dir == "" {
			return true, appport.NewError(appport.CodeInvalidArgument, "skills directory is required")
		}
		if cfg.FilePath != "" {
			if err := config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
				if !slices.Contains(na.Skills.ExtraDirs, dir) {
					na.Skills.ExtraDirs = append(append([]string(nil), na.Skills.ExtraDirs...), dir)
				}
				return nil
			}); err != nil {
				return true, err
			}
		}
		if !slices.Contains(next.NativeAgent.Skills.ExtraDirs, dir) {
			next.NativeAgent.Skills.ExtraDirs = append(append([]string(nil), next.NativeAgent.Skills.ExtraDirs...), dir)
		}
		return true, nil

	case "remove_skills_dir":
		dir := strings.TrimSpace(req.Value)
		filter := func(in []string) []string {
			out := make([]string, 0, len(in))
			for _, d := range in {
				if d != dir {
					out = append(out, d)
				}
			}
			return out
		}
		if cfg.FilePath != "" {
			if err := config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
				na.Skills.ExtraDirs = filter(na.Skills.ExtraDirs)
				return nil
			}); err != nil {
				return true, err
			}
		}
		next.NativeAgent.Skills.ExtraDirs = filter(next.NativeAgent.Skills.ExtraDirs)
		return true, nil

	case "set_web":
		key := strings.ToLower(strings.TrimSpace(req.Key))
		applyWeb := func(w *config.NativeWebConfig) error {
			switch key {
			case "enabled":
				v := req.BoolVal
				w.Enabled = &v
			case "require_permission":
				w.RequirePermission = req.BoolVal
			case "search_provider":
				sp := strings.ToLower(strings.TrimSpace(req.Value))
				if sp != "" && sp != "auto" && sp != "bing" && sp != "duckduckgo" {
					return appport.NewError(appport.CodeInvalidArgument, "searchProvider must be auto, bing, or duckduckgo")
				}
				w.SearchProvider = sp
			case "timeout_seconds":
				sec, err := strconv.Atoi(strings.TrimSpace(req.Value))
				if err != nil || sec < 0 || sec > 60 {
					return appport.NewError(appport.CodeInvalidArgument, "timeoutSeconds must be 0..60")
				}
				w.TimeoutSeconds = sec
			case "max_results":
				n, err := strconv.Atoi(strings.TrimSpace(req.Value))
				if err != nil || n < 0 || n > 10 {
					return appport.NewError(appport.CodeInvalidArgument, "maxResults must be 0..10")
				}
				w.MaxResults = n
			default:
				return appport.NewError(appport.CodeInvalidArgument, "unknown web key "+req.Key)
			}
			return nil
		}
		if cfg.FilePath != "" {
			if err := config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
				return applyWeb(&na.Web)
			}); err != nil {
				return true, err
			}
		}
		return true, applyWeb(&next.NativeAgent.Web)

	case "set_agent_pref":
		key := strings.ToLower(strings.TrimSpace(req.Key))
		applyPref := func(na *config.NativeAgentConfig) error {
			switch key {
			case "auto_compact":
				v := req.BoolVal
				na.AutoCompact = &v
			case "background_compaction":
				na.BackgroundCompaction = req.BoolVal
			case "enable_repo_map":
				v := req.BoolVal
				na.EnableRepoMap = &v
			case "auto_verify":
				v := strings.ToLower(strings.TrimSpace(req.Value))
				if v != "" && v != "off" && v != "on_failure" && v != "always" {
					return appport.NewError(appport.CodeInvalidArgument, "autoVerify must be off, on_failure, or always")
				}
				na.AutoVerify = v
			case "thinking_display":
				v := strings.ToLower(strings.TrimSpace(req.Value))
				if !config.ValidThinkingDisplay(v) {
					return appport.NewError(appport.CodeInvalidArgument, "invalid thinkingDisplay: "+v)
				}
				na.UI.ThinkingDisplay = v
			case "show_tool_args":
				v := req.BoolVal
				na.UI.ShowToolArgs = &v
			case "show_token_speed":
				v := req.BoolVal
				na.UI.ShowTokenSpeed = &v
			default:
				return appport.NewError(appport.CodeInvalidArgument, "unknown agent pref "+req.Key)
			}
			return nil
		}
		if cfg.FilePath != "" {
			if err := config.UpdateNativeAgentConfig(cfg.FilePath, applyPref); err != nil {
				return true, err
			}
		}
		return true, applyPref(&next.NativeAgent)

	case "set_secret_backend":
		sb := strings.ToLower(strings.TrimSpace(req.Value))
		if sb != "" && sb != "file" && sb != "keychain" {
			return true, appport.NewError(appport.CodeInvalidArgument, "secretBackend must be file or keychain")
		}
		if cfg.FilePath != "" {
			if err := config.SaveSecretBackend(cfg.FilePath, sb); err != nil {
				return true, err
			}
		}
		next.SecretBackend = sb
		next.AgentSecrets, next.AgentMCPSecrets = reloadSecretsFromStore(cfg.FilePath, sb, next.AgentSecrets, next.AgentMCPSecrets)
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

	case "upsert_model":
		// Key: providerID, Value: modelID, Secondary: displayName, Tertiary: "ctx,maxOut,thinkMode" (thinkMode=auto|on|off), BoolVal: disabled
		pid := strings.TrimSpace(req.Key)
		mid := strings.TrimSpace(req.Value)
		if pid == "" || mid == "" {
			return true, appport.NewError(appport.CodeInvalidArgument, "provider id and model id are required")
		}
		ctxW, maxOut := 0, 0
		thinkMode := "auto"
		if parts := strings.Split(req.Tertiary, ","); len(parts) > 0 {
			if n, err := strconv.Atoi(strings.TrimSpace(parts[0])); err == nil && n >= 0 {
				ctxW = n
			}
			if len(parts) > 1 {
				if n, err := strconv.Atoi(strings.TrimSpace(parts[1])); err == nil && n >= 0 {
					maxOut = n
				}
			}
			if len(parts) > 2 {
				thinkMode = strings.ToLower(strings.TrimSpace(parts[2]))
			}
		}
		applyModel := func(na *config.NativeAgentConfig) error {
			prov, ok := na.Providers[pid]
			if !ok {
				return appport.NewError(appport.CodeNotFound, "provider not found: "+pid)
			}
			models := slices.Clone(prov.Models)
			idx := -1
			for i, m := range models {
				if strings.EqualFold(m.ID, mid) {
					idx = i
					break
				}
			}
			mc := config.ModelConfig{ID: mid}
			if idx >= 0 {
				mc = models[idx]
			}
			mc.Name = strings.TrimSpace(req.Secondary)
			if mc.Name == "" {
				mc.Name = mid
			}
			mc.ContextWindow = ctxW
			mc.MaxOutputTokens = maxOut
			mc.Disabled = req.BoolVal
			switch thinkMode {
			case "on", "true":
				v := true
				mc.SupportsThinking = &v
			case "off", "false":
				v := false
				mc.SupportsThinking = &v
			default:
				mc.SupportsThinking = nil
			}
			if idx >= 0 {
				models[idx] = mc
			} else {
				models = append(models, mc)
			}
			prov.Models = models
			cp := make(map[string]config.LLMProviderConfig, len(na.Providers))
			maps.Copy(cp, na.Providers)
			cp[pid] = prov
			na.Providers = cp
			return nil
		}
		if cfg.FilePath != "" {
			if err := config.UpdateNativeAgentConfig(cfg.FilePath, applyModel); err != nil {
				return true, err
			}
		}
		return true, applyModel(&next.NativeAgent)

	case "delete_model":
		pid := strings.TrimSpace(req.Key)
		mid := strings.TrimSpace(req.Value)
		if pid == "" || mid == "" {
			return true, appport.NewError(appport.CodeInvalidArgument, "provider id and model id are required")
		}
		removeModel := func(na *config.NativeAgentConfig) error {
			prov, ok := na.Providers[pid]
			if !ok {
				return appport.NewError(appport.CodeNotFound, "provider not found: "+pid)
			}
			models := make([]config.ModelConfig, 0, len(prov.Models))
			for _, m := range prov.Models {
				if !strings.EqualFold(m.ID, mid) {
					models = append(models, m)
				}
			}
			prov.Models = models
			cp := make(map[string]config.LLMProviderConfig, len(na.Providers))
			maps.Copy(cp, na.Providers)
			cp[pid] = prov
			na.Providers = cp
			if strings.EqualFold(na.DefaultProvider, pid) && strings.EqualFold(na.DefaultModel, mid) {
				na.DefaultModel = ""
				for _, m := range models {
					if !m.Disabled {
						na.DefaultModel = m.ID
						break
					}
				}
				if na.DefaultModel == "" {
					reconcileDefaultAfterProviderChange(na, pid)
				}
			}
			return nil
		}
		if cfg.FilePath != "" {
			if err := config.UpdateNativeAgentConfig(cfg.FilePath, removeModel); err != nil {
				return true, err
			}
		}
		return true, removeModel(&next.NativeAgent)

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
