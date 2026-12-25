package daemon

const (
	ActionMuxFilesTree      = "mux.files.tree"
	ActionMuxFilesPreview   = "mux.files.preview"
	ActionMuxFilesSearch    = "mux.files.search"
	ActionMuxGitStatus      = "mux.git.status"
	ActionMuxGitDiff        = "mux.git.diff"
	ActionMuxGitStage       = "mux.git.stage"
	ActionMuxGitCommit      = "mux.git.commit"
	ActionMuxGitBranches    = "mux.git.branches"
	ActionMuxGitBranch      = "mux.git.branch"
	ActionMuxGitLog         = "mux.git.log"
	ActionMuxWorktreeList   = "mux.worktree.list"
	ActionMuxWorktreeCreate = "mux.worktree.create"
	ActionMuxWorktreeRemove = "mux.worktree.remove"
	ActionMuxConfigGet      = "mux.config.get"
	ActionMuxConfigUpdate   = "mux.config.update"
	ActionMuxConfigReload   = "mux.config.reload"
)

// --- Files Wire DTOs ---

type MuxFilesTreeRequest struct {
	Workspace   string   `json:"workspace,omitempty"`
	WorkspaceID int      `json:"workspaceId,omitempty"`
	Filter      string   `json:"filter,omitempty"`
	Expanded    []string `json:"expanded,omitempty"`
	Limit       int      `json:"limit,omitempty"`
}

type MuxFilesTreeEntry struct {
	Path     string `json:"path"`
	RelPath  string `json:"relPath"`
	Name     string `json:"name"`
	Depth    int    `json:"depth"`
	Dir      bool   `json:"dir,omitempty"`
	Expanded bool   `json:"expanded,omitempty"`
}

type MuxFilesTreeResponse struct {
	WorkspaceID  int                 `json:"workspaceId"`
	WorkspaceRef string              `json:"workspaceRef,omitempty"`
	Root         string              `json:"root"`
	Entries      []MuxFilesTreeEntry `json:"entries"`
	Truncated    bool                `json:"truncated,omitempty"`
}

type MuxFilePreviewRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Path        string `json:"path"`
	MaxBytes    int64  `json:"maxBytes,omitempty"`
	StartLine   int    `json:"startLine,omitempty"`
	MaxLines    int    `json:"maxLines,omitempty"`
}

type MuxFilePreviewResponse struct {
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

type MuxFileSearchRequest struct {
	Workspace     string `json:"workspace,omitempty"`
	WorkspaceID   int    `json:"workspaceId,omitempty"`
	Query         string `json:"query"`
	CaseSensitive bool   `json:"caseSensitive,omitempty"`
	Regex         bool   `json:"regex,omitempty"`
	Include       string `json:"include,omitempty"`
	Exclude       string `json:"exclude,omitempty"`
	Limit         int    `json:"limit,omitempty"`
}

type MuxFileSearchHit struct {
	Path    string `json:"path"`
	RelPath string `json:"relPath"`
	Line    int    `json:"line"`
	Column  int    `json:"column,omitempty"`
	Text    string `json:"text"`
}

type MuxFileSearchResponse struct {
	WorkspaceID int                `json:"workspaceId"`
	Root        string             `json:"root"`
	Query       string             `json:"query"`
	Hits        []MuxFileSearchHit `json:"hits"`
	Truncated   bool               `json:"truncated,omitempty"`
}

// --- Git & Worktree Wire DTOs ---

type MuxGitTargetRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
}

type MuxGitFileStatus struct {
	Path       string `json:"path"`
	OldPath    string `json:"oldPath,omitempty"`
	Index      string `json:"index,omitempty"`
	Worktree   string `json:"worktree,omitempty"`
	Staged     bool   `json:"staged,omitempty"`
	Changed    bool   `json:"changed,omitempty"`
	Untracked  bool   `json:"untracked,omitempty"`
	Conflicted bool   `json:"conflicted,omitempty"`
}

type MuxGitStatusResponse struct {
	WorkspaceID     int                `json:"workspaceId"`
	WorkspaceRef    string             `json:"workspaceRef,omitempty"`
	Root            string             `json:"root"`
	Branch          string             `json:"branch"`
	Head            string             `json:"head,omitempty"`
	Upstream        string             `json:"upstream,omitempty"`
	Ahead           int                `json:"ahead,omitempty"`
	Behind          int                `json:"behind,omitempty"`
	Detached        bool               `json:"detached,omitempty"`
	HasCommits      bool               `json:"hasCommits,omitempty"`
	MergeInProgress bool               `json:"mergeInProgress,omitempty"`
	Files           []MuxGitFileStatus `json:"files"`
}

type MuxGitDiffRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Path        string `json:"path"`
	Staged      bool   `json:"staged,omitempty"`
}

type MuxGitDiffResponse struct {
	WorkspaceID int    `json:"workspaceId"`
	Path        string `json:"path"`
	Staged      bool   `json:"staged,omitempty"`
	Diff        string `json:"diff"`
	Truncated   bool   `json:"truncated,omitempty"`
}

type MuxGitStageRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Op          string `json:"op"`
	Path        string `json:"path,omitempty"`
}

type MuxGitCommitRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Message     string `json:"message"`
	Amend       bool   `json:"amend,omitempty"`
}

type MuxGitBranchInfo struct {
	Name     string `json:"name"`
	Ref      string `json:"ref"`
	Upstream string `json:"upstream,omitempty"`
	Hash     string `json:"hash,omitempty"`
	Subject  string `json:"subject,omitempty"`
	Worktree string `json:"worktree,omitempty"`
	Current  bool   `json:"current,omitempty"`
	Remote   bool   `json:"remote,omitempty"`
}

type MuxGitBranchesResponse struct {
	WorkspaceID int                `json:"workspaceId"`
	Root        string             `json:"root"`
	Branches    []MuxGitBranchInfo `json:"branches"`
}

type MuxGitBranchActionRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Op          string `json:"op"`
	Name        string `json:"name"`
	NewName     string `json:"newName,omitempty"`
	From        string `json:"from,omitempty"`
	SwitchTo    bool   `json:"switchTo,omitempty"`
}

type MuxGitLogRequest struct {
	Workspace   string `json:"workspace,omitempty"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Path        string `json:"path,omitempty"`
	Limit       int    `json:"limit,omitempty"`
}

type MuxGitCommitSummary struct {
	Hash    string `json:"hash"`
	Author  string `json:"author"`
	Age     string `json:"age,omitempty"`
	Date    string `json:"date,omitempty"`
	Refs    string `json:"refs,omitempty"`
	Subject string `json:"subject"`
}

type MuxGitLogResponse struct {
	WorkspaceID int                   `json:"workspaceId"`
	Root        string                `json:"root"`
	Commits     []MuxGitCommitSummary `json:"commits"`
}

type MuxWorktreeInfo struct {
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

type MuxWorktreeListResponse struct {
	Root      string            `json:"root"`
	Worktrees []MuxWorktreeInfo `json:"worktrees"`
}

type MuxWorktreeCreateRequest struct {
	Name        string `json:"name"`
	BaseRef     string `json:"baseRef,omitempty"`
	InitialKind string `json:"initialKind,omitempty"`
	NoSetup     bool   `json:"noSetup,omitempty"`
}

type MuxWorktreeCreateResponse struct {
	OK            bool             `json:"ok"`
	ActivePaneUID string           `json:"activePaneUid,omitempty"`
	Workspace     MuxWorkspaceInfo `json:"workspace"`
}

type MuxWorktreeRemoveRequest struct {
	Target     string `json:"target"`
	Force      bool   `json:"force,omitempty"`
	NoTeardown bool   `json:"noTeardown,omitempty"`
}

type MuxGitActionResponse struct {
	OK          bool   `json:"ok"`
	WorkspaceID int    `json:"workspaceId,omitempty"`
	Op          string `json:"op,omitempty"`
	Branch      string `json:"branch,omitempty"`
	Message     string `json:"message,omitempty"`
}

// --- Config & Model Catalog Wire DTOs ---

type MuxProviderSummary struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	Kind       string `json:"kind"`
	BaseURL    string `json:"baseUrl,omitempty"`
	APIKeyEnv  string `json:"apiKeyEnv,omitempty"`
	HasAPIKey  bool   `json:"hasApiKey,omitempty"`
	Disabled   bool   `json:"disabled,omitempty"`
	ModelCount int    `json:"modelCount"`
}

type MuxModelSummary struct {
	ProviderID       string `json:"providerId"`
	ModelID          string `json:"modelId"`
	Name             string `json:"name"`
	ContextWindow    int    `json:"contextWindow,omitempty"`
	MaxOutputTokens  int    `json:"maxOutputTokens,omitempty"`
	SupportsThinking bool   `json:"supportsThinking,omitempty"`
	SupportsTools    bool   `json:"supportsTools,omitempty"`
	Disabled         bool   `json:"disabled,omitempty"`
	IsDefault        bool   `json:"isDefault,omitempty"`
}

type MuxConfigSnapshot struct {
	ConfigPath           string               `json:"configPath,omitempty"`
	ProjectConfigPath    string               `json:"projectConfigPath,omitempty"`
	UserName             string               `json:"userName"`
	DefaultAgent         string               `json:"defaultAgent,omitempty"`
	DefaultProvider      string               `json:"defaultProvider,omitempty"`
	DefaultModel         string               `json:"defaultModel,omitempty"`
	DefaultMode          string               `json:"defaultMode,omitempty"`
	ReasoningEffort      string               `json:"reasoningEffort,omitempty"`
	ThemeName            string               `json:"themeName,omitempty"`
	ThemeMode            string               `json:"themeMode,omitempty"`
	MouseCapture         bool                 `json:"mouseCapture"`
	SidebarShowPanes     bool                 `json:"sidebarShowPanes"`
	ActivityIcons        string               `json:"activityIcons,omitempty"`
	DesktopNotifications string               `json:"desktopNotifications,omitempty"`
	TerminalScrollback   int                  `json:"terminalScrollback,omitempty"`
	SessionRestore       string               `json:"sessionRestore,omitempty"`
	Shell                string               `json:"shell,omitempty"`
	WorkspaceRoot        string               `json:"workspaceRoot,omitempty"`
	WorkspaceTrusted     bool                 `json:"workspaceTrusted"`
	AvailableThemes      []string             `json:"availableThemes"`
	Providers            []MuxProviderSummary `json:"providers"`
	Models               []MuxModelSummary    `json:"models"`
}

type MuxConfigUpdateRequest struct {
	UserName             *string `json:"userName,omitempty"`
	ThemeName            *string `json:"themeName,omitempty"`
	ThemeMode            *string `json:"themeMode,omitempty"`
	MouseCapture         *bool   `json:"mouseCapture,omitempty"`
	SidebarShowPanes     *bool   `json:"sidebarShowPanes,omitempty"`
	ActivityIcons        *string `json:"activityIcons,omitempty"`
	DesktopNotifications *string `json:"desktopNotifications,omitempty"`
	TerminalScrollback   *int    `json:"terminalScrollback,omitempty"`
	DefaultProvider      *string `json:"defaultProvider,omitempty"`
	DefaultModel         *string `json:"defaultModel,omitempty"`
	DefaultMode          *string `json:"defaultMode,omitempty"`
	ReasoningEffort      *string `json:"reasoningEffort,omitempty"`
	TrustWorkspace       *bool   `json:"trustWorkspace,omitempty"`
	Persist              bool    `json:"persist,omitempty"`
}
