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

type fakeGitAdvPort struct {
	*fakeGitPort
	syncReqs     []appport.GitSyncRequest
	hunkReqs     []appport.GitStageHunkRequest
	stashReqs    []appport.GitStashRequest
	stashes      []appport.GitStashEntry
	commitFiles  map[string][]appport.GitCommitFileInfo
	commitDiffs  map[string]string
	prs          []appport.GitPRSummary
	prDetail     *appport.GitPRDetail
	prActions    []appport.GitPRActionRequest
	issues       []appport.GitIssueSummary
	issueDetail  *appport.GitIssueDetail
	issueActions []appport.GitIssueActionRequest
}

func (f *fakeGitAdvPort) GitSync(_ context.Context, req appport.GitSyncRequest) (appport.GitActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.syncReqs = append(f.syncReqs, req)
	return appport.GitActionResult{OK: true, Op: req.Op, Message: req.Op + " ok"}, nil
}

func (f *fakeGitAdvPort) GitStageHunk(_ context.Context, req appport.GitStageHunkRequest) (appport.GitActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hunkReqs = append(f.hunkReqs, req)
	return appport.GitActionResult{OK: true, Op: "stage_hunk", Message: "hunk staged"}, nil
}

func (f *fakeGitAdvPort) GitListStashes(_ context.Context, _ appport.GitTargetRequest) (appport.GitStashListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return appport.GitStashListResult{Entries: f.stashes}, nil
}

func (f *fakeGitAdvPort) GitStashAction(_ context.Context, req appport.GitStashRequest) (appport.GitActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stashReqs = append(f.stashReqs, req)
	return appport.GitActionResult{OK: true, Op: req.Op, Message: "stash " + req.Op}, nil
}

func (f *fakeGitAdvPort) GitCommitFiles(_ context.Context, req appport.GitCommitFilesRequest) (appport.GitCommitFilesResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return appport.GitCommitFilesResult{Hash: req.Hash, Files: f.commitFiles[req.Hash]}, nil
}

func (f *fakeGitAdvPort) GitCommitFileDiff(_ context.Context, req appport.GitCommitFileDiffRequest) (appport.GitDiffResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return appport.GitDiffResult{Path: req.Path, Diff: f.commitDiffs[req.Hash+":"+req.Path]}, nil
}

func (f *fakeGitAdvPort) GitListPRs(_ context.Context, _ appport.GitPRListRequest) (appport.GitPRListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return appport.GitPRListResult{PRs: f.prs}, nil
}

func (f *fakeGitAdvPort) GitPRAction(_ context.Context, req appport.GitPRActionRequest) (appport.GitPRActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.prActions = append(f.prActions, req)
	res := appport.GitPRActionResult{OK: true, Op: req.Op, Message: "pr " + req.Op}
	if req.Op == "view" {
		res.PR = f.prDetail
		res.Message = ""
	}
	if req.Op == "diff" {
		res.Diff = "@@ -1,1 +1,2 @@\n package demo\n+var prDiff = true\n"
		res.Message = ""
	}
	return res, nil
}

func (f *fakeGitAdvPort) GitListIssues(_ context.Context, _ appport.GitIssueListRequest) (appport.GitIssueListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return appport.GitIssueListResult{Issues: f.issues}, nil
}

func (f *fakeGitAdvPort) GitIssueAction(_ context.Context, req appport.GitIssueActionRequest) (appport.GitIssueActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.issueActions = append(f.issueActions, req)
	res := appport.GitIssueActionResult{OK: true, Op: req.Op, Message: "issue " + req.Op}
	if req.Op == "view" {
		res.Issue = f.issueDetail
		res.Message = ""
	}
	return res, nil
}

func TestWaveD1GitAdvancedSyncHunkStashHistoryPRsAndIssues(t *testing.T) {
	rport := &fakeReviewPort{snapshot: sampleSnapshot()}
	gport := &fakeGitAdvPort{
		fakeGitPort: &fakeGitPort{
			status: appport.GitStatusResult{
				WorkspaceID:     7,
				Branch:          "feat/wave-d",
				Upstream:        "origin/feat/wave-d",
				MergeInProgress: true,
				Files: []appport.GitFileStatus{
					{Path: "app.go", Index: " ", Worktree: "M", Changed: true},
				},
			},
			diffs: map[string]string{
				"app.go": "@@ -1,2 +1,3 @@\n package app\n+var hunkChange = true\n",
			},
			log: appport.GitLogResult{
				WorkspaceID: 7,
				Commits: []appport.GitCommitSummary{
					{Hash: "11223344", Subject: "feat: wave d git", Author: "alice", Age: "1m ago"},
				},
			},
		},
		stashes: []appport.GitStashEntry{
			{Ref: "stash@{0}", Message: "WIP: wave d"},
		},
		commitFiles: map[string][]appport.GitCommitFileInfo{
			"11223344": {
				{Path: "app.go", Status: "M"},
				{Path: "util.go", Status: "A"},
			},
		},
		commitDiffs: map[string]string{
			"11223344:app.go":  "@@ -1,1 +1,2 @@\n package app\n+var inCommitApp = 1\n",
			"11223344:util.go": "@@ -0,0 +1,2 @@\n+package app\n+var inCommitUtil = 2\n",
		},
		prs: []appport.GitPRSummary{
			{Number: 42, Title: "Align TUI v2", State: "OPEN", Author: "alice", HeadRef: "feat/wave-d", BaseRef: "main"},
		},
		prDetail: &appport.GitPRDetail{
			GitPRSummary: appport.GitPRSummary{Number: 42, Title: "Align TUI v2", State: "OPEN", Author: "alice", HeadRef: "feat/wave-d", BaseRef: "main"},
			Body:         "Full Wave D parity",
			URL:          "https://example/pr/42",
		},
		issues: []appport.GitIssueSummary{
			{Number: 99, Title: "Add stash drawer", State: "OPEN", Author: "bob"},
		},
		issueDetail: &appport.GitIssueDetail{
			GitIssueSummary: appport.GitIssueSummary{Number: 99, Title: "Add stash drawer", State: "OPEN", Author: "bob"},
			Body:            "Need stash pop/apply/drop",
		},
	}

	m := review.New("rev-d1", 7, rport)
	m.SetGitPort(gport)
	ad := &paneAdapter{
		model: m,
		ctx: pane.Context{
			PaneID: 2, PaneUID: "rev-d1", WorkspaceID: 7, Title: "Diff",
			Focused: true, Width: 130, Height: 30, Theme: theme.DarkTheme(),
		},
	}
	th := runtime.NewTestHarness(ad, 130, 30)
	ctx := context.Background()
	th.DrainCmds(ctx)

	// Switch to Changes tab (2): test fetch (f), pull (F), push (P->y confirm), abort merge (A->y confirm), hunk stage (Tab->diff, S; h must not hijack).
	th.SendKey(tcell.KeyRune, '2', tcell.ModNone)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'f', tcell.ModNone)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'F', tcell.ModShift)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'P', tcell.ModShift)
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'A', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'S', tcell.ModShift)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'h', tcell.ModNone)
	th.DrainCmds(ctx)

	gport.mu.Lock()
	if len(gport.syncReqs) != 4 || gport.syncReqs[0].Op != "fetch" || gport.syncReqs[1].Op != "pull" || gport.syncReqs[2].Op != "push" || gport.syncReqs[3].Op != "abort_merge" {
		t.Fatalf("unexpected syncReqs: %+v", gport.syncReqs)
	}
	if len(gport.hunkReqs) != 1 || gport.hunkReqs[0].Path != "app.go" {
		t.Fatalf("expected single GitStageHunk via S in diff (h must not stage hunk), got %+v", gport.hunkReqs)
	}
	gport.mu.Unlock()

	// Jump to Stashes sub-tab ('t'), pop ('p' -> 'y' confirm).
	th.SendKey(tcell.KeyRune, 't', tcell.ModNone)
	th.DrainCmds(ctx)
	if !strings.Contains(th.ViewText(), "WIP: wave d") {
		t.Fatalf("expected stash entry rendered in Stashes sub-tab:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'p', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	th.DrainCmds(ctx)
	gport.mu.Lock()
	if len(gport.stashReqs) != 1 || gport.stashReqs[0].Op != "pop" || gport.stashReqs[0].Ref != "stash@{0}" {
		t.Fatalf("expected stash pop on stash@{0}, got %+v", gport.stashReqs)
	}
	gport.mu.Unlock()

	// Switch back to Commits sub-tab ('{') -> auto-loads commit detail & files; Tab to Files -> j selects util.go.
	th.SendKey(tcell.KeyRune, '3', tcell.ModNone)
	th.SendKey(tcell.KeyRune, '{', tcell.ModNone)
	th.SendKey(tcell.KeyRune, '{', tcell.ModNone)
	th.DrainCmds(ctx)
	th.DrainCmds(ctx)
	if !strings.Contains(th.ViewText(), "inCommitApp") {
		t.Fatalf("expected commit file diff for app.go:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	th.DrainCmds(ctx)
	if !strings.Contains(th.ViewText(), "inCommitUtil") {
		t.Fatalf("expected commit file diff for util.go:\n%s", th.ViewText())
	}

	// Switch to PRs tab (4): lists PRs, views detail, shows PR diff ('d'), merges via FormModal ('M' -> Ctrl+S).
	th.SendKey(tcell.KeyRune, '4', tcell.ModNone)
	th.DrainCmds(ctx)
	if !strings.Contains(th.ViewText(), "Align TUI v2") {
		t.Fatalf("expected PR #42 rendered:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'd', tcell.ModNone)
	th.DrainCmds(ctx)
	if !strings.Contains(th.ViewText(), "prDiff") {
		t.Fatalf("expected PR diff rendered:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'M', tcell.ModShift)
	th.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	th.DrainCmds(ctx)

	// Switch to Issues tab (5): lists & views issue #99, closes via confirm ('x' -> 'y').
	th.SendKey(tcell.KeyRune, '5', tcell.ModNone)
	th.DrainCmds(ctx)
	if !strings.Contains(th.ViewText(), "Add stash drawer") {
		t.Fatalf("expected Issue #99 rendered:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'x', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	th.DrainCmds(ctx)

	gport.mu.Lock()
	mergedPR := false
	for _, a := range gport.prActions {
		if a.Op == "merge" && a.Number == 42 && a.MergeMethod == "squash" {
			mergedPR = true
		}
	}
	closedIssue := false
	for _, a := range gport.issueActions {
		if a.Op == "close" && a.Number == 99 {
			closedIssue = true
		}
	}
	gport.mu.Unlock()
	if !mergedPR {
		t.Fatalf("expected PR #42 squash merge action, got %+v", gport.prActions)
	}
	if !closedIssue {
		t.Fatalf("expected Issue #99 close action, got %+v", gport.issueActions)
	}
}
