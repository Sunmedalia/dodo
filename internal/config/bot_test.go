package config

import (
	"os"
	"path/filepath"
	"runtime"
	"testing"
)

func TestBotConfigDefaultsAndValidation(t *testing.T) {
	b := DefaultBotConfig()
	if !b.IsEnabled() || b.EffectivePermissionMode() != BotPermBypass || b.EffectiveConfirmDestructive() {
		t.Fatalf("unexpected defaults (want bypass by default): %+v", b)
	}
	if b.EffectiveDriver() != BotDriverLLM || b.EffectiveKind() != "openai-chat" || b.EffectiveMaxSteps() != DefaultBotMaxSteps || b.EffectiveTimeoutSec() != DefaultBotTimeoutSec {
		t.Fatalf("unexpected effective defaults: %+v", b)
	}
	if b.EffectiveBaseURL() != "https://api.openai.com/v1" {
		t.Fatalf("unexpected default baseURL: %q", b.EffectiveBaseURL())
	}

	bConfirm := BotConfig{PermissionMode: BotPermConfirm}
	if !bConfirm.EffectiveConfirmDestructive() || bConfirm.EffectivePermissionMode() != BotPermConfirm {
		t.Fatalf("expected confirm permission mode, got %+v", bConfirm)
	}
	bRO := BotConfig{PermissionMode: BotPermReadOnly}
	if bRO.EffectiveConfirmDestructive() || bRO.EffectivePermissionMode() != BotPermReadOnly {
		t.Fatalf("expected read-only permission mode, got %+v", bRO)
	}
	if b.EffectivePromptCacheTTL() != "auto" || b.EffectiveMessageCacheTTL() != "5m" {
		t.Fatalf("unexpected cache TTL defaults: prompt=%q msg=%q", b.EffectivePromptCacheTTL(), b.EffectiveMessageCacheTTL())
	}
	cacheKey := true
	bCache := BotConfig{PromptCacheTTL: "1h", MessageCacheTTL: "1h", PromptCacheKey: &cacheKey}
	bClone := bCache.Clone()
	*bClone.PromptCacheKey = false
	if !*bCache.PromptCacheKey {
		t.Fatal("Clone shared PromptCacheKey pointer")
	}
	profCache := bCache.ToProfile("ops")
	if profCache.EffectivePromptCacheTTL() != "1h" || profCache.EffectiveMessageCacheTTL() != "1h" || profCache.PromptCacheKey == nil || !*profCache.PromptCacheKey {
		t.Fatalf("ToProfile lost cache fields: %+v", profCache)
	}
	if roundTrip := profCache.ToBotConfig(); roundTrip.PromptCacheTTL != "1h" || roundTrip.MessageCacheTTL != "1h" || roundTrip.PromptCacheKey == nil || !*roundTrip.PromptCacheKey {
		t.Fatalf("ToBotConfig lost cache fields: %+v", roundTrip)
	}

	cases := []struct {
		name string
		raw  string
	}{
		{"badKind", `{"bot":{"kind":"bogus"}}`},
		{"badURL", `{"bot":{"baseURL":"ftp://example.com"}}`},
		{"badMaxSteps", `{"bot":{"maxSteps":999}}`},
		{"badTimeout", `{"bot":{"timeoutSec":9999}}`},
		{"badDriver", `{"bot":{"driver":"unknown"}}`},
		{"badPermMode", `{"bot":{"permissionMode":"yolo-invalid"}}`},
		{"badPromptCacheTTL", `{"bot":{"promptCacheTTL":"2h"}}`},
		{"badMessageCacheTTL", `{"bot":{"messageCacheTTL":"24h"}}`},
		{"harnessMissingID", `{"bot":{"driver":"harness"}}`},
		{"dupBotID", `{"bots":[{"id":"ops","driver":"harness","harness":"claude"},{"id":"OPS","driver":"harness","harness":"codex"}]}`},
		{"badBotID", `{"bots":[{"id":"!!!","driver":"harness","harness":"claude"}]}`},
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

func TestMultiBotProfilesAndPerBotSidecarSecrets(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := os.WriteFile(cfgPath, []byte(`{"bot":{"kind":"openai-chat","model":"gpt-4o-mini"}}`), 0o600); err != nil {
		t.Fatal(err)
	}

	// Upsert a harness bot and a custom LLM bot.
	if err := UpsertBotProfile(cfgPath, BotProfile{
		ID:      "claude-ops",
		Name:    "Claude Ops",
		Driver:  BotDriverHarness,
		Harness: "claude",
	}); err != nil {
		t.Fatalf("UpsertBotProfile harness: %v", err)
	}
	if err := UpsertBotProfile(cfgPath, BotProfile{
		ID:     "fast-llm",
		Name:   "Fast LLM",
		Driver: BotDriverLLM,
		Kind:   "anthropic",
		Model:  "claude-haiku-4-5",
		Headers: map[string]string{
			"Authorization": "Bearer secret-raw",
		},
	}); err != nil {
		t.Fatalf("UpsertBotProfile llm: %v", err)
	}

	if err := SaveBotAPIKeyFor(cfgPath, "default", "sk-default"); err != nil {
		t.Fatal(err)
	}
	if err := SaveBotAPIKeyFor(cfgPath, "fast-llm", "sk-fast-123"); err != nil {
		t.Fatal(err)
	}

	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	bots := cfg.EffectiveBots()
	if len(bots) != 3 {
		t.Fatalf("expected 3 effective bots, got %d: %+v", len(bots), bots)
	}
	if bots[0].ID != DefaultBotID || bots[0].EffectivePermissionMode() != BotPermBypass {
		t.Fatalf("expected default bot first in bypass mode, got %+v", bots[0])
	}
	if bots[1].ID != "claude-ops" || bots[1].EffectiveDriver() != BotDriverHarness || bots[1].EffectivePermissionMode() != BotPermBypass {
		t.Fatalf("unexpected harness bot profile: %+v", bots[1])
	}
	if cfg.BotAPIKey != "sk-default" || cfg.BotAPIKeys["fast-llm"] != "sk-fast-123" {
		t.Fatalf("unexpected sidecar keys: default=%q map=%v", cfg.BotAPIKey, cfg.BotAPIKeys)
	}

	red := cfg.RedactedForDisplay()
	if red.Bots[1].Headers["Authorization"] != RedactedHeaderValue {
		t.Fatalf("expected custom bot Authorization redacted, got %q", red.Bots[1].Headers["Authorization"])
	}
	if len(red.BotAPIKeys) != 0 {
		t.Fatalf("expected RedactedForDisplay to strip BotAPIKeys, got %v", red.BotAPIKeys)
	}

	if err := DeleteBotProfile(cfgPath, "fast-llm"); err != nil {
		t.Fatalf("DeleteBotProfile: %v", err)
	}
	if k, err := LoadBotAPIKeyFor(cfgPath, "fast-llm"); err != nil || k != "" {
		t.Fatalf("expected fast-llm sidecar key deleted, got (%q, %v)", k, err)
	}
	cfgAfter, err := Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfgAfter.EffectiveBots()) != 2 {
		t.Fatalf("expected 2 bots after delete, got %d", len(cfgAfter.EffectiveBots()))
	}
}

func TestBotLegacyPermissionPrecedence(t *testing.T) {
	for _, tc := range []struct{ fields, want string }{
		{`"confirmDestructive":true`, "confirm"},
		{`"confirmDestructive":false`, "bypass"},
		{`"confirmDestructive":true,"permissionMode":"read-only"`, "read-only"},
		{`"confirmDestructive":true,"permissionMode":"bypass"`, "bypass"},
	} {
		path := filepath.Join(t.TempDir(), "config.json")
		data := `{"bot":{` + tc.fields + `},"bots":[{"id":"ops",` + tc.fields + `}]}`
		if err := os.WriteFile(path, []byte(data), 0600); err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ {
			c, err := Load(path)
			if err != nil {
				t.Fatal(err)
			}
			if len(c.EffectiveBots()) != 2 {
				t.Fatal("missing profile")
			}
			for _, bot := range c.EffectiveBots() {
				if got := bot.EffectivePermissionMode(); got != tc.want {
					t.Fatalf("fields %s bot %s got %q want %q", tc.fields, bot.ID, got, tc.want)
				}
			}
			if i == 0 {
				if err := UpdateBotConfig(path, func(b *BotConfig) error { b.Model = "updated"; return nil }); err != nil {
					t.Fatal(err)
				}
			}
		}
	}
}

func TestBotDefaultProfileMigration(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.json")
	data := `{"bot":{"model":"stale"},"bots":[{"id":"default","model":"old","confirmDestructive":true},{"id":"ops","model":"keep"}]}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	check := func(model, mode string) {
		t.Helper()
		c, err := Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if c.Bot.Model != model || c.Bot.EffectivePermissionMode() != mode || len(c.Bots) != 1 || c.Bots[0].Model != "keep" || c.EffectiveBots()[0].Model != model {
			t.Fatalf("default=%+v others=%+v", c.Bot, c.Bots)
		}
	}
	check("old", "confirm")
	if err := UpdateBotConfig(path, func(b *BotConfig) error { b.PermissionMode = "read-only"; return nil }); err != nil {
		t.Fatal(err)
	}
	check("old", "read-only")
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if err := UpsertBotProfile(path, BotProfile{ID: "default", Model: "new", PermissionMode: "confirm"}); err != nil {
		t.Fatal(err)
	}
	check("new", "confirm")
}
