package clientapp

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
)

const (
	gitTabStatus    = "status"
	gitTabBranches  = "branches"
	gitTabLog       = "log"
	gitTabWorktrees = "worktrees"
)

// gitViewController holds client-isolated state for the interactive Git & Worktree view.
type gitViewController struct {
	workspaceID int
	tab         string
	status      appport.GitStatusResult
	diff        appport.GitDiffResult
	diffScroll  int
	diffBodyH   int
	branches    appport.GitBranchesResult
	commits     appport.GitLogResult
	worktrees   appport.WorktreeListResult
	selectedIdx int
}

func (g *gitViewController) activeTab() string {
	switch g.tab {
	case gitTabBranches, gitTabLog, gitTabWorktrees:
		return g.tab
	default:
		return gitTabStatus
	}
}

func (g *gitViewController) resetForWorkspace(wsID int) {
	if g.workspaceID == wsID {
		return
	}
	g.workspaceID = wsID
	g.status = appport.GitStatusResult{WorkspaceID: wsID}
	g.diff = appport.GitDiffResult{}
	g.diffScroll = 0
	g.branches = appport.GitBranchesResult{WorkspaceID: wsID}
	g.commits = appport.GitLogResult{WorkspaceID: wsID}
	g.selectedIdx = 0
}

// GitState returns thread-safe snapshots of Git status, branches, commits, and worktrees.
func (a *App) GitState() (appport.GitStatusResult, appport.GitBranchesResult, appport.GitLogResult, appport.WorktreeListResult) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	st := a.git.status
	st.Files = append([]appport.GitFileStatus(nil), st.Files...)
	br := a.git.branches
	br.Branches = append([]appport.GitBranchInfo(nil), br.Branches...)
	lg := a.git.commits
	lg.Commits = append([]appport.GitCommitSummary(nil), lg.Commits...)
	wt := a.git.worktrees
	wt.Worktrees = append([]appport.WorktreeInfo(nil), wt.Worktrees...)
	return st, br, lg, wt
}

// SetGitTab switches the active sub-tab in the Git view ("status"|"branches"|"log"|"worktrees").
func (a *App) SetGitTab(ctx context.Context, tab string) error {
	a.mu.Lock()
	a.git.tab = tab
	a.git.selectedIdx = 0
	a.git.diffScroll = 0
	a.mu.Unlock()
	return a.RefreshGit(ctx)
}

// RefreshGit loads status plus the active sub-tab data (diff, branches, log, or worktrees).
func (a *App) RefreshGit(ctx context.Context) error {
	if a.client.Git == nil {
		return nil
	}
	a.mu.Lock()
	wsID := a.view.FocusedWorkspaceID
	a.git.resetForWorkspace(wsID)
	tab := a.git.activeTab()
	a.mu.Unlock()

	target := appport.GitTargetRequest{WorkspaceID: wsID}
	st, err := a.client.Git.GitStatus(ctx, target)
	if err != nil {
		a.setError(err)
		return err
	}

	var diffFile *appport.GitFileStatus
	a.mu.Lock()
	a.git.status = st
	if tab == gitTabStatus {
		if len(st.Files) == 0 {
			a.git.selectedIdx = 0
			a.git.diff = appport.GitDiffResult{}
		} else {
			if a.git.selectedIdx >= len(st.Files) {
				a.git.selectedIdx = len(st.Files) - 1
			}
			f := st.Files[a.git.selectedIdx]
			diffFile = &f
		}
	}
	a.lastErr = ""
	a.mu.Unlock()

	switch tab {
	case gitTabStatus:
		if diffFile != nil {
			a.loadGitDiffForFile(ctx, wsID, *diffFile)
		}
	case gitTabBranches:
		br, bErr := a.client.Git.GitBranches(ctx, target)
		if bErr != nil {
			a.setError(bErr)
			return bErr
		}
		a.mu.Lock()
		a.git.branches = br
		if a.git.selectedIdx >= len(br.Branches) {
			a.git.selectedIdx = max(0, len(br.Branches)-1)
		}
		a.mu.Unlock()
	case gitTabLog:
		lg, lErr := a.client.Git.GitLog(ctx, appport.GitLogRequest{WorkspaceID: wsID, Limit: 40})
		if lErr != nil {
			a.setError(lErr)
			return lErr
		}
		a.mu.Lock()
		a.git.commits = lg
		if a.git.selectedIdx >= len(lg.Commits) {
			a.git.selectedIdx = max(0, len(lg.Commits)-1)
		}
		a.mu.Unlock()
	case gitTabWorktrees:
		wt, wErr := a.client.Git.ListWorktrees(ctx, target)
		if wErr != nil {
			a.setError(wErr)
			return wErr
		}
		a.mu.Lock()
		a.git.worktrees = wt
		if a.git.selectedIdx >= len(wt.Worktrees) {
			a.git.selectedIdx = max(0, len(wt.Worktrees)-1)
		}
		a.mu.Unlock()
	}
	return nil
}

func (a *App) loadGitDiffForFile(ctx context.Context, wsID int, f appport.GitFileStatus) {
	if a.client.Git == nil {
		return
	}
	staged := f.Staged && !f.Changed
	res, err := a.client.Git.GitDiff(ctx, appport.GitDiffRequest{
		WorkspaceID: wsID,
		Path:        f.Path,
		Staged:      staged,
	})
	if err != nil {
		return
	}
	a.mu.Lock()
	a.git.diff = res
	a.git.diffScroll = 0
	a.mu.Unlock()
}

// StageToggleSelectedGitFile stages or unstages the currently selected status file.
func (a *App) StageToggleSelectedGitFile(ctx context.Context) error {
	if a.client.Git == nil {
		return appport.NewError(appport.CodeUnavailable, "git port unavailable")
	}
	a.mu.RLock()
	wsID := a.view.FocusedWorkspaceID
	idx := a.git.selectedIdx
	files := a.git.status.Files
	a.mu.RUnlock()
	if idx < 0 || idx >= len(files) {
		return appport.NewError(appport.CodeNotFound, "no modified file selected")
	}
	f := files[idx]
	op := "stage"
	if f.Staged && !f.Changed {
		op = "unstage"
	}
	res, err := a.client.Git.GitStage(ctx, appport.GitStageRequest{
		WorkspaceID: wsID,
		Op:          op,
		Path:        f.Path,
	})
	if err != nil {
		a.setError(err)
		return err
	}
	a.setNotice(res.Message)
	return a.RefreshGit(ctx)
}

// StageAllGitFiles stages every change in the focused workspace.
func (a *App) StageAllGitFiles(ctx context.Context) error {
	if a.client.Git == nil {
		return appport.NewError(appport.CodeUnavailable, "git port unavailable")
	}
	a.mu.RLock()
	wsID := a.view.FocusedWorkspaceID
	a.mu.RUnlock()
	res, err := a.client.Git.GitStage(ctx, appport.GitStageRequest{WorkspaceID: wsID, Op: "stage_all"})
	if err != nil {
		a.setError(err)
		return err
	}
	a.setNotice(res.Message)
	return a.RefreshGit(ctx)
}

// UnstageAllGitFiles unstages every staged file in the focused workspace.
func (a *App) UnstageAllGitFiles(ctx context.Context) error {
	if a.client.Git == nil {
		return appport.NewError(appport.CodeUnavailable, "git port unavailable")
	}
	a.mu.RLock()
	wsID := a.view.FocusedWorkspaceID
	a.mu.RUnlock()
	res, err := a.client.Git.GitStage(ctx, appport.GitStageRequest{WorkspaceID: wsID, Op: "unstage_all"})
	if err != nil {
		a.setError(err)
		return err
	}
	a.setNotice(res.Message)
	return a.RefreshGit(ctx)
}

// CommitGitChanges creates a Git commit in the focused workspace.
func (a *App) CommitGitChanges(ctx context.Context, message string) error {
	if a.client.Git == nil {
		return appport.NewError(appport.CodeUnavailable, "git port unavailable")
	}
	a.mu.RLock()
	wsID := a.view.FocusedWorkspaceID
	a.mu.RUnlock()
	res, err := a.client.Git.GitCommit(ctx, appport.GitCommitRequest{
		WorkspaceID: wsID,
		Message:     message,
	})
	if err != nil {
		a.setError(err)
		return err
	}
	a.setNotice(res.Message)
	return a.RefreshGit(ctx)
}

// CreateGitBranch creates (and optionally checks out) a branch in the focused workspace.
func (a *App) CreateGitBranch(ctx context.Context, name string, switchTo bool) error {
	if a.client.Git == nil {
		return appport.NewError(appport.CodeUnavailable, "git port unavailable")
	}
	a.mu.RLock()
	wsID := a.view.FocusedWorkspaceID
	a.mu.RUnlock()
	res, err := a.client.Git.GitBranchAction(ctx, appport.GitBranchActionRequest{
		WorkspaceID: wsID,
		Op:          "create",
		Name:        name,
		SwitchTo:    switchTo,
	})
	if err != nil {
		a.setError(err)
		return err
	}
	a.setNotice(res.Message)
	_ = a.Refresh(ctx)
	return a.RefreshGit(ctx)
}

// SwitchSelectedBranch switches the focused workspace to the currently selected local branch.
func (a *App) SwitchSelectedBranch(ctx context.Context) error {
	if a.client.Git == nil {
		return appport.NewError(appport.CodeUnavailable, "git port unavailable")
	}
	a.mu.RLock()
	wsID := a.view.FocusedWorkspaceID
	idx := a.git.selectedIdx
	branches := a.git.branches.Branches
	a.mu.RUnlock()
	if idx < 0 || idx >= len(branches) {
		return appport.NewError(appport.CodeNotFound, "no branch selected")
	}
	br := branches[idx]
	res, err := a.client.Git.GitBranchAction(ctx, appport.GitBranchActionRequest{
		WorkspaceID: wsID,
		Op:          "switch",
		Name:        br.Name,
	})
	if err != nil {
		a.setError(err)
		return err
	}
	a.setNotice(res.Message)
	_ = a.Refresh(ctx)
	return a.RefreshGit(ctx)
}

// CreateWorktreeWorkspace creates an isolated Git worktree workspace and focuses it locally.
func (a *App) CreateWorktreeWorkspace(ctx context.Context, name string) (appport.WorkspaceInfo, error) {
	if a.client.Git == nil {
		return appport.WorkspaceInfo{}, appport.NewError(appport.CodeUnavailable, "git port unavailable")
	}
	ws, err := a.client.Git.CreateWorktree(ctx, appport.WorktreeCreateRequest{
		Name:    name,
		NoSetup: false,
	})
	if err != nil {
		a.setError(err)
		return ws, err
	}
	a.setNotice("Created worktree " + ws.Title)
	_ = a.Refresh(ctx)
	if ws.ID > 0 {
		_ = a.SelectWorkspace(ctx, ws.ID)
	}
	_ = a.RefreshGit(ctx)
	return ws, nil
}

// RemoveSelectedWorktree closes and removes the selected non-main Git worktree.
func (a *App) RemoveSelectedWorktree(ctx context.Context, force bool) error {
	if a.client.Git == nil {
		return appport.NewError(appport.CodeUnavailable, "git port unavailable")
	}
	a.mu.RLock()
	idx := a.git.selectedIdx
	wts := a.git.worktrees.Worktrees
	a.mu.RUnlock()
	if idx < 0 || idx >= len(wts) {
		return appport.NewError(appport.CodeNotFound, "no worktree selected")
	}
	wt := wts[idx]
	target := wt.Path
	if wt.WorkspaceRef != "" {
		target = wt.WorkspaceRef
	}
	res, err := a.client.Git.RemoveWorktree(ctx, appport.WorktreeRemoveRequest{
		Target: target,
		Force:  force,
	})
	if err != nil {
		a.setError(err)
		return err
	}
	a.setNotice(res.Message)
	_ = a.Refresh(ctx)
	return a.RefreshGit(ctx)
}

func (a *App) cycleGitTab(ctx context.Context) {
	a.mu.RLock()
	cur := a.git.activeTab()
	a.mu.RUnlock()
	order := []string{gitTabStatus, gitTabBranches, gitTabLog, gitTabWorktrees}
	next := order[0]
	for i, t := range order {
		if t == cur {
			next = order[(i+1)%len(order)]
			break
		}
	}
	_ = a.SetGitTab(ctx, next)
}

func (a *App) handleGitEnter(ctx context.Context) {
	a.mu.RLock()
	tab := a.git.activeTab()
	idx := a.git.selectedIdx
	wts := a.git.worktrees.Worktrees
	a.mu.RUnlock()
	switch tab {
	case gitTabStatus:
		_ = a.StageToggleSelectedGitFile(ctx)
	case gitTabBranches:
		_ = a.SwitchSelectedBranch(ctx)
	case gitTabWorktrees:
		if idx >= 0 && idx < len(wts) && wts[idx].WorkspaceID > 0 {
			_ = a.SelectWorkspace(ctx, wts[idx].WorkspaceID)
			a.setNotice("Switched to workspace " + wts[idx].WorkspaceRef)
		}
	}
}

func (a *App) handleGitKey(ctx context.Context, str string) bool {
	a.mu.RLock()
	tab := a.git.activeTab()
	a.mu.RUnlock()
	switch str {
	case "r":
		_ = a.RefreshGit(ctx)
		return true
	case "b":
		_ = a.SetGitTab(ctx, gitTabBranches)
		return true
	case "l":
		_ = a.SetGitTab(ctx, gitTabLog)
		return true
	case "w":
		_ = a.SetGitTab(ctx, gitTabWorktrees)
		return true
	case "c":
		a.openPrompt("git_commit", "Git Commit Message", promptBinding{})
		return true
	case "s":
		if tab == gitTabStatus {
			_ = a.StageToggleSelectedGitFile(ctx)
		} else {
			_ = a.SetGitTab(ctx, gitTabStatus)
		}
		return true
	case "S":
		if tab == gitTabStatus {
			_ = a.StageAllGitFiles(ctx)
			return true
		}
	case "U":
		if tab == gitTabStatus {
			_ = a.UnstageAllGitFiles(ctx)
			return true
		}
	case "n":
		if tab == gitTabWorktrees {
			a.openPrompt("git_create_worktree", "New Worktree Name", promptBinding{})
			return true
		}
		a.openPrompt("git_create_branch", "New Branch Name (creates & switches)", promptBinding{})
		return true
	case "D":
		if tab == gitTabWorktrees {
			_ = a.RemoveSelectedWorktree(ctx, false)
			return true
		}
		if tab == gitTabBranches {
			a.deleteSelectedBranch(ctx)
			return true
		}
	case "J":
		a.scrollGitDiff(6)
		return true
	case "K":
		a.scrollGitDiff(-6)
		return true
	}
	return false
}

func (a *App) deleteSelectedBranch(ctx context.Context) {
	if a.client.Git == nil {
		return
	}
	a.mu.RLock()
	wsID := a.view.FocusedWorkspaceID
	idx := a.git.selectedIdx
	branches := a.git.branches.Branches
	a.mu.RUnlock()
	if idx < 0 || idx >= len(branches) {
		return
	}
	res, err := a.client.Git.GitBranchAction(ctx, appport.GitBranchActionRequest{
		WorkspaceID: wsID,
		Op:          "delete",
		Name:        branches[idx].Name,
	})
	if err != nil {
		a.setError(err)
		return
	}
	a.setNotice(res.Message)
	_ = a.RefreshGit(ctx)
}

func (a *App) scrollGitDiff(delta int) {
	a.mu.Lock()
	lines := strings.Split(a.git.diff.Diff, "\n")
	next := a.git.diffScroll + delta
	if next < 0 {
		next = 0
	}
	maxScroll := max(0, len(lines)-max(1, a.git.diffBodyH))
	if next > maxScroll {
		next = maxScroll
	}
	a.git.diffScroll = next
	a.mu.Unlock()
}

func (a *App) moveGitSelection(ctx context.Context, delta int) {
	var diffFile *appport.GitFileStatus
	var wsID int
	a.mu.Lock()
	tab := a.git.activeTab()
	wsID = a.view.FocusedWorkspaceID
	var n int
	switch tab {
	case gitTabStatus:
		n = len(a.git.status.Files)
	case gitTabBranches:
		n = len(a.git.branches.Branches)
	case gitTabLog:
		n = len(a.git.commits.Commits)
	case gitTabWorktrees:
		n = len(a.git.worktrees.Worktrees)
	}
	if n > 0 {
		next := max(0, min(n-1, a.git.selectedIdx+delta))
		if next != a.git.selectedIdx {
			a.git.selectedIdx = next
			if tab == gitTabStatus {
				f := a.git.status.Files[next]
				diffFile = &f
			}
		}
	}
	a.mu.Unlock()
	if diffFile != nil {
		a.loadGitDiffForFile(ctx, wsID, *diffFile)
	}
}

func (a *App) drawGitInRect(r Rect) {
	if r.H <= 0 || r.W <= 0 {
		return
	}
	a.mu.Lock()
	a.git.diffBodyH = max(1, r.H-2)
	tab := a.git.activeTab()
	st := a.git.status
	diff := a.git.diff
	diffScroll := a.git.diffScroll
	br := a.git.branches
	lg := a.git.commits
	wt := a.git.worktrees
	sel := a.git.selectedIdx
	th := a.theme
	a.mu.Unlock()
	if th.Name == "" {
		th = DarkTheme()
	}

	branchLabel := st.Branch
	if branchLabel == "" {
		branchLabel = "(detached)"
	}
	tabStrip := func(name, label string) string {
		if tab == name {
			return "[" + label + "]"
		}
		return label
	}
	hdr := fmt.Sprintf("Git (%s ↑%d ↓%d) · %s %s %s %s — Tab:sub-tab  r:refresh",
		branchLabel, st.Ahead, st.Behind,
		tabStrip(gitTabStatus, "Status"),
		tabStrip(gitTabBranches, "Branches"),
		tabStrip(gitTabLog, "Log"),
		tabStrip(gitTabWorktrees, "Worktrees"),
	)
	drawClippedText(a.screen, r.X, r.Y, r.W, hdr, th.TitleActive)
	if r.H < 2 {
		return
	}
	body := Rect{X: r.X, Y: r.Y + 1, W: r.W, H: r.H - 1}
	switch tab {
	case gitTabStatus:
		a.drawGitStatusTab(body, st, diff, diffScroll, sel, th)
	case gitTabBranches:
		a.drawGitBranchesTab(body, br, sel, th)
	case gitTabLog:
		a.drawGitLogTab(body, lg, sel, th)
	case gitTabWorktrees:
		a.drawGitWorktreesTab(body, wt, sel, th)
	}
}

func listWindow(total, sel, height int) int {
	if total <= height || height <= 0 {
		return 0
	}
	start := max(0, sel-height/2)
	if start+height > total {
		start = max(0, total-height)
	}
	return start
}

func (a *App) drawGitStatusTab(r Rect, st appport.GitStatusResult, diff appport.GitDiffResult, diffScroll, sel int, th Theme) {
	listW := max(24, r.W*36/100)
	if r.W < 54 {
		listW = r.W
	}
	y := r.Y
	if len(st.Files) == 0 {
		drawClippedText(a.screen, r.X, y, listW, "(working tree clean)", th.Success)
	} else {
		start := listWindow(len(st.Files), sel, r.H)
		for i := start; i < len(st.Files) && y < r.Y+r.H; i++ {
			f := st.Files[i]
			mark, style := "  ", th.Base
			if i == sel {
				mark, style = "> ", th.Selected
			}
			badge := "[M]"
			switch {
			case f.Conflicted:
				badge = "[!]"
			case f.Untracked:
				badge = "[?]"
			case f.Staged && f.Changed:
				badge = "[SM]"
			case f.Staged:
				badge = "[S]"
			}
			drawClippedText(a.screen, r.X, y, listW, fmt.Sprintf("%s%s %s", mark, badge, f.Path), style)
			y++
		}
	}
	if r.W < 54 {
		return
	}
	for sepY := r.Y; sepY < r.Y+r.H; sepY++ {
		a.screen.Put(r.X+listW, sepY, "│", th.Divider)
	}
	dx, dw, dy := r.X+listW+1, r.W-listW-1, r.Y
	if diff.Path == "" || diff.Diff == "" {
		drawClippedText(a.screen, dx, dy, dw, "(select a changed file to inspect diff)", th.Muted)
		return
	}
	scope := "unstaged"
	if diff.Staged {
		scope = "staged"
	}
	drawClippedText(a.screen, dx, dy, dw, fmt.Sprintf("Diff: %s (%s)", diff.Path, scope), th.TitleActive)
	dy++
	lines := strings.Split(diff.Diff, "\n")
	for i := diffScroll; i < len(lines) && dy < r.Y+r.H; i++ {
		ln := lines[i]
		style := th.DiffCtx
		if strings.HasPrefix(ln, "@@") {
			style = th.DiffHunk
		} else if strings.HasPrefix(ln, "+") && !strings.HasPrefix(ln, "+++") {
			style = th.DiffAdd
		} else if strings.HasPrefix(ln, "-") && !strings.HasPrefix(ln, "---") {
			style = th.DiffDel
		}
		drawClippedText(a.screen, dx, dy, dw, ln, style)
		dy++
	}
}

func (a *App) drawGitBranchesTab(r Rect, br appport.GitBranchesResult, sel int, th Theme) {
	if len(br.Branches) == 0 {
		drawClippedText(a.screen, r.X, r.Y, r.W, "(no branches)", th.Muted)
		return
	}
	y := r.Y
	for i := listWindow(len(br.Branches), sel, r.H); i < len(br.Branches) && y < r.Y+r.H; i++ {
		b := br.Branches[i]
		mark, st, cur, tag := "  ", th.Base, " ", ""
		if i == sel {
			mark, st = "> ", th.Selected
		} else if b.Current {
			st = th.Success
		}
		if b.Current {
			cur = "*"
		}
		if b.Remote {
			tag = " [remote]"
		}
		drawClippedText(a.screen, r.X, y, r.W, fmt.Sprintf("%s%s %s%s · %s %s", mark, cur, b.Name, tag, b.Hash, b.Subject), st)
		y++
	}
}

func (a *App) drawGitLogTab(r Rect, lg appport.GitLogResult, sel int, th Theme) {
	if len(lg.Commits) == 0 {
		drawClippedText(a.screen, r.X, r.Y, r.W, "(no commits)", th.Muted)
		return
	}
	y := r.Y
	for i := listWindow(len(lg.Commits), sel, r.H); i < len(lg.Commits) && y < r.Y+r.H; i++ {
		c := lg.Commits[i]
		mark, st, refs := "  ", th.Base, ""
		if i == sel {
			mark, st = "> ", th.Selected
		}
		if c.Refs != "" {
			refs = " (" + c.Refs + ")"
		}
		drawClippedText(a.screen, r.X, y, r.W, fmt.Sprintf("%s%s%s · %s · %s — %s", mark, c.Hash, refs, c.Age, c.Author, c.Subject), st)
		y++
	}
}

func (a *App) drawGitWorktreesTab(r Rect, wt appport.WorktreeListResult, sel int, th Theme) {
	if len(wt.Worktrees) == 0 {
		drawClippedText(a.screen, r.X, r.Y, r.W, "(no worktrees)", th.Muted)
		return
	}
	y := r.Y
	for i := listWindow(len(wt.Worktrees), sel, r.H); i < len(wt.Worktrees) && y < r.Y+r.H; i++ {
		w := wt.Worktrees[i]
		mark, st, kind, wsTag := "  ", th.Base, "[wt]", ""
		if i == sel {
			mark, st = "> ", th.Selected
		}
		if w.IsMain {
			kind = "[main]"
		}
		if w.WorkspaceRef != "" {
			wsTag = " (" + w.WorkspaceRef + ")"
		}
		drawClippedText(a.screen, r.X, y, r.W, fmt.Sprintf("%s%s%s %s — %s", mark, kind, wsTag, w.Branch, w.Path), st)
		y++
	}
}
