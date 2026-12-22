package group

import (
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

func newPassClaimFixture(t *testing.T) (*Store, *recordingRuntime, *Engine, Group, []Member) {
	t.Helper()
	store, err := Open(filepath.Join(t.TempDir(), "groups.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	rt := &recordingRuntime{}
	eng := NewEngine(store, rt)
	g, err := store.CreateGroup("team", "test team", 1, DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	var members []Member
	for _, a := range []struct{ alias, pane string }{
		{"alice", "pn_a"},
		{"bob", "pn_b"},
		{"carol", "pn_c"},
	} {
		m, err := store.AddMember(Member{GroupID: g.ID, Alias: a.alias, AgentID: a.alias, PaneUID: a.pane}, false)
		if err != nil {
			t.Fatal(err)
		}
		members = append(members, m)
	}
	return store, rt, eng, g, members
}

func TestSettlePassLifecycleAndNotices(t *testing.T) {
	store, _, eng, g, members := newPassClaimFixture(t)

	// Single member pass emits single-member notice, advances cursor, sets Round.Skipped (not Failed).
	p1, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@alice quick check"})
	if err != nil || len(p1.Dispatches) != 1 {
		t.Fatal(p1, err)
	}
	longReason := strings.Repeat("r", 300)
	pr1, err := eng.SettlePass(PassInput{
		DispatchID:    p1.Dispatches[0].ID,
		PaneUID:       members[0].PaneUID,
		Reason:        longReason,
		CaptureSource: CaptureCLIReply,
	})
	if err != nil || !pr1.Settled || !pr1.AllPassed || pr1.NoticeMessage == nil {
		t.Fatalf("unexpected SettlePass result: %+v err=%v", pr1, err)
	}
	if len(pr1.Dispatch.ErrorText) > 240 || !strings.HasSuffix(pr1.Dispatch.ErrorText, "...") {
		t.Fatalf("expected truncated reason <= 240 bytes, got len=%d %q", len(pr1.Dispatch.ErrorText), pr1.Dispatch.ErrorText)
	}
	if !strings.Contains(pr1.NoticeMessage.Body, "@alice passed:") {
		t.Fatalf("unexpected notice body: %q", pr1.NoticeMessage.Body)
	}
	// Cursor advanced monotonically.
	ms, err := store.ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	if ms[0].LastSeenSeq < p1.Message.GroupSeq {
		t.Fatalf("expected alice cursor >= %d, got %d", p1.Message.GroupSeq, ms[0].LastSeenSeq)
	}
	// Idempotent re-pass returns Settled=false.
	pr1Dup, err := eng.SettlePass(PassInput{DispatchID: p1.Dispatches[0].ID, PaneUID: members[0].PaneUID, Reason: "again"})
	if err != nil || pr1Dup.Settled {
		t.Fatalf("expected idempotent pass Settled=false, got %+v err=%v", pr1Dup, err)
	}
	r1, err := store.Round(g.ID, p1.Message.Code)
	if err != nil {
		t.Fatal(err)
	}
	if r1.Skipped != 1 || r1.Failed != 0 || !strings.Contains(r1.Status(), "1 passed") {
		t.Fatalf("unexpected round status: skipped=%d failed=%d status=%q", r1.Skipped, r1.Failed, r1.Status())
	}

	// All members passing emits "All mentioned members passed (...)".
	p2, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@alice @bob anyone?"})
	if err != nil || len(p2.Dispatches) != 2 {
		t.Fatal(p2, err)
	}
	pa, err := eng.SettlePass(PassInput{DispatchID: p2.Dispatches[0].ID, PaneUID: members[0].PaneUID, Reason: "busy"})
	if err != nil || pa.AllPassed || pa.NoticeMessage != nil {
		t.Fatalf("first of two passing should not emit all-passed notice: %+v err=%v", pa, err)
	}
	pb, err := eng.SettlePass(PassInput{DispatchID: p2.Dispatches[1].ID, PaneUID: members[1].PaneUID, Reason: "outside role"})
	if err != nil || !pb.AllPassed || pb.NoticeMessage == nil || !strings.Contains(pb.NoticeMessage.Body, "All mentioned members passed (@alice, @bob).") {
		t.Fatalf("unexpected all-passed notice: %+v err=%v", pb, err)
	}

	// Partial pass where another member replied emits NO notice.
	p3, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@alice @bob who knows?"})
	if err != nil || len(p3.Dispatches) != 2 {
		t.Fatal(p3, err)
	}
	if _, _, ok, err := eng.SettleReply(SettleInput{DispatchID: p3.Dispatches[0].ID, PaneUID: members[0].PaneUID, Body: "I know."}); err != nil || !ok {
		t.Fatalf("reply failed: ok=%v err=%v", ok, err)
	}
	pb3, err := eng.SettlePass(PassInput{DispatchID: p3.Dispatches[1].ID, PaneUID: members[1].PaneUID, Reason: "answered"})
	if err != nil || !pb3.Settled || pb3.AllPassed || pb3.NoticeMessage != nil {
		t.Fatalf("expected no notice when peer replied: %+v err=%v", pb3, err)
	}

	// Partial pass where peer failed (not replied) emits "No member replied (...)".
	p4, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@alice @bob try"})
	if err != nil || len(p4.Dispatches) != 2 {
		t.Fatal(p4, err)
	}
	if _, _, err := eng.MarkDispatchStatus(p4.Dispatches[0].ID, DispatchFailed, "offline"); err != nil {
		t.Fatal(err)
	}
	pb4, err := eng.SettlePass(PassInput{DispatchID: p4.Dispatches[1].ID, PaneUID: members[1].PaneUID})
	if err != nil || !pb4.AllPassed || pb4.NoticeMessage == nil || !strings.Contains(pb4.NoticeMessage.Body, "No member replied (@bob passed).") {
		t.Fatalf("unexpected partial-fail pass notice: %+v err=%v", pb4, err)
	}

	// Forbidden when AllowAgentPass=false.
	pol := DefaultPolicy()
	pol.AllowAgentPass = false
	if _, err := store.UpdateGroupPolicy(g.ID, pol); err != nil {
		t.Fatal(err)
	}
	p5, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@alice must reply"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SettlePass(PassInput{DispatchID: p5.Dispatches[0].ID, PaneUID: members[0].PaneUID}); err == nil || !strings.Contains(err.Error(), "disabled") {
		t.Fatalf("expected pass disabled error, got %v", err)
	}

	// Forbidden in independent, summary, critique, and council rounds.
	indPol := DefaultPolicy()
	gInd, err := store.CreateGroup("blind", "", 1, indPol)
	if err != nil {
		t.Fatal(err)
	}
	gInd.Policy.DispatchMode = DispatchModeIndependent
	if _, err := store.UpdateGroupPolicy(gInd.ID, gInd.Policy); err != nil {
		t.Fatal(err)
	}
	im, err := store.AddMember(Member{GroupID: gInd.ID, Alias: "alice", AgentID: "alice", PaneUID: "pn_ia"}, false)
	if err != nil {
		t.Fatal(err)
	}
	ip, err := eng.PostMessage(PostInput{GroupRef: gInd.ID, SenderType: SenderHuman, Body: "@alice blind review"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SettlePass(PassInput{DispatchID: ip.Dispatches[0].ID, PaneUID: im.PaneUID}); err == nil {
		t.Fatal("expected pass rejected in independent mode")
	}

	// Summary dispatch rejects pass.
	sumRes, err := eng.Summarize(g.ID, p1.Message.Code, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SettlePass(PassInput{DispatchID: sumRes.Dispatches[0].ID, PaneUID: members[0].PaneUID}); err == nil {
		t.Fatal("expected pass rejected on summary")
	}

	// Council dispatch rejects pass even in parallel group.
	pol.AllowAgentPass = true
	if _, err := store.UpdateGroupPolicy(g.ID, pol); err != nil {
		t.Fatal(err)
	}
	cp, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Intent: IntentCouncil, Body: "@alice council"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.SettlePass(PassInput{DispatchID: cp.Dispatches[0].ID, PaneUID: members[0].PaneUID}); err == nil {
		t.Fatal("expected pass rejected on council")
	}
}

func TestAnyValidationAndFirstReplyWins(t *testing.T) {
	store, rt, eng, g, members := newPassClaimFixture(t)

	// Reject < 2 targets, unknown mentions, combined with Discuss.
	if _, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Any: true, Body: "@alice only one"}); err == nil {
		t.Fatal("expected /any error with <2 targets")
	}
	if _, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Any: true, Body: "@alice @nobody race"}); err == nil {
		t.Fatal("expected /any error with unknown mention")
	}
	if _, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Any: true, Discuss: true, Body: "@all race"}); err == nil {
		t.Fatal("expected /any + discuss error")
	}
	if _, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderAgent, SenderAlias: "alice", Any: true, Body: "@all race"}); err == nil || !strings.Contains(err.Error(), "only available to the operator") {
		t.Fatalf("expected operator-only /any error, got %v", err)
	}

	// Reject in independent group.
	indPol := DefaultPolicy()
	indPol.DispatchMode = DispatchModeIndependent
	gInd, err := store.CreateGroup("ind", "", 1, indPol)
	if err != nil {
		t.Fatal(err)
	}
	for _, a := range []string{"a", "b"} {
		if _, err := store.AddMember(Member{GroupID: gInd.ID, Alias: a, AgentID: a, PaneUID: "pn_" + a}, false); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := eng.PostMessage(PostInput{GroupRef: gInd.ID, SenderType: SenderHuman, Any: true, Body: "@all race"}); err == nil {
		t.Fatal("expected /any rejected in independent group")
	}

	// /any works as a follow-up in a non-independent round.
	base, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@alice start"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := eng.SettleReply(SettleInput{DispatchID: base.Dispatches[0].ID, PaneUID: members[0].PaneUID, Body: "started"}); err != nil {
		t.Fatal(err)
	}
	follow, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, ReplyToRef: base.Message.Code, Any: true, Body: "@all quick answer"})
	if err != nil || follow.Message.Intent != IntentAny || len(follow.Dispatches) != 3 {
		t.Fatalf("unexpected /any follow-up: %+v err=%v", follow, err)
	}
	// Mark bob working to verify wasWorking propagation on sibling cancel.
	if _, _, err := eng.MarkDispatchStatus(follow.Dispatches[1].ID, DispatchWorking, ""); err != nil {
		t.Fatal(err)
	}

	// Alice replies first -> wins and cancels bob & carol.
	win, err := eng.SettleReplyDetailed(SettleInput{DispatchID: follow.Dispatches[0].ID, PaneUID: members[0].PaneUID, Body: "alice wins"})
	if err != nil || !win.Settled {
		t.Fatalf("winner reply failed: %+v err=%v", win, err)
	}
	rt.mu.Lock()
	cancelledCount := len(rt.cancelled)
	bobWasWorking := rt.wasWorking[follow.Dispatches[1].ID]
	rt.mu.Unlock()
	if cancelledCount != 2 || !bobWasWorking {
		t.Fatalf("expected 2 cancelled siblings with bob wasWorking=true, got count=%d bob=%v", cancelledCount, bobWasWorking)
	}

	// Late reply from bob gets Settled=false, surfaces cancellation warning, and is NOT appended.
	late, err := eng.SettleReplyDetailed(SettleInput{DispatchID: follow.Dispatches[1].ID, PaneUID: members[1].PaneUID, Body: "bob too late"})
	if err != nil || late.Settled || !strings.Contains(late.Warning, "answered by @alice") {
		t.Fatalf("expected late reply rejected with answered-by warning, got %+v err=%v", late, err)
	}
	msgs, err := store.ListMessages(g.ID, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	for _, m := range msgs {
		if strings.Contains(m.Body, "bob too late") {
			t.Fatal("late loser reply was appended to history")
		}
	}
}

func TestClaimDispatchAtomicAndConcurrency(t *testing.T) {
	store, rt, eng, g, members := newPassClaimFixture(t)

	// Non-/any dispatch rejects claim.
	norm, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Body: "@alice normal"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.ClaimDispatch(ClaimInput{DispatchID: norm.Dispatches[0].ID, PaneUID: members[0].PaneUID}); err == nil {
		t.Fatal("expected claim rejected on non-/any dispatch")
	}

	// Concurrent claim race: exactly one winner.
	race, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Any: true, Body: "@all fix this"})
	if err != nil || len(race.Dispatches) != 3 {
		t.Fatal(race, err)
	}
	var winners atomic.Int32
	var wg sync.WaitGroup
	results := make([]ClaimResult, 3)
	errs := make([]error, 3)
	for i := 0; i < 3; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			res, err := eng.ClaimDispatch(ClaimInput{DispatchID: race.Dispatches[idx].ID, PaneUID: members[idx].PaneUID})
			results[idx], errs[idx] = res, err
			if err == nil && res.Claimed {
				winners.Add(1)
			}
		}(i)
	}
	wg.Wait()
	if winners.Load() != 1 {
		t.Fatalf("expected exactly 1 claim winner, got %d (results=%+v errs=%v)", winners.Load(), results, errs)
	}
	winIdx := -1
	for i, r := range results {
		if errs[i] != nil {
			t.Fatalf("claim %d returned err: %v", i, errs[i])
		}
		if r.Claimed {
			winIdx = i
		}
	}
	// Idempotent re-claim by winner succeeds.
	again, err := eng.ClaimDispatch(ClaimInput{DispatchID: race.Dispatches[winIdx].ID, PaneUID: members[winIdx].PaneUID})
	if err != nil || !again.Claimed || again.WinnerAlias != members[winIdx].Alias {
		t.Fatalf("expected idempotent re-claim success, got %+v err=%v", again, err)
	}
	// Claimer passing emits zero-reply notice.
	pr, err := eng.SettlePass(PassInput{DispatchID: race.Dispatches[winIdx].ID, PaneUID: members[winIdx].PaneUID, Reason: "cannot fix"})
	if err != nil || !pr.Settled || !pr.AllPassed || pr.NoticeMessage == nil || !strings.Contains(pr.NoticeMessage.Body, "No member replied") {
		t.Fatalf("expected zero-reply notice when claimer passes, got %+v err=%v", pr, err)
	}
	// Re-claiming after passing fails because the dispatch is terminal.
	if _, err := eng.ClaimDispatch(ClaimInput{DispatchID: race.Dispatches[winIdx].ID, PaneUID: members[winIdx].PaneUID}); err == nil || !strings.Contains(err.Error(), "already finished") {
		t.Fatalf("expected re-claim after pass rejected as already finished, got %v", err)
	}
	rt.mu.Lock()
	cancelCalls := len(rt.cancelled)
	rt.mu.Unlock()
	if cancelCalls != 2 {
		t.Fatalf("expected 2 siblings cancelled via runtime, got %d", cancelCalls)
	}

	// Verify /any claimer replying succeeds cleanly.
	race2, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Any: true, Body: "@all second task"})
	if err != nil {
		t.Fatal(err)
	}
	cr, err := eng.ClaimDispatch(ClaimInput{DispatchID: race2.Dispatches[0].ID, PaneUID: members[0].PaneUID})
	if err != nil || !cr.Claimed {
		t.Fatal(cr, err)
	}
	// Late loser replying after claim gets Settled=false with claimed-by warning.
	lateClaim, err := eng.SettleReplyDetailed(SettleInput{DispatchID: race2.Dispatches[1].ID, PaneUID: members[1].PaneUID, Body: "bob too late after claim"})
	if err != nil || lateClaim.Settled || !strings.Contains(lateClaim.Warning, "claimed by @alice") {
		t.Fatalf("expected late reply after claim rejected with claimed-by warning, got %+v err=%v", lateClaim, err)
	}
	sr, err := eng.SettleReplyDetailed(SettleInput{DispatchID: race2.Dispatches[0].ID, PaneUID: members[0].PaneUID, Body: "done"})
	if err != nil || !sr.Settled {
		t.Fatalf("claimer reply failed: %+v err=%v", sr, err)
	}
	// Re-claiming after replying fails because the dispatch is terminal.
	if _, err := eng.ClaimDispatch(ClaimInput{DispatchID: race2.Dispatches[0].ID, PaneUID: members[0].PaneUID}); err == nil || !strings.Contains(err.Error(), "already finished") {
		t.Fatalf("expected re-claim after reply rejected as already finished, got %v", err)
	}
	_ = store
}

func TestSchemaV6ToV7MigrationAndClear(t *testing.T) {
	path := filepath.Join(t.TempDir(), "migrate.db")
	s, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	// Simulate v6 database lacking group_trigger_claims.
	if _, err := s.db.Exec(`DROP TABLE IF EXISTS group_trigger_claims; PRAGMA user_version=6;`); err != nil {
		t.Fatal(err)
	}
	_ = s.Close()

	s2, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer s2.Close()
	var ver int
	if err := s2.db.QueryRow("PRAGMA user_version").Scan(&ver); err != nil || ver != schemaVersion {
		t.Fatalf("expected schema v%d, got %d err=%v", schemaVersion, ver, err)
	}
	// Insert a claim and confirm ClearMessages succeeds cleanly with foreign keys enabled.
	eng := NewEngine(s2, nil)
	g, err := s2.CreateGroup("mig", "", 1, DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	m1, _ := s2.AddMember(Member{GroupID: g.ID, Alias: "a", AgentID: "a", PaneUID: "pa"}, false)
	_, _ = s2.AddMember(Member{GroupID: g.ID, Alias: "b", AgentID: "b", PaneUID: "pb"}, false)
	p, err := eng.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, Any: true, Body: "@all go"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := eng.ClaimDispatch(ClaimInput{DispatchID: p.Dispatches[0].ID, PaneUID: m1.PaneUID}); err != nil {
		t.Fatal(err)
	}
	if err := s2.ClearMessages(g.ID); err != nil {
		t.Fatalf("ClearMessages failed with claim row present: %v", err)
	}
	var cnt int
	if err := s2.db.QueryRow("SELECT COUNT(*) FROM group_trigger_claims").Scan(&cnt); err != nil || cnt != 0 {
		t.Fatalf("expected 0 claim rows after clear, got %d err=%v", cnt, err)
	}
}
