package review_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/review"
	"dodo/internal/ui/render"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

type wave2bGitPort struct {
	*fakeGitAdvPort
	mergeErr      error
	prMergeErr    error
	prListQueries []appport.GitPRListRequest
	histLimitReqs []int
	statusCalls   int
}

func (g *wave2bGitPort) GitStatus(ctx context.Context, req appport.GitTargetRequest) (appport.GitStatusResult, error) {
	g.mu.Lock()
	g.statusCalls++
	g.mu.Unlock()
	return g.fakeGitAdvPort.GitStatus(ctx, req)
}

func (g *wave2bGitPort) GitLog(ctx context.Context, req appport.GitLogRequest) (appport.GitLogResult, error) {
	g.mu.Lock()
	g.histLimitReqs = append(g.histLimitReqs, req.Limit)
	g.mu.Unlock()
	return g.fakeGitAdvPort.GitLog(ctx, req)
}

func (g *wave2bGitPort) GitSync(ctx context.Context, req appport.GitSyncRequest) (appport.GitActionResult, error) {
	res, _ := g.fakeGitAdvPort.GitSync(ctx, req)
	g.mu.Lock()
	err := g.mergeErr
	g.mu.Unlock()
	if req.Op == "pull" && err != nil {
		return appport.GitActionResult{}, err
	}
	return res, nil
}

func (g *wave2bGitPort) GitListPRs(ctx context.Context, req appport.GitPRListRequest) (appport.GitPRListResult, error) {
	g.mu.Lock()
	g.prListQueries = append(g.prListQueries, req)
	g.mu.Unlock()
	return g.fakeGitAdvPort.GitListPRs(ctx, req)
}

func (g *wave2bGitPort) GitPRAction(ctx context.Context, req appport.GitPRActionRequest) (appport.GitPRActionResult, error) {
	res, err := g.fakeGitAdvPort.GitPRAction(ctx, req)
	if req.Op == "merge" && g.prMergeErr != nil {
		return appport.GitPRActionResult{}, g.prMergeErr
	}
	return res, err
}

func newWave2bHarness(t *testing.T, rport *fakeReviewPort, gport appport.GitPort) (*runtime.TestHarness, *review.Model) {
	t.Helper()
	m := review.New("rev-w2b", 7, rport)
	m.SetGitPort(gport)
	ad := &paneAdapter{
		model: m,
		ctx: pane.Context{
			PaneID:      2,
			PaneUID:     "rev-w2b",
			WorkspaceID: 7,
			Title:       "Diff",
			Focused:     true,
			Width:       130,
			Height:      30,
			Theme:       theme.DarkTheme(),
		},
	}
	th := runtime.NewTestHarness(ad, 130, 30)
	th.DrainCmds(context.Background())
	th.Draw()
	return th, m
}

func TestWave2BReviewCrossFileHunkStepQueueFilterAndReloadingIssues(t *testing.T) {
	snap := sampleSnapshot()
	snap.Issues = []appport.ReviewIssue{{Path: "broken.go", Reason: "read permission denied"}}
	rport := &fakeReviewPort{snapshot: snap}
	th, m, _ := newTestHarness(t, rport, 110, 22)
	ctx := context.Background()

	// SetDefaultViewMode respects force vs manualDiffMode.
	m.SetDefaultViewMode("split", false)
	if m.DiffMode() != kit.DiffModeSplit {
		t.Fatalf("expected split diff mode from default, got %v", m.DiffMode())
	}
	th.SendKey(tcell.KeyRune, 'v', tcell.ModNone) // user sets unified manually
	m.SetDefaultViewMode("split", false)          // non-forced must not override manual
	if m.DiffMode() != kit.DiffModeUnified {
		t.Fatalf("expected manual unified mode preserved on non-forced update")
	}
	m.SetDefaultViewMode("split", true) // forced overrides manual
	if m.DiffMode() != kit.DiffModeSplit {
		t.Fatalf("expected forced SetDefaultViewMode to apply split")
	}

	// Issues warning bar renders + 'g' retries LoadReviewFiles.
	if !strings.Contains(th.ViewText(), "broken.go") {
		t.Fatalf("expected ReviewSnapshot.Issues warning bar:\n%s", th.ViewText())
	}
	beforeCalls := rport.listCalls
	th.SendKey(tcell.KeyRune, 'g', tcell.ModNone)
	th.DrainCmds(ctx)
	if rport.listCalls != beforeCalls+1 {
		t.Fatalf("expected 'g' retry to trigger ListReviewFiles, got %d -> %d", beforeCalls, rport.listCalls)
	}

	// Cross-file hunk stepping: main.go has 2 hunks -> n -> n steps to util.go; N steps back to main.go.
	th.SendKey(tcell.KeyRune, 'n', tcell.ModNone) // hunk 1 of main.go
	if f, _ := m.SelectedFile(); f.RelPath != "main.go" || m.CurrentHunk() != 1 {
		t.Fatalf("expected main.go hunk 1, got %s hunk %d", f.RelPath, m.CurrentHunk())
	}
	th.SendKey(tcell.KeyRune, 'n', tcell.ModNone) // crosses boundary -> util.go hunk 0
	if f, _ := m.SelectedFile(); f.RelPath != "util.go" {
		t.Fatalf("expected cross-file 'n' to land on util.go, got %s", f.RelPath)
	}
	th.SendKey(tcell.KeyRune, 'N', tcell.ModShift) // crosses backward -> main.go
	if f, _ := m.SelectedFile(); f.RelPath != "main.go" {
		t.Fatalf("expected cross-file 'N' back to main.go, got %s", f.RelPath)
	}

	// Ctrl+F filters queue files; Esc clears.
	th.SendKey(tcell.KeyCtrlF, 0, tcell.ModCtrl)
	for _, r := range "bad" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if f, ok := m.SelectedFile(); !ok || f.RelPath != "bad.go" {
		t.Fatalf("expected Ctrl+F queue filter 'bad' to select bad.go, got %+v", f)
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if len(rport.snapshot.Files) != 3 {
		t.Fatalf("unexpected fixture len")
	}

	// Reloading snapshot guards against decisions.
	rport.mu.Lock()
	rport.snapshot.Reloading = true
	rport.mu.Unlock()
	th.SendKey(tcell.KeyCtrlR, 0, tcell.ModCtrl)
	th.DrainCmds(ctx)
	if !strings.Contains(th.ViewText(), "Reloading review baselines") {
		t.Fatalf("expected reloading message:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'a', tcell.ModNone)
	th.DrainCmds(ctx)
	if len(rport.fileDecs)+len(rport.hunkDecs) != 0 {
		t.Fatalf("expected Reloading guard to block decisions")
	}
}

func TestWave2BChangesBadgesStatsCommitExtendedAndToolbar(t *testing.T) {
	rport := &fakeReviewPort{snapshot: sampleSnapshot()}
	gport := &wave2bGitPort{
		fakeGitAdvPort: &fakeGitAdvPort{
			fakeGitPort: &fakeGitPort{
				status: appport.GitStatusResult{
					WorkspaceID:     7,
					Branch:          "main",
					Ahead:           2,
					Behind:          1,
					MergeInProgress: true,
					Files: []appport.GitFileStatus{
						{Path: "new.go", OldPath: "old.go", Index: "R", Worktree: " ", Staged: true, Added: 12, Removed: 3},
						{Path: "conf.go", Conflicted: true},
					},
				},
				diffs: map[string]string{
					"new.go": "@@ -1 +1 @@\n-old\n+new\n",
				},
			},
		},
		mergeErr: errors.New("conflict on pull"),
	}
	th, _ := newWave2bHarness(t, rport, gport)
	ctx := context.Background()

	th.SendKey(tcell.KeyRune, '2', tcell.ModNone)
	th.DrainCmds(ctx)
	th.DrainCmds(ctx)
	th.Draw()
	view := th.ViewText()
	for _, want := range []string{"MERGE IN PROGRESS", "Abort Merge", "old.go -> new.go", "+12", "-3", "U!", "R ", "Push↑2", "Pull↓1"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected Changes view to contain %q:\n%s", want, view)
		}
	}

	// Clicking Abort Merge opens ConfirmModal -> 'y' executes abort_merge.
	for _, ht := range th.HitMap().Targets() {
		if ht.Kind == render.HitButton && strings.HasSuffix(ht.ID, ":btn:git_abort_merge") {
			th.SendMouse(ht.Rect.X+1, ht.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
			break
		}
	}
	th.Draw()
	if !strings.Contains(th.ViewText(), "Abort Merge?") {
		t.Fatalf("expected Abort Merge confirm modal:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	th.DrainCmds(ctx)

	// Commit with summary + Enter-newline multiline extended description + staged count subtitle.
	th.SendKey(tcell.KeyRune, 'c', tcell.ModNone)
	th.Draw()
	if !strings.Contains(th.ViewText(), "1 staged file(s)") {
		t.Fatalf("expected commit modal to display staged count:\n%s", th.ViewText())
	}
	for _, r := range "feat: wave2b" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyTab, 0, tcell.ModNone) // description multiline
	for _, r := range "line1" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone) // inserts newline, does NOT submit
	for _, r := range "line2" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	th.DrainCmds(ctx)
	gport.mu.Lock()
	if len(gport.commitReqs) != 1 || gport.commitReqs[0].Message != "feat: wave2b\n\nline1\nline2" {
		t.Fatalf("unexpected extended commit message: %+v", gport.commitReqs)
	}
	beforeStatus := gport.statusCalls
	gport.mu.Unlock()

	// Pull error still refreshes status (checkout mutation safety).
	th.SendKey(tcell.KeyRune, 'P', tcell.ModShift)
	th.DrainCmds(ctx)
	gport.mu.Lock()
	afterStatus := gport.statusCalls
	gport.mu.Unlock()
	if afterStatus <= beforeStatus {
		t.Fatalf("expected pull error to auto-refresh status: before=%d after=%d", beforeStatus, afterStatus)
	}
}

func TestWave2BHistorySubTabsFilterBranchesTrackAndStashes(t *testing.T) {
	rport := &fakeReviewPort{snapshot: sampleSnapshot()}
	gport := &wave2bGitPort{
		fakeGitAdvPort: &fakeGitAdvPort{
			fakeGitPort: &fakeGitPort{
				status: appport.GitStatusResult{WorkspaceID: 7, Branch: "main"},
				log: appport.GitLogResult{
					Commits: []appport.GitCommitSummary{
						{Hash: "1111aaaa", Subject: "first commit", Author: "alice", Date: "2026-12-26", Age: "2m", Refs: "HEAD -> main"},
						{Hash: "2222bbbb", Subject: "second fix", Author: "bob", Age: "1h"},
					},
				},
				branches: appport.GitBranchesResult{
					Branches: []appport.GitBranchInfo{
						{Name: "main", Hash: "1111aaaa", Current: true},
						{Name: "feat/busy", Hash: "2222bbbb", Worktree: "/tmp/wt-busy"},
						{Name: "origin/feat/remote", Ref: "origin/feat/remote", Remote: true},
						{Name: "feat/mergeable", Hash: "2222bbbb"},
					},
				},
			},
			stashes: []appport.GitStashEntry{{Ref: "stash@{0}", Message: "wip stash"}},
			commitFiles: map[string][]appport.GitCommitFileInfo{
				"1111aaaa": {{Path: "c.go", Status: "M"}},
			},
			commitDiffs: map[string]string{"1111aaaa:c.go": "@@ -1 +1 @@\n-x\n+y\n"},
		},
	}
	th, _ := newWave2bHarness(t, rport, gport)
	ctx := context.Background()

	th.SendKey(tcell.KeyRune, '3', tcell.ModNone)
	th.DrainCmds(ctx)
	th.DrainCmds(ctx)
	view := th.ViewText()
	for _, want := range []string{"HEAD -> main", "Author: alice", "2026-12-26", "c.go"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected commit detail to contain %q:\n%s", want, view)
		}
	}

	// 'm' loads +50 commits.
	th.SendKey(tcell.KeyRune, 'm', tcell.ModNone)
	th.DrainCmds(ctx)
	gport.mu.Lock()
	if len(gport.histLimitReqs) < 2 || gport.histLimitReqs[len(gport.histLimitReqs)-1] != 100 {
		t.Fatalf("expected 'm' to bump commit limit to 100, got %+v", gport.histLimitReqs)
	}
	gport.mu.Unlock()

	// '/' filters history.
	th.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	for _, r := range "second" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if strings.Contains(th.ViewText(), "first commit") {
		t.Fatalf("expected filter 'second' to hide 'first commit':\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// Switch to Branches sub-tab ('}'): worktree branch blocks activation, remote opens Track form, 'm' opens merge confirm.
	th.SendKey(tcell.KeyRune, '}', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone) // feat/busy
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	if !strings.Contains(th.ViewText(), "/tmp/wt-busy") {
		t.Fatalf("expected worktree block warning:\n%s", th.ViewText())
	}

	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone) // origin/feat/remote
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Create Local Branch") {
		t.Fatalf("expected remote branch Track form:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	th.DrainCmds(ctx)
	gport.mu.Lock()
	if len(gport.branchReqs) != 1 || gport.branchReqs[0].Op != "create" || !gport.branchReqs[0].Track || gport.branchReqs[0].From != "origin/feat/remote" {
		t.Fatalf("expected remote track branch create req, got %+v", gport.branchReqs)
	}
	gport.mu.Unlock()

	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone) // feat/mergeable
	th.SendKey(tcell.KeyRune, 'm', tcell.ModNone)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Merge Branch?") {
		t.Fatalf("expected merge branch confirm modal:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	th.DrainCmds(ctx)
	gport.mu.Lock()
	if len(gport.syncReqs) == 0 || gport.syncReqs[0].Op != "merge" {
		t.Fatalf("expected branch merge sync req, got %+v", gport.syncReqs)
	}
	gport.mu.Unlock()

	// Switch to Stashes ('}'): 'd' opens Drop Stash confirm -> 'y'.
	th.SendKey(tcell.KeyRune, '}', tcell.ModNone)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'd', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	th.DrainCmds(ctx)
	gport.mu.Lock()
	if len(gport.stashReqs) != 1 || gport.stashReqs[0].Op != "drop" {
		t.Fatalf("expected stash drop req, got %+v", gport.stashReqs)
	}
	gport.mu.Unlock()
}

func TestWave2BPRsAndIssuesActionsAndGuards(t *testing.T) {
	rport := &fakeReviewPort{snapshot: sampleSnapshot()}
	gport := &wave2bGitPort{
		fakeGitAdvPort: &fakeGitAdvPort{
			fakeGitPort: &fakeGitPort{
				status: appport.GitStatusResult{WorkspaceID: 7, Branch: "feat/two"},
			},
			prs: []appport.GitPRSummary{
				{Number: 10, Title: "Other PR", State: "MERGED", Author: "a", HeadRef: "feat/other", BaseRef: "main"},
				{Number: 20, Title: "Current Branch PR", State: "OPEN", Author: "alice", HeadRef: "feat/two", BaseRef: "main"},
			},
			prDetail: &appport.GitPRDetail{
				GitPRSummary: appport.GitPRSummary{Number: 20, Title: "Current Branch PR", State: "OPEN", Author: "alice", HeadRef: "feat/two", BaseRef: "main"},
				URL:          "https://ex/pr/20",
				Checks:       []appport.GitPRCheck{{Name: "ci/test", State: "pass"}},
				Reviews:      []appport.GitPRReview{{Author: "bob", State: "APPROVED"}},
				CommentList:  []appport.GitPRComment{{Author: "carol", Body: "LGTM"}},
				Files:        []appport.GitPRFile{{Path: "one.go", Additions: 2}, {Path: "two.go", Additions: 3}},
			},
			issues: []appport.GitIssueSummary{
				{Number: 55, Title: "Track labels", State: "OPEN", Author: "alice"},
			},
			issueDetail: &appport.GitIssueDetail{
				GitIssueSummary: appport.GitIssueSummary{Number: 55, Title: "Track labels", State: "OPEN", Author: "alice", Labels: []string{"bug"}},
				URL:             "https://ex/issues/55",
				CommentList:     []appport.GitIssueComment{{Author: "bob", Body: "repro confirmed"}},
			},
		},
	}

	var sentAgent, copied string
	m := review.New("rev-w2b", 7, rport)
	m.SetGitPort(gport)
	ad := &paneAdapter{
		model: m,
		ctx: pane.Context{
			PaneID: 3, PaneUID: "rev-w2b", WorkspaceID: 7, Title: "Diff",
			Focused: true, Width: 130, Height: 30, Theme: theme.DarkTheme(),
			SendToAgent: func(s string) { sentAgent = s },
			CopyText:    func(s string) { copied = s },
		},
	}
	th := runtime.NewTestHarness(ad, 130, 30)
	ctx := context.Background()
	th.DrainCmds(ctx)

	// Switch to PRs ('4') -> auto-selects PR #20 (matches branch feat/two with ·br), renders Checks/Reviews/Comments.
	th.SendKey(tcell.KeyRune, '4', tcell.ModNone)
	th.DrainCmds(ctx)
	th.DrainCmds(ctx)
	prView := th.ViewText()
	for _, want := range []string{"·br", "ci/test", "APPROVED", "LGTM"} {
		if !strings.Contains(prView, want) {
			t.Fatalf("expected PR view to contain %q:\n%s", want, prView)
		}
	}

	// Copy URL ('y') and SendToAgent ('A').
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'A', tcell.ModShift)
	if copied != "https://ex/pr/20" || !strings.Contains(sentAgent, "PR #20") {
		t.Fatalf("expected copy/send-to-agent, copied=%q sentAgent=%q", copied, sentAgent)
	}

	// Remote search ('/') and '#' number jump and 'm' +30 pagination.
	th.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	for _, r := range "bugfix" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, '#', tcell.ModNone)
	for _, r := range "20" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'm', tcell.ModNone)
	th.DrainCmds(ctx)
	gport.mu.Lock()
	if len(gport.prListQueries) < 3 || gport.prListQueries[1].Search != "bugfix" || gport.prListQueries[len(gport.prListQueries)-1].Limit != 60 {
		t.Fatalf("unexpected PR search/pagination requests: %+v", gport.prListQueries)
	}
	gport.mu.Unlock()

	// MERGED PR cannot be closed/reopened ('k' selects PR #10 MERGED -> 'x' warns).
	th.SendKey(tcell.KeyRune, 'k', tcell.ModNone)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'x', tcell.ModNone)
	if !strings.Contains(th.ViewText(), "already merged") {
		t.Fatalf("expected MERGED PR close guard warning:\n%s", th.ViewText())
	}

	// Select PR #20 -> Checkout confirm ('C' -> 'y') + Review approve with empty body ('r' -> 'l' to approve -> Ctrl+S).
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'C', tcell.ModShift)
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'r', tcell.ModNone)
	th.SendKey(tcell.KeyRight, 0, tcell.ModNone) // action = approve
	th.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	th.DrainCmds(ctx)

	// Merge PR modal with DeleteBranch toggle ('M' -> Down -> Space -> Ctrl+S).
	th.SendKey(tcell.KeyRune, 'M', tcell.ModShift)
	th.SendKey(tcell.KeyDown, 0, tcell.ModNone)
	th.SendKey(tcell.KeyRune, ' ', tcell.ModNone)
	th.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	th.DrainCmds(ctx)

	gport.mu.Lock()
	var sawCheckout, sawApprove, sawDeleteMerge bool
	for _, a := range gport.prActions {
		if a.Op == "checkout" && a.Number == 20 {
			sawCheckout = true
		}
		if a.Op == "review" && a.ReviewAction == "approve" && a.Body == "" {
			sawApprove = true
		}
		if a.Op == "merge" && a.DeleteBranch {
			sawDeleteMerge = true
		}
	}
	gport.mu.Unlock()
	if !sawCheckout || !sawApprove || !sawDeleteMerge {
		t.Fatalf("expected checkout=%v approveEmpty=%v deleteMerge=%v, got %+v", sawCheckout, sawApprove, sawDeleteMerge, gport.prActions)
	}

	// Issues tab ('5'): create with labels + view comments + SendToAgent/CopyURL.
	th.SendKey(tcell.KeyRune, '5', tcell.ModNone)
	th.DrainCmds(ctx)
	th.DrainCmds(ctx)
	if !strings.Contains(th.ViewText(), "repro confirmed") {
		t.Fatalf("expected issue comments markdown:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'n', tcell.ModNone)
	for _, r := range "New Bug" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	for _, r := range "bug, ui" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	th.DrainCmds(ctx)
	gport.mu.Lock()
	var createdWithLabels bool
	for _, a := range gport.issueActions {
		if a.Op == "create" && a.Title == "New Bug" && len(a.Labels) == 2 && a.Labels[0] == "bug" && a.Labels[1] == "ui" {
			createdWithLabels = true
		}
	}
	gport.mu.Unlock()
	if !createdWithLabels {
		t.Fatalf("expected issue create with labels [bug ui], got %+v", gport.issueActions)
	}
}
