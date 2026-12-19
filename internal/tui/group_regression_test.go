package tui

import (
	"strings"
	"testing"

	"dodo/internal/group"
)

func TestGroupSwitchGroupDraft(t *testing.T) {
	a, m := newTestGroupApp(t)
	a.openGroupPane()
	v := a.groupView(m.ActiveWorkspace().ActivePane().ID)
	v.input = []rune("first group only")
	v.cursor = len(v.input)
	e, _ := m.GroupEngine()
	g, err := e.Store().CreateGroup("second", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	a.openGroupPaneWithID(g.ID)
	v2 := a.groupView(m.ActiveWorkspace().ActivePane().ID)
	if len(v2.input) > 0 {
		t.Errorf("draft visible in group %s: %q", g.Name, string(v2.input))
	}
	a.openGroupPane()
	if v2.groupID != g.ID {
		t.Error("reopened group pane reset to default group")
	}
}

func TestGroupRoundFocusAndDecision(t *testing.T) {
	a, m := newTestGroupApp(t)
	a.openGroupPane()
	p := m.ActiveWorkspace().ActivePane()
	v := a.groupView(p.ID)
	e, _ := m.GroupEngine()
	for _, body := range []string{"first", "second"} {
		if _, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: body}); err != nil {
			t.Fatal(err)
		}
	}
	a.handleGroupSlashCmd(p, v, "/round", "1")
	a.handleGroupSlashCmd(p, v, "/decision", "chosen")
	_, _, _, msgs, err := a.resolvePaneGroup(p, v)
	if err != nil || len(msgs) != 2 || msgs[1].Intent != "decision" || msgs[1].RoundSeq != 1 {
		t.Fatal(msgs, err)
	}
	a.handleGroupSlashCmd(p, v, "/round", "all")
	_, _, _, msgs, err = a.resolvePaneGroup(p, v)
	if err != nil || len(msgs) != 3 {
		t.Fatal(msgs, err)
	}
}

func TestGroupTaskRequiresConfirmation(t *testing.T) {
	a, m := newTestGroupApp(t)
	a.openGroupPane()
	p := m.ActiveWorkspace().ActivePane()
	v := a.groupView(p.ID)
	e, _ := m.GroupEngine()
	if _, err := e.Store().AddMember(group.Member{GroupID: v.groupID, Alias: "alice", AgentID: "dodo", PaneUID: "pn_alice"}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, Body: "earlier discussion"}); err != nil {
		t.Fatal(err)
	}
	a.handleGroupSlashCmd(p, v, "/task", "@alice add coverage")
	if a.modal == nil || !a.modal.Confirm {
		t.Fatal("missing task confirmation")
	}
	details := strings.Join(a.modal.BodyLines, " ")
	if !strings.Contains(details, "add coverage") || !strings.Contains(details, "dodo") || strings.Contains(details, "earlier discussion") {
		t.Fatal(details)
	}
}

func TestGroupRetryConfirmation(t *testing.T) {
	a, m := newTestGroupApp(t)
	a.openGroupPane()
	p := m.ActiveWorkspace().ActivePane()
	v := a.groupView(p.ID)
	e, _ := m.GroupEngine()
	if _, err := e.Store().AddMember(group.Member{GroupID: v.groupID, Alias: "alice", AgentID: "dodo", PaneUID: "pn_alice"}, false); err != nil {
		t.Fatal(err)
	}
	stub := group.NewEngine(e.Store(), nil)
	r, err := stub.PostMessage(group.PostInput{GroupRef: v.groupID, Body: "@alice review"})
	if err != nil || len(r.Dispatches) != 1 {
		t.Fatal(r, err)
	}
	if _, _, err := stub.MarkDispatchStatus(r.Dispatches[0].ID, group.DispatchTimeout, "timeout"); err != nil {
		t.Fatal(err)
	}
	a.handleGroupSlashCmd(p, v, "/retry", "@alice")
	if a.modal == nil || !a.modal.Confirm || !strings.Contains(strings.Join(a.modal.BodyLines, " "), "@alice review") {
		t.Fatal("expected retry confirmation")
	}
	if ds, err := e.Store().ActiveDispatches(v.groupID); err != nil || len(ds) != 0 {
		t.Fatal("dispatched before confirmation", ds, err)
	}
}
