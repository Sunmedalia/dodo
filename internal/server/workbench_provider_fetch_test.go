package server

import (
	"context"
	"path/filepath"
	"testing"

	"dodo/internal/agent/contract"
	"dodo/internal/agentport"
	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/workspace"
)

type fakeExtendedCatalogBackend struct {
	lastProviderID string
	lastCfg        config.LLMProviderConfig
	lastAPIKey     string
	lastOpts       agentport.FetchModelsOptions
	fetchOutcome   agentport.FetchModelsOutcome
	lookupResult   agentport.RemoteModel
}

func (f *fakeExtendedCatalogBackend) ID() string { return config.NativeAgentID }
func (f *fakeExtendedCatalogBackend) Capabilities() agentport.Capabilities {
	return agentport.Capabilities{Name: config.NativeAgentID, Kind: "native"}
}
func (f *fakeExtendedCatalogBackend) OpenSession(context.Context, agentport.SessionRequest) (agentport.Session, error) {
	return nil, nil
}
func (f *fakeExtendedCatalogBackend) SessionExists(string, string) (bool, error) { return false, nil }
func (f *fakeExtendedCatalogBackend) FetchModels(ctx context.Context, pid string, cfg config.LLMProviderConfig, key, proxy string) ([]agentport.RemoteModel, error) {
	out, err := f.FetchModelsWithOptions(ctx, pid, cfg, key, proxy, agentport.FetchModelsOptions{})
	return out.Models, err
}
func (f *fakeExtendedCatalogBackend) FetchModelsWithOptions(_ context.Context, pid string, cfg config.LLMProviderConfig, key, _ string, opts agentport.FetchModelsOptions) (agentport.FetchModelsOutcome, error) {
	f.lastProviderID = pid
	f.lastCfg = cfg
	f.lastAPIKey = key
	f.lastOpts = opts
	return f.fetchOutcome, nil
}
func (f *fakeExtendedCatalogBackend) LookupModelMetadata(_ context.Context, _ string, _ config.LLMProviderConfig, modelID, _ string, _ bool) agentport.RemoteModel {
	if f.lookupResult.ID != "" {
		return f.lookupResult
	}
	return agentport.RemoteModel{ID: modelID, ContextWindow: 400000, MaxInputTokens: 272000, MaxOutputTokens: 128000, MetadataSource: "catalog"}
}
func (f *fakeExtendedCatalogBackend) WarmMetadataCache(string) {}
func (f *fakeExtendedCatalogBackend) ResolveModelInfo(modelID string, prov config.LLMProviderConfig) agentport.ModelInfo {
	return contract.ResolveModelInfo(modelID, prov)
}
func (f *fakeExtendedCatalogBackend) ResolveModelInfoWithOverrides(modelID string, prov config.LLMProviderConfig, gw, go_ int) agentport.ModelInfo {
	return contract.ResolveModelInfoWithOverrides(modelID, prov, gw, go_)
}
func (f *fakeExtendedCatalogBackend) ResolveModelInfoFull(pid, modelID string, prov config.LLMProviderConfig, gw, gi, go_ int) agentport.ModelInfo {
	return contract.ResolveModelInfoFull(pid, modelID, prov, gw, gi, go_)
}
func (f *fakeExtendedCatalogBackend) KnownContextWindow(modelID string, prov config.LLMProviderConfig, gw int) int {
	return contract.KnownContextWindow(modelID, prov, gw)
}
func (f *fakeExtendedCatalogBackend) KnownContextWindowFull(pid, modelID string, prov config.LLMProviderConfig, gw, gi int) int {
	return contract.KnownContextWindowFull(pid, modelID, prov, gw, gi)
}
func (f *fakeExtendedCatalogBackend) DiscoverWorkspaceMCP(context.Context, workspace.Backend, string, bool) []config.DiscoveredMCPServer {
	return nil
}
func (f *fakeExtendedCatalogBackend) ValidateProvider(string, config.LLMProviderConfig, string, string) error {
	return nil
}

func TestWorkbenchProviderFetchDraftMetadataAndClearLimits(t *testing.T) {
	cfgDir := t.TempDir()
	wsDir := t.TempDir()
	cfg := config.Default()
	cfg.FilePath = filepath.Join(cfgDir, "config.json")
	cfg.NativeAgent.DefaultProvider = "openai"
	cfg.NativeAgent.DefaultModel = "gpt-5.4"
	cfg.NativeAgent.Providers = map[string]config.LLMProviderConfig{
		"openai": {
			Kind:            "openai-responses",
			Name:            "OpenAI",
			BaseURL:         "https://api.openai.com/v1",
			APIKeyEnv:       "OPENAI_API_KEY",
			ContextWindow:   500000,
			MaxInputTokens:  400000,
			MaxOutputTokens: 64000,
			Headers:         map[string]string{"X-Custom-Secret": "top-secret"},
			Models:          []config.ModelConfig{{ID: "gpt-5.4", Name: "GPT-5.4"}},
		},
		"header-auth": {
			Kind:    "openai-chat",
			Name:    "Header Auth Proxy",
			BaseURL: "https://proxy.corp.example/v1",
			Headers: map[string]string{"Authorization": "Bearer corp-token"},
		},
		"ollama": {
			Kind:    "openai-chat",
			Name:    "Ollama",
			BaseURL: "http://127.0.0.1:11434/v1",
			Models:  []config.ModelConfig{{ID: "qwen3:latest", Name: "Qwen3"}},
		},
	}
	cfg.AgentSecrets = map[string]string{"openai": "sk-saved-openai"}

	tr := true
	fb := &fakeExtendedCatalogBackend{
		fetchOutcome: agentport.FetchModelsOutcome{
			LatencyMs:    37,
			EnrichedFrom: "provider+models.dev",
			Models: []agentport.RemoteModel{
				{
					ID:                 "gpt-5.4",
					DisplayName:        "GPT-5.4",
					ContextWindow:      1050000,
					MaxInputTokens:     922000,
					MaxOutputTokens:    128000,
					InputPricePerMTok:  2.5,
					OutputPricePerMTok: 15.0,
					SupportsThinking:   &tr,
					MetadataSource:     "provider+models.dev",
				},
			},
		},
	}

	wm := core.NewWorkspaceManager(core.ManagerOptions{
		Root:         wsDir,
		Config:       cfg,
		AgentBackend: fb,
	})
	t.Cleanup(func() { wm.Close() })

	svc := NewWorkbenchDomainService(wm)
	ctx := context.Background()

	// 1. WorkbenchGetConfig reports IsLocal / NeedsAPIKey and effective limits.
	snap, err := svc.WorkbenchGetConfig(ctx)
	if err != nil {
		t.Fatalf("WorkbenchGetConfig: %v", err)
	}
	provByID := map[string]appport.ProviderSummary{}
	for _, p := range snap.Providers {
		provByID[p.ID] = p
	}
	if !provByID["ollama"].IsLocal || provByID["ollama"].NeedsAPIKey {
		t.Fatalf("expected ollama IsLocal=true NeedsAPIKey=false, got %+v", provByID["ollama"])
	}
	if provByID["header-auth"].IsLocal || provByID["header-auth"].NeedsAPIKey {
		t.Fatalf("expected header-auth NeedsAPIKey=false, got %+v", provByID["header-auth"])
	}
	if provByID["openai"].IsLocal || !provByID["openai"].NeedsAPIKey || provByID["openai"].MaxInputTokens != 400000 {
		t.Fatalf("unexpected openai summary: %+v", provByID["openai"])
	}
	var foundGPT54 appport.ModelSummary
	for _, m := range snap.Models {
		if m.ProviderID == "openai" && m.ModelID == "gpt-5.4" {
			foundGPT54 = m
		}
	}
	if foundGPT54.EffectiveContextWindow != 500000 || foundGPT54.EffectiveMaxInputTokens != 400000 || foundGPT54.EffectiveMaxOutputTokens != 64000 {
		t.Fatalf("unexpected effective limits on gpt-5.4: %+v", foundGPT54)
	}

	// 2. WorkbenchFetchProviderModels preserves MaxOutputTokens + MaxInputTokens + LatencyMs.
	res, err := svc.WorkbenchFetchProviderModels(ctx, "openai")
	if err != nil {
		t.Fatalf("WorkbenchFetchProviderModels: %v", err)
	}
	if len(res.Models) != 1 || res.Models[0].MaxOutputTokens != 128000 || res.Models[0].MaxInputTokens != 922000 || res.LatencyMs != 37 || res.EnrichedFrom != "provider+models.dev" {
		t.Fatalf("WorkbenchFetchProviderModels dropped metadata: %+v", res)
	}

	// 3. Draft fetch for existing provider reuses stored secret & redacted headers when omitted.
	_, err = svc.WorkbenchFetchProviderModelsWithOptions(ctx, appport.FetchModelsRequest{
		Draft: &appport.ProviderUpsertRequest{
			ID:         "openai",
			Kind:       "openai-responses",
			BaseURL:    "https://api.openai.com/v2",
			Headers:    map[string]string{"X-Custom-Secret": redactedHeaderValue},
			HeadersSet: true,
		},
		ForceRefreshMetadata: true,
	})
	if err != nil {
		t.Fatalf("draft fetch failed: %v", err)
	}
	if fb.lastAPIKey != "sk-saved-openai" || fb.lastCfg.BaseURL != "https://api.openai.com/v2" || fb.lastCfg.Headers["X-Custom-Secret"] != "top-secret" || !fb.lastOpts.ForceRefreshMetadata {
		t.Fatalf("draft probe resolution mismatch: key=%q cfg=%+v opts=%+v", fb.lastAPIKey, fb.lastCfg, fb.lastOpts)
	}

	for _, draft := range []appport.ProviderUpsertRequest{
		{ID: "openai", BaseURL: "https://proxy.example.com/v1"},
		{ID: "openai", BaseURL: "http://api.openai.com/v1", APIKey: "new-key", Headers: map[string]string{"X-Custom-Secret": redactedHeaderValue}},
	} {
		if _, err := svc.WorkbenchFetchProviderModelsWithOptions(ctx, appport.FetchModelsRequest{Draft: &draft}); !appport.IsCode(err, appport.CodeInvalidArgument) {
			t.Fatalf("cross-origin reuse not blocked: %v", err)
		}
		if _, err := svc.WorkbenchUpsertProvider(ctx, draft); !appport.IsCode(err, appport.CodeInvalidArgument) {
			t.Fatalf("cross-origin save not blocked: %v", err)
		}
	}
	// 4. LookupModelMetadata returns catalog limits.
	meta, err := svc.WorkbenchLookupModelMetadata(ctx, appport.ModelMetadataLookupRequest{ProviderID: "openai", ModelID: "gpt-5.2"})
	if err != nil || meta.ContextWindow != 400000 || meta.MaxInputTokens != 272000 || meta.MaxOutputTokens != 128000 {
		t.Fatalf("WorkbenchLookupModelMetadata = (%+v, %v)", meta, err)
	}

	// 5. Full WorkbenchUpsertProvider clears ContextWindow/MaxInputTokens/MaxOutputTokens to 0 and refreshes existing models.
	snap2, err := svc.WorkbenchUpsertProvider(ctx, appport.ProviderUpsertRequest{
		ID:                    "openai",
		Name:                  "OpenAI",
		Kind:                  "openai-responses",
		BaseURL:               "https://api.openai.com/v1",
		ContextWindow:         0,
		MaxInputTokens:        0,
		MaxOutputTokens:       0,
		Models:                res.Models,
		RefreshExistingModels: true,
	})
	if err != nil {
		t.Fatalf("WorkbenchUpsertProvider: %v", err)
	}
	for _, p := range snap2.Providers {
		if p.ID == "openai" && (p.ContextWindow != 0 || p.MaxInputTokens != 0 || p.MaxOutputTokens != 0) {
			t.Fatalf("expected cleared provider limits, got %+v", p)
		}
	}
	for _, m := range snap2.Models {
		if m.ProviderID == "openai" && m.ModelID == "gpt-5.4" {
			if m.ContextWindow != 1050000 || m.MaxInputTokens != 922000 || m.MaxOutputTokens != 128000 {
				t.Fatalf("expected RefreshExistingModels to populate model limits, got %+v", m)
			}
		}
	}

	// 6. MutateEcosystem upsert_model with LimitsSet + set_agent_pref max_input_tokens.
	eco, err := svc.WorkbenchMutateEcosystem(ctx, appport.EcosystemMutationRequest{
		Op:              "upsert_model",
		Key:             "openai",
		Value:           "gpt-5.4",
		Secondary:       "GPT-5.4 Custom",
		Tertiary:        "on",
		ContextWindow:   800000,
		MaxInputTokens:  600000,
		MaxOutputTokens: 64000,
		LimitsSet:       true,
	})
	if err != nil {
		t.Fatalf("upsert_model: %v", err)
	}
	eco, err = svc.WorkbenchMutateEcosystem(ctx, appport.EcosystemMutationRequest{
		Op:    "set_agent_pref",
		Key:   "max_input_tokens",
		Value: "300000",
	})
	if err != nil || eco.MaxInputTokensOverride != 300000 {
		t.Fatalf("set_agent_pref max_input_tokens = (%+v, %v)", eco, err)
	}
}

func TestMergeRemoteModelsRespectsManualLimits(t *testing.T) {
	existing := []config.ModelConfig{{ID: "manual", ContextWindow: 32000, InputPricePerMTok: 3}, {ID: "input", MaxInputTokens: 64000}}
	remote := []appport.RemoteModelInfo{{ID: "manual", ContextWindow: 128000, MaxInputTokens: 96000, InputPricePerMTok: 1}, {ID: "input", ContextWindow: 32000}}
	got := mergeProviderRemoteModels(existing, remote, false)
	if got[0].ContextWindow != 32000 || got[0].MaxInputTokens != 32000 || got[0].InputPricePerMTok != 3 || got[1].ContextWindow != 0 || got[1].MaxInputTokens != 64000 {
		t.Fatalf("add changed manual settings: %+v", got)
	}
	got = mergeProviderRemoteModels(got, remote, true)
	if got[0].MaxInputTokens != 96000 || got[0].InputPricePerMTok != 1 || got[1].MaxInputTokens != 32000 {
		t.Fatalf("sync produced invalid limits: %+v", got)
	}
}

func TestWorkbenchUpsertProviderRemoveModelIDsAndDefaultReconcile(t *testing.T) {
	cfgDir := t.TempDir()
	wsDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.json")
	cfg := config.Default()
	cfg.FilePath = cfgPath
	cfg.NativeAgent.DefaultProvider = "magpie"
	cfg.NativeAgent.DefaultModel = "model-a"
	cfg.NativeAgent.Providers = map[string]config.LLMProviderConfig{
		"magpie": {
			Name:    "Magpie",
			Kind:    "openai-chat",
			BaseURL: "https://magpie.example/v1",
			Models: []config.ModelConfig{
				{ID: "model-a", Name: "Model A", ContextWindow: 128000},
				{ID: "model-b", Name: "Model B", ContextWindow: 64000},
			},
		},
	}
	wm := core.NewWorkspaceManager(core.ManagerOptions{
		Root:         wsDir,
		Config:       cfg,
		AgentBackend: &fakeExtendedCatalogBackend{},
	})
	t.Cleanup(func() { wm.Close() })
	svc := NewWorkbenchDomainService(wm)
	ctx := context.Background()

	// Remove default model-a while simultaneously adding model-c via MergeOnly.
	snap, err := svc.WorkbenchUpsertProvider(ctx, appport.ProviderUpsertRequest{
		ID:             "magpie",
		MergeOnly:      true,
		RemoveModelIDs: []string{"model-a"},
		Models: []appport.RemoteModelInfo{
			{ID: "model-c", Name: "Model C", ContextWindow: 256000, MaxOutputTokens: 32000},
		},
	})
	if err != nil {
		t.Fatalf("WorkbenchUpsertProvider sync add/remove: %v", err)
	}
	if snap.DefaultProvider != "magpie" || snap.DefaultModel != "model-b" {
		t.Fatalf("expected default reconciled to magpie/model-b, got %s/%s", snap.DefaultProvider, snap.DefaultModel)
	}
	gotIDs := make(map[string]appport.ModelSummary)
	for _, m := range snap.Models {
		if m.ProviderID == "magpie" {
			gotIDs[m.ModelID] = m
		}
	}
	if _, stillHasA := gotIDs["model-a"]; stillHasA {
		t.Fatalf("expected model-a removed, got %+v", gotIDs)
	}
	if gotIDs["model-c"].ContextWindow != 256000 || gotIDs["model-c"].MaxOutputTokens != 32000 {
		t.Fatalf("expected model-c added with limits, got %+v", gotIDs["model-c"])
	}
	if gotIDs["model-b"].ContextWindow != 64000 {
		t.Fatalf("expected untouched model-b preserved, got %+v", gotIDs["model-b"])
	}

	// Overlapping RemoveModelIDs and Models must be rejected rather than silently wiping settings.
	if _, err := svc.WorkbenchUpsertProvider(ctx, appport.ProviderUpsertRequest{
		ID:             "magpie",
		MergeOnly:      true,
		RemoveModelIDs: []string{"MODEL-B"},
		Models:         []appport.RemoteModelInfo{{ID: "model-b", Name: "Clobbered"}},
	}); err == nil {
		t.Fatalf("expected error when same model ID appears in both RemoveModelIDs and Models")
	}

	// Disabling the current default model via upsert_model reconciles DefaultModel to remaining enabled model.
	if _, err := svc.WorkbenchMutateEcosystem(ctx, appport.EcosystemMutationRequest{
		Op:        "upsert_model",
		Key:       "magpie",
		Value:     "model-b",
		Secondary: "Model B",
		BoolVal:   true,
	}); err != nil {
		t.Fatalf("WorkbenchMutateEcosystem upsert_model disable: %v", err)
	}
	snap2, err := svc.WorkbenchGetConfig(ctx)
	if err != nil {
		t.Fatalf("WorkbenchGetConfig after disable: %v", err)
	}
	if snap2.DefaultProvider != "magpie" || snap2.DefaultModel != "model-c" {
		t.Fatalf("expected default reconciled to magpie/model-c after disabling model-b, got %s/%s", snap2.DefaultProvider, snap2.DefaultModel)
	}
}
