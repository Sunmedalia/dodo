package core

import (
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf8"

	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/group"
)

func waitRoundSummary(t *testing.T, s *group.Store, groupID string, roundSeq int64) *group.StoredRoundSummary {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		got, err := s.GetRoundSummary(groupID, roundSeq)
		if err == nil && got != nil {
			return got
		}
		time.Sleep(10 * time.Millisecond)
	}
	got, err := s.GetRoundSummary(groupID, roundSeq)
	t.Fatalf("timed out waiting for round summary (#%d): got=%+v err=%v", roundSeq, got, err)
	return nil
}

func TestGroupRPCSupersedeAndRoundSummaries(t *testing.T) {
	m, e, g := groupFixture(t)

	root, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "@alice kickoff"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: root.Dispatches[0].ID, Body: "ack"}); err != nil {
		t.Fatal(err)
	}

	d1Resp, err := m.Groups().muxGroup(t.Context(), group.Request{
		Op:    "group.decision",
		Group: g.ID,
		Body:  "INITIAL_DECISION use json",
	})
	if err != nil || d1Resp.Message == nil {
		t.Fatalf("d1 group.decision failed: %+v err=%v", d1Resp, err)
	}

	beforeMsgs, err := e.Store().ListMessages(g.ID, 0, 50)
	if err != nil {
		t.Fatal(err)
	}

	// Invalid --supersede ref MUST fail BEFORE posting any orphan decision message.
	if _, err := m.Groups().muxGroup(t.Context(), group.Request{
		Op:            "group.decision",
		Group:         g.ID,
		Body:          "ORPHAN_DECISION_SHOULD_NOT_EXIST",
		SupersedeRefs: []string{"gmsg_missing"},
	}); err == nil {
		t.Fatal("expected group.decision with invalid supersede ref to fail")
	}
	afterMsgs, err := e.Store().ListMessages(g.ID, 0, 50)
	if err != nil {
		t.Fatal(err)
	}
	if len(afterMsgs) != len(beforeMsgs) {
		t.Fatalf("invalid supersede left orphan message: before=%d after=%d", len(beforeMsgs), len(afterMsgs))
	}

	// Valid supersede returns SupersededCodes and filters group.decisions by default.
	d2Resp, err := m.Groups().muxGroup(t.Context(), group.Request{
		Op:            "group.decision",
		Group:         g.ID,
		Body:          "UPDATED_DECISION use sqlite WAL",
		SupersedeRefs: []string{fmt.Sprintf("#%d", d1Resp.Message.GroupSeq)},
	})
	if err != nil || len(d2Resp.SupersededCodes) != 1 || d2Resp.SupersededCodes[0] != d1Resp.Message.Code {
		t.Fatalf("valid supersede group.decision failed: resp=%+v err=%v", d2Resp, err)
	}

	activeDecs, err := m.Groups().muxGroup(t.Context(), group.Request{Op: "group.decisions", Group: g.ID})
	if err != nil || len(activeDecs.Messages) != 1 || activeDecs.Messages[0].Code != d2Resp.Message.Code {
		t.Fatalf("expected only active decision d2, got %+v err=%v", activeDecs, err)
	}
	allDecs, err := m.Groups().muxGroup(t.Context(), group.Request{Op: "group.decisions", Group: g.ID, IncludeSuperseded: true})
	if err != nil || len(allDecs.Messages) != 2 || allDecs.Messages[0].Code != d1Resp.Message.Code {
		t.Fatalf("expected both decisions with IncludeSuperseded=true, got %+v err=%v", allDecs, err)
	}

	// Seed a stored summary and verify group.round_summaries RPC access controls.
	if err := e.Store().UpsertRoundSummary(g.ID, group.StoredRoundSummary{
		RoundSeq:    root.Message.RoundSeq,
		Source:      "auto",
		SummaryText: "Round 1 concluded.",
	}); err != nil {
		t.Fatal(err)
	}

	// Operator can read group.round_summaries.
	sumResp, err := m.Groups().muxGroup(t.Context(), group.Request{Op: "group.round_summaries", Group: g.ID, Limit: 5})
	if err != nil || !sumResp.OK || len(sumResp.RoundSummaries) != 1 || sumResp.RoundSummaries[0].SummaryText != "Round 1 concluded." {
		t.Fatalf("operator group.round_summaries failed: %+v err=%v", sumResp, err)
	}

	// Joined member can read when not in blind dispatch.
	memResp, err := m.Groups().muxGroup(t.Context(), group.Request{Op: "group.round_summaries", Group: g.ID, CallerPaneUID: "pn_alice"})
	if err != nil || len(memResp.RoundSummaries) != 1 {
		t.Fatalf("member group.round_summaries failed: %+v err=%v", memResp, err)
	}

	// Non-member is blocked.
	if _, err := m.Groups().muxGroup(t.Context(), group.Request{Op: "group.round_summaries", Group: g.ID, CallerPaneUID: "pn_stranger"}); err == nil {
		t.Fatal("expected non-member to be blocked from group.round_summaries")
	}

	// Blind independent dispatch member is blocked from group.round_summaries.
	if _, err := e.Store().UpdateGroupPolicy(g.ID, func() group.GroupPolicy {
		p := group.DefaultPolicy()
		p.DispatchMode = group.DispatchModeIndependent
		return p
	}()); err != nil {
		t.Fatal(err)
	}
	blindPost, err := e.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "@alice blind review"})
	if err != nil || len(blindPost.Dispatches) != 1 {
		t.Fatalf("blind post failed: %+v err=%v", blindPost, err)
	}
	if _, err := m.Groups().muxGroup(t.Context(), group.Request{Op: "group.round_summaries", Group: g.ID, CallerPaneUID: "pn_alice"}); err == nil {
		t.Fatal("expected blind independent member to be blocked from group.round_summaries")
	}
	if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: blindPost.Dispatches[0].ID, Body: "done"}); err != nil {
		t.Fatal(err)
	}

	// SkipHistory member is blocked from group.round_summaries.
	if _, err := e.Store().UpdateMember(g.ID, "alice", func(mem *group.Member) error {
		mem.SkipHistory = true
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Groups().muxGroup(t.Context(), group.Request{Op: "group.round_summaries", Group: g.ID, CallerPaneUID: "pn_alice"}); err == nil {
		t.Fatal("expected SkipHistory member to be blocked from group.round_summaries")
	}
}

func TestSummarizeAutoPersistEvenWhenAutoDisabled(t *testing.T) {
	m, _, g := groupFixture(t)
	// Connect engine to real groupDispatcher so OnGroupEvent runs.
	e := group.NewEngine(m.Groups().state.engine.Store(), m.Groups().state.dispatcher)
	m.Groups().state.dispatcher.engine = e

	// AutoRoundSummary defaults to false.
	if g.Policy.AutoRoundSummary {
		t.Fatal("expected AutoRoundSummary default false")
	}

	// Use nil-runtime engine to post/settle without spawning real panes, then forward dispatch events.
	det := group.NewEngine(e.Store(), nil)
	r1, err := det.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "@alice check auth"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := det.SettleReply(group.SettleInput{DispatchID: r1.Dispatches[0].ID, Body: "auth OK"}); err != nil {
		t.Fatal(err)
	}
	m.Groups().state.dispatcher.OnGroupEvent("group.dispatch", g.ID, "alice", group.DispatchReplied, r1.Dispatches[0].ID)
	time.Sleep(50 * time.Millisecond)
	if got, err := e.Store().GetRoundSummary(g.ID, r1.Message.RoundSeq); err != nil || got != nil {
		t.Fatalf("expected no auto summary when AutoRoundSummary=false, got %+v err=%v", got, err)
	}

	// Now post /summarize via det and fire OnGroupEvent for its settled reply via real e/dispatcher.
	sumPost, err := det.Summarize(g.ID, r1.Message.Code, "bob")
	if err != nil || len(sumPost.Dispatches) != 1 {
		t.Fatalf("Summarize failed: %+v err=%v", sumPost, err)
	}
	res, err := e.SettleReplyDetailed(group.SettleInput{
		DispatchID: sumPost.Dispatches[0].ID,
		Body:       "Consensus: auth OK. Open: none.",
	})
	if err != nil {
		t.Fatal(err)
	}
	got, err := e.Store().GetRoundSummary(g.ID, r1.Message.RoundSeq)
	if err != nil || got == nil {
		t.Fatalf("expected /summarize reply persisted, got=%+v err=%v", got, err)
	}
	if got.Source != "summarize" || got.SummaryText != "Consensus: auth OK. Open: none." || got.SourceCode != res.Message.Code {
		t.Fatalf("unexpected persisted /summarize summary: %+v", got)
	}
}

func TestAutoRoundSummaryLifecycleInjectionAndDedup(t *testing.T) {
	m, _, g := groupFixture(t)
	e := group.NewEngine(m.Groups().state.engine.Store(), m.Groups().state.dispatcher)
	m.Groups().state.dispatcher.engine = e

	pol := g.Policy
	pol.AutoRoundSummary = true
	pol.RoundSummaryKeepRawRounds = 2
	var err error
	g, err = e.Store().UpdateGroupPolicy(g.ID, pol)
	if err != nil {
		t.Fatal(err)
	}

	det := group.NewEngine(e.Store(), nil)
	// Round 1: two dispatches (@alice and @bob). While one is active, auto summary must NOT fire.
	r1, err := det.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		Body:       "@all inspect @internal/group/store.go:L10",
	})
	if err != nil || len(r1.Dispatches) != 2 {
		t.Fatalf("r1 failed: %+v err=%v", r1, err)
	}
	if _, err := det.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		ReplyToRef: r1.Message.Code,
		Intent:     "decision",
		Body:       "PINNED_R1_DECISION keep WAL",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.SettleReplyDetailed(group.SettleInput{
		DispatchID: r1.Dispatches[0].ID,
		Body:       "ALICE_R1_FINDING store WAL looks solid with <b>checks</b>.",
	}); err != nil {
		t.Fatal(err)
	}
	time.Sleep(50 * time.Millisecond)
	if got, err := e.Store().GetRoundSummary(g.ID, r1.Message.RoundSeq); err != nil || got != nil {
		t.Fatalf("expected no summary while r1 has active dispatch, got %+v err=%v", got, err)
	}

	// Mark @bob timed out — round 1 settles -> async extractive L1 summary is generated.
	if _, _, err := e.MarkDispatchStatus(r1.Dispatches[1].ID, group.DispatchTimeout, "timeout"); err != nil {
		t.Fatal(err)
	}
	sum1 := waitRoundSummary(t, e.Store(), g.ID, r1.Message.RoundSeq)
	if sum1.Source != "auto" || !utf8.ValidString(sum1.SummaryText) || len(sum1.SummaryText) > 1200 {
		t.Fatalf("unexpected auto round summary: %+v", sum1)
	}
	if !strings.Contains(sum1.SummaryText, "ALICE_R1_FINDING") ||
		!strings.Contains(sum1.SummaryText, "Key files: internal/group/store.go:L10") ||
		!strings.Contains(sum1.SummaryText, "Decisions:") ||
		!strings.Contains(sum1.SummaryText, "PINNED_R1_DECISION keep WAL") ||
		!strings.Contains(sum1.SummaryText, "@bob (timeout)") {
		t.Fatalf("extractive summary missing reply, files, decisions, or open item:\n%s", sum1.SummaryText)
	}
	if strings.Contains(sum1.SummaryText, "&lt;b&gt;") {
		t.Fatalf("extractive summary should not store HTML-escaped entities:\n%s", sum1.SummaryText)
	}

	// Manual /summarize must not be overwritten by subsequent auto triggers.
	if err := e.Store().UpsertRoundSummary(g.ID, group.StoredRoundSummary{
		RoundSeq:    r1.Message.RoundSeq,
		Source:      "summarize",
		SummaryText: "MANUAL_R1_SUMMARY",
		SourceCode:  "gmsg_manual",
	}); err != nil {
		t.Fatal(err)
	}
	m.Groups().state.dispatcher.maybeGenerateAutoRoundSummary(g.ID, r1.Message.Code)
	stillManual, err := e.Store().GetRoundSummary(g.ID, r1.Message.RoundSeq)
	if err != nil || stillManual == nil || stillManual.Source != "summarize" || stillManual.SummaryText != "MANUAL_R1_SUMMARY" {
		t.Fatalf("auto summary overwrote /summarize entry: %+v err=%v", stillManual, err)
	}
	// Restore auto summary text for clear injection check below.
	if err := e.Store().UpsertRoundSummary(g.ID, group.StoredRoundSummary{
		RoundSeq:    r1.Message.RoundSeq,
		Source:      "auto",
		SummaryText: "AUTO_ROUND1_SUMMARY_BODY",
		SourceCode:  r1.Message.Code,
	}); err != nil {
		t.Fatal(err)
	}

	// Round 2 & Round 3: with RoundSummaryKeepRawRounds=2, Round 3 sees Round 1 older than raw window [3, 2].
	r2, err := det.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "@alice round 2"})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := det.SettleReply(group.SettleInput{DispatchID: r2.Dispatches[0].ID, Body: "r2 done"}); err != nil {
		t.Fatal(err)
	}
	if err := e.Store().UpsertRoundSummary(g.ID, group.StoredRoundSummary{
		RoundSeq:    r2.Message.RoundSeq,
		Source:      "auto",
		SummaryText: "AUTO_ROUND2_SUMMARY_SHOULD_NOT_INJECT_IN_R3",
		SourceCode:  r2.Message.Code,
	}); err != nil {
		t.Fatal(err)
	}

	r3, err := det.PostMessage(group.PostInput{GroupRef: g.ID, SenderType: group.SenderHuman, Body: "@alice round 3"})
	if err != nil {
		t.Fatal(err)
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	var alice group.Member
	for _, mem := range members {
		if mem.Alias == "alice" {
			alice = mem
		}
	}

	d := m.Groups().state.dispatcher
	env1 := d.buildContextEnvelopeDetailed(g, members, alice, r3.Message, r3.Dispatches[0], false, false)
	if !strings.Contains(env1.envelope, "<group_round_summaries>") ||
		!strings.Contains(env1.envelope, `<round_summary round="#1" source="auto">`) ||
		!strings.Contains(env1.envelope, "AUTO_ROUND1_SUMMARY_BODY") {
		t.Fatalf("expected round 1 summary injected in round 3 envelope:\n%s", env1.envelope)
	}
	if strings.Contains(env1.envelope, "AUTO_ROUND2_SUMMARY_SHOULD_NOT_INJECT_IN_R3") {
		t.Fatalf("round 2 is inside KeepRawRounds=2 and should NOT be injected:\n%s", env1.envelope)
	}
	if len(env1.envelope) > pol.Normalize().ContextMaxBytes+1024 {
		t.Fatalf("envelope grew unexpectedly large: %d", len(env1.envelope))
	}

	// Warm turn deduplicates summaries via summariesHash.
	d.recordSettledSessionWithSummaries(g.ID, alice.ID, alice.PaneUID, env1.staticHash, env1.decisionsHash, env1.summariesHash)
	envWarm := d.buildContextEnvelopeDetailed(g, members, alice, r3.Message, r3.Dispatches[0], false, false)
	if !strings.Contains(envWarm.envelope, "Prior round summaries unchanged (1 round(s)).") {
		t.Fatalf("expected deduplicated round summary line on warm turn:\n%s", envWarm.envelope)
	}
	if strings.Contains(envWarm.envelope, "AUTO_ROUND1_SUMMARY_BODY") {
		t.Fatalf("warm turn re-injected full round summary body:\n%s", envWarm.envelope)
	}

	// Compaction / session digest clear re-injects full <group_round_summaries>.
	d.clearMemberSession(alice.ID)
	envCold := d.buildContextEnvelopeDetailed(g, members, alice, r3.Message, r3.Dispatches[0], false, false)
	if !strings.Contains(envCold.envelope, "<group_round_summaries>") || !strings.Contains(envCold.envelope, "AUTO_ROUND1_SUMMARY_BODY") {
		t.Fatalf("expected full round summaries re-injected after digest clear:\n%s", envCold.envelope)
	}

	// ClearMessages deletes stored round summaries.
	if err := e.Store().ClearMessages(g.ID); err != nil {
		t.Fatal(err)
	}
	if rem, err := e.Store().ListRecentRoundSummaries(g.ID, 0, 10); err != nil || len(rem) != 0 {
		t.Fatalf("expected 0 summaries after ClearMessages, got %+v err=%v", rem, err)
	}
}

func TestAutoRoundSummaryNativeEndToEndAndCompactionSync(t *testing.T) {
	wsDir := t.TempDir()
	cfg := testNativeConfig("anthropic", "claude-sonnet-4-5")
	cfg.AgentSecrets = map[string]string{"anthropic": "sk-test"}

	m := NewWorkspaceManager(ManagerOptions{
		Root:        wsDir,
		Config:      cfg,
		InboxPath:   filepath.Join(wsDir, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	t.Cleanup(m.Close)

	prov := &dedupCaptureProvider{}
	p := m.ActiveWorkspace().ActivePane()
	p.Agent.SetProviderFactory(func(string, config.LLMProviderConfig, string, string) (llm.Provider, error) {
		return prov, nil
	})

	e, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	pol := group.DefaultPolicy()
	pol.AutoRoundSummary = true
	pol.RoundSummaryKeepRawRounds = 1
	g, err := e.Store().CreateGroup("native-sum", "Rolling summary lifecycle", m.ActiveWorkspace().ID, pol)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{
		Group:  g.ID,
		Pane:   p.UID,
		Alias:  "dodo",
		Source: group.SourceAttached,
	}); err != nil {
		t.Fatal(err)
	}

	// Round 1 settles -> AutoRoundSummary stores extractive L1 summary automatically.
	p1, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@dodo verify auth cache"})
	if err != nil || len(p1.Dispatches) != 1 {
		t.Fatalf("p1 failed: %+v err=%v", p1, err)
	}
	if d1 := waitDispatchTerminal(t, e, p1.Dispatches[0].ID); d1.Status != group.DispatchReplied {
		t.Fatalf("d1 status=%q err=%q", d1.Status, d1.ErrorText)
	}
	waitPaneIdle(t, p.Agent)
	sum1 := waitRoundSummary(t, e.Store(), g.ID, p1.Message.RoundSeq)
	if sum1.Source != "auto" || !strings.Contains(sum1.SummaryText, "verify auth cache") {
		t.Fatalf("unexpected auto round 1 summary: %+v", sum1)
	}

	// Round 2 (KeepRawRounds=1): Round 1 is strictly older than raw round 2 -> injected in Round 2 prompt.
	p2, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@dodo start phase 2"})
	if err != nil {
		t.Fatal(err)
	}
	if d2 := waitDispatchTerminal(t, e, p2.Dispatches[0].ID); d2.Status != group.DispatchReplied {
		t.Fatalf("d2 status=%q err=%q", d2.Status, d2.ErrorText)
	}
	waitPaneIdle(t, p.Agent)
	_ = waitRoundSummary(t, e.Store(), g.ID, p2.Message.RoundSeq)

	// Round 3: warm session sees deduplicated prior round summaries.
	p3, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@dodo phase 3 warm"})
	if err != nil {
		t.Fatal(err)
	}
	if d3 := waitDispatchTerminal(t, e, p3.Dispatches[0].ID); d3.Status != group.DispatchReplied {
		t.Fatalf("d3 status=%q err=%q", d3.Status, d3.ErrorText)
	}
	waitPaneIdle(t, p.Agent)

	// Wait briefly for Round 3 summary before Round 4 so Round 4 has stable summaries.
	_ = waitRoundSummary(t, e.Store(), g.ID, p3.Message.RoundSeq)

	// Trigger FullCompaction on the live session -> clears digest -> Round 4 re-injects full <group_round_summaries>.
	p.Agent.handleBackendEvent(AgentBackendEvent{
		Kind:           "compacted",
		FullCompaction: true,
		Text:           "Stage 2 full compact",
	})
	p4, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@dodo phase 4 after compact"})
	if err != nil {
		t.Fatal(err)
	}
	if d4 := waitDispatchTerminal(t, e, p4.Dispatches[0].ID); d4.Status != group.DispatchReplied {
		t.Fatalf("d4 status=%q err=%q", d4.Status, d4.ErrorText)
	}
	waitPaneIdle(t, p.Agent)

	reqs := prov.snapshotReqs()
	if len(reqs) < 4 {
		t.Fatalf("expected >=4 LLM requests, got %d", len(reqs))
	}
	reqPrompt := func(r llm.StreamRequest) string {
		var sb strings.Builder
		for _, m := range r.Messages {
			for _, pt := range m.Parts {
				sb.WriteString(pt.Text)
			}
		}
		return sb.String()
	}
	prompt2 := reqPrompt(reqs[1])
	prompt4 := reqPrompt(reqs[len(reqs)-1])
	if !strings.Contains(prompt2, "<group_round_summaries>") || !strings.Contains(prompt2, `round="#1"`) {
		t.Fatalf("expected Round 1 summary in Round 2 prompt:\n%s", prompt2)
	}
	if !strings.Contains(prompt4, "<group_round_summaries>") {
		t.Fatalf("expected full <group_round_summaries> re-injected after FullCompaction:\n%s", prompt4)
	}
}

func TestInterleavedRoundSummaryCutoffInjection(t *testing.T) {
	m, e, g := groupFixture(t)
	pol := g.Policy
	pol.AutoRoundSummary = true
	pol.RoundSummaryKeepRawRounds = 2
	var err error
	g, err = e.Store().UpdateGroupPolicy(g.ID, pol)
	if err != nil {
		t.Fatal(err)
	}

	// Create 8 sequential rounds (#1..#8) and store a summary for each.
	roots := make([]group.Message, 0, 8)
	for i := 1; i <= 8; i++ {
		res, err := e.PostMessage(group.PostInput{
			GroupRef:   g.ID,
			SenderType: group.SenderHuman,
			Body:       fmt.Sprintf("topic round %d", i),
		})
		if err != nil {
			t.Fatal(err)
		}
		roots = append(roots, res.Message)
		if err := e.Store().UpsertRoundSummary(g.ID, group.StoredRoundSummary{
			RoundSeq:    res.Message.RoundSeq,
			Source:      "auto",
			SummaryText: fmt.Sprintf("INTERLEAVED_SUMMARY_R%d", i),
			SourceCode:  res.Message.Code,
		}); err != nil {
			t.Fatal(err)
		}
	}

	// Follow-up message targeting Round #4 while Rounds #5..#8 already exist.
	followup, err := e.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		ReplyToRef: roots[3].Code,
		Body:       "@alice follow up on round 4",
	})
	if err != nil || len(followup.Dispatches) != 1 {
		t.Fatalf("followup post failed: %+v err=%v", followup, err)
	}
	if followup.Message.RoundSeq != roots[3].RoundSeq {
		t.Fatalf("expected followup RoundSeq=%d (round 4), got %d", roots[3].RoundSeq, followup.Message.RoundSeq)
	}

	cutoff, err := e.Store().RoundSummaryCutoff(g.ID, followup.Message.RoundSeq, pol.RoundSummaryKeepRawRounds)
	if err != nil || cutoff != roots[2].RoundSeq {
		t.Fatalf("expected RoundSummaryCutoff=%d (round 3), got %d err=%v", roots[2].RoundSeq, cutoff, err)
	}

	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	var alice group.Member
	for _, mem := range members {
		if mem.Alias == "alice" {
			alice = mem
		}
	}

	env := m.Groups().state.dispatcher.buildContextEnvelopeDetailed(g, members, alice, followup.Message, followup.Dispatches[0], false, false)
	if !strings.Contains(env.envelope, "<group_round_summaries>") {
		t.Fatalf("expected <group_round_summaries> in interleaved followup envelope:\n%s", env.envelope)
	}
	if !strings.Contains(env.envelope, "INTERLEAVED_SUMMARY_R1") || !strings.Contains(env.envelope, "INTERLEAVED_SUMMARY_R2") {
		t.Fatalf("expected summaries for Rounds #1 and #2:\n%s", env.envelope)
	}
	for _, omit := range []int{3, 4, 5, 6, 7, 8} {
		marker := fmt.Sprintf("INTERLEAVED_SUMMARY_R%d", omit)
		if strings.Contains(env.envelope, marker) {
			t.Fatalf("expected Round #%d summary (%s) omitted from Round #4 followup envelope:\n%s", omit, marker, env.envelope)
		}
	}
}

func TestGroupPolicyRPCAutoRoundSummary(t *testing.T) {
	m, e, g := groupFixture(t)
	if g.Policy.AutoRoundSummary || g.Policy.RoundSummaryKeepRawRounds != 2 {
		t.Fatalf("unexpected initial policy defaults: %+v", g.Policy)
	}

	// Update via group.policy RPC PolicyPatch with clamping > 20 -> 20.
	auto := true
	keepHigh := 42
	resp, err := m.Groups().muxGroup(t.Context(), group.Request{
		Op:    "group.policy",
		Group: g.ID,
		PolicyPatch: &group.PolicyPatch{
			AutoRoundSummary:          &auto,
			RoundSummaryKeepRawRounds: &keepHigh,
		},
	})
	if err != nil || !resp.OK || resp.Group == nil {
		t.Fatalf("group.policy RPC failed: %+v err=%v", resp, err)
	}
	if !resp.Group.Policy.AutoRoundSummary || resp.Group.Policy.RoundSummaryKeepRawRounds != 20 {
		t.Fatalf("unexpected updated policy: %+v", resp.Group.Policy)
	}

	// Clamping <= 0 -> 2 via group.policy RPC.
	keepZero := 0
	resp2, err := m.Groups().muxGroup(t.Context(), group.Request{
		Op:    "group.policy",
		Group: g.ID,
		PolicyPatch: &group.PolicyPatch{
			RoundSummaryKeepRawRounds: &keepZero,
		},
	})
	if err != nil || resp2.Group == nil {
		t.Fatalf("group.policy zero clamp failed: %+v err=%v", resp2, err)
	}
	if !resp2.Group.Policy.AutoRoundSummary || resp2.Group.Policy.RoundSummaryKeepRawRounds != 2 {
		t.Fatalf("expected AutoRoundSummary preserved and RoundSummaryKeepRawRounds=2, got %+v", resp2.Group.Policy)
	}

	stored, err := e.Store().GetGroup(g.ID)
	if err != nil || !stored.Policy.AutoRoundSummary || stored.Policy.RoundSummaryKeepRawRounds != 2 {
		t.Fatalf("unexpected persisted policy: %+v err=%v", stored.Policy, err)
	}
}
