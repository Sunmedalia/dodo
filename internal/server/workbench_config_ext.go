package server

import (
	"context"
	"fmt"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"dodo/internal/agent/skills"
	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core/events"
)

const fetchModelsRPCTimeout = 30 * time.Second

func (s *WorkbenchDomainService) WorkbenchInspectEcosystem(ctx context.Context) (appport.EcosystemSnapshot, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.EcosystemSnapshot{}, ctx.Err()
	}
	if s == nil || s.k == nil {
		return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	cfg := s.k.Config()
	root := s.k.Root()
	trusted, trustDirect, trustParent := workspaceTrustDetail(cfg.TrustedFolders, root)

	hookSrc := "global"
	if cfg.Sources["nativeAgent.hooks"] == config.SourceProject {
		hookSrc = "project"
	}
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
			Source:     hookSrc,
		})
	}

	sortedBoundKeys := func(entry config.DiscoveredMCPServer) ([]string, bool) {
		bound, rebindReq := config.ResolveBoundMCPSecrets(entry, cfg.AgentMCPSecrets)
		if len(bound) == 0 {
			return nil, rebindReq
		}
		keys := make([]string, 0, len(bound))
		for k := range bound {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		return keys, rebindReq
	}

	mcpMap := make(map[string]appport.EcosystemMCPInfo)
	for id, m := range cfg.NativeAgent.MCPServers {
		entry := config.DiscoveredMCPServer{ID: id, Source: "global", Config: m}
		bKeys, rebindReq := sortedBoundKeys(entry)
		mcpMap[id] = appport.EcosystemMCPInfo{
			ID:                   id,
			Source:               "global",
			Transport:            m.EffectiveTransport(),
			Command:              m.Command,
			Args:                 append([]string(nil), m.Args...),
			URL:                  m.URL,
			Env:                  redactProviderHeaders(m.Env),
			Headers:              redactProviderHeaders(m.Headers),
			TimeoutSec:           m.TimeoutSec,
			Disabled:             m.Disabled,
			Trusted:              true,
			BoundSecretKeys:      bKeys,
			SecretRebindRequired: rebindReq,
			TargetIdentity:       config.MCPTargetIdentity(m),
			BindingKey:           config.MCPSecretBindingKey(entry),
		}
	}
	if s.m != nil && s.m.Catalog() != nil && root != "" {
		// Third parameter is isRemote; local workspace roots pass false.
		for _, dm := range s.m.Catalog().DiscoverWorkspaceMCP(ctx, root, false) {
			if _, exists := mcpMap[dm.ID]; !exists {
				bKeys, rebindReq := sortedBoundKeys(dm)
				mcpMap[dm.ID] = appport.EcosystemMCPInfo{
					ID:                   dm.ID,
					Source:               dm.Source,
					Transport:            dm.Config.EffectiveTransport(),
					Command:              dm.Config.Command,
					Args:                 append([]string(nil), dm.Config.Args...),
					URL:                  dm.Config.URL,
					Env:                  redactProviderHeaders(dm.Config.Env),
					Headers:              redactProviderHeaders(dm.Config.Headers),
					TimeoutSec:           dm.Config.TimeoutSec,
					Disabled:             dm.Config.Disabled,
					Trusted:              trusted,
					BoundSecretKeys:      bKeys,
					SecretRebindRequired: rebindReq,
					TargetIdentity:       config.MCPTargetIdentity(dm.Config),
					BindingKey:           config.MCPSecretBindingKey(dm),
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
		cfgDir := ""
		if strings.TrimSpace(cfg.FilePath) != "" {
			cfgDir = filepath.Dir(cfg.FilePath)
		}
		if cat := s.m.Catalog().DiscoverSkills(ctx, skills.DiscoverOptions{
			WorkspaceRoot: root,
			ConfigDir:     cfgDir,
			Config:        cfg.NativeAgent.Skills,
		}); cat != nil {
			for _, sk := range cat.All() {
				skillList = append(skillList, appport.EcosystemSkillInfo{
					ID:          sk.ID,
					Name:        sk.Name,
					Description: sk.Description,
					Source:      sk.SourceLabel,
					Disabled:    sk.Disabled || disabledSkills[strings.ToLower(sk.ID)] || disabledSkills[strings.ToLower(sk.Name)],
				})
			}
		}
	}

	secretsPath := ""
	secretsOK := true
	secretsWarn := ""
	if cfg.FilePath != "" {
		secretsPath = config.ResolveReadableAgentSecretsPath(cfg.FilePath)
		if secretsPath == "" {
			secretsPath = config.AgentSecretsPath(cfg.FilePath)
		}
		if warn, insecure := config.CheckAgentSecretsPermissions(cfg.FilePath); insecure {
			secretsOK = false
			secretsWarn = warn
		}
	}

	kb := make(map[string]string, len(cfg.Keybindings))
	maps.Copy(kb, cfg.Keybindings)
	tools := make(map[string]string, len(cfg.Tools))
	maps.Copy(tools, cfg.Tools)

	extHarnesses := collectExternalHarnessInfos(root, cfg.ExtraPaths)
	secretBackend := strings.TrimSpace(cfg.SecretBackend)
	if secretBackend == "" {
		secretBackend = "file"
	}

	return appport.EcosystemSnapshot{
		Hooks:                   hooks,
		ExternalHarnesses:       extHarnesses,
		MCPServers:              mcps,
		Skills:                  skillList,
		SkillsDisableCompat:     cfg.NativeAgent.Skills.DisableCompatDirs,
		SkillsExtraDirs:         append([]string(nil), cfg.NativeAgent.Skills.ExtraDirs...),
		SandboxCommands:         cfg.NativeAgent.SandboxCommands,
		SensitiveFilePolicy:     cfg.NativeAgent.EffectiveSensitiveFilePolicy(),
		RequireCmdPermission:    cfg.NativeAgent.EffectiveRequireCommandPermission(),
		SecretBackend:           secretBackend,
		WebSearchEnabled:        cfg.NativeAgent.Web.IsEnabled(),
		WebSearchProvider:       cfg.NativeAgent.Web.SearchProvider,
		WebRequirePermission:    cfg.NativeAgent.Web.RequirePermission,
		WebTimeoutSec:           cfg.NativeAgent.Web.TimeoutSeconds,
		WebMaxResults:           cfg.NativeAgent.Web.MaxResults,
		AutoCompact:             cfg.NativeAgent.AutoCompact == nil || *cfg.NativeAgent.AutoCompact,
		BackgroundCompaction:    cfg.NativeAgent.BackgroundCompaction,
		AutoVerify:              cfg.NativeAgent.AutoVerify,
		EnableRepoMap:           cfg.NativeAgent.EnableRepoMap == nil || *cfg.NativeAgent.EnableRepoMap,
		ThinkingDisplay:         cfg.NativeAgent.UI.EffectiveThinkingDisplay(),
		ShowToolArgs:            cfg.NativeAgent.UI.EffectiveShowToolArgs(),
		ShowTimestamps:          cfg.NativeAgent.UI.EffectiveShowTimestamps(),
		ShowTokenSpeed:          cfg.NativeAgent.UI.EffectiveShowTokenSpeed(),
		NativeAgentEnabled:      cfg.NativeAgent.IsEnabled(),
		CompactionThreshold:     cfg.NativeAgent.CompactionThreshold,
		ContextWindowOverride:   cfg.NativeAgent.ContextWindow,
		MaxInputTokensOverride:  cfg.NativeAgent.MaxInputTokens,
		MaxOutputTokensOverride: cfg.NativeAgent.MaxOutputTokens,
		MaxStepsPerTurn:         cfg.NativeAgent.MaxStepsPerTurn,
		MaxCostUSDPerTurn:       cfg.NativeAgent.MaxCostUSDPerTurn,
		GoalMaxIterations:       cfg.NativeAgent.GoalMaxIterations,
		LoopDefaultMaxIters:     cfg.NativeAgent.LoopDefaultMaxIterations,
		PermissionTimeoutSec:    cfg.NativeAgent.PermissionTimeoutSec,
		SubagentModel:           strings.Trim(strings.TrimSpace(cfg.NativeAgent.SubagentProvider)+"/"+strings.TrimSpace(cfg.NativeAgent.SubagentModel), "/"),
		ExtraPaths:              append([]string(nil), cfg.ExtraPaths...),
		Tools:                   tools,
		TrustedFolders:          append([]string(nil), cfg.TrustedFolders...),
		WorkspaceTrustDirect:    trustDirect,
		WorkspaceTrustParent:    trustParent,
		DaemonActive:            strings.TrimSpace(s.k.DaemonID()) != "",
		Keybindings:             kb,
		SecretsPath:             secretsPath,
		SecretsModeOK:           secretsOK,
		SecretsWarning:          secretsWarn,
		ThemeAccentOverride:     cfg.Theme.Accent,
		ThemeBackground:         cfg.Theme.Background,
		ThemeForeground:         cfg.Theme.Foreground,
		ThemeSyntax:             cfg.Theme.Syntax,
		ThemeDark:               cfg.Theme.EffectiveDark(),
		ThemeLight:              cfg.Theme.EffectiveLight(),
	}, nil
}

func (s *WorkbenchDomainService) WorkbenchUpsertProvider(ctx context.Context, req appport.ProviderUpsertRequest) (appport.ConfigSnapshot, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.ConfigSnapshot{}, ctx.Err()
	}
	if s == nil || s.k == nil {
		return appport.ConfigSnapshot{}, appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	id := strings.TrimSpace(req.ID)
	if id == "" {
		return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "provider id is required")
	}
	cfg := s.k.Config()
	next := cfg
	cp := make(map[string]config.LLMProviderConfig, len(next.NativeAgent.Providers)+1)
	maps.Copy(cp, next.NativeAgent.Providers)
	next.NativeAgent.Providers = cp

	existing, existed := next.NativeAgent.Providers[id]
	existing.Models = slices.Clone(existing.Models)
	hasNonKeyFields := strings.TrimSpace(req.Name) != "" || strings.TrimSpace(req.Kind) != "" ||
		strings.TrimSpace(req.BaseURL) != "" || strings.TrimSpace(req.APIKeyEnv) != "" ||
		req.TimeoutSec > 0 || req.AllowInsecureHTTP || req.Disabled || req.HeadersSet || len(req.Headers) > 0
	mergeOnly := req.MergeOnly || (existed && !hasNonKeyFields)

	if !mergeOnly || strings.TrimSpace(req.Name) != "" {
		existing.Name = strings.TrimSpace(req.Name)
	}
	if strings.TrimSpace(req.Kind) != "" {
		existing.Kind = strings.TrimSpace(req.Kind)
	}
	if !mergeOnly || strings.TrimSpace(req.BaseURL) != "" {
		existing.BaseURL = strings.TrimSpace(req.BaseURL)
	}
	if !mergeOnly || strings.TrimSpace(req.APIKeyEnv) != "" {
		existing.APIKeyEnv = strings.TrimSpace(req.APIKeyEnv)
	}
	if existed {
		if err := protectProviderOrigin(cfg.NativeAgent.Providers[id], &existing, req, cfg.AgentSecrets[id]); err != nil {
			return appport.ConfigSnapshot{}, err
		}
	}
	if !mergeOnly {
		existing.Disabled = req.Disabled
		existing.AllowInsecureHTTP = req.AllowInsecureHTTP
		existing.TimeoutSec = req.TimeoutSec
		existing.ContextWindow = req.ContextWindow
		existing.MaxInputTokens = req.MaxInputTokens
		existing.MaxOutputTokens = req.MaxOutputTokens
		if req.HeadersSet || req.Headers != nil {
			existing.Headers = mergeRedactedMapUpdate(existing.Headers, req.Headers)
		}
	} else {
		if req.ContextWindow > 0 {
			existing.ContextWindow = req.ContextWindow
		}
		if req.MaxInputTokens > 0 {
			existing.MaxInputTokens = req.MaxInputTokens
		}
		if req.MaxOutputTokens > 0 {
			existing.MaxOutputTokens = req.MaxOutputTokens
		}
	}
	var removeSet map[string]bool
	if len(req.RemoveModelIDs) > 0 {
		removeSet = make(map[string]bool, len(req.RemoveModelIDs))
		for _, rid := range req.RemoveModelIDs {
			if k := strings.ToLower(strings.TrimSpace(rid)); k != "" {
				removeSet[k] = true
			}
		}
		for _, rm := range req.Models {
			if k := strings.ToLower(strings.TrimSpace(rm.ID)); k != "" && removeSet[k] {
				return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("model %q cannot be both added and removed", rm.ID))
			}
		}
		for _, mid := range req.ModelIDs {
			if k := strings.ToLower(strings.TrimSpace(mid)); k != "" && removeSet[k] {
				return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("model %q cannot be both added and removed", mid))
			}
		}
	}
	if len(removeSet) > 0 && len(existing.Models) > 0 {
		kept := make([]config.ModelConfig, 0, len(existing.Models))
		for _, m := range existing.Models {
			if !removeSet[strings.ToLower(strings.TrimSpace(m.ID))] {
				kept = append(kept, m)
			}
		}
		existing.Models = kept
	}
	if len(req.Models) > 0 {
		existing.Models = mergeProviderRemoteModels(existing.Models, req.Models, req.RefreshExistingModels)
	}
	if len(req.ModelIDs) > 0 {
		existingSet := make(map[string]bool, len(existing.Models))
		for _, m := range existing.Models {
			existingSet[strings.ToLower(strings.TrimSpace(m.ID))] = true
		}
		for _, mid := range req.ModelIDs {
			mid = strings.TrimSpace(mid)
			key := strings.ToLower(mid)
			if mid != "" && !existingSet[key] {
				existing.Models = append(existing.Models, config.ModelConfig{ID: mid, Name: mid})
				existingSet[key] = true
			}
		}
	}
	next.NativeAgent.Providers[id] = existing
	shouldReconcileDefault := len(req.RemoveModelIDs) > 0 || existing.Disabled
	if shouldReconcileDefault {
		reconcileDefaultAfterProviderModelsChange(&next.NativeAgent, id)
	}

	// Validate & persist provider configuration BEFORE writing secrets to avoid orphaned credentials.
	if cfg.FilePath != "" {
		if err := config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
			if na.Providers == nil {
				na.Providers = map[string]config.LLMProviderConfig{}
			}
			na.Providers[id] = existing
			if shouldReconcileDefault {
				reconcileDefaultAfterProviderModelsChange(na, id)
			}
			return nil
		}); err != nil {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
	}
	if req.ClearAPIKey {
		var sec map[string]string
		if cfg.FilePath != "" {
			store, _ := config.OpenSecretStore(cfg.FilePath, cfg.SecretBackend)
			if bundle, _, err := store.Load(); err == nil && bundle.Providers != nil {
				sec = make(map[string]string, len(bundle.Providers))
				maps.Copy(sec, bundle.Providers)
			} else {
				sec = make(map[string]string, len(next.AgentSecrets))
				maps.Copy(sec, next.AgentSecrets)
			}
			delete(sec, id)
			if err := store.SaveProviders(sec); err != nil {
				return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
			}
		} else {
			sec = make(map[string]string, len(next.AgentSecrets))
			maps.Copy(sec, next.AgentSecrets)
			delete(sec, id)
		}
		next.AgentSecrets = sec
	} else if keyVal := strings.TrimSpace(req.APIKey); keyVal != "" {
		var sec map[string]string
		if cfg.FilePath != "" {
			store, _ := config.OpenSecretStore(cfg.FilePath, cfg.SecretBackend)
			if bundle, _, err := store.Load(); err == nil && bundle.Providers != nil {
				sec = make(map[string]string, len(bundle.Providers)+1)
				maps.Copy(sec, bundle.Providers)
			} else {
				sec = make(map[string]string, len(next.AgentSecrets)+1)
				maps.Copy(sec, next.AgentSecrets)
			}
			sec[id] = keyVal
			if err := store.SaveProviders(sec); err != nil {
				return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
			}
		} else {
			sec = make(map[string]string, len(next.AgentSecrets)+1)
			maps.Copy(sec, next.AgentSecrets)
			sec[id] = keyVal
		}
		next.AgentSecrets = sec
	}
	s.k.UpdateConfig(next)
	notifySiblingDaemonsConfigChanged(cfg.FilePath, s.k.DaemonID())
	s.k.PublishEvent(events.Event{Type: "config.updated", Detail: "provider:upsert:" + id})
	return s.WorkbenchGetConfig(ctx)
}

func (s *WorkbenchDomainService) WorkbenchDeleteProvider(ctx context.Context, providerID string) (appport.ConfigSnapshot, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.ConfigSnapshot{}, ctx.Err()
	}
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
	reconcileDefaultAfterProviderChange(&next.NativeAgent, id)

	if cfg.FilePath != "" {
		if err := config.UpdateNativeAgentConfig(cfg.FilePath, func(na *config.NativeAgentConfig) error {
			delete(na.Providers, id)
			reconcileDefaultAfterProviderChange(na, id)
			return nil
		}); err != nil {
			return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
	}
	if _, hadSecret := next.AgentSecrets[id]; hadSecret {
		var sec map[string]string
		if cfg.FilePath != "" {
			store, _ := config.OpenSecretStore(cfg.FilePath, cfg.SecretBackend)
			if bundle, _, err := store.Load(); err == nil && bundle.Providers != nil {
				sec = make(map[string]string, len(bundle.Providers))
				maps.Copy(sec, bundle.Providers)
			} else {
				sec = make(map[string]string, len(next.AgentSecrets))
				maps.Copy(sec, next.AgentSecrets)
			}
			delete(sec, id)
			if err := store.SaveProviders(sec); err != nil {
				return appport.ConfigSnapshot{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
			}
		} else {
			sec = make(map[string]string, len(next.AgentSecrets))
			maps.Copy(sec, next.AgentSecrets)
			delete(sec, id)
		}
		next.AgentSecrets = sec
	}
	s.k.UpdateConfig(next)
	notifySiblingDaemonsConfigChanged(cfg.FilePath, s.k.DaemonID())
	s.k.PublishEvent(events.Event{Type: "config.updated", Detail: "provider:delete:" + id})
	return s.WorkbenchGetConfig(ctx)
}
