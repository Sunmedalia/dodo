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

func mergeProviderRemoteModels(existing []config.ModelConfig, remote []appport.RemoteModelInfo) []config.ModelConfig {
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
			if rm.ContextWindow > 0 && existing[idx].ContextWindow <= 0 {
				existing[idx].ContextWindow = rm.ContextWindow
			}
			if rm.MaxOutputTokens > 0 && existing[idx].MaxOutputTokens <= 0 {
				existing[idx].MaxOutputTokens = rm.MaxOutputTokens
			}
			if existing[idx].Name == "" {
				existing[idx].Name = name
			}
			continue
		}
		existing = append(existing, config.ModelConfig{
			ID:              mid,
			Name:            name,
			ContextWindow:   rm.ContextWindow,
			MaxOutputTokens: rm.MaxOutputTokens,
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
			f, err := strconv.ParseFloat(strings.TrimSpace(req.Value), 64)
			if err != nil || f < 0.40 || f > 0.95 {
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
			if err != nil || (n != 0 && (n < 8192 || n > 2000000)) {
				return appport.NewError(appport.CodeInvalidArgument, "contextWindow must be 0 or 8192..2000000")
			}
			na.ContextWindow = n
		case "max_output_tokens":
			n, err := strconv.Atoi(strings.TrimSpace(req.Value))
			if err != nil || (n != 0 && (n < 256 || n > 200000)) {
				return appport.NewError(appport.CodeInvalidArgument, "maxOutputTokens must be 0 or 256..200000")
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
			na.SubagentModel = strings.TrimSpace(req.Value)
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
