package tui

import (
	"context"
	"errors"
	"strings"
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
	gitservice "dodo/internal/git"
	"dodo/internal/group"
	"dodo/internal/inbox"
	o "dodo/internal/orchestration"
)

type stubPaneController struct {
	kind         core.PaneKind
	defaultFocus FocusTarget
	reconciled   bool
	drawn        bool
}

func (s *stubPaneController) Kind() core.PaneKind       { return s.kind }
func (s *stubPaneController) DefaultFocus() FocusTarget { return s.defaultFocus }
func (s *stubPaneController) ReconcileFocus(FocusTarget) FocusTarget {
	s.reconciled = true
	return s.defaultFocus
}
func (s *stubPaneController) Draw(*App, *core.Workspace, *core.Pane, core.Rect, bool) {
	s.drawn = true
}
func (s *stubPaneController) HandleWheel(*App, *core.Workspace, *core.Pane, PaneWheelContext) {}
func (s *stubPaneController) ComposerBuffer(*App, int) *composerBuffer                        { return nil }

func TestPaneControllerRegistryComplete(t *testing.T) {
	t.Parallel()
	app := New(AppOptions{Config: config.Default()})
	kinds := []core.PaneKind{
		core.PaneAgent,
		core.PaneTerminal,
		core.PaneDiff,
		core.PaneFiles,
		core.PaneConfig,
		core.PaneInbox,
		core.PaneGroup,
	}
	for _, k := range kinds {
		ctrl := app.paneController(k)
		if ctrl == nil {
			t.Fatalf("missing PaneController for %q", k)
		}
		if ctrl.Kind() != k {
			t.Fatalf("controller Kind() = %q, want %q", ctrl.Kind(), k)
		}
	}

	// Verify agent & group preserve scroll focus on reconcile.
	if got := app.paneController(core.PaneAgent).ReconcileFocus(FocusAgentLog); got != FocusAgentLog {
		t.Fatalf("agent reconcileFocus(FocusAgentLog) = %v, want FocusAgentLog", got)
	}
	if got := app.paneController(core.PaneGroup).ReconcileFocus(FocusGroupLog); got != FocusGroupLog {
		t.Fatalf("group reconcileFocus(FocusGroupLog) = %v, want FocusGroupLog", got)
	}

	// Verify custom stub controller overrides cleanly (OCP).
	stub := &stubPaneController{kind: core.PaneFiles, defaultFocus: FocusSidebar}
	app.RegisterPaneController(stub)
	if got := app.paneController(core.PaneFiles).ReconcileFocus(FocusDiff); got != FocusSidebar || !stub.reconciled {
		t.Fatalf("custom stub not invoked: got=%v reconciled=%v", got, stub.reconciled)
	}
	app.paneController(core.PaneFiles).Draw(app, nil, nil, core.Rect{}, false)
	if !stub.drawn {
		t.Fatal("expected custom stub Draw to be invoked")
	}
}

func TestTUIWithFakePorts(t *testing.T) {
	t.Parallel()
	gp := &fakeGroupPort{
		groups:  map[string]group.Group{"g1": {ID: "g1", Topic: "old"}},
		version: 7,
	}
	gitp := &fakeGitPort{
		branches: []gitservice.Branch{{Name: "main", Current: true}},
	}
	inp := &fakeInboxPort{
		latestID: 9,
		msgs:     []inbox.Message{{ID: 9, Title: "hello"}},
	}
	catp := &fakeCatalogPort{
		mcps: []config.DiscoveredMCPServer{{ID: "mcp-1"}},
	}
	orchp := &fakeOrchestrationPort{}
	dh := &fakeDaemonHostPort{}

	// Zero core.WorkspaceManager constructed!
	app := New(AppOptions{
		Config:        config.Default(),
		Groups:        gp,
		Git:           gitp,
		Inbox:         inp,
		Catalog:       catp,
		Orchestration: orchp,
		DaemonHost:    dh,
	})

	if app.mgr != nil {
		t.Fatal("expected nil WorkspaceManager in pure fake-port test")
	}
	app.modalCtrl.unarchiveGroup("g1")
	if gp.unarchived != "g1" {
		t.Fatalf("unarchived %q", gp.unarchived)
	}
	app.modalCtrl.openGroupTopicModal("g1", "team")
	if app.modal == nil || app.modal.Input != "old" || app.modal.OnSubmit == nil {
		t.Fatal("expected topic editor prefilled from group port")
	}
	app.modal.OnSubmit(" new ")
	if gp.updatedTopic != "new" {
		t.Fatalf("topic submitted through group port = %q", gp.updatedTopic)
	}
	branches, err := app.gitPort().Branches(context.Background(), "/repo")
	if err != nil || len(branches) != 1 || branches[0].Name != "main" {
		t.Fatalf("gitPort Branches = (%+v, %v)", branches, err)
	}
	if id, msg := app.inboxPort().LatestNotice(); id != 9 || msg == nil || msg.Title != "hello" {
		t.Fatalf("inboxPort LatestNotice = (%d, %+v)", id, msg)
	}
	if mcps := app.catalogPort().DiscoverWorkspaceMCP(context.Background(), "/repo", false); len(mcps) != 1 || mcps[0].ID != "mcp-1" {
		t.Fatalf("catalogPort DiscoverWorkspaceMCP = %+v", mcps)
	}
	if _, err := app.orchPort().Orchestrate(context.Background(), o.Request{Op: "run.list"}); err != nil || len(orchp.calls) != 1 {
		t.Fatalf("orchPort Orchestrate failed: err=%v calls=%d", err, len(orchp.calls))
	}
	app.host.MarkSessionDirty()
	if dh.dirtyCalls != 1 {
		t.Fatalf("daemon host dirtyCalls = %d, want 1", dh.dirtyCalls)
	}
}

type dispatchRecorder struct {
	GroupDispatchPort
	stopped string
}

func (d *dispatchRecorder) StopRoundDispatches(id, ref, alias string) ([]group.Dispatch, error) {
	d.stopped = id
	return nil, nil
}

type prRecorder struct {
	GitPRPort
	number int
}

func (r *prRecorder) ViewPullRequest(_ context.Context, root string, number int) (*gitservice.PullRequest, error) {
	r.number = number
	return &gitservice.PullRequest{}, nil
}
func TestWorkflowsPreferNarrowPorts(t *testing.T) {
	messages := &fakeGroupPort{groups: map[string]group.Group{"g1": {ID: "g1", Name: "team"}}}
	app := New(AppOptions{GroupMessaging: messages})
	defer app.Close()
	app.modalCtrl.unarchiveGroup("g1")
	if messages.unarchived != "g1" {
		t.Fatal("standalone messaging port was bypassed")
	}

	query := &fakeGroupPort{groups: map[string]group.Group{"g1": {ID: "g1", Topic: "read from query"}}}
	dispatch := &dispatchRecorder{}
	pr := &prRecorder{}
	fallback := &fakeGroupPort{}
	mixed := New(AppOptions{Groups: fallback, GroupQuery: query, GroupDispatches: dispatch, GroupMessaging: messages, Git: &fakeGitPort{}, GitPRs: pr})
	defer mixed.Close()
	mixed.modalCtrl.openGroupTopicModal("g1", "team")
	if mixed.modal == nil || mixed.modal.Input != "read from query" {
		t.Fatal("topic did not use query port")
	}
	mixed.modal.OnSubmit("edited")
	mixed.groupCtrl.groupStop("g1", "round", "alias")
	if messages.updatedTopic != "edited" || dispatch.stopped != "g1" || fallback.updatedTopic != "" {
		t.Fatal("group action bypassed injected port")
	}
	mixed.gitCtrl.fetchPRDetail("/repo", "pr-7", 7)
	drainOnePost(t, mixed)
	if pr.number != 7 || mixed.gitCtrl.prStateFor("/repo").details["pr-7"].pr == nil {
		t.Fatal("PR details skipped injected GitPRPort")
	}
}

func TestTUIExitErrorReadableAndFullPostQueueNonBlocking(t *testing.T) {
	t.Parallel()
	app := New(AppOptions{Config: config.Default()})
	defer app.Close()

	// Fill postCh to capacity and verify OnSessionSaveError never blocks.
	for len(app.postCh) < cap(app.postCh) {
		app.postCh <- func() {}
	}
	hooks := app.daemonUIHooks()
	hooks.OnSessionSaveError(errors.New("disk full"))

	// OnSessionExitError records path & recovery hint readable after exit.
	want := &core.SessionExitError{
		Operation: "save",
		Path:      "/tmp/demo/session.json",
		Hint:      "check permissions",
		Err:       errors.New("read-only filesystem"),
	}
	hooks.OnSessionExitError(want)
	got := app.LastSessionExitError()
	if got != want || !strings.Contains(got.Error(), "/tmp/demo/session.json") || !strings.Contains(got.Error(), "check permissions") {
		t.Fatalf("LastSessionExitError() = %+v, want %+v", got, want)
	}
}
