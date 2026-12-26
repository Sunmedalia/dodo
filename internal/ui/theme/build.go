package theme

import (
	"encoding/binary"
	"hash/fnv"
	"slices"
	"strings"

	"dodo/internal/config"
	"dodo/internal/term/color"
	"dodo/internal/term/tty"
	"github.com/gdamore/tcell/v3"
)

// BuildOptions controls how Build resolves adaptive modes, external presets,
// transparent-by-default canvas behavior, and terminal color capabilities.
type BuildOptions struct {
	TermColors         tty.DefaultColors
	Scheme             tty.ColorScheme
	TerminalIsLight    bool
	HasTerminalIsLight bool
	NoColor            bool
	LowColor           bool
	ConfigPath         string
	Presets            []config.ThemePreset
	DefaultTransparent bool
}

func themeConfigForName(name string) config.Theme {
	n := strings.TrimSpace(name)
	if strings.EqualFold(n, "auto") {
		return config.Theme{Name: "auto", Mode: "auto"}
	}
	return config.Theme{Name: n}
}

func findPreset(opts BuildOptions, name string) (config.ThemePreset, bool) {
	if len(opts.Presets) > 0 {
		for _, pr := range opts.Presets {
			if strings.EqualFold(pr.Theme.Name, name) {
				return pr, true
			}
		}
	}
	if opts.ConfigPath != "" {
		return config.FindThemeInConfig(opts.ConfigPath, name)
	}
	return config.FindTheme(name)
}

func detectedLight(opts BuildOptions) bool {
	if isLight, known := tty.DetectedLightMode(opts.Scheme, opts.TermColors, tty.DefaultColors{}); known {
		return isLight
	}
	if opts.HasTerminalIsLight {
		return opts.TerminalIsLight
	}
	return false
}

// Build constructs a full WCAG-compliant UI Theme from a config.Theme (any of
// the 47+ built-in or external JSON/Base16/Base24/Ghostty presets, plus auto,
// terminal-default, transparent/opaque background, 27 UI + 16 ANSI overrides,
// NO_COLOR, and LowColor fallbacks).
func canonicalizeThemeOverrides(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		if canon, ok := config.CanonicalThemeOverrideKey(k); ok {
			out[canon] = v
		} else {
			out[k] = v
		}
	}
	return out
}

func Build(cfg config.Theme, opts BuildOptions) Theme {
	if len(cfg.Overrides) > 0 {
		cfg = cfg.Clone()
		cfg.Overrides = canonicalizeThemeOverrides(cfg.Overrides)
	}
	resolved, resolvedName, presetBG, usedClassicFallback := resolveEffectiveConfig(cfg, opts)

	if strings.EqualFold(strings.TrimSpace(resolved.Name), "terminal-default") {
		th := buildTerminalDefault(resolved, opts)
		if opts.NoColor {
			th = applyNoColor(th)
		}
		th.Fingerprint = computeThemeFingerprint(th)
		return th
	}

	// Preserve restrained classic v2 palettes when explicitly requesting "dark",
	// "light", or "high-contrast" (or unconfigured auto) with no color overrides
	// and transparent canvas mode enabled.
	if usedClassicFallback && (opts.DefaultTransparent || cfg.IsTransparent()) && len(cfg.Overrides) == 0 && cfg.Foreground == "" && cfg.Accent == "" && !cfg.IsOpaque() && !hasExplicitHexBG(cfg, presetBG) {
		var th Theme
		switch strings.ToLower(resolvedName) {
		case "light":
			th = LightTheme()
		case "high-contrast":
			th = HighContrastTheme()
		default:
			th = DarkTheme()
		}
		th.LowColor = opts.LowColor
		if opts.NoColor {
			th = applyNoColor(th)
		}
		th.Fingerprint = computeThemeFingerprint(th)
		return th
	}

	transparent := resolveTransparentMode(cfg, resolved, presetBG, opts)
	refBG := resolveReferenceBG(resolved, presetBG, transparent, opts)

	fg := parseHexColor(resolved.Foreground, tcell.NewRGBColor(0xED, 0xE8, 0xE1))
	accent := parseHexColor(resolved.Accent, tcell.NewRGBColor(0x8D, 0xBE, 0xFF))

	if ov, ok := resolved.Overrides["background"]; ok {
		low := strings.ToLower(strings.TrimSpace(ov))
		switch low {
		case "transparent", "none":
			transparent = true
		case "opaque":
			transparent = false
		default:
			if c := parseHexColor(ov, tcell.ColorDefault); c.Valid() {
				transparent = false
				refBG = c
			}
		}
	}
	if ov, ok := resolved.Overrides["foreground"]; ok {
		if c := parseHexColor(ov, tcell.ColorDefault); c.Valid() {
			fg = c
		}
	}
	if ov, ok := resolved.Overrides["accent"]; ok {
		if c := parseHexColor(ov, tcell.ColorDefault); c.Valid() {
			accent = c
		}
	}

	_, hasExplicitFG := resolved.Overrides["foreground"]
	polarityMismatch := false
	if !hasExplicitFG && color.ContrastRatio(fg, refBG) < 4.5 {
		polarityMismatch = true
		fg = color.EnsureContrastOKLab(fg, refBG, 7.0)
		if color.ContrastRatio(fg, refBG) < 4.5 {
			fg = color.BestOnColor(refBG)
		}
	}

	isLight := color.IsLightWCAG(refBG)
	th := buildDerivedTokens(resolved, resolvedName, refBG, fg, accent, isLight, polarityMismatch)
	hasExplicitSurf := applyThemeOverrides(&th, resolved.Overrides)

	// Recompute adaptive foregrounds & dividers after overrides.
	th.PrefixBG = th.Warning
	th.PrefixFG = color.BestOnColor(th.PrefixBG)
	if ov, ok := resolved.Overrides["onWarning"]; ok {
		if c := parseHexColor(ov, tcell.ColorDefault); c.Valid() {
			th.PrefixFG = c
		}
	}

	if transparent {
		th.Surface0 = tcell.ColorDefault
		if !hasExplicitSurf["surface"] && !hasExplicitSurf["chromeBg"] {
			th.Surface1 = tcell.ColorDefault
		}
		if !hasExplicitSurf["codeBg"] {
			th.CodeBG = tcell.ColorDefault
		}
		if !hasExplicitSurf["tableHeaderBg"] {
			th.TableHeaderBG = tcell.ColorDefault
		}
	}

	th.LowColor = opts.LowColor
	if opts.NoColor {
		th = applyNoColor(th)
	}
	th.Fingerprint = computeThemeFingerprint(th)
	return th
}

func resolveEffectiveConfig(cfg config.Theme, opts BuildOptions) (resolved config.Theme, resolvedName string, presetBG string, classic bool) {
	mode := strings.ToLower(strings.TrimSpace(cfg.Mode))
	name := strings.ToLower(strings.TrimSpace(cfg.Name))
	isAuto := cfg.IsAuto() || (name == "" && mode == "")

	if isAuto {
		isLight := detectedLight(opts)
		if strings.TrimSpace(cfg.Dark) == "" && strings.TrimSpace(cfg.Light) == "" && (name == "" || name == "auto") && cfg.Background == "" && cfg.Foreground == "" && cfg.Accent == "" {
			if isLight {
				return config.Theme{Name: "light", Background: "#F7F8FA", Foreground: "#1C2026", Accent: "#3D6394", Overrides: cfg.Overrides}, "light", "#F7F8FA", true
			}
			return config.Theme{Name: "dark", Background: "#13161C", Foreground: "#E6E8EC", Accent: "#82A8D9", Overrides: cfg.Overrides}, "dark", "#13161C", true
		}
		target := cfg.EffectiveDark()
		if isLight {
			target = cfg.EffectiveLight()
		}
		return resolvePresetTarget(cfg, target, isLight, opts)
	}

	if mode == "dark" || mode == "light" {
		if name == "" || name == "dark" || name == "light" || name == "auto" {
			if strings.TrimSpace(cfg.Dark) == "" && strings.TrimSpace(cfg.Light) == "" && cfg.Background == "" && cfg.Foreground == "" && cfg.Accent == "" {
				if mode == "light" {
					return config.Theme{Name: "light", Background: "#F7F8FA", Foreground: "#1C2026", Accent: "#3D6394", Overrides: cfg.Overrides}, "light", "#F7F8FA", true
				}
				return config.Theme{Name: "dark", Background: "#13161C", Foreground: "#E6E8EC", Accent: "#82A8D9", Overrides: cfg.Overrides}, "dark", "#13161C", true
			}
			target := cfg.EffectiveDark()
			if mode == "light" {
				target = cfg.EffectiveLight()
			}
			return resolvePresetTarget(cfg, target, mode == "light", opts)
		}
	}

	if name == "dark" || name == "light" {
		if name == "light" {
			return mergeClassicOverrides(cfg, config.Theme{Name: "light", Background: "#F7F8FA", Foreground: "#1C2026", Accent: "#3D6394"}), "light", "#F7F8FA", true
		}
		return mergeClassicOverrides(cfg, config.Theme{Name: "dark", Background: "#13161C", Foreground: "#E6E8EC", Accent: "#82A8D9"}), "dark", "#13161C", true
	}

	if name == "high-contrast" || name == "high_contrast" || name == "highcontrast" || name == "hc" {
		if preset, ok := findPreset(opts, "high-contrast"); ok {
			res := cfg.Clone()
			res.Name = "high-contrast"
			fillMissingFromPreset(&res, preset.Theme)
			return res, "high-contrast", preset.Theme.Background, true
		}
		return mergeClassicOverrides(cfg, config.Theme{Name: "high-contrast", Background: "#0B0D11", Foreground: "#F5F7FA", Accent: "#9EC2F0"}), "high-contrast", "#0B0D11", true
	}

	res := cfg.Clone()
	if res.Name == "" {
		res.Name = "dodo"
	}
	if !strings.EqualFold(res.Name, "terminal-default") {
		if preset, ok := findPreset(opts, res.Name); ok {
			presetBG = preset.Theme.Background
			fillMissingFromPreset(&res, preset.Theme)
			return res, preset.Theme.Name, presetBG, false
		}
	}
	return res, res.Name, presetBG, false
}

func resolvePresetTarget(cfg config.Theme, target string, isLight bool, opts BuildOptions) (config.Theme, string, string, bool) {
	preset, ok := findPreset(opts, target)
	if !ok {
		if isLight {
			preset, _ = config.FindTheme("github-light")
		} else {
			preset, _ = config.FindTheme("dodo")
		}
	}
	res := preset.Theme.Clone()
	if cfg.IsTransparent() {
		res.Background = "transparent"
	} else if cfg.IsOpaque() {
		res.Background = "opaque"
	} else if bg := strings.TrimSpace(cfg.Background); bg != "" {
		res.Background = bg
	}
	if fg := strings.TrimSpace(cfg.Foreground); fg != "" {
		res.Foreground = fg
	}
	if ac := strings.TrimSpace(cfg.Accent); ac != "" {
		res.Accent = ac
	}
	if syn := strings.TrimSpace(cfg.Syntax); syn != "" {
		res.Syntax = syn
	}
	if len(cfg.Overrides) > 0 {
		if res.Overrides == nil {
			res.Overrides = make(map[string]string, len(cfg.Overrides))
		}
		for k, v := range cfg.Overrides {
			res.Overrides[k] = v
		}
	}
	return res, res.Name, preset.Theme.Background, false
}

func mergeClassicOverrides(cfg, base config.Theme) config.Theme {
	out := base.Clone()
	if cfg.Background != "" {
		out.Background = cfg.Background
	}
	if cfg.Foreground != "" {
		out.Foreground = cfg.Foreground
	}
	if cfg.Accent != "" {
		out.Accent = cfg.Accent
	}
	if len(cfg.Overrides) > 0 {
		out.Overrides = cfg.Clone().Overrides
	}
	return out
}

func hasExplicitHexBG(cfg config.Theme, presetBG string) bool {
	if ov, ok := cfg.Overrides["background"]; ok {
		if _, isHex := config.NormalizeHexColor(ov); isHex {
			return true
		}
	}
	if bg := strings.TrimSpace(cfg.Background); bg != "" {
		if norm, isHex := config.NormalizeHexColor(bg); isHex {
			if pNorm, ok := config.NormalizeHexColor(presetBG); !ok || !strings.EqualFold(norm, pNorm) {
				return true
			}
		}
	}
	return false
}

func resolveTransparentMode(cfg, resolved config.Theme, presetBG string, opts BuildOptions) bool {
	if cfg.IsTransparent() || resolved.IsTransparent() {
		return true
	}
	if cfg.IsOpaque() || resolved.IsOpaque() {
		return false
	}
	if hasExplicitHexBG(cfg, presetBG) {
		return false
	}
	return opts.DefaultTransparent
}

func resolveReferenceBG(resolved config.Theme, presetBG string, transparent bool, opts BuildOptions) tcell.Color {
	if !transparent {
		if c := parseHexColor(resolved.Background, tcell.ColorDefault); c.Valid() {
			return c
		}
	}
	if c := parseHexColor(presetBG, tcell.ColorDefault); c.Valid() {
		return c
	}
	if c := parseHexColor(resolved.Background, tcell.ColorDefault); c.Valid() {
		return c
	}
	if opts.TermColors.Background.Valid() && opts.TermColors.Background.IsRGB() {
		return opts.TermColors.Background
	}
	fgProbe := parseHexColor(resolved.Foreground, tcell.NewRGBColor(0xED, 0xE8, 0xE1))
	if color.IsLightWCAG(fgProbe) {
		return tcell.NewRGBColor(0x13, 0x16, 0x1C)
	}
	return tcell.NewRGBColor(0xF7, 0xF8, 0xFA)
}

func buildDerivedTokens(resolved config.Theme, resolvedName string, refBG, fg, accent tcell.Color, isLight, polarityMismatch bool) Theme {
	var surf1, surf2, codeBG, inlineBG, tableHdrBG, border tcell.Color
	if isLight {
		surf1 = parseOr(resolved.Surface, color.MixOKLab(refBG, fg, 0.04))
		surf2 = parseOr(resolved.Raised, color.MixOKLab(refBG, fg, 0.08))
		codeBG = color.MixOKLab(refBG, fg, 0.05)
		inlineBG = color.MixOKLab(refBG, fg, 0.10)
		tableHdrBG = color.MixOKLab(refBG, fg, 0.08)
		border = parseOr(resolved.Border, color.MixOKLab(refBG, fg, 0.22))
	} else {
		surf1 = parseOr(resolved.Surface, color.MixOKLab(refBG, fg, 0.05))
		surf2 = parseOr(resolved.Raised, color.MixOKLab(refBG, fg, 0.10))
		codeBG = color.MixOKLab(refBG, fg, 0.05)
		inlineBG = color.MixOKLab(refBG, fg, 0.12)
		tableHdrBG = color.MixOKLab(refBG, fg, 0.10)
		border = parseOr(resolved.Border, color.MixOKLab(refBG, fg, 0.20))
	}
	if resolved.ChromeBG != "" {
		surf1 = parseOr(resolved.ChromeBG, surf1)
	}

	if color.ContrastRatio(fg, refBG) >= 4.5 {
		if color.ContrastRatio(fg, surf1) < 4.5 {
			surf1 = color.MixOKLab(refBG, fg, 0.025)
		}
		if color.ContrastRatio(fg, surf2) < 4.5 {
			surf2 = color.MixOKLab(refBG, fg, 0.045)
		}
		if color.ContrastRatio(fg, codeBG) < 4.5 {
			codeBG = color.MixOKLab(refBG, fg, 0.03)
		}
		if color.ContrastRatio(fg, tableHdrBG) < 4.5 {
			tableHdrBG = color.MixOKLab(refBG, fg, 0.045)
		}
	}

	textBGs := []tcell.Color{refBG, surf1, surf2, codeBG, tableHdrBG}
	mutedMin, disabledMin := 4.5, 3.0
	if slices.Contains(config.FeaturedThemeNames(), strings.ToLower(resolvedName)) {
		mutedMin, disabledMin = 5.5, 4.5
	}

	muted := color.EnsureContrastAgainstAll(parseOr(resolved.Muted, color.MixOKLab(fg, refBG, 0.30)), textBGs, mutedMin)
	disabled := color.EnsureContrastAgainstAll(parseOr(resolved.Disabled, color.MixOKLab(fg, refBG, 0.48)), textBGs, disabledMin)
	secondary := color.EnsureContrastAgainstAll(color.MixOKLab(fg, muted, 0.45), textBGs, mutedMin)

	accent = color.EnsureContrastAgainstAll(accent, []tcell.Color{refBG, surf1}, 4.5)
	borderFocus := color.EnsureContrastOKLab(accent, refBG, 3.0)
	borderSubtle := color.MixOKLab(refBG, border, 0.65)
	accentSoft := color.MixOKLab(refBG, accent, 0.55)

	var selBG tcell.Color
	if selExplicit := parseHexColor(resolved.Selection, tcell.ColorDefault); selExplicit.Valid() && color.ContrastRatio(fg, selExplicit) >= 4.5 {
		selBG = selExplicit
	} else {
		selBG = color.EnsureSelectionBG(refBG, accent, fg, isLight)
	}

	var defSuccess, defWarning, defDanger, defInfo tcell.Color
	if isLight {
		defSuccess = tcell.NewRGBColor(0x1C, 0x6E, 0x3E)
		defWarning = tcell.NewRGBColor(0x94, 0x4B, 0x06)
		defDanger = tcell.NewRGBColor(0xB5, 0x26, 0x26)
		defInfo = tcell.NewRGBColor(0x1B, 0x58, 0x99)
	} else {
		defSuccess = tcell.NewRGBColor(0x78, 0xC2, 0x7A)
		defWarning = tcell.NewRGBColor(0xE6, 0xB4, 0x55)
		defDanger = tcell.NewRGBColor(0xE8, 0x78, 0x80)
		defInfo = tcell.NewRGBColor(0x73, 0xB8, 0xF1)
	}
	semBGs := []tcell.Color{refBG, surf1}
	success := color.EnsureContrastAgainstAll(parseOr(resolved.Success, defSuccess), semBGs, 4.5)
	warning := color.EnsureContrastAgainstAll(parseOr(resolved.Warning, defWarning), semBGs, 4.5)
	danger := color.EnsureContrastAgainstAll(parseOr(resolved.Danger, defDanger), semBGs, 4.5)
	info := color.EnsureContrastAgainstAll(parseOr(resolved.Info, defInfo), semBGs, 4.5)

	diffTint := 0.14
	if isLight {
		diffTint = 0.13
	}
	diffAddBG := parseOr(resolved.DiffAddBG, color.MixOKLab(refBG, success, diffTint))
	diffAddWordBG := color.MixOKLab(diffAddBG, success, 0.25)
	diffAddFG := color.EnsureContrastOKLab(parseOr(resolved.DiffAddFG, success), diffAddBG, 4.5)
	diffDelBG := parseOr(resolved.DiffDelBG, color.MixOKLab(refBG, danger, diffTint))
	diffDelWordBG := color.MixOKLab(diffDelBG, danger, 0.25)
	diffDelFG := color.EnsureContrastOKLab(parseOr(resolved.DiffDelFG, danger), diffDelBG, 4.5)
	diffHunkBG := color.MixOKLab(refBG, info, diffTint)
	diffHunkFG := color.EnsureContrastOKLab(info, diffHunkBG, 4.5)

	inlineFG := color.EnsureContrastOKLab(color.MixOKLab(accent, fg, 0.35), inlineBG, 4.5)
	quoteBar := color.MixOKLab(border, accent, 0.45)

	th := Theme{
		Name:            resolvedName,
		ResolvedName:    resolvedName,
		IsDark:          !isLight,
		Surface0:        refBG,
		Surface1:        surf1,
		Surface2:        surf2,
		SurfaceAccent:   selBG,
		ReferenceBG:     refBG,
		TextPrimary:     fg,
		TextSecondary:   secondary,
		TextMuted:       muted,
		Disabled:        disabled,
		TextInverted:    color.BestOnColor(accent),
		BorderFocused:   borderFocus,
		BorderUnfocused: border,
		BorderSubtle:    borderSubtle,
		Divider:         border,
		DividerActive:   borderFocus,
		Accent:          accent,
		AccentSoft:      accentSoft,
		Success:         success,
		Warning:         warning,
		Error:           danger,
		Info:            info,
		DiffAddBG:       diffAddBG,
		DiffAddWordBG:   diffAddWordBG,
		DiffAddFG:       diffAddFG,
		DiffDelBG:       diffDelBG,
		DiffDelWordBG:   diffDelWordBG,
		DiffDelFG:       diffDelFG,
		DiffHunkBG:      diffHunkBG,
		DiffHunkFG:      diffHunkFG,
		CodeBG:          codeBG,
		InlineCodeBG:    inlineBG,
		InlineCodeFG:    inlineFG,
		TableHeaderBG:   tableHdrBG,
		QuoteBar:        quoteBar,
		PrefixBG:        warning,
		PrefixFG:        color.BestOnColor(warning),
	}
	rawANSI := resolved.ANSI
	if polarityMismatch {
		rawANSI = [16]string{}
	}
	th.ANSI = deriveANSIPalette(rawANSI, th)
	return th
}

func computeThemeFingerprint(th Theme) uint64 {
	h := fnv.New64a()
	var buf [8]byte
	writeU64 := func(v uint64) {
		binary.LittleEndian.PutUint64(buf[:], v)
		_, _ = h.Write(buf[:])
	}
	writeColor := func(c tcell.Color) {
		writeU64(uint64(c))
	}
	_, _ = h.Write([]byte(th.Name))
	_, _ = h.Write([]byte{0})
	_, _ = h.Write([]byte(th.ResolvedName))
	var flags uint64
	if th.IsDark {
		flags |= 1
	}
	if th.UseTerminalPalette {
		flags |= 2
	}
	if th.NoColor {
		flags |= 4
	}
	if th.LowColor {
		flags |= 8
	}
	writeU64(flags)
	for _, c := range []tcell.Color{
		th.Surface0, th.Surface1, th.Surface2, th.SurfaceAccent, th.ReferenceBG,
		th.TextPrimary, th.TextSecondary, th.TextMuted, th.Disabled, th.TextInverted,
		th.BorderFocused, th.BorderUnfocused, th.BorderSubtle, th.Divider, th.DividerActive,
		th.Accent, th.AccentSoft, th.Success, th.Warning, th.Error, th.Info,
		th.DiffAddBG, th.DiffAddWordBG, th.DiffAddFG, th.DiffDelBG, th.DiffDelWordBG, th.DiffDelFG, th.DiffHunkBG, th.DiffHunkFG,
		th.CodeBG, th.InlineCodeBG, th.InlineCodeFG, th.TableHeaderBG, th.QuoteBar, th.PrefixBG, th.PrefixFG,
	} {
		writeColor(c)
	}
	for i := range 16 {
		writeColor(th.ANSI[i])
	}
	sum := h.Sum64()
	if sum == 0 {
		return 1
	}
	return sum
}
