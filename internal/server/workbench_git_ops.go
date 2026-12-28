package server

import (
	"context"
	"fmt"
	"path/filepath"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core"
	"dodo/internal/core/events"
	gitservice "dodo/internal/git"
)

// --- Git & Worktree Domain Operations ---

func (s *WorkbenchDomainService) WorkbenchGitStatus(ctx context.Context, req appport.GitTargetRequest) (appport.GitStatusResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.GitStatusResult{}, ctx.Err()
	}
	wsID, wsRef, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.GitStatusResult{}, err
	}
	backend := s.k.Backend()
	if backend == nil {
		return appport.GitStatusResult{}, appport.NewError(appport.CodeUnavailable, "git backend unavailable")
	}
	st, err := backend.GitReadStatus(ctx, root)
	if err != nil {
		return appport.GitStatusResult{}, mapWorkbenchBackendErr(err)
	}
	reviewCounts := map[string][2]int{}
	if _, _, rev, rErr := s.k.WorkspaceReview(wsID); rErr == nil && rev != nil {
		for _, rf := range rev.Files() {
			if rf == nil {
				continue
			}
			key := filepath.ToSlash(strings.TrimSpace(rf.RelPath))
			reviewCounts[key] = [2]int{rf.Added, rf.Removed}
		}
	}
	files := make([]appport.GitFileStatus, 0, len(st.Files))
	for _, f := range st.Files {
		counts := reviewCounts[filepath.ToSlash(strings.TrimSpace(f.Path))]
		files = append(files, appport.GitFileStatus{
			Path:       f.Path,
			OldPath:    f.OldPath,
			Index:      f.Index,
			Worktree:   f.Worktree,
			Added:      counts[0],
			Removed:    counts[1],
			Staged:     f.Staged(),
			Changed:    f.Changed(),
			Untracked:  f.Untracked(),
			Conflicted: f.Conflicted(),
		})
	}
	return appport.GitStatusResult{
		WorkspaceID:     wsID,
		WorkspaceRef:    wsRef,
		Root:            root,
		Branch:          st.Branch,
		Head:            st.Head,
		Upstream:        st.Upstream,
		Ahead:           st.Ahead,
		Behind:          st.Behind,
		Detached:        st.Detached,
		HasCommits:      st.HasCommits,
		MergeInProgress: backend.GitMergeInProgress(ctx, root),
		Files:           files,
	}, nil
}

func (s *WorkbenchDomainService) findGitStatusFile(ctx context.Context, root, path string) gitservice.File {
	clean := filepath.ToSlash(strings.TrimSpace(path))
	if backend := s.k.Backend(); backend != nil {
		if st, err := backend.GitReadStatus(ctx, root); err == nil {
			for _, f := range st.Files {
				if filepath.ToSlash(f.Path) == clean {
					return f
				}
			}
		}
	}
	return gitservice.File{Path: clean}
}

func (s *WorkbenchDomainService) WorkbenchGitDiff(ctx context.Context, req appport.GitDiffRequest) (appport.GitDiffResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.GitDiffResult{}, ctx.Err()
	}
	wsID, _, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.GitDiffResult{}, err
	}
	if strings.TrimSpace(req.Path) == "" {
		return appport.GitDiffResult{}, appport.NewError(appport.CodeInvalidArgument, "diff file path is required")
	}
	backend := s.k.Backend()
	if backend == nil {
		return appport.GitDiffResult{}, appport.NewError(appport.CodeUnavailable, "git backend unavailable")
	}
	gf := s.findGitStatusFile(ctx, root, req.Path)
	diff, err := backend.GitDiff(ctx, root, gf, req.Staged)
	if err != nil {
		return appport.GitDiffResult{}, mapWorkbenchBackendErr(err)
	}
	truncated := false
	if len(diff) > maxWorkbenchDiffBytes {
		diff = diff[:maxWorkbenchDiffBytes]
		truncated = true
	}
	return appport.GitDiffResult{
		WorkspaceID: wsID,
		Path:        gf.Path,
		Staged:      req.Staged,
		Diff:        diff,
		Truncated:   truncated,
	}, nil
}

func (s *WorkbenchDomainService) WorkbenchGitStage(ctx context.Context, req appport.GitStageRequest) (appport.GitActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.GitActionResult{}, ctx.Err()
	}
	wsID, _, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.GitActionResult{}, err
	}
	m := s.m
	svc := m.Git()
	op := strings.ToLower(strings.TrimSpace(req.Op))
	var msg string
	switch op {
	case "stage_all":
		err = svc.StageAll(ctx, root)
		msg = "Staged all changes"
	case "unstage_all":
		err = svc.UnstageAll(ctx, root)
		msg = "Unstaged all changes"
	case "stage":
		if strings.TrimSpace(req.Path) == "" {
			return appport.GitActionResult{}, appport.NewError(appport.CodeInvalidArgument, "path is required for stage")
		}
		gf := s.findGitStatusFile(ctx, root, req.Path)
		err = svc.StageFile(ctx, root, gf)
		msg = "Staged " + gf.Path
	case "unstage":
		if strings.TrimSpace(req.Path) == "" {
			return appport.GitActionResult{}, appport.NewError(appport.CodeInvalidArgument, "path is required for unstage")
		}
		gf := s.findGitStatusFile(ctx, root, req.Path)
		err = svc.UnstageFile(ctx, root, gf)
		msg = "Unstaged " + gf.Path
	case "discard":
		if strings.TrimSpace(req.Path) == "" {
			return appport.GitActionResult{}, appport.NewError(appport.CodeInvalidArgument, "path is required for discard")
		}
		gf := s.findGitStatusFile(ctx, root, req.Path)
		runOp, bErr := m.BeginCheckoutOp(root)
		if bErr != nil {
			return appport.GitActionResult{}, appport.NewError(appport.CodeBusy, bErr.Error())
		}
		err = runOp(ctx, "", func(c context.Context) error {
			return svc.DiscardFile(c, root, gf)
		})
		msg = "Discarded " + gf.Path
	default:
		return appport.GitActionResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("unsupported git stage op %q", req.Op))
	}
	if err != nil {
		return appport.GitActionResult{}, mapWorkbenchBackendErr(err)
	}
	s.k.PublishEvent(events.Event{Type: "git.updated", WorkspaceID: wsID, Detail: op})
	return appport.GitActionResult{OK: true, WorkspaceID: wsID, Op: op, Message: msg}, nil
}

func (s *WorkbenchDomainService) WorkbenchGitCommit(ctx context.Context, req appport.GitCommitRequest) (appport.GitActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.GitActionResult{}, ctx.Err()
	}
	wsID, _, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.GitActionResult{}, err
	}
	m := s.m
	msg := strings.TrimSpace(req.Message)
	if msg == "" && !req.Amend {
		return appport.GitActionResult{}, appport.NewError(appport.CodeInvalidArgument, "commit message is required")
	}
	runOp, err := m.BeginCheckoutOp(root)
	if err != nil {
		return appport.GitActionResult{}, appport.NewError(appport.CodeBusy, err.Error())
	}
	if err := runOp(ctx, "", func(c context.Context) error {
		return m.Git().Commit(c, root, msg, req.Amend)
	}); err != nil {
		return appport.GitActionResult{}, mapWorkbenchBackendErr(err)
	}
	s.k.PublishEvent(events.Event{Type: "git.updated", WorkspaceID: wsID, Detail: "commit"})
	commitMsg := "Committed changes"
	if req.Amend {
		commitMsg = "Amended commit"
	}
	return appport.GitActionResult{OK: true, WorkspaceID: wsID, Op: "commit", Message: commitMsg}, nil
}

func (s *WorkbenchDomainService) WorkbenchGitBranches(ctx context.Context, req appport.GitTargetRequest) (appport.GitBranchesResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.GitBranchesResult{}, ctx.Err()
	}
	wsID, _, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.GitBranchesResult{}, err
	}
	branches, err := s.m.Git().Branches(ctx, root)
	if err != nil {
		return appport.GitBranchesResult{}, mapWorkbenchBackendErr(err)
	}
	out := make([]appport.GitBranchInfo, 0, len(branches))
	for _, b := range branches {
		out = append(out, appport.GitBranchInfo{
			Name:     b.Name,
			Ref:      b.Ref,
			Upstream: b.Upstream,
			Hash:     b.Hash,
			Subject:  b.Subject,
			Worktree: b.Worktree,
			Current:  b.Current,
			Remote:   b.Remote,
		})
	}
	return appport.GitBranchesResult{
		WorkspaceID: wsID,
		Root:        root,
		Branches:    out,
	}, nil
}

func (s *WorkbenchDomainService) WorkbenchGitBranchAction(ctx context.Context, req appport.GitBranchActionRequest) (appport.GitActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.GitActionResult{}, ctx.Err()
	}
	wsID, _, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.GitActionResult{}, err
	}
	m := s.m
	op := strings.ToLower(strings.TrimSpace(req.Op))
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return appport.GitActionResult{}, appport.NewError(appport.CodeInvalidArgument, "branch name is required")
	}
	svc := m.Git()
	var msg string
	switch op {
	case "switch":
		runSwitch, bErr := m.BeginBranchSwitch(root)
		if bErr != nil {
			return appport.GitActionResult{}, appport.NewError(appport.CodeBusy, bErr.Error())
		}
		err = runSwitch(ctx, name)
		msg = "Switched to branch " + name
	case "create":
		if req.SwitchTo {
			runOp, bErr := m.BeginCheckoutOp(root)
			if bErr != nil {
				return appport.GitActionResult{}, appport.NewError(appport.CodeBusy, bErr.Error())
			}
			err = runOp(ctx, name, func(c context.Context) error {
				return svc.CreateBranch(c, root, name, strings.TrimSpace(req.From), true, req.Track)
			})
			msg = "Created and switched to branch " + name
		} else {
			err = svc.CreateBranch(ctx, root, name, strings.TrimSpace(req.From), false, req.Track)
			msg = "Created branch " + name
		}
	case "delete":
		err = svc.DeleteBranch(ctx, root, name)
		msg = "Deleted branch " + name
	case "rename":
		newName := strings.TrimSpace(req.NewName)
		if newName == "" {
			return appport.GitActionResult{}, appport.NewError(appport.CodeInvalidArgument, "new branch name is required")
		}
		err = svc.RenameBranch(ctx, root, name, newName)
		if err == nil {
			m.RefreshWorkspaceBranches()
		}
		msg = fmt.Sprintf("Renamed branch %s -> %s", name, newName)
	default:
		return appport.GitActionResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("unsupported branch op %q", req.Op))
	}
	if err != nil {
		if op == "switch" || (op == "create" && req.SwitchTo) {
			s.k.PublishEvent(events.Event{Type: "git.updated", WorkspaceID: wsID, Detail: "branch:" + op})
			if _, _, rev, rErr := s.k.WorkspaceReview(wsID); rErr == nil && rev != nil {
				return appport.GitActionResult{}, mapBranchSwitchErr(err, len(rev.Issues()))
			}
		}
		return appport.GitActionResult{}, mapWorkbenchBackendErr(err)
	}
	s.k.PublishEvent(events.Event{Type: "git.updated", WorkspaceID: wsID, Detail: "branch:" + op})
	if op == "switch" || (op == "create" && req.SwitchTo) {
		if _, _, rev, rErr := s.k.WorkspaceReview(wsID); rErr == nil && rev != nil {
			if n := len(rev.Issues()); n > 0 {
				msg += fmt.Sprintf(" (%d review file(s) had warnings)", n)
			}
		}
	}
	return appport.GitActionResult{OK: true, WorkspaceID: wsID, Op: op, Branch: name, Message: msg}, nil
}

func (s *WorkbenchDomainService) WorkbenchGitLog(ctx context.Context, req appport.GitLogRequest) (appport.GitLogResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.GitLogResult{}, ctx.Err()
	}
	wsID, _, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.GitLogResult{}, err
	}
	limit := req.Limit
	if limit <= 0 {
		limit = 30
	}
	if limit > 5000 {
		limit = 5000
	}
	revs, err := s.m.Git().Log(ctx, root, strings.TrimSpace(req.Path), limit)
	if err != nil {
		return appport.GitLogResult{}, mapWorkbenchBackendErr(err)
	}
	commits := make([]appport.GitCommitSummary, 0, len(revs))
	for _, r := range revs {
		commits = append(commits, appport.GitCommitSummary{
			Hash:    r.Hash,
			Author:  r.Author,
			Age:     r.Age,
			Date:    r.Date,
			Refs:    r.Refs,
			Subject: r.Subject,
		})
	}
	return appport.GitLogResult{
		WorkspaceID: wsID,
		Root:        root,
		Commits:     commits,
	}, nil
}

func (s *WorkbenchDomainService) WorkbenchListWorktrees(ctx context.Context, req appport.GitTargetRequest) (appport.WorktreeListResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.WorktreeListResult{}, ctx.Err()
	}
	if s == nil || s.m == nil || s.k == nil {
		return appport.WorktreeListResult{}, appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	root := filepath.Clean(s.k.Root())
	if strings.TrimSpace(req.Workspace) != "" || req.WorkspaceID > 0 {
		_, _, wsRoot, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
		if err != nil {
			return appport.WorktreeListResult{}, err
		}
		if wsRoot != "" {
			root = wsRoot
		}
	}
	wts, err := gitservice.ListWorktrees(ctx, root)
	if err != nil {
		return appport.WorktreeListResult{}, mapWorkbenchBackendErr(err)
	}
	wsByRoot := s.k.WorkspaceRootMap()

	out := make([]appport.WorktreeInfo, 0, len(wts))
	for _, wt := range wts {
		cleanWT := filepath.Clean(wt.Path)
		match, ok := wsByRoot[cleanWT]
		if !ok {
			if resolved, rErr := filepath.EvalSymlinks(cleanWT); rErr == nil {
				match = wsByRoot[filepath.Clean(resolved)]
			}
		}
		out = append(out, appport.WorktreeInfo{
			Path:         cleanWT,
			HEAD:         wt.HEAD,
			Branch:       wt.Branch,
			Bare:         wt.Bare,
			Detached:     wt.Detached,
			Locked:       wt.Locked,
			Prunable:     wt.Prunable,
			IsMain:       wt.IsMain,
			WorkspaceID:  match.ID,
			WorkspaceRef: match.Ref,
		})
	}
	return appport.WorktreeListResult{Root: root, Worktrees: out}, nil
}

func (s *WorkbenchDomainService) WorkbenchCreateWorktree(ctx context.Context, req appport.WorktreeCreateRequest) (appport.WorkspaceInfo, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.WorkspaceInfo{}, ctx.Err()
	}
	if s == nil || s.m == nil || s.k == nil {
		return appport.WorkspaceInfo{}, appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	name := strings.TrimSpace(req.Name)
	if name == "" {
		return appport.WorkspaceInfo{}, appport.NewError(appport.CodeInvalidArgument, "worktree name is required")
	}
	kind := core.PaneTerminal
	switch strings.ToLower(strings.TrimSpace(req.InitialKind)) {
	case "", "terminal":
		kind = core.PaneTerminal
	case "files":
		kind = core.PaneFiles
	case "diff":
		kind = core.PaneDiff
	default:
		return appport.WorkspaceInfo{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("unsupported initial pane kind %q", req.InitialKind))
	}
	ws, _, err := s.m.CreateWorktreeWorkspaceWithOptions(ctx, core.WorktreeCreateOptions{
		Name:        name,
		BaseRef:     strings.TrimSpace(req.BaseRef),
		InitialKind: kind,
		Activate:    false,
		NoSetup:     req.NoSetup,
	})
	if err != nil {
		return appport.WorkspaceInfo{}, mapWorkbenchBackendErr(err)
	}
	return s.k.WorkspaceAppPortInfo(ws.ID)
}

func (s *WorkbenchDomainService) WorkbenchRemoveWorktree(ctx context.Context, req appport.WorktreeRemoveRequest) (appport.GitActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.GitActionResult{}, ctx.Err()
	}
	if s == nil || s.m == nil || s.k == nil {
		return appport.GitActionResult{}, appport.NewError(appport.CodeUnavailable, "workspace manager unavailable")
	}
	target := strings.TrimSpace(req.Target)
	if target == "" {
		return appport.GitActionResult{}, appport.NewError(appport.CodeInvalidArgument, "worktree target is required")
	}
	var wtPath string
	var wsIDToClose int
	if rw, err := s.k.ResolveWorkspaceTarget(target); err == nil {
		wtPath = filepath.Clean(rw.Root)
		wsIDToClose = rw.ID
	} else {
		cleanTarget := filepath.Clean(target)
		wtPath = cleanTarget
		if ref, ok := s.k.FindWorkspaceByRoot(cleanTarget); ok {
			wsIDToClose = ref.ID
		}
	}
	mainRoot := filepath.Clean(s.k.Root())

	if wtPath == mainRoot {
		return appport.GitActionResult{}, appport.NewError(appport.CodeInvalidArgument, "cannot remove main repository worktree")
	}

	linked, err := gitservice.ResolveRemovalTarget(ctx, mainRoot, wtPath)
	if err != nil {
		return appport.GitActionResult{}, mapWorkbenchBackendErr(err)
	}
	wtPath = linked.Path
	var confirmedPtr *gitservice.WorktreeSnapshot
	if req.Confirmed != nil {
		if filepath.Clean(req.Confirmed.Root) != filepath.Clean(wtPath) {
			return appport.GitActionResult{}, appport.NewError(appport.CodeStalePrecondition, "worktree target changed since confirmation")
		}
		c := worktreeSnapshotFromAppPort(*req.Confirmed)
		confirmedPtr = &c
	}
	if !req.Force || confirmedPtr != nil {
		curSnap, sErr := s.m.Git().SnapshotWorktreeChanges(ctx, wtPath)
		if sErr != nil {
			return appport.GitActionResult{}, mapWorkbenchBackendErr(sErr)
		}
		if confirmedPtr != nil && !curSnap.Equal(*confirmedPtr) {
			return appport.GitActionResult{}, &appport.WorktreeChangedError{
				Message: fmt.Sprintf("worktree changed before removal (%d change(s))", curSnap.Len()),
				Current: worktreeSnapshotToAppPort(wtPath, curSnap),
			}
		}
		if !req.Force && curSnap.Len() > 0 {
			return appport.GitActionResult{}, &appport.WorktreeChangedError{
				Message: fmt.Sprintf("worktree has %d uncommitted change(s): %s", curSnap.Len(), curSnap.Summary(3)),
				Current: worktreeSnapshotToAppPort(wtPath, curSnap),
			}
		}
	}

	if wsIDToClose > 0 {
		if err := s.m.CloseWorkspace(wsIDToClose); err != nil {
			return appport.GitActionResult{}, appport.NewError(appport.CodeInvalidArgument, err.Error())
		}
	}
	if err := s.m.RemoveWorktreeWithOptions(ctx, wtPath, confirmedPtr, core.WorktreeRemoveOptions{
		Force:      req.Force,
		NoTeardown: req.NoTeardown,
	}); err != nil {
		return appport.GitActionResult{}, mapWorktreeRemovalErr(err, wtPath)
	}
	s.k.PublishEvent(events.Event{Type: "git.updated", WorkspaceID: wsIDToClose, Detail: "worktree_removed"})
	return appport.GitActionResult{
		OK:          true,
		WorkspaceID: wsIDToClose,
		Op:          "remove_worktree",
		Message:     "Removed worktree " + filepath.Base(wtPath),
	}, nil
}
