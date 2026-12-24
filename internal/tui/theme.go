package tui

import (
	"slices"
	"strconv"
	"strings"

	"dodo/internal/config"
	"dodo/internal/terminal"
	"github.com/gdamore/tcell/v3"
)

// Palette holds the semantic colors for the active Dodo workbench theme.
type Palette struct {
	BG                 tcell.Color
	ReferenceBG        tcell.Color // opaque reference BG even when BG is ColorDefault (transparent mode)
	Surface            tcell.Color
	Raised             tcell.Color
	ChromeBG           tcell.Color
	FG                 tcell.Color
	Muted              tcell.Color
	Disabled           tcell.Color
	Accent             tcell.Color
	OnAccent           tcell.Color
	OnWarning          tcell.Color
	Border             tcell.Color
	BorderFocus        tcell.Color
	Selection          tcell.Color
	DropZoneBG         tcell.Color
	Success            tcell.Color
	Warning            tcell.Color
	Danger             tcell.Color
	Info               tcell.Color
	DiffAddBG          tcell.Color
	DiffAddWordBG      tcell.Color
	DiffAddFG          tcell.Color
	DiffDelBG          tcell.Color
	DiffDelWordBG      tcell.Color
	DiffDelFG          tcell.Color
	CodeBG             tcell.Color
	InlineCodeBG       tcell.Color
	InlineCodeFG       tcell.Color
	TableHeaderBG      tcell.Color
	QuoteBar           tcell.Color
	ANSI               [16]tcell.Color
	IsLight            bool
	UseTerminalPalette bool
	TransparentBG      bool
	NoColor            bool
	ResolvedName       string
}

type Styles struct {
	PaneTitle   tcell.Style
	ActiveTab   tcell.Style
	Base        tcell.Style
	Surface     tcell.Style
	Raised      tcell.Style
	Chrome      tcell.Style
	Muted       tcell.Style
	Accent      tcell.Style
	AccentPill  tcell.Style
	Selection   tcell.Style
	Border      tcell.Style
	BorderFocus tcell.Style
	Success     tcell.Style
	SuccessPill tcell.Style
	Warning     tcell.Style
	WarningPill tcell.Style
	Danger      tcell.Style
	DangerPill  tcell.Style
	Info        tcell.Style
	DiffAdd     tcell.Style
	DiffAddWord tcell.Style
	DiffDel     tcell.Style
	DiffDelWord tcell.Style
	CodeBlock   tcell.Style
	CodeBorder  tcell.Style
	InlineCode  tcell.Style
	TableHeader tcell.Style
	QuoteBar    tcell.Style
	Link        tcell.Style
	Strike      tcell.Style
}

type terminalColorSource interface {
	DefaultColors() terminal.DefaultColors
	ColorScheme() terminal.ColorScheme
	RequestColors()
	EnableColorSchemeNotifications()
	DisableColorSchemeNotifications()
	SetOnChange(func())
}

type themeBuildOptions struct {
	TermColors terminal.DefaultColors
	Scheme     terminal.ColorScheme
	NoColor    bool
	LowColor   bool
	ConfigPath string
	Presets    []config.ThemePreset // optional pre-loaded presets to avoid per-keystroke disk scans
}

type builtThemeCacheEntry struct {
	palette Palette
	styles  Styles
}

func findThemeFromOpts(opts themeBuildOptions, name string) (config.ThemePreset, bool) {
	if len(opts.Presets) > 0 {
		for _, pr := range opts.Presets {
			if strings.EqualFold(pr.Theme.Name, name) {
				return pr, true
			}
		}
	}
	return config.FindThemeInConfig(opts.ConfigPath, name)
}

func isTerminalAdaptiveTheme(name string) bool {
	n := strings.ToLower(strings.TrimSpace(name))
	return n == "auto" || n == "terminal-default"
}

func buildTheme(t config.Theme) (Palette, Styles) {
	return buildThemeWithOptions(t, themeBuildOptions{})
}

func resolveEffectiveTheme(t config.Theme, opts themeBuildOptions) (config.Theme, string) {
	mode := strings.ToLower(strings.TrimSpace(t.Mode))
	isAuto := t.IsAuto()
	if isAuto || mode == "dark" || mode == "light" {
		target := t.EffectiveDark()
		if mode == "light" {
			target = t.EffectiveLight()
		} else if isAuto {
			if isLight, known := terminal.DetectedLightMode(opts.Scheme, opts.TermColors, terminal.DefaultColors{}); known && isLight {
				target = t.EffectiveLight()
			}
		}
		preset, ok := findThemeFromOpts(opts, target)
		if !ok {
			if mode == "light" || (isAuto && target == t.EffectiveLight()) {
				preset, _ = config.FindTheme("github-light")
			} else {
				preset, _ = config.FindTheme("dodo")
			}
		}
		resolved := preset.Theme.Clone()
		if t.IsTransparent() {
			resolved.Background = "transparent"
		}
		if len(t.Overrides) > 0 {
			if resolved.Overrides == nil {
				resolved.Overrides = make(map[string]string, len(t.Overrides))
			}
			for k, v := range t.Overrides {
				resolved.Overrides[k] = v
			}
		}
		return resolved, resolved.Name
	}

	resolved := t.Clone()
	// Fill missing semantic/ANSI fields from matching preset when a partial config.Theme is constructed directly.
	if resolved.Name != "" && !strings.EqualFold(resolved.Name, "terminal-default") && (resolved.Success == "" || resolved.ANSI[1] == "") {
		if preset, ok := findThemeFromOpts(opts, resolved.Name); ok {
			fillMissingFromPreset(&resolved, preset.Theme)
		}
	}
	return resolved, resolved.Name
}

func fillMissingFromPreset(dst *config.Theme, base config.Theme) {
	if dst.Background == "" {
		dst.Background = base.Background
	}
	if dst.Foreground == "" {
		dst.Foreground = base.Foreground
	}
	if dst.Accent == "" {
		dst.Accent = base.Accent
	}
	if dst.Success == "" {
		dst.Success = base.Success
	}
	if dst.Warning == "" {
		dst.Warning = base.Warning
	}
	if dst.Danger == "" {
		dst.Danger = base.Danger
	}
	if dst.Info == "" {
		dst.Info = base.Info
	}
	if dst.DiffAddBG == "" {
		dst.DiffAddBG = base.DiffAddBG
	}
	if dst.DiffAddFG == "" {
		dst.DiffAddFG = base.DiffAddFG
	}
	if dst.DiffDelBG == "" {
		dst.DiffDelBG = base.DiffDelBG
	}
	if dst.DiffDelFG == "" {
		dst.DiffDelFG = base.DiffDelFG
	}
	for i := range 16 {
		if dst.ANSI[i] == "" {
			dst.ANSI[i] = base.ANSI[i]
		}
	}
}

func buildThemeWithOptions(t config.Theme, opts themeBuildOptions) (Palette, Styles) {
	resolved, resolvedName := resolveEffectiveTheme(t, opts)

	if strings.EqualFold(strings.TrimSpace(resolved.Name), "terminal-default") {
		p, st := buildTerminalDefaultTheme(resolved, opts)
		p.ResolvedName = "terminal-default"
		if opts.NoColor {
			applyNoColorFallback(&p, &st)
		}
		return p, st
	}

	transparent := resolved.IsTransparent()

	// Resolve opaque reference BG (needed for contrast math & PTY OSC 11 even when transparent).
	var refBG tcell.Color
	if transparent {
		if preset, ok := findThemeFromOpts(opts, resolvedName); ok && !preset.Theme.IsTransparent() {
			refBG = parseHexColor(preset.Theme.Background, tcell.ColorDefault)
		}
		if !refBG.Valid() && opts.TermColors.Background.Valid() && opts.TermColors.Background.IsRGB() {
			refBG = opts.TermColors.Background
		}
		if !refBG.Valid() {
			fgProbe := parseHexColor(resolved.Foreground, tcell.NewRGBColor(0xED, 0xE8, 0xE1))
			if colorIsLightWCAG(fgProbe) {
				refBG = tcell.NewRGBColor(0x12, 0x11, 0x10)
			} else {
				refBG = tcell.NewRGBColor(0xF7, 0xF3, 0xEC)
			}
		}
	} else {
		refBG = parseHexColor(resolved.Background, tcell.NewRGBColor(0x12, 0x11, 0x10))
	}

	fg := parseHexColor(resolved.Foreground, tcell.NewRGBColor(0xED, 0xE8, 0xE1))
	accent := parseHexColor(resolved.Accent, tcell.NewRGBColor(0x8D, 0xBE, 0xFF))

	// Apply top-level background/foreground/accent overrides early so derived surfaces adapt to them.
	if ov, ok := resolved.Overrides["background"]; ok {
		if strings.EqualFold(ov, "transparent") || strings.EqualFold(ov, "none") {
			transparent = true
		} else if c := parseHexColor(ov, tcell.ColorDefault); c.Valid() {
			transparent = false
			refBG = c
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

	// Guard against cross-polarity legacy background overrides (e.g. dark background
	// retained from an earlier config after switching to a light theme preset).
	_, hasExplicitFGOverride := resolved.Overrides["foreground"]
	polarityMismatch := false
	if !hasExplicitFGOverride && contrastRatio(fg, refBG) < 4.5 {
		polarityMismatch = true
		fg = ensureContrastOKLab(fg, refBG, 7.0)
		if contrastRatio(fg, refBG) < 4.5 {
			fg = bestOnColor(refBG)
		}
	}

	isLight := colorIsLightWCAG(refBG)

	var p Palette
	p.BG = refBG
	p.ReferenceBG = refBG
	p.FG = fg
	p.Accent = accent
	p.IsLight = isLight
	p.TransparentBG = transparent
	p.ResolvedName = resolvedName

	// Surfaces derived smoothly in perceptual OKLab space (or taken from explicit theme slots).
	if isLight {
		p.Surface = parseOr(resolved.Surface, mixOKLab(refBG, fg, 0.04))
		p.Raised = parseOr(resolved.Raised, mixOKLab(refBG, fg, 0.08))
		p.ChromeBG = parseOr(resolved.ChromeBG, mixOKLab(refBG, fg, 0.05))
		p.CodeBG = mixOKLab(refBG, fg, 0.05)
		p.InlineCodeBG = mixOKLab(refBG, fg, 0.10)
		p.TableHeaderBG = mixOKLab(refBG, fg, 0.08)
		p.Border = parseOr(resolved.Border, mixOKLab(refBG, fg, 0.22))
	} else {
		p.Surface = parseOr(resolved.Surface, mixOKLab(refBG, fg, 0.05))
		p.Raised = parseOr(resolved.Raised, mixOKLab(refBG, fg, 0.10))
		p.ChromeBG = parseOr(resolved.ChromeBG, mixOKLab(refBG, fg, 0.06))
		p.CodeBG = mixOKLab(refBG, fg, 0.05)
		p.InlineCodeBG = mixOKLab(refBG, fg, 0.12)
		p.TableHeaderBG = mixOKLab(refBG, fg, 0.10)
		p.Border = parseOr(resolved.Border, mixOKLab(refBG, fg, 0.20))
	}

	// Ensure elevated surfaces don't drag FG below WCAG AA 4.5:1 on tight-contrast themes.
	if contrastRatio(fg, refBG) >= 4.5 {
		if contrastRatio(fg, p.Surface) < 4.5 {
			p.Surface = mixOKLab(refBG, fg, 0.025)
		}
		if contrastRatio(fg, p.Raised) < 4.5 {
			p.Raised = mixOKLab(refBG, fg, 0.045)
		}
		if contrastRatio(fg, p.ChromeBG) < 4.5 {
			p.ChromeBG = mixOKLab(refBG, fg, 0.03)
		}
		if contrastRatio(fg, p.CodeBG) < 4.5 {
			p.CodeBG = mixOKLab(refBG, fg, 0.03)
		}
		if contrastRatio(fg, p.TableHeaderBG) < 4.5 {
			p.TableHeaderBG = mixOKLab(refBG, fg, 0.045)
		}
	}

	textBGs := []tcell.Color{refBG, p.Surface, p.Raised, p.ChromeBG, p.CodeBG, p.TableHeaderBG}
	mutedMin, disabledMin := 4.5, 3.0
	if slices.Contains(featuredThemes, resolvedName) {
		mutedMin, disabledMin = 5.5, 4.5
	}

	// Line numbers and placeholders also appear on raised controls.
	mutedRaw := parseOr(resolved.Muted, mixOKLab(fg, refBG, 0.30))
	p.Muted = ensureContrastAgainstAll(mutedRaw, textBGs, mutedMin)

	disabledRaw := parseOr(resolved.Disabled, mixOKLab(fg, refBG, 0.48))
	p.Disabled = ensureContrastAgainstAll(disabledRaw, textBGs, disabledMin)

	// Focus border >= 3.0:1 (WCAG 2.1 Non-Text Contrast) and Accent >= 4.5:1 against main surfaces.
	p.Accent = ensureContrastAgainstAll(p.Accent, []tcell.Color{refBG, p.Surface, p.ChromeBG}, 4.5)
	p.BorderFocus = ensureContrastOKLab(p.Accent, refBG, 3.0)

	// Selection background guaranteed readable with FG >= 4.5:1.
	if selExplicit := parseHexColor(resolved.Selection, tcell.ColorDefault); selExplicit.Valid() && contrastRatio(fg, selExplicit) >= 4.5 {
		p.Selection = selExplicit
	} else {
		p.Selection = ensureSelectionBG(refBG, p.Accent, fg, isLight)
	}

	// Per-theme semantic palette (fallback defaults only if external theme omitted them) + WCAG AA guard.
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
	semBGs := []tcell.Color{refBG, p.Surface, p.ChromeBG}
	p.Success = ensureContrastAgainstAll(parseOr(resolved.Success, defSuccess), semBGs, 4.5)
	p.Warning = ensureContrastAgainstAll(parseOr(resolved.Warning, defWarning), semBGs, 4.5)
	p.Danger = ensureContrastAgainstAll(parseOr(resolved.Danger, defDanger), semBGs, 4.5)
	p.Info = ensureContrastAgainstAll(parseOr(resolved.Info, defInfo), semBGs, 4.5)

	// Diff add / delete pairs with >= 4.5:1 contrast guarantee.
	diffTint := 0.14
	if isLight {
		diffTint = 0.13
	}
	p.DiffAddBG = parseOr(resolved.DiffAddBG, mixOKLab(refBG, p.Success, diffTint))
	p.DiffAddWordBG = mixOKLab(p.DiffAddBG, p.Success, 0.25)
	p.DiffAddFG = ensureContrastOKLab(parseOr(resolved.DiffAddFG, p.Success), p.DiffAddBG, 4.5)
	p.DiffDelBG = parseOr(resolved.DiffDelBG, mixOKLab(refBG, p.Danger, diffTint))
	p.DiffDelWordBG = mixOKLab(p.DiffDelBG, p.Danger, 0.25)
	p.DiffDelFG = ensureContrastOKLab(parseOr(resolved.DiffDelFG, p.Danger), p.DiffDelBG, 4.5)

	// Inline code & quote bar.
	p.InlineCodeFG = ensureContrastOKLab(mixOKLab(p.Accent, fg, 0.35), p.InlineCodeBG, 4.5)
	p.QuoteBar = mixOKLab(p.Border, p.Accent, 0.45)

	// ANSI 16 palette (from theme preset/external file, filling missing slots coherently).
	rawANSI := resolved.ANSI
	if polarityMismatch {
		rawANSI = [16]string{}
	}
	p.ANSI = buildANSIPalette(rawANSI, p)

	// Apply fine-grained theme.overrides (explicit user overrides take highest precedence).
	hasExplicitSurfaceOverride := map[string]bool{}
	hasExplicitOnAccent := false
	hasExplicitOnWarning := false
	for canon, rawVal := range resolved.Overrides {
		if canon == "background" {
			continue
		}
		c := parseHexColor(rawVal, tcell.ColorDefault)
		if !c.Valid() {
			continue
		}
		switch canon {
		case "foreground":
			p.FG = c
		case "accent":
			p.Accent = c
		case "surface":
			p.Surface = c
			hasExplicitSurfaceOverride["surface"] = true
		case "raised":
			p.Raised = c
			hasExplicitSurfaceOverride["raised"] = true
		case "chromeBg":
			p.ChromeBG = c
			hasExplicitSurfaceOverride["chromeBg"] = true
		case "muted":
			p.Muted = c
		case "disabled":
			p.Disabled = c
		case "border":
			p.Border = c
		case "borderFocus":
			p.BorderFocus = c
		case "selection":
			p.Selection = c
		case "onAccent":
			p.OnAccent = c
			hasExplicitOnAccent = true
		case "onWarning":
			p.OnWarning = c
			hasExplicitOnWarning = true
		case "success":
			p.Success = c
		case "warning":
			p.Warning = c
		case "danger":
			p.Danger = c
		case "info":
			p.Info = c
		case "diffAddBg":
			p.DiffAddBG = c
		case "diffAddFg":
			p.DiffAddFG = c
		case "diffDelBg":
			p.DiffDelBG = c
		case "diffDelFg":
			p.DiffDelFG = c
		case "codeBg":
			p.CodeBG = c
			hasExplicitSurfaceOverride["codeBg"] = true
		case "inlineCodeBg":
			p.InlineCodeBG = c
		case "inlineCodeFg":
			p.InlineCodeFG = c
		case "tableHeaderBg":
			p.TableHeaderBG = c
			hasExplicitSurfaceOverride["tableHeaderBg"] = true
		case "quoteBar":
			p.QuoteBar = c
		default:
			if rest, ok := strings.CutPrefix(canon, "ansi"); ok {
				if idx, err := strconv.Atoi(rest); err == nil && idx >= 0 && idx < 16 {
					p.ANSI[idx] = c
				}
			}
		}
	}

	// Adaptive pill foregrounds computed after any accent/warning overrides.
	if !hasExplicitOnAccent {
		p.OnAccent = bestOnColor(p.Accent)
	}
	if !hasExplicitOnWarning {
		p.OnWarning = bestOnColor(p.Warning)
	}
	dropTint := 0.22
	if isLight {
		dropTint = 0.16
	}
	p.DropZoneBG = mixOKLab(refBG, p.Accent, dropTint)

	// Transparent canvas mode: clear window/panel backgrounds to ColorDefault while
	// preserving all theme foreground, syntax, accent, semantic, selection, and ANSI 16 colors.
	if transparent {
		p.BG = tcell.ColorDefault
		if !hasExplicitSurfaceOverride["surface"] {
			p.Surface = tcell.ColorDefault
		}
		if !hasExplicitSurfaceOverride["raised"] {
			p.Raised = tcell.ColorDefault
		}
		if !hasExplicitSurfaceOverride["chromeBg"] {
			p.ChromeBG = tcell.ColorDefault
		}
		if !hasExplicitSurfaceOverride["codeBg"] {
			p.CodeBG = tcell.ColorDefault
		}
		if !hasExplicitSurfaceOverride["tableHeaderBg"] {
			p.TableHeaderBG = tcell.ColorDefault
		}
	}

	st := buildStyles(p)
	if opts.NoColor {
		applyNoColorFallback(&p, &st)
	} else if opts.LowColor {
		// On 8/16-color terminals, Reverse video guarantees legible selection and pills.
		p.DropZoneBG = tcell.ColorDefault
		st.Selection = tcell.StyleDefault.Reverse(true)
		st.ActiveTab = st.Selection.Bold(true)
		st.AccentPill = tcell.StyleDefault.Foreground(p.Accent).Reverse(true).Bold(true)
		st.SuccessPill = tcell.StyleDefault.Foreground(p.Success).Reverse(true).Bold(true)
		st.WarningPill = tcell.StyleDefault.Foreground(p.Warning).Reverse(true).Bold(true)
	}
	return p, st
}

func buildTerminalDefaultTheme(t config.Theme, opts themeBuildOptions) (Palette, Styles) {
	isLight, _ := terminal.DetectedLightMode(opts.Scheme, opts.TermColors, terminal.DefaultColors{})
	accent := tcell.ColorAqua
	if ov, ok := t.Overrides["accent"]; ok {
		if c := parseHexColor(ov, tcell.ColorDefault); c.Valid() {
			accent = c
		}
	} else if aHex := strings.TrimSpace(t.Accent); aHex != "" {
		// Honor explicit user top-level accent override while keeping the built-in
		// terminal-default preset purely on ANSI palette colors (no hardcoded RGB).
		if preset, ok := config.FindTheme("terminal-default"); !ok || !strings.EqualFold(aHex, preset.Theme.Accent) {
			if c := parseHexColor(aHex, tcell.ColorDefault); c.Valid() {
				accent = c
			}
		}
	}
	var p Palette
	p.BG = tcell.ColorDefault
	p.ReferenceBG = opts.TermColors.Background
	p.Surface = tcell.ColorDefault
	p.Raised = tcell.ColorDefault
	p.ChromeBG = tcell.ColorDefault
	p.FG = tcell.ColorDefault
	p.Muted = tcell.ColorGray
	p.Disabled = tcell.ColorGray
	p.Accent = accent
	p.OnAccent = bestOnColor(accent)
	p.OnWarning = tcell.ColorBlack
	p.Border = tcell.ColorGray
	p.BorderFocus = accent
	p.Selection = tcell.ColorDefault
	p.DropZoneBG = tcell.ColorDefault
	p.Success = tcell.ColorGreen
	p.Warning = tcell.ColorYellow
	p.Danger = tcell.ColorRed
	p.Info = tcell.ColorAqua
	p.DiffAddBG = tcell.ColorDefault
	p.DiffAddWordBG = tcell.ColorDarkGreen
	p.DiffAddFG = tcell.ColorGreen
	p.DiffDelBG = tcell.ColorDefault
	p.DiffDelWordBG = tcell.ColorMaroon
	p.DiffDelFG = tcell.ColorRed
	p.CodeBG = tcell.ColorDefault
	p.InlineCodeBG = tcell.ColorDefault
	p.InlineCodeFG = tcell.ColorAqua
	p.TableHeaderBG = tcell.ColorDefault
	p.QuoteBar = tcell.ColorGray
	p.IsLight = isLight
	p.UseTerminalPalette = true
	for i := range 16 {
		p.ANSI[i] = tcell.PaletteColor(i)
	}

	st := buildStyles(p)
	if opts.LowColor {
		// Avoid ANSI index 8 (ColorGray) collapsing to black on 8-color terminals.
		st.Muted = tcell.StyleDefault.Dim(true)
		st.Border = tcell.StyleDefault.Dim(true)
		st.QuoteBar = tcell.StyleDefault.Dim(true)
	}
	// Reverse video selection & pills guarantee readability on both dark and light outer terminals.
	st.Selection = tcell.StyleDefault.Reverse(true)
	st.ActiveTab = st.Selection.Bold(true)
	st.AccentPill = tcell.StyleDefault.Foreground(p.Accent).Reverse(true).Bold(true)
	st.SuccessPill = tcell.StyleDefault.Foreground(p.Success).Reverse(true).Bold(true)
	st.WarningPill = tcell.StyleDefault.Foreground(p.Warning).Reverse(true).Bold(true)
	return p, st
}

func buildStyles(p Palette) Styles {
	// Limit the tint to the padded title, keeping empty header cells stable
	// when switching focus. Resolve contrast once per theme.
	titleBG := p.Surface
	if !p.TransparentBG && !p.UseTerminalPalette {
		titleBG = mixOKLab(titleBG, p.Accent, 0.08)
	}
	base := tcell.StyleDefault.Background(p.BG).Foreground(p.FG)
	return Styles{
		PaneTitle:   tcell.StyleDefault.Background(titleBG).Foreground(ensureContrastOKLab(p.Accent, titleBG, 4.5)).Bold(true),
		ActiveTab:   tcell.StyleDefault.Background(p.Selection).Foreground(ensureContrastOKLab(p.Accent, p.Selection, 4.5)).Bold(true),
		Base:        base,
		Surface:     tcell.StyleDefault.Background(p.Surface).Foreground(p.FG),
		Raised:      tcell.StyleDefault.Background(p.Raised).Foreground(p.FG),
		Chrome:      tcell.StyleDefault.Background(p.ChromeBG).Foreground(p.FG),
		Muted:       base.Foreground(p.Muted),
		Accent:      base.Foreground(p.Accent),
		AccentPill:  tcell.StyleDefault.Background(p.Accent).Foreground(p.OnAccent).Bold(true),
		Selection:   tcell.StyleDefault.Background(p.Selection).Foreground(p.FG).Bold(true),
		Border:      base.Foreground(p.Border),
		BorderFocus: base.Foreground(p.BorderFocus),
		Success:     base.Foreground(p.Success),
		SuccessPill: tcell.StyleDefault.Background(p.Success).Foreground(p.OnAccent).Bold(true),
		Warning:     base.Foreground(p.Warning),
		WarningPill: tcell.StyleDefault.Background(p.Warning).Foreground(p.OnWarning).Bold(true),
		Danger:      base.Foreground(p.Danger),
		DangerPill:  tcell.StyleDefault.Background(p.Danger).Foreground(p.OnAccent).Bold(true),
		Info:        base.Foreground(p.Info),
		DiffAdd:     tcell.StyleDefault.Background(p.DiffAddBG).Foreground(p.DiffAddFG),
		DiffAddWord: tcell.StyleDefault.Background(p.DiffAddWordBG).Foreground(p.DiffAddFG).Bold(true),
		DiffDel:     tcell.StyleDefault.Background(p.DiffDelBG).Foreground(p.DiffDelFG),
		DiffDelWord: tcell.StyleDefault.Background(p.DiffDelWordBG).Foreground(p.DiffDelFG).Bold(true),
		CodeBlock:   tcell.StyleDefault.Background(p.CodeBG).Foreground(p.FG),
		CodeBorder:  tcell.StyleDefault.Background(p.CodeBG).Foreground(p.Border),
		InlineCode:  tcell.StyleDefault.Background(p.InlineCodeBG).Foreground(p.InlineCodeFG),
		TableHeader: tcell.StyleDefault.Background(p.TableHeaderBG).Foreground(p.FG).Bold(true),
		QuoteBar:    base.Foreground(p.QuoteBar),
		Link:        base.Foreground(p.Info).Underline(true),
		Strike:      base.Foreground(p.Muted).StrikeThrough(true),
	}
}

func applyNoColorFallback(p *Palette, st *Styles) {
	p.NoColor = true
	p.BG = tcell.ColorDefault
	p.ReferenceBG = tcell.ColorDefault
	p.Surface = tcell.ColorDefault
	p.Raised = tcell.ColorDefault
	p.ChromeBG = tcell.ColorDefault
	p.FG = tcell.ColorDefault
	p.Muted = tcell.ColorDefault
	p.Disabled = tcell.ColorDefault
	p.Accent = tcell.ColorDefault
	p.OnAccent = tcell.ColorDefault
	p.OnWarning = tcell.ColorDefault
	p.Border = tcell.ColorDefault
	p.BorderFocus = tcell.ColorDefault
	p.Selection = tcell.ColorDefault
	p.DropZoneBG = tcell.ColorDefault
	p.Success = tcell.ColorDefault
	p.Warning = tcell.ColorDefault
	p.Danger = tcell.ColorDefault
	p.Info = tcell.ColorDefault
	p.DiffAddBG = tcell.ColorDefault
	p.DiffAddWordBG = tcell.ColorDefault
	p.DiffAddFG = tcell.ColorDefault
	p.DiffDelBG = tcell.ColorDefault
	p.DiffDelWordBG = tcell.ColorDefault
	p.DiffDelFG = tcell.ColorDefault
	p.CodeBG = tcell.ColorDefault
	p.InlineCodeBG = tcell.ColorDefault
	p.InlineCodeFG = tcell.ColorDefault
	p.TableHeaderBG = tcell.ColorDefault
	p.QuoteBar = tcell.ColorDefault
	p.ANSI = [16]tcell.Color{}

	base := tcell.StyleDefault
	*st = Styles{
		PaneTitle:   base.Bold(true),
		ActiveTab:   base.Reverse(true).Bold(true),
		Base:        base,
		Surface:     base,
		Raised:      base,
		Chrome:      base,
		Muted:       base.Dim(true),
		Accent:      base.Bold(true),
		AccentPill:  base.Reverse(true).Bold(true),
		Selection:   base.Reverse(true),
		Border:      base.Dim(true),
		BorderFocus: base.Bold(true),
		Success:     base.Bold(true),
		SuccessPill: base.Reverse(true).Bold(true),
		Warning:     base.Bold(true).Underline(true),
		WarningPill: base.Reverse(true).Bold(true),
		Danger:      base.Bold(true).Underline(true),
		DangerPill:  base.Reverse(true).Bold(true),
		Info:        base.Underline(true),
		DiffAdd:     base.Bold(true),
		DiffAddWord: base.Reverse(true).Bold(true),
		DiffDel:     base.Dim(true),
		DiffDelWord: base.Reverse(true).Dim(true),
		CodeBlock:   base,
		CodeBorder:  base.Dim(true),
		InlineCode:  base.Bold(true),
		TableHeader: base.Bold(true).Underline(true),
		QuoteBar:    base.Dim(true),
		Link:        base.Underline(true),
		Strike:      base.Dim(true).StrikeThrough(true),
	}
}
