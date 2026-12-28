package cli

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"dodo/internal/config"
)

func TestConfigCLISchemaValidateEffectiveAndBotKey(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.jsonc")
	wsRoot := filepath.Join(dir, "ws")
	if err := os.MkdirAll(wsRoot, 0o755); err != nil {
		t.Fatal(err)
	}
	initial := `{
  // Global config
  "theme": { "name": "nord" },
  "bot": {
    "kind": "openai-chat",
    "model": "gpt-4.1-mini"
  }
}`
	if err := os.WriteFile(cfgPath, []byte(initial), 0o600); err != nil {
		t.Fatal(err)
	}

	run := func(stdin string, args ...string) (int, string, error) {
		var out, errBuf bytes.Buffer
		code, err := runConfigCLIWithEnv(args, configCLIEnv{
			Stdin:  strings.NewReader(stdin),
			Stdout: &out,
			Stderr: &errBuf,
			CWD:    wsRoot,
		})
		return code, out.String(), err
	}

	// schema --write --link
	code, out, err := run("", "schema", "--config", cfgPath, "--write", "--link")
	if err != nil || code != 0 || !strings.Contains(out, "config.schema.json") {
		t.Fatalf("schema write failed: code=%d err=%v out=%s", code, err, out)
	}

	// validate --json
	code, out, err = run("", "validate", "--config", cfgPath, "--workspace", wsRoot, "--json")
	if err != nil || code != 0 {
		t.Fatalf("validate failed: code=%d err=%v out=%s", code, err, out)
	}
	var valRes struct {
		Valid bool `json:"valid"`
	}
	if err := json.Unmarshal([]byte(out), &valRes); err != nil || !valRes.Valid {
		t.Fatalf("unexpected validate json: %s", out)
	}

	// bot-key set (via stdin) -> status -> effective -> delete
	code, out, err = run("sk-bot-secret-123\n", "bot-key", "set", "--config", cfgPath)
	if err != nil || code != 0 {
		t.Fatalf("bot-key set failed: code=%d err=%v out=%s", code, err, out)
	}
	code, out, err = run("", "bot-key", "status", "--config", cfgPath, "--json")
	if err != nil || code != 0 || !strings.Contains(out, `"hasKey": true`) || !strings.Contains(out, `"source": "secret-file"`) {
		t.Fatalf("bot-key status failed: code=%d err=%v out=%s", code, err, out)
	}
	code, out, err = run("", "effective", "--config", cfgPath, "--workspace", wsRoot)
	if err != nil || code != 0 || !strings.Contains(out, "gpt-4.1-mini") || strings.Contains(out, "sk-bot-secret-123") {
		t.Fatalf("effective output invalid or leaked secret: code=%d err=%v out=%s", code, err, out)
	}
	stored, err := config.LoadBotAPIKey(cfgPath)
	if err != nil || stored != "sk-bot-secret-123" {
		t.Fatalf("LoadBotAPIKey = (%q, %v)", stored, err)
	}
	code, out, err = run("", "bot-key", "delete", "--config", cfgPath)
	if err != nil || code != 0 {
		t.Fatalf("bot-key delete failed: code=%d err=%v out=%s", code, err, out)
	}
	stored, err = config.LoadBotAPIKey(cfgPath)
	if err != nil || stored != "" {
		t.Fatalf("expected deleted bot key, got (%q, %v)", stored, err)
	}
}
