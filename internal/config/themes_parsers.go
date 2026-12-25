package config

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"
)

// ParseExternalThemeJSON parses a Dodo native JSON, Base16/Base24 JSON, or
// Ghostty-style JSON theme payload.
func ParseExternalThemeJSON(defaultName string, data []byte) (ThemePreset, error) {
	var rawMap map[string]json.RawMessage
	if err := json.Unmarshal(data, &rawMap); err != nil {
		return ThemePreset{}, err
	}
	if len(rawMap) == 0 {
		return ThemePreset{}, fmt.Errorf("empty theme JSON")
	}

	// Auto-detect Base16 / Base24 JSON (flat base00..base0F or nested under "palette").
	if isBase16Map(rawMap) {
		return ParseBase16Theme(defaultName, data)
	}
	if palRaw, ok := rawMap["palette"]; ok {
		var nested map[string]json.RawMessage
		if json.Unmarshal(palRaw, &nested) == nil && isBase16Map(nested) {
			return ParseBase16Theme(defaultName, data)
		}
	}

	// Native Dodo JSON (with Ghostty-JSON aliases like "selection-background", "cursor-color", "palette").
	var doc struct {
		Name        string          `json:"name"`
		Label       string          `json:"label"`
		Description string          `json:"description"`
		Background  string          `json:"background"`
		Foreground  string          `json:"foreground"`
		Accent      string          `json:"accent"`
		CursorColor string          `json:"cursor-color"`
		CursorAlt   string          `json:"cursorColor"`
		SelBG       string          `json:"selection-background"`
		SelBGAlt    string          `json:"selectionBackground"`
		Selection   string          `json:"selection"`
		Success     string          `json:"success"`
		Warning     string          `json:"warning"`
		Danger      string          `json:"danger"`
		Info        string          `json:"info"`
		DiffAddBG   string          `json:"diffAddBg"`
		DiffAddFG   string          `json:"diffAddFg"`
		DiffDelBG   string          `json:"diffDelBg"`
		DiffDelFG   string          `json:"diffDelFg"`
		Surface     string          `json:"surface"`
		Raised      string          `json:"raised"`
		ChromeBG    string          `json:"chromeBg"`
		Muted       string          `json:"muted"`
		Disabled    string          `json:"disabled"`
		Border      string          `json:"border"`
		ANSI        []string        `json:"ansi"`
		Palette     json.RawMessage `json:"palette"`
	}
	if err := json.Unmarshal(data, &doc); err != nil {
		return ThemePreset{}, err
	}

	bg := strings.TrimSpace(doc.Background)
	if isTransparentKeyword(bg) {
		bg = "transparent"
	} else {
		norm, ok := NormalizeHexColor(bg)
		if !ok {
			return ThemePreset{}, fmt.Errorf("missing or invalid background color")
		}
		bg = norm
	}
	fg, ok := NormalizeHexColor(doc.Foreground)
	if !ok {
		return ThemePreset{}, fmt.Errorf("missing or invalid foreground color")
	}

	var ansi16 [16]string
	for i := 0; i < len(doc.ANSI) && i < 16; i++ {
		if norm, ok := NormalizeHexColor(doc.ANSI[i]); ok {
			ansi16[i] = norm
		}
	}
	if len(doc.Palette) > 0 {
		var arr []string
		if json.Unmarshal(doc.Palette, &arr) == nil {
			for i := 0; i < len(arr) && i < 16; i++ {
				if ansi16[i] == "" {
					if norm, ok := NormalizeHexColor(arr[i]); ok {
						ansi16[i] = norm
					}
				}
			}
		} else {
			var obj map[string]string
			if json.Unmarshal(doc.Palette, &obj) == nil {
				for k, v := range obj {
					if idx, err := strconv.Atoi(strings.TrimSpace(k)); err == nil && idx >= 0 && idx < 16 && ansi16[idx] == "" {
						if norm, ok := NormalizeHexColor(v); ok {
							ansi16[idx] = norm
						}
					}
				}
			}
		}
	}

	accent := firstValidHex(doc.Accent, ansi16[4], ansi16[5], doc.CursorColor, doc.CursorAlt, fg)
	sel := firstValidHex(doc.Selection, doc.SelBG, doc.SelBGAlt)

	name := sanitizeThemeSlug(doc.Name)
	if name == "" {
		name = defaultName
	}
	label := sanitizeThemeText(doc.Label, 64)
	if label == "" {
		label = titleFromSlug(name)
	}
	desc := sanitizeThemeText(doc.Description, 120)
	if desc == "" {
		if bg != "transparent" && isLightHex(bg) {
			desc = "Light · custom theme"
		} else {
			desc = "Dark · custom theme"
		}
	}

	t := Theme{
		Name:       name,
		Background: bg,
		Foreground: fg,
		Accent:     accent,
		Success:    firstValidHex(doc.Success, ansi16[2]),
		Warning:    firstValidHex(doc.Warning, ansi16[3]),
		Danger:     firstValidHex(doc.Danger, ansi16[1]),
		Info:       firstValidHex(doc.Info, ansi16[6], ansi16[4]),
		DiffAddBG:  firstValidHex(doc.DiffAddBG),
		DiffAddFG:  firstValidHex(doc.DiffAddFG),
		DiffDelBG:  firstValidHex(doc.DiffDelBG),
		DiffDelFG:  firstValidHex(doc.DiffDelFG),
		Surface:    firstValidHex(doc.Surface),
		Raised:     firstValidHex(doc.Raised),
		ChromeBG:   firstValidHex(doc.ChromeBG),
		Muted:      firstValidHex(doc.Muted),
		Disabled:   firstValidHex(doc.Disabled),
		Border:     firstValidHex(doc.Border),
		Selection:  sel,
		ANSI:       ansi16,
	}
	return ThemePreset{Label: label, Description: desc, Theme: t, Custom: true}, nil
}

func isBase16Map(m map[string]json.RawMessage) bool {
	has := func(key string) bool {
		for k := range m {
			if strings.EqualFold(k, key) {
				return true
			}
		}
		return false
	}
	return has("base00") && has("base05") && has("base08") && has("base0D")
}

// ParseBase16Theme imports a standard Base16 (or Base24) JSON theme (either flat
// keys base00..base0F or nested under "palette").
func ParseBase16Theme(defaultName string, data []byte) (ThemePreset, error) {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return ThemePreset{}, err
	}
	colors := map[string]string{}
	extractStrings := func(src map[string]json.RawMessage) {
		for k, v := range src {
			var s string
			if json.Unmarshal(v, &s) == nil {
				colors[strings.ToLower(k)] = strings.TrimSpace(s)
			}
		}
	}
	extractStrings(raw)
	if palRaw, ok := raw["palette"]; ok {
		var nested map[string]json.RawMessage
		if json.Unmarshal(palRaw, &nested) == nil {
			extractStrings(nested)
		}
	}

	b := func(slot string) string {
		if norm, ok := NormalizeHexColor(colors[strings.ToLower(slot)]); ok {
			return norm
		}
		return ""
	}
	bg := b("base00")
	fg := b("base05")
	if bg == "" || fg == "" {
		return ThemePreset{}, fmt.Errorf("base16 theme missing base00 or base05")
	}
	b01 := b("base01")
	b02 := b("base02")
	b03 := b("base03")
	b04 := b("base04")
	b07 := firstValidHex(b("base07"), b("base06"), fg)
	b08 := b("base08") // red
	b09 := b("base09") // orange
	b0A := b("base0a") // yellow
	b0B := b("base0b") // green
	b0C := b("base0c") // cyan
	b0D := b("base0d") // blue
	b0E := b("base0e") // magenta

	// Optional Base24 bright slots (base12..base17)
	brRed := firstValidHex(b("base12"), b08)
	brYellow := firstValidHex(b("base13"), b0A)
	brGreen := firstValidHex(b("base14"), b0B)
	brCyan := firstValidHex(b("base15"), b0C)
	brBlue := firstValidHex(b("base16"), b0D)
	brMagenta := firstValidHex(b("base17"), b0E)

	ansi16 := [16]string{
		bg, b08, b0B, b0A, b0D, b0E, b0C, fg,
		b03, brRed, brGreen, brYellow, brBlue, brMagenta, brCyan, b07,
	}

	name := sanitizeThemeSlug(colors["slug"])
	if name == "" {
		name = defaultName
	}
	label := sanitizeThemeText(colors["scheme"], 64)
	if label == "" {
		label = sanitizeThemeText(colors["name"], 64)
	}
	if label == "" {
		label = titleFromSlug(name)
	}
	toneLabel := "Dark"
	if isLightHex(bg) {
		toneLabel = "Light"
	}
	desc := toneLabel + " · Base16"
	if author := sanitizeThemeText(colors["author"], 64); author != "" {
		desc += " · " + author
	}

	t := Theme{
		Name:       name,
		Background: bg,
		Foreground: fg,
		Accent:     firstValidHex(b0D, b0E, b09, fg),
		Success:    b0B,
		Warning:    firstValidHex(b0A, b09),
		Danger:     b08,
		Info:       firstValidHex(b0C, b0D),
		Surface:    b01,
		Raised:     b02,
		Selection:  b02,
		Muted:      b04,
		Disabled:   b03,
		Border:     b03,
		ANSI:       ansi16,
	}
	return ThemePreset{Label: label, Description: desc, Theme: t, Custom: true}, nil
}

func unquoteGhosttyValue(v string) string {
	v = strings.TrimSpace(v)
	if len(v) >= 2 && ((v[0] == '"' && v[len(v)-1] == '"') || (v[0] == '\'' && v[len(v)-1] == '\'')) {
		return strings.TrimSpace(v[1 : len(v)-1])
	}
	return v
}

// ParseGhosttyTheme parses a Ghostty key=value theme file (as shipped in
// Ghostty's themes directory: `palette = 0=#...`, `background = #...`,
// `foreground = #...`, `selection-background = #...`, `cursor-color = #...`).
func ParseGhosttyTheme(defaultName string, data []byte) (ThemePreset, error) {
	var bg, fg, selBG, cursorColor string
	var ansi16 [16]string
	foundAny := false

	for _, rawLine := range strings.Split(strings.ReplaceAll(string(data), "\r\n", "\n"), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		k, v, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key := strings.ToLower(strings.TrimSpace(k))
		switch key {
		case "background":
			val := unquoteGhosttyValue(stripGhosttyValueComment(v))
			if isTransparentKeyword(val) {
				bg = "transparent"
				foundAny = true
			} else if norm, ok := NormalizeHexColor(val); ok {
				bg = norm
				foundAny = true
			}
		case "foreground":
			val := unquoteGhosttyValue(stripGhosttyValueComment(v))
			if norm, ok := NormalizeHexColor(val); ok {
				fg = norm
				foundAny = true
			}
		case "selection-background":
			val := unquoteGhosttyValue(stripGhosttyValueComment(v))
			if norm, ok := NormalizeHexColor(val); ok {
				selBG = norm
			}
		case "cursor-color":
			val := unquoteGhosttyValue(stripGhosttyValueComment(v))
			if norm, ok := NormalizeHexColor(val); ok {
				cursorColor = norm
			}
		case "palette":
			idxStr, colorStr, ok := strings.Cut(unquoteGhosttyValue(v), "=")
			if !ok {
				continue
			}
			idx, err := strconv.Atoi(strings.TrimSpace(idxStr))
			if err != nil || idx < 0 || idx >= 16 {
				continue
			}
			if norm, ok := NormalizeHexColor(unquoteGhosttyValue(stripGhosttyValueComment(colorStr))); ok {
				ansi16[idx] = norm
				foundAny = true
			}
		}
	}

	if !foundAny || bg == "" || fg == "" {
		return ThemePreset{}, fmt.Errorf("not a valid Ghostty theme (requires background and foreground)")
	}

	accent := firstValidHex(ansi16[4], ansi16[5], cursorColor, fg)
	toneLabel := "Dark"
	if bg != "transparent" && isLightHex(bg) {
		toneLabel = "Light"
	}
	t := Theme{
		Name:       defaultName,
		Background: bg,
		Foreground: fg,
		Accent:     accent,
		Success:    ansi16[2],
		Warning:    ansi16[3],
		Danger:     ansi16[1],
		Info:       firstValidHex(ansi16[6], ansi16[4]),
		Selection:  selBG,
		ANSI:       ansi16,
	}
	return ThemePreset{
		Label:       titleFromSlug(defaultName),
		Description: toneLabel + " · Ghostty theme",
		Theme:       t,
		Custom:      true,
	}, nil
}

// stripGhosttyValueComment trims trailing inline `# ...` comments from a single
// Ghostty value (such as `#282a36 # background comment`), preserving a leading
// `#RRGGBB` hex token and quoted values.
func stripGhosttyValueComment(v string) string {
	v = strings.TrimSpace(v)
	inQuote := byte(0)
	for i := 0; i < len(v); i++ {
		c := v[i]
		if inQuote != 0 {
			if c == inQuote {
				inQuote = 0
			}
			continue
		}
		if c == '"' || c == '\'' {
			inQuote = c
			continue
		}
		if c == '#' && i > 0 && (v[i-1] == ' ' || v[i-1] == '\t') {
			return strings.TrimSpace(v[:i])
		}
	}
	return v
}

func firstValidHex(candidates ...string) string {
	for _, c := range candidates {
		if norm, ok := NormalizeHexColor(c); ok {
			return norm
		}
	}
	return ""
}

func titleFromSlug(slug string) string {
	parts := strings.FieldsFunc(slug, func(r rune) bool { return r == '-' || r == '_' || r == ' ' || r == '.' })
	for i, p := range parts {
		if r, size := utf8.DecodeRuneInString(p); r != utf8.RuneError && size > 0 {
			parts[i] = string(unicode.ToUpper(r)) + p[size:]
		}
	}
	if len(parts) == 0 {
		return slug
	}
	return strings.Join(parts, " ")
}
