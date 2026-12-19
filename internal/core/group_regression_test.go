package core

import (
	"context"
	"encoding/json"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/daemon"
	"dodo/internal/group"
)

func groupFixture(t *testing.T) (*WorkspaceManager, *group.Engine, group.Group) {
	dir := t.TempDir()
	m := NewWorkspaceManager(ManagerOptions{Root: dir, Config: config.Default(), InboxPath: filepath.Join(dir, "inbox", "test.jsonl"), SkipTermPTY: true})
	t.Cleanup(m.Close)
	orig, _, err := m.groupEngine()
	if err != nil {
		t.Fatal(err)
	}
	// Share the real SQLite store with the manager, but control delivery manually.
	// No live PTY, model, or external command is used.
	e := group.NewEngine(orig.Store(), nil)
	m.groups.mu.Lock()
	m.groups.engine = e
	m.groups.mu.Unlock()
	g, err := e.Store().CreateGroup("review", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"alice", "bob"} {
		_, err = e.Store().AddMember(group.Member{Alias: n, PaneUID: "pn_" + n, AgentID: n, GroupID: g.ID}, false)
		if err != nil {
			t.Fatal(err)
		}
	}
	return m, e, g
}

func postWorking(t *testing.T, e *group.Engine, g group.Group, body string) group.Dispatch {
	r, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: body})
	if err != nil || len(r.Dispatches) != 1 {
		t.Fatal(err, r)
	}
	d := r.Dispatches[0]
	_, _, err = e.MarkDispatchStatus(d.ID, group.DispatchWorking, "")
	if err != nil {
		t.Fatal(err)
	}
	return d
}

func TestGroupLateStop(t *testing.T) {
	m, e, g := groupFixture(t)
	a := postWorking(t, e, g, "@alice first")
	_, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: a.ID, Body: "answer first"})
	if !ok || err != nil {
		t.Fatal(err)
	}
	b := postWorking(t, e, g, "@alice second")
	disp := m.groups.dispatcher
	ch := make(chan string, 1)
	disp.mu.Lock()
	disp.hookStopSignals[b.ID] = ch
	disp.mu.Unlock()
	disp.setPendingGroupContext(b.PaneUID, b.ID, "second")
	req := daemon.MuxHookRequest{SessionID: "s", Message: "[dispatch " + b.ID + "]", Payload: map[string]any{"turn_id": "turn-b"}}
	if m.takePendingGroupContext(b.PaneUID, req) != "second" {
		t.Fatal("context not bound")
	}
	m.notifyGroupHookStop(a.PaneUID, "late stop from first", nil)
	m.notifyGroupHookStop(a.PaneUID, "late turn", map[string]any{"turn_id": "turn-a", "session_id": "s"})
	m.notifyGroupHookStop(b.PaneUID, "right turn", map[string]any{"turn_id": "turn-b", "session_id": "s"})
	select {
	case got := <-ch:
		if got != "right turn" {
			t.Fatal(got)
		}
	default:
		t.Fatal("missing correlated hook")
	}

	d, _ := e.Store().GetDispatch(b.ID)
	msgs, _ := e.Store().ListMessages(g.ID, 0, 10)
	if d.Status == group.DispatchReplied {
		t.Errorf("second dispatch already replied with %q", msgs[len(msgs)-1].Body)
	}
}

func TestGroupNativeToolMembership(t *testing.T) {
	m, e, g := groupFixture(t)
	d := postWorking(t, e, g, "@bob review")
	raw, _ := json.Marshal(map[string]string{"group": g.ID, "dispatch": d.ID, "body": "reply by alice"})
	out := m.groupTools("pn_alice")[0].Execute(context.Background(), nil, raw)
	updated, _ := e.Store().GetDispatch(d.ID)
	if !out.IsError || updated.Status != group.DispatchWorking {
		t.Errorf("alice settled bob's dispatch: %s", out.Text)
	}
}

func TestGroupPauseAndResume(t *testing.T) {
	m, e, g := groupFixture(t)
	d := postWorking(t, e, g, "@alice test")
	handoff := func(d group.Dispatch) []group.Dispatch {
		peer := "alice"
		if d.MemberAlias == "alice" {
			peer = "bob"
		}
		_, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: d.ID, Body: "@" + peer + " go", HandoffTo: []string{peer}})
		if !ok || err != nil {
			t.Fatal(err)
		}
		active, _ := e.Store().ActiveDispatches(g.ID)
		return active
	}
	for i := 0; i < 3; i++ {
		next := handoff(d)
		if len(next) != 1 {
			t.Fatal("expected one handoff", next)
		}
		d = next[0]
	}
	if len(handoff(d)) != 0 {
		t.Fatal("did not pause")
	}
	r, err := m.muxGroup(context.Background(), group.Request{Op: "group.send", Group: g.ID, CallerPaneUID: "pn_alice", Body: "@bob go"})
	if err == nil && len(r.Dispatches) > 0 {
		t.Errorf("group paused=%t yet group.send scheduled %d dispatch", r.Group.LoopGuard.Paused, len(r.Dispatches))
	}
	_, _ = e.CancelDispatches(g.ID, "")
	c, err := e.ContinueLoop(g.ID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if len(c.Dispatches) == 0 {
		t.Fatal("no resumed dispatch")
	}
	first := handoff(c.Dispatches[0])
	if len(first) != 1 {
		t.Fatalf("expected one additional hop, got %d", len(first))
	}
	if ds := handoff(first[0]); len(ds) > 0 {
		t.Errorf("continue(1) still allowed hop %d", ds[0].HopDepth)
	}
}

func TestGroupUnread(t *testing.T) {
	m, e, g := groupFixture(t)
	a := postWorking(t, e, g, "@alice first")
	e.Store().UpdateMemberLastSeen(a.MemberID, a.TriggerMsgSeq)
	_, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "important note while working"})
	if err != nil {
		t.Fatal(err)
	}
	_, _, _, err = e.SettleReply(group.SettleInput{DispatchID: a.ID, Body: "done"})
	if err != nil {
		t.Fatal(err)
	}
	b := postWorking(t, e, g, "@alice next")
	msgs, _ := e.Store().ListMessages(g.ID, 0, 20)
	mem, _ := e.Store().ListMembers(g.ID)
	for _, self := range mem {
		if self.ID == b.MemberID {
			env := m.groups.dispatcher.buildContextEnvelope(g, mem, self, msgs[len(msgs)-1], b, true)
			if !strings.Contains(env, "important note") {
				t.Errorf("message #2 missing from next envelope, lastSeen=%d", self.LastSeenSeq)
			}
		}
	}
}

func TestGroupEcho(t *testing.T) {
	m, e, g := groupFixture(t)
	d := postWorking(t, e, g, "@alice hello")
	msgs, _ := e.Store().ListMessages(g.ID, 0, 20)
	mem, _ := e.Store().ListMembers(g.ID)
	env := m.groups.dispatcher.buildContextEnvelope(g, mem, mem[0], msgs[0], d, false)
	trigger := buildCompactTriggerLine(g, msgs[0], d, mem[0])
	delta := ExtractPTYReplyDelta(">", fmt.Sprint("> ", env, "\nmy actual reply\n>"), trigger)
	parsed := group.ParseMentions(delta, mem, "alice")
	if delta != "" || len(parsed.Targets) > 0 {
		t.Errorf("inline echo of %d bytes routed reply to %v", len(env), parsed.MentionAliases)
	}
}

func TestGroupAttachUnidentifiedTerminal(t *testing.T) {
	m, _, g := groupFixture(t)
	pane := m.FocusKind(PaneTerminal)
	if pane.DetectedAgentStatus() != nil || pane.ExternalAgentStatus() != nil {
		t.Fatal("unexpected agent")
	}
	member, err := m.AddGroupMember(context.Background(), group.AddMemberRequest{Group: g.ID, Pane: pane.UID, Alias: "test"})
	if err == nil {
		t.Errorf("accepted a terminal with no identified agent: agentID=%s", member.AgentID)
	}
}

func TestGroupSecondManager(t *testing.T) {
	m, e, g := groupFixture(t)
	d := postWorking(t, e, g, "@alice first")
	m2 := NewWorkspaceManager(ManagerOptions{Root: m.root, Config: config.Default(), InboxPath: m.InboxPath(), SkipTermPTY: true})
	defer m2.Close()
	_, err := m2.ListGroups()
	if err != nil {
		t.Fatal(err)
	}
	actual, _ := e.Store().GetDispatch(d.ID)
	if actual.Status != group.DispatchWorking {
		t.Errorf("opening a second manager changed first dispatch to %s: %s", actual.Status, actual.ErrorText)
	}
}

func TestGroupWaitTimeout(t *testing.T) {
	m, _, g := groupFixture(t)
	// The stubbed delivery queue cannot complete before the wait deadline.
	r, err := m.muxGroup(context.Background(), group.Request{Op: "group.send", Group: g.ID, Body: "@alice ping", Wait: true, TimeoutMs: 20})
	if err != nil || r.OK || !r.TimedOut || len(r.Dispatches) != 1 {
		t.Fatalf("timeout: %+v %v", r, err)
	}
	if r.Dispatches[0].Status != group.DispatchQueued {
		t.Errorf("reported OK, status=%s, replies=%d", r.Dispatches[0].Status, len(r.Messages))
	}
}

func TestGroupConcurrentSlotLimit(t *testing.T) {
	m, _, g := groupFixture(t)
	d := m.groups.dispatcher
	g.Policy.MaxParallelAgents = 1
	if !d.acquire(t.Context(), g) {
		t.Fatal("first slot refused")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
	defer cancel()
	if d.acquire(ctx, g) {
		t.Fatal("exceeded concurrency limit")
	}
	d.release(g.ID)
	if !d.acquire(t.Context(), g) {
		t.Fatal("slot not released")
	}
	d.release(g.ID)
}

func TestGroupNoOperatorFallback(t *testing.T) {
	m, e, g := groupFixture(t)
	other, err := e.Store().CreateGroup("other", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	for _, req := range []group.Request{
		{Op: "group.send", Group: other.ID, CallerPaneUID: "pn_alice", Body: "@all cross-group"},
		{Op: "group.send", Group: g.ID, CallerPaneRef: "pn_unknown", Body: "@all stale"},
		{Op: "group.continue", Group: g.ID, CallerPaneRef: "pn_alice"},
		{Op: "group.summarize", Group: g.ID, CallerPaneUID: "pn_alice", Alias: "bob"},
	} {
		if _, err := m.muxGroup(context.Background(), req); err == nil {
			t.Errorf("allowed %+v", req)
		}
	}
	r, err := m.muxGroup(context.Background(), group.Request{Op: "group.send", Group: g.ID, CallerPaneUID: "pn_alice", Body: "@bob note"})
	if err != nil || r.Message == nil || r.Message.SenderType != group.SenderAgent || len(r.Dispatches) != 0 {
		t.Fatal(r, err)
	}
}
