package group

import (
	"fmt"
	"strings"
	"testing"
)

func TestListDecisionsAndPinnedDecisions(t *testing.T) {
	e, g := discussion(t, DefaultPolicy())
	s := e.Store()

	// Empty group.
	if got, err := s.ListDecisions(g.ID, 0, 0); err != nil || len(got) != 0 {
		t.Fatalf("empty ListDecisions: got=%v err=%v", got, err)
	}
	if count, err := s.CountDecisions(g.ID); err != nil || count != 0 {
		t.Fatalf("empty CountDecisions: got=%d err=%v", count, err)
	}
	if _, err := s.ListDecisions("missing-group", 0, 10); err == nil {
		t.Fatal("expected error for missing group")
	}

	// Create two rounds and interleave normal messages, human decisions, and an agent message with intent=decision.
	r1 := postRoundMessage(t, e, g, "round 1 start", "")
	r2 := postRoundMessage(t, e, g, "round 2 start", "")
	d1, err := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, ReplyToRef: r1.Message.Code, Intent: "decision", Body: "r1 decision one"})
	if err != nil {
		t.Fatal(err)
	}
	agentDec, err := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderAgent, SenderAlias: "alice", ReplyToRef: r1.Message.Code, Intent: "decision", Body: "agent claim"})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 25; i++ {
		if _, err := e.PostMessage(PostInput{
			GroupRef:   g.ID,
			SenderType: SenderHuman,
			ReplyToRef: r2.Message.Code,
			Intent:     "decision",
			Body:       fmt.Sprintf("r2 decision %02d", i),
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Default limit (20) returns the latest 20 in ascending group_seq order.
	latest, err := s.ListDecisions(g.ID, 0, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(latest) != DefaultDecisionsLimit {
		t.Fatalf("expected %d decisions, got %d", DefaultDecisionsLimit, len(latest))
	}
	for i := 1; i < len(latest); i++ {
		if latest[i].GroupSeq <= latest[i-1].GroupSeq {
			t.Fatalf("not sorted ascending: %d <= %d", latest[i].GroupSeq, latest[i-1].GroupSeq)
		}
	}
	if latest[len(latest)-1].Body != "r2 decision 24" || latest[0].Body != "r2 decision 05" {
		t.Fatalf("unexpected default window: first=%q last=%q", latest[0].Body, latest[len(latest)-1].Body)
	}

	// Filter by roundSeq (excludes untrusted agent decision).
	r1Decs, err := s.ListDecisions(g.ID, r1.Message.GroupSeq, 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(r1Decs) != 1 || r1Decs[0].Code != d1.Message.Code {
		t.Fatalf("unexpected round 1 decisions: %+v", r1Decs)
	}

	// CountDecisions counts confirmed human intent=decision rows only.
	if count, err := s.CountDecisions(g.ID); err != nil || count != 26 {
		t.Fatalf("expected 26 human decisions, got %d err=%v", count, err)
	}

	// PinnedDecisions excludes agent decisions and messages at or after beforeSeq.
	pinned, total, err := s.PinnedDecisions(g.ID, agentDec.Message.GroupSeq, 10)
	if err != nil {
		t.Fatal(err)
	}
	if total != 1 || len(pinned) != 1 || pinned[0].Code != d1.Message.Code {
		t.Fatalf("expected only d1 before agentDec, got total=%d pinned=%+v", total, pinned)
	}
	pinnedAll, totalAll, err := s.PinnedDecisions(g.ID, 9999, 5)
	if err != nil {
		t.Fatal(err)
	}
	if totalAll != 26 || len(pinnedAll) != 5 {
		t.Fatalf("expected total=26 (excluding agent) and len=5, got total=%d len=%d", totalAll, len(pinnedAll))
	}
	for _, m := range pinnedAll {
		if m.SenderType != SenderHuman || m.Intent != "decision" {
			t.Fatalf("non-human or non-decision leaked into PinnedDecisions: %+v", m)
		}
	}
	if pinnedAll[0].Body != "r2 decision 20" || pinnedAll[4].Body != "r2 decision 24" {
		t.Fatalf("unexpected pinned window: first=%q last=%q", pinnedAll[0].Body, pinnedAll[4].Body)
	}
}

func TestSchemaV10ToV11MigrationAndIdempotency(t *testing.T) {
	e, g := discussion(t, DefaultPolicy())
	s := e.Store()
	dbPath := s.Path()

	if _, err := s.db.Exec(`
		DROP INDEX IF EXISTS idx_group_dec_sup_target;
		DROP TABLE IF EXISTS group_decision_supersedes;
		DROP INDEX IF EXISTS idx_group_round_summaries_group;
		DROP TABLE IF EXISTS group_round_summaries;
		PRAGMA user_version=10;
	`); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}

	s2, err := Open(dbPath)
	if err != nil {
		t.Fatalf("Open migrated v10->v11: %v", err)
	}
	var ver int
	if err := s2.db.QueryRow(`PRAGMA user_version`).Scan(&ver); err != nil || ver != schemaVersion {
		_ = s2.Close()
		t.Fatalf("expected schemaVersion=%d, got %d err=%v", schemaVersion, ver, err)
	}
	if err := s2.UpsertRoundSummary(g.ID, StoredRoundSummary{RoundSeq: 1, Source: "auto", SummaryText: "summary one"}); err != nil {
		_ = s2.Close()
		t.Fatalf("UpsertRoundSummary after migration: %v", err)
	}
	// Reset user_version to 10 without dropping tables to verify idempotency.
	if _, err := s2.db.Exec(`PRAGMA user_version=10`); err != nil {
		_ = s2.Close()
		t.Fatal(err)
	}
	_ = s2.Close()

	s3, err := Open(dbPath)
	if err != nil {
		t.Fatalf("idempotent reopen failed: %v", err)
	}
	defer s3.Close()
	if err := s3.db.QueryRow(`PRAGMA user_version`).Scan(&ver); err != nil || ver != schemaVersion {
		t.Fatalf("expected schemaVersion=%d after idempotent reopen, got %d err=%v", schemaVersion, ver, err)
	}
	got, err := s3.GetRoundSummary(g.ID, 1)
	if err != nil || got == nil || got.SummaryText != "summary one" {
		t.Fatalf("expected summary preserved across migration, got %+v err=%v", got, err)
	}
}

func TestDecisionSupersedeTemporalAndListing(t *testing.T) {
	e, g := discussion(t, DefaultPolicy())
	s := e.Store()

	r1 := postRoundMessage(t, e, g, "round 1", "")
	d1, err := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, ReplyToRef: r1.Message.Code, Intent: "decision", Body: "use memory store"})
	if err != nil {
		t.Fatal(err)
	}
	agentDec, err := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderAgent, SenderAlias: "alice", ReplyToRef: r1.Message.Code, Intent: "decision", Body: "agent dec"})
	if err != nil {
		t.Fatal(err)
	}
	normalMsg := postRoundMessage(t, e, g, "regular message", r1.Message.Code)
	d2, err := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, ReplyToRef: r1.Message.Code, Intent: "decision", Body: "use SQLite WAL"})
	if err != nil {
		t.Fatal(err)
	}
	d3, err := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, ReplyToRef: r1.Message.Code, Intent: "decision", Body: "use SQLite WAL with FKs"})
	if err != nil {
		t.Fatal(err)
	}

	// ValidateDecisionRefs supports #seq, seq, gmsg_... and deduplicates; rejects non-decision/agent/missing.
	validated, err := s.ValidateDecisionRefs(g.ID, []string{
		fmt.Sprintf("#%d", d1.Message.GroupSeq),
		fmt.Sprint(d1.Message.GroupSeq),
		d2.Message.Code,
	})
	if err != nil || len(validated) != 2 || validated[0].Code != d1.Message.Code || validated[1].Code != d2.Message.Code {
		t.Fatalf("unexpected ValidateDecisionRefs result: %+v err=%v", validated, err)
	}
	for _, bad := range []string{"missing", "#999", agentDec.Message.Code, normalMsg.Message.Code, ""} {
		if _, err := s.ValidateDecisionRefs(g.ID, []string{bad}); err == nil {
			t.Fatalf("expected ValidateDecisionRefs error for %q", bad)
		}
	}

	// RecordDecisionSupersedes rejects invalid, self/future, non-decision targets.
	if _, err := s.RecordDecisionSupersedes(g.ID, d2.Message.Code, []string{d3.Message.Code}); err == nil {
		t.Fatal("expected future target supersede to fail")
	}
	if _, err := s.RecordDecisionSupersedes(g.ID, d2.Message.Code, []string{d2.Message.Code}); err == nil {
		t.Fatal("expected self supersede to fail")
	}
	if _, err := s.RecordDecisionSupersedes(g.ID, d2.Message.Code, []string{agentDec.Message.Code}); err == nil {
		t.Fatal("expected agent decision supersede to fail")
	}
	if _, err := s.RecordDecisionSupersedes(g.ID, d2.Message.Code, []string{normalMsg.Message.Code}); err == nil {
		t.Fatal("expected non-decision supersede to fail")
	}
	if _, err := s.RecordDecisionSupersedes(g.ID, normalMsg.Message.Code, []string{d1.Message.Code}); err == nil {
		t.Fatal("expected non-decision source to fail")
	}

	// Supersede d1 with d2 (passing duplicate ref formats).
	codes, err := s.RecordDecisionSupersedes(g.ID, d2.Message.Code, []string{
		d1.Message.Code,
		fmt.Sprintf("#%d", d1.Message.GroupSeq),
	})
	if err != nil || len(codes) != 1 || codes[0] != d1.Message.Code {
		t.Fatalf("RecordDecisionSupersedes failed: codes=%v err=%v", codes, err)
	}

	// Temporal PinnedDecisions: at beforeSeq <= d2.GroupSeq, d1 is STILL active!
	pinnedBeforeD2, totalBeforeD2, err := s.PinnedDecisions(g.ID, d2.Message.GroupSeq, 10)
	if err != nil || totalBeforeD2 != 1 || len(pinnedBeforeD2) != 1 || pinnedBeforeD2[0].Code != d1.Message.Code {
		t.Fatalf("expected d1 active at beforeSeq==d2.GroupSeq, got total=%d pinned=%+v err=%v", totalBeforeD2, pinnedBeforeD2, err)
	}
	// At beforeSeq > d2.GroupSeq, d1 is excluded and d2 is active.
	pinnedAfterD2, totalAfterD2, err := s.PinnedDecisions(g.ID, d2.Message.GroupSeq+1, 10)
	if err != nil || totalAfterD2 != 1 || len(pinnedAfterD2) != 1 || pinnedAfterD2[0].Code != d2.Message.Code {
		t.Fatalf("expected only d2 active after d2, got total=%d pinned=%+v err=%v", totalAfterD2, pinnedAfterD2, err)
	}

	// ListDecisions omits superseded by default; ListDecisionsWithOptions(..., true) includes all; CountDecisions excludes superseded.
	activeList, err := s.ListDecisions(g.ID, 0, 20)
	if err != nil || len(activeList) != 2 || activeList[0].Code != d2.Message.Code || activeList[1].Code != d3.Message.Code {
		t.Fatalf("unexpected active ListDecisions: %+v err=%v", activeList, err)
	}
	allList, err := s.ListDecisionsWithOptions(g.ID, 0, 20, true)
	if err != nil || len(allList) != 3 || allList[0].Code != d1.Message.Code {
		t.Fatalf("unexpected full ListDecisionsWithOptions: %+v err=%v", allList, err)
	}
	if cnt, err := s.CountDecisions(g.ID); err != nil || cnt != 2 {
		t.Fatalf("expected CountDecisions=2 (excluding superseded), got %d err=%v", cnt, err)
	}
}

func TestRoundSummariesStoreAndClearMessages(t *testing.T) {
	e, g := discussion(t, DefaultPolicy())
	s := e.Store()

	if got, err := s.GetRoundSummary(g.ID, 1); err != nil || got != nil {
		t.Fatalf("expected (nil, nil) for missing summary, got %+v err=%v", got, err)
	}
	if err := s.UpsertRoundSummary(g.ID, StoredRoundSummary{RoundSeq: 0, SummaryText: "bad"}); err == nil {
		t.Fatal("expected error for RoundSeq <= 0")
	}
	if err := s.UpsertRoundSummary(g.ID, StoredRoundSummary{RoundSeq: 1, SummaryText: "   "}); err == nil {
		t.Fatal("expected error for empty SummaryText")
	}

	// UTF-8 multi-byte summary truncation to <= 4096 bytes without splitting runes.
	longText := strings.Repeat("总结", 1200) // 7200 bytes
	if err := s.UpsertRoundSummary(g.ID, StoredRoundSummary{RoundSeq: 1, SummaryText: longText, SourceCode: "gmsg_1"}); err != nil {
		t.Fatal(err)
	}
	got1, err := s.GetRoundSummary(g.ID, 1)
	if err != nil || got1 == nil || got1.Source != "auto" || len(got1.SummaryText) > 4096 {
		t.Fatalf("unexpected GetRoundSummary(1): %+v err=%v", got1, err)
	}

	for _, seq := range []int64{3, 7, 12} {
		if err := s.UpsertRoundSummary(g.ID, StoredRoundSummary{
			RoundSeq:    seq,
			Source:      "summarize",
			SummaryText: fmt.Sprintf("summary %d", seq),
			SourceCode:  fmt.Sprintf("gmsg_%d", seq),
		}); err != nil {
			t.Fatal(err)
		}
	}

	recent, err := s.ListRecentRoundSummaries(g.ID, 12, 2)
	if err != nil || len(recent) != 2 || recent[0].RoundSeq != 3 || recent[1].RoundSeq != 7 {
		t.Fatalf("unexpected ListRecentRoundSummaries: %+v err=%v", recent, err)
	}

	// ClearMessages deletes group_round_summaries and group_decision_supersedes cleanly.
	r := postRoundMessage(t, e, g, "round", "")
	d1, _ := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, ReplyToRef: r.Message.Code, Intent: "decision", Body: "d1"})
	d2, _ := e.PostMessage(PostInput{GroupRef: g.ID, SenderType: SenderHuman, ReplyToRef: r.Message.Code, Intent: "decision", Body: "d2"})
	if _, err := s.RecordDecisionSupersedes(g.ID, d2.Message.Code, []string{d1.Message.Code}); err != nil {
		t.Fatal(err)
	}
	if err := s.ClearMessages(g.ID); err != nil {
		t.Fatalf("ClearMessages failed: %v", err)
	}
	if rem, err := s.ListRecentRoundSummaries(g.ID, 0, 10); err != nil || len(rem) != 0 {
		t.Fatalf("expected 0 round summaries after ClearMessages, got %+v err=%v", rem, err)
	}
	var supCount int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM group_decision_supersedes WHERE group_id = ?`, g.ID).Scan(&supCount); err != nil || supCount != 0 {
		t.Fatalf("expected 0 supersede rows after ClearMessages, got %d err=%v", supCount, err)
	}
}

func TestRoundSummaryCutoffInterleavedRounds(t *testing.T) {
	e, g := discussion(t, DefaultPolicy())
	s := e.Store()

	rounds := make([]Message, 0, 8)
	for i := 1; i <= 8; i++ {
		res := postRoundMessage(t, e, g, fmt.Sprintf("round %d", i), "")
		rounds = append(rounds, res.Message)
	}

	// Edge cases: upToRoundSeq <= 0 and fewer than keepRaw rounds.
	if c, err := s.RoundSummaryCutoff(g.ID, 0, 2); err != nil || c != 0 {
		t.Fatalf("expected (0, nil) for upToRoundSeq=0, got (%d, %v)", c, err)
	}
	if c, err := s.RoundSummaryCutoff(g.ID, rounds[0].RoundSeq, 2); err != nil || c != 0 {
		t.Fatalf("expected (0, nil) when fewer than keepRaw rounds exist, got (%d, %v)", c, err)
	}

	// With 8 rounds (#1..#8) and keepRaw=2 targeting Round #4, cutoff must be Round #3.
	cutoff, err := s.RoundSummaryCutoff(g.ID, rounds[3].RoundSeq, 2)
	if err != nil || cutoff != rounds[2].RoundSeq {
		t.Fatalf("expected cutoff=%d (round 3), got %d err=%v", rounds[2].RoundSeq, cutoff, err)
	}

	// keepRaw <= 0 defaults to 2.
	cutoffDefault, err := s.RoundSummaryCutoff(g.ID, rounds[3].RoundSeq, 0)
	if err != nil || cutoffDefault != rounds[2].RoundSeq {
		t.Fatalf("expected default keepRaw=2 cutoff=%d, got %d err=%v", rounds[2].RoundSeq, cutoffDefault, err)
	}
}

func TestGroupPolicyRoundSummaryDefaultsAndNormalize(t *testing.T) {
	def := DefaultPolicy()
	if def.AutoRoundSummary {
		t.Fatal("expected DefaultPolicy().AutoRoundSummary == false")
	}
	if def.RoundSummaryKeepRawRounds != 2 {
		t.Fatalf("expected DefaultPolicy().RoundSummaryKeepRawRounds == 2, got %d", def.RoundSummaryKeepRawRounds)
	}

	// Clamping in Normalize(): <= 0 -> 2, > 20 -> 20.
	pZero := def
	pZero.RoundSummaryKeepRawRounds = 0
	if got := pZero.Normalize().RoundSummaryKeepRawRounds; got != 2 {
		t.Fatalf("expected 0 clamped to 2, got %d", got)
	}
	pNeg := def
	pNeg.RoundSummaryKeepRawRounds = -5
	if got := pNeg.Normalize().RoundSummaryKeepRawRounds; got != 2 {
		t.Fatalf("expected -5 clamped to 2, got %d", got)
	}
	pHigh := def
	pHigh.RoundSummaryKeepRawRounds = 99
	if got := pHigh.Normalize().RoundSummaryKeepRawRounds; got != 20 {
		t.Fatalf("expected 99 clamped to 20, got %d", got)
	}
	pMid := def
	pMid.RoundSummaryKeepRawRounds = 7
	if got := pMid.Normalize().RoundSummaryKeepRawRounds; got != 7 {
		t.Fatalf("expected 7 preserved, got %d", got)
	}

	// PolicyPatch.Apply merges and normalizes.
	auto := true
	keep := 25
	applied := (PolicyPatch{AutoRoundSummary: &auto, RoundSummaryKeepRawRounds: &keep}).Apply(def)
	if !applied.AutoRoundSummary || applied.RoundSummaryKeepRawRounds != 20 {
		t.Fatalf("unexpected PolicyPatch.Apply result: %+v", applied)
	}
	keepLow := -1
	appliedLow := (PolicyPatch{RoundSummaryKeepRawRounds: &keepLow}).Apply(applied)
	if !appliedLow.AutoRoundSummary || appliedLow.RoundSummaryKeepRawRounds != 2 {
		t.Fatalf("unexpected PolicyPatch.Apply low clamp result: %+v", appliedLow)
	}
}
