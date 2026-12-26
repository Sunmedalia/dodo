package llm

import (
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/agent/contract"
	"dodo/internal/atomicfile"
	"dodo/internal/config"
)

const (
	defaultModelsDevURL = "https://models.dev/api.json"
	modelsDevCacheTTL   = 24 * time.Hour
	modelsDevTimeout    = 5 * time.Second
	maxModelsDevBytes   = 12 * 1024 * 1024
)

type modelsDevDiskCache struct {
	FetchedAt time.Time                    `json:"fetchedAt"`
	ETag      string                       `json:"etag,omitempty"`
	Providers map[string]modelsDevProvider `json:"providers"`
}

type modelsDevProvider struct {
	ID     string                    `json:"id"`
	Name   string                    `json:"name"`
	API    string                    `json:"api"`
	Models map[string]modelsDevModel `json:"models"`
}

type modelsDevModel struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Reasoning *bool  `json:"reasoning"`
	ToolCall  *bool  `json:"tool_call"`
	Limit     *struct {
		Context int `json:"context"`
		Input   int `json:"input"`
		Output  int `json:"output"`
	} `json:"limit"`
	Cost *struct {
		Input      float64 `json:"input"`
		Output     float64 `json:"output"`
		CacheRead  float64 `json:"cache_read"`
		CacheWrite float64 `json:"cache_write"`
	} `json:"cost"`
	Capabilities *struct {
		Reasoning *struct {
			Supported bool `json:"supported"`
		} `json:"reasoning"`
		Tools *struct {
			Supported bool `json:"supported"`
		} `json:"tools"`
	} `json:"capabilities"`
}

type modelsDevEntry struct {
	DisplayName string
	Info        contract.ModelInfo
}

type modelsDevCatalog struct {
	fetchedAt  time.Time
	etag       string
	byProvider map[string]map[string]modelsDevEntry // providerID -> lower(id) -> entry
	byExact    map[string]modelsDevEntry            // lower(id) -> entry (canonical priority)
	byNorm     map[string]modelsDevEntry            // normalized(id) -> entry
}

var (
	modelsDevMu          sync.Mutex
	modelsDevMem         atomic.Pointer[modelsDevCatalog]
	modelsDevLastPath    string
	modelsDevHTTPClient  *http.Client // optional override for tests
	modelsDevURLOverride string       // optional override for tests
)

var canonicalModelsDevProviders = []string{
	"openai", "anthropic", "google", "deepseek", "xai",
	"alibaba", "moonshotai", "zhipuai", "minimax", "mistral",
	"groq", "openrouter", "togetherai", "fireworks-ai", "siliconflow",
}

func resolveModelsDevURL() (string, bool) {
	if u := strings.TrimSpace(modelsDevURLOverride); u != "" {
		if strings.EqualFold(u, "off") || strings.EqualFold(u, "none") {
			return "", false
		}
		return u, true
	}
	if env := strings.TrimSpace(os.Getenv("DODO_MODELS_DEV_URL")); env != "" {
		if strings.EqualFold(env, "off") || strings.EqualFold(env, "none") {
			return "", false
		}
		return env, true
	}
	// Never make live internet calls during `go test` unless a test explicitly
	// configures an override URL or custom HTTP client.
	if testing.Testing() && modelsDevHTTPClient == nil {
		return "", false
	}
	return defaultModelsDevURL, true
}

func modelsDevCachePath(configDir string) string {
	dir := strings.TrimSpace(configDir)
	if dir != "" {
		return filepath.Join(dir, "cache", "models-dev.json")
	}
	if cacheDir, err := os.UserCacheDir(); err == nil && strings.TrimSpace(cacheDir) != "" {
		return filepath.Join(cacheDir, "dodo", "models-dev.json")
	}
	return ""
}

func normalizeModelsDevKey(id string) string {
	norm := contract.NormalizeModelLookupID(id)
	if norm == "" {
		return ""
	}
	// Strip common trailing release date suffixes like -20250514 or -2025-04-14.
	norm = stripTrailingDateSuffix(norm)
	// Normalize version dots to hyphens for fuzzy equivalence (4.6 <-> 4-6).
	return strings.ReplaceAll(norm, ".", "-")
}

func stripTrailingDateSuffix(s string) string {
	// Match -YYYYMMDD (9 bytes) at end.
	if len(s) > 9 && s[len(s)-9] == '-' && isAllDigits(s[len(s)-8:]) {
		return s[:len(s)-9]
	}
	// Match -YYYY-MM-DD (11 bytes) at end.
	if len(s) > 11 && s[len(s)-11] == '-' && s[len(s)-6] == '-' && s[len(s)-3] == '-' &&
		isAllDigits(s[len(s)-10:len(s)-6]) && isAllDigits(s[len(s)-5:len(s)-3]) && isAllDigits(s[len(s)-2:]) {
		return s[:len(s)-11]
	}
	return s
}

func isAllDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func toModelsDevEntry(modelKey string, m modelsDevModel) (modelsDevEntry, bool) {
	id := strings.TrimSpace(m.ID)
	if id == "" {
		id = strings.TrimSpace(modelKey)
	}
	if id == "" {
		return modelsDevEntry{}, false
	}
	info := contract.ModelInfo{
		ID:             id,
		MetadataSource: "models.dev",
	}
	if m.Limit != nil {
		info.ContextWindow = clampReasonableContext(m.Limit.Context)
		info.MaxInputTokens = clampReasonableMaxInput(m.Limit.Input)
		info.MaxOutputTokens = clampReasonableMaxOut(m.Limit.Output)
		if info.ContextWindow == 0 && info.MaxInputTokens > 0 {
			info.ContextWindow = info.MaxInputTokens
		}
	}
	if m.Cost != nil {
		if m.Cost.Input > 0 {
			info.InputPricePerMTok = m.Cost.Input
		}
		if m.Cost.Output > 0 {
			info.OutputPricePerMTok = m.Cost.Output
		}
		if m.Cost.CacheRead > 0 {
			info.CacheReadPricePerMTok = m.Cost.CacheRead
		}
		if m.Cost.CacheWrite > 0 {
			info.CacheWritePricePerMTok = m.Cost.CacheWrite
		}
	}
	thinking, tools := m.Reasoning, m.ToolCall
	if m.Capabilities != nil {
		if m.Capabilities.Reasoning != nil {
			thinking = &m.Capabilities.Reasoning.Supported
		}
		if m.Capabilities.Tools != nil {
			tools = &m.Capabilities.Tools.Supported
		}
	}
	if thinking != nil {
		info.ThinkingKnown, info.SupportsThinking = true, *thinking
	}
	if tools != nil {
		info.ToolsKnown, info.SupportsTools = true, *tools
	}
	if info.ContextWindow == 0 && info.MaxInputTokens == 0 && info.MaxOutputTokens == 0 && !info.HasPricing() && !info.ToolsKnown && !info.ThinkingKnown {
		return modelsDevEntry{}, false
	}
	return modelsDevEntry{
		DisplayName: strings.TrimSpace(m.Name),
		Info:        info,
	}, true
}

func buildModelsDevCatalog(providers map[string]modelsDevProvider, fetchedAt time.Time, etag string) *modelsDevCatalog {
	cat := &modelsDevCatalog{
		fetchedAt:  fetchedAt,
		etag:       etag,
		byProvider: make(map[string]map[string]modelsDevEntry, len(providers)),
		byExact:    make(map[string]modelsDevEntry, 512),
		byNorm:     make(map[string]modelsDevEntry, 512),
	}
	indexProvider := func(provKey string, prov modelsDevProvider) {
		pKey := strings.ToLower(strings.TrimSpace(provKey))
		if pKey == "" {
			pKey = strings.ToLower(strings.TrimSpace(prov.ID))
		}
		if pKey == "" || len(prov.Models) == 0 {
			return
		}
		bucket := make(map[string]modelsDevEntry, len(prov.Models))
		for _, mk := range slices.Sorted(maps.Keys(prov.Models)) {
			mv := prov.Models[mk]
			entry, ok := toModelsDevEntry(mk, mv)
			if !ok {
				continue
			}
			exactKey := strings.ToLower(strings.TrimSpace(entry.Info.ID))
			bucket[exactKey] = entry
			if mkLow := strings.ToLower(strings.TrimSpace(mk)); mkLow != "" && mkLow != exactKey {
				bucket[mkLow] = entry
			}
			if _, exists := cat.byExact[exactKey]; !exists {
				cat.byExact[exactKey] = entry
			}
			if stripped := contract.NormalizeModelLookupID(exactKey); stripped != "" {
				if _, exists := cat.byExact[stripped]; !exists {
					cat.byExact[stripped] = entry
				}
			}
			if nk := normalizeModelsDevKey(exactKey); nk != "" {
				if _, exists := cat.byNorm[nk]; !exists {
					cat.byNorm[nk] = entry
				}
			}
		}
		if len(bucket) > 0 {
			cat.byProvider[pKey] = bucket
		}
	}

	seen := make(map[string]bool, len(canonicalModelsDevProviders))
	for _, cid := range canonicalModelsDevProviders {
		if prov, ok := providers[cid]; ok {
			seen[cid] = true
			indexProvider(cid, prov)
		}
	}
	for _, pk := range slices.Sorted(maps.Keys(providers)) {
		prov := providers[pk]
		if seen[pk] {
			continue
		}
		indexProvider(pk, prov)
	}
	return cat
}

func (c *modelsDevCatalog) lookup(providerID string, cfg config.LLMProviderConfig, modelID string) (modelsDevEntry, bool) {
	if c == nil {
		return modelsDevEntry{}, false
	}
	raw := strings.ToLower(strings.TrimSpace(modelID))
	if raw == "" {
		return modelsDevEntry{}, false
	}
	stripped := contract.NormalizeModelLookupID(raw)
	norm := normalizeModelsDevKey(raw)

	hintProv := config.InferModelsDevProviderID(providerID, cfg.Kind, cfg.BaseURL)
	if hintProv != "" {
		if bucket, ok := c.byProvider[hintProv]; ok {
			if e, found := bucket[raw]; found {
				return e, true
			}
			if stripped != "" {
				if e, found := bucket[stripped]; found {
					return e, true
				}
			}
			for _, k := range slices.Sorted(maps.Keys(bucket)) {
				if normalizeModelsDevKey(k) == norm && norm != "" {
					return bucket[k], true
				}
			}
		}
	}
	if e, found := c.byExact[raw]; found {
		return e, true
	}
	if stripped != "" {
		if e, found := c.byExact[stripped]; found {
			return e, true
		}
	}
	if norm != "" {
		if e, found := c.byNorm[norm]; found {
			return e, true
		}
	}
	return modelsDevEntry{}, false
}

func publishModelsDevCatalog(cat *modelsDevCatalog) {
	modelsDevMem.Store(cat)
	if cat == nil {
		contract.RegisterCachedMetadataLookup(nil)
		return
	}
	contract.RegisterCachedMetadataLookup(func(providerID string, providerCfg config.LLMProviderConfig, modelID string) (contract.ModelInfo, bool) {
		cur := modelsDevMem.Load()
		if cur == nil {
			return contract.ModelInfo{}, false
		}
		entry, ok := cur.lookup(providerID, providerCfg, modelID)
		if !ok {
			return contract.ModelInfo{}, false
		}
		info := entry.Info
		info.ID = modelID
		return info, true
	})
}

func readModelsDevDiskCache(path string) (*modelsDevCatalog, *modelsDevDiskCache) {
	if strings.TrimSpace(path) == "" {
		return nil, nil
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return nil, nil
	}
	var disk modelsDevDiskCache
	if json.Unmarshal(raw, &disk) != nil || len(disk.Providers) == 0 {
		return nil, nil
	}
	return buildModelsDevCatalog(disk.Providers, disk.FetchedAt, disk.ETag), &disk
}

// WarmModelsDevCache loads any existing local models.dev disk cache into memory
// without performing network I/O so runtime ResolveModelInfoFull can use it.
func WarmModelsDevCache(configDir string) {
	path := modelsDevCachePath(configDir)
	if path == "" {
		return
	}
	// Warming a session must not wait for an in-flight network refresh.
	if !modelsDevMu.TryLock() {
		return
	}
	defer modelsDevMu.Unlock()
	if modelsDevMem.Load() != nil && modelsDevLastPath == path {
		return
	}
	if cat, _ := readModelsDevDiskCache(path); cat != nil {
		modelsDevLastPath = path
		publishModelsDevCatalog(cat)
	}
}

func ensureModelsDevCatalog(ctx context.Context, configDir string, forceRefresh bool) *modelsDevCatalog {
	path := modelsDevCachePath(configDir)
	now := time.Now()

	modelsDevMu.Lock()
	defer modelsDevMu.Unlock()

	cur := modelsDevMem.Load()
	if cur != nil && modelsDevLastPath != path && path != "" {
		cur = nil
	}
	var disk *modelsDevDiskCache
	if cur == nil && path != "" {
		cur, disk = readModelsDevDiskCache(path)
		if cur != nil {
			modelsDevLastPath = path
			publishModelsDevCatalog(cur)
		}
	}
	if !forceRefresh && cur != nil && !cur.fetchedAt.IsZero() && now.Sub(cur.fetchedAt) < modelsDevCacheTTL {
		return cur
	}

	endpoint, enabled := resolveModelsDevURL()
	if !enabled {
		return cur
	}

	reqCtx := ctx
	if reqCtx == nil {
		reqCtx = context.Background()
	}
	reqCtx, cancel := context.WithTimeout(reqCtx, modelsDevTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, endpoint, nil)
	if err != nil {
		return cur
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", "dodo-agent")
	etag := ""
	if cur != nil {
		etag = cur.etag
	} else if disk != nil {
		etag = disk.ETag
	}
	if etag != "" && !forceRefresh {
		req.Header.Set("If-None-Match", etag)
	}

	client := modelsDevHTTPClient
	if client == nil {
		client = &http.Client{Timeout: modelsDevTimeout}
	}
	resp, err := client.Do(req)
	if err != nil {
		return cur
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotModified && cur != nil {
		if disk == nil && path != "" {
			_, disk = readModelsDevDiskCache(path)
		}
		updated := *cur
		updated.fetchedAt = now
		publishModelsDevCatalog(&updated)
		if disk != nil && disk.ETag == cur.etag {
			disk.FetchedAt = now
			if enc, merr := json.Marshal(disk); merr == nil {
				_ = os.MkdirAll(filepath.Dir(path), 0o700)
				_ = atomicfile.WriteFile(path, enc, 0o600)
			}
		}
		return &updated
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return cur
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxModelsDevBytes+1))
	if err != nil || len(body) == 0 || len(body) > maxModelsDevBytes {
		return cur
	}
	var providers map[string]modelsDevProvider
	if err := json.Unmarshal(body, &providers); err != nil || len(providers) == 0 {
		return cur
	}
	newETag := strings.TrimSpace(resp.Header.Get("ETag"))
	next := buildModelsDevCatalog(providers, now, newETag)
	modelsDevLastPath = path
	publishModelsDevCatalog(next)

	if path != "" {
		cachePayload := modelsDevDiskCache{
			FetchedAt: now,
			ETag:      newETag,
			Providers: providers,
		}
		if enc, merr := json.Marshal(cachePayload); merr == nil {
			_ = os.MkdirAll(filepath.Dir(path), 0o700)
			_ = atomicfile.WriteFile(path, enc, 0o600)
		}
	}
	return next
}

// resetModelsDevForTests clears in-memory state and hooks (used by unit tests).
func resetModelsDevForTests() {
	modelsDevMu.Lock()
	defer modelsDevMu.Unlock()
	modelsDevMem.Store(nil)
	modelsDevLastPath = ""
	modelsDevHTTPClient = nil
	modelsDevURLOverride = ""
	contract.RegisterCachedMetadataLookup(nil)
}
