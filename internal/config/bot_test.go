package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestBotConfigDefaultsAndValidation(t *testing.T) {
	b := DefaultBotConfig()
	if !b.IsEnabled() || !b.EffectiveConfirmDestructive() {
		t.Fatalf("unexpected defaults: %+v", b)
	}
	if b.EffectiveKind() != "openai-chat" || b.EffectiveMaxSteps() != DefaultBotMaxSteps || b.EffectiveTimeoutSec() != DefaultBotTimeoutSec {
		t.Fatalf("unexpected effective defaults: %+v", b)
	}
	if b.EffectiveBaseURL() != "https://api.openai.com/v1" {
		t.Fatalf("unexpected default baseURL: %q", b.EffectiveBaseURL())
	}

	cases := []struct {
		name string
		raw  string
	}{
		{"badKind", `{"bot":{"kind":"bogus"}}`},
		{"badURL", `{"bot":{"baseURL":"ftp://example.com"}}`},
		{"badMaxSteps", `{"bot":{"maxSteps":999}}`},
		{"badTimeout", `{"bot":{"timeoutSec":9999}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(p, []byte(tc.raw), 0o600); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(p); err == nil {
				t.Fatalf("expected validation error for %s", tc.name)
			}
		})
	}
}

func TestBotAPIKeySidecarLifecycleAndResolution(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"bot":{"kind":"anthropic","model":"claude-haiku-4-5"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	if err := SaveBotAPIKey(cfgPath, "sk-bot-secret-123"); err != nil {
		t.Fatalf("SaveBotAPIKey: %v", err)
	}
	if secPath, ok := CheckBotSecretPermissions(cfgPath); !ok {
		t.Fatalf("expected 0600 permissions on %s", secPath)
	} else if runtime.GOOS != "windows" {
		info, err := os.Stat(secPath)
		if err != nil {
			t.Fatal(err)
		}
		if info.Mode().Perm() != 0o600 {
			t.Fatalf("expected perm 0600, got %o", info.Mode().Perm())
		}
	}

	got, err := LoadBotAPIKey(cfgPath)
	if err != nil || got != "sk-bot-secret-123" {
		t.Fatalf("LoadBotAPIKey = (%q, %v)", got, err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if cfg.BotAPIKey != "sk-bot-secret-123" {
		t.Fatalf("expected BotAPIKey loaded into Config, got %q", cfg.BotAPIKey)
	}
	key, src := ResolveBotAPIKey(cfg.Bot, cfg.BotAPIKey)
	if key != "sk-bot-secret-123" || src != "secret-file" {
		t.Fatalf("ResolveBotAPIKey = (%q, %q)", key, src)
	}

	// Custom env fallback when sidecar is deleted.
	if err := DeleteBotAPIKey(cfgPath); err != nil {
		t.Fatalf("DeleteBotAPIKey: %v", err)
	}
	t.Setenv("CUSTOM_BOT_TOKEN", "env-token-xyz")
	key, src = ResolveBotAPIKey(BotConfig{Kind: "openai-chat", APIKeyEnv: "CUSTOM_BOT_TOKEN"}, "")
	if key != "env-token-xyz" || src != "env:CUSTOM_BOT_TOKEN" {
		t.Fatalf("ResolveBotAPIKey custom env = (%q, %q)", key, src)
	}

	// Local endpoint needs no key.
	key, src = ResolveBotAPIKey(BotConfig{Kind: "openai-chat", BaseURL: "http://127.0.0.1:11434/v1"}, "")
	if key != "" || src != "local" {
		t.Fatalf("ResolveBotAPIKey local = (%q, %q)", key, src)
	}
}

func TestLegacyNativeAgentConfigSilentlyIgnoredAndHooksMigrated(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := `{
		"defaultAgent": "dodo",
		"secretBackend": "file",
		"nativeAgent": {
			"defaultModel": "gpt-5",
			"defaultMode": "auto",
			"hooks": [
				{"event": "PostEdit", "command": "gofmt", "args": ["-w", "."]}
			]
		}
	}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("legacy config should load without error, got: %v", err)
	}
	if len(cfg.Hooks) != 1 || cfg.Hooks[0].Event != "PostEdit" || cfg.Hooks[0].Command != "gofmt" {
		t.Fatalf("expected legacy nativeAgent.hooks migrated into top-level Hooks, got: %+v", cfg.Hooks)
	}

	// Explicit top-level hooks must win over legacy nativeAgent.hooks.
	raw2 := `{
		"hooks": [{"event": "Stop", "command": "true"}],
		"nativeAgent": {
			"hooks": [{"event": "PostEdit", "command": "gofmt"}]
		}
	}`
	if err := os.WriteFile(cfgPath, []byte(raw2), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg2, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load with both hooks and legacy nativeAgent.hooks: %v", err)
	}
	if len(cfg2.Hooks) != 1 || cfg2.Hooks[0].Event != "Stop" {
		t.Fatalf("expected top-level hooks to win over legacy fallback, got: %+v", cfg2.Hooks)
	}
}
