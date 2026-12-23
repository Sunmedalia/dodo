//go:build darwin

package config

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

type keychainGenSnapshot struct {
	exists  bool
	token   string
	info    os.FileInfo
	size    int64
	modNano int64
}

type darwinKeychainCacheEntry struct {
	bundle AgentSecretsBundle
	at     time.Time
	gen    keychainGenSnapshot
}

var (
	darwinKeychainMu    sync.Mutex
	darwinKeychainCache = map[string]darwinKeychainCacheEntry{}
)

func invalidateKeychainSecretCache() {
	darwinKeychainMu.Lock()
	clear(darwinKeychainCache)
	darwinKeychainMu.Unlock()
}

func keychainGenPath(configPath string) string {
	p := strings.TrimSpace(configPath)
	if p == "" {
		return ""
	}
	return AgentSecretsPath(p) + ".keychain.gen"
}

func readKeychainGen(genPath string) (keychainGenSnapshot, error) {
	if genPath == "" {
		return keychainGenSnapshot{}, nil
	}
	info, err := os.Stat(genPath)
	if os.IsNotExist(err) {
		return keychainGenSnapshot{exists: false}, nil
	}
	if err != nil {
		return keychainGenSnapshot{}, err
	}
	data, err := os.ReadFile(genPath)
	if err != nil {
		if os.IsNotExist(err) {
			return keychainGenSnapshot{exists: false}, nil
		}
		return keychainGenSnapshot{}, err
	}
	return keychainGenSnapshot{
		exists:  true,
		token:   strings.TrimSpace(string(data)),
		info:    info,
		size:    info.Size(),
		modNano: info.ModTime().UnixNano(),
	}, nil
}

func sameKeychainGen(a, b keychainGenSnapshot) bool {
	if !a.exists && !b.exists {
		return true
	}
	if a.exists != b.exists {
		return false
	}
	return a.token == b.token &&
		a.size == b.size &&
		a.modNano == b.modNano &&
		a.info != nil &&
		b.info != nil &&
		os.SameFile(a.info, b.info)
}

func bumpKeychainGenLocked(genPath string) (keychainGenSnapshot, error) {
	if genPath == "" {
		return keychainGenSnapshot{}, nil
	}
	var raw [16]byte
	var token string
	if _, err := rand.Read(raw[:]); err == nil {
		token = hex.EncodeToString(raw[:])
	} else {
		token = fmt.Sprintf("%d-%d", os.Getpid(), time.Now().UnixNano())
	}
	dir := filepath.Dir(genPath)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return keychainGenSnapshot{}, err
	}
	tmp, err := os.CreateTemp(dir, ".dodo-kcgen-*")
	if err != nil {
		return keychainGenSnapshot{}, err
	}
	tmpName := tmp.Name()
	if _, err := tmp.WriteString(token + "\n"); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return keychainGenSnapshot{}, err
	}
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
		return keychainGenSnapshot{}, err
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return keychainGenSnapshot{}, err
	}
	if err := os.Rename(tmpName, genPath); err != nil {
		_ = os.Remove(tmpName)
		return keychainGenSnapshot{}, err
	}
	return readKeychainGen(genPath)
}

// darwinKeychainStore uses macOS /usr/bin/security without CGO.
// Writes feed commands over `security -i` stdin using -X hex payload so secrets
// NEVER appear in process command-line arguments (`ps`).
type darwinKeychainStore struct {
	configPath     string
	service        string
	account        string
	execFn         func(stdin string, args ...string) (string, error)
	useCacheInTest bool
	cache          map[string]darwinKeychainCacheEntry
}

func (k *darwinKeychainStore) cacheEnabled() bool {
	return (k.execFn == nil || k.useCacheInTest) && keychainGenPath(k.configPath) != ""
}

func (k *darwinKeychainStore) cacheMap() map[string]darwinKeychainCacheEntry {
	if k.cache != nil {
		return k.cache
	}
	return darwinKeychainCache
}

func checkKeychainAvailable() (bool, string) {
	path, err := exec.LookPath("security")
	if err != nil {
		return false, "macOS security CLI not found"
	}
	return true, "macOS Keychain (" + path + ")"
}

func newKeychainSecretStore(configPath string) (SecretStore, error) {
	if _, err := exec.LookPath("security"); err != nil {
		return nil, fmt.Errorf("macOS security CLI not found: %w", err)
	}
	svc, acct := keychainNamespace(configPath)
	return &darwinKeychainStore{
		configPath: configPath,
		service:    svc,
		account:    acct,
	}, nil
}

func (k *darwinKeychainStore) runSecurity(stdin string, args ...string) (string, error) {
	if k.execFn != nil {
		return k.execFn(stdin, args...)
	}
	ctx, cancel := context.WithTimeout(context.Background(), keychainCommandTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/security", args...)
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	if err != nil {
		if ctx.Err() == context.DeadlineExceeded {
			return "", fmt.Errorf("macOS Keychain timed out after %s (keychain may be locked)", keychainCommandTimeout)
		}
		msg := strings.TrimSpace(stderr.String())
		if msg == "" {
			msg = err.Error()
		}
		return "", fmt.Errorf("%s", msg)
	}
	return strings.TrimSpace(stdout.String()), nil
}

func (k *darwinKeychainStore) BackendName() string { return "keychain" }

func (k *darwinKeychainStore) cacheKey() string {
	return k.service + "\x00" + k.account
}

func (k *darwinKeychainStore) Load() (AgentSecretsBundle, []string, error) {
	darwinKeychainMu.Lock()
	defer darwinKeychainMu.Unlock()
	genPath := keychainGenPath(k.configPath)
	cm := k.cacheMap()
	if k.cacheEnabled() {
		if genNow, genErr := readKeychainGen(genPath); genErr == nil {
			if ent, ok := cm[k.cacheKey()]; ok && time.Since(ent.at) < keychainCacheTTL && sameKeychainGen(ent.gen, genNow) {
				return cloneAgentSecretsBundle(ent.bundle), nil, nil
			}
		}
	}
	unlock, err := acquireKeychainFileLock(k.configPath)
	if err != nil {
		return AgentSecretsBundle{}, nil, err
	}
	defer unlock()
	b, err := k.loadLocked()
	if err == nil && k.cacheEnabled() {
		if genAfter, gerr := readKeychainGen(genPath); gerr == nil {
			cm[k.cacheKey()] = darwinKeychainCacheEntry{
				bundle: cloneAgentSecretsBundle(b),
				at:     time.Now(),
				gen:    genAfter,
			}
		} else {
			delete(cm, k.cacheKey())
		}
	}
	return b, nil, err
}

func (k *darwinKeychainStore) SaveAll(bundle AgentSecretsBundle) error {
	cleanedProviders, err := cleanProviderSecrets(bundle.Providers)
	if err != nil {
		return err
	}
	cleanedMCP, err := cleanBoundMCPSecrets(bundle.MCPSecrets)
	if err != nil {
		return err
	}
	darwinKeychainMu.Lock()
	defer darwinKeychainMu.Unlock()
	unlock, err := acquireKeychainFileLock(k.configPath)
	if err != nil {
		return err
	}
	defer unlock()
	cm := k.cacheMap()
	cleaned := AgentSecretsBundle{
		Providers:  cleanedProviders,
		MCPSecrets: cleanedMCP,
	}
	if err := k.saveAllLocked(cleaned); err != nil {
		delete(cm, k.cacheKey())
		return err
	}
	gen, gerr := bumpKeychainGenLocked(keychainGenPath(k.configPath))
	if gerr != nil {
		delete(cm, k.cacheKey())
		return gerr
	}
	if k.cacheEnabled() {
		cm[k.cacheKey()] = darwinKeychainCacheEntry{
			bundle: cloneAgentSecretsBundle(cleaned),
			at:     time.Now(),
			gen:    gen,
		}
	}
	return nil
}

func (k *darwinKeychainStore) SaveProviders(providers map[string]string) error {
	cleaned, err := cleanProviderSecrets(providers)
	if err != nil {
		return err
	}
	darwinKeychainMu.Lock()
	defer darwinKeychainMu.Unlock()
	unlock, err := acquireKeychainFileLock(k.configPath)
	if err != nil {
		return err
	}
	defer unlock()
	cm := k.cacheMap()
	existing, err := k.loadLocked()
	if err != nil {
		return err
	}
	existing.Providers = cleaned
	if err := k.saveAllLocked(existing); err != nil {
		delete(cm, k.cacheKey())
		return err
	}
	gen, gerr := bumpKeychainGenLocked(keychainGenPath(k.configPath))
	if gerr != nil {
		delete(cm, k.cacheKey())
		return gerr
	}
	if k.cacheEnabled() {
		cm[k.cacheKey()] = darwinKeychainCacheEntry{
			bundle: cloneAgentSecretsBundle(existing),
			at:     time.Now(),
			gen:    gen,
		}
	}
	return nil
}

func (k *darwinKeychainStore) SaveMCPSecrets(mcpSecrets map[string]BoundMCPSecret) error {
	cleaned, err := cleanBoundMCPSecrets(mcpSecrets)
	if err != nil {
		return err
	}
	darwinKeychainMu.Lock()
	defer darwinKeychainMu.Unlock()
	unlock, err := acquireKeychainFileLock(k.configPath)
	if err != nil {
		return err
	}
	defer unlock()
	cm := k.cacheMap()
	existing, err := k.loadLocked()
	if err != nil {
		return err
	}
	existing.MCPSecrets = cleaned
	if err := k.saveAllLocked(existing); err != nil {
		delete(cm, k.cacheKey())
		return err
	}
	gen, gerr := bumpKeychainGenLocked(keychainGenPath(k.configPath))
	if gerr != nil {
		delete(cm, k.cacheKey())
		return gerr
	}
	if k.cacheEnabled() {
		cm[k.cacheKey()] = darwinKeychainCacheEntry{
			bundle: cloneAgentSecretsBundle(existing),
			at:     time.Now(),
			gen:    gen,
		}
	}
	return nil
}

func (k *darwinKeychainStore) loadLocked() (AgentSecretsBundle, error) {
	out, err := k.runSecurity("", "find-generic-password", "-s", k.service, "-a", k.account, "-w")
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "could not be found") ||
			strings.Contains(strings.ToLower(err.Error()), "itemnotfound") {
			return AgentSecretsBundle{}, nil
		}
		return AgentSecretsBundle{}, fmt.Errorf("read macOS Keychain: %w", err)
	}
	if out == "" {
		return AgentSecretsBundle{}, nil
	}
	raw := []byte(out)
	if decoded, decErr := hex.DecodeString(out); decErr == nil && len(decoded) > 0 && decoded[0] == '{' {
		raw = decoded
	}
	return decodeAgentSecretsJSON(raw)
}

func (k *darwinKeychainStore) saveAllLocked(bundle AgentSecretsBundle) error {
	if len(bundle.Providers) == 0 && len(bundle.MCPSecrets) == 0 {
		_, err := k.runSecurity("", "delete-generic-password", "-s", k.service, "-a", k.account)
		if err != nil && !strings.Contains(strings.ToLower(err.Error()), "could not be found") {
			return fmt.Errorf("clear macOS Keychain: %w", err)
		}
		return nil
	}
	encoded, err := json.Marshal(bundle)
	if err != nil {
		return err
	}
	// Pass the hex-encoded payload via stdin to `security -i` so the secret never appears in argv.
	hexPayload := hex.EncodeToString(encoded)
	stdinCmd := fmt.Sprintf("add-generic-password -U -s %q -a %q -X %s\n", k.service, k.account, hexPayload)
	if _, err := k.runSecurity(stdinCmd, "-i"); err != nil {
		return fmt.Errorf("write macOS Keychain: %w", err)
	}
	return nil
}
