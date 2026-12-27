package server

import (
	"context"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/config"
	"dodo/internal/core"
)

func TestMCPExplicitSourceCannotFallBackToGlobal(t *testing.T) {
	var cfg config.Config
	cfg.NativeAgent.MCPServers = map[string]config.MCPServerConfig{"demo": {Command: "demo"}}
	s := &WorkbenchDomainService{}
	if entry, ok := s.resolveMCPEntryForSecrets(context.Background(), cfg, "", "demo", "project"); ok {
		t.Fatalf("missing project entry resolved to %s", entry.Source)
	}
}

func TestMCPRebindRejectsMultiplePriorTargets(t *testing.T) {
	cfg := config.Default()
	cfg.FilePath = ""
	entry := config.DiscoveredMCPServer{ID: "demo", Source: "global", Config: config.MCPServerConfig{Transport: "http"}}
	for _, v := range []string{"a", "b"} {
		entry.Config.URL = "https://" + v + ".example"
		cfg.AgentMCPSecrets = config.SetBoundMCPSecret(cfg.AgentMCPSecrets, entry, "shared", v)
		cfg.AgentMCPSecrets = config.SetBoundMCPSecret(cfg.AgentMCPSecrets, entry, v, v)
	}
	entry.Config.URL = "https://c.example"
	cfg.NativeAgent.MCPServers = map[string]config.MCPServerConfig{"demo": entry.Config}
	wm := core.NewWorkspaceManager(core.ManagerOptions{Root: t.TempDir(), Config: cfg, SkipTermPTY: true})
	defer wm.Close()
	s := NewWorkbenchDomainService(wm)

	next := cfg
	_, err := s.mutateEcosystemExtended(context.Background(), "rebind_mcp_secrets", appport.EcosystemMutationRequest{Key: "demo", Tertiary: "global"}, cfg, &next)
	if !appport.IsCode(err, appport.CodeConflict) {
		t.Fatalf("expected ambiguous target conflict, got %v", err)
	}
	if len(next.AgentMCPSecrets) != 2 {
		t.Fatalf("historical records changed")
	}
	if bound, _ := config.ResolveBoundMCPSecrets(entry, next.AgentMCPSecrets); len(bound) != 0 {
		t.Fatal("mixed secrets were bound to a third target")
	}
}

func TestMCPSecretMutationRejectsStaleBinding(t *testing.T) {
	cfg := config.Default()
	cfg.FilePath = ""
	entry := config.DiscoveredMCPServer{ID: "demo", Source: "global", Config: config.MCPServerConfig{Transport: "http", URL: "https://old.example"}}
	prior := config.MCPSecretBindingKey(entry)
	entry.Config.URL = "https://new.example"
	cfg.NativeAgent.MCPServers = map[string]config.MCPServerConfig{"demo": entry.Config}
	wm := core.NewWorkspaceManager(core.ManagerOptions{Root: t.TempDir(), Config: cfg, SkipTermPTY: true})
	defer wm.Close()
	s := NewWorkbenchDomainService(wm)
	for _, op := range []string{"set_mcp_secret", "delete_mcp_secret", "clear_mcp_secrets", "rebind_mcp_secrets"} {
		next := cfg
		err := s.mutateMCP(context.Background(), op, appport.EcosystemMutationRequest{Key: "demo", Tertiary: "global", ExpectedMCPBinding: prior, Secondary: "key", Value: "test"}, cfg, &next)
		if !appport.IsCode(err, appport.CodeConflict) {
			t.Errorf("%s: expected target conflict, got %v", op, err)
		}
	}
}
