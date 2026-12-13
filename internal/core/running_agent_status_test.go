package core

import (
	"testing"
	"time"

	"dodo/internal/config"
)

func TestSessionStartHookIsIdleNotRunning(t *testing.T) {
	for _, ev := range []string{"SessionStart", "session_start"} {
		cls := ClassifyExternalHookEvent(ev, "", "", nil)
		if cls.State != "idle" {
			t.Fatalf("ClassifyExternalHookEvent(%q) state = %q, want idle", ev, cls.State)
		}
	}
}

func TestIdleTerminalPaneIsNotBusyAndDetectedAgentPopulatesSidebarStatus(t *testing.T) {
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	termPane := mgr.NewWorkspaceTabWithKind(PaneTerminal)
	if termPane == nil {
		t.Fatal("expected terminal tab pane")
	}
	wsID, tabID := mgr.ActiveWorkspaceTabID()

	// Fresh idle terminal tab must NOT be reported as busy or running.
	if mgr.PaneBusy(termPane.ID) {
		t.Fatal("expected idle terminal pane not to be busy")
	}
	if mgr.TabActivity(wsID, tabID) {
		t.Fatal("expected idle terminal tab not to have activity")
	}
	statuses := mgr.WorkspaceStatuses()
	if statuses[0].RunningCount != 0 {
		t.Fatalf("expected RunningCount=0 on fresh idle terminal tab, got %d", statuses[0].RunningCount)
	}

	// Detected agent sitting idle in foreground: appears in tab/pane status with agent name,
	// does NOT spin as running, and does mark busy only when external/command is running.
	termPane.SetDetectedAgent(&DetectedTerminalAgent{
		Agent:         "omp",
		AgentName:     "OMP",
		Foreground:    "omp",
		Running:       false,
		CommandActive: true,
		UpdatedAt:     time.Now(),
	})
	statuses = mgr.WorkspaceStatuses()
	var foundTab *WorkspaceTabStatus
	for i := range statuses[0].Tabs {
		if statuses[0].Tabs[i].ID == tabID {
			foundTab = &statuses[0].Tabs[i]
			break
		}
	}
	if foundTab == nil {
		t.Fatal("expected terminal tab in WorkspaceStatuses")
	}
	if foundTab.Title != "OMP" {
		t.Fatalf("expected auto tab title OMP for detected agent, got %q", foundTab.Title)
	}
	if foundTab.RunningCount != 0 {
		t.Fatalf("expected idle detected agent RunningCount=0, got %d", foundTab.RunningCount)
	}
	if len(foundTab.Panes) != 1 || foundTab.Panes[0].AgentName != "OMP" || foundTab.Panes[0].State != "idle" {
		t.Fatalf("unexpected PaneStatus for idle OMP: %+v", foundTab.Panes)
	}

	// Now mark agent actively running -> RunningCount=1 and PaneBusy=true.
	termPane.SetExternalAgent(&ExternalAgentStatus{
		Agent:     "claude",
		State:     "running",
		Tool:      "Bash",
		UpdatedAt: time.Now(),
	})
	if !mgr.PaneBusy(termPane.ID) || !mgr.TabActivity(wsID, tabID) {
		t.Fatal("expected running external agent to mark pane and tab busy")
	}
	statuses = mgr.WorkspaceStatuses()
	if statuses[0].RunningCount != 1 {
		t.Fatalf("expected RunningCount=1 for running agent, got %d", statuses[0].RunningCount)
	}
}
