package config

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
)

// applyConfigLayer merges a single JSON/JSONC file onto c, enforcing the graded
// trust boundary when source == SourceProject.
func applyConfigLayer(c *Config, path string, data []byte, source ConfigSource, trusted bool, allPresets []ThemePreset) error {
	rawMap := map[string]json.RawMessage{}
	if err := UnmarshalJSONC(path, data, &rawMap); err != nil {
		return fmt.Errorf("config: %w", err)
	}
	if rawMap == nil {
		return nil
	}

	// Normalize top-level keys canonically (case-insensitive lookup).
	findKey := func(m map[string]json.RawMessage, name string) (string, json.RawMessage, bool) {
		if raw, ok := m[name]; ok {
			return name, raw, true
		}
		for k, raw := range m {
			if strings.EqualFold(k, name) {
				return k, raw, true
			}
		}
		return "", nil, false
	}

	isProject := source == SourceProject

	// trustedFolders and secretBackend are ALWAYS global-only and stripped
	// case-insensitively across all matching keys in any project config.
	if isProject {
		if deleteAllFold(rawMap, "trustedFolders") {
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("project config %s: ignoring trustedFolders (global-only)", filepath.Base(path)))
		}
		if deleteAllFold(rawMap, "secretBackend") {
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("project config %s: ignoring secretBackend (global-only)", filepath.Base(path)))
		}
		if deleteAllFold(rawMap, "userName") {
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("project config %s: ignoring userName (global-only)", filepath.Base(path)))
		}
	}

	// Enforce graded trust boundary for untrusted project configs via strict
	// default-deny allowlist; canonicalize & reject case-colliding keys on trusted
	// project configs as well.
	if isProject && !trusted {
		cleanTop, skipped, err := sanitizeUntrustedProjectLayer(c, rawMap)
		if err != nil {
			return fmt.Errorf("config: %w", err)
		}
		rawMap = cleanTop
		if len(skipped) > 0 {
			sort.Strings(skipped)
			c.UntrustedSkippedKeys = append(c.UntrustedSkippedKeys, skipped...)
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf(
				"project config %s: skipped trust-gated setting(s) [%s] (trust workspace in Settings to enable)",
				filepath.Base(path), strings.Join(skipped, ", "),
			))
		}
	} else if isProject {
		canonTop, err := canonicalizeTrustedProjectLayer(rawMap)
		if err != nil {
			return fmt.Errorf("config %s: %w", filepath.Base(path), err)
		}
		rawMap = canonTop
	}

	// Record provenance for all remaining keys in this layer.
	recordJSONSources(c.Sources, "", rawMap, source)

	// Re-encode the filtered layer to apply cleanly via Go struct + deep-merge helpers.
	filteredBytes, err := json.Marshal(rawMap)
	if err != nil {
		return err
	}

	// Preserve existing maps before scalar unmarshal so project layer deep-merges instead of wiping.
	prevTools := cloneStrMap(c.Tools)
	prevKeybindings := cloneStrMap(c.Keybindings)
	prevWorktree := c.Worktree.Clone()
	prevScripts := cloneScriptsMap(c.Scripts)
	prevAgents := cloneAgentsMap(c.Agents)
	prevGroupPresets := cloneGroupPresetsMap(c.GroupPresets)
	prevTheme := c.Theme
	prevBot := c.Bot.Clone()
	prevBots := make([]BotProfile, len(c.Bots))
	for i, bp := range c.Bots {
		prevBots[i] = bp.Clone()
	}
	prevHooks := append([]AgentHookConfig(nil), c.Hooks...)
	prevReview := c.AgentReview

	if err := json.Unmarshal(filteredBytes, c); err != nil {
		return fmt.Errorf("config: %w", err)
	}

	// Restore & deep-merge maps when project layer is applied.
	if isProject {
		if _, raw, ok := findKey(rawMap, "tools"); ok {
			var projTools map[string]string
			if err := json.Unmarshal(raw, &projTools); err != nil {
				return fmt.Errorf("tools: %w", err)
			}
			merged := cloneStrMap(prevTools)
			if merged == nil {
				merged = map[string]string{}
			}
			for k, v := range projTools {
				merged[k] = v
			}
			c.Tools = merged
		} else {
			c.Tools = prevTools
		}
		if _, raw, ok := findKey(rawMap, "keybindings"); ok {
			var projKB map[string]string
			if err := json.Unmarshal(raw, &projKB); err != nil {
				return fmt.Errorf("keybindings: %w", err)
			}
			merged := cloneStrMap(prevKeybindings)
			if merged == nil {
				merged = map[string]string{}
			}
			for k, v := range projKB {
				merged[k] = v
			}
			c.Keybindings = merged
		} else {
			c.Keybindings = prevKeybindings
		}
		if _, raw, ok := findKey(rawMap, "agentReview"); ok {
			merged := prevReview
			if err := json.Unmarshal(raw, &merged); err != nil {
				return fmt.Errorf("agentReview: %w", err)
			}
			c.AgentReview = merged
		} else {
			c.AgentReview = prevReview
		}
		if _, raw, ok := findKey(rawMap, "worktree"); ok {
			merged := prevWorktree.Clone()
			if err := json.Unmarshal(raw, &merged); err != nil {
				return fmt.Errorf("worktree: %w", err)
			}
			c.Worktree = merged
		} else {
			c.Worktree = prevWorktree
		}
		if _, raw, ok := findKey(rawMap, "scripts"); ok {
			var projScripts map[string]ProjectScript
			if err := json.Unmarshal(raw, &projScripts); err != nil {
				return fmt.Errorf("scripts: %w", err)
			}
			merged := cloneScriptsMap(prevScripts)
			if merged == nil {
				merged = map[string]ProjectScript{}
			}
			for k, v := range projScripts {
				merged[k] = v.Clone()
			}
			c.Scripts = merged
		} else {
			c.Scripts = prevScripts
		}
		if _, raw, ok := findKey(rawMap, "groupPresets"); ok {
			var projPresets map[string]GroupPreset
			if err := json.Unmarshal(raw, &projPresets); err != nil {
				return fmt.Errorf("groupPresets: %w", err)
			}
			merged := cloneGroupPresetsMap(prevGroupPresets)
			if merged == nil {
				merged = map[string]GroupPreset{}
			}
			seen := make(map[string]string, len(projPresets))
			for k, v := range projPresets {
				norm := normalizeGroupPresetID(k)
				if prevKey, dup := seen[norm]; dup {
					return fmt.Errorf("groupPresets: duplicate preset ID %q (collides with %q)", k, prevKey)
				}
				seen[norm] = k
				merged[norm] = v.Clone()
				c.Sources["groupPresets."+norm] = source
			}
			c.GroupPresets = merged
		} else {
			c.GroupPresets = prevGroupPresets
		}
	} else {
		if _, raw, ok := findKey(rawMap, "groupPresets"); ok {
			var globalPresets map[string]GroupPreset
			if err := json.Unmarshal(raw, &globalPresets); err != nil {
				return fmt.Errorf("groupPresets: %w", err)
			}
			normalized := make(map[string]GroupPreset, len(globalPresets))
			seen := make(map[string]string, len(globalPresets))
			for k, v := range globalPresets {
				norm := normalizeGroupPresetID(k)
				if prevKey, dup := seen[norm]; dup {
					return fmt.Errorf("groupPresets: duplicate preset ID %q (collides with %q)", k, prevKey)
				}
				seen[norm] = k
				normalized[norm] = v.Clone()
				c.Sources["groupPresets."+norm] = source
			}
			c.GroupPresets = normalized
		}
	}

	// Theme merge (supports named presets, external themes, auto/dark/light mode,
	// transparent backgrounds, and partial overrides across global & project).
	if _, themeRaw, ok := findKey(rawMap, "theme"); ok && len(themeRaw) > 0 {
		var choice struct {
			Name  string `json:"name"`
			Mode  string `json:"mode"`
			Dark  string `json:"dark"`
			Light string `json:"light"`
		}
		if err := json.Unmarshal(themeRaw, &choice); err != nil {
			return fmt.Errorf("theme: %w", err)
		}
		if len(allPresets) == 0 {
			allPresets = ThemePresets()
		}
		baseTheme := prevTheme.Clone()
		targetName := strings.TrimSpace(choice.Name)
		mode := strings.ToLower(strings.TrimSpace(choice.Mode))
		if targetName == "" && mode == "auto" {
			targetName = "auto"
		}
		if targetName != "" {
			preset, found := findThemeInPresets(allPresets, targetName)
			if !found {
				return fmt.Errorf("unknown theme %q", targetName)
			}
			baseTheme = preset.Theme.Clone()
			if err := json.Unmarshal(themeRaw, &baseTheme); err != nil {
				return fmt.Errorf("theme: %w", err)
			}
			if baseTheme.Name == "" {
				baseTheme.Name = preset.Theme.Name
			}
		} else if mode == "dark" || mode == "light" {
			target := strings.TrimSpace(choice.Dark)
			if target == "" {
				target = "dodo"
			}
			if mode == "light" {
				target = strings.TrimSpace(choice.Light)
				if target == "" {
					target = "github-light"
				}
			}
			if preset, found := findThemeInPresets(allPresets, target); found {
				baseTheme = preset.Theme.Clone()
			}
			if err := json.Unmarshal(themeRaw, &baseTheme); err != nil {
				return fmt.Errorf("theme: %w", err)
			}
		} else {
			if err := json.Unmarshal(themeRaw, &baseTheme); err != nil {
				return fmt.Errorf("theme: %w", err)
			}
		}
		if err := validateTheme(&baseTheme, allPresets); err != nil {
			return err
		}
		c.Theme = baseTheme
	} else {
		c.Theme = prevTheme
	}

	// Agents per-key merge onto previous layer (which starts from DefaultAgents).
	if _, agentsRaw, ok := findKey(rawMap, "agents"); ok && len(agentsRaw) > 0 {
		var rawAgents map[string]json.RawMessage
		if err := json.Unmarshal(agentsRaw, &rawAgents); err != nil {
			return fmt.Errorf("agents: %w", err)
		}
		baseAgents := prevAgents
		if len(baseAgents) == 0 {
			baseAgents = DefaultAgents()
		}
		merged := cloneAgentsMap(baseAgents)
		if merged == nil {
			merged = make(map[string]AgentConfig, len(rawAgents))
		}
		defaults := DefaultAgents()
		for key, itemRaw := range rawAgents {
			ag, existed := merged[key]
			if !existed {
				ag = defaults[key]
			}
			if err := json.Unmarshal(itemRaw, &ag); err != nil {
				return fmt.Errorf("agents.%s: %w", key, err)
			}
			merged[key] = ag
		}
		c.Agents = merged
	} else {
		c.Agents = prevAgents
	}

	// Bot deep merge (preserves global bot fields when project overrides a subset in trusted repos).
	if _, botRaw, ok := findKey(rawMap, "bot"); ok && len(botRaw) > 0 {
		mergedBot := prevBot.Clone()
		if err := decodeBotLayer(botRaw, &mergedBot); err != nil {
			return fmt.Errorf("bot: %w", err)
		}
		c.Bot = mergedBot
	} else {
		c.Bot = prevBot
	}

	// Bots merge by normalized profile ID when trusted project overrides/adds bots.
	if isProject {
		if _, botsRaw, ok := findKey(rawMap, "bots"); ok && len(botsRaw) > 0 {
			var projBots []BotProfile
			if err := json.Unmarshal(botsRaw, &projBots); err != nil {
				return fmt.Errorf("bots: %w", err)
			}
			merged := make([]BotProfile, len(prevBots))
			idxByID := make(map[string]int, len(prevBots))
			for i, bp := range prevBots {
				merged[i] = bp.Clone()
				if id := NormalizeBotID(bp.ID); id != "" {
					idxByID[id] = i
				}
			}
			for _, pb := range projBots {
				id := NormalizeBotID(pb.ID)
				if idx, ok := idxByID[id]; ok {
					merged[idx] = pb.Clone()
				} else {
					if id != "" {
						idxByID[id] = len(merged)
					}
					merged = append(merged, pb.Clone())
				}
			}
			c.Bots = merged
		} else {
			c.Bots = prevBots
		}
	}

	// Fold the legacy array entry into the same default that settings and
	// subsequent layers edit. Never retain two competing live defaults.
	for i, bp := range c.Bots {
		if NormalizeBotID(bp.ID) == DefaultBotID {
			if bp.Name == "" {
				bp.Name = c.Bot.Name
			}
			c.Bot = bp.ToBotConfig()
			c.Bots = append(c.Bots[:i:i], c.Bots[i+1:]...)
			for _, other := range c.Bots {
				if NormalizeBotID(other.ID) == DefaultBotID {
					return fmt.Errorf("duplicate default bot")
				}
			}
			break
		}
	}

	// Hooks: preserve previous layer hooks unless overridden; also migrate legacy nativeAgent.hooks.
	if _, _, hasTopHooks := findKey(rawMap, "hooks"); !hasTopHooks {
		c.Hooks = prevHooks
		if _, naRaw, hasNA := findKey(rawMap, "nativeAgent"); hasNA && len(naRaw) > 0 {
			var legacy struct {
				Hooks []AgentHookConfig `json:"hooks"`
			}
			if json.Unmarshal(naRaw, &legacy) == nil && len(legacy.Hooks) > 0 {
				c.Hooks = legacy.Hooks
				c.Sources["hooks"] = source
			}
		}
	}
	return nil
}
