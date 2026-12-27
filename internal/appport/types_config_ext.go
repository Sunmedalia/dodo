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
	Source     string   `json:"source,omitempty"` // "global" | "project"
}

// EcosystemMCPInfo summarizes one configured or discovered MCP server.
type EcosystemMCPInfo struct {
	ID                   string            `json:"id"`
	Source               string            `json:"source,omitempty"`
	Transport            string            `json:"transport,omitempty"`
	Command              string            `json:"command,omitempty"`
	Args                 []string          `json:"args,omitempty"`
	URL                  string            `json:"url,omitempty"`
	Env                  map[string]string `json:"env,omitempty"`
	Headers              map[string]string `json:"headers,omitempty"`
	TimeoutSec           int               `json:"timeoutSec,omitempty"`
	Disabled             bool              `json:"disabled,omitempty"`
	Trusted              bool              `json:"trusted,omitempty"`
	BoundSecretKeys      []string          `json:"boundSecretKeys,omitempty"`
	SecretRebindRequired bool              `json:"secretRebindRequired,omitempty"`
	BindingKey           string            `json:"bindingKey,omitempty"`
	TargetIdentity       string            `json:"targetIdentity,omitempty"`
}

// EcosystemSkillInfo summarizes one discovered skill.
type EcosystemSkillInfo struct {
	ID          string `json:"id,omitempty"`
	Name        string `json:"name"`
	Description string `json:"description,omitempty"`
	Source      string `json:"source,omitempty"`
	Disabled    bool   `json:"disabled,omitempty"`
}

// EcosystemExternalHarnessInfo describes one external CLI agent bridge hook status.
type EcosystemExternalHarnessInfo struct {
	ID                       string   `json:"id"`
	Name                     string   `json:"name"`
	Scope                    string   `json:"scope"` // "user" | "project"
	Detected                 bool     `json:"detected"`
	BinaryPath               string   `json:"binaryPath,omitempty"`
	SupportsHook             bool     `json:"supportsHook"`
	Hooked                   bool     `json:"hooked"`
	NeedsRepair              bool     `json:"needsRepair,omitempty"`
	HookEvents               []string `json:"hookEvents,omitempty"`
	HookIssues               []string `json:"hookIssues,omitempty"`
	SettingsPath             string   `json:"settingsPath,omitempty"`
	Note                     string   `json:"note,omitempty"`
	UninstallRemoved         int      `json:"uninstallRemoved,omitempty"`
	UninstallEvents          []string `json:"uninstallEvents,omitempty"`
	UninstallCommand         string   `json:"uninstallCommand,omitempty"`
	UninstallPreservedUser   bool     `json:"uninstallPreservedUser,omitempty"`
	UninstallSkippedCombined int      `json:"uninstallSkippedCombined,omitempty"`
}

// EcosystemSnapshot returns a redacted full-settings snapshot covering hooks,
// external CLI harness bridges, MCP servers, skills, safety & agent preferences,
// extra PATHs, tools, trusted folders, keybindings, and secret audit.
type EcosystemSnapshot struct {
	Hooks                   []EcosystemHookInfo            `json:"hooks,omitempty"`
	ExternalHarnesses       []EcosystemExternalHarnessInfo `json:"externalHarnesses,omitempty"`
	MCPServers              []EcosystemMCPInfo             `json:"mcpServers,omitempty"`
	Skills                  []EcosystemSkillInfo           `json:"skills,omitempty"`
	SkillsDisableCompat     bool                           `json:"skillsDisableCompat,omitempty"`
	SkillsExtraDirs         []string                       `json:"skillsExtraDirs,omitempty"`
	SandboxCommands         bool                           `json:"sandboxCommands,omitempty"`
	SensitiveFilePolicy     string                         `json:"sensitiveFilePolicy,omitempty"`
	RequireCmdPermission    bool                           `json:"requireCmdPermission,omitempty"`
	SecretBackend           string                         `json:"secretBackend,omitempty"`
	WebSearchEnabled        bool                           `json:"webSearchEnabled"`
	WebSearchProvider       string                         `json:"webSearchProvider,omitempty"`
	WebRequirePermission    bool                           `json:"webRequirePermission,omitempty"`
	WebTimeoutSec           int                            `json:"webTimeoutSec,omitempty"`
	WebMaxResults           int                            `json:"webMaxResults,omitempty"`
	AutoCompact             bool                           `json:"autoCompact"`
	BackgroundCompaction    bool                           `json:"backgroundCompaction,omitempty"`
	AutoVerify              string                         `json:"autoVerify,omitempty"`
	EnableRepoMap           bool                           `json:"enableRepoMap"`
	ThinkingDisplay         string                         `json:"thinkingDisplay,omitempty"`
	ShowToolArgs            bool                           `json:"showToolArgs"`
	ShowTimestamps          bool                           `json:"showTimestamps"`
	ShowTokenSpeed          bool                           `json:"showTokenSpeed,omitempty"`
	NativeAgentEnabled      bool                           `json:"nativeAgentEnabled"`
	CompactionThreshold     float64                        `json:"compactionThreshold,omitempty"`
	ContextWindowOverride   int                            `json:"contextWindowOverride,omitempty"`
	MaxInputTokensOverride  int                            `json:"maxInputTokensOverride,omitempty"`
	MaxOutputTokensOverride int                            `json:"maxOutputTokensOverride,omitempty"`
	MaxStepsPerTurn         int                            `json:"maxStepsPerTurn,omitempty"`
	MaxCostUSDPerTurn       float64                        `json:"maxCostUsdPerTurn,omitempty"`
	GoalMaxIterations       int                            `json:"goalMaxIterations,omitempty"`
	LoopDefaultMaxIters     int                            `json:"loopDefaultMaxIters,omitempty"`
	PermissionTimeoutSec    int                            `json:"permissionTimeoutSec,omitempty"`
	SubagentModel           string                         `json:"subagentModel,omitempty"`
	ExtraPaths              []string                       `json:"extraPaths,omitempty"`
	Tools                   map[string]string              `json:"tools,omitempty"`
	TrustedFolders          []string                       `json:"trustedFolders,omitempty"`
	WorkspaceTrustDirect    bool                           `json:"workspaceTrustDirect,omitempty"`
	WorkspaceTrustParent    string                         `json:"workspaceTrustParent,omitempty"`
	DaemonActive            bool                           `json:"daemonActive,omitempty"`
	Keybindings             map[string]string              `json:"keybindings,omitempty"`
	SecretsPath             string                         `json:"secretsPath,omitempty"`
	SecretsModeOK           bool                           `json:"secretsModeOk,omitempty"`
	SecretsWarning          string                         `json:"secretsWarning,omitempty"`
	ThemeAccentOverride     string                         `json:"themeAccentOverride,omitempty"`
	ThemeBackground         string                         `json:"themeBackground,omitempty"`
	ThemeForeground         string                         `json:"themeForeground,omitempty"`
	ThemeSyntax             string                         `json:"themeSyntax,omitempty"`
	ThemeDark               string                         `json:"themeDark,omitempty"`
	ThemeLight              string                         `json:"themeLight,omitempty"`
}

// ProviderUpsertRequest creates or updates an LLM provider and optional API key.
type ProviderUpsertRequest struct {
	ID                    string            `json:"id"`
	Name                  string            `json:"name,omitempty"`
	Kind                  string            `json:"kind"` // "anthropic" | "openai-chat" | "openai-responses" | "gemini"
	BaseURL               string            `json:"baseUrl,omitempty"`
	APIKeyEnv             string            `json:"apiKeyEnv,omitempty"`
	APIKey                string            `json:"apiKey,omitempty"` // stored only in 0600 sidecar secrets file
	ClearAPIKey           bool              `json:"clearApiKey,omitempty"`
	AllowInsecureHTTP     bool              `json:"allowInsecureHttp,omitempty"`
	TimeoutSec            int               `json:"timeoutSec,omitempty"`
	Headers               map[string]string `json:"headers,omitempty"`
	HeadersSet            bool              `json:"headersSet,omitempty"`
	ModelIDs              []string          `json:"modelIds,omitempty"`
	Models                []RemoteModelInfo `json:"models,omitempty"`
	RemoveModelIDs        []string          `json:"removeModelIds,omitempty"`
	RefreshExistingModels bool              `json:"refreshExistingModels,omitempty"`
	ContextWindow         int               `json:"contextWindow,omitempty"`
	MaxInputTokens        int               `json:"maxInputTokens,omitempty"`
	MaxOutputTokens       int               `json:"maxOutputTokens,omitempty"`
	Disabled              bool              `json:"disabled,omitempty"`
	MergeOnly             bool              `json:"mergeOnly,omitempty"` // when true, preserve existing non-empty fields if omitted in req
}

// RemoteModelInfo describes a model returned by a provider's remote /models API
// (enriched via local probes, cached models.dev, or built-in catalog).
type RemoteModelInfo struct {
	ID                     string  `json:"id"`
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
	MetadataSource         string  `json:"metadataSource,omitempty"`
}

// FetchModelsRequest configures remote /models fetching against either a saved
// provider ID or an unsaved draft provider configuration.
type FetchModelsRequest struct {
	ProviderID           string                 `json:"providerId,omitempty"`
	Draft                *ProviderUpsertRequest `json:"draft,omitempty"`
	ForceRefreshMetadata bool                   `json:"forceRefreshMetadata,omitempty"`
	SkipExternalMetadata bool                   `json:"skipExternalMetadata,omitempty"`
}

// FetchModelsResult returns remote models discovered for a provider.
type FetchModelsResult struct {
	ProviderID   string            `json:"providerId"`
	Models       []RemoteModelInfo `json:"models"`
	LatencyMs    int64             `json:"latencyMs,omitempty"`
	EnrichedFrom string            `json:"enrichedFrom,omitempty"`
	Warning      string            `json:"warning,omitempty"`
}

// ModelMetadataLookupRequest auto-detects limits and capabilities for a single
// model ID from recent provider fetches, cached models.dev, or built-in catalog.
type ModelMetadataLookupRequest struct {
	ProviderID   string                 `json:"providerId,omitempty"`
	ModelID      string                 `json:"modelId"`
	Draft        *ProviderUpsertRequest `json:"draft,omitempty"`
	ForceRefresh bool                   `json:"forceRefresh,omitempty"`
}

// EcosystemMutationRequest mutates hooks, MCP servers, skills, safety, extra PATHs,
// keybindings, or custom theme accent colors.
type EcosystemMutationRequest struct {
	Op              string            `json:"op"` // "add_hook" | "delete_hook" | "toggle_hook" | "toggle_mcp" | "toggle_skill" | "set_safety" | "add_path" | "remove_path" | "set_keybinding" | "delete_keybinding" | "set_accent" | "fix_secrets_perm"
	Key             string            `json:"key,omitempty"`
	Value           string            `json:"value,omitempty"`
	Secondary       string            `json:"secondary,omitempty"`
	Tertiary        string            `json:"tertiary,omitempty"`
	Index           int               `json:"index,omitempty"`
	IntVal          int               `json:"intVal,omitempty"`
	BoolVal         bool              `json:"boolVal,omitempty"`
	ContextWindow   int               `json:"contextWindow,omitempty"`
	MaxInputTokens  int               `json:"maxInputTokens,omitempty"`
	MaxOutputTokens int               `json:"maxOutputTokens,omitempty"`
	LimitsSet       bool              `json:"limitsSet,omitempty"`
	Args            []string          `json:"args,omitempty"`
	Env             map[string]string `json:"env,omitempty"`
	EnvSet          bool              `json:"envSet,omitempty"`
	Headers         map[string]string `json:"headers,omitempty"`
	HeadersSet      bool              `json:"headersSet,omitempty"`

	// Reject a stale secrets form if the server, source, workspace or target changed.
	ExpectedMCPBinding string `json:"expectedMcpBinding,omitempty"`
}

// ConfigAdvancedPort is an optional segregated extension of ConfigPort implemented
// identically by local and remote WorkbenchClient.Config adapters for Wave D
// full settings CRUD (Providers, Hooks, MCP, Skills, Safety, Extra PATHs, Keybindings).
type ConfigAdvancedPort interface {
	InspectEcosystem(ctx context.Context) (EcosystemSnapshot, error)
	UpsertProvider(ctx context.Context, req ProviderUpsertRequest) (ConfigSnapshot, error)
	DeleteProvider(ctx context.Context, providerID string) (ConfigSnapshot, error)
	FetchProviderModels(ctx context.Context, providerID string) (FetchModelsResult, error)
	FetchProviderModelsWithOptions(ctx context.Context, req FetchModelsRequest) (FetchModelsResult, error)
	LookupModelMetadata(ctx context.Context, req ModelMetadataLookupRequest) (RemoteModelInfo, error)
	MutateEcosystem(ctx context.Context, req EcosystemMutationRequest) (EcosystemSnapshot, error)
}
