package appport

import "context"

// --- Files Domain Models & Port ---

// FilesTreeRequest queries a workspace's file tree with client-isolated directory expansion.
type FilesTreeRequest struct {
	Workspace   string   `json:"workspace,omitempty"`
	WorkspaceID int      `json:"workspaceId,omitempty"`
	Filter      string   `json:"filter,omitempty"`
	Expanded    []string `json:"expanded,omitempty"`
	Flat        bool     `json:"flat,omitempty"`
	Limit       int      `json:"limit,omitempty"`
}

// FilesTreeEntry describes one flattened row in a workspace file tree.
type FilesTreeEntry struct {
	Path     string `json:"path"`
	RelPath  string `json:"relPath"`
	Name     string `json:"name"`
	Depth    int    `json:"depth"`
	Dir      bool   `json:"dir,omitempty"`
	Expanded bool   `json:"expanded,omitempty"`
}

// FilesTreeResult holds the visible file tree rows for a workspace.
type FilesTreeResult struct {
	WorkspaceID  int              `json:"workspaceId"`
	WorkspaceRef string           `json:"workspaceRef,omitempty"`
	Root         string           `json:"root"`
	Entries      []FilesTreeEntry `json:"entries"`
	Truncated    bool             `json:"truncated,omitempty"`
}

// FilePreviewRequest requests a bounded read-only file preview within a workspace.
type FilePreviewRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Path        string `json:"path"`
	MaxBytes    int64  `json:"maxBytes,omitempty"`
	StartLine   int    `json:"startLine,omitempty"`
	MaxLines    int    `json:"maxLines,omitempty"`
}

// FilePreviewResult returns bounded text lines and metadata for one workspace file.
type FilePreviewResult struct {
	WorkspaceID int      `json:"workspaceId"`
	Root        string   `json:"root"`
	Path        string   `json:"path"`
	RelPath     string   `json:"relPath"`
	Lines       []string `json:"lines"`
	TotalLines  int      `json:"totalLines"`
	StartLine   int      `json:"startLine"`
	Size        int64    `json:"size,omitempty"`
	Truncated   bool     `json:"truncated,omitempty"`
	Binary      bool     `json:"binary,omitempty"`
	Language    string   `json:"language,omitempty"`
}

// FileSearchRequest searches file content across a workspace.
type FileSearchRequest struct {
	Workspace     string `json:"workspace,omitempty"`
	WorkspaceID   int    `json:"workspaceId,omitempty"`
	Query         string `json:"query"`
	CaseSensitive bool   `json:"caseSensitive,omitempty"`
	Regex         bool   `json:"regex,omitempty"`
	Include       string `json:"include,omitempty"`
	Exclude       string `json:"exclude,omitempty"`
	Limit         int    `json:"limit,omitempty"`
}

// FileSearchHit describes one content match inside a workspace file.
type FileSearchHit struct {
	Path    string `json:"path"`
	RelPath string `json:"relPath"`
	Line    int    `json:"line"`
	Column  int    `json:"column,omitempty"`
	Text    string `json:"text"`
}

// FileSearchResult holds workspace content search results.
type FileSearchResult struct {
	WorkspaceID int             `json:"workspaceId"`
	Root        string          `json:"root"`
	Query       string          `json:"query"`
	Hits        []FileSearchHit `json:"hits"`
	Truncated   bool            `json:"truncated,omitempty"`
}

// FilesPort browses workspace file trees, previews files, and searches workspace content.
type FilesPort interface {
	ListFilesTree(ctx context.Context, req FilesTreeRequest) (FilesTreeResult, error)
	ReadFilePreview(ctx context.Context, req FilePreviewRequest) (FilePreviewResult, error)
	SearchFiles(ctx context.Context, req FileSearchRequest) (FileSearchResult, error)
}

// --- Git & Worktree Domain Models & Port ---

// GitTargetRequest scopes a git or worktree query to a workspace.
type GitTargetRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
}

// GitFileStatus describes one modified, staged, untracked, or conflicted file.
type GitFileStatus struct {
	Path       string `json:"path"`
	OldPath    string `json:"oldPath,omitempty"`
	Index      string `json:"index,omitempty"`
	Worktree   string `json:"worktree,omitempty"`
	Added      int    `json:"added,omitempty"`
	Removed    int    `json:"removed,omitempty"`
	Staged     bool   `json:"staged,omitempty"`
	Changed    bool   `json:"changed,omitempty"`
	Untracked  bool   `json:"untracked,omitempty"`
	Conflicted bool   `json:"conflicted,omitempty"`
}

// GitStatusResult reports branch, upstream, and working-tree status for a workspace.
type GitStatusResult struct {
	WorkspaceID     int             `json:"workspaceId"`
	WorkspaceRef    string          `json:"workspaceRef,omitempty"`
	Root            string          `json:"root"`
	Branch          string          `json:"branch"`
	Head            string          `json:"head,omitempty"`
	Upstream        string          `json:"upstream,omitempty"`
	Ahead           int             `json:"ahead,omitempty"`
	Behind          int             `json:"behind,omitempty"`
	Detached        bool            `json:"detached,omitempty"`
	HasCommits      bool            `json:"hasCommits,omitempty"`
	MergeInProgress bool            `json:"mergeInProgress,omitempty"`
	Files           []GitFileStatus `json:"files"`
}

// GitDiffRequest requests a unified diff for one path (staged or unstaged).
type GitDiffRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Path        string `json:"path"`
	Staged      bool   `json:"staged,omitempty"`
}

// GitDiffResult returns a bounded unified diff for one file.
type GitDiffResult struct {
	WorkspaceID int    `json:"workspaceId"`
	Path        string `json:"path"`
	Staged      bool   `json:"staged,omitempty"`
	Diff        string `json:"diff"`
	Truncated   bool   `json:"truncated,omitempty"`
	Binary      bool   `json:"binary,omitempty"`
}

// GitStageRequest stages, unstages, or discards working-tree changes.
type GitStageRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Op          string `json:"op"` // "stage" | "unstage" | "stage_all" | "unstage_all" | "discard"
	Path        string `json:"path,omitempty"`
}

// GitCommitRequest commits staged changes in a workspace.
type GitCommitRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Message     string `json:"message"`
	Amend       bool   `json:"amend,omitempty"`
}

// GitBranchInfo describes one local or remote Git branch.
type GitBranchInfo struct {
	Name     string `json:"name"`
	Ref      string `json:"ref"`
	Upstream string `json:"upstream,omitempty"`
	Hash     string `json:"hash,omitempty"`
	Subject  string `json:"subject,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	Current  bool   `json:"current,omitempty"`
	Remote   bool   `json:"remote,omitempty"`
}

// GitBranchesResult lists Git branches for a workspace.
type GitBranchesResult struct {
	WorkspaceID int             `json:"workspaceId"`
	Root        string          `json:"root"`
	Branches    []GitBranchInfo `json:"branches"`
}

// GitBranchActionRequest creates, switches, renames, or deletes a branch.
type GitBranchActionRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Op          string `json:"op"` // "switch" | "create" | "delete" | "rename"
	Name        string `json:"name"`
	NewName     string `json:"newName,omitempty"`
	From        string `json:"from,omitempty"`
	SwitchTo    bool   `json:"switchTo,omitempty"`
	Track       bool   `json:"track,omitempty"`
}

// GitLogRequest queries recent commit history for a workspace or path.
type GitLogRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Path        string `json:"path,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

// GitCommitSummary describes one commit entry in git log.
type GitCommitSummary struct {
	Hash    string `json:"hash"`
	Author  string `json:"author"`
	Age     string `json:"age,omitempty"`
	Date    string `json:"date,omitempty"`
	Refs    string `json:"refs,omitempty"`
	Subject string `json:"subject"`
}

// GitLogResult lists recent commits for a workspace.
type GitLogResult struct {
	WorkspaceID int                `json:"workspaceId"`
	Root        string             `json:"root"`
	Commits     []GitCommitSummary `json:"commits"`
}

// WorktreeInfo describes one registered Git worktree and any open workspace bound to it.
type WorktreeInfo struct {
	Path         string `json:"path"`
	HEAD         string `json:"head,omitempty"`
	Branch       string `json:"branch,omitempty"`
	Bare         bool   `json:"bare,omitempty"`
	Detached     bool   `json:"detached,omitempty"`
	Locked       bool   `json:"locked,omitempty"`
	Prunable     bool   `json:"prunable,omitempty"`
	IsMain       bool   `json:"isMain,omitempty"`
	WorkspaceID  int    `json:"workspaceId,omitempty"`
	WorkspaceRef string `json:"workspaceRef,omitempty"`
}

// WorktreeListResult lists Git worktrees for the project repository.
type WorktreeListResult struct {
	Root      string         `json:"root"`
	Worktrees []WorktreeInfo `json:"worktrees"`
}

// WorktreeCreateRequest creates a new isolated Git worktree workspace.
type WorktreeCreateRequest struct {
	Name        string `json:"name"`
	BaseRef     string `json:"baseRef,omitempty"`
	InitialKind string `json:"initialKind,omitempty"`
	NoSetup     bool   `json:"noSetup,omitempty"`
}

// WorktreeChangeEntry describes one uncommitted change captured by SnapshotWorktreeChanges.
type WorktreeChangeEntry struct {
	Status string `json:"status"`
	Path   string `json:"path"`
	Orig   string `json:"orig,omitempty"`
	Digest string `json:"digest,omitempty"`
	Index  string `json:"index,omitempty"`
}

// WorktreeSnapshotResult holds the point-in-time uncommitted changes in a worktree.
type WorktreeSnapshotResult struct {
	Root    string                `json:"root"`
	Clean   bool                  `json:"clean"`
	Summary string                `json:"summary,omitempty"`
	Changes []WorktreeChangeEntry `json:"changes,omitempty"`
}

// WorktreeRemoveRequest closes (if open) and removes an isolated Git worktree.
type WorktreeRemoveRequest struct {
	Target     string                  `json:"target"`
	Force      bool                    `json:"force,omitempty"`
	NoTeardown bool                    `json:"noTeardown,omitempty"`
	Confirmed  *WorktreeSnapshotResult `json:"confirmed,omitempty"`
}

// WorkspacePSInfo summarizes cross-worktree git, review, agent, and port health.
type WorkspacePSInfo struct {
	DaemonID           string     `json:"daemonId,omitempty"`
	Ref                string     `json:"ref"`
	UID                string     `json:"uid,omitempty"`
	ID                 int        `json:"id"`
	Title              string     `json:"title,omitempty"`
	Active             bool       `json:"active,omitempty"`
	Worktree           bool       `json:"worktree,omitempty"`
	Root               string     `json:"root,omitempty"`
	Branch             string     `json:"branch,omitempty"`
	BaseBranch         string     `json:"baseBranch,omitempty"`
	Dirty              bool       `json:"dirty,omitempty"`
	DirtyFiles         int        `json:"dirtyFiles,omitempty"`
	Ahead              int        `json:"ahead,omitempty"`
	Behind             int        `json:"behind,omitempty"`
	MergeConflicts     bool       `json:"mergeConflicts,omitempty"`
	PendingReviews     int        `json:"pendingReviews,omitempty"`
	AgentState         string     `json:"agentState,omitempty"`
	ActiveAgents       int        `json:"activeAgents,omitempty"`
	RunningAgents      int        `json:"runningAgents,omitempty"`
	PendingPermissions int        `json:"pendingPermissions,omitempty"`
	BlockedPaneRef     string     `json:"blockedPaneRef,omitempty"`
	BlockSource        string     `json:"blockSource,omitempty"`
	BlockSummary       string     `json:"blockSummary,omitempty"`
	SetupState         string     `json:"setupState,omitempty"`
	TabCount           int        `json:"tabCount,omitempty"`
	PaneCount          int        `json:"paneCount,omitempty"`
	Ports              []PortInfo `json:"ports,omitempty"`
	LastActivityMs     int64      `json:"lastActivityMs,omitempty"`
}

// WorkspacePSResult holds all workspace statuses returned by mux.ps.
type WorkspacePSResult struct {
	DaemonID   string            `json:"daemonId,omitempty"`
	Root       string            `json:"root,omitempty"`
	Workspaces []WorkspacePSInfo `json:"workspaces,omitempty"`
}

// ProjectTodoSnapshot captures one project's orchestration runs for cross-project Todos.
type ProjectTodoSnapshot struct {
	ProjectRoot  string       `json:"projectRoot"`
	ProjectName  string       `json:"projectName,omitempty"`
	Online       bool         `json:"online"`
	Error        string       `json:"error,omitempty"`
	LastSyncedAt string       `json:"lastSyncedAt,omitempty"`
	Runs         []RunSummary `json:"runs,omitempty"`
}

// WorktreeSafetyPort is an optional segregated extension implemented by local and
// remote WorkbenchClient adapters for worktree change verification, mux.ps, and
// integration tree fingerprinting.
type WorktreeSafetyPort interface {
	SnapshotWorktreeChanges(ctx context.Context, req GitTargetRequest) (WorktreeSnapshotResult, error)
	WorkspacePS(ctx context.Context, includePorts, noCache bool) (WorkspacePSResult, error)
	VerifyTreeFingerprint(ctx context.Context, target string) (string, error)
}

// GitActionResult reports the outcome of a git or worktree mutation.
type GitActionResult struct {
	OK          bool   `json:"ok"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Op          string `json:"op,omitempty"`
	Branch      string `json:"branch,omitempty"`
	Message     string `json:"message,omitempty"`
}

// GitPort provides repository status, diff, staging, commits, branches, log, and worktrees.
type GitPort interface {
	GitStatus(ctx context.Context, req GitTargetRequest) (GitStatusResult, error)
	GitDiff(ctx context.Context, req GitDiffRequest) (GitDiffResult, error)
	GitStage(ctx context.Context, req GitStageRequest) (GitActionResult, error)
	GitCommit(ctx context.Context, req GitCommitRequest) (GitActionResult, error)
	GitBranches(ctx context.Context, req GitTargetRequest) (GitBranchesResult, error)
	GitBranchAction(ctx context.Context, req GitBranchActionRequest) (GitActionResult, error)
	GitLog(ctx context.Context, req GitLogRequest) (GitLogResult, error)
	ListWorktrees(ctx context.Context, req GitTargetRequest) (WorktreeListResult, error)
	CreateWorktree(ctx context.Context, req WorktreeCreateRequest) (WorkspaceInfo, error)
	RemoveWorktree(ctx context.Context, req WorktreeRemoveRequest) (GitActionResult, error)
}

// --- Settings, Theme & Model Catalog Domain Models & Port ---

// ProviderSummary describes a configured LLM provider without leaking secret values.
type ProviderSummary struct {
	ID                string            `json:"id"`
	Name              string            `json:"name"`
	Kind              string            `json:"kind"`
	BaseURL           string            `json:"baseUrl,omitempty"`
	APIKeyEnv         string            `json:"apiKeyEnv,omitempty"`
	HasAPIKey         bool              `json:"hasApiKey,omitempty"`
	KeySource         string            `json:"keySource,omitempty"` // "env:<VAR>" | "secrets" | "keychain" | ""
	IsLocal           bool              `json:"isLocal,omitempty"`
	NeedsAPIKey       bool              `json:"needsApiKey,omitempty"`
	AllowInsecureHTTP bool              `json:"allowInsecureHttp,omitempty"`
	TimeoutSec        int               `json:"timeoutSec,omitempty"`
	ContextWindow     int               `json:"contextWindow,omitempty"`
	MaxInputTokens    int               `json:"maxInputTokens,omitempty"`
	MaxOutputTokens   int               `json:"maxOutputTokens,omitempty"`
	Headers           map[string]string `json:"headers,omitempty"`
	Disabled          bool              `json:"disabled,omitempty"`
	ModelCount        int               `json:"modelCount"`
}

// ModelSummary describes one selectable model bound to an LLM provider.
type ModelSummary struct {
	ProviderID                string  `json:"providerId"`
	ModelID                   string  `json:"modelId"`
	Name                      string  `json:"name"`
	ContextWindow             int     `json:"contextWindow,omitempty"`
	MaxInputTokens            int     `json:"maxInputTokens,omitempty"`
	MaxOutputTokens           int     `json:"maxOutputTokens,omitempty"`
	EffectiveContextWindow    int     `json:"effectiveContextWindow,omitempty"`
	EffectiveMaxInputTokens   int     `json:"effectiveMaxInputTokens,omitempty"`
	EffectiveMaxOutputTokens  int     `json:"effectiveMaxOutputTokens,omitempty"`
	SupportsThinking          bool    `json:"supportsThinking,omitempty"`
	EffectiveSupportsThinking bool    `json:"effectiveSupportsThinking,omitempty"`
	ThinkingMode              string  `json:"thinkingMode,omitempty"` // "" ("auto") | "on" | "off"
	SupportsTools             bool    `json:"supportsTools,omitempty"`
	InputPricePerMTok         float64 `json:"inputPricePerMTok,omitempty"`
	OutputPricePerMTok        float64 `json:"outputPricePerMTok,omitempty"`
	MetadataSource            string  `json:"metadataSource,omitempty"`
	Disabled                  bool    `json:"disabled,omitempty"`
	IsDefault                 bool    `json:"isDefault,omitempty"`
}

// ThemePresetSummary describes one available built-in or external theme preset.
type ThemePresetSummary struct {
	Name        string `json:"name"`
	Label       string `json:"label"`
	Description string `json:"description,omitempty"`
	Tone        string `json:"tone,omitempty"` // "dark" | "light" | "terminal"
	Custom      bool   `json:"custom,omitempty"`
	Featured    bool   `json:"featured,omitempty"`
}

// ConfigSnapshot is a redacted snapshot of effective workbench settings, themes, and models.
type ConfigSnapshot struct {
	ConfigPath                 string               `json:"configPath,omitempty"`
	ProjectConfigPath          string               `json:"projectConfigPath,omitempty"`
	ConfigWatchError           string               `json:"configWatchError,omitempty"`
	UserName                   string               `json:"userName"`
	UserNameConfigured         bool                 `json:"userNameConfigured,omitempty"`
	DefaultAgent               string               `json:"defaultAgent,omitempty"`
	DefaultProvider            string               `json:"defaultProvider,omitempty"`
	DefaultModel               string               `json:"defaultModel,omitempty"`
	DefaultMode                string               `json:"defaultMode,omitempty"`
	ReasoningEffort            string               `json:"reasoningEffort,omitempty"`
	ThemeName                  string               `json:"themeName,omitempty"`
	ThemeMode                  string               `json:"themeMode,omitempty"`
	ThemeDark                  string               `json:"themeDark,omitempty"`
	ThemeLight                 string               `json:"themeLight,omitempty"`
	ThemeBackground            string               `json:"themeBackground,omitempty"`
	ThemeForeground            string               `json:"themeForeground,omitempty"`
	ThemeAccent                string               `json:"themeAccent,omitempty"`
	ThemeSyntax                string               `json:"themeSyntax,omitempty"`
	ThemeOverrides             map[string]string    `json:"themeOverrides,omitempty"`
	MouseCapture               bool                 `json:"mouseCapture"`
	SidebarShowPanes           bool                 `json:"sidebarShowPanes"`
	SidebarLayout              string               `json:"sidebarLayout,omitempty"`
	ActivityIcons              string               `json:"activityIcons,omitempty"`
	DesktopNotifications       string               `json:"desktopNotifications,omitempty"`
	TerminalNotificationsInbox bool                 `json:"terminalNotificationsInbox"`
	TerminalScrollback         int                  `json:"terminalScrollback,omitempty"`
	SessionRestore             string               `json:"sessionRestore,omitempty"`
	ReviewDefaultViewMode      string               `json:"reviewDefaultViewMode,omitempty"`
	SecretBackend              string               `json:"secretBackend,omitempty"`
	Shell                      string               `json:"shell,omitempty"`
	ShellArgs                  []string             `json:"shellArgs,omitempty"`
	WorkspaceRoot              string               `json:"workspaceRoot,omitempty"`
	WorkspaceTrusted           bool                 `json:"workspaceTrusted"`
	WorkspaceTrustDirect       bool                 `json:"workspaceTrustDirect,omitempty"`
	WorkspaceTrustParent       string               `json:"workspaceTrustParent,omitempty"`
	TrustedFolders             []string             `json:"trustedFolders,omitempty"`
	Tools                      map[string]string    `json:"tools,omitempty"`
	SettingSources             map[string]string    `json:"settingSources,omitempty"`
	Keybindings                map[string]string    `json:"keybindings,omitempty"`
	AvailableThemes            []string             `json:"availableThemes"`
	ThemePresets               []ThemePresetSummary `json:"themePresets,omitempty"`
	Providers                  []ProviderSummary    `json:"providers"`
	Models                     []ModelSummary       `json:"models"`
}

// ConfigUpdateRequest patches one or more safe workbench settings and optionally persists them.
type ConfigUpdateRequest struct {
	UserName                   *string   `json:"userName,omitempty"`
	ThemeName                  *string   `json:"themeName,omitempty"`
	ThemeMode                  *string   `json:"themeMode,omitempty"`
	ThemeDark                  *string   `json:"themeDark,omitempty"`
	ThemeLight                 *string   `json:"themeLight,omitempty"`
	ThemeBackground            *string   `json:"themeBackground,omitempty"`
	ThemeForeground            *string   `json:"themeForeground,omitempty"`
	ThemeAccent                *string   `json:"themeAccent,omitempty"`
	ThemeSyntax                *string   `json:"themeSyntax,omitempty"`
	ResetThemeOverrides        bool      `json:"resetThemeOverrides,omitempty"`
	MouseCapture               *bool     `json:"mouseCapture,omitempty"`
	SidebarShowPanes           *bool     `json:"sidebarShowPanes,omitempty"`
	SidebarLayout              *string   `json:"sidebarLayout,omitempty"`
	ActivityIcons              *string   `json:"activityIcons,omitempty"`
	DesktopNotifications       *string   `json:"desktopNotifications,omitempty"`
	TerminalNotificationsInbox *bool     `json:"terminalNotificationsInbox,omitempty"`
	TerminalScrollback         *int      `json:"terminalScrollback,omitempty"`
	SessionRestore             *string   `json:"sessionRestore,omitempty"`
	ReviewDefaultViewMode      *string   `json:"reviewDefaultViewMode,omitempty"`
	SecretBackend              *string   `json:"secretBackend,omitempty"`
	Shell                      *string   `json:"shell,omitempty"`
	ShellArgs                  *[]string `json:"shellArgs,omitempty"`
	DefaultProvider            *string   `json:"defaultProvider,omitempty"`
	DefaultModel               *string   `json:"defaultModel,omitempty"`
	DefaultMode                *string   `json:"defaultMode,omitempty"`
	ReasoningEffort            *string   `json:"reasoningEffort,omitempty"`
	TrustWorkspace             *bool     `json:"trustWorkspace,omitempty"`
	ResetSettingKey            string    `json:"resetSettingKey,omitempty"`
	Persist                    bool      `json:"persist,omitempty"`
}

// ConfigPort reads, updates, and reloads workbench settings and model configuration.
type ConfigPort interface {
	GetConfig(ctx context.Context) (ConfigSnapshot, error)
	UpdateConfig(ctx context.Context, req ConfigUpdateRequest) (ConfigSnapshot, error)
	ReloadConfig(ctx context.Context) (ConfigSnapshot, error)
}

// --- Extended Group Member & Administration Operations ---

// GroupCandidate describes a live or spawnable agent eligible to join a group.
type GroupCandidate struct {
	Kind           string `json:"kind"`
	AgentID        string `json:"agentId"`
	DisplayName    string `json:"displayName"`
	SuggestedAlias string `json:"suggestedAlias"`
	PaneUID        string `json:"paneUid,omitempty"`
	PaneRef        string `json:"paneRef,omitempty"`
	WorkspaceRef   string `json:"workspaceRef,omitempty"`
	WorkspaceTitle string `json:"workspaceTitle,omitempty"`
	Branch         string `json:"branch,omitempty"`
	State          string `json:"state,omitempty"`
	BinaryPath     string `json:"binaryPath,omitempty"`
	Unavailable    string `json:"unavailable,omitempty"`
	AlreadyInGroup string `json:"alreadyInGroup,omitempty"`
	SupportsHook   bool   `json:"supportsHook,omitempty"`
	Hooked         bool   `json:"hooked,omitempty"`
}

// GroupAddMemberRequest adds or attaches an agent member to a group.
type GroupAddMemberRequest struct {
	Group            string `json:"group"`
	AgentID          string `json:"agentId,omitempty"`
	Pane             string `json:"pane,omitempty"`
	Alias            string `json:"alias,omitempty"`
	Role             string `json:"role,omitempty"`
	Source           string `json:"source,omitempty"`
	WorktreeMode     string `json:"worktreeMode,omitempty"`
	ManagedHidden    *bool  `json:"managedHidden,omitempty"`
	ProviderOverride string `json:"providerOverride,omitempty"`
	ModelOverride    string `json:"modelOverride,omitempty"`
	ReasoningEffort  string `json:"reasoningEffort,omitempty"`
	PrivilegeMode    string `json:"privilegeMode,omitempty"`
	Admin            bool   `json:"admin,omitempty"`
	SkipHistory      bool   `json:"skipHistory,omitempty"`
	AutoSuffixAlias  bool   `json:"autoSuffixAlias,omitempty"`
}

// GroupRemoveMemberRequest removes a member from a group.
type GroupRemoveMemberRequest struct {
	Group     string `json:"group"`
	Alias     string `json:"alias"`
	ClosePane bool   `json:"closePane,omitempty"`
}

// GroupMemberFailure reports one member that failed to wake or hide.
type GroupMemberFailure struct {
	MemberID string `json:"memberId,omitempty"`
	Alias    string `json:"alias"`
	Error    string `json:"error"`
}

// GroupWakeResult summarizes waking offline members in a group.
type GroupWakeResult struct {
	GroupID       string               `json:"groupId"`
	Woken         []GroupMemberSummary `json:"woken,omitempty"`
	ResumedCount  int                  `json:"resumedCount,omitempty"`
	AlreadyOnline int                  `json:"alreadyOnline,omitempty"`
	AlreadyWaking int                  `json:"alreadyWaking,omitempty"`
	Failed        []GroupMemberFailure `json:"failed,omitempty"`
}

// GroupHideResult summarizes hiding live member panes in a group.
type GroupHideResult struct {
	GroupID       string               `json:"groupId"`
	Hidden        []string             `json:"hidden,omitempty"`
	AlreadyHidden int                  `json:"alreadyHidden,omitempty"`
	Offline       int                  `json:"offline,omitempty"`
	Failed        []GroupMemberFailure `json:"failed,omitempty"`
}

// GroupMemberPort extends GroupPort with member management and group administration.
type GroupMemberPort interface {
	ListGroupCandidates(ctx context.Context, groupRef string) ([]GroupCandidate, error)
	AddGroupMember(ctx context.Context, req GroupAddMemberRequest) (GroupMemberSummary, error)
	RemoveGroupMember(ctx context.Context, req GroupRemoveMemberRequest) (GroupMemberSummary, error)
	UpdateGroupTopic(ctx context.Context, groupRef, topic string) (GroupSummary, error)
	ArchiveGroup(ctx context.Context, groupRef string, archive bool) (GroupSummary, error)
	DeleteGroup(ctx context.Context, groupRef string) (GroupSummary, error)
	WakeGroupMembers(ctx context.Context, groupRef string, aliases []string) (GroupWakeResult, error)
	HideGroupMembers(ctx context.Context, groupRef string, aliases []string) (GroupHideResult, error)
}
