package server

import (
	"context"
	"maps"
	"net/url"
	"path/filepath"
	"strings"
	"time"

	"dodo/internal/agentport"
	"dodo/internal/appport"
	"dodo/internal/config"
)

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
		saved, exists := cfg.NativeAgent.Providers[id]
		prov := saved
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
		if exists {
			if err := protectProviderOrigin(saved, &prov, *draft, cfg.AgentSecrets[id]); err != nil {
				return "", config.LLMProviderConfig{}, "", err
			}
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

func sameProbeOrigin(a, b string) bool {
	u, err := url.Parse(strings.TrimSpace(a))
	v, otherErr := url.Parse(strings.TrimSpace(b))
	return err == nil && otherErr == nil && u.Host != "" && strings.EqualFold(u.Host, v.Host) && strings.EqualFold(u.Scheme, v.Scheme)
}

// Apply the same credential boundary to inline tests and saved provider changes.
func protectProviderOrigin(saved config.LLMProviderConfig, next *config.LLMProviderConfig, req appport.ProviderUpsertRequest, storedKey string) error {
	if saved.BaseURL == next.BaseURL || sameProbeOrigin(saved.BaseURL, next.BaseURL) {
		return nil
	}
	for _, value := range req.Headers {
		if strings.TrimSpace(value) == redactedHeaderValue || strings.Contains(value, "${") {
			return appport.NewError(appport.CodeInvalidArgument, "provider origin changed: replace or clear saved headers")
		}
	}
	sameEnv := strings.TrimSpace(next.APIKeyEnv) == strings.TrimSpace(saved.APIKeyEnv)
	if strings.TrimSpace(req.APIKey) == "" && !req.ClearAPIKey && (storedKey != "" || (next.APIKeyEnv != "" && sameEnv)) {
		return appport.NewError(appport.CodeInvalidArgument, "provider origin changed: enter a new API key or clear the saved key")
	}
	if sameEnv {
		next.APIKeyEnv = ""
	}
	next.Headers = nil
	return nil
}
