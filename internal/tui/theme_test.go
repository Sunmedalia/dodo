package tui

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/terminal"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/gdamore/tcell/v3"
	tcellvt "github.com/gdamore/tcell/v3/vt"
)

func TestAllBuiltInThemesWCAGCompliance(t *testing.T) {
	for _, preset := range config.ThemePresets() {
		if preset.Tone() == "terminal" {
			continue
		}
		t.Run(preset.Theme.Name, func(t *testing.T) {
			p, st := buildTheme(preset.Theme)
			check := func(label string, fg, bg tcell.Color, minCR float64) {
				t.Helper()
				cr := contrastRatio(fg, bg)
				if cr < minCR {
					fr, fg2, fb := fg.RGB()
					br, bg2, bb := bg.RGB()
					t.Errorf("%s: contrast %.2f < %.1f (fg=#%02x%02x%02x bg=#%02x%02x%02x)",
						label, cr, minCR, fr, fg2, fb, br, bg2, bb)
				}
			}

			// Primary text across all surfaces & selection: WCAG AA 4.5:1
			check("FG/BG", p.FG, p.BG, 4.5)
			check("FG/Surface", p.FG, p.Surface, 4.5)
			check("FG/Raised", p.FG, p.Raised, 4.5)
			check("FG/ChromeBG", p.FG, p.ChromeBG, 4.5)
			check("FG/CodeBG", p.FG, p.CodeBG, 4.5)
			check("FG/TableHeaderBG", p.FG, p.TableHeaderBG, 4.5)
			check("FG/Selection", p.FG, p.Selection, 4.5)

			// Muted text: WCAG AA 4.5:1 across all UI surfaces
			check("Muted/BG", p.Muted, p.BG, 4.5)
			check("Muted/Surface", p.Muted, p.Surface, 4.5)
			check("Muted/Raised", p.Muted, p.Raised, 4.5)
			check("Muted/ChromeBG", p.Muted, p.ChromeBG, 4.5)

			// Disabled / Files line numbers: >= 3.0:1
			check("Disabled/BG", p.Disabled, p.BG, 3.0)
			check("Disabled/Surface", p.Disabled, p.Surface, 3.0)
			check("Disabled/CodeBG", p.Disabled, p.CodeBG, 3.0)

			// Semantic colors & focus border
			check("Accent/BG", p.Accent, p.BG, 4.5)
			check("Success/BG", p.Success, p.BG, 4.5)
			check("Warning/BG", p.Warning, p.BG, 4.5)
			check("Danger/BG", p.Danger, p.BG, 4.5)
			check("Info/BG", p.Info, p.BG, 4.5)
			check("BorderFocus/BG", p.BorderFocus, p.BG, 3.0)

			// Filled pill text: OnAccent & OnWarning
			check("OnAccent/Accent", p.OnAccent, p.Accent, 4.5)
			check("OnWarning/Warning", p.OnWarning, p.Warning, 4.5)
			if st.AccentPill.GetForeground() != p.OnAccent || st.WarningPill.GetForeground() != p.OnWarning {
				t.Errorf("pill foreground styles not wired to OnAccent/OnWarning")
			}

			// Diff & inline code
			check("DiffAddFG/DiffAddBG", p.DiffAddFG, p.DiffAddBG, 4.5)
			check("DiffDelFG/DiffDelBG", p.DiffDelFG, p.DiffDelBG, 4.5)
			check("InlineCodeFG/InlineCodeBG", p.InlineCodeFG, p.InlineCodeBG, 4.5)

			// On light themes, ANSI yellow (3/11) and white (7/15) must never vanish on BG.
			if p.IsLight {
				check("ANSI[3]/BG (yellow)", p.ANSI[3], p.BG, 4.5)
				check("ANSI[11]/BG (bright yellow)", p.ANSI[11], p.BG, 4.5)
				check("ANSI[7]/BG (white)", p.ANSI[7], p.BG, 4.5)
				check("ANSI[15]/BG (bright white)", p.ANSI[15], p.BG, 4.5)
			}
		})
	}
}

func TestPerThemeSemanticDistinctiveness(t *testing.T) {
	names := []string{"dracula", "nord", "catppuccin-mocha", "tokyo-night", "gruvbox-dark"}
	seenSuccess := map[tcell.Color]string{}
	seenDanger := map[tcell.Color]string{}
	for _, name := range names {
		pr, ok := config.FindTheme(name)
		if !ok {
			t.Fatalf("missing preset %q", name)
		}
		p, _ := buildTheme(pr.Theme)
		if prev, dup := seenSuccess[p.Success]; dup {
			t.Fatalf("expected distinct Success color per theme, but %q matched %q (%v)", name, prev, p.Success)
		}
		seenSuccess[p.Success] = name
		if prev, dup := seenDanger[p.Danger]; dup {
			t.Fatalf("expected distinct Danger color per theme, but %q matched %q (%v)", name, prev, p.Danger)
		}
		seenDanger[p.Danger] = name
	}
}

func TestAdaptiveOnAccentAndOnWarningForExtremeColors(t *testing.T) {
	for _, hex := range []string{
		"#000000", "#1a2b6d", "#757575", "#767676", "#808080",
		"#e87a48", "#fabd2f", "#50fa7b", "#ff5555", "#ffffff",
	} {
		bg := parseHexColor(hex, tcell.ColorDefault)
		ink := bestOnColor(bg)
		if cr := contrastRatio(ink, bg); cr < 4.5 {
			t.Fatalf("bestOnColor(%s) = %v has contrast %.2f < 4.5", hex, ink, cr)
		}
	}
}

func TestTerminalDefaultReverseSelectionAndNoColorFallback(t *testing.T) {
	td, _ := config.FindTheme("terminal-default")
	p, st := buildTheme(td.Theme)
	if !st.Selection.HasReverse() {
		t.Fatal("expected terminal-default Selection style to use Reverse(true)")
	}
	if p.Selection == tcell.ColorNavy {
		t.Fatal("terminal-default must not hardcode ColorNavy for Selection")
	}
	if !p.UseTerminalPalette {
		t.Fatal("expected UseTerminalPalette=true for terminal-default")
	}
	if p.ANSI[15] != tcell.PaletteColor(15) {
		t.Fatalf("expected ANSI[15] to be PaletteColor(15), got %v", p.ANSI[15])
	}

	// NO_COLOR=1 fallback
	dodo, _ := config.FindTheme("dodo")
	np, nst := buildThemeWithOptions(dodo.Theme, themeBuildOptions{NoColor: true})
	if !np.NoColor {
		t.Fatal("expected Palette.NoColor=true")
	}
	if !nst.Selection.HasReverse() || !nst.AccentPill.HasReverse() || !nst.WarningPill.HasReverse() {
		t.Fatal("expected NO_COLOR=1 to enable Reverse(true) on Selection, AccentPill, and WarningPill")
	}
	if !nst.Muted.HasDim() || !nst.BorderFocus.HasBold() {
		t.Fatal("expected NO_COLOR=1 attribute fallbacks on Muted (Dim) and BorderFocus (Bold)")
	}
	if np.BG != tcell.ColorDefault || np.FG != tcell.ColorDefault {
		t.Fatalf("expected ColorDefault under NO_COLOR=1, got bg=%v fg=%v", np.BG, np.FG)
	}
}

func TestTransparentBackgroundAndFineGrainedOverrides(t *testing.T) {
	tn, _ := config.FindTheme("tokyo-night")
	custom := tn.Theme.Clone()
	custom.Background = "transparent"
	custom.Overrides = map[string]string{
		"accent": "#1a2b6d",
		"muted":  "#9aa5ce",
		"ansi11": "#f5c211",
	}

	p, _ := buildTheme(custom)
	if !p.TransparentBG {
		t.Fatal("expected TransparentBG=true")
	}
	if p.BG != tcell.ColorDefault || p.Surface != tcell.ColorDefault || p.Raised != tcell.ColorDefault || p.ChromeBG != tcell.ColorDefault {
		t.Fatalf("expected transparent canvas/surfaces to use ColorDefault, got bg=%v surface=%v raised=%v chrome=%v", p.BG, p.Surface, p.Raised, p.ChromeBG)
	}
	if !p.FG.IsRGB() || !p.ReferenceBG.IsRGB() {
		t.Fatalf("expected RGB FG and opaque ReferenceBG in transparent mode, got fg=%v refBG=%v", p.FG, p.ReferenceBG)
	}
	if p.Accent != tcell.NewRGBColor(0x1a, 0x2b, 0x6d) {
		t.Fatalf("expected overridden accent #1a2b6d, got %v", p.Accent)
	}
	if cr := contrastRatio(p.OnAccent, p.Accent); cr < 4.5 {
		t.Fatalf("expected OnAccent to auto-adapt to dark overridden accent, got contrast %.2f", cr)
	}
	if p.Muted != tcell.NewRGBColor(0x9a, 0xa5, 0xce) {
		t.Fatalf("expected explicit muted override #9aa5ce, got %v", p.Muted)
	}
	if p.ANSI[11] != tcell.NewRGBColor(0xf5, 0xc2, 0x11) {
		t.Fatalf("expected explicit ansi11 override #f5c211, got %v", p.ANSI[11])
	}
}

type fakePipeTty struct {
	tcell.Tty
	r   *io.PipeReader
	w   *io.PipeWriter
	out bytes.Buffer
}

func newFakePipeTty() *fakePipeTty {
	r, w := io.Pipe()
	return &fakePipeTty{r: r, w: w}
}

func (f *fakePipeTty) Read(p []byte) (int, error)  { return f.r.Read(p) }
func (f *fakePipeTty) Write(p []byte) (int, error) { return f.out.Write(p) }
func (f *fakePipeTty) Stop() error                 { return nil }
func (f *fakePipeTty) Close() error                { _ = f.w.Close(); return f.r.Close() }

func TestAutoThemeWithDEC2031AndOSC11LiveSwitch(t *testing.T) {
	ftty := newFakePipeTty()
	defer ftty.Close()
	ctty := terminal.NewColorTty(ftty)

	mt := tcellvt.NewMockTerm(tcellvt.MockOptSize{X: tcellvt.Col(120), Y: tcellvt.Row(36)})
	scr, err := tcell.NewTerminfoScreenFromTty(mt)
	if err != nil {
		t.Fatal(err)
	}
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	defer scr.Fini()

	cfg := config.Default()
	cfg.Theme = config.Theme{
		Name:  "auto",
		Mode:  "auto",
		Dark:  "tokyo-night",
		Light: "tokyo-night-day",
	}
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        t.TempDir(),
		Config:      cfg,
		SkipTermPTY: true,
	})
	defer mgr.Close()

	// Attach a mock terminal session to verify live ANSI 16 + BG sync.
	tp := mgr.FocusKind(core.PaneTerminal)
	tab := tp.ActiveTerminal()
	be := &dummyTermBackend{closed: make(chan struct{})}
	sess, err := terminal.StartBackendWithOptions(be, terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}
	tab.VTMu.Lock()
	tab.Session = sess
	tab.Exited = false
	tab.VTMu.Unlock()

	app := New(AppOptions{
		Manager:  mgr,
		Config:   cfg,
		Screen:   scr,
		ColorTTY: ctty,
		Version:  "test",
	})

	// Default when unknown -> dark ("tokyo-night")
	if app.palette.ResolvedName != "tokyo-night" || app.palette.IsLight {
		t.Fatalf("expected initial auto dark tokyo-night, got resolved=%q isLight=%v", app.palette.ResolvedName, app.palette.IsLight)
	}

	// Simulate DEC Mode 2031 Light push (\x1b[?997;2n)
	go func() { _, _ = ftty.w.Write([]byte("\x1b[?997;2n")) }()
	buf := make([]byte, 32)
	if _, err := ctty.Read(buf); err != nil {
		t.Fatal(err)
	}
	// Drain posted refresh callback on UI thread.
	select {
	case fn := <-app.postCh:
		fn()
	default:
		t.Fatal("expected ColorTty OnChange to enqueue refresh callback into app.postCh")
	}

	if app.palette.ResolvedName != "tokyo-night-day" || !app.palette.IsLight {
		t.Fatalf("expected DEC 2031 light push to switch to tokyo-night-day, got resolved=%q isLight=%v", app.palette.ResolvedName, app.palette.IsLight)
	}
	tab.VTMu.Lock()
	vr, vg, vb, _ := sess.VT.BackgroundColor().RGBA()
	tab.VTMu.Unlock()
	if vr>>8 != 0xe1 || vg>>8 != 0xe2 || vb>>8 != 0xe7 {
		t.Fatalf("expected embedded VT BG synced to tokyo-night-day #e1e2e7, got %#x %#x %#x", vr>>8, vg>>8, vb>>8)
	}

	// Simulate DEC Mode 2031 Dark push (\x1b[?997;1n)
	go func() { _, _ = ftty.w.Write([]byte("\x1b[?997;1n")) }()
	if _, err := ctty.Read(buf); err != nil {
		t.Fatal(err)
	}
	select {
	case fn := <-app.postCh:
		fn()
	default:
		t.Fatal("expected ColorTty OnChange callback on dark switch")
	}
	if app.palette.ResolvedName != "tokyo-night" || app.palette.IsLight {
		t.Fatalf("expected DEC 2031 dark push to switch back to tokyo-night, got resolved=%q isLight=%v", app.palette.ResolvedName, app.palette.IsLight)
	}
}

func TestAutoThemeOSC11FallbackAndNoColorEnv(t *testing.T) {
	// 1. OSC 11 light background reply switches default "auto" to "dodo-paper" when DEC 2031 is unavailable.
	ftty := newFakePipeTty()
	defer ftty.Close()
	ctty := terminal.NewColorTty(ftty)

	mt := tcellvt.NewMockTerm(tcellvt.MockOptSize{X: tcellvt.Col(100), Y: tcellvt.Row(30)})
	scr, err := tcell.NewTerminfoScreenFromTty(mt)
	if err != nil {
		t.Fatal(err)
	}
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	defer scr.Fini()

	cfg := config.Default()
	cfg.Theme, _ = func() (config.Theme, bool) {
		pr, ok := config.FindTheme("auto")
		return pr.Theme, ok
	}()
	mgr := core.NewWorkspaceManager(core.ManagerOptions{Root: t.TempDir(), Config: cfg, SkipTermPTY: true})
	defer mgr.Close()

	app := New(AppOptions{Manager: mgr, Config: cfg, Screen: scr, ColorTTY: ctty, Version: "test"})
	if app.palette.ResolvedName != "dodo" {
		t.Fatalf("expected initial auto dark fallback to dodo, got %q", app.palette.ResolvedName)
	}

	go func() { _, _ = ftty.w.Write([]byte("\x1b]11;rgb:f7f7/f3f3/ecec\x07")) }()
	buf := make([]byte, 64)
	if _, err := ctty.Read(buf); err != nil {
		t.Fatal(err)
	}
	select {
	case fn := <-app.postCh:
		fn()
	default:
		t.Fatal("expected OSC 11 reply to schedule refresh callback")
	}
	if app.palette.ResolvedName != "dodo-paper" || !app.palette.IsLight {
		t.Fatalf("expected OSC 11 light reply to switch auto theme to dodo-paper, got resolved=%q isLight=%v", app.palette.ResolvedName, app.palette.IsLight)
	}

	// 2. NO_COLOR=1 environment enables Reverse(true) visual fallbacks end-to-end on App.
	t.Setenv("NO_COLOR", "1")
	appNoColor, _, _, _ := newTestApp(t, 100, 30)
	if !appNoColor.palette.NoColor || !appNoColor.styles.Selection.HasReverse() || !appNoColor.styles.AccentPill.HasReverse() {
		t.Fatalf("expected NO_COLOR=1 to activate Reverse(true) styles on App: palette.NoColor=%v selRev=%v pillRev=%v",
			appNoColor.palette.NoColor, appNoColor.styles.Selection.HasReverse(), appNoColor.styles.AccentPill.HasReverse())
	}
}

func TestEmbeddedPTYANSI16PaletteResolution(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 36)
	tp := app.mgr.FocusKind(core.PaneTerminal)
	tab := tp.ActiveTerminal()
	be := &dummyTermBackend{closed: make(chan struct{})}
	sess, err := terminal.StartBackendWithOptions(be, terminal.StartOptions{Width: 80, Height: 24})
	if err != nil {
		t.Fatal(err)
	}
	tab.VTMu.Lock()
	tab.Session = sess
	tab.Exited = false
	tab.VTMu.Unlock()

	// Feed ANSI Bright White (97), ANSI Yellow (33), and IndexedColor(15) (38;5;15).
	sess.Feed([]byte("\x1b[97mW\x1b[33mY\x1b[38;5;15mI\x1b[0m"))

	// 1. Under dodo-paper and github-light, bright white & yellow must use synced theme RGB with >= 4.5:1 contrast.
	for _, themeName := range []string{"dodo-paper", "github-light"} {
		app.SetTheme(themeName, false)
		cellW := sess.VT.CellAt(0, 0)
		cellY := sess.VT.CellAt(1, 0)
		cellI := sess.VT.CellAt(2, 0)
		stW := app.uvCellStyleForVT(cellW.Style, sess.VT)
		stY := app.uvCellStyleForVT(cellY.Style, sess.VT)
		stI := app.uvCellStyleForVT(cellI.Style, sess.VT)

		if stW.GetForeground() != app.palette.ANSI[15] {
			t.Fatalf("%s: expected ANSI 97 -> palette.ANSI[15] (%v), got %v", themeName, app.palette.ANSI[15], stW.GetForeground())
		}
		if stY.GetForeground() != app.palette.ANSI[3] {
			t.Fatalf("%s: expected ANSI 33 -> palette.ANSI[3] (%v), got %v", themeName, app.palette.ANSI[3], stY.GetForeground())
		}
		if stI.GetForeground() != app.palette.ANSI[15] {
			t.Fatalf("%s: expected 38;5;15 -> palette.ANSI[15] (%v), got %v", themeName, app.palette.ANSI[15], stI.GetForeground())
		}
		if cr := contrastRatio(stW.GetForeground(), app.palette.BG); cr < 4.5 {
			t.Fatalf("%s: ANSI bright white contrast %.2f < 4.5", themeName, cr)
		}
		if cr := contrastRatio(stY.GetForeground(), app.palette.BG); cr < 4.5 {
			t.Fatalf("%s: ANSI yellow contrast %.2f < 4.5", themeName, cr)
		}
	}

	// 2. Under terminal-default, ANSI 0..15 must pass through as tcell.PaletteColor(i).
	app.SetTheme("terminal-default", false)
	stW := app.uvCellStyleForVT(uv.Style{Fg: ansi.BrightWhite}, sess.VT)
	stY := app.uvCellStyleForVT(uv.Style{Fg: ansi.Yellow}, sess.VT)
	stIdx := app.uvCellStyleForVT(uv.Style{Fg: ansi.IndexedColor(15)}, sess.VT)
	if stW.GetForeground() != tcell.PaletteColor(15) {
		t.Fatalf("terminal-default: expected PaletteColor(15) for BrightWhite, got %v", stW.GetForeground())
	}
	if stY.GetForeground() != tcell.PaletteColor(3) {
		t.Fatalf("terminal-default: expected PaletteColor(3) for Yellow, got %v", stY.GetForeground())
	}
	if stIdx.GetForeground() != tcell.PaletteColor(15) {
		t.Fatalf("terminal-default: expected PaletteColor(15) for IndexedColor(15), got %v", stIdx.GetForeground())
	}
}

func TestThemeModalOnHighlightLivePreviewEscRestoreAndActiveMarker(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 36)
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	app.cfg.FilePath = cfgPath
	app.SetTheme("dracula", true)
	origBG := app.palette.BG

	// 1. Command Palette shows current theme badge on "Switch Theme".
	app.openCommandPalette()
	foundSwitch := false
	for _, it := range app.modal.Items {
		if it.Label == "Switch Theme" {
			foundSwitch = true
			if it.Badge != "dracula" {
				t.Fatalf("expected Switch Theme badge 'dracula', got %q", it.Badge)
			}
		}
	}
	if !foundSwitch {
		t.Fatal("missing Switch Theme item in Command Palette")
	}
	app.dismissAllModals()

	// 2. /theme picker pre-selects and marks active theme, previews live on Down, restores on Esc.
	app.openThemePickerModal()
	if app.modal == nil {
		t.Fatal("expected theme modal open")
	}
	selItem := app.modal.Visible[app.modal.Selected]
	if !selItem.Active || !strings.HasPrefix(selItem.Label, "* ") || selItem.Badge != "active" || selItem.Value != "dracula" {
		t.Fatalf("expected active theme pre-selected & marked, got %+v", selItem)
	}

	// Move down -> live preview switches palette immediately without touching cfg.Theme or config.json.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyDown, "", tcell.ModNone))
	if app.palette.BG == origBG {
		t.Fatal("expected Down key in /theme modal to live-preview next theme")
	}
	if app.cfg.Theme.Name != "dracula" {
		t.Fatalf("live preview must not mutate saved cfg.Theme, got %q", app.cfg.Theme.Name)
	}

	// Press Esc -> restores dracula immediately.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if app.modal != nil {
		t.Fatal("expected Esc to close /theme modal")
	}
	if app.palette.BG != origBG {
		t.Fatalf("expected Esc to restore original theme BG=%v, got %v", origBG, app.palette.BG)
	}

	// 3. Reopen, filter for "nord" (previews Nord live), press Enter -> persists Nord to config.json.
	app.openThemePickerModal()
	for _, ch := range "nord" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(ch), tcell.ModNone))
	}
	nordPreset, _ := config.FindTheme("nord")
	nordBG := parseHexColor(nordPreset.Theme.Background, tcell.ColorDefault)
	if app.palette.BG != nordBG {
		t.Fatalf("expected typing 'nord' to live-preview Nord BG=%v, got %v", nordBG, app.palette.BG)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if app.cfg.Theme.Name != "nord" || app.palette.BG != nordBG {
		t.Fatalf("expected Enter to commit nord theme, got name=%q bg=%v", app.cfg.Theme.Name, app.palette.BG)
	}
	reloaded, err := config.Load(cfgPath)
	if err != nil || reloaded.Theme.Name != "nord" {
		t.Fatalf("expected nord persisted to config.json, got %+v err=%v", reloaded.Theme, err)
	}
}

func TestSettingsThemePageOnHighlightLivePreviewEscRestoreAndConfirm(t *testing.T) {
	app, _, _, _ := newTestApp(t, 120, 36)
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	app.cfg.FilePath = cfgPath
	app.SetTheme("dodo", true)
	origBG := app.palette.BG

	app.openConfigPane()
	ws := app.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := app.configView(p.ID)
	app.enterThemeConfigPage(v, configPageTheme, app.activeThemeName())
	app.Draw()

	if v.current().kind != configPageTheme || v.current().selected != 0 {
		t.Fatalf("expected configPageTheme pre-selected at index 0 (dodo), got kind=%v sel=%d", v.current().kind, v.current().selected)
	}

	// Move down -> live previews Tokyo Night without modifying config.json.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "j", tcell.ModNone))
	tnPreset, _ := config.FindTheme("tokyo-night")
	tnBG := parseHexColor(tnPreset.Theme.Background, tcell.ColorDefault)
	if app.palette.BG != tnBG {
		t.Fatalf("expected j in Settings Theme to live-preview Tokyo Night (%v), got %v", tnBG, app.palette.BG)
	}
	if app.cfg.Theme.Name != "dodo" {
		t.Fatalf("preview must not mutate cfg.Theme, got %q", app.cfg.Theme.Name)
	}

	// Esc pops back to Settings root AND restores dodo.
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if v.current().kind != configPageRoot {
		t.Fatalf("expected Esc to return to configPageRoot, got %v", v.current().kind)
	}
	if app.palette.BG != origBG {
		t.Fatalf("expected Esc to restore original dodo BG=%v, got %v", origBG, app.palette.BG)
	}

	// Re-enter Theme page, move to Tokyo Night, Enter to confirm, move to Dracula, Esc -> restores Tokyo Night!
	app.enterThemeConfigPage(v, configPageTheme, app.activeThemeName())
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "j", tcell.ModNone))
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if app.cfg.Theme.Name != "tokyo-night" {
		t.Fatalf("expected Enter to save tokyo-night, got %q", app.cfg.Theme.Name)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "j", tcell.ModNone))
	dracPreset, _ := config.FindTheme("dracula")
	if app.palette.BG != parseHexColor(dracPreset.Theme.Background, tcell.ColorDefault) {
		t.Fatal("expected second j to live-preview Dracula")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEsc, "", tcell.ModNone))
	if app.palette.BG != tnBG {
		t.Fatalf("expected Esc after confirming tokyo-night to restore tokyo-night (%v), got %v", tnBG, app.palette.BG)
	}
	data, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(data), `"tokyo-night"`) {
		t.Fatalf("expected tokyo-night persisted in config.json:\n%s", string(data))
	}
}
