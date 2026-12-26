package agent

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/atomicfile"
	"dodo/internal/config"
)

const maxModelMRUEntries = 32

type modelMRUFile struct {
	Recent []string `json:"recent"`
}

func modelMRUKey(providerID, modelID string) string {
	p := strings.ToLower(strings.TrimSpace(providerID))
	mid := strings.ToLower(strings.TrimSpace(modelID))
	if mid == "" {
		return ""
	}
	if p == "" {
		return mid
	}
	return p + "/" + mid
}

func modelMRUPath(configPath string) string {
	cp := strings.TrimSpace(configPath)
	if cp == "" {
		return ""
	}
	return filepath.Join(filepath.Dir(cp), "model-mru.json")
}

func loadModelMRU(configPath string) []string {
	path := modelMRUPath(configPath)
	if path == "" {
		return nil
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) == 0 {
		return nil
	}
	var payload modelMRUFile
	if json.Unmarshal(raw, &payload) != nil {
		return nil
	}
	seen := make(map[string]bool, len(payload.Recent))
	out := make([]string, 0, min(len(payload.Recent), maxModelMRUEntries))
	for _, entry := range payload.Recent {
		k := strings.ToLower(strings.TrimSpace(entry))
		if k == "" || seen[k] {
			continue
		}
		seen[k] = true
		out = append(out, k)
		if len(out) >= maxModelMRUEntries {
			break
		}
	}
	return out
}

func saveModelMRU(configPath string, recent []string) {
	path := modelMRUPath(configPath)
	if path == "" {
		return
	}
	data, err := json.Marshal(modelMRUFile{Recent: recent})
	if err != nil {
		return
	}
	_ = os.MkdirAll(filepath.Dir(path), 0o700)
	_ = atomicfile.WriteFile(path, data, 0o600)
}

func (m *Model) ensureModelMRULoaded() {
	if m == nil || m.modelMRULoaded {
		return
	}
	if cp := strings.TrimSpace(m.cfgOverlay.snap.ConfigPath); cp != "" {
		m.modelMRULoaded = true
		disk := loadModelMRU(cp)
		if len(disk) > 0 {
			seen := make(map[string]bool, len(m.modelMRU)+len(disk))
			merged := make([]string, 0, maxModelMRUEntries)
			for _, k := range m.modelMRU {
				if k != "" && !seen[k] {
					seen[k] = true
					merged = append(merged, k)
				}
			}
			for _, k := range disk {
				if k != "" && !seen[k] && len(merged) < maxModelMRUEntries {
					seen[k] = true
					merged = append(merged, k)
				}
			}
			m.modelMRU = merged
		}
	}
}

func (m *Model) recordModelMRU(providerID, modelID string) {
	if m == nil {
		return
	}
	m.ensureModelMRULoaded()
	key := modelMRUKey(providerID, modelID)
	if key == "" {
		return
	}
	next := make([]string, 0, min(len(m.modelMRU)+1, maxModelMRUEntries))
	next = append(next, key)
	for _, existing := range m.modelMRU {
		if existing == "" || existing == key {
			continue
		}
		next = append(next, existing)
		if len(next) >= maxModelMRUEntries {
			break
		}
	}
	m.modelMRU = next
	if cp := strings.TrimSpace(m.cfgOverlay.snap.ConfigPath); cp != "" {
		saveModelMRU(cp, next)
	}
}

func (m *Model) modelMRURank(providerID, modelID string) int {
	if m == nil || len(m.modelMRU) == 0 {
		return 1 << 20
	}
	key := modelMRUKey(providerID, modelID)
	for i, k := range m.modelMRU {
		if k == key {
			return i
		}
	}
	return 1 << 20
}

func providerMissingAPIKey(p appport.ProviderSummary) bool {
	if p.HasAPIKey || p.IsLocal {
		return false
	}
	if p.NeedsAPIKey {
		return true
	}
	if strings.TrimSpace(p.BaseURL) != "" {
		return config.ProviderNeedsAPIKey(config.LLMProviderConfig{
			Kind:      p.Kind,
			BaseURL:   p.BaseURL,
			APIKeyEnv: p.APIKeyEnv,
			Headers:   p.Headers,
		})
	}
	return false
}

func formatModelLimitCompact(n int) string {
	if n <= 0 {
		return ""
	}
	if n >= 1_000_000 {
		if n%1_000_000 == 0 {
			return fmt.Sprintf("%dM", n/1_000_000)
		}
		return fmt.Sprintf("%.2gM", float64(n)/1_000_000)
	}
	if n >= 1000 {
		return fmt.Sprintf("%dk", (n+500)/1000)
	}
	return fmt.Sprintf("%d", n)
}

func formatPriceShort(v float64) string {
	if v <= 0 {
		return ""
	}
	if v == float64(int(v)) {
		return fmt.Sprintf("$%d", int(v))
	}
	if v < 1 {
		return fmt.Sprintf("$%.2f", v)
	}
	return fmt.Sprintf("$%.1f", v)
}

// formatModelCapsSummary builds a concise capability string like
// "1M ctx · 922k in · 128k out · ⚡ · $2.5/$15" (prefixing ~ when inferred).
func formatModelCapsSummary(ctxWin, maxIn, maxOut int, thinking bool, inPrice, outPrice float64, explicit bool, includePrice bool) string {
	var parts []string
	pfx := ""
	if !explicit {
		pfx = "~"
	}
	if ctxWin > 0 {
		parts = append(parts, pfx+formatModelLimitCompact(ctxWin))
	}
	if maxIn > 0 && maxIn != ctxWin {
		parts = append(parts, "in:"+formatModelLimitCompact(maxIn))
	}
	if maxOut > 0 {
		parts = append(parts, "out:"+formatModelLimitCompact(maxOut))
	}
	if thinking {
		parts = append(parts, "⚡")
	}
	if includePrice && (inPrice > 0 || outPrice > 0) {
		parts = append(parts, fmt.Sprintf("%s/%s", nonEmpty(formatPriceShort(inPrice), "$0"), nonEmpty(formatPriceShort(outPrice), "$0")))
	}
	return strings.Join(parts, " · ")
}

func effectiveModelLimits(mod appport.ModelSummary) (ctxWin, maxIn, maxOut int, thinking bool, explicit bool) {
	ctxWin = mod.ContextWindow
	maxIn = mod.MaxInputTokens
	maxOut = mod.MaxOutputTokens
	explicit = ctxWin > 0 || maxIn > 0 || maxOut > 0
	if ctxWin <= 0 {
		ctxWin = mod.EffectiveContextWindow
	}
	if maxIn <= 0 {
		maxIn = mod.EffectiveMaxInputTokens
	}
	if maxOut <= 0 {
		maxOut = mod.EffectiveMaxOutputTokens
	}
	thinking = mod.EffectiveSupportsThinking || mod.SupportsThinking
	return ctxWin, maxIn, maxOut, thinking, explicit
}
