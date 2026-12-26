package app

import (
	"context"
	"strings"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

func TestChromeDeDupNarrowSidebarDropdownAndSpaceButton(t *testing.T) {
	fb := newFakeBackend()
	m, h, _ := newTestWorkbench(t, fb, nil)
	ctx := context.Background()

	// Seed unread inbox, one running agent, one pending permission, and one unread completion.
	m.ops.inboxUnread = 7
	m.unreadDone["pn_files"] = "Files"
	snap := m.Store().Snapshot
	snap.Panes = append([]appport.PaneInfo(nil), snap.Panes...)
	snap.Version++
	for i := range snap.Panes {
		if snap.Panes[i].UID == "pn_agent" {
			snap.Panes[i].AgentTurnActive = true
			snap.Panes[i].AgentState = "thinking"
		}
		if snap.Panes[i].UID == "pn_term" {
			snap.Panes[i].ExternalAgent = "claude"
			snap.Panes[i].ExternalState = "permission"
			snap.Panes[i].PendingPermissions = 1
		}
	}
	h.Send(store.WorkspaceSnapshotMsg{Snapshot: snap})
	h.Draw()

	topRow := h.RowText(0)
	botRow := h.RowText(m.statusBarRect.Y)

	// 1. Inbox, working, approval, and done pills appear ONLY in TopBar top-right (never duplicated beside Menu ▴).
	for _, want := range []string{"✉ 7", "1"} {
		if !strings.Contains(topRow, want) {
			t.Fatalf("expected TopBar to display %q, got %q", want, topRow)
		}
	}
	for _, dupID := range []string{"status:inbox", "status:approvals", "status:working", "status:done", "status:recent_done", "topbar:theme"} {
		for _, tgt := range h.HitMap().Targets() {
			if tgt.ID == dupID {
				t.Fatalf("unexpected duplicate/removed hit target %q in chrome (top=%q bot=%q)", dupID, topRow, botRow)
			}
		}
	}
	if strings.Contains(botRow, "✉") || strings.Contains(botRow, "working") || strings.Contains(botRow, "⚠") {
		t.Fatalf("bottom StatusBar must not duplicate inbox/running/approval indicators beside Menu: %q", botRow)
	}

	// 2. Sidebar footer uses "+ Space" instead of "+ New Workspace".
	view := h.ViewText()
	if !strings.Contains(view, "+ Space") || strings.Contains(view, "+ New Workspace") {
		t.Fatalf("expected sidebar footer to show '+ Space' instead of '+ New Workspace':\n%s", view)
	}

	// 3. Wide sidebar shows inline Spaces/Agents/Groups; narrow sidebar collapses into dropdown.
	m.store.SetSidebarWidth(34)
	h.Draw()
	wideHdr := h.RowText(1)
	if !strings.Contains(wideHdr, "Spaces") || !strings.Contains(wideHdr, "Agents") || !strings.Contains(wideHdr, "Groups") {
		t.Fatalf("wide sidebar should show inline Spaces/Agents/Groups tabs, got %q", wideHdr)
	}

	m.store.SetSidebarWidth(20)
	h.Draw()
	narrowHdr := h.RowText(1)
	if !strings.Contains(narrowHdr, "Spaces ▾") {
		t.Fatalf("narrow sidebar should collapse tabs into 'Spaces ▾' dropdown, got %q", narrowHdr)
	}
	var dropX, dropY int
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "sidebar:mode:dropdown" {
			dropX, dropY = tgt.Rect.X+1, tgt.Rect.Y
			break
		}
	}
	if dropX == 0 && dropY == 0 {
		t.Fatal("expected sidebar:mode:dropdown hit target in narrow sidebar")
	}
	h.SendMouse(dropX, dropY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(dropX, dropY, tcell.ButtonNone, tcell.ModNone)
	if m.ActiveOverlay() != "menu" || m.contextMenu.Title != "View" {
		t.Fatalf("clicking narrow sidebar dropdown should open View menu, got overlay=%q title=%q", m.ActiveOverlay(), m.contextMenu.Title)
	}
	// Down -> Agents, Enter -> switches mode to Agents and updates dropdown label.
	h.SendKey(tcell.KeyDown, 0, tcell.ModNone)
	h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	h.DrainCmds(ctx)
	h.Draw()
	if m.sidebarMode != sidebarModeAgents {
		t.Fatalf("expected sidebarModeAgents after selecting Agents from dropdown, got %v", m.sidebarMode)
	}
	if !strings.Contains(h.RowText(1), "Agents") || !strings.Contains(h.RowText(1), "▾") {
		t.Fatalf("narrow sidebar dropdown should reflect active Agents mode, got %q", h.RowText(1))
	}
}

func TestLiveRunningStatusDetectionAndEventRefresh(t *testing.T) {
	// 1. Store event filter must refresh WorkspaceSnapshot on all agent/external_agent/review/git lifecycle events.
	for _, evType := range []string{
		"agent.turn_start", "agent.turn_end", "agent.permission", "agent.permission_resolved",
		"agent.error", "external_agent.hook", "review.updated", "git.updated",
	} {
		if !store.NeedsWorkspaceRefresh(appport.EventEnvelope{Type: evType}) {
			t.Fatalf("NeedsWorkspaceRefresh(%q) = false, want true", evType)
		}
	}

	// 2. Real-time AgentStreamMsg updates TopBar running & approval counts without waiting for snapshot refresh,
	//    and never double-counts a permission-blocked agent as simultaneously running.
	fb := newFakeBackend()
	for i := range fb.snap.Panes {
		fb.snap.Panes[i].PendingPermissions = 0
		fb.snap.Panes[i].AgentTurnActive = false
		fb.snap.Panes[i].AgentState = "idle"
	}
	m, h, _ := newTestWorkbench(t, fb, nil)
	h.Draw()

	if perms, running, _, _ := m.globalLiveCounts(); perms != 0 || running != 0 {
		t.Fatalf("expected 0 perms and 0 running at idle rest, got perms=%d running=%d", perms, running)
	}

	// Turn starts via stream meta (State="thinking", TurnActive=true).
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn_agent",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn_agent",
			Revision: 2,
			Kind:     "meta",
			Meta:     &appport.AgentMetaDelta{TurnActive: true, State: "thinking"},
		},
	})
	if perms, running, _, _ := m.globalLiveCounts(); perms != 0 || running != 1 {
		t.Fatalf("after turn start meta: got perms=%d running=%d, want 0, 1", perms, running)
	}
	h.Draw()
	hasWorkingPill := false
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "topbar:working" {
			hasWorkingPill = true
		}
	}
	if !hasWorkingPill {
		t.Fatalf("expected topbar:working pill when agent turn starts via stream:\n%s", h.RowText(0))
	}
	// Sidebar pane row must mark running native agent even when AgentState=="thinking".
	rows := m.buildSidebarRows()
	foundRunningRow := false
	for _, r := range rows {
		if r.PaneUID == "pn_agent" && r.PaneState == "running" {
			foundRunningRow = true
		}
	}
	if !foundRunningRow {
		t.Fatalf("expected sidebar row for running native agent to have PaneState='running', got %+v", rows)
	}

	// Permission arrives while TurnActive is still true -> transitions cleanly from working -> approval (no double count).
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn_agent",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn_agent",
			Revision: 3,
			Kind:     "permissions",
			Permissions: []appport.PermissionItem{{
				ID: "p1", ToolName: "execute", Title: "Run tests",
			}},
		},
	})
	if perms, running, _, _ := m.globalLiveCounts(); perms != 1 || running != 0 {
		t.Fatalf("while waiting on permission: got perms=%d running=%d, want 1, 0", perms, running)
	}

	// Permission resolved -> resumes working cleanly.
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn_agent",
		Event: appport.AgentStreamEvent{
			PaneUID:     "pn_agent",
			Revision:    4,
			Kind:        "permissions",
			Permissions: nil,
		},
	})
	if perms, running, _, _ := m.globalLiveCounts(); perms != 0 || running != 1 {
		t.Fatalf("after permission resolved: got perms=%d running=%d, want 0, 1", perms, running)
	}

	// Turn ends -> returns cleanly to 0 running.
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn_agent",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn_agent",
			Revision: 5,
			Kind:     "meta",
			Meta:     &appport.AgentMetaDelta{TurnActive: false, State: "ready"},
		},
	})
	if perms, running, _, _ := m.globalLiveCounts(); perms != 0 || running != 0 {
		t.Fatalf("after turn end: got perms=%d running=%d, want 0, 0", perms, running)
	}

	// Plain busy shell or exited pane must never count as a running agent.
	if isPaneRunning(appport.PaneInfo{Kind: "terminal", State: "busy"}) {
		t.Fatal("plain busy shell must not count as running agent")
	}
	if isPaneRunning(appport.PaneInfo{Kind: "terminal", ExternalAgent: "codex", ExternalState: "running", Exited: true}) {
		t.Fatal("exited terminal must not count as running agent")
	}
	if !isPaneRunning(appport.PaneInfo{Kind: "terminal", ExternalAgent: "codex", ExternalState: "running"}) {
		t.Fatal("hook-reported running external agent must count as running")
	}
	// Stale external hook when PTY has already settled back to idle must not count as running.
	if isPaneRunning(appport.PaneInfo{Kind: "terminal", State: "idle", ExternalAgent: "claude", ExternalState: "running"}) {
		t.Fatal("stale external hook with terminal State=idle must not count as running")
	}
	_ = runtime.QuitMsg{}
}

func TestReviewRegressionsStaleSnapshotScreenOSC99SidebarHoverAndOpsFilter(t *testing.T) {
	fb := newFakeBackend()
	for i := range fb.snap.Panes {
		fb.snap.Panes[i].PendingPermissions = 0
		fb.snap.Panes[i].AgentTurnActive = false
		fb.snap.Panes[i].AgentState = "idle"
	}
	m, h, _ := newTestWorkbench(t, fb, nil)
	h.Draw()

	// 1. Live stream marks pn_agent TurnActive=true, then a stale in-flight snapshot (Seq=1 < minSeq)
	//    arrives with TurnActive=false: must NOT flip back to idle or fire a false "Completed" alert!
	staleSeq := m.store.NextRefreshSeq()
	h.Send(store.AgentStreamMsg{
		PaneUID: "pn_agent",
		Event: appport.AgentStreamEvent{
			PaneUID:  "pn_agent",
			Revision: 5,
			Kind:     "meta",
			Meta:     &appport.AgentMetaDelta{TurnActive: true, State: "thinking"},
		},
	})
	staleSnap := fb.snap
	staleSnap.Version++
	h.Send(store.WorkspaceSnapshotMsg{Seq: staleSeq, Snapshot: staleSnap})
	if _, running, _, _ := m.globalLiveCounts(); running != 1 {
		t.Fatalf("stale snapshot must not clobber live TurnActive=true, got running=%d", running)
	}
	if len(m.unreadDone) != 0 {
		t.Fatalf("stale snapshot must not fire false Completed alert, got %+v", m.unreadDone)
	}

	// 2. GNU screen passthrough for Kitty OSC 99 must use BEL (\x07), never ESC\ inside DCS.
	t.Setenv("TMUX", "")
	t.Setenv("STY", "12345.pts-0.host")
	t.Setenv("KITTY_WINDOW_ID", "1")
	seq := encodeDesktopNotification("Done", "Build ok")
	if !strings.HasPrefix(seq, "\x1bP") || strings.Contains(seq, "\x1b\\\x1b\\") || !strings.Contains(seq, "\x07\x1b\\") {
		t.Fatalf("GNU screen Kitty OSC 99 should use BEL inside DCS chunks, got %q", seq)
	}

	// 3. Sidebar hover '×' stays visible when hovering the close hit ID.
	m.hoverHitID = "sidebar:close:pane:pn_agent"
	if !m.isSidebarRowHovered(sidebarRow{ID: "sidebar:pane:pn_agent", Kind: sidebarRowPane, PaneUID: "pn_agent"}) {
		t.Fatal("hovering sidebar:close:pane:<uid> must keep row hovered so '×' does not vanish")
	}

	// 4. Ops modal toast filter handles 'q' and Esc without closing the Ops modal.
	m.openToastsModal()
	m.ops.toastFiltering = true
	h.SendKey(tcell.KeyRune, 'q', tcell.ModNone)
	if m.ActiveOverlay() != "ops" || m.ops.toastFilter != "q" {
		t.Fatalf("'q' in toast filter should append 'q' and keep Ops modal open; overlay=%q filter=%q", m.ActiveOverlay(), m.ops.toastFilter)
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if m.ActiveOverlay() != "ops" || m.ops.toastFiltering {
		t.Fatalf("Esc in toast filter should exit filter mode without closing Ops modal; overlay=%q filtering=%v", m.ActiveOverlay(), m.ops.toastFiltering)
	}
}
