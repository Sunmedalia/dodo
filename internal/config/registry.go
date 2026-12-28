package config

import "strings"

// SettingMeta is the canonical declarative metadata for a single Dodo setting.
// It is shared as the single source of truth by JSON Schema generation,
// project-layer trust enforcement, Reset-to-Default, and the TUI Setting Registry.
type SettingMeta struct {
	ID            string   // Canonical dotted key path, e.g. "bot.maxSteps"
	Path          []string // JSON object key segments, e.g. []string{"bot", "maxSteps"}
	Category      string   // "general" | "display" | "theme" | "agents" | "hooks" | "bot"
	Label         string
	Description   string
	Keywords      []string
	Type          string   // "boolean" | "string" | "integer" | "number" | "array" | "object"
	Enum          []string // Allowed values for string enums
	Min           *float64
	Max           *float64
	Default       any
	Scope         string // "global" | "project" | "both"
	TrustGated    bool   // If true, project layer requires workspace trust to apply
	PaletteAction bool   // Auto-exposed as a quick action in Command Palette
}

func floatPtr(v float64) *float64 { return &v }

// SettingMetadata returns the canonical ordered catalog of declarative settings.
func SettingMetadata() []SettingMeta {
	themeNames := make([]string, 0, len(ThemePresets()))
	for _, p := range ThemePresets() {
		themeNames = append(themeNames, p.Theme.Name)
	}
	return []SettingMeta{
		// --- General & Workbench ---
		{
			ID:            "userName",
			Path:          []string{"userName"},
			Category:      "general",
			Label:         "User Name",
			Description:   "Display name used in groups and notifications (defaults to human if skipped)",
			Keywords:      []string{"user", "name", "profile", "alias", "identity", "human"},
			Type:          "string",
			Default:       DefaultUserName,
			Scope:         "global",
			PaletteAction: true,
		},
		{
			ID:            "activityIcons",
			Path:          []string{"activityIcons"},
			Category:      "general",
			Label:         "Activity Icons",
			Description:   "Glyph set for UI chrome & badges (auto | nerd | unicode | ascii)",
			Keywords:      []string{"icons", "nerd", "font", "ascii", "unicode", "glyphs"},
			Type:          "string",
			Enum:          []string{"auto", "nerd", "unicode", "ascii"},
			Default:       "auto",
			Scope:         "global",
			PaletteAction: true,
		},
		{
			ID:            "mouseCapture",
			Path:          []string{"mouseCapture"},
			Category:      "general",
			Label:         "Mouse Capture",
			Description:   "Enable terminal mouse clicks, wheel scrolling & drag-to-resize",
			Keywords:      []string{"mouse", "click", "scroll", "wheel", "drag"},
			Type:          "boolean",
			Default:       true,
			Scope:         "global",
			PaletteAction: true,
		},
		{
			ID:            "sidebarShowPanes",
			Path:          []string{"sidebarShowPanes"},
			Category:      "general",
			Label:         "Show Panes in Sidebar",
			Description:   "List individual panes and detected CLI agents under each workspace/tab in the left sidebar",
			Keywords:      []string{"sidebar", "pane", "panes", "tree", "agent", "status"},
			Type:          "boolean",
			Default:       false,
			Scope:         "global",
			PaletteAction: true,
		},
		{
			ID:            "sidebarLayout",
			Path:          []string{"sidebarLayout"},
			Category:      "general",
			Label:         "Sidebar Layout",
			Description:   "Sidebar layout style: stacked sections (Spaces/Agents/Groups) or tabs (stacked | tabs)",
			Keywords:      []string{"sidebar", "layout", "stacked", "tabs", "sections", "spaces", "agents", "groups"},
			Type:          "string",
			Enum:          []string{SidebarLayoutStacked, SidebarLayoutTabs},
			Default:       SidebarLayoutStacked,
			Scope:         "global",
			PaletteAction: true,
		},
		{
			ID:          "desktopNotifications",
			Path:        []string{"desktopNotifications"},
			Category:    "general",
			Label:       "Desktop Notifications",
			Description: "Terminal OSC desktop alerts for permissions & long tasks (auto | always | off)",
			Keywords:    []string{"notifications", "desktop", "osc", "bell", "alerts"},
			Type:        "string",
			Enum:        []string{"auto", "always", "off"},
			Default:     "auto",
			Scope:       "global",
		},
		{
			ID:          "terminalScrollback",
			Path:        []string{"terminalScrollback"},
			Category:    "general",
			Label:       "Terminal Scrollback (lines)",
			Description: "Scrollback buffer size per terminal tab (500..100000, default 10000)",
			Keywords:    []string{"terminal", "scrollback", "history", "buffer", "lines"},
			Type:        "integer",
			Min:         floatPtr(500),
			Max:         floatPtr(100000),
			Default:     10000,
			Scope:       "global",
		},
		{
			ID:          "shell",
			Path:        []string{"shell"},
			Category:    "general",
			Label:       "Default Shell",
			Description: "Shell binary for Terminal panes (empty resets to system default)",
			Keywords:    []string{"shell", "zsh", "bash", "fish", "terminal"},
			Type:        "string",
			Default:     "",
			Scope:       "both",
			TrustGated:  true,
		},
		{
			ID:          "shellArgs",
			Path:        []string{"shellArgs"},
			Category:    "general",
			Label:       "Shell Arguments",
			Description: "Extra arguments passed when launching the terminal shell (JSON array)",
			Keywords:    []string{"shell", "args", "login", "flags", "terminal"},
			Type:        "array",
			Default:     []string{},
			Scope:       "both",
			TrustGated:  true,
		},
		{
			ID:          "extraPaths",
			Path:        []string{"extraPaths"},
			Category:    "general",
			Label:       "Extra PATH Directories",
			Description: "Additional directories searched for CLI tools & external agent harnesses",
			Keywords:    []string{"path", "bin", "homebrew", "toolchain", "binary"},
			Type:        "array",
			Default:     []string{},
			Scope:       "both",
			TrustGated:  true,
		},
		{
			ID:          "tools",
			Path:        []string{"tools"},
			Category:    "general",
			Label:       "Tool Path Overrides",
			Description: "Explicit binary paths for git, rg, gh, or other CLI tools",
			Keywords:    []string{"tools", "git", "rg", "ripgrep", "binary", "override"},
			Type:        "object",
			Default:     map[string]string{},
			Scope:       "both",
			TrustGated:  true,
		},
		{
			ID:            "agentReview.defaultViewMode",
			Path:          []string{"agentReview", "defaultViewMode"},
			Category:      "general",
			Label:         "Diff Review: Default View",
			Description:   "Default diff presentation in Diff Review pane (unified or split)",
			Keywords:      []string{"diff", "review", "split", "unified", "side-by-side"},
			Type:          "string",
			Enum:          []string{"unified", "split"},
			Default:       "unified",
			Scope:         "both",
			PaletteAction: true,
		},
		{
			ID:          "clientMode",
			Path:        []string{"clientMode"},
			Category:    "general",
			Label:       "Interactive Client Mode",
			Description: "Interactive TUI client architecture: legacy (attached server TUI) or structured (decoupled RPC clientapp + headless --daemon-no-tui backend)",
			Keywords:    []string{"client", "mode", "structured", "legacy", "headless", "rpc", "clientapp", "febe"},
			Type:        "string",
			Enum:        []string{ClientModeLegacy, ClientModeStructured},
			Default:     ClientModeLegacy,
			Scope:       "both",
		},
		// --- Theme ---
		{
			ID:            "theme.name",
			Path:          []string{"theme", "name"},
			Category:      "theme",
			Label:         "Theme Preset",
			Description:   "Color palette preset (dark, light, auto, or terminal-default)",
			Keywords:      []string{"theme", "color", "dark", "light", "palette", "appearance"},
			Type:          "string",
			Enum:          themeNames,
			Default:       "dodo",
			Scope:         "global",
			PaletteAction: true,
		},
		{
			ID:          "theme.background",
			Path:        []string{"theme", "background"},
			Category:    "theme",
			Label:       "Theme Background Override",
			Description: "Optional #RRGGBB background override on top of active theme preset",
			Keywords:    []string{"theme", "background", "bg", "hex", "color"},
			Type:        "string",
			Default:     "",
			Scope:       "global",
		},
		{
			ID:          "theme.foreground",
			Path:        []string{"theme", "foreground"},
			Category:    "theme",
			Label:       "Theme Foreground Override",
			Description: "Optional #RRGGBB foreground text override on top of active theme preset",
			Keywords:    []string{"theme", "foreground", "fg", "text", "hex", "color"},
			Type:        "string",
			Default:     "",
			Scope:       "global",
		},
		{
			ID:          "theme.accent",
			Path:        []string{"theme", "accent"},
			Category:    "theme",
			Label:       "Theme Accent Override",
			Description: "Optional #RRGGBB accent highlight override on top of active theme preset",
			Keywords:    []string{"theme", "accent", "highlight", "hex", "color"},
			Type:        "string",
			Default:     "",
			Scope:       "global",
		},
		{
			ID:          "theme.syntax",
			Path:        []string{"theme", "syntax"},
			Category:    "theme",
			Label:       "Theme Syntax Palette",
			Description: "Syntax highlighting style override (empty uses preset default)",
			Keywords:    []string{"theme", "syntax", "code", "highlight"},
			Type:        "string",
			Default:     "",
			Scope:       "global",
		},

		// --- Dodo Operator Bot ---
		{
			ID:          "bot.enabled",
			Path:        []string{"bot", "enabled"},
			Category:    "bot",
			Label:       "Dodo Bot Enabled",
			Description: "Enable or disable the lightweight Dodo framework operator Bot",
			Keywords:    []string{"bot", "enable", "disable", "operator"},
			Type:        "boolean",
			Default:     true,
			Scope:       "both",
			TrustGated:  true,
		},
		{
			ID:          "bot.kind",
			Path:        []string{"bot", "kind"},
			Category:    "bot",
			Label:       "Bot API Protocol",
			Description: "LLM wire protocol used by Dodo Bot (openai-chat, openai-responses, anthropic, gemini)",
			Keywords:    []string{"bot", "protocol", "provider", "kind", "openai", "anthropic", "gemini"},
			Type:        "string",
			Enum:        []string{"openai-chat", "openai-responses", "anthropic", "gemini"},
			Default:     "openai-chat",
			Scope:       "both",
			TrustGated:  true,
		},
		{
			ID:          "bot.baseURL",
			Path:        []string{"bot", "baseURL"},
			Category:    "bot",
			Label:       "Bot Base URL",
			Description: "API base URL for Dodo Bot (empty uses provider default)",
			Keywords:    []string{"bot", "url", "endpoint", "baseURL"},
			Type:        "string",
			Default:     "",
			Scope:       "both",
			TrustGated:  true,
		},
		{
			ID:          "bot.apiKeyEnv",
			Path:        []string{"bot", "apiKeyEnv"},
			Category:    "bot",
			Label:       "Bot API Key Env Var",
			Description: "Environment variable name storing the Bot API key",
			Keywords:    []string{"bot", "apikey", "env", "secret"},
			Type:        "string",
			Default:     "",
			Scope:       "both",
			TrustGated:  true,
		},
		{
			ID:          "bot.model",
			Path:        []string{"bot", "model"},
			Category:    "bot",
			Label:       "Bot Model",
			Description: "Model identifier used by Dodo Bot",
			Keywords:    []string{"bot", "model"},
			Type:        "string",
			Default:     "",
			Scope:       "both",
			TrustGated:  true,
		},
		{
			ID:          "bot.maxSteps",
			Path:        []string{"bot", "maxSteps"},
			Category:    "bot",
			Label:       "Bot Max Steps",
			Description: "Maximum tool-calling steps per Bot turn (1..50, default 20)",
			Keywords:    []string{"bot", "steps", "limit"},
			Type:        "integer",
			Min:         floatPtr(0),
			Max:         floatPtr(MaxBotStepsLimit),
			Default:     DefaultBotMaxSteps,
			Scope:       "both",
			TrustGated:  true,
		},
		{
			ID:          "bot.timeoutSec",
			Path:        []string{"bot", "timeoutSec"},
			Category:    "bot",
			Label:       "Bot Timeout (sec)",
			Description: "Per-request HTTP timeout in seconds (5..600, default 120)",
			Keywords:    []string{"bot", "timeout"},
			Type:        "integer",
			Min:         floatPtr(0),
			Max:         floatPtr(600),
			Default:     DefaultBotTimeoutSec,
			Scope:       "both",
			TrustGated:  true,
		},
		{
			ID:          "bot.permissionMode",
			Path:        []string{"bot", "permissionMode"},
			Category:    "bot",
			Label:       "Bot Permission Mode",
			Description: "Tool/execution safety mode for Dodo Bot (bypass | confirm | read-only, default bypass)",
			Keywords:    []string{"bot", "bypass", "confirm", "read-only", "permission", "mode"},
			Type:        "string",
			Enum:        []string{BotPermBypass, BotPermConfirm, BotPermReadOnly},
			Default:     BotPermBypass,
			Scope:       "both",
			TrustGated:  true,
		},
		{
			ID:          "bot.confirmDestructive",
			Path:        []string{"bot", "confirmDestructive"},
			Category:    "bot",
			Label:       "Bot Confirm Destructive Actions",
			Description: "Legacy boolean alias for permissionMode == 'confirm' (default false; bypass is default)",
			Keywords:    []string{"bot", "confirm", "destructive", "safety", "bypass"},
			Type:        "boolean",
			Default:     false,
			Scope:       "both",
			TrustGated:  true,
		},
	}
}

// LookupSettingMeta finds a canonical SettingMeta by dotted ID (case-insensitive).
func LookupSettingMeta(id string) (SettingMeta, bool) {
	want := strings.TrimSpace(id)
	for _, m := range SettingMetadata() {
		if strings.EqualFold(m.ID, want) {
			return m, true
		}
	}
	return SettingMeta{}, false
}
