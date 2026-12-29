package config

import (
	"fmt"
	"maps"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"unicode"
)

const (
	DefaultBotID         = "default"
	DefaultBotMaxSteps   = 20
	MaxBotStepsLimit     = 50
	DefaultBotTimeoutSec = 120
	RedactedHeaderValue  = "[REDACTED]"

	BotDriverLLM     = "llm"
	BotDriverHarness = "harness"

	BotPermBypass   = "bypass"
	BotPermConfirm  = "confirm"
	BotPermReadOnly = "read-only"
)

var (
	authSchemePrefixRE = regexp.MustCompile(`(?i)^\s*(?:bearer|basic|token|apikey|digest)\s+`)
	placeholderTokenRE = regexp.MustCompile(`\$\{(?:env:[A-Za-z_][A-Za-z0-9_]*|secret:[A-Za-z0-9_.-]+)\}`)
	botIDRE            = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]{0,31}$`)
)

// IsSensitiveHeaderName reports whether a header or env var name likely carries credentials.
func IsSensitiveHeaderName(name string) bool {
	low := strings.ToLower(strings.TrimSpace(name))
	if low == "" {
		return false
	}
	if low == "authorization" || low == "proxy-authorization" || low == "cookie" || low == "set-cookie" {
		return true
	}
	return low == "key" || strings.HasSuffix(low, "_key") || strings.HasSuffix(low, "-key") ||
		strings.Contains(low, "api-key") || strings.Contains(low, "apikey") ||
		strings.Contains(low, "api_key") || strings.Contains(low, "password") ||
		strings.Contains(low, "passwd") || strings.Contains(low, "credential") ||
		strings.Contains(low, "private") || strings.Contains(low, "token") ||
		strings.Contains(low, "secret") || strings.Contains(low, "auth")
}

// IsPlaceholderHeaderValue reports whether v consists exclusively of optional
// auth-scheme prefix + ${env:...}/${secret:...} placeholders with no literal secret material.
func IsPlaceholderHeaderValue(v string) bool {
	trimmed := strings.TrimSpace(v)
	if trimmed == "" || !placeholderTokenRE.MatchString(trimmed) {
		return false
	}
	rest := authSchemePrefixRE.ReplaceAllString(trimmed, "")
	rest = placeholderTokenRE.ReplaceAllString(rest, "")
	for _, r := range rest {
		if unicode.IsLetter(r) || unicode.IsDigit(r) {
			return false
		}
	}
	return true
}

// RedactHeaders returns a copy of in with literal sensitive header values replaced by RedactedHeaderValue.
func RedactHeaders(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		if IsSensitiveHeaderName(k) && strings.TrimSpace(v) != "" && !IsPlaceholderHeaderValue(v) {
			out[k] = RedactedHeaderValue
		} else {
			out[k] = v
		}
	}
	return out
}

// RedactEnvMap returns a copy of in with literal sensitive environment values redacted.
func RedactEnvMap(in map[string]string) map[string]string {
	if len(in) == 0 {
		return nil
	}
	out := make(map[string]string, len(in))
	for k, v := range in {
		if IsSensitiveHeaderName(k) && strings.TrimSpace(v) != "" && !IsPlaceholderHeaderValue(v) {
			out[k] = RedactedHeaderValue
		} else {
			out[k] = v
		}
	}
	return out
}

// RedactedForDisplay returns a shallow clone of c with sensitive headers and env maps redacted.
func (c Config) RedactedForDisplay() Config {
	out := c
	out.Bot = c.Bot.Clone()
	out.Bot.Headers = RedactHeaders(c.Bot.Headers)
	if len(c.Bots) > 0 {
		out.Bots = make([]BotProfile, len(c.Bots))
		for i, bp := range c.Bots {
			cp := bp.Clone()
			cp.Headers = RedactHeaders(bp.Headers)
			out.Bots[i] = cp
		}
	}
	if len(c.BotAPIKeys) > 0 {
		out.BotAPIKeys = nil
	}
	if len(c.Scripts) > 0 {
		out.Scripts = make(map[string]ProjectScript, len(c.Scripts))
		for k, sc := range c.Scripts {
			cp := sc
			cp.Env = RedactEnvMap(sc.Env)
			out.Scripts[k] = cp
		}
	}
	if len(c.Agents) > 0 {
		out.Agents = make(map[string]AgentConfig, len(c.Agents))
		for k, ac := range c.Agents {
			cp := ac
			cp.Env = RedactEnvMap(ac.Env)
			out.Agents[k] = cp
		}
	}
	return out
}

// AgentHookConfig declares one deterministic lifecycle hook executed for external CLI agents.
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

// BotConfig configures Dodo's default workbench operator Bot.
// It supports either the built-in LLM tool loop ("llm") or reusing an external
// CLI harness ("harness"), defaulting to "bypass" permission mode.
type BotConfig struct {
	Enabled            *bool             `json:"enabled,omitempty"`
	Name               string            `json:"name,omitempty"`
	Driver             string            `json:"driver,omitempty"`         // "llm" (default) | "harness"
	PermissionMode     string            `json:"permissionMode,omitempty"` // "bypass" (default) | "confirm" | "read-only"
	SystemPrompt       string            `json:"systemPrompt,omitempty"`
	Kind               string            `json:"kind,omitempty"`      // "openai-chat" | "openai-responses" | "anthropic" | "gemini"
	BaseURL            string            `json:"baseURL,omitempty"`   // API endpoint base URL
	APIKeyEnv          string            `json:"apiKeyEnv,omitempty"` // optional env var holding API key
	Model              string            `json:"model,omitempty"`     // model identifier
	Headers            map[string]string `json:"headers,omitempty"`
	AllowInsecureHTTP  bool              `json:"allowInsecureHTTP,omitempty"`
	MaxSteps           int               `json:"maxSteps,omitempty"`           // default 20, cap 50
	TimeoutSec         int               `json:"timeoutSec,omitempty"`         // default 120
	ConfirmDestructive *bool             `json:"confirmDestructive,omitempty"` // legacy alias; permissionMode defaults to bypass
	PromptCacheTTL     string            `json:"promptCacheTTL,omitempty"`     // "" | "auto" | "5m" | "1h" | "24h"
	MessageCacheTTL    string            `json:"messageCacheTTL,omitempty"`    // "" | "5m" | "1h"
	PromptCacheKey     *bool             `json:"promptCacheKey,omitempty"`     // nil = auto, true/false = override
	Harness            string            `json:"harness,omitempty"`            // external CLI ID when driver=="harness"
	ReasoningEffort    string            `json:"reasoningEffort,omitempty"`    // optional reasoning effort for harness
	ExtraArgs          []string          `json:"extraArgs,omitempty"`          // optional extra CLI flags for harness
	Workspace          string            `json:"workspace,omitempty"`          // optional workspace focus/root hint
}

// BotProfile defines one named Bot instance in Config.Bots (or derived from Config.Bot for "default").
type BotProfile struct {
	ID                 string            `json:"id"`
	Name               string            `json:"name,omitempty"`
	Enabled            *bool             `json:"enabled,omitempty"`
	Driver             string            `json:"driver,omitempty"`         // "llm" | "harness"
	PermissionMode     string            `json:"permissionMode,omitempty"` // "bypass" | "confirm" | "read-only"
	SystemPrompt       string            `json:"systemPrompt,omitempty"`
	Kind               string            `json:"kind,omitempty"`
	BaseURL            string            `json:"baseURL,omitempty"`
	APIKeyEnv          string            `json:"apiKeyEnv,omitempty"`
	Model              string            `json:"model,omitempty"`
	Headers            map[string]string `json:"headers,omitempty"`
	AllowInsecureHTTP  bool              `json:"allowInsecureHTTP,omitempty"`
	MaxSteps           int               `json:"maxSteps,omitempty"`
	TimeoutSec         int               `json:"timeoutSec,omitempty"`
	ConfirmDestructive *bool             `json:"confirmDestructive,omitempty"`
	PromptCacheTTL     string            `json:"promptCacheTTL,omitempty"`
	MessageCacheTTL    string            `json:"messageCacheTTL,omitempty"`
	PromptCacheKey     *bool             `json:"promptCacheKey,omitempty"`
	Harness            string            `json:"harness,omitempty"`
	ReasoningEffort    string            `json:"reasoningEffort,omitempty"`
	ExtraArgs          []string          `json:"extraArgs,omitempty"`
	Workspace          string            `json:"workspace,omitempty"`
}

// DefaultBotConfig returns sensible defaults for Dodo Bot (bypass mode by default).
func DefaultBotConfig() BotConfig {
	return BotConfig{
		Enabled:            BoolPtr(true),
		Driver:             BotDriverLLM,
		PermissionMode:     BotPermBypass,
		Kind:               "openai-chat",
		MaxSteps:           DefaultBotMaxSteps,
		TimeoutSec:         DefaultBotTimeoutSec,
		ConfirmDestructive: BoolPtr(false),
	}
}

// NormalizeBotID normalizes a Bot identifier to lowercase slug form.
func NormalizeBotID(id string) string {
	s := strings.ToLower(strings.TrimSpace(id))
	if s == "" {
		return ""
	}
	var b strings.Builder
	b.Grow(min(len(s), 32))
	prevSep := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevSep = false
		case r == '-' || r == '_' || r == ' ':
			if b.Len() > 0 && !prevSep {
				if r == ' ' {
					r = '-'
				}
				b.WriteRune(r)
				prevSep = true
			}
		}
		if b.Len() >= 32 {
			break
		}
	}
	return strings.TrimRight(b.String(), "-_")
}

// ValidBotID reports whether id is a valid normalized Bot slug.
func ValidBotID(id string) bool {
	return botIDRE.MatchString(id)
}

// NormalizeBotDriver normalizes driver string ("llm" or "harness", empty defaults to "llm").
func NormalizeBotDriver(driver string) string {
	switch strings.ToLower(strings.TrimSpace(driver)) {
	case "", "llm", "api", "builtin":
		return BotDriverLLM
	case "harness", "cli", "external":
		return BotDriverHarness
	default:
		return strings.ToLower(strings.TrimSpace(driver))
	}
}

// ValidBotDriver reports whether driver is empty or a supported Bot driver.
func ValidBotDriver(driver string) bool {
	d := NormalizeBotDriver(driver)
	return d == BotDriverLLM || d == BotDriverHarness
}

// NormalizeBotPermissionMode normalizes permissionMode ("bypass", "confirm", "read-only"; empty defaults to "bypass").
func NormalizeBotPermissionMode(mode string) string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "", "bypass", "full", "auto", "auto-approve", "yolo":
		return BotPermBypass
	case "confirm", "ask", "default", "prompt":
		return BotPermConfirm
	case "read-only", "readonly", "ro", "read_only":
		return BotPermReadOnly
	default:
		return strings.ToLower(strings.TrimSpace(mode))
	}
}

// ValidBotPermissionMode reports whether mode is empty or a supported Bot permission mode.
func ValidBotPermissionMode(mode string) bool {
	m := NormalizeBotPermissionMode(mode)
	return m == BotPermBypass || m == BotPermConfirm || m == BotPermReadOnly
}

func (b BotConfig) IsEnabled() bool {
	return b.Enabled == nil || *b.Enabled
}

func (b BotConfig) EffectiveDriver() string {
	return NormalizeBotDriver(b.Driver)
}

func (b BotConfig) EffectivePermissionMode() string {
	if strings.TrimSpace(b.PermissionMode) == "" && b.ConfirmDestructive != nil && *b.ConfirmDestructive {
		return BotPermConfirm
	}
	return NormalizeBotPermissionMode(b.PermissionMode)
}

func (b BotConfig) EffectiveHarness() string {
	return strings.ToLower(strings.TrimSpace(b.Harness))
}

func (b BotConfig) EffectiveConfirmDestructive() bool {
	return b.EffectivePermissionMode() == BotPermConfirm
}

func (b BotConfig) EffectiveKind() string {
	switch strings.ToLower(strings.TrimSpace(b.Kind)) {
	case "", "openai-chat", "openai_chat", "openai":
		return "openai-chat"
	case "openai-responses", "openai_responses":
		return "openai-responses"
	case "anthropic":
		return "anthropic"
	case "gemini":
		return "gemini"
	default:
		return strings.ToLower(strings.TrimSpace(b.Kind))
	}
}

func (b BotConfig) EffectiveBaseURL() string {
	if u := strings.TrimSpace(b.BaseURL); u != "" {
		return u
	}
	return DefaultBotBaseURL(b.EffectiveKind())
}

// DefaultBotBaseURL returns the canonical API base URL for kind.
func DefaultBotBaseURL(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "anthropic":
		return "https://api.anthropic.com"
	case "gemini":
		return "https://generativelanguage.googleapis.com/v1beta"
	default:
		return "https://api.openai.com/v1"
	}
}

// DefaultBotAPIKeyEnv returns the standard environment variable name for kind.
func DefaultBotAPIKeyEnv(kind string) string {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "anthropic":
		return "ANTHROPIC_API_KEY"
	case "gemini":
		return "GEMINI_API_KEY"
	default:
		return "OPENAI_API_KEY"
	}
}

func (b BotConfig) EffectiveMaxSteps() int {
	if b.MaxSteps <= 0 {
		return DefaultBotMaxSteps
	}
	if b.MaxSteps > MaxBotStepsLimit {
		return MaxBotStepsLimit
	}
	return b.MaxSteps
}

func (b BotConfig) EffectiveTimeoutSec() int {
	if b.TimeoutSec <= 0 {
		return DefaultBotTimeoutSec
	}
	if b.TimeoutSec < 5 {
		return 5
	}
	if b.TimeoutSec > 600 {
		return 600
	}
	return b.TimeoutSec
}

// ValidBotPromptCacheTTL reports whether ttl is empty or a supported prompt cache TTL.
func ValidBotPromptCacheTTL(ttl string) bool {
	switch strings.ToLower(strings.TrimSpace(ttl)) {
	case "", "auto", "5m", "1h", "24h":
		return true
	default:
		return false
	}
}

// ValidBotMessageCacheTTL reports whether ttl is empty or a supported message cache TTL.
func ValidBotMessageCacheTTL(ttl string) bool {
	switch strings.ToLower(strings.TrimSpace(ttl)) {
	case "", "5m", "1h":
		return true
	default:
		return false
	}
}

// EffectivePromptCacheTTL returns the normalized prompt cache TTL (default "auto").
func (b BotConfig) EffectivePromptCacheTTL() string {
	ttl := strings.ToLower(strings.TrimSpace(b.PromptCacheTTL))
	if ttl == "" {
		return "auto"
	}
	return ttl
}

// EffectiveMessageCacheTTL returns the normalized message cache TTL (default "5m").
func (b BotConfig) EffectiveMessageCacheTTL() string {
	ttl := strings.ToLower(strings.TrimSpace(b.MessageCacheTTL))
	if ttl == "" {
		return "5m"
	}
	return ttl
}

func (b BotConfig) Clone() BotConfig {
	cp := b
	if b.Enabled != nil {
		v := *b.Enabled
		cp.Enabled = &v
	}
	if b.ConfirmDestructive != nil {
		v := *b.ConfirmDestructive
		cp.ConfirmDestructive = &v
	}
	if b.PromptCacheKey != nil {
		v := *b.PromptCacheKey
		cp.PromptCacheKey = &v
	}
	if len(b.Headers) > 0 {
		cp.Headers = maps.Clone(b.Headers)
	}
	if len(b.ExtraArgs) > 0 {
		cp.ExtraArgs = slices.Clone(b.ExtraArgs)
	}
	return cp
}

// ToProfile converts b into a BotProfile with the given ID.
func (b BotConfig) ToProfile(id string) BotProfile {
	cp := b.Clone()
	if id == "" {
		id = DefaultBotID
	}
	name := strings.TrimSpace(cp.Name)
	if name == "" && id == DefaultBotID {
		name = "Dodo Bot"
	}
	return BotProfile{
		ID:                 id,
		Name:               name,
		Enabled:            cp.Enabled,
		Driver:             cp.EffectiveDriver(),
		PermissionMode:     cp.EffectivePermissionMode(),
		SystemPrompt:       cp.SystemPrompt,
		Kind:               cp.EffectiveKind(),
		BaseURL:            cp.BaseURL,
		APIKeyEnv:          cp.APIKeyEnv,
		Model:              cp.Model,
		Headers:            cp.Headers,
		AllowInsecureHTTP:  cp.AllowInsecureHTTP,
		MaxSteps:           cp.MaxSteps,
		TimeoutSec:         cp.TimeoutSec,
		ConfirmDestructive: cp.ConfirmDestructive,
		PromptCacheTTL:     cp.PromptCacheTTL,
		MessageCacheTTL:    cp.MessageCacheTTL,
		PromptCacheKey:     cp.PromptCacheKey,
		Harness:            cp.Harness,
		ReasoningEffort:    cp.ReasoningEffort,
		ExtraArgs:          cp.ExtraArgs,
		Workspace:          cp.Workspace,
	}
}

// ToBotConfig converts p into a BotConfig.
func (p BotProfile) ToBotConfig() BotConfig {
	cp := p.Clone()
	return BotConfig{
		Enabled:            cp.Enabled,
		Name:               cp.Name,
		Driver:             NormalizeBotDriver(cp.Driver),
		PermissionMode:     (BotConfig{PermissionMode: cp.PermissionMode, ConfirmDestructive: cp.ConfirmDestructive}).EffectivePermissionMode(),
		SystemPrompt:       cp.SystemPrompt,
		Kind:               (BotConfig{Kind: cp.Kind}).EffectiveKind(),
		BaseURL:            cp.BaseURL,
		APIKeyEnv:          cp.APIKeyEnv,
		Model:              cp.Model,
		Headers:            cp.Headers,
		AllowInsecureHTTP:  cp.AllowInsecureHTTP,
		MaxSteps:           cp.MaxSteps,
		TimeoutSec:         cp.TimeoutSec,
		ConfirmDestructive: cp.ConfirmDestructive,
		PromptCacheTTL:     cp.PromptCacheTTL,
		MessageCacheTTL:    cp.MessageCacheTTL,
		PromptCacheKey:     cp.PromptCacheKey,
		Harness:            cp.Harness,
		ReasoningEffort:    cp.ReasoningEffort,
		ExtraArgs:          cp.ExtraArgs,
		Workspace:          cp.Workspace,
	}
}

func (p BotProfile) IsEnabled() bool          { return p.ToBotConfig().IsEnabled() }
func (p BotProfile) EffectiveDriver() string  { return p.ToBotConfig().EffectiveDriver() }
func (p BotProfile) EffectiveHarness() string { return p.ToBotConfig().EffectiveHarness() }
func (p BotProfile) EffectivePermissionMode() string {
	return p.ToBotConfig().EffectivePermissionMode()
}
func (p BotProfile) EffectiveKind() string            { return p.ToBotConfig().EffectiveKind() }
func (p BotProfile) EffectiveBaseURL() string         { return p.ToBotConfig().EffectiveBaseURL() }
func (p BotProfile) EffectiveMaxSteps() int           { return p.ToBotConfig().EffectiveMaxSteps() }
func (p BotProfile) EffectiveTimeoutSec() int         { return p.ToBotConfig().EffectiveTimeoutSec() }
func (p BotProfile) EffectivePromptCacheTTL() string  { return p.ToBotConfig().EffectivePromptCacheTTL() }
func (p BotProfile) EffectiveMessageCacheTTL() string { return p.ToBotConfig().EffectiveMessageCacheTTL() }

// EffectiveName returns the display name of p.
func (p BotProfile) EffectiveName() string {
	if n := strings.TrimSpace(p.Name); n != "" {
		return n
	}
	if p.EffectiveDriver() == BotDriverHarness && strings.TrimSpace(p.Harness) != "" {
		return strings.TrimSpace(p.Harness) + " Bot"
	}
	if p.ID != "" && p.ID != DefaultBotID {
		return p.ID
	}
	return "Dodo Bot"
}

func (p BotProfile) Clone() BotProfile {
	cp := p
	if p.Enabled != nil {
		v := *p.Enabled
		cp.Enabled = &v
	}
	if p.ConfirmDestructive != nil {
		v := *p.ConfirmDestructive
		cp.ConfirmDestructive = &v
	}
	if p.PromptCacheKey != nil {
		v := *p.PromptCacheKey
		cp.PromptCacheKey = &v
	}
	if len(p.Headers) > 0 {
		cp.Headers = maps.Clone(p.Headers)
	}
	if len(p.ExtraArgs) > 0 {
		cp.ExtraArgs = slices.Clone(p.ExtraArgs)
	}
	return cp
}

// EffectiveBots returns all configured bots in deterministic order, always
// starting with "default" followed by any additional profiles from Config.Bots.
func (c Config) EffectiveBots() []BotProfile {
	var out []BotProfile
	hasDefaultInBots := false
	for _, bp := range c.Bots {
		if strings.EqualFold(strings.TrimSpace(bp.ID), DefaultBotID) {
			hasDefaultInBots = true
			cp := bp.Clone()
			cp.ID = DefaultBotID
			if cp.Name == "" {
				cp.Name = c.Bot.Name
			}
			out = append(out, cp)
			break
		}
	}
	if !hasDefaultInBots {
		out = append(out, c.Bot.ToProfile(DefaultBotID))
	}
	seen := map[string]bool{DefaultBotID: true}
	for _, bp := range c.Bots {
		id := NormalizeBotID(bp.ID)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		cp := bp.Clone()
		cp.ID = id
		out = append(out, cp)
	}
	return out
}

// ValidBotProviderKind reports whether kind is a supported LLM wire protocol.
func ValidBotProviderKind(kind string) bool {
	switch strings.ToLower(strings.TrimSpace(kind)) {
	case "", "openai-chat", "openai_chat", "openai", "openai-responses", "openai_responses", "anthropic", "gemini":
		return true
	default:
		return false
	}
}

// IsLocalEndpoint reports whether rawURL points to localhost/loopback.
func IsLocalEndpoint(rawURL string) bool {
	u, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil {
		return false
	}
	h := strings.ToLower(u.Hostname())
	return h == "localhost" || h == "127.0.0.1" || h == "::1"
}

func normalizeSingleBotConfig(prefix string, b *BotConfig) error {
	if !ValidBotDriver(b.Driver) {
		return fmt.Errorf("%s.driver must be llm or harness (got %q)", prefix, b.Driver)
	}
	b.Driver = b.EffectiveDriver()
	if !ValidBotPermissionMode(b.PermissionMode) {
		return fmt.Errorf("%s.permissionMode must be bypass, confirm, or read-only (got %q)", prefix, b.PermissionMode)
	}
	b.PermissionMode = b.EffectivePermissionMode()
	b.ConfirmDestructive = BoolPtr(b.PermissionMode == BotPermConfirm)
	if !ValidBotProviderKind(b.Kind) {
		return fmt.Errorf("%s.kind must be openai-chat, openai-responses, anthropic, or gemini (got %q)", prefix, b.Kind)
	}
	b.Kind = b.EffectiveKind()
	b.Name = strings.TrimSpace(b.Name)
	b.SystemPrompt = strings.TrimSpace(b.SystemPrompt)
	b.BaseURL = strings.TrimSpace(b.BaseURL)
	if b.BaseURL != "" {
		u, err := url.Parse(b.BaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return fmt.Errorf("%s.baseURL %q must be a valid http(s) URL", prefix, b.BaseURL)
		}
	}
	b.APIKeyEnv = strings.TrimSpace(b.APIKeyEnv)
	b.Model = strings.TrimSpace(b.Model)
	b.Harness = strings.ToLower(strings.TrimSpace(b.Harness))
	b.ReasoningEffort = strings.TrimSpace(b.ReasoningEffort)
	b.Workspace = strings.TrimSpace(b.Workspace)
	if b.Driver == BotDriverHarness && b.Harness == "" {
		return fmt.Errorf("%s.harness is required when driver is harness", prefix)
	}
	if !ValidBotPromptCacheTTL(b.PromptCacheTTL) {
		return fmt.Errorf("%s.promptCacheTTL must be auto, 5m, 1h, or 24h (got %q)", prefix, b.PromptCacheTTL)
	}
	b.PromptCacheTTL = strings.ToLower(strings.TrimSpace(b.PromptCacheTTL))
	if !ValidBotMessageCacheTTL(b.MessageCacheTTL) {
		return fmt.Errorf("%s.messageCacheTTL must be 5m or 1h (got %q)", prefix, b.MessageCacheTTL)
	}
	b.MessageCacheTTL = strings.ToLower(strings.TrimSpace(b.MessageCacheTTL))
	if b.MaxSteps < 0 || b.MaxSteps > MaxBotStepsLimit {
		return fmt.Errorf("%s.maxSteps must be between 0 and %d", prefix, MaxBotStepsLimit)
	}
	if b.TimeoutSec < 0 || b.TimeoutSec > 600 {
		return fmt.Errorf("%s.timeoutSec must be between 0 and 600", prefix)
	}
	return nil
}

func (c *Config) normalizeBot() error {
	if err := normalizeSingleBotConfig("bot", &c.Bot); err != nil {
		return err
	}
	if len(c.Bots) == 0 {
		return nil
	}
	seen := make(map[string]bool, len(c.Bots))
	out := make([]BotProfile, 0, len(c.Bots))
	for i := range c.Bots {
		rawID := strings.TrimSpace(c.Bots[i].ID)
		id := NormalizeBotID(rawID)
		if id == "" || !ValidBotID(id) {
			return fmt.Errorf("bots[%d].id %q must match [a-z0-9][a-z0-9_-]{0,31}", i, rawID)
		}
		if seen[id] {
			return fmt.Errorf("bots[%d].id %q is duplicated", i, id)
		}
		seen[id] = true
		bc := c.Bots[i].ToBotConfig()
		if err := normalizeSingleBotConfig(fmt.Sprintf("bots[%d]", i), &bc); err != nil {
			return err
		}
		out = append(out, bc.ToProfile(id))
	}
	c.Bots = out
	return nil
}
