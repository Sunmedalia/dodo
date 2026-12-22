package config

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestUserNameValidationSanitizationAndPersistence(t *testing.T) {
	t.Setenv("DODO_USER_NAME", "")
	if got := Default().EffectiveUserName(); got != DefaultUserName {
		t.Fatalf("default EffectiveUserName = %q, want %q", got, DefaultUserName)
	}
	if Default().HasConfiguredUserName() {
		t.Fatal("default config must report HasConfiguredUserName() == false")
	}

	if got := SanitizeUserName("  @张\t 三\n\x00  "); got != "张 三" {
		t.Fatalf("SanitizeUserName = %q, want %q", got, "张 三")
	}
	long := strings.Repeat("a", 40)
	if got := len([]rune(SanitizeUserName(long))); got != 32 {
		t.Fatalf("expected SanitizeUserName capped at 32 runes, got %d", got)
	}

	for _, reserved := range []string{"all", "EVERYONE", "system", "Here", "@ @system", "@\u3000@\tall"} {
		if err := ValidateUserName(reserved); err == nil {
			t.Fatalf("expected ValidateUserName(%q) to fail", reserved)
		}
	}
	for _, valid := range []string{"", "Alice", "张伟", "alice-dev", "human"} {
		if err := ValidateUserName(valid); err != nil {
			t.Fatalf("expected ValidateUserName(%q) to succeed, got %v", valid, err)
		}
	}

	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := SaveUserName(cfgPath, "  @Alice Dev  "); err != nil {
		t.Fatalf("SaveUserName: %v", err)
	}
	loaded, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if loaded.UserName != "Alice Dev" || loaded.EffectiveUserName() != "Alice Dev" || !loaded.HasConfiguredUserName() {
		t.Fatalf("unexpected loaded userName: %q", loaded.UserName)
	}

	// Blank SaveUserName falls back to "human" so first-run prompt won't repeat.
	if err := SaveUserName(cfgPath, "   "); err != nil {
		t.Fatalf("SaveUserName blank: %v", err)
	}
	loaded, err = Load(cfgPath)
	if err != nil {
		t.Fatalf("Load after blank: %v", err)
	}
	if loaded.UserName != "human" || !loaded.HasConfiguredUserName() {
		t.Fatalf("expected blank save to persist human, got %q", loaded.UserName)
	}

	// Project config must never override global-only userName.
	ws := t.TempDir()
	if err := os.MkdirAll(filepath.Join(ws, ".dodo"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, ".dodo", "config.json"), []byte(`{"userName":"attacker"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	merged, err := LoadWithOptions(LoadOptions{
		GlobalPath:    cfgPath,
		WorkspaceRoot: ws,
		SkipEnvLayer:  true,
	})
	if err != nil {
		t.Fatalf("LoadWithOptions: %v", err)
	}
	if merged.EffectiveUserName() != "human" {
		t.Fatalf("project config overrode global-only userName: got %q", merged.EffectiveUserName())
	}
	if !strings.Contains(strings.Join(merged.LoadWarnings, "\n"), "ignoring userName (global-only)") {
		t.Fatalf("expected global-only warning, got %v", merged.LoadWarnings)
	}

	// Env override applies cleanly.
	t.Setenv("DODO_USER_NAME", "EnvUser")
	envCfg, err := LoadWithOptions(LoadOptions{GlobalPath: cfgPath, WorkspaceRoot: ws})
	if err != nil {
		t.Fatalf("LoadWithOptions env: %v", err)
	}
	if envCfg.EffectiveUserName() != "EnvUser" || envCfg.Sources["userName"] != SourceEnv {
		t.Fatalf("expected env userName override, got %q (src=%q)", envCfg.EffectiveUserName(), envCfg.Sources["userName"])
	}

	// JSON Schema includes userName.
	raw, err := MarshalJSONSchema()
	if err != nil {
		t.Fatalf("MarshalJSONSchema: %v", err)
	}
	var doc map[string]any
	if err := json.Unmarshal(raw, &doc); err != nil {
		t.Fatal(err)
	}
	props, _ := doc["properties"].(map[string]any)
	if _, ok := props["userName"]; !ok {
		t.Fatal("JSON schema missing userName property")
	}
}
