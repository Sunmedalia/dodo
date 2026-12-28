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

// EcosystemSnapshot returns a redacted settings snapshot covering hooks,
// external CLI harness bridges, Bot configuration, extra PATHs, tools,
// trusted folders, keybindings, secret file permissions, and theme overrides.
type EcosystemSnapshot struct {
	Hooks                []EcosystemHookInfo            `json:"hooks,omitempty"`
	ExternalHarnesses    []EcosystemExternalHarnessInfo `json:"externalHarnesses,omitempty"`
	Bot                  BotConfigInfo                  `json:"bot"`
	ExtraPaths           []string                       `json:"extraPaths,omitempty"`
	Tools                map[string]string              `json:"tools,omitempty"`
	TrustedFolders       []string                       `json:"trustedFolders,omitempty"`
	WorkspaceTrustDirect bool                           `json:"workspaceTrustDirect,omitempty"`
	WorkspaceTrustParent string                         `json:"workspaceTrustParent,omitempty"`
	DaemonActive         bool                           `json:"daemonActive,omitempty"`
	Keybindings          map[string]string              `json:"keybindings,omitempty"`
	SecretsPath          string                         `json:"secretsPath,omitempty"`
	SecretsModeOK        bool                           `json:"secretsModeOk,omitempty"`
	SecretsWarning       string                         `json:"secretsWarning,omitempty"`
	ThemeAccentOverride  string                         `json:"themeAccentOverride,omitempty"`
	ThemeBackground      string                         `json:"themeBackground,omitempty"`
	ThemeForeground      string                         `json:"themeForeground,omitempty"`
	ThemeSyntax          string                         `json:"themeSyntax,omitempty"`
	ThemeDark            string                         `json:"themeDark,omitempty"`
	ThemeLight           string                         `json:"themeLight,omitempty"`
}

// EcosystemMutationRequest mutates hooks, extra PATHs, keybindings,
// external CLI hooks, or custom theme overrides.
type EcosystemMutationRequest struct {
	Op        string            `json:"op"` // "add_hook" | "delete_hook" | "toggle_hook" | "add_path" | "remove_path" | "set_keybinding" | "delete_keybinding" | "set_accent" | "fix_secrets_perm" | "install_external_hook" | "uninstall_external_hook"
	Key       string            `json:"key,omitempty"`
	Value     string            `json:"value,omitempty"`
	Secondary string            `json:"secondary,omitempty"`
	Tertiary  string            `json:"tertiary,omitempty"`
	Index     int               `json:"index,omitempty"`
	IntVal    int               `json:"intVal,omitempty"`
	BoolVal   bool              `json:"boolVal,omitempty"`
	Args      []string          `json:"args,omitempty"`
	Env       map[string]string `json:"env,omitempty"`
	EnvSet    bool              `json:"envSet,omitempty"`
}

// ConfigAdvancedPort is an optional segregated extension of ConfigPort implemented
// identically by local and remote WorkbenchClient.Config adapters for Hooks,
// External Harnesses, Bot settings, Extra PATHs, and Keybindings.
type ConfigAdvancedPort interface {
	InspectEcosystem(ctx context.Context) (EcosystemSnapshot, error)
	MutateEcosystem(ctx context.Context, req EcosystemMutationRequest) (EcosystemSnapshot, error)
	GetBotConfig(ctx context.Context) (BotConfigInfo, error)
	UpdateBotConfig(ctx context.Context, req BotConfigUpdateRequest) (BotConfigInfo, error)
	SetBotAPIKey(ctx context.Context, apiKey string) (BotConfigInfo, error)
	DeleteBotAPIKey(ctx context.Context) (BotConfigInfo, error)
}
