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
	prevNative := CloneNativeAgentConfig(c.NativeAgent)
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

	// NativeAgent deep merge (preserves global providers/mcpServers/fields when project overrides a subset).
	if _, naRaw, ok := findKey(rawMap, "nativeAgent"); ok && len(naRaw) > 0 {
		mergedNA := CloneNativeAgentConfig(prevNative)
		mergedNA.Models = nil
		if err := json.Unmarshal(naRaw, &mergedNA); err != nil {
			return fmt.Errorf("nativeAgent: %w", err)
		}
		var naPartial struct {
			Providers  map[string]json.RawMessage `json:"providers"`
			MCPServers map[string]json.RawMessage `json:"mcpServers"`
			UI         json.RawMessage            `json:"ui"`
			Skills     json.RawMessage            `json:"skills"`
		}
		if err := json.Unmarshal(naRaw, &naPartial); err != nil {
			return fmt.Errorf("nativeAgent: %w", err)
		}
		// Providers: per-key merge onto previous layer only (no hardcoded default injection).
		mergedProviders := make(map[string]LLMProviderConfig, len(prevNative.Providers)+len(naPartial.Providers))
		for k, v := range prevNative.Providers {
			v.Models = nil
			mergedProviders[k] = CloneLLMProviderConfig(v)
		}
		for key, pRaw := range naPartial.Providers {
			prov := mergedProviders[key]
			if err := json.Unmarshal(pRaw, &prov); err != nil {
				return fmt.Errorf("nativeAgent.providers.%s: %w", key, err)
			}
			if _, existing := prevNative.Providers[key]; !existing {
				prov = decodeLegacyEndpoint(key, prov, pRaw, mergedNA.Models)
			}
			seen := map[string]bool{}
			for _, m := range prov.Models {
				if err := validateModelConfig(fmt.Sprintf("nativeAgent.providers.%s.models", key), m); err != nil {
					return err
				}
				k := modelKey(key, m.ID)
				if seen[k] {
					return fmt.Errorf("nativeAgent.providers.%s: duplicate model %q", key, m.ID)
				}
				seen[k] = true
			}
			mergedProviders[key] = prov
		}
		if len(mergedProviders) > 0 {
			mergedNA.Providers = mergedProviders
		} else {
			mergedNA.Providers = nil
		}

		// Fold legacy model declarations before applying the next layer.
		if err := validateLegacyModels(&mergedNA); err != nil {
			return err
		}
		if !isProject {
			mergedNA.importLegacyDefault()
		}
		mergedNA.migrateModels()

		// Merge only after migrating each layer independently. A project override
		// replaces its existing slot; new IDs follow inherited models.
		inherited := make(map[string][]ModelConfig, len(prevNative.Providers))
		for id, p := range prevNative.Providers {
			inherited[id] = p.Models
		}
		// A previously unresolved reference may now have a project provider.
		var unresolved []ModelConfig
		for _, m := range prevNative.Models {
			id := m.Provider
			if _, bound := mergedNA.Providers[id]; !bound {
				unresolved = append(unresolved, m)
				continue
			}
			m.Provider = ""
			inherited[id] = append(inherited[id], m)
		}
		for id, models := range inherited {
			p := mergedNA.Providers[id]
			p.Models = mergeLayerModels(models, p.Models)
			mergedNA.Providers[id] = p
		}
		mergedNA.Models = mergeLayerModels(unresolved, mergedNA.Models)

		// MCPServers: project-level .dodo/config.json(c) mcpServers MUST stay
		// workspace-scoped in c.ProjectMCPServers and NEVER merge into global
		// c.NativeAgent.MCPServers (which would bypass WorkspaceScope env scrubbing
		// and allow hijacking global BoundMCPSecret entries).
		if isProject {
			mergedNA.MCPServers = CloneMCPServersMap(prevNative.MCPServers)
			if len(naPartial.MCPServers) > 0 {
				projMCP := make(map[string]MCPServerConfig, len(naPartial.MCPServers))
				for id, mRaw := range naPartial.MCPServers {
					var srv MCPServerConfig
					if err := json.Unmarshal(mRaw, &srv); err != nil {
						return fmt.Errorf("nativeAgent.mcpServers.%s: %w", id, err)
					}
					projMCP[id] = srv
				}
				c.ProjectMCPServers = projMCP
			}
		}

		// UI & Skills: merge onto prevNative so partial project UI overrides don't clear sibling fields.
		if isProject {
			ui := prevNative.UI
			if len(naPartial.UI) > 0 {
				if err := json.Unmarshal(naPartial.UI, &ui); err != nil {
					return fmt.Errorf("nativeAgent.ui: %w", err)
				}
			}
			mergedNA.UI = ui

			sk := prevNative.Skills
			if len(naPartial.Skills) > 0 {
				if err := json.Unmarshal(naPartial.Skills, &sk); err != nil {
					return fmt.Errorf("nativeAgent.skills: %w", err)
				}
			}
			mergedNA.Skills = sk
		}
		c.NativeAgent = mergedNA
	} else {
		c.NativeAgent = prevNative
	}
	return nil
}
