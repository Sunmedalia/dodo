package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"dodo/internal/group"
)

func TestGroupAdminNativeToolAndRPC(t *testing.T) {
	m, e, g := groupFixture(t)
	dodoMem, err := e.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "dodo",
		AgentID: "dodo",
		PaneUID: "pn_dodo",
		Admin:   true,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	// Context envelope shows Group Admin role and instructions.
	start, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@dodo you are admin, broadcast"})
	if err != nil || len(start.Dispatches) != 1 {
		t.Fatal(start, err)
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	env := m.groups.dispatcher.buildContextEnvelope(g, members, dodoMem, start.Message, start.Dispatches[0], true)
	if !strings.Contains(env, "Group Admin") || !strings.Contains(env, "@dodo (admin)") || !strings.Contains(env, "handoff_to: []") {
		t.Fatalf("expected admin envelope details, got:\n%s", env)
	}

	// Non-admin reply with @all returns warning and 0 dispatches.
	aliceStart, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@alice hi"})
	if err != nil {
		t.Fatal(err)
	}
	aliceRaw, _ := json.Marshal(map[string]any{"group": g.ID, "dispatch": aliceStart.Dispatches[0].ID, "body": "@all ping"})
	aliceOut := m.groupTools("pn_alice")[0].Execute(context.Background(), nil, aliceRaw)
	if aliceOut.IsError {
		t.Fatal(aliceOut.Text)
	}
	var aliceResp map[string]any
	if err := json.Unmarshal([]byte(aliceOut.Text), &aliceResp); err != nil {
		t.Fatal(err)
	}
	if aliceResp["dispatch_count"] != float64(0) || !strings.Contains(aliceResp["warning"].(string), "broadcasts are disabled") {
		t.Fatalf("expected 0 dispatches + warning, got %s", aliceOut.Text)
	}

	// Admin reply with @all via GroupPost dispatches to alice & bob (not self).
	dodoRaw, _ := json.Marshal(map[string]any{"group": g.ID, "dispatch": start.Dispatches[0].ID, "body": "@all roll call"})
	dodoOut := m.groupTools("pn_dodo")[0].Execute(context.Background(), nil, dodoRaw)
	if dodoOut.IsError {
		t.Fatal(dodoOut.Text)
	}
	var dodoResp map[string]any
	if err := json.Unmarshal([]byte(dodoOut.Text), &dodoResp); err != nil {
		t.Fatal(err)
	}
	if dodoResp["dispatch_count"] != float64(2) {
		t.Fatalf("expected admin GroupPost to dispatch 2 peers, got %s", dodoOut.Text)
	}

	// Admin standalone GroupPost (no dispatch) inherits active round and suppresses via handoff_to: [].
	dodoFollow := postWorking(t, e, g, "@dodo coordinate")
	standaloneSuppressed, _ := json.Marshal(map[string]any{"group": g.ID, "body": "@all fyi only", "handoff_to": []string{}})
	supOut := m.groupTools("pn_dodo")[0].Execute(context.Background(), nil, standaloneSuppressed)
	if supOut.IsError {
		t.Fatal(supOut.Text)
	}
	var supResp map[string]any
	if err := json.Unmarshal([]byte(supOut.Text), &supResp); err != nil {
		t.Fatal(err)
	}
	if supResp["dispatch_count"] != float64(0) {
		t.Fatalf("expected handoff_to:[] to dispatch 0 peers, got %s", supOut.Text)
	}
	// Standalone Admin GroupPost mentioning @alice inherits dodoFollow's round.
	standaloneTask, _ := json.Marshal(map[string]any{"group": g.ID, "body": "@alice check tests"})
	taskOut := m.groupTools("pn_dodo")[0].Execute(context.Background(), nil, standaloneTask)
	if taskOut.IsError {
		t.Fatal(taskOut.Text)
	}
	var taskResp struct {
		DispatchCount int           `json:"dispatch_count"`
		Message       group.Message `json:"message"`
	}
	if err := json.Unmarshal([]byte(taskOut.Text), &taskResp); err != nil {
		t.Fatal(err)
	}
	if taskResp.DispatchCount != 1 || taskResp.Message.RoundSeq != dodoFollow.TriggerMsgSeq {
		t.Fatalf("expected standalone admin task in round #%d with 1 dispatch, got %+v", dodoFollow.TriggerMsgSeq, taskResp)
	}

	// group.send RPC: admin can dispatch @all as SenderAgent; non-admin gets warning.
	sendAdmin, err := m.muxGroup(context.Background(), group.Request{
		Op:            "group.send",
		Group:         g.ID,
		CallerPaneUID: "pn_dodo",
		Body:          "@all admin rpc broadcast",
	})
	if err != nil || sendAdmin.Message.SenderType != group.SenderAgent || len(sendAdmin.Dispatches) != 2 {
		t.Fatalf("expected admin group.send @all to dispatch 2 peers, got %+v err=%v", sendAdmin, err)
	}
	sendPeer, err := m.muxGroup(context.Background(), group.Request{
		Op:            "group.send",
		Group:         g.ID,
		CallerPaneUID: "pn_alice",
		Body:          "@bob plain note",
	})
	if err != nil || len(sendPeer.Dispatches) != 0 || sendPeer.Warning == "" {
		t.Fatalf("expected non-admin group.send warning with 0 dispatches, got %+v err=%v", sendPeer, err)
	}

	// --wait deadlock guard when group concurrency is 1 and caller holds working dispatch.
	pol := group.DefaultPolicy()
	pol.MaxParallelAgents = 1
	if _, err := e.Store().UpdateGroupPolicy(g.ID, pol); err != nil {
		t.Fatal(err)
	}
	if _, err := m.muxGroup(context.Background(), group.Request{
		Op:            "group.send",
		Group:         g.ID,
		CallerPaneUID: "pn_dodo",
		Body:          "@alice wait deadlock check",
		Wait:          true,
		TimeoutMs:     50,
	}); err == nil || !strings.Contains(err.Error(), "concurrency slot") {
		t.Fatalf("expected --wait deadlock guard error, got %v", err)
	}

	// Toggle admin clears session digest.
	m.groups.dispatcher.recordSettledSession(g.ID, dodoMem.ID, dodoMem.PaneUID, "h1", "h2")
	off := false
	if _, err := m.UpdateGroupMember(context.Background(), group.UpdateMemberRequest{
		Group:  g.ID,
		Member: dodoMem.ID,
		Admin:  &off,
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.groups.dispatcher.sessionDigest(dodoMem.ID, dodoMem.PaneUID); ok {
		t.Fatal("expected session digest cleared after toggling admin")
	}

	// Independent / critique envelopes still never advertise handoff_to.
	indPol := group.DefaultPolicy()
	indPol.DispatchMode = group.DispatchModeIndependent
	dodoMem.Admin = true
	indEnv := m.groups.dispatcher.buildContextEnvelope(group.Group{ID: g.ID, Name: g.Name, Policy: indPol}, members, dodoMem, start.Message, start.Dispatches[0], true)
	if strings.Contains(indEnv, "handoff_to") {
		t.Fatalf("independent envelope must not advertise handoff_to:\n%s", indEnv)
	}

	// P2-3a: External CLI (isNative=false) non-admin broadcast hint uses --handoff, not handoff_to.
	aliceMem := group.Member{Alias: "alice", AgentID: "claude", PaneUID: "pn_alice"}
	cliEnv := m.groups.dispatcher.buildContextEnvelope(group.Group{ID: g.ID, Name: g.Name, Policy: group.DefaultPolicy()}, members, aliceMem, aliceStart.Message, aliceStart.Dispatches[0], false)
	if !strings.Contains(cliEnv, "--handoff") || strings.Contains(cliEnv, "in handoff_to") {
		t.Fatalf("expected external CLI envelope to reference --handoff, got:\n%s", cliEnv)
	}

	// P2-3d: --wait deadlock guard also triggers when caller holds a DispatchPermission dispatch.
	dodoMem.Admin = true
	if _, err := e.Store().UpdateMember(g.ID, dodoMem.ID, func(mm *group.Member) error { mm.Admin = true; return nil }); err != nil {
		t.Fatal(err)
	}
	permPost, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@dodo needs permission"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := e.MarkDispatchStatus(permPost.Dispatches[0].ID, group.DispatchPermission, "approve"); err != nil {
		t.Fatal(err)
	}
	if _, err := m.muxGroup(context.Background(), group.Request{
		Op:            "group.send",
		Group:         g.ID,
		CallerPaneUID: "pn_dodo",
		Body:          "@alice permission deadlock check",
		Wait:          true,
		TimeoutMs:     50,
	}); err == nil || !strings.Contains(err.Error(), "concurrency slot") {
		t.Fatalf("expected --wait deadlock guard on DispatchPermission, got %v", err)
	}

	// Admin running group.send without --reply-to during an active /discuss
	// dispatch inherits that round and cannot delegate.
	if _, err := m.StopGroupDispatches(g.ID, ""); err != nil {
		t.Fatal(err)
	}
	disc, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Discuss: true, Body: "@dodo @alice compare"})
	if err != nil || len(disc.Dispatches) != 2 {
		t.Fatalf("discuss post failed: %+v err=%v", disc, err)
	}
	discSend, err := m.muxGroup(context.Background(), group.Request{
		Op:            "group.send",
		Group:         g.ID,
		CallerPaneUID: "pn_dodo",
		Body:          "@bob try delegate during discuss",
	})
	if err != nil {
		t.Fatalf("unexpected error on admin discuss note: %v", err)
	}
	if len(discSend.Dispatches) != 0 || discSend.Message.RoundSeq != disc.Message.RoundSeq {
		t.Fatalf("expected admin group.send to inherit /discuss round with 0 dispatches, got %+v", discSend)
	}
}

func TestGroupAdminMultiGroupActiveRoundInheritance(t *testing.T) {
	m, e, g1 := groupFixture(t)
	if _, err := e.Store().AddMember(group.Member{
		GroupID: g1.ID,
		Alias:   "dodo",
		AgentID: "dodo",
		PaneUID: "pn_dodo",
		Admin:   true,
	}, false); err != nil {
		t.Fatal(err)
	}
	g2, err := e.Store().CreateGroup("second", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store().AddMember(group.Member{
		GroupID: g2.ID,
		Alias:   "dodo",
		AgentID: "dodo",
		PaneUID: "pn_dodo",
		Admin:   true,
	}, false); err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store().AddMember(group.Member{
		GroupID: g2.ID,
		Alias:   "alice",
		AgentID: "alice",
		PaneUID: "pn_alice",
	}, false); err != nil {
		t.Fatal(err)
	}

	// Older active dispatch in g1 so an unscoped lookup would return g1.
	_ = postWorking(t, e, g1, "@dodo working in g1")
	// Newer active /discuss dispatch in g2.
	g2Disc, err := e.PostMessage(group.PostInput{GroupRef: g2.ID, Discuss: true, Body: "@dodo @alice compare"})
	if err != nil || len(g2Disc.Dispatches) != 2 {
		t.Fatalf("g2 discuss post failed: %+v err=%v", g2Disc, err)
	}
	if _, _, err := e.MarkDispatchStatus(g2Disc.Dispatches[0].ID, group.DispatchWorking, ""); err != nil {
		t.Fatal(err)
	}

	// Standalone GroupPost targeting g2 without dispatch/reply_to inherits g2's /discuss round.
	raw, _ := json.Marshal(map[string]any{"group": g2.ID, "body": "@alice try delegate from g2"})
	out := m.groupTools("pn_dodo")[0].Execute(context.Background(), nil, raw)
	if out.IsError {
		t.Fatal(out.Text)
	}
	var resp struct {
		DispatchCount int           `json:"dispatch_count"`
		Message       group.Message `json:"message"`
	}
	if err := json.Unmarshal([]byte(out.Text), &resp); err != nil {
		t.Fatal(err)
	}
	if resp.DispatchCount != 0 || resp.Message.RoundSeq != g2Disc.Message.RoundSeq {
		t.Fatalf("expected standalone GroupPost to inherit g2 /discuss round #%d with 0 dispatches, got %+v", g2Disc.Message.RoundSeq, resp)
	}

	// Standalone group.send targeting g2 without ReplyTo also inherits g2's /discuss round.
	sendResp, err := m.muxGroup(context.Background(), group.Request{
		Op:            "group.send",
		Group:         g2.ID,
		CallerPaneUID: "pn_dodo",
		Body:          "@alice try rpc delegate from g2",
	})
	if err != nil {
		t.Fatalf("unexpected error on g2 group.send: %v", err)
	}
	if len(sendResp.Dispatches) != 0 || sendResp.Message.RoundSeq != g2Disc.Message.RoundSeq {
		t.Fatalf("expected standalone group.send to inherit g2 /discuss round #%d with 0 dispatches, got %+v", g2Disc.Message.RoundSeq, sendResp)
	}
}
