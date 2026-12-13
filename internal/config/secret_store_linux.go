//go:build linux

package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os/exec"
	"strings"
	"sync"
)

var linuxKeychainMu sync.Mutex

// linuxKeychainStore uses libsecret's `secret-tool` CLI without CGO.
// Payloads are passed exclusively via stdin so secrets never appear in argv.
type linuxKeychainStore struct {
	configPath string
	service    string
	account    string
}

func checkKeychainAvailable() (bool, string) {
	path, err := exec.LookPath("secret-tool")
	if err != nil {
		return false, "secret-tool not installed (libsecret)"
	}
	return true, "Linux Secret Service (" + path + ")"
}

func newKeychainSecretStore(configPath string) (SecretStore, error) {
	if _, err := exec.LookPath("secret-tool"); err != nil {
		return nil, fmt.Errorf("secret-tool not found: %w", err)
	}
	svc, acct := keychainNamespace(configPath)
	return &linuxKeychainStore{
		configPath: configPath,
		service:    svc,
		account:    acct,
	}, nil
}

func (k *linuxKeychainStore) BackendName() string { return "keychain" }

func (k *linuxKeychainStore) Load() (AgentSecretsBundle, []string, error) {
	linuxKeychainMu.Lock()
	defer linuxKeychainMu.Unlock()
	b, err := k.loadLocked()
	return b, nil, err
}

func (k *linuxKeychainStore) loadLocked() (AgentSecretsBundle, error) {
	cmd := exec.Command("secret-tool", "lookup", "service", k.service, "account", k.account)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		if stdout.Len() == 0 {
			return AgentSecretsBundle{}, nil
		}
		return AgentSecretsBundle{}, fmt.Errorf("secret-tool lookup: %w", err)
	}
	return decodeAgentSecretsJSON(stdout.Bytes())
}

func (k *linuxKeychainStore) saveAllLocked(bundle AgentSecretsBundle) error {
	if len(bundle.Providers) == 0 && len(bundle.MCPSecrets) == 0 {
		_ = exec.Command("secret-tool", "clear", "service", k.service, "account", k.account).Run()
		return nil
	}
	encoded, err := json.Marshal(bundle)
	if err != nil {
		return err
	}
	cmd := exec.Command("secret-tool", "store", "--label=Dodo Agent Secrets", "service", k.service, "account", k.account)
	cmd.Stdin = bytes.NewReader(encoded)
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("secret-tool store: %s (%w)", strings.TrimSpace(string(out)), err)
	}
	return nil
}

func (k *linuxKeychainStore) SaveAll(bundle AgentSecretsBundle) error {
	cleanedProviders, err := cleanProviderSecrets(bundle.Providers)
	if err != nil {
		return err
	}
	cleanedMCP, err := cleanBoundMCPSecrets(bundle.MCPSecrets)
	if err != nil {
		return err
	}
	linuxKeychainMu.Lock()
	defer linuxKeychainMu.Unlock()
	return k.saveAllLocked(AgentSecretsBundle{Providers: cleanedProviders, MCPSecrets: cleanedMCP})
}

func (k *linuxKeychainStore) SaveProviders(providers map[string]string) error {
	cleaned, err := cleanProviderSecrets(providers)
	if err != nil {
		return err
	}
	linuxKeychainMu.Lock()
	defer linuxKeychainMu.Unlock()
	existing, err := k.loadLocked()
	if err != nil {
		return err
	}
	existing.Providers = cleaned
	return k.saveAllLocked(existing)
}

func (k *linuxKeychainStore) SaveMCPSecrets(mcpSecrets map[string]BoundMCPSecret) error {
	cleaned, err := cleanBoundMCPSecrets(mcpSecrets)
	if err != nil {
		return err
	}
	linuxKeychainMu.Lock()
	defer linuxKeychainMu.Unlock()
	existing, err := k.loadLocked()
	if err != nil {
		return err
	}
	existing.MCPSecrets = cleaned
	return k.saveAllLocked(existing)
}
