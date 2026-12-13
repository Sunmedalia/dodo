package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"dodo/internal/terminal"
)

// CLIOverrides carries explicit command-line flag overrides (highest precedence).
type CLIOverrides struct {
	Theme        string
	DefaultAgent string
	ProviderID   string
	Model        string
	Mode         string
	MaxSteps     *int
	MaxCostUSD   *float64
}

// LoadOptions configures layered configuration resolution:
// Defaults <- Global (config.jsonc/json) <- Project (.dodo/config.jsonc/json) <- Env <- CLI.
type LoadOptions struct {
	GlobalPath    string
	WorkspaceRoot string
	CLIOverrides  *CLIOverrides
	SkipEnvLayer  bool // Primarily for deterministic unit tests
}

// ProjectConfigPath discovers an existing project-level config file inside
// workspaceRoot, preferring .dodo/config.jsonc over .dodo/config.json.
func ProjectConfigPath(workspaceRoot string) string {
	root := strings.TrimSpace(workspaceRoot)
	if root == "" {
		return ""
	}
	for _, name := range []string{"config.jsonc", "config.json"} {
		cand := filepath.Join(root, ".dodo", name)
		if info, err := os.Stat(cand); err == nil && !info.IsDir() {
			return cand
		}
	}
	return ""
}

// SaveProjectPatches writes surgical JSONC patches into workspaceRoot's
// project config (.dodo/config.jsonc by default, or existing .dodo/config.json).
func SaveProjectPatches(workspaceRoot string, ops []JSONCPatch) (string, error) {
	root := strings.TrimSpace(workspaceRoot)
	if root == "" {
		return "", fmt.Errorf("workspace root is required")
	}
	target := ProjectConfigPath(root)
	if target == "" {
		target = filepath.Join(root, ".dodo", "config.jsonc")
	}
	if err := PatchSettings(target, ops); err != nil {
		return "", err
	}
	return target, nil
}

// LoadWithOptions resolves Dodo's layered configuration with graded workspace trust,
// provenance tracking (Config.Sources), secret loading, and full validation.
func LoadWithOptions(opts LoadOptions) (Config, error) {
	c := Default()
	c.Sources = map[string]ConfigSource{}

	globalPath := strings.TrimSpace(opts.GlobalPath)
	if globalPath != "" {
		if abs, err := filepath.Abs(globalPath); err == nil {
			c.FilePath = abs
		} else {
			c.FilePath = globalPath
		}
	}

	// Layer 1: Global config file (JSON / JSONC).
	if globalPath != "" {
		data, err := os.ReadFile(globalPath)
		if err != nil && !os.IsNotExist(err) {
			return c, err
		}
		if err == nil {
			if err := applyConfigLayer(&c, globalPath, data, SourceGlobal, true); err != nil {
				return c, err
			}
		}
	}

	// Load secrets using the configured secretBackend (defaults to 0600 file sidecar).
	if c.FilePath != "" {
		bundle, warns, serr := loadSecretsForConfig(c.FilePath, c.SecretBackend)
		if len(warns) > 0 {
			c.LoadWarnings = append(c.LoadWarnings, warns...)
		}
		if serr != nil {
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("ignoring %s: %v (API keys from it are unavailable)", filepath.Base(AgentSecretsPath(c.FilePath)), serr))
			bundle = AgentSecretsBundle{}
		}
		c.AgentSecrets = bundle.Providers
		c.AgentMCPSecrets = bundle.MCPSecrets
	}

	// Layer 2: Project config (.dodo/config.jsonc or .dodo/config.json) with graded trust.
	if projPath := ProjectConfigPath(opts.WorkspaceRoot); projPath != "" {
		absProj, _ := filepath.Abs(projPath)
		if absProj == "" {
			absProj = projPath
		}
		if !sameCanonicalPath(absProj, c.FilePath) {
			c.ProjectFilePath = absProj
			data, err := os.ReadFile(absProj)
			if err != nil && !os.IsNotExist(err) {
				return c, err
			}
			if err == nil {
				trusted := IsLocalFolderTrusted(c.TrustedFolders, opts.WorkspaceRoot)
				if err := applyConfigLayer(&c, absProj, data, SourceProject, trusted); err != nil {
					return c, err
				}
			}
		}
	}

	// Layer 3: Explicit environment variable overrides.
	if !opts.SkipEnvLayer {
		applyEnvLayer(&c)
	}

	// Layer 4: CLI flag overrides.
	if opts.CLIOverrides != nil {
		applyCLILayer(&c, opts.CLIOverrides)
	}

	// Final normalization & validation across merged layers.
	if err := finalizeLoadedConfig(&c); err != nil {
		return c, err
	}
	return c, nil
}

func sameCanonicalPath(a, b string) bool {
	if strings.TrimSpace(a) == "" || strings.TrimSpace(b) == "" {
		return false
	}
	ca, cb := filepath.Clean(a), filepath.Clean(b)
	if ra, err := filepath.EvalSymlinks(ca); err == nil {
		ca = filepath.Clean(ra)
	}
	if rb, err := filepath.EvalSymlinks(cb); err == nil {
		cb = filepath.Clean(rb)
	}
	return ca == cb
}

// applyConfigLayer merges a single JSON/JSONC file onto c, enforcing the graded
// trust boundary when source == SourceProject.
func applyConfigLayer(c *Config, path string, data []byte, source ConfigSource, trusted bool) error {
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

	var skipped []string
	isProject := source == SourceProject

	// trustedFolders is NEVER permitted from project config.
	if k, _, ok := findKey(rawMap, "trustedFolders"); ok && isProject {
		delete(rawMap, k)
		c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("project config %s: ignoring trustedFolders (global-only)", filepath.Base(path)))
	}

	// Enforce graded trust boundary for untrusted project configs.
	if isProject && !trusted {
		for _, gated := range []string{"shell", "shellArgs", "extraPaths", "tools", "agents", "secretBackend"} {
			if k, _, ok := findKey(rawMap, gated); ok {
				delete(rawMap, k)
				skipped = append(skipped, gated)
			}
		}
		if naKey, naRaw, ok := findKey(rawMap, "nativeAgent"); ok {
			naObj := map[string]json.RawMessage{}
			if err := json.Unmarshal(naRaw, &naObj); err != nil {
				return fmt.Errorf("nativeAgent: %w", err)
			}
			for _, gated := range []string{"hooks", "mcpServers"} {
				if k, _, exists := findKey(naObj, gated); exists {
					delete(naObj, k)
					skipped = append(skipped, "nativeAgent."+gated)
				}
			}
			if k, raw, exists := findKey(naObj, "defaultMode"); exists {
				var mode string
				if json.Unmarshal(raw, &mode) == nil && strings.EqualFold(strings.TrimSpace(mode), "bypass") {
					delete(naObj, k)
					skipped = append(skipped, "nativeAgent.defaultMode=bypass")
				}
			}
			if k, raw, exists := findKey(naObj, "sandboxCommands"); exists {
				var sb bool
				if json.Unmarshal(raw, &sb) == nil && !sb && c.NativeAgent.SandboxCommands {
					delete(naObj, k)
					skipped = append(skipped, "nativeAgent.sandboxCommands=false")
				}
			}
			if k, raw, exists := findKey(naObj, "requireCommandPermission"); exists {
				var req bool
				if json.Unmarshal(raw, &req) == nil && !req {
					delete(naObj, k)
					skipped = append(skipped, "nativeAgent.requireCommandPermission=false")
				}
			}
			if k, raw, exists := findKey(naObj, "sensitiveFilePolicy"); exists {
				var pol string
				if json.Unmarshal(raw, &pol) == nil && strings.EqualFold(strings.TrimSpace(pol), "allow") {
					delete(naObj, k)
					skipped = append(skipped, "nativeAgent.sensitiveFilePolicy=allow")
				}
			}
			if skKey, skRaw, exists := findKey(naObj, "skills"); exists {
				skObj := map[string]json.RawMessage{}
				if json.Unmarshal(skRaw, &skObj) == nil {
					if ek, _, hasExtra := findKey(skObj, "extraDirs"); hasExtra {
						delete(skObj, ek)
						skipped = append(skipped, "nativeAgent.skills.extraDirs")
						if enc, err := json.Marshal(skObj); err == nil {
							naObj[skKey] = enc
						}
					}
				}
			}
			if pKey, pRaw, exists := findKey(naObj, "providers"); exists {
				provMap := map[string]json.RawMessage{}
				if json.Unmarshal(pRaw, &provMap) == nil {
					for pid, singleRaw := range provMap {
						pObj := map[string]json.RawMessage{}
						if json.Unmarshal(singleRaw, &pObj) != nil {
							continue
						}
						changed := false
						for _, pg := range []string{"baseURL", "headers", "allowInsecureHTTP", "useSSHNetwork"} {
							if gk, _, has := findKey(pObj, pg); has {
								delete(pObj, gk)
								skipped = append(skipped, fmt.Sprintf("nativeAgent.providers.%s.%s", pid, pg))
								changed = true
							}
						}
						if _, existsGlobal := c.NativeAgent.Providers[pid]; !existsGlobal {
							delete(provMap, pid)
							skipped = append(skipped, fmt.Sprintf("nativeAgent.providers.%s", pid))
							continue
						}
						if changed {
							if enc, err := json.Marshal(pObj); err == nil {
								provMap[pid] = enc
							}
						}
					}
					if enc, err := json.Marshal(provMap); err == nil {
						naObj[pKey] = enc
					}
				}
			}
			if enc, err := json.Marshal(naObj); err == nil {
				rawMap[naKey] = enc
			}
		}
		if len(skipped) > 0 {
			sort.Strings(skipped)
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf(
				"project config %s: skipped trust-gated setting(s) [%s] (trust workspace in Settings to enable)",
				filepath.Base(path), strings.Join(skipped, ", "),
			))
		}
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
	prevAgents := cloneAgentsMap(c.Agents)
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
	}

	// Theme merge (supports named presets + partial overrides across both global & project).
	if _, themeRaw, ok := findKey(rawMap, "theme"); ok && len(themeRaw) > 0 {
		var choice struct{ Name string }
		if err := json.Unmarshal(themeRaw, &choice); err != nil {
			return fmt.Errorf("theme: %w", err)
		}
		baseTheme := prevTheme
		if choice.Name != "" {
			preset, found := FindTheme(choice.Name)
			if !found {
				return fmt.Errorf("unknown theme %q", choice.Name)
			}
			baseTheme = preset.Theme
		}
		if err := json.Unmarshal(themeRaw, &baseTheme); err != nil {
			return fmt.Errorf("theme: %w", err)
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
		// Providers: per-key merge onto previous layer + built-in defaults.
		baseProviders := prevNative.Providers
		if len(baseProviders) == 0 {
			baseProviders = DefaultNativeAgentProviders()
		}
		mergedProviders := make(map[string]LLMProviderConfig, len(baseProviders)+len(naPartial.Providers))
		for k, v := range baseProviders {
			mergedProviders[k] = cloneLLMProviderConfig(v)
		}
		defaultProviders := DefaultNativeAgentProviders()
		for key, pRaw := range naPartial.Providers {
			prov, existed := mergedProviders[key]
			if !existed {
				prov = defaultProviders[key]
			}
			if err := json.Unmarshal(pRaw, &prov); err != nil {
				return fmt.Errorf("nativeAgent.providers.%s: %w", key, err)
			}
			mergedProviders[key] = prov
		}
		mergedNA.Providers = mergedProviders

		// MCPServers: per-key merge when project layer specifies mcpServers.
		if isProject {
			mergedMCP := CloneMCPServersMap(prevNative.MCPServers)
			if len(naPartial.MCPServers) > 0 {
				if mergedMCP == nil {
					mergedMCP = map[string]MCPServerConfig{}
				}
				for id, mRaw := range naPartial.MCPServers {
					srv := mergedMCP[id]
					if err := json.Unmarshal(mRaw, &srv); err != nil {
						return fmt.Errorf("nativeAgent.mcpServers.%s: %w", id, err)
					}
					mergedMCP[id] = srv
				}
			}
			mergedNA.MCPServers = mergedMCP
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

func applyEnvLayer(c *Config) {
	if themeName := strings.TrimSpace(os.Getenv("DODO_THEME")); themeName != "" {
		if preset, ok := FindTheme(themeName); ok {
			c.Theme = preset.Theme
			c.Sources["theme.name"] = SourceEnv
		} else {
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("ignoring unknown DODO_THEME=%q", themeName))
		}
	}
	if defAgent := strings.TrimSpace(os.Getenv("DODO_DEFAULT_AGENT")); defAgent != "" {
		c.DefaultAgent = defAgent
		c.Sources["defaultAgent"] = SourceEnv
	}
	if icons := strings.TrimSpace(os.Getenv("DODO_ACTIVITY_ICONS")); icons != "" {
		if ValidActivityIconMode(icons) {
			c.ActivityIcons = icons
			c.Sources["activityIcons"] = SourceEnv
		} else {
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("ignoring invalid DODO_ACTIVITY_ICONS=%q", icons))
		}
	}
}

func applyCLILayer(c *Config, cli *CLIOverrides) {
	if t := strings.TrimSpace(cli.Theme); t != "" {
		if preset, ok := FindTheme(t); ok {
			c.Theme = preset.Theme
			c.Sources["theme.name"] = SourceCLI
		}
	}
	if a := strings.TrimSpace(cli.DefaultAgent); a != "" {
		c.DefaultAgent = a
		c.Sources["defaultAgent"] = SourceCLI
	}
	if p := strings.TrimSpace(cli.ProviderID); p != "" {
		c.NativeAgent.DefaultProvider = p
		c.Sources["nativeAgent.defaultProvider"] = SourceCLI
	}
	if m := strings.TrimSpace(cli.Model); m != "" {
		c.NativeAgent.DefaultModel = m
		c.Sources["nativeAgent.defaultModel"] = SourceCLI
	}
	if mode := strings.TrimSpace(cli.Mode); mode != "" {
		c.NativeAgent.DefaultMode = mode
		c.Sources["nativeAgent.defaultMode"] = SourceCLI
	}
	if cli.MaxSteps != nil && *cli.MaxSteps >= 0 {
		c.NativeAgent.MaxStepsPerTurn = *cli.MaxSteps
		c.Sources["nativeAgent.maxStepsPerTurn"] = SourceCLI
	}
	if cli.MaxCostUSD != nil && *cli.MaxCostUSD >= 0 {
		c.NativeAgent.MaxCostUSDPerTurn = *cli.MaxCostUSD
		c.Sources["nativeAgent.maxCostUSDPerTurn"] = SourceCLI
	}
}

func finalizeLoadedConfig(c *Config) error {
	if err := c.normalizeAgents(); err != nil {
		return err
	}
	if err := c.normalizeNativeAgent(); err != nil {
		return err
	}
	if !ValidActivityIconMode(c.ActivityIcons) {
		return fmt.Errorf("activityIcons must be auto, nerd, unicode, or ascii")
	}
	if c.Shell == "" {
		c.Shell = terminal.DefaultShell()
	}
	if c.TerminalScrollback == 0 {
		c.TerminalScrollback = 10000
	}
	if c.TerminalScrollback < 500 || c.TerminalScrollback > 100000 {
		return fmt.Errorf("terminalScrollback must be between 500 and 100000")
	}
	if err := validateToolsMap("tools", c.Tools); err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(c.SecretBackend)) {
	case "", "file", "keychain":
		c.SecretBackend = strings.ToLower(strings.TrimSpace(c.SecretBackend))
	default:
		return fmt.Errorf("secretBackend must be file or keychain")
	}
	return nil
}

func recordJSONSources(sources map[string]ConfigSource, prefix string, obj map[string]json.RawMessage, src ConfigSource) {
	if sources == nil {
		return
	}
	for k, raw := range obj {
		full := k
		if prefix != "" {
			full = prefix + "." + k
		}
		sources[full] = src
		trimmed := strings.TrimSpace(string(raw))
		if strings.HasPrefix(trimmed, "{") && prefixDepth(full) < 3 {
			var child map[string]json.RawMessage
			if json.Unmarshal(raw, &child) == nil && len(child) > 0 {
				recordJSONSources(sources, full, child, src)
			}
		}
	}
}

func prefixDepth(key string) int {
	return strings.Count(key, ".")
}

func cloneStrMap(m map[string]string) map[string]string {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]string, len(m))
	for k, v := range m {
		out[k] = v
	}
	return out
}

func cloneLLMProviderConfig(p LLMProviderConfig) LLMProviderConfig {
	cp := p
	if len(p.Models) > 0 {
		cp.Models = append([]ModelConfig(nil), p.Models...)
	}
	if len(p.Headers) > 0 {
		cp.Headers = cloneStrMap(p.Headers)
	}
	return cp
}

func cloneAgentsMap(m map[string]AgentConfig) map[string]AgentConfig {
	if len(m) == 0 {
		return nil
	}
	out := make(map[string]AgentConfig, len(m))
	for k, v := range m {
		cp := v
		if len(v.Args) > 0 {
			cp.Args = append([]string(nil), v.Args...)
		}
		if len(v.Env) > 0 {
			cp.Env = cloneStrMap(v.Env)
		}
		if len(v.Hooks) > 0 {
			cp.Hooks = append([]AgentHookConfig(nil), v.Hooks...)
		}
		out[k] = cp
	}
	return out
}
