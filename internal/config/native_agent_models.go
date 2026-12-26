package config

import (
	"fmt"
	"net/url"
	"os"
	"sort"
	"strconv"
	"strings"
)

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

// EffectiveModels projects the provider-owned lists into picker entries.
func (n NativeAgentConfig) EffectiveModels() []ModelConfig {
	var out []ModelConfig
	for _, id := range SortedProviderIDs(n.Providers) {
		out = append(out, n.ModelsForProvider(id)...)
	}
	return out
}

func (n NativeAgentConfig) ModelsForProvider(id string) []ModelConfig {
	id = strings.TrimSpace(id)
	p, ok := n.Providers[id]
	if !ok {
		return nil
	}
	var out []ModelConfig
	seen := map[string]bool{}
	add := func(m ModelConfig) {
		m.ID = strings.TrimSpace(m.ID)
		k := strings.ToLower(m.ID)
		if k == "" || seen[k] {
			return
		}
		seen[k] = true
		m.Provider = id
		out = append(out, cloneModelConfig(m))
	}
	for _, m := range n.Models {
		if strings.TrimSpace(m.Provider) == id {
			add(m)
		}
	}
	for _, m := range p.Models {
		add(m)
	}
	add(ModelConfig{ID: p.DefaultModel})
	return out
}

// DefaultModelForProvider returns the first enabled configured model ID bound to
// providerID.
func (n NativeAgentConfig) DefaultModelForProvider(providerID string) string {
	for _, m := range n.ModelsForProvider(providerID) {
		if !m.Disabled && strings.TrimSpace(m.ID) != "" {
			return strings.TrimSpace(m.ID)
		}
	}
	return ""
}

// CloneLLMProviderConfig returns a deep copy of p with independent pointers, slices, and maps.
func CloneLLMProviderConfig(p LLMProviderConfig) LLMProviderConfig {
	cp := p
	if p.PromptCacheKey != nil {
		v := *p.PromptCacheKey
		cp.PromptCacheKey = &v
	}
	if len(p.Models) > 0 {
		cp.Models = make([]ModelConfig, len(p.Models))
		for i, m := range p.Models {
			cp.Models[i] = cloneModelConfig(m)
		}
	} else {
		cp.Models = nil
	}
	if len(p.Headers) > 0 {
		cp.Headers = cloneStrMap(p.Headers)
	} else {
		cp.Headers = nil
	}
	return cp
}

// EffectiveProviderConfig returns a copy of providerID's configuration with its
// effective bound models (including top-level nativeAgent.models overrides) attached
// to Models so downstream llm.ResolveModelInfo / KnownContextWindow honor them.
func (n NativeAgentConfig) EffectiveProviderConfig(providerID string) (LLMProviderConfig, bool) {
	p, ok := n.Providers[providerID]
	if !ok {
		return LLMProviderConfig{}, false
	}
	cp := CloneLLMProviderConfig(p)
	cp.Models = n.ModelsForProvider(providerID)
	return cp, true
}

// FindModel looks up an effective model entry by (providerID, modelID).
func (n NativeAgentConfig) FindModel(providerID, modelID string) (ModelConfig, bool) {
	wantKey := modelKey(providerID, modelID)
	for _, m := range n.ModelsForProvider(providerID) {
		if modelKey(m.Provider, m.ID) == wantKey {
			return m, true
		}
	}
	return ModelConfig{}, false
}

// Fold legacy fields before editing so removed models cannot reappear on reload.
func (n *NativeAgentConfig) migrateModels() {
	for id, p := range n.Providers {
		models := n.ModelsForProvider(id)
		for i := range models {
			models[i].Provider = ""
		}
		p.Models = models
		p.DefaultModel = ""
		n.Providers[id] = p
	}
	// Unresolved legacy references have no safe destination yet. Keep them
	// inactive and intact until the provider is restored or supplied by a later layer.
	var unresolved []ModelConfig
	for _, m := range n.Models {
		if _, ok := n.Providers[strings.TrimSpace(m.Provider)]; !ok {
			unresolved = append(unresolved, m)
		}
	}
	n.Models = unresolved
}

func (n *NativeAgentConfig) repairSelection() {
	previous := n.DefaultProvider
	pid, p, model := ResolveActiveNativeProvider(*n, nil)
	n.DefaultProvider, n.DefaultModel = pid, model
	if pid == "" || pid == previous || ProviderIsLocal(p) {
		return
	}
	if key, _ := ResolveProviderAPIKey(pid, p, nil); key != "" {
		return
	}

	// With multiple remote alternatives, defer the choice until the secret
	// store is available instead of persisting the alphabetically first ID.
	for id, other := range n.Providers {
		if id != pid && !other.Disabled && n.DefaultModelForProvider(id) != "" {
			n.DefaultProvider, n.DefaultModel = "", ""
			return
		}
	}
}

func (n *NativeAgentConfig) UpsertModel(m ModelConfig) {
	id := strings.TrimSpace(m.Provider)
	p, ok := n.Providers[id]
	if !ok {
		return
	}
	m.Provider = ""
	m.ID = strings.TrimSpace(m.ID)
	m.Name = strings.TrimSpace(m.Name)
	for i, old := range p.Models {
		if strings.EqualFold(old.ID, m.ID) {
			p.Models[i] = cloneModelConfig(m)
			n.Providers[id] = p
			if m.Disabled && n.DefaultProvider == id && strings.EqualFold(n.DefaultModel, m.ID) {
				n.repairSelection()
			}
			return
		}
	}
	first := n.DefaultProvider == "" && n.DefaultModel == "" && len(n.EffectiveModels()) == 0
	p.Models = append(p.Models, cloneModelConfig(m))
	n.Providers[id] = p
	if first && !m.Disabled && !p.Disabled {
		n.DefaultProvider, n.DefaultModel = id, m.ID
	}
}

func (n *NativeAgentConfig) RemoveModel(id, model string) bool {
	p := n.Providers[id]
	for i, m := range p.Models {
		if strings.EqualFold(m.ID, model) {
			p.Models = append(p.Models[:i], p.Models[i+1:]...)
			n.Providers[id] = p
			if n.DefaultProvider == id && strings.EqualFold(n.DefaultModel, model) {
				n.repairSelection()
			}
			return true
		}
	}
	return false
}

func (n *NativeAgentConfig) SetProviderDisabled(id string, disabled bool) {
	p, ok := n.Providers[id]
	if !ok {
		return
	}
	p.Disabled = disabled
	n.Providers[id] = p
	if disabled && n.DefaultProvider == id {
		n.repairSelection()
	}
}

func (n *NativeAgentConfig) RemoveProviderCascade(id string) int {
	count := len(n.Providers[id].Models)
	delete(n.Providers, id)
	if n.DefaultProvider == id {
		n.repairSelection()
	}
	return count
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

// ResolveActiveNativeProvider only picks configured, enabled pairs. Prefer the
// requested provider, then the requested model, then any available connection.
func ResolveActiveNativeProvider(na NativeAgentConfig, secrets map[string]string) (string, LLMProviderConfig, string) {
	preferred := strings.TrimSpace(na.DefaultProvider)
	wanted := strings.TrimSpace(na.DefaultModel)
	var matching, other []ModelConfig
	for _, m := range na.EffectiveModels() {
		if m.Disabled || na.Providers[m.Provider].Disabled {
			continue
		}
		if strings.EqualFold(m.ID, wanted) {
			matching = append(matching, m)
		} else {
			other = append(other, m)
		}
	}
	for _, group := range [][]ModelConfig{matching, other} {
		for _, m := range group {
			if m.Provider == preferred {
				p, _ := na.EffectiveProviderConfig(m.Provider)
				return m.Provider, p, m.ID
			}
		}
	}
	for _, group := range [][]ModelConfig{matching, other} {
		if len(group) == 0 {
			continue
		}
		chosen := group[0]
		for _, m := range group {
			p := na.Providers[m.Provider]
			if key, _ := ResolveProviderAPIKey(m.Provider, p, secrets); key != "" || ProviderIsLocal(p) {
				chosen = m
				break
			}
		}
		p, _ := na.EffectiveProviderConfig(chosen.Provider)
		return chosen.Provider, p, chosen.ID
	}
	return "", LLMProviderConfig{}, ""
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

// Token limit validation bounds shared across config, fetch clamping, and UI forms.
const (
	MinContextWindowTokens = 8192
	MaxContextWindowTokens = 10_000_000
	MinMaxInputTokens      = 8192
	MaxMaxInputTokens      = 10_000_000
	MinMaxOutputTokens     = 256
	MaxMaxOutputTokens     = 1_000_000
)

// ProviderNeedsAPIKey reports whether provider p is expected to require an API
// key (as opposed to a local loopback runtime or a provider authenticated via
// custom HTTP headers).
func ProviderNeedsAPIKey(p LLMProviderConfig) bool {
	if ProviderIsLocal(p) {
		return false
	}
	for hk, hv := range p.Headers {
		if strings.TrimSpace(hv) == "" {
			continue
		}
		switch strings.ToLower(strings.TrimSpace(hk)) {
		case "authorization", "x-api-key", "x-goog-api-key", "api-key":
			return false
		}
	}
	return true
}

func validateTokenLimits(prefix string, ctxWin, maxIn, maxOut int) error {
	if ctxWin != 0 && (ctxWin < MinContextWindowTokens || ctxWin > MaxContextWindowTokens) {
		return fmt.Errorf("%s: contextWindow must be between %d and %d", prefix, MinContextWindowTokens, MaxContextWindowTokens)
	}
	if maxIn != 0 && (maxIn < MinMaxInputTokens || maxIn > MaxMaxInputTokens) {
		return fmt.Errorf("%s: maxInputTokens must be between %d and %d", prefix, MinMaxInputTokens, MaxMaxInputTokens)
	}
	if ctxWin > 0 && maxIn > 0 && maxIn > ctxWin {
		return fmt.Errorf("%s: maxInputTokens (%d) must not exceed contextWindow (%d)", prefix, maxIn, ctxWin)
	}
	if maxOut != 0 && (maxOut < MinMaxOutputTokens || maxOut > MaxMaxOutputTokens) {
		return fmt.Errorf("%s: maxOutputTokens must be between %d and %d", prefix, MinMaxOutputTokens, MaxMaxOutputTokens)
	}
	return nil
}

func validateModelConfig(prefix string, mc ModelConfig) error {
	if strings.TrimSpace(mc.ID) == "" {
		return fmt.Errorf("%s: model id must not be empty", prefix)
	}
	if err := validateTokenLimits(fmt.Sprintf("%s.%s", prefix, mc.ID), mc.ContextWindow, mc.MaxInputTokens, mc.MaxOutputTokens); err != nil {
		return err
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
		p.Kind = strings.ToLower(strings.TrimSpace(p.Kind))
		if !p.Disabled && !isValidProviderKind(p.Kind) {
			return fmt.Errorf("nativeAgent.providers.%s: kind must be anthropic, openai-chat, openai-responses, or gemini", id)
		}
		if !p.Disabled && strings.TrimSpace(p.BaseURL) == "" {
			return fmt.Errorf("nativeAgent.providers.%s: baseURL is required", id)
		}
		if err := validateEndpointURLOptions(p.BaseURL, fmt.Sprintf("nativeAgent.providers.%s.baseURL", id), p.AllowInsecureHTTP); err != nil {
			return err
		}
		if p.TimeoutSec < 0 || p.TimeoutSec > 600 {
			return fmt.Errorf("nativeAgent.providers.%s: timeoutSec must be between 0 and 600", id)
		}
		if err := validateTokenLimits(fmt.Sprintf("nativeAgent.providers.%s", id), p.ContextWindow, p.MaxInputTokens, p.MaxOutputTokens); err != nil {
			return err
		}
		seen := map[string]bool{}
		for _, mc := range p.Models {
			key := modelKey(id, mc.ID)
			if seen[key] {
				return fmt.Errorf("nativeAgent.providers.%s: duplicate model %q", id, mc.ID)
			}
			seen[key] = true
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
			return fmt.Errorf("nativeAgent.providers.%s.promptCacheTTL must be 5m, 1h, 24h, or auto", id)
		}
		if normMsgTTL, ok := NormalizeMessageCacheTTL(p.MessageCacheTTL); ok {
			p.MessageCacheTTL = normMsgTTL
		} else {
			return fmt.Errorf("nativeAgent.providers.%s.messageCacheTTL must be 5m or 1h", id)
		}
		na.Providers[id] = p
	}
	if err := validateLegacyModels(na); err != nil {
		return err
	}
	na.migrateModels()
	for _, mc := range na.Models {
		c.LoadWarnings = append(c.LoadWarnings, fmt.Sprintf("model %q references unknown provider %q", mc.ID, mc.Provider))
	}
	if normTTL, ok := NormalizePromptCacheTTL(na.PromptCacheTTL); ok {
		na.PromptCacheTTL = normTTL
	} else {
		return fmt.Errorf("nativeAgent.promptCacheTTL must be 5m, 1h, 24h, or auto")
	}
	if normMsgTTL, ok := NormalizeMessageCacheTTL(na.MessageCacheTTL); ok {
		na.MessageCacheTTL = normMsgTTL
	} else {
		return fmt.Errorf("nativeAgent.messageCacheTTL must be 5m or 1h")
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
	if err := validateTokenLimits("nativeAgent", na.ContextWindow, na.MaxInputTokens, na.MaxOutputTokens); err != nil {
		return err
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
	if na.GoalMaxIterations < 0 || na.GoalMaxIterations > MaxGoalIterationsLimit {
		return fmt.Errorf("nativeAgent.goalMaxIterations must be between 0 (default %d) and %d", DefaultGoalMaxIterations, MaxGoalIterationsLimit)
	}
	if na.LoopDefaultMaxIterations < 0 || na.LoopDefaultMaxIterations > MaxLoopContinuousIterationsLimit {
		return fmt.Errorf("nativeAgent.loopDefaultMaxIterations must be between 0 (default %d) and %d", DefaultLoopMaxIterations, MaxLoopContinuousIterationsLimit)
	}
	if na.CompactionThreshold != 0 && (na.CompactionThreshold < 0.40 || na.CompactionThreshold > 0.95) {
		return fmt.Errorf("nativeAgent.compactionThreshold must be between 0.40 and 0.95")
	}
	if normVerify, ok := NormalizeAutoVerify(na.AutoVerify); ok {
		na.AutoVerify = normVerify
	} else {
		return fmt.Errorf("nativeAgent.autoVerify must be off, on_failure, or always")
	}
	switch strings.ToLower(strings.TrimSpace(na.SensitiveFilePolicy)) {
	case "", "confirm", "block", "allow":
	default:
		return fmt.Errorf("nativeAgent.sensitiveFilePolicy must be confirm, block, or allow")
	}
	switch strings.ToLower(strings.TrimSpace(na.Web.SearchProvider)) {
	case "", "auto", "bing", "duckduckgo":
	default:
		return fmt.Errorf("nativeAgent.web.searchProvider must be auto, bing, or duckduckgo")
	}
	if na.Web.TimeoutSeconds < 0 || na.Web.TimeoutSeconds > 60 {
		return fmt.Errorf("nativeAgent.web.timeoutSeconds must be between 0 and 60")
	}
	if na.Web.MaxResults < 0 || na.Web.MaxResults > 10 {
		return fmt.Errorf("nativeAgent.web.maxResults must be between 0 and 10")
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
