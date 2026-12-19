package tui

import (
	"fmt"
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
