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

func TestWave0NarrowQueueToggleAndChangesDiffView(t *testing.T) {
	ctx := context.Background()
	rport := &fakeReviewPort{
		snapshot: appport.ReviewSnapshot{
			WorkspaceID: 7,
			Files: []appport.ReviewFileSummary{
				{Path: "a.go", RelPath: "a.go", Diff: "@@ -1 +1 @@\n-old\n+new\n"},
				{Path: "b.go", RelPath: "b.go", Diff: "@@ -1 +1 @@\n-x\n+y\n"},
			},
		},
	}
	gport := &wave0GitPort{
		status: appport.GitStatusResult{
			WorkspaceID: 7,
			Branch:      "main",
			Files:       []appport.GitFileStatus{{Path: "main.go", Worktree: "M", Changed: true}},
		},
		diffs: map[string]string{
			"main.go": "@@ -1 +1 @@\n-oldMain\n+newMain\n",
		},
	}
	m := review.New("rev-w0", 7, rport)
	m.SetGitPort(gport)
	ad := &paneAdapter{
		model: m,
		ctx: pane.Context{
			PaneID: 1, PaneUID: "rev-w0", WorkspaceID: 7, Title: "Review",
			Focused: true, Width: 32, Height: 20, Theme: theme.DarkTheme(),
		},
	}

	// 1. Narrow Review pane (W=32 < 44): pressing 'b' explicitly shows queue.
	th := runtime.NewTestHarness(ad, 32, 20)
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'b', tcell.ModNone)
	th.Draw()
	if !strings.Contains(th.ViewText(), "b.go") {
		t.Fatalf("expected 'b' toggle to show review queue even when width < 44:\n%s", th.ViewText())
	}

	// 2. Narrow Changes pane (W=50 < 64): switches from list -> Diff (Enter/Tab) -> list (Esc).
	ad.ctx.Width = 50
	th.Resize(50, 20)
	th.SendKey(tcell.KeyRune, '2', tcell.ModNone)
	th.DrainCmds(ctx)
	th.Draw()
	if !strings.Contains(th.ViewText(), "main.go") {
		t.Fatalf("expected narrow Changes list to show main.go:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	th.Draw()
	if !strings.Contains(th.ViewText(), "newMain") {
		t.Fatalf("expected Enter in narrow Changes list to open Diff view:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Changes (1)") {
		t.Fatalf("expected Esc from narrow Changes Diff to return to file list:\n%s", th.ViewText())
	}
}

type wave0GitPort struct {
	appport.GitPort
	status appport.GitStatusResult
	diffs  map[string]string
}

func (w *wave0GitPort) GitStatus(context.Context, appport.GitTargetRequest) (appport.GitStatusResult, error) {
	return w.status, nil
}
func (w *wave0GitPort) GitDiff(_ context.Context, req appport.GitDiffRequest) (appport.GitDiffResult, error) {
	return appport.GitDiffResult{Path: req.Path, Diff: w.diffs[req.Path]}, nil
}
func (w *wave0GitPort) GitLog(context.Context, appport.GitLogRequest) (appport.GitLogResult, error) {
	return appport.GitLogResult{}, nil
}
func (w *wave0GitPort) GitBranches(context.Context, appport.GitTargetRequest) (appport.GitBranchesResult, error) {
	return appport.GitBranchesResult{}, nil
}
