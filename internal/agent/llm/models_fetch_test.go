package llm

import (
	"context"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/config"
)

func newMockHTTPClient(h http.HandlerFunc) *http.Client {
	return &http.Client{
		Transport: roundTripFunc(func(req *http.Request) (*http.Response, error) {
			rec := httptest.NewRecorder()
			h(rec, req)
			res := rec.Result()
			if res.Body == nil {
				res.Body = io.NopCloser(strings.NewReader(""))
			}
			return res, nil
		}),
	}
}

func installFetchMock(t *testing.T, h http.HandlerFunc) {
	t.Helper()
	prev := fetchModelsTestClient
	fetchModelsTestClient = newMockHTTPClient(h)
	t.Cleanup(func() { fetchModelsTestClient = prev })
}

func TestFetchModelsAnthropicPaginationAndLimits(t *testing.T) {
	t.Cleanup(resetModelsDevForTests)

	var pages atomic.Int32
	installFetchMock(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		if r.Header.Get("x-api-key") != "sk-ant-test" {
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		after := r.URL.Query().Get("after_id")
		pages.Add(1)
		if after == "" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"data": []map[string]any{
					{
						"id":               "claude-sonnet-4-6",
						"display_name":     "Claude Sonnet 4.6",
						"max_input_tokens": 1000000,
						"max_tokens":       64000,
						"capabilities": map[string]any{
							"thinking": map[string]any{"supported": true},
						},
					},
				},
				"has_more": true,
				"last_id":  "claude-sonnet-4-6",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{
					"id":               "claude-custom-x",
					"display_name":     "Claude Custom X",
					"max_input_tokens": 500000,
					"max_tokens":       32000,
				},
			},
			"has_more": false,
			"last_id":  "claude-custom-x",
		})
	})

	out, err := FetchModelsWithOptions(context.Background(), "anthropic", config.LLMProviderConfig{
		Kind:    "anthropic",
		BaseURL: "https://api.anthropic.com",
	}, "sk-ant-test", "", FetchModelsOptions{SkipExternalMetadata: true})
	if err != nil {
		t.Fatalf("FetchModelsWithOptions: %v", err)
	}
	if pages.Load() != 2 {
		t.Fatalf("expected 2 paginated requests, got %d", pages.Load())
	}
	if len(out.Models) != 2 {
		t.Fatalf("expected 2 models, got %d: %+v", len(out.Models), out.Models)
	}
	byID := map[string]RemoteModel{}
	for _, m := range out.Models {
		byID[m.ID] = m
	}
	sonnet := byID["claude-sonnet-4-6"]
	if sonnet.ContextWindow != 1000000 || sonnet.MaxInputTokens != 1000000 || sonnet.MaxOutputTokens != 64000 {
		t.Fatalf("unexpected sonnet limits: %+v", sonnet)
	}
	if sonnet.SupportsThinking == nil || !*sonnet.SupportsThinking {
		t.Fatalf("expected sonnet SupportsThinking=true, got %+v", sonnet.SupportsThinking)
	}
	custom := byID["claude-custom-x"]
	if custom.ContextWindow != 500000 || custom.MaxInputTokens != 500000 || custom.MaxOutputTokens != 32000 {
		t.Fatalf("unexpected custom limits: %+v", custom)
	}
}

func TestFetchModelsGeminiPaginationAnd2MiBWindow(t *testing.T) {
	t.Cleanup(resetModelsDevForTests)

	installFetchMock(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1beta/models" {
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		tok := r.URL.Query().Get("pageToken")
		if tok == "" {
			_ = json.NewEncoder(w).Encode(map[string]any{
				"models": []map[string]any{
					{
						"name":                       "models/gemini-2.5-ultra-2m",
						"displayName":                "Gemini 2.5 Ultra 2M",
						"inputTokenLimit":            2097152,
						"outputTokenLimit":           65536,
						"thinking":                   true,
						"supportedGenerationMethods": []string{"generateContent"},
					},
					{
						"name":                       "models/embedding-001",
						"displayName":                "Embedding",
						"inputTokenLimit":            2048,
						"supportedGenerationMethods": []string{"embedContent"},
					},
				},
				"nextPageToken": "page-2",
			})
			return
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"models": []map[string]any{
				{
					"name":                       "models/gemini-2.5-flash",
					"displayName":                "Gemini 2.5 Flash",
					"inputTokenLimit":            1048576,
					"outputTokenLimit":           65536,
					"supportedGenerationMethods": []string{"generateContent"},
				},
			},
		})
	})

	out, err := FetchModelsWithOptions(context.Background(), "gemini", config.LLMProviderConfig{
		Kind:    "gemini",
		BaseURL: "https://generativelanguage.googleapis.com/v1beta",
	}, "AIza-test", "", FetchModelsOptions{SkipExternalMetadata: true})
	if err != nil {
		t.Fatalf("FetchModelsWithOptions: %v", err)
	}
	if len(out.Models) != 2 {
		t.Fatalf("expected 2 generateContent models, got %d: %+v", len(out.Models), out.Models)
	}
	byID := map[string]RemoteModel{}
	for _, m := range out.Models {
		byID[m.ID] = m
	}
	ultra := byID["gemini-2.5-ultra-2m"]
	if ultra.ContextWindow != 2097152 || ultra.MaxInputTokens != 2097152 || ultra.MaxOutputTokens != 65536 {
		t.Fatalf("expected 2MiB Gemini limits without 2M truncation, got %+v", ultra)
	}
	if ultra.SupportsThinking == nil || !*ultra.SupportsThinking {
		t.Fatalf("expected Gemini thinking=true, got %+v", ultra.SupportsThinking)
	}
}

func TestFetchModelsOpenRouterPricingAndExtendedFields(t *testing.T) {
	t.Cleanup(resetModelsDevForTests)

	installFetchMock(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{
					"id":             "anthropic/claude-custom-or",
					"name":           "Claude Custom OR",
					"context_length": 200000,
					"top_provider": map[string]any{
						"context_length":        200000,
						"max_input_tokens":      180000,
						"max_completion_tokens": 64000,
					},
					"pricing": map[string]any{
						"prompt":            "0.000003",
						"completion":        "0.000015",
						"input_cache_read":  "0.0000003",
						"input_cache_write": "0.00000375",
					},
					"supported_parameters": []string{"reasoning", "tools"},
				},
			},
		})
	})

	out, err := FetchModelsWithOptions(context.Background(), "openrouter", config.LLMProviderConfig{
		Kind:    "openai-chat",
		BaseURL: "https://openrouter.ai/api/v1",
	}, "sk-or-test", "", FetchModelsOptions{SkipExternalMetadata: true})
	if err != nil {
		t.Fatalf("FetchModelsWithOptions: %v", err)
	}
	if len(out.Models) != 1 {
		t.Fatalf("expected 1 model, got %d", len(out.Models))
	}
	m := out.Models[0]
	if m.ContextWindow != 200000 || m.MaxInputTokens != 180000 || m.MaxOutputTokens != 64000 {
		t.Fatalf("unexpected OpenRouter limits: %+v", m)
	}
	if math.Abs(m.InputPricePerMTok-3.0) > 1e-6 || math.Abs(m.OutputPricePerMTok-15.0) > 1e-6 {
		t.Fatalf("unexpected OpenRouter prices: in=%v out=%v", m.InputPricePerMTok, m.OutputPricePerMTok)
	}
	if m.SupportsThinking == nil || !*m.SupportsThinking || m.SupportsTools == nil || !*m.SupportsTools {
		t.Fatalf("expected reasoning & tools true, got think=%v tools=%v", m.SupportsThinking, m.SupportsTools)
	}
}

func TestFetchModelsLocalProbesOllamaLMStudioLiteLLM(t *testing.T) {
	t.Cleanup(resetModelsDevForTests)

	t.Run("ollama", func(t *testing.T) {
		installFetchMock(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1/models":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": []map[string]any{
						{"id": "qwen3-local:latest"},
						{"id": "custom-numctx:latest"},
					},
				})
			case "/api/show":
				var req struct {
					Name string `json:"name"`
				}
				_ = json.NewDecoder(r.Body).Decode(&req)
				if req.Name == "custom-numctx:latest" {
					_ = json.NewEncoder(w).Encode(map[string]any{
						"parameters": "temperature 0.7\nnum_ctx 32768\n",
						"model_info": map[string]any{"llama.context_length": 131072},
					})
					return
				}
				_ = json.NewEncoder(w).Encode(map[string]any{
					"model_info":   map[string]any{"qwen3.context_length": 131072},
					"capabilities": []string{"thinking", "tools"},
				})
			default:
				http.NotFound(w, r)
			}
		})

		out, err := FetchModelsWithOptions(context.Background(), "ollama", config.LLMProviderConfig{
			Kind:    "openai-chat",
			BaseURL: "http://127.0.0.1:11434/v1",
		}, "", "", FetchModelsOptions{SkipExternalMetadata: true})
		if err != nil {
			t.Fatalf("ollama fetch: %v", err)
		}
		byID := map[string]RemoteModel{}
		for _, m := range out.Models {
			byID[m.ID] = m
		}
		if got := byID["custom-numctx:latest"]; got.ContextWindow != 32768 || got.MaxInputTokens != 32768 {
			t.Fatalf("expected num_ctx 32768 precedence, got %+v", got)
		}
		if got := byID["qwen3-local:latest"]; got.ContextWindow != 131072 || got.SupportsThinking == nil || !*got.SupportsThinking || got.SupportsTools == nil || !*got.SupportsTools {
			t.Fatalf("expected ollama model_info + capabilities, got %+v", got)
		}
	})

	t.Run("lmstudio", func(t *testing.T) {
		installFetchMock(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1/models":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": []map[string]any{
						{"id": "loaded-model"},
						{"id": "unloaded-model"},
					},
				})
			case "/api/v0/models":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": []map[string]any{
						{"id": "loaded-model", "loaded_context_length": 16384, "max_context_length": 131072, "capabilities": []string{"tool_use"}},
						{"id": "unloaded-model", "loaded_context_length": 0, "max_context_length": 65536},
					},
				})
			default:
				http.NotFound(w, r)
			}
		})

		out, err := FetchModelsWithOptions(context.Background(), "lmstudio", config.LLMProviderConfig{
			Kind:    "openai-chat",
			BaseURL: "http://127.0.0.1:1234/v1",
		}, "", "", FetchModelsOptions{SkipExternalMetadata: true})
		if err != nil {
			t.Fatalf("lmstudio fetch: %v", err)
		}
		byID := map[string]RemoteModel{}
		for _, m := range out.Models {
			byID[m.ID] = m
		}
		if got := byID["loaded-model"]; got.ContextWindow != 16384 || got.SupportsTools == nil || !*got.SupportsTools {
			t.Fatalf("expected loaded_context_length 16384 + tools, got %+v", got)
		}
		if got := byID["unloaded-model"]; got.ContextWindow != 65536 {
			t.Fatalf("expected max_context_length 65536, got %+v", got)
		}
	})

	t.Run("litellm", func(t *testing.T) {
		installFetchMock(t, func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "application/json")
			switch r.URL.Path {
			case "/v1/models":
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": []map[string]any{{"id": "corp-router-model"}},
				})
			case "/model/info":
				tr := true
				_ = json.NewEncoder(w).Encode(map[string]any{
					"data": []map[string]any{
						{
							"model_name": "corp-router-model",
							"model_info": map[string]any{
								"max_input_tokens":      256000,
								"max_output_tokens":     32768,
								"input_cost_per_token":  0.000002,
								"output_cost_per_token": 0.000008,
								"supports_reasoning":    tr,
							},
						},
					},
				})
			default:
				http.NotFound(w, r)
			}
		})

		out, err := FetchModelsWithOptions(context.Background(), "corp-gateway", config.LLMProviderConfig{
			Kind:    "openai-chat",
			BaseURL: "https://gateway.example.com/v1",
		}, "sk-test", "", FetchModelsOptions{SkipExternalMetadata: true})
		if err != nil {
			t.Fatalf("litellm fetch: %v", err)
		}
		if len(out.Models) != 1 {
			t.Fatalf("expected 1 model, got %d", len(out.Models))
		}
		m := out.Models[0]
		if m.ContextWindow != 256000 || m.MaxInputTokens != 256000 || m.MaxOutputTokens != 32768 {
			t.Fatalf("unexpected litellm limits: %+v", m)
		}
		if math.Abs(m.InputPricePerMTok-2.0) > 1e-6 || math.Abs(m.OutputPricePerMTok-8.0) > 1e-6 {
			t.Fatalf("unexpected litellm pricing: %+v", m)
		}
	})
}

func TestModelsDevCacheETagPrecedenceAndOfflineFallback(t *testing.T) {
	t.Cleanup(resetModelsDevForTests)

	var hits atomic.Int32
	var sawETag atomic.Bool
	var failServer atomic.Bool
	modelsDevHandler := func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		if failServer.Load() {
			http.Error(w, "upstream down", http.StatusInternalServerError)
			return
		}
		if r.Header.Get("If-None-Match") == `"v1-etag"` {
			sawETag.Store(true)
			w.WriteHeader(http.StatusNotModified)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("ETag", `"v1-etag"`)
		_ = json.NewEncoder(w).Encode(map[string]any{
			"openai": map[string]any{
				"id": "openai",
				"models": map[string]any{
					"future-x1": map[string]any{
						"id":        "future-x1",
						"name":      "Future X1",
						"reasoning": true,
						"tool_call": true,
						"limit": map[string]any{
							"context": 600000,
							"input":   500000,
							"output":  96000,
						},
						"cost": map[string]any{
							"input":  2.0,
							"output": 10.0,
						},
					},
					"provider-wins": map[string]any{
						"id": "provider-wins",
						"limit": map[string]any{
							"context": 100000,
							"input":   80000,
							"output":  16000,
						},
					},
				},
			},
		})
	}

	installFetchMock(t, func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"data": []map[string]any{
				{"id": "future-x1"},
				{"id": "provider-wins", "context_length": 300000, "max_input_tokens": 250000},
				{"id": "gpt-5.4"},
			},
		})
	})

	cfgDir := t.TempDir()
	modelsDevURLOverride = "https://models.dev.mock/api.json"
	modelsDevHTTPClient = newMockHTTPClient(modelsDevHandler)

	provCfg := config.LLMProviderConfig{Kind: "openai-chat", BaseURL: "https://api.openai.com/v1"}
	out, err := FetchModelsWithOptions(context.Background(), "openai", provCfg, "sk-test", "", FetchModelsOptions{
		ConfigDir: cfgDir,
	})
	if err != nil {
		t.Fatalf("FetchModelsWithOptions: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected 1 models.dev fetch, got %d", hits.Load())
	}

	byID := map[string]RemoteModel{}
	for _, m := range out.Models {
		byID[m.ID] = m
	}
	if m := byID["future-x1"]; m.ContextWindow != 600000 || m.MaxInputTokens != 500000 || m.MaxOutputTokens != 96000 || m.MetadataSource != "models.dev" {
		t.Fatalf("Tier 2 models.dev enrichment mismatch: %+v", m)
	}
	if m := byID["provider-wins"]; m.ContextWindow != 300000 || m.MaxInputTokens != 250000 || m.MaxOutputTokens != 16000 {
		t.Fatalf("Tier 1 > Tier 2 precedence mismatch: %+v", m)
	}
	if m := byID["gpt-5.4"]; m.ContextWindow != 1050000 || m.MaxInputTokens != 922000 || m.MaxOutputTokens != 128000 || m.MetadataSource != "catalog" {
		t.Fatalf("Tier 3 catalog fallback mismatch: %+v", m)
	}

	// Second call within 24h TTL must reuse cache (zero extra HTTP hits).
	if _, err := FetchModelsWithOptions(context.Background(), "openai", provCfg, "sk-test", "", FetchModelsOptions{ConfigDir: cfgDir}); err != nil {
		t.Fatalf("cached fetch: %v", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("expected disk/memory cache hit without extra request, got %d hits", hits.Load())
	}

	// Simulate fresh process warming disk cache with network disabled: ResolveModelInfoFull must find future-x1.
	resetModelsDevForTests()
	modelsDevURLOverride = "off"
	WarmModelsDevCache(cfgDir)
	resolved := ResolveModelInfoFull("openai", "future-x1", provCfg, 0, 0, 0)
	if resolved.ContextWindow != 600000 || resolved.MaxInputTokens != 500000 || resolved.MaxOutputTokens != 96000 {
		t.Fatalf("WarmModelsDevCache ResolveModelInfoFull mismatch: %+v", resolved)
	}

	// Age disk cache beyond 24h and verify ETag 304 revalidation.
	cachePath := filepath.Join(cfgDir, "cache", "models-dev.json")
	raw, err := os.ReadFile(cachePath)
	if err != nil {
		t.Fatalf("read cache file: %v", err)
	}
	var disk modelsDevDiskCache
	if err := json.Unmarshal(raw, &disk); err != nil {
		t.Fatalf("unmarshal cache file: %v", err)
	}
	disk.FetchedAt = time.Now().Add(-48 * time.Hour)
	enc, _ := json.Marshal(&disk)
	if err := os.WriteFile(cachePath, enc, 0o600); err != nil {
		t.Fatalf("rewrite aged cache: %v", err)
	}
	resetModelsDevForTests()
	modelsDevURLOverride = "https://models.dev.mock/api.json"
	modelsDevHTTPClient = newMockHTTPClient(modelsDevHandler)
	WarmModelsDevCache(cfgDir)
	if cat := ensureModelsDevCatalog(context.Background(), cfgDir, false); cat == nil {
		t.Fatal("expected catalog after 304 revalidation")
	}
	if _, fresh := readModelsDevDiskCache(cachePath); fresh == nil || time.Since(fresh.FetchedAt) > time.Minute {
		t.Fatal("304 did not renew the warm disk cache")
	}
	if !sawETag.Load() {
		t.Fatal("expected If-None-Match ETag header on stale cache revalidation")
	}

	// Single-model lookup checks recent fetch -> models.dev -> catalog.
	single := LookupSingleModelMetadata(context.Background(), "openai", provCfg, "future-x1", cfgDir, false)
	if single.ContextWindow != 600000 || single.MaxInputTokens != 500000 {
		t.Fatalf("LookupSingleModelMetadata mismatch: %+v", single)
	}

	// Server failure silently falls back to Tier 3 catalog without failing fetch.
	resetModelsDevForTests()
	failServer.Store(true)
	modelsDevURLOverride = "https://models.dev.mock/api.json"
	modelsDevHTTPClient = newMockHTTPClient(modelsDevHandler)
	outFallback, err := FetchModelsWithOptions(context.Background(), "openai", provCfg, "sk-test", "", FetchModelsOptions{
		ConfigDir: t.TempDir(),
	})
	if err != nil {
		t.Fatalf("FetchModelsWithOptions should not fail when models.dev returns 500: %v", err)
	}
	foundGPT54 := false
	for _, m := range outFallback.Models {
		if m.ID == "gpt-5.4" && m.MaxInputTokens == 922000 {
			foundGPT54 = true
		}
	}
	if !foundGPT54 {
		t.Fatalf("expected silent fallback to catalog on models.dev 500, got %+v", outFallback.Models)
	}
}

func TestFetchRefreshMetadataKeepsOnlyProviderLimits(t *testing.T) {
	resetModelsDevForTests()
	t.Cleanup(resetModelsDevForTests)
	installFetchMock(t, func(w http.ResponseWriter, r *http.Request) {
		io.WriteString(w, `{"data":[{"id":"gpt-5.4","context_length":32000},{"id":"refresh-test"}]}`)
	})
	modelsDevURLOverride = "https://models.dev.mock/api.json"
	limit := 100000
	modelsDevHTTPClient = newMockHTTPClient(func(w http.ResponseWriter, r *http.Request) {
		json.NewEncoder(w).Encode(map[string]any{"openai": map[string]any{"models": map[string]any{"refresh-test": map[string]any{"limit": map[string]int{"context": limit}}}}})
	})
	cfg := config.LLMProviderConfig{Kind: "openai-chat", BaseURL: "https://api.openai.com/v1"}
	dir := t.TempDir()
	out, err := FetchModelsWithOptions(context.Background(), "openai", cfg, "fake", "", FetchModelsOptions{ConfigDir: dir})
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]RemoteModel{}
	for _, m := range out.Models {
		got[m.ID] = m
	}
	if got["gpt-5.4"].MaxInputTokens != 32000 || got["refresh-test"].ContextWindow != limit {
		t.Fatalf("unexpected limits: %+v", got)
	}
	limit = 200000
	if m := LookupSingleModelMetadata(context.Background(), "openai", cfg, "refresh-test", dir, true); m.ContextWindow != limit {
		t.Fatalf("stale metadata: %+v", m)
	}
}

func TestFetchRejectsCrossOriginRedirect(t *testing.T) {
	installFetchMock(t, func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Host != "api.openai.com" {
			t.Fatal("followed cross-origin redirect")
		}
		w.Header().Set("Location", "https://other.example/models")
		w.WriteHeader(http.StatusFound)
	})
	cfg := config.LLMProviderConfig{Kind: "openai-chat", BaseURL: "https://api.openai.com/v1"}
	if _, err := FetchModelsWithOptions(context.Background(), "openai", cfg, "fake", "", FetchModelsOptions{SkipExternalMetadata: true}); err == nil {
		t.Fatal("redirect should fail")
	}
}

func TestModelsDevCapabilityPrecedence(t *testing.T) {
	resetModelsDevForTests()
	t.Cleanup(resetModelsDevForTests)
	var providers map[string]modelsDevProvider
	if err := json.Unmarshal([]byte(`{"openai":{"models":{"gpt-5.2":{"tool_call":false,"reasoning":false},"missing-flag":{"limit":{"context":32000}}}}}`), &providers); err != nil {
		t.Fatal(err)
	}
	modelsDevLastPath = modelsDevCachePath("")
	publishModelsDevCatalog(buildModelsDevCatalog(providers, time.Now(), ""))
	modelsDevURLOverride = "off"
	cfg := config.LLMProviderConfig{Kind: "openai-chat", BaseURL: "https://api.openai.com/v1"}
	m := LookupSingleModelMetadata(context.Background(), "openai", cfg, "gpt-5.2", "", false)
	if m.SupportsTools == nil || *m.SupportsTools || m.SupportsThinking == nil || *m.SupportsThinking {
		t.Fatalf("explicit false lost: %+v", m)
	}
	info := ResolveModelInfoFull("openai", "gpt-5.2", cfg, 0, 0, 0)
	if info.SupportsTools || info.SupportsThinking {
		t.Fatalf("runtime lost disabled capabilities: %+v", info)
	}
	unknown := LookupSingleModelMetadata(context.Background(), "openai", cfg, "missing-flag", "", false)
	if unknown.SupportsTools != nil || unknown.SupportsThinking != nil {
		t.Fatalf("invented capabilities: %+v", unknown)
	}
}
