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
	env := m.Groups().state.dispatcher.buildContextEnvelope(g, members, dodoMem, start.Message, start.Dispatches[0], true)
	if !strings.Contains(env, "Group Admin") || !strings.Contains(env, "@dodo (admin)") || !strings.Contains(env, "handoff_to: []") {
		t.Fatalf("expected admin envelope details, got:\n%s", env)
	}

	// Non-admin reply with @all returns warning and 0 dispatches.
	aliceStart, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@alice hi"})
	if err != nil {
		t.Fatal(err)
	}
	aliceRaw, _ := json.Marshal(map[string]any{"group": g.ID, "dispatch": aliceStart.Dispatches[0].ID, "body": "@all ping"})
	aliceOut := m.Groups().groupTools("pn_alice")[0].Execute(context.Background(), nil, aliceRaw)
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
	dodoOut := m.Groups().groupTools("pn_dodo")[0].Execute(context.Background(), nil, dodoRaw)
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
	supOut := m.Groups().groupTools("pn_dodo")[0].Execute(context.Background(), nil, standaloneSuppressed)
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
	taskOut := m.Groups().groupTools("pn_dodo")[0].Execute(context.Background(), nil, standaloneTask)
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
	sendAdmin, err := m.Groups().muxGroup(context.Background(), group.Request{
		Op:            "group.send",
		Group:         g.ID,
		CallerPaneUID: "pn_dodo",
		Body:          "@all admin rpc broadcast",
	})
	if err != nil || sendAdmin.Message.SenderType != group.SenderAgent || len(sendAdmin.Dispatches) != 2 {
		t.Fatalf("expected admin group.send @all to dispatch 2 peers, got %+v err=%v", sendAdmin, err)
	}
	sendPeer, err := m.Groups().muxGroup(context.Background(), group.Request{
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
	if _, err := m.Groups().muxGroup(context.Background(), group.Request{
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
	m.Groups().state.dispatcher.recordSettledSession(g.ID, dodoMem.ID, dodoMem.PaneUID, "h1", "h2")
	off := false
	if _, err := m.Groups().UpdateGroupMember(context.Background(), group.UpdateMemberRequest{
		Group:  g.ID,
		Member: dodoMem.ID,
		Admin:  &off,
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Groups().state.dispatcher.sessionDigest(dodoMem.ID, dodoMem.PaneUID); ok {
		t.Fatal("expected session digest cleared after toggling admin")
	}

	// Independent / critique envelopes still never advertise handoff_to.
	indPol := group.DefaultPolicy()
	indPol.DispatchMode = group.DispatchModeIndependent
	dodoMem.Admin = true
	indEnv := m.Groups().state.dispatcher.buildContextEnvelope(group.Group{ID: g.ID, Name: g.Name, Policy: indPol}, members, dodoMem, start.Message, start.Dispatches[0], true)
	if strings.Contains(indEnv, "handoff_to") {
		t.Fatalf("independent envelope must not advertise handoff_to:\n%s", indEnv)
	}

	// P2-3a: External CLI (isNative=false) non-admin broadcast hint uses --handoff, not handoff_to.
	aliceMem := group.Member{Alias: "alice", AgentID: "claude", PaneUID: "pn_alice"}
	cliEnv := m.Groups().state.dispatcher.buildContextEnvelope(group.Group{ID: g.ID, Name: g.Name, Policy: group.DefaultPolicy()}, members, aliceMem, aliceStart.Message, aliceStart.Dispatches[0], false)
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
	if _, err := m.Groups().muxGroup(context.Background(), group.Request{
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
	if _, err := m.Groups().StopGroupDispatches(g.ID, ""); err != nil {
		t.Fatal(err)
	}
	disc, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Discuss: true, Body: "@dodo @alice compare"})
	if err != nil || len(disc.Dispatches) != 2 {
		t.Fatalf("discuss post failed: %+v err=%v", disc, err)
	}
	discSend, err := m.Groups().muxGroup(context.Background(), group.Request{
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
	out := m.Groups().groupTools("pn_dodo")[0].Execute(context.Background(), nil, raw)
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
	sendResp, err := m.Groups().muxGroup(context.Background(), group.Request{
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

func TestGroupAdminMarkedEnvelopePromptAndDispatch(t *testing.T) {
	m, e, g := groupFixture(t)
	d := m.Groups().state.dispatcher

	agyMem, err := e.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "agy",
		AgentID: "agy",
		PaneUID: "pn_agy",
		Admin:   true,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	codexMem, err := e.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "codex",
		AgentID: "codex",
		PaneUID: "pn_codex",
		Admin:   true,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}

	assertNoForbiddenCLI := func(label, env string) {
		t.Helper()
		for _, bad := range []string{"dodo group send", "dodo group reply", "--handoff", "handoff_to"} {
			if strings.Contains(env, bad) {
				t.Fatalf("%s must not contain %q:\n%s", label, bad, env)
			}
		}
	}

	// 1. Admin agy & codex envelopes include Group Admin + BEGIN/END + @alias/@all + backtick guidance, no CLI/handoff flags.
	agyStart, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@agy coordinate"})
	if err != nil || len(agyStart.Dispatches) != 1 {
		t.Fatal(agyStart, err)
	}
	codexStart, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@codex coordinate"})
	if err != nil || len(codexStart.Dispatches) != 1 {
		t.Fatal(codexStart, err)
	}
	for _, tc := range []struct {
		name string
		mem  group.Member
		msg  group.Message
		disp group.Dispatch
	}{
		{"admin_agy", agyMem, agyStart.Message, agyStart.Dispatches[0]},
		{"admin_codex", codexMem, codexStart.Message, codexStart.Dispatches[0]},
	} {
		env := d.buildContextEnvelope(g, members, tc.mem, tc.msg, tc.disp, false)
		for _, want := range []string{"Group Admin", "BEGIN/END", "@alias", "@all", "`@alias`"} {
			if !strings.Contains(env, want) {
				t.Fatalf("%s missing %q:\n%s", tc.name, want, env)
			}
		}
		assertNoForbiddenCLI(tc.name, env)
	}

	// 2. Admin agy/codex in independent, /discuss, summary, critique omit dispatch hint.
	indPol := group.DefaultPolicy()
	indPol.DispatchMode = group.DispatchModeIndependent
	indEnv := d.buildContextEnvelope(group.Group{ID: g.ID, Name: g.Name, Policy: indPol}, members, agyMem, agyStart.Message, agyStart.Dispatches[0], false)
	if strings.Contains(indEnv, "inside your BEGIN/END reply dispatches directly") {
		t.Fatalf("independent envelope must omit dispatch hint:\n%s", indEnv)
	}
	discPost, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Discuss: true, Body: "@agy @codex compare"})
	if err != nil {
		t.Fatal(err)
	}
	discEnv := d.buildContextEnvelope(discPost.Group, members, agyMem, discPost.Message, discPost.Dispatches[0], false)
	if strings.Contains(discEnv, "inside your BEGIN/END reply dispatches directly") {
		t.Fatalf("/discuss envelope must omit dispatch hint:\n%s", discEnv)
	}
	sumMsg := group.Message{GroupSeq: 99, Code: "gmsg_sum", RoundSeq: agyStart.Message.RoundSeq, Intent: "summary", SenderType: group.SenderHuman, SenderAlias: "human", Body: "summarize"}
	sumEnv := d.buildContextEnvelope(g, members, codexMem, sumMsg, codexStart.Dispatches[0], false)
	if strings.Contains(sumEnv, "inside your BEGIN/END reply dispatches directly") {
		t.Fatalf("summary envelope must omit dispatch hint:\n%s", sumEnv)
	}
	critEnv := d.buildContextEnvelope(g, members, codexMem, group.Message{Intent: group.IntentCritique, Code: agyStart.Message.Code, RoundSeq: agyStart.Message.RoundSeq}, codexStart.Dispatches[0], false)
	if strings.Contains(critEnv, "inside your BEGIN/END reply dispatches directly") {
		t.Fatalf("critique envelope must omit dispatch hint:\n%s", critEnv)
	}

	// 3. Non-admin agy/codex with AutoAgentMentions false vs true (with/without AllowAgentBroadcast).
	nonAdminAgy := agyMem
	nonAdminAgy.Admin = false
	offEnv := d.buildContextEnvelope(g, members, nonAdminAgy, agyStart.Message, agyStart.Dispatches[0], false)
	if strings.Contains(offEnv, "dispatch automatically") || strings.Contains(offEnv, "dispatches directly") {
		t.Fatalf("non-admin auto=false must omit dispatch hint:\n%s", offEnv)
	}
	assertNoForbiddenCLI("non_admin_off", offEnv)

	autoPol := group.DefaultPolicy()
	autoPol.AutoAgentMentions = true
	autoPol.AllowAgentBroadcast = false
	autoNoBCE := d.buildContextEnvelope(group.Group{ID: g.ID, Name: g.Name, Policy: autoPol}, members, nonAdminAgy, agyStart.Message, agyStart.Dispatches[0], false)
	if !strings.Contains(autoNoBCE, "@all broadcast is disabled") || !strings.Contains(autoNoBCE, "`@alias`") {
		t.Fatalf("expected auto=true broadcast=false hint:\n%s", autoNoBCE)
	}
	assertNoForbiddenCLI("non_admin_auto_no_bc", autoNoBCE)

	autoPol.AllowAgentBroadcast = true
	autoBCE := d.buildContextEnvelope(group.Group{ID: g.ID, Name: g.Name, Policy: autoPol}, members, nonAdminAgy, agyStart.Message, agyStart.Dispatches[0], false)
	if !strings.Contains(autoBCE, "Plain @alias and @all mentions inside your BEGIN/END reply dispatch automatically") {
		t.Fatalf("expected auto=true broadcast=true hint:\n%s", autoBCE)
	}
	assertNoForbiddenCLI("non_admin_auto_bc", autoBCE)

	// 4. End-to-end settleFromPTYCapture(..., marked=true) for admin agy -> dispatches @bob & registers report-back batch.
	agyDisp := agyStart.Dispatches[0]
	agyAfter := "BEGIN-" + agyDisp.ID + "\n\n@bob please review the diff\n\nEND-" + agyDisp.ID
	d.settleFromPTYCapture(agyDisp.ID, "", agyAfter, "", true)
	rAgy, err := e.Store().Round(g.ID, agyStart.Message.Code)
	if err != nil {
		t.Fatal(err)
	}
	if len(rAgy.Dispatches) != 2 || rAgy.Dispatches[0].CaptureSource != group.CapturePTYCapture || rAgy.Dispatches[1].MemberAlias != "bob" {
		t.Fatalf("expected admin agy pty_capture reply + @bob dispatch, got %+v", rAgy.Dispatches)
	}
	bobDisp := rAgy.Dispatches[1]
	if _, _, _, err := e.SettleReply(group.SettleInput{
		DispatchID:    bobDisp.ID,
		Body:          "diff looks good",
		CaptureSource: group.CaptureCLIReply,
	}); err != nil {
		t.Fatal(err)
	}
	rAgyAfter, err := e.Store().Round(g.ID, agyStart.Message.Code)
	if err != nil {
		t.Fatal(err)
	}
	var cbMsg group.Message
	var cbDisp group.Dispatch
	for _, msg := range rAgyAfter.Messages {
		if msg.Intent == group.IntentCallback {
			cbMsg = msg
			break
		}
	}
	for _, dsp := range rAgyAfter.Dispatches {
		if dsp.TriggerMsgCode == cbMsg.Code {
			cbDisp = dsp
			break
		}
	}
	if cbMsg.Code == "" || cbDisp.ID == "" {
		t.Fatalf("expected report-back callback for admin agy, got msgs=%+v disps=%+v", rAgyAfter.Messages, rAgyAfter.Dispatches)
	}
	cbEnv := d.buildContextEnvelope(g, members, agyMem, cbMsg, cbDisp, false)
	if !strings.Contains(cbEnv, "<delegation_report") || !strings.Contains(cbEnv, "WITHOUT bare @alias/@all mentions") {
		t.Fatalf("expected marked-envelope delegation_report closing instructions:\n%s", cbEnv)
	}
	assertNoForbiddenCLI("agy_callback_report", cbEnv)

	// 5. End-to-end settleMarkedOrHook(..., marked=true) for admin codex -> CaptureHookStop + @all excluding self.
	codexDisp := codexStart.Dispatches[0]
	hookReply := "BEGIN-" + codexDisp.ID + "\n\n@all check status\n\nEND-" + codexDisp.ID
	if ok := d.settleMarkedOrHook(context.Background(), codexDisp.ID, hookReply, true); !ok {
		t.Fatal("expected settleMarkedOrHook to handle marked codex reply")
	}
	rCodex, err := e.Store().Round(g.ID, codexStart.Message.Code)
	if err != nil {
		t.Fatal(err)
	}
	if rCodex.Dispatches[0].CaptureSource != group.CaptureHookStop {
		t.Fatalf("expected CaptureHookStop, got %q", rCodex.Dispatches[0].CaptureSource)
	}
	if len(rCodex.Dispatches) != 4 { // codex + alice, bob, agy
		t.Fatalf("expected 3 peer dispatches from admin codex @all (4 total), got %+v", rCodex.Dispatches)
	}
	for _, dsp := range rCodex.Dispatches[1:] {
		if dsp.MemberAlias == "codex" {
			t.Fatal("admin codex must not self-dispatch on @all")
		}
	}

	// 6. End-to-end unmarked fallback (marked=false) for an admin external CLI -> 0 downstream dispatches.
	extAdmin, err := e.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "claude-admin",
		AgentID: "claude",
		PaneUID: "pn_claude_admin",
		Admin:   true,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	ext1, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@" + extAdmin.Alias + " fallback pty"})
	if err != nil {
		t.Fatal(err)
	}
	trigLine := "[trigger-ext1]"
	d.settleFromPTYCapture(ext1.Dispatches[0].ID, "", trigLine+"\n@bob @all should not wake\n", trigLine, false)
	rExt1, err := e.Store().Round(g.ID, ext1.Message.Code)
	if err != nil || rExt1.Replied != 1 || len(rExt1.Dispatches) != 1 {
		t.Fatalf("expected unmarked pty_capture fallback to dispatch 0 peers, got %+v err=%v", rExt1, err)
	}

	ext2, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@" + extAdmin.Alias + " fallback hook"})
	if err != nil {
		t.Fatal(err)
	}
	if ok := d.settleMarkedOrHook(context.Background(), ext2.Dispatches[0].ID, "@bob @all should not wake", false); !ok {
		t.Fatal("expected settleMarkedOrHook to handle unmarked hook reply")
	}
	rExt2, err := e.Store().Round(g.ID, ext2.Message.Code)
	if err != nil || rExt2.Replied != 1 || len(rExt2.Dispatches) != 1 {
		t.Fatalf("expected unmarked hook_stop fallback to dispatch 0 peers, got %+v err=%v", rExt2, err)
	}
}

func TestGroupAdminControlsHistoryOnly(t *testing.T) {
	m, e, g := groupFixture(t)
	setAdmin := func(value bool) {
		t.Helper()
		if _, err := e.Store().UpdateMember(g.ID, "alice", func(mem *group.Member) error { mem.Admin = value; return nil }); err != nil {
			t.Fatal(err)
		}
	}
	setAdmin(true)
	skip := true
	req := group.Request{Op: "group.update_member", Group: g.Name, CallerPaneUID: "pn_alice", Alias: "bob", SkipHistory: &skip}
	resp, err := m.Groups().muxGroup(t.Context(), req)
	if err != nil || resp.Member == nil || !resp.Member.SkipHistory || resp.Member.PaneUID != "" {
		t.Fatalf("admin edit: %+v %v", resp, err)
	}
	read := group.Request{Op: "group.history", CallerPaneUID: "pn_bob", Group: g.ID}
	if _, err := m.Groups().muxGroup(t.Context(), read); err == nil {
		t.Fatal("history still accessible")
	}
	skip = false
	other, err := e.Store().CreateGroup("other", "", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := e.Store().AddMember(group.Member{GroupID: other.ID, Alias: "bob", AgentID: "bob", PaneUID: "pn_other"}, false); err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*group.Request){
		func(r *group.Request) { r.Admin = &skip },
		func(r *group.Request) { r.Restart = true },
		func(r *group.Request) { r.NewAlias = "changed" },
		func(r *group.Request) { r.PrivilegeMode = "full" },
		func(r *group.Request) { r.CallerPaneUID = "pn_bob" },
		func(r *group.Request) { r.Group = other.ID },
	} {
		bad := req
		change(&bad)
		if _, err := m.Groups().muxGroup(t.Context(), bad); err == nil {
			t.Fatalf("accepted forbidden update: %+v", bad)
		}
	}
	raw, _ := json.Marshal(map[string]any{"group": g.ID, "alias": "bob", "enabled": true})
	call := func(uid string) bool {
		t.Helper()
		for _, tool := range m.Groups().groupTools(uid) {
			if tool.Name() == "GroupSetHistory" {
				return !tool.Execute(t.Context(), nil, raw).IsError
			}
		}
		t.Fatal("missing GroupSetHistory")
		return false
	}
	if call("pn_bob") || !call("pn_alice") {
		t.Fatal("unexpected native tool permissions")
	}
	if _, err := m.Groups().muxGroup(t.Context(), read); err != nil {
		t.Fatal(err)
	}
	// Admin targeting a missing alias gets ErrMemberNotFound (not unauthorized).
	if _, err := e.Store().SetMemberHistoryByAdmin(g.ID, "pn_alice", "no_such_member", false); err != group.ErrMemberNotFound {
		t.Fatalf("expected ErrMemberNotFound for missing alias, got %v", err)
	}
	// Toggling history invalidates the target member's cached session digest.
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	var bobID string
	for _, mem := range members {
		if mem.Alias == "bob" {
			bobID = mem.ID
			break
		}
	}
	m.Groups().state.dispatcher.recordSettledSession(g.ID, bobID, "pn_bob", "static-hash", "decisions-hash")
	if _, ok := m.Groups().state.dispatcher.sessionDigest(bobID, "pn_bob"); !ok {
		t.Fatal("expected seeded session digest")
	}
	if _, err := m.Groups().muxGroup(t.Context(), group.Request{Op: "group.update_member", Group: g.Name, CallerPaneUID: "pn_alice", Alias: "bob", SkipHistory: ptrBool(true)}); err != nil {
		t.Fatal(err)
	}
	if _, ok := m.Groups().state.dispatcher.sessionDigest(bobID, "pn_bob"); ok {
		t.Fatal("expected session digest cleared after SkipHistory toggle")
	}
	setAdmin(false)
	if call("pn_alice") {
		t.Fatal("revoked admin retained permission")
	}
	if _, err := m.Groups().muxGroup(t.Context(), req); err == nil {
		t.Fatal("revoked admin retained CLI permission")
	}
}

func ptrBool(v bool) *bool { return &v }
