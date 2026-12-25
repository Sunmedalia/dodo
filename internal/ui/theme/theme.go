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

// DarkTheme returns the curated default dark workbench theme.
func DarkTheme() Theme {
	prefixBG := tcell.NewRGBColor(0xE3, 0xB3, 0x41)
	return Theme{
		Name:   "dark",
		IsDark: true,

		Surface0:      tcell.ColorDefault,
		Surface1:      tcell.ColorDefault,
		Surface2:      tcell.NewRGBColor(0x22, 0x28, 0x34),
		SurfaceAccent: tcell.NewRGBColor(0x23, 0x37, 0x54),
		ReferenceBG:   tcell.NewRGBColor(0x13, 0x16, 0x1C),

		TextPrimary:   tcell.NewRGBColor(0xE6, 0xED, 0xF3),
		TextSecondary: tcell.NewRGBColor(0xB1, 0xBA, 0xC4),
		TextMuted:     tcell.NewRGBColor(0x8E, 0x99, 0xA8),
		TextInverted:  tcell.NewRGBColor(0x0F, 0x13, 0x1A),

		BorderFocused:   tcell.NewRGBColor(0x6C, 0xB6, 0xFF),
		BorderUnfocused: tcell.NewRGBColor(0x3B, 0x44, 0x54),
		BorderSubtle:    tcell.NewRGBColor(0x2A, 0x31, 0x3D),
		Divider:         tcell.NewRGBColor(0x30, 0x38, 0x46),
		DividerActive:   tcell.NewRGBColor(0x6C, 0xB6, 0xFF),

		Accent:     tcell.NewRGBColor(0x6C, 0xB6, 0xFF),
		AccentSoft: tcell.NewRGBColor(0x3B, 0x6F, 0xA0),
		Success:    tcell.NewRGBColor(0x56, 0xD3, 0x64),
		Warning:    tcell.NewRGBColor(0xE3, 0xB3, 0x41),
		Error:      tcell.NewRGBColor(0xF8, 0x71, 0x71),
		Info:       tcell.NewRGBColor(0x58, 0xD1, 0xEB),

		DiffAddBG:  tcell.NewRGBColor(0x16, 0x2B, 0x20),
		DiffAddFG:  tcell.NewRGBColor(0x7E, 0xE7, 0x87),
		DiffDelBG:  tcell.NewRGBColor(0x2F, 0x19, 0x1C),
		DiffDelFG:  tcell.NewRGBColor(0xFF, 0xA1, 0x98),
		DiffHunkBG: tcell.NewRGBColor(0x1B, 0x28, 0x3A),
		DiffHunkFG: tcell.NewRGBColor(0x79, 0xC0, 0xFF),

		PrefixBG: prefixBG,
		PrefixFG: color.BestOnColor(prefixBG),
	}
}

// LightTheme returns the curated daylight workbench theme.
func LightTheme() Theme {
	prefixBG := tcell.NewRGBColor(0x9A, 0x4D, 0x00)
	return Theme{
		Name:   "light",
		IsDark: false,

		Surface0:      tcell.ColorDefault,
		Surface1:      tcell.ColorDefault,
		Surface2:      tcell.NewRGBColor(0xE3, 0xE8, 0xEF),
		SurfaceAccent: tcell.NewRGBColor(0xD6, 0xE7, 0xFF),
		ReferenceBG:   tcell.NewRGBColor(0xF8, 0xF9, 0xFB),

		TextPrimary:   tcell.NewRGBColor(0x1B, 0x20, 0x28),
		TextSecondary: tcell.NewRGBColor(0x42, 0x4A, 0x53),
		TextMuted:     tcell.NewRGBColor(0x54, 0x5E, 0x6A),
		TextInverted:  tcell.NewRGBColor(0xFF, 0xFF, 0xFF),

		BorderFocused:   tcell.NewRGBColor(0x09, 0x69, 0xDA),
		BorderUnfocused: tcell.NewRGBColor(0xB8, 0xC1, 0xCC),
		BorderSubtle:    tcell.NewRGBColor(0xD4, 0xDB, 0xE3),
		Divider:         tcell.NewRGBColor(0xC8, 0xD1, 0xDC),
		DividerActive:   tcell.NewRGBColor(0x09, 0x69, 0xDA),

		Accent:     tcell.NewRGBColor(0x09, 0x69, 0xDA),
		AccentSoft: tcell.NewRGBColor(0x4B, 0x8B, 0xE0),
		Success:    tcell.NewRGBColor(0x1A, 0x7F, 0x37),
		Warning:    tcell.NewRGBColor(0x8A, 0x53, 0x00),
		Error:      tcell.NewRGBColor(0xCF, 0x22, 0x2E),
		Info:       tcell.NewRGBColor(0x05, 0x50, 0xAE),

		DiffAddBG:  tcell.NewRGBColor(0xDC, 0xFC, 0xE7),
		DiffAddFG:  tcell.NewRGBColor(0x14, 0x53, 0x2D),
		DiffDelBG:  tcell.NewRGBColor(0xFE, 0xE2, 0xE2),
		DiffDelFG:  tcell.NewRGBColor(0x99, 0x1B, 0x1B),
		DiffHunkBG: tcell.NewRGBColor(0xDB, 0xEA, 0xFE),
		DiffHunkFG: tcell.NewRGBColor(0x1E, 0x3A, 0x8A),

		PrefixBG: prefixBG,
		PrefixFG: color.BestOnColor(prefixBG),
	}
}

// HighContrastTheme returns an accessible AAA-grade high-contrast dark theme.
func HighContrastTheme() Theme {
	prefixBG := tcell.NewRGBColor(0xFF, 0xD6, 0x0A)
	return Theme{
		Name:   "high-contrast",
		IsDark: true,

		Surface0:      tcell.ColorDefault,
		Surface1:      tcell.ColorDefault,
		Surface2:      tcell.NewRGBColor(0x16, 0x1B, 0x22),
		SurfaceAccent: tcell.NewRGBColor(0x19, 0x3F, 0x9E),
		ReferenceBG:   tcell.NewRGBColor(0x00, 0x00, 0x00),

		TextPrimary:   tcell.NewRGBColor(0xFF, 0xFF, 0xFF),
		TextSecondary: tcell.NewRGBColor(0xE6, 0xED, 0xF3),
		TextMuted:     tcell.NewRGBColor(0xC9, 0xD1, 0xD9),
		TextInverted:  tcell.NewRGBColor(0x00, 0x00, 0x00),

		BorderFocused:   tcell.NewRGBColor(0xFF, 0xD6, 0x0A),
		BorderUnfocused: tcell.NewRGBColor(0x9C, 0xA3, 0xAF),
		BorderSubtle:    tcell.NewRGBColor(0x6B, 0x72, 0x80),
		Divider:         tcell.NewRGBColor(0x9C, 0xA3, 0xAF),
		DividerActive:   tcell.NewRGBColor(0xFF, 0xD6, 0x0A),

		Accent:     tcell.NewRGBColor(0x7C, 0xC4, 0xFF),
		AccentSoft: tcell.NewRGBColor(0x4D, 0xA6, 0xFF),
		Success:    tcell.NewRGBColor(0x5C, 0xE8, 0x7A),
		Warning:    tcell.NewRGBColor(0xFF, 0xD6, 0x0A),
		Error:      tcell.NewRGBColor(0xFF, 0x7B, 0x7B),
		Info:       tcell.NewRGBColor(0x6B, 0xE4, 0xFF),

		DiffAddBG:  tcell.NewRGBColor(0x0D, 0x35, 0x1A),
		DiffAddFG:  tcell.NewRGBColor(0x9B, 0xFF, 0xAC),
		DiffDelBG:  tcell.NewRGBColor(0x45, 0x0F, 0x14),
		DiffDelFG:  tcell.NewRGBColor(0xFF, 0xB0, 0xB7),
		DiffHunkBG: tcell.NewRGBColor(0x0F, 0x2D, 0x52),
		DiffHunkFG: tcell.NewRGBColor(0x9A, 0xD8, 0xFF),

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
