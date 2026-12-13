package config

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

var settingsSaveMu sync.Mutex

// Merge only the requested fields, preserving unknown keys, permissions and
// config symlinks. Atomic replacement also protects the first settings save.
func saveSettings(path string, changes map[string]any) error {
	return saveSettingsMode(path, changes, false)
}

func saveSettingsMode(path string, changes map[string]any, private bool) error {
	return updateSettingsMode(path, private, func(settings map[string]json.RawMessage) error {
		for key, value := range changes {
			encoded, err := json.Marshal(value)
			if err != nil {
				return err
			}
			for existing := range settings {
				if existing != key && strings.EqualFold(existing, key) {
					delete(settings, existing)
				}
			}
			settings[key] = encoded
		}
		return nil
	})
}

func updateSettingsMode(path string, private bool, mutate func(settings map[string]json.RawMessage) error) error {
	settingsSaveMu.Lock()
	defer settingsSaveMu.Unlock()

	if real, err := filepath.EvalSymlinks(path); err == nil {
		path = real
	}
	settings := map[string]json.RawMessage{}
	mode := os.FileMode(0600)
	data, err := os.ReadFile(path)
	if err == nil {
		if err = json.Unmarshal(data, &settings); err != nil {
			if private {
				// Back up a corrupted secrets sidecar so /apikey can self-heal instead of staying bricked.
				backup := fmt.Sprintf("%s.corrupt-%d", path, time.Now().Unix())
				_ = os.WriteFile(backup, data, 0600)
				settings = map[string]json.RawMessage{}
			} else {
				return fmt.Errorf("read config: %w", err)
			}
		}
		if info, err := os.Stat(path); err == nil {
			mode = info.Mode().Perm()
		}
	} else if !os.IsNotExist(err) {
		return err
	}
	if private {
		mode = 0600
	}
	if settings == nil {
		settings = map[string]json.RawMessage{}
	}
	if err := mutate(settings); err != nil {
		return err
	}
	data, err = json.MarshalIndent(settings, "", "  ")
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".dodo-config-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	defer f.Close()
	if err = f.Chmod(mode); err != nil {
		return err
	}
	if _, err = f.Write(append(data, '\n')); err != nil {
		return err
	}
	if err = f.Sync(); err != nil {
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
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

func SaveDesktopNotifications(path, mode string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode == "" {
		mode = "auto"
	}
	if !ValidDesktopNotificationMode(mode) {
		return fmt.Errorf("desktopNotifications must be auto, always, or off")
	}
	return saveSettings(path, map[string]any{"desktopNotifications": mode})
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
			if k == "" || strings.ContainsAny(k, "=\x00") || strings.ContainsRune(v, 0) {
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

func SaveKeybindings(path string, bindings map[string]string) error {
	if bindings == nil {
		bindings = map[string]string{}
	}
	cleaned := make(map[string]string, len(bindings))
	for k, v := range bindings {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		cleaned[k] = strings.TrimSpace(v)
	}
	return saveSettings(path, map[string]any{"keybindings": cleaned})
}
