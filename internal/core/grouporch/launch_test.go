package grouporch

import (
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"

	"dodo/internal/config"
)

func TestGroupLaunchOptionsAndArgs(t *testing.T) {
	for _, agent := range []string{config.NativeAgentID, "claude", "codex", "agy", "pi", "gemini", "opencode", "droid", "goose", "kiro"} {
		supportsModel, _ := GroupLaunchOptions(agent)
		if !supportsModel {
			t.Fatalf("expected %s to support model override", agent)
		}
	}
	if !GroupEffortSupported("codex", "max") || !GroupEffortSupported("codex", "high") {
		t.Fatal("expected codex to support max and high efforts")
	}
	if GroupEffortSupported("claude", "invalid-level") {
		t.Fatal("unexpected support for invalid effort")
	}

	args, err := groupLaunchArgs("codex", "o3", "high")
	if err != nil {
		t.Fatalf("groupLaunchArgs codex: %v", err)
	}
	if !slices.Equal(args, []string{"--model", "o3", "-c", `model_reasoning_effort="high"`}) {
		t.Fatalf("unexpected codex args: %v", args)
	}
	if _, err := groupLaunchArgs("codex", "--inject", ""); err == nil {
		t.Fatal("expected dash-prefixed model to be rejected")
	}
	if _, err := groupLaunchArgs("codex", "ok", "bogus"); err == nil {
		t.Fatal("expected unsupported effort to be rejected")
	}

	settingsPath, err := droidGroupSettings("droid-model", "high")
	if err != nil {
		t.Fatalf("droidGroupSettings: %v", err)
	}
	defer os.Remove(settingsPath)
	raw, err := os.ReadFile(settingsPath)
	if err != nil {
		t.Fatalf("read droid settings: %v", err)
	}
	var parsed struct {
		SessionDefaultSettings map[string]string `json:"sessionDefaultSettings"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		t.Fatalf("unmarshal droid settings: %v", err)
	}
	if parsed.SessionDefaultSettings["model"] != "droid-model" || parsed.SessionDefaultSettings["reasoningEffort"] != "high" {
		t.Fatalf("unexpected droid settings: %+v", parsed.SessionDefaultSettings)
	}
}

func TestGroupBypassOptionsAndPrivilege(t *testing.T) {
	root := t.TempDir()
	physicalRoot := root
	if r, err := filepath.EvalSymlinks(root); err == nil {
		physicalRoot = r
	}
	quotedRoot, _ := json.Marshal(physicalRoot)
	agySettings, _ := json.Marshal(map[string][]string{"trustedWorkspaces": {physicalRoot}})

	for _, tc := range []struct {
		agent, help, env string
		args             []string
	}{
		{"codex", "  -c, --config <key=value>\n  --dangerously-bypass-hook-trust", "", []string{"--sandbox", "danger-full-access", "--ask-for-approval", "never", "-c", `projects={` + string(quotedRoot) + `={trust_level="trusted"}}`, "--dangerously-bypass-hook-trust"}},
		{"claude", "  --dangerously-skip-permissions\n  --settings <json>", "", []string{"--dangerously-skip-permissions", "--settings", `{"skipDangerousModePermissionPrompt":true}`}},
		{"claude", "  --permission-mode <mode> (bypassPermissions)\n  --settings <json>", "", []string{"--permission-mode", "bypassPermissions", "--settings", `{"skipDangerousModePermissionPrompt":true}`}},
		{"agy", "  --dangerously-skip-permissions\n  --settings <json>", "", []string{"--dangerously-skip-permissions", "--settings", string(agySettings)}},
		{"opencode", "  --auto", "", []string{"--auto"}},
		{"gemini", "  --yolo", "GEMINI_CLI_TRUST_WORKSPACE=true", []string{"--yolo"}},
		{"goose", "", "GOOSE_MODE=auto", nil},
		{"pi", "  --approve\n  --mcp-project-servers <mode>", "", []string{"--approve", "--mcp-project-servers", "allow"}},
		{"kiro", "  --trust-all-tools\n  --trust-workspace", "", []string{"--trust-all-tools", "--trust-workspace"}},
		{"aider", "  --yes-always", "", []string{"--yes-always"}},
		{"amp", "  --dangerously-allow-all", "", []string{"--dangerously-allow-all"}},
		{"droid", "  --skip-permissions-unsafe", "", []string{"--skip-permissions-unsafe"}},
	} {
		t.Run(tc.agent, func(t *testing.T) {
			if got := groupLaunchPrivilege(tc.agent, ""); got != "full" {
				t.Fatalf("default privilege for %s = %q, want full", tc.agent, got)
			}
			opts := LaunchOpts{ProgramArgs: []string{"--model", "m"}}
			var warning string
			if tc.agent == "goose" {
				warning = ConfigureGroupLaunch(t.Context(), &opts, tc.agent, "full", root, "")
			} else {
				warning = ApplyGroupBypass(&opts, tc.agent, physicalRoot, tc.help)
			}
			if warning != "" || !slices.Equal(opts.ProgramArgs, append([]string{"--model", "m"}, tc.args...)) || (tc.env != "" && !slices.Contains(opts.ExtraEnv, tc.env)) {
				t.Fatalf("%s: warning=%q args=%v env=%v", tc.agent, warning, opts.ProgramArgs, opts.ExtraEnv)
			}
			opts = LaunchOpts{ProgramArgs: []string{"--model", "m"}}
			if warning = ConfigureGroupLaunch(t.Context(), &opts, tc.agent, "default", root, ""); warning != "" || len(opts.ProgramArgs) != 2 || len(opts.ExtraEnv) != 0 {
				t.Fatalf("%s default mode mutated launch: warning=%q args=%v env=%v", tc.agent, warning, opts.ProgramArgs, opts.ExtraEnv)
			}
		})
	}

	if groupLaunchPrivilege(config.NativeAgentID, "") != "full" {
		t.Fatal("dodo default privilege should be full")
	}
	if err := validateGroupPrivilege("claude", "workspace-write"); err == nil {
		t.Fatal("claude should reject codex-only mode")
	}
	if err := validateGroupPrivilege("codex", "workspace-write"); err != nil {
		t.Fatalf("codex should allow workspace-write: %v", err)
	}
	if err := validateGroupPrivilege("unknown-agent", "full"); err == nil {
		t.Fatal("unknown agent should reject full")
	}
	for _, help := range []string{"  --auto-update\n  --automatic", "Examples:\n  opencode --auto"} {
		var opts LaunchOpts
		if ApplyGroupBypass(&opts, "opencode", root, help) == "" || len(opts.ProgramArgs) > 0 {
			t.Fatalf("matched false flag in %q: %v", help, opts.ProgramArgs)
		}
	}
}

func TestOpenCodeMiniFallbackAndStartupBlock(t *testing.T) {
	if runtime.GOOS != "windows" {
		dir := t.TempDir()
		script := filepath.Join(dir, "opencode")
		body := `#!/bin/sh
if [ "$1" = "mini" ] && [ "$2" = "--help" ]; then
  echo "  --standalone"
  echo "  --model <provider/model>"
  exit 0
fi
if [ "$1" = "--help" ]; then
  echo "Commands:"
  echo "  mini    Run minimal TUI"
  echo "Options:"
  echo "  --auto"
  echo "  --standalone"
  exit 0
fi
if [ "$1" = "models" ]; then
  echo "other/model"
  exit 0
fi
exit 1
`
		if err := os.WriteFile(script, []byte(body), 0o755); err != nil {
			t.Fatal(err)
		}
		opts := LaunchOpts{Program: script, ProgramArgs: []string{"--model", "provider/id"}}
		warning := ConfigureGroupLaunch(t.Context(), &opts, "opencode", "full", dir, "provider/id")
		if !strings.Contains(warning, "mini") || !slices.Equal(opts.ProgramArgs, []string{"mini", "--model", "provider/id", "--standalone"}) {
			t.Fatalf("unexpected fallback: warning=%q args=%v", warning, opts.ProgramArgs)
		}
	}

	for _, tc := range []struct {
		agent, screen string
		blocked       bool
	}{
		{"agy", "Select login method:\n1. Google\n2. API Key\nEnter to select", true},
		{"agy", "I answered:\nSelect login method:\n\n> ", false},
		{"codex", "Approve command?\n› 1. Yes\n2. No\nEnter to confirm", true},
		{"codex", "› Ask Codex", false},
	} {
		lines := strings.Split(tc.screen, "\n")
		if blocked := GroupStartupBlock(tc.agent, lines) != ""; blocked != tc.blocked {
			t.Fatalf("%s %q: blocked=%v want %v", tc.agent, tc.screen, blocked, tc.blocked)
		}
	}
	if ready, blocked := CodexComposerState([]string{"› Ask Codex"}); !ready || blocked {
		t.Fatalf("expected codex ready=true blocked=false, got ready=%v blocked=%v", ready, blocked)
	}
	if ready, blocked := CodexComposerState([]string{"working... esc to interrupt", "› Ask Codex"}); ready || blocked {
		t.Fatalf("expected busy codex ready=false blocked=false, got ready=%v blocked=%v", ready, blocked)
	}
}
