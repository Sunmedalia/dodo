package server

import (
	"context"
	"maps"
	"os"
	"slices"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core/events"
	"dodo/internal/textutil"
)

func isValidHookEvent(ev string) bool {
	switch ev {
	case "PreToolUse", "PostToolUse", "PostEdit", "Stop":
		return true
	default:
		return false
	}
}

func isValidHexAccent(s string) bool {
	if s == "" {
		return true
	}
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for i := 1; i < 7; i++ {
		c := s[i]
		if !((c >= '0' && c <= '9') || (c >= 'a' && c <= 'f') || (c >= 'A' && c <= 'F')) {
			return false
		}
	}
	return true
}

func (s *WorkbenchDomainService) WorkbenchMutateEcosystem(ctx context.Context, req appport.EcosystemMutationRequest) (appport.EcosystemSnapshot, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.EcosystemSnapshot{}, ctx.Err()
	}
	if s == nil || s.k == nil {
		return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	cfg := s.k.Config()
	next := cfg
	op := strings.ToLower(strings.TrimSpace(req.Op))

	var persistErr error
	switch op {
	case "add_hook":
		ev := strings.TrimSpace(req.Key)
		cmdStr := strings.TrimSpace(req.Value)
		args := append([]string(nil), req.Args...)
		if len(args) == 0 && cmdStr != "" {
			if bin, splitArgs := textutil.SplitShellCommand(cmdStr); bin != "" {
				cmdStr = bin
				args = splitArgs
			}
		}
		if !isValidHookEvent(ev) {
			return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "invalid hook event (expected PreToolUse, PostToolUse, PostEdit, or Stop)")
		}
		if cmdStr == "" {
			return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "hook command is required")
		}
		matchTool := strings.TrimSpace(req.Secondary)
		if matchTool == "*" {
			matchTool = ""
		}
		h := config.AgentHookConfig{Event: ev, MatchTool: matchTool, Command: cmdStr, Args: args}
		if cfg.FilePath != "" {
			persistErr = config.UpdateHooksConfig(cfg.FilePath, func(hooks *[]config.AgentHookConfig) error {
				*hooks = append(append([]config.AgentHookConfig(nil), (*hooks)...), h)
				return nil
			})
		}
		next.Hooks = append(append([]config.AgentHookConfig(nil), next.Hooks...), h)

	case "delete_hook":
		if req.Index < 0 || req.Index >= len(next.Hooks) {
			return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "hook index out of range")
		}
		target := next.Hooks[req.Index]
		if cfg.FilePath != "" {
			persistErr = config.UpdateHooksConfig(cfg.FilePath, func(hooks *[]config.AgentHookConfig) error {
				idx := findMatchingHook(*hooks, req.Index, target)
				if idx < 0 {
					return appport.NewError(appport.CodeNotFound, "hook is defined in project config and cannot be deleted from global config")
				}
				*hooks = slices.Delete(append([]config.AgentHookConfig(nil), (*hooks)...), idx, idx+1)
				return nil
			})
		}
		hooks := append([]config.AgentHookConfig(nil), next.Hooks...)
		next.Hooks = slices.Delete(hooks, req.Index, req.Index+1)

	case "toggle_hook":
		if req.Index < 0 || req.Index >= len(next.Hooks) {
			return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "hook index out of range")
		}
		target := next.Hooks[req.Index]
		if cfg.FilePath != "" {
			persistErr = config.UpdateHooksConfig(cfg.FilePath, func(hooks *[]config.AgentHookConfig) error {
				idx := findMatchingHook(*hooks, req.Index, target)
				if idx < 0 {
					return appport.NewError(appport.CodeNotFound, "hook is defined in project config and cannot be toggled in global config")
				}
				cp := append([]config.AgentHookConfig(nil), (*hooks)...)
				cp[idx].Disabled = !cp[idx].Disabled
				*hooks = cp
				return nil
			})
		}
		hooks := append([]config.AgentHookConfig(nil), next.Hooks...)
		hooks[req.Index].Disabled = !hooks[req.Index].Disabled
		next.Hooks = hooks

	case "add_path":
		p := strings.TrimSpace(req.Value)
		if p == "" {
			return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "path is required")
		}
		if cfg.FilePath != "" {
			persistErr = config.UpdateExtraPathsConfig(cfg.FilePath, func(paths []string) ([]string, error) {
				if !slices.Contains(paths, p) {
					paths = append(paths, p)
				}
				return paths, nil
			})
		}
		if !slices.Contains(next.ExtraPaths, p) {
			next.ExtraPaths = append(append([]string(nil), next.ExtraPaths...), p)
		}

	case "remove_path":
		p := strings.TrimSpace(req.Value)
		if cfg.FilePath != "" {
			persistErr = config.UpdateExtraPathsConfig(cfg.FilePath, func(paths []string) ([]string, error) {
				out := make([]string, 0, len(paths))
				for _, ep := range paths {
					if ep != p {
						out = append(out, ep)
					}
				}
				return out, nil
			})
		}
		filtered := make([]string, 0, len(next.ExtraPaths))
		for _, ep := range next.ExtraPaths {
			if ep != p {
				filtered = append(filtered, ep)
			}
		}
		next.ExtraPaths = filtered

	case "set_keybinding":
		chord := strings.TrimSpace(req.Key)
		action := strings.TrimSpace(req.Value)
		if chord == "" {
			return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "chord key is required")
		}
		if cfg.FilePath != "" {
			persistErr = config.PatchSettings(cfg.FilePath, []config.JSONCPatch{{Path: []string{"keybindings", chord}, Value: action}})
		}
		kb := make(map[string]string, len(next.Keybindings)+1)
		maps.Copy(kb, next.Keybindings)
		kb[chord] = action
		next.Keybindings = kb

	case "delete_keybinding":
		chord := strings.TrimSpace(req.Key)
		if chord == "" {
			return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "chord key is required")
		}
		if cfg.FilePath != "" {
			persistErr = config.DeleteSettingPath(cfg.FilePath, []string{"keybindings", chord})
		}
		kb := make(map[string]string, len(next.Keybindings))
		maps.Copy(kb, next.Keybindings)
		delete(kb, chord)
		next.Keybindings = kb

	case "set_accent":
		accent := strings.TrimSpace(req.Value)
		if !isValidHexAccent(accent) {
			return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "accent color must be empty or #rrggbb hex")
		}
		if cfg.FilePath != "" {
			if accent == "" {
				persistErr = config.DeleteSettingPath(cfg.FilePath, []string{"theme", "accent"})
			} else {
				persistErr = config.PatchSettings(cfg.FilePath, []config.JSONCPatch{{Path: []string{"theme", "accent"}, Value: accent}})
			}
		}
		next.Theme.Accent = accent

	case "fix_secrets_perm":
		if cfg.FilePath != "" {
			if secPath := config.BotSecretPath(cfg.FilePath); secPath != "" {
				if err := os.Chmod(secPath, 0o600); err != nil && !os.IsNotExist(err) {
					return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
				}
			}
		}

	default:
		handled, err := s.mutateEcosystemExtended(ctx, op, req, cfg, &next)
		if !handled {
			return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "unknown ecosystem op "+req.Op)
		}
		persistErr = err
	}

	if persistErr != nil {
		return appport.EcosystemSnapshot{}, mapWorkbenchBackendErr(persistErr)
	}

	s.k.UpdateConfig(next)
	notifySiblingDaemonsConfigChanged(cfg.FilePath, s.k.DaemonID())
	s.k.PublishEvent(events.Event{Type: "config.updated", Detail: "ecosystem:" + op})
	return s.WorkbenchInspectEcosystem(ctx)
}

func findMatchingHook(hooks []config.AgentHookConfig, hintIdx int, target config.AgentHookConfig) int {
	if hintIdx >= 0 && hintIdx < len(hooks) && hooks[hintIdx].Event == target.Event && hooks[hintIdx].Command == target.Command && hooks[hintIdx].MatchTool == target.MatchTool {
		return hintIdx
	}
	for i, h := range hooks {
		if h.Event == target.Event && h.Command == target.Command && h.MatchTool == target.MatchTool {
			return i
		}
	}
	return -1
}
