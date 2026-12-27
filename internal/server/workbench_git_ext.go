package server

import (
	"context"
	"fmt"
	"strings"

	"dodo/internal/appport"
	"dodo/internal/core/events"
	gitservice "dodo/internal/git"
)

func (s *WorkbenchDomainService) WorkbenchGitSync(ctx context.Context, req appport.GitSyncRequest) (appport.GitActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.GitActionResult{}, ctx.Err()
	}
	wsID, _, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.GitActionResult{}, err
	}
	svc := s.m.Git()
	op := strings.ToLower(strings.TrimSpace(req.Op))
	var out string
	switch op {
	case "fetch":
		out, err = svc.Fetch(ctx, root)
	case "pull":
		runOp, bErr := s.m.BeginCheckoutOp(root)
		if bErr != nil {
			return appport.GitActionResult{}, appport.NewError(appport.CodeBusy, bErr.Error())
		}
		err = runOp(ctx, "", func(c context.Context) error {
			out, err = svc.Pull(c, root)
			return err
		})
	case "push":
		out, err = svc.Push(ctx, root, req.SetUpstream)
	case "merge":
		ref := strings.TrimSpace(req.Ref)
		if ref == "" || strings.HasPrefix(ref, "-") {
			return appport.GitActionResult{}, appport.NewError(appport.CodeInvalidArgument, "valid merge ref is required")
		}
		resolvedRef := resolveMergeBranchRef(ctx, svc, root, ref)
		runOp, bErr := s.m.BeginCheckoutOp(root)
		if bErr != nil {
			return appport.GitActionResult{}, appport.NewError(appport.CodeBusy, bErr.Error())
		}
		err = runOp(ctx, "", func(c context.Context) error {
			return svc.MergeBranch(c, root, resolvedRef)
		})
		out = "Merged " + ref
	case "abort_merge":
		runOp, bErr := s.m.BeginCheckoutOp(root)
		if bErr != nil {
			return appport.GitActionResult{}, appport.NewError(appport.CodeBusy, bErr.Error())
		}
		err = runOp(ctx, "", func(c context.Context) error {
			return svc.AbortMerge(c, root)
		})
		out = "Aborted merge"
	default:
		return appport.GitActionResult{}, appport.NewError(appport.CodeInvalidArgument, "unknown git sync op "+req.Op)
	}
	if err != nil {
		if op == "pull" || op == "merge" || op == "abort_merge" {
			s.k.PublishEvent(events.Event{Type: "git.updated", WorkspaceID: wsID, Detail: op + ":err"})
		}
		return appport.GitActionResult{}, mapWorkbenchBackendErr(err)
	}
	s.k.PublishEvent(events.Event{Type: "git.updated", WorkspaceID: wsID, Detail: op})
	msg := strings.TrimSpace(out)
	if msg == "" {
		msg = "git " + op + " completed"
	}
	return appport.GitActionResult{OK: true, WorkspaceID: wsID, Op: op, Message: msg}, nil
}

func (s *WorkbenchDomainService) WorkbenchGitListStashes(ctx context.Context, req appport.GitTargetRequest) (appport.GitStashListResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.GitStashListResult{}, ctx.Err()
	}
	wsID, _, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.GitStashListResult{}, err
	}
	entries, err := s.m.Git().ListStashes(ctx, root)
	if err != nil {
		return appport.GitStashListResult{}, mapWorkbenchBackendErr(err)
	}
	out := make([]appport.GitStashEntry, 0, len(entries))
	for _, e := range entries {
		out = append(out, appport.GitStashEntry{Ref: e.Ref, Message: e.Message})
	}
	return appport.GitStashListResult{WorkspaceID: wsID, Entries: out}, nil
}

func (s *WorkbenchDomainService) WorkbenchGitStashAction(ctx context.Context, req appport.GitStashRequest) (appport.GitActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.GitActionResult{}, ctx.Err()
	}
	wsID, _, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.GitActionResult{}, err
	}
	svc := s.m.Git()
	op := strings.ToLower(strings.TrimSpace(req.Op))
	switch op {
	case "push", "pop", "apply":
		runOp, bErr := s.m.BeginCheckoutOp(root)
		if bErr != nil {
			return appport.GitActionResult{}, appport.NewError(appport.CodeBusy, bErr.Error())
		}
		err = runOp(ctx, "", func(c context.Context) error {
			switch op {
			case "push":
				return svc.StashPush(c, root, req.Message)
			case "pop":
				return svc.StashPop(c, root, req.Ref)
			default:
				return svc.StashApply(c, root, req.Ref)
			}
		})
	case "drop":
		err = svc.StashDrop(ctx, root, req.Ref)
	default:
		return appport.GitActionResult{}, appport.NewError(appport.CodeInvalidArgument, "unknown stash op "+req.Op)
	}
	if err != nil {
		if op == "push" || op == "pop" || op == "apply" {
			s.k.PublishEvent(events.Event{Type: "git.updated", WorkspaceID: wsID, Detail: "stash:" + op + ":err"})
		}
		return appport.GitActionResult{}, mapWorkbenchBackendErr(err)
	}
	s.k.PublishEvent(events.Event{Type: "git.updated", WorkspaceID: wsID, Detail: "stash:" + op})
	return appport.GitActionResult{OK: true, WorkspaceID: wsID, Op: op, Message: "Stash " + op + " completed"}, nil
}

func (s *WorkbenchDomainService) WorkbenchGitCommitFiles(ctx context.Context, req appport.GitCommitFilesRequest) (appport.GitCommitFilesResult, error) {
	wsID, _, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.GitCommitFilesResult{}, err
	}
	files, err := s.m.Git().CommitFiles(ctx, root, req.Hash)
	if err != nil {
		return appport.GitCommitFilesResult{}, mapWorkbenchBackendErr(err)
	}
	out := make([]appport.GitCommitFileInfo, 0, len(files))
	for _, f := range files {
		out = append(out, appport.GitCommitFileInfo{Path: f.Path, OldPath: f.OldPath, Status: f.Status})
	}
	return appport.GitCommitFilesResult{WorkspaceID: wsID, Hash: req.Hash, Files: out}, nil
}

func (s *WorkbenchDomainService) WorkbenchGitCommitFileDiff(ctx context.Context, req appport.GitCommitFileDiffRequest) (appport.GitDiffResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.GitDiffResult{}, ctx.Err()
	}
	if strings.TrimSpace(req.Path) == "" {
		return appport.GitDiffResult{}, appport.NewError(appport.CodeInvalidArgument, "file path is required")
	}
	wsID, _, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.GitDiffResult{}, err
	}
	cmp, err := s.m.Git().CompareRevision(ctx, root, req.Hash, gitservice.CommitFile{
		Path: req.Path, OldPath: req.OldPath, Status: req.Status,
	})
	if err != nil {
		return appport.GitDiffResult{}, mapWorkbenchBackendErr(err)
	}
	patch := cmp.Patch
	truncated := false
	if len(patch) > maxWorkbenchDiffBytes {
		patch = patch[:maxWorkbenchDiffBytes]
		truncated = true
	}
	return appport.GitDiffResult{WorkspaceID: wsID, Path: req.Path, Diff: patch, Truncated: truncated, Binary: cmp.Binary}, nil
}

func (s *WorkbenchDomainService) WorkbenchGitStageHunk(ctx context.Context, req appport.GitStageHunkRequest) (appport.GitActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.GitActionResult{}, ctx.Err()
	}
	if strings.TrimSpace(req.Path) == "" {
		return appport.GitActionResult{}, appport.NewError(appport.CodeInvalidArgument, "file path is required")
	}
	wsID, _, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.GitActionResult{}, err
	}
	svc := s.m.Git()
	hunks, err := svc.FileHunks(ctx, root, req.Path, req.Staged)
	if err != nil {
		return appport.GitActionResult{}, mapWorkbenchBackendErr(err)
	}
	if len(hunks) == 0 && req.HunkIndex == 0 {
		gf := s.findGitStatusFile(ctx, root, req.Path)
		if !req.Staged && (gf.Untracked() || strings.TrimSpace(gf.Worktree) == "?" || strings.TrimSpace(gf.Worktree) == "A" || strings.TrimSpace(gf.Worktree) == "D") {
			if err := svc.StageFile(ctx, root, gf); err != nil {
				return appport.GitActionResult{}, mapWorkbenchBackendErr(err)
			}
			s.k.PublishEvent(events.Event{Type: "git.updated", WorkspaceID: wsID, Detail: "stage_hunk"})
			return appport.GitActionResult{OK: true, WorkspaceID: wsID, Op: "stage_hunk", Message: "Staged " + gf.Path}, nil
		}
		if req.Staged && gf.Staged() {
			if err := svc.UnstageFile(ctx, root, gf); err != nil {
				return appport.GitActionResult{}, mapWorkbenchBackendErr(err)
			}
			s.k.PublishEvent(events.Event{Type: "git.updated", WorkspaceID: wsID, Detail: "unstage_hunk"})
			return appport.GitActionResult{OK: true, WorkspaceID: wsID, Op: "unstage_hunk", Message: "Unstaged " + gf.Path}, nil
		}
	}
	if req.HunkIndex < 0 || req.HunkIndex >= len(hunks) {
		return appport.GitActionResult{}, appport.NewError(appport.CodeInvalidArgument, fmt.Sprintf("hunk index %d out of range (%d)", req.HunkIndex, len(hunks)))
	}
	op := "stage_hunk"
	if req.Staged {
		op = "unstage_hunk"
		err = svc.UnstageHunk(ctx, root, hunks[req.HunkIndex])
	} else {
		err = svc.StageHunk(ctx, root, hunks[req.HunkIndex])
	}
	if err != nil {
		return appport.GitActionResult{}, mapWorkbenchBackendErr(err)
	}
	s.k.PublishEvent(events.Event{Type: "git.updated", WorkspaceID: wsID, Detail: op})
	return appport.GitActionResult{OK: true, WorkspaceID: wsID, Op: op, Message: fmt.Sprintf("%s #%d", op, req.HunkIndex+1)}, nil
}

func (s *WorkbenchDomainService) WorkbenchGitListPRs(ctx context.Context, req appport.GitPRListRequest) (appport.GitPRListResult, error) {
	wsID, _, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.GitPRListResult{}, err
	}
	state := gitservice.PRState(strings.ToLower(strings.TrimSpace(req.State)))
	if state == "" {
		state = gitservice.PRStateOpen
	}
	prs, err := s.m.Git().ListPullRequestsWithOptions(ctx, root, gitservice.PRListOptions{
		State:  state,
		Limit:  req.Limit,
		Search: req.Search,
	})
	if err != nil {
		return appport.GitPRListResult{}, mapWorkbenchBackendErr(err)
	}
	out := make([]appport.GitPRSummary, 0, len(prs))
	for _, p := range prs {
		out = append(out, appport.GitPRSummary{
			Number:         p.Number,
			Title:          p.Title,
			State:          p.State,
			BaseRef:        p.BaseRef,
			HeadRef:        p.HeadRef,
			Author:         p.Author,
			ReviewDecision: p.ReviewDecision,
			UpdatedAt:      p.UpdatedAt,
			IsDraft:        p.IsDraft,
			Additions:      p.Additions,
			Deletions:      p.Deletions,
			ChangedFiles:   p.ChangedFiles,
		})
	}
	return appport.GitPRListResult{WorkspaceID: wsID, PRs: out}, nil
}

func (s *WorkbenchDomainService) WorkbenchGitPRAction(ctx context.Context, req appport.GitPRActionRequest) (appport.GitPRActionResult, error) {
	if ctx != nil && ctx.Err() != nil {
		return appport.GitPRActionResult{}, ctx.Err()
	}
	wsID, _, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.GitPRActionResult{}, err
	}
	svc := s.m.Git()
	op := strings.ToLower(strings.TrimSpace(req.Op))
	if req.Number < 0 {
		return appport.GitPRActionResult{}, appport.NewError(appport.CodeInvalidArgument, "PR number must be non-negative")
	}
	res := appport.GitPRActionResult{OK: true, Op: op}
	switch op {
	case "view":
		pr, err := svc.ViewPullRequest(ctx, root, req.Number)
		if err != nil {
			return appport.GitPRActionResult{}, mapWorkbenchBackendErr(err)
		}
		if pr != nil {
			checks := make([]appport.GitPRCheck, 0, len(pr.Checks))
			for _, c := range pr.Checks {
				checks = append(checks, appport.GitPRCheck{
					Name:       c.Name,
					Status:     c.Status,
					Conclusion: c.Conclusion,
					State:      c.State(),
				})
			}
			reviews := make([]appport.GitPRReview, 0, len(pr.Reviews))
			for _, r := range pr.Reviews {
				reviews = append(reviews, appport.GitPRReview{
					Author:      r.Author,
					State:       r.State,
					Body:        r.Body,
					SubmittedAt: r.SubmittedAt,
				})
			}
			comments := make([]appport.GitPRComment, 0, len(pr.CommentList))
			for _, c := range pr.CommentList {
				comments = append(comments, appport.GitPRComment{
					Author:    c.Author,
					Body:      c.Body,
					CreatedAt: c.CreatedAt,
					URL:       c.URL,
				})
			}
			files := make([]appport.GitPRFile, 0, len(pr.Files))
			for _, f := range pr.Files {
				files = append(files, appport.GitPRFile{
					Path:      f.Path,
					Additions: f.Additions,
					Deletions: f.Deletions,
				})
			}
			res.PR = &appport.GitPRDetail{
				GitPRSummary: appport.GitPRSummary{
					Number:         pr.Number,
					Title:          pr.Title,
					State:          pr.State,
					BaseRef:        pr.BaseRef,
					HeadRef:        pr.HeadRef,
					Author:         pr.Author,
					ReviewDecision: pr.ReviewDecision,
					UpdatedAt:      pr.UpdatedAt,
					IsDraft:        pr.IsDraft,
					Additions:      pr.Additions,
					Deletions:      pr.Deletions,
					ChangedFiles:   pr.ChangedFiles,
				},
				URL:         pr.URL,
				Mergeable:   pr.Mergeable,
				Body:        pr.Body,
				CreatedAt:   pr.CreatedAt,
				MergedAt:    pr.MergedAt,
				ClosedAt:    pr.ClosedAt,
				Labels:      append([]string(nil), pr.Labels...),
				Assignees:   append([]string(nil), pr.Assignees...),
				Checks:      checks,
				Reviews:     reviews,
				CommentList: comments,
				Files:       files,
				Comments:    pr.Comments,
			}
		}
	case "diff":
		diff, err := svc.PullRequestDiff(ctx, root, req.Number)
		if err != nil {
			return appport.GitPRActionResult{}, mapWorkbenchBackendErr(err)
		}
		if len(diff) > maxWorkbenchDiffBytes {
			diff = diff[:maxWorkbenchDiffBytes] + "\n... [diff truncated]\n"
		}
		res.Diff = diff
	case "create":
		u, err := svc.CreatePullRequest(ctx, root, gitservice.CreatePROptions{
			Title: req.Title, Body: req.Body, Base: req.Base, Draft: req.Draft,
		})
		if err != nil {
			return appport.GitPRActionResult{}, mapWorkbenchBackendErr(err)
		}
		res.URL = u
		res.Message = "Created PR " + u
	case "checkout":
		runOp, bErr := s.m.BeginCheckoutOp(root)
		if bErr != nil {
			return appport.GitPRActionResult{}, appport.NewError(appport.CodeBusy, bErr.Error())
		}
		err := runOp(ctx, "", func(c context.Context) error {
			return svc.CheckoutPullRequest(c, root, req.Number)
		})
		s.k.PublishEvent(events.Event{Type: "git.updated", WorkspaceID: wsID, Detail: "pr:checkout"})
		if err != nil {
			return appport.GitPRActionResult{}, mapWorkbenchBackendErr(err)
		}
		res.Message = fmt.Sprintf("Checked out PR #%d", req.Number)
	case "merge":
		method := gitservice.PRMergeMethod(strings.ToLower(strings.TrimSpace(req.MergeMethod)))
		if method == "" {
			method = gitservice.PRMergeSquash
		}
		if req.DeleteBranch {
			runOp, bErr := s.m.BeginCheckoutOp(root)
			if bErr != nil {
				return appport.GitPRActionResult{}, appport.NewError(appport.CodeBusy, bErr.Error())
			}
			err = runOp(ctx, "", func(c context.Context) error {
				return svc.MergePullRequest(c, root, req.Number, method, true)
			})
		} else {
			err = svc.MergePullRequest(ctx, root, req.Number, method, false)
		}
		s.k.PublishEvent(events.Event{Type: "git.updated", WorkspaceID: wsID, Detail: "pr:merge"})
		if err != nil {
			return appport.GitPRActionResult{}, mapWorkbenchBackendErr(err)
		}
		res.Message = fmt.Sprintf("Merged PR #%d (%s)", req.Number, method)
	case "comment":
		if err := svc.CommentPullRequest(ctx, root, req.Number, req.Body); err != nil {
			return appport.GitPRActionResult{}, mapWorkbenchBackendErr(err)
		}
		res.Message = fmt.Sprintf("Commented on PR #%d", req.Number)
	case "review":
		act := gitservice.PRReviewAction(strings.ToLower(strings.TrimSpace(req.ReviewAction)))
		if act == "" {
			act = gitservice.PRReviewComment
		}
		if err := svc.ReviewPullRequest(ctx, root, req.Number, act, req.Body); err != nil {
			return appport.GitPRActionResult{}, mapWorkbenchBackendErr(err)
		}
		res.Message = fmt.Sprintf("Reviewed PR #%d (%s)", req.Number, act)
	case "close":
		if err := svc.ClosePullRequest(ctx, root, req.Number); err != nil {
			return appport.GitPRActionResult{}, mapWorkbenchBackendErr(err)
		}
		res.Message = fmt.Sprintf("Closed PR #%d", req.Number)
	case "reopen":
		if err := svc.ReopenPullRequest(ctx, root, req.Number); err != nil {
			return appport.GitPRActionResult{}, mapWorkbenchBackendErr(err)
		}
		res.Message = fmt.Sprintf("Reopened PR #%d", req.Number)
	case "open":
		if err := svc.OpenPullRequest(ctx, root, req.Number); err != nil {
			return appport.GitPRActionResult{}, mapWorkbenchBackendErr(err)
		}
		res.Message = fmt.Sprintf("Opened PR #%d in browser", req.Number)
	default:
		return appport.GitPRActionResult{}, appport.NewError(appport.CodeInvalidArgument, "unknown PR op "+req.Op)
	}
	return res, nil
}

func (s *WorkbenchDomainService) WorkbenchGitListIssues(ctx context.Context, req appport.GitIssueListRequest) (appport.GitIssueListResult, error) {
	wsID, _, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.GitIssueListResult{}, err
	}
	state := gitservice.IssueState(strings.ToLower(strings.TrimSpace(req.State)))
	if state == "" {
		state = gitservice.IssueStateOpen
	}
	issues, err := s.m.Git().ListIssues(ctx, root, gitservice.IssueListOptions{
		State:  state,
		Limit:  req.Limit,
		Search: req.Search,
	})
	if err != nil {
		return appport.GitIssueListResult{}, mapWorkbenchBackendErr(err)
	}
	out := make([]appport.GitIssueSummary, 0, len(issues))
	for _, is := range issues {
		labels := make([]string, 0, len(is.Labels))
		for _, lb := range is.Labels {
			if lb.Name != "" {
				labels = append(labels, lb.Name)
			}
		}
		out = append(out, appport.GitIssueSummary{
			Number:    is.Number,
			Title:     is.Title,
			State:     is.State,
			Author:    is.Author,
			UpdatedAt: is.UpdatedAt,
			Labels:    labels,
			Comments:  is.Comments,
		})
	}
	return appport.GitIssueListResult{WorkspaceID: wsID, Issues: out}, nil
}

func (s *WorkbenchDomainService) WorkbenchGitIssueAction(ctx context.Context, req appport.GitIssueActionRequest) (appport.GitIssueActionResult, error) {
	_, _, root, err := s.resolveWorkbenchWorkspace(req.Workspace, req.WorkspaceID)
	if err != nil {
		return appport.GitIssueActionResult{}, err
	}
	svc := s.m.Git()
	op := strings.ToLower(strings.TrimSpace(req.Op))
	res := appport.GitIssueActionResult{OK: true, Op: op}
	switch op {
	case "view":
		is, err := svc.ViewIssue(ctx, root, req.Number)
		if err != nil {
			return appport.GitIssueActionResult{}, mapWorkbenchBackendErr(err)
		}
		if is != nil {
			labels := make([]string, 0, len(is.Labels))
			for _, lb := range is.Labels {
				if lb.Name != "" {
					labels = append(labels, lb.Name)
				}
			}
			commentList := make([]appport.GitIssueComment, 0, len(is.Comments))
			for _, c := range is.Comments {
				commentList = append(commentList, appport.GitIssueComment{
					Author:    c.Author,
					Body:      c.Body,
					CreatedAt: c.CreatedAt,
					URL:       c.URL,
				})
			}
			res.Issue = &appport.GitIssueDetail{
				GitIssueSummary: appport.GitIssueSummary{
					Number:    is.Number,
					Title:     is.Title,
					State:     is.State,
					Author:    is.Author,
					UpdatedAt: is.UpdatedAt,
					Labels:    labels,
					Comments:  len(is.Comments),
				},
				URL:         is.URL,
				Body:        is.Body,
				StateReason: is.StateReason,
				Milestone:   is.Milestone,
				CreatedAt:   is.CreatedAt,
				Assignees:   append([]string(nil), is.Assignees...),
				CommentList: commentList,
			}
		}
	case "create":
		u, err := svc.CreateIssue(ctx, root, gitservice.CreateIssueOptions{
			Title: req.Title, Body: req.Body, Labels: req.Labels,
		})
		if err != nil {
			return appport.GitIssueActionResult{}, mapWorkbenchBackendErr(err)
		}
		res.URL = u
		res.Message = "Created issue " + u
	case "comment":
		if err := svc.CommentIssue(ctx, root, req.Number, req.Body); err != nil {
			return appport.GitIssueActionResult{}, mapWorkbenchBackendErr(err)
		}
		res.Message = fmt.Sprintf("Commented on issue #%d", req.Number)
	case "close":
		if err := svc.CloseIssue(ctx, root, req.Number); err != nil {
			return appport.GitIssueActionResult{}, mapWorkbenchBackendErr(err)
		}
		res.Message = fmt.Sprintf("Closed issue #%d", req.Number)
	case "reopen":
		if err := svc.ReopenIssue(ctx, root, req.Number); err != nil {
			return appport.GitIssueActionResult{}, mapWorkbenchBackendErr(err)
		}
		res.Message = fmt.Sprintf("Reopened issue #%d", req.Number)
	case "open":
		if err := svc.OpenIssue(ctx, root, req.Number); err != nil {
			return appport.GitIssueActionResult{}, mapWorkbenchBackendErr(err)
		}
		res.Message = fmt.Sprintf("Opened issue #%d in browser", req.Number)
	default:
		return appport.GitIssueActionResult{}, appport.NewError(appport.CodeInvalidArgument, "unknown issue op "+req.Op)
	}
	return res, nil
}

func resolveMergeBranchRef(ctx context.Context, svc interface {
	Branches(context.Context, string) ([]gitservice.Branch, error)
}, root, ref string) string {
	if strings.HasPrefix(ref, "refs/") {
		return ref
	}
	branches, err := svc.Branches(ctx, root)
	if err != nil {
		return ref
	}
	localMatch := ""
	remoteMatch := ""
	for _, b := range branches {
		if b.Ref == ref {
			return b.Ref
		}
		if b.Name == ref {
			if b.Remote {
				if remoteMatch == "" {
					remoteMatch = b.Ref
				}
			} else if localMatch == "" {
				localMatch = b.Ref
			}
		}
	}
	if localMatch != "" {
		return localMatch
	}
	if remoteMatch != "" {
		return remoteMatch
	}
	return ref
}
