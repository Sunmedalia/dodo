package tui

import (
	"testing"

	"dodo/internal/config"
	"dodo/internal/core"
)

type stubWorkspaceListPort struct {
	WorkspaceListPort
	root      string
	branchSum core.BranchDisplaySummary
}

func (s *stubWorkspaceListPort) Root() string                               { return s.root }
func (s *stubWorkspaceListPort) BranchSummary(int) core.BranchDisplaySummary { return s.branchSum }
func (s *stubWorkspaceListPort) WorkspaceStatuses() []core.WorkspaceStatus   { return nil }

type stubViewSnapshotPort struct {
	ViewSnapshotPort
	snap core.ViewSnapshot
}

func (s *stubViewSnapshotPort) ViewSnapshotFor(_, _ int) core.ViewSnapshot { return s.snap }

type stubPopupPort struct {
	PopupPort
	hiddenWS int
	closedWS int
}

func (s *stubPopupPort) HidePopup(wsID int) bool {
	s.hiddenWS = wsID
	return true
}

func (s *stubPopupPort) ClosePopup(wsID int) bool {
	s.closedWS = wsID
	return true
}

type stubAgentPanePort struct {
	AgentPanePort
	snap       core.AgentSnapshot
	cancelled  bool
	autoVerify string
}

func (s *stubAgentPanePort) Snapshot() core.AgentSnapshot       { return s.snap }
func (s *stubAgentPanePort) Revision() uint64                   { return 1 }
func (s *stubAgentPanePort) Cancel()                            { s.cancelled = true }
func (s *stubAgentPanePort) SetAutoVerify(policy string) error  { s.autoVerify = policy; return nil }
func (s *stubAgentPanePort) AutoVerify() string                 { return s.autoVerify }

func TestSplitISPPortsAndControllerOwnership(t *testing.T) {
	t.Parallel()

	wsList := &stubWorkspaceListPort{
		root:      "/proj/narrow",
		branchSum: core.BranchDisplaySummary{WorkspaceID: 3, Root: "/proj/narrow", Branch: "feat/isp"},
	}
	viewSnap := &stubViewSnapshotPort{
		snap: core.ViewSnapshot{WSID: 3, TabID: 1},
	}
	popups := &stubPopupPort{}

	app := New(AppOptions{
		Config:        config.Default(),
		WorkspaceList: wsList,
		ViewSnapshot:  viewSnap,
		Popup:         popups,
	})
	defer app.Close()

	if app.gitCtrl == nil || app.settingsCtrl == nil || app.groupCtrl == nil ||
		app.modalCtrl == nil || app.agentCtrl == nil || app.diffCtrl == nil ||
		app.termUI == nil || app.filesCtrl == nil || app.inboxCtrl == nil ||
		app.composerCtrl == nil || app.projectsCtrl == nil {
		t.Fatal("expected all domain controllers to be initialized on App")
	}

	if got := wsListPort(app); got != wsList {
		t.Fatalf("wsListPort did not return injected narrow WorkspaceListPort")
	}
	if got := viewSnapPort(app); got != viewSnap {
		t.Fatalf("viewSnapPort did not return injected narrow ViewSnapshotPort")
	}
	if got := popupPort(app); got != popups {
		t.Fatalf("popupPort did not return injected narrow PopupPort")
	}
	if root := app.activeWorkspaceRoot(); root != "/proj/narrow" {
		t.Fatalf("activeWorkspaceRoot() = %q, want /proj/narrow", root)
	}
	if !popupPort(app).HidePopup(3) || popups.hiddenWS != 3 {
		t.Fatalf("expected narrow PopupPort.HidePopup to record wsID=3, got %d", popups.hiddenWS)
	}

	ag := &stubAgentPanePort{snap: core.AgentSnapshot{AgentName: "dodo", IsNative: true}}
	if ok := app.modalCtrl.applyVerifyPreference(ag, "always"); !ok || ag.AutoVerify() != "always" {
		t.Fatalf("expected AgentPanePort.SetAutoVerify to apply without concrete *core.AgentController; ok=%v got=%q", ok, ag.AutoVerify())
	}
}
