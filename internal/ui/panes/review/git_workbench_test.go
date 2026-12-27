package review_test

import (
	"context"
	"strings"
	"sync"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/review"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"
	"github.com/gdamore/tcell/v3"
)

type fakeGitPort struct {
	mu           sync.Mutex
	status       appport.GitStatusResult
	diffs        map[string]string
	log          appport.GitLogResult
	branches     appport.GitBranchesResult
	stageReqs    []appport.GitStageRequest
	commitReqs   []appport.GitCommitRequest
	branchReqs   []appport.GitBranchActionRequest
	diffRequests []appport.GitDiffRequest
}

func (f *fakeGitPort) GitStatus(_ context.Context, _ appport.GitTargetRequest) (appport.GitStatusResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.status, nil
}

func (f *fakeGitPort) GitDiff(_ context.Context, req appport.GitDiffRequest) (appport.GitDiffResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.diffRequests = append(f.diffRequests, req)
	key := req.Path
	if req.Staged {
		key = "staged:" + req.Path
	}
	diff := f.diffs[key]
	if diff == "" {
		diff = f.diffs[req.Path]
	}
	return appport.GitDiffResult{WorkspaceID: req.WorkspaceID, Path: req.Path, Staged: req.Staged, Diff: diff}, nil
}

func (f *fakeGitPort) GitStage(_ context.Context, req appport.GitStageRequest) (appport.GitActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.stageReqs = append(f.stageReqs, req)
	return appport.GitActionResult{OK: true, Op: req.Op, Message: req.Op}, nil
}

func (f *fakeGitPort) GitCommit(_ context.Context, req appport.GitCommitRequest) (appport.GitActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.commitReqs = append(f.commitReqs, req)
	return appport.GitActionResult{OK: true, Op: "commit", Message: "committed"}, nil
}

func (f *fakeGitPort) GitBranches(_ context.Context, _ appport.GitTargetRequest) (appport.GitBranchesResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.branches, nil
}

func (f *fakeGitPort) GitBranchAction(_ context.Context, req appport.GitBranchActionRequest) (appport.GitActionResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.branchReqs = append(f.branchReqs, req)
	return appport.GitActionResult{OK: true, Op: req.Op, Branch: req.Name}, nil
}

func (f *fakeGitPort) GitLog(_ context.Context, _ appport.GitLogRequest) (appport.GitLogResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.log, nil
}

func (f *fakeGitPort) ListWorktrees(context.Context, appport.GitTargetRequest) (appport.WorktreeListResult, error) {
	return appport.WorktreeListResult{}, nil
}
func (f *fakeGitPort) CreateWorktree(context.Context, appport.WorktreeCreateRequest) (appport.WorkspaceInfo, error) {
	return appport.WorkspaceInfo{}, nil
}
func (f *fakeGitPort) RemoveWorktree(context.Context, appport.WorktreeRemoveRequest) (appport.GitActionResult, error) {
	return appport.GitActionResult{OK: true}, nil
}

func newGitWorkbenchHarness(t *testing.T, rport *fakeReviewPort, gport *fakeGitPort) (*runtime.TestHarness, *review.Model) {
	t.Helper()
	m := review.New("rev-git", 7, rport)
	m.SetGitPort(gport)
	a := &paneAdapter{
		model: m,
		ctx: pane.Context{
			PaneID:      2,
			PaneUID:     "rev-git",
			WorkspaceID: 7,
			Title:       "Diff",
			Focused:     true,
			Width:       120,
			Height:      28,
			Theme:       theme.DarkTheme(),
		},
	}
	th := runtime.NewTestHarness(a, 120, 28)
	th.DrainCmds(context.Background())
	th.Draw()
	return th, m
}

func TestGitWorkbenchTabsStageCommitDiscardAndHistory(t *testing.T) {
	rport := &fakeReviewPort{snapshot: sampleSnapshot()}
	gport := &fakeGitPort{
		status: appport.GitStatusResult{
			WorkspaceID: 7,
			Branch:      "feat/parity",
			Ahead:       2,
			Behind:      1,
			Files: []appport.GitFileStatus{
				{Path: "main.go", Index: " ", Worktree: "M", Staged: false, Changed: true},
				{Path: "staged.go", Index: "M", Worktree: " ", Staged: true, Changed: false},
			},
		},
		diffs: map[string]string{
			"main.go":          "@@ -1,2 +1,3 @@\n package main\n+var workingChange = 1\n",
			"staged:staged.go": "@@ -1,2 +1,3 @@\n package main\n+var stagedChange = 2\n",
		},
		log: appport.GitLogResult{
			WorkspaceID: 7,
			Commits: []appport.GitCommitSummary{
				{Hash: "abc1234", Subject: "feat: align wave B", Author: "alice", Age: "2m ago"},
				{Hash: "def5678", Subject: "chore: init", Author: "bob", Age: "1h ago"},
			},
		},
		branches: appport.GitBranchesResult{
			WorkspaceID: 7,
			Branches: []appport.GitBranchInfo{
				{Name: "feat/parity", Hash: "abc1234", Current: true},
				{Name: "main", Hash: "def5678", Current: false},
			},
		},
	}

	th, _ := newGitWorkbenchHarness(t, rport, gport)
	ctx := context.Background()

	// Workbench tab strip should render when GitPort is attached.
	view := th.ViewText()
	for _, want := range []string{"Review", "Changes", "History"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected workbench tabs to include %q:\n%s", want, view)
		}
	}

	// Switch to Changes tab ('2') -> loads status + diff of main.go.
	th.SendKey(tcell.KeyRune, '2', tcell.ModNone)
	th.DrainCmds(ctx)
	th.DrainCmds(ctx)
	th.Draw()
	changesView := th.ViewText()
	for _, want := range []string{"main.go", "staged.go", "workingChange = 1"} {
		if !strings.Contains(changesView, want) {
			t.Fatalf("expected Changes view to contain %q:\n%s", want, changesView)
		}
	}

	// Stage selected unstaged file ('s').
	th.SendKey(tcell.KeyRune, 's', tcell.ModNone)
	th.DrainCmds(ctx)
	gport.mu.Lock()
	if len(gport.stageReqs) != 1 || gport.stageReqs[0].Op != "stage" || gport.stageReqs[0].Path != "main.go" {
		t.Fatalf("unexpected stage request after 's': %+v", gport.stageReqs)
	}
	gport.mu.Unlock()

	// Stage all ('S') and Unstage all ('U').
	th.SendKey(tcell.KeyRune, 'S', tcell.ModShift)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'U', tcell.ModShift)
	th.DrainCmds(ctx)
	gport.mu.Lock()
	if len(gport.stageReqs) < 3 || gport.stageReqs[1].Op != "stage_all" || gport.stageReqs[2].Op != "unstage_all" {
		t.Fatalf("unexpected stage-all / unstage-all requests: %+v", gport.stageReqs)
	}
	gport.mu.Unlock()

	// Select staged.go and toggle staged diff ('d').
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'd', tcell.ModNone)
	th.DrainCmds(ctx)
	th.Draw()
	if !strings.Contains(th.ViewText(), "stagedChange = 2") {
		t.Fatalf("expected staged diff to render after 'd':\n%s", th.ViewText())
	}

	// Discard on staged-only staged.go is blocked with a warning; switch back to unstaged main.go to discard ('x' -> 'y').
	th.SendKey(tcell.KeyRune, 'x', tcell.ModNone)
	th.Draw()
	if !strings.Contains(th.ViewText(), "only staged changes") {
		t.Fatalf("expected staged-only discard guard warning after 'x' on staged.go:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'k', tcell.ModNone)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'x', tcell.ModNone)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Discard") {
		t.Fatalf("expected discard confirm modal after 'x' on main.go:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	th.DrainCmds(ctx)
	gport.mu.Lock()
	lastStage := gport.stageReqs[len(gport.stageReqs)-1]
	gport.mu.Unlock()
	if lastStage.Op != "discard" {
		t.Fatalf("expected discard op after confirming 'x', got %+v", lastStage)
	}

	// Commit FormModal ('c' -> type message -> Ctrl+S).
	th.SendKey(tcell.KeyRune, 'c', tcell.ModNone)
	th.Draw()
	for _, r := range "feat: ship parity" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	th.DrainCmds(ctx)
	gport.mu.Lock()
	if len(gport.commitReqs) != 1 || gport.commitReqs[0].Message != "feat: ship parity" {
		t.Fatalf("expected commit request 'feat: ship parity', got %+v", gport.commitReqs)
	}
	gport.mu.Unlock()

	// Switch to History tab ('3') -> displays commits & auto-loaded commit detail; switch via '}' to Branches.
	th.SendKey(tcell.KeyRune, '3', tcell.ModNone)
	th.DrainCmds(ctx)
	th.Draw()
	histView := th.ViewText()
	for _, want := range []string{"abc1234", "align wave B", "Author:"} {
		if !strings.Contains(histView, want) {
			t.Fatalf("expected History Commits view to contain %q:\n%s", want, histView)
		}
	}

	// Switch to Branches sub-tab ('}'), select 'main' ('j'), press Enter -> confirm 'y' to switch branch.
	th.SendKey(tcell.KeyRune, '}', tcell.ModNone)
	th.Draw()
	branchesView := th.ViewText()
	for _, want := range []string{"feat/parity", "main"} {
		if !strings.Contains(branchesView, want) {
			t.Fatalf("expected History Branches view to contain %q:\n%s", want, branchesView)
		}
	}
	th.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Switch Branch?") {
		t.Fatalf("expected switch branch confirmation modal:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	th.DrainCmds(ctx)
	gport.mu.Lock()
	if len(gport.branchReqs) != 1 || gport.branchReqs[0].Op != "switch" || gport.branchReqs[0].Name != "main" {
		t.Fatalf("expected branch switch to 'main', got %+v", gport.branchReqs)
	}
	gport.mu.Unlock()
}
