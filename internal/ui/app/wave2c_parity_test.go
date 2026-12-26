package app

import (
	"context"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/kit"
	"dodo/internal/ui/panes/review"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

type wave2cGitPort struct {
	mu           sync.Mutex
	branches     appport.GitBranchesResult
	branchReqs   []appport.GitBranchActionRequest
	worktrees    appport.WorktreeListResult
	psResult     appport.WorkspacePSResult
	snapResult   appport.WorktreeSnapshotResult
	removeReqs   []appport.WorktreeRemoveRequest
	removeErr    error
	verifyFP     string
	verifyTarget string
}

func (g *wave2cGitPort) GitStatus(context.Context, appport.GitTargetRequest) (appport.GitStatusResult, error) {
	return appport.GitStatusResult{Branch: "main"}, nil
}
func (g *wave2cGitPort) GitDiff(context.Context, appport.GitDiffRequest) (appport.GitDiffResult, error) {
	return appport.GitDiffResult{}, nil
}
func (g *wave2cGitPort) GitStage(context.Context, appport.GitStageRequest) (appport.GitActionResult, error) {
	return appport.GitActionResult{OK: true}, nil
}
func (g *wave2cGitPort) GitCommit(context.Context, appport.GitCommitRequest) (appport.GitActionResult, error) {
	return appport.GitActionResult{OK: true}, nil
}
func (g *wave2cGitPort) GitLog(context.Context, appport.GitLogRequest) (appport.GitLogResult, error) {
	return appport.GitLogResult{}, nil
}
func (g *wave2cGitPort) GitBranches(context.Context, appport.GitTargetRequest) (appport.GitBranchesResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.branches, nil
}
func (g *wave2cGitPort) GitBranchAction(_ context.Context, req appport.GitBranchActionRequest) (appport.GitActionResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.branchReqs = append(g.branchReqs, req)
	return appport.GitActionResult{OK: true, Op: req.Op, Branch: req.Name}, nil
}
func (g *wave2cGitPort) ListWorktrees(context.Context, appport.GitTargetRequest) (appport.WorktreeListResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.worktrees, nil
}
func (g *wave2cGitPort) CreateWorktree(_ context.Context, req appport.WorktreeCreateRequest) (appport.WorkspaceInfo, error) {
	return appport.WorkspaceInfo{ID: 9, Ref: "w9", Title: req.Name}, nil
}
func (g *wave2cGitPort) RemoveWorktree(_ context.Context, req appport.WorktreeRemoveRequest) (appport.GitActionResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.removeReqs = append(g.removeReqs, req)
	if g.removeErr != nil {
		err := g.removeErr
		g.removeErr = nil
		return appport.GitActionResult{}, err
	}
	return appport.GitActionResult{OK: true, Op: "remove"}, nil
}
func (g *wave2cGitPort) SnapshotWorktreeChanges(context.Context, appport.GitTargetRequest) (appport.WorktreeSnapshotResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.snapResult, nil
}
func (g *wave2cGitPort) WorkspacePS(context.Context, bool, bool) (appport.WorkspacePSResult, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.psResult, nil
}
func (g *wave2cGitPort) VerifyTreeFingerprint(_ context.Context, target string) (string, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	g.verifyTarget = target
	return g.verifyFP, nil
}

type wave2cConfigPort struct {
	mu   sync.Mutex
	snap appport.ConfigSnapshot
}

func (c *wave2cConfigPort) GetConfig(context.Context) (appport.ConfigSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.snap, nil
}
func (c *wave2cConfigPort) ReloadConfig(ctx context.Context) (appport.ConfigSnapshot, error) {
	return c.GetConfig(ctx)
}
func (c *wave2cConfigPort) UpdateConfig(_ context.Context, req appport.ConfigUpdateRequest) (appport.ConfigSnapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if req.ReviewDefaultViewMode != nil {
		c.snap.ReviewDefaultViewMode = *req.ReviewDefaultViewMode
	}
	return c.snap, nil
}
func (c *wave2cConfigPort) GetEcosystem(context.Context) (appport.EcosystemSnapshot, error) {
	return appport.EcosystemSnapshot{}, nil
}
func (c *wave2cConfigPort) MutateEcosystem(context.Context, appport.EcosystemMutationRequest) (appport.EcosystemSnapshot, error) {
	return appport.EcosystemSnapshot{}, nil
}

type wave2cTaskPort struct {
	*fakeWaveBPorts
	events []appport.TaskEventSummary
	verify []appport.VerifyRunRequest
	calls  int
}

func (p *wave2cTaskPort) ListRuns(ctx context.Context) ([]appport.RunSummary, error) {
	p.mu.Lock()
	p.calls++
	p.mu.Unlock()
	return p.fakeWaveBPorts.ListRuns(ctx)
}
func (p *wave2cTaskPort) RunEvents(context.Context, string, int64) ([]appport.TaskEventSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.events, nil
}
func (p *wave2cTaskPort) VerifyRun(ctx context.Context, req appport.VerifyRunRequest) (appport.RunActionResult, error) {
	p.mu.Lock()
	p.verify = append(p.verify, req)
	p.mu.Unlock()
	return p.fakeWaveBPorts.VerifyRun(ctx, req)
}

func TestWave2CConfigDefaultViewModeAndGlobalGitActions(t *testing.T) {
	fb := newFakeBackend()
	// Replace pane 2 (Files) with a Diff/Review pane initially, or start without Diff and split on git.pr.
	cfgPort := &wave2cConfigPort{snap: appport.ConfigSnapshot{ReviewDefaultViewMode: "split"}}
	cl := fb.client()
	cl.Config = cfgPort
	m := New(Options{
		Client:                cl,
		PaneFactory:           DefaultPaneFactory(),
		ThemeName:             "dark",
		ReviewDefaultViewMode: "split",
	})

	// Check all 11 global git.* actions in Palette & canonicalKeyAction.
	gitActions := []string{
		"git.branches", "git.pr", "git.issues", "git.history", "git.commit",
		"git.fetch", "git.pull", "git.push", "git.stash", "git.pr_create", "git.issue_create",
	}
	palMap := map[string]bool{}
	for _, it := range m.commandPaletteItems() {
		palMap[it.ID] = true
	}
	for _, act := range gitActions {
		if !palMap[act] {
			t.Fatalf("missing global git action %q in commandPaletteItems()", act)
		}
		if got := canonicalKeyAction(act); got != act {
			t.Fatalf("canonicalKeyAction(%q) = %q, want %q", act, got, act)
		}
	}

	h := runtime.NewTestHarness(m, 120, 32)
	ctx := context.Background()
	h.Send(runtime.ResizeMsg{Width: 120, Height: 32})
	h.DrainCmds(ctx)

	// Executing git.pr when no diff pane exists splits "diff" and queues pendingDiffAction.
	splitCmd := m.executePaletteAction("git.pr")
	if splitCmd == nil {
		t.Fatal("expected git.pr without diff pane to emit SplitPane command")
	}
	h.Send(splitCmd(ctx))
	fb.mu.Lock()
	fb.snap.Panes = append(fb.snap.Panes, appport.PaneInfo{
		UID: "pn_diff", WorkspaceID: 1, TabID: 10, PaneID: 4, Ref: "d1", Kind: "diff", Title: "Diff",
	})
	fb.snap.Workspaces[0].Tabs[0].Layout = &appport.LayoutNodeSpec{
		Axis:  "horizontal",
		Ratio: 0.5,
		Left:  &appport.LayoutNodeSpec{PaneID: 1, PaneUID: "pn_agent"},
		Right: &appport.LayoutNodeSpec{PaneID: 4, PaneUID: "pn_diff"},
	}
	fb.snap.Version++
	fb.mu.Unlock()
	if refCmd := m.executePaletteAction("refresh_snapshot"); refCmd != nil {
		h.Send(refCmd(ctx))
	}
	h.DrainCmds(ctx)
	pm, ok := m.PaneModel("pn_diff").(*review.Model)
	if !ok {
		t.Fatalf("expected pn_diff to be *review.Model")
	}
	if pm.DiffMode() != kit.DiffModeSplit {
		t.Fatalf("expected initial ReviewDefaultViewMode=split to configure new diff pane, got %v", pm.DiffMode())
	}

	// Config reload changing reviewDefaultViewMode -> "unified" updates open diff pane.
	cfgPort.mu.Lock()
	cfgPort.snap.ReviewDefaultViewMode = "unified"
	cfgPort.mu.Unlock()
	h.Send(store.EventEnvelopeMsg{Event: appport.EventEnvelope{Type: "config.updated"}})
	h.DrainCmds(ctx)
	if pm.DiffMode() != kit.DiffModeUnified {
		t.Fatalf("expected config.updated ReviewDefaultViewMode=unified to update diff pane, got %v", pm.DiffMode())
	}
}

func TestWave2CBranchPickerAndSafeWorktreeRemoval(t *testing.T) {
	fb := newFakeBackend()
	fb.snap.Workspaces = append(fb.snap.Workspaces, appport.WorkspaceInfo{
		ID:         2,
		Ref:        "w2",
		Title:      "wt-feat",
		Root:       "/repo/wt-feat",
		Branch:     "feat/wt",
		IsWorktree: true,
		Active:     true,
		Tabs: []appport.TabInfo{
			{ID: 20, WorkspaceID: 2, Index: 1, Ref: "t1", Title: "Main", Active: true, PaneCount: 1,
				Layout: &appport.LayoutNodeSpec{PaneID: 1, PaneUID: "pn_agent"}},
		},
	})
	gp := &wave2cGitPort{
		branches: appport.GitBranchesResult{
			Branches: []appport.GitBranchInfo{
				{Name: "feat/u2", Hash: "1111111", Current: true},
				{Name: "feat/local", Hash: "2222222", Subject: "wip local"},
				{Name: "feat/busy", Hash: "3333333", Worktree: "/tmp/busy-wt"},
				{Name: "origin/feat/remote", Ref: "origin/feat/remote", Hash: "4444444", Remote: true},
			},
		},
		snapResult: appport.WorktreeSnapshotResult{
			Root:    "/repo/wt-feat",
			Clean:   false,
			Changes: []appport.WorktreeChangeEntry{{Status: "M", Path: "dirty.go"}},
		},
		removeErr: &appport.WorktreeChangedError{
			Message: "worktree changed",
			Current: appport.WorktreeSnapshotResult{
				Root:    "/repo/wt-feat",
				Clean:   false,
				Changes: []appport.WorktreeChangeEntry{{Status: "??", Path: "new_dirty.go"}},
			},
		},
	}
	cl := fb.client()
	cl.Git = gp
	m := New(Options{Client: cl, PaneFactory: DefaultPaneFactory(), ThemeName: "dark"})
	h := runtime.NewTestHarness(m, 120, 32)
	ctx := context.Background()
	h.Send(runtime.ResizeMsg{Width: 120, Height: 32})
	h.DrainCmds(ctx)

	// 1. Open Branch Picker -> busy worktree blocks cleanly.
	cmd := m.openBranchDropdown(10, 30)
	if cmd != nil {
		h.Send(cmd(ctx))
	}
	h.Draw()
	if m.ActiveOverlay() != "branch_picker" || !strings.Contains(h.ViewText(), "origin/feat/remote") {
		t.Fatalf("expected branch picker with remote branch:\n%s", h.ViewText())
	}
	for _, r := range "busy" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.Draw()
	if !strings.Contains(h.ViewText(), "/tmp/busy-wt") {
		t.Fatalf("expected warning toast for worktree-checked-out branch:\n%s", h.ViewText())
	}

	// 2. Open Branch Picker -> remote opens Track form (-t) and creates tracking branch.
	cmd = m.openBranchDropdown(10, 30)
	if cmd != nil {
		h.Send(cmd(ctx))
	}
	for _, r := range "remote" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.Draw()
	if m.ActiveOverlay() != "form" || !strings.Contains(h.ViewText(), "Track upstream") {
		t.Fatalf("expected remote branch selection to open Track form:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	h.DrainCmds(ctx)
	gp.mu.Lock()
	if len(gp.branchReqs) != 1 || !gp.branchReqs[0].Track || gp.branchReqs[0].From != "origin/feat/remote" {
		t.Fatalf("expected create with Track=true from origin/feat/remote, got %+v", gp.branchReqs)
	}
	gp.mu.Unlock()

	// 3. Open Branch Picker -> local branch opens Switch ConfirmModal -> 'y' switches.
	cmd = m.openBranchDropdown(10, 30)
	if cmd != nil {
		h.Send(cmd(ctx))
	}
	for _, r := range "local" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.Draw()
	if m.ActiveOverlay() != "confirm" || !strings.Contains(h.ViewText(), "Switch Branch?") {
		t.Fatalf("expected switch branch confirmation modal:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	h.DrainCmds(ctx)
	gp.mu.Lock()
	if len(gp.branchReqs) < 2 || gp.branchReqs[1].Op != "switch" || gp.branchReqs[1].Name != "feat/local" {
		t.Fatalf("expected confirmed branch switch, got %+v", gp.branchReqs)
	}
	gp.mu.Unlock()

	// 4. Safe Worktree Removal on wt-feat (last workspace): snapshot updates confirm text, TOCTOU WorktreeChangedError re-prompts with new_dirty.go -> force-removes on 'y'.
	wtWorkspace := fb.snap.Workspaces[len(fb.snap.Workspaces)-1]
	if rcmd := m.requestCloseWorkspace(wtWorkspace); rcmd != nil {
		h.Send(rcmd(ctx))
	}
	h.Draw()
	view := h.ViewText()
	if !strings.Contains(view, "dirty.go") || !strings.Contains(view, "Force-Remove") {
		t.Fatalf("expected snapshot to update close workspace modal with dirty.go:\n%s", view)
	}
	h.SendKey(tcell.KeyRune, 'r', tcell.ModNone) // Remove Worktree -> triggers TOCTOU WorktreeChangedError
	h.DrainCmds(ctx)
	h.Draw()
	reprompt := h.ViewText()
	if m.ActiveOverlay() != "confirm" || !strings.Contains(reprompt, "new_dirty.go") {
		t.Fatalf("expected WorktreeChangedError re-prompt with new_dirty.go:\n%s", reprompt)
	}
	h.SendKey(tcell.KeyRune, 'y', tcell.ModNone) // Confirm Force-Remove
	h.DrainCmds(ctx)
	gp.mu.Lock()
	if len(gp.removeReqs) != 2 || !gp.removeReqs[1].Force {
		t.Fatalf("expected initial remove + confirmed force-remove, got %+v", gp.removeReqs)
	}
	gp.mu.Unlock()
}

func TestWave2CWorktreesDashboardAndCrossProjectTodos(t *testing.T) {
	otherRoot := filepath.Join(t.TempDir(), "other")
	fb := newFakeBackend()
	fb.snap.Panes = append(fb.snap.Panes, appport.PaneInfo{
		UID: "pn_perm", WorkspaceID: 1, TabID: 10, PaneID: 2, Ref: "a2", Kind: "agent", Title: "Worker2",
	})
	gp := &wave2cGitPort{
		psResult: appport.WorkspacePSResult{
			Workspaces: []appport.WorkspacePSInfo{
				{Ref: "w1", ID: 1, Title: "main", Active: true, AgentState: "idle", Branch: "main"},
				{
					Ref: "w2", ID: 2, Title: "feature", Worktree: true, Root: "/repo/wt2", Branch: "feat/two",
					Ahead: 2, Behind: 1, Dirty: true, DirtyFiles: 3, MergeConflicts: true, PendingReviews: 1,
					SetupState: "failed", AgentState: "blocked", BlockSource: "permission", BlockSummary: "Approve bash",
					BlockedPaneRef: "pn_perm", Ports: []appport.PortInfo{{Port: 3000}},
				},
			},
		},
	}
	cl := fb.client()
	cl.Git = gp
	m := New(Options{
		Client:      cl,
		PaneFactory: DefaultPaneFactory(),
		ThemeName:   "dark",
		ListCrossProjectTodos: func(context.Context) ([]appport.ProjectTodoSnapshot, error) {
			return []appport.ProjectTodoSnapshot{
				{
					ProjectRoot: "/repo/main-app",
					ProjectName: "main-app",
					Online:      true,
					Runs: []appport.RunSummary{
						{
							ID: "r1", Title: "Run1",
							Verification: &appport.VerificationSummary{Passed: true, Stale: true, StaleReason: "head changed"},
							Tasks: []appport.TaskSummary{
								{ID: "t-fail", Title: "Fix compile", Status: "failed", Agent: "codex", Reason: "exit 2"},
								{ID: "t-rev", Title: "Reviewed stale", Status: "succeeded", Agent: "claude"},
								{ID: "t-canc", Title: "Should hide cancelled", Status: "cancelled"},
							},
						},
						{
							ID: "r2", Title: "CleanIntegrated", Integration: "/tmp/int",
							Verification: &appport.VerificationSummary{Passed: true, Stale: false},
							Tasks: []appport.TaskSummary{
								{ID: "t-clean", Title: "Should hide clean integrated", Status: "succeeded"},
							},
						},
					},
				},
				{
					ProjectRoot: otherRoot,
					ProjectName: "other",
					Online:      true,
					Runs: []appport.RunSummary{
						{ID: "rx", Title: "OtherRun", Tasks: []appport.TaskSummary{{ID: "tx", Title: "Remote blocked", Status: "blocked", Agent: "dodo", Reason: "need input"}}},
					},
				},
				{
					ProjectRoot: "/repo/dead",
					ProjectName: "deadproj",
					Online:      false,
					Error:       "daemon offline",
				},
			}, nil
		},
	})
	h := runtime.NewTestHarness(m, 140, 32)
	ctx := context.Background()
	h.Send(runtime.ResizeMsg{Width: 140, Height: 32})
	h.DrainCmds(ctx)

	// 1. Open Worktrees & Ports dashboard -> renders blocked(permission), ports, flags; filter + Enter focuses BlockedPaneRef.
	if cmd := m.executePaletteAction("open_worktrees"); cmd != nil {
		h.Send(cmd(ctx))
	}
	h.DrainCmds(ctx)
	h.Draw()
	wtView := h.ViewText()
	for _, want := range []string{"blocked(permission)", ":3000", "±3 dirty", "!conflict", "Δ1 review", "setup:failed", "Approve bash"} {
		if !strings.Contains(wtView, want) {
			t.Fatalf("expected Worktrees PS view to contain %q:\n%s", want, wtView)
		}
	}
	h.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	for _, r := range "feature" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone) // Switch & focus pn_perm
	h.DrainCmds(ctx)
	fb.mu.Lock()
	focusedPerm := len(fb.focuses) > 0 && fb.focuses[len(fb.focuses)-1] == "pn_perm"
	fb.mu.Unlock()
	if !focusedPerm {
		t.Fatalf("expected Worktrees Enter on blocked workspace to focus pn_perm, focuses=%v", fb.focuses)
	}

	// 2. Open Cross-Project Todos -> verifies classification, offline warning, filters, and cross-project Quit("switch:...").
	if cmd := m.executePaletteAction("open_todos"); cmd != nil {
		h.Send(cmd(ctx))
	}
	h.DrainCmds(ctx)
	h.Draw()
	todoView := h.ViewText()
	for _, want := range []string{"Offline projects: deadproj", "Fix compile", "STALE: head changed", "Remote blocked"} {
		if !strings.Contains(todoView, want) {
			t.Fatalf("expected Todos modal to contain %q:\n%s", want, todoView)
		}
	}
	if strings.Contains(todoView, "Should hide cancelled") || strings.Contains(todoView, "Should hide clean integrated") {
		t.Fatalf("expected terminal cancelled & clean integrated tasks to be hidden:\n%s", todoView)
	}
	// Filter with '/' for "Remote" -> Enter switches to its project root.
	h.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	for _, r := range "Remote" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	if reason, quitted := h.Quit(); !quitted || reason != "switch:"+otherRoot {
		t.Fatalf("expected switch to %q for cross-project todo jump, got (%v, %q)", otherRoot, quitted, reason)
	}
}

func TestWave2CTasksDetailRunVerifyEventsGateIndexAndRetry(t *testing.T) {
	fb := newFakeBackend()
	fb.snap.Panes = append(fb.snap.Panes, appport.PaneInfo{
		UID: "pn_wrk", WorkspaceID: 1, TabID: 10, PaneID: 9, Ref: "w1:t1:p9", Kind: "terminal", Title: "Worker",
	})
	now := time.Now()
	baseWP := &fakeWaveBPorts{
		runs: []appport.RunSummary{
			{
				ID:          "run-7",
				Title:       "Parity Run",
				Coordinator: "coord-1",
				Status:      "running",
				Integration: "/tmp/int-7",
				Tasks: []appport.TaskSummary{
					{
						ID:                  "task-7",
						Title:               "Implement Gate UI",
						Spec:                "Fix 1-based choice index",
						Status:              "waiting_gate",
						Agent:               "codex",
						WorkerID:            "wrk-7",
						Worktree:            "/tmp/wt-7",
						PaneUID:             "pn_wrk",
						StartedAt:           now.Add(-42 * time.Second),
						SourceGroupID:       "grp-7",
						SourceGroupRootCode: "ROOT-7",
						Gates: []appport.GateSummary{
							{ID: "gate-7", Question: "Which path?", Options: []string{"opt-a", "opt-b"}},
						},
					},
				},
			},
		},
	}
	tp := &wave2cTaskPort{
		fakeWaveBPorts: baseWP,
		events: []appport.TaskEventSummary{
			{Seq: 1, RunID: "run-7", Type: "task.started", Detail: "worker launched", Time: now},
		},
	}
	gp := &wave2cGitPort{verifyFP: "fp-777"}
	cl := fb.client()
	cl.Tasks = tp
	cl.Groups = baseWP
	cl.GroupMembers = baseWP
	cl.Git = gp

	m := New(Options{Client: cl, PaneFactory: DefaultPaneFactory(), ThemeName: "dark"})
	h := runtime.NewTestHarness(m, 130, 34)
	ctx := context.Background()
	h.Send(runtime.ResizeMsg{Width: 130, Height: 34})
	h.DrainCmds(ctx)

	// Open Tasks (^B O) -> verify ui:tasks_tick sub active, task.updated reloads, and 1s tick preserves selection.
	if cmd := m.executePaletteAction("open_tasks"); cmd != nil {
		h.Send(cmd(ctx))
	}
	h.DrainCmds(ctx)
	if _, ok := m.Subs()["ui:tasks_tick"]; !ok {
		t.Fatal("expected ui:tasks_tick live 1s subscription while opsTasks is open")
	}
	h.SendKey(tcell.KeyRune, 'j', tcell.ModNone) // select task-7
	tp.mu.Lock()
	callsBefore := tp.calls
	tp.mu.Unlock()
	h.Send(opsTasksTickMsg{Now: now})
	h.Send(store.EventEnvelopeMsg{Event: appport.EventEnvelope{Type: "task.updated"}})
	h.DrainCmds(ctx)
	tp.mu.Lock()
	callsAfter := tp.calls
	tp.mu.Unlock()
	if callsAfter < callsBefore+2 || m.ops.sel != 1 {
		t.Fatalf("expected tick + task.updated refresh preserving selection=1, calls=%d->%d sel=%d", callsBefore, callsAfter, m.ops.sel)
	}

	// Open Task Detail ('Enter') -> verify SourceGroupRootCode, resolve Gate option #2 ("2"), Retry agent switcher -> ConfirmModal, Stop Worker ConfirmModal.
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.Draw()
	detView := h.ViewText()
	for _, want := range []string{"Fix 1-based choice index", "ROOT-7", "42s"} {
		if !strings.Contains(detView, want) {
			t.Fatalf("expected Task Detail to show %q:\n%s", want, detView)
		}
	}
	// Resolve gate selecting 2nd option ('g' -> Right arrow -> Enter).
	h.SendKey(tcell.KeyRune, 'g', tcell.ModNone)
	h.SendKey(tcell.KeyRight, 0, tcell.ModNone) // "opt-b"
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	baseWP.mu.Lock()
	if len(baseWP.gateRes) != 1 || baseWP.gateRes[0][0] != "gate-7" || baseWP.gateRes[0][1] != "2" {
		t.Fatalf("expected 1-based gate choice '2', got %+v", baseWP.gateRes)
	}
	baseWP.mu.Unlock()

	// Retry Task with chosen agent ('r' -> select "claude" -> Enter -> ConfirmModal 'y').
	h.SendKey(tcell.KeyRune, 'r', tcell.ModNone)
	h.SendKey(tcell.KeyRight, 0, tcell.ModNone) // claude
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.Draw()
	if m.ActiveOverlay() != "confirm" || !strings.Contains(h.ViewText(), "Retry Task?") {
		t.Fatalf("expected retry ConfirmModal:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	h.DrainCmds(ctx)
	baseWP.mu.Lock()
	if len(baseWP.retryCalls) != 1 || baseWP.retryCalls[0][2] != "claude" {
		t.Fatalf("expected RetryTask with agent=claude, got %+v", baseWP.retryCalls)
	}
	baseWP.mu.Unlock()

	// Back to List ('Esc') -> select Run -> Enter -> Activity Events ('a') + Custom Verify ('V' -> fingerprint confirm).
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone) // back to list
	h.SendKey(tcell.KeyRune, 'k', tcell.ModNone)
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone) // Run Detail
	h.Draw()
	if !strings.Contains(h.ViewText(), "coord-1") {
		t.Fatalf("expected Run Detail to show Coordinator coord-1:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyRune, 'a', tcell.ModNone) // Events
	h.DrainCmds(ctx)
	if !strings.Contains(h.ViewText(), "worker launched") {
		t.Fatalf("expected Run Activity Events feed:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone) // back to list
	h.SendKey(tcell.KeyRune, 'V', tcell.ModShift)
	for _, r := range "go test ./pkg" {
		h.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()
	if m.ActiveOverlay() != "confirm" || !strings.Contains(h.ViewText(), "go test ./pkg") {
		t.Fatalf("expected custom test command ConfirmModal:\n%s", h.ViewText())
	}
	h.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	h.DrainCmds(ctx)
	tp.mu.Lock()
	if len(tp.verify) != 1 || tp.verify[0].TestCommand != "go test ./pkg" || !tp.verify[0].Confirmed || tp.verify[0].ConfirmedTreeHash != "fp-777" {
		t.Fatalf("expected confirmed custom VerifyRun with tree fingerprint fp-777, got %+v", tp.verify)
	}
	tp.mu.Unlock()
}
