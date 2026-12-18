package tui

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/core"
	"dodo/internal/daemon"
)

func TestProjectSidebarAndClientIsolation(t *testing.T) {
	a, scr, _, root := newTestApp(t, 100, 28)
	a.daemon = &daemon.Server{}
	a.mirror = newMirrorScreen()
	first := &attachedClient{id: 1, projectSwitch: true}
	second := &attachedClient{id: 2, projectSwitch: true}
	a.mirror.clients = []*attachedClient{first, second}
	a.activeClientID = 2
	a.projects.names = map[string]string{root: "dodo"}
	a.drawTopBar()
	if line := screenRegionText(scr, 0, 0, 24, 1); !strings.Contains(line, "dodo") {
		t.Fatalf("header: %q", line)
	}
	a.openTopActionsDropdown(core.Rect{}, a.mgr.ActiveWorkspace(), 0, 0)
	for i, it := range a.modal.Visible {
		if it.Label == "Open Project…" {
			a.activateModalItem(i)
			break
		}
	}
	if a.modal == nil || a.modal.Title != "Open Project" || a.modal.OnSubmit == nil {
		t.Fatal("Menu should open the project path prompt")
	}
	a.dismissAllModals()
	r := core.Rect{Y: 1, W: 24, H: 24}
	live := func(path string) daemon.Project {
		return daemon.Project{Root: path, Socket: "test", Status: daemon.WelcomeResponse{ProtocolVersion: daemon.ProtocolVersion, ProjectSwitch: true}}
	}
	a.projects.rows = []daemon.Project{live(root)}
	if got := a.drawProjectList(r); got != r {
		t.Fatal("single project consumed space")
	}
	beta := filepath.Join(root, "beta")
	if err := os.Mkdir(beta, 0700); err != nil {
		t.Fatal(err)
	}
	p := live(beta)
	p.Status.PendingPermissions = 2
	a.projects.rows = append(a.projects.rows, p, daemon.Project{Root: "/stopped", Recent: true})
	a.ascii = true
	got := a.drawProjectList(r)
	if got.H != r.H-5 {
		t.Fatalf("unexpected height %v", got)
	}
	rendered := screenRegionText(scr, 0, r.Y+got.H, r.W, 5)
	for _, part := range []string{"Projects 3", "dodo", "beta", "!2", "stopped", "+ Open project"} {
		if !strings.Contains(rendered, part) {
			t.Fatalf("missing %s: %s", part, rendered)
		}
	}
	a.projects.collapsed = true
	if a.drawProjectList(r).H != r.H-1 {
		t.Fatal("collapse")
	}
	r.H = 7
	if a.drawProjectList(r) != r {
		t.Fatal("short terminal")
	}
	if !a.executeKeyAction("project.switch") || a.modal == nil || len(a.modal.Items) != 4 {
		t.Fatal("picker")
	}
	if item := a.modal.Items[0]; item.Label != "dodo" || item.Detail != root {
		t.Fatalf("picker lost name or path: %+v", item)
	}
	a.modal.Input = "beta"
	a.modal.refilter()
	if len(a.modal.Visible) == 0 || a.modal.Visible[0].Label != "beta" || !a.activateModalItem(0) || second.switchRoot != beta || first.switchRoot != "" || !a.detachReq {
		t.Fatal("wrong target or client")
	}
	second.switchRoot = ""
	if !a.cycleProject(-1) || second.switchRoot != beta {
		t.Fatal("cycle should skip stopped projects")
	}
	second.projectSwitch = false
	if a.executeKeyAction("project.switch") {
		t.Fatal("legacy client switched")
	}
}

func TestProjectDetachedAgentAttention(t *testing.T) {
	a, _, _, _ := newTestApp(t, 100, 28)
	_, pane := a.mgr.CreateSharedWorkspace("test", core.PaneTerminal)
	for _, state := range []string{"running", "permission", "error", "running", "completed", "running"} {
		pane.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: state, UpdatedAt: time.Now()})
		a.syncDetachedAttention()
		if a.attention.unreadDone[pane.ID] != (state == "completed") || (a.attention.current[pane.ID] == AttentionError) != (state == "error") {
			t.Fatalf("incorrect attention for %s", state)
		}
		stats := a.mgr.GlobalStats()
		if (stats.PendingPermissions > 0) != (state == "permission") || (stats.RunningAgents > 0) != (state == "running") {
			t.Fatalf("%s: %+v", state, stats)
		}
	}
}
