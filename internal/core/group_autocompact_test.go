package core

import (
	"math"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"dodo/internal/config"
	"dodo/internal/core/events"
	"dodo/internal/core/grouporch"
	"dodo/internal/group"
	"dodo/internal/terminal"
)

type manualAutoCompactRuntime struct {
	disp *grouporch.Dispatcher
}

func (r *manualAutoCompactRuntime) EnqueueDispatches(group.Group, group.Message, []group.Dispatch) {}
func (r *manualAutoCompactRuntime) CancelOwnedDispatches([]group.Dispatch, map[string]bool)        {}
func (r *manualAutoCompactRuntime) OnGroupEvent(evType, groupID, alias, detail, text string) {
	if r.disp != nil {
		r.disp.OnGroupEvent(evType, groupID, alias, detail, text)
	}
}

func autoCompactTestFixture(t *testing.T, cooldown time.Duration) (*WorkspaceManager, *group.Engine, *grouporch.Dispatcher) {
	t.Helper()
	origCooldown := grouporch.AutoCompactCooldown
	grouporch.AutoCompactCooldown = cooldown
	t.Cleanup(func() {
		grouporch.AutoCompactCooldown = origCooldown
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
	m.Groups().SetEngineForTest(e, true)
	return m, e, disp
}

func attachSpawnedCLIForAutoCompact(t *testing.T, m *WorkspaceManager, e *group.Engine, disp *grouporch.Dispatcher, g group.Group, alias, agentID, source string, pgid int) (group.Member, *Pane, *groupTestBackend) {
	t.Helper()
	wsID := m.ActiveWorkspace().ID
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
		Source:  source,
		PaneUID: p.UID,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	disp.BindTerminal(mem.ID, grouporch.TerminalBinding{UID: p.UID, Session: sess})
	return mem, p, backend
}

func waitAutoCompactRoundEvaluated(t *testing.T, disp *grouporch.Dispatcher, memberID string, minRound int64) grouporch.AutoCompactSnapshot {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if st, ok := disp.AutoCompactStateSnapshot(memberID); ok && !st.InFlight && st.LastEvaluatedRound >= minRound {
			return st
		}
		time.Sleep(10 * time.Millisecond)
	}
	st, _ := disp.AutoCompactStateSnapshot(memberID)
	t.Fatalf("timed out waiting for member %s round >= %d evaluation (st=%+v)", memberID, minRound, st)
	return grouporch.AutoCompactSnapshot{}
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
		if got := grouporch.GroupCompactCommand(tc.agent); got != tc.want {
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
	_, _, backend := attachSpawnedCLIForAutoCompact(t, m, e, disp, g, "lead", "agy", group.SourceSpawned, 8011)
	time.Sleep(450 * time.Millisecond)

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
	disp.EvaluateRoundBoundaryAutoCompactForTest(g.ID)

	if out := backend.String(); out != "" {
		t.Fatalf("expected no compact command when AutoCompactMembers=false, got %q", out)
	}
	select {
	case ev := <-evCh:
		if ev.Detail == "auto_compacted" {
			t.Fatalf("unexpected auto_compacted event when opt-in disabled: %+v", ev)
		}
	default:
	}
}

func TestAutoCompactIdleOnlyGuards(t *testing.T) {
	t.Run("active_dispatch_blocks", func(t *testing.T) {
		m, e, disp := autoCompactTestFixture(t, 0)
		pol := group.DefaultPolicy()
		pol.AutoCompactMembers = true
		pol.MemberCompactEveryRounds = 2
		g, err := e.Store().CreateGroup("active-disp", "", m.ActiveWorkspace().ID, pol)
		if err != nil {
			t.Fatal(err)
		}
		_, _, b1 := attachSpawnedCLIForAutoCompact(t, m, e, disp, g, "a1", "agy", group.SourceSpawned, 8021)
		_, _, _ = attachSpawnedCLIForAutoCompact(t, m, e, disp, g, "a2", "agy", group.SourceSpawned, 8022)
		time.Sleep(450 * time.Millisecond)

		post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@a1 @a2 work"})
		if err != nil || len(post.Dispatches) != 2 {
			t.Fatalf("post=%+v err=%v", post, err)
		}
		// Settle only a1; a2 remains queued/active.
		if _, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: post.Dispatches[0].ID, Body: "a1 done"}); err != nil || !ok {
			t.Fatalf("settle failed: ok=%v err=%v", ok, err)
		}
		time.Sleep(40 * time.Millisecond)
		disp.EvaluateRoundBoundaryAutoCompactForTest(g.ID)
		if out := b1.String(); out != "" {
			t.Fatalf("expected active sibling dispatch to block auto-compact, got %q", out)
		}
	})

	t.Run("paused_loop_guard_blocks", func(t *testing.T) {
		m, e, disp := autoCompactTestFixture(t, 0)
		pol := group.DefaultPolicy()
		pol.AutoCompactMembers = true
		pol.MemberCompactEveryRounds = 2
		pol.MaxAgentHops = 0 // Handoff immediately pauses LoopGuard.
		g, err := e.Store().CreateGroup("loop-paused", "", m.ActiveWorkspace().ID, pol)
		if err != nil {
			t.Fatal(err)
		}
		_, _, b1 := attachSpawnedCLIForAutoCompact(t, m, e, disp, g, "a1", "agy", group.SourceSpawned, 8023)
		_, _, _ = attachSpawnedCLIForAutoCompact(t, m, e, disp, g, "a2", "agy", group.SourceSpawned, 8024)
		time.Sleep(450 * time.Millisecond)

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
		disp.EvaluateRoundBoundaryAutoCompactForTest(g.ID)
		if out := b1.String(); out != "" {
			t.Fatalf("expected paused LoopGuard to block auto-compact, got %q", out)
		}
	})

	t.Run("active_group_goal_blocks", func(t *testing.T) {
		m, e, disp := autoCompactTestFixture(t, 0)
		pol := group.DefaultPolicy()
		pol.AutoCompactMembers = true
		pol.MemberCompactEveryRounds = 2
		g, err := e.Store().CreateGroup("goal-active", "", m.ActiveWorkspace().ID, pol)
		if err != nil {
			t.Fatal(err)
		}
		mem, _, b1 := attachSpawnedCLIForAutoCompact(t, m, e, disp, g, "lead", "agy", group.SourceSpawned, 8025)
		time.Sleep(450 * time.Millisecond)

		goalRes, err := e.StartGroupGoal(group.GroupGoalInput{
			GroupRef:    g.ID,
			Coordinator: "lead",
			Objective:   "Finish goal before compacting",
		})
		if err != nil || len(goalRes.Dispatches) != 1 {
			t.Fatalf("StartGroupGoal=%+v err=%v", goalRes, err)
		}
		if _, err := e.RegisterDelegationTask(g.ID, goalRes.Message.RoundSeq, mem.ID, "tsk_worker_1", "claude"); err != nil {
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
		disp.EvaluateRoundBoundaryAutoCompactForTest(g.ID)
		if out := b1.String(); out != "" {
			t.Fatalf("expected active GroupGoal to block auto-compact, got %q", out)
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

	termMem, _, backend := attachSpawnedCLIForAutoCompact(t, m, e, disp, g, "user_cli", "agy", group.SourceAttached, 7901)
	time.Sleep(450 * time.Millisecond)

	if m.Groups().CompactMemberIfIdle(t.Context(), termMem) {
		t.Fatal("compactGroupMemberIfIdle must never compact SourceAttached terminal pane")
	}

	for i := 0; i < 3; i++ {
		post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@user_cli ping"})
		if err != nil || len(post.Dispatches) != 1 {
			t.Fatalf("post %d=%+v err=%v", i, post, err)
		}
		if _, _, ok, err := e.SettleReply(group.SettleInput{DispatchID: post.Dispatches[0].ID, Body: "ok"}); err != nil || !ok {
			t.Fatalf("settle failed: ok=%v err=%v", ok, err)
		}
	}
	time.Sleep(40 * time.Millisecond)
	disp.EvaluateRoundBoundaryAutoCompactForTest(g.ID)

	if out := backend.String(); out != "" {
		t.Fatalf("expected attached terminal pane never sent compact command, got %q", out)
	}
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

	agyMem, agyPane, agyBackend := attachSpawnedCLIForAutoCompact(t, m, e, disp, g, "agy", "agy", group.SourceSpawned, 8101)
	gemMem, gemPane, gemBackend := attachSpawnedCLIForAutoCompact(t, m, e, disp, g, "gem", "gemini", group.SourceSpawned, 8102)

	// Wait past initial 400ms terminal quiet window.
	time.Sleep(450 * time.Millisecond)

	_, evCh, unsub := m.events.SubscribeWithReplay(0, 64, m.events.CurrentSeq(), false, false)
	t.Cleanup(unsub)

	disp.RecordSettledSession(g.ID, agyMem.ID, agyPane.UID, "sa", "da")
	disp.RecordSettledSession(g.ID, gemMem.ID, gemPane.UID, "sg", "dg")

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
	if agySt1.RoundsSinceCompact != 1 || gemSt1.RoundsSinceCompact != 1 {
		t.Fatalf("expected roundsSinceCompact=1 after round 1, got agy=%+v gem=%+v", agySt1, gemSt1)
	}
	if agyBackend.String() != "" || gemBackend.String() != "" {
		t.Fatalf("unexpected compact command after round 1: agy=%q gem=%q", agyBackend.String(), gemBackend.String())
	}
	if _, ok := disp.SessionDigest(agyMem.ID, agyPane.UID); !ok {
		t.Fatal("expected agy digest intact after round 1")
	}
	if _, ok := disp.SessionDigest(gemMem.ID, gemPane.UID); !ok {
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

	evs := make(map[string]events.Event, 2)
	deadline := time.NewTimer(5 * time.Second)
	defer deadline.Stop()
	for len(evs) < 2 {
		select {
		case ev := <-evCh:
			if ev.Type == "group.member" && ev.GroupID == g.ID && ev.Detail == "auto_compacted" {
				if ev.GroupAlias == "agy" || ev.GroupAlias == "gem" {
					evs[ev.GroupAlias] = ev
				}
			}
		case <-deadline.C:
			t.Fatalf("timed out waiting for agy/gem auto_compacted events, got %+v", evs)
		}
	}
	if evs["agy"].Text != "2 rounds" || evs["gem"].Text != "2 rounds" {
		t.Fatalf("unexpected auto_compacted event texts: agy=%q gem=%q", evs["agy"].Text, evs["gem"].Text)
	}
	agySt2 := waitAutoCompactRoundEvaluated(t, disp, agyMem.ID, r2)
	gemSt2 := waitAutoCompactRoundEvaluated(t, disp, gemMem.ID, r2)
	if agySt2.RoundsSinceCompact != 0 || gemSt2.RoundsSinceCompact != 0 {
		t.Fatalf("expected roundsSinceCompact=0 after round 2 compact, got agy=%+v gem=%+v", agySt2, gemSt2)
	}
	if _, ok := disp.SessionDigest(agyMem.ID, agyPane.UID); ok {
		t.Fatal("expected agy sessionDigest cleared after auto-compact")
	}
	if _, ok := disp.SessionDigest(gemMem.ID, gemPane.UID); ok {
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
