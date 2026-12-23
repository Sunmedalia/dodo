package group

import (
	"path/filepath"
	"strings"
	"testing"
)

type recordedEnqueue struct {
	group      Group
	trigger    Message
	dispatches []Dispatch
}

type fakeGroupRuntime struct {
	enqueued []recordedEnqueue
}

func (f *fakeGroupRuntime) EnqueueDispatches(g Group, trigger Message, dispatches []Dispatch) {
	f.enqueued = append(f.enqueued, recordedEnqueue{group: g, trigger: trigger, dispatches: dispatches})
}
func (f *fakeGroupRuntime) CancelOwnedDispatches([]Dispatch, map[string]bool)   {}
func (f *fakeGroupRuntime) OnGroupEvent(string, string, string, string, string) {}

func newDelegationFixture(t *testing.T, pol GroupPolicy) (*Engine, Group, *fakeGroupRuntime, Member, Member, Member) {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "groups.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	rt := &fakeGroupRuntime{}
	eng := NewEngine(store, rt)
	g, err := store.CreateGroup("team", "delegation test", 1, pol)
	if err != nil {
		t.Fatal(err)
	}
	lead, err := store.AddMember(Member{GroupID: g.ID, Alias: "lead", AgentID: "dodo", PaneUID: "pn_lead"}, false)
	if err != nil {
		t.Fatal(err)
	}
	a, err := store.AddMember(Member{GroupID: g.ID, Alias: "codex", AgentID: "codex", PaneUID: "pn_codex"}, false)
	if err != nil {
		t.Fatal(err)
	}
	b, err := store.AddMember(Member{GroupID: g.ID, Alias: "claude", AgentID: "claude", PaneUID: "pn_claude"}, false)
	if err != nil {
		t.Fatal(err)
	}
	return eng, g, rt, lead, a, b
}

func TestDelegationFanInMultiWaveAndConvergence(t *testing.T) {
	pol := DefaultPolicy()
	pol.MaxAgentHops = 10
	pol.MaxDispatchesPerRound = 30
	pol.MaxReportBackWaves = 3
	eng, g, rt, lead, _, _ := newDelegationFixture(t, pol)

	// Human kicks off task to @lead.
	start, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@lead split work"})
	if err != nil || len(start.Dispatches) != 1 {
		t.Fatalf("start: %+v err=%v", start, err)
	}
	rt.enqueued = nil

	// Wave 1: @lead delegates to @codex and @claude.
	w1, err := eng.SettleReplyDetailed(SettleInput{
		DispatchID:    start.Dispatches[0].ID,
		Body:          "splitting work",
		HandoffTo:     []string{"codex", "claude"},
		CaptureSource: CaptureNativeTool,
	})
	if err != nil || !w1.Settled || len(w1.Dispatches) != 2 || w1.BatchID == "" || w1.Wave != 1 {
		t.Fatalf("w1: %+v err=%v", w1, err)
	}
	rt.enqueued = nil

	// @codex replies first -> barrier must NOT fire yet.
	rA, err := eng.SettleReplyDetailed(SettleInput{
		DispatchID:    w1.Dispatches[0].ID,
		Body:          "codex done part A",
		CaptureSource: CaptureCLIReply,
	})
	if err != nil || !rA.Settled {
		t.Fatalf("rA: %+v err=%v", rA, err)
	}
	if len(rt.enqueued) != 0 {
		t.Fatalf("expected no callback after 1/2 replies, got %+v", rt.enqueued)
	}

	// @claude fails -> barrier MUST fire exactly once to wake @lead.
	if _, changed, err := eng.MarkDispatchStatus(w1.Dispatches[1].ID, DispatchFailed, "timeout"); err != nil || !changed {
		t.Fatalf("mark failed: changed=%v err=%v", changed, err)
	}
	if len(rt.enqueued) != 1 || rt.enqueued[0].trigger.Intent != IntentCallback || rt.enqueued[0].dispatches[0].MemberID != lead.ID {
		t.Fatalf("expected 1 callback dispatch to lead, got %+v", rt.enqueued)
	}
	cb1 := rt.enqueued[0].dispatches[0]
	batch1, items1, err := eng.Store().DelegationBatchByCallbackMsg(rt.enqueued[0].trigger.Code)
	if err != nil || batch1 == nil || len(items1) != 2 || batch1.Wave != 1 {
		t.Fatalf("batch lookup: %+v items=%+v err=%v", batch1, items1, err)
	}
	rt.enqueued = nil

	// Wave 2: @lead notices @claude failed and re-dispatches @claude.
	w2, err := eng.SettleReplyDetailed(SettleInput{
		DispatchID:    cb1.ID,
		Body:          "claude failed, retrying",
		HandoffTo:     []string{"claude"},
		CaptureSource: CaptureNativeTool,
	})
	if err != nil || len(w2.Dispatches) != 1 || w2.Wave != 2 {
		t.Fatalf("w2: %+v err=%v", w2, err)
	}
	rt.enqueued = nil

	// @claude replies in Wave 2 -> @lead woken again.
	if _, err := eng.SettleReplyDetailed(SettleInput{
		DispatchID:    w2.Dispatches[0].ID,
		Body:          "claude done part B",
		CaptureSource: CaptureCLIReply,
	}); err != nil {
		t.Fatal(err)
	}
	if len(rt.enqueued) != 1 || rt.enqueued[0].trigger.Intent != IntentCallback {
		t.Fatalf("expected wave 2 callback, got %+v", rt.enqueued)
	}
	cb2 := rt.enqueued[0].dispatches[0]
	rt.enqueued = nil

	// @lead concludes with handoff_to: [] -> converges cleanly with 0 new dispatches.
	fin, err := eng.SettleReplyDetailed(SettleInput{
		DispatchID:      cb2.ID,
		Body:            "All verified complete.",
		HandoffExplicit: true,
		CaptureSource:   CaptureNativeTool,
	})
	if err != nil || !fin.Settled || len(rt.enqueued) != 0 {
		t.Fatalf("expected clean convergence, got fin=%+v enqueued=%+v err=%v", fin, rt.enqueued, err)
	}
}

func TestDelegationSameTurnCoalescingAndAdmin(t *testing.T) {
	pol := DefaultPolicy()
	pol.MaxAgentHops = 10
	pol.MaxDispatchesPerRound = 30
	eng, g, rt, lead, _, _ := newDelegationFixture(t, pol)
	if _, err := eng.Store().UpdateMember(g.ID, lead.ID, func(m *Member) error {
		m.Admin = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	start, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@lead orchestrate"})
	if err != nil {
		t.Fatal(err)
	}
	leadDisp := start.Dispatches[0]
	rt.enqueued = nil

	// While leadDisp is still active, lead sends two separate standalone posts.
	p1, err := eng.PostMessage(PostInput{
		GroupRef: g.ID, SenderType: SenderAgent, SenderAlias: lead.Alias, SenderPaneUID: lead.PaneUID,
		ReplyToRef: start.Message.Code, Body: "@codex task 1",
	})
	if err != nil || len(p1.Dispatches) != 1 {
		t.Fatalf("p1: %+v err=%v", p1, err)
	}
	p2, err := eng.PostMessage(PostInput{
		GroupRef: g.ID, SenderType: SenderAgent, SenderAlias: lead.Alias, SenderPaneUID: lead.PaneUID,
		ReplyToRef: start.Message.Code, Body: "@claude task 2",
	})
	if err != nil || len(p2.Dispatches) != 1 || p2.BatchID != p1.BatchID {
		t.Fatalf("expected coalesced batch %q, got p2=%+v err=%v", p1.BatchID, p2, err)
	}
	rt.enqueued = nil

	// Even if both children finish BEFORE lead's own turn ends, barrier MUST wait.
	_, _ = eng.SettleReplyDetailed(SettleInput{DispatchID: p1.Dispatches[0].ID, Body: "done 1", CaptureSource: CaptureCLIReply})
	_, _ = eng.SettleReplyDetailed(SettleInput{DispatchID: p2.Dispatches[0].ID, Body: "done 2", CaptureSource: CaptureCLIReply})
	if len(rt.enqueued) != 0 {
		t.Fatalf("expected no callback while coordinator turn active, got %+v", rt.enqueued)
	}

	// Once lead settles its own turn, callback fires immediately.
	if _, err := eng.SettleReplyDetailed(SettleInput{
		DispatchID: leadDisp.ID, Body: "dispatched both", HandoffExplicit: true, CaptureSource: CaptureNativeTool,
	}); err != nil {
		t.Fatal(err)
	}
	if len(rt.enqueued) != 1 || rt.enqueued[0].trigger.Intent != IntentCallback {
		t.Fatalf("expected single coalesced callback after coordinator settled, got %+v", rt.enqueued)
	}
}

func TestDelegationNestedAndPass(t *testing.T) {
	pol := DefaultPolicy()
	pol.MaxAgentHops = 10
	pol.MaxDispatchesPerRound = 30
	eng, g, rt, lead, codex, _ := newDelegationFixture(t, pol)

	start, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@lead start"})
	if err != nil {
		t.Fatal(err)
	}
	w1, err := eng.SettleReplyDetailed(SettleInput{
		DispatchID: start.Dispatches[0].ID, Body: "to codex", HandoffTo: []string{"codex"}, CaptureSource: CaptureNativeTool,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Nested: codex delegates to claude.
	sub, err := eng.SettleReplyDetailed(SettleInput{
		DispatchID: w1.Dispatches[0].ID, Body: "to claude", HandoffTo: []string{"claude"}, CaptureSource: CaptureCLIReply,
	})
	if err != nil {
		t.Fatal(err)
	}
	rt.enqueued = nil

	// claude passes -> wakes codex FIRST (not lead yet!).
	if _, err := eng.SettlePass(PassInput{DispatchID: sub.Dispatches[0].ID, Reason: "not my area", CaptureSource: CaptureCLIReply}); err != nil {
		t.Fatal(err)
	}
	if len(rt.enqueued) != 1 || rt.enqueued[0].dispatches[0].MemberID != codex.ID {
		t.Fatalf("expected nested callback to codex first, got %+v", rt.enqueued)
	}
	codexCB := rt.enqueued[0].dispatches[0]
	rt.enqueued = nil

	// codex concludes -> wakes lead!
	if _, err := eng.SettleReplyDetailed(SettleInput{
		DispatchID: codexCB.ID, Body: "handled directly", HandoffExplicit: true, CaptureSource: CaptureCLIReply,
	}); err != nil {
		t.Fatal(err)
	}
	if len(rt.enqueued) != 1 || rt.enqueued[0].dispatches[0].MemberID != lead.ID {
		t.Fatalf("expected outer callback to lead, got %+v", rt.enqueued)
	}
}

func TestDelegationStopDoesNotTriggerCallback(t *testing.T) {
	pol := DefaultPolicy()
	pol.MaxAgentHops = 10
	eng, g, rt, _, _, _ := newDelegationFixture(t, pol)

	start, _ := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@lead start"})
	w1, _ := eng.SettleReplyDetailed(SettleInput{
		DispatchID: start.Dispatches[0].ID, Body: "delegate", HandoffTo: []string{"codex", "claude"}, CaptureSource: CaptureNativeTool,
	})
	rt.enqueued = nil

	_, _ = eng.SettleReplyDetailed(SettleInput{DispatchID: w1.Dispatches[0].ID, Body: "done", CaptureSource: CaptureCLIReply})
	if _, err := eng.Stop(g.ID, start.Message.Code, "", false); err != nil {
		t.Fatal(err)
	}
	if len(rt.enqueued) != 0 {
		t.Fatalf("expected /stop not to trigger callback, got %+v", rt.enqueued)
	}
}

func TestGroupGoalRoundCoordinatorAndAutoComplete(t *testing.T) {
	pol := DefaultPolicy()
	// Intentionally low defaults to confirm /goal elevates round budgets & grants coordinator rights.
	pol.MaxAgentHops = 2
	pol.MaxDispatchesPerRound = 4
	eng, g, rt, lead, _, _ := newDelegationFixture(t, pol)

	gr, err := eng.StartGroupGoal(GroupGoalInput{
		GroupRef:    g.ID,
		SenderAlias: "human",
		Coordinator: "lead",
		Objective:   "Deliver feature end-to-end",
		MaxWaves:    4,
	})
	if err != nil {
		t.Fatalf("StartGroupGoal: %v", err)
	}
	if gr.Goal.Status != GroupGoalActive || gr.Goal.MaxWaves != 4 || gr.Message.Intent != IntentGoal {
		t.Fatalf("unexpected goal result: %+v", gr)
	}
	if gr.Group.Policy.MaxDispatchesPerRound < DefaultGoalMaxDispatches || gr.Group.Policy.MaxAgentHops < 10 {
		t.Fatalf("expected elevated round policy, got %+v", gr.Group.Policy)
	}
	rt.enqueued = nil

	// Non-admin @lead can dispatch via standalone PostMessage inside the goal round.
	p, err := eng.PostMessage(PostInput{
		GroupRef: g.ID, SenderType: SenderAgent, SenderAlias: lead.Alias, SenderPaneUID: lead.PaneUID,
		ReplyToRef: gr.Message.Code, Body: "@codex @claude split tasks",
	})
	if err != nil || len(p.Dispatches) != 2 {
		t.Fatalf("expected non-admin goal coordinator to dispatch 2 peers, got %+v err=%v", p, err)
	}
	// Finish lead's initial dispatch.
	if _, err := eng.SettleReplyDetailed(SettleInput{
		DispatchID: gr.Dispatches[0].ID, Body: "kicked off", HandoffExplicit: true, CaptureSource: CaptureNativeTool,
	}); err != nil {
		t.Fatal(err)
	}
	rt.enqueued = nil

	// Both workers complete -> callback wakes lead.
	_, _ = eng.SettleReplyDetailed(SettleInput{DispatchID: p.Dispatches[0].ID, Body: "codex ok", CaptureSource: CaptureCLIReply})
	_, _ = eng.SettleReplyDetailed(SettleInput{DispatchID: p.Dispatches[1].ID, Body: "claude ok", CaptureSource: CaptureCLIReply})
	if len(rt.enqueued) != 1 || rt.enqueued[0].trigger.Intent != IntentCallback {
		t.Fatalf("expected goal callback, got %+v", rt.enqueued)
	}
	cb := rt.enqueued[0].dispatches[0]

	// Lead concludes with final summary -> GroupGoal auto-completes.
	if _, err := eng.SettleReplyDetailed(SettleInput{
		DispatchID: cb.ID, Body: "Goal achieved and verified!", HandoffExplicit: true, CaptureSource: CaptureNativeTool,
	}); err != nil {
		t.Fatal(err)
	}
	gg, err := eng.Store().GetGroupGoal(g.ID, gr.Message.Code)
	if err != nil || gg == nil || gg.Status != GroupGoalCompleted || !strings.Contains(gg.Summary, "Goal achieved") {
		t.Fatalf("expected completed goal, got %+v err=%v", gg, err)
	}
}

func TestDelegationTaskCallback(t *testing.T) {
	eng, g, rt, lead, _, _ := newDelegationFixture(t, DefaultPolicy())
	gr, err := eng.StartGroupGoal(GroupGoalInput{
		GroupRef: g.ID, Coordinator: "lead", Objective: "Run worker", MaxWaves: 3,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, _ = eng.SettleReplyDetailed(SettleInput{
		DispatchID: gr.Dispatches[0].ID, Body: "started worker", HandoffExplicit: true, CaptureSource: CaptureNativeTool,
	})
	batchID, err := eng.RegisterDelegationTask(g.ID, gr.Message.RoundSeq, lead.ID, "task_123", "codex")
	if err != nil || batchID == "" {
		t.Fatalf("RegisterDelegationTask: %q %v", batchID, err)
	}
	rt.enqueued = nil
	if err := eng.SettleDelegationTask(g.ID, gr.Message.RoundSeq, "task_123", "succeeded", "gmsg_res1"); err != nil {
		t.Fatal(err)
	}
	if len(rt.enqueued) != 1 || rt.enqueued[0].trigger.Intent != IntentCallback || rt.enqueued[0].dispatches[0].MemberID != lead.ID {
		t.Fatalf("expected task completion callback to lead, got %+v", rt.enqueued)
	}
}

func TestGroupGoalMultiWaveWithDefaultGroupPolicy(t *testing.T) {
	for _, tc := range []struct {
		name       string
		reportBack bool
	}{
		{"defaultPolicy", true},
		{"groupReportBackDisabled", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			pol := DefaultPolicy()
			pol.MaxAgentHops = 3
			pol.MaxDispatchesPerRound = 12
			pol.ReportBackOnHandoff = tc.reportBack
			eng, g, rt, lead, _, _ := newDelegationFixture(t, pol)

			gr, err := eng.StartGroupGoal(GroupGoalInput{
				GroupRef: g.ID, Coordinator: "lead", Objective: "Run 3 waves", MaxWaves: 6,
			})
			if err != nil {
				t.Fatal(err)
			}
			rt.enqueued = nil
			curDisp := gr.Dispatches[0]
			for wave := 1; wave <= 3; wave++ {
				w, err := eng.SettleReplyDetailed(SettleInput{
					DispatchID: curDisp.ID, Body: "dispatching wave",
					HandoffTo: []string{"claude"}, CaptureSource: CaptureNativeTool,
				})
				if err != nil || len(w.Dispatches) != 1 || w.Wave != wave {
					t.Fatalf("wave %d dispatch failed: %+v err=%v", wave, w, err)
				}
				rt.enqueued = nil
				if _, err := eng.SettleReplyDetailed(SettleInput{
					DispatchID: w.Dispatches[0].ID, Body: "claude done", CaptureSource: CaptureCLIReply,
				}); err != nil {
					t.Fatalf("wave %d worker reply failed: %v", wave, err)
				}
				if len(rt.enqueued) != 1 || rt.enqueued[0].trigger.Intent != IntentCallback || rt.enqueued[0].dispatches[0].MemberID != lead.ID {
					t.Fatalf("wave %d expected callback to lead, got %+v", wave, rt.enqueued)
				}
				curDisp = rt.enqueued[0].dispatches[0]
			}
			// Finalize without delegating -> GroupGoalCompleted.
			if _, err := eng.SettleReplyDetailed(SettleInput{
				DispatchID: curDisp.ID, Body: "All 3 waves verified complete.", HandoffExplicit: true, CaptureSource: CaptureNativeTool,
			}); err != nil {
				t.Fatal(err)
			}
			gg, err := eng.Store().GetGroupGoal(g.ID, gr.Message.Code)
			if err != nil || gg == nil || gg.Status != GroupGoalCompleted {
				t.Fatalf("expected GroupGoalCompleted, got %+v err=%v", gg, err)
			}
		})
	}
}

func TestGroupGoalDirectCompleteWithoutDelegationAndFailurePause(t *testing.T) {
	eng, g, _, _, _, _ := newDelegationFixture(t, DefaultPolicy())

	// (a) Coordinator answers directly with 0 delegations -> completed.
	g1, err := eng.StartGroupGoal(GroupGoalInput{GroupRef: g.ID, Coordinator: "lead", Objective: "Quick answer"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SettleReplyDetailed(SettleInput{
		DispatchID: g1.Dispatches[0].ID, Body: "Solved directly.", HandoffExplicit: true, CaptureSource: CaptureNativeTool,
	}); err != nil {
		t.Fatal(err)
	}
	gg1, err := eng.Store().GetGroupGoal(g.ID, g1.Message.Code)
	if err != nil || gg1 == nil || gg1.Status != GroupGoalCompleted {
		t.Fatalf("expected direct-complete goal to be completed, got %+v err=%v", gg1, err)
	}

	// (b) Coordinator dispatch fails -> paused.
	g2, err := eng.StartGroupGoal(GroupGoalInput{GroupRef: g.ID, Coordinator: "lead", Objective: "Fail case"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := eng.MarkDispatchStatus(g2.Dispatches[0].ID, DispatchFailed, "boom"); err != nil {
		t.Fatal(err)
	}
	gg2, err := eng.Store().GetGroupGoal(g.ID, g2.Message.Code)
	if err != nil || gg2 == nil || gg2.Status != GroupGoalPaused {
		t.Fatalf("expected failed coordinator goal to be paused, got %+v err=%v", gg2, err)
	}
}

func TestGroupGoalMarkedEnvelopeCoordinatorMultiWave(t *testing.T) {
	for _, alias := range []string{"codex", "agy"} {
		t.Run(alias, func(t *testing.T) {
			pol := DefaultPolicy()
			pol.AutoAgentMentions = false
			eng, g, rt, _, _, _ := newDelegationFixture(t, pol)
			if alias == "agy" {
				if _, err := eng.Store().AddMember(Member{GroupID: g.ID, Alias: "agy", AgentID: "agy", PaneUID: "pn_agy"}, false); err != nil {
					t.Fatal(err)
				}
			}

			gr, err := eng.StartGroupGoal(GroupGoalInput{
				GroupRef:    g.ID,
				Coordinator: alias,
				Objective:   "Coordinate via marked envelope",
				MaxWaves:    4,
			})
			if err != nil {
				t.Fatalf("StartGroupGoal(%s): %v", alias, err)
			}
			rt.enqueued = nil

			// Wave 1: non-admin coordinator delegates to @claude via hook_stop + MarkedEnvelope.
			w1, err := eng.SettleReplyDetailed(SettleInput{
				DispatchID:     gr.Dispatches[0].ID,
				Body:           "@claude implement and report back",
				CaptureSource:  CaptureHookStop,
				MarkedEnvelope: true,
			})
			if err != nil || !w1.Settled || len(w1.Dispatches) != 1 || w1.Dispatches[0].MemberAlias != "claude" || w1.BatchID == "" {
				t.Fatalf("expected wave 1 delegation to @claude, got %+v err=%v", w1, err)
			}
			rt.enqueued = nil

			// Worker replies -> callback wakes marked-envelope coordinator.
			if _, err := eng.SettleReplyDetailed(SettleInput{
				DispatchID:    w1.Dispatches[0].ID,
				Body:          "claude finished implementation",
				CaptureSource: CaptureCLIReply,
			}); err != nil {
				t.Fatal(err)
			}
			if len(rt.enqueued) != 1 || rt.enqueued[0].trigger.Intent != IntentCallback || rt.enqueued[0].dispatches[0].MemberAlias != alias {
				t.Fatalf("expected callback dispatch to @%s, got %+v", alias, rt.enqueued)
			}
			cbDisp := rt.enqueued[0].dispatches[0]
			rt.enqueued = nil

			// Coordinator completes goal via pty_capture + MarkedEnvelope with backticked mention only.
			fin, err := eng.SettleReplyDetailed(SettleInput{
				DispatchID:     cbDisp.ID,
				Body:           "Verified `@claude` changes. Goal complete.",
				CaptureSource:  CapturePTYCapture,
				MarkedEnvelope: true,
			})
			if err != nil || !fin.Settled || len(fin.Dispatches) != 0 {
				t.Fatalf("expected clean goal completion with 0 dispatches, got %+v err=%v", fin, err)
			}
			gg, err := eng.Store().GetGroupGoal(g.ID, gr.Message.Code)
			if err != nil || gg == nil || gg.Status != GroupGoalCompleted {
				t.Fatalf("expected GroupGoalCompleted, got %+v err=%v", gg, err)
			}

			// Round-scoped coordinator privilege must NOT leak into a normal non-goal round.
			normal, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@" + alias + " normal round"})
			if err != nil || len(normal.Dispatches) != 1 {
				t.Fatalf("normal post: %+v err=%v", normal, err)
			}
			nr, err := eng.SettleReplyDetailed(SettleInput{
				DispatchID:     normal.Dispatches[0].ID,
				Body:           "@claude should not dispatch",
				CaptureSource:  CaptureHookStop,
				MarkedEnvelope: true,
			})
			if err != nil || !nr.Settled || len(nr.Dispatches) != 0 {
				t.Fatalf("expected 0 dispatches in non-goal round for non-admin @%s, got %+v err=%v", alias, nr, err)
			}
		})
	}
}

func TestContinueRoundRestoresPausedGoalAndBatch(t *testing.T) {
	pol := DefaultPolicy()
	pol.MaxAgentHops = 2
	eng, g, rt, lead, _, _ := newDelegationFixture(t, pol)

	gr, err := eng.StartGroupGoal(GroupGoalInput{GroupRef: g.ID, Coordinator: "lead", Objective: "Test continue", MaxWaves: 1})
	if err != nil {
		t.Fatal(err)
	}
	// Manually force max_agent_hops=1 on round policy to trigger pause on wave 1 callback.
	w1, err := eng.SettleReplyDetailed(SettleInput{
		DispatchID: gr.Dispatches[0].ID, Body: "w1", HandoffTo: []string{"claude"}, CaptureSource: CaptureNativeTool,
	})
	if err != nil {
		t.Fatal(err)
	}
	// Hit real hop limit by using child handoff on a low-hop group round.
	eng.store.mu.Lock()
	_, _ = eng.store.db.Exec(`UPDATE group_delegation_batches SET status=?, callback_msg_code='' WHERE id=?`, BatchStatusPaused, w1.BatchID)
	_, _ = eng.store.db.Exec(`UPDATE group_goals SET status=? WHERE root_code=?`, GroupGoalPaused, gr.Message.Code)
	g.LoopGuard.Pending = []PendingTrigger{{
		RoundSeq:       gr.Message.RoundSeq,
		Reason:         "hop limit",
		HopDepth:       2,
		TriggerMsgSeq:  gr.Message.GroupSeq,
		TriggerMsgCode: gr.Message.Code,
		SenderAlias:    "claude",
		TargetAliases:  []string{"lead"},
		Targets:        []PendingTarget{{MemberID: lead.ID, PaneUID: lead.PaneUID}},
	}}
	_, _ = eng.store.db.Exec(`UPDATE groups SET loop_paused=1, loop_pause_reason='hop limit', pending_json=? WHERE id=?`,
		marshalJSONOr(g.LoopGuard.Pending, "[]"), g.ID)
	eng.store.mu.Unlock()
	rt.enqueued = nil

	if _, err := eng.ContinueRound(g.ID, gr.Message.Code, 4); err != nil {
		t.Fatalf("ContinueRound: %v", err)
	}
	gg, err := eng.Store().GetGroupGoal(g.ID, gr.Message.Code)
	if err != nil || gg == nil || gg.Status != GroupGoalActive {
		t.Fatalf("expected goal reactivated after ContinueRound, got %+v err=%v", gg, err)
	}
	eng.store.mu.Lock()
	var bStatus string
	_ = eng.store.db.QueryRow(`SELECT status FROM group_delegation_batches WHERE id=?`, w1.BatchID).Scan(&bStatus)
	eng.store.mu.Unlock()
	if bStatus != BatchStatusSuperseded {
		t.Fatalf("expected paused non-callback batch targeting coordinator to become superseded, got %q", bStatus)
	}
}
