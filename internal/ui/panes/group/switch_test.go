package group

import (
	"testing"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
)

func TestSwitchDoesNotExposePreviousGroupWhileLoading(t *testing.T) {
	m := New("pane", 1, nil, nil, nil)
	m.groups = []appport.GroupSummary{{ID: "a"}, {ID: "b"}}
	m.activeGroupID = "a"
	m.composer.SetValue("draft A")
	m.messages = []appport.GroupMessageSummary{{Code: "old"}}
	m.members = []appport.GroupMemberSummary{{Alias: "old"}}
	m.filtered = m.messages
	old := groupSearchLoadedMsg{seq: m.searchSeq, msgs: m.messages}
	m.switchActiveGroup("b", pane.Context{})
	m.handleSearchLoaded(old, pane.Context{})
	if len(m.messages)+len(m.members)+len(m.filtered)+len(m.searchResults) != 0 || m.composer.FullText() != "" {
		t.Fatal("previous group visible")
	}
	m.switchActiveGroup("a", pane.Context{})
	if m.composer.FullText() != "draft A" {
		t.Fatal("draft lost")
	}
}
