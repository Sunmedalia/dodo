package tui

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/group"
	"dodo/internal/inbox"
	"github.com/gdamore/tcell/v3"
)

func clickExactRowText(t *testing.T, a *App, scr tcell.Screen, y int, text string) {
	t.Helper()
	row := screenRegionText(scr, 0, y, a.topBarRect.W, 1)
	if a.topBarRect.W == 0 {
		w, _ := scr.Size()
		row = screenRegionText(scr, 0, y, w, 1)
	}
	idx := strings.Index(row, text)
	if idx < 0 {
		t.Fatalf("missing %q on row %d: %q", text, y, row)
	}
	x := displayWidth(row[:idx])
	a.HandleEvent(tcell.NewEventMouse(x, y, tcell.Button1, tcell.ModNone))
	a.HandleEvent(tcell.NewEventMouse(x, y, tcell.ButtonNone, tcell.ModNone))
	a.Draw()
}

func TestStatusDropdownsDonePermWorkingAndBatchConfirm(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 32)
	_, doneA := app.mgr.CreateSharedWorkspaceIn("ws-a", core.PaneTerminal, false)
	doneA.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "completed", Message: "tests green", UpdatedAt: time.Now()})
	_, doneB := app.mgr.CreateSharedWorkspaceIn("ws-b", core.PaneTerminal, false)
	doneB.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "completed", Message: "build ok", UpdatedAt: time.Now()})

	app.attention.ensureInit()
	app.attention.unreadDone[doneA.ID] = true
	app.attention.unreadDoneInfo[doneA.ID] = completedAgentNotice{paneID: doneA.ID, agentName: "claude", detail: "tests green", at: time.Now().Add(-5 * time.Second)}
	app.attention.unreadDone[doneB.ID] = true
	app.attention.unreadDoneInfo[doneB.ID] = completedAgentNotice{paneID: doneB.ID, agentName: "codex", detail: "build ok", at: time.Now()}
	app.Draw()

	topRow := screenRegionText(scr, 0, 0, 140, 1)
	if !strings.Contains(topRow, "✓ 2 done") {
		t.Fatalf("expected top bar '✓ 2 done', got %q", topRow)
	}
	botRow := screenRegionText(scr, 0, app.bottomBarRect.Y, 140, 1)
	if !strings.Contains(botRow, "2 done") {
		t.Fatalf("expected bottom bar '2 done', got %q", botRow)
	}

	// Clicking top-bar done pill with 2 unread completions opens anchored dropdown with Confirm all (2).
	clickExactRowText(t, app, scr, 0, "✓ 2 done")
	if app.modal == nil || !app.modal.Dropdown {
		t.Fatalf("expected anchored done dropdown, got %+v", app.modal)
	}
	if len(app.modal.Items) != 4 || !strings.Contains(app.modal.Items[0].Label, "Confirm all (2)") || !app.modal.Items[1].Section {
		t.Fatalf("unexpected done dropdown items: %+v", app.modal.Items)
	}
	if app.modal.Selected != 2 {
		t.Fatalf("expected initial selection on latest agent row (2), got %d", app.modal.Selected)
	}
	// Clicking Confirm all clears all unreadDone and doesn't re-add on next Draw().
	app.modalCtrl.activateModalItem(0)
	app.Draw()
	if len(app.attention.unreadDone) != 0 {
		t.Fatalf("expected all unreadDone cleared, got %v", app.attention.unreadDone)
	}
	if top := screenRegionText(scr, 0, 0, 140, 1); strings.Contains(top, "done") {
		t.Fatalf("expected done pill cleared after batch confirm: %q", top)
	}

	// Test keyboard shortcut 'a' in done dropdown (clear prior toast so bottom summary is visible).
	app.toast = ""
	app.toastUntil = time.Time{}
	app.attention.unreadDone[doneA.ID] = true
	app.attention.unreadDone[doneB.ID] = true
	app.Draw()
	clickExactRowText(t, app, scr, app.bottomBarRect.Y, "2 done")
	if app.modal == nil || !app.modal.Dropdown {
		t.Fatalf("expected bottom bar done click to open dropdown")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, "a", tcell.ModNone))
	if len(app.attention.unreadDone) != 0 {
		t.Fatalf("expected 'a' shortcut to batch confirm all done")
	}

	// Multiple permissions: top-bar "2 perm" & bottom-bar "2 blocked" open dropdown listing both.
	_, permA := app.mgr.CreateSharedWorkspaceIn("perm-a", core.PaneTerminal, false)
	permA.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "permission", Message: "run rm"})
	_, permB := app.mgr.CreateSharedWorkspaceIn("perm-b", core.PaneTerminal, false)
	permB.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "permission", Message: "edit go.mod"})
	app.Draw()
	clickExactRowText(t, app, scr, 0, "2 perm")
	if app.modal == nil || !app.modal.Dropdown || len(app.modal.Items) != 2 {
		t.Fatalf("expected permission dropdown with 2 items, got %+v", app.modal)
	}
	if !strings.Contains(app.modal.Items[0].Detail, "run rm") || !strings.Contains(app.modal.Items[1].Detail, "edit go.mod") {
		t.Fatalf("expected permission details in dropdown: %+v", app.modal.Items)
	}
	app.modalCtrl.activateModalItem(1)
	if app.currentPane() != permB {
		t.Fatalf("expected clicking permB to focus permB")
	}

	// Multiple working agents: top-bar "2 working" & bottom-bar "2 active" open dropdown.
	_, workA := app.mgr.CreateSharedWorkspaceIn("work-a", core.PaneTerminal, false)
	workA.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "running", Tool: "Edit"})
	_, workB := app.mgr.CreateSharedWorkspaceIn("work-b", core.PaneTerminal, false)
	workB.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "running", Tool: "Bash"})
	app.Draw()
	topRow = screenRegionText(scr, 0, 0, 140, 1)
	if !strings.Contains(topRow, "2 working") {
		t.Fatalf("expected top bar '2 working', got %q", topRow)
	}
	clickExactRowText(t, app, scr, 0, "2 working")
	if app.modal == nil || !app.modal.Dropdown || len(app.modal.Items) != 2 {
		t.Fatalf("expected working dropdown with 2 items, got %+v", app.modal)
	}
	app.modalCtrl.activateModalItem(0)
	if app.currentPane() != workA {
		t.Fatalf("expected clicking workA to focus workA")
	}
}

func TestDoneDropdownAcknowledgesOnlyListedCompletions(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)
	app.attention.ensureInit()
	var ids []int
	for _, name := range []string{"one", "two", "three"} {
		_, p := app.mgr.CreateSharedWorkspaceIn(name, core.PaneTerminal, false)
		p.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "completed"})
		ids = append(ids, p.ID)
	}
	mark := func(id int, at time.Time) {
		app.attention.unreadDone[id] = true
		app.attention.unreadDoneInfo[id] = completedAgentNotice{paneID: id, at: at}
	}
	now := time.Now()
	mark(ids[0], now)
	mark(ids[1], now)
	app.agentCtrl.openAgentStatusDropdown("done", &core.Rect{X: 30, W: 10, H: 1}, true)
	mark(ids[1], now.Add(time.Second)) // another turn from the same pane
	mark(ids[2], now.Add(time.Second))
	app.modalCtrl.activateModalItem(0)
	if app.attention.unreadDone[ids[0]] || !app.attention.unreadDone[ids[1]] || !app.attention.unreadDone[ids[2]] {
		t.Fatalf("batch acknowledgement lost new notices: %v", app.attention.unreadDone)
	}
}

func TestDoneDropdownRightClickReplacesList(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)
	app.attention.ensureInit()
	for _, name := range []string{"one", "two"} {
		_, p := app.mgr.CreateSharedWorkspaceIn(name, core.PaneTerminal, false)
		p.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "completed"})
		app.attention.unreadDone[p.ID] = true
	}
	app.agentCtrl.openAgentStatusDropdown("done", &core.Rect{X: 30, W: 10, H: 1}, true)
	app.Draw()
	r := app.modal.itemRect
	app.HandleEvent(tcell.NewEventMouse(r.X+1, r.Y+2, tcell.ButtonSecondary, tcell.ModNone))
	app.HandleEvent(tcell.NewEventMouse(r.X+1, r.Y+2, tcell.ButtonNone, tcell.ModNone))
	if app.modal == nil || len(app.modal.Items) != 3 || len(app.attention.unreadDone) != 1 {
		t.Fatal("expected refreshed list with one completion")
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone))
	if app.modal != nil {
		t.Fatal("Esc restored a stale list after acknowledgement")
	}
}

func TestGroupApprovalDropdownNeverTargetsUnrelatedPane(t *testing.T) {
	app, _, _, _ := newTestApp(t, 110, 30)
	agent := app.currentPane()
	_, p := app.mgr.CreateSharedWorkspaceIn("unrelated", core.PaneTerminal, false)
	p.SetExternalAgent(&core.ExternalAgentStatus{Agent: "claude", State: "permission", Message: "unrelated approval"})
	app.groupCtrl.openGroupPane()
	gid := app.groupCtrl.groupView(app.currentPane().ID).groupID
	app.agentCtrl.openGroupStatusDropdown(gid, nil, true, core.Rect{}, false)
	if app.currentPane() == p || app.modal != nil {
		t.Fatal("empty group approval list fell back to global permissions")
	}
	if _, err := app.mgr.AddGroupMember(t.Context(), group.AddMemberRequest{
		Group: gid, Pane: agent.UID, Alias: "reviewer", Source: group.SourceAttached,
	}); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		_, _ = agent.Agent.RequestPermission(ctx, acp.RequestPermissionParams{
			ToolCall: acp.ToolCallSummary{Title: "Check changes"},
		})
	}()
	defer func() { cancel(); <-done }()
	for deadline := time.Now().Add(2 * time.Second); agent.Agent.AttentionSummary().PermissionCount == 0; {
		if time.Now().After(deadline) {
			t.Fatal("timed out waiting for approval")
		}
		time.Sleep(time.Millisecond)
	}
	app.Draw()
	if app.tabPaneStatus.onRightClick == nil {
		t.Fatal("missing group approval button")
	}
	app.tabPaneStatus.onRightClick(core.Rect{})
	if app.modal == nil || len(app.modal.Items) != 1 || app.modal.Items[0].Label != "@reviewer" {
		t.Fatal("expected only the attached member's permission request")
	}
	app.modalCtrl.activateModalItem(0)
	if app.currentPane() != agent {
		t.Fatal("approval did not focus the attached member")
	}
}

func TestGroupWorkingDropdownMatchesFocusedRound(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 30)
	_, other := app.mgr.CreateSharedWorkspaceIn("other", core.PaneTerminal, false)
	other.SetExternalAgent(&core.ExternalAgentStatus{Agent: "codex", State: "running"})
	app.groupCtrl.openGroupPane()
	v := app.groupCtrl.groupView(app.currentPane().ID)
	live, err := app.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	e := group.NewEngine(live.Store(), nil)
	for _, alias := range []string{"first", "second"} {
		if _, err := e.Store().AddMember(group.Member{
			GroupID: v.groupID, Alias: alias, AgentID: config.NativeAgentID, PaneUID: "pn_" + alias,
		}, false); err != nil {
			t.Fatal(err)
		}
		res, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: "@" + alias + " check"})
		if err != nil || len(res.Dispatches) != 1 {
			t.Fatal(res, err)
		}
		v.roundRef = res.Message.Code
	}
	app.Draw()
	if !strings.Contains(screenRegionText(scr, 0, 0, 140, 1), "1 working") {
		t.Fatal("group dispatches hid an unrelated running agent")
	}
	if app.tabPaneStatus.onRightClick == nil {
		t.Fatal("missing group working button")
	}
	app.tabPaneStatus.onRightClick(core.Rect{})
	if app.modal == nil || len(app.modal.Items) != 1 || app.modal.Items[0].Label != "@second" {
		t.Fatal("expected only the focused round's dispatch")
	}
}

func TestUserNameFirstRunModalAndPropagation(t *testing.T) {
	t.Setenv("DODO_USER_NAME", "")
	app, scr, _, _ := newTestApp(t, 140, 32)
	cfgPath := filepath.Join(t.TempDir(), "config.json")
	app.cfg.FilePath = cfgPath
	app.cfg.UserName = ""

	if !app.shouldPromptUserName() {
		t.Fatal("expected shouldPromptUserName() == true when FilePath set and UserName empty")
	}
	app.openUserNamePromptModal(true)
	if app.modal == nil || !strings.Contains(app.modal.Title, "Choose Your Name") {
		t.Fatalf("expected onboarding modal, got %+v", app.modal)
	}
	// Typing custom name puts Use "<name>" at index 0 so Enter saves it directly.
	for _, r := range "Alex" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	if len(app.modal.Visible) == 0 || !strings.Contains(app.modal.Visible[0].Label, `Use "Alex"`) {
		t.Fatalf("expected Use \"Alex\" as first item, got %+v", app.modal.Visible)
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if app.cfg.EffectiveUserName() != "Alex" {
		t.Fatalf("expected UserName saved as Alex, got %q", app.cfg.EffectiveUserName())
	}
	loaded, err := config.Load(cfgPath)
	if err != nil || loaded.UserName != "Alex" {
		t.Fatalf("expected persisted Alex in config.json, got %q err=%v", loaded.UserName, err)
	}
	if app.shouldPromptUserName() {
		t.Fatal("expected prompt not to re-open after selecting name")
	}

	// Verify Esc fallback saves "human".
	app.cfg.UserName = ""
	app.userNamePrompted = false
	app.openUserNamePromptModal(true)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone))
	if app.cfg.UserName != "human" {
		t.Fatalf("expected Esc to save fallback human, got %q", app.cfg.UserName)
	}

	// Verify group timeline/search/decision use custom user name.
	if err := app.persistUserName("Lin"); err != nil {
		t.Fatal(err)
	}
	app.groupCtrl.openGroupPane()
	p := app.currentPane()
	v := app.groupCtrl.groupView(p.ID)
	v.input = []rune("hello team")
	v.cursor = len(v.input)
	app.groupCtrl.submitGroupInput(app.currentWorkspace(), p, v)
	app.Draw()
	if txt := screenText(scr); !strings.Contains(txt, "Lin") {
		t.Fatalf("expected custom user name 'Lin' in group timeline:\n%s", txt)
	}

	// Verify inbox route displays custom user name while preserving protocol "human".
	app.mgr.PostInbox(inbox.Message{From: "human", To: "codex", Kind: "message", Title: "check"})
	if disp := app.inboxCtrl.inboxRouteDisplay(inbox.Message{From: "human", To: "codex"}); !strings.HasPrefix(disp, "Lin") {
		t.Fatalf("expected inbox display to use Lin, got %q", disp)
	}
}

func TestUserNameBlankDoesNotSelectSystemProfile(t *testing.T) {
	t.Setenv("USER", "suggested-user")
	app, _, _, _ := newTestApp(t, 80, 24)
	app.cfg.FilePath = filepath.Join(t.TempDir(), "config.json")
	app.openUserNamePromptModal(true)
	if len(app.modal.Visible) != 1 || app.modal.Visible[0].Label != `Use "human"` {
		t.Fatalf("expected only Use \"human\" without system profile suggestions, got %+v", app.modal.Visible)
	}
	for _, it := range app.modal.Visible {
		if strings.Contains(it.Label, "suggested-user") || strings.Contains(strings.ToLower(it.Detail), "system profile") {
			t.Fatalf("unexpected system profile suggestion item: %+v", it)
		}
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if app.modal != nil || app.cfg.UserName != config.DefaultUserName {
		t.Fatalf("empty input should save human, got %q", app.cfg.UserName)
	}
	app.openUserNamePromptModal(false)
	if len(app.modal.Visible) != 1 {
		t.Fatalf("expected no system profile suggestions on rename modal, got %+v", app.modal.Visible)
	}
	for _, r := range "CustomName" {
		app.HandleEvent(tcell.NewEventKey(tcell.KeyRune, string(r), tcell.ModNone))
	}
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEnter, "", tcell.ModNone))
	if app.cfg.UserName != "CustomName" {
		t.Fatalf("expected custom name to be saved as CustomName, got %q", app.cfg.UserName)
	}
	app.openUserNamePromptModal(false)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone))
	if app.cfg.UserName != "CustomName" {
		t.Fatal("canceling a rename changed the saved name")
	}
}

func TestUserNameSkipCanDismissUnwritableConfig(t *testing.T) {
	app, _, _, _ := newTestApp(t, 80, 24)
	app.cfg.FilePath = filepath.Join(t.TempDir(), "config.json")
	if err := os.Mkdir(app.cfg.FilePath, 0700); err != nil {
		t.Fatal(err)
	}
	app.openUserNamePromptModal(true)
	app.HandleEvent(tcell.NewEventKey(tcell.KeyEscape, "", tcell.ModNone))
	if app.modal != nil || app.cfg.EffectiveUserName() != config.DefaultUserName || app.toast == "" {
		t.Fatal("skipping should report the save failure and continue with the default name")
	}
}

func TestGroupWakeCompletesAfterClientDisconnect(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)
	app.groupCtrl.openGroupPane()
	gid := app.groupCtrl.groupView(app.currentPane().ID).groupID
	app.cfg.MultiClientMode = "independent"
	app.mirror = newMirrorScreen()
	client := &attachedClient{id: 1, width: 100, height: 30}
	app.mirror.clients = []*attachedClient{client}
	app.withClientView(client, func() { app.groupCtrl.wakeGroupMembers(gid, nil) })
	app.mirror.remove(client.id)
	select {
	case fn := <-app.postCh:
		fn()
	case <-time.After(3 * time.Second):
		t.Fatal("wake did not finish")
	}
	if app.groupCtrl.waking[gid] {
		t.Fatal("disconnected client left group stuck in waking state")
	}
}

func TestGroupOneClickWakeBannerAndSlashCommand(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 32)
	app.groupCtrl.openGroupPane()
	p := app.currentPane()
	v := app.groupCtrl.groupView(p.ID)
	eng, err := app.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Store().AddMember(group.Member{
		GroupID:       v.groupID,
		Alias:         "sleeper1",
		AgentID:       config.NativeAgentID,
		Source:        group.SourceSpawned,
		ManagedHidden: true,
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := eng.Store().AddMember(group.Member{
		GroupID:       v.groupID,
		Alias:         "sleeper2",
		AgentID:       config.NativeAgentID,
		Source:        group.SourceSpawned,
		ManagedHidden: true,
	}, false); err != nil {
		t.Fatal(err)
	}

	app.Draw()
	if txt := screenText(scr); !strings.Contains(txt, "Wake all (2)") {
		t.Fatalf("expected right rail 'Wake all (2)' banner:\n%s", txt)
	}
	clickGroupText(t, app, scr, "Wake all (2)")
	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		app.Draw()
		for {
			select {
			case fn := <-app.postCh:
				fn()
			default:
				goto checked
			}
		}
	checked:
		members, _ := app.mgr.GroupMembers(v.groupID)
		online := 0
		for _, m := range members {
			if m.Status != "offline" && m.PaneRef != "" {
				online++
			}
		}
		if online == 2 && !app.groupCtrl.waking[v.groupID] {
			break
		}
		time.Sleep(10 * time.Millisecond)
	}
	v.cacheValid = false
	app.Draw()
	members, _ := app.mgr.GroupMembers(v.groupID)
	for _, m := range members {
		if m.Status == "offline" || m.PaneRef == "" {
			t.Fatalf("expected member @%s online after Wake all, got %+v", m.Alias, m)
		}
	}
	if strings.Contains(screenText(scr), "Wake all") {
		t.Fatalf("expected Wake all banner hidden once all members online:\n%s", screenText(scr))
	}

	// /wake when all online finishes cleanly without error.
	app.groupCtrl.handleGroupSlashCmd(p, v, "/wake", "")
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for len(app.groupCtrl.waking) > 0 && ctx.Err() == nil {
		select {
		case fn := <-app.postCh:
			fn()
		case <-time.After(10 * time.Millisecond):
		}
	}
	for {
		select {
		case fn := <-app.postCh:
			fn()
		default:
			return
		}
	}
}

func TestGroupBatchHideAndMixedWakeHideBanner(t *testing.T) {
	app, scr, _, _ := newTestApp(t, 140, 32)
	app.groupCtrl.openGroupPane()
	p := app.currentPane()
	v := app.groupCtrl.groupView(p.ID)
	eng, err := app.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	visible := false
	for _, alias := range []string{"vis1", "vis2"} {
		if _, err := app.mgr.AddGroupMember(context.Background(), group.AddMemberRequest{
			Group: v.groupID, AgentID: config.NativeAgentID, Alias: alias, Source: group.SourceSpawned, ManagedHidden: &visible,
		}); err != nil {
			t.Fatal(err)
		}
	}
	app.groupCtrl.openGroupPaneWithID(v.groupID)
	app.Draw()
	if txt := screenText(scr); !strings.Contains(txt, "Hide all (2)") {
		t.Fatalf("expected right rail 'Hide all (2)' banner:\n%s", txt)
	}
	clickGroupText(t, app, scr, "Hide all (2)")
	app.Draw()
	members, _ := app.mgr.GroupMembers(v.groupID)
	for _, m := range members {
		if m.Status == "offline" || !m.Hidden {
			t.Fatalf("expected @%s online & hidden after Hide all, got %+v", m.Alias, m)
		}
	}
	if strings.Contains(screenText(scr), "Hide all") {
		t.Fatalf("expected Hide all banner removed once all hidden:\n%s", screenText(scr))
	}

	// /hide when all already hidden sets info toast cleanly.
	app.groupCtrl.handleGroupSlashCmd(p, v, "/hide", "")
	if !strings.Contains(app.toast, "already hidden") {
		t.Fatalf("expected already hidden toast, got %q", app.toast)
	}

	// Mixed state: 1 offline + 1 visible -> both Wake and Hide appear side-by-side.
	if _, err := eng.Store().AddMember(group.Member{
		GroupID: v.groupID, Alias: "sleepy", AgentID: config.NativeAgentID, Source: group.SourceSpawned, ManagedHidden: true,
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := app.mgr.AddGroupMember(context.Background(), group.AddMemberRequest{
		Group: v.groupID, AgentID: config.NativeAgentID, Alias: "vis3", Source: group.SourceSpawned, ManagedHidden: &visible,
	}); err != nil {
		t.Fatal(err)
	}
	app.groupCtrl.openGroupPaneWithID(v.groupID)
	v.cacheValid = false
	app.Draw()
	txt := screenText(scr)
	if !strings.Contains(txt, "Wake") || !strings.Contains(txt, "Hide") {
		t.Fatalf("expected both Wake and Hide buttons in mixed state:\n%s", txt)
	}
}

func TestGroupWakeWhileSyncingPaneAttention(t *testing.T) {
	app, _, _, _ := newTestApp(t, 100, 30)
	app.groupCtrl.openGroupPane()
	gid := app.groupCtrl.groupView(app.currentPane().ID).groupID
	eng, err := app.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	for _, alias := range "abcdefghijklmnop" {
		if _, err := eng.Store().AddMember(group.Member{
			GroupID: gid, Alias: string(alias), AgentID: config.NativeAgentID, Source: group.SourceSpawned,
		}, false); err != nil {
			t.Fatal(err)
		}
	}
	app.groupCtrl.wakeGroupMembers(gid, nil)
	deadline := time.Now().Add(4 * time.Second)
	for app.groupCtrl.waking[gid] {
		select {
		case fn := <-app.postCh:
			fn()
		default:
			app.syncPaneAttention()
		}
		if time.Now().After(deadline) {
			t.Fatal("wake did not finish")
		}
	}
	members, err := app.mgr.GroupMembers(gid)
	if err != nil || len(members) != 16 {
		t.Fatalf("unexpected member list: count=%d err=%v", len(members), err)
	}
	for _, member := range members {
		if member.PaneRef == "" {
			t.Fatalf("@%s did not wake", member.Alias)
		}
	}
}
