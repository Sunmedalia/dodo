package clientapp

import (
	"context"
	"strings"

	"dodo/internal/appport"
)

// --- Thin Delegating Facades to Cohesive Sub-Views and Collaborators ---

func (a *App) focusedWorkspaceID() int {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return a.view.FocusedWorkspaceID
}

// ConnectionStatus returns a thread-safe snapshot of the live daemon connection state.
func (a *App) ConnectionStatus() ConnectionStatus { return a.reconnect.Status() }

// AgentSnapshot returns the latest cached AgentTranscriptSnapshot.
func (a *App) AgentSnapshot() appport.AgentTranscriptSnapshot { return a.agent.Snapshot() }

// SubmitDraft sends the client's local draft text to the focused Agent pane and clears it on success.
func (a *App) SubmitDraft(ctx context.Context) error {
	a.mu.RLock()
	draft := strings.TrimSpace(a.view.DraftText)
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	if draft == "" {
		return nil
	}
	if _, err := a.agent.SubmitDraft(ctx, target, draft); err != nil {
		return err
	}
	a.mu.Lock()
	a.draft.clear()
	a.view.DraftText = ""
	a.mu.Unlock()
	return a.RefreshFocused(ctx)
}

// ResolveTopPermission resolves the first pending permission on the focused agent pane.
func (a *App) ResolveTopPermission(ctx context.Context, decision string) (appport.ApprovalResult, error) {
	a.mu.RLock()
	clientID := a.view.ClientID
	target := a.view.FocusedPaneUID
	a.mu.RUnlock()
	return a.agent.ResolveTopPermission(ctx, target, clientID, decision)
}

// ToggleLatestBlock expands or collapses the most recent thinking/tool block in the focused agent pane.
func (a *App) ToggleLatestBlock() bool {
	a.mu.RLock()
	paneUID := a.view.FocusedPaneUID
	a.mu.RUnlock()
	return a.agent.ToggleLatestBlock(paneUID)
}

// ReviewSnapshot returns the latest cached ReviewSnapshot.
func (a *App) ReviewSnapshot() appport.ReviewSnapshot { return a.review.Snapshot() }

// NextHunk advances the selected hunk cursor in the current review file.
func (a *App) NextHunk() { a.review.NextHunk() }

// ExpandSelectedHunkContext loads additional unchanged context lines around the selected hunk.
func (a *App) ExpandSelectedHunkContext(ctx context.Context, direction string, lines int) (appport.ReviewHunkContext, error) {
	return a.review.ExpandSelectedContext(ctx, a.focusedWorkspaceID(), direction, lines)
}

// DecideSelectedHunk applies a hunk-level or undo/file decision with stale preconditions.
func (a *App) DecideSelectedHunk(ctx context.Context, action string) (appport.ReviewDecisionResult, error) {
	return a.review.DecideSelectedHunk(ctx, a.focusedWorkspaceID(), action)
}

// DecideSelectedReview accepts or rejects the selected review file with stale preconditions.
func (a *App) DecideSelectedReview(ctx context.Context, action string) (appport.ReviewDecisionResult, error) {
	return a.review.DecideSelectedFile(ctx, a.focusedWorkspaceID(), action)
}

// RunsSnapshot returns the latest cached orchestration runs.
func (a *App) RunsSnapshot() []appport.RunSummary { return a.tasks.Runs() }

// CreateRun creates a new orchestration run and refreshes.
func (a *App) CreateRun(ctx context.Context, title string) (string, error) {
	return a.tasks.CreateRun(ctx, title)
}

// CreateTask creates a new task inside the selected run.
func (a *App) CreateTask(ctx context.Context, title, spec, agent string) (appport.RunActionResult, error) {
	return a.tasks.CreateTask(ctx, title, spec, agent)
}

// StopSelectedWorker stops the active worker for the selected task.
func (a *App) StopSelectedWorker(ctx context.Context) error {
	return a.tasks.StopSelectedWorker(ctx)
}

// RetrySelectedTask retries the selected task inside its run.
func (a *App) RetrySelectedTask(ctx context.Context) error {
	return a.tasks.RetrySelectedTask(ctx)
}

// ResolveSelectedGate resolves the first open decision gate on the selected task.
func (a *App) ResolveSelectedGate(ctx context.Context, choice string) error {
	return a.tasks.ResolveSelectedGate(ctx, choice)
}

// VerifySelectedRun executes safe checks or confirmed project tests on the selected run.
func (a *App) VerifySelectedRun(ctx context.Context, testCmd string, confirmed bool) (appport.RunActionResult, error) {
	return a.tasks.VerifySelectedRun(ctx, testCmd, confirmed)
}

// EnterTerminalFocus activates interactive terminal key forwarding mode for the focused pane.
func (a *App) EnterTerminalFocus() bool {
	a.mu.RLock()
	var pane *appport.PaneInfo
	if p := findPaneByUID(a.workspace, a.view.FocusedPaneUID); p != nil {
		cp := *p
		pane = &cp
	}
	a.mu.RUnlock()
	return a.terminal.EnterFocus(pane)
}

// FilesState returns thread-safe copies of the Files view tree, preview, and search results.
func (a *App) FilesState() (appport.FilesTreeResult, appport.FilePreviewResult, appport.FileSearchResult) {
	return a.files.State()
}

// RefreshFiles fetches the focused workspace's file tree via appport.FilesPort.
func (a *App) RefreshFiles(ctx context.Context) error {
	return a.files.Refresh(ctx, a.focusedWorkspaceID())
}

// ToggleSelectedFileOrDir expands/collapses a selected directory or previews a selected file/hit.
func (a *App) ToggleSelectedFileOrDir(ctx context.Context) error {
	return a.files.ToggleSelected(ctx, a.focusedWorkspaceID())
}

// SearchWorkspaceFiles searches file content across the focused workspace via appport.FilesPort.
func (a *App) SearchWorkspaceFiles(ctx context.Context, query string) error {
	return a.files.Search(ctx, a.focusedWorkspaceID(), query)
}

// GitState returns thread-safe snapshots of Git status, branches, commits, and worktrees.
func (a *App) GitState() (appport.GitStatusResult, appport.GitBranchesResult, appport.GitLogResult, appport.WorktreeListResult) {
	return a.git.State()
}

// SetGitTab switches the active sub-tab in the Git view.
func (a *App) SetGitTab(ctx context.Context, tab string) error {
	return a.git.SetTab(ctx, a.focusedWorkspaceID(), tab)
}

// RefreshGit loads status plus the active sub-tab data.
func (a *App) RefreshGit(ctx context.Context) error {
	return a.git.Refresh(ctx, a.focusedWorkspaceID())
}

// StageToggleSelectedGitFile stages or unstages the currently selected status file.
func (a *App) StageToggleSelectedGitFile(ctx context.Context) error {
	return a.git.StageToggleSelected(ctx, a.focusedWorkspaceID())
}

// CommitGitChanges creates a Git commit in the focused workspace.
func (a *App) CommitGitChanges(ctx context.Context, message string) error {
	return a.git.Commit(ctx, a.focusedWorkspaceID(), message)
}

// CreateGitBranch creates (and optionally checks out) a branch in the focused workspace.
func (a *App) CreateGitBranch(ctx context.Context, name string, switchTo bool) error {
	return a.git.CreateBranch(ctx, a.focusedWorkspaceID(), name, switchTo)
}

// CreateWorktreeWorkspace creates an isolated Git worktree workspace and focuses it locally.
func (a *App) CreateWorktreeWorkspace(ctx context.Context, name string) (appport.WorkspaceInfo, error) {
	return a.git.CreateWorktree(ctx, name)
}

// ConfigSnapshot returns the latest cached ConfigSnapshot.
func (a *App) ConfigSnapshot() appport.ConfigSnapshot { return a.settings.Snapshot() }

// RefreshConfig fetches the redacted configuration and model catalog via appport.ConfigPort.
func (a *App) RefreshConfig(ctx context.Context) error { return a.settings.Refresh(ctx) }

// UpdateSetting patches workbench settings via appport.ConfigPort.
func (a *App) UpdateSetting(ctx context.Context, req appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error) {
	return a.settings.Update(ctx, req)
}

// ReloadServerConfig triggers a config reload from disk via appport.ConfigPort.
func (a *App) ReloadServerConfig(ctx context.Context) (appport.ConfigSnapshot, error) {
	return a.settings.Reload(ctx)
}

// RefreshInbox loads shared inbox messages via appport.InboxPort.
func (a *App) RefreshInbox(ctx context.Context) error { return a.groupsInbox.RefreshInbox(ctx) }

// RefreshGroups loads project groups and the selected group's recent messages.
func (a *App) RefreshGroups(ctx context.Context) error { return a.groupsInbox.RefreshGroups(ctx) }

// GroupDetail returns a thread-safe copy of the currently loaded group detail.
func (a *App) GroupDetail() appport.GroupDetailResult { return a.groupsInbox.GroupDetail() }

// PostSelectedGroupMessage posts body to the currently selected group channel.
func (a *App) PostSelectedGroupMessage(ctx context.Context, body string) error {
	return a.groupsInbox.PostSelectedGroupMessage(ctx, body)
}

// RefreshGroupCandidates loads discoverable agent candidates eligible to join the selected group.
func (a *App) RefreshGroupCandidates(ctx context.Context) ([]appport.GroupCandidate, error) {
	return a.groupsInbox.RefreshGroupCandidates(ctx)
}

// AddMemberToSelectedGroup adds or attaches a member to the currently selected group.
func (a *App) AddMemberToSelectedGroup(ctx context.Context, req appport.GroupAddMemberRequest) (appport.GroupMemberSummary, error) {
	return a.groupsInbox.AddMemberToSelectedGroup(ctx, req)
}

// RemoveSelectedGroupMember removes the currently highlighted member from the selected group.
func (a *App) RemoveSelectedGroupMember(ctx context.Context, closePane bool) error {
	return a.groupsInbox.RemoveSelectedGroupMember(ctx, closePane)
}

// UpdateSelectedGroupTopic edits the selected group's topic.
func (a *App) UpdateSelectedGroupTopic(ctx context.Context, topic string) error {
	return a.groupsInbox.UpdateSelectedGroupTopic(ctx, topic)
}

// ToggleArchiveSelectedGroup archives or unarchives the currently selected group.
func (a *App) ToggleArchiveSelectedGroup(ctx context.Context) error {
	return a.groupsInbox.ToggleArchiveSelectedGroup(ctx)
}

// SplitFocused splits the currently focused pane in direction ("right"|"down").
func (a *App) SplitFocused(ctx context.Context, direction, kind string) (appport.PaneInfo, error) {
	return a.layout.SplitFocused(ctx, direction, kind)
}

// CloseFocusedPane closes the currently focused pane.
func (a *App) CloseFocusedPane(ctx context.Context) error { return a.layout.CloseFocusedPane(ctx) }

// BalanceFocusedLayout balances split ratios in the focused workspace.
func (a *App) BalanceFocusedLayout(ctx context.Context) error {
	return a.layout.BalanceFocusedLayout(ctx)
}

// NewTab opens a new tab in the focused workspace.
func (a *App) NewTab(ctx context.Context, kind, title string) (appport.NewTabResult, error) {
	return a.layout.NewTab(ctx, kind, title)
}

// SwitchTab switches this client's focused tab locally without mutating server active tab.
func (a *App) SwitchTab(ctx context.Context, tabSpec string) error {
	return a.layout.SwitchTab(ctx, tabSpec)
}

// FocusDirection moves client-local focus to the nearest neighbor in dir.
func (a *App) FocusDirection(ctx context.Context, dir string) error {
	return a.layout.FocusDirection(ctx, dir)
}

// SearchState returns a thread-safe copy of the current in-pane search state.
func (a *App) SearchState() SearchState { return a.search.Snapshot() }

// ClearSearch exits search mode and clears highlights.
func (a *App) ClearSearch() { a.search.Clear() }

// SetSearchQuery updates the active search query and incrementally recalculates matches.
func (a *App) SetSearchQuery(query string) { a.search.SetQuery(query) }

// NextSearchMatch jumps to the next match (wrapping around).
func (a *App) NextSearchMatch() bool { return a.search.Next() }

// PrevSearchMatch jumps to the previous match (wrapping around).
func (a *App) PrevSearchMatch() bool { return a.search.Prev() }

// OpenDiagnostics fetches a redacted DiagnosticsSummary and displays the overlay.
func (a *App) OpenDiagnostics(ctx context.Context) { a.overlay.OpenDiagnostics(ctx) }

// OpenRestoreReport fetches the latest RestoreStatus and displays the overlay.
func (a *App) OpenRestoreReport(ctx context.Context) { a.overlay.OpenRestoreReport(ctx) }
