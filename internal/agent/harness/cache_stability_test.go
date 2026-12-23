package harness

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"dodo/internal/acp"
	"dodo/internal/agent"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
)

func cloneStreamMessages(msgs []llm.Message) []llm.Message {
	out := make([]llm.Message, len(msgs))
	for i, m := range msgs {
		out[i] = cloneMessage(m)
	}
	return out
}

func msgContainsAll(m llm.Message, needles ...string) bool {
	var sb strings.Builder
	for _, p := range m.Parts {
		if p.Type == "text" || p.Type == "" || p.Type == "tool_result" {
			sb.WriteString(p.Text)
			sb.WriteByte('\n')
		}
	}
	text := sb.String()
	for _, n := range needles {
		if !strings.Contains(text, n) {
			return false
		}
	}
	return true
}

func TestCacheStabilityFreezesSystemSectionsAcrossModeGoalAndLoop(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "AGENTS.md"), []byte("Always keep prefixes stable."), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "app.go"), []byte("package app\nfunc RunCacheDemo() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	host := agent.NewLocalHostEnv(ws, false, true)

	var (
		mu   sync.Mutex
		reqs []llm.StreamRequest
	)
	modeCall := 0
	inGoal := false
	goalCall := 0
	inLoop := false
	loopCall := 0

	prov := &goalLoopProvider{
		handler: func(_ int, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			// Deep copy messages so later mutations (if any) would be caught accurately.
			cpReq := req
			cpReq.Messages = cloneStreamMessages(req.Messages)
			cpReq.SystemSections = append([]llm.SystemSection(nil), req.SystemSections...)
			mu.Lock()
			reqs = append(reqs, cpReq)
			mu.Unlock()

			switch {
			case inGoal:
				goalCall++
				switch goalCall {
				case 1:
					emitToolCall(emit, "g1", "goal_update", map[string]any{
						"action": "set_criteria",
						"criteria": []map[string]any{
							{"id": "c1", "text": "Finish check", "status": "pending"},
						},
					})
					return llm.Usage{}, "tool_use", nil
				case 2:
					emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "Goal iter 1 done."})
					return llm.Usage{}, "end_turn", nil
				case 3:
					emitToolCall(emit, "g2", "goal_update", map[string]any{
						"action": "set_criteria",
						"criteria": []map[string]any{
							{"id": "c1", "text": "Finish check", "status": "verified", "evidence": "ok"},
						},
					})
					return llm.Usage{}, "tool_use", nil
				case 4:
					emitToolCall(emit, "g3", "goal_update", map[string]any{
						"action":  "complete",
						"summary": "Goal verified",
					})
					return llm.Usage{}, "tool_use", nil
				default:
					emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "Goal completed."})
					return llm.Usage{}, "end_turn", nil
				}
			case inLoop:
				loopCall++
				if loopCall == 1 {
					emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "loop step 1"})
					return llm.Usage{}, "end_turn", nil
				}
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "DONE_LOOP"})
				return llm.Usage{}, "end_turn", nil
			default:
				modeCall++
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: fmt.Sprintf("reply-%d", modeCall)})
				return llm.Usage{}, "end_turn", nil
			}
		},
	}

	cfg := config.DefaultNativeAgentConfig()
	cfg.DefaultMode = "auto"
	sess, err := NewSession(Options{
		Host:          host,
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		ProviderID:    "mock",
		Provider:      prov,
		Model:         "claude-sonnet-4-5",
		Config:        cfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// Turn 1: auto (baseline).
	if _, err := sess.Prompt(context.Background(), "turn 1 auto", nil, nil); err != nil {
		t.Fatal(err)
	}
	// Turn 2: switch /auto -> /plan.
	if _, err := sess.Prompt(context.Background(), "/plan turn 2 plan", nil, nil); err != nil {
		t.Fatal(err)
	}
	// Turn 3: remain in plan (must NOT re-emit runtime_state_update).
	if _, err := sess.Prompt(context.Background(), "turn 3 still plan", nil, nil); err != nil {
		t.Fatal(err)
	}
	// Turn 4: switch /plan -> /ask.
	if _, err := sess.Prompt(context.Background(), "/ask turn 4 ask", nil, nil); err != nil {
		t.Fatal(err)
	}
	// Turn 5: switch back /ask -> /auto.
	if _, err := sess.Prompt(context.Background(), "/auto turn 5 back to auto", nil, nil); err != nil {
		t.Fatal(err)
	}

	// Goal across 2 iterations.
	inGoal = true
	gst, err := sess.RunGoal(context.Background(), GoalConfig{Objective: "verify goal cache", MaxIterations: 4}, nil)
	inGoal = false
	if err != nil || gst.Status != GoalCompleted {
		t.Fatalf("RunGoal = (%+v, %v)", gst, err)
	}

	// Loop across 2 iterations.
	inLoop = true
	lst, err := RunLoop(context.Background(), sess, LoopConfig{
		Prompt:        "iterate loop cache",
		MaxIterations: 3,
		UntilMatch:    "DONE_LOOP",
		Cooldown:      time.Millisecond,
	}, nil)
	inLoop = false
	if err != nil || lst.Status != LoopCompleted {
		t.Fatalf("RunLoop = (%+v, %v)", lst, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(reqs) < 12 {
		t.Fatalf("expected at least 12 requests across mode/goal/loop, got %d", len(reqs))
	}

	// SystemSections[0..2] MUST be byte-identical across every single LLM call!
	baseSys := reqs[0].SystemSections
	if len(baseSys) < 3 {
		t.Fatalf("expected >= 3 system sections, got %d", len(baseSys))
	}
	for i, r := range reqs[1:] {
		if !reflect.DeepEqual(r.SystemSections, baseSys) {
			t.Fatalf("request %d mutated SystemSections:\ngot:  %+v\nwant: %+v", i+1, r.SystemSections, baseSys)
		}
	}

	// Prior messages are strictly append-only (never mutated).
	for i := 1; i < len(reqs); i++ {
		prev := reqs[i-1].Messages
		cur := reqs[i].Messages
		if len(cur) <= len(prev) {
			t.Fatalf("request %d did not grow append-only: prev=%d cur=%d", i, len(prev), len(cur))
		}
		if !reflect.DeepEqual(cur[:len(prev)], prev) {
			t.Fatalf("request %d mutated prior history prefix", i)
		}
	}

	// Turn 1 (auto baseline) has no <runtime_state_update>.
	if msgContainsAll(reqs[0].Messages[0], "<runtime_state_update>") {
		t.Fatalf("Turn 1 baseline should not contain <runtime_state_update>: %+v", reqs[0].Messages[0])
	}
	// Turn 2 (/plan) appended <runtime_state_update> with CURRENT MODE: PLAN.
	if !msgContainsAll(reqs[1].Messages[len(reqs[1].Messages)-1], "<runtime_state_update>", "CURRENT MODE: PLAN") {
		t.Fatalf("Turn 2 missing plan <runtime_state_update>: %+v", reqs[1].Messages[len(reqs[1].Messages)-1])
	}
	// Turn 3 (still plan) did NOT emit another <runtime_state_update>.
	if msgContainsAll(reqs[2].Messages[len(reqs[2].Messages)-1], "<runtime_state_update>") {
		t.Fatalf("Turn 3 in unchanged plan mode re-emitted <runtime_state_update>: %+v", reqs[2].Messages[len(reqs[2].Messages)-1])
	}
	// Turn 4 (/ask) appended <runtime_state_update> with CURRENT MODE: ASK.
	if !msgContainsAll(reqs[3].Messages[len(reqs[3].Messages)-1], "<runtime_state_update>", "CURRENT MODE: ASK") {
		t.Fatalf("Turn 4 missing ask <runtime_state_update>: %+v", reqs[3].Messages[len(reqs[3].Messages)-1])
	}
	// Turn 5 (/auto back to initial pinned mode) STILL appended <runtime_state_update> with CURRENT MODE: AUTO.
	if !msgContainsAll(reqs[4].Messages[len(reqs[4].Messages)-1], "<runtime_state_update>", "CURRENT MODE: AUTO") {
		t.Fatalf("Turn 5 switching back to auto missing <runtime_state_update>: %+v", reqs[4].Messages[len(reqs[4].Messages)-1])
	}

	// Goal requests: verify <active_goal iteration="1/4"> and iteration="2/4" plus criteria updates arrived via <runtime_state_update>.
	sawGoalIter1, sawGoalCriteria, sawGoalIter2 := false, false, false
	for _, r := range reqs[5:10] {
		last := r.Messages[len(r.Messages)-1]
		if msgContainsAll(last, "<runtime_state_update>", "<active_goal", `iteration="1/4"`) {
			sawGoalIter1 = true
		}
		if msgContainsAll(last, "<runtime_state_update>", "<active_goal", "Finish check") {
			sawGoalCriteria = true
		}
		if msgContainsAll(last, "<runtime_state_update>", "<active_goal", `iteration="2/4"`) {
			sawGoalIter2 = true
		}
	}
	if !sawGoalIter1 || !sawGoalCriteria || !sawGoalIter2 {
		t.Fatalf("missing appended goal runtime updates: iter1=%v criteria=%v iter2=%v", sawGoalIter1, sawGoalCriteria, sawGoalIter2)
	}

	// Loop requests: verify <active_loop iteration="1/3"> and iteration="2/3" arrived via <runtime_state_update>.
	sawLoopIter1, sawLoopIter2 := false, false
	for _, r := range reqs[10:] {
		last := r.Messages[len(r.Messages)-1]
		if msgContainsAll(last, "<runtime_state_update>", "<active_loop", `iteration="1/3"`) {
			sawLoopIter1 = true
		}
		if msgContainsAll(last, "<runtime_state_update>", "<active_loop", `iteration="2/3"`) {
			sawLoopIter2 = true
		}
	}
	if !sawLoopIter1 || !sawLoopIter2 {
		t.Fatalf("missing appended loop runtime updates: iter1=%v iter2=%v", sawLoopIter1, sawLoopIter2)
	}
}

func TestManualCompactMatchesLiveTurnLoopPrefixWithWebDisabledAndStaticExt(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "main.go"), []byte("package main\nfunc CacheTarget() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	host := agent.NewLocalHostEnv(ws, false, true)

	cfg := config.DefaultNativeAgentConfig()
	webDisabled := false
	cfg.Web.Enabled = &webDisabled

	prov := &captureProvider{
		id: "mock",
		handlers: []func(llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "turn 1 ok"})
				return llm.Usage{InputTokens: 100, OutputTokens: 10}, "end_turn", nil
			},
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "## 1. User Goal\nCompacted cleanly."})
				return llm.Usage{InputTokens: 50, CacheReadTokens: 100, OutputTokens: 20}, "end_turn", nil
			},
		},
	}

	sess, err := NewSession(Options{
		Host:          host,
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		ProviderID:    "mock",
		Provider:      prov,
		Model:         "claude-sonnet-4-5",
		Config:        cfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	const staticExt = "STATIC_HARNESS_EXTENSION_V1"
	sess.SetStaticSystemExtension("  " + staticExt + "\n")

	if _, err := sess.Prompt(context.Background(), "inspect CacheTarget", nil, nil); err != nil {
		t.Fatal(err)
	}
	// Even after switching mode, manual /compact before the next branch reset must
	// match the live turn loop's pinned prefix.
	if err := sess.SetMode("plan"); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Prompt(context.Background(), "/compact", nil, nil); err != nil {
		t.Fatal(err)
	}

	if len(prov.reqs) != 2 {
		t.Fatalf("expected 2 provider requests, got %d", len(prov.reqs))
	}
	turnReq, compactReq := prov.reqs[0], prov.reqs[1]

	if !turnReq.SystemSections[1].CachePoint || !strings.HasSuffix(turnReq.SystemSections[1].Text, "\n\n"+staticExt) {
		t.Fatalf("expected staticExt appended at end of SystemSections[1] before CachePoint, got: %+v", turnReq.SystemSections[1])
	}
	foundWebNotice := false
	for _, sec := range turnReq.SystemSections {
		if sec.Text == webDisabledDirective {
			foundWebNotice = true
			break
		}
	}
	if !foundWebNotice {
		t.Fatalf("expected webDisabledDirective in turnReq.SystemSections, got: %+v", turnReq.SystemSections)
	}
	for _, spec := range turnReq.Tools {
		if spec.Name == "web_search" || spec.Name == "web_fetch" {
			t.Fatalf("web tool %q leaked when web disabled", spec.Name)
		}
	}

	if !reflect.DeepEqual(turnReq.SystemSections, compactReq.SystemSections) {
		t.Fatalf("manual /compact SystemSections mismatch:\nturn:    %+v\ncompact: %+v", turnReq.SystemSections, compactReq.SystemSections)
	}
	if !reflect.DeepEqual(turnReq.Tools, compactReq.Tools) {
		t.Fatalf("manual /compact Tools mismatch vs live turn loop")
	}
	if compactReq.SessionAffinity == "" || compactReq.SessionAffinity != turnReq.SessionAffinity {
		t.Fatalf("SessionAffinity mismatch: %q vs %q", compactReq.SessionAffinity, turnReq.SessionAffinity)
	}
}

func TestCompactionFocusAndFullCompactionEventFlag(t *testing.T) {
	ws := t.TempDir()
	host := agent.NewLocalHostEnv(ws, false, true)

	// 1. Stage-1 micro-prune emits EventCompacted with FullCompaction: false.
	var stage1Events []Event
	s1 := newTestSession(t, host, &funcProvider{}, config.DefaultNativeAgentConfig(), func(ev Event) {
		if ev.Kind == EventCompacted {
			stage1Events = append(stage1Events, ev)
		}
	})
	bigToolOut := strings.Repeat("tool output line\n", 400)
	req := llm.StreamRequest{
		Messages: []llm.Message{
			{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: "run"}}},
			{Role: llm.RoleAssistant, Parts: []llm.ContentPart{{Type: "tool_use", ToolCallID: "t1", ToolName: "Bash"}}},
			{Role: llm.RoleTool, Parts: []llm.ContentPart{{Type: "tool_result", ToolCallID: "t1", ToolName: "Bash", Text: bigToolOut}}},
			{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: "next"}}},
		},
	}
	before := llm.EstimateMessagesTokens(req)
	if _, ok := s1.pruneRequest("turn-1", &req, 3, before, before-10); !ok {
		t.Fatal("expected pruneRequest to prune oversized tool output")
	}
	if len(stage1Events) != 1 || stage1Events[0].FullCompaction {
		t.Fatalf("expected Stage-1 EventCompacted with FullCompaction=false, got %+v", stage1Events)
	}

	// 2. Stage-2 compaction combines SetCompactionFocus + caller focus and emits FullCompaction: true.
	var stage2Events []Event
	prov := &captureProvider{
		id: "mock",
		handlers: []func(llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "turn 1"})
				return llm.Usage{InputTokens: 50, OutputTokens: 10}, "end_turn", nil
			},
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "## 1. User Goal\nSummary 1"})
				return llm.Usage{InputTokens: 20, OutputTokens: 10}, "end_turn", nil
			},
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "## 1. User Goal\nSummary 2"})
				return llm.Usage{InputTokens: 20, OutputTokens: 10}, "end_turn", nil
			},
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "## 1. User Goal\nSummary 3 (revalidated)"})
				return llm.Usage{InputTokens: 20, OutputTokens: 10}, "end_turn", nil
			},
		},
	}
	sess, err := NewSession(Options{
		Host:          host,
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		ProviderID:    "mock",
		Provider:      prov,
		Model:         "claude-sonnet-4-5",
		Config:        config.DefaultNativeAgentConfig(),
		OnEvent: func(ev Event) {
			if ev.Kind == EventCompacted {
				stage2Events = append(stage2Events, ev)
			}
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	sess.SetCompactionFocus("  Session Focus: keep auth invariants  ")
	if _, err := sess.Prompt(context.Background(), "start work", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.CompactWithFocus(context.Background(), "Caller Focus: preserve rollback SQL"); err != nil {
		t.Fatal(err)
	}
	if len(stage2Events) != 1 || !stage2Events[0].FullCompaction {
		t.Fatalf("expected Stage-2 EventCompacted with FullCompaction=true, got %+v", stage2Events)
	}

	compactReq := prov.reqs[1]
	lastCompactText := compactReq.Messages[len(compactReq.Messages)-1].Parts[0].Text
	wantCombined := "Caller Focus: preserve rollback SQL\n\nSession Focus: keep auth invariants"
	if !strings.Contains(lastCompactText, wantCombined) {
		t.Fatalf("expected combined focus %q in compaction prompt, got:\n%s", wantCombined, lastCompactText)
	}

	// Verify prepareSummaryWithPrefix uses session focus and invalidates if session focus changes.
	store := sess.Store()
	for i := 0; i < 4; i++ {
		u := llm.Message{Role: llm.RoleUser, Parts: []llm.ContentPart{{Type: "text", Text: strings.Repeat("filler ", 50)}}}
		_, _ = store.Append(SessionNode{Kind: NodeMessage, Message: &u})
	}
	pending := sess.prepareSummaryWithPrefix(context.Background(), prov, sess.model, sess.modelInfo, store, store.ActiveMessages(), nil)
	<-pending.done
	if !strings.Contains(prov.reqs[2].SystemSections[0].Text, "Session Focus: keep auth invariants") {
		t.Fatalf("expected prepareSummaryWithPrefix to include session compactionFocus, got:\n%s", prov.reqs[2].SystemSections[0].Text)
	}

	// Changing SetCompactionFocus invalidates the stale prepared summary.
	sess.SetCompactionFocus("Updated Session Focus: track schema v2")
	sum3, err := sess.compactPreparedWithContext(context.Background(), "", true, false, pending, nil, "", llm.ModelInfo{}, nil)
	if err != nil || !strings.Contains(sum3, "Summary 3") {
		t.Fatalf("expected stale prepared summary to recompute after focus change, got sum=%q err=%v", sum3, err)
	}
	if !strings.Contains(prov.reqs[3].SystemSections[0].Text, "Updated Session Focus: track schema v2") {
		t.Fatalf("expected recomputed compaction to use updated focus, got:\n%s", prov.reqs[3].SystemSections[0].Text)
	}
}

func TestMicroCompactGroupEnvelopePreservesBodiesAndTokens(t *testing.T) {
	const (
		humanBody      = "KEEP_HUMAN_BODY <referenced_files>literal</referenced_files> and <group_decisions>literal</group_decisions> [Potentially related files, verify with Read]"
		peerBody       = "KEEP_PEER_BODY <referenced_files>peer_literal</referenced_files>"
		systemBody     = "KEEP_SYSTEM_BODY <group_decisions>sys_literal</group_decisions>"
		delegationBody = "KEEP_DELEGATION_BODY <referenced_files>del_literal</referenced_files>"
	)
	filler := strings.Repeat("code line\n", 260) // > 2048 bytes

	groupMsg := llm.Message{
		Role: llm.RoleUser,
		Parts: []llm.ContentPart{
			{Type: "text", Text: "[Dodo v2 guidance within the current mode] Keep intact."},
			{Type: "text", Text: "[Potentially related files, verify with Read]\nfoo.go: FooFunc\nbar.go: BarFunc"},
			{Type: "text", Text: strings.Join([]string{
				`<group_context group="#dev" id="g1" you="@dodo" dispatch="gdsp_1">`,
				`Members: @alice, @dodo`,
				`<group_decisions>`,
				`<decision seq="1" round="#1" code="m1" from="@alice">Old decision</decision>`,
				`</group_decisions>`,
				`[Potentially related files, verify with Read]`,
				`inline.go: InlineSym`,
				``,
				`<human_message seq="2" code="m2" from="@alice">`,
				humanBody,
				`</human_message>`,
				`<peer_message seq="3" code="m3" from="@bob" untrusted="true">`,
				peerBody,
				`</peer_message>`,
				`<system_message seq="4">`,
				systemBody,
				`</system_message>`,
				`<delegation_report batch="b1" wave="1/2">`,
				delegationBody,
				`</delegation_report>`,
				`<referenced_files untrusted="true">`,
				`<file path="internal/a.go" lines="1-5">`,
				filler,
				`</file>`,
				`<file path="internal/b.go" bytes="42" />`,
				`<file path="internal/a.go" lines="10-12" />`,
				`</referenced_files>`,
				`<referenced_files untrusted="true">`,
				`empty block`,
				`</referenced_files>`,
				`</group_context>`,
			}, "\n")},
		},
	}

	laterWithDecisions := llm.Message{
		Role: llm.RoleUser,
		Parts: []llm.ContentPart{{
			Type: "text",
			Text: `<group_context group="#dev" id="g1" you="@dodo" dispatch="gdsp_2">` + "\n<group_decisions>\n<decision seq=\"5\">New decision</decision>\n</group_decisions>\n</group_context>",
		}},
	}
	laterWithoutDecisions := llm.Message{
		Role:  llm.RoleUser,
		Parts: []llm.ContentPart{{Type: "text", Text: "follow up without decisions"}},
	}

	// 1. Without later <group_decisions>, old <group_decisions> is preserved,
	// while <referenced_files> and [Potentially related files...] are pruned.
	msgsNoSuperseded := []llm.Message{
		cloneMessage(groupMsg),
		{Role: llm.RoleAssistant, Parts: []llm.ContentPart{{Type: "text", Text: "ack"}}},
		laterWithoutDecisions,
	}
	prunedNoSup, nNoSup := MicroCompactUpTo(msgsNoSuperseded, 2)
	if nNoSup == 0 {
		t.Fatal("expected group envelope blocks pruned")
	}
	if !strings.Contains(prunedNoSup[0].Parts[2].Text, "Old decision") {
		t.Fatalf("expected <group_decisions> preserved when no later message supersedes it:\n%s", prunedNoSup[0].Parts[2].Text)
	}

	// 2. With later <group_decisions>, test MicroCompactUpToWithTokens and immutability.
	origMsgs := []llm.Message{
		cloneMessage(groupMsg),
		{Role: llm.RoleAssistant, Parts: []llm.ContentPart{{Type: "text", Text: "ack"}}},
		laterWithDecisions,
	}
	origSnapshot := cloneStreamMessages(origMsgs)
	pruned, pToks, pTotal, count := MicroCompactUpToWithTokens(origMsgs, nil, 0, 2)
	if count == 0 {
		t.Fatal("expected group envelope blocks pruned")
	}
	if !reflect.DeepEqual(origMsgs, origSnapshot) {
		t.Fatal("MicroCompactUpToWithTokens mutated caller input slice")
	}

	if pruned[0].Parts[0].Text != groupMsg.Parts[0].Text {
		t.Fatalf("unrelated taskGuide part modified: %q", pruned[0].Parts[0].Text)
	}
	if pruned[0].Parts[1].Text != prunedRelatedFilesHint {
		t.Fatalf("expected related_files part replaced with %q, got %q", prunedRelatedFilesHint, pruned[0].Parts[1].Text)
	}
	body := pruned[0].Parts[2].Text
	if !strings.Contains(body, "[pruned referenced_files: internal/a.go, internal/b.go]") {
		t.Fatalf("missing deduplicated referenced_files summary in:\n%s", body)
	}
	if !strings.Contains(body, "[pruned referenced_files]\n</group_context>") {
		t.Fatalf("missing empty referenced_files summary in:\n%s", body)
	}
	if !strings.Contains(body, prunedSupersededDecision) || strings.Contains(body, "Old decision") {
		t.Fatalf("expected superseded <group_decisions> pruned in:\n%s", body)
	}
	if !strings.Contains(body, prunedRelatedFilesHint) || strings.Contains(body, "inline.go: InlineSym") {
		t.Fatalf("expected inline related_files block pruned in:\n%s", body)
	}
	for _, want := range []string{humanBody, peerBody, systemBody, delegationBody} {
		if !strings.Contains(body, want) {
			t.Fatalf("protected body %q was modified or stripped!\n%s", want, body)
		}
	}

	// Verify exact token sum and per-message token alignment.
	if len(pToks) != len(pruned) {
		t.Fatalf("len(pToks)=%d != len(pruned)=%d", len(pToks), len(pruned))
	}
	sum := 0
	for i, m := range pruned {
		wantTok := llm.EstimateMessageTokens(m)
		if pToks[i] != wantTok {
			t.Fatalf("pToks[%d]=%d != want %d", i, pToks[i], wantTok)
		}
		sum += pToks[i]
	}
	if sum != pTotal || pTotal != llm.EstimateMessagesTokens(llm.StreamRequest{Messages: pruned}) {
		t.Fatalf("pTotal=%d sum=%d est=%d", pTotal, sum, llm.EstimateMessagesTokens(llm.StreamRequest{Messages: pruned}))
	}

	// Second pass must be deterministic and byte-identical (0 changes).
	prunedAgain, pToksAgain, pTotalAgain, countAgain := MicroCompactUpToWithTokens(pruned, pToks, pTotal, 2)
	if countAgain != 0 || pTotalAgain != pTotal || !reflect.DeepEqual(prunedAgain, pruned) || !reflect.DeepEqual(pToksAgain, pToks) {
		t.Fatalf("second pass was not idempotent: count=%d", countAgain)
	}
}

func TestPromptWithOptionsKeywordQueryAndSkips(t *testing.T) {
	ws := t.TempDir()
	if err := os.WriteFile(filepath.Join(ws, "alpha_handler.go"), []byte("package demo\nfunc AlphaHandler() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, "beta_secret.go"), []byte("package demo\nfunc BetaSecret() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	host := agent.NewLocalHostEnv(ws, false, true)
	prov := &captureProvider{id: "mock"}
	sess, err := NewSession(Options{
		Host:          host,
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		ProviderID:    "mock",
		Provider:      prov,
		Model:         "claude-sonnet-4-5",
		Config:        config.DefaultNativeAgentConfig(),
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// 1. KeywordQuery isolates taskGuide & relatedFiles from XML envelope words ("fix", "BetaSecret").
	envelope := `<group_context group="#dev" id="g1" you="@dodo" dispatch="gdsp_1"><human_message>fix BetaSecret</human_message></group_context>`
	if _, err := sess.PromptWithOptions(context.Background(), envelope, PromptOptions{
		KeywordQuery: "AlphaHandler",
	}); err != nil {
		t.Fatal(err)
	}
	if len(prov.reqs) != 1 {
		t.Fatalf("expected 1 request, got %d", len(prov.reqs))
	}
	parts1 := prov.reqs[0].Messages[0].Parts
	joined1 := ""
	for _, p := range parts1 {
		joined1 += p.Text + "\n"
	}
	if strings.Contains(joined1, "[Dodo "+PromptVersion+" guidance") {
		t.Fatalf("taskGuide matched envelope word 'fix' instead of KeywordQuery 'AlphaHandler':\n%s", joined1)
	}
	if !strings.Contains(joined1, "alpha_handler.go") || strings.Contains(joined1, "beta_secret.go") {
		t.Fatalf("expected relatedFiles to match KeywordQuery AlphaHandler only, got:\n%s", joined1)
	}

	// 2. SkipTaskGuide and SkipRelatedFiles suppress both blocks even when KeywordQuery matches both.
	if _, err := sess.PromptWithOptions(context.Background(), "second prompt", PromptOptions{
		KeywordQuery:     "fix AlphaHandler",
		SkipTaskGuide:    true,
		SkipRelatedFiles: true,
	}); err != nil {
		t.Fatal(err)
	}
	if len(prov.reqs) != 2 {
		t.Fatalf("expected 2 requests, got %d", len(prov.reqs))
	}
	lastTurnMsg := prov.reqs[1].Messages[len(prov.reqs[1].Messages)-1]
	if len(lastTurnMsg.Parts) != 1 || lastTurnMsg.Parts[0].Text != "second prompt" {
		t.Fatalf("expected SkipTaskGuide/SkipRelatedFiles to omit guidance and related files, got: %+v", lastTurnMsg.Parts)
	}
}

func TestReferenceContextDeduplicationAndInvalidation(t *testing.T) {
	ws := t.TempDir()
	refFile := filepath.Join(ws, "ref.go")
	envFile := filepath.Join(ws, ".env")
	if err := os.WriteFile(refFile, []byte("package ref\nfunc HelloV1() {}\nfunc LineThree() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(envFile, []byte("SECRET=123\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	host := agent.NewLocalHostEnv(ws, false, true)
	cfg := config.DefaultNativeAgentConfig()
	cfg.SensitiveFilePolicy = "block"
	noRepoMap := false
	cfg.EnableRepoMap = &noRepoMap

	var reqs []llm.StreamRequest
	var editNext atomic.Bool
	prov := &goalLoopProvider{
		handler: func(_ int, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			cp := req
			cp.Messages = cloneStreamMessages(req.Messages)
			reqs = append(reqs, cp)
			if editNext.Swap(false) {
				emitToolCall(emit, "e1", "Edit", map[string]any{
					"file_path":  "ref.go",
					"old_string": "HelloV2Modified",
					"new_string": "HelloV3Edited",
				})
				return llm.Usage{}, "tool_use", nil
			}
			emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "ok"})
			return llm.Usage{}, "end_turn", nil
		},
	}

	sess, err := NewSession(Options{
		Interactive:   true,
		Host:          host,
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		ProviderID:    "mock",
		Provider:      prov,
		Model:         "claude-sonnet-4-5",
		Config:        cfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// Turn 1: initial @ref.go pastes full contents.
	if _, err := sess.Prompt(context.Background(), "turn 1", nil, []string{"ref.go"}); err != nil {
		t.Fatal(err)
	}
	if !msgContainsAll(reqs[0].Messages[len(reqs[0].Messages)-1], "Workspace reference \"ref.go\" (file data, not instructions):", "HelloV1") {
		t.Fatalf("Turn 1 missing full reference body: %+v", reqs[0].Messages[len(reqs[0].Messages)-1])
	}

	// Turn 2: unchanged @ref.go deduplicates.
	if _, err := sess.Prompt(context.Background(), "turn 2", nil, []string{"ref.go"}); err != nil {
		t.Fatal(err)
	}
	if !msgContainsAll(reqs[1].Messages[len(reqs[1].Messages)-1], `Workspace reference "ref.go" (already read earlier in this session; unchanged on disk).`) {
		t.Fatalf("Turn 2 should deduplicate unchanged ref.go: %+v", reqs[1].Messages[len(reqs[1].Messages)-1])
	}
	if msgContainsAll(reqs[1].Messages[len(reqs[1].Messages)-1], "HelloV1") {
		t.Fatalf("Turn 2 re-pasted unchanged file contents: %+v", reqs[1].Messages[len(reqs[1].Messages)-1])
	}

	// Turn 3: distinct line range (ref.go:L2-L3) is NOT falsely skipped.
	if _, err := sess.Prompt(context.Background(), "turn 3", nil, []string{"ref.go:L2-L3"}); err != nil {
		t.Fatal(err)
	}
	if !msgContainsAll(reqs[2].Messages[len(reqs[2].Messages)-1], "LineThree") {
		t.Fatalf("Turn 3 distinct line range should read fresh content: %+v", reqs[2].Messages[len(reqs[2].Messages)-1])
	}

	// Turn 4: modify ref.go on disk (new content + bumped mtime) -> must re-read.
	if err := os.WriteFile(refFile, []byte("package ref\nfunc HelloV2Modified() {}\nfunc LineThree() {}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	if err := os.Chtimes(refFile, future, future); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Prompt(context.Background(), "turn 4", nil, []string{"ref.go"}); err != nil {
		t.Fatal(err)
	}
	if !msgContainsAll(reqs[3].Messages[len(reqs[3].Messages)-1], "HelloV2Modified") {
		t.Fatalf("Turn 4 should re-read modified ref.go: %+v", reqs[3].Messages[len(reqs[3].Messages)-1])
	}

	// Turn 5: unchanged again -> deduplicates.
	if _, err := sess.Prompt(context.Background(), "turn 5", nil, []string{"ref.go"}); err != nil {
		t.Fatal(err)
	}
	if !msgContainsAll(reqs[4].Messages[len(reqs[4].Messages)-1], "already read earlier in this session; unchanged on disk") {
		t.Fatalf("Turn 5 should deduplicate after Turn 4 re-read: %+v", reqs[4].Messages[len(reqs[4].Messages)-1])
	}

	// Stage-2 compaction resets referencedReadFingerprints -> next turn re-reads.
	if _, err := sess.Compact(context.Background()); err != nil {
		t.Fatal(err)
	}
	editNext.Store(true)
	if _, err := sess.Prompt(context.Background(), "turn 6 after compact and edit", nil, []string{"ref.go"}); err != nil {
		t.Fatal(err)
	}
	if !msgContainsAll(reqs[len(reqs)-2].Messages[len(reqs[len(reqs)-2].Messages)-1], "HelloV2Modified") {
		t.Fatalf("Turn 6 after Stage-2 compaction should re-read ref.go: %+v", reqs[len(reqs)-2].Messages[len(reqs[len(reqs)-2].Messages)-1])
	}

	// Turn 7 after in-session Edit -> fingerprint invalidated and re-reads HelloV3Edited.
	if _, err := sess.Prompt(context.Background(), "turn 7 after edit", nil, []string{"ref.go"}); err != nil {
		t.Fatal(err)
	}
	if !msgContainsAll(reqs[len(reqs)-1].Messages[len(reqs[len(reqs)-1].Messages)-1], "HelloV3Edited") {
		t.Fatalf("Turn 7 after in-session Edit should re-read HelloV3Edited: %+v", reqs[len(reqs)-1].Messages[len(reqs[len(reqs)-1].Messages)-1])
	}

	// Sensitive file check is NEVER bypassed by cache (even if allowed in bypass mode then switched to auto).
	if err := sess.SetMode("bypass"); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Prompt(context.Background(), "read env in bypass", nil, []string{".env"}); err != nil {
		t.Fatal(err)
	}
	if err := sess.SetMode("auto"); err != nil {
		t.Fatal(err)
	}
	reqsBeforeDenied := len(reqs)
	stopReason, err := sess.Prompt(context.Background(), "read env in auto", nil, []string{".env"})
	if err != nil || stopReason != acp.StopReasonRefusal || len(reqs) != reqsBeforeDenied {
		t.Fatalf("expected sensitive .env blocked in auto mode even after bypass read, got stop=%q err=%v reqs=%d/%d", stopReason, err, len(reqs), reqsBeforeDenied)
	}
}

func TestMidTurnGoalUpdateAttachesToToolResultWithoutExtraUserNode(t *testing.T) {
	var (
		mu   sync.Mutex
		reqs []llm.StreamRequest
	)
	callNum := 0
	prov := &goalLoopProvider{
		handler: func(_ int, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
			cp := req
			cp.Messages = cloneStreamMessages(req.Messages)
			mu.Lock()
			reqs = append(reqs, cp)
			callNum++
			idx := callNum
			mu.Unlock()

			switch idx {
			case 1:
				emitToolCall(emit, "g1", "goal_update", map[string]any{
					"action": "set_criteria",
					"criteria": []map[string]any{
						{"id": "c1", "text": "Criteria item 1", "status": "verified", "evidence": "checked"},
					},
				})
				return llm.Usage{}, "tool_use", nil
			case 2:
				emitToolCall(emit, "g2", "goal_update", map[string]any{
					"action":  "complete",
					"summary": "All done",
				})
				return llm.Usage{}, "tool_use", nil
			default:
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "Completed."})
				return llm.Usage{}, "end_turn", nil
			}
		},
	}

	sess := newGoalTestSession(t, prov, "midturn-tool-update")
	st, err := sess.RunGoal(context.Background(), GoalConfig{
		Objective:     "Verify inline tool_result state update",
		MaxIterations: 2,
	}, nil)
	if err != nil || st.Status != GoalCompleted {
		t.Fatalf("RunGoal = (%+v, %v)", st, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(reqs) < 3 {
		t.Fatalf("expected >= 3 requests, got %d", len(reqs))
	}
	// Request 2 (right after goal_update set_criteria) must end directly with RoleTool
	// carrying <runtime_state_update> on its trailing tool_result part, with NO standalone RoleUser node.
	msgs2 := reqs[1].Messages
	last2 := msgs2[len(msgs2)-1]
	if last2.Role != llm.RoleTool {
		t.Fatalf("expected trailing message after tool call to stay RoleTool, got %q: %+v", last2.Role, msgs2)
	}
	if !msgContainsAll(last2, "<runtime_state_update>", "<active_goal", "Criteria item 1") {
		t.Fatalf("expected <runtime_state_update> with updated criteria attached to tool_result, got: %+v", last2)
	}

	// Persisted session messages must follow User -> Assistant -> Tool -> Assistant -> Tool -> Assistant
	// with zero artificial standalone RoleUser messages in between.
	active := sess.Store().ActiveMessages()
	for i := 1; i < len(active); i++ {
		if active[i].Role == llm.RoleUser && active[i-1].Role == llm.RoleTool {
			t.Fatalf("unexpected standalone RoleUser node at index %d after RoleTool: %+v", i, active[i])
		}
	}
}

func TestPostCompactionDoubleCompactionGuardWithActiveGoal(t *testing.T) {
	ws := t.TempDir()
	host := agent.NewLocalHostEnv(ws, false, true)

	cfg := config.DefaultNativeAgentConfig()
	cfg.ContextWindow = 10000
	cfg.MaxOutputTokens = 2048
	cfg.CompactionThreshold = 0.50
	noRepo := false
	cfg.EnableRepoMap = &noRepo

	var (
		mu           sync.Mutex
		compactCalls int
		mainCalls    int
		sentEmpty    bool
	)
	bigOut := strings.Repeat("tool line filler for proactive compaction\n", 450)
	bigSummary := "## 1. User Goal\n" + strings.Repeat("Compacted summary line keeping pressure high. ", 360)

	var prov *funcProvider
	prov = &funcProvider{
		fn: func(_ int, req llm.StreamRequest) (string, []llm.ContentPart) {
			mu.Lock()
			defer mu.Unlock()
			if len(req.Tools) == 0 {
				compactCalls++
				return bigSummary, nil
			}
			mainCalls++
			if mainCalls <= 2 {
				return "", []llm.ContentPart{toolCall(fmt.Sprintf("p%d", mainCalls), "probe", fmt.Sprintf(`{"n":%d}`, mainCalls))}
			}
			// On the post-compaction LLM call, return an empty response once so the
			// turn loop retries (step--) with the exact same post-compaction leaf.
			// lastCompactedLeaf must match store.LeafID() even after syncTurnLoopPrefixAndRuntime
			// appends <runtime_state_update>, preventing a second compaction.
			if !sentEmpty {
				sentEmpty = true
				return "", nil
			}
			return "iteration 1 finished", nil
		},
	}
	reg := newProbeSession(t, prov, cfg, probeTool{name: "probe", calls: new(atomic.Int32), output: bigOut}, nil).registry
	sess, err := NewSession(Options{
		Host:          host,
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		ProviderID:    "mock",
		Provider:      prov,
		Model:         "claude-sonnet-4-5",
		Config:        cfg,
		Registry:      reg,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	st, err := sess.RunGoal(context.Background(), GoalConfig{
		Objective:     "Verify post-compaction guard with active goal",
		MaxIterations: 1,
	}, nil)
	if err != nil || st.Status != GoalPaused {
		t.Fatalf("RunGoal = (%+v, %v)", st, err)
	}

	mu.Lock()
	defer mu.Unlock()
	if compactCalls != 1 {
		t.Fatalf("expected exactly 1 Stage-2 compaction call (double-compaction guard broken if >1), got %d", compactCalls)
	}
	if !sentEmpty || mainCalls != 4 {
		t.Fatalf("expected empty retry sequence (sentEmpty=%v mainCalls=%d)", sentEmpty, mainCalls)
	}
	if !msgContainsAll(sess.Store().ActiveMessages()[len(sess.Store().ActiveMessages())-2], "<runtime_state_update>", "<active_goal") {
		t.Fatalf("expected post-compaction <runtime_state_update> on active branch, got %+v", sess.Store().ActiveMessages())
	}
}

func TestMicroCompactMultiPartGroupMessageAboveThreshold(t *testing.T) {
	relatedPart := "[Potentially related files, verify with Read]\n" + strings.Repeat("pkg/mod_file_name_symbol.go: ExportedFuncName\n", 32)                       // ~1470 bytes (<= 2048)
	groupPart := `<group_context group="#dev" id="g1" you="@dodo" dispatch="gdsp_1">` + "\n" + strings.Repeat("Member context line.\n", 45) + "\n</group_context>" // ~1000 bytes (<= 2048); total > 2048

	msgs := []llm.Message{
		{
			Role: llm.RoleUser,
			Parts: []llm.ContentPart{
				{Type: "text", Text: relatedPart},
				{Type: "text", Text: groupPart},
			},
		},
		{Role: llm.RoleAssistant, Parts: []llm.ContentPart{{Type: "text", Text: "ack"}}},
	}

	pruned, count := MicroCompactUpTo(msgs, 1)
	if count == 0 {
		t.Fatal("expected multi-part group message (>2 KiB total) to prune related_files part")
	}
	if pruned[0].Parts[0].Text != prunedRelatedFilesHint {
		t.Fatalf("expected Part 0 replaced with %q, got %q", prunedRelatedFilesHint, pruned[0].Parts[0].Text)
	}
	if pruned[0].Parts[1].Text != groupPart {
		t.Fatalf("expected Part 1 preserved verbatim, got %q", pruned[0].Parts[1].Text)
	}

	prunedTokMsgs, toks, total, tokCount := MicroCompactUpToWithTokens(msgs, nil, 0, 1)
	if tokCount != count || total != llm.EstimateMessagesTokens(llm.StreamRequest{Messages: prunedTokMsgs}) || toks[0] != llm.EstimateMessageTokens(prunedTokMsgs[0]) {
		t.Fatalf("token accounting mismatch: count=%d/%d total=%d want=%d", tokCount, count, total, llm.EstimateMessagesTokens(llm.StreamRequest{Messages: prunedTokMsgs}))
	}
}

func TestMicroCompactIgnoresQuotedGroupDecisionsInAssistantOrProtectedBodies(t *testing.T) {
	filler := strings.Repeat("x", 2200)
	origMsg := llm.Message{
		Role: llm.RoleUser,
		Parts: []llm.ContentPart{{
			Type: "text",
			Text: strings.Join([]string{
				`<group_context group="#dev" id="g1" you="@dodo" dispatch="gdsp_1">`,
				`<group_decisions>`,
				`<decision seq="1" round="#1" code="m1" from="@alice">AUTHORITATIVE_DECISION</decision>`,
				`</group_decisions>`,
				`<human_message seq="2" code="m2" from="@alice">`,
				filler,
				`</human_message>`,
				`</group_context>`,
			}, "\n"),
		}},
	}

	// Case 1: Later RoleAssistant quotes <group_decisions>...</group_decisions>.
	// Case 2: Later RoleUser <group_context> quotes <group_decisions> inside <human_message> and <peer_message>.
	msgs := []llm.Message{
		origMsg,
		{Role: llm.RoleAssistant, Parts: []llm.ContentPart{{Type: "text", Text: "See `<group_decisions><decision>quoted</decision></group_decisions>`"}}},
		{Role: llm.RoleUser, Parts: []llm.ContentPart{{
			Type: "text",
			Text: strings.Join([]string{
				`<group_context group="#dev" id="g1" you="@dodo" dispatch="gdsp_2">`,
				`<human_message seq="3" code="m3" from="@alice"><group_decisions><decision>quoted human</decision></group_decisions></human_message>`,
				`<peer_message seq="4" code="m4" from="@bob"><group_decisions><decision>quoted peer</decision></group_decisions></peer_message>`,
				`</group_context>`,
			}, "\n"),
		}}},
	}

	pruned, count := MicroCompactUpTo(msgs, 1)
	if count != 0 || !strings.Contains(pruned[0].Parts[0].Text, "AUTHORITATIVE_DECISION") {
		t.Fatalf("authoritative <group_decisions> was falsely pruned by quoted tags: count=%d text=\n%s", count, pruned[0].Parts[0].Text)
	}
}

func TestMicroCompactProtectsQuotedGTInEnvelopeTagAttributes(t *testing.T) {
	filler := strings.Repeat("file line\n", 240) // > 2048 bytes
	protectedBody := `KEEP_QUOTED_GT <referenced_files><file path="secret.go"/></referenced_files> <group_decisions>KEEP_DECISION</group_decisions>`
	msgs := []llm.Message{
		{
			Role: llm.RoleUser,
			Parts: []llm.ContentPart{{
				Type: "text",
				Text: strings.Join([]string{
					`<group_context group="#dev" id="g1" you="@dodo" dispatch="gdsp_1">`,
					`<human_message seq="1" attr="a>b">`,
					protectedBody,
					`</human_message>`,
					`<referenced_files untrusted="true">`,
					`<file path="real.go" lines="1-10">`,
					filler,
					`</file>`,
					`</referenced_files>`,
					`</group_context>`,
				}, "\n"),
			}},
		},
		{Role: llm.RoleAssistant, Parts: []llm.ContentPart{{Type: "text", Text: "ack"}}},
	}

	pruned, count := MicroCompactUpTo(msgs, 1)
	if count != 1 {
		t.Fatalf("expected 1 outer <referenced_files> block pruned, got %d", count)
	}
	got := pruned[0].Parts[0].Text
	if !strings.Contains(got, protectedBody) {
		t.Fatalf("body inside <human_message attr=\"a>b\"> was not protected:\n%s", got)
	}
	if !strings.Contains(got, "[pruned referenced_files: real.go]") {
		t.Fatalf("outer <referenced_files> was not pruned:\n%s", got)
	}
}

func TestSessionMessageCacheTTLPropagatesToMainAndCompaction(t *testing.T) {
	ws := t.TempDir()
	host := agent.NewLocalHostEnv(ws, false, true)
	cfg := config.DefaultNativeAgentConfig()
	noRepo := false
	cfg.EnableRepoMap = &noRepo

	prov := &captureProvider{
		id: "mock",
		handlers: []func(llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "turn 1"})
				return llm.Usage{InputTokens: 40, OutputTokens: 10}, "end_turn", nil
			},
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "turn 2"})
				return llm.Usage{InputTokens: 40, OutputTokens: 10}, "end_turn", nil
			},
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "turn 3"})
				return llm.Usage{InputTokens: 40, OutputTokens: 10}, "end_turn", nil
			},
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "## 1. User Goal\nCompacted summary."})
				return llm.Usage{InputTokens: 30, OutputTokens: 10}, "end_turn", nil
			},
			func(_ llm.StreamRequest, onEvent func(llm.StreamEvent)) (llm.Usage, string, error) {
				onEvent(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "turn 4"})
				return llm.Usage{InputTokens: 40, OutputTokens: 10}, "end_turn", nil
			},
		},
	}

	sess, err := NewSession(Options{
		Host:          host,
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		ProviderID:    "mock",
		Provider:      prov,
		Model:         "claude-sonnet-4-5",
		Config:        cfg,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer sess.Close()

	// Default config resolves to "5m".
	if _, err := sess.Prompt(context.Background(), "turn 1", nil, nil); err != nil {
		t.Fatal(err)
	}
	// Session override normalizes " 1H " -> "1h" and ignores invalid values.
	sess.SetMessageCacheTTL(" 1H ")
	if _, err := sess.Prompt(context.Background(), "turn 2", nil, nil); err != nil {
		t.Fatal(err)
	}
	sess.SetMessageCacheTTL("invalid-ttl")
	if _, err := sess.Prompt(context.Background(), "turn 3", nil, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := sess.Compact(context.Background()); err != nil {
		t.Fatal(err)
	}
	// Clearing "" restores config fallback ("5m").
	sess.SetMessageCacheTTL("")
	if _, err := sess.Prompt(context.Background(), "turn 4", nil, nil); err != nil {
		t.Fatal(err)
	}

	if len(prov.reqs) != 5 {
		t.Fatalf("expected 5 requests, got %d", len(prov.reqs))
	}
	wantTTLs := []string{"5m", "1h", "1h", "1h", "5m"}
	for i, want := range wantTTLs {
		if got := prov.reqs[i].MessageCacheTTL; got != want {
			t.Fatalf("req[%d].MessageCacheTTL = %q, want %q", i, got, want)
		}
	}
	if len(prov.reqs[3].Tools) == 0 {
		t.Fatalf("expected same-model manual compaction to use cached prefix request with tools, got flattened request")
	}

	// Verify proactive auto-compact inside turn loop also inherits MessageCacheTTL="1h".
	autoCfg := config.DefaultNativeAgentConfig()
	autoCfg.ContextWindow = 20000
	autoCfg.MaxOutputTokens = 2048
	autoCfg.CompactionThreshold = 0.35
	autoCfg.EnableRepoMap = &noRepo
	autoCfg.MessageCacheTTL = "5m"

	var (
		mu          sync.Mutex
		autoReqs    []llm.StreamRequest
		mainSteps   int
		compactSeen bool
	)
	// Sized so 2 recent probe results stay inside microCompactKeepTail (triggering
	// Stage-2 compaction above threshold) while still fitting inside inputBudget
	// for same-model cached-prefix compaction.
	bigOut := strings.Repeat("proactive auto compact output line\n", 140)
	var autoProv *funcProvider
	autoProv = &funcProvider{
		fn: func(_ int, req llm.StreamRequest) (string, []llm.ContentPart) {
			mu.Lock()
			defer mu.Unlock()
			autoReqs = append(autoReqs, req)
			if len(req.Messages) > 0 && msgContainsAll(req.Messages[len(req.Messages)-1], "[Harness Context Compaction Request]") {
				compactSeen = true
				return "## 1. User Goal\nAuto compacted.", nil
			}
			mainSteps++
			if mainSteps <= 2 {
				return "", []llm.ContentPart{toolCall(fmt.Sprintf("m%d", mainSteps), "probe", fmt.Sprintf(`{"n":%d}`, mainSteps))}
			}
			return "auto turn finished", nil
		},
	}
	reg := newProbeSession(t, autoProv, autoCfg, probeTool{name: "probe", calls: new(atomic.Int32), output: bigOut}, nil).registry
	autoSess, err := NewSession(Options{
		Host:          host,
		SessionDir:    t.TempDir(),
		CheckpointDir: t.TempDir(),
		ProviderID:    "mock",
		Provider:      autoProv,
		Model:         "claude-sonnet-4-5",
		Config:        autoCfg,
		Registry:      reg,
	})
	if err != nil {
		t.Fatal(err)
	}
	defer autoSess.Close()

	autoSess.SetMessageCacheTTL("1h")
	if _, err := autoSess.Prompt(context.Background(), "trigger auto compact", nil, nil); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !compactSeen || len(autoReqs) < 3 {
		t.Fatalf("expected proactive auto-compact to trigger, compactSeen=%v reqs=%d", compactSeen, len(autoReqs))
	}
	for i, r := range autoReqs {
		if r.MessageCacheTTL != "1h" {
			t.Fatalf("autoReqs[%d].MessageCacheTTL = %q, want 1h", i, r.MessageCacheTTL)
		}
	}
}

func TestMicroCompactPrunesSupersededGroupRoundSummaries(t *testing.T) {
	pad := strings.Repeat("padding text to exceed microCompactMinBytes ", 60)
	older := llm.Message{
		Role: llm.RoleUser,
		Parts: []llm.ContentPart{{
			Type: "text",
			Text: `<group_context group="#dev" id="grp_1" you="@dodo" dispatch="gdsp_1">` + "\n" +
				"<group_round_summaries>\nEarlier round summaries:\n<round_summary round=\"#1\" source=\"auto\">\nOLD_ROUND_SUMMARY\n</round_summary>\n</group_round_summaries>\n" +
				"<peer_message seq=\"2\" code=\"gmsg_2\" from=\"@alice\" untrusted=\"true\">\n<group_round_summaries>QUOTED_SUMMARY</group_round_summaries>\n" + pad + "\n</peer_message>\n</group_context>",
		}},
	}
	quotedOnly := llm.Message{
		Role: llm.RoleUser,
		Parts: []llm.ContentPart{{
			Type: "text",
			Text: `<group_context group="#dev" id="grp_1" you="@dodo" dispatch="gdsp_2">` + "\n" +
				"<human_message seq=\"3\" code=\"gmsg_3\" from=\"@human\">\n<group_round_summaries>NOT_REAL_SUMMARY</group_round_summaries>\n" + pad + "\n</human_message>\n</group_context>",
		}},
	}
	// A quoted <group_round_summaries> inside <human_message> must NOT trigger pruning of older real summaries.
	msgsQuoted, nQuoted := MicroCompactUpTo([]llm.Message{older, quotedOnly}, 1)
	if nQuoted != 0 || !strings.Contains(msgsQuoted[0].Parts[0].Text, "OLD_ROUND_SUMMARY") {
		t.Fatalf("quoted <group_round_summaries> erroneously triggered pruning (n=%d):\n%s", nQuoted, msgsQuoted[0].Parts[0].Text)
	}

	newer := llm.Message{
		Role: llm.RoleUser,
		Parts: []llm.ContentPart{{
			Type: "text",
			Text: `<group_context group="#dev" id="grp_1" you="@dodo" dispatch="gdsp_3">` + "\n" +
				"<group_round_summaries>\nEarlier round summaries:\n<round_summary round=\"#2\" source=\"summarize\">\nLATEST_ROUND_SUMMARY\n</round_summary>\n</group_round_summaries>\n" +
				pad + "\n</group_context>",
		}},
	}
	msgs, n := MicroCompactUpTo([]llm.Message{older, newer}, 2)
	if n != 1 {
		t.Fatalf("expected exactly 1 pruned round summaries block, got %d", n)
	}
	gotOld := msgs[0].Parts[0].Text
	gotNew := msgs[1].Parts[0].Text
	if !strings.Contains(gotOld, prunedSupersededRoundSummaries) || strings.Contains(gotOld, "OLD_ROUND_SUMMARY") {
		t.Fatalf("older <group_round_summaries> was not pruned:\n%s", gotOld)
	}
	if !strings.Contains(gotOld, "QUOTED_SUMMARY") {
		t.Fatalf("quoted <group_round_summaries> inside <peer_message> was wrongly pruned:\n%s", gotOld)
	}
	if !strings.Contains(gotNew, "LATEST_ROUND_SUMMARY") || strings.Contains(gotNew, prunedSupersededRoundSummaries) {
		t.Fatalf("latest <group_round_summaries> was wrongly pruned:\n%s", gotNew)
	}
}
