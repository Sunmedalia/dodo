package config

import (
	"encoding/json"
	"fmt"
	"maps"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"unicode"

	"dodo/internal/filelock"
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
		PermissionMode:     NormalizeBotPermissionMode(cp.PermissionMode),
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
func (p BotProfile) EffectiveKind() string    { return p.ToBotConfig().EffectiveKind() }
func (p BotProfile) EffectiveBaseURL() string { return p.ToBotConfig().EffectiveBaseURL() }
func (p BotProfile) EffectiveMaxSteps() int   { return p.ToBotConfig().EffectiveMaxSteps() }
func (p BotProfile) EffectiveTimeoutSec() int { return p.ToBotConfig().EffectiveTimeoutSec() }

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

// ResolveBotAPIKey resolves the Bot's API key from stored sidecar secret,
// environment, configured auth headers, or local loopback endpoint.
func ResolveBotAPIKey(b BotConfig, storedKey string) (key string, source string) {
	if s := strings.TrimSpace(storedKey); s != "" {
		return s, "secret-file"
	}
	if envName := strings.TrimSpace(b.APIKeyEnv); envName != "" {
		if v := strings.TrimSpace(os.Getenv(envName)); v != "" {
			return v, "env:" + envName
		}
		if hasBotAuthHeader(b.Headers) {
			return "", "headers"
		}
		return "", ""
	}
	defEnv := DefaultBotAPIKeyEnv(b.EffectiveKind())
	if v := strings.TrimSpace(os.Getenv(defEnv)); v != "" {
		return v, "env:" + defEnv
	}
	if hasBotAuthHeader(b.Headers) {
		return "", "headers"
	}
	if IsLocalEndpoint(b.EffectiveBaseURL()) {
		return "", "local"
	}
	return "", ""
}

func hasBotAuthHeader(headers map[string]string) bool {
	if len(headers) == 0 {
		return false
	}
	expanded := ExpandBotHeaders(headers, "")
	for hk, hv := range expanded {
		if strings.TrimSpace(hv) == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(hk)) {
		case "authorization", "x-api-key", "x-goog-api-key", "api-key":
			return true
		}
	}
	return false
}

// ExpandBotHeaders returns a copy of headers with ${env:VAR} and ${secret:bot} expanded.
func ExpandBotHeaders(headers map[string]string, botKey string) map[string]string {
	out, _ := ExpandBotHeadersWithSecrets(headers, botKey)
	return out
}

// ExpandBotHeadersWithSecrets expands ${env:VAR} and ${secret:bot} in headers
// and returns both the expanded header map and all resolved secret values for scrubbing.
func ExpandBotHeadersWithSecrets(headers map[string]string, botKey string) (map[string]string, []string) {
	if len(headers) == 0 {
		return nil, nil
	}
	secrets := map[string]string{}
	if strings.TrimSpace(botKey) != "" {
		secrets["bot"] = strings.TrimSpace(botKey)
	}
	out := make(map[string]string, len(headers))
	seen := make(map[string]struct{})
	var resolved []string
	for k, v := range headers {
		res := ExpandTemplate(v, ExpandOptions{
			Secrets:        secrets,
			AllowBareToken: false,
		})
		out[k] = res.Value
		for _, sec := range res.ResolvedSecrets {
			sec = strings.TrimSpace(sec)
			if sec == "" {
				continue
			}
			if _, ok := seen[sec]; !ok {
				seen[sec] = struct{}{}
				resolved = append(resolved, sec)
			}
		}
	}
	return out, resolved
}

// BotSecretPath returns the owner-only (0600) sidecar file storing Bot API keys.
func BotSecretPath(configPath string) string {
	p := strings.TrimSpace(configPath)
	if p == "" {
		p = ResolveGlobalConfigPath("")
	}
	return p + ".bot-secret.json"
}

type botSecretPayload struct {
	APIKey string            `json:"apiKey,omitempty"`
	Keys   map[string]string `json:"keys,omitempty"`
}

func readBotSecretPayloadLocked(target string) (botSecretPayload, error) {
	raw, err := os.ReadFile(target)
	if err != nil {
		if os.IsNotExist(err) {
			return botSecretPayload{}, nil
		}
		return botSecretPayload{}, err
	}
	var payload botSecretPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return botSecretPayload{}, fmt.Errorf("invalid bot secret file %s: %w", filepath.Base(target), err)
	}
	return payload, nil
}

func writeBotSecretPayloadLocked(target string, payload botSecretPayload) error {
	if strings.TrimSpace(payload.APIKey) == "" && len(payload.Keys) == 0 {
		if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil
	}
	data, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomicLocked(target, data, 0o600)
}

// LoadBotAPIKeys loads all stored per-bot API keys from the 0600 sidecar file.
func LoadBotAPIKeys(configPath string) (map[string]string, error) {
	path := BotSecretPath(configPath)
	if path == "" {
		return nil, nil
	}
	payload, err := readBotSecretPayloadLocked(path)
	if err != nil {
		return nil, err
	}
	out := make(map[string]string, len(payload.Keys)+1)
	if k := strings.TrimSpace(payload.APIKey); k != "" {
		out[DefaultBotID] = k
	}
	for id, v := range payload.Keys {
		norm := NormalizeBotID(id)
		if norm == "" {
			continue
		}
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			out[norm] = trimmed
		}
	}
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// LoadBotAPIKeyFor reads the stored API key for botID (empty -> "default").
func LoadBotAPIKeyFor(configPath, botID string) (string, error) {
	keys, err := LoadBotAPIKeys(configPath)
	if err != nil {
		return "", err
	}
	id := NormalizeBotID(botID)
	if id == "" {
		id = DefaultBotID
	}
	return keys[id], nil
}

// SaveBotAPIKeyFor persists apiKey for botID (empty -> "default") to the 0600 sidecar file.
func SaveBotAPIKeyFor(configPath, botID, apiKey string) error {
	path := BotSecretPath(configPath)
	if path == "" {
		return fmt.Errorf("config path is required")
	}
	id := NormalizeBotID(botID)
	if id == "" {
		id = DefaultBotID
	}
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return DeleteBotAPIKeyFor(configPath, id)
	}
	settingsSaveMu.Lock()
	defer settingsSaveMu.Unlock()

	target := filelock.ResolveTarget(path)
	unlock, err := filelock.Acquire(target)
	if err != nil {
		return fmt.Errorf("lock bot secret: %w", err)
	}
	defer unlock()

	payload, err := readBotSecretPayloadLocked(target)
	if err != nil {
		return err
	}
	if id == DefaultBotID {
		payload.APIKey = key
	} else {
		if payload.Keys == nil {
			payload.Keys = make(map[string]string)
		}
		payload.Keys[id] = key
	}
	return writeBotSecretPayloadLocked(target, payload)
}

// DeleteBotAPIKeyFor removes the stored API key for botID from the sidecar file.
func DeleteBotAPIKeyFor(configPath, botID string) error {
	path := BotSecretPath(configPath)
	if path == "" {
		return nil
	}
	id := NormalizeBotID(botID)
	if id == "" {
		id = DefaultBotID
	}
	settingsSaveMu.Lock()
	defer settingsSaveMu.Unlock()

	target := filelock.ResolveTarget(path)
	unlock, err := filelock.Acquire(target)
	if err != nil {
		return fmt.Errorf("lock bot secret: %w", err)
	}
	defer unlock()

	payload, err := readBotSecretPayloadLocked(target)
	if err != nil {
		return err
	}
	if id == DefaultBotID {
		payload.APIKey = ""
	}
	if payload.Keys != nil {
		delete(payload.Keys, id)
		if len(payload.Keys) == 0 {
			payload.Keys = nil
		}
	}
	return writeBotSecretPayloadLocked(target, payload)
}

// LoadBotAPIKey reads the stored default Bot API key from the 0600 sidecar file.
func LoadBotAPIKey(configPath string) (string, error) {
	return LoadBotAPIKeyFor(configPath, DefaultBotID)
}

// SaveBotAPIKey persists apiKey for the default Bot to the 0600 sidecar file atomically.
func SaveBotAPIKey(configPath, apiKey string) error {
	return SaveBotAPIKeyFor(configPath, DefaultBotID, apiKey)
}

// DeleteBotAPIKey removes the stored default Bot API key from the sidecar file.
func DeleteBotAPIKey(configPath string) error {
	return DeleteBotAPIKeyFor(configPath, DefaultBotID)
}

// CheckBotSecretPermissions verifies the bot secret file has owner-only 0600 permissions on Unix.
func CheckBotSecretPermissions(configPath string) (string, bool) {
	path := BotSecretPath(configPath)
	if path == "" {
		return "", true
	}
	info, err := os.Stat(path)
	if err != nil {
		return path, true
	}
	if runtime.GOOS == "windows" {
		return path, true
	}
	return path, info.Mode().Perm()&0o077 == 0
}

// UpdateHooksConfig reads only the global on-disk top-level "hooks" array
// (seeding from legacy nativeAgent.hooks when top-level "hooks" is absent),
// applies mutate, validates, and writes back cleanly.
func UpdateHooksConfig(configPath string, mutate func(hooks *[]AgentHookConfig) error) error {
	return updateSettingsMode(configPath, false, func(settings map[string]json.RawMessage) error {
		var cur []AgentHookConfig
		hasTopHooks := false
		var legacyNARaw json.RawMessage
		for existing, raw := range settings {
			if strings.EqualFold(existing, "hooks") {
				hasTopHooks = true
				if err := json.Unmarshal(raw, &cur); err != nil {
					return fmt.Errorf("parse hooks config: %w", err)
				}
				if existing != "hooks" {
					delete(settings, existing)
				}
			} else if strings.EqualFold(existing, "nativeAgent") {
				legacyNARaw = raw
			}
		}
		legacyHooksPresent := false
		if len(legacyNARaw) > 0 {
			var legacy struct {
				Hooks []AgentHookConfig `json:"hooks"`
			}
			if json.Unmarshal(legacyNARaw, &legacy) == nil && len(legacy.Hooks) > 0 {
				legacyHooksPresent = true
				if !hasTopHooks {
					cur = legacy.Hooks
				}
			}
		}
		if err := mutate(&cur); err != nil {
			return err
		}
		if err := validateAgentHooks("hooks", cur); err != nil {
			return err
		}
		if len(cur) == 0 {
			if legacyHooksPresent {
				settings["hooks"] = json.RawMessage("[]")
				return nil
			}
			delete(settings, "hooks")
			return nil
		}
		enc, err := json.Marshal(cur)
		if err != nil {
			return err
		}
		settings["hooks"] = enc
		return nil
	})
}

// UpdateBotConfig reads only the global on-disk "bot" object, applies mutate,
// validates, and writes back atomically.
func UpdateBotConfig(configPath string, mutate func(bot *BotConfig) error) error {
	return updateSettingsMode(configPath, false, func(settings map[string]json.RawMessage) error {
		cur := DefaultBotConfig()
		for existing, raw := range settings {
			if strings.EqualFold(existing, "bot") {
				if err := json.Unmarshal(raw, &cur); err != nil {
					return fmt.Errorf("parse bot config: %w", err)
				}
				if existing != "bot" {
					delete(settings, existing)
				}
			}
		}
		if err := mutate(&cur); err != nil {
			return err
		}
		tmp := Config{Bot: cur}
		if err := tmp.normalizeBot(); err != nil {
			return err
		}
		enc, err := json.Marshal(tmp.Bot)
		if err != nil {
			return err
		}
		settings["bot"] = enc
		return nil
	})
}

// UpsertBotProfile persists prof in global config ("bot" when ID == "default",
// otherwise inside the top-level "bots" array).
func UpsertBotProfile(configPath string, prof BotProfile) error {
	id := NormalizeBotID(prof.ID)
	if id == "" {
		id = DefaultBotID
	}
	if !ValidBotID(id) {
		return fmt.Errorf("invalid bot id %q", prof.ID)
	}
	prof.ID = id
	bc := prof.ToBotConfig()
	if err := normalizeSingleBotConfig("bot", &bc); err != nil {
		return err
	}
	norm := bc.ToProfile(id)
	if id == DefaultBotID {
		return UpdateBotConfig(configPath, func(bot *BotConfig) error {
			*bot = bc
			return nil
		})
	}
	return updateSettingsMode(configPath, false, func(settings map[string]json.RawMessage) error {
		var list []BotProfile
		for existing, raw := range settings {
			if strings.EqualFold(existing, "bots") {
				if err := json.Unmarshal(raw, &list); err != nil {
					return fmt.Errorf("parse bots config: %w", err)
				}
				if existing != "bots" {
					delete(settings, existing)
				}
			}
		}
		replaced := false
		for i := range list {
			if NormalizeBotID(list[i].ID) == id {
				list[i] = norm
				replaced = true
				break
			}
		}
		if !replaced {
			list = append(list, norm)
		}
		tmp := Config{Bots: list}
		if err := tmp.normalizeBot(); err != nil {
			return err
		}
		enc, err := json.Marshal(tmp.Bots)
		if err != nil {
			return err
		}
		settings["bots"] = enc
		return nil
	})
}

// DeleteBotProfile removes a custom Bot profile from the global "bots" array
// and deletes any sidecar API key for botID.
func DeleteBotProfile(configPath, botID string) error {
	id := NormalizeBotID(botID)
	if id == "" || id == DefaultBotID {
		return fmt.Errorf("cannot delete default bot")
	}
	if err := updateSettingsMode(configPath, false, func(settings map[string]json.RawMessage) error {
		var list []BotProfile
		for existing, raw := range settings {
			if strings.EqualFold(existing, "bots") {
				if err := json.Unmarshal(raw, &list); err != nil {
					return fmt.Errorf("parse bots config: %w", err)
				}
				if existing != "bots" {
					delete(settings, existing)
				}
			}
		}
		filtered := make([]BotProfile, 0, len(list))
		found := false
		for _, item := range list {
			if NormalizeBotID(item.ID) == id {
				found = true
				continue
			}
			filtered = append(filtered, item)
		}
		if !found {
			return fmt.Errorf("bot %q not found", id)
		}
		if len(filtered) == 0 {
			delete(settings, "bots")
			return nil
		}
		enc, err := json.Marshal(filtered)
		if err != nil {
			return err
		}
		settings["bots"] = enc
		return nil
	}); err != nil {
		return err
	}
	return DeleteBotAPIKeyFor(configPath, id)
}
