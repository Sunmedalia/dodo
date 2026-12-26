package theme

import (
	"testing"

	"dodo/internal/term/color"
	"dodo/internal/term/tty"
	"github.com/gdamore/tcell/v3"
)

func TestThemesContrastWCAG(t *testing.T) {
	themes := []struct {
		name     string
		theme    Theme
		minPrim  float64
		minMuted float64
	}{
		{"dark", DarkTheme(), 7.0, 4.5},
		{"light", LightTheme(), 7.0, 4.5},
		{"high-contrast", HighContrastTheme(), 7.0, 7.0},
	}

	for _, tc := range themes {
		t.Run(tc.name, func(t *testing.T) {
			th := tc.theme
			if th.Name != tc.name {
				t.Fatalf("Name = %q, want %q", th.Name, tc.name)
			}

			checkPair := func(label string, fg, bg tcell.Color, minCR float64) {
				t.Helper()
				if !fg.Valid() || !bg.Valid() {
					t.Fatalf("%s: invalid color fg=%v bg=%v", label, fg, bg)
				}
				if cr := color.ContrastRatio(fg, bg); cr < minCR {
					t.Errorf("%s: contrast ratio %.2f < %.2f", label, cr, minCR)
				}
			}

			if th.Surface0 != tcell.ColorDefault || th.Surface1 != tcell.ColorDefault {
				t.Fatalf("expected transparent native canvas Surface0/Surface1=ColorDefault, got %v / %v", th.Surface0, th.Surface1)
			}
			if !th.IsTransparent() {
				t.Fatalf("expected IsTransparent() == true")
			}

			refBG := th.EffectiveBG()
			checkPair("TextPrimary/EffectiveBG", th.TextPrimary, refBG, tc.minPrim)
			checkPair("TextPrimary/Surface2", th.TextPrimary, th.Surface2, tc.minPrim)
			checkPair("TextPrimary/SurfaceAccent", th.TextPrimary, th.SurfaceAccent, 4.5)
			checkPair("TextSecondary/EffectiveBG", th.TextSecondary, refBG, 4.5)
			checkPair("TextMuted/EffectiveBG", th.TextMuted, refBG, tc.minMuted)
			checkPair("Accent/EffectiveBG", th.Accent, refBG, 4.5)
			checkPair("Success/EffectiveBG", th.Success, refBG, 4.5)
			checkPair("Warning/EffectiveBG", th.Warning, refBG, 4.5)
			checkPair("Error/EffectiveBG", th.Error, refBG, 4.5)
			checkPair("Info/EffectiveBG", th.Info, refBG, 4.5)
			checkPair("DiffAddFG/DiffAddBG", th.DiffAddFG, th.DiffAddBG, 4.5)
			checkPair("DiffDelFG/DiffDelBG", th.DiffDelFG, th.DiffDelBG, 4.5)
			checkPair("DiffHunkFG/DiffHunkBG", th.DiffHunkFG, th.DiffHunkBG, 4.5)
			checkPair("PrefixFG/PrefixBG", th.PrefixFG, th.PrefixBG, 4.5)

			// Verify BadgeStyle picks high-contrast ink for semantic backgrounds.
			for _, bg := range []tcell.Color{th.Accent, th.Success, th.Warning, th.Error, th.Info, th.PrefixBG} {
				bs := th.BadgeStyle(bg)
				if !bs.HasBold() {
					t.Errorf("BadgeStyle should be bold")
				}
				checkPair("BadgeStyle", bs.GetForeground(), bs.GetBackground(), 4.5)
			}
		})
	}
}

func TestResolveTheme(t *testing.T) {
	cases := []struct {
		name            string
		terminalIsLight bool
		wantName        string
		wantDark        bool
	}{
		{"dark", false, "dark", true},
		{"dark", true, "dark", true},
		{"light", false, "light", false},
		{"light", true, "light", false},
		{"high-contrast", true, "high-contrast", true},
		{"HIGH_CONTRAST", false, "high-contrast", true},
		{"hc", false, "high-contrast", true},
		{"auto", false, "dark", true},
		{"auto", true, "light", false},
		{"", false, "dark", true},
		{"  AUTO  ", true, "light", false},
		{"unknown-theme", true, "dark", true},
	}
	for _, tc := range cases {
		got := Resolve(tc.name, tc.terminalIsLight)
		if got.Name != tc.wantName || got.IsDark != tc.wantDark {
			t.Errorf("Resolve(%q, %v) = (%q, isDark=%v), want (%q, isDark=%v)",
				tc.name, tc.terminalIsLight, got.Name, got.IsDark, tc.wantName, tc.wantDark)
		}
	}
}

func TestResolveFromTerminalOSC2031(t *testing.T) {
	darkRGB := tcell.NewRGBColor(0x10, 0x10, 0x10)
	lightRGB := tcell.NewRGBColor(0xF5, 0xF5, 0xF5)

	// OSC 2031 explicit scheme beats OSC 11 background luminance.
	got := ResolveFromTerminal("auto", tty.ColorSchemeLight, tty.DefaultColors{Background: darkRGB}, tty.DefaultColors{})
	if got.Name != "light" || got.IsDark {
		t.Fatalf("expected light from DEC 2031, got %q (isDark=%v)", got.Name, got.IsDark)
	}
	got = ResolveFromTerminal("auto", tty.ColorSchemeDark, tty.DefaultColors{Background: lightRGB}, tty.DefaultColors{})
	if got.Name != "dark" || !got.IsDark {
		t.Fatalf("expected dark from DEC 2031, got %q (isDark=%v)", got.Name, got.IsDark)
	}
	// Fallback to OSC 11 background when scheme is unknown.
	got = ResolveFromTerminal("auto", tty.ColorSchemeUnknown, tty.DefaultColors{Background: lightRGB}, tty.DefaultColors{})
	if got.Name != "light" || got.IsDark {
		t.Fatalf("expected light from OSC 11 bg, got %q (isDark=%v)", got.Name, got.IsDark)
	}
	// Fallback to COLORFGBG env.
	got = ResolveFromTerminal("auto", tty.ColorSchemeUnknown, tty.DefaultColors{}, tty.ColorsFromEnvValue("0;15"))
	if got.Name != "light" || got.IsDark {
		t.Fatalf("expected light from COLORFGBG, got %q (isDark=%v)", got.Name, got.IsDark)
	}
}

func TestStyleConstructors(t *testing.T) {
	th := DarkTheme()
	if got := th.BaseStyle(); got.GetForeground() != th.TextPrimary || got.GetBackground() != th.Surface0 {
		t.Fatalf("BaseStyle mismatch: fg=%v bg=%v", got.GetForeground(), got.GetBackground())
	}
	if got := th.PanelStyle(); got.GetBackground() != th.Surface1 {
		t.Fatalf("PanelStyle bg mismatch: %v", got.GetBackground())
	}
	if got := th.MutedStyle(); got.GetForeground() != th.TextMuted {
		t.Fatalf("MutedStyle fg mismatch: %v", got.GetForeground())
	}
	if got := th.AccentStyle(); got.GetForeground() != th.Accent || !got.HasBold() {
		t.Fatalf("AccentStyle mismatch")
	}
	if got := th.FocusedBorderStyle(); got.GetForeground() != th.BorderFocused {
		t.Fatalf("FocusedBorderStyle mismatch")
	}
	if got := th.UnfocusedBorderStyle(); got.GetForeground() != th.BorderUnfocused {
		t.Fatalf("UnfocusedBorderStyle mismatch")
	}
	if got := th.SelectionStyle(); got.GetBackground() != th.SurfaceAccent || !got.HasBold() {
		t.Fatalf("SelectionStyle mismatch")
	}
	if got := th.PrefixPillStyle(); got.GetBackground() != th.PrefixBG || got.GetForeground() != th.PrefixFG || !got.HasBold() {
		t.Fatalf("PrefixPillStyle mismatch")
	}
	ss := th.Styles()
	if ss.Base != th.BaseStyle() || ss.PrefixPill != th.PrefixPillStyle() || ss.Accent != th.AccentStyle() {
		t.Fatalf("Styles() snapshot mismatch")
	}
}

func TestDecodeTermColor(t *testing.T) {
	fallback := tcell.NewRGBColor(0x11, 0x22, 0x33)

	if got := DecodeTermColor(TermColorDefault, fallback); got != fallback {
		t.Fatalf("default color = %v, want fallback %v", got, fallback)
	}
	if got := DecodeTermColor(TermColorIndexed|196, fallback); got != tcell.PaletteColor(196) {
		t.Fatalf("indexed color = %v, want PaletteColor(196)", got)
	}
	if got := DecodeTermColor(TermColorIndexed|0, fallback); got != tcell.PaletteColor(0) {
		t.Fatalf("indexed color 0 = %v, want PaletteColor(0)", got)
	}
	gotRGB := DecodeTermColor(TermColorTrueColor|0xAB34EF, fallback)
	r, g, b := gotRGB.RGB()
	if !gotRGB.IsRGB() || r != 0xAB || g != 0x34 || b != 0xEF {
		t.Fatalf("truecolor = (%#x,%#x,%#x) isRGB=%v, want (0xab,0x34,0xef)", r, g, b, gotRGB.IsRGB())
	}
	// Unknown tag returns fallback safely.
	if got := DecodeTermColor(0xFF001234, fallback); got != fallback {
		t.Fatalf("unknown tag = %v, want fallback %v", got, fallback)
	}
}

func TestApplyTermAttrs(t *testing.T) {
	base := tcell.StyleDefault.Foreground(tcell.NewRGBColor(0xEE, 0xEE, 0xEE))
	if got := ApplyTermAttrs(base, 0); got != base {
		t.Fatalf("zero attrs should return base unchanged")
	}

	allBasic := TermAttrBold | TermAttrDim | TermAttrItalic | TermAttrBlink | TermAttrReverse | TermAttrStrike | TermAttrUnderline
	st := ApplyTermAttrs(base, allBasic)
	if !st.HasBold() || !st.HasDim() || !st.HasItalic() || !st.HasBlink() || !st.HasReverse() || !st.HasStrikeThrough() || !st.HasUnderline() {
		t.Fatalf("expected all basic attrs set, got %+v", st)
	}
	if st.GetUnderlineStyle() != tcell.UnderlineStyleSolid {
		t.Fatalf("plain underline style = %v, want UnderlineStyleSolid", st.GetUnderlineStyle())
	}

	ulCases := []struct {
		name string
		attr uint16
		want tcell.UnderlineStyle
	}{
		{"curly", TermAttrCurlyUnderline, tcell.UnderlineStyleCurly},
		{"double", TermAttrDoubleUnderline, tcell.UnderlineStyleDouble},
		{"dotted", TermAttrDottedUnderline, tcell.UnderlineStyleDotted},
		{"dashed", TermAttrDashedUnderline, tcell.UnderlineStyleDashed},
		{"curly_overrides_plain", TermAttrUnderline | TermAttrCurlyUnderline, tcell.UnderlineStyleCurly},
	}
	for _, tc := range ulCases {
		t.Run(tc.name, func(t *testing.T) {
			got := ApplyTermAttrs(base, tc.attr)
			if !got.HasUnderline() || got.GetUnderlineStyle() != tc.want {
				t.Fatalf("underline = (has=%v, style=%v), want (true, %v)", got.HasUnderline(), got.GetUnderlineStyle(), tc.want)
			}
		})
	}
}
