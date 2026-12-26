package theme

import (
	"os"
	"path/filepath"
	"testing"

	"dodo/internal/config"
	"dodo/internal/term/color"
	"dodo/internal/term/tty"
	"github.com/gdamore/tcell/v3"
)

func TestBuildAllBuiltinPresetsTransparentByDefaultAndWCAG(t *testing.T) {
	presets := config.ThemePresets()
	if len(presets) < 40 {
		t.Fatalf("expected 40+ presets, got %d", len(presets))
	}
	for _, pr := range presets {
		th := Build(pr.Theme, BuildOptions{DefaultTransparent: true})
		if th.Fingerprint == 0 {
			t.Fatalf("preset %q produced zero fingerprint", pr.Theme.Name)
		}
		if pr.Theme.Name == "auto" || pr.Theme.Name == "terminal-default" {
			continue
		}
		// User Decision A2: default transparent canvas in v2 unless opaque/custom hex.
		if !th.IsTransparent() {
			t.Fatalf("preset %q should default to transparent Surface0 in v2, got %v", pr.Theme.Name, th.Surface0)
		}
		if !th.ReferenceBG.Valid() || th.ReferenceBG == tcell.ColorDefault {
			t.Fatalf("preset %q missing opaque ReferenceBG", pr.Theme.Name)
		}
		if cr := color.ContrastRatio(th.TextPrimary, th.ReferenceBG); cr < 4.5 {
			t.Fatalf("preset %q TextPrimary contrast %.2f < 4.5", pr.Theme.Name, cr)
		}
		if cr := color.ContrastRatio(th.Accent, th.ReferenceBG); cr < 4.5 {
			t.Fatalf("preset %q Accent contrast %.2f < 4.5", pr.Theme.Name, cr)
		}
		if cr := color.ContrastRatio(th.BorderFocused, th.ReferenceBG); cr < 3.0 {
			t.Fatalf("preset %q BorderFocused contrast %.2f < 3.0", pr.Theme.Name, cr)
		}
	}
}

func TestBuildOpaqueExplicitAndOverridesAndANSI(t *testing.T) {
	pr, ok := config.FindTheme("tokyo-night")
	if !ok {
		t.Fatal("tokyo-night preset not found")
	}

	trans := Build(pr.Theme, BuildOptions{DefaultTransparent: true})
	if !trans.IsTransparent() {
		t.Fatal("expected transparent Surface0 by default")
	}

	opaqueCfg := pr.Theme.Clone()
	opaqueCfg.Background = "opaque"
	opaque := Build(opaqueCfg, BuildOptions{DefaultTransparent: true})
	if opaque.IsTransparent() {
		t.Fatal("expected opaque Surface0 when background=opaque")
	}
	if opaque.Fingerprint == trans.Fingerprint {
		t.Fatal("expected distinct fingerprints for transparent vs opaque")
	}

	ovCfg := pr.Theme.Clone()
	ovCfg.Overrides = map[string]string{
		"accent": "#ff79c6",
		"ansi1":  "#123456",
	}
	ov := Build(ovCfg, BuildOptions{DefaultTransparent: true})
	if ov.Accent != tcell.NewRGBColor(0xff, 0x79, 0xc6) {
		t.Fatalf("accent override not applied: %v", ov.Accent)
	}
	if ov.ANSI[1] != tcell.NewRGBColor(0x12, 0x34, 0x56) {
		t.Fatalf("ansi1 override not applied: %v", ov.ANSI[1])
	}
	got := DecodeTermColorWithTheme(TermColorIndexed|1, tcell.ColorWhite, ov)
	if got != tcell.NewRGBColor(0x12, 0x34, 0x56) {
		t.Fatalf("DecodeTermColorWithTheme did not remap ANSI 1: got %v", got)
	}
}

func TestBuildExternalThemeNoColorAndTerminalDefault(t *testing.T) {
	tmp := t.TempDir()
	themesDir := filepath.Join(tmp, "themes")
	if err := os.MkdirAll(themesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	themeJSON := `{"name":"custom-jade","label":"Custom Jade","background":"#101a16","foreground":"#e8f5ee","accent":"#38d9a9"}`
	if err := os.WriteFile(filepath.Join(themesDir, "custom-jade.json"), []byte(themeJSON), 0o600); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(tmp, "config.json")

	th := Build(config.Theme{Name: "custom-jade"}, BuildOptions{
		ConfigPath:         cfgPath,
		DefaultTransparent: true,
	})
	if th.ResolvedName != "custom-jade" || !th.IsTransparent() {
		t.Fatalf("external theme failed to load: %+v", th)
	}

	td := Build(config.Theme{Name: "terminal-default"}, BuildOptions{Scheme: tty.ColorSchemeLight})
	if !td.UseTerminalPalette || td.IsDark {
		t.Fatalf("terminal-default mismatch: useTerm=%v isDark=%v", td.UseTerminalPalette, td.IsDark)
	}
	if got := DecodeTermColorWithTheme(TermColorIndexed|2, tcell.ColorDefault, td); got != tcell.PaletteColor(2) {
		t.Fatalf("terminal-default should pass through palette index 2, got %v", got)
	}

	nc := Build(config.Theme{Name: "tokyo-night"}, BuildOptions{NoColor: true})
	if !nc.NoColor || nc.Accent != tcell.ColorDefault {
		t.Fatalf("NO_COLOR should strip RGB colors, got %+v", nc)
	}
	if got := DecodeTermColorWithTheme(TermColorIndexed|1, tcell.ColorWhite, nc); got != tcell.ColorDefault {
		t.Fatalf("NO_COLOR terminal color should be ColorDefault, got %v", got)
	}
}

func TestBuildReviewRegressions(t *testing.T) {
	// 1. Canonicalized warning override recomputes PrefixFG automatically for readability.
	thWarn := Build(config.Theme{
		Name:      "tokyo-night",
		Overrides: map[string]string{"Warning": "#101010"},
	}, BuildOptions{DefaultTransparent: true})
	if thWarn.PrefixBG != tcell.NewRGBColor(0x10, 0x10, 0x10) {
		t.Fatalf("expected warning override on PrefixBG, got %v", thWarn.PrefixBG)
	}
	if cr := color.ContrastRatio(thWarn.PrefixFG, thWarn.PrefixBG); cr < 4.5 {
		t.Fatalf("PrefixFG must recompute for contrast against overridden PrefixBG: %.2f", cr)
	}

	// 2. Auto theme mode preserves explicit top-level hex overrides.
	thAuto := Build(config.Theme{
		Name:       "auto",
		Accent:     "#77ddff",
		Foreground: "#eeeeee",
	}, BuildOptions{DefaultTransparent: true, Scheme: tty.ColorSchemeDark})
	if thAuto.Accent != tcell.NewRGBColor(0x77, 0xdd, 0xff) {
		t.Fatalf("auto mode dropped explicit Accent override: %v", thAuto.Accent)
	}

	// 3. DefaultTransparent: false must keep classic theme opaque.
	thOpaque := Build(config.Theme{Name: "dodo"}, BuildOptions{DefaultTransparent: false})
	if thOpaque.IsTransparent() {
		t.Fatal("DefaultTransparent=false must produce opaque classic theme")
	}
}
