package tui

import (
	"encoding/json"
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
	if len(a.modal.Visible) == 0 || a.modal.Visible[0].Label != "beta" || !a.activateModalItem(0) || second.switchRoot != daemon.CanonicalPath(beta) || first.switchRoot != "" || !a.detachReq {
		t.Fatal("wrong target or client")
	}
	second.switchRoot = ""
	if !a.cycleProject(-1) || second.switchRoot != daemon.CanonicalPath(beta) {
		t.Fatal("cycle should skip stopped projects")
	}
	second.projectSwitch = false
	if a.executeKeyAction("project.switch") {
		t.Fatal("legacy client switched")
	}
	a.dismissAllModals()
	a.openProject()
	if a.modal != nil {
		t.Fatal("legacy client should not open project modal")
	}
	// Truncated sidebar list (>5 projects) shows an "All N projects…" picker entry.
	second.projectSwitch = true
	a.projects.collapsed = false
	a.projects.rows = nil
	for i := 0; i < 6; i++ {
		p := live(filepath.Join(root, "p"+string(rune('a'+i))))
		if i == 0 {
			p.Root = root
		}
		a.projects.rows = append(a.projects.rows, p)
	}
	r = core.Rect{Y: 1, W: 24, H: 24}
	got = a.drawProjectList(r)
	rendered = screenRegionText(scr, 0, r.Y+got.H, r.W, r.H-got.H)
	if !strings.Contains(rendered, "All 6 projects") {
		t.Fatalf("expected truncated footer link, got: %q", rendered)
	}
}

func TestProjectDetachedAgentAttention(t *testing.T) {
	a, _, _, _ := newTestApp(t, 100, 28)
	_, pane := a.mgr.CreateSharedWorkspace("test", core.PaneTerminal)
	// Already-completed pane seen for the first time while detached must not
	// false-positive as unread on subsequent ticks.
	oldDone := time.Now().Add(-time.Minute)
	pane.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "completed", UpdatedAt: oldDone})
	a.syncDetachedAttention()
	a.syncDetachedAttention()
	if a.attention.unreadDone[pane.ID] {
		t.Fatal("pre-existing completed pane must not trigger unreadDone while detached")
	}
	for _, state := range []string{"running", "permission", "error", "running", "completed", "running"} {
		pane.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: state, UpdatedAt: time.Now()})
		a.syncDetachedAttention()
		if a.attention.unreadDone[pane.ID] != (state == "completed") || (a.attention.current[pane.ID] == AttentionError) != (state == "error") {
			t.Fatalf("incorrect attention for %s", state)
		}
		if state == "completed" {
			lbl, targetID, unread := a.topBarDoneNotice()
			if !unread || targetID != pane.ID || !strings.Contains(lbl, "codex") {
				t.Fatalf("detached completion lost agent metadata: label=%q id=%d unread=%t", lbl, targetID, unread)
			}
		}
		stats := a.mgr.GlobalStats()
		if (stats.PendingPermissions > 0) != (state == "permission") || (stats.RunningAgents > 0) != (state == "running") {
			t.Fatalf("%s: %+v", state, stats)
		}
	}
}

func TestProjectToastAndPickerRefreshIndependent(t *testing.T) {
	a, _, _, root := newTestApp(t, 120, 35)
	a.cfg.MultiClientMode = "independent"
	a.daemon = &daemon.Server{}
	a.mirror = newMirrorScreen()
	first := &attachedClient{id: 1, projectSwitch: true, width: 120, height: 35}
	second := &attachedClient{id: 2, projectSwitch: true, width: 120, height: 35}
	a.mirror.clients = []*attachedClient{first, second}
	a.ensureClientView(first)
	a.ensureClientView(second)

	a.toastForClient(first.id, "Project switch failed: nope")
	if first.view.toast != "Project switch failed: nope" || second.view.toast != "" {
		t.Fatalf("targeted toast leaked or missed: first=%q second=%q", first.view.toast, second.view.toast)
	}

	a.withClientView(first, func() {
		a.projectPicker(switchProjects)
		a.modal.Input = "gamma"
		a.modal.refilter()
	})
	if first.view.modal == nil || len(first.view.modal.Visible) != 0 {
		t.Fatalf("expected empty filtered picker before refresh: %+v", first.view.modal)
	}
	gamma := filepath.Join(root, "gamma")
	a.projects.rows = []daemon.Project{
		{Root: root, Socket: "s1", Status: daemon.WelcomeResponse{ProtocolVersion: daemon.ProtocolVersion, ProjectSwitch: true}},
		{Root: gamma, Socket: "s2", Status: daemon.WelcomeResponse{ProtocolVersion: daemon.ProtocolVersion, ProjectSwitch: true}},
	}
	a.projects.names = map[string]string{root: "dodo", gamma: "gamma"}
	first.view.modal.Loading = true
	a.syncOpenProjectPickers(false)
	if first.view.modal.Loading {
		t.Fatal("failed refresh must clear picker loading state")
	}
	a.syncOpenProjectPickers(true)
	if len(first.view.modal.Visible) != 1 || first.view.modal.Visible[0].Label != "gamma" {
		t.Fatalf("open picker did not live-refresh: %+v", first.view.modal.Visible)
	}
	// Selection stays on the same project when new rows are inserted before it.
	a.withClientView(first, func() {
		a.modal.Input = ""
		a.modal.refilter()
		a.modal.Selected = 1 // gamma
	})
	alpha := filepath.Join(root, "alpha")
	a.projects.rows = []daemon.Project{
		{Root: alpha, Socket: "s0", Status: daemon.WelcomeResponse{ProtocolVersion: daemon.ProtocolVersion, ProjectSwitch: true}},
		{Root: root, Socket: "s1", Status: daemon.WelcomeResponse{ProtocolVersion: daemon.ProtocolVersion, ProjectSwitch: true}},
		{Root: gamma, Socket: "s2", Status: daemon.WelcomeResponse{ProtocolVersion: daemon.ProtocolVersion, ProjectSwitch: true}},
	}
	a.projects.names[alpha] = "alpha"
	a.syncOpenProjectPickers(true)
	if first.view.modal.Visible[first.view.modal.Selected].Detail != gamma {
		t.Fatalf("picker selection drifted on refresh: got %+v", first.view.modal.Visible[first.view.modal.Selected])
	}
}

func TestProjectViewRoundTripAndIsolation(t *testing.T) {
	a, _, _, _ := newTestApp(t, 120, 35)
	a.cfg.MultiClientMode = "independent"
	a.mirror = newMirrorScreen()
	first, other := &attachedClient{id: 1, width: 120, height: 35}, &attachedClient{id: 2, width: 120, height: 35}
	a.mirror.clients = []*attachedClient{first, other}
	ws1, tab1 := a.mgr.ActiveViewContext()
	_, tab2 := a.mgr.NewWorkspaceTabIn(ws1, core.PaneTerminal, false)
	ws2, _ := a.mgr.CreateSharedWorkspace("second", core.PaneTerminal)
	cv := a.ensureClientView(first)
	cv.wsID = ws1
	cv.tabByWS[ws1] = tab2
	cv.tabByWS[ws2.ID] = ws2.WorkspaceTab.ID
	key := sidebarTabKey{ws1, tab2}
	a.withClientView(first, func() {
		a.sidebarOpen = true
		a.sidebarManual = true
		a.sidebarWidth = 33
		a.sidebarAgents = true
		a.sidebarExpanded[ws1] = true
		a.sidebarTabExpanded[key] = true
		a.projects.collapsed = true
		a.focus = FocusSidebar
	})
	a.withClientView(other, func() {
		if a.sidebarExpanded[ws1] || a.sidebarTabExpanded[key] || a.projects.collapsed || a.sidebarAgents {
			t.Fatal("sidebar state leaked to another client")
		}
	})
	state := cv.projectView()
	state.Tabs[999999] = tab1
	raw, err := json.Marshal(daemon.DetachPayload{ViewWorkspace: ws1, ViewTab: tab2, ProjectView: state})
	if err != nil {
		t.Fatal(err)
	}
	var notice daemon.DetachPayload
	if err := json.Unmarshal(raw, &notice); err != nil {
		t.Fatal(err)
	}
	restored := &attachedClient{id: 3, width: 120, height: 35}
	a.restoreProjectView(restored, daemon.AttachConnection{ViewWorkspace: notice.ViewWorkspace, ViewTab: notice.ViewTab, ProjectView: notice.ProjectView})
	got := restored.view
	if got.wsID != ws1 || got.tabByWS[ws1] != tab2 || got.tabByWS[ws2.ID] != ws2.WorkspaceTab.ID || got.tabByWS[999999] != 0 {
		t.Fatalf("incorrect tab restore: %v", got.tabByWS)
	}
	if got.focus != FocusSidebar || !got.sidebarOpen || !got.sidebarManual || got.sidebarWidth != 33 || !got.sidebarAgents || !got.projectsCollapsed || !got.sidebarExpanded[ws1] || !got.sidebarTabExpanded[key] {
		t.Fatal("independent navigation state lost")
	}
}

func TestProjectWorktreeQualifiers(t *testing.T) {
	a, scr, _, root := newTestApp(t, 120, 35)
	a.daemon = &daemon.Server{}
	a.mirror = newMirrorScreen()
	a.mirror.clients = []*attachedClient{{id: 1, projectSwitch: true}}
	other := filepath.Join(root, "wt")
	writeHead := func(dir, branch string) {
		t.Helper()
		if err := os.MkdirAll(filepath.Join(dir, ".git"), 0700); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, ".git", "HEAD"), []byte("ref: refs/heads/"+branch+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	writeHead(root, "main")
	writeHead(other, "fix-auth")
	a.projects.names = map[string]string{root: "dodo", other: "dodo"}
	a.projects.rows = []daemon.Project{{Root: root}, {Root: other}}
	a.projects.qualifiers = projectQualifiers(a.projects.rows, a.projects.names)
	r := core.Rect{X: 0, Y: 1, H: 25, W: 24}
	got := a.drawProjectList(r)
	text := screenRegionText(scr, 0, r.Y+got.H, r.W, r.H-got.H)
	if strings.Count(text, "dodo") != 2 || !strings.Contains(text, "main") || !strings.Contains(text, "fix-auth") {
		t.Fatalf("same project names need branches: %q", text)
	}
	writeHead(other, "main")
	labels := projectQualifiers(a.projects.rows, a.projects.names)
	if labels[root] == labels[other] || labels[other] != "wt" {
		t.Fatalf("identical branch fallback: %v", labels)
	}
}
