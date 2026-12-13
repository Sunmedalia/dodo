package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

func newSettingsTestApp(t *testing.T, initialJSONC string) (*App, string, string) {
	t.Helper()
	dir := t.TempDir()
	wsDir := filepath.Join(dir, "workspace", "subproject")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgPath := filepath.Join(dir, "config.jsonc")
	if initialJSONC != "" {
		if err := os.WriteFile(cfgPath, []byte(initialJSONC), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.LoadWithOptions(config.LoadOptions{
		GlobalPath:    cfgPath,
		WorkspaceRoot: wsDir,
		SkipEnvLayer:  true,
	})
	if err != nil {
		t.Fatalf("LoadWithOptions: %v", err)
	}
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        wsDir,
		Config:      cfg,
		SkipTermPTY: true,
	})
	t.Cleanup(func() { mgr.Close() })
	mt := vt.NewMockTerm(vt.MockOptSize{X: 120, Y: 36})
	scr, err := tcell.NewTerminfoScreenFromTty(mt)
	if err != nil {
		t.Fatal(err)
	}
	if err := scr.Init(); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(scr.Fini)
	app := New(AppOptions{
		Manager: mgr,
		Config:  cfg,
		Screen:  scr,
		Version: "test",
	})
	return app, cfgPath, wsDir
}

func TestSettingsRegistryGlobalSearchModifiedFilterResetAndInlineValidation(t *testing.T) {
	initial := `{
  // Keep my comment!
  "terminalScrollback": 25000,
  "nativeAgent": {
    "maxStepsPerTurn": 42
  }
}
`
	app, cfgPath, _ := newSettingsTestApp(t, initial)
	app.openConfigPane()
	ws := app.mgr.ActiveWorkspace()
	cfgPane := ws.ActivePane()
	cv := app.configView(cfgPane.ID)

	// 1. Cross-category global search from root via '/'
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, "/", tcell.ModNone), "/")
	for _, ch := range "max steps" {
		app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, string(ch), tcell.ModNone), string(ch))
	}
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone), "enter")
	vis := app.visibleConfigItems(cv, cfgPane.ID)
	if len(vis) == 0 || !strings.Contains(vis[0].label, "[Safety] Max Steps per Turn") {
		t.Fatalf("expected global search hit '[Safety] Max Steps per Turn', got %+v", vis)
	}

	// 2. Open inline editor on hit, test invalid value populates red inline validation errMsg!
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone), "enter")
	if cv.edit == nil {
		t.Fatal("expected inline editor open")
	}
	// Replace value with invalid "999999"
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyCtrlU, "", tcell.ModCtrl), "ctrl+u")
	for _, ch := range "999999" {
		app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, string(ch), tcell.ModNone), string(ch))
	}
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone), "enter")
	if cv.edit == nil || cv.edit.errMsg == "" {
		t.Fatalf("expected inline validation error keeping editor open, got edit=%+v", cv.edit)
	}
	// Cursor editing: clear -> type "50" -> Home -> Left (clamped) -> Right -> insert "1" -> "510"? Let's type "30", Home, Right, Backspace, type "6" => "60".
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyCtrlU, "", tcell.ModCtrl), "ctrl+u")
	for _, ch := range "30" {
		app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, string(ch), tcell.ModNone), string(ch))
	}
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyHome, "", tcell.ModNone), "home")
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyRight, "", tcell.ModNone), "right")
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyBackspace2, "", tcell.ModNone), "backspace")
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, "6", tcell.ModNone), "6")
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone), "enter")
	if cv.edit != nil {
		t.Fatalf("expected editor closed after valid submit, err=%q", cv.edit.errMsg)
	}
	if app.cfg.NativeAgent.MaxStepsPerTurn != 60 {
		t.Fatalf("MaxStepsPerTurn = %d, want 60", app.cfg.NativeAgent.MaxStepsPerTurn)
	}

	// 3. Single-key 'r' Reset to Default restores default AND preserves JSONC comment!
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, "r", tcell.ModNone), "r")
	if app.cfg.NativeAgent.MaxStepsPerTurn != 0 {
		t.Fatalf("expected MaxStepsPerTurn reset to 0, got %d", app.cfg.NativeAgent.MaxStepsPerTurn)
	}
	raw, _ := os.ReadFile(cfgPath)
	if !strings.Contains(string(raw), "// Keep my comment!") {
		t.Fatalf("reset lost JSONC comment:\n%s", string(raw))
	}

	// 4. Clear search & toggle 'm' Modified-only filter -> finds terminalScrollback (25000).
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone), "escape")
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, "m", tcell.ModNone), "m")
	if !cv.modifiedOnly {
		t.Fatal("expected modifiedOnly=true")
	}
	modItems := app.visibleConfigItems(cv, cfgPane.ID)
	foundScrollback := false
	for _, it := range modItems {
		if strings.Contains(it.label, "Terminal Scrollback") {
			foundScrollback = true
		}
	}
	if !foundScrollback {
		t.Fatalf("expected Terminal Scrollback in Modified view, got %+v", modItems)
	}
}

func TestSettingsPersistErrorsNotSwallowedReloadSyncsDiffAndParentTrust(t *testing.T) {
	app, cfgPath, wsDir := newSettingsTestApp(t, `{"agentReview":{"defaultViewMode":"unified"}}`)
	parentDir := filepath.Dir(wsDir)

	// 1. Parent-directory trust must show "ON (parent)" in Settings -> General!
	if err := app.persistTrustedFolders([]string{parentDir}); err != nil {
		t.Fatal(err)
	}
	app.openConfigPane()
	cv := app.configView(app.mgr.ActiveWorkspace().ActivePane().ID)
	genItems := app.buildGeneralConfigItems(cv)
	foundParentTrust := false
	for _, it := range genItems {
		if it.label == "Trust Current Workspace" {
			if it.badge != "ON (parent)" {
				t.Fatalf("expected parent trust badge 'ON (parent)', got %q (detail=%q)", it.badge, it.detail)
			}
			foundParentTrust = true
		}
	}
	if !foundParentTrust {
		t.Fatal("missing Trust Current Workspace item")
	}

	// 2. reloadConfig updates open diffViews[*].sideBySide live!
	dv := app.diffView(99)
	if dv.sideBySide {
		t.Fatal("expected initial sideBySide=false")
	}
	if err := os.WriteFile(cfgPath, []byte(`{"agentReview":{"defaultViewMode":"split"}}`), 0o600); err != nil {
		t.Fatal(err)
	}
	app.reloadConfig(false)
	if !dv.sideBySide {
		t.Fatal("expected reloadConfig to update open diffView sideBySide=true")
	}

	// 3. Corrupt config on disk -> toggling Safety Auto-Compact must NOT swallow persist error!
	if err := os.WriteFile(cfgPath, []byte(`{corrupt`), 0o600); err != nil {
		t.Fatal(err)
	}
	prevAutoCompact := app.cfg.NativeAgent.EffectiveAutoCompact()
	safetyItems := app.buildSafetyConfigItems(cv)
	safetyItems[0].action() // Auto-Compact Context
	if !strings.Contains(app.toast, "Save failed") {
		t.Fatalf("expected Save failed toast on corrupt config, got %q", app.toast)
	}
	if app.cfg.NativeAgent.EffectiveAutoCompact() != prevAutoCompact {
		t.Fatal("in-memory AutoCompact mutated despite disk save failure")
	}

	// 4. Command Palette includes declarative registry actions!
	app.openCommandPalette()
	foundPaletteSetting := false
	for _, it := range app.modal.Items {
		if strings.Contains(it.Label, "Setting: Toggle Mouse Capture") {
			foundPaletteSetting = true
			break
		}
	}
	if !foundPaletteSetting {
		t.Fatal("expected Command Palette to include registry-generated setting actions")
	}
}
