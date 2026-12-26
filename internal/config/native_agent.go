package config

import (
	"fmt"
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

// ModelConfig belongs to a provider. Provider is populated for cross-provider lookups.
type ModelConfig struct {
	ID                     string  `json:"id"`
	Provider               string  `json:"provider,omitempty"`
	Name                   string  `json:"name,omitempty"`
	ContextWindow          int     `json:"contextWindow,omitempty"`
	MaxInputTokens         int     `json:"maxInputTokens,omitempty"`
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

// LLMProviderConfig owns a connection and its models.
// API keys are intentionally excluded from config.json; use APIKeyEnv or the
// owner-only .agent-secrets.json sidecar file.
type LLMProviderConfig struct {
	Kind              string            `json:"kind,omitempty"` // "anthropic" | "openai-chat" | "openai-responses" | "gemini"
	Name              string            `json:"name,omitempty"`
	BaseURL           string            `json:"baseURL,omitempty"`
	APIKeyEnv         string            `json:"apiKeyEnv,omitempty"`
	DefaultModel      string            `json:"defaultModel,omitempty"` // Read-only legacy input.
	ContextWindow     int               `json:"contextWindow,omitempty"`
	MaxInputTokens    int               `json:"maxInputTokens,omitempty"`
	MaxOutputTokens   int               `json:"maxOutputTokens,omitempty"`
	Models            []ModelConfig     `json:"models,omitempty"`
	Headers           map[string]string `json:"headers,omitempty"`
	UseSSHNetwork     bool              `json:"useSSHNetwork,omitempty"`
	AllowInsecureHTTP bool              `json:"allowInsecureHTTP,omitempty"`
	TimeoutSec        int               `json:"timeoutSec,omitempty"`
	PromptCacheTTL    string            `json:"promptCacheTTL,omitempty"`  // "" | "5m" | "1h" | "24h" | "auto"
	MessageCacheTTL   string            `json:"messageCacheTTL,omitempty"` // "" | "5m" | "1h"
	PromptCacheKey    *bool             `json:"promptCacheKey,omitempty"`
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

// NativeWebConfig controls the native HTTP tools independently of skill discovery.
type NativeWebConfig struct {
	Enabled           *bool  `json:"enabled,omitempty"`
	SearchProvider    string `json:"searchProvider,omitempty"`
	RequirePermission bool   `json:"requirePermission,omitempty"`
	TimeoutSeconds    int    `json:"timeoutSeconds,omitempty"`
	MaxResults        int    `json:"maxResults,omitempty"`
}

func (w NativeWebConfig) IsEnabled() bool { return w.Enabled == nil || *w.Enabled }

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
	ShowTokenSpeed  *bool  `json:"showTokenSpeed,omitempty"`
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

func (u AgentUIConfig) EffectiveShowTokenSpeed() bool {
	return u.ShowTokenSpeed != nil && *u.ShowTokenSpeed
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
	PromptCacheTTL           string                       `json:"promptCacheTTL,omitempty"`     // "" | "5m" | "1h" | "24h" | "auto"
	MessageCacheTTL          string                       `json:"messageCacheTTL,omitempty"`    // "" | "5m" | "1h"
	MCPDeferredLoading       string                       `json:"mcpDeferredLoading,omitempty"` // "" | "auto" | "always" | "never"
	DefaultMode              string                       `json:"defaultMode,omitempty"`        // "auto" | "plan" | "bypass" | "ask" (legacy "code" -> "auto", "review" -> "ask")
	ReasoningEffort          string                       `json:"reasoningEffort,omitempty"`
	ContextWindow            int                          `json:"contextWindow,omitempty"`
	MaxInputTokens           int                          `json:"maxInputTokens,omitempty"`
	MaxOutputTokens          int                          `json:"maxOutputTokens,omitempty"`
	MaxStepsPerTurn          int                          `json:"maxStepsPerTurn,omitempty"`
	MaxCostUSDPerTurn        float64                      `json:"maxCostUSDPerTurn,omitempty"`
	GoalMaxIterations        int                          `json:"goalMaxIterations,omitempty"`
	LoopDefaultMaxIterations int                          `json:"loopDefaultMaxIterations,omitempty"`
	AutoCompact              *bool                        `json:"autoCompact,omitempty"`
	CompactionThreshold      float64                      `json:"compactionThreshold,omitempty"`
	AutoVerify               string                       `json:"autoVerify,omitempty"` // "" (default "on_failure") | "off" | "on_failure" | "always"
	EnableRepoMap            *bool                        `json:"enableRepoMap,omitempty"`
	SandboxCommands          bool                         `json:"sandboxCommands,omitempty"`
	SensitiveFilePolicy      string                       `json:"sensitiveFilePolicy,omitempty"` // "confirm" | "block" | "allow"
	RequireCommandPermission *bool                        `json:"requireCommandPermission,omitempty"`
	PermissionTimeoutSec     int                          `json:"permissionTimeoutSec,omitempty"`
	Providers                map[string]LLMProviderConfig `json:"providers,omitempty"`
	Models                   []ModelConfig                `json:"models,omitempty"` // Read-only legacy input.
	Hooks                    []AgentHookConfig            `json:"hooks,omitempty"`
	MCPServers               map[string]MCPServerConfig   `json:"mcpServers,omitempty"`
	Web                      NativeWebConfig              `json:"web,omitzero"`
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

// NormalizeAutoVerify validates and normalizes nativeAgent.autoVerify.
// Empty input returns ("", true).
func NormalizeAutoVerify(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", true
	case "off", "on_failure", "always":
		return strings.ToLower(strings.TrimSpace(raw)), true
	default:
		return "", false
	}
}

// EffectiveAutoVerify returns the active post-edit verification policy
// ("off", "on_failure", or "always"; defaults to "on_failure").
func (n NativeAgentConfig) EffectiveAutoVerify() string {
	if v, ok := NormalizeAutoVerify(n.AutoVerify); ok && v != "" {
		return v
	}
	return "on_failure"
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

// Goal/Loop default iteration limits and hard caps.
const (
	DefaultGoalMaxIterations         = 10
	MaxGoalIterationsLimit           = 50
	DefaultLoopMaxIterations         = 5
	MaxLoopContinuousIterationsLimit = 100
)

// EffectiveGoalMaxIterations returns the default max iterations for /goal runs.
func (n NativeAgentConfig) EffectiveGoalMaxIterations() int {
	if n.GoalMaxIterations <= 0 {
		return DefaultGoalMaxIterations
	}
	if n.GoalMaxIterations > MaxGoalIterationsLimit {
		return MaxGoalIterationsLimit
	}
	return n.GoalMaxIterations
}

// EffectiveLoopDefaultMaxIterations returns the default max iterations for continuous /loop runs.
func (n NativeAgentConfig) EffectiveLoopDefaultMaxIterations() int {
	if n.LoopDefaultMaxIterations <= 0 {
		return DefaultLoopMaxIterations
	}
	if n.LoopDefaultMaxIterations > MaxLoopContinuousIterationsLimit {
		return MaxLoopContinuousIterationsLimit
	}
	return n.LoopDefaultMaxIterations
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
// high-risk commands (see cmdguard.ClassifyCommandRisk) require approval. Set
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
	case "5m", "1h", "24h", "auto":
		return strings.ToLower(strings.TrimSpace(raw)), true
	default:
		return "", false
	}
}

// EffectivePromptCacheTTL resolves the concrete cache TTL ("5m", "1h", or "24h")
// honoring provider-level overrides first, then global nativeAgent.promptCacheTTL.
// When both are empty or set to "auto", selects "1h" when PermissionTimeoutSec
// exceeds the 5-minute TTL (300s) and "5m" otherwise.
// Providers adapt extended TTLs to their wire format (Anthropic: 1h, OpenAI: 24h).
func (n NativeAgentConfig) EffectivePromptCacheTTL(providerCfg LLMProviderConfig) string {
	raw := strings.ToLower(strings.TrimSpace(providerCfg.PromptCacheTTL))
	if raw == "" {
		raw = strings.ToLower(strings.TrimSpace(n.PromptCacheTTL))
	}
	switch raw {
	case "24h":
		return "24h"
	case "1h":
		return "1h"
	case "5m":
		return "5m"
	case "", "auto":
		if n.EffectivePermissionTimeoutSec() > 300 {
			return "1h"
		}
		return "5m"
	default:
		return "5m"
	}
}

// NormalizeMessageCacheTTL validates and normalizes a rolling message cache TTL setting.
func NormalizeMessageCacheTTL(raw string) (string, bool) {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "":
		return "", true
	case "5m", "1h":
		return strings.ToLower(strings.TrimSpace(raw)), true
	default:
		return "", false
	}
}

// EffectiveMessageCacheTTL resolves the rolling message cache TTL ("5m" or "1h"),
// honoring provider-level overrides first, then global nativeAgent.messageCacheTTL,
// defaulting to "5m" when empty/unset.
func (n NativeAgentConfig) EffectiveMessageCacheTTL(providerCfg LLMProviderConfig) string {
	raw := strings.ToLower(strings.TrimSpace(providerCfg.MessageCacheTTL))
	if raw == "" {
		raw = strings.ToLower(strings.TrimSpace(n.MessageCacheTTL))
	}
	switch raw {
	case "1h":
		return "1h"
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
func DefaultNativeAgentConfig() NativeAgentConfig {
	return NativeAgentConfig{
		DefaultMode:         "auto",
		CompactionThreshold: 0.80,
		SensitiveFilePolicy: "confirm",
	}
}
