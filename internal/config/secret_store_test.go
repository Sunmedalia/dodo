package config

import (
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
)

func TestConcurrentSaveAgentSecretsAndMCPSecretsNoWipe(t *testing.T) {
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	entry := DiscoveredMCPServer{
		ID:     "docs",
		Source: "global",
		Config: MCPServerConfig{Transport: "http", URL: "https://mcp.example.com"},
	}
	mcpMap := SetBoundMCPSecret(nil, entry, "Authorization", "Bearer tok-1")
	if err := SaveAllAgentSecrets(cfgPath, AgentSecretsBundle{
		Providers:  map[string]string{"openai": "sk-init"},
		MCPSecrets: mcpMap,
	}); err != nil {
		t.Fatal(err)
	}

	var wg sync.WaitGroup
	for i := 0; i < 16; i++ {
		wg.Add(2)
		go func() {
			defer wg.Done()
			if err := SaveAgentSecrets(cfgPath, map[string]string{"openai": "sk-updated", "anthropic": "sk-ant"}); err != nil {
				t.Errorf("SaveAgentSecrets: %v", err)
			}
		}()
		go func() {
			defer wg.Done()
			next := SetBoundMCPSecret(nil, entry, "Authorization", "Bearer tok-updated")
			if err := SaveAgentMCPSecrets(cfgPath, next); err != nil {
				t.Errorf("SaveAgentMCPSecrets: %v", err)
			}
		}()
	}
	wg.Wait()

	bundle, err := LoadAllAgentSecrets(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if bundle.Providers["openai"] != "sk-updated" || bundle.Providers["anthropic"] != "sk-ant" {
		t.Fatalf("provider secrets lost during concurrent save: %+v", bundle.Providers)
	}
	resolved, rebind := ResolveBoundMCPSecrets(entry, bundle.MCPSecrets)
	if rebind || resolved["Authorization"] != "Bearer tok-updated" {
		t.Fatalf("MCP secrets lost during concurrent save: resolved=%v rebind=%v", resolved, rebind)
	}
}

func TestSecretsEmptyPathRejectedAndPermissionAudit(t *testing.T) {
	if err := SaveAllAgentSecrets("", AgentSecretsBundle{}); err == nil {
		t.Fatal("expected empty configPath rejected")
	}
	if err := SaveAgentSecrets("", map[string]string{"openai": "sk-1"}); err == nil {
		t.Fatal("expected empty configPath rejected")
	}
	if err := SaveAgentMCPSecrets("", nil); err == nil {
		t.Fatal("expected empty configPath rejected")
	}

	if runtime.GOOS == "windows" {
		return
	}
	dir := t.TempDir()
	cfgPath := filepath.Join(dir, "config.json")
	if err := SaveAgentSecrets(cfgPath, map[string]string{"openai": "sk-perm-test"}); err != nil {
		t.Fatal(err)
	}
	secPath := AgentSecretsPath(cfgPath)
	if err := os.Chmod(secPath, 0o644); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	foundWarn := false
	for _, w := range cfg.LoadWarnings {
		if strings.Contains(w, "insecure permissions 0644") {
			foundWarn = true
		}
	}
	if !foundWarn {
		t.Fatalf("expected 0600 permission warning on 0644 secrets file, got warnings=%v", cfg.LoadWarnings)
	}
	if err := FixAgentSecretsPermissions(cfgPath); err != nil {
		t.Fatal(err)
	}
	if warn, bad := CheckAgentSecretsPermissions(cfgPath); bad {
		t.Fatalf("expected warning cleared after FixAgentSecretsPermissions, got: %s", warn)
	}
}

func TestMigrateSecretStoreRoundTrip(t *testing.T) {
	dir := t.TempDir()
	srcPath := filepath.Join(dir, "src.json")
	dstPath := filepath.Join(dir, "dst.json")
	src := &FileSecretStore{ConfigPath: srcPath}
	dst := &FileSecretStore{ConfigPath: dstPath}

	entry := DiscoveredMCPServer{
		ID:     "srv",
		Source: "global",
		Config: MCPServerConfig{Transport: "http", URL: "https://example.com/mcp"},
	}
	if err := src.SaveAll(AgentSecretsBundle{
		Providers:  map[string]string{"openai": "sk-mig"},
		MCPSecrets: SetBoundMCPSecret(nil, entry, "token", "abc12345"),
	}); err != nil {
		t.Fatal(err)
	}

	np, nm, err := MigrateSecretStore(src, dst)
	if err != nil || np != 1 || nm != 1 {
		t.Fatalf("MigrateSecretStore = (%d, %d, %v)", np, nm, err)
	}
	gotDst, _, err := dst.Load()
	if err != nil || gotDst.Providers["openai"] != "sk-mig" || len(gotDst.MCPSecrets) != 1 {
		t.Fatalf("dst load mismatch: %+v err=%v", gotDst, err)
	}
	gotSrc, _, err := src.Load()
	if err != nil || len(gotSrc.Providers) != 0 || len(gotSrc.MCPSecrets) != 0 {
		t.Fatalf("src should be cleared after verified migration: %+v err=%v", gotSrc, err)
	}
}
