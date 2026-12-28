package core

import (
	"strings"
	"testing"

	"dodo/internal/group"
)

func TestGroupHistoryClipsLongReplyAndRetainsQuestion(t *testing.T) {
	m, e, g := groupFixture(t)
	a := postWorking(t, e, g, "@alice prior question")
	if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: a.ID, Body: "prior answer " + strings.Repeat("中文<&", 3000)}); err != nil {
		t.Fatal(err)
	}
	b := postWorking(t, e, g, "@bob continue")
	msg, err := e.Store().GetMessageByRef(g.ID, b.TriggerMsgCode)
	if err != nil {
		t.Fatal(err)
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	g.Policy.ContextMaxBytes = 1024
	context := m.Groups().Dispatcher().BuildContextEnvelope(g, members, group.Member{ID: b.MemberID, PaneUID: b.PaneUID, Alias: b.MemberAlias}, msg, b, false)
	for _, want := range []string{"prior question", "prior answer", "(truncated)", "&lt;&amp;", "@bob continue"} {
		if !strings.Contains(context, want) {
			t.Fatalf("missing %s in %s", want, context)
		}
	}
	if strings.Contains(context, "�") || strings.Index(context, "Latest message addressed") > g.Policy.ContextMaxBytes+1 {
		t.Fatalf("invalid history: %s", context)
	}
}

func TestGroupHistoryFitsWithoutTruncation(t *testing.T) {
	m, e, g := groupFixture(t)
	a := postWorking(t, e, g, "@alice question")
	answer := strings.Repeat("x", 9000) + " FINAL_DECISION"
	if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: a.ID, Body: answer}); err != nil {
		t.Fatal(err)
	}
	b := postWorking(t, e, g, "@bob continue")
	msg, err := e.Store().GetMessageByRef(g.ID, b.TriggerMsgCode)
	if err != nil {
		t.Fatal(err)
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	self := group.Member{ID: b.MemberID, PaneUID: b.PaneUID, Alias: b.MemberAlias}
	prompt := m.Groups().Dispatcher().BuildContextEnvelope(g, members, self, msg, b, false)
	if !strings.Contains(prompt, answer) || !strings.Contains(prompt, "@alice question") {
		t.Fatal("history truncated despite sufficient space")
	}
}
