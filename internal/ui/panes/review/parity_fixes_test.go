package review_test

import (
	"context"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/review"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

type parityGitPort struct {
	*fakeGitAdvPort
	prByNum      map[int]*appport.GitPRDetail
	issueByNum   map[int]*appport.GitIssueDetail
	prDiffEmpty  bool
	commitBinary map[string]bool
	commitCalls  []string
}

func (p *parityGitPort) GitPRAction(_ context.Context, req appport.GitPRActionRequest) (appport.GitPRActionResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prActions = append(p.prActions, req)
	res := appport.GitPRActionResult{OK: true, Op: req.Op, Message: "pr " + req.Op}
	if req.Op == "view" {
		if d := p.prByNum[req.Number]; d != nil {
			res.PR = d
		} else {
			res.PR = p.prDetail
		}
		res.Message = ""
	}
	if req.Op == "diff" {
		res.Message = ""
		if !p.prDiffEmpty {
			res.Diff = "@@ -1,1 +1,2 @@\n package x\n+var ok = true\n"
		}
	}
	return res, nil
}

func (p *parityGitPort) GitIssueAction(_ context.Context, req appport.GitIssueActionRequest) (appport.GitIssueActionResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.issueActions = append(p.issueActions, req)
	res := appport.GitIssueActionResult{OK: true, Op: req.Op, Message: "issue " + req.Op}
	if req.Op == "view" {
		if d := p.issueByNum[req.Number]; d != nil {
			res.Issue = d
		} else {
			res.Issue = p.issueDetail
		}
		res.Message = ""
	}
	return res, nil
}

func (p *parityGitPort) GitCommitFiles(_ context.Context, req appport.GitCommitFilesRequest) (appport.GitCommitFilesResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.commitCalls = append(p.commitCalls, req.Hash)
	return appport.GitCommitFilesResult{WorkspaceID: req.WorkspaceID, Hash: req.Hash, Files: p.commitFiles[req.Hash]}, nil
}

func (p *parityGitPort) GitCommitFileDiff(_ context.Context, req appport.GitCommitFileDiffRequest) (appport.GitDiffResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	key := req.Hash + ":" + req.Path
	return appport.GitDiffResult{
		WorkspaceID: req.WorkspaceID,
		Path:        req.Path,
		Diff:        p.commitDiffs[key],
		Binary:      p.commitBinary[key],
	}, nil
}

func TestParityChangesStagedAutoDiffUntrackedDiscardAndFooterHints(t *testing.T) {
	rport := &fakeReviewPort{snapshot: sampleSnapshot()}
	gport := &parityGitPort{
		fakeGitAdvPort: &fakeGitAdvPort{
			fakeGitPort: &fakeGitPort{
				status: appport.GitStatusResult{
					WorkspaceID:     7,
					Branch:          "main",
					MergeInProgress: true,
					Files: []appport.GitFileStatus{
						{Path: "staged_only.go", Index: "A", Worktree: " ", Staged: true, Changed: false},
						{Path: "brand_new.go", Index: "?", Worktree: "?", Untracked: true, Changed: true},
					},
				},
				diffs: map[string]string{
					"staged:staged_only.go": "@@ -0,0 +1,2 @@\n+package main\n+var s = 1\n",
					"brand_new.go":          "@@ -0,0 +1,1 @@\n+package main\n",
				},
			},
		},
	}

	m := review.New("rev-p1", 7, rport)
	m.SetGitPort(gport)
	ad := &paneAdapter{
		model: m,
		ctx:   pane.Context{PaneID: 1, PaneUID: "rev-p1", WorkspaceID: 7, Focused: true, Width: 120, Height: 26, Theme: theme.DarkTheme()},
	}
	th := runtime.NewTestHarness(ad, 120, 26)
	ctx := context.Background()
	th.DrainCmds(ctx)

	// Switch to Changes tab: staged-only file automatically requests Staged: true diff!
	th.SendKey(tcell.KeyRune, '2', tcell.ModNone)
	th.DrainCmds(ctx)
	gport.mu.Lock()
	if len(gport.diffRequests) == 0 || !gport.diffRequests[len(gport.diffRequests)-1].Staged {
		t.Fatalf("expected staged-only file to auto-request Staged=true diff, got %+v", gport.diffRequests)
	}
	gport.mu.Unlock()
	if !strings.Contains(th.ViewText(), "S:Unstage") {
		t.Fatalf("expected clickable S:Unstage hunk button on staged diff:\n%s", th.ViewText())
	}

	// FooterHints differ by active tab.
	hintsChanges := m.FooterHints()
	foundPush := false
	for _, h := range hintsChanges {
		if strings.Contains(h.Key, "P") && strings.Contains(h.Label, "Push") {
			foundPush = true
		}
	}
	if !foundPush {
		t.Fatalf("expected Changes FooterHints to include Push shortcut, got %+v", hintsChanges)
	}

	// Move to untracked file -> 'x' shows permanent delete warning; 'd' warns no staged changes.
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'd', tcell.ModNone)
	if !strings.Contains(th.ViewText(), "no staged changes") {
		t.Fatalf("expected 'd' on unstaged-only file to warn 'no staged changes':\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'x', tcell.ModNone)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Permanently delete untracked file") {
		t.Fatalf("expected untracked discard modal to warn permanent deletion:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 'z' opens Stash Push modal on Changes.
	th.SendKey(tcell.KeyRune, 'z', tcell.ModNone)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Stash") {
		t.Fatalf("expected 'z' to open Stash Push modal:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
}

func TestParityOffListPRJumpHistoryFilterRefetchBinaryAndBranches(t *testing.T) {
	rport := &fakeReviewPort{snapshot: sampleSnapshot()}
	gport := &parityGitPort{
		fakeGitAdvPort: &fakeGitAdvPort{
			fakeGitPort: &fakeGitPort{
				status: appport.GitStatusResult{WorkspaceID: 7, Branch: "main", MergeInProgress: true},
				log: appport.GitLogResult{
					Commits: []appport.GitCommitSummary{
						{Hash: "aaaa1111", Subject: "first alpha", Author: "alice"},
						{Hash: "bbbb2222", Subject: "second empty", Author: "bob"},
					},
				},
				branches: appport.GitBranchesResult{
					Branches: []appport.GitBranchInfo{
						{Name: "main", Current: true},
						{Name: "feat/two", Hash: "bbbb2222"},
					},
				},
			},
			commitFiles: map[string][]appport.GitCommitFileInfo{
				"aaaa1111": {{Path: "img.png", Status: "A"}},
				"bbbb2222": nil, // empty commit
			},
			commitDiffs: map[string]string{},
			prs: []appport.GitPRSummary{
				{Number: 10, Title: "List PR", State: "CLOSED", Author: "a"},
			},
		},
		prByNum: map[int]*appport.GitPRDetail{
			10:  {GitPRSummary: appport.GitPRSummary{Number: 10, Title: "List PR", State: "CLOSED", Author: "a"}},
			777: {GitPRSummary: appport.GitPRSummary{Number: 777, Title: "Offlist Open PR", State: "OPEN", Author: "z"}, URL: "https://ex/pr/777"},
		},
		prDiffEmpty:  true,
		commitBinary: map[string]bool{"aaaa1111:img.png": true},
	}

	m := review.New("rev-p2", 7, rport)
	m.SetGitPort(gport)
	ad := &paneAdapter{
		model: m,
		ctx:   pane.Context{PaneID: 2, PaneUID: "rev-p2", WorkspaceID: 7, Focused: true, Width: 120, Height: 26, Theme: theme.DarkTheme()},
	}
	th := runtime.NewTestHarness(ad, 120, 26)
	ctx := context.Background()
	th.DrainCmds(ctx)

	// 1. History tab: shows Merge-in-progress bar, binary diff notice, and refetches commit files on filter change.
	th.SendKey(tcell.KeyRune, '3', tcell.ModNone)
	th.DrainCmds(ctx)
	th.DrainCmds(ctx)
	histView := th.ViewText()
	if !strings.Contains(histView, "MERGE IN PROGRESS") {
		t.Fatalf("expected Merge in progress bar on History tab:\n%s", histView)
	}
	if !strings.Contains(histView, "Binary file diff") {
		t.Fatalf("expected binary diff notice for img.png:\n%s", histView)
	}

	// Filter to "second" -> refetches commit files for bbbb2222 and renders "(no file changes)" (not "Loading").
	th.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	for _, r := range "second" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	if !strings.Contains(th.ViewText(), "(no file changes)") {
		t.Fatalf("expected loaded empty commit to render '(no file changes)':\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	th.DrainCmds(ctx)

	// 2. PRs tab: CLOSED PR blocks Merge ('M'); '#' jump to off-list OPEN #777 lets 'M' and 'd' (empty diff) target #777!
	th.SendKey(tcell.KeyRune, '4', tcell.ModNone)
	th.DrainCmds(ctx)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'M', tcell.ModShift)
	if !strings.Contains(th.ViewText(), "only open PRs can be merged") {
		t.Fatalf("expected CLOSED PR merge guard warning:\n%s", th.ViewText())
	}

	// Jump via '#' to off-list #777.
	th.SendKey(tcell.KeyRune, '#', tcell.ModNone)
	for _, r := range "777" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)

	// Open diff ('d') on #777 -> targets #777 and enters empty diff notice cleanly.
	th.SendKey(tcell.KeyRune, 'd', tcell.ModNone)
	th.DrainCmds(ctx)
	if !strings.Contains(th.ViewText(), "No diff changes in this pull request") {
		t.Fatalf("expected empty PR diff notice after jump to #777:\n%s", th.ViewText())
	}
	// Esc closes diff mode back to PR detail.
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// Merge #777 -> targets #777 (not list PR #10) and re-views #777 on refresh.
	th.SendKey(tcell.KeyRune, 'M', tcell.ModShift)
	th.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	th.DrainCmds(ctx)
	th.DrainCmds(ctx)
	gport.mu.Lock()
	var merged777 bool
	for _, a := range gport.prActions {
		if a.Op == "merge" && a.Number == 777 {
			merged777 = true
		}
	}
	gport.mu.Unlock()
	if !merged777 {
		t.Fatalf("expected merge action on jumped PR #777, got %+v", gport.prActions)
	}
}
