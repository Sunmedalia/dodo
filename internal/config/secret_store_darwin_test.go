//go:build darwin

package config

import (
	"fmt"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func TestDarwinKeychainCacheInvalidatesAcrossProcesses(t *testing.T) {
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	svc, acct := keychainNamespace(cfgPath)

	var backendMu sync.Mutex
	var storedHex string
	var readCalls atomic.Int32

	execFn := func(stdin string, args ...string) (string, error) {
		backendMu.Lock()
		defer backendMu.Unlock()
		if len(args) >= 1 && args[0] == "find-generic-password" {
			readCalls.Add(1)
			if storedHex == "" {
				return "", fmt.Errorf("The specified item could not be found in the keychain")
			}
			return storedHex, nil
		}
		if len(args) >= 1 && args[0] == "delete-generic-password" {
			storedHex = ""
			return "", nil
		}
		if len(args) == 1 && args[0] == "-i" {
			idx := strings.Index(stdin, "-X ")
			if idx < 0 {
				return "", fmt.Errorf("missing -X payload")
			}
			storedHex = strings.TrimSpace(stdin[idx+3:])
			return "", nil
		}
		return "", fmt.Errorf("unexpected security args: %v", args)
	}

	// Two independent stores with separate in-process caches sharing configPath + backend.
	storeA := &darwinKeychainStore{
		configPath:     cfgPath,
		service:        svc,
		account:        acct,
		execFn:         execFn,
		useCacheInTest: true,
		cache:          map[string]darwinKeychainCacheEntry{},
	}
	storeB := &darwinKeychainStore{
		configPath:     cfgPath,
		service:        svc,
		account:        acct,
		execFn:         execFn,
		useCacheInTest: true,
		cache:          map[string]darwinKeychainCacheEntry{},
	}

	if err := storeA.SaveAll(AgentSecretsBundle{Providers: map[string]string{"openai": "sk-v1"}}); err != nil {
		t.Fatal(err)
	}
	readsBefore := readCalls.Load()
	b, _, err := storeA.Load()
	if err != nil || b.Providers["openai"] != "sk-v1" {
		t.Fatalf("storeA initial Load = (%+v, %v)", b, err)
	}
	if got := readCalls.Load(); got != readsBefore {
		t.Fatalf("expected storeA cache hit after SaveAll, reads went %d -> %d", readsBefore, got)
	}

	// storeB rotates secret via SaveAll (simulating another process).
	if err := storeB.SaveAll(AgentSecretsBundle{Providers: map[string]string{"openai": "sk-v2"}}); err != nil {
		t.Fatal(err)
	}
	readsBefore = readCalls.Load()
	b, _, err = storeA.Load()
	if err != nil || b.Providers["openai"] != "sk-v2" {
		t.Fatalf("storeA served stale secret after storeB SaveAll: (%+v, %v)", b, err)
	}
	if got := readCalls.Load(); got != readsBefore+1 {
		t.Fatalf("expected 1 keychain read on cross-process invalidation, got %d -> %d", readsBefore, got)
	}

	// Repeat load hits cache again.
	readsBefore = readCalls.Load()
	b, _, err = storeA.Load()
	if err != nil || b.Providers["openai"] != "sk-v2" {
		t.Fatalf("storeA cached Load = (%+v, %v)", b, err)
	}
	if got := readCalls.Load(); got != readsBefore {
		t.Fatalf("expected storeA cache hit on unchanged gen, reads went %d -> %d", readsBefore, got)
	}

	// storeB updates via SaveProviders.
	if err := storeB.SaveProviders(map[string]string{"openai": "sk-v3"}); err != nil {
		t.Fatal(err)
	}
	b, _, err = storeA.Load()
	if err != nil || b.Providers["openai"] != "sk-v3" {
		t.Fatalf("storeA served stale secret after storeB SaveProviders: (%+v, %v)", b, err)
	}

	// storeB updates via SaveMCPSecrets.
	entry := DiscoveredMCPServer{
		ID:     "docs",
		Source: "global",
		Config: MCPServerConfig{Transport: "http", URL: "https://mcp.example.test"},
	}
	if err := storeB.SaveMCPSecrets(SetBoundMCPSecret(nil, entry, "Authorization", "Bearer tok-v4")); err != nil {
		t.Fatal(err)
	}
	b, _, err = storeA.Load()
	if err != nil || b.Providers["openai"] != "sk-v3" {
		t.Fatalf("storeA Load after storeB SaveMCPSecrets = (%+v, %v)", b, err)
	}
	resolved, rebind := ResolveBoundMCPSecrets(entry, b.MCPSecrets)
	if rebind || resolved["Authorization"] != "Bearer tok-v4" {
		t.Fatalf("storeA missed storeB MCP secret rotation: resolved=%+v rebind=%v", resolved, rebind)
	}
}
