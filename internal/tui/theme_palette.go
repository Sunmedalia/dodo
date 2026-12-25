package tui

import (
	"image/color"
	"os"
	"sort"
	"strconv"
	"strings"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/syntax"
	"dodo/internal/tui/tty"
	"github.com/gdamore/tcell/v3"
)

func buildANSIPalette(raw [16]string, p Palette) [16]tcell.Color {
	var defaults [16]tcell.Color
	if p.IsLight {
		defaults = [16]tcell.Color{
			p.FG,
			p.Danger,
			p.Success,
			p.Warning,
			p.Info,
			p.Accent,
			p.Info,
			p.Muted,
			p.Disabled,
			ensureContrastOKLab(mixOKLab(p.Danger, p.FG, 0.15), p.ReferenceBG, 4.5),
			ensureContrastOKLab(mixOKLab(p.Success, p.FG, 0.15), p.ReferenceBG, 4.5),
			ensureContrastOKLab(mixOKLab(p.Warning, p.FG, 0.15), p.ReferenceBG, 4.5),
			ensureContrastOKLab(mixOKLab(p.Info, p.FG, 0.15), p.ReferenceBG, 4.5),
			ensureContrastOKLab(mixOKLab(p.Accent, p.FG, 0.15), p.ReferenceBG, 4.5),
			ensureContrastOKLab(mixOKLab(p.Info, p.FG, 0.15), p.ReferenceBG, 4.5),
			p.FG,
		}
	} else {
		defaults = [16]tcell.Color{
			p.Surface,
			p.Danger,
			p.Success,
			p.Warning,
			p.Info,
			p.Accent,
			p.Info,
			p.FG,
			p.Muted,
			ensureContrastOKLab(mixOKLab(p.Danger, p.FG, 0.15), p.ReferenceBG, 4.5),
			ensureContrastOKLab(mixOKLab(p.Success, p.FG, 0.15), p.ReferenceBG, 4.5),
			ensureContrastOKLab(mixOKLab(p.Warning, p.FG, 0.15), p.ReferenceBG, 4.5),
			ensureContrastOKLab(mixOKLab(p.Info, p.FG, 0.15), p.ReferenceBG, 4.5),
			ensureContrastOKLab(mixOKLab(p.Accent, p.FG, 0.15), p.ReferenceBG, 4.5),
			ensureContrastOKLab(mixOKLab(p.Info, p.FG, 0.15), p.ReferenceBG, 4.5),
			p.FG,
		}
	}
	var out [16]tcell.Color
	for i := range 16 {
		if c := parseHexColor(raw[i], tcell.ColorDefault); c.Valid() {
			out[i] = c
		} else {
			out[i] = defaults[i]
		}
	}
	return out
}

func parseOr(hex string, fallback tcell.Color) tcell.Color {
	if c := parseHexColor(hex, tcell.ColorDefault); c.Valid() {
		return c
	}
	return fallback
}

func tcellColorToStd(c tcell.Color) color.Color {
	if !c.Valid() || c == tcell.ColorDefault || c == tcell.ColorReset {
		return nil
	}
	r, g, b := c.RGB()
	return color.RGBA{R: uint8(r), G: uint8(g), B: uint8(b), A: 0xff}
}

func parseHexColor(hex string, fallback tcell.Color) tcell.Color {
	s := strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(s) == 3 {
		s = string([]byte{s[0], s[0], s[1], s[1], s[2], s[2]})
	}
	if len(s) != 6 {
		return fallback
	}
	v, err := strconv.ParseUint(s, 16, 32)
	if err != nil {
		return fallback
	}
	return tcell.NewRGBColor(int32((v>>16)&0xff), int32((v>>8)&0xff), int32(v&0xff))
}

// syntaxStyle maps a lightweight syntax.TokenKind into a theme-harmonized style.
func (p Palette) syntaxStyle(tok syntax.TokenKind, bg tcell.Color) tcell.Style {
	if p.NoColor {
		base := tcell.StyleDefault
		switch tok {
		case syntax.TokenComment:
			return base.Italic(true)
		case syntax.TokenKeyword:
			return base.Bold(true)
		case syntax.TokenDecorator:
			return base.Underline(true)
		case syntax.TokenOperator:
			return base.Dim(true)
		default:
			return base
		}
	}
	base := tcell.StyleDefault.Background(bg).Foreground(p.FG)
	switch tok {
	case syntax.TokenComment:
		return base.Foreground(p.Muted)
	case syntax.TokenKeyword:
		return base.Foreground(p.Accent).Bold(true)
	case syntax.TokenString:
		return base.Foreground(p.Success)
	case syntax.TokenNumber:
		return base.Foreground(p.Warning)
	case syntax.TokenFunction:
		return base.Foreground(p.Info)
	case syntax.TokenType:
		return base.Foreground(p.Warning)
	case syntax.TokenDecorator:
		return base.Foreground(p.Accent)
	case syntax.TokenOperator:
		return base.Foreground(p.Muted)
	default:
		return base
	}
}

func (a *App) themeBuildOpts() themeBuildOptions {
	return themeBuildOptions{
		TermColors: a.terminalColors,
		Scheme:     a.terminalScheme,
		NoColor:    a.noColor,
		LowColor:   a.lowColor,
		ConfigPath: a.cfg.FilePath,
	}
}

func clientHasThemeInfo(c *attachedClient) bool {
	if c == nil {
		return false
	}
	if c.colorTTY != nil {
		if c.colorTTY.ColorScheme() != tty.ColorSchemeUnknown {
			return true
		}
		actual := c.colorTTY.DefaultColors()
		if actual.Background.Valid() || actual.Foreground.Valid() {
			return true
		}
	}
	return c.colorFGBG != ""
}

func (a *App) selectPrimaryThemeClient() *attachedClient {
	if a.mirror == nil || len(a.mirror.clients) == 0 {
		return nil
	}
	if a.activeClientID != 0 {
		if c := a.mirror.find(a.activeClientID); clientHasThemeInfo(c) {
			return c
		}
	}
	if a.lastActiveClientID != 0 {
		if c := a.mirror.find(a.lastActiveClientID); clientHasThemeInfo(c) {
			return c
		}
	}
	for _, c := range a.mirror.clients {
		if clientHasThemeInfo(c) {
			return c
		}
	}
	return a.mirror.clients[0]
}

func (a *App) readTerminalEnvironment() (tty.DefaultColors, tty.ColorScheme, bool, bool) {
	if a.mirror != nil {
		if a.mirror.count() == 0 {
			return a.terminalColors, a.terminalScheme, a.noColor, a.lowColor
		}
		var colors tty.DefaultColors
		scheme := tty.ColorSchemeUnknown
		noColor := false
		lowColor := false

		for _, c := range a.mirror.clients {
			if c.noColor || (c.screen != nil && c.screen.Colors() == 0) {
				noColor = true
			}
			if c.screen != nil && c.screen.Colors() > 0 && c.screen.Colors() <= 16 {
				lowColor = true
			}
		}
		if primary := a.selectPrimaryThemeClient(); primary != nil {
			if primary.colorFGBG != "" {
				colors = tty.ColorsFromEnvValue(primary.colorFGBG)
			}
			if primary.colorTTY != nil {
				scheme = primary.colorTTY.ColorScheme()
				actual := primary.colorTTY.DefaultColors()
				if actual.Foreground.Valid() {
					colors.Foreground = actual.Foreground
				}
				if actual.Background.Valid() {
					colors.Background = actual.Background
				}
			}
		}
		return colors, scheme, noColor, lowColor
	}

	colors := tty.ColorsFromEnv()
	scheme := tty.ColorSchemeUnknown
	noColor := os.Getenv("NO_COLOR") != "" || (a.rawScreen != nil && a.rawScreen.Colors() == 0)
	lowColor := a.rawScreen != nil && a.rawScreen.Colors() > 0 && a.rawScreen.Colors() <= 16

	src := a.colorSource
	if src == nil && a.rawScreen != nil {
		if tty, ok := a.rawScreen.Tty(); ok {
			if cs, ok := tty.(terminalColorSource); ok {
				src = cs
			}
		}
	}
	if src != nil {
		scheme = src.ColorScheme()
		actual := src.DefaultColors()
		if actual.Foreground.Valid() {
			colors.Foreground = actual.Foreground
		}
		if actual.Background.Valid() {
			colors.Background = actual.Background
		}
	}
	return colors, scheme, noColor, lowColor
}

func (a *App) requestTerminalColorProbe() {
	if a.mirror != nil {
		for _, c := range a.mirror.clients {
			if c.colorTTY != nil {
				c.colorTTY.RequestColors()
			}
		}
		return
	}
	src := a.colorSource
	if src == nil && a.rawScreen != nil {
		if tty, ok := a.rawScreen.Tty(); ok {
			if cs, ok := tty.(terminalColorSource); ok {
				src = cs
			}
		}
	}
	if src != nil {
		src.RequestColors()
	}
}

func (a *App) paletteToTerminalColors() core.TerminalThemeColors {
	if a.palette.NoColor {
		return core.TerminalThemeColors{}
	}
	if a.palette.UseTerminalPalette {
		// In terminal-default, reset VT ANSI palette to nil (outer terminal native)
		// while sharing outer terminal OSC 10/11 FG/BG & detected polarity when known.
		isLight, known := tty.DetectedLightMode(a.terminalScheme, a.terminalColors, tty.DefaultColors{})
		return core.TerminalThemeColors{
			FG:           tcellColorToStd(a.terminalColors.Foreground),
			BG:           tcellColorToStd(a.terminalColors.Background),
			Palette:      nil,
			IsLight:      isLight,
			IsLightKnown: known,
		}
	}
	fg := tcellColorToStd(a.palette.FG)
	bg := tcellColorToStd(a.palette.BG)
	if bg == nil {
		bg = tcellColorToStd(a.palette.ReferenceBG)
	}
	var pal [16]color.Color
	hasPal := false
	for i := range 16 {
		if c := tcellColorToStd(a.palette.ANSI[i]); c != nil {
			pal[i] = c
			hasPal = true
		}
	}
	var palPtr *[16]color.Color
	if hasPal {
		palPtr = &pal
	}
	return core.TerminalThemeColors{
		FG:           fg,
		BG:           bg,
		Palette:      palPtr,
		IsLight:      a.palette.IsLight,
		IsLightKnown: bg != nil,
	}
}

func (a *App) syncTerminalThemeColors() {
	if rc := a.runtimeCfgPort(); rc != nil {
		rc.SetTerminalThemeColors(a.paletteToTerminalColors())
	}
}

func (a *App) refreshTerminalTheme() {
	if a.mirror != nil && a.mirror.count() == 0 {
		// Keep last active appearance and background PTYs undisturbed while detached.
		return
	}
	colors, scheme, noColor, lowColor := a.readTerminalEnvironment()
	schemeChanged := scheme != a.terminalScheme
	changed := colors != a.terminalColors || schemeChanged || noColor != a.noColor || lowColor != a.lowColor
	if !changed {
		return
	}
	a.terminalColors = colors
	a.terminalScheme = scheme
	a.noColor = noColor
	a.lowColor = lowColor
	if schemeChanged && scheme != tty.ColorSchemeUnknown {
		// Refresh OSC 10/11 in background so terminal-default/transparent stays in sync.
		a.requestTerminalColorProbe()
	}
	if a.themePreviewing {
		return
	}
	a.palette, a.styles = buildThemeWithOptions(a.cfg.Theme, a.themeBuildOpts())
	a.syncTerminalThemeColors()
}

func (a *App) hasActiveThemePreviewOwner() bool {
	if a.modal != nil && a.modal.OnCancel != nil {
		return true
	}
	if a.workspaceQueryPort() == nil {
		return false
	}
	ws := a.workspaceQueryPort().ActiveWorkspace()
	if ws == nil || ws.Layout == nil {
		return false
	}
	for id, v := range a.settingsCtrl.views {
		if v == nil || !v.themePreviewActive || !isThemeConfigPage(v.current().kind) {
			continue
		}
		if ws.ZoomedPaneID != 0 && ws.ZoomedPaneID != id {
			continue
		}
		if ws.Layout.FindLeaf(id) != nil {
			return true
		}
	}
	return false
}

// reconcileThemePreview self-heals a.themePreviewing if the modal or Settings
// theme pane that initiated preview was hidden, zoomed out, switched away from,
// or closed via any code path (shortcuts, tabs, workspace switch, mux RPC).
func (a *App) reconcileThemePreview() {
	if !a.themePreviewing {
		return
	}
	if a.hasActiveThemePreviewOwner() {
		return
	}
	for _, v := range a.settingsCtrl.views {
		if v != nil && v.themePreviewActive {
			v.themePreviewActive = false
			v.themePresets = nil
		}
	}
	a.restoreThemePreview()
}

func (a *App) activeThemeName() string {
	if a.cfg.Theme.IsAuto() {
		return "auto"
	}
	switch strings.ToLower(strings.TrimSpace(a.cfg.Theme.Mode)) {
	case "dark":
		return a.cfg.Theme.EffectiveDark()
	case "light":
		return a.cfg.Theme.EffectiveLight()
	}
	if name := strings.TrimSpace(a.cfg.Theme.Name); name != "" {
		return name
	}
	return "dodo"
}

func (a *App) activeThemeBadge() string {
	name := a.activeThemeName()
	if a.cfg.Theme.IsAuto() && a.palette.ResolvedName != "" {
		name = "auto · " + a.palette.ResolvedName
	}
	if a.cfg.Theme.IsTransparent() && !strings.EqualFold(a.activeThemeName(), "terminal-default") {
		name += " · glass"
	}
	return name
}

func (a *App) mergedThemeCandidate(preset config.ThemePreset) config.Theme {
	next := preset.Theme.Clone()
	if strings.EqualFold(preset.Theme.Name, "auto") {
		next.Name = "auto"
		next.Mode = "auto"
		if d := strings.TrimSpace(a.cfg.Theme.Dark); d != "" {
			next.Dark = d
		}
		if l := strings.TrimSpace(a.cfg.Theme.Light); l != "" {
			next.Light = l
		}
	} else {
		next.Mode = ""
		if d := strings.TrimSpace(a.cfg.Theme.Dark); d != "" {
			next.Dark = d
		}
		if l := strings.TrimSpace(a.cfg.Theme.Light); l != "" {
			next.Light = l
		}
	}
	if a.cfg.Theme.IsTransparent() && !strings.EqualFold(next.Name, "terminal-default") {
		next.Background = "transparent"
	}
	if len(a.cfg.Theme.Overrides) > 0 {
		next.Overrides = a.cfg.Theme.Clone().Overrides
	}
	return next
}

func themeCacheKey(t config.Theme, opts themeBuildOptions, cfgRev uint64) string {
	var sb strings.Builder
	sb.Grow(320)
	sb.WriteString(strconv.FormatUint(cfgRev, 36))
	sb.WriteByte('|')
	sb.WriteString(opts.ConfigPath)
	for _, s := range []string{
		t.Name, t.Mode, t.Dark, t.Light,
		t.Background, t.Foreground, t.Accent, t.Syntax,
		t.Success, t.Warning, t.Danger, t.Info,
		t.DiffAddBG, t.DiffAddFG, t.DiffDelBG, t.DiffDelFG,
		t.Surface, t.Raised, t.ChromeBG, t.Muted, t.Disabled, t.Border, t.Selection,
	} {
		sb.WriteByte('|')
		sb.WriteString(s)
	}
	for i := range 16 {
		sb.WriteByte('|')
		sb.WriteString(t.ANSI[i])
	}
	sb.WriteByte('|')
	sb.WriteString(strconv.Itoa(int(opts.Scheme)))
	sb.WriteByte('|')
	if opts.NoColor {
		sb.WriteByte('N')
	}
	if opts.LowColor {
		sb.WriteByte('L')
	}
	if opts.TermColors.Background.Valid() {
		sb.WriteString("|bg:")
		sb.WriteString(strconv.FormatUint(uint64(opts.TermColors.Background), 16))
	}
	if opts.TermColors.Foreground.Valid() {
		sb.WriteString("|fg:")
		sb.WriteString(strconv.FormatUint(uint64(opts.TermColors.Foreground), 16))
	}
	if len(t.Overrides) > 0 {
		keys := make([]string, 0, len(t.Overrides))
		for k := range t.Overrides {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			sb.WriteByte('|')
			sb.WriteString(k)
			sb.WriteByte('=')
			sb.WriteString(t.Overrides[k])
		}
	}
	return sb.String()
}

func (a *App) buildThemeCached(t config.Theme, presets []config.ThemePreset) (Palette, Styles) {
	opts := a.themeBuildOpts()
	opts.Presets = presets
	key := themeCacheKey(t, opts, a.cfgRevision)
	if a.themeCache != nil {
		if entry, ok := a.themeCache[key]; ok {
			return entry.palette, entry.styles
		}
	}
	pal, st := buildThemeWithOptions(t, opts)
	if a.themeCache == nil {
		a.themeCache = make(map[string]builtThemeCacheEntry, 32)
	} else if len(a.themeCache) >= 64 {
		clear(a.themeCache)
	}
	a.themeCache[key] = builtThemeCacheEntry{palette: pal, styles: st}
	return pal, st
}

// previewThemePreset applies a live visual preview across the whole workbench
// without persisting to disk, mutating a.cfg.Theme, or touching live PTYs.
func (a *App) previewThemePreset(preset config.ThemePreset) {
	a.previewThemePresetWithPresets(preset, nil)
}

func (a *App) previewThemePresetWithPresets(preset config.ThemePreset, presets []config.ThemePreset) {
	a.themePreviewing = true
	cand := a.mergedThemeCandidate(preset)
	a.palette, a.styles = a.buildThemeCached(cand, presets)
}

// restoreThemePreview cancels any live theme preview and rebuilds from the live
// persisted config (a.cfg.Theme) so concurrent reloads are never rolled back.
func (a *App) restoreThemePreview() {
	a.themePreviewing = false
	a.palette, a.styles = a.buildThemeCached(a.cfg.Theme, nil)
}

func (a *App) persistThemeBackground(transparent bool) error {
	bg := ""
	if transparent {
		bg = "transparent"
	}
	if a.cfg.FilePath != "" {
		if err := config.SaveThemeBackground(a.cfg.FilePath, bg); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	if len(a.cfg.Theme.Overrides) > 0 {
		delete(a.cfg.Theme.Overrides, "background")
	}
	if transparent {
		a.cfg.Theme.Background = "transparent"
	} else {
		if preset, ok := config.FindThemeInConfig(a.cfg.FilePath, a.activeThemeName()); ok {
			a.cfg.Theme.Background = preset.Theme.Background
		} else {
			a.cfg.Theme.Background = "#121110"
		}
	}
	a.themePreviewing = false
	a.cfgRevision++
	a.palette, a.styles = a.buildThemeCached(a.cfg.Theme, nil)
	if rc := a.runtimeCfgPort(); rc != nil {
		rc.UpdateConfigWithTerminalColors(a.cfg, a.paletteToTerminalColors())
	}
	return nil
}

func (a *App) persistThemeAutoPair(dark, light string) error {
	if a.cfg.FilePath != "" {
		if err := config.SaveThemeAutoPair(a.cfg.FilePath, dark, light); err != nil {
			return err
		}
		a.notifyConfigChanged(a.cfg.FilePath)
	}
	if d := strings.TrimSpace(dark); d != "" {
		a.cfg.Theme.Dark = d
	}
	if l := strings.TrimSpace(light); l != "" {
		a.cfg.Theme.Light = l
	}
	a.themePreviewing = false
	a.cfgRevision++
	a.palette, a.styles = a.buildThemeCached(a.cfg.Theme, nil)
	if rc := a.runtimeCfgPort(); rc != nil {
		rc.UpdateConfigWithTerminalColors(a.cfg, a.paletteToTerminalColors())
	}
	return nil
}
