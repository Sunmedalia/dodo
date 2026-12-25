package tui

import (
	"context"
	"strings"
	"testing"
	"time"

	"dodo/internal/core"
	o "dodo/internal/orchestration"
)

type fakeCrossProjectTodoPort struct {
	snaps []ProjectTodoSnapshot
}

func (f *fakeCrossProjectTodoPort) FetchProjectTodos(context.Context) []ProjectTodoSnapshot {
	return f.snaps
}

func TestCrossProjectTodosIsolationFilteringOfflineAndStableNavigation(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 4, 7, 14, 30, 0, 0, time.UTC)
	snaps := []ProjectTodoSnapshot{
		{
			ProjectRoot:  "/tmp/proj-a",
			ProjectName:  "proj-a",
			Online:       true,
			LastSyncedAt: now,
			Runs: []*o.Run{
				{
					ID: "run-a", Title: "API Upgrade", Status: "blocked",
					Tasks: []*o.Task{
						{
							ID: "t1", Title: "Update Interface", Agent: "codex", Status: "blocked",
							SourceGroupID: "grp-a", SourceGroupRootCode: "D1",
							Gates:    []*o.Gate{{ID: "gate-1", Question: "Keep v1 endpoint?", Options: []string{"Yes", "No"}}},
							Attempts: []*o.Dispatch{{ID: "d-a1", Worker: "w-a1", Agent: "codex", Status: "blocked", Location: o.Location{Pane: "pn_deleted_1", Root: "/tmp/proj-a-wt1"}}},
						},
						{
							ID: "t2", Title: "Update Client", Agent: "claude", Status: "succeeded",
							SourceGroupID: "grp-a", SourceGroupRootCode: "D1",
							Attempts: []*o.Dispatch{{
								ID: "d-a2", Worker: "w-a2", Agent: "claude", Status: "succeeded",
								Location: o.Location{Pane: "pn_live_2", Root: "/tmp/proj-a-wt2", Base: "abc1234"},
								Result: &o.Result{
									Status:       "succeeded",
									Summary:      "updated client",
									BaseCommit:   "abc1234",
									ChangedPaths: []string{"client.go"},
									SelfReported: true,
									SystemVerified: &o.VerificationRecord{
										Command:     "go test ./...",
										ExitCode:    0,
										Passed:      true,
										Stale:       true,
										StaleReason: "client.go modified after verify",
									},
									Unresolved: []string{"docs pending"},
								},
							}},
						},
					},
				},
			},
		},
		{
			// Second project intentionally uses identical task ID "t1" and title "Update Interface".
			ProjectRoot:  "/tmp/proj-b",
			ProjectName:  "proj-b",
			Online:       true,
			LastSyncedAt: now.Add(5 * time.Second),
			Runs: []*o.Run{
				{
					ID: "run-b", Title: "Worker B", Status: "blocked",
					Tasks: []*o.Task{
						{
							ID: "t1", Title: "Update Interface", Agent: "gemini", Status: "unknown", Reason: "worker lost after restart",
							Attempts: []*o.Dispatch{{ID: "d-b1", Worker: "w-b1", Agent: "gemini", Status: "unknown"}},
						},
					},
				},
			},
		},
		{
			ProjectRoot:  "/tmp/proj-c",
			ProjectName:  "proj-c",
			Online:       false,
			LastSyncedAt: now,
			SyncError:    "daemon offline",
		},
	}

	// 1. Aggregation deduplicates cleanly without mixing identically named tasks across projects.
	items, offline := AggregateProjectTodos(append(snaps, snaps[0])) // duplicate project snapshot must deduplicate
	if len(offline) != 1 || offline[0].ProjectName != "proj-c" {
		t.Fatalf("offline projects = %+v, want [proj-c]", offline)
	}
	if len(items) != 3 {
		t.Fatalf("aggregated todos = %d, want 3 (got %+v)", len(items), items)
	}
	// Priority ordering: approval -> unknown -> review.
	if items[0].Category != TodoApproval || items[0].ProjectName != "proj-a" ||
		items[1].Category != TodoUnknown || items[1].ProjectName != "proj-b" ||
		items[2].Category != TodoReview || items[2].ProjectName != "proj-a" {
		t.Fatalf("unexpected priority ordering: %+v", items)
	}

	// 2. Filtering by project, assignee, and status/category works independently.
	if got := FilterTodos(items, TodoFilter{Project: "proj-b"}); len(got) != 1 || got[0].Assignee != "gemini" {
		t.Fatalf("project filter failed: %+v", got)
	}
	if got := FilterTodos(items, TodoFilter{Assignee: "claude"}); len(got) != 1 || got[0].Category != TodoReview {
		t.Fatalf("assignee filter failed: %+v", got)
	}
	if got := FilterTodos(items, TodoFilter{Status: "approval"}); len(got) != 1 || got[0].GateID != "gate-1" {
		t.Fatalf("status filter failed: %+v", got)
	}

	// 3. Modal renders offline banner + last sync time + decision ref, and stays actionable while proj-c is offline.
	mgr := core.NewWorkspaceManager(core.ManagerOptions{Root: t.TempDir(), SkipTermPTY: true})
	defer mgr.Close()
	app := New(AppOptions{
		Manager:           mgr,
		CrossProjectTodos: &fakeCrossProjectTodoPort{snaps: snaps},
	})
	defer app.Close()

	app.modalCtrl.openCrossProjectTodos(TodoFilter{})
	drainOnePost(t, app)
	if app.modal == nil || len(app.modal.Items) != 3 {
		t.Fatalf("expected 3 modal todo items, got modal=%+v", app.modal)
	}
	if !strings.Contains(strings.Join(app.modal.BodyLines, " "), "proj-c (offline)") {
		t.Fatalf("expected offline project notice in body lines, got %v", app.modal.BodyLines)
	}
	if !strings.Contains(app.modal.Items[0].Detail, "decision D1") || !strings.Contains(app.modal.Items[0].Detail, "synced ") {
		t.Fatalf("expected decision ref & sync time in detail, got %q", app.modal.Items[0].Detail)
	}

	// 4. Stable PaneUID navigation refuses to jump to an unrelated same-named pane if original pane was deleted.
	p := mgr.NewWorkspaceTabWithKind(core.PaneTerminal)
	p.CustomTitle = "Update Interface"
	if app.modalCtrl.jumpToTodoPaneByUID(items[0], false) {
		t.Fatal("must not jump to unrelated pane with same name when PaneUID was deleted")
	}
	if !strings.Contains(app.toast, "pn_deleted_1") || !strings.Contains(app.toast, "deleted") {
		t.Fatalf("expected deleted-pane warning mentioning PaneUID, got %q", app.toast)
	}

	// 5. taskActions renders verifiable evidence (base commit, changed paths, STALE verification, unresolved, back to group).
	app.modalCtrl.taskActions(snaps[0].Runs[0], snaps[0].Runs[0].Tasks[1])
	body := strings.Join(app.modal.BodyLines, "\n")
	for _, want := range []string{"Base commit: abc1234", "Changed: client.go", "[STALE: client.go modified after verify]", "Unresolved: docs pending"} {
		if !strings.Contains(body, want) {
			t.Fatalf("taskActions body missing %q:\n%s", want, body)
		}
	}
	hasBackToGroup := false
	for _, it := range app.modal.Items {
		if strings.Contains(it.Label, "Back to group discussion (D1)") {
			hasBackToGroup = true
		}
	}
	if !hasBackToGroup {
		t.Fatalf("taskActions missing 'Back to group discussion (D1)' item: %+v", app.modal.Items)
	}

	// 6. Run-level VerificationRecord, failed tasks, and duplicate offline project dedup.
	extraSnaps := []ProjectTodoSnapshot{
		{
			ProjectRoot: "/proj/d", ProjectName: "proj-d", Online: true, LastSyncedAt: now,
			Runs: []*o.Run{{
				ID:           "run-d",
				Status:       "running",
				Verification: &o.VerificationRecord{WhitespaceOK: true, Passed: true, ExitCode: 0, Command: "go test ./..."},
				Tasks: []*o.Task{
					{ID: "t-ok", Title: "Verified Task", Status: "succeeded", Agent: "codex", Attempts: []*o.Dispatch{{ID: "d-ok", Status: "succeeded", Result: &o.Result{Status: "succeeded", SelfReported: true}}}},
					{ID: "t-fail", Title: "Broken Build", Status: "failed", Agent: "claude", Reason: "compile error"},
				},
			}},
		},
		{ProjectRoot: "/proj/off", ProjectName: "proj-off", Online: false},
		{ProjectRoot: "/proj/off", ProjectName: "proj-off", Online: false},
	}
	extraItems, extraOff := AggregateProjectTodos(extraSnaps)
	if len(extraOff) != 1 {
		t.Fatalf("expected deduplicated offline projects=1, got %d", len(extraOff))
	}
	if len(extraItems) != 2 {
		t.Fatalf("expected 2 todos (failed + run-verified), got %+v", extraItems)
	}
	var sawRunVerified, sawFailed bool
	for _, it := range extraItems {
		if it.TaskID == "t-ok" && strings.Contains(it.Detail, "system-verified") {
			sawRunVerified = true
		}
		if it.TaskID == "t-fail" && it.Category == TodoFailed {
			sawFailed = true
		}
	}
	if !sawRunVerified || !sawFailed {
		t.Fatalf("expected run-verified and failed todos, got %+v", extraItems)
	}
}
