package server

import (
	"context"
	"maps"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"

	"dodo/internal/agent/skills"
	"dodo/internal/agentport"
	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core/events"
	"dodo/internal/textutil"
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
			ID:         id,
			Source:     "global",
			Transport:  m.EffectiveTransport(),
			Command:    m.Command,
			Args:       append([]string(nil), m.Args...),
			URL:        m.URL,
			Env:        redactProviderHeaders(m.Env),
			Headers:    redactProviderHeaders(m.Headers),
			TimeoutSec: m.TimeoutSec,
			Disabled:   m.Disabled,
			Trusted:    true,
		}
	}
	if s.m != nil && s.m.Catalog() != nil && root != "" {
		// Third parameter is isRemote; local workspace roots pass false.
		for _, dm := range s.m.Catalog().DiscoverWorkspaceMCP(ctx, root, false) {
			if _, exists := mcpMap[dm.ID]; !exists {
				mcpMap[dm.ID] = appport.EcosystemMCPInfo{
					ID:         dm.ID,
					Source:     dm.Source,
					Transport:  dm.Config.EffectiveTransport(),
					Command:    dm.Config.Command,
					Args:       append([]string(nil), dm.Config.Args...),
					URL:        dm.Config.URL,
					Env:        redactProviderHeaders(dm.Config.Env),
					Headers:    redactProviderHeaders(dm.Config.Headers),
					TimeoutSec: dm.Config.TimeoutSec,
					Disabled:   dm.Config.Disabled,
					Trusted:    trusted,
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
		SubagentModel:           strings.TrimSpace(cfg.NativeAgent.SubagentModel),
		ExtraPaths:              append([]string(nil), cfg.ExtraPaths...),
		Tools:                   tools,
		TrustedFolders:          append([]string(nil), cfg.TrustedFolders...),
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

	// Validate & persist provider configuration BEFORE writing secrets to avoid orphaned credentials.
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

func remoteModelToAppPort(rm agentport.RemoteModel) appport.RemoteModelInfo {
	var think, tools *bool
	if rm.SupportsThinking != nil {
		v := *rm.SupportsThinking
		think = &v
	}
	if rm.SupportsTools != nil {
		v := *rm.SupportsTools
		tools = &v
	}
	return appport.RemoteModelInfo{
		ID:                     rm.ID,
		Name:                   rm.DisplayName,
		ContextWindow:          rm.ContextWindow,
		MaxInputTokens:         rm.MaxInputTokens,
		MaxOutputTokens:        rm.MaxOutputTokens,
		InputPricePerMTok:      rm.InputPricePerMTok,
		OutputPricePerMTok:     rm.OutputPricePerMTok,
		CacheReadPricePerMTok:  rm.CacheReadPricePerMTok,
		CacheWritePricePerMTok: rm.CacheWritePricePerMTok,
		SupportsThinking:       think,
		SupportsTools:          tools,
		MetadataSource:         rm.MetadataSource,
	}
}

func resolveProviderForProbe(cfg config.Config, providerID string, draft *appport.ProviderUpsertRequest, requireExisting bool) (string, config.LLMProviderConfig, string, error) {
	if draft != nil {
		id := strings.TrimSpace(draft.ID)
		if id == "" {
			id = strings.TrimSpace(providerID)
		}
		if id == "" {
			id = "draft"
		}
		prov := cfg.NativeAgent.Providers[id]
		if k := strings.TrimSpace(draft.Kind); k != "" {
			prov.Kind = k
		}
		if u := strings.TrimSpace(draft.BaseURL); u != "" || !draft.MergeOnly {
			prov.BaseURL = u
		}
		if env := strings.TrimSpace(draft.APIKeyEnv); env != "" || !draft.MergeOnly {
			prov.APIKeyEnv = env
		}
		prov.AllowInsecureHTTP = draft.AllowInsecureHTTP
		if draft.TimeoutSec > 0 || !draft.MergeOnly {
			prov.TimeoutSec = draft.TimeoutSec
		}
		if draft.HeadersSet || draft.Headers != nil {
			prov.Headers = mergeRedactedMapUpdate(prov.Headers, draft.Headers)
		}
		secrets := cfg.AgentSecrets
		if draft.ClearAPIKey && len(secrets) > 0 {
			cp := make(map[string]string, len(secrets))
			maps.Copy(cp, secrets)
			delete(cp, id)
			secrets = cp
		}
		apiKey := strings.TrimSpace(draft.APIKey)
		if apiKey == "" {
			apiKey, _ = config.ResolveProviderAPIKey(id, prov, secrets)
		}
		expanded := config.ExpandProviderConfigHeaders(prov, secrets)
		return id, expanded, apiKey, nil
	}
	id := strings.TrimSpace(providerID)
	prov, ok := cfg.NativeAgent.Providers[id]
	if !ok {
		if requireExisting {
			return "", config.LLMProviderConfig{}, "", appport.NewError(appport.CodeNotFound, "provider not found: "+id)
		}
		return id, config.LLMProviderConfig{}, "", nil
	}
	apiKey, _ := config.ResolveProviderAPIKey(id, prov, cfg.AgentSecrets)
	expanded := config.ExpandProviderConfigHeaders(prov, cfg.AgentSecrets)
	return id, expanded, apiKey, nil
}

func (s *WorkbenchDomainService) WorkbenchFetchProviderModels(ctx context.Context, providerID string) (appport.FetchModelsResult, error) {
	return s.WorkbenchFetchProviderModelsWithOptions(ctx, appport.FetchModelsRequest{ProviderID: providerID})
}

func (s *WorkbenchDomainService) WorkbenchFetchProviderModelsWithOptions(ctx context.Context, req appport.FetchModelsRequest) (appport.FetchModelsResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.FetchModelsResult{}, ctx.Err()
	}
	if s == nil || s.k == nil || s.m == nil || s.m.Catalog() == nil {
		return appport.FetchModelsResult{}, appport.NewError(appport.CodeUnavailable, "catalog service unavailable")
	}
	cfg := s.k.Config()
	id, expandedProv, apiKey, err := resolveProviderForProbe(cfg, req.ProviderID, req.Draft, true)
	if err != nil {
		return appport.FetchModelsResult{}, err
	}
	if !config.ValidProviderKind(expandedProv.Kind) {
		return appport.FetchModelsResult{}, appport.NewError(appport.CodeInvalidArgument, "unsupported provider kind: "+expandedProv.Kind)
	}
	if strings.TrimSpace(expandedProv.BaseURL) == "" {
		return appport.FetchModelsResult{}, appport.NewError(appport.CodeInvalidArgument, "provider baseURL is required")
	}

	callCtx := ctx
	if callCtx == nil {
		callCtx = context.Background()
	}
	if _, hasDeadline := callCtx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(callCtx, fetchModelsRPCTimeout)
		defer cancel()
	}
	configDir := ""
	if strings.TrimSpace(cfg.FilePath) != "" {
		configDir = filepath.Dir(cfg.FilePath)
	}
	outcome, err := s.m.Catalog().FetchModelsWithOptions(callCtx, id, expandedProv, apiKey, "", agentport.FetchModelsOptions{
		ConfigDir:            configDir,
		ForceRefreshMetadata: req.ForceRefreshMetadata,
		SkipExternalMetadata: req.SkipExternalMetadata,
	})
	if err != nil {
		return appport.FetchModelsResult{}, mapWorkbenchBackendErr(err)
	}
	out := make([]appport.RemoteModelInfo, 0, len(outcome.Models))
	for _, rm := range outcome.Models {
		out = append(out, remoteModelToAppPort(rm))
	}
	return appport.FetchModelsResult{
		ProviderID:   id,
		Models:       out,
		LatencyMs:    outcome.LatencyMs,
		EnrichedFrom: outcome.EnrichedFrom,
		Warning:      outcome.Warning,
	}, nil
}

func (s *WorkbenchDomainService) WorkbenchLookupModelMetadata(ctx context.Context, req appport.ModelMetadataLookupRequest) (appport.RemoteModelInfo, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.RemoteModelInfo{}, ctx.Err()
	}
	if s == nil || s.k == nil || s.m == nil || s.m.Catalog() == nil {
		return appport.RemoteModelInfo{}, appport.NewError(appport.CodeUnavailable, "catalog service unavailable")
	}
	mid := strings.TrimSpace(req.ModelID)
	if mid == "" {
		return appport.RemoteModelInfo{}, appport.NewError(appport.CodeInvalidArgument, "modelId is required")
	}
	cfg := s.k.Config()
	id, provCfg, _, err := resolveProviderForProbe(cfg, req.ProviderID, req.Draft, false)
	if err != nil {
		return appport.RemoteModelInfo{}, err
	}
	callCtx := ctx
	if callCtx == nil {
		callCtx = context.Background()
	}
	if _, hasDeadline := callCtx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		callCtx, cancel = context.WithTimeout(callCtx, 8*time.Second)
		defer cancel()
	}
	configDir := ""
	if strings.TrimSpace(cfg.FilePath) != "" {
		configDir = filepath.Dir(cfg.FilePath)
	}
	rm := s.m.Catalog().LookupModelMetadata(callCtx, id, provCfg, mid, configDir, req.ForceRefresh)
	return remoteModelToAppPort(rm), nil
}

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
		h := config.AgentHookConfig{Event: ev, MatchTool: strings.TrimSpace(req.Secondary), Command: cmdStr, Args: args}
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
		name := strings.TrimSpace(req.Key)
		if name == "" {
			return appport.EcosystemSnapshot{}, appport.NewError(appport.CodeInvalidArgument, "skill name is required")
		}
		toggleList := func(in []string) []string {
			dis := append([]string(nil), in...)
			for i, d := range dis {
				if strings.EqualFold(d, name) {
					return slices.Delete(dis, i, i+1)
				}
			}
			return append(dis, name)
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
		handled, err := s.mutateEcosystemExtended(op, req, cfg, &next)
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
