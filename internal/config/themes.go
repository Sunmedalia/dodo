package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"math"
	"os"
	"strconv"
	"strings"
)

type ThemePreset struct {
	Label, Description string
	Theme              Theme
	Custom             bool
	Source             string
}

// Tone returns "dark", "light", or "terminal" for a theme preset.
func (p ThemePreset) Tone() string {
	switch strings.ToLower(strings.TrimSpace(p.Theme.Name)) {
	case "auto", "terminal-default":
		return "terminal"
	}
	if strings.HasPrefix(p.Description, "Light") {
		return "light"
	}
	if strings.HasPrefix(p.Description, "Dark") {
		return "dark"
	}
	if isLightHex(p.Theme.Background) {
		return "light"
	}
	return "dark"
}

func isLightHex(hex string) bool {
	norm, ok := NormalizeHexColor(hex)
	if !ok {
		return false
	}
	v, err := strconv.ParseUint(norm[1:], 16, 32)
	if err != nil {
		return false
	}
	r := float64((v>>16)&0xff) / 255.0
	g := float64((v>>8)&0xff) / 255.0
	b := float64(v&0xff) / 255.0
	lin := func(c float64) float64 {
		if c <= 0.04045 {
			return c / 12.92
		}
		return math.Pow((c+0.055)/1.055, 2.4)
	}
	lum := 0.2126*lin(r) + 0.7152*lin(g) + 0.0722*lin(b)
	return lum > 0.179
}

// IsAuto reports whether this theme configuration adapts automatically to the
// outer terminal's dark/light color scheme.
func (t Theme) IsAuto() bool {
	mode := strings.ToLower(strings.TrimSpace(t.Mode))
	if mode == "auto" {
		return true
	}
	return mode == "" && strings.EqualFold(strings.TrimSpace(t.Name), "auto")
}

// IsTransparent reports whether the theme requests a transparent canvas
// background ("transparent" or "none") so the outer terminal background shows through.
func (t Theme) IsTransparent() bool {
	if bg, ok := t.Overrides["background"]; ok {
		return isTransparentKeyword(bg)
	}
	return isTransparentKeyword(t.Background)
}

func isTransparentKeyword(s string) bool {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "transparent", "none":
		return true
	default:
		return false
	}
}

// EffectiveDark returns the theme name used when adaptive mode resolves to dark.
func (t Theme) EffectiveDark() string {
	if d := strings.TrimSpace(t.Dark); d != "" {
		return d
	}
	return "dodo"
}

// EffectiveLight returns the theme name used when adaptive mode resolves to light.
func (t Theme) EffectiveLight() string {
	if l := strings.TrimSpace(t.Light); l != "" {
		return l
	}
	return "dodo-paper"
}

// Clone returns a deep copy of Theme (including its Overrides map).
func (t Theme) Clone() Theme {
	cp := t
	if len(t.Overrides) > 0 {
		cp.Overrides = make(map[string]string, len(t.Overrides))
		maps.Copy(cp.Overrides, t.Overrides)
	}
	return cp
}

// Equal reports whether two Theme values are deeply equal.
func (t Theme) Equal(other Theme) bool {
	if len(t.Overrides) != len(other.Overrides) {
		return false
	}
	for k, v := range t.Overrides {
		if other.Overrides[k] != v {
			return false
		}
	}
	a, b := t, other
	a.Overrides, b.Overrides = nil, nil
	return a.Name == b.Name &&
		a.Mode == b.Mode &&
		a.Dark == b.Dark &&
		a.Light == b.Light &&
		a.Background == b.Background &&
		a.Foreground == b.Foreground &&
		a.Accent == b.Accent &&
		a.Success == b.Success &&
		a.Warning == b.Warning &&
		a.Danger == b.Danger &&
		a.Info == b.Info &&
		a.DiffAddBG == b.DiffAddBG &&
		a.DiffAddFG == b.DiffAddFG &&
		a.DiffDelBG == b.DiffDelBG &&
		a.DiffDelFG == b.DiffDelFG &&
		a.Surface == b.Surface &&
		a.Raised == b.Raised &&
		a.ChromeBG == b.ChromeBG &&
		a.Muted == b.Muted &&
		a.Disabled == b.Disabled &&
		a.Border == b.Border &&
		a.Selection == b.Selection &&
		a.ANSI == b.ANSI
}

// NormalizeHexColor validates and normalizes #RGB, RGB, #RRGGBB, or RRGGBB into "#rrggbb".
func NormalizeHexColor(raw string) (string, bool) {
	s := strings.TrimPrefix(strings.TrimSpace(raw), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return "", false
	}
	for _, r := range s {
		if !strings.ContainsRune("0123456789abcdefABCDEF", r) {
			return "", false
		}
	}
	return "#" + strings.ToLower(s), true
}

var themeOverrideKeys = map[string]string{
	"background":          "background",
	"bg":                  "background",
	"foreground":          "foreground",
	"fg":                  "foreground",
	"accent":              "accent",
	"surface":             "surface",
	"raised":              "raised",
	"chromebg":            "chromeBg",
	"muted":               "muted",
	"disabled":            "disabled",
	"border":              "border",
	"borderfocus":         "borderFocus",
	"selection":           "selection",
	"selectionbackground": "selection",
	"onaccent":            "onAccent",
	"onwarning":           "onWarning",
	"success":             "success",
	"warning":             "warning",
	"danger":              "danger",
	"error":               "danger",
	"info":                "info",
	"diffaddbg":           "diffAddBg",
	"diffaddfg":           "diffAddFg",
	"diffdelbg":           "diffDelBg",
	"diffdelfg":           "diffDelFg",
	"codebg":              "codeBg",
	"inlinecodebg":        "inlineCodeBg",
	"inlinecodefg":        "inlineCodeFg",
	"tableheaderbg":       "tableHeaderBg",
	"quotebar":            "quoteBar",
}

// CanonicalThemeOverrideKey maps case/separator-insensitive override keys
// (e.g. "diff-add-bg", "diffAddBg", "ansi11", "color11") to their canonical name.
func CanonicalThemeOverrideKey(raw string) (string, bool) {
	norm := strings.ToLower(strings.TrimSpace(raw))
	norm = strings.ReplaceAll(norm, "-", "")
	norm = strings.ReplaceAll(norm, "_", "")
	if canon, ok := themeOverrideKeys[norm]; ok {
		return canon, true
	}
	for _, pfx := range []string{"ansi", "color", "palette"} {
		if rest, ok := strings.CutPrefix(norm, pfx); ok {
			if idx, err := strconv.Atoi(rest); err == nil && idx >= 0 && idx < 16 {
				return fmt.Sprintf("ansi%d", idx), true
			}
		}
	}
	if idx, err := strconv.Atoi(norm); err == nil && idx >= 0 && idx < 16 {
		return fmt.Sprintf("ansi%d", idx), true
	}
	return "", false
}

func validateTheme(t *Theme, presets []ThemePreset) error {
	mode := strings.ToLower(strings.TrimSpace(t.Mode))
	switch mode {
	case "", "auto", "dark", "light":
		t.Mode = mode
	default:
		return fmt.Errorf("theme.mode must be auto, dark, or light")
	}
	if d := strings.TrimSpace(t.Dark); d != "" {
		if strings.EqualFold(d, "auto") {
			return fmt.Errorf("theme.dark cannot be %q", d)
		}
		if _, ok := findThemeInPresets(presets, d); !ok {
			return fmt.Errorf("unknown theme.dark %q", d)
		}
		t.Dark = d
	}
	if l := strings.TrimSpace(t.Light); l != "" {
		if strings.EqualFold(l, "auto") {
			return fmt.Errorf("theme.light cannot be %q", l)
		}
		if _, ok := findThemeInPresets(presets, l); !ok {
			return fmt.Errorf("unknown theme.light %q", l)
		}
		t.Light = l
	}
	if bg := strings.TrimSpace(t.Background); bg != "" {
		if isTransparentKeyword(bg) {
			t.Background = "transparent"
		} else if _, ok := NormalizeHexColor(bg); !ok {
			return fmt.Errorf("theme.background %q must be #RRGGBB or \"transparent\"", bg)
		}
	}
	checkHex := func(field, val string) error {
		if strings.TrimSpace(val) == "" {
			return nil
		}
		if _, ok := NormalizeHexColor(val); !ok {
			return fmt.Errorf("theme.%s %q must be #RRGGBB", field, val)
		}
		return nil
	}
	for _, pair := range [][2]string{
		{"foreground", t.Foreground},
		{"accent", t.Accent},
		{"success", t.Success},
		{"warning", t.Warning},
		{"danger", t.Danger},
		{"info", t.Info},
		{"diffAddBg", t.DiffAddBG},
		{"diffAddFg", t.DiffAddFG},
		{"diffDelBg", t.DiffDelBG},
		{"diffDelFg", t.DiffDelFG},
		{"surface", t.Surface},
		{"raised", t.Raised},
		{"chromeBg", t.ChromeBG},
		{"muted", t.Muted},
		{"disabled", t.Disabled},
		{"border", t.Border},
		{"selection", t.Selection},
	} {
		if err := checkHex(pair[0], pair[1]); err != nil {
			return err
		}
	}
	for i, c := range t.ANSI {
		if err := checkHex(fmt.Sprintf("ansi[%d]", i), c); err != nil {
			return err
		}
	}
	if len(t.Overrides) > 0 {
		cleaned := make(map[string]string, len(t.Overrides))
		for rawK, rawV := range t.Overrides {
			canon, ok := CanonicalThemeOverrideKey(rawK)
			if !ok {
				return fmt.Errorf("theme.overrides: unknown slot %q", rawK)
			}
			v := strings.TrimSpace(rawV)
			if v == "" {
				continue
			}
			if canon == "background" && isTransparentKeyword(v) {
				cleaned[canon] = "transparent"
				continue
			}
			norm, ok := NormalizeHexColor(v)
			if !ok {
				return fmt.Errorf("theme.overrides.%s %q must be #RRGGBB", rawK, rawV)
			}
			cleaned[canon] = norm
		}
		t.Overrides = cleaned
	}
	return nil
}

func ThemePresets() []ThemePreset {
	return []ThemePreset{
		// --- Dark themes ---
		{
			Label: "dodo", Description: "Dark · graphite & amber",
			Theme: Theme{
				Name: "dodo", Background: "#17191C", Foreground: "#D8DCE2", Accent: "#E9A36A",
				Surface: "#1D2024", Raised: "#292D33", ChromeBG: "#1D2024", Selection: "#333B45", Muted: "#9299A5", Border: "#34383F",
				Success: "#83C99A", Warning: "#E8B866", Danger: "#E78284", Info: "#82B1E8",
				DiffAddBG: "#1C3029", DiffAddFG: "#8EDB93", DiffDelBG: "#362328", DiffDelFG: "#F0888F",
				ANSI: [16]string{
					"#1C1A18", "#E06C75", "#78C27A", "#E6B455", "#73B8F1", "#D48BC4", "#66C2B5", "#D6CFC5",
					"#877F76", "#F0888F", "#8EDB93", "#F2C879", "#93CCF7", "#E5A8D8", "#85D6CA", "#EDE8E1",
				},
			},
		},
		{
			Label: "Tokyo Night", Description: "Dark · blue & violet",
			Theme: Theme{
				Name: "tokyo-night", Background: "#1a1b26", Foreground: "#c0caf5", Accent: "#7aa2f7",
				Success: "#9ece6a", Warning: "#e0af68", Danger: "#f7768e", Info: "#7dcfff",
				DiffAddBG: "#20303b", DiffAddFG: "#9ece6a", DiffDelBG: "#37222c", DiffDelFG: "#f7768e",
				ANSI: [16]string{
					"#15161e", "#f7768e", "#9ece6a", "#e0af68", "#7aa2f7", "#bb9af7", "#7dcfff", "#a9b1d6",
					"#6b74a1", "#ff899d", "#9fe044", "#faba4a", "#8db0ff", "#c7a9ff", "#a4daff", "#c0caf5",
				},
			},
		},
		{
			Label: "Dracula", Description: "Dark · purple & pink",
			Theme: Theme{
				Name: "dracula", Background: "#282a36", Foreground: "#f8f8f2", Accent: "#bd93f9",
				Success: "#50fa7b", Warning: "#f1fa8c", Danger: "#ff6e6e", Info: "#8be9fd",
				DiffAddBG: "#1f3a2e", DiffAddFG: "#50fa7b", DiffDelBG: "#442530", DiffDelFG: "#ff8080",
				ANSI: [16]string{
					"#21222c", "#ff5555", "#50fa7b", "#f1fa8c", "#bd93f9", "#ff79c6", "#8be9fd", "#f8f8f2",
					"#7d8cc4", "#ff6e6e", "#69ff94", "#ffffa5", "#d6acff", "#ff92df", "#a4ffff", "#ffffff",
				},
			},
		},
		{
			Label: "Nord", Description: "Dark · arctic blue",
			Theme: Theme{
				Name: "nord", Background: "#2e3440", Foreground: "#eceff4", Accent: "#88c0d0",
				Success: "#a3be8c", Warning: "#ebcb8b", Danger: "#df848c", Info: "#8db1d4",
				DiffAddBG: "#2c3d36", DiffAddFG: "#b5d19d", DiffDelBG: "#432f37", DiffDelFG: "#eb949c",
				ANSI: [16]string{
					"#3b4252", "#d06f79", "#a3be8c", "#ebcb8b", "#81a1c1", "#b48ead", "#88c0d0", "#e5e9f0",
					"#7b88a1", "#df848c", "#b5d19d", "#f0d49c", "#8db1d4", "#c8a5c2", "#9ad0df", "#eceff4",
				},
			},
		},
		{
			Label: "Gruvbox Dark", Description: "Dark · warm earth",
			Theme: Theme{
				Name: "gruvbox-dark", Background: "#282828", Foreground: "#ebdbb2", Accent: "#fabd2f",
				Success: "#b8bb26", Warning: "#fe8019", Danger: "#fb634f", Info: "#83a598",
				DiffAddBG: "#2d3623", DiffAddFG: "#c7ca3c", DiffDelBG: "#422422", DiffDelFG: "#fc7966",
				ANSI: [16]string{
					"#282828", "#fb4934", "#98971a", "#d79921", "#689d9e", "#d3869b", "#689d6a", "#d5c4a1",
					"#928374", "#fb634f", "#b8bb26", "#fabd2f", "#83a598", "#dfa0b0", "#8ec07c", "#ebdbb2",
				},
			},
		},
		{
			Label: "Catppuccin Mocha", Description: "Dark · soothing pastel",
			Theme: Theme{
				Name: "catppuccin-mocha", Background: "#1e1e2e", Foreground: "#cdd6f4", Accent: "#cba6f7",
				Success: "#a6e3a1", Warning: "#f9e2af", Danger: "#f38ba8", Info: "#89b4fa",
				DiffAddBG: "#24372d", DiffAddFG: "#a6e3a1", DiffDelBG: "#3e2431", DiffDelFG: "#f38ba8",
				ANSI: [16]string{
					"#45475a", "#f38ba8", "#a6e3a1", "#f9e2af", "#89b4fa", "#f5c2e7", "#94e2d5", "#bac2de",
					"#7f849c", "#f38ba8", "#a6e3a1", "#f9e2af", "#89b4fa", "#f5c2e7", "#94e2d5", "#cdd6f4",
				},
			},
		},
		{
			Label: "One Dark", Description: "Dark · charcoal & sky",
			Theme: Theme{
				Name: "one-dark", Background: "#282c34", Foreground: "#abb2bf", Accent: "#61afef",
				Success: "#98c379", Warning: "#e5c07b", Danger: "#eb7d86", Info: "#56b6c2",
				DiffAddBG: "#26372c", DiffAddFG: "#a5cf87", DiffDelBG: "#3f272c", DiffDelFG: "#f28e96",
				ANSI: [16]string{
					"#282c34", "#e06c75", "#98c379", "#e5c07b", "#61afef", "#c678dd", "#56b6c2", "#abb2bf",
					"#7a8394", "#eb7d86", "#a5cf87", "#ecd092", "#79bef5", "#d492e8", "#6ec7d2", "#dcdfe4",
				},
			},
		},
		{
			Label: "Monokai", Description: "Dark · vivid lime & pink",
			Theme: Theme{
				Name: "monokai", Background: "#272822", Foreground: "#f8f8f2", Accent: "#a6e22e",
				Success: "#a6e22e", Warning: "#e6db74", Danger: "#ff668c", Info: "#66d9ef",
				DiffAddBG: "#2c361d", DiffAddFG: "#b5eb46", DiffDelBG: "#42222c", DiffDelFG: "#ff7a9b",
				ANSI: [16]string{
					"#272822", "#ff6188", "#a6e22e", "#f4bf75", "#66d9ef", "#ae81ff", "#a1efe4", "#f8f8f2",
					"#8f8b75", "#ff7597", "#b8ed4c", "#e6db74", "#7ee3f5", "#c29dff", "#b7f5ec", "#ffffff",
				},
			},
		},
		{
			Label: "Rosé Pine", Description: "Dark · muted pine & rose",
			Theme: Theme{
				Name: "rose-pine", Background: "#191724", Foreground: "#e0def4", Accent: "#ebbcba",
				Success: "#9ccfd8", Warning: "#f6c177", Danger: "#eb6f92", Info: "#c4a7e7",
				DiffAddBG: "#1f3038", DiffAddFG: "#a8d8e0", DiffDelBG: "#3a2130", DiffDelFG: "#f283a3",
				ANSI: [16]string{
					"#26233a", "#eb6f92", "#9ccfd8", "#f6c177", "#6aa8c2", "#c4a7e7", "#ebbcba", "#e0def4",
					"#847f9e", "#f283a3", "#aedbe3", "#f8cf94", "#7db8d1", "#d2baf0", "#f2cdc9", "#f4f2fc",
				},
			},
		},
		{
			Label: "Solarized Dark", Description: "Dark · deep ocean teal",
			Theme: Theme{
				Name: "solarized-dark", Background: "#002b36", Foreground: "#93a1a1", Accent: "#38c2b7",
				Success: "#96ad00", Warning: "#d49f00", Danger: "#f26360", Info: "#4ca3e0",
				DiffAddBG: "#073c36", DiffAddFG: "#a8bf1c", DiffDelBG: "#3c222a", DiffDelFG: "#f77875",
				ANSI: [16]string{
					"#073642", "#f26360", "#96ad00", "#d49f00", "#4ca3e0", "#e268a4", "#38c2b7", "#eee8d5",
					"#6e878e", "#f77875", "#a8bf1c", "#e5b219", "#6ab5eb", "#ec82b7", "#52d4ca", "#fdf6e3",
				},
			},
		},
		{
			Label: "GitHub Dark", Description: "Dark · ink & sky blue",
			Theme: Theme{
				Name: "github-dark", Background: "#0d1117", Foreground: "#e6edf3", Accent: "#58a6ff",
				Success: "#3fb950", Warning: "#d29922", Danger: "#f86860", Info: "#58a6ff",
				DiffAddBG: "#12261e", DiffAddFG: "#56d364", DiffDelBG: "#321a1e", DiffDelFG: "#ff7b72",
				ANSI: [16]string{
					"#161b22", "#f85149", "#3fb950", "#d29922", "#58a6ff", "#bc8cff", "#39c5cf", "#b1bac4",
					"#7d8590", "#ff7b72", "#56d364", "#e3b341", "#79c0ff", "#d2a8ff", "#56d4dd", "#f0f6fc",
				},
			},
		},
		{
			Label: "Evergarden", Description: "Dark · forest moss & sage",
			Theme: Theme{
				Name: "evergarden", Background: "#252b2e", Foreground: "#d6cbb4", Accent: "#b2c98f",
				Success: "#a7c080", Warning: "#dbbc7f", Danger: "#ec8a8c", Info: "#83c092",
				DiffAddBG: "#2c392f", DiffAddFG: "#b5cf8e", DiffDelBG: "#3f292c", DiffDelFG: "#f29b9d",
				ANSI: [16]string{
					"#2e363a", "#e67e80", "#a7c080", "#dbbc7f", "#7fbbb3", "#d699b6", "#83c092", "#d6cbb4",
					"#859289", "#ec8a8c", "#b5cf8e", "#e6ca91", "#93cac2", "#e0adc5", "#96cfa4", "#eae1ce",
				},
			},
		},
		{
			Label: "Catppuccin Macchiato", Description: "Dark · warm lavender pastel",
			Theme: Theme{
				Name: "catppuccin-macchiato", Background: "#24273a", Foreground: "#cad3f5", Accent: "#c6a0f6",
				Success: "#a6da95", Warning: "#eed49f", Danger: "#ed8796", Info: "#8aadf4",
				DiffAddBG: "#283931", DiffAddFG: "#b8e6a8", DiffDelBG: "#3e2632", DiffDelFG: "#f49eab",
				ANSI: [16]string{
					"#494d64", "#ed8796", "#a6da95", "#eed49f", "#8aadf4", "#f5bde6", "#8bd5ca", "#b8c0e0",
					"#8087a2", "#f49eab", "#b8e6a8", "#f4e0b5", "#a1bff8", "#f8cef0", "#a3e0d6", "#cad3f5",
				},
			},
		},
		{
			Label: "Catppuccin Frappé", Description: "Dark · muted twilight pastel",
			Theme: Theme{
				Name: "catppuccin-frappe", Background: "#303446", Foreground: "#c6d0f5", Accent: "#ca9ee6",
				Success: "#a6d189", Warning: "#e5c890", Danger: "#e78284", Info: "#8caaee",
				DiffAddBG: "#2f3f36", DiffAddFG: "#bce0a3", DiffDelBG: "#472c36", DiffDelFG: "#f29b9d",
				ANSI: [16]string{
					"#51576d", "#e78284", "#a6d189", "#e5c890", "#8caaee", "#f4b8e4", "#81c8be", "#b5bfe2",
					"#838ba7", "#f29b9d", "#bce0a3", "#edd6a8", "#a4bdf5", "#f8cdf0", "#9ad6ce", "#c6d0f5",
				},
			},
		},
		{
			Label: "Tokyo Night Storm", Description: "Dark · stormy slate & blue",
			Theme: Theme{
				Name: "tokyo-night-storm", Background: "#24283b", Foreground: "#c0caf5", Accent: "#7aa2f7",
				Success: "#9ece6a", Warning: "#e0af68", Danger: "#f7768e", Info: "#7dcfff",
				DiffAddBG: "#243734", DiffAddFG: "#b4e085", DiffDelBG: "#402636", DiffDelFG: "#ff94a8",
				ANSI: [16]string{
					"#414868", "#f7768e", "#9ece6a", "#e0af68", "#7aa2f7", "#bb9af7", "#7dcfff", "#a9b1d6",
					"#737aa2", "#ff8ea3", "#b4e085", "#edc280", "#95b7ff", "#cbb0ff", "#9ce0ff", "#c0caf5",
				},
			},
		},
		{
			Label: "Tokyo Night Moon", Description: "Dark · midnight indigo & sky",
			Theme: Theme{
				Name: "tokyo-night-moon", Background: "#222436", Foreground: "#c8d3f5", Accent: "#82aaff",
				Success: "#c3e88d", Warning: "#ffc777", Danger: "#ff757f", Info: "#86e1fc",
				DiffAddBG: "#263830", DiffAddFG: "#d3f2a6", DiffDelBG: "#422431", DiffDelFG: "#ff949c",
				ANSI: [16]string{
					"#444a73", "#ff757f", "#c3e88d", "#ffc777", "#82aaff", "#c099ff", "#86e1fc", "#a9b8e8",
					"#7a88cf", "#ff949c", "#d3f2a6", "#ffd699", "#9ec0ff", "#d1b3ff", "#a5ebff", "#c8d3f5",
				},
			},
		},
		{
			Label: "Kanagawa Wave", Description: "Dark · sumi ink & autumn gold",
			Theme: Theme{
				Name: "kanagawa-wave", Background: "#1f1f28", Foreground: "#dcd7ba", Accent: "#7e9cd8",
				Success: "#98bb6c", Warning: "#e6c384", Danger: "#e46876", Info: "#7fb4ca",
				DiffAddBG: "#243326", DiffAddFG: "#b0d186", DiffDelBG: "#3d2229", DiffDelFG: "#f08a96",
				ANSI: [16]string{
					"#363646", "#c34043", "#76946a", "#c0a36e", "#7e9cd8", "#957fb8", "#6a9589", "#c8c093",
					"#727169", "#e82424", "#98bb6c", "#e6c384", "#7fb4ca", "#a892cc", "#7aa89f", "#dcd7ba",
				},
			},
		},
		{
			Label: "Kanagawa Dragon", Description: "Dark · charcoal ink & moss",
			Theme: Theme{
				Name: "kanagawa-dragon", Background: "#181616", Foreground: "#c5c9c5", Accent: "#8ba4b0",
				Success: "#87a987", Warning: "#c4b28a", Danger: "#e46876", Info: "#8ea4a2",
				DiffAddBG: "#202e23", DiffAddFG: "#a3c4a3", DiffDelBG: "#3a1e22", DiffDelFG: "#f08a96",
				ANSI: [16]string{
					"#282727", "#c4746e", "#8a9a7b", "#c4b28a", "#8ba4b0", "#a292a3", "#8ea4a2", "#c8c093",
					"#737c73", "#e46876", "#87a987", "#e6c384", "#7fb4ca", "#b39eb5", "#9bb5b3", "#dcd7ba",
				},
			},
		},
		{
			Label: "Rosé Pine Moon", Description: "Dark · dusk indigo & iris",
			Theme: Theme{
				Name: "rose-pine-moon", Background: "#232136", Foreground: "#e0def4", Accent: "#ea9a97",
				Success: "#9ccfd8", Warning: "#f6c177", Danger: "#eb6f92", Info: "#c4a7e7",
				DiffAddBG: "#22343c", DiffAddFG: "#b5e0e8", DiffDelBG: "#412333", DiffDelFG: "#f590ac",
				ANSI: [16]string{
					"#393552", "#eb6f92", "#9ccfd8", "#f6c177", "#6fb1c9", "#c4a7e7", "#ea9a97", "#e0def4",
					"#817c9c", "#f590ac", "#b5e0e8", "#fad298", "#8bc6dc", "#d6c0f0", "#f2b5b2", "#f0eefc",
				},
			},
		},
		{
			Label: "Everforest Dark", Description: "Dark · warm forest & sage",
			Theme: Theme{
				Name: "everforest-dark", Background: "#2d353b", Foreground: "#d3c6aa", Accent: "#a7c080",
				Success: "#a7c080", Warning: "#dbbc7f", Danger: "#e67e80", Info: "#7fbbb3",
				DiffAddBG: "#314233", DiffAddFG: "#bdd698", DiffDelBG: "#482c31", DiffDelFG: "#f0999b",
				ANSI: [16]string{
					"#475258", "#e67e80", "#a7c080", "#dbbc7f", "#7fbbb3", "#d699b6", "#83c092", "#d3c6aa",
					"#859289", "#f0999b", "#bdd698", "#e8cd97", "#99cfc8", "#e3b0c9", "#9bd4a9", "#e6dec8",
				},
			},
		},
		{
			Label: "Ayu Dark", Description: "Dark · deep obsidian & amber",
			Theme: Theme{
				Name: "ayu-dark", Background: "#0b0e14", Foreground: "#bfbdb6", Accent: "#e6b450",
				Success: "#aad94c", Warning: "#ffb454", Danger: "#f07178", Info: "#59c2ff",
				DiffAddBG: "#1a2a19", DiffAddFG: "#bfe86c", DiffDelBG: "#341920", DiffDelFG: "#f79298",
				ANSI: [16]string{
					"#1e232b", "#f07178", "#aad94c", "#ffb454", "#59c2ff", "#d2a6ff", "#95e6cb", "#bfbdb6",
					"#6c7380", "#ff8f96", "#c0eb6a", "#ffc87a", "#7dd1ff", "#e0bfff", "#b3f0db", "#e6e4dc",
				},
			},
		},
		{
			Label: "Ayu Mirage", Description: "Dark · slate twilight & gold",
			Theme: Theme{
				Name: "ayu-mirage", Background: "#1f2430", Foreground: "#cccac2", Accent: "#ffcc66",
				Success: "#d5ff80", Warning: "#ffd173", Danger: "#f28779", Info: "#73d0ff",
				DiffAddBG: "#283629", DiffAddFG: "#e0ff9e", DiffDelBG: "#3f2629", DiffDelFG: "#faa498",
				ANSI: [16]string{
					"#333b4d", "#f28779", "#bae67e", "#ffd173", "#73d0ff", "#dfbfff", "#95e6cb", "#cccac2",
					"#707a8c", "#faa498", "#d5ff80", "#ffdf99", "#94dcff", "#ebd4ff", "#b3f0db", "#eceae2",
				},
			},
		},
		{
			Label: "Vesper", Description: "Dark · minimal black & warm peach",
			Theme: Theme{
				Name: "vesper", Background: "#101010", Foreground: "#e6e6e6", Accent: "#ffc799",
				Success: "#99ffe4", Warning: "#ffc799", Danger: "#ff8080", Info: "#a0c4ff",
				DiffAddBG: "#162d27", DiffAddFG: "#b5ffeb", DiffDelBG: "#361a1a", DiffDelFG: "#ffa3a3",
				ANSI: [16]string{
					"#282828", "#ff8080", "#99ffe4", "#ffc799", "#8ab4f8", "#d4a8ff", "#7de2d1", "#d4d4d4",
					"#7e7e7e", "#ffa3a3", "#b8ffed", "#ffd8b8", "#a8c7ff", "#e3c2ff", "#9eece0", "#ffffff",
				},
			},
		},
		{
			Label: "Nightfox", Description: "Dark · deep navy & cobalt",
			Theme: Theme{
				Name: "nightfox", Background: "#192330", Foreground: "#cdcecf", Accent: "#719cd6",
				Success: "#81b29a", Warning: "#dbc074", Danger: "#df6070", Info: "#63cdcf",
				DiffAddBG: "#1e332e", DiffAddFG: "#9ecbb5", DiffDelBG: "#3c1f28", DiffDelFG: "#ee8290",
				ANSI: [16]string{
					"#393b44", "#df6070", "#81b29a", "#dbc074", "#719cd6", "#9d79d6", "#63cdcf", "#dfdfe0",
					"#738091", "#ee8290", "#9ecbb5", "#e8d18e", "#8eb3e6", "#b698e6", "#83dce0", "#f0f0f2",
				},
			},
		},
		{
			Label: "Carbonfox", Description: "Dark · IBM carbon & violet",
			Theme: Theme{
				Name: "carbonfox", Background: "#161616", Foreground: "#f2f4f8", Accent: "#be95ff",
				Success: "#42be65", Warning: "#f1c21b", Danger: "#ee5396", Info: "#78a9ff",
				DiffAddBG: "#173022", DiffAddFG: "#6fdc8c", DiffDelBG: "#3a1929", DiffDelFG: "#ff7eb6",
				ANSI: [16]string{
					"#282828", "#ee5396", "#42be65", "#f1c21b", "#78a9ff", "#be95ff", "#3ddbd9", "#dfdfe0",
					"#767676", "#ff7eb6", "#6fdc8c", "#f7d45c", "#a6c8ff", "#d4bbff", "#78eceb", "#ffffff",
				},
			},
		},
		{
			Label: "Flexoki Dark", Description: "Dark · inky paper & warm ochre",
			Theme: Theme{
				Name: "flexoki-dark", Background: "#100f0f", Foreground: "#cecdc3", Accent: "#da702c",
				Success: "#879a39", Warning: "#d0a215", Danger: "#d14d41", Info: "#4385be",
				DiffAddBG: "#202917", DiffAddFG: "#a7bc52", DiffDelBG: "#361a18", DiffDelFG: "#e87066",
				ANSI: [16]string{
					"#282726", "#d14d41", "#879a39", "#d0a215", "#4385be", "#ce5d97", "#3aa99f", "#cecdc3",
					"#878580", "#e87066", "#a7bc52", "#e3ba3b", "#66a3d6", "#e084b3", "#5ec4bb", "#f2f0e5",
				},
			},
		},
		{
			Label: "Synthwave '84", Description: "Dark · neon magenta & cyan",
			Theme: Theme{
				Name: "synthwave-84", Background: "#262335", Foreground: "#f0eff1", Accent: "#ff7edb",
				Success: "#72f1b8", Warning: "#fede5d", Danger: "#fe4450", Info: "#36f9f6",
				DiffAddBG: "#1e3a34", DiffAddFG: "#99f7cc", DiffDelBG: "#452030", DiffDelFG: "#ff7580",
				ANSI: [16]string{
					"#3d3854", "#fe4450", "#72f1b8", "#fede5d", "#36f9f6", "#ff7edb", "#36f9f6", "#e4e2ea",
					"#848bbd", "#ff7580", "#99f7cc", "#ffea8a", "#72fbf9", "#ffa6e6", "#72fbf9", "#ffffff",
				},
			},
		},
		{
			Label: "Oxocarbon Dark", Description: "Dark · IBM carbon & electric cyan",
			Theme: Theme{
				Name: "oxocarbon-dark", Background: "#161616", Foreground: "#f2f4f8", Accent: "#3ddbd9",
				Success: "#42be65", Warning: "#f1c21b", Danger: "#ee5396", Info: "#78a9ff",
				DiffAddBG: "#162e20", DiffAddFG: "#6fdc8c", DiffDelBG: "#3a1929", DiffDelFG: "#ff7eb6",
				ANSI: [16]string{
					"#262626", "#ee5396", "#42be65", "#f1c21b", "#78a9ff", "#be95ff", "#3ddbd9", "#dde1e6",
					"#787878", "#ff7eb6", "#6fdc8c", "#f7d45c", "#a6c8ff", "#d4bbff", "#82cfff", "#ffffff",
				},
			},
		},
		// --- Light themes ---
		{
			Label: "dodo Paper", Description: "Light · warm linen & terracotta",
			Theme: Theme{
				Name: "dodo-paper", Background: "#F7F3EC", Foreground: "#241F1C", Accent: "#A84318",
				Success: "#1C6E3E", Warning: "#944B06", Danger: "#B52626", Info: "#1B5899",
				DiffAddBG: "#E2F0E5", DiffAddFG: "#155730", DiffDelBG: "#F6E0DF", DiffDelFG: "#981D1D",
				ANSI: [16]string{
					"#241F1C", "#B52626", "#1C6E3E", "#8F4D00", "#1B5899", "#83388A", "#0F6B6B", "#5E564F",
					"#6B635B", "#9E1F1F", "#155E34", "#7A4000", "#144982", "#6E2B75", "#0A5959", "#3B342F",
				},
			},
		},
		{
			Label: "GitHub Light", Description: "Light · white & blue",
			Theme: Theme{
				Name: "github-light", Background: "#ffffff", Foreground: "#24292e", Accent: "#0969da",
				Success: "#1a7f37", Warning: "#9a6700", Danger: "#cf222e", Info: "#0969da",
				DiffAddBG: "#dafbe1", DiffAddFG: "#116329", DiffDelBG: "#ffebe9", DiffDelFG: "#a40e26",
				ANSI: [16]string{
					"#24292f", "#cf222e", "#1a7f37", "#9a6700", "#0969da", "#8250df", "#1b7c83", "#57606a",
					"#656d76", "#a40e26", "#116329", "#7d4e00", "#0550ae", "#6639ba", "#156369", "#32383f",
				},
			},
		},
		{
			Label: "Catppuccin Latte", Description: "Light · soft pastel",
			Theme: Theme{
				Name: "catppuccin-latte", Background: "#eff1f5", Foreground: "#4c4f69", Accent: "#7c2ee6",
				Success: "#2b7320", Warning: "#925700", Danger: "#c20f35", Info: "#1957d4",
				DiffAddBG: "#dcefd8", DiffAddFG: "#215c18", DiffDelBG: "#f6dce2", DiffDelFG: "#a30c2c",
				ANSI: [16]string{
					"#4c4f69", "#c20f35", "#2b7320", "#8c5300", "#1957d4", "#8839ef", "#0f707c", "#5c5f77",
					"#656880", "#a60d2d", "#225e18", "#754400", "#1347b0", "#6f26cf", "#0b5c66", "#3b3e54",
				},
			},
		},
		{
			Label: "Tokyo Night Day", Description: "Light · cool mist & cobalt",
			Theme: Theme{
				Name: "tokyo-night-day", Background: "#e1e2e7", Foreground: "#2b4d9b", Accent: "#1d55b8",
				Success: "#346816", Warning: "#7d5406", Danger: "#b51d3f", Info: "#005e85",
				DiffAddBG: "#cfe2cc", DiffAddFG: "#26520e", DiffDelBG: "#ebd0d7", DiffDelFG: "#991734",
				ANSI: [16]string{
					"#2b4d9b", "#b51d3f", "#346816", "#7d5406", "#1d55b8", "#7038a8", "#005e85", "#4c5a8a",
					"#586387", "#991734", "#28540f", "#664304", "#154396", "#5c2b8c", "#004c6e", "#2b4d9b",
				},
			},
		},
		{
			Label: "Gruvbox Light", Description: "Light · warm parchment",
			Theme: Theme{
				Name: "gruvbox-light", Background: "#fbf1c7", Foreground: "#3c3836", Accent: "#af3a03",
				Success: "#585c04", Warning: "#945802", Danger: "#9d0006", Info: "#076678",
				DiffAddBG: "#e7eac0", DiffAddFG: "#464903", DiffDelBG: "#f5d8c8", DiffDelFG: "#880005",
				ANSI: [16]string{
					"#3c3836", "#9d0006", "#585c04", "#945802", "#076678", "#8f3f71", "#2e6d4b", "#5c544e",
					"#6b6159", "#850005", "#474a03", "#7a4700", "#055261", "#78325d", "#24573c", "#3c3836",
				},
			},
		},
		{
			Label: "Rosé Pine Dawn", Description: "Light · warm rose paper",
			Theme: Theme{
				Name: "rose-pine-dawn", Background: "#faf4ed", Foreground: "#575279", Accent: "#9a435d",
				Success: "#23627a", Warning: "#91580b", Danger: "#a63856", Info: "#684b8f",
				DiffAddBG: "#dfecee", DiffAddFG: "#1b5064", DiffDelBG: "#f5dfe4", DiffDelFG: "#8f2c47",
				ANSI: [16]string{
					"#575279", "#a63856", "#23627a", "#91580b", "#286983", "#684b8f", "#9a435d", "#665f82",
					"#716a8c", "#8f2c47", "#1b5064", "#784708", "#1e556b", "#553b78", "#80344c", "#423e5e",
				},
			},
		},
		{
			Label: "Solarized Light", Description: "Light · sand & cyan",
			Theme: Theme{
				Name: "solarized-light", Background: "#fdf6e3", Foreground: "#41575e", Accent: "#1764a3",
				Success: "#586600", Warning: "#8a6200", Danger: "#bd2320", Info: "#1764a3",
				DiffAddBG: "#e8eed0", DiffAddFG: "#465200", DiffDelBG: "#f7ded8", DiffDelFG: "#9e1c19",
				ANSI: [16]string{
					"#073642", "#bd2320", "#586600", "#8a6200", "#1764a3", "#a82464", "#126e68", "#536970",
					"#5d737a", "#9e1c19", "#465200", "#735100", "#115187", "#8f1b53", "#0c5954", "#364b52",
				},
			},
		},
		{
			Label: "Everforest Light", Description: "Light · soft parchment & pine",
			Theme: Theme{
				Name: "everforest-light", Background: "#fdf6e3", Foreground: "#4c565c", Accent: "#537a00",
				Success: "#537a00", Warning: "#8f6500", Danger: "#b83034", Info: "#246c8a",
				DiffAddBG: "#e4edd1", DiffAddFG: "#416100", DiffDelBG: "#f7dede", DiffDelFG: "#992428",
				ANSI: [16]string{
					"#4c565c", "#b83034", "#537a00", "#8f6500", "#246c8a", "#9c406f", "#277052", "#5d686e",
					"#69757b", "#992428", "#416100", "#755200", "#1b5670", "#82315b", "#1d5940", "#3a4247",
				},
			},
		},
		{
			Label: "Kanagawa Lotus", Description: "Light · washi paper & indigo",
			Theme: Theme{
				Name: "kanagawa-lotus", Background: "#f2ecbc", Foreground: "#434357", Accent: "#3d5594",
				Success: "#4c6626", Warning: "#8a5a00", Danger: "#b5333d", Info: "#3b6b7a",
				DiffAddBG: "#dfe8bf", DiffAddFG: "#3a501b", DiffDelBG: "#f2d6d2", DiffDelFG: "#94242d",
				ANSI: [16]string{
					"#434357", "#b5333d", "#4c6626", "#8a5a00", "#3d5594", "#78498a", "#3b6b7a", "#5c5c70",
					"#68687d", "#94242d", "#3a501b", "#704800", "#2e4278", "#613870", "#2d5561", "#313142",
				},
			},
		},
		{
			Label: "Ayu Light", Description: "Light · crisp alabaster & tangerine",
			Theme: Theme{
				Name: "ayu-light", Background: "#fafafa", Foreground: "#4c5560", Accent: "#b55200",
				Success: "#4f7a00", Warning: "#966000", Danger: "#c42b33", Info: "#186ba8",
				DiffAddBG: "#e3f2d5", DiffAddFG: "#3c5e00", DiffDelBG: "#fae0e0", DiffDelFG: "#a32027",
				ANSI: [16]string{
					"#3f4752", "#c42b33", "#4f7a00", "#966000", "#186ba8", "#7d44a8", "#207a64", "#5c6673",
					"#6a7582", "#a32027", "#3c5e00", "#7a4e00", "#12568a", "#66348c", "#17614f", "#2e353d",
				},
			},
		},
		{
			Label: "Flexoki Light", Description: "Light · warm book paper & ink",
			Theme: Theme{
				Name: "flexoki-light", Background: "#fffcf0", Foreground: "#100f0f", Accent: "#9e4915",
				Success: "#4f5e0c", Warning: "#8a6700", Danger: "#af3029", Info: "#205ea6",
				DiffAddBG: "#e7edd1", DiffAddFG: "#3e4a08", DiffDelBG: "#f9dfdc", DiffDelFG: "#8f241e",
				ANSI: [16]string{
					"#100f0f", "#af3029", "#4f5e0c", "#8a6700", "#205ea6", "#a02f6f", "#24736c", "#575653",
					"#666561", "#8f241e", "#3e4a08", "#705300", "#184b87", "#822359", "#1a5c56", "#100f0f",
				},
			},
		},
		{
			Label: "One Light", Description: "Light · clean porcelain & azure",
			Theme: Theme{
				Name: "one-light", Background: "#fafafa", Foreground: "#383a42", Accent: "#2b5fd9",
				Success: "#34783a", Warning: "#946200", Danger: "#c9352b", Info: "#017090",
				DiffAddBG: "#e0f2e2", DiffAddFG: "#265e2b", DiffDelBG: "#fae0de", DiffDelFG: "#a6281f",
				ANSI: [16]string{
					"#383a42", "#c9352b", "#34783a", "#946200", "#2b5fd9", "#8c2294", "#017090", "#5b5e6b",
					"#696c77", "#a6281f", "#265e2b", "#784f00", "#214bb3", "#701878", "#015973", "#23252b",
				},
			},
		},
		{
			Label: "Nord Light", Description: "Light · snow storm & frost",
			Theme: Theme{
				Name: "nord-light", Background: "#eceff4", Foreground: "#2e3440", Accent: "#3b6594",
				Success: "#436e36", Warning: "#8c5c00", Danger: "#a83640", Info: "#29697d",
				DiffAddBG: "#dcead9", DiffAddFG: "#34572a", DiffDelBG: "#f2dce0", DiffDelFG: "#8a2932",
				ANSI: [16]string{
					"#2e3440", "#a83640", "#436e36", "#8c5c00", "#3b6594", "#7e4d7a", "#29697d", "#4c566a",
					"#586378", "#8a2932", "#34572a", "#734b00", "#2d5078", "#663c63", "#1f5363", "#242933",
				},
			},
		},
		// --- Adaptive terminal themes ---
		{
			Label: "Auto", Description: "Follow terminal appearance · auto dark / light",
			Theme: Theme{
				Name: "auto", Mode: "auto", Dark: "dodo", Light: "dodo-paper",
				Background: "#121110", Foreground: "#EDE8E1", Accent: "#E87A48",
			},
		},
		{
			Label: "Terminal Default", Description: "No background · terminal foreground and ANSI palette",
			Theme: Theme{
				Name: "terminal-default", Background: "#121110", Foreground: "#EDE8E1", Accent: "#E87A48",
			},
		},
		{
			Label: "dodo-classic", Description: "Dark · obsidian & terracotta",
			Theme: Theme{
				Name: "dodo-classic", Background: "#121110", Foreground: "#EDE8E1", Accent: "#E87A48",
				Success: "#78C27A", Warning: "#E6B455", Danger: "#E87880", Info: "#73B8F1",
				DiffAddBG: "#1C2D20", DiffAddFG: "#8EDB93", DiffDelBG: "#331D20", DiffDelFG: "#F0888F",
				ANSI: [16]string{
					"#1C1A18", "#E06C75", "#78C27A", "#E6B455", "#73B8F1", "#D48BC4", "#66C2B5", "#D6CFC5",
					"#877F76", "#F0888F", "#8EDB93", "#F2C879", "#93CCF7", "#E5A8D8", "#85D6CA", "#EDE8E1",
				},
			},
		},
	}
}

func FindTheme(name string) (ThemePreset, bool) {
	for _, preset := range ThemePresets() {
		if strings.EqualFold(preset.Theme.Name, name) {
			return preset, true
		}
	}
	return ThemePreset{}, false
}

// SaveTheme selects a built-in or external theme preset, updating theme.mode
// for "auto" and clearing stale hex color overrides (background unless
// "transparent", foreground, accent, syntax) while retaining unrelated
// settings, comments, auto dark/light pairs, theme.overrides, and unknown keys.
func SaveTheme(path, name string) error {
	if _, ok := FindThemeInConfig(path, name); !ok {
		return fmt.Errorf("unknown theme %q", name)
	}
	keepTransparentBG := false
	if data, err := os.ReadFile(path); err == nil {
		var raw struct {
			Theme struct {
				Background string `json:"background"`
			} `json:"theme"`
		}
		if UnmarshalJSONC(path, data, &raw) == nil && isTransparentKeyword(raw.Theme.Background) {
			keepTransparentBG = true
		}
	}
	ops := []JSONCPatch{
		{Path: []string{"theme", "name"}, Value: name},
		{Path: []string{"theme", "foreground"}, Delete: true},
		{Path: []string{"theme", "accent"}, Delete: true},
		{Path: []string{"theme", "syntax"}, Delete: true},
	}
	if !keepTransparentBG {
		ops = append(ops, JSONCPatch{Path: []string{"theme", "background"}, Delete: true})
	}
	if strings.EqualFold(name, "auto") {
		ops = append(ops, JSONCPatch{Path: []string{"theme", "mode"}, Value: "auto"})
	} else {
		ops = append(ops, JSONCPatch{Path: []string{"theme", "mode"}, Delete: true})
	}
	return patchSettingsMode(path, false, ops)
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
		{Path: []string{"theme", "overrides"}, Delete: true},
	})
}

// SaveThemeBackground updates only theme.background ("transparent" or empty to clear).
func SaveThemeBackground(path, background string) error {
	bg := strings.TrimSpace(background)
	if bg != "" && !isTransparentKeyword(bg) {
		if _, ok := NormalizeHexColor(bg); !ok {
			return fmt.Errorf("invalid theme background %q", background)
		}
	}
	return updateSettingsMode(path, false, func(settings map[string]json.RawMessage) error {
		themeObj := extractThemeObject(settings)
		for existing := range themeObj {
			if strings.EqualFold(existing, "background") {
				delete(themeObj, existing)
			}
		}
		for existing, raw := range themeObj {
			if !strings.EqualFold(existing, "overrides") {
				continue
			}
			var overrides map[string]json.RawMessage
			if err := json.Unmarshal(raw, &overrides); err == nil {
				for k := range overrides {
					if canon, ok := CanonicalThemeOverrideKey(k); ok && canon == "background" {
						delete(overrides, k)
					}
				}
				if len(overrides) == 0 {
					delete(themeObj, existing)
				} else if ovRaw, err := json.Marshal(overrides); err == nil {
					themeObj[existing] = ovRaw
				}
			}
		}
		if bg != "" {
			if isTransparentKeyword(bg) {
				bg = "transparent"
			}
			raw, err := json.Marshal(bg)
			if err != nil {
				return err
			}
			themeObj["background"] = raw
		}
		encoded, err := json.Marshal(themeObj)
		if err != nil {
			return err
		}
		settings["theme"] = encoded
		return nil
	})
}

// SaveThemeAutoPair updates theme.dark and/or theme.light for auto mode without
// clobbering unrelated theme fields or settings.
func SaveThemeAutoPair(path, dark, light string) error {
	if d := strings.TrimSpace(dark); d != "" {
		if strings.EqualFold(d, "auto") {
			return fmt.Errorf("theme.dark cannot be %q", d)
		}
		if _, ok := FindThemeInConfig(path, d); !ok {
			return fmt.Errorf("unknown theme.dark %q", d)
		}
	}
	if l := strings.TrimSpace(light); l != "" {
		if strings.EqualFold(l, "auto") {
			return fmt.Errorf("theme.light cannot be %q", l)
		}
		if _, ok := FindThemeInConfig(path, l); !ok {
			return fmt.Errorf("unknown theme.light %q", l)
		}
	}
	return updateSettingsMode(path, false, func(settings map[string]json.RawMessage) error {
		themeObj := extractThemeObject(settings)
		if d := strings.TrimSpace(dark); d != "" {
			raw, _ := json.Marshal(d)
			themeObj["dark"] = raw
		}
		if l := strings.TrimSpace(light); l != "" {
			raw, _ := json.Marshal(l)
			themeObj["light"] = raw
		}
		encoded, err := json.Marshal(themeObj)
		if err != nil {
			return err
		}
		settings["theme"] = encoded
		return nil
	})
}

func extractThemeObject(settings map[string]json.RawMessage) map[string]json.RawMessage {
	themeObj := map[string]json.RawMessage{}
	for existing, raw := range settings {
		if strings.EqualFold(existing, "theme") {
			_ = json.Unmarshal(raw, &themeObj)
			if existing != "theme" {
				delete(settings, existing)
			}
		}
	}
	return themeObj
}
