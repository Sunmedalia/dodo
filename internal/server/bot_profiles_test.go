package server

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core"
)

func profileClient(t *testing.T, project string) (*localAppClient, string) {
	t.Helper()
	root := t.TempDir()
	path := filepath.Join(root, "config.json")
	trusted, err := json.Marshal([]string{root})
	if err != nil {
		t.Fatal(err)
	}
	data := `{"trustedFolders":` + string(trusted) + `,"bots":[{"id":"ops","model":"global","permissionMode":"confirm"}]}`
	if err := os.WriteFile(path, []byte(data), 0600); err != nil {
		t.Fatal(err)
	}
	if project != "" {
		if err := os.Mkdir(filepath.Join(root, ".dodo"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(root, ".dodo", "config.json"), []byte(project), 0600); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.LoadWithOptions(config.LoadOptions{GlobalPath: path, WorkspaceRoot: root, SkipEnvLayer: true})
	if err != nil {
		t.Fatal(err)
	}
	mgr := core.NewWorkspaceManager(core.ManagerOptions{Root: root, Config: cfg, SkipTermPTY: true})
	t.Cleanup(mgr.Close)
	d := NewControlDispatcher(mgr)
	t.Cleanup(d.Close)
	return &localAppClient{m: mgr, disp: d}, path
}

func TestBotProfileEditSupersedesSessionMode(t *testing.T) {
	c, path := profileClient(t, "")
	for _, persist := range []bool{true, false} {
		if _, err := c.BotSetMode(t.Context(), appport.BotSetModeRequest{BotID: "ops", PermissionMode: "bypass", Persist: persist}); err != nil {
			t.Fatal(err)
		}
		if _, err := c.BotUpsertProfile(t.Context(), appport.BotProfileUpsertRequest{ID: "ops", Driver: "llm", PermissionMode: "read-only"}); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		snap, err := c.BotSnapshot(t.Context(), "ops")
		if err != nil {
			t.Fatal(err)
		}
		if snap.PermissionMode != "read-only" || cfg.Bots[0].PermissionMode != "read-only" {
			t.Fatalf("live=%s saved=%s", snap.PermissionMode, cfg.Bots[0].PermissionMode)
		}
	}
}

func TestBotModePreservesGlobalFields(t *testing.T) {
	c, path := profileClient(t, `{"bots":[{"id":"ops","model":"project","permissionMode":"confirm","headers":{"X-Local":"local"}},{"id":"local","model":"only-here"}]}`)
	if c.disp.k.Config().Bots[0].Model != "project" {
		t.Fatal("project overlay not applied")
	}
	if _, err := c.BotSetMode(t.Context(), appport.BotSetModeRequest{BotID: "ops", PermissionMode: "read-only", Persist: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := c.BotSetMode(t.Context(), appport.BotSetModeRequest{BotID: "local", PermissionMode: "read-only", Persist: true}); err == nil {
		t.Fatal("project-only profile copied into global config")
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Bots) != 1 || cfg.Bots[0].Model != "global" || len(cfg.Bots[0].Headers) != 0 || cfg.Bots[0].PermissionMode != "read-only" {
		t.Fatal("mode update leaked workspace fields or lost global fields")
	}
	if c.disp.k.Config().Bots[0].Model != "project" {
		t.Fatal("lost live workspace override")
	}
}

func TestBotClearAPIKeyReturnsStorageError(t *testing.T) {
	c, path := profileClient(t, "")
	if err := os.Mkdir(config.BotSecretPath(path), 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := c.BotUpsertProfile(t.Context(), appport.BotProfileUpsertRequest{ID: "ops", Driver: "llm", ClearAPIKey: true}); err == nil {
		t.Fatal("clearing a directory reported success")
	}
}

func TestBotAutoIDNeverOverwritesExistingProfile(t *testing.T) {
	c, path := profileClient(t, "")
	long := strings.Repeat("x", 32)
	names := []string{"代码助手", "文档助手", "Ops", long + "one", long + "two"}
	for _, name := range names {
		if _, err := c.BotUpsertProfile(t.Context(), appport.BotProfileUpsertRequest{Name: name, Driver: "llm", Model: "test"}); err != nil {
			t.Fatal(err)
		}
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Bots) != 1+len(names) || cfg.Bots[0].Model != "global" {
		t.Fatal("profiles overwritten")
	}
	for i, p := range cfg.Bots[1:] {
		if p.Name != names[i] || !config.ValidBotID(p.ID) {
			t.Fatalf("unexpected profile %s/%s", p.ID, p.Name)
		}
	}
}

func TestBotEditPreservesReasoningUnlessExplicitlyCleared(t *testing.T) {
	c, path := profileClient(t, "")
	req := appport.BotProfileUpsertRequest{ID: "ops", Name: "one", Driver: "harness", Harness: "codex", ReasoningLevel: "high"}
	if _, err := c.BotUpsertProfile(t.Context(), req); err != nil {
		t.Fatal(err)
	}
	req.Name = "two"
	req.ReasoningLevel = ""
	for _, want := range []string{"high", ""} {
		req.ReasoningLevelSet = want == ""
		if _, err := c.BotUpsertProfile(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		cfg, err := config.Load(path)
		if err != nil {
			t.Fatal(err)
		}
		if cfg.Bots[0].ReasoningEffort != want || c.disp.k.Config().Bots[0].ReasoningEffort != want {
			t.Fatalf("expected effort %q", want)
		}
	}
}

func TestBotClearDoesNotResurrectCachedAPIKey(t *testing.T) {
	c, path := profileClient(t, "")
	for _, id := range []string{"default", "ops"} {
		req := appport.BotProfileUpsertRequest{ID: id, Driver: "llm", APIKey: "test-only"}
		if _, err := c.BotUpsertProfile(t.Context(), req); err != nil {
			t.Fatal(err)
		}
		if err := config.DeleteBotAPIKeyFor(path, id); err != nil {
			t.Fatal(err)
		}
		_, keys, _ := c.disp.bot.loadBotProfiles()
		if keys[id] != "" {
			t.Fatalf("%s key reappeared from cache", id)
		}
	}
}

func TestBotUpsertProfilePromptCacheConfig(t *testing.T) {
	c, path := profileClient(t, "")
	cacheKey := true
	if _, err := c.BotUpsertProfile(t.Context(), appport.BotProfileUpsertRequest{
		ID:              "ops",
		Name:            "Ops",
		Driver:          "llm",
		Kind:            "openai-chat",
		Model:           "gpt-5.2",
		PromptCacheTTL:  "24h",
		MessageCacheTTL: "5m",
		PromptCacheKey:  &cacheKey,
	}); err != nil {
		t.Fatalf("BotUpsertProfile valid cache config failed: %v", err)
	}
	cfg, err := config.LoadWithOptions(config.LoadOptions{GlobalPath: path, SkipEnvLayer: true})
	if err != nil {
		t.Fatal(err)
	}
	if len(cfg.Bots) != 1 || cfg.Bots[0].PromptCacheTTL != "24h" || cfg.Bots[0].MessageCacheTTL != "5m" ||
		cfg.Bots[0].PromptCacheKey == nil || !*cfg.Bots[0].PromptCacheKey {
		t.Fatalf("persisted profile missing prompt cache config: %+v", cfg.Bots)
	}
	if _, err := c.BotUpsertProfile(t.Context(), appport.BotProfileUpsertRequest{
		ID: "ops", Name: "Ops", Driver: "llm", PromptCacheTTL: "2h",
	}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("expected invalid promptCacheTTL error, got %v", err)
	}
	if _, err := c.BotUpsertProfile(t.Context(), appport.BotProfileUpsertRequest{
		ID: "ops", Name: "Ops", Driver: "llm", MessageCacheTTL: "24h",
	}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("expected invalid messageCacheTTL error, got %v", err)
	}
}
