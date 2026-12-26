package daemon

import "dodo/internal/appport"

const (
	ActionMuxFilesTree        = "mux.files.tree"
	ActionMuxFilesPreview     = "mux.files.preview"
	ActionMuxFilesSearch      = "mux.files.search"
	ActionMuxGitStatus        = "mux.git.status"
	ActionMuxGitDiff          = "mux.git.diff"
	ActionMuxGitStage         = "mux.git.stage"
	ActionMuxGitCommit        = "mux.git.commit"
	ActionMuxGitBranches      = "mux.git.branches"
	ActionMuxGitBranch        = "mux.git.branch"
	ActionMuxGitLog           = "mux.git.log"
	ActionMuxWorktreeList     = "mux.worktree.list"
	ActionMuxWorktreeSnapshot = "mux.worktree.snapshot"
	ActionMuxWorktreeCreate   = "mux.worktree.create"
	ActionMuxWorktreeRemove   = "mux.worktree.remove"
	ActionMuxTasksFingerprint = "mux.tasks.fingerprint"
	ActionMuxConfigGet        = "mux.config.get"
	ActionMuxConfigUpdate     = "mux.config.update"
	ActionMuxConfigReload     = "mux.config.reload"
)

// Files, Git/Worktree, and Config wire DTO aliases keep daemon callers
// source-compatible while canonical pure-stdlib definitions live in dodo/internal/appport.
type (
	// --- Files Wire DTOs ---
	MuxFilesTreeRequest    = appport.FilesTreeRequest
	MuxFilesTreeEntry      = appport.FilesTreeEntry
	MuxFilesTreeResponse   = appport.FilesTreeResult
	MuxFilePreviewRequest  = appport.FilePreviewRequest
	MuxFilePreviewResponse = appport.FilePreviewResult
	MuxFileSearchRequest   = appport.FileSearchRequest
	MuxFileSearchHit       = appport.FileSearchHit
	MuxFileSearchResponse  = appport.FileSearchResult

	// --- Git & Worktree Wire DTOs ---
	MuxGitTargetRequest       = appport.GitTargetRequest
	MuxGitFileStatus          = appport.GitFileStatus
	MuxGitStatusResponse      = appport.GitStatusResult
	MuxGitDiffRequest         = appport.GitDiffRequest
	MuxGitDiffResponse        = appport.GitDiffResult
	MuxGitStageRequest        = appport.GitStageRequest
	MuxGitCommitRequest       = appport.GitCommitRequest
	MuxGitBranchInfo          = appport.GitBranchInfo
	MuxGitBranchesResponse    = appport.GitBranchesResult
	MuxGitBranchActionRequest = appport.GitBranchActionRequest
	MuxGitLogRequest          = appport.GitLogRequest
	MuxGitCommitSummary       = appport.GitCommitSummary
	MuxGitLogResponse         = appport.GitLogResult
	MuxWorktreeInfo           = appport.WorktreeInfo
	MuxWorktreeListResponse   = appport.WorktreeListResult
	MuxWorktreeSnapshotResult = appport.WorktreeSnapshotResult
	MuxWorktreeCreateRequest  = appport.WorktreeCreateRequest
	MuxWorktreeRemoveRequest  = appport.WorktreeRemoveRequest
	MuxGitActionResponse      = appport.GitActionResult

	// --- Config & Model Catalog Wire DTOs ---
	MuxProviderSummary     = appport.ProviderSummary
	MuxModelSummary        = appport.ModelSummary
	MuxConfigSnapshot      = appport.ConfigSnapshot
	MuxConfigUpdateRequest = appport.ConfigUpdateRequest
)

type MuxWorktreeCreateResponse struct {
	OK            bool             `json:"ok"`
	ActivePaneUID string           `json:"activePaneUid,omitempty"`
	Workspace     MuxWorkspaceInfo `json:"workspace"`
}

type MuxTasksFingerprintRequest struct {
	Target string `json:"target"`
}

type MuxTasksFingerprintResponse struct {
	TreeHash string `json:"treeHash"`
}
