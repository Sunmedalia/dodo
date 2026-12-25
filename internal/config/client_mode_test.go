package config

import (
	"errors"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestClientModeDefaultsValidationAndNormalization(t *testing.T) {
	def := Default()
	if def.ClientMode != ClientModeLegacy {
		t.Fatalf("Default().ClientMode = %q, want %q", def.ClientMode, ClientModeLegacy)
	}
	if def.EffectiveClientMode() != ClientModeLegacy {
		t.Fatalf("Default().EffectiveClientMode() = %q, want %q", def.EffectiveClientMode(), ClientModeLegacy)
	}

	if !ValidClientMode("") || !ValidClientMode("legacy") || !ValidClientMode("structured") || !ValidClientMode("  STRUCTURED ") {
		t.Fatal("expected valid client modes to pass ValidClientMode")
	}
	if ValidClientMode("remote") || ValidClientMode("auto") {
		t.Fatal("expected unsupported client modes to fail ValidClientMode")
	}

	for _, tc := range []struct {
		raw     string
		want    string
		wantErr bool
	}{
		{"", ClientModeLegacy, false},
		{"  ", ClientModeLegacy, false},
		{"legacy", ClientModeLegacy, false},
		{"  LEGACY  ", ClientModeLegacy, false},
		{"structured", ClientModeStructured, false},
		{"  Structured\t", ClientModeStructured, false},
		{"hybrid", "", true},
	} {
		got, err := NormalizeClientMode(tc.raw)
		if tc.wantErr {
			if !errors.Is(err, ErrInvalidClientMode) {
				t.Fatalf("NormalizeClientMode(%q) err = %v, want ErrInvalidClientMode", tc.raw, err)
			}
			continue
		}
		if err != nil || got != tc.want {
			t.Fatalf("NormalizeClientMode(%q) = (%q, %v), want (%q, nil)", tc.raw, got, err, tc.want)
		}
	}

	if got := (Config{ClientMode: " STRUCTURED "}).EffectiveClientMode(); got != ClientModeStructured {
		t.Fatalf("EffectiveClientMode(STRUCTURED) = %q, want structured", got)
	}
	if got := (Config{ClientMode: ""}).EffectiveClientMode(); got != ClientModeLegacy {
		t.Fatalf("EffectiveClientMode('') = %q, want legacy", got)
	}
}

func TestClientModeSchemaRegistryAndSave(t *testing.T) {
	meta, ok := LookupSettingMeta("clientMode")
	if !ok {
		t.Fatal("clientMode missing from SettingMetadata registry")
	}
	if meta.Type != "string" || meta.Default != ClientModeLegacy || !slices.Equal(meta.Enum, []string{ClientModeLegacy, ClientModeStructured}) {
		t.Fatalf("unexpected clientMode metadata: %+v", meta)
	}

	schema := BuildJSONSchema()
	props, ok := schema["properties"].(map[string]any)
	if !ok {
		t.Fatal("missing schema properties")
	}
	cmProp, ok := props["clientMode"].(map[string]any)
	if !ok {
		t.Fatal("clientMode missing from JSON Schema properties")
	}
	if cmProp["type"] != "string" || cmProp["default"] != ClientModeLegacy {
		t.Fatalf("unexpected clientMode schema property: %+v", cmProp)
	}
	enumVals, ok := cmProp["enum"].([]any)
	if !ok || len(enumVals) != 2 || enumVals[0] != ClientModeLegacy || enumVals[1] != ClientModeStructured {
		t.Fatalf("unexpected clientMode schema enum: %+v", cmProp["enum"])
	}

	cfgPath := filepath.Join(t.TempDir(), "config.jsonc")
	if err := os.WriteFile(cfgPath, []byte("// user comment\n{\n  \"mouseCapture\": true\n}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveClientMode(cfgPath, "structured"); err != nil {
		t.Fatalf("SaveClientMode(structured): %v", err)
	}
	raw, err := os.ReadFile(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(raw), "// user comment") || !strings.Contains(string(raw), `"clientMode": "structured"`) {
		t.Fatalf("SaveClientMode did not preserve JSONC comment or write clientMode:\n%s", string(raw))
	}
	loaded, err := LoadWithOptions(LoadOptions{GlobalPath: cfgPath, SkipEnvLayer: true})
	if err != nil {
		t.Fatalf("LoadWithOptions after SaveClientMode: %v", err)
	}
	if loaded.ClientMode != ClientModeStructured || loaded.Sources["clientMode"] != SourceGlobal {
		t.Fatalf("loaded clientMode = (%q, src=%q), want (structured, global)", loaded.ClientMode, loaded.Sources["clientMode"])
	}

	if err := SaveClientMode(cfgPath, "invalid"); !errors.Is(err, ErrInvalidClientMode) {
		t.Fatalf("SaveClientMode(invalid) err = %v, want ErrInvalidClientMode", err)
	}
	if err := SaveClientMode(cfgPath, "   "); !errors.Is(err, ErrInvalidClientMode) {
		t.Fatalf("SaveClientMode(empty) err = %v, want ErrInvalidClientMode", err)
	}
}

func TestClientModeLayeredPrecedenceAndValidation(t *testing.T) {
	dir := t.TempDir()
	globalPath := filepath.Join(dir, "config.jsonc")
	wsRoot := filepath.Join(dir, "repo")
	if err := os.MkdirAll(filepath.Join(wsRoot, ".dodo"), 0o755); err != nil {
		t.Fatal(err)
	}
	projPath := filepath.Join(wsRoot, ".dodo", "config.jsonc")

	// 1. Global config sets structured; default layer overridden.
	if err := os.WriteFile(globalPath, []byte(`{"clientMode": "structured"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadWithOptions(LoadOptions{GlobalPath: globalPath, WorkspaceRoot: wsRoot, SkipEnvLayer: true})
	if err != nil {
		t.Fatalf("global structured load: %v", err)
	}
	if cfg.ClientMode != ClientModeStructured || cfg.Sources["clientMode"] != SourceGlobal {
		t.Fatalf("got (%q, %q), want (structured, global)", cfg.ClientMode, cfg.Sources["clientMode"])
	}

	// 2. Project layer (even untrusted) may set safe UI clientMode, with case canonicalization.
	if err := os.WriteFile(projPath, []byte(`{"ClientMode": "legacy"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err = LoadWithOptions(LoadOptions{GlobalPath: globalPath, WorkspaceRoot: wsRoot, SkipEnvLayer: true})
	if err != nil {
		t.Fatalf("project legacy load: %v", err)
	}
	if cfg.ClientMode != ClientModeLegacy || cfg.Sources["clientMode"] != SourceProject {
		t.Fatalf("got (%q, %q), want (legacy, project)", cfg.ClientMode, cfg.Sources["clientMode"])
	}

	// 3. Env DODO_CLIENT_MODE overrides project & global layers.
	t.Setenv("DODO_CLIENT_MODE", "structured")
	cfg, err = LoadWithOptions(LoadOptions{GlobalPath: globalPath, WorkspaceRoot: wsRoot})
	if err != nil {
		t.Fatalf("env override load: %v", err)
	}
	if cfg.ClientMode != ClientModeStructured || cfg.Sources["clientMode"] != SourceEnv {
		t.Fatalf("got (%q, %q), want (structured, env)", cfg.ClientMode, cfg.Sources["clientMode"])
	}

	// 4. CLI override beats env, project, and global layers.
	cfg, err = LoadWithOptions(LoadOptions{
		GlobalPath:    globalPath,
		WorkspaceRoot: wsRoot,
		CLIOverrides:  &CLIOverrides{ClientMode: "legacy"},
	})
	if err != nil {
		t.Fatalf("cli override load: %v", err)
	}
	if cfg.ClientMode != ClientModeLegacy || cfg.Sources["clientMode"] != SourceCLI {
		t.Fatalf("got (%q, %q), want (legacy, cli)", cfg.ClientMode, cfg.Sources["clientMode"])
	}

	// 5. Invalid DODO_CLIENT_MODE records warning without breaking non-interactive LoadWithOptions.
	t.Setenv("DODO_CLIENT_MODE", "unsupported")
	cfg, err = LoadWithOptions(LoadOptions{GlobalPath: globalPath, WorkspaceRoot: wsRoot})
	if err != nil {
		t.Fatalf("invalid env should warn instead of failing LoadWithOptions: %v", err)
	}
	if cfg.ClientMode != ClientModeLegacy {
		t.Fatalf("expected project value legacy preserved on invalid env, got %q", cfg.ClientMode)
	}
	foundWarn := false
	for _, w := range cfg.LoadWarnings {
		if strings.Contains(w, "DODO_CLIENT_MODE") {
			foundWarn = true
			break
		}
	}
	if !foundWarn {
		t.Fatalf("expected warning mentioning DODO_CLIENT_MODE, got %v", cfg.LoadWarnings)
	}

	// 6. Invalid clientMode in global or project file fails with ErrInvalidClientMode.
	t.Setenv("DODO_CLIENT_MODE", "")
	if err := os.WriteFile(projPath, []byte(`{"clientMode": "bogus"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadWithOptions(LoadOptions{GlobalPath: globalPath, WorkspaceRoot: wsRoot, SkipEnvLayer: true}); !errors.Is(err, ErrInvalidClientMode) {
		t.Fatalf("invalid project clientMode err = %v, want ErrInvalidClientMode", err)
	}

	if err := os.Remove(projPath); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(globalPath, []byte(`{"clientMode": "bogus"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadWithOptions(LoadOptions{GlobalPath: globalPath, SkipEnvLayer: true}); !errors.Is(err, ErrInvalidClientMode) {
		t.Fatalf("invalid global clientMode err = %v, want ErrInvalidClientMode", err)
	}

	// 7. Invalid CLI override fails with ErrInvalidClientMode.
	if err := os.WriteFile(globalPath, []byte(`{"clientMode": "legacy"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadWithOptions(LoadOptions{
		GlobalPath:   globalPath,
		SkipEnvLayer: true,
		CLIOverrides: &CLIOverrides{ClientMode: "bogus"},
	}); !errors.Is(err, ErrInvalidClientMode) {
		t.Fatalf("invalid CLI clientMode err = %v, want ErrInvalidClientMode", err)
	}

	// 8. Duplicate case-colliding keys in trusted project config fail cleanly.
	if err := SaveTrustedFolders(globalPath, []string{wsRoot}); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(projPath, []byte(`{"clientMode": "legacy", "ClientMode": "structured"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := LoadWithOptions(LoadOptions{GlobalPath: globalPath, WorkspaceRoot: wsRoot, SkipEnvLayer: true}); err == nil || !strings.Contains(err.Error(), "duplicate case-colliding") {
		t.Fatalf("expected duplicate case-colliding error, got %v", err)
	}
}
