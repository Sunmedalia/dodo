package config

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
)

// NativeAgentID is the reserved agent identifier for Dodo's built-in Go agent harness.
const NativeAgentID = "dodo"

// IsNativeAgentID reports whether id names Dodo's built-in Go agent harness:
// the current ID "dodo" (case-insensitive) or a legacy alias with its historic
// matching rules ("dodo-native" case-insensitive, "native" exact). Callers that
// have the configured ACP agents should use SelectsNativeAgent so an existing
// ACP agent keyed with a legacy alias keeps winning.
func IsNativeAgentID(id string) bool {
	id = strings.TrimSpace(id)
	return IsReservedAgentKey(id) || strings.EqualFold(id, "dodo-native") || id == "native"
}

// IsReservedAgentKey reports whether key collides with the built-in agent's
// current ID and therefore cannot name an ACP agent.
func IsReservedAgentKey(key string) bool {
	return strings.EqualFold(strings.TrimSpace(key), NativeAgentID)
}

// SelectsNativeAgent resolves an agent selection (defaultAgent, /agent, picker)
// against the configured ACP agents. "dodo" always selects the built-in agent;
// a legacy alias such as "dodo-native" or "native" selects the built-in agent
// only when no ACP agent is configured under exactly that key.
func SelectsNativeAgent(agents map[string]AgentConfig, id string) bool {
	id = strings.TrimSpace(id)
	if IsReservedAgentKey(id) {
		return true
	}
	if _, ok := agents[id]; ok {
		return false
	}
	return IsNativeAgentID(id)
}

// ModelConfig describes a configured concrete LLM model bound to a provider
// (in nativeAgent.models) or a legacy inline override (in provider.models).
type ModelConfig struct {
	ID                     string  `json:"id"`
	Provider               string  `json:"provider,omitempty"`
	Name                   string  `json:"name,omitempty"`
	ContextWindow          int     `json:"contextWindow,omitempty"`
	MaxOutputTokens        int     `json:"maxOutputTokens,omitempty"`
	InputPricePerMTok      float64 `json:"inputPricePerMTok,omitempty"`
	OutputPricePerMTok     float64 `json:"outputPricePerMTok,omitempty"`
	CacheReadPricePerMTok  float64 `json:"cacheReadPricePerMTok,omitempty"`
	CacheWritePricePerMTok float64 `json:"cacheWritePricePerMTok,omitempty"`
	SupportsThinking       *bool   `json:"supportsThinking,omitempty"`
	SupportsTools          *bool   `json:"supportsTools,omitempty"`
	Disabled               bool    `json:"disabled,omitempty"`
}

// EffectiveName returns the display label for a configured model.
func (m ModelConfig) EffectiveName() string {
	if s := strings.TrimSpace(m.Name); s != "" {
		return s
	}
	return strings.TrimSpace(m.ID)
}

// LLMProviderConfig configures one LLM API provider (connection & auth) for
// Dodo's Native Agent. Concrete models are configured separately in
// nativeAgent.models referencing this provider's key.
// API keys are intentionally excluded from config.json; use APIKeyEnv or the
// owner-only .agent-secrets.json sidecar file.
type LLMProviderConfig struct {
	Preset            string            `json:"preset,omitempty"` // "anthropic" | "openai" | "gemini" | "deepseek" | "ollama" | "custom"
	Kind              string            `json:"kind,omitempty"`   // "anthropic" | "openai-chat" | "openai-responses" | "gemini"
	Name              string            `json:"name,omitempty"`
	BaseURL           string            `json:"baseURL,omitempty"`
	APIKeyEnv         string            `json:"apiKeyEnv,omitempty"`
	DefaultModel      string            `json:"defaultModel,omitempty"` // Legacy compatibility only; prefer top-level nativeAgent.models
	ContextWindow     int               `json:"contextWindow,omitempty"`
	MaxOutputTokens   int               `json:"maxOutputTokens,omitempty"`
	Models            []ModelConfig     `json:"models,omitempty"` // Legacy compatibility only; prefer top-level nativeAgent.models
	Headers           map[string]string `json:"headers,omitempty"`
	UseSSHNetwork     bool              `json:"useSSHNetwork,omitempty"`
	AllowInsecureHTTP bool              `json:"allowInsecureHTTP,omitempty"`
	TimeoutSec        int               `json:"timeoutSec,omitempty"`
	PromptCacheTTL    string            `json:"promptCacheTTL,omitempty"` // "" | "5m" | "1h" | "auto"
	Disabled          bool              `json:"disabled,omitempty"`
}

// FallbackTarget names a secondary provider/model pair tried when the primary
// provider fails with rate limits, overload, or transport errors.
type FallbackTarget struct {
	Provider string `json:"provider"`
	Model    string `json:"model,omitempty"`
}

// EffectiveName returns the display label for provider id.
func (p LLMProviderConfig) EffectiveName(id string) string {
	if s := strings.TrimSpace(p.Name); s != "" {
		return s
	}
	return id
}

// EffectiveTimeoutSec returns the clamped per-request HTTP timeout in seconds.
func (p LLMProviderConfig) EffectiveTimeoutSec() int {
	if p.TimeoutSec <= 0 {
		return 180
	}
	if p.TimeoutSec < 10 {
		return 10
	}
	if p.TimeoutSec > 600 {
		return 600
	}
	return p.TimeoutSec
}

// AgentHookConfig declares one deterministic lifecycle hook executed in trusted workspaces.
type AgentHookConfig struct {
	Event      string   `json:"event"`               // "PreToolUse" | "PostToolUse" | "PostEdit" | "Stop"
	MatchTool  string   `json:"matchTool,omitempty"` // optional exact tool name or "*"
	Command    string   `json:"command"`
	Args       []string `json:"args,omitempty"`
	TimeoutSec int      `json:"timeoutSec,omitempty"`
	Disabled   bool     `json:"disabled,omitempty"`
}

// EffectiveTimeoutSec returns the clamped hook timeout in seconds.
func (h AgentHookConfig) EffectiveTimeoutSec() int {
	if h.TimeoutSec <= 0 {
		return 15
	}
	if h.TimeoutSec < 1 {
		return 1
	}
	if h.TimeoutSec > 120 {
		return 120
	}
	return h.TimeoutSec
}

func validateAgentHooks(prefix string, hooks []AgentHookConfig) error {
	for i, h := range hooks {
		switch h.Event {
		case "PreToolUse", "PostToolUse", "PostEdit", "Stop":
		default:
			return fmt.Errorf("%s[%d]: event must be PreToolUse, PostToolUse, PostEdit, or Stop", prefix, i)
		}
		if !h.Disabled && strings.TrimSpace(h.Command) == "" {
			return fmt.Errorf("%s[%d]: command is required", prefix, i)
		}
		if h.TimeoutSec < 0 || h.TimeoutSec > 120 {
			return fmt.Errorf("%s[%d]: timeoutSec must be between 0 and 120", prefix, i)
		}
	}
	return nil
}

// MCPServerConfig declares an optional Model Context Protocol server for Native Agent tools.
type MCPServerConfig struct {
	Transport  string            `json:"transport,omitempty"` // "stdio" (default) | "http"
	Command    string            `json:"command,omitempty"`
	Args       []string          `json:"args,omitempty"`
	URL        string            `json:"url,omitempty"`
	Env        map[string]string `json:"env,omitempty"`
	Headers    map[string]string `json:"headers,omitempty"`
	TimeoutSec int               `json:"timeoutSec,omitempty"`
	Disabled   bool              `json:"disabled,omitempty"`
}

// EffectiveTransport returns "stdio" or "http".
func (m MCPServerConfig) EffectiveTransport() string {
	switch strings.ToLower(strings.TrimSpace(m.Transport)) {
	case "http", "streamable-http":
		return "http"
	default:
		if strings.TrimSpace(m.Command) == "" && strings.TrimSpace(m.URL) != "" {
			return "http"
		}
		return "stdio"
	}
}

// EffectiveTimeoutSec returns the clamped MCP RPC timeout in seconds.
func (m MCPServerConfig) EffectiveTimeoutSec() int {
	if m.TimeoutSec <= 0 {
		return 30
	}
	if m.TimeoutSec < 2 {
		return 2
	}
	if m.TimeoutSec > 300 {
		return 300
	}
	return m.TimeoutSec
}

// NativeSkillsConfig controls workspace and user skill discovery.
type NativeSkillsConfig struct {
	Disabled          []string `json:"disabled,omitempty"`
	ExtraDirs         []string `json:"extraDirs,omitempty"`
	DisableCompatDirs bool     `json:"disableCompatDirs,omitempty"`
}

// IsDisabled reports whether skillID is explicitly disabled.
func (s NativeSkillsConfig) IsDisabled(skillID string) bool {
	target := strings.ToLower(strings.TrimSpace(skillID))
	if target == "" {
		return false
	}
	for _, d := range s.Disabled {
		if strings.ToLower(strings.TrimSpace(d)) == target {
			return true
		}
	}
	return false
}

const (
	ThinkingDisplayStreamCollapse = "stream_collapse"
	ThinkingDisplayCollapsed      = "collapsed"
	ThinkingDisplayExpanded       = "expanded"
	ThinkingDisplayHidden         = "hidden"
)

// ValidThinkingDisplay reports whether mode is a supported thinking display policy.
func ValidThinkingDisplay(mode string) bool {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", ThinkingDisplayStreamCollapse, ThinkingDisplayCollapsed, ThinkingDisplayExpanded, ThinkingDisplayHidden:
		return true
	}
	return false
}

// NormalizeReasoningEffort canonicalizes a reasoning effort string.
// "" means unset (provider/model default), while "off" / "none" normalize to
// the explicit "off" value so providers like Gemini can disable/minimize thinking.
func NormalizeReasoningEffort(effort string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(effort)) {
	case "":
		return "", true
	case "off", "none":
		return "off", true
	case "low", "medium", "high", "max":
		return strings.ToLower(strings.TrimSpace(effort)), true
	default:
		return "", false
	}
}

// AgentUIConfig stores presentation preferences for the unified Agent panel.
type AgentUIConfig struct {
	ThinkingDisplay string `json:"thinkingDisplay,omitempty"` // "stream_collapse" (default) | "collapsed" | "expanded" | "hidden"
	ShowToolArgs    *bool  `json:"showToolArgs,omitempty"`
	ShowTimestamps  *bool  `json:"showTimestamps,omitempty"`
}

func (u AgentUIConfig) EffectiveThinkingDisplay() string {
	switch strings.ToLower(strings.TrimSpace(u.ThinkingDisplay)) {
	case ThinkingDisplayCollapsed:
		return ThinkingDisplayCollapsed
	case ThinkingDisplayExpanded:
		return ThinkingDisplayExpanded
	case ThinkingDisplayHidden:
		return ThinkingDisplayHidden
	default:
		return ThinkingDisplayStreamCollapse
	}
}

func (u AgentUIConfig) EffectiveShowToolArgs() bool {
	return u.ShowToolArgs == nil || *u.ShowToolArgs
}

func (u AgentUIConfig) EffectiveShowTimestamps() bool {
	return u.ShowTimestamps == nil || *u.ShowTimestamps
}

// NativeAgentConfig configures Dodo's built-in Go Agent Harness.
type NativeAgentConfig struct {
	BackgroundCompaction     bool                         `json:"backgroundCompaction,omitempty"`
	Enabled                  *bool                        `json:"enabled,omitempty"`
	DefaultProvider          string                       `json:"defaultProvider,omitempty"`
	DefaultModel             string                       `json:"defaultModel,omitempty"`
	SubagentProvider         string                       `json:"subagentProvider,omitempty"`
	SubagentModel            string                       `json:"subagentModel,omitempty"`
	CompactionProvider       string                       `json:"compactionProvider,omitempty"`
	CompactionModel          string                       `json:"compactionModel,omitempty"`
	FallbackModels           []FallbackTarget             `json:"fallbackModels,omitempty"`
	PromptCacheTTL           string                       `json:"promptCacheTTL,omitempty"`     // "" | "5m" | "1h" | "auto"
	MCPDeferredLoading       string                       `json:"mcpDeferredLoading,omitempty"` // "" | "auto" | "always" | "never"
	DefaultMode              string                       `json:"defaultMode,omitempty"`        // "auto" | "plan" | "bypass" | "ask" (legacy "code" -> "auto", "review" -> "ask")
	ReasoningEffort          string                       `json:"reasoningEffort,omitempty"`
	ContextWindow            int                          `json:"contextWindow,omitempty"`
	MaxOutputTokens          int                          `json:"maxOutputTokens,omitempty"`
	MaxStepsPerTurn          int                          `json:"maxStepsPerTurn,omitempty"`
	MaxCostUSDPerTurn        float64                      `json:"maxCostUSDPerTurn,omitempty"`
	AutoCompact              *bool                        `json:"autoCompact,omitempty"`
	CompactionThreshold      float64                      `json:"compactionThreshold,omitempty"`
	EnableRepoMap            *bool                        `json:"enableRepoMap,omitempty"`
	SandboxCommands          bool                         `json:"sandboxCommands,omitempty"`
	SensitiveFilePolicy      string                       `json:"sensitiveFilePolicy,omitempty"` // "confirm" | "block" | "allow"
	RequireCommandPermission *bool                        `json:"requireCommandPermission,omitempty"`
	PermissionTimeoutSec     int                          `json:"permissionTimeoutSec,omitempty"`
	Providers                map[string]LLMProviderConfig `json:"providers,omitempty"`
	Models                   []ModelConfig                `json:"models,omitempty"`
	Hooks                    []AgentHookConfig            `json:"hooks,omitempty"`
	MCPServers               map[string]MCPServerConfig   `json:"mcpServers,omitempty"`
	Skills                   NativeSkillsConfig           `json:"skills,omitempty"`
	UI                       AgentUIConfig                `json:"ui,omitempty"`
}

// NormalizeAgentMode canonicalizes Native Agent mode names, aliasing legacy
// "code" to "auto" and legacy "review" to "ask" (preserving read-only safety
// for upgraded configs and resumed sessions). Empty input returns ("", true).
func NormalizeAgentMode(mode string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "":
		return "", true
	case "auto", "code":
		return "auto", true
	case "plan":
		return "plan", true
	case "bypass":
		return "bypass", true
	case "ask", "review":
		return "ask", true
	default:
		return "", false
	}
}

// IsWritableMode reports whether mode permits file mutations and shell execution.
func IsWritableMode(mode string) bool {
	m, ok := NormalizeAgentMode(mode)
	return ok && (m == "auto" || m == "bypass")
}

func (n NativeAgentConfig) IsEnabled() bool {
	return n.Enabled == nil || *n.Enabled
}

func (n NativeAgentConfig) EffectiveMode() string {
	if m, ok := NormalizeAgentMode(n.DefaultMode); ok && m != "" {
		return m
	}
	return "auto"
}

func (n NativeAgentConfig) EffectiveAutoCompact() bool {
	return n.AutoCompact == nil || *n.AutoCompact
}

// MaxStepsPerTurnLimit is the largest accepted explicit maxStepsPerTurn value.
const MaxStepsPerTurnLimit = 10000

// EffectiveMaxSteps returns the optional per-turn model/tool step cap, or 0
// when unlimited (the default). Like Pi's agent loop, the harness normally runs
// until the model stops calling tools; semantic loop guardrails, the optional
// cost budget, and context compaction bound runaway turns instead.
func (n NativeAgentConfig) EffectiveMaxSteps() int {
	if n.MaxStepsPerTurn <= 0 {
		return 0
	}
	if n.MaxStepsPerTurn > MaxStepsPerTurnLimit {
		return MaxStepsPerTurnLimit
	}
	return n.MaxStepsPerTurn
}

func (n NativeAgentConfig) EffectiveCompactionThreshold() float64 {
	if n.CompactionThreshold <= 0 {
		return 0.80
	}
	if n.CompactionThreshold < 0.40 {
		return 0.40
	}
	if n.CompactionThreshold > 0.95 {
		return 0.95
	}
	return n.CompactionThreshold
}

func (n NativeAgentConfig) EffectiveEnableRepoMap() bool {
	return n.EnableRepoMap == nil || *n.EnableRepoMap
}

// EffectiveRequireCommandPermission reports whether medium-risk shell commands
// (builds, tests, ordinary workspace mutations) must be approved in auto mode.
// It defaults to false: auto mode runs low/medium-risk commands directly and only
// high-risk commands (see acp.ClassifyCommandRisk) require approval. Set
// "requireCommandPermission": true to opt back into the stricter policy.
func (n NativeAgentConfig) EffectiveRequireCommandPermission() bool {
	return n.RequireCommandPermission != nil && *n.RequireCommandPermission
}

func (n NativeAgentConfig) EffectiveSensitiveFilePolicy() string {
	switch strings.ToLower(strings.TrimSpace(n.SensitiveFilePolicy)) {
	case "block":
		return "block"
	case "allow":
		return "allow"
	default:
		return "confirm"
	}
}

func (n NativeAgentConfig) EffectivePermissionTimeoutSec() int {
	if n.PermissionTimeoutSec <= 0 {
		return 600
	}
	if n.PermissionTimeoutSec < 30 {
		return 30
	}
	if n.PermissionTimeoutSec > 3600 {
		return 3600
	}
	return n.PermissionTimeoutSec
}

// NormalizePromptCacheTTL validates and normalizes a prompt cache TTL setting.
func NormalizePromptCacheTTL(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", true
	case "5m", "1h", "auto":
		return strings.ToLower(strings.TrimSpace(raw)), true
	default:
		return "", false
	}
}

// EffectivePromptCacheTTL resolves the concrete Anthropic cache TTL ("5m" or "1h")
// honoring provider-level overrides first, then global nativeAgent.promptCacheTTL.
// "auto" selects "1h" when PermissionTimeoutSec exceeds the 5-minute TTL (300s).
func (n NativeAgentConfig) EffectivePromptCacheTTL(providerCfg LLMProviderConfig) string {
	raw := strings.ToLower(strings.TrimSpace(providerCfg.PromptCacheTTL))
	if raw == "" {
		raw = strings.ToLower(strings.TrimSpace(n.PromptCacheTTL))
	}
	switch raw {
	case "1h":
		return "1h"
	case "auto":
		if n.EffectivePermissionTimeoutSec() > 300 {
			return "1h"
		}
		return "5m"
	default:
		return "5m"
	}
}

// NormalizeMCPDeferredLoading validates and normalizes mcpDeferredLoading.
func NormalizeMCPDeferredLoading(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", true
	case "auto", "always", "never":
		return strings.ToLower(strings.TrimSpace(raw)), true
	default:
		return "", false
	}
}

// EffectiveMCPDeferredLoading returns "auto", "always", or "never" (default "auto").
func (n NativeAgentConfig) EffectiveMCPDeferredLoading() string {
	if v, ok := NormalizeMCPDeferredLoading(n.MCPDeferredLoading); ok && v != "" {
		return v
	}
	return "auto"
}

// DefaultNativeAgentConfig returns default settings for Dodo's built-in Native Agent.
// Providers and Models start empty; users explicitly add providers from presets
// (Anthropic, OpenAI, Gemini, DeepSeek, Ollama, Custom) and bind models to them.
func DefaultNativeAgentConfig() NativeAgentConfig {
	return NativeAgentConfig{
		DefaultMode:         "auto",
		CompactionThreshold: 0.80,
		SensitiveFilePolicy: "confirm",
	}
}

// SortedProviderIDs returns configured provider keys in stable sorted order.
func SortedProviderIDs(providers map[string]LLMProviderConfig) []string {
	if len(providers) == 0 {
		return nil
	}
	out := make([]string, 0, len(providers))
	for id := range providers {
		out = append(out, id)
	}
	sort.Strings(out)
	return out
}

func cloneModelConfig(m ModelConfig) ModelConfig {
	cp := m
	if m.SupportsThinking != nil {
		v := *m.SupportsThinking
		cp.SupportsThinking = &v
	}
	if m.SupportsTools != nil {
		v := *m.SupportsTools
		cp.SupportsTools = &v
	}
	return cp
}

func modelKey(providerID, modelID string) string {
	return strings.TrimSpace(providerID) + "\x00" + strings.ToLower(strings.TrimSpace(modelID))
}

// EffectiveModels returns all user-configured models: top-level nativeAgent.models
// first, followed by any legacy models declared inside providers.<id>.models or
// providers.<id>.defaultModel, deduplicated by (provider, modelID). Models whose
// provider is missing from nativeAgent.providers are omitted.
func (n NativeAgentConfig) EffectiveModels() []ModelConfig {
	if len(n.Providers) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(n.Models))
	out := make([]ModelConfig, 0, len(n.Models))
	add := func(m ModelConfig) {
		m.Provider = strings.TrimSpace(m.Provider)
		m.ID = strings.TrimSpace(m.ID)
		if m.Provider == "" || m.ID == "" {
			return
		}
		if _, ok := n.Providers[m.Provider]; !ok {
			return
		}
		k := modelKey(m.Provider, m.ID)
		if seen[k] {
			return
		}
		seen[k] = true
		out = append(out, cloneModelConfig(m))
	}
	for _, m := range n.Models {
		add(m)
	}
	for _, pid := range SortedProviderIDs(n.Providers) {
		p := n.Providers[pid]
		for _, m := range p.Models {
			m.Provider = pid
			add(m)
		}
		if dm := strings.TrimSpace(p.DefaultModel); dm != "" {
			add(ModelConfig{ID: dm, Provider: pid})
		}
	}
	return out
}

// ModelsForProvider returns all effective models bound to providerID.
func (n NativeAgentConfig) ModelsForProvider(providerID string) []ModelConfig {
	providerID = strings.TrimSpace(providerID)
	if providerID == "" {
		return nil
	}
	var out []ModelConfig
	for _, m := range n.EffectiveModels() {
		if m.Provider == providerID {
			out = append(out, m)
		}
	}
	return out
}

// DefaultModelForProvider returns the first enabled configured model ID bound to
// providerID (including legacy provider.models and provider.defaultModel via EffectiveModels).
func (n NativeAgentConfig) DefaultModelForProvider(providerID string) string {
	for _, m := range n.ModelsForProvider(providerID) {
		if !m.Disabled && strings.TrimSpace(m.ID) != "" {
			return strings.TrimSpace(m.ID)
		}
	}
	return ""
}

// EffectiveProviderConfig returns a copy of providerID's configuration with its
// effective bound models (including top-level nativeAgent.models overrides) attached
// to Models so downstream llm.ResolveModelInfo / KnownContextWindow honor them.
func (n NativeAgentConfig) EffectiveProviderConfig(providerID string) (LLMProviderConfig, bool) {
	p, ok := n.Providers[providerID]
	if !ok {
		return LLMProviderConfig{}, false
	}
	cp := p
	if len(p.Headers) > 0 {
		cp.Headers = make(map[string]string, len(p.Headers))
		for k, v := range p.Headers {
			cp.Headers[k] = v
		}
	}
	cp.Models = n.ModelsForProvider(providerID)
	return cp, true
}

// FindModel looks up an effective model entry by (providerID, modelID).
func (n NativeAgentConfig) FindModel(providerID, modelID string) (ModelConfig, bool) {
	wantKey := modelKey(providerID, modelID)
	for _, m := range n.EffectiveModels() {
		if modelKey(m.Provider, m.ID) == wantKey {
			return m, true
		}
	}
	return ModelConfig{}, false
}

// UpsertModel inserts or updates a model entry in top-level nativeAgent.models.
func (n *NativeAgentConfig) UpsertModel(m ModelConfig) {
	m.Provider = strings.TrimSpace(m.Provider)
	m.ID = strings.TrimSpace(m.ID)
	m.Name = strings.TrimSpace(m.Name)
	wantKey := modelKey(m.Provider, m.ID)
	for i := range n.Models {
		if modelKey(n.Models[i].Provider, n.Models[i].ID) == wantKey {
			n.Models[i] = cloneModelConfig(m)
			return
		}
	}
	n.Models = append(n.Models, cloneModelConfig(m))
}

// RemoveModel deletes a model entry matching (providerID, modelID) from top-level
// nativeAgent.models and any legacy provider.models / provider.defaultModel.
func (n *NativeAgentConfig) RemoveModel(providerID, modelID string) bool {
	providerID = strings.TrimSpace(providerID)
	modelID = strings.TrimSpace(modelID)
	wantKey := modelKey(providerID, modelID)
	removed := false
	if len(n.Models) > 0 {
		kept := n.Models[:0]
		for _, m := range n.Models {
			if modelKey(m.Provider, m.ID) == wantKey {
				removed = true
				continue
			}
			kept = append(kept, m)
		}
		if len(kept) == 0 {
			n.Models = nil
		} else {
			n.Models = kept
		}
	}
	if p, ok := n.Providers[providerID]; ok {
		changed := false
		if len(p.Models) > 0 {
			kept := p.Models[:0]
			for _, m := range p.Models {
				if strings.EqualFold(strings.TrimSpace(m.ID), modelID) {
					removed = true
					changed = true
					continue
				}
				kept = append(kept, m)
			}
			if len(kept) == 0 {
				p.Models = nil
			} else {
				p.Models = kept
			}
		}
		if strings.EqualFold(strings.TrimSpace(p.DefaultModel), modelID) {
			p.DefaultModel = ""
			removed = true
			changed = true
		}
		if changed {
			n.Providers[providerID] = p
		}
	}
	if strings.TrimSpace(n.DefaultProvider) == providerID && strings.EqualFold(strings.TrimSpace(n.DefaultModel), modelID) {
		n.DefaultModel = n.DefaultModelForProvider(providerID)
		if n.DefaultModel == "" {
			n.DefaultProvider = ""
		}
	}
	return removed
}

// RemoveProviderCascade removes providerID from nativeAgent.providers, deletes all
// bound entries in nativeAgent.models, and clears defaultProvider/defaultModel if active.
// Returns the number of bound models removed.
func (n *NativeAgentConfig) RemoveProviderCascade(providerID string) int {
	providerID = strings.TrimSpace(providerID)
	removedModels := len(n.ModelsForProvider(providerID))
	delete(n.Providers, providerID)
	if len(n.Models) > 0 {
		kept := n.Models[:0]
		for _, m := range n.Models {
			if strings.TrimSpace(m.Provider) == providerID {
				continue
			}
			kept = append(kept, m)
		}
		if len(kept) == 0 {
			n.Models = nil
		} else {
			n.Models = kept
		}
	}
	if strings.TrimSpace(n.DefaultProvider) == providerID {
		n.DefaultProvider = ""
		n.DefaultModel = ""
	}
	return removedModels
}

// ResolveProviderAPIKey returns the API key for provider id from the configured
// environment variable first (allowing explicit shell/CI/direnv overrides),
// falling back to the owner-only secrets store (.agent-secrets.json or Keychain).
func ResolveProviderAPIKey(providerID string, p LLMProviderConfig, secrets map[string]string) (key string, source string) {
	if envName := strings.TrimSpace(p.APIKeyEnv); envName != "" {
		if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
			return v, "env:" + envName
		}
	}
	if v := strings.TrimSpace(secrets[providerID]); v != "" {
		return v, "secrets"
	}
	return "", ""
}

// ResolveActiveNativeProvider picks the best user-configured provider ID and model.
// It never synthesizes unconfigured preset providers.
// Preference: explicit DefaultProvider -> provider matching DefaultModel ->
// first enabled provider with API key/local endpoint that has an enabled model ->
// first enabled provider with an enabled model.
func ResolveActiveNativeProvider(na NativeAgentConfig, secrets map[string]string) (providerID string, p LLMProviderConfig, model string) {
	if len(na.Providers) == 0 {
		return "", LLMProviderConfig{}, ""
	}
	order := SortedProviderIDs(na.Providers)
	models := na.EffectiveModels()
	isReady := func(id string, cfg LLMProviderConfig) bool {
		if key, _ := ResolveProviderAPIKey(id, cfg, secrets); key != "" {
			return true
		}
		return ProviderIsLocal(cfg)
	}
	pickModelFor := func(id string) string {
		if dm := strings.TrimSpace(na.DefaultModel); dm != "" && (strings.TrimSpace(na.DefaultProvider) == "" || id == strings.TrimSpace(na.DefaultProvider)) {
			if m, found := na.FindModel(id, dm); !found || !m.Disabled {
				return dm
			}
		}
		return na.DefaultModelForProvider(id)
	}

	if dp := strings.TrimSpace(na.DefaultProvider); dp != "" {
		if cfg, ok := na.EffectiveProviderConfig(dp); ok && !cfg.Disabled {
			if m := pickModelFor(dp); m != "" {
				return dp, cfg, m
			}
		}
	}

	// If DefaultModel is specified without DefaultProvider, prefer an enabled provider
	// that explicitly declares that model (prioritizing providers with credentials).
	if dm := strings.TrimSpace(na.DefaultModel); dm != "" {
		for _, readyOnly := range []bool{true, false} {
			for _, m := range models {
				if m.Disabled || !strings.EqualFold(m.ID, dm) {
					continue
				}
				cfg, ok := na.EffectiveProviderConfig(m.Provider)
				if !ok || cfg.Disabled {
					continue
				}
				if readyOnly && !isReady(m.Provider, cfg) {
					continue
				}
				return m.Provider, cfg, m.ID
			}
		}
		for _, readyOnly := range []bool{true, false} {
			for _, id := range order {
				cfg, ok := na.EffectiveProviderConfig(id)
				if !ok || cfg.Disabled {
					continue
				}
				if readyOnly && !isReady(id, cfg) {
					continue
				}
				return id, cfg, dm
			}
		}
	}

	// Otherwise pick the first enabled provider that has an enabled model,
	// preferring providers with a resolved API key or local endpoint.
	for _, readyOnly := range []bool{true, false} {
		for _, id := range order {
			cfg, ok := na.EffectiveProviderConfig(id)
			if !ok || cfg.Disabled {
				continue
			}
			if readyOnly && !isReady(id, cfg) {
				continue
			}
			if m := na.DefaultModelForProvider(id); m != "" {
				return id, cfg, m
			}
		}
	}

	return "", LLMProviderConfig{}, ""
}

// ValidateEndpointURL validates an HTTP(S) provider or MCP endpoint URL.
func ValidateEndpointURL(raw string, field string) error {
	return validateEndpointURL(raw, field)
}

func validateEndpointURL(raw string, field string) error {
	return validateEndpointURLOptions(raw, field, false)
}

func validateEndpointURLOptions(raw string, field string, allowInsecureHTTP bool) error {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" || u.User != nil || u.Fragment != "" {
		return fmt.Errorf("%s: must be a valid HTTP(S) URL without credentials or fragments", field)
	}
	if port := u.Port(); port != "" {
		n, perr := strconv.Atoi(port)
		if perr != nil || n < 1 || n > 65535 {
			return fmt.Errorf("%s: invalid port %q", field, port)
		}
	}
	host := strings.ToLower(u.Hostname())
	if !allowInsecureHTTP && u.Scheme == "http" && host != "localhost" && host != "127.0.0.1" && host != "::1" {
		return fmt.Errorf("%s: remote endpoints must use HTTPS (set allowInsecureHTTP: true for trusted LAN endpoints)", field)
	}
	return nil
}

// ValidProviderKind reports whether kind is a supported LLM API adapter.
func ValidProviderKind(kind string) bool {
	return isValidProviderKind(kind)
}

func isValidProviderKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "anthropic", "openai-chat", "openai-responses", "gemini":
		return true
	}
	return false
}

func validateModelConfig(prefix string, mc ModelConfig) error {
	if strings.TrimSpace(mc.ID) == "" {
		return fmt.Errorf("%s: model id must not be empty", prefix)
	}
	if mc.ContextWindow != 0 && (mc.ContextWindow < 8192 || mc.ContextWindow > 2000000) {
		return fmt.Errorf("%s.%s: contextWindow must be between 8192 and 2000000", prefix, mc.ID)
	}
	if mc.MaxOutputTokens != 0 && (mc.MaxOutputTokens < 256 || mc.MaxOutputTokens > 200000) {
		return fmt.Errorf("%s.%s: maxOutputTokens must be between 256 and 200000", prefix, mc.ID)
	}
	if mc.InputPricePerMTok < 0 || mc.OutputPricePerMTok < 0 || mc.CacheReadPricePerMTok < 0 || mc.CacheWritePricePerMTok < 0 {
		return fmt.Errorf("%s.%s: token prices must be non-negative", prefix, mc.ID)
	}
	return nil
}

func (c *Config) normalizeNativeAgent() error {
	na := &c.NativeAgent
	for id, p := range na.Providers {
		if strings.TrimSpace(id) == "" {
			return fmt.Errorf("nativeAgent.providers: empty provider key")
		}
		p = hydrateLegacyProviderFromPreset(id, p)
		p.Preset = strings.ToLower(strings.TrimSpace(p.Preset))
		if !ValidProviderPreset(p.Preset) {
			return fmt.Errorf("nativeAgent.providers.%s: preset must be anthropic, openai, gemini, deepseek, ollama, or custom", id)
		}
		p.Kind = strings.ToLower(strings.TrimSpace(p.Kind))
		if !p.Disabled && !isValidProviderKind(p.Kind) {
			return fmt.Errorf("nativeAgent.providers.%s: kind must be anthropic, openai-chat, openai-responses, or gemini", id)
		}
		if err := validateEndpointURLOptions(p.BaseURL, fmt.Sprintf("nativeAgent.providers.%s.baseURL", id), p.AllowInsecureHTTP); err != nil {
			return err
		}
		if p.TimeoutSec < 0 || p.TimeoutSec > 600 {
			return fmt.Errorf("nativeAgent.providers.%s: timeoutSec must be between 0 and 600", id)
		}
		if p.ContextWindow != 0 && (p.ContextWindow < 8192 || p.ContextWindow > 2000000) {
			return fmt.Errorf("nativeAgent.providers.%s: contextWindow must be between 8192 and 2000000", id)
		}
		if p.MaxOutputTokens != 0 && (p.MaxOutputTokens < 256 || p.MaxOutputTokens > 200000) {
			return fmt.Errorf("nativeAgent.providers.%s: maxOutputTokens must be between 256 and 200000", id)
		}
		for _, mc := range p.Models {
			if err := validateModelConfig(fmt.Sprintf("nativeAgent.providers.%s.models", id), mc); err != nil {
				return err
			}
		}
		if p.APIKeyEnv != "" && strings.ContainsAny(p.APIKeyEnv, "=\x00 \t\r\n") {
			return fmt.Errorf("nativeAgent.providers.%s: invalid apiKeyEnv %q", id, p.APIKeyEnv)
		}
		for hk, hv := range p.Headers {
			if strings.TrimSpace(hk) == "" || strings.ContainsAny(hk, "\r\n\x00:") || strings.ContainsAny(hv, "\r\n\x00") {
				return fmt.Errorf("nativeAgent.providers.%s: invalid header %q", id, hk)
			}
		}
		if normTTL, ok := NormalizePromptCacheTTL(p.PromptCacheTTL); ok {
			p.PromptCacheTTL = normTTL
		} else {
			return fmt.Errorf("nativeAgent.providers.%s.promptCacheTTL must be 5m, 1h, or auto", id)
		}
		na.Providers[id] = p
	}
	seenModels := make(map[string]bool, len(na.Models))
	for i := range na.Models {
		na.Models[i].ID = strings.TrimSpace(na.Models[i].ID)
		na.Models[i].Provider = strings.TrimSpace(na.Models[i].Provider)
		na.Models[i].Name = strings.TrimSpace(na.Models[i].Name)
		mc := na.Models[i]
		if err := validateModelConfig(fmt.Sprintf("nativeAgent.models[%d]", i), mc); err != nil {
			return err
		}
		if mc.Provider == "" {
			return fmt.Errorf("nativeAgent.models[%d] (%s): provider is required", i, mc.ID)
		}
		mk := modelKey(mc.Provider, mc.ID)
		if seenModels[mk] {
			return fmt.Errorf("nativeAgent.models: duplicate model %q for provider %q", mc.ID, mc.Provider)
		}
		seenModels[mk] = true
		if _, ok := na.Providers[mc.Provider]; !ok {
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("nativeAgent.models[%d] (%s) references unknown provider %q", i, mc.ID, mc.Provider))
		}
	}
	if normTTL, ok := NormalizePromptCacheTTL(na.PromptCacheTTL); ok {
		na.PromptCacheTTL = normTTL
	} else {
		return fmt.Errorf("nativeAgent.promptCacheTTL must be 5m, 1h, or auto")
	}
	if normDef, ok := NormalizeMCPDeferredLoading(na.MCPDeferredLoading); ok {
		na.MCPDeferredLoading = normDef
	} else {
		return fmt.Errorf("nativeAgent.mcpDeferredLoading must be auto, always, or never")
	}
	if normMode, ok := NormalizeAgentMode(na.DefaultMode); ok {
		na.DefaultMode = normMode
	} else {
		return fmt.Errorf("nativeAgent.defaultMode must be auto, plan, ask, or bypass")
	}
	if na.ContextWindow != 0 && (na.ContextWindow < 8192 || na.ContextWindow > 2000000) {
		return fmt.Errorf("nativeAgent.contextWindow must be between 8192 and 2000000")
	}
	if na.MaxOutputTokens != 0 && (na.MaxOutputTokens < 256 || na.MaxOutputTokens > 200000) {
		return fmt.Errorf("nativeAgent.maxOutputTokens must be between 256 and 200000")
	}
	if dp := strings.TrimSpace(na.DefaultProvider); dp != "" {
		if p, ok := na.Providers[dp]; !ok {
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("nativeAgent.defaultProvider %q not found in providers; falling back automatically", dp))
		} else if p.Disabled {
			c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("nativeAgent.defaultProvider %q is disabled; falling back automatically", dp))
		}
	}
	if normEffort, ok := NormalizeReasoningEffort(na.ReasoningEffort); ok {
		na.ReasoningEffort = normEffort
	} else {
		return fmt.Errorf("nativeAgent.reasoningEffort must be off, low, medium, high, or max")
	}
	if na.MaxStepsPerTurn < 0 || na.MaxStepsPerTurn > MaxStepsPerTurnLimit {
		return fmt.Errorf("nativeAgent.maxStepsPerTurn must be between 0 (unlimited) and %d", MaxStepsPerTurnLimit)
	}
	if na.MaxCostUSDPerTurn < 0 || na.MaxCostUSDPerTurn > 1000 {
		return fmt.Errorf("nativeAgent.maxCostUSDPerTurn must be between 0 and 1000")
	}
	if na.CompactionThreshold != 0 && (na.CompactionThreshold < 0.40 || na.CompactionThreshold > 0.95) {
		return fmt.Errorf("nativeAgent.compactionThreshold must be between 0.40 and 0.95")
	}
	switch strings.ToLower(strings.TrimSpace(na.SensitiveFilePolicy)) {
	case "", "confirm", "block", "allow":
	default:
		return fmt.Errorf("nativeAgent.sensitiveFilePolicy must be confirm, block, or allow")
	}
	if na.PermissionTimeoutSec < 0 || na.PermissionTimeoutSec > 3600 {
		return fmt.Errorf("nativeAgent.permissionTimeoutSec must be between 0 and 3600")
	}
	if err := validateAgentHooks("nativeAgent.hooks", na.Hooks); err != nil {
		return err
	}
	if !ValidThinkingDisplay(na.UI.ThinkingDisplay) {
		return fmt.Errorf("nativeAgent.ui.thinkingDisplay must be stream_collapse, collapsed, expanded, or hidden")
	}
	na.UI.ThinkingDisplay = strings.ToLower(strings.TrimSpace(na.UI.ThinkingDisplay))
	for id, m := range na.MCPServers {
		if err := ValidateMCPServerConfig(id, m); err != nil {
			return err
		}
	}
	return nil
}

// ValidateMCPServerConfig checks one MCP server entry for structural and URL safety.
func ValidateMCPServerConfig(id string, m MCPServerConfig) error {
	if strings.TrimSpace(id) == "" {
		return fmt.Errorf("nativeAgent.mcpServers: empty server key")
	}
	tr := m.EffectiveTransport()
	if !m.Disabled {
		if tr == "http" {
			if strings.TrimSpace(m.URL) == "" {
				return fmt.Errorf("nativeAgent.mcpServers.%s: url is required for http transport", id)
			}
			if err := validateEndpointURL(m.URL, fmt.Sprintf("nativeAgent.mcpServers.%s.url", id)); err != nil {
				return err
			}
		} else if strings.TrimSpace(m.Command) == "" {
			return fmt.Errorf("nativeAgent.mcpServers.%s: command is required for stdio transport", id)
		}
	}
	if m.TimeoutSec < 0 || m.TimeoutSec > 300 {
		return fmt.Errorf("nativeAgent.mcpServers.%s: timeoutSec must be between 0 and 300", id)
	}
	for k, v := range m.Env {
		if strings.TrimSpace(k) == "" || strings.ContainsAny(k, "=\x00\r\n") || strings.ContainsRune(v, 0) {
			return fmt.Errorf("nativeAgent.mcpServers.%s: invalid env key %q", id, k)
		}
	}
	for hk, hv := range m.Headers {
		if strings.TrimSpace(hk) == "" || strings.ContainsAny(hk, "\r\n\x00:") || strings.ContainsAny(hv, "\r\n\x00") {
			return fmt.Errorf("nativeAgent.mcpServers.%s: invalid header %q", id, hk)
		}
	}
	return nil
}

// DiscoveredMCPServer represents an MCP server declaration together with its config source.
type DiscoveredMCPServer struct {
	ID           string
	Source       string // "global" | "workspace:.dodo/mcp.json" | "workspace:.dodo/mcp.json" | "workspace:.mcp.json"
	BindingScope string // canonical workspace identity for non-global entries (empty for global)
	Config       MCPServerConfig
	Error        string
}

// EffectiveSource returns the normalized config source ("global" when empty).
func (d DiscoveredMCPServer) EffectiveSource() string {
	s := strings.TrimSpace(d.Source)
	if s == "" {
		return "global"
	}
	return s
}

// EffectiveBindingScope returns the scope binding key (always empty for global entries).
func (d DiscoveredMCPServer) EffectiveBindingScope() string {
	if d.EffectiveSource() == "global" {
		return ""
	}
	return strings.TrimSpace(d.BindingScope)
}

// MCPTargetIdentity returns a deterministic canonical description of an MCP server's
// connection target: normalized HTTP(S) URL for http transport, or command + args + workDir
// for stdio transport.
func MCPTargetIdentity(cfg MCPServerConfig) string {
	if cfg.EffectiveTransport() == "http" {
		raw := strings.TrimSpace(cfg.URL)
		if u, err := url.Parse(raw); err == nil && u.Scheme != "" && u.Host != "" {
			scheme := strings.ToLower(u.Scheme)
			host := strings.ToLower(u.Hostname())
			port := u.Port()
			if (scheme == "https" && port == "443") || (scheme == "http" && port == "80") {
				port = ""
			}
			hostPort := host
			if strings.Contains(host, ":") {
				hostPort = "[" + host + "]"
			}
			if port != "" {
				hostPort += ":" + port
			}
			out := "http:" + scheme + "://" + hostPort + u.EscapedPath()
			if u.RawQuery != "" {
				out += "?" + u.RawQuery
			}
			return out
		}
		return "http:" + raw
	}
	args := cfg.Args
	if args == nil {
		args = []string{}
	}
	b, _ := json.Marshal(struct {
		Command string   `json:"command"`
		Args    []string `json:"args"`
	}{
		Command: strings.TrimSpace(cfg.Command),
		Args:    args,
	})
	return "stdio:" + string(b)
}

// MCPSecretBindingKey returns the deterministic binding key tying saved MCP credentials
// to a specific server ID, config source, workspace scope (for non-global entries), and
// connection target (URL or stdio command/args/workDir).
func MCPSecretBindingKey(entry DiscoveredMCPServer) string {
	b, _ := json.Marshal(struct {
		ID     string `json:"id"`
		Source string `json:"source"`
		Scope  string `json:"scope,omitempty"`
		Target string `json:"target"`
	}{
		ID:     strings.TrimSpace(entry.ID),
		Source: entry.EffectiveSource(),
		Scope:  entry.EffectiveBindingScope(),
		Target: MCPTargetIdentity(entry.Config),
	})
	sum := sha256.Sum256(b)
	return "v1:" + hex.EncodeToString(sum[:16])
}

// BoundMCPSecret stores owner-only MCP credentials bound to a specific server ID,
// config source, workspace scope, and connection target. If the server is overridden
// by another config source or its connection target changes, the binding no longer
// matches and saved credentials are withheld until re-bound.
type BoundMCPSecret struct {
	ServerID string            `json:"serverId"`
	Source   string            `json:"source"`
	Scope    string            `json:"scope,omitempty"`
	Target   string            `json:"target"`
	Secrets  map[string]string `json:"secrets,omitempty"`
}

// BoundMCPSecretMatchesEntryIdentity reports whether rec belongs to the same
// logical MCP server declaration (ServerID, Source, and canonical Scope),
// ignoring Target so Rebind/Clear only affect the intended server and never
// clobber a same-named server in global config or another workspace.
func BoundMCPSecretMatchesEntryIdentity(rec BoundMCPSecret, entry DiscoveredMCPServer) bool {
	return strings.TrimSpace(rec.ServerID) == strings.TrimSpace(entry.ID) &&
		strings.TrimSpace(rec.Source) == entry.EffectiveSource() &&
		strings.TrimSpace(rec.Scope) == entry.EffectiveBindingScope()
}

// ResolveBoundMCPSecrets returns a cloned copy of credentials bound to entry's exact
// (ID, source, workspace scope, connection target). When no exact match exists but
// another bound credential record exists for the same ServerID, rebindRequired is true.
func ResolveBoundMCPSecrets(entry DiscoveredMCPServer, store map[string]BoundMCPSecret) (secrets map[string]string, rebindRequired bool) {
	wantID := strings.TrimSpace(entry.ID)
	if len(store) == 0 || wantID == "" {
		return nil, false
	}
	key := MCPSecretBindingKey(entry)
	wantSource := entry.EffectiveSource()
	wantScope := entry.EffectiveBindingScope()
	wantTarget := MCPTargetIdentity(entry.Config)
	if rec, ok := store[key]; ok {
		if strings.TrimSpace(rec.ServerID) == wantID &&
			rec.Source == wantSource &&
			rec.Scope == wantScope &&
			rec.Target == wantTarget &&
			len(rec.Secrets) > 0 {
			out := make(map[string]string, len(rec.Secrets))
			for k, v := range rec.Secrets {
				out[k] = v
			}
			return out, false
		}
	}
	for _, rec := range store {
		if strings.TrimSpace(rec.ServerID) == wantID && len(rec.Secrets) > 0 {
			return nil, true
		}
	}
	return nil, false
}

// SetBoundMCPSecret stores secretKey=secretVal bound to entry's current source and target.
func SetBoundMCPSecret(store map[string]BoundMCPSecret, entry DiscoveredMCPServer, secretKey, secretVal string) map[string]BoundMCPSecret {
	if store == nil {
		store = make(map[string]BoundMCPSecret)
	}
	key := MCPSecretBindingKey(entry)
	rec := store[key]
	rec.ServerID = strings.TrimSpace(entry.ID)
	rec.Source = entry.EffectiveSource()
	rec.Scope = entry.EffectiveBindingScope()
	rec.Target = MCPTargetIdentity(entry.Config)
	nextSecrets := make(map[string]string, len(rec.Secrets)+1)
	for k, v := range rec.Secrets {
		nextSecrets[k] = v
	}
	nextSecrets[strings.TrimSpace(secretKey)] = strings.TrimSpace(secretVal)
	rec.Secrets = nextSecrets
	store[key] = rec
	return store
}

// DeleteBoundMCPSecret removes credentials bound specifically to entry's source and target.
func DeleteBoundMCPSecret(store map[string]BoundMCPSecret, entry DiscoveredMCPServer) {
	if store == nil {
		return
	}
	delete(store, MCPSecretBindingKey(entry))
}

// CloneMCPServerConfig returns a deep copy of m with independent slices and maps.
func CloneMCPServerConfig(m MCPServerConfig) MCPServerConfig {
	out := m
	if len(m.Args) > 0 {
		out.Args = append([]string(nil), m.Args...)
	} else {
		out.Args = nil
	}
	if len(m.Env) > 0 {
		out.Env = make(map[string]string, len(m.Env))
		for k, v := range m.Env {
			out.Env[k] = v
		}
	} else {
		out.Env = nil
	}
	if len(m.Headers) > 0 {
		out.Headers = make(map[string]string, len(m.Headers))
		for k, v := range m.Headers {
			out.Headers[k] = v
		}
	} else {
		out.Headers = nil
	}
	return out
}

// CloneMCPServersMap returns a deep copy of an MCP server configuration map.
func CloneMCPServersMap(m map[string]MCPServerConfig) map[string]MCPServerConfig {
	if m == nil {
		return nil
	}
	out := make(map[string]MCPServerConfig, len(m))
	for id, cfg := range m {
		out[id] = CloneMCPServerConfig(cfg)
	}
	return out
}

// CloneNativeAgentConfig returns a deep copy of na safe to pass across goroutines.
func CloneNativeAgentConfig(na NativeAgentConfig) NativeAgentConfig {
	out := na
	cloneBool := func(p *bool) *bool {
		if p == nil {
			return nil
		}
		v := *p
		return &v
	}
	out.Enabled = cloneBool(na.Enabled)
	out.AutoCompact = cloneBool(na.AutoCompact)
	out.EnableRepoMap = cloneBool(na.EnableRepoMap)
	out.RequireCommandPermission = cloneBool(na.RequireCommandPermission)
	out.UI.ShowToolArgs = cloneBool(na.UI.ShowToolArgs)
	out.UI.ShowTimestamps = cloneBool(na.UI.ShowTimestamps)
	if len(na.FallbackModels) > 0 {
		out.FallbackModels = append([]FallbackTarget(nil), na.FallbackModels...)
	} else {
		out.FallbackModels = nil
	}
	if na.Providers != nil {
		out.Providers = make(map[string]LLMProviderConfig, len(na.Providers))
		for id, p := range na.Providers {
			cp := p
			if len(p.Models) > 0 {
				cp.Models = append([]ModelConfig(nil), p.Models...)
				for i := range cp.Models {
					if cp.Models[i].SupportsThinking != nil {
						v := *cp.Models[i].SupportsThinking
						cp.Models[i].SupportsThinking = &v
					}
					if cp.Models[i].SupportsTools != nil {
						v := *cp.Models[i].SupportsTools
						cp.Models[i].SupportsTools = &v
					}
				}
			} else {
				cp.Models = nil
			}
			if len(p.Headers) > 0 {
				cp.Headers = make(map[string]string, len(p.Headers))
				for hk, hv := range p.Headers {
					cp.Headers[hk] = hv
				}
			} else {
				cp.Headers = nil
			}
			out.Providers[id] = cp
		}
	}
	if len(na.Models) > 0 {
		out.Models = make([]ModelConfig, len(na.Models))
		for i, m := range na.Models {
			out.Models[i] = cloneModelConfig(m)
		}
	} else {
		out.Models = nil
	}
	if len(na.Hooks) > 0 {
		out.Hooks = make([]AgentHookConfig, len(na.Hooks))
		for i, h := range na.Hooks {
			cp := h
			if len(h.Args) > 0 {
				cp.Args = append([]string(nil), h.Args...)
			} else {
				cp.Args = nil
			}
			out.Hooks[i] = cp
		}
	} else {
		out.Hooks = nil
	}
	out.MCPServers = CloneMCPServersMap(na.MCPServers)
	if len(na.Skills.ExtraDirs) > 0 {
		out.Skills.ExtraDirs = append([]string(nil), na.Skills.ExtraDirs...)
	} else {
		out.Skills.ExtraDirs = nil
	}
	if len(na.Skills.Disabled) > 0 {
		out.Skills.Disabled = append([]string(nil), na.Skills.Disabled...)
	} else {
		out.Skills.Disabled = nil
	}
	return out
}

// CloneAgentMCPSecrets returns a deep copy of bound MCP secrets safe to pass across goroutines.
func CloneAgentMCPSecrets(m map[string]BoundMCPSecret) map[string]BoundMCPSecret {
	if m == nil {
		return nil
	}
	out := make(map[string]BoundMCPSecret, len(m))
	for k, rec := range m {
		cp := rec
		if len(rec.Secrets) > 0 {
			cp.Secrets = make(map[string]string, len(rec.Secrets))
			for sk, sv := range rec.Secrets {
				cp.Secrets[sk] = sv
			}
		} else {
			cp.Secrets = nil
		}
		out[k] = cp
	}
	return out
}

// IsLocalFolderTrusted reports whether local directory dir matches or lies inside
// any local folder recorded in trustedFolders (matching TUI workspace trust semantics).
func IsLocalFolderTrusted(trustedFolders []string, dir string) bool {
	dir = strings.TrimSpace(dir)
	if dir == "" || strings.HasPrefix(dir, "ssh://") || len(trustedFolders) == 0 {
		return false
	}
	canon := func(p string) string {
		if abs, err := filepath.Abs(p); err == nil {
			p = abs
		}
		p = filepath.Clean(p)
		if real, err := filepath.EvalSymlinks(p); err == nil {
			p = filepath.Clean(real)
		}
		return p
	}
	target := canon(dir)
	for _, tf := range trustedFolders {
		tf = strings.TrimSpace(tf)
		if tf == "" || strings.HasPrefix(tf, "ssh://") {
			continue
		}
		base := canon(tf)
		rel, err := filepath.Rel(base, target)
		if err == nil && (rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)))) {
			return true
		}
	}
	return false
}

// ParseMCPConfigFile parses a project-level .mcp.json or .dodo/mcp.json file.
// It accepts standard {"mcpServers": {...}} (and falls back to {"servers": {...}}).
func ParseMCPConfigFile(data []byte, source string) ([]DiscoveredMCPServer, error) {
	var raw struct {
		MCPServers map[string]MCPServerConfig `json:"mcpServers"`
		Servers    map[string]MCPServerConfig `json:"servers"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return nil, fmt.Errorf("parse %s: %w", source, err)
	}
	entries := raw.MCPServers
	if len(entries) == 0 && len(raw.Servers) > 0 {
		entries = raw.Servers
	}
	if len(entries) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(entries))
	for id := range entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]DiscoveredMCPServer, 0, len(ids))
	for _, id := range ids {
		cfg := entries[id]
		item := DiscoveredMCPServer{
			ID:     id,
			Source: source,
			Config: cfg,
		}
		if err := ValidateMCPServerConfig(id, cfg); err != nil {
			item.Error = err.Error()
		}
		out = append(out, item)
	}
	return out, nil
}

// ParseProjectConfigMCPServers extracts workspace-scoped nativeAgent.mcpServers
// declarations from a project .dodo/config.json(c) file without promoting them
// into global scope.
func ParseProjectConfigMCPServers(data []byte, source string) ([]DiscoveredMCPServer, error) {
	if len(strings.TrimSpace(string(data))) == 0 {
		return nil, nil
	}
	var root map[string]json.RawMessage
	if err := UnmarshalJSONC(source, data, &root); err != nil {
		return nil, fmt.Errorf("parse %s: %w", source, err)
	}
	var naRaw json.RawMessage
	naMatches := 0
	for k, v := range root {
		if strings.EqualFold(k, "nativeAgent") {
			naMatches++
			naRaw = v
		}
	}
	if naMatches > 1 {
		return nil, fmt.Errorf("parse %s: duplicate case-colliding nativeAgent key", source)
	}
	if len(naRaw) == 0 {
		return nil, nil
	}
	var naObj map[string]json.RawMessage
	if err := json.Unmarshal(naRaw, &naObj); err != nil {
		return nil, fmt.Errorf("parse %s nativeAgent: %w", source, err)
	}
	var mcpRaw json.RawMessage
	mcpMatches := 0
	for k, v := range naObj {
		if strings.EqualFold(k, "mcpServers") {
			mcpMatches++
			mcpRaw = v
		}
	}
	if mcpMatches > 1 {
		return nil, fmt.Errorf("parse %s: duplicate case-colliding nativeAgent.mcpServers key", source)
	}
	if len(mcpRaw) == 0 {
		return nil, nil
	}
	var entries map[string]MCPServerConfig
	if err := json.Unmarshal(mcpRaw, &entries); err != nil {
		return nil, fmt.Errorf("parse %s nativeAgent.mcpServers: %w", source, err)
	}
	if len(entries) == 0 {
		return nil, nil
	}
	ids := make([]string, 0, len(entries))
	for id := range entries {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]DiscoveredMCPServer, 0, len(ids))
	for _, id := range ids {
		cfg := entries[id]
		item := DiscoveredMCPServer{
			ID:     id,
			Source: source,
			Config: cfg,
		}
		if err := ValidateMCPServerConfig(id, cfg); err != nil {
			item.Error = err.Error()
		}
		out = append(out, item)
	}
	return out, nil
}

// MergeMCPServers merges global config.json MCP servers with workspace-discovered
// entries in deterministic order. Later entries override earlier ones by server ID.
func MergeMCPServers(global map[string]MCPServerConfig, workspace ...[]DiscoveredMCPServer) []DiscoveredMCPServer {
	byID := make(map[string]DiscoveredMCPServer, len(global))
	for id, cfg := range global {
		entry := DiscoveredMCPServer{
			ID:     id,
			Source: "global",
			Config: cfg,
		}
		if err := ValidateMCPServerConfig(id, cfg); err != nil {
			entry.Error = err.Error()
		}
		byID[id] = entry
	}
	for _, list := range workspace {
		for _, item := range list {
			if strings.TrimSpace(item.ID) == "" {
				continue
			}
			byID[item.ID] = item
		}
	}
	ids := make([]string, 0, len(byID))
	for id := range byID {
		ids = append(ids, id)
	}
	sort.Strings(ids)
	out := make([]DiscoveredMCPServer, 0, len(ids))
	for _, id := range ids {
		out = append(out, byID[id])
	}
	return out
}

// AgentSecretsBundle holds owner-only credentials stored in .agent-secrets.json (0600).
type AgentSecretsBundle struct {
	Providers  map[string]string         `json:"providers,omitempty"`
	MCPSecrets map[string]BoundMCPSecret `json:"mcpSecrets,omitempty"`
}

// AgentSecretsPath returns the owner-only sidecar file storing Native Agent API keys.
func AgentSecretsPath(configPath string) string {
	return configPath + ".agent-secrets.json"
}

// LoadAllAgentSecrets reads provider API keys and bound MCP server secrets from the owner-only sidecar file.
func LoadAllAgentSecrets(configPath string) (AgentSecretsBundle, error) {
	bundle, _, err := loadAllAgentSecretsWithWarnings(configPath)
	return bundle, err
}

func loadAllAgentSecretsWithWarnings(configPath string) (AgentSecretsBundle, []string, error) {
	if strings.TrimSpace(configPath) == "" {
		return AgentSecretsBundle{}, nil, nil
	}
	var warnings []string
	if warn, insecure := CheckAgentSecretsPermissions(configPath); insecure {
		warnings = append(warnings, warn)
	}
	secPath := ResolveReadableAgentSecretsPath(configPath)
	data, err := os.ReadFile(secPath)
	if os.IsNotExist(err) {
		return AgentSecretsBundle{}, warnings, nil
	}
	if err != nil {
		return AgentSecretsBundle{}, warnings, fmt.Errorf("read agent secrets: %w", err)
	}
	bundle, err := decodeAgentSecretsJSON(data)
	return bundle, warnings, err
}

func cleanProviderSecrets(providers map[string]string) (map[string]string, error) {
	cleaned := make(map[string]string, len(providers))
	for k, v := range providers {
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if k == "" || v == "" {
			continue
		}
		if strings.ContainsAny(k, "\r\n\x00") || len(k) > 256 {
			return nil, fmt.Errorf("invalid provider secret key %q", k)
		}
		if strings.ContainsAny(v, "\r\n\x00") || len(v) > 4096 {
			return nil, fmt.Errorf("invalid API key for provider %q", k)
		}
		cleaned[k] = v
	}
	return cleaned, nil
}

func cleanBoundMCPSecrets(mcpSecrets map[string]BoundMCPSecret) (map[string]BoundMCPSecret, error) {
	cleaned := make(map[string]BoundMCPSecret, len(mcpSecrets))
	for bindKey, rec := range mcpSecrets {
		bindKey = strings.TrimSpace(bindKey)
		rec.ServerID = strings.TrimSpace(rec.ServerID)
		rec.Source = strings.TrimSpace(rec.Source)
		rec.Scope = strings.TrimSpace(rec.Scope)
		rec.Target = strings.TrimSpace(rec.Target)
		if bindKey == "" || rec.ServerID == "" || rec.Source == "" || rec.Target == "" || len(rec.Secrets) == 0 {
			continue
		}
		sub := make(map[string]string, len(rec.Secrets))
		for hk, hv := range rec.Secrets {
			hk = strings.TrimSpace(hk)
			hv = strings.TrimSpace(hv)
			if hk == "" || hv == "" {
				continue
			}
			if strings.ContainsAny(hk, "\r\n\x00:") || strings.ContainsAny(hv, "\r\n\x00") || len(hv) > 4096 {
				return nil, fmt.Errorf("invalid secret %q for MCP server %q", hk, rec.ServerID)
			}
			sub[hk] = hv
		}
		if len(sub) > 0 {
			rec.Secrets = sub
			cleaned[bindKey] = rec
		}
	}
	return cleaned, nil
}

// SaveAllAgentSecrets atomically writes provider API keys and bound MCP server secrets with 0600 permissions.
func SaveAllAgentSecrets(configPath string, bundle AgentSecretsBundle) error {
	if strings.TrimSpace(configPath) == "" {
		return fmt.Errorf("config path is required")
	}
	cleanedProviders, err := cleanProviderSecrets(bundle.Providers)
	if err != nil {
		return err
	}
	cleanedMCP, err := cleanBoundMCPSecrets(bundle.MCPSecrets)
	if err != nil {
		return err
	}
	changes := map[string]any{
		"providers":  cleanedProviders,
		"mcpSecrets": cleanedMCP,
	}
	return saveSettingsMode(AgentSecretsPath(configPath), changes, true)
}

// LoadAgentSecrets reads provider API keys from the owner-only sidecar file.
func LoadAgentSecrets(configPath string) (map[string]string, error) {
	bundle, err := LoadAllAgentSecrets(configPath)
	if err != nil {
		return nil, err
	}
	return bundle.Providers, nil
}

// SaveAgentSecrets atomically updates only the "providers" section of the 0600
// secrets sidecar under both intra-process and cross-process locks, preserving
// "mcpSecrets" (including migrating from a legacy config.json sidecar when
// switching to config.jsonc) without lock-free reads or silent error drops.
func SaveAgentSecrets(configPath string, secrets map[string]string) error {
	if strings.TrimSpace(configPath) == "" {
		return fmt.Errorf("config path is required")
	}
	cleaned, err := cleanProviderSecrets(secrets)
	if err != nil {
		return err
	}
	return patchSecretsSectionWithLegacySeed(
		AgentSecretsPath(configPath),
		ResolveReadableAgentSecretsPath(configPath),
		[]JSONCPatch{{Path: []string{"providers"}, Value: cleaned}},
	)
}

// SaveAgentMCPSecrets atomically updates only the "mcpSecrets" section of the
// 0600 secrets sidecar under both intra-process and cross-process locks,
// preserving "providers" (including migrating from a legacy config.json sidecar
// when switching to config.jsonc) without lock-free reads or silent error drops.
func SaveAgentMCPSecrets(configPath string, mcpSecrets map[string]BoundMCPSecret) error {
	if strings.TrimSpace(configPath) == "" {
		return fmt.Errorf("config path is required")
	}
	cleaned, err := cleanBoundMCPSecrets(mcpSecrets)
	if err != nil {
		return err
	}
	return patchSecretsSectionWithLegacySeed(
		AgentSecretsPath(configPath),
		ResolveReadableAgentSecretsPath(configPath),
		[]JSONCPatch{{Path: []string{"mcpSecrets"}, Value: cleaned}},
	)
}

// UpdateAgentMCPSecrets atomically reads, mutates, sanitizes, and persists only
// the "mcpSecrets" section inside process + cross-process locks while leaving
// "providers" intact.
func UpdateAgentMCPSecrets(configPath string, mutate func(map[string]BoundMCPSecret) map[string]BoundMCPSecret) (map[string]BoundMCPSecret, error) {
	var result map[string]BoundMCPSecret
	err := updateSettingsMode(AgentSecretsPath(configPath), true, func(settings map[string]json.RawMessage) error {
		cur := make(map[string]BoundMCPSecret)
		for existing, raw := range settings {
			if strings.EqualFold(existing, "mcpSecrets") {
				var parsed map[string]BoundMCPSecret
				if err := json.Unmarshal(raw, &parsed); err == nil {
					cur = parsed
				}
				if existing != "mcpSecrets" {
					delete(settings, existing)
				}
			}
		}
		next := mutate(cur)
		cleaned, err := cleanBoundMCPSecrets(next)
		if err != nil {
			return err
		}
		encoded, err := json.Marshal(cleaned)
		if err != nil {
			return err
		}
		settings["mcpSecrets"] = encoded
		result = CloneAgentMCPSecrets(cleaned)
		return nil
	})
	if err != nil {
		return nil, err
	}
	return result, nil
}

// ValidateNativeAgent validates a NativeAgentConfig with the same normalization
// rules used by Config.Load, so callers can reject invalid edits before persisting to disk.
func ValidateNativeAgent(na NativeAgentConfig) error {
	raw, err := json.Marshal(na)
	if err != nil {
		return fmt.Errorf("encode nativeAgent config: %w", err)
	}
	c := Default()
	if err := json.Unmarshal(raw, &c.NativeAgent); err != nil {
		return fmt.Errorf("parse nativeAgent config: %w", err)
	}
	return c.normalizeNativeAgent()
}

// SaveNativeAgent persists the non-secret nativeAgent configuration atomically.
func SaveNativeAgent(configPath string, na NativeAgentConfig) error {
	if err := ValidateNativeAgent(na); err != nil {
		return err
	}
	return saveSettings(configPath, map[string]any{"nativeAgent": na})
}

// UpdateNativeAgentConfig reads the latest nativeAgent section on disk, applies
// mutate, validates the resulting configuration, and atomically writes it back
// while preserving sibling top-level keys.
func UpdateNativeAgentConfig(configPath string, mutate func(na *NativeAgentConfig) error) error {
	return updateSettingsMode(configPath, false, func(settings map[string]json.RawMessage) error {
		var na NativeAgentConfig
		for existing, raw := range settings {
			if strings.EqualFold(existing, "nativeAgent") {
				if err := json.Unmarshal(raw, &na); err != nil {
					return fmt.Errorf("parse nativeAgent config: %w", err)
				}
				if existing != "nativeAgent" {
					delete(settings, existing)
				}
			}
		}
		if na.Providers == nil {
			na.Providers = map[string]LLMProviderConfig{}
		}
		if err := mutate(&na); err != nil {
			return err
		}
		if len(na.Providers) == 0 {
			na.Providers = nil
		}
		if len(na.Models) == 0 {
			na.Models = nil
		}
		if err := ValidateNativeAgent(na); err != nil {
			return err
		}
		encoded, err := json.Marshal(na)
		if err != nil {
			return err
		}
		settings["nativeAgent"] = encoded
		return nil
	})
}
