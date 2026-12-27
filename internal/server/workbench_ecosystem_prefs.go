package server

import (
	"strconv"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/config"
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

func cloneBoolPtr(p *bool) *bool {
	if p == nil {
		return nil
	}
	v := *p
	return &v
}

func mergeProviderRemoteModels(existing []config.ModelConfig, remote []appport.RemoteModelInfo, refreshExisting bool) []config.ModelConfig {
	byID := make(map[string]int, len(existing))
	for i, m := range existing {
		byID[strings.ToLower(strings.TrimSpace(m.ID))] = i
	}
	for _, rm := range remote {
		mid := strings.TrimSpace(rm.ID)
		if mid == "" {
			continue
		}
		key := strings.ToLower(mid)
		name := strings.TrimSpace(rm.Name)
		if name == "" {
			name = mid
		}
		if idx, ok := byID[key]; ok {
			// Add fills gaps without invalidating a manual input limit. Explicit
			// sync may shrink the window and must also cap the resulting input.
			if rm.ContextWindow > 0 && (refreshExisting || (existing[idx].ContextWindow <= 0 && existing[idx].MaxInputTokens <= rm.ContextWindow)) {
				existing[idx].ContextWindow = rm.ContextWindow
			}
			if rm.MaxInputTokens > 0 && (refreshExisting || existing[idx].MaxInputTokens <= 0) {
				existing[idx].MaxInputTokens = rm.MaxInputTokens
			}
			if limit := existing[idx].ContextWindow; limit > 0 && existing[idx].MaxInputTokens > limit {
				existing[idx].MaxInputTokens = limit
			}
			if rm.MaxOutputTokens > 0 && (refreshExisting || existing[idx].MaxOutputTokens <= 0) {
				existing[idx].MaxOutputTokens = rm.MaxOutputTokens
			}
			if rm.InputPricePerMTok > 0 && (refreshExisting || existing[idx].InputPricePerMTok <= 0) {
				existing[idx].InputPricePerMTok = rm.InputPricePerMTok
			}
			if rm.OutputPricePerMTok > 0 && (refreshExisting || existing[idx].OutputPricePerMTok <= 0) {
				existing[idx].OutputPricePerMTok = rm.OutputPricePerMTok
			}
			if rm.CacheReadPricePerMTok > 0 && (refreshExisting || existing[idx].CacheReadPricePerMTok <= 0) {
				existing[idx].CacheReadPricePerMTok = rm.CacheReadPricePerMTok
			}
			if rm.CacheWritePricePerMTok > 0 && (refreshExisting || existing[idx].CacheWritePricePerMTok <= 0) {
				existing[idx].CacheWritePricePerMTok = rm.CacheWritePricePerMTok
			}
			if rm.SupportsThinking != nil && (refreshExisting || existing[idx].SupportsThinking == nil) {
				existing[idx].SupportsThinking = cloneBoolPtr(rm.SupportsThinking)
			}
			if rm.SupportsTools != nil && (refreshExisting || existing[idx].SupportsTools == nil) {
				existing[idx].SupportsTools = cloneBoolPtr(rm.SupportsTools)
			}
			if existing[idx].Name == "" {
				existing[idx].Name = name
			}
			continue
		}
		existing = append(existing, config.ModelConfig{
			ID:                     mid,
			Name:                   name,
			ContextWindow:          rm.ContextWindow,
			MaxInputTokens:         rm.MaxInputTokens,
			MaxOutputTokens:        rm.MaxOutputTokens,
			InputPricePerMTok:      rm.InputPricePerMTok,
			OutputPricePerMTok:     rm.OutputPricePerMTok,
			CacheReadPricePerMTok:  rm.CacheReadPricePerMTok,
			CacheWritePricePerMTok: rm.CacheWritePricePerMTok,
			SupportsThinking:       cloneBoolPtr(rm.SupportsThinking),
			SupportsTools:          cloneBoolPtr(rm.SupportsTools),
		})
		byID[key] = len(existing) - 1
	}
	return existing
}

func (s *WorkbenchDomainService) mutateEcosystemPrefsOrBulk(op string, req appport.EcosystemMutationRequest, cfg config.Config, next *config.Config) (bool, error) {
	root := s.k.Root()
	switch op {
	case "set_agent_pref":
		return true, applyAgentPrefMutation(req, cfg, next)

	case "reset_agent_pref":
		return true, resetAgentPrefMutation(req, cfg, next)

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
	}
	return false, nil
}

func applyAgentPrefMutation(req appport.EcosystemMutationRequest, cfg config.Config, next *config.Config) error {
	key := strings.ToLower(strings.TrimSpace(req.Key))
	applyPref := func(na *config.NativeAgentConfig) error {
		switch key {
		case "enabled":
			v := req.BoolVal
			na.Enabled = &v
		case "auto_compact":
			v := req.BoolVal
			na.AutoCompact = &v
		case "background_compaction":
			na.BackgroundCompaction = req.BoolVal
		case "compaction_threshold":
			raw := strings.TrimSpace(strings.TrimSuffix(strings.TrimSpace(req.Value), "%"))
			if raw == "" || raw == "0" {
				na.CompactionThreshold = 0
				return nil
			}
			f, err := strconv.ParseFloat(raw, 64)
			if err != nil {
				return appport.NewError(appport.CodeInvalidArgument, "compactionThreshold must be between 0.40 and 0.95")
			}
			if f > 1 {
				f = f / 100.0
			}
			if f < 0.40 || f > 0.95 {
				return appport.NewError(appport.CodeInvalidArgument, "compactionThreshold must be between 0.40 and 0.95")
			}
			na.CompactionThreshold = f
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
		case "show_timestamps":
			v := req.BoolVal
			na.UI.ShowTimestamps = &v
		case "show_token_speed":
			v := req.BoolVal
			na.UI.ShowTokenSpeed = &v
		case "context_window":
			n, err := strconv.Atoi(strings.TrimSpace(req.Value))
			if err != nil || (n != 0 && (n < config.MinContextWindowTokens || n > config.MaxContextWindowTokens)) {
				return appport.NewError(appport.CodeInvalidArgument, "contextWindow must be 0 or 8192..10000000")
			}
			na.ContextWindow = n
		case "max_input_tokens":
			n, err := strconv.Atoi(strings.TrimSpace(req.Value))
			if err != nil || (n != 0 && (n < config.MinMaxInputTokens || n > config.MaxMaxInputTokens)) {
				return appport.NewError(appport.CodeInvalidArgument, "maxInputTokens must be 0 or 8192..10000000")
			}
			if na.ContextWindow > 0 && n > na.ContextWindow {
				return appport.NewError(appport.CodeInvalidArgument, "maxInputTokens cannot exceed contextWindow")
			}
			na.MaxInputTokens = n
		case "max_output_tokens":
			n, err := strconv.Atoi(strings.TrimSpace(req.Value))
			if err != nil || (n != 0 && (n < config.MinMaxOutputTokens || n > config.MaxMaxOutputTokens)) {
				return appport.NewError(appport.CodeInvalidArgument, "maxOutputTokens must be 0 or 256..1000000")
			}
			na.MaxOutputTokens = n
		case "max_steps":
			n, err := strconv.Atoi(strings.TrimSpace(req.Value))
			if err != nil || n < 0 || n > config.MaxStepsPerTurnLimit {
				return appport.NewError(appport.CodeInvalidArgument, "maxStepsPerTurn out of range")
			}
			na.MaxStepsPerTurn = n
		case "max_cost":
			f, err := strconv.ParseFloat(strings.TrimSpace(req.Value), 64)
			if err != nil || f < 0 || f > 1000 {
				return appport.NewError(appport.CodeInvalidArgument, "maxCostUSDPerTurn must be 0..1000")
			}
			na.MaxCostUSDPerTurn = f
		case "goal_max_iters":
			n, err := strconv.Atoi(strings.TrimSpace(req.Value))
			if err != nil || n < 0 || n > config.MaxGoalIterationsLimit {
				return appport.NewError(appport.CodeInvalidArgument, "goalMaxIterations out of range")
			}
			na.GoalMaxIterations = n
		case "loop_max_iters":
			n, err := strconv.Atoi(strings.TrimSpace(req.Value))
			if err != nil || n < 0 || n > config.MaxLoopContinuousIterationsLimit {
				return appport.NewError(appport.CodeInvalidArgument, "loopDefaultMaxIterations out of range")
			}
			na.LoopDefaultMaxIterations = n
		case "permission_timeout":
			n, err := strconv.Atoi(strings.TrimSpace(req.Value))
			if err != nil || (n != 0 && (n < 30 || n > 3600)) {
				return appport.NewError(appport.CodeInvalidArgument, "permissionTimeoutSec must be 0 or 30..3600")
			}
			na.PermissionTimeoutSec = n
		case "subagent_model":
			raw := strings.TrimSpace(req.Value)
			var sp, sm string
			if raw != "" {
				if left, right, ok := strings.Cut(raw, "/"); ok {
					sp, sm = strings.TrimSpace(left), strings.TrimSpace(right)
				} else {
					sm = raw
				}
			}
			na.SubagentProvider = sp
			na.SubagentModel = sm
		default:
			return appport.NewError(appport.CodeInvalidArgument, "unknown agent pref "+req.Key)
		}
		return nil
	}
	if cfg.FilePath != "" {
		if err := config.UpdateNativeAgentConfig(cfg.FilePath, applyPref); err != nil {
			return err
		}
	}
	return applyPref(&next.NativeAgent)
}

func resetAgentPrefMutation(req appport.EcosystemMutationRequest, cfg config.Config, next *config.Config) error {
	key := strings.ToLower(strings.TrimSpace(req.Key))
	var deletePaths [][]string
	applyReset := func(na *config.NativeAgentConfig) error {
		switch key {
		case "default_mode":
			na.DefaultMode = ""
			deletePaths = [][]string{{"nativeAgent", "defaultMode"}}
		case "reasoning_effort":
			na.ReasoningEffort = ""
			deletePaths = [][]string{{"nativeAgent", "reasoningEffort"}}
		case "enabled":
			na.Enabled = nil
			deletePaths = [][]string{{"nativeAgent", "enabled"}}
		case "sandbox":
			na.SandboxCommands = false
			deletePaths = [][]string{{"nativeAgent", "sandboxCommands"}}
		case "require_cmd_permission":
			na.RequireCommandPermission = nil
			deletePaths = [][]string{{"nativeAgent", "requireCommandPermission"}}
		case "sensitive_file_policy":
			na.SensitiveFilePolicy = ""
			deletePaths = [][]string{{"nativeAgent", "sensitiveFilePolicy"}}
		case "web_enabled":
			na.Web.Enabled = nil
			deletePaths = [][]string{{"nativeAgent", "web", "enabled"}}
		case "web_require_permission":
			na.Web.RequirePermission = false
			deletePaths = [][]string{{"nativeAgent", "web", "requirePermission"}}
		case "web_search_provider":
			na.Web.SearchProvider = ""
			deletePaths = [][]string{{"nativeAgent", "web", "searchProvider"}}
		case "web_timeout_seconds":
			na.Web.TimeoutSeconds = 0
			deletePaths = [][]string{{"nativeAgent", "web", "timeoutSeconds"}}
		case "web_max_results":
			na.Web.MaxResults = 0
			deletePaths = [][]string{{"nativeAgent", "web", "maxResults"}}
		case "auto_compact":
			na.AutoCompact = nil
			deletePaths = [][]string{{"nativeAgent", "autoCompact"}}
		case "background_compaction":
			na.BackgroundCompaction = false
			deletePaths = [][]string{{"nativeAgent", "backgroundCompaction"}}
		case "compaction_threshold":
			na.CompactionThreshold = 0
			deletePaths = [][]string{{"nativeAgent", "compactionThreshold"}}
		case "auto_verify":
			na.AutoVerify = ""
			deletePaths = [][]string{{"nativeAgent", "autoVerify"}}
		case "enable_repo_map":
			na.EnableRepoMap = nil
			deletePaths = [][]string{{"nativeAgent", "enableRepoMap"}}
		case "thinking_display":
			na.UI.ThinkingDisplay = ""
			deletePaths = [][]string{{"nativeAgent", "ui", "thinkingDisplay"}}
		case "show_tool_args":
			na.UI.ShowToolArgs = nil
			deletePaths = [][]string{{"nativeAgent", "ui", "showToolArgs"}}
		case "show_timestamps":
			na.UI.ShowTimestamps = nil
			deletePaths = [][]string{{"nativeAgent", "ui", "showTimestamps"}}
		case "show_token_speed":
			na.UI.ShowTokenSpeed = nil
			deletePaths = [][]string{{"nativeAgent", "ui", "showTokenSpeed"}}
		case "context_window":
			na.ContextWindow = 0
			deletePaths = [][]string{{"nativeAgent", "contextWindow"}}
		case "max_input_tokens":
			na.MaxInputTokens = 0
			deletePaths = [][]string{{"nativeAgent", "maxInputTokens"}}
		case "max_output_tokens":
			na.MaxOutputTokens = 0
			deletePaths = [][]string{{"nativeAgent", "maxOutputTokens"}}
		case "max_steps":
			na.MaxStepsPerTurn = 0
			deletePaths = [][]string{{"nativeAgent", "maxStepsPerTurn"}}
		case "max_cost":
			na.MaxCostUSDPerTurn = 0
			deletePaths = [][]string{{"nativeAgent", "maxCostUSDPerTurn"}}
		case "goal_max_iters":
			na.GoalMaxIterations = 0
			deletePaths = [][]string{{"nativeAgent", "goalMaxIterations"}}
		case "loop_max_iters":
			na.LoopDefaultMaxIterations = 0
			deletePaths = [][]string{{"nativeAgent", "loopDefaultMaxIterations"}}
		case "permission_timeout":
			na.PermissionTimeoutSec = 0
			deletePaths = [][]string{{"nativeAgent", "permissionTimeoutSec"}}
		case "subagent_model":
			na.SubagentProvider = ""
			na.SubagentModel = ""
			deletePaths = [][]string{{"nativeAgent", "subagentProvider"}, {"nativeAgent", "subagentModel"}}
		default:
			return appport.NewError(appport.CodeInvalidArgument, "unknown agent pref "+req.Key)
		}
		return nil
	}
	if err := applyReset(&next.NativeAgent); err != nil {
		return err
	}
	if cfg.FilePath != "" && len(deletePaths) > 0 {
		patches := make([]config.JSONCPatch, 0, len(deletePaths))
		for _, p := range deletePaths {
			patches = append(patches, config.JSONCPatch{Path: p, Delete: true})
		}
		if err := config.PatchSettings(cfg.FilePath, patches); err != nil {
			return err
		}
	}
	return nil
}
