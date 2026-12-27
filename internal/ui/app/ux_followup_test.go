package app

import (
	"context"
	"fmt"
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

	// 2. Redundant sidebar bottom footer dock (+ Space / + Tab / ⚙) is removed in both stacked & tabs layouts.
	view := h.ViewText()
	for _, forbidden := range []string{"+ Space", "+ Tab", "+ New Workspace", "⚙"} {
		if strings.Contains(view, forbidden) {
			t.Fatalf("sidebar must not render redundant footer button %q:\n%s", forbidden, view)
		}
	}

	// 3. Tabs layout: wide sidebar shows inline Spaces/Agents/Groups; narrow sidebar collapses into dropdown.
	m.sidebarLayout = sidebarLayoutTabs
	m.store.SetSidebarWidth(34)
	h.Draw()
	wideHdr := h.RowText(1)
	if !strings.Contains(wideHdr, "Spaces") || !strings.Contains(wideHdr, "Agents") || !strings.Contains(wideHdr, "Groups") {
		t.Fatalf("wide sidebar should show inline Spaces/Agents/Groups tabs, got %q", wideHdr)
	}
	if strings.Contains(h.ViewText(), "+ Space") || strings.Contains(h.ViewText(), "+ Tab") {
		t.Fatalf("tabs layout must also omit redundant sidebar footer dock:\n%s", h.ViewText())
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

func TestStackedSidebarLayoutSectionsCollapseAddAndToggle(t *testing.T) {
	fb := newFakeBackend()
	m, h, _ := newTestWorkbench(t, fb, func(o *Options) {
		o.ListProjects = func() []ProjectEntry {
			return []ProjectEntry{
				{Name: "dodo", Root: "/repo/main-app", Running: true, Active: true},
				{Name: "other", Root: "/repo/other", Running: true},
			}
		}
	})
	ctx := context.Background()
	m.ops.sidebarGroups = []appport.GroupSummary{
		{ID: "g1", Name: "arch", MemberCount: 2, Topic: "Design"},
	}
	h.Draw()

	// 1. TopBar renders ONLY the project switcher pill ("dodo ▾") with NO duplicate workspace pill ("main-app ▾").
	topRow := h.RowText(0)
	if !strings.Contains(topRow, "dodo ▾") {
		t.Fatalf("expected TopBar to render project pill 'dodo ▾', got %q", topRow)
	}
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "topbar:workspace" {
			t.Fatalf("open sidebar TopBar must not duplicate topbar:workspace pill alongside topbar:projects: %q", topRow)
		}
	}

	// 2. Stacked layout is active by default and displays Spaces, Agents, and Groups simultaneously.
	if m.sidebarLayout != sidebarLayoutStacked {
		t.Fatalf("expected default sidebarLayoutStacked, got %v", m.sidebarLayout)
	}
	view := h.ViewText()
	for _, want := range []string{"▾ Spaces", "▾ Agents", "▾ Groups", "#arch", "Dodo Agent", "├─ 1:Code ▾"} {
		if !strings.Contains(view, want) {
			t.Fatalf("expected stacked sidebar to display %q:\n%s", want, view)
		}
	}
	if strings.Contains(view, "▾ 1:Code") || strings.Contains(view, "▸ 1:Code") {
		t.Fatalf("multi-pane tab chevron must appear after tab label, not before it:\n%s", view)
	}

	// 3. Clicking section toggle collapses Groups and frees vertical space for Spaces & Agents.
	prevSpacesH := m.sidebarSectionListRects[0].H
	var grpToggleX, grpToggleY int
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "sidebar:section:toggle:2" {
			grpToggleX, grpToggleY = tgt.Rect.X+2, tgt.Rect.Y
			break
		}
	}
	if grpToggleX == 0 && grpToggleY == 0 {
		t.Fatal("expected sidebar:section:toggle:2 hit target")
	}
	h.SendMouse(grpToggleX, grpToggleY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(grpToggleX, grpToggleY, tcell.ButtonNone, tcell.ModNone)
	h.Draw()
	if !m.sidebarSectionCollapsed[2] {
		t.Fatal("expected clicking Groups header to collapse Groups section")
	}
	if m.sidebarSectionListRects[0].H <= prevSpacesH {
		t.Fatalf("collapsing Groups should expand Spaces section height: before=%d after=%d", prevSpacesH, m.sidebarSectionListRects[0].H)
	}
	if strings.Contains(h.ViewText(), "#arch") {
		t.Fatalf("collapsed Groups section should hide group rows:\n%s", h.ViewText())
	}
	// Click again (at its new collapsed Y position at bottom) to expand Groups.
	grpToggleX, grpToggleY = 0, 0
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "sidebar:section:toggle:2" {
			grpToggleX, grpToggleY = tgt.Rect.X+2, tgt.Rect.Y
			break
		}
	}
	if grpToggleX == 0 && grpToggleY == 0 {
		t.Fatal("expected collapsed sidebar:section:toggle:2 hit target")
	}
	h.SendMouse(grpToggleX, grpToggleY, tcell.ButtonPrimary, tcell.ModNone)
	h.SendMouse(grpToggleX, grpToggleY, tcell.ButtonNone, tcell.ModNone)
	h.Draw()
	if m.sidebarSectionCollapsed[2] || !strings.Contains(h.ViewText(), "#arch") {
		t.Fatal("expected second click on Groups header to expand Groups section")
	}

	// 4. Per-section '+' buttons trigger Spaces form, Agents new-tab dropdown, and Groups create form.
	clickTarget := func(id string) {
		h.Draw()
		for _, tgt := range h.HitMap().Targets() {
			if tgt.ID == id {
				h.SendMouse(tgt.Rect.X, tgt.Rect.Y, tcell.ButtonPrimary, tcell.ModNone)
				h.SendMouse(tgt.Rect.X, tgt.Rect.Y, tcell.ButtonNone, tcell.ModNone)
				h.DrainCmds(ctx)
				return
			}
		}
		t.Fatalf("missing hit target %q", id)
	}
	clickTarget("sidebar:section:new:0")
	if m.ActiveOverlay() != "form" {
		t.Fatalf("expected Spaces '+' to open form, got %q", m.ActiveOverlay())
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	clickTarget("sidebar:section:new:1")
	if m.ActiveOverlay() != "menu" || m.contextMenu.Title != "New Agent" {
		t.Fatalf("expected Agents '+' to open New Agent dropdown, got overlay=%q title=%q", m.ActiveOverlay(), m.contextMenu.Title)
	}
	// Agents dropdown must ONLY list agents (no Terminal/Files/Diff/Inbox/Group/Settings).
	for _, it := range m.contextMenu.Items {
		for _, nonAgent := range []string{"Terminal", "Files", "Diff", "Inbox", "Group", "Settings"} {
			if it.Label == nonAgent {
				t.Fatalf("New Agent dropdown must not contain non-agent item %q", nonAgent)
			}
		}
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 4b. TopBar '+' New Tab dropdown must omit Inbox and Settings.
	newTabItems := m.newTabDropdownItems()
	for _, it := range newTabItems {
		if it.Label == "Inbox" || it.Label == "Settings" {
			t.Fatalf("TopBar New Tab dropdown must omit %q", it.Label)
		}
	}

	// 4c. Sidebar '+' button is a symmetric 3-cell target and workspace row aligns at col 3 under Spaces.
	h.Draw()
	for _, secID := range []string{"sidebar:section:new:0", "sidebar:section:new:1", "sidebar:section:new:2"} {
		found := false
		for _, tgt := range h.HitMap().Targets() {
			if tgt.ID == secID {
				found = true
				if tgt.Rect.W != 3 {
					t.Fatalf("expected symmetric 3-cell '+' button for %s, got W=%d", secID, tgt.Rect.W)
				}
			}
		}
		if !found {
			t.Fatalf("missing hit target %q", secID)
		}
	}
	if !strings.Contains(h.ViewText(), "▎  1 main-app") || !strings.Contains(h.ViewText(), "   2 docs") {
		t.Fatalf("expected workspace rows aligned under Spaces title at col 3:\n%s", h.ViewText())
	}

	// 4d. Opening a group from sidebar or Settings via palette creates a NEW TAB (never splits pane).
	fb.mu.Lock()
	fb.splits = nil
	fb.newTabs = nil
	fb.mu.Unlock()
	if cmd := m.openGroupPaneWithID("g1"); cmd != nil {
		_ = cmd(ctx)
	}
	if cmd := m.executePaletteAction("pane_config"); cmd != nil {
		_ = cmd(ctx)
	}
	fb.mu.Lock()
	splitCnt := len(fb.splits)
	tabKinds := make([]string, 0, len(fb.newTabs))
	for _, nt := range fb.newTabs {
		tabKinds = append(tabKinds, nt.Kind)
	}
	fb.mu.Unlock()
	if splitCnt != 0 {
		t.Fatalf("opening Group/Settings must open new tabs rather than splitting panes, got %d splits", splitCnt)
	}
	if len(tabKinds) != 2 || tabKinds[0] != "group" || tabKinds[1] != "config" {
		t.Fatalf("expected NewTab calls [group config], got %v", tabKinds)
	}

	// 4e. Switch Project modal uses compact height & styled rows instead of full-height empty box.
	m.openProjectsModal()
	h.Draw()
	box := m.ops.modal.LastBoxRect()
	if box.H > 16 {
		t.Fatalf("expected compact Switch Project modal height (<=16 for 2 projects), got H=%d", box.H)
	}
	projView := h.ViewText()
	if !strings.Contains(projView, "dodo") || !strings.Contains(projView, "current") || !strings.Contains(projView, "+ Open Project…") {
		t.Fatalf("unexpected Switch Project view:\n%s", projView)
	}
	h.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// 5. Keyboard navigation in stacked sidebar flows seamlessly across sections via j/k and Tab.
	m.sidebarFocused = true
	m.sidebarMode = sidebarModeSpaces
	m.sidebarIdx = len(m.buildSidebarRowsForMode(sidebarModeSpaces, nil)) - 1
	h.SendKey(tcell.KeyRune, 'j', tcell.ModNone)
	if m.sidebarMode != sidebarModeAgents || m.sidebarIdx != 0 {
		t.Fatalf("pressing j at bottom of Spaces should flow to Agents[0], got mode=%v idx=%d", m.sidebarMode, m.sidebarIdx)
	}
	h.SendKey(tcell.KeyRune, 'k', tcell.ModNone)
	if m.sidebarMode != sidebarModeSpaces {
		t.Fatalf("pressing k at top of Agents should flow back to Spaces, got mode=%v", m.sidebarMode)
	}

	// 6. Command palette toggle switches cleanly between stacked and tabs, and config reload syncs layout.
	m.executePaletteAction("toggle_sidebar_layout")
	h.DrainCmds(ctx)
	if m.sidebarLayout != sidebarLayoutTabs {
		t.Fatalf("expected toggle_sidebar_layout to switch to tabs, got %v", m.sidebarLayout)
	}
	m.applyShellConfigSnapshot(appport.ConfigSnapshot{SidebarLayout: "stacked"})
	if m.sidebarLayout != sidebarLayoutStacked {
		t.Fatalf("expected ConfigSnapshot SidebarLayout='stacked' to restore stacked layout, got %v", m.sidebarLayout)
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

func TestStackedSidebarKeyboardSelection(t *testing.T) {
	t.Run("collapsed group cannot be deleted", func(t *testing.T) {
		m, h, _ := newTestWorkbench(t, newFakeBackend(), nil)
		m.ops.sidebarGroups = []appport.GroupSummary{{ID: "g1", Name: "arch"}}
		m.sidebarFocused = true
		m.sidebarMode = sidebarModeGroups
		m.handleSidebarButtonClick("sidebar:section:toggle:2", 2, 0, 0)
		h.Draw()
		h.SendKey(tcell.KeyRune, 'x', tcell.ModNone)
		if m.overlay != overlayNone || !m.sidebarFocused {
			t.Fatal("x targeted a hidden group")
		}
		h.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
		if m.sidebarSectionCollapsed[2] || !m.sidebarFocused {
			t.Fatal("enter should expand the focused section")
		}
	})
	t.Run("tab reveals first group", func(t *testing.T) {
		m, h, _ := newTestWorkbench(t, newFakeBackend(), nil)
		m.sidebarFocused = true
		m.sidebarMode = sidebarModeAgents
		for i := 0; i < 30; i++ {
			id := fmt.Sprintf("g%d", i)
			m.ops.sidebarGroups = append(m.ops.sidebarGroups, appport.GroupSummary{ID: id, Name: id})
		}
		h.Draw()
		m.scrollSidebarSection(2, 5)
		h.Draw()
		if m.sidebarSectionScroll[2] == 0 {
			t.Fatal("expected scrolled groups")
		}
		h.SendKey(tcell.KeyTab, 0, tcell.ModNone)
		if m.sidebarMode != sidebarModeGroups || m.sidebarIdx != 0 || m.sidebarSectionScroll[2] != 0 {
			t.Fatalf("tab left selection offscreen: mode=%d idx=%d scroll=%v", m.sidebarMode, m.sidebarIdx, m.sidebarSectionScroll)
		}
	})
}

func TestShortStackedSidebarScrollsTabbedFallback(t *testing.T) {
	m, h, _ := newTestWorkbench(t, newFakeBackend(), nil)
	m.sidebarMode = sidebarModeGroups
	m.sidebarSectionCollapsed[2] = true
	for i := 0; i < 10; i++ {
		id := fmt.Sprintf("g%d", i)
		m.ops.sidebarGroups = append(m.ops.sidebarGroups, appport.GroupSummary{ID: id, Name: id})
	}
	h.Resize(100, 7)
	h.Draw()
	if m.sidebarRect.H >= 6 || m.sidebarListRect.H < 1 {
		t.Fatalf("expected short tabbed sidebar, got %+v", m.sidebarRect)
	}
	h.SendMouse(m.sidebarListRect.X+1, m.sidebarListRect.Y, tcell.WheelDown, tcell.ModNone)
	if m.sidebarScroll != 3 {
		t.Fatalf("wheel failed in tabbed fallback: scroll=%d", m.sidebarScroll)
	}
	m.sidebarFocused = true
	h.SendKey(tcell.KeyEnd, 0, tcell.ModNone)
	if m.sidebarIdx != 9 || m.sidebarScroll == 0 {
		t.Fatalf("End failed in tabbed fallback: idx=%d scroll=%d", m.sidebarIdx, m.sidebarScroll)
	}
}
