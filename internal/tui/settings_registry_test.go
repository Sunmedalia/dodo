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

func TestSettingsReviewFixesDefaultsThemeSingleOverrideAndNoGlobalLeak(t *testing.T) {
	app, cfgPath, wsDir := newSettingsTestApp(t, `{}`)
	app.openConfigPane()
	cv := app.configView(app.mgr.ActiveWorkspace().ActivePane().ID)

	// 1. Clean default config must report Modified:0 (requireCommandPermission default is false).
	if mod := app.countModifiedSettings(cv); mod != 0 {
		t.Fatalf("expected clean default config to have 0 modified settings, got %d", mod)
	}

	// 2. Single-color theme override writes ONLY that single color key and resetting it clears ONLY that key.
	if err := app.persistThemeColorOverride("accent", "#abcdef"); err != nil {
		t.Fatalf("persistThemeColorOverride accent: %v", err)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), `"accent"`) || strings.Contains(string(raw), `"background"`) || strings.Contains(string(raw), `"foreground"`) {
		t.Fatalf("single color override unexpectedly wrote sibling preset colors:\n%s", string(raw))
	}
	if err := app.persistThemeColorOverride("background", "#112233"); err != nil {
		t.Fatal(err)
	}
	if err := app.persistThemeColorOverride("accent", ""); err != nil {
		t.Fatal(err)
	}
	raw, _ = os.ReadFile(cfgPath)
	if strings.Contains(string(raw), `"accent"`) || !strings.Contains(string(raw), `"#112233"`) {
		t.Fatalf("resetting single color override should only remove accent and keep background:\n%s", string(raw))
	}

	// 3. Resetting Subagent Model Override clears BOTH subagentProvider and subagentModel.
	if err := app.persistNativeConfig(func(c *config.NativeAgentConfig) error {
		c.SubagentProvider = "openai"
		c.SubagentModel = "gpt-5.4-mini"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	for _, it := range app.buildSafetyConfigItems(cv) {
		if it.id == "nativeAgent.subagentModel" && it.reset != nil {
			it.reset()
		}
	}
	if app.cfg.NativeAgent.SubagentProvider != "" || app.cfg.NativeAgent.SubagentModel != "" {
		t.Fatalf("expected both subagentProvider and subagentModel cleared, got %q / %q", app.cfg.NativeAgent.SubagentProvider, app.cfg.NativeAgent.SubagentModel)
	}

	// 4. Project config trusted-folder toggle reloads project settings immediately and global edits
	//    do NOT leak project tools or untouched built-in default agents into global config.
	if err := os.MkdirAll(filepath.Join(wsDir, ".dodo"), 0o755); err != nil {
		t.Fatal(err)
	}
	projCfg := `{"tools": {"rg": "proj-rg"}, "nativeAgent": {"maxStepsPerTurn": 77}}`
	if err := os.WriteFile(filepath.Join(wsDir, ".dodo", "config.jsonc"), []byte(projCfg), 0o600); err != nil {
		t.Fatal(err)
	}
	app.reloadConfig(false)
	if app.cfg.Tools["rg"] != "" {
		t.Fatalf("untrusted project tool should not be active yet: %+v", app.cfg.Tools)
	}
	// Trust workspace -> persistTrustedFolders must reload immediately!
	if err := app.persistTrustedFolders([]string{wsDir}); err != nil {
		t.Fatal(err)
	}
	if app.cfg.Tools["rg"] != "proj-rg" {
		t.Fatalf("expected persistTrustedFolders to reload newly trusted project tools, got %+v", app.cfg.Tools)
	}
	// Add a global tool -> must NOT write project's "rg": "proj-rg" into global config!
	if err := app.mutateTools(func(m map[string]string) error {
		m["git"] = "global-git"
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	globalRaw, _ := os.ReadFile(cfgPath)
	if strings.Contains(string(globalRaw), "proj-rg") {
		t.Fatalf("project tool override leaked into global config:\n%s", string(globalRaw))
	}

	// 5. Grapheme-safe CJK sliceDisplayColumns never splits double-width runes or drifts startCol.
	vis, actualStart := sliceDisplayColumns(splitGraphemes("中文ABC"), 1, 4)
	if actualStart != 2 || vis != "文AB" {
		t.Fatalf("sliceDisplayColumns CJK mid-char = (%q, %d), want (\"文AB\", 2)", vis, actualStart)
	}
}

func TestSettingsCustomProviderGuidedCreationAndModelPicker(t *testing.T) {
	app, cfgPath, _ := newSettingsTestApp(t, `{}`)
	app.openConfigPane()
	ws := app.mgr.ActiveWorkspace()
	cfgPane := ws.ActivePane()
	cv := app.configView(cfgPane.ID)

	findItem := func(items []configItem, id string) *configItem {
		for i := range items {
			if items[i].id == id {
				return &items[i]
			}
		}
		return nil
	}

	// 1. Global search from Settings root for "custom provider" surfaces + Add Custom Provider…
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, "/", tcell.ModNone), "/")
	for _, ch := range "custom provider" {
		app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, string(ch), tcell.ModNone), string(ch))
	}
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone), "enter")
	searchVis := app.visibleConfigItems(cv, cfgPane.ID)
	addHit := findItem(searchVis, "provider.add")
	if addHit == nil {
		t.Fatalf("expected global search for 'custom provider' to find provider.add, got %+v", searchVis)
	}
	if findItem(searchVis, "provider.ollama") != nil {
		t.Fatalf("did not expect built-in ollama provider to clutter 'custom provider' search results: %+v", searchVis)
	}
	// Clear search before testing Model & Provider page.
	app.handleConfigKey(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone), "escape")

	// 2. Model & Provider page places + Add Custom Provider… at index 0 (visible immediately without scrolling)
	//    AND lets + Enter custom model ID… pick any provider (not locked to ollama).
	cv.push(configPageFrame{kind: configPageModel})
	modelItems := app.buildConfigItems(cv, cfgPane.ID)
	if len(modelItems) < 2 || modelItems[0].id != "model.addProvider" || modelItems[1].id != "model.manageProviders" {
		t.Fatalf("expected model.addProvider & model.manageProviders at top of Model & Provider page, got %+v", modelItems[:min(3, len(modelItems))])
	}
	customModelRow := findItem(modelItems, "model.custom")
	if customModelRow == nil {
		t.Fatalf("expected model.custom on Model & Provider page")
	}
	customModelRow.action()
	if app.modal == nil || !strings.Contains(app.modal.Title, "Select Provider") {
		t.Fatalf("expected provider selector modal on + Enter custom model ID…, got %+v", app.modal)
	}
	foundOpenAI := false
	foundAddProv := false
	for _, it := range app.modal.Items {
		if it.Label == "openai" {
			foundOpenAI = true
		}
		if strings.Contains(it.Label, "Add Custom Provider") {
			foundAddProv = true
		}
	}
	if !foundOpenAI || !foundAddProv {
		t.Fatalf("expected provider selector modal to list openai and + Add Custom Provider…, got %+v", app.modal.Items)
	}
	app.closeModalOrBack()

	// 3. Clicking + Add Custom Provider… opens the guided New Custom Provider page.
	findItem(modelItems, "model.addProvider").action()
	if cv.current().kind != configPageNewProvider {
		t.Fatalf("expected configPageNewProvider, got %v", cv.current().kind)
	}

	typeIntoEdit := func(s string) {
		app.handleConfigKey(tcell.NewEventKey(tcell.KeyCtrlU, "", tcell.ModCtrl), "ctrl+u")
		for _, ch := range s {
			app.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, string(ch), tcell.ModNone), string(ch))
		}
		app.handleConfigKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone), "enter")
	}

	// Duplicate built-in provider ID ("ollama") is rejected inline.
	newItems := app.buildConfigItems(cv, cfgPane.ID)
	findItem(newItems, "newProvider.id").action()
	typeIntoEdit("ollama")
	if cv.edit == nil || cv.edit.errMsg == "" {
		t.Fatalf("expected duplicate built-in provider ID 'ollama' to be rejected inline")
	}
	// Valid custom ID ("openrouter").
	typeIntoEdit("openrouter")
	if cv.edit != nil || cv.newProvider.id != "openrouter" {
		t.Fatalf("expected provider ID 'openrouter' accepted, edit=%+v draft=%+v", cv.edit, cv.newProvider)
	}

	// Base URL
	newItems = app.buildConfigItems(cv, cfgPane.ID)
	findItem(newItems, "newProvider.baseURL").action()
	typeIntoEdit("https://openrouter.ai/api/v1")
	if cv.edit != nil || cv.newProvider.baseURL != "https://openrouter.ai/api/v1" {
		t.Fatalf("expected baseURL saved in draft, edit=%+v draft=%+v", cv.edit, cv.newProvider)
	}

	// Default Model
	newItems = app.buildConfigItems(cv, cfgPane.ID)
	findItem(newItems, "newProvider.defaultModel").action()
	typeIntoEdit("anthropic/claude-sonnet-4")
	if cv.edit != nil || cv.newProvider.defaultModel != "anthropic/claude-sonnet-4" {
		t.Fatalf("expected defaultModel saved in draft, edit=%+v draft=%+v", cv.edit, cv.newProvider)
	}

	// API Key (Secret)
	newItems = app.buildConfigItems(cv, cfgPane.ID)
	findItem(newItems, "newProvider.apiKey").action()
	if cv.edit == nil || !cv.edit.secret {
		t.Fatalf("expected masked secret inline edit for API key")
	}
	typeIntoEdit("sk-or-test-12345")
	if cv.edit != nil || cv.newProvider.apiKey != "sk-or-test-12345" {
		t.Fatalf("expected apiKey saved in draft")
	}

	// Submit Create Custom Provider -> saves config, saves secret, activates provider, opens detail page!
	newItems = app.buildConfigItems(cv, cfgPane.ID)
	findItem(newItems, "newProvider.create").action()

	if cv.current().kind != configPageProviderDetail || cv.current().providerID != "openrouter" {
		t.Fatalf("expected navigation to ProviderDetail(openrouter), got %+v (toast=%q)", cv.current(), app.toast)
	}
	pc, ok := app.cfg.NativeAgent.Providers["openrouter"]
	if !ok {
		t.Fatalf("expected openrouter in app.cfg.NativeAgent.Providers, got %+v", app.cfg.NativeAgent.Providers)
	}
	if pc.Kind != "openai-chat" || pc.BaseURL != "https://openrouter.ai/api/v1" || pc.DefaultModel != "anthropic/claude-sonnet-4" {
		t.Fatalf("unexpected custom provider config: %+v", pc)
	}
	if app.cfg.NativeAgent.DefaultProvider != "openrouter" || app.cfg.NativeAgent.DefaultModel != "anthropic/claude-sonnet-4" {
		t.Fatalf("expected openrouter activated as default, got %q / %q", app.cfg.NativeAgent.DefaultProvider, app.cfg.NativeAgent.DefaultModel)
	}
	if app.cfg.AgentSecrets["openrouter"] != "sk-or-test-12345" {
		t.Fatalf("expected API key saved to AgentSecrets, got %q", app.cfg.AgentSecrets["openrouter"])
	}
	rawCfg, err := os.ReadFile(cfgPath)
	if err != nil || !strings.Contains(string(rawCfg), `"openrouter"`) || !strings.Contains(string(rawCfg), `https://openrouter.ai/api/v1`) {
		t.Fatalf("expected custom provider persisted on disk, err=%v raw:\n%s", err, string(rawCfg))
	}

	// 4. Provider Detail page keeps item 0 as Base URL and exposes API Key (Secret) & Use as Active Provider.
	detailItems := app.buildConfigItems(cv, cfgPane.ID)
	if len(detailItems) == 0 || detailItems[0].id != "provider.openrouter.baseURL" {
		t.Fatalf("expected item 0 to stay Base URL, got %+v", detailItems)
	}
	apiKeyItem := findItem(detailItems, "provider.openrouter.apiKey")
	if apiKeyItem == nil || apiKeyItem.badge != "secrets" {
		t.Fatalf("expected provider detail API Key item with badge 'secrets', got %+v", apiKeyItem)
	}
	activeItem := findItem(detailItems, "provider.openrouter.setActive")
	if activeItem == nil || activeItem.badge != "ON" {
		t.Fatalf("expected provider detail Use as Active Provider badge 'ON', got %+v", activeItem)
	}

	// 5. Updating Default Model on the active provider's detail page also updates nativeAgent.DefaultModel.
	findItem(detailItems, "provider.openrouter.defaultModel").action()
	typeIntoEdit("openai/gpt-4.1")
	if app.cfg.NativeAgent.DefaultModel != "openai/gpt-4.1" || app.cfg.NativeAgent.Providers["openrouter"].DefaultModel != "openai/gpt-4.1" {
		t.Fatalf("expected DefaultModel synced to openai/gpt-4.1, got na=%q prov=%q", app.cfg.NativeAgent.DefaultModel, app.cfg.NativeAgent.Providers["openrouter"].DefaultModel)
	}

	// 6. Opening New Custom Provider while modifiedOnly=true clears modifiedOnly so the form is never hidden;
	//    LAN plain http:// URL requires Allow Insecure HTTP (LAN) toggle ON.
	cv.modifiedOnly = true
	app.openNewProviderConfigPane()
	if cv.modifiedOnly {
		t.Fatalf("expected openNewProviderConfigPane to clear modifiedOnly")
	}
	lanItems := app.visibleConfigItems(cv, cfgPane.ID)
	if len(lanItems) < 5 {
		t.Fatalf("expected full New Custom Provider form visible, got %d items", len(lanItems))
	}
	findItem(lanItems, "newProvider.id").action()
	typeIntoEdit("lan-vllm")
	findItem(lanItems, "newProvider.baseURL").action()
	typeIntoEdit("http://192.168.1.10:8000/v1")
	lanItems = app.buildConfigItems(cv, cfgPane.ID)
	createBtn := findItem(lanItems, "newProvider.create")
	if createBtn.badge != "Enable HTTP" {
		t.Fatalf("expected warning badge 'Enable HTTP' before allowing insecure HTTP, got %q", createBtn.badge)
	}
	createBtn.action()
	if _, exists := app.cfg.NativeAgent.Providers["lan-vllm"]; exists {
		t.Fatalf("expected http:// LAN provider rejected while allowInsecureHTTP is false")
	}
	findItem(lanItems, "newProvider.allowInsecureHTTP").action()
	lanItems = app.buildConfigItems(cv, cfgPane.ID)
	findItem(lanItems, "newProvider.create").action()
	if p, exists := app.cfg.NativeAgent.Providers["lan-vllm"]; !exists || !p.AllowInsecureHTTP {
		t.Fatalf("expected lan-vllm created with AllowInsecureHTTP=true, got exists=%v p=%+v", exists, p)
	}

	// 7. Deleting the active custom provider clears DefaultProvider and DefaultModel.
	lanDetail := app.buildConfigItems(cv, cfgPane.ID)
	findItem(lanDetail, "provider.lan-vllm.delete").action()
	if app.modal == nil {
		t.Fatal("expected confirm delete modal")
	}
	// Confirm delete (first modal item).
	app.activateModalItem(0)
	if _, exists := app.cfg.NativeAgent.Providers["lan-vllm"]; exists {
		t.Fatalf("expected lan-vllm deleted from providers")
	}
	if app.cfg.NativeAgent.DefaultProvider != "" || app.cfg.NativeAgent.DefaultModel != "" {
		t.Fatalf("expected DefaultProvider/DefaultModel cleared after deleting active provider, got %q / %q", app.cfg.NativeAgent.DefaultProvider, app.cfg.NativeAgent.DefaultModel)
	}

	// 8. Editing a single field on a project-layer custom provider (not yet in global config.jsonc)
	//    preserves its kind and baseURL instead of failing validation with missing kind.
	app2, _, wsDir2 := newSettingsTestApp(t, `{}`)
	if err := os.MkdirAll(filepath.Join(wsDir2, ".dodo"), 0o755); err != nil {
		t.Fatal(err)
	}
	projCustom := `{"nativeAgent":{"providers":{"proj-gw":{"kind":"openai-chat","baseURL":"https://gw.example.com/v1","defaultModel":"gw-1"}}}}`
	if err := os.WriteFile(filepath.Join(wsDir2, ".dodo", "config.jsonc"), []byte(projCustom), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := app2.persistTrustedFolders([]string{wsDir2}); err != nil {
		t.Fatal(err)
	}
	app2.openConfigPane()
	p2 := app2.mgr.ActiveWorkspace().ActivePane()
	cv2 := app2.configView(p2.ID)
	cv2.push(configPageFrame{kind: configPageProviderDetail, providerID: "proj-gw"})
	projDetail := app2.buildConfigItems(cv2, p2.ID)
	findItem(projDetail, "provider.proj-gw.defaultModel").action()
	app2.handleConfigKey(tcell.NewEventKey(tcell.KeyCtrlU, "", tcell.ModCtrl), "ctrl+u")
	for _, ch := range "gw-2" {
		app2.handleConfigKey(tcell.NewEventKey(tcell.KeyRune, string(ch), tcell.ModNone), string(ch))
	}
	app2.handleConfigKey(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone), "enter")
	if cv2.edit != nil {
		t.Fatalf("expected editing project-defined custom provider to succeed, err=%q", cv2.edit.errMsg)
	}
	if got := app2.cfg.NativeAgent.Providers["proj-gw"]; got.Kind != "openai-chat" || got.BaseURL != "https://gw.example.com/v1" {
		t.Fatalf("expected project custom provider kind/baseURL preserved, got %+v", got)
	}
}

func TestSettingsConciseDetailsAndBadgeSpacing(t *testing.T) {
	app, _, _ := newSettingsTestApp(t, `{}`)
	app.openConfigPane()
	ws := app.mgr.ActiveWorkspace()
	cfgPane := ws.ActivePane()
	cv := app.configView(cfgPane.ID)

	checkConcise := func(pageName string, skipIDs map[string]bool) {
		t.Helper()
		for _, it := range app.buildConfigItems(cv, cfgPane.ID) {
			if skipIDs[it.id] {
				continue
			}
			if w := displayWidth(it.detail); w > 32 {
				t.Fatalf("%s item %q detail too verbose (%d cols): %q", pageName, it.id, w, it.detail)
			}
		}
	}

	// Root settings descriptions should stay short and scannable (no verbose prose paragraphs).
	checkConcise("root", map[string]bool{"action.reload": true})

	// Key sub-pages (General, Display, Safety, Theme controls) should also stay concise.
	for _, page := range []struct {
		name string
		kind configPageKind
	}{
		{"general", configPageGeneral},
		{"display", configPageDisplay},
		{"safety", configPageSafety},
		{"theme", configPageTheme},
	} {
		cv.push(configPageFrame{kind: page.kind})
		for _, it := range app.buildConfigItems(cv, cfgPane.ID) {
			if strings.HasPrefix(it.id, "theme.preset.") || it.id == "trust.current" || it.id == "configFile" {
				continue // dynamic paths / preset descriptions live outside static labels
			}
			if w := displayWidth(it.detail); w > 32 {
				t.Fatalf("%s item %q detail too verbose (%d cols): %q", page.name, it.id, w, it.detail)
			}
		}
		cv.pop()
	}

	// New Custom Provider form descriptions should stay concise and leave >=2 spaces before badges.
	cv.openNewProviderPage()
	checkConcise("newProvider", nil)

	// Render into a narrow pane where a long label+detail truncates and verify 2-cell gap before badge.
	scr, ok := app.screen.(tcell.Screen)
	if !ok {
		t.Fatalf("expected app.screen to implement tcell.Screen")
	}
	app.Draw()
	scr.Clear()
	narrow := core.Rect{X: 0, Y: 0, W: 44, H: 18}
	app.drawConfigPane(ws, cfgPane, narrow, true)
	txt := screenText(scr)
	// Verify truncated item rows leave >= 2 blank spaces before right-side badges.
	checkedTruncatedRow := false
	for _, line := range strings.Split(txt, "\n") {
		if strings.Contains(line, "Enter edit") {
			continue // bottom help footer has no right-side badge
		}
		if !strings.Contains(line, " · ") && !strings.Contains(line, " | ") {
			continue
		}
		idx := strings.Index(line, "…")
		if idx < 0 {
			continue
		}
		checkedTruncatedRow = true
		rest := line[idx+len("…"):]
		if !strings.HasPrefix(rest, "  ") {
			t.Fatalf("expected >=2 spaces after ellipsis before badge, got line: %q", line)
		}
	}
	if !checkedTruncatedRow {
		t.Fatalf("expected at least one truncated item row in narrow settings pane:\n%s", txt)
	}
}
