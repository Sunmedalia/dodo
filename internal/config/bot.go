package config

import (
	"encoding/json"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"strings"
	"unicode"

	"dodo/internal/filelock"
)

const (
	DefaultBotMaxSteps   = 20
	MaxBotStepsLimit     = 50
	DefaultBotTimeoutSec = 120
	RedactedHeaderValue  = "[REDACTED]"
)

var (
	authSchemePrefixRE = regexp.MustCompile(`(?i)^\s*(?:bearer|basic|token|apikey|digest)\s+`)
	placeholderTokenRE = regexp.MustCompile(`\$\{(?:env:[A-Za-z_][A-Za-z0-9_]*|secret:[A-Za-z0-9_.-]+)\}`)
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

// BotConfig configures Dodo's lightweight workbench operator Bot.
// The Bot strictly controls Dodo framework operations (workspaces, terminals,
// external CLI workers, groups, inbox, and read-only diagnostics) and never
// edits project source code directly.
type BotConfig struct {
	Enabled            *bool             `json:"enabled,omitempty"`
	Kind               string            `json:"kind,omitempty"`      // "openai-chat" | "openai-responses" | "anthropic" | "gemini"
	BaseURL            string            `json:"baseURL,omitempty"`   // API endpoint base URL
	APIKeyEnv          string            `json:"apiKeyEnv,omitempty"` // optional env var holding API key
	Model              string            `json:"model,omitempty"`     // model identifier
	Headers            map[string]string `json:"headers,omitempty"`
	AllowInsecureHTTP  bool              `json:"allowInsecureHTTP,omitempty"`
	MaxSteps           int               `json:"maxSteps,omitempty"`           // default 20, cap 50
	TimeoutSec         int               `json:"timeoutSec,omitempty"`         // default 120
	ConfirmDestructive *bool             `json:"confirmDestructive,omitempty"` // default true
}

// DefaultBotConfig returns sensible defaults for Dodo Bot.
func DefaultBotConfig() BotConfig {
	return BotConfig{
		Enabled:            BoolPtr(true),
		Kind:               "openai-chat",
		MaxSteps:           DefaultBotMaxSteps,
		TimeoutSec:         DefaultBotTimeoutSec,
		ConfirmDestructive: BoolPtr(true),
	}
}

func (b BotConfig) IsEnabled() bool {
	return b.Enabled == nil || *b.Enabled
}

func (b BotConfig) EffectiveConfirmDestructive() bool {
	return b.ConfirmDestructive == nil || *b.ConfirmDestructive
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
		cp.Headers = make(map[string]string, len(b.Headers))
		for k, v := range b.Headers {
			cp.Headers[k] = v
		}
	}
	return cp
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

func (c *Config) normalizeBot() error {
	b := &c.Bot
	if !ValidBotProviderKind(b.Kind) {
		return fmt.Errorf("bot.kind must be openai-chat, openai-responses, anthropic, or gemini (got %q)", b.Kind)
	}
	b.Kind = b.EffectiveKind()
	b.BaseURL = strings.TrimSpace(b.BaseURL)
	if b.BaseURL != "" {
		u, err := url.Parse(b.BaseURL)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Hostname() == "" {
			return fmt.Errorf("bot.baseURL %q must be a valid http(s) URL", b.BaseURL)
		}
	}
	b.APIKeyEnv = strings.TrimSpace(b.APIKeyEnv)
	b.Model = strings.TrimSpace(b.Model)
	if b.MaxSteps < 0 || b.MaxSteps > MaxBotStepsLimit {
		return fmt.Errorf("bot.maxSteps must be between 0 and %d", MaxBotStepsLimit)
	}
	if b.TimeoutSec < 0 || b.TimeoutSec > 600 {
		return fmt.Errorf("bot.timeoutSec must be between 0 and 600")
	}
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

// BotSecretPath returns the owner-only (0600) sidecar file storing the Bot API key.
func BotSecretPath(configPath string) string {
	p := strings.TrimSpace(configPath)
	if p == "" {
		p = ResolveGlobalConfigPath("")
	}
	return p + ".bot-secret.json"
}

type botSecretPayload struct {
	APIKey string `json:"apiKey,omitempty"`
}

// LoadBotAPIKey reads the stored Bot API key from the 0600 sidecar file.
func LoadBotAPIKey(configPath string) (string, error) {
	path := BotSecretPath(configPath)
	if path == "" {
		return "", nil
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return "", nil
		}
		return "", err
	}
	var payload botSecretPayload
	if err := json.Unmarshal(raw, &payload); err != nil {
		return "", fmt.Errorf("invalid bot secret file %s: %w", filepath.Base(path), err)
	}
	return strings.TrimSpace(payload.APIKey), nil
}

// SaveBotAPIKey persists apiKey to the owner-only (0600) sidecar file atomically.
func SaveBotAPIKey(configPath, apiKey string) error {
	path := BotSecretPath(configPath)
	if path == "" {
		return fmt.Errorf("config path is required")
	}
	key := strings.TrimSpace(apiKey)
	if key == "" {
		return DeleteBotAPIKey(configPath)
	}
	settingsSaveMu.Lock()
	defer settingsSaveMu.Unlock()

	target := filelock.ResolveTarget(path)
	unlock, err := filelock.Acquire(target)
	if err != nil {
		return fmt.Errorf("lock bot secret: %w", err)
	}
	defer unlock()

	data, err := json.MarshalIndent(botSecretPayload{APIKey: key}, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return writeFileAtomicLocked(target, data, 0o600)
}

// DeleteBotAPIKey removes the stored Bot API key sidecar file.
func DeleteBotAPIKey(configPath string) error {
	path := BotSecretPath(configPath)
	if path == "" {
		return nil
	}
	settingsSaveMu.Lock()
	defer settingsSaveMu.Unlock()

	target := filelock.ResolveTarget(path)
	unlock, err := filelock.Acquire(target)
	if err != nil {
		return fmt.Errorf("lock bot secret: %w", err)
	}
	defer unlock()

	if err := os.Remove(target); err != nil && !os.IsNotExist(err) {
		return err
	}
	return nil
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
				// Persist an explicit empty top-level array whenever legacy
				// nativeAgent.hooks exists on disk so deleted hooks never resurrect on reload.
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
