package clientapp

import (
	"context"
	"strings"
	"testing"

	"dodo/internal/appport"
	"github.com/gdamore/tcell/v3"
)

// ============================================================================
// 1. filesView isolated test (depends ONLY on appport.FilesPort)
// ============================================================================

type narrowFilesFake struct {
	expandedSeen [][]string
	filterSeen   []string
	previewPaths []string
	searchQuery  string
}

var _ appport.FilesPort = (*narrowFilesFake)(nil)

func (f *narrowFilesFake) ListFilesTree(_ context.Context, req appport.FilesTreeRequest) (appport.FilesTreeResult, error) {
	f.expandedSeen = append(f.expandedSeen, append([]string(nil), req.Expanded...))
	f.filterSeen = append(f.filterSeen, req.Filter)
	entries := []appport.FilesTreeEntry{
		{Path: "/ws/pkg", RelPath: "pkg", Name: "pkg", Depth: 0, Dir: true, Expanded: len(req.Expanded) > 0},
	}
	if len(req.Expanded) > 0 {
		entries = append(entries, appport.FilesTreeEntry{Path: "/ws/pkg/main.go", RelPath: "pkg/main.go", Name: "main.go", Depth: 1})
	}
	entries = append(entries, appport.FilesTreeEntry{Path: "/ws/README.md", RelPath: "README.md", Name: "README.md", Depth: 0})
	return appport.FilesTreeResult{WorkspaceID: req.WorkspaceID, Root: "/ws", Entries: entries}, nil
}

func (f *narrowFilesFake) ReadFilePreview(_ context.Context, req appport.FilePreviewRequest) (appport.FilePreviewResult, error) {
	f.previewPaths = append(f.previewPaths, req.Path)
	return appport.FilePreviewResult{
		WorkspaceID: req.WorkspaceID,
		RelPath:     req.Path,
		StartLine:   1,
		TotalLines:  3,
		Language:    "go",
		Lines:       []string{"package pkg", "// isolated needle", "func Run() {}"},
	}, nil
}

func (f *narrowFilesFake) SearchFiles(_ context.Context, req appport.FileSearchRequest) (appport.FileSearchResult, error) {
	f.searchQuery = req.Query
	return appport.FileSearchResult{
		WorkspaceID: req.WorkspaceID,
		Query:       req.Query,
		Hits:        []appport.FileSearchHit{{RelPath: "pkg/main.go", Line: 2, Text: "// isolated needle"}},
	}, nil
}

func TestFilesViewIsolatedNarrowPort(t *testing.T) {
	ctx := context.Background()
	fake := &narrowFilesFake{}
	var prompts []string
	var notices []string
	v := newFilesView(fake, viewCallbacks{
		setNotice:  func(s string) { notices = append(notices, s) },
		openPrompt: func(action, _ string, _ promptBinding) { prompts = append(prompts, action) },
	})

	if err := v.Refresh(ctx, 1); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if !v.HandleKey(ctx, 1, "o") {
		t.Fatal("expected 'o' to expand selected directory")
	}
	v.MoveSelection(ctx, 1, 1)
	tree, prev, _ := v.State()
	if len(tree.Entries) != 3 || prev.RelPath != "pkg/main.go" {
		t.Fatalf("unexpected files state: entries=%d prev=%q", len(tree.Entries), prev.RelPath)
	}

	scr := newMockScreen(t, 90, 14)
	v.Draw(scr, Rect{X: 0, Y: 0, W: 90, H: 14}, DarkTheme())
	scr.Show()
	dump := screenDump(scr)
	if !strings.Contains(dump, "pkg/main.go") || !strings.Contains(dump, "// isolated needle") {
		t.Fatalf("filesView render missing tree or preview:\n%s", dump)
	}

	if !v.HandleKey(ctx, 1, "f") || !v.HandleKey(ctx, 1, "s") {
		t.Fatal("expected 'f' and 's' to open filter/search prompts")
	}
	if len(prompts) != 2 || prompts[0] != "files_filter" || prompts[1] != "files_search" {
		t.Fatalf("unexpected prompt actions: %v", prompts)
	}

	if err := v.Search(ctx, 1, "needle"); err != nil {
		t.Fatalf("Search: %v", err)
	}
	scr.Clear()
	v.Draw(scr, Rect{X: 0, Y: 0, W: 90, H: 14}, DarkTheme())
	scr.Show()
	if !strings.Contains(screenDump(scr), `File Search "needle"`) {
		t.Fatalf("expected search header rendered:\n%s", screenDump(scr))
	}

	if !v.HandleKey(ctx, 1, "c") {
		t.Fatal("expected 'c' to clear search/filter")
	}
	if len(notices) < 2 {
		t.Fatalf("expected search and clear notices, got %v", notices)
	}
}

// ============================================================================
// 2. gitView isolated test (depends ONLY on appport.GitPort + WorkspaceQueryPort)
// ============================================================================

type narrowQueriesFake struct {
	listCalls int
}

var _ appport.WorkspaceQueryPort = (*narrowQueriesFake)(nil)

func (q *narrowQueriesFake) ListWorkspaces(context.Context) (appport.WorkspaceSnapshot, error) {
	q.listCalls++
	return appport.WorkspaceSnapshot{
		ActiveWorkspaceID: 7,
		Workspaces:        []appport.WorkspaceInfo{{ID: 7, Ref: "w7", Title: "isolated-ws", Branch: "main"}},
	}, nil
}

type narrowGitFake struct {
	statusWSIDs []int
	stageOps    []appport.GitStageRequest
	commits     []appport.GitCommitRequest
	branchOps   []appport.GitBranchActionRequest
	removedWT   []appport.WorktreeRemoveRequest
}

var _ appport.GitPort = (*narrowGitFake)(nil)

func (g *narrowGitFake) GitStatus(_ context.Context, req appport.GitTargetRequest) (appport.GitStatusResult, error) {
	g.statusWSIDs = append(g.statusWSIDs, req.WorkspaceID)
	return appport.GitStatusResult{
		WorkspaceID: req.WorkspaceID,
		Branch:      "main",
		Ahead:       2,
		Files:       []appport.GitFileStatus{{Path: "api.go", Changed: true}},
	}, nil
}

func (g *narrowGitFake) GitDiff(_ context.Context, req appport.GitDiffRequest) (appport.GitDiffResult, error) {
	return appport.GitDiffResult{WorkspaceID: req.WorkspaceID, Path: req.Path, Diff: "@@ -1 +1 @@\n-oldLine\n+newLine"}, nil
}

func (g *narrowGitFake) GitStage(_ context.Context, req appport.GitStageRequest) (appport.GitActionResult, error) {
	g.stageOps = append(g.stageOps, req)
	return appport.GitActionResult{OK: true, Op: req.Op, Message: "staged:" + req.Op}, nil
}

func (g *narrowGitFake) GitCommit(_ context.Context, req appport.GitCommitRequest) (appport.GitActionResult, error) {
	g.commits = append(g.commits, req)
	return appport.GitActionResult{OK: true, Op: "commit", Message: "committed"}, nil
}

func (g *narrowGitFake) GitBranches(_ context.Context, req appport.GitTargetRequest) (appport.GitBranchesResult, error) {
	return appport.GitBranchesResult{
		WorkspaceID: req.WorkspaceID,
		Branches: []appport.GitBranchInfo{
			{Name: "main", Current: true, Hash: "1111111", Subject: "root"},
			{Name: "feat/narrow", Hash: "2222222", Subject: "modular"},
		},
	}, nil
}

func (g *narrowGitFake) GitBranchAction(_ context.Context, req appport.GitBranchActionRequest) (appport.GitActionResult, error) {
	g.branchOps = append(g.branchOps, req)
	return appport.GitActionResult{OK: true, Op: req.Op, Branch: req.Name, Message: "branch:" + req.Op}, nil
}

func (g *narrowGitFake) GitLog(_ context.Context, req appport.GitLogRequest) (appport.GitLogResult, error) {
	return appport.GitLogResult{
		WorkspaceID: req.WorkspaceID,
		Commits:     []appport.GitCommitSummary{{Hash: "2222222", Author: "dev", Age: "2m", Subject: "modularize"}},
	}, nil
}

func (g *narrowGitFake) ListWorktrees(context.Context, appport.GitTargetRequest) (appport.WorktreeListResult, error) {
	return appport.WorktreeListResult{
		Worktrees: []appport.WorktreeInfo{
			{Path: "/repo", Branch: "main", IsMain: true, WorkspaceID: 7, WorkspaceRef: "w7"},
			{Path: "/repo/.wt/feat", Branch: "feat/narrow", WorkspaceID: 8, WorkspaceRef: "w8"},
		},
	}, nil
}

func (g *narrowGitFake) CreateWorktree(_ context.Context, req appport.WorktreeCreateRequest) (appport.WorkspaceInfo, error) {
	return appport.WorkspaceInfo{ID: 9, Ref: "w9", Title: req.Name, IsWorktree: true}, nil
}

func (g *narrowGitFake) RemoveWorktree(_ context.Context, req appport.WorktreeRemoveRequest) (appport.GitActionResult, error) {
	g.removedWT = append(g.removedWT, req)
	return appport.GitActionResult{OK: true, Message: "removed"}, nil
}

func TestGitViewIsolatedNarrowPort(t *testing.T) {
	ctx := context.Background()
	gitFake := &narrowGitFake{}
	qFake := &narrowQueriesFake{}
	var prompts []string
	v := newGitView(gitFake, qFake, viewCallbacks{
		openPrompt: func(action, _ string, _ promptBinding) { prompts = append(prompts, action) },
	}, nil)

	// wsID == 0 resolves active workspace ID (7) via WorkspaceQueryPort.
	if err := v.Refresh(ctx, 0); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if qFake.listCalls != 1 || len(gitFake.statusWSIDs) == 0 || gitFake.statusWSIDs[0] != 7 {
		t.Fatalf("expected WorkspaceQueryPort resolution to wsID=7, calls=%d ids=%v", qFake.listCalls, gitFake.statusWSIDs)
	}

	scr := newMockScreen(t, 100, 14)
	v.Draw(scr, Rect{X: 0, Y: 0, W: 100, H: 14}, DarkTheme())
	scr.Show()
	if dump := screenDump(scr); !strings.Contains(dump, "api.go") || !strings.Contains(dump, "+newLine") {
		t.Fatalf("gitView status render missing file or diff:\n%s", dump)
	}

	// Stage, StageAll, UnstageAll, Commit prompt.
	if !v.HandleKey(ctx, 7, "s") || !v.HandleKey(ctx, 7, "S") || !v.HandleKey(ctx, 7, "U") || !v.HandleKey(ctx, 7, "c") {
		t.Fatal("expected status keys s/S/U/c handled")
	}
	if len(gitFake.stageOps) != 3 || gitFake.stageOps[0].Op != "stage" || gitFake.stageOps[1].Op != "stage_all" || gitFake.stageOps[2].Op != "unstage_all" {
		t.Fatalf("unexpected stage ops: %+v", gitFake.stageOps)
	}

	// Cycle to Branches -> select feat/narrow -> Enter switches branch.
	v.CycleTab(ctx, 7)
	v.MoveSelection(ctx, 7, 1)
	v.HandleEnter(ctx, 7)
	if len(gitFake.branchOps) != 1 || gitFake.branchOps[0].Op != "switch" || gitFake.branchOps[0].Name != "feat/narrow" {
		t.Fatalf("expected branch switch to feat/narrow, got %+v", gitFake.branchOps)
	}

	// Switch to Log & Worktrees tabs and render.
	v.HandleKey(ctx, 7, "l")
	scr.Clear()
	v.Draw(scr, Rect{X: 0, Y: 0, W: 100, H: 14}, DarkTheme())
	scr.Show()
	if !strings.Contains(screenDump(scr), "modularize") {
		t.Fatalf("gitView log render missing commit:\n%s", screenDump(scr))
	}

	v.HandleKey(ctx, 7, "w")
	v.MoveSelection(ctx, 7, 1)
	v.HandleKey(ctx, 7, "D")
	if len(gitFake.removedWT) != 1 || gitFake.removedWT[0].Target != "w8" {
		t.Fatalf("expected worktree w8 removed, got %+v", gitFake.removedWT)
	}
	if len(prompts) == 0 || prompts[0] != "git_commit" {
		t.Fatalf("expected git_commit prompt, got %v", prompts)
	}
}

// ============================================================================
// 3. settingsView isolated test (depends ONLY on appport.ConfigPort)
// ============================================================================

type narrowConfigFake struct {
	snap    appport.ConfigSnapshot
	reloads int
}

var _ appport.ConfigPort = (*narrowConfigFake)(nil)

func (c *narrowConfigFake) GetConfig(context.Context) (appport.ConfigSnapshot, error) {
	return c.snap, nil
}

func (c *narrowConfigFake) UpdateConfig(_ context.Context, req appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error) {
	if req.ThemeMode != nil {
		c.snap.ThemeMode = *req.ThemeMode
	}
	if req.DefaultProvider != nil {
		c.snap.DefaultProvider = *req.DefaultProvider
	}
	if req.DefaultModel != nil {
		c.snap.DefaultModel = *req.DefaultModel
	}
	if req.TerminalScrollback != nil {
		c.snap.TerminalScrollback = *req.TerminalScrollback
	}
	return c.snap, nil
}

func (c *narrowConfigFake) ReloadConfig(context.Context) (appport.ConfigSnapshot, error) {
	c.reloads++
	return c.snap, nil
}

func TestSettingsViewIsolatedNarrowPort(t *testing.T) {
	ctx := context.Background()
	fake := &narrowConfigFake{
		snap: appport.ConfigSnapshot{
			ConfigPath:      "/tmp/dodo.json",
			ThemeName:       "dodo",
			ThemeMode:       "dark",
			DefaultProvider: "openai",
			DefaultModel:    "gpt-5",
			Providers:       []appport.ProviderSummary{{ID: "openai", Kind: "openai-responses", HasAPIKey: true, ModelCount: 2}},
			Models: []appport.ModelSummary{
				{ProviderID: "openai", ModelID: "gpt-5", IsDefault: true, ContextWindow: 128000},
				{ProviderID: "openai", ModelID: "gpt-5-mini", ContextWindow: 128000},
			},
		},
	}
	var gotTheme ThemeName
	var gotModel string
	var gotErr error
	v := newSettingsView(
		fake,
		viewCallbacks{setError: func(e error) { gotErr = e }},
		func(tn ThemeName) { gotTheme = tn },
		func(_ context.Context, prov, mod string) { gotModel = prov + "/" + mod },
	)

	if err := v.Refresh(ctx); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	// Row 1 is Theme Mode ("dark" -> "light").
	v.MoveSelection(1)
	if !v.HandleKey(ctx, " ") {
		t.Fatal("expected space to cycle Theme Mode")
	}
	if gotTheme != ThemeLight || v.Snapshot().ThemeMode != "light" {
		t.Fatalf("expected ThemeLight callback and light mode, got theme=%q snap=%q", gotTheme, v.Snapshot().ThemeMode)
	}

	// Switch to Models section ('m'), pick second model, activate.
	v.HandleKey(ctx, "m")
	v.MoveSelection(1)
	if err := v.ActivateSelected(ctx); err != nil {
		t.Fatalf("ActivateSelected model: %v", err)
	}
	if gotModel != "openai/gpt-5-mini" || v.Snapshot().DefaultModel != "gpt-5-mini" {
		t.Fatalf("expected openai/gpt-5-mini selected, got cb=%q snap=%q", gotModel, v.Snapshot().DefaultModel)
	}

	scr := newMockScreen(t, 100, 14)
	v.Draw(scr, Rect{X: 0, Y: 0, W: 100, H: 14}, LightTheme())
	scr.Show()
	if dump := screenDump(scr); !strings.Contains(dump, "Settings [Models]") || !strings.Contains(dump, "gpt-5-mini") || !strings.Contains(dump, "Providers (1)") {
		t.Fatalf("settingsView render missing expected content:\n%s", dump)
	}

	// Reload and invalid scrollback validation.
	v.HandleKey(ctx, "r")
	if fake.reloads != 1 {
		t.Fatalf("expected 1 reload, got %d", fake.reloads)
	}
	if !v.ApplyPrompt(ctx, "settings_scrollback", "bad") || !appport.IsCode(gotErr, appport.CodeInvalidArgument) {
		t.Fatalf("expected CodeInvalidArgument for non-integer scrollback, got err=%v", gotErr)
	}
	if !v.ApplyPrompt(ctx, "settings_scrollback", "8000") || v.Snapshot().TerminalScrollback != 8000 {
		t.Fatalf("expected scrollback 8000, got %d", v.Snapshot().TerminalScrollback)
	}
}

// ============================================================================
// 4. reviewView isolated test (depends ONLY on appport.ReviewPort)
// ============================================================================

type narrowReviewFake struct {
	files        []appport.ReviewFileSummary
	staleOnFile  bool
	hunkDecs     []appport.ReviewHunkDecision
	expandCalled int
}

var _ appport.ReviewPort = (*narrowReviewFake)(nil)

func (r *narrowReviewFake) ListReviewFiles(_ context.Context, wsID int) (appport.ReviewSnapshot, error) {
	return appport.ReviewSnapshot{WorkspaceID: wsID, StateGen: 1, Files: append([]appport.ReviewFileSummary(nil), r.files...)}, nil
}

func (r *narrowReviewFake) DecideReviewFile(_ context.Context, dec appport.ReviewDecision) (appport.ReviewDecisionResult, error) {
	if r.staleOnFile {
		r.staleOnFile = false
		return appport.ReviewDecisionResult{}, appport.NewError(appport.CodeStalePrecondition, "changed on disk")
	}
	return appport.ReviewDecisionResult{Applied: true, Path: dec.Path, Action: dec.Action}, nil
}

func (r *narrowReviewFake) ExpandReviewContext(_ context.Context, req appport.ReviewContextRequest) (appport.ReviewHunkContext, error) {
	r.expandCalled++
	return appport.ReviewHunkContext{
		WorkspaceID:    req.WorkspaceID,
		Path:           req.Path,
		HunkIndex:      req.HunkIndex,
		Direction:      req.Direction,
		Above:          []appport.ReviewDiffLine{{Kind: "context", OldLine: 9, NewLine: 9, Text: "expanded-above-ctx"}},
		RemainingAbove: 0,
	}, nil
}

func (r *narrowReviewFake) DecideReviewHunk(_ context.Context, dec appport.ReviewHunkDecision) (appport.ReviewDecisionResult, error) {
	r.hunkDecs = append(r.hunkDecs, dec)
	if len(r.files) > 0 && len(r.files[0].Hunks) > 1 {
		r.files[0].Hunks = r.files[0].Hunks[:1]
	}
	return appport.ReviewDecisionResult{Applied: true, Path: dec.Path, Action: dec.Action}, nil
}

func TestReviewViewIsolatedNarrowPort(t *testing.T) {
	ctx := context.Background()
	fake := &narrowReviewFake{
		staleOnFile: true,
		files: []appport.ReviewFileSummary{{
			Path: "/repo/svc.go", RelPath: "svc.go", Status: "pending", Added: 2, Removed: 1, Revision: 3, ContentHash: "sha-3",
			Hunks: []appport.ReviewHunk{
				{Index: 0, Header: "@@ -1,2 +1,3 @@", Added: 1, ContextAbove: 2, Lines: []appport.ReviewDiffLine{{Kind: "add", NewLine: 2, Text: "addedAlpha"}}},
				{Index: 1, Header: "@@ -10,2 +11,3 @@", Added: 1, ContextAbove: 2, Lines: []appport.ReviewDiffLine{{Kind: "add", NewLine: 12, Text: "addedBeta"}}},
			},
		}},
	}
	var lastNotice string
	v := newReviewView(fake, viewCallbacks{
		setPersistentNotice: func(s string) { lastNotice = s },
	}, nil)

	if err := v.Refresh(ctx, 1, 0); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	if !v.HandleKey(ctx, 1, "n") {
		t.Fatal("expected 'n' to advance hunk")
	}
	if _, h := v.Selection(); h != 1 {
		t.Fatalf("expected hunk 1 selected, got %d", h)
	}
	if !v.HandleKey(ctx, 1, "e") || fake.expandCalled != 1 {
		t.Fatalf("expected 'e' to expand hunk context, expandCalled=%d", fake.expandCalled)
	}

	scr := newMockScreen(t, 100, 14)
	v.Draw(scr, Rect{X: 0, Y: 0, W: 100, H: 14}, DarkTheme(), SearchViewOverlay{})
	scr.Show()
	if dump := screenDump(scr); !strings.Contains(dump, "expanded-above-ctx") || !strings.Contains(dump, "addedBeta") {
		t.Fatalf("reviewView render missing expanded context or hunk line:\n%s", dump)
	}

	// Search match & clipboard copy work completely standalone.
	if matches := v.CollectSearchMatches("addedbeta"); len(matches) != 1 {
		t.Fatalf("expected 1 search match for addedBeta, got %+v", matches)
	}
	if txt, _ := v.ExtractCopyText(); !strings.Contains(txt, "+addedBeta") {
		t.Fatalf("expected hunk copy text to contain +addedBeta, got %q", txt)
	}

	// Accept hunk sends exact precondition revision/hash.
	v.HandleKey(ctx, 1, "a")
	if len(fake.hunkDecs) != 1 || fake.hunkDecs[0].ExpectedRevision != 3 || fake.hunkDecs[0].ExpectedHash != "sha-3" {
		t.Fatalf("unexpected hunk decision: %+v", fake.hunkDecs)
	}

	// File accept hitting stale precondition surfaces refresh notice.
	v.HandleKey(ctx, 1, "A")
	if !strings.Contains(lastNotice, "File changed on disk") {
		t.Fatalf("expected stale precondition notice, got %q", lastNotice)
	}
}

// ============================================================================
// 5. tasksView isolated test (depends ONLY on appport.TaskPort)
// ============================================================================

type narrowTaskFake struct {
	runs        []appport.RunSummary
	started     []appport.StartWorkerRequest
	stopped     []string
	retried     []string
	resolved    map[string]string
	integrated  string
	verifiedCmd string
}

var _ appport.TaskPort = (*narrowTaskFake)(nil)

func (f *narrowTaskFake) ListRuns(context.Context) ([]appport.RunSummary, error) {
	return append([]appport.RunSummary(nil), f.runs...), nil
}
func (f *narrowTaskFake) CreateRun(_ context.Context, title string) (string, error) {
	f.runs = append(f.runs, appport.RunSummary{ID: "run-new", Title: title, Status: "active"})
	return "run-new", nil
}
func (f *narrowTaskFake) CreateTask(_ context.Context, req appport.CreateTaskRequest) (appport.RunActionResult, error) {
	return appport.RunActionResult{RunID: req.RunID, TaskID: "t-new"}, nil
}
func (f *narrowTaskFake) StartWorker(_ context.Context, req appport.StartWorkerRequest) (appport.RunActionResult, error) {
	f.started = append(f.started, req)
	return appport.RunActionResult{RunID: req.RunID, TaskID: req.TaskID, WorkerID: "w-9"}, nil
}
func (f *narrowTaskFake) RunEvents(context.Context, string, int64) ([]appport.TaskEventSummary, error) {
	return nil, nil
}
func (f *narrowTaskFake) DiffRun(_ context.Context, runID string) (appport.RunActionResult, error) {
	return appport.RunActionResult{RunID: runID, TreeHash: "hash-abc", Output: "diff --git a/x b/x"}, nil
}
func (f *narrowTaskFake) IntegrateRun(_ context.Context, runID, hash string) (appport.RunActionResult, error) {
	f.integrated = runID + "@" + hash
	return appport.RunActionResult{RunID: runID, Output: "ok"}, nil
}
func (f *narrowTaskFake) VerifyRun(_ context.Context, req appport.VerifyRunRequest) (appport.RunActionResult, error) {
	f.verifiedCmd = req.TestCommand
	return appport.RunActionResult{RunID: req.RunID, Output: "ok"}, nil
}
func (f *narrowTaskFake) ResolveGate(_ context.Context, gateID, choice string) error {
	if f.resolved == nil {
		f.resolved = make(map[string]string)
	}
	f.resolved[gateID] = choice
	return nil
}
func (f *narrowTaskFake) StopWorker(_ context.Context, workerID string) error {
	f.stopped = append(f.stopped, workerID)
	return nil
}
func (f *narrowTaskFake) RetryTask(_ context.Context, _, taskID, _ string) error {
	f.retried = append(f.retried, taskID)
	return nil
}

func TestTasksViewIsolatedNarrowPort(t *testing.T) {
	ctx := context.Background()
	fake := &narrowTaskFake{
		runs: []appport.RunSummary{{
			ID: "run-1", Title: "Narrow Tasks", Status: "running",
			Verification: &appport.VerificationSummary{Stale: true},
			Tasks: []appport.TaskSummary{{
				ID: "t-1", Title: "Build module", Status: "blocked", Agent: "dodo", WorkerID: "w-1",
				Result: &appport.TaskResultSummary{Summary: "ready", SelfReported: true},
				Gates:  []appport.GateSummary{{ID: "g-1", Question: "Ship?", Options: []string{"approve", "defer"}}},
			}},
		}},
	}
	var prompts []string
	var lastBinding promptBinding
	v := newTasksView(fake, viewCallbacks{
		openPrompt: func(action, _ string, b promptBinding) {
			prompts = append(prompts, action)
			lastBinding = b
		},
	}, nil)

	if err := v.Refresh(ctx, 0); err != nil {
		t.Fatalf("Refresh: %v", err)
	}
	scr := newMockScreen(t, 110, 12)
	v.Draw(scr, Rect{X: 0, Y: 0, W: 110, H: 12}, DarkTheme())
	scr.Show()
	if dump := screenDump(scr); !strings.Contains(dump, "Narrow Tasks") || !strings.Contains(dump, "[STALE]") || !strings.Contains(dump, "[GATE:1]") || !strings.Contains(dump, "[self-reported]") {
		t.Fatalf("tasksView render missing expected badges:\n%s", dump)
	}

	v.HandleKey(ctx, "s")
	v.HandleKey(ctx, "x")
	v.HandleKey(ctx, "R")
	v.HandleKey(ctx, "g")
	v.HandleKey(ctx, "I")
	if len(fake.started) != 1 || len(fake.stopped) != 1 || len(fake.retried) != 1 {
		t.Fatalf("expected start/stop/retry calls, got start=%d stop=%d retry=%d", len(fake.started), len(fake.stopped), len(fake.retried))
	}
	if len(prompts) != 2 || prompts[0] != "resolve_gate" || prompts[1] != "integrate_run" || lastBinding.treeHash != "hash-abc" {
		t.Fatalf("unexpected task prompts: %v binding=%+v", prompts, lastBinding)
	}

	if err := v.ResolveSelectedGate(ctx, "defer"); err != nil {
		t.Fatalf("ResolveSelectedGate: %v", err)
	}
	if fake.resolved["g-1"] != "2" {
		t.Fatalf("expected gate choice '2', got %q", fake.resolved["g-1"])
	}
	if _, err := v.IntegrateRun(ctx, "run-1", "hash-abc"); err != nil || fake.integrated != "run-1@hash-abc" {
		t.Fatalf("IntegrateRun: err=%v got=%q", err, fake.integrated)
	}
	if _, err := v.VerifySelectedRun(ctx, "go test ./...", true); err != nil || fake.verifiedCmd != "go test ./..." {
		t.Fatalf("VerifySelectedRun: err=%v cmd=%q", err, fake.verifiedCmd)
	}
}

// ============================================================================
// 6. groupsInboxView isolated test (depends ONLY on GroupPort + InboxPort)
// ============================================================================

type narrowInboxFake struct {
	msgs  []appport.InboxMessage
	acked []string
}

var _ appport.InboxPort = (*narrowInboxFake)(nil)

func (i *narrowInboxFake) ListInbox(context.Context, appport.InboxListRequest) (appport.InboxListResult, error) {
	return appport.InboxListResult{Total: len(i.msgs), Unread: len(i.msgs), Messages: append([]appport.InboxMessage(nil), i.msgs...)}, nil
}
func (i *narrowInboxFake) GetInboxMessage(context.Context, uint64, string) (appport.InboxMessageResult, error) {
	return appport.InboxMessageResult{}, nil
}
func (i *narrowInboxFake) SendInboxMessage(context.Context, appport.InboxSendRequest) (appport.InboxMessageResult, error) {
	return appport.InboxMessageResult{}, nil
}
func (i *narrowInboxFake) AckInbox(_ context.Context, req appport.InboxAckRequest) (appport.InboxMutationResult, error) {
	i.acked = append(i.acked, req.MessageRefs...)
	return appport.InboxMutationResult{Affected: 1}, nil
}
func (i *narrowInboxFake) DeleteInbox(context.Context, appport.InboxDeleteRequest) (appport.InboxMutationResult, error) {
	return appport.InboxMutationResult{}, nil
}
func (i *narrowInboxFake) ClearInbox(context.Context, int, bool) (appport.InboxMutationResult, error) {
	return appport.InboxMutationResult{}, nil
}
func (i *narrowInboxFake) InboxPath(context.Context) (string, error) { return "", nil }
func (i *narrowInboxFake) InboxDelivery(context.Context, uint64, string) (appport.InboxDeliveryResult, error) {
	return appport.InboxDeliveryResult{}, nil
}
func (i *narrowInboxFake) PendingInboxRetries(context.Context) (appport.InboxPendingRetriesResult, error) {
	return appport.InboxPendingRetriesResult{}, nil
}
func (i *narrowInboxFake) RetryInboxSchedule(context.Context, uint64, string) (appport.InboxDeliveryResult, error) {
	return appport.InboxDeliveryResult{}, nil
}
func (i *narrowInboxFake) CompleteInboxDelivery(context.Context, uint64, string) (appport.InboxDeliveryResult, error) {
	return appport.InboxDeliveryResult{}, nil
}

type narrowGroupFake struct {
	groups  []appport.GroupSummary
	details map[string]appport.GroupDetailResult
	posted  []appport.GroupPostRequest
	stopped []string
	fetched []string
}

var _ appport.GroupPort = (*narrowGroupFake)(nil)

func (g *narrowGroupFake) ListGroups(context.Context, bool) (appport.GroupListResult, error) {
	return appport.GroupListResult{Groups: append([]appport.GroupSummary(nil), g.groups...)}, nil
}
func (g *narrowGroupFake) GetGroup(_ context.Context, ref string, _ int) (appport.GroupDetailResult, error) {
	g.fetched = append(g.fetched, ref)
	return g.details[ref], nil
}
func (g *narrowGroupFake) CreateGroup(_ context.Context, req appport.GroupCreateRequest) (appport.GroupSummary, error) {
	s := appport.GroupSummary{ID: "grp-new", Name: req.Name}
	g.groups = append(g.groups, s)
	return s, nil
}
func (g *narrowGroupFake) PostGroupMessage(_ context.Context, req appport.GroupPostRequest) (appport.GroupPostResult, error) {
	g.posted = append(g.posted, req)
	return appport.GroupPostResult{}, nil
}
func (g *narrowGroupFake) StopGroup(_ context.Context, ref string) (int, error) {
	g.stopped = append(g.stopped, ref)
	return 1, nil
}
func (g *narrowGroupFake) ClearGroup(context.Context, string) (int, error) { return 0, nil }

func TestGroupsInboxViewIsolatedNarrowPort(t *testing.T) {
	ctx := context.Background()
	inboxFake := &narrowInboxFake{
		msgs: []appport.InboxMessage{
			{ID: 1, Code: "msg_1", From: "claude", To: "human", Kind: "handoff", Title: "Check PR"},
			{ID: 2, Code: "msg_2", From: "codex", To: "human", Kind: "note", Title: "All green"},
		},
	}
	groupFake := &narrowGroupFake{
		groups: []appport.GroupSummary{
			{ID: "g1", Name: "arch", Topic: "narrow ports", MemberCount: 2},
			{ID: "g2", Name: "qa", Topic: "verification", MemberCount: 1},
		},
		details: map[string]appport.GroupDetailResult{
			"g1": {
				Group:    appport.GroupSummary{ID: "g1", Name: "arch", Topic: "narrow ports"},
				Members:  []appport.GroupMemberSummary{{Alias: "codex", AgentID: "codex", Status: "online"}},
				Messages: []appport.GroupMessageSummary{{SenderAlias: "codex", Body: "narrow ports clean"}},
			},
			"g2": {
				Group:    appport.GroupSummary{ID: "g2", Name: "qa", Topic: "verification"},
				Messages: []appport.GroupMessageSummary{{SenderAlias: "qa", Body: "all tests pass"}},
			},
		},
	}
	var prompts []string
	v := newGroupsInboxView(groupFake, nil, inboxFake, viewCallbacks{
		openPrompt: func(action, _ string, _ promptBinding) { prompts = append(prompts, action) },
	})

	// Inbox flow using ONLY InboxPort.
	if err := v.RefreshInbox(ctx); err != nil {
		t.Fatalf("RefreshInbox: %v", err)
	}
	v.MoveInboxSelection(1)
	if !v.HandleInboxKey(ctx, "a") || len(inboxFake.acked) != 1 || inboxFake.acked[0] != "msg_2" {
		t.Fatalf("expected msg_2 acked, got %v", inboxFake.acked)
	}
	scr := newMockScreen(t, 100, 12)
	v.DrawInbox(scr, Rect{X: 0, Y: 0, W: 100, H: 12}, DarkTheme())
	scr.Show()
	if dump := screenDump(scr); !strings.Contains(dump, "msg_1") || !strings.Contains(dump, "All green") {
		t.Fatalf("DrawInbox missing expected messages:\n%s", dump)
	}

	// Groups flow using ONLY GroupPort (no GroupMemberPort wired).
	if err := v.RefreshGroups(ctx); err != nil {
		t.Fatalf("RefreshGroups: %v", err)
	}
	scr.Clear()
	v.DrawGroups(scr, Rect{X: 0, Y: 0, W: 100, H: 12}, DarkTheme())
	scr.Show()
	if dump := screenDump(scr); !strings.Contains(dump, "#arch") || !strings.Contains(dump, "narrow ports clean") {
		t.Fatalf("DrawGroups missing expected content:\n%s", dump)
	}

	v.MoveGroupsSelection(ctx, 1)
	if v.GroupDetail().Group.ID != "g2" {
		t.Fatalf("expected group g2 loaded after selection move, got %+v", v.GroupDetail().Group)
	}
	if err := v.PostSelectedGroupMessage(ctx, "shipping!"); err != nil || len(groupFake.posted) != 1 || groupFake.posted[0].Group != "g2" {
		t.Fatalf("PostSelectedGroupMessage: err=%v posted=%+v", err, groupFake.posted)
	}
	// 'a' without GroupMemberPort degrades cleanly to manual prompt; 'S' calls StopGroup.
	v.HandleGroupsKey(ctx, "a")
	v.HandleGroupsKey(ctx, "S")
	if len(prompts) == 0 || prompts[0] != "group_add_member" || len(groupFake.stopped) != 1 || groupFake.stopped[0] != "g2" {
		t.Fatalf("expected fallback prompt & StopGroup(g2), prompts=%v stopped=%v", prompts, groupFake.stopped)
	}
}

// ============================================================================
// 7. Bonus: agentView & terminalView isolated narrow-port tests
// ============================================================================

type narrowAgentFake struct {
	sent     []appport.PromptRequest
	resolved []appport.ApprovalDecision
}

var (
	_ appport.AgentSessionPort = (*narrowAgentFake)(nil)
	_ appport.ApprovalPort     = (*narrowAgentFake)(nil)
)

func (a *narrowAgentFake) AgentSnapshot(_ context.Context, target string) (appport.AgentTranscriptSnapshot, error) {
	return appport.AgentTranscriptSnapshot{
		PaneUID: target, Model: "gpt-5", Mode: "auto", State: "ready",
		Items:       []appport.TranscriptItem{{ID: "t1", Kind: "assistant", Text: "standalone agent response"}},
		Permissions: []appport.PermissionItem{{ID: "p-1", ToolName: "Bash", Title: "Run unit tests"}},
	}, nil
}
func (a *narrowAgentFake) SendPrompt(_ context.Context, req appport.PromptRequest) error {
	a.sent = append(a.sent, req)
	return nil
}
func (a *narrowAgentFake) CancelAgent(context.Context, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (a *narrowAgentFake) SetAgentMode(context.Context, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true, Mode: "plan"}, nil
}
func (a *narrowAgentFake) SetAgentModel(context.Context, string, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true, Model: "gpt-5"}, nil
}
func (a *narrowAgentFake) QueuePrompt(context.Context, string, string, bool) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (a *narrowAgentFake) ClearAgent(context.Context, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (a *narrowAgentFake) CompactAgent(context.Context, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true, Message: "compacted"}, nil
}
func (a *narrowAgentFake) ListRewindPoints(context.Context, string) ([]appport.RewindPointInfo, error) {
	return nil, nil
}
func (a *narrowAgentFake) RewindAgent(context.Context, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true, Message: "rewound"}, nil
}
func (a *narrowAgentFake) ListAgentSessions(context.Context, string) ([]appport.AgentSessionSummary, error) {
	return nil, nil
}
func (a *narrowAgentFake) ResumeAgentSession(context.Context, string, string) (appport.AgentActionResult, error) {
	return appport.AgentActionResult{OK: true}, nil
}
func (a *narrowAgentFake) AgentCapabilities(context.Context, string) (appport.AgentCapabilities, error) {
	return appport.AgentCapabilities{Name: "narrow", Kind: "mock"}, nil
}
func (a *narrowAgentFake) ListPermissions(context.Context, string) ([]appport.PermissionItem, error) {
	return nil, nil
}
func (a *narrowAgentFake) ResolvePermission(_ context.Context, dec appport.ApprovalDecision) (appport.ApprovalResult, error) {
	a.resolved = append(a.resolved, dec)
	return appport.ApprovalResult{Applied: true, PermissionID: dec.PermissionID, Decision: dec.Decision}, nil
}

type narrowTermFake struct {
	sent []appport.TerminalSendRequest
}

var _ appport.TerminalIOPort = (*narrowTermFake)(nil)

func (t *narrowTermFake) CapturePane(_ context.Context, uid string, _ int) (appport.TerminalCapture, error) {
	return appport.TerminalCapture{PaneUID: uid, Lines: []string{"\x1b[32m$ echo isolated\x1b[0m", "isolated"}}, nil
}
func (t *narrowTermFake) CapturePaneANSI(ctx context.Context, uid string, n int) (appport.TerminalCapture, error) {
	c, err := t.CapturePane(ctx, uid, n)
	c.ANSI = true
	return c, err
}
func (t *narrowTermFake) SendTerminalInput(context.Context, string, string, bool) error { return nil }
func (t *narrowTermFake) SendTerminalKeys(_ context.Context, req appport.TerminalSendRequest) error {
	t.sent = append(t.sent, req)
	return nil
}
func (t *narrowTermFake) ResizeTerminal(context.Context, string, int, int) error { return nil }
func (t *narrowTermFake) FollowPane(context.Context, appport.TerminalFollowRequest) (<-chan appport.EventEnvelope, func(), error) {
	ch := make(chan appport.EventEnvelope)
	return ch, func() { close(ch) }, nil
}

func TestAgentAndTerminalViewsIsolatedNarrowPorts(t *testing.T) {
	ctx := context.Background()
	scr := newMockScreen(t, 100, 12)

	// agentView with ONLY AgentSessionPort + ApprovalPort.
	agFake := &narrowAgentFake{}
	agView := newAgentView(agFake, agFake, DarkTheme(), viewCallbacks{}, nil)
	if _, err := agView.RefreshPanes(ctx, []string{"pn_1"}, "pn_1", 0); err != nil {
		t.Fatalf("agent RefreshPanes: %v", err)
	}
	agView.Draw(scr, Rect{X: 0, Y: 0, W: 100, H: 12}, "pn_1", true, true, DarkTheme(), SearchViewOverlay{})
	scr.Show()
	if dump := screenDump(scr); !strings.Contains(dump, "standalone agent response") || !strings.Contains(dump, "[PERMISSION p-1]") {
		t.Fatalf("agentView render missing transcript or permission:\n%s", dump)
	}
	if _, err := agView.SubmitDraft(ctx, "pn_1", "hello narrow"); err != nil || len(agFake.sent) != 1 {
		t.Fatalf("agent SubmitDraft: err=%v sent=%+v", err, agFake.sent)
	}
	if res, err := agView.ResolveTopPermission(ctx, "pn_1", "c1", "allow_once"); err != nil || !res.Applied || len(agFake.resolved) != 1 {
		t.Fatalf("agent ResolveTopPermission: res=%+v err=%v", res, err)
	}

	// terminalView with ONLY TerminalIOPort.
	tmFake := &narrowTermFake{}
	tmView := newTerminalView(tmFake, viewCallbacks{})
	if err := tmView.RefreshPanes(ctx, []string{"pn_t1"}, "pn_t1", 0); err != nil {
		t.Fatalf("terminal RefreshPanes: %v", err)
	}
	scr.Clear()
	tmView.Draw(scr, Rect{X: 0, Y: 0, W: 100, H: 12}, "pn_t1", true, DarkTheme(), SearchViewOverlay{})
	scr.Show()
	if dump := screenDump(scr); !strings.Contains(dump, "$ echo isolated") || !strings.Contains(dump, "isolated") {
		t.Fatalf("terminalView render missing output:\n%s", dump)
	}
	if !tmView.EnterFocus(&appport.PaneInfo{UID: "pn_t1", Kind: "terminal", State: "running"}) {
		t.Fatal("expected EnterFocus to succeed")
	}
	if err := tmView.ForwardKey(ctx, "pn_t1", tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone)); err != nil {
		t.Fatalf("ForwardKey: %v", err)
	}
	if len(tmFake.sent) != 1 || len(tmFake.sent[0].Args) != 1 || tmFake.sent[0].Args[0] != "Enter" {
		t.Fatalf("unexpected forwarded terminal keys: %+v", tmFake.sent)
	}
}
