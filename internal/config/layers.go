package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"dodo/internal/toolpath"
)

// CLIOverrides carries explicit command-line flag overrides (highest precedence).
type CLIOverrides struct {
	Theme        string
	DefaultAgent string
	ClientMode   string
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

	// Load external themes alongside global config so both global and project
	// layers can reference user-installed custom themes.
	var allPresets []ThemePreset
	if c.FilePath != "" {
		externals, themeWarns := LoadExternalThemes(c.FilePath)
		if len(themeWarns) > 0 {
			c.LoadWarnings = append(c.LoadWarnings, themeWarns...)
		}
		allPresets = mergeThemePresets(ThemePresets(), externals)
	} else {
		allPresets = ThemePresets()
	}

	// Layer 1: Global config file (JSON / JSONC).
	if globalPath != "" {
		data, err := os.ReadFile(globalPath)
		if err != nil && !os.IsNotExist(err) {
			return c, err
		}
		if err == nil {
			if err := applyConfigLayer(&c, globalPath, data, SourceGlobal, true, allPresets); err != nil {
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
				if err := applyConfigLayer(&c, absProj, data, SourceProject, trusted, allPresets); err != nil {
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

// deleteAllFold removes every key in m matching name case-insensitively and
// reports whether at least one matching key was removed.
func deleteAllFold(m map[string]json.RawMessage, name string) bool {
	removed := false
	for k := range m {
		if strings.EqualFold(k, name) {
			delete(m, k)
			removed = true
		}
	}
	return removed
}

// lookupCanonicalFold returns the canonical key name matching k under Unicode
// strings.EqualFold (matching Go's encoding/json struct field matching, which
// also folds U+017F 'ſ' -> 's' and U+212A 'K' -> 'k').
func lookupCanonicalFold(k string, canonList []string) (string, bool) {
	for _, c := range canonList {
		if strings.EqualFold(k, c) {
			return c, true
		}
	}
	return "", false
}

// canonicalizeKnownKeys rewrites keys in m to their canonical casing using
// knownKeys under Unicode strings.EqualFold and detects duplicate keys that
// collide under EqualFold (which Go's encoding/json would match unpredictably).
// Colliding keys are omitted from out and returned in collisions.
func canonicalizeKnownKeys(m map[string]json.RawMessage, knownKeys []string) (out map[string]json.RawMessage, collisions []string) {
	out = make(map[string]json.RawMessage, len(m))
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	type group struct {
		rep   string
		count int
	}
	var groups []group
	keyGroup := make([]int, len(keys))
	for i, k := range keys {
		found := -1
		for gi := range groups {
			if strings.EqualFold(k, groups[gi].rep) {
				found = gi
				break
			}
		}
		if found < 0 {
			rep := k
			if canon, ok := lookupCanonicalFold(k, knownKeys); ok {
				rep = canon
			}
			groups = append(groups, group{rep: rep, count: 1})
			keyGroup[i] = len(groups) - 1
		} else {
			groups[found].count++
			keyGroup[i] = found
		}
	}

	seenCol := map[string]bool{}
	for i, k := range keys {
		g := groups[keyGroup[i]]
		if g.count > 1 {
			if !seenCol[g.rep] {
				seenCol[g.rep] = true
				collisions = append(collisions, g.rep)
			}
			continue
		}
		if canon, ok := lookupCanonicalFold(k, knownKeys); ok {
			out[canon] = m[k]
		} else {
			out[k] = m[k]
		}
	}
	sort.Strings(collisions)
	return out, collisions
}

var (
	topLevelCanonicalKeys = []string{
		"$schema", "userName", "activityIcons", "mouseCapture", "sidebarShowPanes", "sidebarLayout", "desktopNotifications", "trustedFolders",
		"shell", "shellArgs", "shellIntegration", "terminalScrollback", "terminalNotificationsInbox",
		"sessionRestore", "windowSizePolicy", "multiClientMode", "clientMode", "extraPaths", "tools", "theme",
		"keybindings", "worktree", "scripts", "agents", "defaultAgent", "groupPresets", "agentReview", "nativeAgent", "secretBackend",
	}
	untrustedTopAllowlist = []string{
		"$schema", "activityIcons", "mouseCapture", "sidebarShowPanes", "sidebarLayout", "desktopNotifications", "terminalScrollback",
		"terminalNotificationsInbox", "windowSizePolicy", "multiClientMode", "clientMode",
		"theme", "agentReview", "nativeAgent",
	}
	themeAllowlist = []string{
		"name", "mode", "dark", "light", "background", "foreground", "accent", "syntax",
		"success", "warning", "danger", "info",
		"diffAddBg", "diffAddFg", "diffDelBg", "diffDelFg",
		"surface", "raised", "chromeBg", "muted", "disabled", "border", "selection",
		"ansi", "overrides",
	}
	agentReviewAllowlist = []string{
		"autoSaveOnReject", "autoAttachContext", "defaultViewMode",
	}
	nativeAgentCanonicalKeys = []string{
		"backgroundCompaction", "enabled", "defaultProvider", "defaultModel",
		"subagentProvider", "subagentModel", "compactionProvider", "compactionModel",
		"fallbackModels", "promptCacheTTL", "messageCacheTTL", "mcpDeferredLoading", "defaultMode", "reasoningEffort",
		"contextWindow", "maxInputTokens", "maxOutputTokens", "maxStepsPerTurn", "maxCostUSDPerTurn",
		"goalMaxIterations", "loopDefaultMaxIterations",
		"autoCompact", "compactionThreshold", "autoVerify", "enableRepoMap", "sandboxCommands",
		"sensitiveFilePolicy", "requireCommandPermission", "permissionTimeoutSec",
		"providers", "models", "hooks", "mcpServers", "web", "skills", "ui",
	}
	untrustedNativeSafeScalarKeys = []string{
		"backgroundCompaction", "enabled", "defaultProvider", "defaultModel",
		"subagentProvider", "subagentModel", "compactionProvider", "compactionModel",
		"promptCacheTTL", "messageCacheTTL", "mcpDeferredLoading", "reasoningEffort",
		"contextWindow", "maxInputTokens", "maxOutputTokens", "maxStepsPerTurn", "maxCostUSDPerTurn",
		"goalMaxIterations", "loopDefaultMaxIterations",
		"autoCompact", "compactionThreshold", "autoVerify", "enableRepoMap", "permissionTimeoutSec",
	}
	nativeUIAllowlist     = []string{"thinkingDisplay", "showToolArgs", "showTimestamps", "showTokenSpeed"}
	nativeWebCanonical    = []string{"enabled", "searchProvider", "requirePermission", "timeoutSeconds", "maxResults"}
	nativeSkillsCanonical = []string{"disabled", "extraDirs", "disableCompatDirs"}
	nativeSkillsUntrusted = []string{"disabled", "disableCompatDirs"}
	providerCanonicalKeys = []string{
		"preset", "kind", "name", "baseURL", "apiKeyEnv", "defaultModel", "contextWindow",
		"maxInputTokens", "maxOutputTokens", "models", "headers", "useSSHNetwork", "allowInsecureHTTP",
		"timeoutSec", "promptCacheTTL", "messageCacheTTL", "promptCacheKey", "disabled",
	}
	untrustedProviderAllowlist = []string{
		"name", "defaultModel", "contextWindow", "maxInputTokens", "maxOutputTokens", "models", "timeoutSec", "promptCacheTTL", "messageCacheTTL", "promptCacheKey", "disabled",
	}
	acpAgentCanonicalKeys = []string{
		"name", "command", "args", "env", "initTimeoutSec", "permissionTimeoutSec",
		"sensitiveFilePolicy", "enableFS", "enableTerminal", "requireTerminalPermission",
		"hooks", "inheritHooks", "disabled",
	}
)

func applyEnvLayer(c *Config) {
	if themeName := strings.TrimSpace(os.Getenv("DODO_THEME")); themeName != "" {
		if preset, ok := FindThemeInConfig(c.FilePath, themeName); ok {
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
	if userName := strings.TrimSpace(os.Getenv("DODO_USER_NAME")); userName != "" {
		if err := ValidateUserName(userName); err == nil {
			c.UserName = SanitizeUserName(userName)
			c.Sources["userName"] = SourceEnv
		} else {
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("ignoring invalid DODO_USER_NAME=%q: %v", userName, err))
		}
	}
	if icons := strings.TrimSpace(os.Getenv("DODO_ACTIVITY_ICONS")); icons != "" {
		if ValidActivityIconMode(icons) {
			c.ActivityIcons = icons
			c.Sources["activityIcons"] = SourceEnv
		} else {
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("ignoring invalid DODO_ACTIVITY_ICONS=%q", icons))
		}
	}
	if clientMode := strings.TrimSpace(os.Getenv("DODO_CLIENT_MODE")); clientMode != "" {
		if norm, err := NormalizeClientMode(clientMode); err == nil {
			c.ClientMode = norm
			c.Sources["clientMode"] = SourceEnv
		} else {
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("ignoring invalid DODO_CLIENT_MODE=%q: %v", clientMode, err))
		}
	}
}

func applyCLILayer(c *Config, cli *CLIOverrides) {
	if t := strings.TrimSpace(cli.Theme); t != "" {
		if preset, ok := FindThemeInConfig(c.FilePath, t); ok {
			c.Theme = preset.Theme
			c.Sources["theme.name"] = SourceCLI
		}
	}
	if a := strings.TrimSpace(cli.DefaultAgent); a != "" {
		c.DefaultAgent = a
		c.Sources["defaultAgent"] = SourceCLI
	}
	if cm := strings.TrimSpace(cli.ClientMode); cm != "" {
		c.ClientMode = cm
		c.Sources["clientMode"] = SourceCLI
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
	for id, srv := range c.ProjectMCPServers {
		if err := ValidateMCPServerConfig(id, srv); err != nil {
			return fmt.Errorf("project nativeAgent.mcpServers.%s: %w", id, err)
		}
	}
	if err := ValidateWorktreeConfig(c.Worktree); err != nil {
		return err
	}
	if err := ValidateProjectScripts(c.Scripts); err != nil {
		return err
	}
	if err := ValidateGroupPresets(c.GroupPresets); err != nil {
		return err
	}
	if strings.TrimSpace(c.UserName) != "" {
		if err := ValidateUserName(c.UserName); err != nil {
			return err
		}
		c.UserName = SanitizeUserName(c.UserName)
	}
	if !ValidActivityIconMode(c.ActivityIcons) {
		return fmt.Errorf("activityIcons must be auto, nerd, unicode, or ascii")
	}
	if !ValidDesktopNotificationMode(c.DesktopNotifications) {
		return fmt.Errorf("desktopNotifications must be auto, always, or off")
	}
	switch strings.ToLower(strings.TrimSpace(c.SidebarLayout)) {
	case "", SidebarLayoutStacked:
		c.SidebarLayout = SidebarLayoutStacked
	case SidebarLayoutTabs:
		c.SidebarLayout = SidebarLayoutTabs
	default:
		return fmt.Errorf("sidebarLayout must be stacked or tabs")
	}
	if c.Shell == "" {
		c.Shell = toolpath.DefaultShell()
	}
	if c.TerminalScrollback == 0 {
		c.TerminalScrollback = 10000
	}
	if c.TerminalScrollback < 500 || c.TerminalScrollback > 100000 {
		return fmt.Errorf("terminalScrollback must be between 500 and 100000")
	}
	switch strings.ToLower(strings.TrimSpace(c.SessionRestore)) {
	case "", "prompt":
		c.SessionRestore = "prompt"
	case "auto", "off":
		c.SessionRestore = strings.ToLower(strings.TrimSpace(c.SessionRestore))
	default:
		return fmt.Errorf("sessionRestore must be auto, prompt, or off")
	}
	switch strings.ToLower(strings.TrimSpace(c.WindowSizePolicy)) {
	case "", "smallest":
		c.WindowSizePolicy = "smallest"
	case "latest":
		c.WindowSizePolicy = "latest"
	default:
		return fmt.Errorf("windowSizePolicy must be smallest or latest")
	}
	switch strings.ToLower(strings.TrimSpace(c.MultiClientMode)) {
	case "", "mirror":
		c.MultiClientMode = "mirror"
	case "independent":
		c.MultiClientMode = "independent"
	default:
		return fmt.Errorf("multiClientMode must be mirror or independent")
	}
	normClientMode, err := NormalizeClientMode(c.ClientMode)
	if err != nil {
		return err
	}
	c.ClientMode = normClientMode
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

func mergeLayerModels(inherited, project []ModelConfig) []ModelConfig {
	if len(inherited) == 0 {
		return project
	}
	out := make([]ModelConfig, 0, len(inherited)+len(project))
	indexes := make(map[string]int, len(inherited))
	for _, m := range inherited {
		indexes[modelKey(m.Provider, m.ID)] = len(out)
		out = append(out, cloneModelConfig(m))
	}
	for _, m := range project {
		if i, ok := indexes[modelKey(m.Provider, m.ID)]; ok {
			out[i] = m
		} else {
			out = append(out, m)
		}
	}
	return out
}
