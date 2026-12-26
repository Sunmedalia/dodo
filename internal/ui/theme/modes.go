package theme

import (
	"strconv"
	"strings"

	"dodo/internal/config"
	"dodo/internal/term/color"
	"github.com/gdamore/tcell/v3"
)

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
	if dst.Surface == "" {
		dst.Surface = base.Surface
	}
	if dst.Raised == "" {
		dst.Raised = base.Raised
	}
	if dst.ChromeBG == "" {
		dst.ChromeBG = base.ChromeBG
	}
	if dst.Muted == "" {
		dst.Muted = base.Muted
	}
	if dst.Disabled == "" {
		dst.Disabled = base.Disabled
	}
	if dst.Border == "" {
		dst.Border = base.Border
	}
	if dst.Selection == "" {
		dst.Selection = base.Selection
	}
	for i := range 16 {
		if dst.ANSI[i] == "" {
			dst.ANSI[i] = base.ANSI[i]
		}
	}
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

func parseOr(hex string, fallback tcell.Color) tcell.Color {
	if c := parseHexColor(hex, tcell.ColorDefault); c.Valid() {
		return c
	}
	return fallback
}

func deriveANSIPalette(raw [16]string, th Theme) [16]tcell.Color {
	refBG := th.EffectiveBG()
	var defaults [16]tcell.Color
	if !th.IsDark {
		defaults = [16]tcell.Color{
			th.TextPrimary,
			th.Error,
			th.Success,
			th.Warning,
			th.Info,
			th.Accent,
			th.Info,
			th.TextMuted,
			th.Disabled,
			color.EnsureContrastOKLab(color.MixOKLab(th.Error, th.TextPrimary, 0.15), refBG, 4.5),
			color.EnsureContrastOKLab(color.MixOKLab(th.Success, th.TextPrimary, 0.15), refBG, 4.5),
			color.EnsureContrastOKLab(color.MixOKLab(th.Warning, th.TextPrimary, 0.15), refBG, 4.5),
			color.EnsureContrastOKLab(color.MixOKLab(th.Info, th.TextPrimary, 0.15), refBG, 4.5),
			color.EnsureContrastOKLab(color.MixOKLab(th.Accent, th.TextPrimary, 0.15), refBG, 4.5),
			color.EnsureContrastOKLab(color.MixOKLab(th.Info, th.TextPrimary, 0.15), refBG, 4.5),
			th.TextPrimary,
		}
	} else {
		dark0 := th.Surface2
		if !dark0.Valid() || dark0 == tcell.ColorDefault {
			dark0 = refBG
		}
		defaults = [16]tcell.Color{
			dark0,
			th.Error,
			th.Success,
			th.Warning,
			th.Info,
			th.Accent,
			th.Info,
			th.TextPrimary,
			th.TextMuted,
			color.EnsureContrastOKLab(color.MixOKLab(th.Error, th.TextPrimary, 0.15), refBG, 4.5),
			color.EnsureContrastOKLab(color.MixOKLab(th.Success, th.TextPrimary, 0.15), refBG, 4.5),
			color.EnsureContrastOKLab(color.MixOKLab(th.Warning, th.TextPrimary, 0.15), refBG, 4.5),
			color.EnsureContrastOKLab(color.MixOKLab(th.Info, th.TextPrimary, 0.15), refBG, 4.5),
			color.EnsureContrastOKLab(color.MixOKLab(th.Accent, th.TextPrimary, 0.15), refBG, 4.5),
			color.EnsureContrastOKLab(color.MixOKLab(th.Info, th.TextPrimary, 0.15), refBG, 4.5),
			th.TextPrimary,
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

func applyThemeOverrides(th *Theme, overrides map[string]string) map[string]bool {
	explicitSurf := make(map[string]bool)
	for rawKey, rawVal := range overrides {
		canon, ok := config.CanonicalThemeOverrideKey(rawKey)
		if !ok || canon == "background" {
			continue
		}
		c := parseHexColor(rawVal, tcell.ColorDefault)
		if !c.Valid() {
			continue
		}
		switch canon {
		case "foreground":
			th.TextPrimary = c
		case "accent":
			th.Accent = c
		case "surface":
			th.Surface1 = c
			explicitSurf["surface"] = true
		case "raised":
			th.Surface2 = c
		case "chromeBg":
			th.Surface1 = c
			explicitSurf["chromeBg"] = true
		case "muted":
			th.TextMuted = c
		case "disabled":
			th.Disabled = c
		case "border":
			th.BorderUnfocused = c
			th.Divider = c
		case "borderFocus":
			th.BorderFocused = c
			th.DividerActive = c
		case "selection":
			th.SurfaceAccent = c
		case "onAccent":
			th.TextInverted = c
		case "onWarning":
			th.PrefixFG = c
		case "success":
			th.Success = c
		case "warning":
			th.Warning = c
		case "danger":
			th.Error = c
		case "info":
			th.Info = c
		case "diffAddBg":
			th.DiffAddBG = c
		case "diffAddFg":
			th.DiffAddFG = c
		case "diffDelBg":
			th.DiffDelBG = c
		case "diffDelFg":
			th.DiffDelFG = c
		case "codeBg":
			th.CodeBG = c
			explicitSurf["codeBg"] = true
		case "inlineCodeBg":
			th.InlineCodeBG = c
		case "inlineCodeFg":
			th.InlineCodeFG = c
		case "tableHeaderBg":
			th.TableHeaderBG = c
			explicitSurf["tableHeaderBg"] = true
		case "quoteBar":
			th.QuoteBar = c
		default:
			if rest, ok := strings.CutPrefix(canon, "ansi"); ok {
				if idx, err := strconv.Atoi(rest); err == nil && idx >= 0 && idx < 16 {
					th.ANSI[idx] = c
				}
			}
		}
	}
	return explicitSurf
}

func buildTerminalDefault(cfg config.Theme, opts BuildOptions) Theme {
	isLight := detectedLight(opts)
	accent := tcell.ColorAqua
	if ov, ok := cfg.Overrides["accent"]; ok {
		if c := parseHexColor(ov, tcell.ColorDefault); c.Valid() {
			accent = c
		}
	} else if aHex := strings.TrimSpace(cfg.Accent); aHex != "" {
		if preset, ok := config.FindTheme("terminal-default"); !ok || !strings.EqualFold(aHex, preset.Theme.Accent) {
			if c := parseHexColor(aHex, tcell.ColorDefault); c.Valid() {
				accent = c
			}
		}
	}
	th := Theme{
		Name:               "terminal-default",
		ResolvedName:       "terminal-default",
		IsDark:             !isLight,
		Surface0:           tcell.ColorDefault,
		Surface1:           tcell.ColorDefault,
		Surface2:           tcell.ColorDefault,
		SurfaceAccent:      tcell.ColorDefault,
		ReferenceBG:        opts.TermColors.Background,
		TextPrimary:        tcell.ColorDefault,
		TextSecondary:      tcell.ColorDefault,
		TextMuted:          tcell.ColorGray,
		Disabled:           tcell.ColorGray,
		TextInverted:       tcell.ColorBlack,
		BorderFocused:      accent,
		BorderUnfocused:    tcell.ColorGray,
		BorderSubtle:       tcell.ColorGray,
		Divider:            tcell.ColorGray,
		DividerActive:      accent,
		Accent:             accent,
		AccentSoft:         tcell.ColorGray,
		Success:            tcell.ColorGreen,
		Warning:            tcell.ColorYellow,
		Error:              tcell.ColorRed,
		Info:               tcell.ColorAqua,
		DiffAddBG:          tcell.ColorDefault,
		DiffAddWordBG:      tcell.ColorDarkGreen,
		DiffAddFG:          tcell.ColorGreen,
		DiffDelBG:          tcell.ColorDefault,
		DiffDelWordBG:      tcell.ColorMaroon,
		DiffDelFG:          tcell.ColorRed,
		DiffHunkBG:         tcell.ColorDefault,
		DiffHunkFG:         tcell.ColorAqua,
		CodeBG:             tcell.ColorDefault,
		InlineCodeBG:       tcell.ColorDefault,
		InlineCodeFG:       tcell.ColorAqua,
		TableHeaderBG:      tcell.ColorDefault,
		QuoteBar:           tcell.ColorGray,
		PrefixBG:           tcell.ColorYellow,
		PrefixFG:           tcell.ColorBlack,
		UseTerminalPalette: true,
		LowColor:           opts.LowColor,
	}
	for i := range 16 {
		th.ANSI[i] = tcell.PaletteColor(i)
	}
	return th
}

func applyNoColor(th Theme) Theme {
	th.NoColor = true
	th.Surface0 = tcell.ColorDefault
	th.Surface1 = tcell.ColorDefault
	th.Surface2 = tcell.ColorDefault
	th.SurfaceAccent = tcell.ColorDefault
	th.ReferenceBG = tcell.ColorDefault
	th.TextPrimary = tcell.ColorDefault
	th.TextSecondary = tcell.ColorDefault
	th.TextMuted = tcell.ColorDefault
	th.Disabled = tcell.ColorDefault
	th.TextInverted = tcell.ColorDefault
	th.BorderFocused = tcell.ColorDefault
	th.BorderUnfocused = tcell.ColorDefault
	th.BorderSubtle = tcell.ColorDefault
	th.Divider = tcell.ColorDefault
	th.DividerActive = tcell.ColorDefault
	th.Accent = tcell.ColorDefault
	th.AccentSoft = tcell.ColorDefault
	th.Success = tcell.ColorDefault
	th.Warning = tcell.ColorDefault
	th.Error = tcell.ColorDefault
	th.Info = tcell.ColorDefault
	th.DiffAddBG = tcell.ColorDefault
	th.DiffAddWordBG = tcell.ColorDefault
	th.DiffAddFG = tcell.ColorDefault
	th.DiffDelBG = tcell.ColorDefault
	th.DiffDelWordBG = tcell.ColorDefault
	th.DiffDelFG = tcell.ColorDefault
	th.DiffHunkBG = tcell.ColorDefault
	th.DiffHunkFG = tcell.ColorDefault
	th.CodeBG = tcell.ColorDefault
	th.InlineCodeBG = tcell.ColorDefault
	th.InlineCodeFG = tcell.ColorDefault
	th.TableHeaderBG = tcell.ColorDefault
	th.QuoteBar = tcell.ColorDefault
	th.PrefixBG = tcell.ColorDefault
	th.PrefixFG = tcell.ColorDefault
	th.ANSI = [16]tcell.Color{}
	return th
}
