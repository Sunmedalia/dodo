package tui

import (
	"strings"
	"testing"

	"dodo/internal/core"
	"dodo/internal/group"
)

func TestGroupAnyPreviewSubmitAndMutedSkippedTimeline(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 120, 26)
	a.groupCtrl.openGroupPane()
	ws := a.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := a.groupCtrl.groupView(p.ID)
	e, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.Store().GetGroup(v.groupID)
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"alice", "bob"} {
		if _, err := e.Store().AddMember(group.Member{GroupID: g.ID, Alias: n, AgentID: n, PaneUID: "pn_" + n}, false); err != nil {
			t.Fatal(err)
		}
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}

	// Preview /any with two known targets.
	v.input = []rune("/any @all who is free?")
	preview, _ := a.groupCtrl.groupPreview(v, g, members, 80)
	if !strings.Contains(preview, "Any (first wins)") || !strings.Contains(preview, "@alice | @bob") {
		t.Fatalf("unexpected /any preview: %q", preview)
	}
	// Preview /any while focused on an independent round in a parallel group warns.
	v.roundRef = "gmsg_ind"
	v.round = &group.Round{Mode: group.DispatchModeIndependent}
	if indPreview, _ := a.groupCtrl.groupPreview(v, g, members, 80); !strings.Contains(indPreview, "requires a parallel or sequential") {
		t.Fatalf("expected /any warning on focused independent round, got %q", indPreview)
	}
	v.roundRef = ""
	v.round = nil

	// Submit /any creates IntentAny message with 2 dispatches.
	v.cursor = len(v.input)
	a.groupCtrl.submitGroupInput(ws, p, v)
	msgs, err := e.Store().ListMessages(g.ID, 0, 10)
	if err != nil || len(msgs) != 1 || msgs[0].Intent != group.IntentAny {
		t.Fatalf("expected IntentAny message after /any submit, got %+v err=%v", msgs, err)
	}

	// Render skipped & /any-cancelled dispatches without Retry button.
	a.groupCtrl.drawGroupFailure(core.Rect{X: 0, Y: 0, W: 60, H: 1}, msgs[0], group.Dispatch{MemberAlias: "alice", Status: group.DispatchSkipped, ErrorText: "busy"}, false)
	a.groupCtrl.drawGroupFailure(core.Rect{X: 0, Y: 1, W: 60, H: 1}, msgs[0], group.Dispatch{MemberAlias: "bob", Status: group.DispatchCancelled, ErrorText: "answered by @alice"}, false)
	scr.Show()
	txt := screenText(scr)
	if !strings.Contains(txt, "@alice passed") || !strings.Contains(txt, "busy") {
		t.Fatalf("expected muted passed line in timeline:\n%s", txt)
	}
	if !strings.Contains(txt, "@bob cancelled") || !strings.Contains(txt, "answered by @alice") || strings.Contains(txt, "[Retry]") {
		t.Fatalf("expected muted winner-cancelled line without Retry:\n%s", txt)
	}

	// Policy modal includes allowPass toggle.
	a.modalCtrl.openGroupPolicyModal(g.ID)
	if a.formModal == nil {
		t.Fatal("policy modal did not open")
	}
	foundToggle := false
	for _, f := range a.formModal.Fields {
		if f.Key == "allowPass" {
			foundToggle = true
			if !f.BoolVal {
				t.Fatal("expected allowPass default true in policy modal")
			}
		}
	}
	if !foundToggle {
		t.Fatal("missing allowPass toggle in policy modal")
	}
}
