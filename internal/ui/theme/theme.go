package theme

import (
	"strings"

	"dodo/internal/tui/color"
	"dodo/internal/tui/tty"
	"github.com/gdamore/tcell/v3"
)

// Theme defines semantic color tokens and style constructors for the Dodo UI workbench.
type Theme struct {
	Name   string
	IsDark bool

	// Layered surfaces from base canvas to elevated overlays and active highlights.
	// Surface0 and Surface1 default to tcell.ColorDefault so the workbench
	// inherits the host terminal's native background; ReferenceBG preserves an
	// opaque reference swatch solely for OKLab/WCAG contrast calculations.
	Surface0      tcell.Color // base canvas background (ColorDefault for transparent native bg)
	Surface1      tcell.Color // sidebar and chrome background (ColorDefault for transparent native bg)
	Surface2      tcell.Color // button hover / keycap / subtle pill surface
	SurfaceAccent tcell.Color // active tab / selected row / active button surface
	ReferenceBG   tcell.Color // opaque reference background used strictly for contrast math

	// Text hierarchy.
	TextPrimary   tcell.Color
	TextSecondary tcell.Color
	TextMuted     tcell.Color
	TextInverted  tcell.Color

	// Borders and split dividers.
	BorderFocused   tcell.Color
	BorderUnfocused tcell.Color
	BorderSubtle    tcell.Color
	Divider         tcell.Color
	DividerActive   tcell.Color

	// Brand accent and semantic status tones.
	Accent     tcell.Color
	AccentSoft tcell.Color
	Success    tcell.Color
	Warning    tcell.Color
	Error      tcell.Color
	Info       tcell.Color

	// Unified diff surface and ink tokens.
	DiffAddBG  tcell.Color
	DiffAddFG  tcell.Color
	DiffDelBG  tcell.Color
	DiffDelFG  tcell.Color
	DiffHunkBG tcell.Color
	DiffHunkFG tcell.Color

	// Prefix mode indicator pill (e.g. tmux-style Ctrl+B active pill).
	PrefixBG tcell.Color
	PrefixFG tcell.Color
}

// DarkTheme returns a restrained, monochrome-first dark workbench theme on a
// transparent native terminal canvas with one calm steel-blue accent.
func DarkTheme() Theme {
	prefixBG := tcell.NewRGBColor(0xD4, 0xA6, 0x56)
	return Theme{
		Name:   "dark",
		IsDark: true,

		Surface0:      tcell.ColorDefault,
		Surface1:      tcell.ColorDefault,
		Surface2:      tcell.NewRGBColor(0x22, 0x26, 0x2E),
		SurfaceAccent: tcell.NewRGBColor(0x2B, 0x31, 0x3D),
		ReferenceBG:   tcell.NewRGBColor(0x13, 0x16, 0x1C),

		TextPrimary:   tcell.NewRGBColor(0xE6, 0xE8, 0xEC),
		TextSecondary: tcell.NewRGBColor(0xA6, 0xAD, 0xB8),
		TextMuted:     tcell.NewRGBColor(0x88, 0x90, 0x9E),
		TextInverted:  tcell.NewRGBColor(0x11, 0x13, 0x18),

		BorderFocused:   tcell.NewRGBColor(0x82, 0xA8, 0xD9),
		BorderUnfocused: tcell.NewRGBColor(0x36, 0x3B, 0x45),
		BorderSubtle:    tcell.NewRGBColor(0x28, 0x2C, 0x34),
		Divider:         tcell.NewRGBColor(0x2E, 0x33, 0x3D),
		DividerActive:   tcell.NewRGBColor(0x82, 0xA8, 0xD9),

		Accent:     tcell.NewRGBColor(0x82, 0xA8, 0xD9),
		AccentSoft: tcell.NewRGBColor(0x52, 0x6D, 0x8F),
		Success:    tcell.NewRGBColor(0x6E, 0xC1, 0x88),
		Warning:    tcell.NewRGBColor(0xD4, 0xA6, 0x56),
		Error:      tcell.NewRGBColor(0xDF, 0x72, 0x7A),
		Info:       tcell.NewRGBColor(0x7E, 0xA8, 0xD4),

		DiffAddBG:  tcell.NewRGBColor(0x16, 0x28, 0x1F),
		DiffAddFG:  tcell.NewRGBColor(0x86, 0xD6, 0x9A),
		DiffDelBG:  tcell.NewRGBColor(0x2B, 0x19, 0x1C),
		DiffDelFG:  tcell.NewRGBColor(0xEC, 0x99, 0x9E),
		DiffHunkBG: tcell.NewRGBColor(0x1D, 0x24, 0x30),
		DiffHunkFG: tcell.NewRGBColor(0x8F, 0xB4, 0xE0),

		PrefixBG: prefixBG,
		PrefixFG: color.BestOnColor(prefixBG),
	}
}

// LightTheme returns a restrained, monochrome-first light workbench theme on a
// transparent native terminal canvas, aligned with DarkTheme's calm aesthetic.
func LightTheme() Theme {
	prefixBG := tcell.NewRGBColor(0x9A, 0x6A, 0x24)
	return Theme{
		Name:   "light",
		IsDark: false,

		Surface0:      tcell.ColorDefault,
		Surface1:      tcell.ColorDefault,
		Surface2:      tcell.NewRGBColor(0xEA, 0xED, 0xF1),
		SurfaceAccent: tcell.NewRGBColor(0xDF, 0xE4, 0xEC),
		ReferenceBG:   tcell.NewRGBColor(0xF7, 0xF8, 0xFA),

		TextPrimary:   tcell.NewRGBColor(0x1C, 0x20, 0x26),
		TextSecondary: tcell.NewRGBColor(0x4B, 0x52, 0x5C),
		TextMuted:     tcell.NewRGBColor(0x5E, 0x66, 0x72),
		TextInverted:  tcell.NewRGBColor(0xFA, 0xFB, 0xFC),

		BorderFocused:   tcell.NewRGBColor(0x3D, 0x63, 0x94),
		BorderUnfocused: tcell.NewRGBColor(0xC7, 0xCC, 0xD4),
		BorderSubtle:    tcell.NewRGBColor(0xDB, 0xE0, 0xE6),
		Divider:         tcell.NewRGBColor(0xD0, 0xD5, 0xDC),
		DividerActive:   tcell.NewRGBColor(0x3D, 0x63, 0x94),

		Accent:     tcell.NewRGBColor(0x3D, 0x63, 0x94),
		AccentSoft: tcell.NewRGBColor(0x69, 0x86, 0xAC),
		Success:    tcell.NewRGBColor(0x28, 0x72, 0x49),
		Warning:    tcell.NewRGBColor(0x8D, 0x5B, 0x16),
		Error:      tcell.NewRGBColor(0xAD, 0x3A, 0x43),
		Info:       tcell.NewRGBColor(0x34, 0x61, 0x91),

		DiffAddBG:  tcell.NewRGBColor(0xE6, 0xF3, 0xEA),
		DiffAddFG:  tcell.NewRGBColor(0x1D, 0x57, 0x35),
		DiffDelBG:  tcell.NewRGBColor(0xF7, 0xE7, 0xE8),
		DiffDelFG:  tcell.NewRGBColor(0x8B, 0x29, 0x30),
		DiffHunkBG: tcell.NewRGBColor(0xE8, 0xEE, 0xF5),
		DiffHunkFG: tcell.NewRGBColor(0x2B, 0x4A, 0x74),

		PrefixBG: prefixBG,
		PrefixFG: color.BestOnColor(prefixBG),
	}
}

// HighContrastTheme returns a crisp, monochrome-first AAA high-contrast dark
// theme in the same restrained visual family as DarkTheme.
func HighContrastTheme() Theme {
	prefixBG := tcell.NewRGBColor(0xE2, 0xB8, 0x66)
	return Theme{
		Name:   "high-contrast",
		IsDark: true,

		Surface0:      tcell.ColorDefault,
		Surface1:      tcell.ColorDefault,
		Surface2:      tcell.NewRGBColor(0x24, 0x29, 0x33),
		SurfaceAccent: tcell.NewRGBColor(0x32, 0x3A, 0x49),
		ReferenceBG:   tcell.NewRGBColor(0x0B, 0x0D, 0x11),

		TextPrimary:   tcell.NewRGBColor(0xF5, 0xF7, 0xFA),
		TextSecondary: tcell.NewRGBColor(0xD2, 0xD8, 0xE2),
		TextMuted:     tcell.NewRGBColor(0xB4, 0xBC, 0xC9),
		TextInverted:  tcell.NewRGBColor(0x0B, 0x0D, 0x11),

		BorderFocused:   tcell.NewRGBColor(0x9E, 0xC2, 0xF0),
		BorderUnfocused: tcell.NewRGBColor(0x6E, 0x76, 0x85),
		BorderSubtle:    tcell.NewRGBColor(0x4D, 0x54, 0x62),
		Divider:         tcell.NewRGBColor(0x6E, 0x76, 0x85),
		DividerActive:   tcell.NewRGBColor(0x9E, 0xC2, 0xF0),

		Accent:     tcell.NewRGBColor(0x9E, 0xC2, 0xF0),
		AccentSoft: tcell.NewRGBColor(0x74, 0x99, 0xC7),
		Success:    tcell.NewRGBColor(0x82, 0xDB, 0x9D),
		Warning:    tcell.NewRGBColor(0xE8, 0xBE, 0x6B),
		Error:      tcell.NewRGBColor(0xF2, 0x8B, 0x93),
		Info:       tcell.NewRGBColor(0x92, 0xC2, 0xEE),

		DiffAddBG:  tcell.NewRGBColor(0x13, 0x30, 0x1F),
		DiffAddFG:  tcell.NewRGBColor(0x9C, 0xEE, 0xB3),
		DiffDelBG:  tcell.NewRGBColor(0x38, 0x15, 0x19),
		DiffDelFG:  tcell.NewRGBColor(0xFF, 0xA8, 0xAF),
		DiffHunkBG: tcell.NewRGBColor(0x19, 0x26, 0x3A),
		DiffHunkFG: tcell.NewRGBColor(0xAD, 0xD0, 0xF8),

		PrefixBG: prefixBG,
		PrefixFG: color.BestOnColor(prefixBG),
	}
}

// Resolve selects a built-in Theme by name ("dark", "light", "auto", "high-contrast").
// Empty or "auto" adapts to terminalIsLight; unknown names fall back to DarkTheme.
func Resolve(name string, terminalIsLight bool) Theme {
	switch strings.ToLower(strings.TrimSpace(name)) {
	case "light":
		return LightTheme()
	case "dark":
		return DarkTheme()
	case "high-contrast", "high_contrast", "highcontrast", "hc":
		return HighContrastTheme()
	case "", "auto":
		if terminalIsLight {
			return LightTheme()
		}
		return DarkTheme()
	default:
		return DarkTheme()
	}
}

// ResolveFromTerminal resolves a theme using OSC 2031 / OSC 11 / COLORFGBG detection
// from internal/tui/tty when name is "auto" or empty.
func ResolveFromTerminal(name string, scheme tty.ColorScheme, colors tty.DefaultColors, envFallback tty.DefaultColors) Theme {
	isLight, _ := tty.DetectedLightMode(scheme, colors, envFallback)
	return Resolve(name, isLight)
}

// Style constructors on Theme.

// IsTransparent reports whether the base canvas inherits the host terminal's
// native background (tcell.ColorDefault).
func (t Theme) IsTransparent() bool {
	return t.Surface0 == tcell.ColorDefault
}

// EffectiveBG returns an opaque background swatch suitable for OKLab/WCAG
// contrast math even when Surface0 is transparent (tcell.ColorDefault).
func (t Theme) EffectiveBG() tcell.Color {
	if t.Surface0.Valid() && t.Surface0 != tcell.ColorDefault {
		return t.Surface0
	}
	if t.ReferenceBG.Valid() && t.ReferenceBG != tcell.ColorDefault {
		return t.ReferenceBG
	}
	if t.IsDark {
		return tcell.NewRGBColor(0x13, 0x16, 0x1C)
	}
	return tcell.NewRGBColor(0xF8, 0xF9, 0xFB)
}

// PopupBG returns the interior background used for floating dialogs, menus,
// and toast cards: transparent in transparent mode so only borders and active
// controls carry color, or Surface2 in opaque themes.
func (t Theme) PopupBG() tcell.Color {
	if t.IsTransparent() {
		return t.Surface0
	}
	return t.Surface2
}

// RuleStyle returns a subtle 1-cell hairline separator style on Surface0.
func (t Theme) RuleStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(t.BorderSubtle).Background(t.Surface0)
}

// ButtonStyle returns a quiet interactive button style: transparent at rest,
// soft Surface2 tint on hover, and bold SurfaceAccent tint when active.
func (t Theme) ButtonStyle(hovered, active bool) tcell.Style {
	switch {
	case active:
		return tcell.StyleDefault.Foreground(t.Accent).Background(t.SurfaceAccent).Bold(true)
	case hovered:
		return tcell.StyleDefault.Foreground(t.TextPrimary).Background(t.Surface2)
	default:
		return tcell.StyleDefault.Foreground(t.TextSecondary).Background(t.Surface0)
	}
}

// StatusChipStyle returns a transparent-background semantic status ink style.
func (t Theme) StatusChipStyle(fg tcell.Color) tcell.Style {
	return tcell.StyleDefault.Foreground(fg).Background(t.Surface0)
}

// BaseStyle returns primary text on the base canvas surface (Surface0).
func (t Theme) BaseStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(t.TextPrimary).Background(t.Surface0)
}

// PanelStyle returns primary text on the sidebar/chrome surface (Surface1).
func (t Theme) PanelStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(t.TextPrimary).Background(t.Surface1)
}

// ElevatedStyle returns primary text on elevated card/modal surfaces (Surface2).
func (t Theme) ElevatedStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(t.TextPrimary).Background(t.Surface2)
}

// SecondaryStyle returns secondary text on Surface0.
func (t Theme) SecondaryStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(t.TextSecondary).Background(t.Surface0)
}

// MutedStyle returns muted text on Surface0.
func (t Theme) MutedStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(t.TextMuted).Background(t.Surface0)
}

// AccentStyle returns bold brand accent ink on Surface0.
func (t Theme) AccentStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(t.Accent).Background(t.Surface0).Bold(true)
}

// BadgeStyle returns a bold filled pill/badge style on bg with WCAG-optimal foreground ink.
func (t Theme) BadgeStyle(bg tcell.Color) tcell.Style {
	fg := color.BestOnColor(bg)
	if !fg.Valid() || fg == tcell.ColorDefault {
		fg = t.TextInverted
	}
	return tcell.StyleDefault.Foreground(fg).Background(bg).Bold(true)
}

// FocusedBorderStyle returns the active focused pane border style.
func (t Theme) FocusedBorderStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(t.BorderFocused).Background(t.Surface0)
}

// UnfocusedBorderStyle returns the inactive pane border style.
func (t Theme) UnfocusedBorderStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(t.BorderUnfocused).Background(t.Surface0)
}

// DividerStyle returns the split divider style for active or resting state.
func (t Theme) DividerStyle(active bool) tcell.Style {
	if active {
		return tcell.StyleDefault.Foreground(t.DividerActive).Background(t.Surface0).Bold(true)
	}
	return tcell.StyleDefault.Foreground(t.Divider).Background(t.Surface0)
}

// SelectionStyle returns the active tab / selected row style.
func (t Theme) SelectionStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(t.TextPrimary).Background(t.SurfaceAccent).Bold(true)
}

// PrefixPillStyle returns the high-visibility tmux-style prefix indicator pill style.
func (t Theme) PrefixPillStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(t.PrefixFG).Background(t.PrefixBG).Bold(true)
}

// SuccessStyle returns success status ink on Surface0.
func (t Theme) SuccessStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(t.Success).Background(t.Surface0)
}

// WarningStyle returns warning status ink on Surface0.
func (t Theme) WarningStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(t.Warning).Background(t.Surface0)
}

// ErrorStyle returns error status ink on Surface0.
func (t Theme) ErrorStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(t.Error).Background(t.Surface0)
}

// InfoStyle returns info status ink on Surface0.
func (t Theme) InfoStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(t.Info).Background(t.Surface0)
}

// DiffAddStyle returns styled diff addition cells.
func (t Theme) DiffAddStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(t.DiffAddFG).Background(t.DiffAddBG)
}

// DiffDelStyle returns styled diff deletion cells.
func (t Theme) DiffDelStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(t.DiffDelFG).Background(t.DiffDelBG)
}

// DiffHunkStyle returns styled diff hunk header cells.
func (t Theme) DiffHunkStyle() tcell.Style {
	return tcell.StyleDefault.Foreground(t.DiffHunkFG).Background(t.DiffHunkBG).Bold(true)
}

// StyleSet provides concise field-style access to a Theme's common styles.
type StyleSet struct {
	Base            tcell.Style
	Panel           tcell.Style
	Elevated        tcell.Style
	Muted           tcell.Style
	Accent          tcell.Style
	FocusedBorder   tcell.Style
	UnfocusedBorder tcell.Style
	Selection       tcell.Style
	PrefixPill      tcell.Style
}

// Styles returns a pre-built StyleSet snapshot of the theme's core styles.
func (t Theme) Styles() StyleSet {
	return StyleSet{
		Base:            t.BaseStyle(),
		Panel:           t.PanelStyle(),
		Elevated:        t.ElevatedStyle(),
		Muted:           t.MutedStyle(),
		Accent:          t.AccentStyle(),
		FocusedBorder:   t.FocusedBorderStyle(),
		UnfocusedBorder: t.UnfocusedBorderStyle(),
		Selection:       t.SelectionStyle(),
		PrefixPill:      t.PrefixPillStyle(),
	}
}
