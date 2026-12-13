package config

import (
	"bytes"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"dodo/internal/filelock"
)

var settingsSaveMu sync.Mutex

// Merge only the requested fields, preserving unknown keys, comments (JSONC),
// permissions and config symlinks. Cross-process file locking + atomic
// replacement protects concurrent daemons and the first settings save.
func saveSettings(path string, changes map[string]any) error {
	return saveSettingsMode(path, changes, false)
}

func saveSettingsMode(path string, changes map[string]any, private bool) error {
	keys := make([]string, 0, len(changes))
	for k := range changes {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	ops := make([]JSONCPatch, 0, len(keys))
	for _, k := range keys {
		ops = append(ops, JSONCPatch{Path: []string{k}, Value: changes[k]})
	}
	return patchSettingsMode(path, private, ops)
}

// PatchSettings applies surgical JSON/JSONC patches atomically under cross-process lock.
func PatchSettings(path string, ops []JSONCPatch) error {
	return patchSettingsMode(path, false, ops)
}

// DeleteSettingPath removes a single nested or top-level key path (e.g. for Reset to Default).
func DeleteSettingPath(path string, keyPath []string) error {
	if len(keyPath) == 0 {
		return fmt.Errorf("empty setting key path")
	}
	return patchSettingsMode(path, false, []JSONCPatch{{Path: keyPath, Delete: true}})
}

func patchSettingsMode(path string, private bool, ops []JSONCPatch) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("config path is required")
	}
	settingsSaveMu.Lock()
	defer settingsSaveMu.Unlock()

	target := filelock.ResolveTarget(path)
	unlock, err := filelock.Acquire(target)
	if err != nil {
		return fmt.Errorf("lock config: %w", err)
	}
	defer unlock()

	mode := os.FileMode(0o600)
	raw, err := os.ReadFile(target)
	if err == nil {
		if info, statErr := os.Stat(target); statErr == nil {
			mode = info.Mode().Perm()
		}
		var check map[string]json.RawMessage
		if uerr := UnmarshalJSONC(target, raw, &check); uerr != nil {
			if private {
				backup := fmt.Sprintf("%s.corrupt-%d", target, time.Now().Unix())
				_ = os.WriteFile(backup, raw, 0o600)
				raw = []byte("{}\n")
			} else {
				return fmt.Errorf("read config: %w", uerr)
			}
		} else if check == nil {
			raw = []byte("{}\n")
		}
	} else if os.IsNotExist(err) {
		raw = []byte("{}\n")
	} else {
		return err
	}
	if private {
		mode = 0o600
	}

	patched, err := PatchJSONC(raw, ops)
	if err != nil {
		return err
	}
	return writeFileAtomicLocked(target, patched, mode)
}

func updateSettingsMode(path string, private bool, mutate func(settings map[string]json.RawMessage) error) error {
	if strings.TrimSpace(path) == "" {
		return fmt.Errorf("config path is required")
	}
	settingsSaveMu.Lock()
	defer settingsSaveMu.Unlock()

	target := filelock.ResolveTarget(path)
	unlock, err := filelock.Acquire(target)
	if err != nil {
		return fmt.Errorf("lock config: %w", err)
	}
	defer unlock()

	settings := map[string]json.RawMessage{}
	mode := os.FileMode(0o600)
	raw, err := os.ReadFile(target)
	hadFile := false
	if err == nil {
		hadFile = true
		if err = UnmarshalJSONC(target, raw, &settings); err != nil {
			if private {
				// Back up a corrupted secrets sidecar so /apikey can self-heal instead of staying bricked.
				backup := fmt.Sprintf("%s.corrupt-%d", target, time.Now().Unix())
				_ = os.WriteFile(backup, raw, 0o600)
				settings = map[string]json.RawMessage{}
				hadFile = false
			} else {
				return fmt.Errorf("read config: %w", err)
			}
		}
		if info, statErr := os.Stat(target); statErr == nil {
			mode = info.Mode().Perm()
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if private {
		mode = 0o600
	}
	if settings == nil {
		settings = map[string]json.RawMessage{}
		hadFile = false
	}

	before := make(map[string]json.RawMessage, len(settings))
	for k, v := range settings {
		before[k] = append(json.RawMessage(nil), v...)
	}

	if err := mutate(settings); err != nil {
		return err
	}

	var out []byte
	if hadFile && (HasJSONCFeatures(raw) || strings.HasSuffix(strings.ToLower(target), ".jsonc")) {
		var ops []JSONCPatch
		for k := range before {
			if _, ok := settings[k]; !ok {
				ops = append(ops, JSONCPatch{Path: []string{k}, Delete: true})
			}
		}
		afterKeys := make([]string, 0, len(settings))
		for k := range settings {
			afterKeys = append(afterKeys, k)
		}
		sort.Strings(afterKeys)
		for _, k := range afterKeys {
			prev, existed := before[k]
			if !existed || !bytes.Equal(bytes.TrimSpace(prev), bytes.TrimSpace(settings[k])) {
				ops = append(ops, JSONCPatch{Path: []string{k}, Raw: settings[k]})
			}
		}
		out, err = PatchJSONC(raw, ops)
		if err != nil {
			return err
		}
	} else {
		data, err := MarshalJSONClean(settings)
		if err != nil {
			return err
		}
		out = append(data, '\n')
	}
	return writeFileAtomicLocked(target, out, mode)
}

func writeFileAtomicLocked(target string, data []byte, mode os.FileMode) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(target), ".dodo-config-*")
	if err != nil {
		return err
	}
	tmpName := f.Name()
	renamed := false
	defer func() {
		if !renamed {
			_ = os.Remove(tmpName)
		}
	}()
	if err = f.Chmod(mode); err != nil {
		_ = f.Close()
		return err
	}
	if _, err = f.Write(data); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Rename(tmpName, target); err != nil {
		return err
	}
	renamed = true
	return nil
}

func SaveActivityIcons(path, mode string) error {
	if !ValidActivityIconMode(mode) {
		return fmt.Errorf("activityIcons must be auto, nerd, unicode, or ascii")
	}
	return saveSettings(path, map[string]any{"activityIcons": mode})
}

func SaveTerminalScrollback(path string, lines int) error {
	if lines < 500 || lines > 100000 {
		return fmt.Errorf("terminalScrollback must be between 500 and 100000")
	}
	return saveSettings(path, map[string]any{"terminalScrollback": lines})
}

func SaveMouseCapture(path string, enabled bool) error {
	return saveSettings(path, map[string]any{"mouseCapture": enabled})
}

func SaveTrustedFolders(path string, folders []string) error {
	if folders == nil {
		folders = []string{}
	}
	return saveSettings(path, map[string]any{"trustedFolders": folders})
}

func SaveDefaultAgent(path, agentID string) error {
	return saveSettings(path, map[string]any{"defaultAgent": strings.TrimSpace(agentID)})
}

func SaveShell(path, shell string) error {
	return saveSettings(path, map[string]any{"shell": strings.TrimSpace(shell)})
}

func SaveShellArgs(path string, args []string) error {
	cleaned := make([]string, 0, len(args))
	for _, a := range args {
		if a != "" {
			cleaned = append(cleaned, a)
		}
	}
	if len(cleaned) == 0 {
		return DeleteSettingPath(path, []string{"shellArgs"})
	}
	return saveSettings(path, map[string]any{"shellArgs": cleaned})
}

func SaveExtraPaths(path string, extraPaths []string) error {
	cleaned := make([]string, 0, len(extraPaths))
	seen := make(map[string]bool, len(extraPaths))
	for _, raw := range extraPaths {
		p := strings.TrimSpace(raw)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		cleaned = append(cleaned, p)
	}
	return saveSettings(path, map[string]any{"extraPaths": cleaned})
}

func SaveTools(path string, tools map[string]string) error {
	cleaned := make(map[string]string, len(tools))
	for rawID, rawCmd := range tools {
		id := strings.TrimSpace(rawID)
		cmd := strings.TrimSpace(rawCmd)
		if id == "" || cmd == "" {
			continue
		}
		cleaned[id] = cmd
	}
	if err := validateToolsMap("tools", cleaned); err != nil {
		return err
	}
	return saveSettings(path, map[string]any{"tools": cleaned})
}

func ValidateTools(tools map[string]string) error {
	return validateToolsMap("tools", tools)
}

func SaveSecretBackend(path, backend string) error {
	norm := strings.ToLower(strings.TrimSpace(backend))
	switch norm {
	case "", "file", "keychain":
	default:
		return fmt.Errorf("secretBackend must be file or keychain")
	}
	if norm == "" || norm == "file" {
		return DeleteSettingPath(path, []string{"secretBackend"})
	}
	return saveSettings(path, map[string]any{"secretBackend": norm})
}

func ValidateAgents(agents map[string]AgentConfig) error {
	for id, ag := range agents {
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("agents: empty agent key")
		}
		if IsReservedAgentKey(id) {
			return fmt.Errorf("agents.%s: %q is reserved for the built-in agent", id, NativeAgentID)
		}
		if !ag.Disabled && strings.TrimSpace(ag.Command) == "" {
			return fmt.Errorf("agents.%s: command is required", id)
		}
		if ag.InitTimeoutSec < 0 || ag.InitTimeoutSec > 120 {
			return fmt.Errorf("agents.%s: initTimeoutSec must be between 0 and 120", id)
		}
		if ag.PermissionTimeoutSec < 0 || ag.PermissionTimeoutSec > 3600 {
			return fmt.Errorf("agents.%s: permissionTimeoutSec must be between 0 and 3600", id)
		}
		switch strings.ToLower(strings.TrimSpace(ag.SensitiveFilePolicy)) {
		case "", "confirm", "block", "allow":
		default:
			return fmt.Errorf("agents.%s: sensitiveFilePolicy must be confirm, block, or allow", id)
		}
		for k, v := range ag.Env {
			if strings.TrimSpace(k) == "" || strings.ContainsAny(k, "=\r\n\x00") || strings.ContainsRune(v, 0) {
				return fmt.Errorf("agents.%s: invalid env variable %q", id, k)
			}
		}
		if err := validateAgentHooks(fmt.Sprintf("agents.%s.hooks", id), ag.Hooks); err != nil {
			return err
		}
	}
	return nil
}

func SaveAgents(path string, agents map[string]AgentConfig) error {
	if agents == nil {
		agents = map[string]AgentConfig{}
	}
	if err := ValidateAgents(agents); err != nil {
		return err
	}
	return saveSettings(path, map[string]any{"agents": agents})
}

func SaveAgentReview(path string, review AgentReviewConfig) error {
	if mode := review.DefaultViewMode; mode != "" && mode != "unified" && mode != "split" {
		return fmt.Errorf("agentReview.defaultViewMode must be unified or split")
	}
	return saveSettings(path, map[string]any{"agentReview": review})
}
