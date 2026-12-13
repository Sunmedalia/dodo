package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"dodo/internal/terminal"
	"dodo/internal/toolpath"
)

func ValidActivityIconMode(mode string) bool {
	switch mode {
	case "auto", "nerd", "unicode", "ascii":
		return true
	}
	return false
}

func ResolveActivityIcons(mode string, caps terminal.IconCapabilities) string {
	if caps.ExplicitOverride && (caps.ActivityIcons == "nerd" || caps.ActivityIcons == "unicode" || caps.ActivityIcons == "ascii") {
		return caps.ActivityIcons
	}
	switch mode {
	case "nerd", "unicode", "ascii":
		return mode
	}
	if caps.ActivityIcons == "nerd" || caps.ActivityIcons == "unicode" || caps.ActivityIcons == "ascii" {
		return caps.ActivityIcons
	}
	return "unicode"
}

type Theme struct {
	Name       string            `json:"name,omitempty"`
	Mode       string            `json:"mode,omitempty"`       // "", "auto", "dark", "light"
	Dark       string            `json:"dark,omitempty"`       // theme name when auto/dark resolves to dark (default "dodo")
	Light      string            `json:"light,omitempty"`      // theme name when auto/light resolves to light (default "dodo-paper")
	Background string            `json:"background,omitempty"` // "#RRGGBB" or "transparent"
	Foreground string            `json:"foreground,omitempty"` // "#RRGGBB"
	Accent     string            `json:"accent,omitempty"`     // "#RRGGBB"
	Success    string            `json:"success,omitempty"`
	Warning    string            `json:"warning,omitempty"`
	Danger     string            `json:"danger,omitempty"`
	Info       string            `json:"info,omitempty"`
	DiffAddBG  string            `json:"diffAddBg,omitempty"`
	DiffAddFG  string            `json:"diffAddFg,omitempty"`
	DiffDelBG  string            `json:"diffDelBg,omitempty"`
	DiffDelFG  string            `json:"diffDelFg,omitempty"`
	Surface    string            `json:"surface,omitempty"`
	Raised     string            `json:"raised,omitempty"`
	ChromeBG   string            `json:"chromeBg,omitempty"`
	Muted      string            `json:"muted,omitempty"`
	Disabled   string            `json:"disabled,omitempty"`
	Border     string            `json:"border,omitempty"`
	Selection  string            `json:"selection,omitempty"`
	ANSI       [16]string        `json:"ansi,omitempty"`
	Overrides  map[string]string `json:"overrides,omitempty"`
}

// Config holds the streamlined dodo workbench configuration.
// Unknown JSON keys from earlier IDE/Remote versions are silently ignored on Load.
type Config struct {
	FilePath           string                    `json:"-"`
	ActivityIcons      string                    `json:"activityIcons"`
	MouseCapture       bool                      `json:"mouseCapture"`
	TrustedFolders     []string                  `json:"trustedFolders,omitempty"`
	Shell              string                    `json:"shell"`
	ShellArgs          []string                  `json:"shellArgs,omitempty"`
	TerminalScrollback int                       `json:"terminalScrollback,omitempty"`
	ExtraPaths         []string                  `json:"extraPaths,omitempty"`
	Tools              map[string]string         `json:"tools,omitempty"`
	Theme              Theme                     `json:"theme"`
	Keybindings        map[string]string         `json:"keybindings,omitempty"`
	Agents             map[string]AgentConfig    `json:"agents,omitempty"`
	DefaultAgent       string                    `json:"defaultAgent,omitempty"`
	AgentReview        AgentReviewConfig         `json:"agentReview,omitempty"`
	NativeAgent        NativeAgentConfig         `json:"nativeAgent,omitempty"`
	AgentSecrets       map[string]string         `json:"-"`
	AgentMCPSecrets    map[string]BoundMCPSecret `json:"-"`
	LoadWarnings       []string                  `json:"-"`
}

func Default() Config {
	sh := terminal.DefaultShell()
	return Config{
		ActivityIcons:      "auto",
		MouseCapture:       true,
		Shell:              sh,
		TerminalScrollback: 10000,
		Theme:              ThemePresets()[0].Theme,
		Keybindings:        map[string]string{},
		Agents:             DefaultAgents(),
		NativeAgent:        DefaultNativeAgentConfig(),
	}
}

func Path() string {
	dir, err := os.UserConfigDir()
	if err != nil {
		dir = "."
	}
	return filepath.Join(dir, "dodo", "config.json")
}

func Load(path string) (Config, error) {
	c := Default()
	c.FilePath, _ = filepath.Abs(path)
	secretBundle, serr := LoadAllAgentSecrets(c.FilePath)
	if serr != nil {
		c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("ignoring %s: %v (API keys from it are unavailable)", filepath.Base(AgentSecretsPath(c.FilePath)), serr))
		secretBundle = AgentSecretsBundle{}
	}
	c.AgentSecrets = secretBundle.Providers
	c.AgentMCPSecrets = secretBundle.MCPSecrets
	externals, themeWarns := LoadExternalThemes(c.FilePath)
	if len(themeWarns) > 0 {
		c.LoadWarnings = append(c.LoadWarnings, themeWarns...)
	}
	allPresets := mergeThemePresets(ThemePresets(), externals)
	data, err := os.ReadFile(path)
	if os.IsNotExist(err) {
		return c, nil
	}
	if err != nil {
		return c, err
	}
	if err = json.Unmarshal(data, &c); err != nil {
		return c, fmt.Errorf("config: %w", err)
	}
	defaultAgents := DefaultAgents()
	var partial struct {
		Agents      map[string]json.RawMessage `json:"agents"`
		NativeAgent *struct {
			Providers map[string]json.RawMessage `json:"providers"`
		} `json:"nativeAgent"`
		Theme json.RawMessage `json:"theme"`
	}
	if err = json.Unmarshal(data, &partial); err != nil {
		return c, err
	}
	if len(partial.Theme) > 0 {
		var choice struct {
			Name  string `json:"name"`
			Mode  string `json:"mode"`
			Dark  string `json:"dark"`
			Light string `json:"light"`
		}
		if err = json.Unmarshal(partial.Theme, &choice); err != nil {
			return c, fmt.Errorf("theme: %w", err)
		}
		targetName := strings.TrimSpace(choice.Name)
		mode := strings.ToLower(strings.TrimSpace(choice.Mode))
		if targetName == "" && mode == "auto" {
			targetName = "auto"
		}
		if targetName != "" {
			preset, ok := findThemeInPresets(allPresets, targetName)
			if !ok {
				return c, fmt.Errorf("unknown theme %q", targetName)
			}
			c.Theme = preset.Theme.Clone()
			if err = json.Unmarshal(partial.Theme, &c.Theme); err != nil {
				return c, fmt.Errorf("theme: %w", err)
			}
			if c.Theme.Name == "" {
				c.Theme.Name = preset.Theme.Name
			}
		} else if mode == "dark" || mode == "light" {
			target := strings.TrimSpace(choice.Dark)
			if target == "" {
				target = "dodo"
			}
			if mode == "light" {
				target = strings.TrimSpace(choice.Light)
				if target == "" {
					target = "dodo-paper"
				}
			}
			if preset, ok := findThemeInPresets(allPresets, target); ok {
				c.Theme = preset.Theme.Clone()
				if err = json.Unmarshal(partial.Theme, &c.Theme); err != nil {
					return c, fmt.Errorf("theme: %w", err)
				}
			}
		}
		if err = validateTheme(&c.Theme, allPresets); err != nil {
			return c, err
		}
	}
	if len(partial.Agents) > 0 {
		merged := DefaultAgents()
		for key, raw := range partial.Agents {
			agent := defaultAgents[key]
			if err = json.Unmarshal(raw, &agent); err != nil {
				return c, fmt.Errorf("agents.%s: %w", key, err)
			}
			merged[key] = agent
		}
		c.Agents = merged
	}
	if err = c.normalizeAgents(); err != nil {
		return c, err
	}
	if partial.NativeAgent != nil && len(partial.NativeAgent.Providers) > 0 {
		defaultProviders := DefaultNativeAgentProviders()
		mergedProviders := DefaultNativeAgentProviders()
		for key, raw := range partial.NativeAgent.Providers {
			prov := defaultProviders[key]
			if err = json.Unmarshal(raw, &prov); err != nil {
				return c, fmt.Errorf("nativeAgent.providers.%s: %w", key, err)
			}
			mergedProviders[key] = prov
		}
		c.NativeAgent.Providers = mergedProviders
	}
	if err = c.normalizeNativeAgent(); err != nil {
		return c, err
	}
	if !ValidActivityIconMode(c.ActivityIcons) {
		return c, fmt.Errorf("activityIcons must be auto, nerd, unicode, or ascii")
	}
	if c.Shell == "" {
		c.Shell = terminal.DefaultShell()
	}
	if c.TerminalScrollback == 0 {
		c.TerminalScrollback = 10000
	}
	if c.TerminalScrollback < 500 || c.TerminalScrollback > 100000 {
		return c, fmt.Errorf("terminalScrollback must be between 500 and 100000")
	}
	if err = validateToolsMap("tools", c.Tools); err != nil {
		return c, err
	}
	return c, nil
}

func (c Config) ToolResolverConfig(disableSystemProbe bool) toolpath.ResolverConfig {
	return toolpath.ResolverConfig{
		ExtraPaths:         append([]string(nil), c.ExtraPaths...),
		ToolOverrides:      c.Tools,
		ShellProbeMode:     toolpath.ShellProbeLogin,
		DisableSystemProbe: disableSystemProbe,
	}
}

func validateToolsMap(prefix string, tools map[string]string) error {
	for id, raw := range tools {
		s := strings.TrimSpace(raw)
		if s == "" {
			continue
		}
		if s == "~" || strings.HasPrefix(s, "~/") || (filepath.Separator == '\\' && strings.HasPrefix(s, `~\`)) {
			continue
		}
		if !strings.ContainsRune(s, '/') && (filepath.Separator == '/' || !strings.ContainsRune(s, filepath.Separator)) {
			continue
		}
		if filepath.IsAbs(s) {
			continue
		}
		return fmt.Errorf("%s.%s: must be a bare command name, absolute path, or ~/path", prefix, id)
	}
	return nil
}

func BoolPtr(v bool) *bool { return &v }

// DoctorOptions supplies workspace and resolver context to DoctorWithOptions.
type DoctorOptions struct {
	WorkspaceRoot string
	Trusted       bool
	Resolver      *toolpath.Resolver
}

func Doctor(c Config) string {
	return DoctorWithOptions(c, DoctorOptions{})
}

func DoctorWithOptions(c Config, opts DoctorOptions) string {
	r := opts.Resolver
	if r == nil {
		r = toolpath.NewResolver(c.ToolResolverConfig(false))
	}
	out := "dodo environment check\n\nCore tools:\n"
	for _, tool := range []struct {
		id   string
		name string
	}{
		{"git", "git"},
		{"rg", "rg"},
		{"", c.Shell},
	} {
		cmdName := strings.TrimSpace(tool.name)
		if cmdName == "" {
			continue
		}
		res, e := r.Resolve(toolpath.ResolveRequest{
			ToolID:  tool.id,
			Primary: toolpath.Candidate{Command: cmdName},
		})
		if e != nil {
			out += fmt.Sprintf("  %-22s MISSING\n", cmdName)
		} else {
			out += fmt.Sprintf("  %-22s %s %s\n", cmdName, res.Path, res.Tag())
		}
	}

	out += "\ndodo (built-in agent):\n"
	if !c.NativeAgent.IsEnabled() {
		out += "  Status:                disabled (nativeAgent.enabled = false)\n"
	}
	provID, provCfg, model := ResolveActiveNativeProvider(c.NativeAgent, c.AgentSecrets)
	if provID != "" {
		_, keySrc := ResolveProviderAPIKey(provID, provCfg, c.AgentSecrets)
		if keySrc == "" {
			keySrc = "no key needed / unconfigured"
		}
		effort := c.NativeAgent.ReasoningEffort
		if effort == "" {
			effort = "default"
		}
		out += fmt.Sprintf("  Active provider:       %s (%s) [%s]\n", provID, model, keySrc)
		out += fmt.Sprintf("  Mode / Effort / UI:    %s · effort=%s · thinking=%s\n",
			c.NativeAgent.EffectiveMode(), effort, c.NativeAgent.UI.EffectiveThinkingDisplay())
		if c.NativeAgent.SubagentProvider != "" || c.NativeAgent.SubagentModel != "" {
			out += fmt.Sprintf("  Subagent override:     %s / %s\n", c.NativeAgent.SubagentProvider, c.NativeAgent.SubagentModel)
		}
		out += fmt.Sprintf("  MCP / Hooks / Skills:  %d MCP server(s), %d hook(s), %d disabled skill(s)\n",
			len(c.NativeAgent.MCPServers), len(c.NativeAgent.Hooks), len(c.NativeAgent.Skills.Disabled))
	} else {
		out += "  Active provider:       not configured (set ANTHROPIC_API_KEY / OPENAI_API_KEY / GEMINI_API_KEY or configure in TUI)\n"
	}
	providers := c.NativeAgent.Providers
	if len(providers) == 0 {
		providers = DefaultNativeAgentProviders()
	}
	out += "\nConfigured LLM Providers:\n"
	for _, id := range SortedProviderIDs(providers) {
		p := providers[id]
		if p.Disabled {
			out += fmt.Sprintf("  %-22s disabled\n", id)
			continue
		}
		_, src := ResolveProviderAPIKey(id, p, c.AgentSecrets)
		if src == "" {
			if id == "ollama" {
				src = "local"
			} else {
				src = "no key"
			}
		}
		marker := " "
		if id == provID {
			marker = "*"
		}
		out += fmt.Sprintf(" %s%-21s %-16s model=%-22s [%s]\n", marker, id, p.Kind, p.DefaultModel, src)
	}
	if len(c.LoadWarnings) > 0 {
		out += "\nConfig Warnings:\n"
		for _, w := range c.LoadWarnings {
			out += "  ! " + w + "\n"
		}
	}

	out += "\nExternal ACP Agents:\n"
	for _, id := range SortedAgentIDs(c.Agents) {
		ag := c.Agents[id]
		if ag.Disabled {
			out += fmt.Sprintf("  %-22s disabled\n", id)
			continue
		}
		res, e := r.Resolve(toolpath.ResolveRequest{
			ToolID:  "acp:" + id,
			Primary: toolpath.Candidate{Command: ag.Command},
		})
		p := "not found (optional)"
		if e == nil {
			p = fmt.Sprintf("%s %s", res.Path, res.Tag())
		} else if id == "claude" || id == "codex" || id == "gemini" {
			if npxRes, ne := r.Resolve(toolpath.ResolveRequest{Primary: toolpath.Candidate{Command: "npx"}}); ne == nil {
				p = fmt.Sprintf("auto via %s", npxRes.Path)
			}
		}
		out += fmt.Sprintf("  %-22s %s (%s)\n", id, p, ag.Command)
	}

	caps := terminal.DetectCurrentIconCapabilities()
	effIcons := ResolveActivityIcons(c.ActivityIcons, caps)
	out += fmt.Sprintf("\nTerminal:                %s (icons: %s)\n", caps.Terminal, effIcons)
	return out
}
