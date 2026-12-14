package core

import (
	"context"
	"fmt"
	"io"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/terminal"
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

func TestAGYHooksDoNotContaminateIdleSiblingPane(t *testing.T) {
	dir := t.TempDir()
	mgr := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		SkipTermPTY: true,
	})
	defer mgr.Close()

	paneA := mgr.NewWorkspaceTabWithKind(PaneTerminal)
	if paneA == nil {
		t.Fatal("expected paneA")
	}
	paneB, err := mgr.SplitActive(SplitHorizontal, PaneTerminal)
	if err != nil || paneB == nil {
		t.Fatalf("expected paneB, err=%v", err)
	}

	// Attach pipe sessions so progress/autonomous cleanup is also exercised.
	sessA := terminal.NewPipeSession(io.Discard, 80, 24, nil)
	defer sessA.Close()
	sessB := terminal.NewPipeSession(io.Discard, 80, 24, nil)
	defer sessB.Close()
	if tabA := paneA.ActiveTerminal(); tabA != nil {
		tabA.Session = sessA
	}
	if tabB := paneB.ActiveTerminal(); tabB != nil {
		tabB.Session = sessB
	}

	// Both panes have idle AGY in foreground.
	idleAGY := func() *DetectedTerminalAgent {
		return &DetectedTerminalAgent{
			Agent:         "agy",
			AgentName:     "Antigravity",
			Foreground:    "agy",
			Running:       false,
			CommandActive: true,
			UpdatedAt:     time.Now(),
		}
	}
	paneA.SetDetectedAgent(idleAGY())
	paneB.SetDetectedAgent(idleAGY())

	// Case 1: Missing DODO_PANE_ID (Target == ""), Pane B starts conv-B.
	mgr.FocusPane(paneB.ID)
	if _, err := mgr.muxHook(context.Background(), daemon.MuxHookRequest{
		Agent:     "agy",
		Event:     "PreInvocation",
		SessionID: "conv-B",
		CWD:       dir,
	}); err != nil {
		t.Fatalf("PreInvocation conv-B: %v", err)
	}
	if extB := paneB.ExternalAgentStatus(); extB == nil || extB.State != "running" || extB.SessionID != "conv-B" {
		t.Fatalf("expected paneB running conv-B, got %+v", extB)
	}
	if extA := paneA.ExternalAgentStatus(); extA != nil {
		t.Fatalf("expected paneA untouched, got %+v", extA)
	}

	// User clicks/focuses idle Pane A while Pane B is still running.
	mgr.FocusPane(paneA.ID)
	sessB.Feed([]byte("\x1b]9;4;3\x07")) // indeterminate OSC 9;4 on Pane B
	if _, err := mgr.muxHook(context.Background(), daemon.MuxHookRequest{
		Agent:     "agy",
		Event:     "PreToolUse",
		Tool:      "read_file",
		SessionID: "conv-B",
		CWD:       dir,
	}); err != nil {
		t.Fatalf("PreToolUse conv-B: %v", err)
	}
	if extA := paneA.ExternalAgentStatus(); extA != nil {
		t.Fatalf("focusing paneA must NOT attract conv-B hooks onto paneA: %+v", extA)
	}
	if extB := paneB.ExternalAgentStatus(); extB == nil || extB.State != "running" || extB.Tool != "read_file" {
		t.Fatalf("expected paneB to receive conv-B PreToolUse, got %+v", extB)
	}

	// Stop for conv-B must settle Pane B and clear stale OSC 9;4 progress.
	if _, err := mgr.muxHook(context.Background(), daemon.MuxHookRequest{
		Agent:     "agy",
		Event:     "Stop",
		SessionID: "conv-B",
		CWD:       dir,
	}); err != nil {
		t.Fatalf("Stop conv-B: %v", err)
	}
	if extB := paneB.ExternalAgentStatus(); extB == nil || extB.State != "completed" {
		t.Fatalf("expected paneB completed after Stop, got %+v", extB)
	}
	if prog := sessB.ProgressState().State; prog != terminal.ProgressHidden {
		t.Fatalf("expected Stop hook to clear OSC 9;4 progress, got %v", prog)
	}
	if extA := paneA.ExternalAgentStatus(); extA != nil {
		t.Fatalf("expected paneA still untouched after conv-B Stop, got %+v", extA)
	}

	// Case 2: Shared backend daemon inherited stale DODO_PANE_ID=%paneA
	// (TargetFromEnv=true) while Pane A holds conv-A (idle) and Pane B runs conv-B2.
	paneA.SetExternalAgent(&ExternalAgentStatus{
		Agent:     "agy",
		State:     "idle",
		SessionID: "conv-A",
		UpdatedAt: time.Now(),
	})
	paneB.SetExternalAgent(nil)
	mgr.FocusPane(paneB.ID)
	if _, err := mgr.muxHook(context.Background(), daemon.MuxHookRequest{
		Target:        fmt.Sprintf("%%%d", paneA.ID),
		TargetFromEnv: true,
		Agent:         "agy",
		Event:         "PreInvocation",
		SessionID:     "conv-B2",
		CWD:           dir,
	}); err != nil {
		t.Fatalf("shared-daemon PreInvocation conv-B2: %v", err)
	}
	if extA := paneA.ExternalAgentStatus(); extA == nil || extA.State != "idle" || extA.SessionID != "conv-A" {
		t.Fatalf("expected idle paneA (conv-A) not to be contaminated by conv-B2, got %+v", extA)
	}
	if extB := paneB.ExternalAgentStatus(); extB == nil || extB.State != "running" || extB.SessionID != "conv-B2" {
		t.Fatalf("expected paneB to receive conv-B2, got %+v", extB)
	}

	// Case 3: Pane A is actively running conv-A and focused while shared daemon
	// delivers conv-B3 with stale DODO_PANE_ID=%paneA -> must route to Pane B
	// without clobbering conv-A on Pane A.
	paneA.SetExternalAgent(&ExternalAgentStatus{
		Agent:     "agy",
		State:     "running",
		SessionID: "conv-A",
		UpdatedAt: time.Now(),
	})
	paneB.SetExternalAgent(nil)
	mgr.FocusPane(paneA.ID)
	if _, err := mgr.muxHook(context.Background(), daemon.MuxHookRequest{
		Target:        fmt.Sprintf("%%%d", paneA.ID),
		TargetFromEnv: true,
		Agent:         "agy",
		Event:         "PreInvocation",
		SessionID:     "conv-B3",
		CWD:           dir,
	}); err != nil {
		t.Fatalf("shared-daemon PreInvocation conv-B3: %v", err)
	}
	if extA := paneA.ExternalAgentStatus(); extA == nil || extA.State != "running" || extA.SessionID != "conv-A" {
		t.Fatalf("expected running paneA (conv-A) not clobbered by conv-B3, got %+v", extA)
	}
	if extB := paneB.ExternalAgentStatus(); extB == nil || extB.State != "running" || extB.SessionID != "conv-B3" {
		t.Fatalf("expected paneB to receive conv-B3, got %+v", extB)
	}
}
