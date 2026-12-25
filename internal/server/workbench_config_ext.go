package server

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"sort"
	"strings"

	"dodo/internal/agent/skills"
	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core/events"
)

func (s *WorkbenchDomainService) WorkbenchInspectEcosystem(ctx context.Context) (appport.EcosystemSnapshot, error) {
	if s == nil || s.k == nil {
		return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	cfg := s.k.Config()
	root := s.k.Root()
	trusted := config.IsLocalFolderTrusted(cfg.TrustedFolders, root)

	hooks := make([]appport.EcosystemHookInfo, 0, len(cfg.NativeAgent.Hooks))
	for i, h := range cfg.NativeAgent.Hooks {
		hooks = append(hooks, appport.EcosystemHookInfo{
			Index:      i,
			Event:      h.Event,
			MatchTool:  h.MatchTool,
			Command:    h.Command,
			Args:       append([]string(nil), h.Args...),
			TimeoutSec: h.EffectiveTimeoutSec(),
			Disabled:   h.Disabled,
		})
	}

	mcpMap := make(map[string]appport.EcosystemMCPInfo)
	for id, m := range cfg.NativeAgent.MCPServers {
		mcpMap[id] = appport.EcosystemMCPInfo{
			ID:        id,
			Source:    "global",
			Transport: m.Transport,
			Command:   m.Command,
			URL:       m.URL,
			Disabled:  m.Disabled,
			Trusted:   true,
		}
	}
	if s.m != nil && s.m.Catalog() != nil && root != "" {
		for _, dm := range s.m.Catalog().DiscoverWorkspaceMCP(ctx, root, trusted) {
			if _, exists := mcpMap[dm.ID]; !exists {
				mcpMap[dm.ID] = appport.EcosystemMCPInfo{
					ID:        dm.ID,
					Source:    dm.Source,
					Transport: dm.Config.Transport,
					Command:   dm.Config.Command,
					URL:       dm.Config.URL,
					Disabled:  dm.Config.Disabled,
					Trusted:   trusted,
				}
			}
		}
	}
	mcpKeys := make([]string, 0, len(mcpMap))
	for k := range mcpMap {
		mcpKeys = append(mcpKeys, k)
	}
	sort.Strings(mcpKeys)
	mcps := make([]appport.EcosystemMCPInfo, 0, len(mcpKeys))
	for _, k := range mcpKeys {
		mcps = append(mcps, mcpMap[k])
	}

	disabledSkills := make(map[string]bool)
	for _, ds := range cfg.NativeAgent.Skills.Disabled {
		disabledSkills[strings.ToLower(strings.TrimSpace(ds))] = true
	}
	var skillList []appport.EcosystemSkillInfo
	if s.m != nil && s.m.Catalog() != nil {
		if cat := s.m.Catalog().DiscoverSkills(ctx, skills.DiscoverOptions{
			WorkspaceRoot: root,
			Config:        cfg.NativeAgent.Skills,
		}); cat != nil {
			for _, sk := range cat.All() {
				skillList = append(skillList, appport.EcosystemSkillInfo{
					Name:        sk.Name,
					Description: sk.Description,
					Source:      sk.SourceLabel,
					Disabled:    sk.Disabled || disabledSkills[strings.ToLower(sk.Name)],
				})
			}
		}
	}

	secretsPath := ""
	secretsOK := true
	secretsWarn := ""
	if cfg.FilePath != "" {
		secretsPath = config.AgentSecretsPath(cfg.FilePath)
		if info, err := os.Stat(secretsPath); err == nil {
			if perm := info.Mode().Perm(); perm&0o077 != 0 {
				secretsOK = false
				secretsWarn = fmt.Sprintf("mode %04o is too open (should be 0600)", perm)
			}
		}
	}

	kb := make(map[string]string, len(cfg.Keybindings))
	maps.Copy(kb, cfg.Keybindings)

	reqPerm := cfg.NativeAgent.RequireCommandPermission == nil || *cfg.NativeAgent.RequireCommandPermission
	return appport.EcosystemSnapshot{
		Hooks:                hooks,
		MCPServers:           mcps,
		Skills:               skillList,
		SandboxCommands:      cfg.NativeAgent.SandboxCommands,
		SensitiveFilePolicy:  cfg.NativeAgent.SensitiveFilePolicy,
		RequireCmdPermission: reqPerm,
		ExtraPaths:           append([]string(nil), cfg.ExtraPaths...),
		Keybindings:          kb,
		SecretsPath:          secretsPath,
		SecretsModeOK:        secretsOK,
		SecretsWarning:       secretsWarn,
		ThemeAccentOverride:  cfg.Theme.Accent,
	}, nil
}

func (s *WorkbenchDomainService) WorkbenchUpsertProvider(ctx context.Context, req appport.ProviderUpsertRequest) (appport.ConfigSnapshot, error) {
	if s == nil || s.k == nil {
		return appport.ConfigSnapshot{}, appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "provider id is required")
	}
	cfg := s.k.Config()
	next := cfg
	if next.NativeAgent.Providers == nil {
		next.NativeAgent.Providers = map[string]config.LLMProviderConfig{}
	} else {
		cp := make(map[string]config.LLMProviderConfig, len(next.NativeAgent.Providers)+1)
		maps.Copy(cp, next.NativeAgent.Providers)
		next.NativeAgent.Providers = cp
	}
	existing := next.NativeAgent.Providers[id]
	existing.Name = strings.TrimSpace(req.Name)
	if req.Kind != "" {
		existing.Kind = strings.TrimSpace(req.Kind)
	}
	existing.BaseURL = strings.TrimSpace(req.BaseURL)
	existing.APIKeyEnv = strings.TrimSpace(req.APIKeyEnv)
	existing.Disabled = req.Disabled
	if req.ContextWindow > 0 {
		existing.ContextWindow = req.ContextWindow
	}
	if req.MaxOutputTokens > 0 {
		existing.MaxOutputTokens = req.MaxOutputTokens
	}
	if len(req.ModelIDs) > 0 {
		existingSet := make(map[string]bool, len(existing.Models))
		for _, m := range existing.Models {
			existingSet[m.ID] = true
		}
		for _, mid := range req.ModelIDs {
			mid = strings.TrimSpace(mid)
			if mid != "" && !existingSet[mid] {
				existing.Models = append(existing.Models, config.ModelConfig{ID: mid, Name: mid})
				existingSet[mid] = true
			}
		}
	}
	next.NativeAgent.Providers[id] = existing

	if strings.TrimSpace(req.APIKey) != "" {
		sec := make(map[string]string, len(next.AgentSecrets)+1)
		maps.Copy(sec, next.AgentSecrets)
		sec[id] = strings.TrimSpace(req.APIKey)
		next.AgentSecrets = sec
		if cfg.FilePath != "" {
			if err := config.SaveAgentSecrets(cfg.FilePath, sec); err != nil {
				return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
			}
		}
	}
	if cfg.FilePath != "" {
		if err := config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
			if na.Providers == nil {
				na.Providers = map[string]config.LLMProviderConfig{}
			}
			na.Providers[id] = existing
			return nil
		}); err != nil {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
	}
	s.k.UpdateConfig(next)
	s.k.PublishEvent(events.Event{Type: "config.updated", Detail: "provider:upsert:" + id})
	return s.WorkbenchGetConfig(ctx)
}

func (s *WorkbenchDomainService) WorkbenchDeleteProvider(ctx context.Context, providerID string) (appport.ConfigSnapshot, error) {
	if s == nil || s.k == nil {
		return appport.ConfigSnapshot{}, appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	id := strings.TrimSpace(providerID)
	if id == "" {
		return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "provider id is required")
	}
	cfg := s.k.Config()
	next := cfg
	cp := make(map[string]config.LLMProviderConfig, len(next.NativeAgent.Providers))
	maps.Copy(cp, next.NativeAgent.Providers)
	delete(cp, id)
	next.NativeAgent.Providers = cp
	if cfg.FilePath != "" {
		if err := config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
			delete(na.Providers, id)
			return nil
		}); err != nil {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
	}
	s.k.UpdateConfig(next)
	s.k.PublishEvent(events.Event{Type: "config.updated", Detail: "provider:delete:" + id})
	return s.WorkbenchGetConfig(ctx)
}

func (s *WorkbenchDomainService) WorkbenchFetchProviderModels(ctx context.Context, providerID string) (appport.FetchModelsResult, error) {
	if s == nil || s.k == nil || s.m == nil || s.m.Catalog() == nil {
		return appport.FetchModelsResult{}, appport.NewError(appport.CodeUnavailable, "catalog service unavailable")
	}
	id := strings.TrimSpace(providerID)
	cfg := s.k.Config()
	prov, ok := cfg.NativeAgent.Providers[id]
	if !ok {
		return appport.FetchModelsResult{}, appport.NewError(appport.CodeNotFound, "provider not found: "+id)
	}
	apiKey := strings.TrimSpace(cfg.AgentSecrets[id])
	if apiKey == "" && prov.APIKeyEnv != "" {
		apiKey = strings.TrimSpace(os.Getenv(prov.APIKeyEnv))
	}
	models, err := s.m.Catalog().FetchModels(ctx, id, prov, apiKey, "")
	if err != nil {
		return appport.FetchModelsResult{}, mapWorkbenchBackendErr(err)
	}
	out := make([]appport.RemoteModelInfo, 0, len(models))
	for _, rm := range models {
		out = append(out, appport.RemoteModelInfo{
			ID:            rm.ID,
			Name:          rm.DisplayName,
			ContextWindow: rm.ContextWindow,
		})
	}
	return appport.FetchModelsResult{ProviderID: id, Models: out}, nil
}

func (s *WorkbenchDomainService) WorkbenchMutateEcosystem(ctx context.Context, req appport.EcosystemMutationRequest) (appport.EcosystemSnapshot, error) {
	if s == nil || s.k == nil {
		return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	cfg := s.k.Config()
	next := cfg
	op := strings.ToLower(strings.TrimSpace(req.Op))

	switch op {
	case "add_hook":
		ev := strings.TrimSpace(req.Key)
		cmdStr := strings.TrimSpace(req.Value)
		if ev == "" || cmdStr == "" {
			return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "hook event and command are required")
		}
		h := config.AgentHookConfig{Event: ev, MatchTool: strings.TrimSpace(req.Secondary), Command: cmdStr, Args: req.Args}
		next.NativeAgent.Hooks = append(append([]config.AgentHookConfig(nil), next.NativeAgent.Hooks...), h)
	case "delete_hook":
		if req.Index < 0 || req.Index >= len(next.NativeAgent.Hooks) {
			return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "hook index out of range")
		}
		hooks := append([]config.AgentHookConfig(nil), next.NativeAgent.Hooks...)
		next.NativeAgent.Hooks = slices.Delete(hooks, req.Index, req.Index+1)
	case "toggle_hook":
		if req.Index < 0 || req.Index >= len(next.NativeAgent.Hooks) {
			return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "hook index out of range")
		}
		hooks := append([]config.AgentHookConfig(nil), next.NativeAgent.Hooks...)
		hooks[req.Index].Disabled = !hooks[req.Index].Disabled
		next.NativeAgent.Hooks = hooks
	case "toggle_mcp":
		id := strings.TrimSpace(req.Key)
		if srv, ok := next.NativeAgent.MCPServers[id]; ok {
			cp := make(map[string]config.MCPServerConfig, len(next.NativeAgent.MCPServers))
			maps.Copy(cp, next.NativeAgent.MCPServers)
			srv.Disabled = !srv.Disabled
			cp[id] = srv
			next.NativeAgent.MCPServers = cp
		}
	case "toggle_skill":
		name := strings.TrimSpace(req.Key)
		if name != "" {
			dis := append([]string(nil), next.NativeAgent.Skills.Disabled...)
			found := -1
			for i, d := range dis {
				if strings.EqualFold(d, name) {
					found = i
					break
				}
			}
			if found >= 0 {
				dis = slices.Delete(dis, found, found+1)
			} else {
				dis = append(dis, name)
			}
			next.NativeAgent.Skills.Disabled = dis
		}
	case "set_safety":
		switch strings.ToLower(strings.TrimSpace(req.Key)) {
		case "sandbox":
			next.NativeAgent.SandboxCommands = req.BoolVal
		case "sensitive_file_policy":
			next.NativeAgent.SensitiveFilePolicy = strings.TrimSpace(req.Value)
		case "require_cmd_permission":
			v := req.BoolVal
			next.NativeAgent.RequireCommandPermission = &v
		}
	case "add_path":
		p := strings.TrimSpace(req.Value)
		if p != "" && !slices.Contains(next.ExtraPaths, p) {
			next.ExtraPaths = append(append([]string(nil), next.ExtraPaths...), p)
		}
	case "remove_path":
		p := strings.TrimSpace(req.Value)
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
		kb := make(map[string]string, len(next.Keybindings)+1)
		maps.Copy(kb, next.Keybindings)
		kb[chord] = action
		next.Keybindings = kb
	case "delete_keybinding":
		chord := strings.TrimSpace(req.Key)
		kb := make(map[string]string, len(next.Keybindings))
		maps.Copy(kb, next.Keybindings)
		delete(kb, chord)
		next.Keybindings = kb
	case "set_accent":
		next.Theme.Accent = strings.TrimSpace(req.Value)
	case "fix_secrets_perm":
		if cfg.FilePath != "" {
			_ = os.Chmod(config.AgentSecretsPath(cfg.FilePath), 0o600)
		}
	default:
		return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "unknown ecosystem op "+req.Op)
	}

	if cfg.FilePath != "" {
		switch op {
		case "add_hook", "delete_hook", "toggle_hook", "toggle_mcp", "toggle_skill", "set_safety":
			_ = config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
				na.Hooks = next.NativeAgent.Hooks
				na.MCPServers = next.NativeAgent.MCPServers
				na.Skills.Disabled = next.NativeAgent.Skills.Disabled
				na.SandboxCommands = next.NativeAgent.SandboxCommands
				na.SensitiveFilePolicy = next.NativeAgent.SensitiveFilePolicy
				na.RequireCommandPermission = next.NativeAgent.RequireCommandPermission
				return nil
			})
		case "add_path", "remove_path":
			_ = config.PatchSettings(cfg.FilePath, []config.JSONCPatch{{Path: []string{"extraPaths"}, Value: next.ExtraPaths}})
		case "set_keybinding", "delete_keybinding":
			_ = config.PatchSettings(cfg.FilePath, []config.JSONCPatch{{Path: []string{"keybindings"}, Value: next.Keybindings}})
		case "set_accent":
			_ = config.PatchSettings(cfg.FilePath, []config.JSONCPatch{{Path: []string{"theme", "accent"}, Value: next.Theme.Accent}})
		}
	}

	s.k.UpdateConfig(next)
	s.k.PublishEvent(events.Event{Type: "config.updated", Detail: "ecosystem:" + op})
	return s.WorkbenchInspectEcosystem(ctx)
}
