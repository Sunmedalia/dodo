package app

import (
	"context"
	"strings"
	"sync"
	"testing"

	"dodo/internal/appport"
	"dodo/internal/core/layout"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/render"
	"dodo/internal/ui/store"
	"github.com/gdamore/tcell/v3"
)

type fakeAppGroupPort struct {
	mu sync.Mutex

	groups       []appport.GroupSummary
	listArchived []bool
	woken        []string
	hiddenGroups []string
	hiddenPanes  [][2]string
	topics       map[string]string
	archived     map[string]bool
	deleted      []string
}

var (
	_ appport.GroupPort       = (*fakeAppGroupPort)(nil)
	_ appport.GroupMemberPort = (*fakeAppGroupPort)(nil)
	_ appport.GroupCollabPort = (*fakeAppGroupPort)(nil)
)

func (f *fakeAppGroupPort) ListGroups(_ context.Context, includeArchived bool) (appport.GroupListResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.listArchived = append(f.listArchived, includeArchived)
	var out []appport.GroupSummary
	for _, g := range f.groups {
		if g.Archived && !includeArchived {
			continue
		}
		out = append(out, g)
	}
	return appport.GroupListResult{Groups: out}, nil
}
func (f *fakeAppGroupPort) GetGroup(_ context.Context, ref string, _ int) (appport.GroupDetailResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	for _, g := range f.groups {
		if g.ID == ref || g.Name == ref {
			return appport.GroupDetailResult{Group: g}, nil
		}
	}
	return appport.GroupDetailResult{}, nil
}
func (f *fakeAppGroupPort) CreateGroup(_ context.Context, req appport.GroupCreateRequest) (appport.GroupSummary, error) {
	return appport.GroupSummary{ID: "g-new", Name: req.Name}, nil
}
func (f *fakeAppGroupPort) PostGroupMessage(_ context.Context, _ appport.GroupPostRequest) (appport.GroupPostResult, error) {
	return appport.GroupPostResult{}, nil
}
func (f *fakeAppGroupPort) StopGroup(_ context.Context, _ string) (int, error)  { return 0, nil }
func (f *fakeAppGroupPort) ClearGroup(_ context.Context, _ string) (int, error) { return 1, nil }

// GroupMemberPort
func (f *fakeAppGroupPort) ListGroupCandidates(_ context.Context, _ string) ([]appport.GroupCandidate, error) {
	return nil, nil
}
func (f *fakeAppGroupPort) AddGroupMember(_ context.Context, _ appport.GroupAddMemberRequest) (appport.GroupMemberSummary, error) {
	return appport.GroupMemberSummary{}, nil
}
func (f *fakeAppGroupPort) RemoveGroupMember(_ context.Context, _ appport.GroupRemoveMemberRequest) (appport.GroupMemberSummary, error) {
	return appport.GroupMemberSummary{}, nil
}
func (f *fakeAppGroupPort) UpdateGroupTopic(_ context.Context, ref, topic string) (appport.GroupSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.topics == nil {
		f.topics = make(map[string]string)
	}
	f.topics[ref] = topic
	return appport.GroupSummary{ID: ref, Name: "arch", Topic: topic}, nil
}
func (f *fakeAppGroupPort) ArchiveGroup(_ context.Context, ref string, arch bool) (appport.GroupSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.archived == nil {
		f.archived = make(map[string]bool)
	}
	f.archived[ref] = arch
	return appport.GroupSummary{ID: ref, Name: "arch", Archived: arch}, nil
}
func (f *fakeAppGroupPort) DeleteGroup(_ context.Context, ref string) (appport.GroupSummary, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.deleted = append(f.deleted, ref)
	return appport.GroupSummary{ID: ref, Name: "arch"}, nil
}
func (f *fakeAppGroupPort) WakeGroupMembers(_ context.Context, ref string, _ []string) (appport.GroupWakeResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.woken = append(f.woken, ref)
	return appport.GroupWakeResult{GroupID: ref}, nil
}
func (f *fakeAppGroupPort) HideGroupMembers(_ context.Context, ref string, _ []string) (appport.GroupHideResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hiddenGroups = append(f.hiddenGroups, ref)
	return appport.GroupHideResult{GroupID: ref, Hidden: []string{"claude"}}, nil
}

// GroupCollabPort
func (f *fakeAppGroupPort) SummarizeGroupRound(_ context.Context, _, _, _ string) (appport.GroupPostResult, error) {
	return appport.GroupPostResult{}, nil
}
func (f *fakeAppGroupPort) CritiqueGroupRound(_ context.Context, _ appport.GroupCritiqueRequest) (appport.GroupPostResult, error) {
	return appport.GroupPostResult{}, nil
}
func (f *fakeAppGroupPort) StartGroupCouncil(_ context.Context, _ appport.GroupCouncilRequest) (appport.GroupCouncilResult, error) {
	return appport.GroupCouncilResult{}, nil
}
func (f *fakeAppGroupPort) StartGroupGoal(_ context.Context, _ appport.GroupGoalRequest) (appport.GroupGoalResult, error) {
	return appport.GroupGoalResult{}, nil
}
func (f *fakeAppGroupPort) StartGroupTask(_ context.Context, _ appport.GroupStartTaskRequest) (appport.GroupStartTaskResult, error) {
	return appport.GroupStartTaskResult{}, nil
}
func (f *fakeAppGroupPort) ContinueGroupRound(_ context.Context, _, _ string, _ int) (appport.GroupPostResult, error) {
	return appport.GroupPostResult{}, nil
}
func (f *fakeAppGroupPort) StopGroupDispatches(_ context.Context, _, _, _ string) ([]appport.GroupDispatch, error) {
	return nil, nil
}
func (f *fakeAppGroupPort) RetryGroupDispatch(_ context.Context, _ string) (appport.GroupPostResult, error) {
	return appport.GroupPostResult{}, nil
}
func (f *fakeAppGroupPort) UpdateGroupMember(_ context.Context, _ appport.GroupUpdateMemberRequest) (appport.GroupMemberSummary, error) {
	return appport.GroupMemberSummary{}, nil
}
func (f *fakeAppGroupPort) ReopenGroupMember(_ context.Context, _, _ string, _ *bool) (appport.GroupMemberSummary, error) {
	return appport.GroupMemberSummary{}, nil
}
func (f *fakeAppGroupPort) WakeGroupMembersWithOpts(_ context.Context, ref string, _ []string, _ *bool) (appport.GroupWakeResult, error) {
	return appport.GroupWakeResult{GroupID: ref}, nil
}
func (f *fakeAppGroupPort) HideGroupPane(_ context.Context, groupRef, paneRef string) (appport.GroupHideResult, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.hiddenPanes = append(f.hiddenPanes, [2]string{groupRef, paneRef})
	return appport.GroupHideResult{GroupID: groupRef, Hidden: []string{paneRef}}, nil
}
func (f *fakeAppGroupPort) CompactGroupMembers(_ context.Context, _, _ string) (int, error) {
	return 1, nil
}
func (f *fakeAppGroupPort) GetGroupMemberModels(_ context.Context, _, _, _ string) (appport.GroupMemberModelsResult, error) {
	return appport.GroupMemberModelsResult{}, nil
}

func TestWave3GroupSidebarMenusShortcutsHostActionsAndOwnerHide(t *testing.T) {
	ctx := context.Background()
	fb := newFakeBackend()
	fb.snap.Panes[0].OwnerGroupID = "g1"
	fb.snap.Panes = append(fb.snap.Panes, appport.PaneInfo{
		WorkspaceID: 1, TabID: 2, PaneID: 9, UID: "pn_grp2", Kind: "group", Title: "Group", GroupID: "g2",
	})
	gp := &fakeAppGroupPort{
		groups: []appport.GroupSummary{
			{
				ID: "g1", Name: "arch", Topic: "API parity", MemberCount: 2, MsgCount: 8,
				LoopGuard: appport.GroupLoopGuardState{Paused: true, PauseReason: "hops"},
			},
			{ID: "g2", Name: "ops", Topic: "Deploy", MemberCount: 1, MsgCount: 3},
			{ID: "g3", Name: "old", Topic: "Legacy", MemberCount: 1, Archived: true},
		},
	}

	m, h, _ := newTestWorkbench(t, fb, func(o *Options) {
		o.Client.Groups = gp
		o.Client.GroupMembers = gp
	})
	h.DrainCmds(ctx)

	// Switch sidebar to Groups mode and populate groups.
	m.sidebarMode = sidebarModeGroups
	m.ops.sidebarGroups = gp.groups[:2]
	m.sidebarFocused = true
	m.sidebarIdx = 0
	h.Draw()
	view := h.ViewText()

	// 1. Groups section badge shows aggregated attention (paused + member pending approval = 2)
	// & 2-line row shows "#arch" + "2 members · paused · API parity".
	if !strings.Contains(view, "Groups ⚠2") && !strings.Contains(view, "Groups !2") && !strings.Contains(view, "Groups·⚠2") && !strings.Contains(view, "Groups·!2") {
		t.Fatalf("expected Groups attention badge (paused + approval = 2) in sidebar:\n%s", view)
	}
	if !strings.Contains(view, "#arch") || !strings.Contains(view, "2 members · paused") {
		t.Fatalf("expected 2-line rich group row in sidebar:\n%s", view)
	}

	// 2. Pressing 'r' on selected group opens Edit Topic form and saves via UpdateGroupTopic.
	h.SendKey(tcell.KeyRune, 'r', tcell.ModNone)
	h.Draw()
	if m.ActiveOverlay() != "form" || !strings.Contains(h.ViewText(), "Edit Topic") {
		t.Fatalf("expected 'r' on group row to open Edit Topic form, overlay=%s:\n%s", m.ActiveOverlay(), h.ViewText())
	}
	h.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	h.DrainCmds(ctx)
	gp.mu.Lock()
	_, topicUpdated := gp.topics["g1"]
	gp.mu.Unlock()
	if !topicUpdated {
		t.Fatalf("expected Edit Topic submit to call UpdateGroupTopic for g1")
	}

	// 3. Pressing 'x' on active group opens Archive/Delete confirm modal -> 'a' archives g1.
	m.sidebarFocused = true
	m.sidebarIdx = 0
	h.SendKey(tcell.KeyRune, 'x', tcell.ModNone)
	h.Draw()
	if m.ActiveOverlay() != "confirm" || !strings.Contains(h.ViewText(), "Archive or Delete Group") {
		t.Fatalf("expected 'x' on group row to open Archive/Delete confirm, overlay=%s", m.ActiveOverlay())
	}
	h.SendKey(tcell.KeyRune, 'a', tcell.ModNone)
	h.DrainCmds(ctx)
	gp.mu.Lock()
	isArch := gp.archived["g1"]
	gp.mu.Unlock()
	if !isArch {
		t.Fatalf("expected confirming Archive to call ArchiveGroup(g1, true)")
	}

	// 4. Group sidebar context menu executes grp:wake and grp:toggle_archived.
	rows := m.buildSidebarRows()
	m.openGroupSidebarContextMenu(rows[0], 5, 5)
	if m.ActiveOverlay() != "menu" {
		t.Fatalf("expected group sidebar context menu to open")
	}
	for _, it := range m.contextMenu.Items {
		if it.ID == "grp:wake" || it.ID == "grp:toggle_archived" {
			c2, ok := m.executeGroupSidebarMenuAction(it)
			if !ok || c2 == nil {
				t.Fatalf("expected %s menu item to return a command", it.ID)
			}
			_ = c2(ctx)
		}
	}
	m.closeOverlay()
	gp.mu.Lock()
	wokenLen := len(gp.woken)
	gp.mu.Unlock()
	if wokenLen != 1 || !m.ops.showArchivedGroups {
		t.Fatalf("expected grp:wake (got %d) and grp:toggle_archived (showArchived=%v)", wokenLen, m.ops.showArchivedGroups)
	}

	// 5. openGroupPaneWithID("g2") prefers existing pane pn_grp2 bound to GroupID=="g2".
	cmd := m.openGroupPaneWithID("g2")
	if cmd == nil {
		t.Fatalf("expected openGroupPaneWithID(g2) to return focus+select cmd")
	}
	_ = cmd(ctx)
	h.DrainCmds(ctx)
	fb.mu.Lock()
	focusedG2 := false
	for _, f := range fb.focuses {
		if f == "pn_grp2" {
			focusedG2 = true
		}
	}
	fb.mu.Unlock()
	if !focusedG2 {
		t.Fatalf("expected openGroupPaneWithID(g2) to focus bound pane pn_grp2, focuses=%v", fb.focuses)
	}

	// 6. OwnerGroupID != "" pane header renders pane:hide:<uid> button & calls GroupCollabPort.HideGroupPane.
	m.store.FocusedPaneUID = "pn_agent"
	m.sidebarFocused = false
	h.Draw()
	var hideRectX, hideRectY int
	foundHide := false
	for _, tgt := range h.HitMap().Targets() {
		if tgt.ID == "pane:hide:pn_agent" {
			hideRectX, hideRectY, foundHide = tgt.Rect.X, tgt.Rect.Y, true
			break
		}
	}
	if !foundHide {
		t.Fatalf("expected pane:hide:pn_agent button on owner-group member pane header")
	}
	h.SendMouse(hideRectX, hideRectY, tcell.Button1, tcell.ModNone)
	h.SendMouse(hideRectX, hideRectY, tcell.ButtonNone, tcell.ModNone)
	h.DrainCmds(ctx)
	gp.mu.Lock()
	hidPanes := append([][2]string(nil), gp.hiddenPanes...)
	gp.mu.Unlock()
	if len(hidPanes) != 1 || hidPanes[0] != [2]string{"g1", "pn_agent"} {
		t.Fatalf("expected HideGroupPane(g1, pn_agent), got %+v", hidPanes)
	}

	// 7. HostAction open_tasks opens opsTasks modal.
	_ = m.handlePaneHostAction(pane.HostAction{Kind: "open_tasks"})
	if m.ActiveOverlay() != "ops" || m.ops.kind != opsTasks {
		t.Fatalf("expected open_tasks HostAction to open opsTasks modal, overlay=%s kind=%v", m.ActiveOverlay(), m.ops.kind)
	}
	m.closeOverlay()

	// 8. group.loop_paused event pushes a warning toast and broadcasts to hidden group panes.
	_ = m.ensurePane(appport.PaneInfo{WorkspaceID: 1, TabID: 2, PaneID: 9, UID: "pn_grp2", Kind: "group", GroupID: "g2"})
	h.Send(store.EventEnvelopeMsg{Event: appport.EventEnvelope{
		Type:       "group.loop_paused",
		GroupID:    "g1",
		GroupAlias: "#arch",
		Detail:     "max hops reached",
	}})
	h.Draw()
	if !strings.Contains(h.ViewText(), "Group Paused") && !strings.Contains(h.ViewText(), "max hops reached") {
		t.Fatalf("expected warning toast for group.loop_paused event:\n%s", h.ViewText())
	}
}

func TestGroupSidebarRunningBadgeAndASCIIRow(t *testing.T) {
	ctx := context.Background()
	fb := newFakeBackend()
	fb.snap.Panes[0].PendingPermissions = 0
	fb.snap.Panes[0].ExternalAgent = "claude"
	fb.snap.Panes[0].ExternalState = "running"
	fb.snap.Panes[0].OwnerGroupID = "g1"

	gp := &fakeAppGroupPort{
		groups: []appport.GroupSummary{
			{ID: "g1", Name: "general", Topic: "Default agent group channel", MemberCount: 2, MsgCount: 5},
		},
	}
	m, h, _ := newTestWorkbench(t, fb, func(o *Options) {
		o.Client.Groups = gp
		o.Client.GroupMembers = gp
		o.ASCII = true
	})
	h.DrainCmds(ctx)

	m.sidebarMode = sidebarModeGroups
	m.ops.sidebarGroups = gp.groups
	m.sidebarFocused = true
	m.sidebarIdx = 0
	h.Draw()
	view := h.ViewText()

	// Running member pane surfaces live running indicator (*1 in ASCII) on Groups header & row.
	if !strings.Contains(view, "Groups *1") && !strings.Contains(view, "Groups·*1") {
		t.Fatalf("expected ASCII running badge *1 on Groups sidebar header:\n%s", view)
	}
	if !strings.Contains(view, "#general") || !strings.Contains(view, "*1") {
		t.Fatalf("expected #general row with *1 running chip:\n%s", view)
	}
	// Boilerplate default topic is omitted on #general.
	if strings.Contains(view, "Default agent group channel") {
		t.Fatalf("expected boilerplate default topic to be hidden in sidebar:\n%s", view)
	}

	// Archived group with orphaned owned pane shows "arch" instead of live running chip.
	m.ops.sidebarGroups = []appport.GroupSummary{
		{ID: "g1", Name: "legacy", Archived: true, MemberCount: 1},
	}
	h.Draw()
	archView := h.ViewText()
	if strings.Contains(archView, "Groups *1") || strings.Contains(archView, "Groups·*1") {
		t.Fatalf("expected archived group not to contribute *1 to Groups header:\n%s", archView)
	}
	foundArchRow := false
	for _, ln := range strings.Split(archView, "\n") {
		if strings.Contains(ln, "#legacy") {
			foundArchRow = true
			if !strings.Contains(ln, "arch") || strings.Contains(ln, "*1") {
				t.Fatalf("expected archived #legacy row to show 'arch' without '*1', got %q", ln)
			}
		}
	}
	if !foundArchRow {
		t.Fatalf("expected #legacy row in archived sidebar view:\n%s", archView)
	}

	// Group timeline :tlsel: body hit targets must NOT block shell plain drag-selection.
	m.hits.Add(render.HitTarget{
		Rect:   layout.Rect{X: 10, Y: 5, W: 30, H: 1},
		Kind:   render.HitButton,
		ID:     "pn_grp:tlsel:4",
		ZIndex: 12,
	})
	if m.isInteractiveInnerHit(15, 5) {
		t.Fatalf("expected Group :tlsel: body hit target to be exempt from isInteractiveInnerHit so drag-select works")
	}
}
