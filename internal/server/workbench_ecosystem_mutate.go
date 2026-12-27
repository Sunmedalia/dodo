package server

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"dodo/internal/agent/skills"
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
			persistErr = config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
				na.Hooks = append(append([]config.AgentHookConfig(nil), na.Hooks...), h)
				return nil
			})
		}
		next.NativeAgent.Hooks = append(append([]config.AgentHookConfig(nil), next.NativeAgent.Hooks...), h)

	case "delete_hook":
		if req.Index < 0 || req.Index >= len(next.NativeAgent.Hooks) {
			return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "hook index out of range")
		}
		target := next.NativeAgent.Hooks[req.Index]
		if cfg.FilePath != "" {
			persistErr = config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
				idx := findMatchingHook(na.Hooks, req.Index, target)
				if idx < 0 {
					return appport.NewError(appport.CodeNotFound, "hook is defined in project config and cannot be deleted from global config")
				}
				na.Hooks = slices.Delete(append([]config.AgentHookConfig(nil), na.Hooks...), idx, idx+1)
				return nil
			})
		}
		hooks := append([]config.AgentHookConfig(nil), next.NativeAgent.Hooks...)
		next.NativeAgent.Hooks = slices.Delete(hooks, req.Index, req.Index+1)

	case "toggle_hook":
		if req.Index < 0 || req.Index >= len(next.NativeAgent.Hooks) {
			return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "hook index out of range")
		}
		target := next.NativeAgent.Hooks[req.Index]
		if cfg.FilePath != "" {
			persistErr = config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
				idx := findMatchingHook(na.Hooks, req.Index, target)
				if idx < 0 {
					return appport.NewError(appport.CodeNotFound, "hook is defined in project config and cannot be toggled in global config")
				}
				hooks := append([]config.AgentHookConfig(nil), na.Hooks...)
				hooks[idx].Disabled = !hooks[idx].Disabled
				na.Hooks = hooks
				return nil
			})
		}
		hooks := append([]config.AgentHookConfig(nil), next.NativeAgent.Hooks...)
		hooks[req.Index].Disabled = !hooks[req.Index].Disabled
		next.NativeAgent.Hooks = hooks

	case "toggle_mcp":
		id := strings.TrimSpace(req.Key)
		srv, ok := next.NativeAgent.MCPServers[id]
		if !ok {
			return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeNotFound, "global MCP server not found: "+id)
		}
		newDisabled := !srv.Disabled
		if cfg.FilePath != "" {
			persistErr = config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
				gs, gOK := na.MCPServers[id]
				if !gOK {
					return appport.NewError(appport.CodeNotFound, "MCP server is project-scoped; edit .dodo/mcp.json to modify")
				}
				cp := make(map[string]config.MCPServerConfig, len(na.MCPServers))
				maps.Copy(cp, na.MCPServers)
				gs.Disabled = newDisabled
				cp[id] = gs
				na.MCPServers = cp
				return nil
			})
		}
		cp := make(map[string]config.MCPServerConfig, len(next.NativeAgent.MCPServers))
		maps.Copy(cp, next.NativeAgent.MCPServers)
		srv.Disabled = newDisabled
		cp[id] = srv
		next.NativeAgent.MCPServers = cp

	case "toggle_skill":
		target := strings.TrimSpace(req.Key)
		if target == "" {
			return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "skill name is required")
		}
		// Resolve canonical skill ID + Name so toggling works whether the client
		// passed skill ID or display Name and cleanly clears legacy entries of either.
		canonicalID := target
		altName := target
		if s.m != nil && s.m.Catalog() != nil {
			cfgDir := ""
			if strings.TrimSpace(cfg.FilePath) != "" {
				cfgDir = filepath.Dir(cfg.FilePath)
			}
			if cat := s.m.Catalog().DiscoverSkills(ctx, skills.DiscoverOptions{
				WorkspaceRoot: s.k.Root(),
				ConfigDir:     cfgDir,
				Config:        cfg.NativeAgent.Skills,
			}); cat != nil {
				for _, sk := range cat.All() {
					if strings.EqualFold(sk.ID, target) || strings.EqualFold(sk.Name, target) {
						if strings.TrimSpace(sk.ID) != "" {
							canonicalID = sk.ID
						}
						if strings.TrimSpace(sk.Name) != "" {
							altName = sk.Name
						}
						break
					}
				}
			}
		}
		matchesSkill := func(entry string) bool {
			e := strings.TrimSpace(entry)
			return strings.EqualFold(e, target) || strings.EqualFold(e, canonicalID) || strings.EqualFold(e, altName)
		}
		toggleList := func(in []string) []string {
			wasDisabled := false
			out := make([]string, 0, len(in)+1)
			for _, d := range in {
				if matchesSkill(d) {
					wasDisabled = true
					continue
				}
				out = append(out, d)
			}
			if !wasDisabled {
				out = append(out, canonicalID)
			}
			return out
		}
		if cfg.FilePath != "" {
			persistErr = config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
				na.Skills.Disabled = toggleList(na.Skills.Disabled)
				return nil
			})
		}
		next.NativeAgent.Skills.Disabled = toggleList(next.NativeAgent.Skills.Disabled)

	case "set_safety":
		key := strings.ToLower(strings.TrimSpace(req.Key))
		switch key {
		case "sandbox":
			if cfg.FilePath != "" {
				persistErr = config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
					na.SandboxCommands = req.BoolVal
					return nil
				})
			}
			next.NativeAgent.SandboxCommands = req.BoolVal
		case "sensitive_file_policy":
			pol := strings.ToLower(strings.TrimSpace(req.Value))
			if pol != "confirm" && pol != "block" && pol != "allow" {
				return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "invalid sensitive file policy (expected confirm, block, or allow)")
			}
			if cfg.FilePath != "" {
				persistErr = config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
					na.SensitiveFilePolicy = pol
					return nil
				})
			}
			next.NativeAgent.SensitiveFilePolicy = pol
		case "require_cmd_permission":
			v := req.BoolVal
			if cfg.FilePath != "" {
				persistErr = config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
					vv := v
					na.RequireCommandPermission = &vv
					return nil
				})
			}
			next.NativeAgent.RequireCommandPermission = &v
		default:
			return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "unknown safety key "+req.Key)
		}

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
			if err := config.FixAgentSecretsPermissions(cfg.FilePath); err != nil {
				return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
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
