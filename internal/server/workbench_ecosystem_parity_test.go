package server

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core"
)

func TestWorkbenchEcosystemParityFixesMCPSecretsSubagentSkillsAndHooks(t *testing.T) {
	ctx := context.Background()
	parentDir := t.TempDir()
	wsDir := filepath.Join(parentDir, "repo")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.json")

	// Create a user-global skill under <cfgDir>/skills/my-global-skill/SKILL.md.
	skillDir := filepath.Join(cfgDir, "skills", "my-global-skill")
	if err := os.MkdirAll(skillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(skillDir, "SKILL.md"), []byte("---\nname: My Global Skill\ndescription: user scoped skill\n---\nInstructions.\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := config.Default()
	cfg.FilePath = cfgPath
	cfg.TrustedFolders = []string{parentDir}
	cfg.NativeAgent.MCPServers = map[string]config.MCPServerConfig{
		"gh": {Transport: "http", URL: "https://mcp.example.com/v1"},
	}

	wm := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        wsDir,
		Config:      cfg,
		DaemonID:    "daemon-parity-1",
		SkipTermPTY: true,
	})
	t.Cleanup(func() { wm.Close() })

	svc := NewWorkbenchDomainService(wm)

	// 1. InspectEcosystem discovers <cfgDir>/skills, reports DaemonActive and inherited parent trust.
	eco, err := svc.WorkbenchInspectEcosystem(ctx)
	if err != nil {
		t.Fatalf("WorkbenchInspectEcosystem: %v", err)
	}
	if !eco.DaemonActive {
		t.Fatalf("expected DaemonActive=true")
	}
	if eco.WorkspaceTrustDirect || eco.WorkspaceTrustParent != parentDir {
		t.Fatalf("expected inherited trust parent=%q direct=false, got direct=%v parent=%q", parentDir, eco.WorkspaceTrustDirect, eco.WorkspaceTrustParent)
	}
	foundGlobalSkill := false
	var skillID string
	for _, sk := range eco.Skills {
		if sk.Name == "My Global Skill" {
			foundGlobalSkill = true
			skillID = sk.ID
		}
	}
	if !foundGlobalSkill || skillID == "" {
		t.Fatalf("expected user-global skill discovered from ConfigDir with non-empty ID, got %+v", eco.Skills)
	}

	// Toggling skill by ID disables & re-enables cleanly.
	eco, err = svc.WorkbenchMutateEcosystem(ctx, appport.EcosystemMutationRequest{Op: "toggle_skill", Key: skillID})
	if err != nil {
		t.Fatalf("toggle_skill disable: %v", err)
	}
	if len(wm.Kernel().Config().NativeAgent.Skills.Disabled) != 1 {
		t.Fatalf("expected 1 disabled skill, got %+v", wm.Kernel().Config().NativeAgent.Skills.Disabled)
	}
	eco, err = svc.WorkbenchMutateEcosystem(ctx, appport.EcosystemMutationRequest{Op: "toggle_skill", Key: "My Global Skill"})
	if err != nil {
		t.Fatalf("toggle_skill re-enable by Name: %v", err)
	}
	if len(wm.Kernel().Config().NativeAgent.Skills.Disabled) != 0 {
		t.Fatalf("expected re-enabling by Name to clear disabled ID, got %+v", wm.Kernel().Config().NativeAgent.Skills.Disabled)
	}

	// 2. Bound MCP secrets: set, detect rebind on URL change, rebind, delete key, cascade cleanup on delete_mcp.
	eco, err = svc.WorkbenchMutateEcosystem(ctx, appport.EcosystemMutationRequest{
		Op:        "set_mcp_secret",
		Key:       "gh",
		Secondary: "Authorization",
		Value:     "Bearer secret-123",
		Tertiary:  "global",
	})
	if err != nil {
		t.Fatalf("set_mcp_secret: %v", err)
	}
	if len(eco.MCPServers) != 1 || len(eco.MCPServers[0].BoundSecretKeys) != 1 || eco.MCPServers[0].BoundSecretKeys[0] != "Authorization" {
		t.Fatalf("expected bound secret key Authorization, got %+v", eco.MCPServers)
	}

	// Change URL -> SecretRebindRequired becomes true.
	eco, err = svc.WorkbenchMutateEcosystem(ctx, appport.EcosystemMutationRequest{
		Op:        "upsert_mcp",
		Key:       "gh",
		Secondary: "http",
		Value:     "https://mcp.example.com/v2",
	})
	if err != nil {
		t.Fatalf("upsert_mcp v2: %v", err)
	}
	if !eco.MCPServers[0].SecretRebindRequired {
		t.Fatalf("expected SecretRebindRequired=true after URL change, got %+v", eco.MCPServers[0])
	}

	// Rebind secrets to v2 target.
	eco, err = svc.WorkbenchMutateEcosystem(ctx, appport.EcosystemMutationRequest{
		Op:       "rebind_mcp_secrets",
		Key:      "gh",
		Tertiary: "global",
	})
	if err != nil {
		t.Fatalf("rebind_mcp_secrets: %v", err)
	}
	if eco.MCPServers[0].SecretRebindRequired || len(eco.MCPServers[0].BoundSecretKeys) != 1 {
		t.Fatalf("expected bound secrets restored after rebind, got %+v", eco.MCPServers[0])
	}

	// Delete MCP cascades cleanup of bound MCP secrets.
	_, err = svc.WorkbenchMutateEcosystem(ctx, appport.EcosystemMutationRequest{Op: "delete_mcp", Key: "gh"})
	if err != nil {
		t.Fatalf("delete_mcp: %v", err)
	}
	if len(wm.Kernel().Config().AgentMCPSecrets) != 0 {
		t.Fatalf("expected delete_mcp to clean up bound MCP secrets, got %+v", wm.Kernel().Config().AgentMCPSecrets)
	}

	// 3. Subagent provider/model split & clear + reset_agent_pref + compaction_threshold percent/reset.
	eco, err = svc.WorkbenchMutateEcosystem(ctx, appport.EcosystemMutationRequest{
		Op:    "set_agent_pref",
		Key:   "subagent_model",
		Value: "anthropic/claude-haiku-4",
	})
	if err != nil {
		t.Fatalf("set subagent_model: %v", err)
	}
	na := wm.Kernel().Config().NativeAgent
	if na.SubagentProvider != "anthropic" || na.SubagentModel != "claude-haiku-4" || eco.SubagentModel != "anthropic/claude-haiku-4" {
		t.Fatalf("expected split subagent provider/model, got prov=%q mod=%q eco=%q", na.SubagentProvider, na.SubagentModel, eco.SubagentModel)
	}
	eco, err = svc.WorkbenchMutateEcosystem(ctx, appport.EcosystemMutationRequest{
		Op:  "reset_agent_pref",
		Key: "subagent_model",
	})
	if err != nil {
		t.Fatalf("reset_agent_pref subagent_model: %v", err)
	}
	if wm.Kernel().Config().NativeAgent.SubagentProvider != "" || wm.Kernel().Config().NativeAgent.SubagentModel != "" || eco.SubagentModel != "" {
		t.Fatalf("expected reset_agent_pref to clear both SubagentProvider and SubagentModel")
	}

	// Compaction threshold accepts percentage & blank reset.
	eco, err = svc.WorkbenchMutateEcosystem(ctx, appport.EcosystemMutationRequest{
		Op:    "set_agent_pref",
		Key:   "compaction_threshold",
		Value: "85%",
	})
	if err != nil || eco.CompactionThreshold != 0.85 {
		t.Fatalf("expected 85%% -> 0.85, got eco=%v err=%v", eco.CompactionThreshold, err)
	}
	eco, err = svc.WorkbenchMutateEcosystem(ctx, appport.EcosystemMutationRequest{
		Op:    "set_agent_pref",
		Key:   "compaction_threshold",
		Value: "",
	})
	if err != nil || eco.CompactionThreshold != 0 {
		t.Fatalf("expected blank compaction_threshold to reset to 0, got eco=%v err=%v", eco.CompactionThreshold, err)
	}

	// 4. Lifecycle hooks: "*" normalized to "", invalid timeout rejected.
	eco, err = svc.WorkbenchMutateEcosystem(ctx, appport.EcosystemMutationRequest{
		Op:        "add_hook",
		Key:       "PostEdit",
		Secondary: "*",
		Value:     "gofmt",
		Args:      []string{"-w", "."},
	})
	if err != nil || len(eco.Hooks) != 1 || eco.Hooks[0].MatchTool != "" {
		t.Fatalf("expected '*' matcher normalized to empty, got hooks=%+v err=%v", eco.Hooks, err)
	}
	if _, err := svc.WorkbenchMutateEcosystem(ctx, appport.EcosystemMutationRequest{
		Op:       "update_hook",
		Index:    0,
		Key:      "PostEdit",
		Value:    "gofmt",
		Tertiary: "999",
	}); err == nil {
		t.Fatalf("expected update_hook with timeout=999 to return validation error")
	}
}

func TestWorkbenchUpdateConfigPreservesParentTrustedFolders(t *testing.T) {
	ctx := context.Background()
	parentDir := t.TempDir()
	wsDir := filepath.Join(parentDir, "repo")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	cfgDir := t.TempDir()
	cfgPath := filepath.Join(cfgDir, "config.json")

	// Case 1: Both parent and direct entries exist -> toggling OFF removes ONLY direct entry, preserving parent.
	cfg := config.Default()
	cfg.FilePath = cfgPath
	cfg.TrustedFolders = []string{parentDir, wsDir}
	wm := core.NewWorkspaceManager(core.ManagerOptions{
		Root:        wsDir,
		Config:      cfg,
		DaemonID:    "daemon-trust-1",
		SkipTermPTY: true,
	})
	t.Cleanup(func() { wm.Close() })
	svc := NewWorkbenchDomainService(wm)

	snap, err := svc.WorkbenchGetConfig(ctx)
	if err != nil {
		t.Fatalf("WorkbenchGetConfig: %v", err)
	}
	if !snap.WorkspaceTrusted || !snap.WorkspaceTrustDirect {
		t.Fatalf("expected direct trust when wsDir is listed, got trusted=%v direct=%v parent=%q", snap.WorkspaceTrusted, snap.WorkspaceTrustDirect, snap.WorkspaceTrustParent)
	}

	off := false
	snap, err = svc.WorkbenchUpdateConfig(ctx, appport.ConfigUpdateRequest{
		TrustWorkspace: &off,
		Persist:        true,
	})
	if err != nil {
		t.Fatalf("WorkbenchUpdateConfig (parent+direct toggle-off): %v", err)
	}
	if !snap.WorkspaceTrusted || snap.WorkspaceTrustDirect || snap.WorkspaceTrustParent != parentDir {
		t.Fatalf("expected direct removed and parent preserved, got trusted=%v direct=%v parent=%q folders=%v",
			snap.WorkspaceTrusted, snap.WorkspaceTrustDirect, snap.WorkspaceTrustParent, snap.TrustedFolders)
	}
	if len(snap.TrustedFolders) != 1 || snap.TrustedFolders[0] != parentDir {
		t.Fatalf("expected TrustedFolders=[%q], got %v", parentDir, snap.TrustedFolders)
	}

	// Case 2: Now inherited-only -> toggling OFF returns CodeInvalidArgument and leaves parent untouched.
	if _, err := svc.WorkbenchUpdateConfig(ctx, appport.ConfigUpdateRequest{
		TrustWorkspace: &off,
		Persist:        true,
	}); !appport.IsCode(err, appport.CodeInvalidArgument) {
		t.Fatalf("expected CodeInvalidArgument for inherited-only toggle-off, got %v", err)
	}
	after, err := svc.WorkbenchGetConfig(ctx)
	if err != nil {
		t.Fatalf("WorkbenchGetConfig after rejected toggle-off: %v", err)
	}
	if len(after.TrustedFolders) != 1 || after.TrustedFolders[0] != parentDir {
		t.Fatalf("parent trusted folder must remain untouched, got %v", after.TrustedFolders)
	}
}
