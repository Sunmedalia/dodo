package server_test

import (
	"testing"

	externalbackend "dodo/internal/agentbackend/external"
	"dodo/internal/config"
	"dodo/internal/core"
)

func TestWorkspaceManagerExternalCLIBackends(t *testing.T) {
	mgr := core.NewWorkspaceManager(core.ManagerOptions{
		Root:                  t.TempDir(),
		Config:                config.Default(),
		ExternalAgentBackends: externalbackend.DefaultBackends(),
		SkipTermPTY:           true,
	})
	defer mgr.Close()

	codexBackend := mgr.ExternalAgentFor("codex")
	if codexBackend == nil {
		t.Fatal("expected codex external backend registered on manager")
	}
	caps := codexBackend.Capabilities()
	if caps.Kind != "external_cli" || caps.Name != "codex" || !caps.SupportsResume {
		t.Fatalf("unexpected codex capabilities from manager: %+v", caps)
	}
	claudeBackend := mgr.ExternalAgentFor("claude")
	if claudeBackend == nil {
		t.Fatal("expected claude external backend registered on manager")
	}
	claudeCaps := claudeBackend.Capabilities()
	if claudeCaps.Kind != "external_cli" || claudeCaps.Name != "claude" || !claudeCaps.SupportsApproval {
		t.Fatalf("unexpected claude capabilities from manager: %+v", claudeCaps)
	}
}
