package config

import (
	"encoding/json"
	"fmt"
	"io"
	"os"
	"strings"
)

// AgentSecretsBundle holds owner-only credentials stored in .agent-secrets.json (0600).
type AgentSecretsBundle struct {
	Providers  map[string]string         `json:"providers,omitempty"`
	MCPSecrets map[string]BoundMCPSecret `json:"mcpSecrets,omitempty"`
}

// AgentSecretsPath returns the owner-only sidecar file storing Native Agent API keys.
func AgentSecretsPath(configPath string) string {
	return configPath + ".agent-secrets.json"
}

// LoadAllAgentSecrets reads provider API keys and bound MCP server secrets from the owner-only sidecar file.
func LoadAllAgentSecrets(configPath string) (AgentSecretsBundle, error) {
	bundle, _, err := loadAllAgentSecretsWithWarnings(configPath)
	return bundle, err
}

func loadAllAgentSecretsWithWarnings(configPath string) (AgentSecretsBundle, []string, error) {
	if strings.TrimSpace(configPath) == "" {
		return AgentSecretsBundle{}, nil, nil
	}
	secPath := ResolveReadableAgentSecretsPath(configPath)
	info, statErr := os.Stat(secPath)
	if os.IsNotExist(statErr) {
		fileSecretCacheMu.Lock()
		delete(fileSecretCache, secPath)
		fileSecretCacheMu.Unlock()
		return AgentSecretsBundle{}, nil, nil
	}
	if statErr == nil {
		key := fileSecretCacheKey{
			path:    secPath,
			size:    info.Size(),
			modNano: info.ModTime().UnixNano(),
			perm:    info.Mode().Perm(),
		}
		fileSecretCacheMu.RLock()
		ent, ok := fileSecretCache[secPath]
		fileSecretCacheMu.RUnlock()
		if ok && ent.key == key && ent.info != nil && os.SameFile(ent.info, info) {
			return cloneAgentSecretsBundle(ent.bundle), append([]string(nil), ent.warnings...), nil
		}
	}
	var warnings []string
	if warn, insecure := CheckAgentSecretsPermissions(configPath); insecure {
		warnings = append(warnings, warn)
	}
	f, err := os.Open(secPath)
	if os.IsNotExist(err) {
		fileSecretCacheMu.Lock()
		delete(fileSecretCache, secPath)
		fileSecretCacheMu.Unlock()
		return AgentSecretsBundle{}, warnings, nil
	}
	if err != nil {
		return AgentSecretsBundle{}, warnings, fmt.Errorf("read agent secrets: %w", err)
	}
	defer f.Close()
	fInfo, fstatErr := f.Stat()
	data, err := io.ReadAll(f)
	if err != nil {
		return AgentSecretsBundle{}, warnings, fmt.Errorf("read agent secrets: %w", err)
	}
	bundle, err := decodeAgentSecretsJSON(data)
	if err == nil && fstatErr == nil {
		key := fileSecretCacheKey{
			path:    secPath,
			size:    fInfo.Size(),
			modNano: fInfo.ModTime().UnixNano(),
			perm:    fInfo.Mode().Perm(),
		}
		fileSecretCacheMu.Lock()
		fileSecretCache[secPath] = fileSecretCacheEntry{
			key:      key,
			info:     fInfo,
			bundle:   cloneAgentSecretsBundle(bundle),
			warnings: append([]string(nil), warnings...),
		}
		fileSecretCacheMu.Unlock()
	}
	return bundle, warnings, err
}

func cleanProviderSecrets(providers map[string]string) (map[string]string, error) {
	cleaned := make(map[string]string, len(providers))
	for k, v := range providers {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" || v == "" {
			continue
		}
		if strings.ContainsAny(k, "\r\n\x00") || len(k) > 256 {
			return nil, fmt.Errorf("invalid provider secret key %q", k)
		}
		if strings.ContainsAny(v, "\r\n\x00") || len(v) > 4096 {
			return nil, fmt.Errorf("invalid API key for provider %q", k)
		}
		cleaned[k] = v
	}
	return cleaned, nil
}

func cleanBoundMCPSecrets(mcpSecrets map[string]BoundMCPSecret) (map[string]BoundMCPSecret, error) {
	cleaned := make(map[string]BoundMCPSecret, len(mcpSecrets))
	for bindKey, rec := range mcpSecrets {
		bindKey = strings.TrimSpace(bindKey)
		rec.ServerID = strings.TrimSpace(rec.ServerID)
		rec.Source = strings.TrimSpace(rec.Source)
		rec.Scope = strings.TrimSpace(rec.Scope)
		rec.Target = strings.TrimSpace(rec.Target)
		if bindKey == "" || rec.ServerID == "" || rec.Source == "" || rec.Target == "" || len(rec.Secrets) == 0 {
			continue
		}
		sub := make(map[string]string, len(rec.Secrets))
		for hk, hv := range rec.Secrets {
			hk = strings.TrimSpace(hk)
			hv = strings.TrimSpace(hv)
			if hk == "" || hv == "" {
				continue
			}
			if strings.ContainsAny(hk, "\r\n\x00:") || strings.ContainsAny(hv, "\r\n\x00") || len(hv) > 4096 {
				return nil, fmt.Errorf("invalid secret %q for MCP server %q", hk, rec.ServerID)
			}
			sub[hk] = hv
		}
		if len(sub) > 0 {
			rec.Secrets = sub
			cleaned[bindKey] = rec
		}
	}
	return cleaned, nil
}

// SaveAllAgentSecrets atomically writes provider API keys and bound MCP server secrets with 0600 permissions.
func SaveAllAgentSecrets(configPath string, bundle AgentSecretsBundle) error {
	if strings.TrimSpace(configPath) == "" {
		return fmt.Errorf("config path is required")
	}
	cleanedProviders, err := cleanProviderSecrets(bundle.Providers)
	if err != nil {
		return err
	}
	cleanedMCP, err := cleanBoundMCPSecrets(bundle.MCPSecrets)
	if err != nil {
		return err
	}
	changes := map[string]any{
		"providers":  cleanedProviders,
		"mcpSecrets": cleanedMCP,
	}
	if err := saveSettingsMode(AgentSecretsPath(configPath), changes, true); err != nil {
		return err
	}
	invalidateFileSecretCache()
	return nil
}

// SaveAgentSecrets atomically updates only the "providers" section of the 0600
// secrets sidecar under both intra-process and cross-process locks, preserving
// "mcpSecrets" (including migrating from a legacy config.json sidecar when
// switching to config.jsonc) without lock-free reads or silent error drops.
func SaveAgentSecrets(configPath string, secrets map[string]string) error {
	if strings.TrimSpace(configPath) == "" {
		return fmt.Errorf("config path is required")
	}
	cleaned, err := cleanProviderSecrets(secrets)
	if err != nil {
		return err
	}
	if err := patchSecretsSectionWithLegacySeed(
		AgentSecretsPath(configPath),
		ResolveReadableAgentSecretsPath(configPath),
		[]JSONCPatch{{Path: []string{"providers"}, Value: cleaned}},
	); err != nil {
		return err
	}
	invalidateFileSecretCache()
	return nil
}

// SaveAgentMCPSecrets atomically updates only the "mcpSecrets" section of the
// 0600 secrets sidecar under both intra-process and cross-process locks,
// preserving "providers" (including migrating from a legacy config.json sidecar
// when switching to config.jsonc) without lock-free reads or silent error drops.
func SaveAgentMCPSecrets(configPath string, mcpSecrets map[string]BoundMCPSecret) error {
	if strings.TrimSpace(configPath) == "" {
		return fmt.Errorf("config path is required")
	}
	cleaned, err := cleanBoundMCPSecrets(mcpSecrets)
	if err != nil {
		return err
	}
	if err := patchSecretsSectionWithLegacySeed(
		AgentSecretsPath(configPath),
		ResolveReadableAgentSecretsPath(configPath),
		[]JSONCPatch{{Path: []string{"mcpSecrets"}, Value: cleaned}},
	); err != nil {
		return err
	}
	invalidateFileSecretCache()
	return nil
}

// ValidateNativeAgent validates a NativeAgentConfig with the same normalization
// rules used by Config.Load, so callers can reject invalid edits before persisting to disk.
func ValidateNativeAgent(na NativeAgentConfig) error {
	raw, err := json.Marshal(na)
	if err != nil {
		return fmt.Errorf("encode nativeAgent config: %w", err)
	}
	c := Default()
	if err := json.Unmarshal(raw, &c.NativeAgent); err != nil {
		return fmt.Errorf("parse nativeAgent config: %w", err)
	}
	return c.normalizeNativeAgent()
}

// UpdateNativeAgentConfig reads the latest nativeAgent section on disk, applies
// mutate, validates the resulting configuration, and atomically writes it back
// while preserving sibling top-level keys.
func UpdateNativeAgentConfig(configPath string, mutate func(na *NativeAgentConfig) error) error {
	return updateSettingsMode(configPath, false, func(settings map[string]json.RawMessage) error {
		var na NativeAgentConfig
		var legacy struct{ Providers map[string]json.RawMessage }
		for existing, raw := range settings {
			if strings.EqualFold(existing, "nativeAgent") {
				if err := json.Unmarshal(raw, &na); err != nil {
					return fmt.Errorf("parse nativeAgent config: %w", err)
				}
				if err := json.Unmarshal(raw, &legacy); err != nil {
					return err
				}
				if existing != "nativeAgent" {
					delete(settings, existing)
				}
			}
		}
		if na.Providers == nil {
			na.Providers = map[string]LLMProviderConfig{}
		}
		for id, p := range na.Providers {
			na.Providers[id] = decodeLegacyEndpoint(id, p, legacy.Providers[id], na.Models)
		}
		na.importLegacyDefault()
		if err := ValidateNativeAgent(na); err != nil {
			return err
		}
		na.migrateModels()
		if err := mutate(&na); err != nil {
			return err
		}
		if len(na.Providers) == 0 {
			na.Providers = nil
		}

		if err := ValidateNativeAgent(na); err != nil {
			return err
		}
		na.migrateModels()
		encoded, err := json.Marshal(na)
		if err != nil {
			return err
		}
		settings["nativeAgent"] = encoded
		return nil
	})
}
