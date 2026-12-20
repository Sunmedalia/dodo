package tui

import (
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core"
	"dodo/internal/group"
	"github.com/gdamore/tcell/v3"
	"github.com/gdamore/tcell/v3/vt"
)

func TestGroupLayoutBounds(t *testing.T) {
	v := newGroupPaneView()
	v.input = []rune(strings.Repeat("长消息 ", 150))
	v.cursor = len(v.input)
	for _, w := range []int{10, 40, 80, 107, 108, 140} {
		for _, h := range []int{5, 6, 7, 12, 30} {
			for _, paused := range []bool{false, true} {
				inner := core.Rect{X: 7, Y: 11, W: w, H: h}
				l := layoutGroup(inner, v, group.Group{Topic: "Review", LoopGuard: group.LoopGuardState{Paused: paused}}, true)
				if (l.members.H > 1) != (w >= 108) || l.log.H < 1 || l.input.H < 1 || l.input.H > 4 || h >= 12 && l.input.H != 4 || (l.pause.H > 0) != paused {
					t.Fatalf("bad layout at %dx%d: log=%v input=%v members=%v pause=%v", w, h, l.log, l.input, l.members, l.pause)
				}
				used := map[[2]int]bool{}
				for _, r := range []core.Rect{l.scope, l.topic, l.members, l.log, l.activity, l.pause, l.input, l.footer} {
					for y := r.Y; y < r.Y+r.H; y++ {
						for x := r.X; x < r.X+r.W; x++ {
							cell := [2]int{x, y}
							if !inner.Contains(x, y) || used[cell] {
								t.Fatalf("overlap or overflow at %v in %v: %v", cell, inner, r)
							}
							used[cell] = true
						}
					}
				}
			}
		}
	}
}

func clickGroupText(t *testing.T, a *App, scr tcell.Screen, text string) {
	t.Helper()
	for y, line := range strings.Split(screenText(scr), "\n") {
		if strings.Contains(line, text) {
			clickText(t, a, scr, y, text)
			return
		}
	}
	t.Fatalf("missing %q:\n%s", text, screenText(scr))
}

func TestGroupMemberOverflowAndApproval(t *testing.T) {
	a, scr, mt, _ := newTestApp(t, 150, 18)
	ws := a.mgr.ActiveWorkspace()
	agent := ws.ActivePane()
	a.openGroupPane()
	v := a.groupView(ws.ActivePane().ID)
	live, _ := a.mgr.GroupEngine()
	e := group.NewEngine(live.Store(), nil)
	for i := 0; i < 14; i++ {
		alias := fmt.Sprintf("reviewer%d", i)
		uid := "pn_" + alias
		if i == 13 {
			uid = agent.UID
		}
		if _, err := e.Store().AddMember(group.Member{GroupID: v.groupID, Alias: alias, AgentID: "dodo", PaneUID: uid}, false); err != nil {
			t.Fatal(err)
		}
	}
	res, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: "@reviewer13 check this"})
	if err != nil || len(res.Dispatches) != 1 {
		t.Fatal(res, err)
	}
	if _, _, err = e.MarkDispatchStatus(res.Dispatches[0].ID, group.DispatchPermission, ""); err != nil {
		t.Fatal(err)
	}
	a.Draw()
	for _, want := range []string{"Members 14", "Needs approval", "more", "+ Add", "Policy", "Switch"} {
		if !strings.Contains(screenText(scr), want) {
			t.Fatalf("missing %q:\n%s", want, screenText(scr))
		}
	}
	queued, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: "@reviewer13 next round"})
	if err != nil || len(queued.Dispatches) != 1 || queued.Dispatches[0].Status != group.DispatchQueued {
		t.Fatal(queued, err)
	}
	v.roundRef = queued.Message.Code
	a.Draw()
	if !strings.Contains(screenText(scr), "Needs approval") {
		t.Fatal("focused queue hid a pending approval", screenText(scr))
	}
	clickGroupText(t, a, scr, "more")
	if a.modal == nil || !a.modal.Filterable || len(a.modal.Items) != 15 || a.modal.Items[0].Label != "@reviewer13" {
		t.Fatal("expected permission first and all members accessible")
	}
	a.dismissAllModals()
	mt.SetSize(vt.Coord{X: 40, Y: 15})
	scr.Sync()
	a.Draw()
	clickGroupText(t, a, scr, "Members")
	if a.modal == nil || len(a.modal.Items) != 15 {
		t.Fatal("narrow member picker lost members")
	}
	a.dismissAllModals()
	a.Draw()
	clickGroupText(t, a, scr, "Needs approval")
	if ws.ActivePane() != agent {
		t.Fatal("approval did not open member pane")
	}
}

func TestGroupRoundPreviewAndRetry(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 150, 30)
	a.openGroupPane()
	v := a.groupView(a.mgr.ActiveWorkspace().ActivePane().ID)
	live, _ := a.mgr.GroupEngine()
	e := group.NewEngine(live.Store(), nil)
	for _, alias := range []string{"codex", "claude"} {
		if _, err := e.Store().AddMember(group.Member{GroupID: v.groupID, Alias: alias, AgentID: alias, PaneUID: "pn_" + alias}, false); err != nil {
			t.Fatal(err)
		}
	}
	res, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: "@codex @claude review"})
	if err != nil || len(res.Dispatches) != 2 {
		t.Fatal(res, err)
	}
	if _, _, _, err = e.SettleReply(group.SettleInput{DispatchID: res.Dispatches[0].ID, Body: "**Checked**\n\n~~~go\nfunc main() {}\n~~~"}); err != nil {
		t.Fatal(err)
	}
	if _, _, err = e.MarkDispatchStatus(res.Dispatches[1].ID, group.DispatchTimeout, "no reply"); err != nil {
		t.Fatal(err)
	}
	v.input = []rune("@codex @missing check again")
	v.cursor = len(v.input)
	a.Draw()
	for _, want := range []string{"Latest #1", "1/2 replied", "Budget 2/12", "Send to @codex", "Unknown @missing", "Checked", "func main", "@claude timeout"} {
		if !strings.Contains(screenText(scr), want) {
			t.Fatalf("missing %q:\n%s", want, screenText(scr))
		}
	}
	clickGroupText(t, a, scr, "Latest #1")
	a.Draw()
	if v.roundRef != res.Message.Code || !strings.Contains(screenText(scr), "Round #1") {
		t.Fatal("draft obscured round focus")
	}
	clickGroupText(t, a, scr, "Round #1")
	a.Draw()
	if v.roundRef != "" || string(v.input) != "@codex @missing check again" {
		t.Fatal("round toggle lost draft")
	}
	if _, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: "@claude new round"}); err != nil {
		t.Fatal(err)
	}
	a.Draw()
	if text := screenText(scr); !strings.Contains(text, "@claude timeout") || strings.Count(text, "[Retry]") != 1 {
		t.Fatal("new round hid a previous timeout or retry", text)
	}
	// A later failure can arrive between drawing the button and the click.
	next, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, ReplyToRef: res.Message.Code, Body: "@claude different request"})
	if err != nil || len(next.Dispatches) != 1 {
		t.Fatal(next, err)
	}
	if _, _, err = e.MarkDispatchStatus(next.Dispatches[0].ID, group.DispatchTimeout, "no reply"); err != nil {
		t.Fatal(err)
	}
	clickGroupText(t, a, scr, "[Retry]")
	if a.modal == nil || !a.modal.Confirm || !strings.Contains(a.modal.Title, "@claude") {
		t.Fatal("missing scoped retry confirmation")
	}
	if !strings.Contains(strings.Join(a.modal.BodyLines, " "), res.Message.Body) {
		t.Fatal("retry confirmation changed target")
	}
	a.dismissAllModals()
	a.Draw()
	if text := screenText(scr); strings.Count(text, "@claude timeout") != 2 || strings.Count(text, "[Retry]") != 1 {
		t.Fatal("only the latest attempt in the same round should be retryable", text)
	}
}

func TestGroupScrollAndCompletions(t *testing.T) {
	a, scr, mt, _ := newTestApp(t, 80, 22)
	a.openGroupPane()
	ws := a.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := a.groupView(p.ID)
	e, _ := a.mgr.GroupEngine()
	post := func(body string) {
		if _, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: body, SenderType: group.SenderAgent, SenderAlias: "codex"}); err != nil {
			t.Fatal(err)
		}
	}
	post(strings.Repeat("中文 **response**\n\n", 25))
	a.ascii = true
	preset, _ := config.FindTheme("dodo")
	a.palette, a.styles = buildThemeWithOptions(preset.Theme, themeBuildOptions{NoColor: true})
	a.Draw()
	v.scrollLines = 6
	a.Draw()
	offset := v.anchorOffset
	post("new reply")
	a.Draw()
	if v.anchorOffset != offset || v.scrollLines <= 6 || !strings.Contains(screenText(scr), "| 中") {
		t.Fatalf("scroll anchor moved or ASCII bar missing:\n%s", screenText(scr))
	}
	v.input = []rune(strings.Repeat("换行", 45) + " @")
	v.cursor = len(v.input)
	a.updateGroupAutocomplete(ws, p, v)
	for _, sz := range []vt.Coord{{X: 140, Y: 24}, {X: 40, Y: 10}, {X: 80, Y: 20}} {
		mt.SetSize(sz)
		scr.Sync()
		a.Draw()
		r := v.acRect
		if r.H < 1 || !v.logRect.Contains(r.X, r.Y) || !v.logRect.Contains(r.X+r.W-1, r.Y+r.H-1) || r.Y+r.H > v.inputRect.Y {
			t.Fatalf("popup %v outside log %v", r, v.logRect)
		}
	}
	clickGroupText(t, a, scr, "@all")
	if v.acMode != "" || !strings.HasSuffix(string(v.input), "@all ") {
		t.Fatal("completion click missed")
	}
}

func TestGroupPausedRoundsAndRoster(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 80, 15)
	v := newGroupPaneView()
	g := group.Group{LoopGuard: group.LoopGuardState{Paused: true, Pending: []group.PendingTrigger{{RoundSeq: 3}, {RoundSeq: 7}}}}
	r := core.Rect{X: 2, Y: 5, W: 38, H: 1}
	a.ascii = true
	a.drawGroupPause(r, g, v)
	clickGroupText(t, a, scr, "Select round")
	if a.modal == nil || len(a.modal.Items) != 2 {
		t.Fatal("expected paused round selector")
	}
	a.modal.Items[1].Action()
	if v.roundRef != "7" {
		t.Fatal("wrong pause selected")
	}
	rows := groupRoster([]group.Member{{ID: "a", Tool: "Reading"}, {ID: "b"}}, []group.Dispatch{
		{MemberID: "a", Status: group.DispatchWorking, StartedAt: time.Now()},
		{MemberID: "a", Status: group.DispatchQueued},
		{MemberID: "b", Status: group.DispatchPermission},
	})
	if rows[0].ID != "b" || rows[1].statusText() != "Reading" || rows[1].started.IsZero() {
		t.Fatalf("bad roster: %v", rows)
	}
}

func TestGroupResumeDoesNotFollowAChangedPause(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 80, 18)
	preset, _ := config.FindTheme("github-light")
	a.palette, a.styles = buildTheme(preset.Theme)
	a.openGroupPane()
	id := a.groupView(a.mgr.ActiveWorkspace().ActivePane().ID).groupID
	live, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	e := group.NewEngine(live.Store(), nil)
	policy := group.DefaultPolicy()
	policy.MaxAgentHops = 0
	if _, err = e.Store().UpdateGroupPolicy(id, policy); err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{"alice", "bob"} {
		if _, err := e.Store().AddMember(group.Member{GroupID: id, Alias: alias, AgentID: "dodo", PaneUID: "pn_" + alias}, false); err != nil {
			t.Fatal(err)
		}
	}
	pause := func() string {
		t.Helper()
		res, err := e.PostMessage(group.PostInput{GroupRef: id, Body: "@alice review"})
		if err != nil || len(res.Dispatches) != 1 {
			t.Fatal(res, err)
		}
		if _, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: res.Dispatches[0].ID, Body: "Check the tests", HandoffTo: []string{"bob"}}); err != nil || !ok {
			t.Fatal(err)
		}
		return res.Message.Code
	}
	first := pause()
	a.Draw()
	// Another client resolves the visible pause, then starts a new one
	// before this client has received a new frame.
	if _, err = e.Stop(id, first, "", false); err != nil {
		t.Fatal(err)
	}
	second := pause()
	clickGroupText(t, a, scr, "Continue")
	round, err := e.Store().Round(id, second)
	if err != nil || !round.LoopGuard.Paused || len(round.Dispatches) != 1 {
		t.Fatalf("stale Continue resumed a different round: paused=%t, dispatches=%d, err=%v", round.LoopGuard.Paused, len(round.Dispatches), err)
	}
	a.Draw()
	clickGroupText(t, a, scr, "Continue")
	round, err = e.Store().Round(id, second)
	if err != nil || round.LoopGuard.Paused || len(round.Dispatches) != 2 {
		t.Fatalf("fresh Continue failed to resume the visible round: paused=%t, dispatches=%d, err=%v", round.LoopGuard.Paused, len(round.Dispatches), err)
	}
}

func TestGroupIndependentTabsAndMemberRemoval(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 140, 32)
	a.openGroupPane()
	ws := a.mgr.ActiveWorkspace()
	first := ws.ActivePane()
	v := a.groupView(first.ID)
	v.input = []rune("draft")
	a.handleGroupSlashCmd(first, v, "/new", "review")
	second := ws.ActivePane()
	if first.ID == second.ID || first.GroupID == second.GroupID {
		t.Fatal("new group replaced original")
	}
	a.openGroupPaneWithID(first.GroupID)
	if ws.ActivePane() != first || string(a.groupView(first.ID).input) != "draft" {
		t.Fatal("did not reuse original group")
	}
	e, _ := a.mgr.GroupEngine()
	if _, err := e.Store().AddMember(group.Member{Alias: "pi", AgentID: "pi", GroupID: first.GroupID, Source: group.SourceSpawned, PaneUID: "pn_missing"}, false); err != nil {
		t.Fatal(err)
	}
	for _, label := range []string{"Members 1", "@pi", "Remove from group", "Remove member"} {
		a.Draw()
		if label == "@pi" {
			if a.modal == nil || !a.modal.mouseSelect {
				t.Fatal("member list is not clickable")
			}
			r := a.modal.itemRect
			a.HandleEvent(tcell.NewEventMouse(r.X+2, r.Y, tcell.Button1, tcell.ModNone))
			a.HandleEvent(tcell.NewEventMouse(r.X+2, r.Y, tcell.ButtonNone, tcell.ModNone))
		} else {
			clickGroupText(t, a, scr, label)
		}
	}
	members, err := e.Store().ListMembers(first.GroupID)
	if err != nil || len(members) > 0 {
		t.Fatal("could not remove offline member", members, err)
	}
}

func TestGroupAddFields(t *testing.T) {
	a, _ := newTestGroupApp(t)
	for _, agent := range []string{"dodo", "pi", "agy", "codex", "claude", "grok"} {
		a.openGroupAddMemberForm("id", group.AgentCandidate{AgentID: agent, Kind: "installed_cli"})
		fields := a.formModal.Fields
		if fields[2].Key != "model" || fields[3].Key != "effort" || len(fields[3].Options) < 3 {
			t.Fatal(agent)
		}
	}
	a.openGroupAddMemberForm("id", group.AgentCandidate{AgentID: "pi", Kind: "running_pane"})
	if len(a.formModal.Fields) != 2 {
		t.Fatal("attached pane should keep its settings")
	}
}

func TestGroupModelCatalog(t *testing.T) {
	var empty groupCatalog
	empty.parse("pi", "No models available. Please log in.")
	if ids := empty.ids; len(ids) > 0 {
		t.Fatal(ids)
	}
	for _, tc := range []struct{ agent, output, want string }{
		{"pi", "provider model context\nacme test 64k", "acme/test"},
		{"agy", "model-id\tModel Name", "model-id"},
		{"opencode", "acme/example", "acme/example"},
	} {
		var catalog groupCatalog
		catalog.parse(tc.agent, tc.output)
		ids := catalog.ids
		if len(ids) != 1 || ids[0] != tc.want {
			t.Fatal(ids)
		}
		a, _ := newTestGroupApp(t)
		a.openGroupAddMemberForm("id", group.AgentCandidate{AgentID: tc.agent, Kind: "installed_cli"})
		fm := a.formModal
		fm.FocusIdx = 2
		field := &fm.Fields[2]
		field.Options = append([]string{""}, ids...)
		a.handleFormModalKey(nil, "down")
		if field.TextValue() != tc.want {
			t.Fatal(field.TextValue())
		}
	}
}

func TestGroupSidebarAndBackground(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 150, 32)
	a.openGroupPane()
	ws := a.mgr.ActiveWorkspace()
	first := ws.ActivePane()
	v := a.groupView(first.ID)
	a.handleGroupSlashCmd(first, v, "/new", "review")
	second := ws.ActivePane()
	a.Draw()
	chooseSidebar(t, a, scr, "Groups")
	a.Draw()
	if a.sidebarMode != sidebarGroups || len(a.sidebarEntries()) != 2 {
		t.Fatal(screenText(scr))
	}
	clickGroupText(t, a, scr, "#general")
	if ws.ActivePane() != first {
		t.Fatal("group was not reused")
	}
	a.Draw()
	clickGroupText(t, a, scr, "#review")
	if ws.ActivePane() != second {
		t.Fatal("second group missing")
	}
	a.Draw()
	clickGroupText(t, a, scr, "+ Group")
	if a.formModal == nil {
		t.Fatal("missing create form")
	}
	a.closeFormModal()
	for _, hidden := range []bool{true, false} {
		mem, err := a.mgr.AddGroupMember(t.Context(), group.AddMemberRequest{AgentID: "dodo", Group: second.GroupID, Alias: fmt.Sprintf("test%v", hidden), ManagedHidden: &hidden})
		if err != nil {
			t.Fatal(err)
		}
		a.openGroupPaneWithID(second.GroupID)
		id := a.mgr.WorkerPaneID(mem.PaneUID)
		origin := ws.Panes[id]
		for i := 0; i < 2; i++ {
			a.Draw()
			a.openGroupMembers(second.GroupID)
			a.Draw()
			if !strings.Contains(screenText(scr), "Manage members") {
				t.Fatal(screenText(scr))
			}
			idx := 0
			for j, it := range a.modal.Visible {
				if it.Label == "@"+mem.Alias {
					idx = j
				}
			}
			clickText(t, a, scr, a.modal.itemRect.Y+idx, "Open")
			a.Draw()
			if ws.ActivePane() != origin || a.paneReturn.groupID != second.GroupID {
				t.Fatal("open", screenText(scr))
			}
			clickGroupText(t, a, scr, " Hide ")
			a.Draw()
			if ws.ActivePane() != second || ws.Panes[id] != origin {
				t.Fatal("lost pane", screenText(scr))
			}
			members, err := a.mgr.GroupMembers(second.GroupID)
			found := false
			for _, m := range members {
				if m.ID == mem.ID && m.Hidden {
					found = true
				}
			}
			if err != nil || !found {
				t.Fatal("not hidden", members, err)
			}
		}
	}
}

func TestGroupFormMousePicker(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 120, 24)
	a.openGroupAddMemberForm("id", group.AgentCandidate{AgentID: "pi", DisplayName: "Pi", SuggestedAlias: "review", Kind: "installed_cli"})
	fm := a.formModal
	fm.Fields[2].Options = []string{"", "provider/fast", "provider/smart"}
	for _, tc := range []struct {
		label, option string
		idx           int
	}{{"Model", "provider/smart", 2}, {"Reasoning effort", "high", 3}, {"Workspace", "New Git worktree", 4}} {
		a.Draw()
		clickText(t, a, scr, fm.Fields[tc.idx].rect.Y, tc.label)
		a.Draw()
		if a.modal == nil || a.formModal != nil {
			t.Fatal(screenText(scr))
		}
		clickGroupText(t, a, scr, tc.option)
		if a.formModal != fm || fm.Fields[tc.idx].TextValue() != tc.option || fm.Fields[0].TextValue() != "review" {
			t.Fatal(tc, screenText(scr))
		}
	}
	a.Draw()
	clickText(t, a, scr, fm.Fields[2].rect.Y, "Model")
	a.handleModalKey(nil, "escape")
	if a.formModal != fm || fm.Fields[2].TextValue() != "provider/smart" {
		t.Fatal("lost model on cancel")
	}
}

func TestGroupCatalogArrivesDuringPicker(t *testing.T) {
	a, scr, _, dir := newTestApp(t, 100, 22)
	t.Setenv("CODEX_HOME", dir)
	if err := os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(`{"models":[{"slug":"model-a","supported_reasoning_levels":[{"effort":"low"},{"effort":"high"},{"effort":"max"}]},{"slug":"model-b","visibility":"hide"}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	a.openGroupAddMemberForm("id", group.AgentCandidate{AgentID: "codex", Kind: "installed_cli", BinaryPath: filepath.Join(dir, "codex")})
	fm := a.formModal
	fm.FocusIdx = 2
	a.handleFormModalKey(nil, "enter")
	drainPosts(t, a)
	a.Draw()
	if a.modal == nil || len(a.modal.Visible) != 3 {
		t.Fatal(screenText(scr))
	}
	clickGroupText(t, a, scr, "model-a")
	if strings.Join(fm.Fields[3].Options, ",") != "Default,low,high,max" {
		t.Fatal(fm.Fields[3].Options)
	}
}

func TestGroupMemberEditFromManagement(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 125, 26)
	a.openGroupPane()
	ws := a.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := a.groupView(p.ID)
	e, _ := a.mgr.GroupEngine()
	m, err := e.Store().AddMember(group.Member{AgentID: "pi", Alias: "tester", GroupID: v.groupID, PaneUID: "pn_offline"}, false)
	if err != nil {
		t.Fatal(err)
	}
	v.input = []rune("/members")
	v.cursor = len(v.input)
	a.updateGroupAutocomplete(ws, p, v)
	a.handleGroupKey(nil, "enter")
	a.Draw()
	if a.modal == nil {
		t.Fatal("expected management after one Enter")
	}
	clickText(t, a, scr, a.modal.itemRect.Y, "Edit")
	if a.formModal == nil {
		t.Fatal("missing form")
	}
	a.formModal.Fields[0].input.SetValue("reviewer")
	a.formModal.Fields[1].input.SetValue("QA")
	a.submitFormModal()
	members, err := e.Store().ListMembers(v.groupID)
	if err != nil || len(members) != 1 || members[0].ID != m.ID || members[0].Alias != "reviewer" || members[0].Role != "QA" {
		t.Fatal(members, err)
	}
}

func TestGroupModelCatalogFormats(t *testing.T) {
	for _, tc := range []struct{ agent, text, want string }{
		{"grok", "Default model: no\nAvailable models:\n  * grok-test (default)\n  - grok-test", "grok-test"},
		{"omp", `{"models":[{"selector":"provider/test","thinking":["low","high"]}]}`, "provider/test"},
		{"pi", "provider model context max-out thinking images\nprovider test 256k 16k no yes", "provider/test"},
		{"cursor", "Available models\nexample - Example (default)", "example"},
		{"qwen", `-m, --model   Model  [string] [default: "test"]`, "test"},
	} {
		var cat groupCatalog
		cat.parse(tc.agent, tc.text)
		if len(cat.ids) != 1 || cat.ids[0] != tc.want {
			t.Fatal(tc.agent, cat)
		}
		if tc.agent == "pi" && strings.Join(cat.levels[tc.want], ",") != "off" {
			t.Fatal(cat)
		}
		if tc.agent == "omp" && strings.Join(cat.levels[tc.want], ",") != "low,high" {
			t.Fatal(cat)
		}
	}
}

func TestGroupCatalogDoesNotClobberOtherPicker(t *testing.T) {
	a, _, _, dir := newTestApp(t, 100, 22)
	t.Setenv("CODEX_HOME", dir)
	if err := os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(`{"models":[{"slug":"model-a","supported_reasoning_levels":[{"effort":"low"}]}]}`), 0600); err != nil {
		t.Fatal(err)
	}
	a.openGroupAddMemberForm("id", group.AgentCandidate{AgentID: "codex", Kind: "installed_cli", BinaryPath: filepath.Join(dir, "codex")})
	fm := a.formModal
	fm.FocusIdx = 4
	a.handleFormModalKey(nil, "enter")
	if a.modal == nil || a.modal.Title != "Workspace" {
		t.Fatalf("expected Workspace picker, got %+v", a.modal)
	}
	a.modal.Selected = 1
	drainPosts(t, a)
	if a.modal == nil || a.modal.Title != "Workspace" || a.modal.Selected != 1 {
		t.Fatalf("catalog load clobbered picker: %+v", a.modal)
	}
}

func TestGroupCustomModelIDFuzzyMatchNotDiscarded(t *testing.T) {
	a, _ := newTestGroupApp(t)
	a.openGroupAddMemberForm("id", group.AgentCandidate{AgentID: "pi", DisplayName: "Pi", Kind: "installed_cli"})
	fm := a.formModal
	fm.FocusIdx = 2
	a.handleFormModalKey(nil, "enter")
	if a.modal == nil {
		t.Fatal("expected Model picker")
	}
	a.modal.Input = "test"
	a.modal.refilter()
	if len(a.modal.Visible) == 0 || a.modal.Visible[0].Label != "Enter custom model ID…" {
		t.Fatalf("expected fuzzy match on custom item, got %+v", a.modal.Visible)
	}
	a.handleModalKey(nil, "enter")
	if a.formModal != fm || fm.Fields[2].TextValue() != "test" {
		t.Fatalf("custom model ID discarded: form=%v val=%q", a.formModal == fm, fm.Fields[2].TextValue())
	}
}

func TestGroupModelCatalogANSIAndEdgeCases(t *testing.T) {
	for _, tc := range []struct{ agent, raw, want string }{
		{"pi", "\x1b[1mprovider model context\x1b[0m\r\n\x1b[32macme\x1b[0m test 128k\r\n", "acme/test"},
		{"grok", "\x1b[36mAvailable models:\x1b[0m\r\n  * \x1b[32mgrok-test\x1b[0m (default)\r\n", "grok-test"},
		{"agy", "\x1b[33mmodel-id\x1b[0m\tModel Name\r\n", "model-id"},
		{"opencode", "\x1b[32macme/example\x1b[0m\r\n", "acme/example"},
	} {
		var cat groupCatalog
		cat.parse(tc.agent, tc.raw)
		if !slices.Equal(cat.ids, []string{tc.want}) {
			t.Fatalf("%s ANSI parse got %v want [%s]", tc.agent, cat.ids, tc.want)
		}
	}

	var ompCat groupCatalog
	ompCat.parse("omp", `{"models":[{"selector":"p/omitted"},{"selector":"p/empty","thinking":[]}]}`)
	if _, restricted := ompCat.levels["p/omitted"]; restricted {
		t.Fatalf("omitted thinking should not restrict levels: %+v", ompCat.levels)
	}
	if levels, restricted := ompCat.levels["p/empty"]; !restricted || len(levels) != 0 {
		t.Fatalf("explicit empty thinking should restrict to empty slice: restricted=%t levels=%v", restricted, levels)
	}

	if runtime.GOOS != "windows" {
		dir := t.TempDir()
		t.Setenv("CODEX_HOME", dir)
		t.Setenv("HOME", "")
		if err := os.WriteFile(filepath.Join(dir, "models_cache.json"), []byte(`{"models":[{"slug":"codex-env-only"}]}`), 0600); err != nil {
			t.Fatal(err)
		}
		cat := discoverGroupCatalog(t.Context(), group.AgentCandidate{AgentID: "codex"}, dir)
		if !slices.Equal(cat.ids, []string{"codex-env-only"}) {
			t.Fatalf("expected CODEX_HOME read with empty HOME, got %v", cat.ids)
		}
	}

	// Deterministic provider ordering for gemini/qwen.
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	gemDir := filepath.Join(home, ".gemini")
	if err := os.MkdirAll(gemDir, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(gemDir, "settings.json"), []byte(`{"modelProviders":{"z":[{"id":"z-model"}],"a":[{"id":"a-model"}],"m":[{"id":"m-model"}]}}`), 0600); err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 10; i++ {
		cat := discoverGroupCatalog(t.Context(), group.AgentCandidate{AgentID: "gemini"}, home)
		want := []string{"a-model", "m-model", "z-model", "auto"}
		if !slices.Equal(cat.ids, want) {
			t.Fatalf("non-deterministic gemini provider order: got %v want %v", cat.ids, want)
		}
	}
}
