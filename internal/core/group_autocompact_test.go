package core

import (
	"context"
	"math"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/config"
	"dodo/internal/core/events"
	"dodo/internal/group"
	"dodo/internal/terminal"
)

type manualAutoCompactRuntime struct {
	disp *groupDispatcher
}

func (r *manualAutoCompactRuntime) EnqueueDispatches(group.Group, group.Message, []group.Dispatch) {}
func (r *manualAutoCompactRuntime) CancelOwnedDispatches([]group.Dispatch, map[string]bool)        {}
func (r *manualAutoCompactRuntime) OnGroupEvent(evType, groupID, alias, detail, text string) {
	if r.disp != nil {
		r.disp.OnGroupEvent(evType, groupID, alias, detail, text)
	}
}

type compactCountingRunner struct {
	mu       sync.Mutex
	compacts int
	focuses  []string
	err      error
}

func (r *compactCountingRunner) Send(context.Context, string, []string) error   { return nil }
func (r *compactCountingRunner) Cancel()                                        {}
func (r *compactCountingRunner) SetMode(string) error                           { return nil }
func (r *compactCountingRunner) Rewind(context.Context, string) (string, error) { return "", nil }
func (r *compactCountingRunner) Compact(_ context.Context, focus string) (string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.err != nil {
		return "", r.err
	}
	r.compacts++
	r.focuses = append(r.focuses, focus)
	return "compacted", nil
}
func (r *compactCountingRunner) Close() {}

func (r *compactCountingRunner) count() int {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.compacts
}

func autoCompactTestFixture(t *testing.T, cooldown time.Duration) (*WorkspaceManager, *group.Engine, *groupDispatcher) {
	t.Helper()
	origCooldown := groupAutoCompactCooldown
	groupAutoCompactCooldown = cooldown
	t.Cleanup(func() {
		groupAutoCompactCooldown = origCooldown
	})

	dir := t.TempDir()
	m := NewWorkspaceManager(ManagerOptions{
		Root:        dir,
		Config:      config.Default(),
		InboxPath:   filepath.Join(dir, "inbox", "test.jsonl"),
		SkipTermPTY: true,
	})
	t.Cleanup(m.Close)

	orig, disp, err := m.Groups().groupEngine()
	if err != nil {
		t.Fatalf("groupEngine: %v", err)
	}
	e := group.NewEngine(orig.Store(), &manualAutoCompactRuntime{disp: disp})
	disp.engine = e
	m.Groups().state.mu.Lock()
	m.Groups().state.engine = e
	m.Groups().state.mu.Unlock()
	return m, e, disp
}

func attachSpawnedNativeRunner(t *testing.T, m *WorkspaceManager, e *group.Engine, g group.Group, alias string) (group.Member, *Pane, *compactCountingRunner) {
	t.Helper()
	ws := m.ActiveWorkspace()
	pane, _ := m.Layouts().newTabIn(ws.ID, PaneAgent, false, terminalSpawnOpts{})
	if pane == nil || pane.Agent == nil {
		t.Fatalf("expected PaneAgent for %s", alias)
	}
	runner := &compactCountingRunner{}
	pane.Agent.mu.Lock()
	pane.Agent.runner = runner
	pane.Agent.providerID = "local"
	pane.Agent.model = "test"
	pane.Agent.mu.Unlock()

	mem, err := e.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   alias,
		AgentID: config.NativeAgentID,
		Source:  group.SourceSpawned,
		PaneUID: pane.UID,
	}, false)
	if err != nil {
		t.Fatalf("AddMember %s: %v", alias, err)
	}
	bindGroupSession(e.Store(), m.Groups().state.dispatcher, mem, pane)
	return mem, pane, runner
}

func waitAutoCompactRoundEvaluated(t *testing.T, disp *groupDispatcher, memberID string, minRound int64) memberAutoCompactState {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		disp.mu.Lock()
		st := disp.autoCompact[memberID]
		var copySt memberAutoCompactState
		ok := false
		if st != nil && !st.inFlight && st.lastEvaluatedRound >= minRound {
			copySt = *st
			ok = true
		}
		disp.mu.Unlock()
		if ok {
			return copySt
		}
		time.Sleep(10 * time.Millisecond)
	}
	disp.mu.Lock()
	st := disp.autoCompact[memberID]
	disp.mu.Unlock()
	t.Fatalf("timed out waiting for member %s round >= %d evaluation (st=%+v)", memberID, minRound, st)
	return memberAutoCompactState{}
}

func waitAutoCompactMsgEvaluated(t *testing.T, disp *groupDispatcher, memberID string, minMsgSeq int64) memberAutoCompactState {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		disp.mu.Lock()
		st := disp.autoCompact[memberID]
		var copySt memberAutoCompactState
		ok := false
		if st != nil && !st.inFlight && st.lastEvaluatedMsgSeq >= minMsgSeq {
			copySt = *st
			ok = true
		}
		disp.mu.Unlock()
		if ok {
			return copySt
		}
		time.Sleep(10 * time.Millisecond)
	}
	disp.mu.Lock()
	st := disp.autoCompact[memberID]
	disp.mu.Unlock()
	t.Fatalf("timed out waiting for member %s msg >= %d evaluation (st=%+v)", memberID, minMsgSeq, st)
	return memberAutoCompactState{}
}

func waitForAutoCompactEvent(t *testing.T, evCh <-chan events.Event, groupID, alias string) events.Event {
	t.Helper()
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for {
		select {
		case ev := <-evCh:
			if ev.Type == "group.member" && ev.GroupID == groupID && ev.GroupAlias == alias && ev.Detail == "auto_compacted" {
				return ev
			}
		case <-deadline.C:
			t.Fatalf("timed out waiting for auto_compacted event for group=%s alias=%s", groupID, alias)
			return events.Event{}
		}
	}
}

func waitUntil(t *testing.T, timeout time.Duration, desc string, cond func() bool) {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if cond() {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatalf("timed out waiting for %s", desc)
}

func TestGroupPolicyAutoCompactDefaultsNormalizeAndPatch(t *testing.T) {
	def := group.DefaultPolicy()
	if def.AutoCompactMembers {
		t.Fatal("expected AutoCompactMembers default to be false (opt-in)")
	}
	if def.MemberCompactThreshold != 0.70 {
		t.Fatalf("expected default MemberCompactThreshold 0.70, got %v", def.MemberCompactThreshold)
	}
	if def.MemberCompactEveryRounds != 8 {
		t.Fatalf("expected default MemberCompactEveryRounds 8, got %d", def.MemberCompactEveryRounds)
	}

	// Normalize clamping cases.
	for _, tc := range []struct {
		name         string
		inThresh     float64
		inRounds     int
		expectThresh float64
		expectRounds int
	}{
		{"zero_uses_defaults", 0, 0, 0.70, 8},
		{"negative_uses_defaults", -0.2, -5, 0.70, 8},
		{"nan_and_one_round", math.NaN(), 1, 0.70, 2},
		{"inf_and_over_rounds", math.Inf(1), 101, 0.70, 100},
		{"below_min_clamped", 0.29, 1, 0.30, 2},
		{"above_max_clamped", 0.96, 250, 0.95, 100},
		{"exact_bounds_preserved", 0.30, 2, 0.30, 2},
		{"upper_bounds_preserved", 0.95, 100, 0.95, 100},
		{"mid_values_preserved", 0.82, 12, 0.82, 12},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p := group.DefaultPolicy()
			p.MemberCompactThreshold = tc.inThresh
			p.MemberCompactEveryRounds = tc.inRounds
			norm := p.Normalize()
			if norm.MemberCompactThreshold != tc.expectThresh {
				t.Fatalf("MemberCompactThreshold = %v, want %v", norm.MemberCompactThreshold, tc.expectThresh)
			}
			if norm.MemberCompactEveryRounds != tc.expectRounds {
				t.Fatalf("MemberCompactEveryRounds = %d, want %d", norm.MemberCompactEveryRounds, tc.expectRounds)
			}
		})
	}

	// PolicyPatch.Apply merges non-nil fields and normalizes.
	on := true
	lowThresh := 0.15
	lowRounds := 1
	patched := (group.PolicyPatch{
		AutoCompactMembers:       &on,
		MemberCompactThreshold:   &lowThresh,
		MemberCompactEveryRounds: &lowRounds,
	}).Apply(def)
	if !patched.AutoCompactMembers || patched.MemberCompactThreshold != 0.30 || patched.MemberCompactEveryRounds != 2 {
		t.Fatalf("unexpected patched policy: %+v", patched)
	}

	// Unspecified fields remain intact on subsequent patch.
	highThresh := 0.85
	patched2 := (group.PolicyPatch{MemberCompactThreshold: &highThresh}).Apply(patched)
	if !patched2.AutoCompactMembers || patched2.MemberCompactThreshold != 0.85 || patched2.MemberCompactEveryRounds != 2 {
		t.Fatalf("unexpected second patched policy: %+v", patched2)
	}
}

func TestGroupCompactCommandMapping(t *testing.T) {
	for _, tc := range []struct {
		agent string
		want  string
	}{
		{"codex", "/compact"},
		{"claude", "/compact"},
		{"pi", "/compact"},
		{"opencode", "/compact"},
		{"agy", "/compact"},
		{"  AGY ", "/compact"},
		{"Claude", "/compact"},
		{"gemini", "/compress"},
		{" Gemini ", "/compress"},
		{"", ""},
		{"aider", ""},
		{"cursor", ""},
		{"dodo", ""},
		{"unknown", ""},
	} {
		if got := groupCompactCommand(tc.agent); got != tc.want {
			t.Fatalf("groupCompactCommand(%q) = %q, want %q", tc.agent, got, tc.want)
		}
	}
}

func TestAutoCompactOptInGuard(t *testing.T) {
	m, e, disp := autoCompactTestFixture(t, 0)
	pol := group.DefaultPolicy()
	pol.MemberCompactThreshold = 0.30
	pol.MemberCompactEveryRounds = 2
	if pol.AutoCompactMembers {
		t.Fatal("expected AutoCompactMembers false")
	}

	g, err := e.Store().CreateGroup("opt-in-guard", "", m.ActiveWorkspace().ID, pol)
	if err != nil {
		t.Fatal(err)
	}
	mem, pane, runner := attachSpawnedNativeRunner(t, m, e, g, "lead")

	pane.Agent.mu.Lock()
	pane.Agent.lastPrompt = 95000
	pane.Agent.contextWindow = 100000
	pane.Agent.mu.Unlock()

	_, evCh, unsub := m.events.SubscribeWithReplay(0, 64, m.events.CurrentSeq(), false, false)
	t.Cleanup(unsub)

	for i := 0; i < 3; i++ {
		post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@lead check"})
		if err != nil || len(post.Dispatches) != 1 {
			t.Fatalf("post %d=%+v err=%v", i, post, err)
		}
		if _, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: post.Dispatches[0].ID, Body: "done"}); err != nil || !ok {
			t.Fatalf("settle %d failed: ok=%v err=%v", i, ok, err)
		}
	}

	time.Sleep(40 * time.Millisecond)
	disp.evaluateRoundBoundaryAutoCompact(g.ID)

	if runner.count() != 0 {
		t.Fatalf("expected 0 compactions when AutoCompactMembers=false, got %d", runner.count())
	}
	select {
	case ev := <-evCh:
		if ev.Detail == "auto_compacted" {
			t.Fatalf("unexpected auto_compacted event when opt-in disabled: %+v", ev)
		}
	default:
	}
	_ = mem
}

func TestAutoCompactIdleOnlyGuards(t *testing.T) {
	t.Run("active_dispatch_blocks", func(t *testing.T) {
		m, e, disp := autoCompactTestFixture(t, 0)
		pol := group.DefaultPolicy()
		pol.AutoCompactMembers = true
		pol.MemberCompactThreshold = 0.30
		pol.MemberCompactEveryRounds = 2
		g, err := e.Store().CreateGroup("active-disp", "", m.ActiveWorkspace().ID, pol)
		if err != nil {
			t.Fatal(err)
		}
		_, pane1, r1 := attachSpawnedNativeRunner(t, m, e, g, "a1")
		_, _, _ = attachSpawnedNativeRunner(t, m, e, g, "a2")

		pane1.Agent.mu.Lock()
		pane1.Agent.lastPrompt = 90000
		pane1.Agent.contextWindow = 100000
		pane1.Agent.mu.Unlock()

		post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@a1 @a2 work"})
		if err != nil || len(post.Dispatches) != 2 {
			t.Fatalf("post=%+v err=%v", post, err)
		}
		// Settle only a1; a2 remains queued/active.
		if _, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: post.Dispatches[0].ID, Body: "a1 done"}); err != nil || !ok {
			t.Fatalf("settle failed: ok=%v err=%v", ok, err)
		}
		time.Sleep(40 * time.Millisecond)
		disp.evaluateRoundBoundaryAutoCompact(g.ID)
		if r1.count() != 0 {
			t.Fatalf("expected active sibling dispatch to block auto-compact, got %d", r1.count())
		}
	})

	t.Run("paused_loop_guard_blocks", func(t *testing.T) {
		m, e, disp := autoCompactTestFixture(t, 0)
		pol := group.DefaultPolicy()
		pol.AutoCompactMembers = true
		pol.MemberCompactThreshold = 0.30
		pol.MaxAgentHops = 0 // Handoff immediately pauses LoopGuard.
		g, err := e.Store().CreateGroup("loop-paused", "", m.ActiveWorkspace().ID, pol)
		if err != nil {
			t.Fatal(err)
		}
		_, pane1, r1 := attachSpawnedNativeRunner(t, m, e, g, "a1")
		_, _, _ = attachSpawnedNativeRunner(t, m, e, g, "a2")

		pane1.Agent.mu.Lock()
		pane1.Agent.lastPrompt = 90000
		pane1.Agent.contextWindow = 100000
		pane1.Agent.mu.Unlock()

		post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@a1 start"})
		if err != nil || len(post.Dispatches) != 1 {
			t.Fatalf("post=%+v err=%v", post, err)
		}
		settle, err := e.SettleReplyDetailed(group.SettleInput{
			DispatchID: post.Dispatches[0].ID,
			Body:       "passing to @a2",
			HandoffTo:  []string{"a2"},
		})
		if err != nil || !settle.Settled || !settle.LoopPaused {
			t.Fatalf("expected LoopPaused=true on settle, got settle=%+v err=%v", settle, err)
		}
		time.Sleep(40 * time.Millisecond)
		disp.evaluateRoundBoundaryAutoCompact(g.ID)
		if r1.count() != 0 {
			t.Fatalf("expected paused LoopGuard to block auto-compact, got %d", r1.count())
		}
	})

	t.Run("active_group_goal_blocks", func(t *testing.T) {
		m, e, disp := autoCompactTestFixture(t, 0)
		pol := group.DefaultPolicy()
		pol.AutoCompactMembers = true
		pol.MemberCompactThreshold = 0.30
		g, err := e.Store().CreateGroup("goal-active", "", m.ActiveWorkspace().ID, pol)
		if err != nil {
			t.Fatal(err)
		}
		mem, pane1, r1 := attachSpawnedNativeRunner(t, m, e, g, "lead")

		pane1.Agent.mu.Lock()
		pane1.Agent.lastPrompt = 90000
		pane1.Agent.contextWindow = 100000
		pane1.Agent.mu.Unlock()

		goalRes, err := e.StartGroupGoal(group.GroupGoalInput{
			GroupRef:    g.ID,
			Coordinator: "lead",
			Objective:   "Finish goal before compacting",
		})
		if err != nil || len(goalRes.Dispatches) != 1 {
			t.Fatalf("StartGroupGoal=%+v err=%v", goalRes, err)
		}
		if _, err := e.RegisterDelegationTask(g.ID, goalRes.Message.RoundSeq, mem.ID, "tsk_worker_1", "dodo"); err != nil {
			t.Fatalf("RegisterDelegationTask: %v", err)
		}
		if _, _, ok, err := e.SettleReply(group.SettleInput{
			DispatchID: goalRes.Dispatches[0].ID,
			Body:       "intermediate update",
			HandoffTo:  []string{},
		}); err != nil || !ok {
			t.Fatalf("settle goal dispatch failed: ok=%v err=%v", ok, err)
		}
		if goal, err := e.Store().ActiveGroupGoal(g.ID, goalRes.Message.RoundSeq); err != nil || goal == nil {
			t.Fatalf("expected active GroupGoal, got goal=%+v err=%v", goal, err)
		}
		time.Sleep(40 * time.Millisecond)
		disp.evaluateRoundBoundaryAutoCompact(g.ID)
		if r1.count() != 0 {
			t.Fatalf("expected active GroupGoal to block auto-compact, got %d", r1.count())
		}
	})

	t.Run("active_turn_and_permission_block_helper", func(t *testing.T) {
		m, e, disp := autoCompactTestFixture(t, 0)
		g, err := e.Store().CreateGroup("busy-helper", "", m.ActiveWorkspace().ID, group.DefaultPolicy())
		if err != nil {
			t.Fatal(err)
		}
		mem, pane, runner := attachSpawnedNativeRunner(t, m, e, g, "worker")

		pane.Agent.mu.Lock()
		pane.Agent.turnActive = true
		pane.Agent.mu.Unlock()
		if m.Groups().compactGroupMemberIfIdle(t.Context(), disp, mem) {
			t.Fatal("expected compactGroupMemberIfIdle to reject active turn")
		}

		pane.Agent.mu.Lock()
		pane.Agent.turnActive = false
		pane.Agent.permissions = []*PendingPermission{{ID: "perm_1", respCh: make(chan acp.RequestPermissionResult, 1)}}
		pane.Agent.mu.Unlock()
		if m.Groups().compactGroupMemberIfIdle(t.Context(), disp, mem) {
			t.Fatal("expected compactGroupMemberIfIdle to reject pending permission")
		}
		pane.Agent.mu.Lock()
		pane.Agent.permissions = nil
		pane.Agent.mu.Unlock()
		if runner.count() != 0 {
			t.Fatalf("expected 0 compactions when busy or blocked on permission, got %d", runner.count())
		}
	})
}

func TestAutoCompactAttachedPaneGuard(t *testing.T) {
	m, e, disp := autoCompactTestFixture(t, 0)
	pol := group.DefaultPolicy()
	pol.AutoCompactMembers = true
	pol.MemberCompactThreshold = 0.30
	pol.MemberCompactEveryRounds = 2

	g, err := e.Store().CreateGroup("attached-guard", "", m.ActiveWorkspace().ID, pol)
	if err != nil {
		t.Fatal(err)
	}

	ws := m.ActiveWorkspace()
	natPane := ws.ActivePane()
	natRunner := &compactCountingRunner{}
	natPane.Agent.mu.Lock()
	natPane.Agent.runner = natRunner
	natPane.Agent.providerID = "local"
	natPane.Agent.model = "test"
	natPane.Agent.lastPrompt = 95000
	natPane.Agent.contextWindow = 100000
	natPane.Agent.mu.Unlock()

	natMem, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{
		Group:  g.ID,
		Pane:   natPane.UID,
		Alias:  "user_nat",
		Source: group.SourceAttached,
	})
	if err != nil {
		t.Fatal(err)
	}

	termPane, _ := m.Layouts().newTabIn(ws.ID, PaneTerminal, false, terminalSpawnOpts{})
	backend := newGroupTestBackend("agy", 7901)
	sess, err := terminal.StartBackendWithOptions(backend, terminal.StartOptions{Width: 80, Height: 24, DirectProgram: true})
	if err != nil {
		t.Fatal(err)
	}
	tab := termPane.ActiveTerminal()
	tab.VTMu.Lock()
	tab.Session = sess
	sess.Feed([]byte("\x1b[?2004h\x1b[2J\x1b[H> "))
	tab.VTMu.Unlock()

	termMem, err := e.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "user_cli",
		AgentID: "agy",
		Source:  group.SourceAttached,
		PaneUID: termPane.UID,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	disp.bindTerminal(termMem.ID, groupTerminalBinding{uid: termPane.UID, session: sess})
	time.Sleep(450 * time.Millisecond)

	if m.Groups().compactGroupMemberIfIdle(t.Context(), disp, natMem) {
		t.Fatal("compactGroupMemberIfIdle must never compact SourceAttached native pane")
	}
	if m.Groups().compactGroupMemberIfIdle(t.Context(), disp, termMem) {
		t.Fatal("compactGroupMemberIfIdle must never compact SourceAttached terminal pane")
	}

	for i := 0; i < 3; i++ {
		post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@user_nat @user_cli ping"})
		if err != nil || len(post.Dispatches) != 2 {
			t.Fatalf("post %d=%+v err=%v", i, post, err)
		}
		for _, dsp := range post.Dispatches {
			if _, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: dsp.ID, Body: "ok"}); err != nil || !ok {
				t.Fatalf("settle failed: ok=%v err=%v", ok, err)
			}
		}
	}
	time.Sleep(40 * time.Millisecond)
	disp.evaluateRoundBoundaryAutoCompact(g.ID)

	if natRunner.count() != 0 {
		t.Fatalf("expected attached native pane never auto-compacted, got %d", natRunner.count())
	}
	if out := backend.String(); out != "" {
		t.Fatalf("expected attached terminal pane never sent compact command, got %q", out)
	}
}

func TestAutoCompactNativeWatermarkAndCooldown(t *testing.T) {
	// PromptTelemetry unit checks: nil receiver, explicit contextWindow, KnownContextWindow fallback.
	var nilCtrl *AgentController
	if p, c, w, est := nilCtrl.PromptTelemetry(); p != 0 || c != 0 || w != 0 || est {
		t.Fatalf("nil PromptTelemetry = (%d, %d, %d, %v), want all zero", p, c, w, est)
	}

	m, e, disp := autoCompactTestFixture(t, 250*time.Millisecond)
	pol := group.DefaultPolicy()
	pol.AutoCompactMembers = true
	pol.MemberCompactThreshold = 0.70
	pol.MemberCompactEveryRounds = 8

	g, err := e.Store().CreateGroup("native-watermark", "", m.ActiveWorkspace().ID, pol)
	if err != nil {
		t.Fatal(err)
	}
	mem, pane, runner := attachSpawnedNativeRunner(t, m, e, g, "lead")

	// Fallback window resolution via KnownContextWindow when contextWindow == 0.
	pane.Agent.mu.Lock()
	pane.Agent.isNative = true
	pane.Agent.providerID = "anthropic"
	pane.Agent.model = "claude-sonnet-4-5"
	pane.Agent.lastPrompt = 1234
	pane.Agent.lastCacheRead = 567
	pane.Agent.contextWindow = 0
	pane.Agent.promptEstimated = true
	pane.Agent.mu.Unlock()
	pTok, cTok, win, est := pane.Agent.PromptTelemetry()
	if pTok != 1234 || cTok != 567 || win <= 0 || !est {
		t.Fatalf("PromptTelemetry fallback = (%d, %d, %d, %v), want (1234, 567, >0, true)", pTok, cTok, win, est)
	}

	// Explicit contextWindow takes precedence.
	pane.Agent.mu.Lock()
	pane.Agent.lastPrompt = 50000
	pane.Agent.contextWindow = 100000
	pane.Agent.promptEstimated = false
	pane.Agent.mu.Unlock()
	pTok, _, win, est = pane.Agent.PromptTelemetry()
	if pTok != 50000 || win != 100000 || est {
		t.Fatalf("PromptTelemetry explicit = (%d, %d, %v), want (50000, 100000, false)", pTok, win, est)
	}

	_, evCh, unsub := m.events.SubscribeWithReplay(0, 64, m.events.CurrentSeq(), false, false)
	t.Cleanup(unsub)

	// Round 1: 50% < 70% threshold, 1 round < 8 -> does NOT compact, preserves digest.
	disp.recordSettledSession(g.ID, mem.ID, pane.UID, "static-1", "dec-1")
	r1, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@lead round 1"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: r1.Dispatches[0].ID, Body: "r1"}); err != nil || !ok {
		t.Fatalf("settle r1 failed: ok=%v err=%v", ok, err)
	}
	st1 := waitAutoCompactRoundEvaluated(t, disp, mem.ID, r1.Message.GroupSeq)
	if st1.roundsSinceCompact != 1 || runner.count() != 0 {
		t.Fatalf("unexpected state after below-watermark round 1: st=%+v compacts=%d", st1, runner.count())
	}
	if _, ok := disp.sessionDigest(mem.ID, pane.UID); !ok {
		t.Fatal("expected session digest preserved after below-watermark round")
	}

	// Round 2: 75% >= 70% -> triggers compact, clears digest, resets rounds, emits event.
	pane.Agent.mu.Lock()
	pane.Agent.lastPrompt = 75000
	pane.Agent.contextWindow = 100000
	pane.Agent.mu.Unlock()
	r2, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@lead round 2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: r2.Dispatches[0].ID, Body: "r2"}); err != nil || !ok {
		t.Fatalf("settle r2 failed: ok=%v err=%v", ok, err)
	}
	ev := waitForAutoCompactEvent(t, evCh, g.ID, mem.Alias)
	if !strings.Contains(ev.Text, "context 75% >= 70%") {
		t.Fatalf("unexpected auto_compacted event text: %q", ev.Text)
	}
	st2 := waitAutoCompactRoundEvaluated(t, disp, mem.ID, r2.Message.GroupSeq)
	if runner.count() != 1 {
		t.Fatalf("expected 1 compaction after round 2, got %d", runner.count())
	}
	if st2.roundsSinceCompact != 0 || st2.lastCompactedAt.IsZero() {
		t.Fatalf("expected roundsSinceCompact=0 and non-zero lastCompactedAt after compact, got %+v", st2)
	}
	if _, ok := disp.sessionDigest(mem.ID, pane.UID); ok {
		t.Fatal("expected sessionDigest cleared after auto-compact")
	}

	// Round 3 within cooldown: still at 75%, must NOT re-compact.
	r3, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@lead round 3"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: r3.Dispatches[0].ID, Body: "r3"}); err != nil || !ok {
		t.Fatalf("settle r3 failed: ok=%v err=%v", ok, err)
	}
	st3 := waitAutoCompactRoundEvaluated(t, disp, mem.ID, r3.Message.GroupSeq)
	if runner.count() != 1 || st3.roundsSinceCompact != 1 {
		t.Fatalf("expected cooldown to block round 3 compact (compacts=%d, st=%+v)", runner.count(), st3)
	}

	// Wait past cooldown; Round 4 triggers compact again.
	time.Sleep(280 * time.Millisecond)
	r4, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@lead round 4"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: r4.Dispatches[0].ID, Body: "r4"}); err != nil || !ok {
		t.Fatalf("settle r4 failed: ok=%v err=%v", ok, err)
	}
	_ = waitForAutoCompactEvent(t, evCh, g.ID, mem.Alias)
	if runner.count() != 2 {
		t.Fatalf("expected 2nd compaction after cooldown elapsed, got %d", runner.count())
	}

	// Verify clearMemberSession clears sessionDigest WITHOUT resetting roundsSinceCompact,
	// while noteMemberCompacted and compactGroupMemberIfIdle reset roundsSinceCompact and
	// update lastCompactedAt without corrupting inFlight.
	disp.recordSettledSession(g.ID, mem.ID, pane.UID, "s-keep", "d-keep")
	disp.mu.Lock()
	disp.autoCompact[mem.ID].roundsSinceCompact = 5
	disp.autoCompact[mem.ID].lastCompactedAt = time.Time{}
	disp.autoCompact[mem.ID].inFlight = true
	disp.mu.Unlock()
	disp.clearMemberSession(mem.ID)
	if _, ok := disp.sessionDigest(mem.ID, pane.UID); ok {
		t.Fatal("expected clearMemberSession to clear session digest")
	}
	disp.mu.Lock()
	if st := disp.autoCompact[mem.ID]; st == nil || st.roundsSinceCompact != 5 || !st.inFlight || !st.lastCompactedAt.IsZero() {
		disp.mu.Unlock()
		t.Fatalf("clearMemberSession unexpectedly modified autoCompact state: %+v", st)
	}
	disp.mu.Unlock()

	disp.noteMemberCompacted(mem.ID)
	disp.mu.Lock()
	if st := disp.autoCompact[mem.ID]; st == nil || st.roundsSinceCompact != 0 || !st.inFlight || st.lastCompactedAt.IsZero() {
		disp.mu.Unlock()
		t.Fatalf("noteMemberCompacted corrupted autoCompact state: %+v", st)
	}
	disp.autoCompact[mem.ID].inFlight = false
	disp.autoCompact[mem.ID].roundsSinceCompact = 4
	disp.autoCompact[mem.ID].lastCompactedAt = time.Time{}
	disp.mu.Unlock()

	disp.recordSettledSession(g.ID, mem.ID, pane.UID, "s-manual", "d-manual")
	if !m.Groups().compactGroupMemberIfIdle(t.Context(), disp, mem) {
		t.Fatal("expected compactGroupMemberIfIdle to succeed")
	}
	if _, ok := disp.sessionDigest(mem.ID, pane.UID); ok {
		t.Fatal("expected compactGroupMemberIfIdle to clear sessionDigest")
	}
	disp.mu.Lock()
	if st := disp.autoCompact[mem.ID]; st == nil || st.roundsSinceCompact != 0 || st.lastCompactedAt.IsZero() {
		disp.mu.Unlock()
		t.Fatalf("compactGroupMemberIfIdle did not reset roundsSinceCompact/lastCompactedAt: %+v", st)
	}
	disp.mu.Unlock()

	disp.recordSettledSession(g.ID, mem.ID, pane.UID, "s-admin", "d-admin")
	disp.clearGroupSessions(g.ID)
	if _, ok := disp.sessionDigest(mem.ID, pane.UID); ok {
		t.Fatal("expected clearGroupSessions to clear sessionDigest")
	}
	disp.mu.Lock()
	if len(disp.autoCompact) == 0 {
		disp.mu.Unlock()
		t.Fatal("expected clearGroupSessions (e.g. admin toggle) to preserve autoCompact state")
	}
	disp.mu.Unlock()
	disp.clearGroupAutoCompact(g.ID)
	disp.mu.Lock()
	if len(disp.autoCompact) != 0 {
		disp.mu.Unlock()
		t.Fatalf("expected clearGroupAutoCompact to clear autoCompact, got %+v", disp.autoCompact)
	}
	disp.autoCompact[mem.ID] = &memberAutoCompactState{groupID: g.ID, paneUID: pane.UID, roundsSinceCompact: 3}
	disp.mu.Unlock()
	disp.handlePaneClosed(pane.UID)
	disp.mu.Lock()
	if _, exists := disp.autoCompact[mem.ID]; exists {
		disp.mu.Unlock()
		t.Fatalf("expected handlePaneClosed to remove autoCompact entry for %s", mem.ID)
	}
	disp.mu.Unlock()
}

func TestAutoCompactExternalCLIRoundCountTrigger(t *testing.T) {
	m, e, disp := autoCompactTestFixture(t, time.Hour)
	pol := group.DefaultPolicy()
	pol.AutoCompactMembers = true
	pol.MemberCompactEveryRounds = 2

	g, err := e.Store().CreateGroup("cli-rounds", "", m.ActiveWorkspace().ID, pol)
	if err != nil {
		t.Fatal(err)
	}
	wsID := m.ActiveWorkspace().ID

	setupCLI := func(alias, agentID string, pgid int) (group.Member, *Pane, *groupTestBackend) {
		t.Helper()
		p, _ := m.Layouts().newTabIn(wsID, PaneTerminal, false, terminalSpawnOpts{})
		backend := newGroupTestBackend(agentID, pgid)
		sess, err := terminal.StartBackendWithOptions(backend, terminal.StartOptions{Width: 100, Height: 30, DirectProgram: true})
		if err != nil {
			t.Fatal(err)
		}
		tab := p.ActiveTerminal()
		tab.VTMu.Lock()
		tab.Session = sess
		sess.Feed([]byte("\x1b[?2004h\x1b[2J\x1b[H> "))
		tab.VTMu.Unlock()

		mem, err := e.Store().AddMember(group.Member{
			GroupID: g.ID,
			Alias:   alias,
			AgentID: agentID,
			Source:  group.SourceSpawned,
			PaneUID: p.UID,
		}, false)
		if err != nil {
			t.Fatal(err)
		}
		disp.bindTerminal(mem.ID, groupTerminalBinding{uid: p.UID, session: sess})
		return mem, p, backend
	}

	agyMem, agyPane, agyBackend := setupCLI("agy", "agy", 8101)
	gemMem, gemPane, gemBackend := setupCLI("gem", "gemini", 8102)

	// Wait past initial 400ms terminal quiet window.
	time.Sleep(450 * time.Millisecond)

	_, evCh, unsub := m.events.SubscribeWithReplay(0, 64, m.events.CurrentSeq(), false, false)
	t.Cleanup(unsub)

	disp.recordSettledSession(g.ID, agyMem.ID, agyPane.UID, "sa", "da")
	disp.recordSettledSession(g.ID, gemMem.ID, gemPane.UID, "sg", "dg")

	settleBoth := func(body string) int64 {
		t.Helper()
		post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: body})
		if err != nil || len(post.Dispatches) != 2 {
			t.Fatalf("post %q=%+v err=%v", body, post, err)
		}
		for _, dsp := range post.Dispatches {
			if _, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: dsp.ID, Body: "done"}); err != nil || !ok {
				t.Fatalf("settle %s failed: ok=%v err=%v", dsp.ID, ok, err)
			}
		}
		return post.Message.GroupSeq
	}

	// Round 1: below MemberCompactEveryRounds=2 -> no compact, digests intact.
	r1 := settleBoth("@agy @gem round 1")
	agySt1 := waitAutoCompactRoundEvaluated(t, disp, agyMem.ID, r1)
	gemSt1 := waitAutoCompactRoundEvaluated(t, disp, gemMem.ID, r1)
	if agySt1.roundsSinceCompact != 1 || gemSt1.roundsSinceCompact != 1 {
		t.Fatalf("expected roundsSinceCompact=1 after round 1, got agy=%+v gem=%+v", agySt1, gemSt1)
	}
	if agyBackend.String() != "" || gemBackend.String() != "" {
		t.Fatalf("unexpected compact command after round 1: agy=%q gem=%q", agyBackend.String(), gemBackend.String())
	}
	if _, ok := disp.sessionDigest(agyMem.ID, agyPane.UID); !ok {
		t.Fatal("expected agy digest intact after round 1")
	}
	if _, ok := disp.sessionDigest(gemMem.ID, gemPane.UID); !ok {
		t.Fatal("expected gem digest intact after round 1")
	}

	// Round 2: hits 2 rounds -> agy receives /compact\r, gemini receives /compress\r.
	r2 := settleBoth("@agy @gem round 2")
	waitUntil(t, 5*time.Second, "agy /compact and gemini /compress commands", func() bool {
		agyOut := agyBackend.String()
		gemOut := gemBackend.String()
		ai := strings.Index(agyOut, "/compact")
		gi := strings.Index(gemOut, "/compress")
		return ai >= 0 && strings.Contains(agyOut[ai:], "\r") &&
			gi >= 0 && strings.Contains(gemOut[gi:], "\r")
	})

	events := make(map[string]events.Event, 2)
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for len(events) < 2 {
		select {
		case ev := <-evCh:
			if ev.Type == "group.member" && ev.GroupID == g.ID && ev.Detail == "auto_compacted" {
				if ev.GroupAlias == "agy" || ev.GroupAlias == "gem" {
					events[ev.GroupAlias] = ev
				}
			}
		case <-deadline.C:
			t.Fatalf("timed out waiting for agy/gem auto_compacted events, got %+v", events)
		}
	}
	if events["agy"].Text != "2 rounds" || events["gem"].Text != "2 rounds" {
		t.Fatalf("unexpected auto_compacted event texts: agy=%q gem=%q", events["agy"].Text, events["gem"].Text)
	}
	agySt2 := waitAutoCompactRoundEvaluated(t, disp, agyMem.ID, r2)
	gemSt2 := waitAutoCompactRoundEvaluated(t, disp, gemMem.ID, r2)
	if agySt2.roundsSinceCompact != 0 || gemSt2.roundsSinceCompact != 0 {
		t.Fatalf("expected roundsSinceCompact=0 after round 2 compact, got agy=%+v gem=%+v", agySt2, gemSt2)
	}
	if _, ok := disp.sessionDigest(agyMem.ID, agyPane.UID); ok {
		t.Fatal("expected agy sessionDigest cleared after auto-compact")
	}
	if _, ok := disp.sessionDigest(gemMem.ID, gemPane.UID); ok {
		t.Fatal("expected gem sessionDigest cleared after auto-compact")
	}

	// Rounds 3 & 4 within 1h cooldown must not re-compact.
	r3 := settleBoth("@agy @gem round 3")
	_ = waitAutoCompactRoundEvaluated(t, disp, agyMem.ID, r3)
	_ = waitAutoCompactRoundEvaluated(t, disp, gemMem.ID, r3)
	r4 := settleBoth("@agy @gem round 4")
	_ = waitAutoCompactRoundEvaluated(t, disp, agyMem.ID, r4)
	_ = waitAutoCompactRoundEvaluated(t, disp, gemMem.ID, r4)

	if c := strings.Count(agyBackend.String(), "/compact"); c != 1 {
		t.Fatalf("expected /compact sent exactly once across cooldown, got %d in %q", c, agyBackend.String())
	}
	if c := strings.Count(gemBackend.String(), "/compress"); c != 1 {
		t.Fatalf("expected /compress sent exactly once across cooldown, got %d in %q", c, gemBackend.String())
	}
}

func TestAutoCompactSameRoundMultiTurnWatermark(t *testing.T) {
	m, e, disp := autoCompactTestFixture(t, 0)
	pol := group.DefaultPolicy()
	pol.AutoCompactMembers = true
	pol.MemberCompactThreshold = 0.70
	pol.MemberCompactEveryRounds = 8

	g, err := e.Store().CreateGroup("same-round-turns", "", m.ActiveWorkspace().ID, pol)
	if err != nil {
		t.Fatal(err)
	}
	mem, pane, runner := attachSpawnedNativeRunner(t, m, e, g, "lead")

	_, evCh, unsub := m.events.SubscribeWithReplay(0, 64, m.events.CurrentSeq(), false, false)
	t.Cleanup(unsub)

	// Turn 1 in round 1 at 50% prompt -> roundsSinceCompact == 1, no compact.
	pane.Agent.mu.Lock()
	pane.Agent.lastPrompt = 50000
	pane.Agent.contextWindow = 100000
	pane.Agent.mu.Unlock()

	t1, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@lead turn 1"})
	if err != nil {
		t.Fatal(err)
	}
	reply1, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: t1.Dispatches[0].ID, Body: "ack 1"})
	if err != nil || !ok {
		t.Fatalf("settle t1 failed: ok=%v err=%v", ok, err)
	}
	st1 := waitAutoCompactMsgEvaluated(t, disp, mem.ID, reply1.GroupSeq)
	if st1.roundsSinceCompact != 1 || st1.lastEvaluatedRound != t1.Message.RoundSeq || runner.count() != 0 {
		t.Fatalf("unexpected state after same-round turn 1: st=%+v compacts=%d", st1, runner.count())
	}

	// Turn 2 follow-up inside the SAME round (ReplyToRef) at 60% -> roundsSinceCompact MUST remain 1.
	pane.Agent.mu.Lock()
	pane.Agent.lastPrompt = 60000
	pane.Agent.mu.Unlock()

	t2, err := e.PostMessage(group.PostInput{GroupRef: g.ID, ReplyToRef: t1.Message.Code, Body: "@lead turn 2"})
	if err != nil {
		t.Fatal(err)
	}
	if t2.Message.RoundSeq != t1.Message.RoundSeq {
		t.Fatalf("expected follow-up in same round %d, got %d", t1.Message.RoundSeq, t2.Message.RoundSeq)
	}
	reply2, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: t2.Dispatches[0].ID, Body: "ack 2"})
	if err != nil || !ok {
		t.Fatalf("settle t2 failed: ok=%v err=%v", ok, err)
	}
	st2 := waitAutoCompactMsgEvaluated(t, disp, mem.ID, reply2.GroupSeq)
	if st2.roundsSinceCompact != 1 || st2.lastEvaluatedRound != t1.Message.RoundSeq || runner.count() != 0 {
		t.Fatalf("expected roundsSinceCompact to stay 1 on same-round follow-up: st=%+v compacts=%d", st2, runner.count())
	}

	// Turn 3 follow-up inside the SAME round crosses 75% watermark -> triggers auto-compact!
	pane.Agent.mu.Lock()
	pane.Agent.lastPrompt = 75000
	pane.Agent.mu.Unlock()

	t3, err := e.PostMessage(group.PostInput{GroupRef: g.ID, ReplyToRef: t1.Message.Code, Body: "@lead turn 3"})
	if err != nil {
		t.Fatal(err)
	}
	if t3.Message.RoundSeq != t1.Message.RoundSeq {
		t.Fatalf("expected follow-up in same round %d, got %d", t1.Message.RoundSeq, t3.Message.RoundSeq)
	}
	reply3, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: t3.Dispatches[0].ID, Body: "ack 3"})
	if err != nil || !ok {
		t.Fatalf("settle t3 failed: ok=%v err=%v", ok, err)
	}
	ev := waitForAutoCompactEvent(t, evCh, g.ID, mem.Alias)
	if ev.Text != "context 75% >= 70%" {
		t.Fatalf("unexpected auto_compacted event text: %q", ev.Text)
	}
	st3 := waitAutoCompactMsgEvaluated(t, disp, mem.ID, reply3.GroupSeq)
	if runner.count() != 1 || st3.roundsSinceCompact != 0 {
		t.Fatalf("expected same-round watermark compact with roundsSinceCompact=0, got compacts=%d st=%+v", runner.count(), st3)
	}
}

func TestAutoCompactWatermarkRoundingBoundary(t *testing.T) {
	for _, tc := range []struct {
		name      string
		threshold float64
		prompt    int
		window    int
		wantText  string
	}{
		{"boundary_69_6_rounds_to_70_70", 0.696, 69600, 100000, "context 70% >= 70%"},
		{"boundary_69_5_never_prints_69_gte_70", 0.695, 69500, 100000, "context 70% >= 70%"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			m, e, disp := autoCompactTestFixture(t, 0)
			pol := group.DefaultPolicy()
			pol.AutoCompactMembers = true
			pol.MemberCompactThreshold = tc.threshold
			pol.MemberCompactEveryRounds = 8

			g, err := e.Store().CreateGroup("rounding-"+tc.name, "", m.ActiveWorkspace().ID, pol)
			if err != nil {
				t.Fatal(err)
			}
			mem, pane, runner := attachSpawnedNativeRunner(t, m, e, g, "lead")

			pane.Agent.mu.Lock()
			pane.Agent.lastPrompt = tc.prompt
			pane.Agent.contextWindow = tc.window
			pane.Agent.mu.Unlock()

			_, evCh, unsub := m.events.SubscribeWithReplay(0, 64, m.events.CurrentSeq(), false, false)
			t.Cleanup(unsub)

			post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@lead check rounding"})
			if err != nil {
				t.Fatal(err)
			}
			reply, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: post.Dispatches[0].ID, Body: "done"})
			if err != nil || !ok {
				t.Fatalf("settle failed: ok=%v err=%v", ok, err)
			}
			ev := waitForAutoCompactEvent(t, evCh, g.ID, mem.Alias)
			if ev.Text != tc.wantText || strings.Contains(ev.Text, "69% >= 70%") {
				t.Fatalf("unexpected auto_compacted text %q, want %q", ev.Text, tc.wantText)
			}
			_ = waitAutoCompactMsgEvaluated(t, disp, mem.ID, reply.GroupSeq)
			if runner.count() != 1 {
				t.Fatalf("expected 1 compaction, got %d", runner.count())
			}
		})
	}
}
