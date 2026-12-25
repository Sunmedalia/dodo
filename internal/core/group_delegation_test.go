package core

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"

	"dodo/internal/group"
	o "dodo/internal/orchestration"
)

func TestDelegationReportAndGoalCoordinatorEnvelope(t *testing.T) {
	m, e, g := groupFixture(t)
	lead, err := e.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "lead",
		AgentID: "dodo",
		PaneUID: "pn_lead",
		Admin:   false, // non-admin!
	}, false)
	if err != nil {
		t.Fatal(err)
	}

	// Start a /goal round with non-admin @lead as coordinator.
	gres, err := e.StartGroupGoal(group.GroupGoalInput{
		GroupRef:    g.ID,
		Coordinator: "lead",
		Objective:   "Ship feature <X> & tests",
		MaxWaves:    4,
	})
	if err != nil {
		t.Fatal(err)
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	env := m.Groups().state.dispatcher.buildContextEnvelope(gres.Group, members, lead, gres.Message, gres.Dispatches[0], true)
	if !strings.Contains(env, `<group_goal round="#`) || !strings.Contains(env, `Ship feature &lt;X&gt; &amp; tests`) {
		t.Fatalf("expected escaped <group_goal> tag in coordinator envelope, got:\n%s", env)
	}
	if !strings.Contains(env, "Goal Coordinator for round #") || !strings.Contains(env, "handoff_to: []") {
		t.Fatalf("expected Goal Coordinator direct-delegation instructions for non-admin, got:\n%s", env)
	}

	// Non-admin @lead delegates to @alice and @bob.
	leadReply, err := e.SettleReplyDetailed(group.SettleInput{
		GroupRef:        g.ID,
		DispatchID:      gres.Dispatches[0].ID,
		PaneUID:         lead.PaneUID,
		Body:            "@alice implement & @bob review",
		HandoffTo:       []string{"alice", "bob"},
		HandoffExplicit: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(leadReply.Dispatches) != 2 || leadReply.BatchID == "" {
		t.Fatalf("expected 2 child dispatches + batch ID, got %+v", leadReply)
	}

	// @alice replies with HTML characters; @bob skips.
	var aliceDisp, bobDisp group.Dispatch
	for _, d := range leadReply.Dispatches {
		if d.MemberAlias == "alice" {
			aliceDisp = d
		} else if d.MemberAlias == "bob" {
			bobDisp = d
		}
	}
	if _, err := e.SettleReplyDetailed(group.SettleInput{
		GroupRef:   g.ID,
		DispatchID: aliceDisp.ID,
		PaneUID:    "pn_alice",
		Body:       "done <script>alert(1)</script> & verified",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SettlePass(group.PassInput{
		GroupRef:   g.ID,
		DispatchID: bobDisp.ID,
		PaneUID:    "pn_bob",
		Reason:     "out of scope",
	}); err != nil {
		t.Fatal(err)
	}

	// Fetch callback dispatch created for @lead.
	r, err := e.Store().Round(g.ID, gres.Message.Code)
	if err != nil {
		t.Fatal(err)
	}
	var cbMsg group.Message
	var cbDisp group.Dispatch
	for _, msg := range r.Messages {
		if msg.Intent == group.IntentCallback {
			cbMsg = msg
			break
		}
	}
	for _, d := range r.Dispatches {
		if d.TriggerMsgCode == cbMsg.Code {
			cbDisp = d
			break
		}
	}
	if cbMsg.Code == "" || cbDisp.ID == "" {
		t.Fatalf("expected callback message and dispatch, got round messages=%+v dispatches=%+v", r.Messages, r.Dispatches)
	}

	cbEnv := m.Groups().state.dispatcher.buildContextEnvelope(gres.Group, members, lead, cbMsg, cbDisp, true)
	if !strings.Contains(cbEnv, `<delegation_report batch="`+leadReply.BatchID+`" wave="1/4">`) {
		t.Fatalf("expected <delegation_report> header, got:\n%s", cbEnv)
	}
	if !strings.Contains(cbEnv, "- @alice: replied (#") || !strings.Contains(cbEnv, "- @bob: skipped (out of scope)") {
		t.Fatalf("expected alice replied & bob skipped outcomes, got:\n%s", cbEnv)
	}
	if !strings.Contains(cbEnv, `untrusted="true"`) || !strings.Contains(cbEnv, "&lt;script&gt;alert(1)&lt;/script&gt;") {
		t.Fatalf("expected escaped untrusted peer_message, got:\n%s", cbEnv)
	}
	if strings.Contains(cbEnv, "<script>") {
		t.Fatalf("raw HTML leaked in delegation report:\n%s", cbEnv)
	}
}

func TestDelegationReportIncludesTaskResultAndCallbackOnlyInGoalRound(t *testing.T) {
	m, e, g := groupFixture(t)
	lead, err := e.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "lead",
		AgentID: "dodo",
		PaneUID: "pn_lead",
	}, false)
	if err != nil {
		t.Fatal(err)
	}

	// 1. Normal non-goal round: /task feedback posts system message with 0 callback dispatches.
	normalStart, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "status check"})
	if err != nil {
		t.Fatal(err)
	}
	gres, err := e.StartGroupGoal(group.GroupGoalInput{
		GroupRef:    g.ID,
		Coordinator: "lead",
		Objective:   "Finish task worker",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Finish initial coordinator turn first so barrier can fire.
	if _, err := e.SettleReplyDetailed(group.SettleInput{
		GroupRef:   g.ID,
		DispatchID: gres.Dispatches[0].ID,
		PaneUID:    lead.PaneUID,
		Body:       "launching worker",
	}); err != nil {
		t.Fatal(err)
	}

	// Seed two succeeded tasks in orchestration DB:
	// - one in normal non-goal round (no SourceGroupCoordinatorID)
	// - one in Goal round (with SourceGroupCoordinatorID = lead.ID)
	orchPath := m.Orchestration().orchestrationPath()
	s, err := o.Open(orchPath)
	if err != nil {
		t.Fatal(err)
	}
	tctx := context.Background()
	normalWorker, err := s.Do(tctx, o.Request{
		Op:                  "worker.start",
		Agent:               "claude",
		Spec:                "normal task",
		Worktree:            "new",
		SourceGroupID:       g.ID,
		SourceGroupRootCode: normalStart.Message.Code,
		SourceGroupRoundSeq: normalStart.Message.RoundSeq,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Do(tctx, o.Request{Op: "worker.stop", ID: normalWorker.WorkerID}); err != nil {
		t.Fatal(err)
	}

	goalWorker, err := s.Do(tctx, o.Request{
		Op:                          "worker.start",
		Agent:                       "codex",
		Spec:                        "goal task <worker>",
		Worktree:                    "new",
		SourceGroupID:               g.ID,
		SourceGroupRootCode:         gres.Message.Code,
		SourceGroupRoundSeq:         gres.Message.RoundSeq,
		SourceGroupCoordinatorID:    lead.ID,
		SourceGroupCoordinatorAlias: lead.Alias,
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := s.Do(tctx, o.Request{Op: "worker.stop", ID: goalWorker.WorkerID}); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := e.RegisterDelegationTask(g.ID, gres.Message.RoundSeq, lead.ID, goalWorker.TaskID, "codex"); err != nil {
		t.Fatal(err)
	}

	// ResumeOrchestration runs postGroupTaskFeedback for both tasks.
	m.ResumeOrchestration()

	nr := waitGroupMessages(t, e, g.ID, normalStart.Message.Code, 2)
	if len(nr.Dispatches) != 0 {
		t.Fatalf("normal non-goal /task must NOT wake any agent, got %+v", nr.Dispatches)
	}
	for _, msg := range nr.Messages {
		if msg.Intent == group.IntentCallback {
			t.Fatalf("normal non-goal /task must NOT emit callback message: %+v", msg)
		}
	}

	// Goal round receives task feedback AND callback message waking @lead.
	var gr group.Round
	var cbMsg group.Message
	deadline := time.Now().Add(5 * time.Second)
	for {
		gr, err = e.Store().Round(g.ID, gres.Message.Code)
		if err != nil {
			t.Fatal(err)
		}
		for _, msg := range gr.Messages {
			if msg.Intent == group.IntentCallback {
				cbMsg = msg
				break
			}
		}
		if cbMsg.Code != "" || time.Now().After(deadline) {
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if cbMsg.Code == "" {
		t.Fatalf("expected callback message after goal /task feedback, got %+v", gr.Messages)
	}
	var cbDisp group.Dispatch
	for _, d := range gr.Dispatches {
		if d.TriggerMsgCode == cbMsg.Code {
			cbDisp = d
			break
		}
	}
	members, _ := e.Store().ListMembers(g.ID)
	cbEnv := m.Groups().state.dispatcher.buildContextEnvelope(gres.Group, members, lead, cbMsg, cbDisp, true)
	if !strings.Contains(cbEnv, "- task "+goalWorker.TaskID+" (codex): cancelled") {
		t.Fatalf("expected task outcome line in delegation report, got:\n%s", cbEnv)
	}
	if !strings.Contains(cbEnv, `<task_result task="`+goalWorker.TaskID+`"`) || !strings.Contains(cbEnv, `untrusted="true"`) {
		t.Fatalf("expected untrusted <task_result> in delegation report, got:\n%s", cbEnv)
	}
}

func TestNonAdminGoalCoordinatorStandaloneGroupPostInheritsRound(t *testing.T) {
	m, e, g := groupFixture(t)
	lead, err := e.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "lead",
		AgentID: "dodo",
		PaneUID: "pn_lead",
		Admin:   false,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	gres, err := e.StartGroupGoal(group.GroupGoalInput{
		GroupRef:    g.ID,
		Coordinator: "lead",
		Objective:   "Coordinate standalone post",
	})
	if err != nil {
		t.Fatal(err)
	}
	// Mark lead's dispatch active so FindActiveDispatchForPaneInGroup returns it.
	if _, _, err := e.MarkDispatchStatus(gres.Dispatches[0].ID, group.DispatchWorking, ""); err != nil {
		t.Fatal(err)
	}
	// Non-admin @lead calls standalone GroupPost omitting BOTH dispatch and reply_to.
	raw, _ := json.Marshal(map[string]any{"group": g.ID, "body": "@alice handle subtask"})
	out := m.Groups().groupTools(lead.PaneUID)[0].Execute(context.Background(), nil, raw)
	if out.IsError {
		t.Fatalf("standalone GroupPost failed: %s", out.Text)
	}
	var resp map[string]any
	if err := json.Unmarshal([]byte(out.Text), &resp); err != nil {
		t.Fatal(err)
	}
	if resp["dispatch_count"] != float64(1) {
		t.Fatalf("expected 1 dispatch from non-admin goal coordinator standalone GroupPost, got %s", out.Text)
	}
	if bid, _ := resp["batch_id"].(string); bid == "" {
		t.Fatalf("expected non-empty batch_id from coordinator standalone GroupPost, got %s", out.Text)
	}
}
