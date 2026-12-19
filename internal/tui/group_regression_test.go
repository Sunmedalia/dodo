package tui

import (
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
