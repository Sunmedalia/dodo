package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"dodo/internal/filelock"
)

// ResolveBotAPIKey resolves the Bot's API key from stored sidecar secret,
// environment, configured auth headers, or local loopback endpoint.
func ResolveBotAPIKey(b BotConfig, storedKey string) (key string, source string) {
	if s := strings.TrimSpace(storedKey); s != "" {
		return s, "secret-file"
	}
	if envName := strings.TrimSpace(b.APIKeyEnv); envName != "" {
		if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
			return v, "env:" + envName
		}
		if hasBotAuthHeader(b.Headers) {
			return "", "headers"
		}
		return "", ""
	}
	defEnv := DefaultBotAPIKeyEnv(b.EffectiveKind())
	if v := strings.TrimSpace(os.Getenv(defEnv)); v != "" {
		return v, "env:" + defEnv
	}
	if hasBotAuthHeader(b.Headers) {
		return "", "headers"
	}
	if IsLocalEndpoint(b.EffectiveBaseURL()) {
		return "", "local"
	}
	return "", ""
}

func hasBotAuthHeader(headers map[string]string) bool {
	if len(headers) == 0 {
		return false
	}
	expanded := ExpandBotHeaders(headers, "")
	for hk, hv := range expanded {
		if strings.TrimSpace(hv) == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(hk)) {
		case "authorization", "x-api-key", "x-goog-api-key", "api-key":
			return true
		}
	}
	return false
}

// ExpandBotHeaders returns a copy of headers with ${env:VAR} and ${secret:bot} expanded.
func ExpandBotHeaders(headers map[string]string, botKey string) map[string]string {
	out, _ := ExpandBotHeadersWithSecrets(headers, botKey)
	return out
}

// ExpandBotHeadersWithSecrets expands ${env:VAR} and ${secret:bot} in headers
// and returns both the expanded header map and all resolved secret values for scrubbing.
func ExpandBotHeadersWithSecrets(headers map[string]string, botKey string) (map[string]string, []string) {
	if len(headers) == 0 {
		return nil, nil
	}
	secrets := map[string]string{}
	if strings.TrimSpace(botKey) != "" {
		secrets["bot"] = strings.TrimSpace(botKey)
	}
	out := make(map[string]string, len(headers))
	seen := make(map[string]struct{})
	var resolved []string
	for k, v := range headers {
		res := ExpandTemplate(v, ExpandOptions{
			Secrets:        secrets,
			AllowBareToken: false,
		})
		out[k] = res.Value
		for _, sec := range res.ResolvedSecrets {
			sec = strings.TrimSpace(sec)
			if sec == "" {
				continue
			}
			if _, ok := seen[sec]; !ok {
				seen[sec] = struct{}{}
				resolved = append(resolved, sec)
			}
		}
	}
	return out, resolved
}

// BotSecretPath returns the owner-only (0600) sidecar file storing Bot API keys.
func BotSecretPath(configPath string) string {
	p := strings.TrimSpace(configPath)
	if p == "" {
		p = ResolveGlobalConfigPath("")
	}
	return p + ".bot-secret.json"
}

type botSecretPayload struct {
	APIKey string            `json:"apiKey,omitempty"`
	Keys   map[string]string `json:"keys,omitempty"`
}

func readBotSecretPayloadLocked(target string) (botSecretPayload, error) {
	raw, err := os.ReadFile(target)
	if err != nil {
		if os.IsNotExist(err) {
			return botSecretPayload{}, nil
		}
		return botSecretPayload{}, err
	}
	var payload botSecretPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return botSecretPayload{}, fmt.Errorf("invalid bot secret file %s: %w", filepath.Base(target), err)
	}
	return payload, nil
}

func writeBotSecretPayloadLocked(target string, payload botSecretPayload) error {
	if strings.TrimSpace(payload.APIKey) == "" && len(payload.Keys) == 0 {
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomicLocked(target, data, 0o600)
}

// LoadBotAPIKeys loads all stored per-bot API keys from the 0600 sidecar file.
func LoadBotAPIKeys(configPath string) (map[string]string, error) {
	path := BotSecretPath(configPath)
	if path == "" {
		return nil, nil
	}
	payload, err := readBotSecretPayloadLocked(path)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(payload.Keys)+1)
	if k := strings.TrimSpace(payload.APIKey); k != "" {
		out[DefaultBotID] = k
	}
	for id, v := range payload.Keys {
		norm := NormalizeBotID(id)
		if norm == "" {
			continue
		}
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			out[norm] = trimmed
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// LoadBotAPIKeyFor reads the stored API key for botID (empty -> "default").
func LoadBotAPIKeyFor(configPath, botID string) (string, error) {
	keys, err := LoadBotAPIKeys(configPath)
	if err != nil {
		return "", err
	}
	id := NormalizeBotID(botID)
	if id == "" {
		id = DefaultBotID
	}
	return keys[id], nil
}

// SaveBotAPIKeyFor persists apiKey for botID (empty -> "default") to the 0600 sidecar file.
func SaveBotAPIKeyFor(configPath, botID, apiKey string) error {
	path := BotSecretPath(configPath)
	if path == "" {
		return fmt.Errorf("config path is required")
	}
	id := NormalizeBotID(botID)
	if id == "" {
		id = DefaultBotID
	}
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return DeleteBotAPIKeyFor(configPath, id)
	}
	settingsSaveMu.Lock()
	defer settingsSaveMu.Unlock()

	target := filelock.ResolveTarget(path)
	unlock, err := filelock.Acquire(target)
	if err != nil {
		return fmt.Errorf("lock bot secret: %w", err)
	}
	defer unlock()

	payload, err := readBotSecretPayloadLocked(target)
	if err != nil {
		return err
	}
	if id == DefaultBotID {
		payload.APIKey = key
	} else {
		if payload.Keys == nil {
			payload.Keys = make(map[string]string)
		}
		payload.Keys[id] = key
	}
	return writeBotSecretPayloadLocked(target, payload)
}

// DeleteBotAPIKeyFor removes the stored API key for botID from the sidecar file.
func DeleteBotAPIKeyFor(configPath, botID string) error {
	path := BotSecretPath(configPath)
	if path == "" {
		return nil
	}
	id := NormalizeBotID(botID)
	if id == "" {
		id = DefaultBotID
	}
	settingsSaveMu.Lock()
	defer settingsSaveMu.Unlock()

	target := filelock.ResolveTarget(path)
	unlock, err := filelock.Acquire(target)
	if err != nil {
		return fmt.Errorf("lock bot secret: %w", err)
	}
	defer unlock()

	payload, err := readBotSecretPayloadLocked(target)
	if err != nil {
		return err
	}
	if id == DefaultBotID {
		payload.APIKey = ""
	}
	if payload.Keys != nil {
		delete(payload.Keys, id)
		if len(payload.Keys) == 0 {
			payload.Keys = nil
		}
	}
	return writeBotSecretPayloadLocked(target, payload)
}

// LoadBotAPIKey reads the stored default Bot API key from the 0600 sidecar file.
func LoadBotAPIKey(configPath string) (string, error) {
	return LoadBotAPIKeyFor(configPath, DefaultBotID)
}

// SaveBotAPIKey persists apiKey for the default Bot to the 0600 sidecar file atomically.
func SaveBotAPIKey(configPath, apiKey string) error {
	return SaveBotAPIKeyFor(configPath, DefaultBotID, apiKey)
}

// DeleteBotAPIKey removes the stored default Bot API key from the sidecar file.
func DeleteBotAPIKey(configPath string) error {
	return DeleteBotAPIKeyFor(configPath, DefaultBotID)
}

// CheckBotSecretPermissions verifies the bot secret file has owner-only 0600 permissions on Unix.
func CheckBotSecretPermissions(configPath string) (string, bool) {
	path := BotSecretPath(configPath)
	if path == "" {
		return "", true
	}
	info, err := os.Stat(path)
	if err != nil {
		return path, true
	}
	if runtime.GOOS == "windows" {
		return path, true
	}
	return path, info.Mode().Perm()&0o077 == 0
}

// UpdateHooksConfig reads only the global on-disk top-level "hooks" array
// (seeding from legacy nativeAgent.hooks when top-level "hooks" is absent),
// applies mutate, validates, and writes back cleanly.
func UpdateHooksConfig(configPath string, mutate func(hooks *[]AgentHookConfig) error) error {
	return updateSettingsMode(configPath, false, func(settings map[string]json.RawMessage) error {
		var cur []AgentHookConfig
		hasTopHooks := false
		var legacyNARaw json.RawMessage
		for existing, raw := range settings {
			if strings.EqualFold(existing, "hooks") {
				hasTopHooks = true
				if err := json.Unmarshal(raw, &cur); err != nil {
					return fmt.Errorf("parse hooks config: %w", err)
				}
				if existing != "hooks" {
					delete(settings, existing)
				}
			} else if strings.EqualFold(existing, "nativeAgent") {
				legacyNARaw = raw
			}
		}
		legacyHooksPresent := false
		if len(legacyNARaw) > 0 {
			var legacy struct {
				Hooks []AgentHookConfig `json:"hooks"`
			}
			if json.Unmarshal(legacyNARaw, &legacy) == nil && len(legacy.Hooks) > 0 {
				legacyHooksPresent = true
				if !hasTopHooks {
					cur = legacy.Hooks
				}
			}
		}
		if err := mutate(&cur); err != nil {
			return err
		}
		if err := validateAgentHooks("hooks", cur); err != nil {
			return err
		}
		if len(cur) == 0 {
			if legacyHooksPresent {
				settings["hooks"] = json.RawMessage("[]")
				return nil
			}
			delete(settings, "hooks")
			return nil
		}
		enc, err := json.Marshal(cur)
		if err != nil {
			return err
		}
		settings["hooks"] = enc
		return nil
	})
}

// decodeBotLayer distinguishes an explicitly selected mode from an inherited
// default. Older configs only supplied confirmDestructive.
func decodeBotLayer(raw json.RawMessage, dst *BotConfig) error {
	var fields struct {
		PermissionMode     *string
		ConfirmDestructive *bool
	}
	if err := json.Unmarshal(raw, &fields); err != nil {
		return err
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return err
	}
	if fields.PermissionMode == nil && fields.ConfirmDestructive != nil {
		dst.PermissionMode = BotPermBypass
		if *fields.ConfirmDestructive {
			dst.PermissionMode = BotPermConfirm
		}
	}
	return nil
}

// Migrate bots[id=default] on the next default write. Keep unrelated entries
// as raw JSON so updating one profile never drops another profile's fields.
func migrateDefaultBot(settings map[string]json.RawMessage, cur *BotConfig) error {
	for key, raw := range settings {
		if !strings.EqualFold(key, "bots") {
			continue
		}
		var rows []json.RawMessage
		if err := json.Unmarshal(raw, &rows); err != nil {
			return err
		}
		found := -1
		for i, row := range rows {
			var bp BotProfile
			if err := json.Unmarshal(row, &bp); err != nil {
				return err
			}
			if NormalizeBotID(bp.ID) != DefaultBotID {
				continue
			}
			if found >= 0 {
				return fmt.Errorf("duplicate default bot")
			}
			found = i
			if bp.Name == "" {
				bp.Name = cur.Name
			}
			*cur = bp.ToBotConfig()
		}
		if found >= 0 {
			rows = append(rows[:found], rows[found+1:]...)
			enc, err := json.Marshal(rows)
			if err != nil {
				return err
			}
			settings[key] = enc
		}
	}
	return nil
}

// UpdateBotConfig reads only the global on-disk "bot" object, applies mutate,
// validates, and writes back atomically.
func UpdateBotConfig(configPath string, mutate func(bot *BotConfig) error) error {
	return updateSettingsMode(configPath, false, func(settings map[string]json.RawMessage) error {
		cur := DefaultBotConfig()
		for existing, raw := range settings {
			if strings.EqualFold(existing, "bot") {
				if err := decodeBotLayer(raw, &cur); err != nil {
					return fmt.Errorf("parse bot config: %w", err)
				}
				if existing != "bot" {
					delete(settings, existing)
				}
			}
		}
		if err := migrateDefaultBot(settings, &cur); err != nil {
			return err
		}
		if err := mutate(&cur); err != nil {
			return err
		}
		tmp := Config{Bot: cur}
		if err := tmp.normalizeBot(); err != nil {
			return err
		}
		enc, err := json.Marshal(tmp.Bot)
		if err != nil {
			return err
		}
		settings["bot"] = enc
		return nil
	})
}

// UpsertBotProfile replaces a global profile, including the legacy default.
func UpsertBotProfile(path string, prof BotProfile) error {
	id := NormalizeBotID(prof.ID)
	if id == "" && strings.TrimSpace(prof.ID) == "" {
		id = DefaultBotID
	}
	return UpdateBotProfile(path, id, func(p *BotProfile, _ bool) error { *p = prof; return nil })
}

// UpdateBotProfile reads and patches only the global profile under the settings
// lock. The callback receives a new profile and false if the ID is absent.
// Never use a workspace's merged profile as the base for a global write.
func UpdateBotProfile(path, id string, mutate func(*BotProfile, bool) error) error {
	if !ValidBotID(id) {
		return fmt.Errorf("invalid bot id %q", id)
	}
	if id == DefaultBotID {
		return UpdateBotConfig(path, func(b *BotConfig) error {
			p := b.ToProfile(id)
			if err := mutate(&p, true); err != nil {
				return err
			}
			*b = p.ToBotConfig()
			return nil
		})
	}
	return updateSettingsMode(path, false, func(settings map[string]json.RawMessage) error {
		var rows []json.RawMessage
		for key, raw := range settings {
			if strings.EqualFold(key, "bots") {
				if err := json.Unmarshal(raw, &rows); err != nil {
					return fmt.Errorf("parse bots config: %w", err)
				}
				if key != "bots" {
					delete(settings, key)
				}
			}
		}
		idx := -1
		profile := DefaultBotConfig().ToProfile(id)
		for i, row := range rows {
			var p BotProfile
			if err := json.Unmarshal(row, &p); err != nil {
				return err
			}
			if NormalizeBotID(p.ID) != id {
				continue
			}
			if idx >= 0 {
				return fmt.Errorf("duplicate bot ID %q", id)
			}
			idx = i
			profile = p
		}
		if err := mutate(&profile, idx >= 0); err != nil {
			return err
		}
		bc := profile.ToBotConfig()
		if err := normalizeSingleBotConfig("bot", &bc); err != nil {
			return err
		}
		encoded, err := json.Marshal(bc.ToProfile(id))
		if err != nil {
			return err
		}
		if idx < 0 {
			rows = append(rows, encoded)
		} else {
			rows[idx] = encoded
		}
		settings["bots"], err = json.Marshal(rows)
		return err
	})
}

// DeleteBotProfile removes a custom Bot profile from the global "bots" array
// and deletes any sidecar API key for botID.
func DeleteBotProfile(configPath, botID string) error {
	id := NormalizeBotID(botID)
	if id == "" || id == DefaultBotID {
		return fmt.Errorf("cannot delete default bot")
	}
	if err := updateSettingsMode(configPath, false, func(settings map[string]json.RawMessage) error {
		var list []BotProfile
		for existing, raw := range settings {
			if strings.EqualFold(existing, "bots") {
				if err := json.Unmarshal(raw, &list); err != nil {
					return fmt.Errorf("parse bots config: %w", err)
				}
				if existing != "bots" {
					delete(settings, existing)
				}
			}
		}
		filtered := make([]BotProfile, 0, len(list))
		found := false
		for _, item := range list {
			if NormalizeBotID(item.ID) == id {
				found = true
				continue
			}
			filtered = append(filtered, item)
		}
		if !found {
			return fmt.Errorf("bot %q not found", id)
		}
		if len(filtered) == 0 {
			delete(settings, "bots")
			return nil
		}
		enc, err := json.Marshal(filtered)
		if err != nil {
			return err
		}
		settings["bots"] = enc
		return nil
	}); err != nil {
		return err
	}
	return DeleteBotAPIKeyFor(configPath, id)
}
