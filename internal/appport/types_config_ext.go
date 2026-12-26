package appport

import "context"

// EcosystemHookInfo summarizes one configured lifecycle hook.
type EcosystemHookInfo struct {
	Index      int      `json:"index"`
	Event      string   `json:"event"`
	MatchTool  string   `json:"matchTool,omitempty"`
	Command    string   `json:"command"`
	Args       []string `json:"args,omitempty"`
	TimeoutSec int      `json:"timeoutSec,omitempty"`
	Disabled   bool     `json:"disabled,omitempty"`
}

// EcosystemMCPInfo summarizes one configured or discovered MCP server.
type EcosystemMCPInfo struct {
	ID        string `json:"id"`
	Source    string `json:"source,omitempty"`
	Transport string `json:"transport,omitempty"`
	Command   string `json:"command,omitempty"`
	URL       string `json:"url,omitempty"`
	Disabled  bool   `json:"disabled,omitempty"`
	Trusted   bool   `json:"trusted,omitempty"`
}

// EcosystemSkillInfo summarizes one discovered skill.
type EcosystemSkillInfo struct {
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source,omitempty"`
	Disabled    bool   `json:"disabled,omitempty"`
}

// EcosystemSnapshot returns a redacted full-settings snapshot covering hooks,
// MCP servers, skills, safety settings, extra PATHs, keybindings, and secret audit.
type EcosystemSnapshot struct {
	Hooks                []EcosystemHookInfo  `json:"hooks,omitempty"`
	MCPServers           []EcosystemMCPInfo   `json:"mcpServers,omitempty"`
	Skills               []EcosystemSkillInfo `json:"skills,omitempty"`
	SandboxCommands      bool                 `json:"sandboxCommands,omitempty"`
	SensitiveFilePolicy  string               `json:"sensitiveFilePolicy,omitempty"`
	RequireCmdPermission bool                 `json:"requireCmdPermission,omitempty"`
	ExtraPaths           []string             `json:"extraPaths,omitempty"`
	Keybindings          map[string]string    `json:"keybindings,omitempty"`
	SecretsPath          string               `json:"secretsPath,omitempty"`
	SecretsModeOK        bool                 `json:"secretsModeOk,omitempty"`
	SecretsWarning       string               `json:"secretsWarning,omitempty"`
	ThemeAccentOverride  string               `json:"themeAccentOverride,omitempty"`
}

// ProviderUpsertRequest creates or updates an LLM provider and optional API key.
type ProviderUpsertRequest struct {
	ID              string   `json:"id"`
	Name            string   `json:"name,omitempty"`
	Kind            string   `json:"kind"` // "anthropic" | "openai-chat" | "openai-responses" | "gemini"
	BaseURL         string   `json:"baseUrl,omitempty"`
	APIKeyEnv       string   `json:"apiKeyEnv,omitempty"`
	APIKey          string   `json:"apiKey,omitempty"` // stored only in 0600 sidecar secrets file
	ModelIDs        []string `json:"modelIds,omitempty"`
	ContextWindow   int      `json:"contextWindow,omitempty"`
	MaxOutputTokens int      `json:"maxOutputTokens,omitempty"`
	Disabled        bool     `json:"disabled,omitempty"`
	MergeOnly       bool     `json:"mergeOnly,omitempty"` // when true, preserve existing non-empty fields if omitted in req
}

// RemoteModelInfo describes a model returned by a provider's remote /models API.
type RemoteModelInfo struct {
	ID            string `json:"id"`
	Name          string `json:"name,omitempty"`
	ContextWindow int    `json:"contextWindow,omitempty"`
}

// FetchModelsResult returns remote models discovered for a provider.
type FetchModelsResult struct {
	ProviderID string            `json:"providerId"`
	Models     []RemoteModelInfo `json:"models"`
}

// EcosystemMutationRequest mutates hooks, MCP servers, skills, safety, extra PATHs,
// keybindings, or custom theme accent colors.
type EcosystemMutationRequest struct {
	Op        string   `json:"op"` // "add_hook" | "delete_hook" | "toggle_hook" | "toggle_mcp" | "toggle_skill" | "set_safety" | "add_path" | "remove_path" | "set_keybinding" | "delete_keybinding" | "set_accent" | "fix_secrets_perm"
	Key       string   `json:"key,omitempty"`
	Value     string   `json:"value,omitempty"`
	Secondary string   `json:"secondary,omitempty"`
	Tertiary  string   `json:"tertiary,omitempty"`
	Index     int      `json:"index,omitempty"`
	BoolVal   bool     `json:"boolVal,omitempty"`
	Args      []string `json:"args,omitempty"`
}

// ConfigAdvancedPort is an optional segregated extension of ConfigPort implemented
// identically by local and remote WorkbenchClient.Config adapters for Wave D
// full settings CRUD (Providers, Hooks, MCP, Skills, Safety, Extra PATHs, Keybindings).
type ConfigAdvancedPort interface {
	InspectEcosystem(ctx context.Context) (EcosystemSnapshot, error)
	UpsertProvider(ctx context.Context, req ProviderUpsertRequest) (ConfigSnapshot, error)
	DeleteProvider(ctx context.Context, providerID string) (ConfigSnapshot, error)
	FetchProviderModels(ctx context.Context, providerID string) (FetchModelsResult, error)
	MutateEcosystem(ctx context.Context, req EcosystemMutationRequest) (EcosystemSnapshot, error)
}
