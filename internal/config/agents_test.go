package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestAgentConfigDefaultsAndMerge(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	raw := `{
		"defaultAgent": "claude",
		"agents": {
			"claude": {"args": ["--debug"], "initTimeoutSec": 45},
			"custom": {"name": "My ACP", "command": "/usr/local/bin/my-acp", "enableTerminal": false}
		},
		"agentReview": {
			"autoSaveOnReject": false,
			"defaultViewMode": "split"
		}
	}`
	if err := os.WriteFile(cfgPath, []byte(raw), 0644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatalf("Load failed: %v", err)
	}
	if cfg.DefaultAgent != NativeAgentID {
		t.Fatalf("expected legacy defaultAgent normalized to %q, got %q", NativeAgentID, cfg.DefaultAgent)
	}
	cl, ok := cfg.Agents["claude"]
	if !ok {
		t.Fatalf("expected claude entry loaded")
	}
	if len(cl.Args) != 1 || cl.Args[0] != "--debug" {
		t.Fatalf("expected overridden args, got %#v", cl.Args)
	}
	// Built-in ACP presets are no longer auto-populated.
	if _, ok := cfg.Agents["gemini"]; ok {
		t.Fatalf("did not expect built-in ACP preset gemini populated")
	}
	if _, ok := cfg.Agents["custom"]; !ok {
		t.Fatalf("expected custom agent present")
	}
	if cfg.AgentReview.EffectiveViewMode() != "split" {
		t.Fatalf("expected defaultViewMode=split, got %q", cfg.AgentReview.EffectiveViewMode())
	}
}

func TestAgentConfigValidationErrors(t *testing.T) {
	cases := []struct {
		name string
		raw  string
	}{
		{"badTimeout", `{"agents":{"claude":{"initTimeoutSec":999}}}`},
		{"badEnv", `{"agents":{"claude":{"env":{"BAD=KEY":"1"}}}}`},
		{"badPermTimeout", `{"agents":{"claude":{"permissionTimeoutSec":99999}}}`},
		{"badSensitivePolicy", `{"agents":{"claude":{"sensitiveFilePolicy":"bogus"}}}`},
		{"badAgentHookEvent", `{"agents":{"claude":{"hooks":[{"event":"Bogus","command":"true"}]}}}`},
		{"badAgentHookMissingCmd", `{"agents":{"claude":{"hooks":[{"event":"PreToolUse"}]}}}`},
		{"badAgentHookTimeout", `{"agents":{"claude":{"hooks":[{"event":"Stop","command":"true","timeoutSec":999}]}}}`},
		{"badReviewMode", `{"agentReview":{"defaultViewMode":"invalid"}}`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			p := filepath.Join(t.TempDir(), "config.json")
			if err := os.WriteFile(p, []byte(tc.raw), 0644); err != nil {
				t.Fatal(err)
			}
			if _, err := Load(p); err == nil {
				t.Fatalf("expected error for %s, got nil", tc.name)
			}
		})
	}
}

func TestDoctorOmitsRemovedACPAgents(t *testing.T) {
	cfg := Default()
	report := Doctor(cfg)
	if !strings.Contains(report, "dodo (built-in agent):") {
		t.Fatalf("expected Doctor report to include built-in dodo agent section, got:\n%s", report)
	}
	if strings.Contains(report, "External ACP Agents:") {
		t.Fatalf("expected Doctor report to omit removed External ACP Agents section, got:\n%s", report)
	}
}
