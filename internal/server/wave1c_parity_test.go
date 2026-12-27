package server_test

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/server"
)

func TestWave1CServerConfigEcosystemPrefsAndTrustParentRemoval(t *testing.T) {
	ctx := context.Background()
	parentDir := t.TempDir()
	repoDir := filepath.Join(parentDir, "repo")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.json")
	cfg := config.Default()
	cfg.FilePath = cfgPath
	cfg.TrustedFolders = []string{parentDir}
	rawCfg, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(cfgPath, rawCfg, 0o600); err != nil {
		t.Fatal(err)
	}

	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        repoDir,
		Config:      cfg,
		DaemonID:    "wave1c-test",
		SkipTermPTY: true,
	})
	defer mgr.Close()

	svc := server.NewWorkbenchDomainService(mgr)

	// 1. Turning WorkspaceTrusted OFF on an inherited-only workspace must NOT delete parent trusted folders.
	snap, err := svc.WorkbenchGetConfig(ctx)
	if err != nil {
		t.Fatalf("WorkbenchGetConfig: %v", err)
	}
	if !snap.WorkspaceTrusted || snap.WorkspaceTrustDirect || snap.WorkspaceTrustParent != parentDir {
		t.Fatalf("expected inherited parent trust on ConfigSnapshot, got trusted=%v direct=%v parent=%q", snap.WorkspaceTrusted, snap.WorkspaceTrustDirect, snap.WorkspaceTrustParent)
	}
	off := false
	if _, err := svc.WorkbenchUpdateConfig(ctx, appport.ConfigUpdateRequest{
		TrustWorkspace: &off,
		Persist:        true,
	}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("expected CodeInvalidArgument when toggling off inherited-only parent trust, got %v", err)
	}
	auto := "auto"
	snap, err = svc.WorkbenchUpdateConfig(ctx, appport.ConfigUpdateRequest{
		SessionRestore: &auto,
		Persist:        true,
	})
	if err != nil {
		t.Fatalf("WorkbenchUpdateConfig: %v", err)
	}
	if !snap.WorkspaceTrusted || len(snap.TrustedFolders) != 1 || snap.TrustedFolders[0] != parentDir {
		t.Fatalf("expected parent trusted folder preserved, got trusted=%v folders=%v", snap.WorkspaceTrusted, snap.TrustedFolders)
	}
	if snap.SessionRestore != "auto" {
		t.Fatalf("SessionRestore = %q, want auto", snap.SessionRestore)
	}

	// 2. upsert_mcp stores redacted Env/Headers while preserving secret refs and TimeoutSec.
	eco, err := svc.WorkbenchMutateEcosystem(ctx, appport.EcosystemMutationRequest{
		Op:         "upsert_mcp",
		Key:        "gh",
		Secondary:  "stdio",
		Value:      "npx",
		Args:       []string{"-y", "mcp-gh"},
		Env:        map[string]string{"GH_TOKEN": "${secret:gh}", "RAW_KEY": "plain-secret-val"},
		EnvSet:     true,
		Headers:    map[string]string{"Authorization": "Bearer topsecret", "X-Env": "${env:MY_VAR}"},
		HeadersSet: true,
		IntVal:     45,
	})
	if err != nil {
		t.Fatalf("upsert_mcp: %v", err)
	}
	if len(eco.MCPServers) != 1 {
		t.Fatalf("expected 1 MCP server, got %d", len(eco.MCPServers))
	}
	srv := eco.MCPServers[0]
	if srv.TimeoutSec != 45 || srv.Env["GH_TOKEN"] != "${secret:gh}" || srv.Env["RAW_KEY"] == "plain-secret-val" {
		t.Fatalf("unexpected redacted MCP env/timeout: %+v", srv)
	}
	if srv.Headers["X-Env"] != "${env:MY_VAR}" || srv.Headers["Authorization"] == "Bearer topsecret" {
		t.Fatalf("unexpected redacted MCP headers: %+v", srv)
	}

	// Updating command again with redacted placeholder preserves underlying raw Env/Headers!
	eco, err = svc.WorkbenchMutateEcosystem(ctx, appport.EcosystemMutationRequest{
		Op:         "upsert_mcp",
		Key:        "gh",
		Secondary:  "stdio",
		Value:      "npx",
		Args:       []string{"-y", "mcp-gh-v2"},
		Env:        srv.Env,
		EnvSet:     true,
		Headers:    srv.Headers,
		HeadersSet: true,
		IntVal:     45,
	})
	if err != nil {
		t.Fatalf("upsert_mcp redacted roundtrip: %v", err)
	}
	if mgr.Kernel().Config().NativeAgent.MCPServers["gh"].Env["RAW_KEY"] != "plain-secret-val" {
		t.Fatalf("redacted roundtrip clobbered secret env: %+v", mgr.Kernel().Config().NativeAgent.MCPServers["gh"].Env)
	}

	// 3. All extended set_agent_pref keys roundtrip cleanly.
	prefCases := []struct {
		req appport.EcosystemMutationRequest
	}{
		{appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "enabled", BoolVal: true}},
		{appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "show_timestamps", BoolVal: true}},
		{appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "compaction_threshold", Value: "0.82"}},
		{appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "context_window", Value: "256000"}},
		{appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "max_output_tokens", Value: "16384"}},
		{appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "max_steps", Value: "40"}},
		{appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "max_cost", Value: "2.5"}},
		{appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "goal_max_iters", Value: "12"}},
		{appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "loop_max_iters", Value: "8"}},
		{appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "permission_timeout", Value: "120"}},
		{appport.EcosystemMutationRequest{Op: "set_agent_pref", Key: "subagent_model", Value: "anthropic/claude-sonnet"}},
	}
	for _, tc := range prefCases {
		eco, err = svc.WorkbenchMutateEcosystem(ctx, tc.req)
		if err != nil {
			t.Fatalf("set_agent_pref %+v: %v", tc.req, err)
		}
	}
	if !eco.NativeAgentEnabled || !eco.ShowTimestamps || eco.ContextWindowOverride != 256000 ||
		eco.MaxOutputTokensOverride != 16384 || eco.MaxStepsPerTurn != 40 || eco.MaxCostUSDPerTurn != 2.5 ||
		eco.GoalMaxIterations != 12 || eco.LoopDefaultMaxIters != 8 || eco.PermissionTimeoutSec != 120 ||
		eco.SubagentModel != "anthropic/claude-sonnet" || eco.CompactionThreshold != 0.82 {
		t.Fatalf("unexpected EcosystemSnapshot prefs: %+v", eco)
	}

	// 4. UpsertProvider preserves full RemoteModelInfo metadata & provider defaults.
	_, err = svc.WorkbenchUpsertProvider(ctx, appport.ProviderUpsertRequest{
		ID:              "custom",
		Kind:            "openai-chat",
		BaseURL:         "https://example.invalid/v1",
		ContextWindow:   128000,
		MaxOutputTokens: 8192,
		Models: []appport.RemoteModelInfo{
			{ID: "m1", Name: "Model One", ContextWindow: 200000, MaxOutputTokens: 32768},
		},
	})
	if err != nil {
		t.Fatalf("WorkbenchUpsertProvider: %v", err)
	}
	prov := mgr.Kernel().Config().NativeAgent.Providers["custom"]
	if prov.ContextWindow != 128000 || prov.MaxOutputTokens != 8192 || len(prov.Models) != 1 || prov.Models[0].MaxOutputTokens != 32768 {
		t.Fatalf("provider/model metadata not preserved: %+v", prov)
	}
}
