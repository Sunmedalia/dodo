package config

import (
	"fmt"
	"strings"
)

// AgentConfig configures per-external-CLI-agent hook policies (used by `dodo hook`)
// and preserves legacy config fields so existing config files continue to load cleanly.
type AgentConfig struct {
	Name                      string            `json:"name,omitempty"`
	Command                   string            `json:"command"`
	Args                      []string          `json:"args,omitempty"`
	Env                       map[string]string `json:"env,omitempty"`
	InitTimeoutSec            int               `json:"initTimeoutSec,omitempty"`
	PermissionTimeoutSec      int               `json:"permissionTimeoutSec,omitempty"`
	SensitiveFilePolicy       string            `json:"sensitiveFilePolicy,omitempty"` // "confirm" (default) | "block" | "allow"
	EnableFS                  *bool             `json:"enableFS,omitempty"`
	EnableTerminal            *bool             `json:"enableTerminal,omitempty"`
	RequireTerminalPermission *bool             `json:"requireTerminalPermission,omitempty"`
	Hooks                     []AgentHookConfig `json:"hooks,omitempty"`
	InheritHooks              bool              `json:"inheritHooks,omitempty"`
	Disabled                  bool              `json:"disabled,omitempty"`
}

// EffectiveName returns the display name of the agent, falling back to id or command.
func (a AgentConfig) EffectiveName(id string) string {
	if strings.TrimSpace(a.Name) != "" {
		return strings.TrimSpace(a.Name)
	}
	if id != "" {
		return id
	}
	return a.Command
}

// EffectivePermissionTimeoutSec returns the clamped permission approval wait timeout
// in seconds (default 600s = 10 minutes, range 30s..3600s).
func (a AgentConfig) EffectivePermissionTimeoutSec() int {
	sec := a.PermissionTimeoutSec
	if sec <= 0 {
		return 600
	}
	if sec < 30 {
		return 30
	}
	if sec > 3600 {
		return 3600
	}
	return sec
}

// EffectiveSensitiveFilePolicy returns "confirm", "block", or "allow".
func (a AgentConfig) EffectiveSensitiveFilePolicy() string {
	switch strings.ToLower(strings.TrimSpace(a.SensitiveFilePolicy)) {
	case "block":
		return "block"
	case "allow":
		return "allow"
	default:
		return "confirm"
	}
}

// AgentReviewConfig controls the aggregated multi-file diff review workflow.
type AgentReviewConfig struct {
	AutoSaveOnReject  *bool  `json:"autoSaveOnReject,omitempty"`
	AutoAttachContext *bool  `json:"autoAttachContext,omitempty"`
	DefaultViewMode   string `json:"defaultViewMode,omitempty"` // "unified" (default) | "split"
}

// EffectiveViewMode returns "unified" or "split".
func (r AgentReviewConfig) EffectiveViewMode() string {
	if r.DefaultViewMode == "split" {
		return "split"
	}
	return "unified"
}

// DefaultAgents returns an empty map; built-in external ACP presets have been
// removed in favor of Dodo's built-in agent and `dodo hook` terminal bridges.
func DefaultAgents() map[string]AgentConfig {
	return map[string]AgentConfig{}
}

func (c *Config) normalizeAgents() error {
	if c.Agents == nil {
		c.Agents = map[string]AgentConfig{}
	}
	for id, ag := range c.Agents {
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("agents: empty agent key")
		}
		if IsReservedAgentKey(id) {
			// Keep config load (and --doctor) working: skip the shadowed entry with a warning.
			delete(c.Agents, id)
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("ignoring agents.%s: the key %q is reserved for the built-in agent", id, NativeAgentID))
			continue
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
		c.Agents[id] = ag
	}
	if mode := c.AgentReview.DefaultViewMode; mode != "" && mode != "unified" && mode != "split" {
		return fmt.Errorf("agentReview.defaultViewMode must be unified or split")
	}
	// Built-in dodo is the only active agent runtime; normalize any legacy defaultAgent value.
	c.DefaultAgent = NativeAgentID
	return nil
}
