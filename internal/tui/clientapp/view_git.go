package clientapp

import (
	"context"
	"strings"
	"sync"

	"dodo/internal/appport"
)

const (
	gitTabStatus    = "status"
	gitTabBranches  = "branches"
	gitTabLog       = "log"
	gitTabWorktrees = "worktrees"
)

// gitView is a cohesive, independently testable sub-view for Git status, diff,
// branches, log, and worktrees depending strictly on appport.GitPort and
// appport.WorkspaceQueryPort.
type gitView struct {
	mu                 sync.RWMutex
	port               appport.GitPort
	queries            appport.WorkspaceQueryPort
	cb                 viewCallbacks
	onWorkspacesChange func(ctx context.Context, selectWSID int)
	workspaceID        int
	tab                string
	status             appport.GitStatusResult
	diff               appport.GitDiffResult
	diffScroll         int
	diffBodyH          int
	branches           appport.GitBranchesResult
	commits            appport.GitLogResult
	worktrees          appport.WorktreeListResult
	selectedIdx        int
}

func newGitView(port appport.GitPort, queries appport.WorkspaceQueryPort, cb viewCallbacks, onWorkspacesChange func(ctx context.Context, selectWSID int)) *gitView {
	return &gitView{
		port:               port,
		queries:            queries,
		cb:                 cb,
		onWorkspacesChange: onWorkspacesChange,
	}
}

func (v *gitView) activeTabLocked() string {
	switch v.tab {
	case gitTabBranches, gitTabLog, gitTabWorktrees:
		return v.tab
	default:
		return gitTabStatus
	}
}

func (v *gitView) resetForWorkspaceLocked(wsID int) {
	if v.workspaceID == wsID {
		return
	}
	v.workspaceID = wsID
	v.status = appport.GitStatusResult{WorkspaceID: wsID}
	v.diff = appport.GitDiffResult{}
	v.diffScroll = 0
	v.branches = appport.GitBranchesResult{WorkspaceID: wsID}
	v.commits = appport.GitLogResult{WorkspaceID: wsID}
	v.selectedIdx = 0
}

func (v *gitView) resolveWorkspaceID(ctx context.Context, wsID int) int {
	if wsID > 0 {
		return wsID
	}
	v.mu.RLock()
	cur := v.workspaceID
	v.mu.RUnlock()
	if cur > 0 {
		return cur
	}
	if v.queries != nil {
		if snap, err := v.queries.ListWorkspaces(ctx); err == nil {
			if snap.ActiveWorkspaceID > 0 {
				return snap.ActiveWorkspaceID
			}
			if len(snap.Workspaces) > 0 {
				return snap.Workspaces[0].ID
			}
		}
	}
	return 0
}

func (v *gitView) notifyWorkspacesChanged(ctx context.Context, selectWSID int) {
	if v.onWorkspacesChange != nil {
		v.onWorkspacesChange(ctx, selectWSID)
		return
	}
	if selectWSID > 0 {
		v.mu.Lock()
		v.resetForWorkspaceLocked(selectWSID)
		v.mu.Unlock()
	} else if v.queries != nil {
		_, _ = v.queries.ListWorkspaces(ctx)
	}
}

// State returns thread-safe snapshots of Git status, branches, commits, and worktrees.
func (v *gitView) State() (appport.GitStatusResult, appport.GitBranchesResult, appport.GitLogResult, appport.WorktreeListResult) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	st := v.status
	st.Files = append([]appport.GitFileStatus(nil), st.Files...)
	br := v.branches
	br.Branches = append([]appport.GitBranchInfo(nil), br.Branches...)
	lg := v.commits
	lg.Commits = append([]appport.GitCommitSummary(nil), lg.Commits...)
	wt := v.worktrees
	wt.Worktrees = append([]appport.WorktreeInfo(nil), wt.Worktrees...)
	return st, br, lg, wt
}

// SetTab switches the active sub-tab ("status"|"branches"|"log"|"worktrees") and refreshes.
func (v *gitView) SetTab(ctx context.Context, wsID int, tab string) error {
	v.mu.Lock()
	v.tab = tab
	v.selectedIdx = 0
	v.diffScroll = 0
	v.mu.Unlock()
	return v.Refresh(ctx, wsID)
}

// Refresh loads status plus the active sub-tab data (diff, branches, log, or worktrees).
func (v *gitView) Refresh(ctx context.Context, wsID int) error {
	if v.port == nil {
		return nil
	}
	wsID = v.resolveWorkspaceID(ctx, wsID)
	v.mu.Lock()
	v.resetForWorkspaceLocked(wsID)
	tab := v.activeTabLocked()
	v.mu.Unlock()

	target := appport.GitTargetRequest{WorkspaceID: wsID}
	st, err := v.port.GitStatus(ctx, target)
	if err != nil {
		v.cb.err(err)
		return err
	}

	var diffFile *appport.GitFileStatus
	v.mu.Lock()
	v.status = st
	if tab == gitTabStatus {
		if len(st.Files) == 0 {
			v.selectedIdx = 0
			v.diff = appport.GitDiffResult{}
		} else {
			if v.selectedIdx >= len(st.Files) {
				v.selectedIdx = len(st.Files) - 1
			}
			f := st.Files[v.selectedIdx]
			diffFile = &f
		}
	}
	v.mu.Unlock()
	v.cb.clearErr()

	switch tab {
	case gitTabStatus:
		if diffFile != nil {
			v.loadDiffForFile(ctx, wsID, *diffFile)
		}
	case gitTabBranches:
		br, bErr := v.port.GitBranches(ctx, target)
		if bErr != nil {
			v.cb.err(bErr)
			return bErr
		}
		v.mu.Lock()
		v.branches = br
		if v.selectedIdx >= len(br.Branches) {
			v.selectedIdx = max(0, len(br.Branches)-1)
		}
		v.mu.Unlock()
	case gitTabLog:
		lg, lErr := v.port.GitLog(ctx, appport.GitLogRequest{WorkspaceID: wsID, Limit: 40})
		if lErr != nil {
			v.cb.err(lErr)
			return lErr
		}
		v.mu.Lock()
		v.commits = lg
		if v.selectedIdx >= len(lg.Commits) {
			v.selectedIdx = max(0, len(lg.Commits)-1)
		}
		v.mu.Unlock()
	case gitTabWorktrees:
		wt, wErr := v.port.ListWorktrees(ctx, target)
		if wErr != nil {
			v.cb.err(wErr)
			return wErr
		}
		v.mu.Lock()
		v.worktrees = wt
		if v.selectedIdx >= len(wt.Worktrees) {
			v.selectedIdx = max(0, len(wt.Worktrees)-1)
		}
		v.mu.Unlock()
	}
	return nil
}

func (v *gitView) loadDiffForFile(ctx context.Context, wsID int, f appport.GitFileStatus) {
	if v.port == nil {
		return
	}
	res, err := v.port.GitDiff(ctx, appport.GitDiffRequest{
		WorkspaceID: wsID,
		Path:        f.Path,
		Staged:      f.Staged && !f.Changed,
	})
	if err != nil {
		return
	}
	v.mu.Lock()
	v.diff = res
	v.diffScroll = 0
	v.mu.Unlock()
}

// StageToggleSelected stages or unstages the currently selected status file.
func (v *gitView) StageToggleSelected(ctx context.Context, wsID int) error {
	if v.port == nil {
		return appport.NewError(appport.CodeUnavailable, "git port unavailable")
	}
	wsID = v.resolveWorkspaceID(ctx, wsID)
	v.mu.RLock()
	idx := v.selectedIdx
	files := v.status.Files
	v.mu.RUnlock()
	if idx < 0 || idx >= len(files) {
		return appport.NewError(appport.CodeNotFound, "no modified file selected")
	}
	f := files[idx]
	op := "stage"
	if f.Staged && !f.Changed {
		op = "unstage"
	}
	res, err := v.port.GitStage(ctx, appport.GitStageRequest{
		WorkspaceID: wsID,
		Op:          op,
		Path:        f.Path,
	})
	if err != nil {
		v.cb.err(err)
		return err
	}
	v.cb.notice(res.Message)
	return v.Refresh(ctx, wsID)
}

// StageAll stages or unstages all changes in the workspace (op: "stage_all" | "unstage_all").
func (v *gitView) StageAll(ctx context.Context, wsID int, op string) error {
	if v.port == nil {
		return appport.NewError(appport.CodeUnavailable, "git port unavailable")
	}
	wsID = v.resolveWorkspaceID(ctx, wsID)
	res, err := v.port.GitStage(ctx, appport.GitStageRequest{WorkspaceID: wsID, Op: op})
	if err != nil {
		v.cb.err(err)
		return err
	}
	v.cb.notice(res.Message)
	return v.Refresh(ctx, wsID)
}

// Commit creates a Git commit in the workspace.
func (v *gitView) Commit(ctx context.Context, wsID int, message string) error {
	if v.port == nil {
		return appport.NewError(appport.CodeUnavailable, "git port unavailable")
	}
	wsID = v.resolveWorkspaceID(ctx, wsID)
	res, err := v.port.GitCommit(ctx, appport.GitCommitRequest{WorkspaceID: wsID, Message: message})
	if err != nil {
		v.cb.err(err)
		return err
	}
	v.cb.notice(res.Message)
	return v.Refresh(ctx, wsID)
}

// CreateBranch creates (and optionally checks out) a branch in the workspace.
func (v *gitView) CreateBranch(ctx context.Context, wsID int, name string, switchTo bool) error {
	if v.port == nil {
		return appport.NewError(appport.CodeUnavailable, "git port unavailable")
	}
	wsID = v.resolveWorkspaceID(ctx, wsID)
	res, err := v.port.GitBranchAction(ctx, appport.GitBranchActionRequest{
		WorkspaceID: wsID,
		Op:          "create",
		Name:        name,
		SwitchTo:    switchTo,
	})
	if err != nil {
		v.cb.err(err)
		return err
	}
	v.cb.notice(res.Message)
	v.notifyWorkspacesChanged(ctx, 0)
	return v.Refresh(ctx, wsID)
}

// SwitchSelectedBranch switches the workspace to the currently selected local branch.
func (v *gitView) SwitchSelectedBranch(ctx context.Context, wsID int) error {
	if v.port == nil {
		return appport.NewError(appport.CodeUnavailable, "git port unavailable")
	}
	wsID = v.resolveWorkspaceID(ctx, wsID)
	v.mu.RLock()
	idx := v.selectedIdx
	branches := v.branches.Branches
	v.mu.RUnlock()
	if idx < 0 || idx >= len(branches) {
		return appport.NewError(appport.CodeNotFound, "no branch selected")
	}
	res, err := v.port.GitBranchAction(ctx, appport.GitBranchActionRequest{
		WorkspaceID: wsID,
		Op:          "switch",
		Name:        branches[idx].Name,
	})
	if err != nil {
		v.cb.err(err)
		return err
	}
	v.cb.notice(res.Message)
	v.notifyWorkspacesChanged(ctx, 0)
	return v.Refresh(ctx, wsID)
}

// DeleteSelectedBranch deletes the currently selected branch.
func (v *gitView) DeleteSelectedBranch(ctx context.Context, wsID int) {
	if v.port == nil {
		return
	}
	wsID = v.resolveWorkspaceID(ctx, wsID)
	v.mu.RLock()
	idx := v.selectedIdx
	branches := v.branches.Branches
	v.mu.RUnlock()
	if idx < 0 || idx >= len(branches) {
		return
	}
	res, err := v.port.GitBranchAction(ctx, appport.GitBranchActionRequest{
		WorkspaceID: wsID,
		Op:          "delete",
		Name:        branches[idx].Name,
	})
	if err != nil {
		v.cb.err(err)
		return
	}
	v.cb.notice(res.Message)
	_ = v.Refresh(ctx, wsID)
}

// CreateWorktree creates an isolated Git worktree workspace and focuses it locally.
func (v *gitView) CreateWorktree(ctx context.Context, name string) (appport.WorkspaceInfo, error) {
	if v.port == nil {
		return appport.WorkspaceInfo{}, appport.NewError(appport.CodeUnavailable, "git port unavailable")
	}
	ws, err := v.port.CreateWorktree(ctx, appport.WorktreeCreateRequest{Name: name})
	if err != nil {
		v.cb.err(err)
		return ws, err
	}
	v.cb.notice("Created worktree " + ws.Title)
	v.notifyWorkspacesChanged(ctx, ws.ID)
	_ = v.Refresh(ctx, ws.ID)
	return ws, nil
}

// RemoveSelectedWorktree closes and removes the selected non-main Git worktree.
func (v *gitView) RemoveSelectedWorktree(ctx context.Context, wsID int, force bool) error {
	if v.port == nil {
		return appport.NewError(appport.CodeUnavailable, "git port unavailable")
	}
	v.mu.RLock()
	idx := v.selectedIdx
	wts := v.worktrees.Worktrees
	v.mu.RUnlock()
	if idx < 0 || idx >= len(wts) {
		return appport.NewError(appport.CodeNotFound, "no worktree selected")
	}
	wt := wts[idx]
	target := wt.Path
	if wt.WorkspaceRef != "" {
		target = wt.WorkspaceRef
	}
	res, err := v.port.RemoveWorktree(ctx, appport.WorktreeRemoveRequest{Target: target, Force: force})
	if err != nil {
		v.cb.err(err)
		return err
	}
	v.cb.notice(res.Message)
	v.notifyWorkspacesChanged(ctx, 0)
	return v.Refresh(ctx, wsID)
}

// CycleTab advances through Status -> Branches -> Log -> Worktrees.
func (v *gitView) CycleTab(ctx context.Context, wsID int) {
	v.mu.RLock()
	cur := v.activeTabLocked()
	v.mu.RUnlock()
	order := []string{gitTabStatus, gitTabBranches, gitTabLog, gitTabWorktrees}
	next := order[0]
	for i, t := range order {
		if t == cur {
			next = order[(i+1)%len(order)]
			break
		}
	}
	_ = v.SetTab(ctx, wsID, next)
}

// HandleEnter performs the default Enter action on the active Git sub-tab.
func (v *gitView) HandleEnter(ctx context.Context, wsID int) {
	v.mu.RLock()
	tab := v.activeTabLocked()
	idx := v.selectedIdx
	wts := v.worktrees.Worktrees
	v.mu.RUnlock()
	switch tab {
	case gitTabStatus:
		_ = v.StageToggleSelected(ctx, wsID)
	case gitTabBranches:
		_ = v.SwitchSelectedBranch(ctx, wsID)
	case gitTabWorktrees:
		if idx >= 0 && idx < len(wts) && wts[idx].WorkspaceID > 0 {
			v.notifyWorkspacesChanged(ctx, wts[idx].WorkspaceID)
			v.cb.notice("Switched to workspace " + wts[idx].WorkspaceRef)
		}
	}
}

// HandleKey processes single-rune shortcuts for the Git view.
func (v *gitView) HandleKey(ctx context.Context, wsID int, str string) bool {
	v.mu.RLock()
	tab := v.activeTabLocked()
	v.mu.RUnlock()
	switch str {
	case "r":
		_ = v.Refresh(ctx, wsID)
		return true
	case "b":
		_ = v.SetTab(ctx, wsID, gitTabBranches)
		return true
	case "l":
		_ = v.SetTab(ctx, wsID, gitTabLog)
		return true
	case "w":
		_ = v.SetTab(ctx, wsID, gitTabWorktrees)
		return true
	case "c":
		v.cb.prompt("git_commit", "Git Commit Message", promptBinding{})
		return true
	case "s":
		if tab == gitTabStatus {
			_ = v.StageToggleSelected(ctx, wsID)
		} else {
			_ = v.SetTab(ctx, wsID, gitTabStatus)
		}
		return true
	case "S":
		if tab == gitTabStatus {
			_ = v.StageAll(ctx, wsID, "stage_all")
			return true
		}
	case "U":
		if tab == gitTabStatus {
			_ = v.StageAll(ctx, wsID, "unstage_all")
			return true
		}
	case "n":
		if tab == gitTabWorktrees {
			v.cb.prompt("git_create_worktree", "New Worktree Name", promptBinding{})
			return true
		}
		v.cb.prompt("git_create_branch", "New Branch Name (creates & switches)", promptBinding{})
		return true
	case "D":
		if tab == gitTabWorktrees {
			_ = v.RemoveSelectedWorktree(ctx, wsID, false)
			return true
		}
		if tab == gitTabBranches {
			v.DeleteSelectedBranch(ctx, wsID)
			return true
		}
	case "J":
		v.ScrollDiff(6)
		return true
	case "K":
		v.ScrollDiff(-6)
		return true
	}
	return false
}

// ScrollDiff scrolls the right-hand diff viewport on the Status sub-tab.
func (v *gitView) ScrollDiff(delta int) {
	v.mu.Lock()
	lines := strings.Split(v.diff.Diff, "\n")
	next := v.diffScroll + delta
	if next < 0 {
		next = 0
	}
	maxScroll := max(0, len(lines)-max(1, v.diffBodyH))
	if next > maxScroll {
		next = maxScroll
	}
	v.diffScroll = next
	v.mu.Unlock()
}

// MoveSelection moves the selected row within the active Git sub-tab.
func (v *gitView) MoveSelection(ctx context.Context, wsID int, delta int) {
	wsID = v.resolveWorkspaceID(ctx, wsID)
	var diffFile *appport.GitFileStatus
	v.mu.Lock()
	tab := v.activeTabLocked()
	var n int
	switch tab {
	case gitTabStatus:
		n = len(v.status.Files)
	case gitTabBranches:
		n = len(v.branches.Branches)
	case gitTabLog:
		n = len(v.commits.Commits)
	case gitTabWorktrees:
		n = len(v.worktrees.Worktrees)
	}
	if n > 0 {
		next := max(0, min(n-1, v.selectedIdx+delta))
		if next != v.selectedIdx {
			v.selectedIdx = next
			if tab == gitTabStatus {
				f := v.status.Files[next]
				diffFile = &f
			}
		}
	}
	v.mu.Unlock()
	if diffFile != nil {
		v.loadDiffForFile(ctx, wsID, *diffFile)
	}
}
