package config

import (
	"fmt"
	"strings"
)

type ThemePreset struct {
	Label, Description string
	Theme              Theme
}

// Tone returns "dark", "light", or "terminal" for a built-in theme preset.
func (p ThemePreset) Tone() string {
	switch p.Theme.Name {
	case "auto", "terminal-default":
		return "terminal"
	}
	if strings.HasPrefix(p.Description, "Light") {
		return "light"
	}
	return "dark"
}

func ThemePresets() []ThemePreset {
	return []ThemePreset{
		// Dark themes
		{"dodo", "Dark · obsidian & terracotta", Theme{Name: "dodo", Background: "#121110", Foreground: "#EDE8E1", Accent: "#E87A48", Syntax: "gruvbox"}},
		{"Tokyo Night", "Dark · blue & violet", Theme{Name: "tokyo-night", Background: "#1a1b26", Foreground: "#c0caf5", Accent: "#7aa2f7", Syntax: "tokyonight-night"}},
		{"Dracula", "Dark · purple & pink", Theme{Name: "dracula", Background: "#282a36", Foreground: "#f8f8f2", Accent: "#bd93f9", Syntax: "dracula"}},
		{"Nord", "Dark · arctic blue", Theme{Name: "nord", Background: "#2e3440", Foreground: "#eceff4", Accent: "#88c0d0", Syntax: "nord"}},
		{"Gruvbox Dark", "Dark · warm earth", Theme{Name: "gruvbox-dark", Background: "#282828", Foreground: "#ebdbb2", Accent: "#fabd2f", Syntax: "gruvbox"}},
		{"Catppuccin Mocha", "Dark · soothing pastel", Theme{Name: "catppuccin-mocha", Background: "#1e1e2e", Foreground: "#cdd6f4", Accent: "#cba6f7", Syntax: "catppuccin-mocha"}},
		{"One Dark", "Dark · charcoal & sky", Theme{Name: "one-dark", Background: "#282c34", Foreground: "#abb2bf", Accent: "#61afef", Syntax: "onedark"}},
		{"Monokai", "Dark · vivid lime & pink", Theme{Name: "monokai", Background: "#272822", Foreground: "#f8f8f2", Accent: "#a6e22e", Syntax: "monokai"}},
		{"Rosé Pine", "Dark · muted pine & rose", Theme{Name: "rose-pine", Background: "#191724", Foreground: "#e0def4", Accent: "#ebbcba", Syntax: "rose-pine"}},
		{"Solarized Dark", "Dark · deep ocean teal", Theme{Name: "solarized-dark", Background: "#002b36", Foreground: "#93a1a1", Accent: "#38c2b7", Syntax: "solarized-dark"}},
		{"GitHub Dark", "Dark · ink & sky blue", Theme{Name: "github-dark", Background: "#0d1117", Foreground: "#e6edf3", Accent: "#58a6ff", Syntax: "github-dark"}},
		{"Evergarden", "Dark · forest moss & sage", Theme{Name: "evergarden", Background: "#252b2e", Foreground: "#d6cbb4", Accent: "#b2c98f", Syntax: "evergarden"}},
		// Light themes
		{"dodo Paper", "Light · warm linen & terracotta", Theme{Name: "dodo-paper", Background: "#F7F3EC", Foreground: "#241F1C", Accent: "#A84318", Syntax: "gruvbox-light"}},
		{"GitHub Light", "Light · white & blue", Theme{Name: "github-light", Background: "#ffffff", Foreground: "#24292e", Accent: "#0969da", Syntax: "github"}},
		{"Catppuccin Latte", "Light · soft pastel", Theme{Name: "catppuccin-latte", Background: "#eff1f5", Foreground: "#4c4f69", Accent: "#8839ef", Syntax: "catppuccin-latte"}},
		{"Tokyo Night Day", "Light · cool mist & cobalt", Theme{Name: "tokyo-night-day", Background: "#e1e2e7", Foreground: "#3760bf", Accent: "#1f5ec4", Syntax: "tokyonight-day"}},
		{"Gruvbox Light", "Light · warm parchment", Theme{Name: "gruvbox-light", Background: "#fbf1c7", Foreground: "#3c3836", Accent: "#af3a03", Syntax: "gruvbox-light"}},
		{"Rosé Pine Dawn", "Light · warm rose paper", Theme{Name: "rose-pine-dawn", Background: "#faf4ed", Foreground: "#575279", Accent: "#9e4c64", Syntax: "rose-pine-dawn"}},
		{"Solarized Light", "Light · sand & cyan", Theme{Name: "solarized-light", Background: "#fdf6e3", Foreground: "#586e75", Accent: "#1d72b8", Syntax: "solarized-light"}},
		// Adaptive terminal themes
		{"Auto", "Follow terminal colors · adapt light / dark", Theme{Name: "auto", Background: "#121110", Foreground: "#EDE8E1", Accent: "#E87A48", Syntax: "gruvbox"}},
		{"Terminal Default", "No background · terminal foreground and ANSI palette", Theme{Name: "terminal-default", Background: "#121110", Foreground: "#EDE8E1", Accent: "#E87A48", Syntax: "gruvbox"}},
	}
}

func FindTheme(name string) (ThemePreset, bool) {
	for _, preset := range ThemePresets() {
		if preset.Theme.Name == name {
			return preset, true
		}
	}
	return ThemePreset{}, false
}

// SaveTheme selects a built-in theme preset, clearing stale preset-derived
// color overrides (background, foreground, accent, syntax) so switching between
// dark and light presets never produces unreadable mixed palettes, while
// retaining unrelated settings, comments, and unknown theme keys.
func SaveTheme(path, name string) error {
	if _, ok := FindTheme(name); !ok {
		return fmt.Errorf("unknown theme %q", name)
	}
	return patchSettingsMode(path, false, []JSONCPatch{
		{Path: []string{"theme", "name"}, Value: name},
		{Path: []string{"theme", "background"}, Delete: true},
		{Path: []string{"theme", "foreground"}, Delete: true},
		{Path: []string{"theme", "accent"}, Delete: true},
		{Path: []string{"theme", "syntax"}, Delete: true},
	})
}

// ValidHexColor reports whether s is a valid #RRGGBB hex color string.
func ValidHexColor(s string) bool {
	s = strings.TrimSpace(s)
	if len(s) != 7 || s[0] != '#' {
		return false
	}
	for _, r := range s[1:] {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return false
		}
	}
	return true
}

// SaveThemeOverrides persists explicit per-color theme overrides on top of the
// current theme selection. Empty fields are deleted so the preset value applies.
func SaveThemeOverrides(path string, overrides Theme) error {
	var ops []JSONCPatch
	setOrDelColor := func(field, val string) error {
		v := strings.TrimSpace(val)
		if v == "" {
			ops = append(ops, JSONCPatch{Path: []string{"theme", field}, Delete: true})
			return nil
		}
		if !ValidHexColor(v) {
			return fmt.Errorf("theme.%s must be a #RRGGBB hex color", field)
		}
		ops = append(ops, JSONCPatch{Path: []string{"theme", field}, Value: v})
		return nil
	}
	if err := setOrDelColor("background", overrides.Background); err != nil {
		return err
	}
	if err := setOrDelColor("foreground", overrides.Foreground); err != nil {
		return err
	}
	if err := setOrDelColor("accent", overrides.Accent); err != nil {
		return err
	}
	if syn := strings.TrimSpace(overrides.Syntax); syn == "" {
		ops = append(ops, JSONCPatch{Path: []string{"theme", "syntax"}, Delete: true})
	} else {
		ops = append(ops, JSONCPatch{Path: []string{"theme", "syntax"}, Value: syn})
	}
	return patchSettingsMode(path, false, ops)
}

// SaveThemeColorOverride updates or clears a single theme color/syntax override
// ("background", "foreground", "accent", or "syntax") without touching the
// remaining theme keys or clobbering unrelated overrides.
func SaveThemeColorOverride(path, field, val string) error {
	f := strings.ToLower(strings.TrimSpace(field))
	switch f {
	case "background", "foreground", "accent", "syntax":
	default:
		return fmt.Errorf("unknown theme override field %q", field)
	}
	v := strings.TrimSpace(val)
	if v == "" {
		return patchSettingsMode(path, false, []JSONCPatch{{Path: []string{"theme", f}, Delete: true}})
	}
	if f != "syntax" && !ValidHexColor(v) {
		return fmt.Errorf("theme.%s must be a #RRGGBB hex color", f)
	}
	return patchSettingsMode(path, false, []JSONCPatch{{Path: []string{"theme", f}, Value: v}})
}

// ResetThemeOverrides clears custom theme color overrides while keeping the active theme name.
func ResetThemeOverrides(path string) error {
	return patchSettingsMode(path, false, []JSONCPatch{
		{Path: []string{"theme", "background"}, Delete: true},
		{Path: []string{"theme", "foreground"}, Delete: true},
		{Path: []string{"theme", "accent"}, Delete: true},
		{Path: []string{"theme", "syntax"}, Delete: true},
	})
}
