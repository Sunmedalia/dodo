//go:build windows

package config

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"

	"dodo/internal/filelock"
)

var winKeychainMu sync.Mutex

// windowsDPAPIStore encrypts the secrets bundle with Windows CurrentUser DPAPI
// via PowerShell over stdin/stdout (zero CGO, zero secrets in argv).
type windowsDPAPIStore struct {
	configPath string
	dpapiPath  string
}

func checkKeychainAvailable() (bool, string) {
	path, err := exec.LookPath("powershell")
	if err != nil {
		return false, "powershell not found for Windows DPAPI"
	}
	return true, "Windows DPAPI (" + path + ")"
}

func newKeychainSecretStore(configPath string) (SecretStore, error) {
	if _, err := exec.LookPath("powershell"); err != nil {
		return nil, fmt.Errorf("powershell not found: %w", err)
	}
	return &windowsDPAPIStore{
		configPath: configPath,
		dpapiPath:  configPath + ".agent-secrets.dpapi",
	}, nil
}

func (w *windowsDPAPIStore) BackendName() string { return "keychain" }

func (w *windowsDPAPIStore) Load() (AgentSecretsBundle, []string, error) {
	winKeychainMu.Lock()
	defer winKeychainMu.Unlock()
	b, err := w.loadLocked()
	return b, nil, err
}

func (w *windowsDPAPIStore) loadLocked() (AgentSecretsBundle, error) {
	target := filelock.ResolveTarget(w.dpapiPath)
	raw, err := os.ReadFile(target)
	if os.IsNotExist(err) {
		return AgentSecretsBundle{}, nil
	}
	if err != nil {
		return AgentSecretsBundle{}, err
	}
	script := `Add-Type -AssemblyName System.Security; $b=[Convert]::FromBase64String([Console]::In.ReadToEnd().Trim()); $p=[Security.Cryptography.ProtectedData]::Unprotect($b,$null,[Security.Cryptography.DataProtectionScope]::CurrentUser); [Console]::Out.Write([Text.Encoding]::UTF8.GetString($p))`
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Stdin = bytes.NewReader(raw)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return AgentSecretsBundle{}, fmt.Errorf("DPAPI decrypt: %s (%w)", strings.TrimSpace(stderr.String()), err)
	}
	return decodeAgentSecretsJSON(stdout.Bytes())
}

func (w *windowsDPAPIStore) saveAllLocked(bundle AgentSecretsBundle) error {
	target := filelock.ResolveTarget(w.dpapiPath)
	unlock, err := filelock.Acquire(target)
	if err != nil {
		return err
	}
	defer unlock()
	if len(bundle.Providers) == 0 && len(bundle.MCPSecrets) == 0 {
		_ = os.Remove(target)
		return nil
	}
	encoded, err := json.Marshal(bundle)
	if err != nil {
		return err
	}
	script := `Add-Type -AssemblyName System.Security; $raw=[Convert]::FromBase64String([Console]::In.ReadToEnd().Trim()); $enc=[Security.Cryptography.ProtectedData]::Protect($raw,$null,[Security.Cryptography.DataProtectionScope]::CurrentUser); [Console]::Out.Write([Convert]::ToBase64String($enc))`
	cmd := exec.Command("powershell", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Stdin = strings.NewReader(base64.StdEncoding.EncodeToString(encoded))
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("DPAPI encrypt: %s (%w)", strings.TrimSpace(stderr.String()), err)
	}
	return writeFileAtomicLocked(target, append(bytes.TrimSpace(stdout.Bytes()), '\n'), 0o600)
}

func (w *windowsDPAPIStore) SaveAll(bundle AgentSecretsBundle) error {
	cp, err := cleanProviderSecrets(bundle.Providers)
	if err != nil {
		return err
	}
	cm, err := cleanBoundMCPSecrets(bundle.MCPSecrets)
	if err != nil {
		return err
	}
	winKeychainMu.Lock()
	defer winKeychainMu.Unlock()
	return w.saveAllLocked(AgentSecretsBundle{Providers: cp, MCPSecrets: cm})
}

func (w *windowsDPAPIStore) SaveProviders(providers map[string]string) error {
	cp, err := cleanProviderSecrets(providers)
	if err != nil {
		return err
	}
	winKeychainMu.Lock()
	defer winKeychainMu.Unlock()
	existing, err := w.loadLocked()
	if err != nil {
		return err
	}
	existing.Providers = cp
	return w.saveAllLocked(existing)
}

func (w *windowsDPAPIStore) SaveMCPSecrets(mcpSecrets map[string]BoundMCPSecret) error {
	cm, err := cleanBoundMCPSecrets(mcpSecrets)
	if err != nil {
		return err
	}
	winKeychainMu.Lock()
	defer winKeychainMu.Unlock()
	existing, err := w.loadLocked()
	if err != nil {
		return err
	}
	existing.MCPSecrets = cm
	return w.saveAllLocked(existing)
}
