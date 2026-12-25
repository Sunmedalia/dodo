package core

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"dodo/internal/agent/harness"
	"dodo/internal/agent/llm"
	"dodo/internal/config"
	"dodo/internal/core/groupctx"
	"dodo/internal/core/grouporch"
	"dodo/internal/daemon"
	"dodo/internal/group"
	"dodo/internal/terminal"
)

type dedupCaptureProvider struct {
	mu       sync.Mutex
	reqs     []llm.StreamRequest
	handlers []func(req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error)
}

func (p *dedupCaptureProvider) ID() string   { return "dedup-capture" }
func (p *dedupCaptureProvider) Kind() string { return "anthropic" }
func (p *dedupCaptureProvider) Capabilities() llm.ProviderCapabilities {
	return llm.ProviderCapabilities{SupportsPromptCache: true, SupportsTools: true, SupportsAffinity: true}
}
func (p *dedupCaptureProvider) Stream(_ context.Context, req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
	cp := req
	cp.SystemSections = append([]llm.SystemSection(nil), req.SystemSections...)
	cp.Messages = make([]llm.Message, len(req.Messages))
	for i, m := range req.Messages {
		cp.Messages[i] = llm.Message{
			Role:  m.Role,
			Parts: append([]llm.ContentPart(nil), m.Parts...),
		}
	}
	p.mu.Lock()
	idx := len(p.reqs)
	p.reqs = append(p.reqs, cp)
	var fn func(llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error)
	if idx < len(p.handlers) {
		fn = p.handlers[idx]
	}
	p.mu.Unlock()
	if fn != nil {
		return fn(cp, emit)
	}
	if emit != nil {
		emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "ok"})
	}
	return llm.Usage{InputTokens: 50, OutputTokens: 10}, "end_turn", nil
}

func (p *dedupCaptureProvider) snapshotReqs() []llm.StreamRequest {
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]llm.StreamRequest, len(p.reqs))
	copy(out, p.reqs)
	return out
}

func waitDispatchTerminal(t *testing.T, e *group.Engine, dispID string) group.Dispatch {
	t.Helper()
	deadline := time.Now().Add(8 * time.Second)
	for time.Now().Before(deadline) {
		cur, err := e.Store().GetDispatch(dispID)
		if err == nil && group.IsTerminalDispatchStatus(cur.Status) {
			return cur
		}
		time.Sleep(10 * time.Millisecond)
	}
	cur, err := e.Store().GetDispatch(dispID)
	t.Fatalf("timed out waiting for dispatch %s to finish (cur=%+v err=%v)", dispID, cur, err)
	return group.Dispatch{}
}

func waitPaneIdle(t *testing.T, ctrl *AgentController) {
	t.Helper()
	deadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(deadline) {
		if !ctrl.Summary().TurnActive {
			return
		}
		time.Sleep(10 * time.Millisecond)
	}
	t.Fatal("timed out waiting for AgentController turn to go inactive")
}

func TestGroupEnvelopeDedupQuantitativeAndPolicyInvalidation(t *testing.T) {
	m, e, _ := groupFixture(t)
	g, err := e.Store().CreateGroup("arch", "Architecture review for caching, routing, and permissions", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	cliMem, err := e.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "claude",
		AgentID: "claude",
		Role:    "Security Reviewer",
		PaneUID: "pn_cli",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	natMem, err := e.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "dodo",
		AgentID: config.NativeAgentID,
		Role:    "Runtime Lead",
		PaneUID: "pn_nat",
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	// Add extra members so roster has realistic metadata size.
	for _, peer := range []string{"codex", "gemini"} {
		if _, err := e.Store().AddMember(group.Member{
			GroupID: g.ID,
			Alias:   peer,
			AgentID: peer,
			PaneUID: "pn_" + peer,
		}, false); err != nil {
			t.Fatal(err)
		}
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}

	if _, err := e.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		Intent:     "decision",
		Body:       "DECISION_1: Enforce strict workspace path checks and never leak sensitive credentials into envelopes.",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := e.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		Intent:     "decision",
		Body:       "DECISION_2: Keep system prompt prefixes immutable per session and reuse 1h rolling message cache checkpoints.",
	}); err != nil {
		t.Fatal(err)
	}
	root, err := e.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		Body:       "@claude @dodo kickoff",
	})
	if err != nil || len(root.Dispatches) != 2 {
		t.Fatalf("root post=%+v err=%v", root, err)
	}
	for _, disp := range root.Dispatches {
		if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: disp.ID, Body: "ack"}); err != nil {
			t.Fatal(err)
		}
	}
	latestMsgs, err := e.Store().ListMessages(g.ID, 0, 20)
	if err != nil || len(latestMsgs) == 0 {
		t.Fatalf("ListMessages=%+v err=%v", latestMsgs, err)
	}
	lastSeq := latestMsgs[len(latestMsgs)-1].GroupSeq
	for _, disp := range root.Dispatches {
		if err := e.Store().UpdateMemberLastSeen(disp.MemberID, disp.PaneUID, lastSeq); err != nil {
			t.Fatal(err)
		}
	}
	members, err = e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, mem := range members {
		if mem.ID == cliMem.ID {
			cliMem = mem
		} else if mem.ID == natMem.ID {
			natMem = mem
		}
	}

	d := m.Groups().Dispatcher()

	// 1. External CLI: cold Turn 1 vs warm Turn 2+ drops >= 50% and emits Action: with dispatch ID.
	cliTurn1, cliS1, cliD1 := d.BuildContextEnvelopeWithOptions(g, members, cliMem, root.Message, root.Dispatches[0], false, false)
	d.RecordSettledSession(g.ID, cliMem.ID, cliMem.PaneUID, cliS1, cliD1)

	turn2Msg, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@claude check cache"})
	if err != nil {
		t.Fatal(err)
	}
	cliTurn2, cliS2, cliD2 := d.BuildContextEnvelopeWithOptions(g, members, cliMem, turn2Msg.Message, turn2Msg.Dispatches[0], false, false)
	if len(cliTurn2)*100 > len(cliTurn1)*50 {
		t.Fatalf("expected External CLI Turn 2 envelope to drop >=50%% (turn1=%d, turn2=%d):\nturn1:\n%s\nturn2:\n%s",
			len(cliTurn1), len(cliTurn2), cliTurn1, cliTurn2)
	}
	if !strings.Contains(cliTurn2, "Action: dodo group reply --group "+g.ID+" --dispatch "+turn2Msg.Dispatches[0].ID+" --reply-to "+turn2Msg.Message.Code+" --stdin") {
		t.Fatalf("expected compact Action line with exact dispatch ID in External CLI Turn 2:\n%s", cliTurn2)
	}
	if strings.Contains(cliTurn2, "Topic: Architecture review") || !strings.Contains(cliTurn2, "Pinned decisions unchanged (2 active).") {
		t.Fatalf("expected Topic omitted and pinned decisions collapsed in External CLI Turn 2:\n%s", cliTurn2)
	}
	d.RecordSettledSession(g.ID, cliMem.ID, cliMem.PaneUID, cliS2, cliD2)

	// 2. Native with staticProtocolInSystem=true: Turn 1 (policy note + Topic/Members + decisions) vs warm Turn 2 drops >= 50%.
	natTurn1, natS1, natD1 := d.BuildContextEnvelopeWithOptions(g, members, natMem, root.Message, root.Dispatches[1], true, true)
	if !strings.Contains(natTurn1, "Policy:") || !strings.Contains(natTurn1, "Action: call GroupPost(") {
		t.Fatalf("expected concise 1-line Policy and Action in Native Turn 1:\n%s", natTurn1)
	}
	if strings.Contains(natTurn1, "- Reply by calling the `GroupPost` tool") {
		t.Fatalf("Native Turn 1 with staticProtocolInSystem=true repeated static footer:\n%s", natTurn1)
	}
	d.RecordSettledSession(g.ID, natMem.ID, natMem.PaneUID, natS1, natD1)

	natTurn2Post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@dodo check cache"})
	if err != nil {
		t.Fatal(err)
	}
	natMem.LastSeenSeq = turn2Msg.Message.GroupSeq
	natTurn2, _, _ := d.BuildContextEnvelopeWithOptions(g, members, natMem, natTurn2Post.Message, natTurn2Post.Dispatches[0], true, true)
	if len(natTurn2)*100 > len(natTurn1)*50 {
		t.Fatalf("expected Native Turn 2 envelope to drop >=50%% (turn1=%d, turn2=%d):\nturn1:\n%s\nturn2:\n%s",
			len(natTurn1), len(natTurn2), natTurn1, natTurn2)
	}
	if !strings.Contains(natTurn2, `Action: call GroupPost(group="`+g.ID+`", dispatch="`+natTurn2Post.Dispatches[0].ID+`", reply_to="`+natTurn2Post.Message.Code+`")`) {
		t.Fatalf("expected compact GroupPost Action line in Native Turn 2:\n%s", natTurn2)
	}
	if strings.Contains(natTurn2, "Policy:") || strings.Contains(natTurn2, "Topic: Architecture review") {
		t.Fatalf("Native Turn 2 did not omit unchanged Policy/Topic:\n%s", natTurn2)
	}

	// 3. Policy and admin changes invalidate staticHash and re-emit updated rules.
	polChanged := g.Policy
	polChanged.AllowAgentBroadcast = true
	polChanged.AutoAgentMentions = true
	natPolChanged, natS3, _ := d.BuildContextEnvelopeWithOptions(
		group.Group{ID: g.ID, Name: g.Name, Topic: g.Topic, Policy: polChanged},
		members, natMem, natTurn2Post.Message, natTurn2Post.Dispatches[0], true, true,
	)
	if natS3 == natS1 {
		t.Fatalf("expected policy change to invalidate staticHash (still %q)", natS3)
	}
	if !strings.Contains(natPolChanged, `handoff_to: ["all"]`) || !strings.Contains(natPolChanged, "plain @alias mentions also dispatch automatically") {
		t.Fatalf("expected updated policy note after policy change:\n%s", natPolChanged)
	}

	adminMem := natMem
	adminMem.Admin = true
	natAdminChanged, natS4, _ := d.BuildContextEnvelopeWithOptions(g, members, adminMem, natTurn2Post.Message, natTurn2Post.Dispatches[0], true, true)
	if natS4 == natS1 {
		t.Fatalf("expected admin toggle to invalidate staticHash")
	}
	if !strings.Contains(natAdminChanged, "Group Admin") || !strings.Contains(natAdminChanged, "GroupSetHistory") {
		t.Fatalf("expected updated admin policy note after admin toggle:\n%s", natAdminChanged)
	}
}

func TestNativeCompactionAndClearDigestInvalidation(t *testing.T) {
	m := newTestGroupManager(t, t.TempDir())
	e, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.Store().CreateGroup("compact-sync", "Keep digest in sync across compactions", 1, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}

	ws := m.ActiveWorkspace()
	attachedPane := ws.ActivePane()
	if attachedPane == nil || attachedPane.Kind != PaneAgent {
		t.Fatal("expected attached native PaneAgent")
	}
	attachedMem, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{
		Group:  g.ID,
		Pane:   attachedPane.UID,
		Alias:  "attached",
		Source: group.SourceAttached,
	})
	if err != nil {
		t.Fatal(err)
	}

	spawnedPane, _ := m.Layouts().newTabIn(ws.ID, PaneAgent, false, terminalSpawnOpts{})
	spawnedMem, err := e.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "spawned",
		AgentID: config.NativeAgentID,
		Source:  group.SourceSpawned,
		PaneUID: spawnedPane.UID,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	grouporch.BindGroupSession(e.Store(), m.Groups().Dispatcher(), spawnedMem, spawnedPane.UID, paneKindToGroupOrch(spawnedPane.Kind), spawnedPane.Agent)

	if _, err := e.PostMessage(group.PostInput{
		GroupRef: g.ID,
		Intent:   "decision",
		Body:     "PINNED_SYNC_DECISION",
	}); err != nil {
		t.Fatal(err)
	}
	post, err := e.PostMessage(group.PostInput{
		GroupRef: g.ID,
		Body:     "@attached @spawned status check",
	})
	if err != nil {
		t.Fatal(err)
	}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	d := m.Groups().Dispatcher()

	for _, tc := range []struct {
		name string
		mem  group.Member
		pane *Pane
		disp group.Dispatch
	}{
		{"SourceAttached", attachedMem, attachedPane, post.Dispatches[0]},
		{"SourceSpawned", spawnedMem, spawnedPane, post.Dispatches[1]},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, sHash, dHash := d.BuildContextEnvelopeWithOptions(g, members, tc.mem, post.Message, tc.disp, true, true)
			d.RecordSettledSession(g.ID, tc.mem.ID, tc.pane.UID, sHash, dHash)

			// Stage-1 MicroCompact (FullCompaction=false) MUST preserve warm digest.
			tc.pane.Agent.HandleBackendEvent(AgentBackendEvent{
				Kind:           "compacted",
				FullCompaction: false,
				Text:           "Stage 1 micro-compact",
			})
			if _, ok := d.SessionDigest(tc.mem.ID, tc.pane.UID); !ok {
				t.Fatalf("%s: Stage-1 MicroCompact falsely cleared session digest", tc.name)
			}
			envWarm, _, _ := d.BuildContextEnvelopeWithOptions(g, members, tc.mem, post.Message, tc.disp, true, true)
			if strings.Contains(envWarm, "Topic: Keep digest in sync") {
				t.Fatalf("%s: expected warm digest preserved after Stage-1 compaction:\n%s", tc.name, envWarm)
			}

			// Stage-2 FullCompaction (FullCompaction=true) MUST clear digest so next envelope re-injects Topic/Members/decisions.
			tc.pane.Agent.HandleBackendEvent(AgentBackendEvent{
				Kind:           "compacted",
				FullCompaction: true,
				Text:           "Stage 2 full compact",
			})
			if _, ok := d.SessionDigest(tc.mem.ID, tc.pane.UID); ok {
				t.Fatalf("%s: Stage-2 FullCompaction did not clear session digest", tc.name)
			}
			envCold, _, _ := d.BuildContextEnvelopeWithOptions(g, members, tc.mem, post.Message, tc.disp, true, true)
			if !strings.Contains(envCold, "Topic: Keep digest in sync") || !strings.Contains(envCold, "Members:") || !strings.Contains(envCold, "PINNED_SYNC_DECISION") {
				t.Fatalf("%s: expected Topic/Members/decisions re-injected after Stage-2 compaction:\n%s", tc.name, envCold)
			}
		})
	}

	// Clear() also clears SourceAttached digest.
	d.RecordSettledSession(g.ID, attachedMem.ID, attachedPane.UID, "sa", "da")
	if err := attachedPane.Agent.Clear(); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.SessionDigest(attachedMem.ID, attachedPane.UID); ok {
		t.Fatal("expected Clear() to clear SourceAttached session digest")
	}
}

func TestExternalHookCompactionClearsGroupSessionDigest(t *testing.T) {
	m, e, g := groupFixture(t)
	wsID := m.ActiveWorkspace().ID
	pane, _ := m.Layouts().newTabIn(wsID, PaneTerminal, false, terminalSpawnOpts{})
	pane.SetExternalAgent(&ExternalAgentStatus{Agent: "claude", State: "idle", UpdatedAt: time.Now(), SessionID: "s-ext"})
	mem, err := e.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "ext",
		AgentID: "claude",
		Source:  group.SourceAttached,
		PaneUID: pane.UID,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	d := m.Groups().Dispatcher()

	// Non-compact event leaves digest intact.
	d.RecordSettledSession(g.ID, mem.ID, pane.UID, "s1", "d1")
	if _, err := m.muxHook(t.Context(), daemon.MuxHookRequest{
		Target:    m.PaneRefByID(pane.ID),
		Agent:     "claude",
		Event:     "PostToolUse",
		SessionID: "s-ext",
	}); err != nil {
		t.Fatal(err)
	}
	if _, ok := d.SessionDigest(mem.ID, pane.UID); !ok {
		t.Fatal("expected PostToolUse hook to preserve session digest")
	}

	for _, ev := range []string{"PreCompact", "PostCompact", "compact", "pre_compact", "post_compact"} {
		d.RecordSettledSession(g.ID, mem.ID, pane.UID, "s1", "d1")
		if _, err := m.muxHook(t.Context(), daemon.MuxHookRequest{
			Target:    m.PaneRefByID(pane.ID),
			Agent:     "claude",
			Event:     ev,
			SessionID: "s-ext",
		}); err != nil {
			t.Fatalf("muxHook(%q): %v", ev, err)
		}
		if _, ok := d.SessionDigest(mem.ID, pane.UID); ok {
			t.Fatalf("expected hook event %q to clear group session digest", ev)
		}
	}
}

func TestNativeGroupSessionConfigAndPromptOptions(t *testing.T) {
	wsDir := t.TempDir()
	if err := os.WriteFile(filepath.Join(wsDir, "alpha_target.go"), []byte("package demo\nfunc AlphaTarget() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsDir, "beta_noise.go"), []byte("package demo\nfunc BetaNoise() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := testNativeConfig("anthropic", "claude-sonnet-4-5")
	cfg.AgentSecrets = map[string]string{"anthropic": "sk-test"}
	cfg.NativeAgent.MessageCacheTTL = "5m"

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

	// Group A has "fix" and "BetaNoise" in Topic (inside <group_context> XML), while trigger.Body asks about AlphaTarget.
	gA, err := e.Store().CreateGroup("alpha-grp", "fix BetaNoise regressions", m.ActiveWorkspace().ID, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{
		Group:  gA.ID,
		Pane:   p.UID,
		Alias:  "dodo",
		Source: group.SourceAttached,
		Role:   "Verifier",
		Admin:  true,
	}); err != nil {
		t.Fatal(err)
	}

	post1, err := e.PostMessage(group.PostInput{
		GroupRef: gA.ID,
		Body:     "@dodo inspect AlphaTarget",
	})
	if err != nil {
		t.Fatal(err)
	}
	disp1 := waitDispatchTerminal(t, e, post1.Dispatches[0].ID)
	if disp1.Status != group.DispatchReplied {
		t.Fatalf("dispatch 1 status=%q err=%q", disp1.Status, disp1.ErrorText)
	}
	waitPaneIdle(t, p.Agent)

	// Roster edit in Group A + Turn 2.
	if _, err := e.Store().AddMember(group.Member{
		GroupID: gA.ID,
		Alias:   "bob",
		AgentID: "codex",
		PaneUID: "pn_bob_roster",
	}, false); err != nil {
		t.Fatal(err)
	}
	post2, err := e.PostMessage(group.PostInput{
		GroupRef: gA.ID,
		Body:     "@dodo follow up",
	})
	if err != nil {
		t.Fatal(err)
	}
	disp2 := waitDispatchTerminal(t, e, post2.Dispatches[0].ID)
	if disp2.Status != group.DispatchReplied {
		t.Fatalf("dispatch 2 status=%q err=%q", disp2.Status, disp2.ErrorText)
	}
	waitPaneIdle(t, p.Agent)

	// Second group B sharing the same attached native pane.
	gB, err := e.Store().CreateGroup("beta-grp", "Design API v2 contracts", m.ActiveWorkspace().ID, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{
		Group:  gB.ID,
		Pane:   p.UID,
		Alias:  "dodo",
		Source: group.SourceAttached,
		Role:   "Architect",
	}); err != nil {
		t.Fatal(err)
	}
	post3, err := e.PostMessage(group.PostInput{
		GroupRef: gB.ID,
		Body:     "@dodo check Group B",
	})
	if err != nil {
		t.Fatal(err)
	}
	disp3 := waitDispatchTerminal(t, e, post3.Dispatches[0].ID)
	if disp3.Status != group.DispatchReplied {
		t.Fatalf("dispatch 3 status=%q err=%q", disp3.Status, disp3.ErrorText)
	}
	waitPaneIdle(t, p.Agent)

	// Trigger manual Compact -> verify MessageCacheTTL="1h" AND group compaction focus in request.
	if _, err := p.Agent.Compact(context.Background()); err != nil {
		t.Fatalf("Compact: %v", err)
	}

	// Summary dispatch -> SkipTaskGuide & SkipRelatedFiles suppress both even with "fix AlphaTarget" in Body.
	sumPost, err := e.PostMessage(group.PostInput{
		GroupRef:   gB.ID,
		ReplyToRef: post3.Message.Code,
		Intent:     "summary",
		Body:       "@dodo fix AlphaTarget summary",
	})
	if err != nil {
		t.Fatal(err)
	}
	dispSum := waitDispatchTerminal(t, e, sumPost.Dispatches[0].ID)
	if dispSum.Status != group.DispatchReplied {
		t.Fatalf("summary dispatch status=%q err=%q", dispSum.Status, dispSum.ErrorText)
	}
	waitPaneIdle(t, p.Agent)

	reqs := prov.snapshotReqs()
	if len(reqs) < 5 {
		t.Fatalf("expected >=5 requests (3 turns + compact + summary), got %d", len(reqs))
	}

	// SystemSections[1] includes static group protocol and stays byte-identical across roster edit & second group.
	staticProto := groupctx.NativeStaticProtocol()
	if len(reqs[0].SystemSections) < 2 || !strings.Contains(reqs[0].SystemSections[1].Text, staticProto) {
		t.Fatalf("SystemSections[1] missing nativeGroupStaticProtocol:\n%+v", reqs[0].SystemSections)
	}
	if !reflect.DeepEqual(reqs[1].SystemSections, reqs[0].SystemSections) {
		t.Fatalf("SystemSections mutated after roster edit in Group A")
	}
	if !reflect.DeepEqual(reqs[2].SystemSections, reqs[0].SystemSections) {
		t.Fatalf("SystemSections mutated across Group B")
	}

	// MessageCacheTTL == "1h" on turns and compaction.
	for idx, r := range reqs {
		if r.MessageCacheTTL != "1h" {
			t.Fatalf("reqs[%d].MessageCacheTTL = %q, want 1h", idx, r.MessageCacheTTL)
		}
	}

	// KeywordQuery isolated Turn 1 from <group_context> XML ("fix", "BetaNoise") while matching "AlphaTarget".
	turn1Last := reqs[0].Messages[len(reqs[0].Messages)-1]
	var turn1Text strings.Builder
	for _, part := range turn1Last.Parts {
		turn1Text.WriteString(part.Text)
		turn1Text.WriteByte('\n')
	}
	t1 := turn1Text.String()
	if strings.Contains(t1, "[Dodo "+harness.PromptVersion+" guidance") {
		t.Fatalf("taskGuide falsely triggered by XML topic keyword 'fix':\n%s", t1)
	}
	if !strings.Contains(t1, "alpha_target.go") || strings.Contains(t1, "beta_noise.go") {
		t.Fatalf("expected relatedFiles to match AlphaTarget only (not BetaNoise in XML):\n%s", t1)
	}

	// Compact request received Group B compaction focus.
	compactReq := reqs[3]
	compactPrompt := compactReq.Messages[len(compactReq.Messages)-1].Parts[0].Text
	if !strings.Contains(compactPrompt, "beta-grp") || !strings.Contains(compactPrompt, "Design API v2 contracts") || !strings.Contains(compactPrompt, "Architect") {
		t.Fatalf("compaction prompt missing group compaction focus:\n%s", compactPrompt)
	}

	// Summary turn suppressed taskGuide & relatedFiles.
	sumLast := reqs[4].Messages[len(reqs[4].Messages)-1]
	var sumText strings.Builder
	for _, part := range sumLast.Parts {
		sumText.WriteString(part.Text)
		sumText.WriteByte('\n')
	}
	if strings.Contains(sumText.String(), "[Dodo "+harness.PromptVersion+" guidance") || strings.Contains(sumText.String(), "[Potentially related files") {
		t.Fatalf("summary turn did not skip taskGuide/relatedFiles:\n%s", sumText.String())
	}
}

func TestNativeGroupAttachmentSingleReadVsPeerExcerpt(t *testing.T) {
	wsDir := t.TempDir()
	srcDir := filepath.Join(wsDir, "src")
	if err := os.MkdirAll(srcDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "app.go"), []byte("package src\nfunc A() {}\nfunc B() {}\nfunc C() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(srcDir, "peer.go"), []byte("package src\nfunc PeerOne() {}\nfunc PeerTwo() {}\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	cfg := testNativeConfig("anthropic", "claude-sonnet-4-5")
	cfg.AgentSecrets = map[string]string{"anthropic": "sk-test"}
	noRepo := false
	cfg.NativeAgent.EnableRepoMap = &noRepo

	m := NewWorkspaceManager(ManagerOptions{
		Root:        wsDir,
		Config:      cfg,
		InboxPath:   filepath.Join(wsDir, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	t.Cleanup(m.Close)

	var (
		humanEditResult string
		peerEditResult  string
		peerEditIsErr   bool
	)
	emitToolCall := func(emit func(llm.StreamEvent), callID, name string, input map[string]any) {
		raw, _ := json.Marshal(input)
		emit(llm.StreamEvent{Kind: llm.EventToolCallStart, ToolCallID: callID, ToolName: name})
		emit(llm.StreamEvent{Kind: llm.EventToolCallDone, ToolCallID: callID, ToolName: name, Args: raw})
	}
	lastToolResult := func(msgs []llm.Message) (string, bool) {
		for i := len(msgs) - 1; i >= 0; i-- {
			for _, part := range msgs[i].Parts {
				if part.Type == "tool_result" {
					return part.Text, part.IsError
				}
			}
		}
		return "", false
	}

	prov := &dedupCaptureProvider{
		handlers: []func(llm.StreamRequest, func(llm.StreamEvent)) (llm.Usage, string, error){
			// Call 0: Human turn -> inspect workspace reference & edit src/app.go without calling Read first.
			func(_ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				emitToolCall(emit, "c1", "Edit", map[string]any{
					"file_path":  "src/app.go",
					"old_string": "func B() {}",
					"new_string": "func BUpdated() {}",
				})
				return llm.Usage{InputTokens: 50, OutputTokens: 15}, "tool_use", nil
			},
			// Call 1: Capture human Edit tool_result.
			func(req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				humanEditResult, _ = lastToolResult(req.Messages)
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "human edited"})
				return llm.Usage{InputTokens: 60, OutputTokens: 10}, "end_turn", nil
			},
			// Call 2: Peer-agent turn -> try editing src/peer.go without reading it first.
			func(_ llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				emitToolCall(emit, "c2", "Edit", map[string]any{
					"file_path":  "src/peer.go",
					"old_string": "func PeerOne() {}",
					"new_string": "func PeerUpdated() {}",
				})
				return llm.Usage{InputTokens: 50, OutputTokens: 15}, "tool_use", nil
			},
			// Call 3: Capture peer Edit tool_result (must fail read-before-edit).
			func(req llm.StreamRequest, emit func(llm.StreamEvent)) (llm.Usage, string, error) {
				peerEditResult, peerEditIsErr = lastToolResult(req.Messages)
				emit(llm.StreamEvent{Kind: llm.EventTextDelta, Text: "peer checked"})
				return llm.Usage{InputTokens: 60, OutputTokens: 10}, "end_turn", nil
			},
		},
	}

	p := m.ActiveWorkspace().ActivePane()
	p.Agent.SetProviderFactory(func(string, config.LLMProviderConfig, string, string) (llm.Provider, error) {
		return prov, nil
	})

	e, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.Store().CreateGroup("attach-read", "", m.ActiveWorkspace().ID, group.DefaultPolicy())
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
	if _, err := e.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "bob",
		AgentID: "codex",
		PaneUID: "pn_bob",
		Admin:   true,
	}, false); err != nil {
		t.Fatal(err)
	}

	// 1. Human attachment: single read via referenceContext with :L2-L3, metadata-only in <referenced_files>, credits s.reads.
	hPost, err := e.PostMessage(group.PostInput{
		GroupRef: g.ID,
		Body:     "@dodo inspect @src/app.go:L2-L3",
	})
	if err != nil {
		t.Fatal(err)
	}
	hDisp := waitDispatchTerminal(t, e, hPost.Dispatches[0].ID)
	if hDisp.Status != group.DispatchReplied {
		t.Fatalf("human dispatch failed: %+v", hDisp)
	}
	waitPaneIdle(t, p.Agent)

	// 2. Peer-agent attachment: NO focusPaths/referenceContext, excerpt in <referenced_files>, s.reads NOT credited.
	pPost, err := e.PostMessage(group.PostInput{
		GroupRef:      g.ID,
		SenderType:    group.SenderAgent,
		SenderAlias:   "bob",
		SenderPaneUID: "pn_bob",
		HandoffTo:     []string{"dodo"},
		Body:          "@dodo check @src/peer.go:L1-L2",
	})
	if err != nil {
		t.Fatal(err)
	}
	pDisp := waitDispatchTerminal(t, e, pPost.Dispatches[0].ID)
	if pDisp.Status != group.DispatchReplied {
		t.Fatalf("peer dispatch failed: %+v", pDisp)
	}
	waitPaneIdle(t, p.Agent)

	reqs := prov.snapshotReqs()
	if len(reqs) != 4 {
		t.Fatalf("expected 4 LLM calls, got %d", len(reqs))
	}

	// Verify human turn prompt parts.
	var hJoined strings.Builder
	for _, part := range reqs[0].Messages[0].Parts {
		hJoined.WriteString(part.Text)
		hJoined.WriteByte('\n')
	}
	hPrompt := hJoined.String()
	if !strings.Contains(hPrompt, `Workspace reference "src/app.go:L2-L3"`) || !strings.Contains(hPrompt, "2\tfunc A() {}") || !strings.Contains(hPrompt, "3\tfunc B() {}") {
		t.Fatalf("missing ranged Workspace reference for src/app.go:L2-L3:\n%s", hPrompt)
	}
	if strings.Contains(hPrompt, "func C() {}") {
		t.Fatalf("ranged reference leaked line 4 outside :L2-L3:\n%s", hPrompt)
	}
	refStart := strings.Index(hPrompt, `<referenced_files untrusted="true">`)
	refEnd := strings.Index(hPrompt, "</referenced_files>")
	if refStart < 0 || refEnd < refStart {
		t.Fatalf("missing <referenced_files untrusted=\"true\"> block:\n%s", hPrompt)
	}
	refBlock := hPrompt[refStart : refEnd+len("</referenced_files>")]
	if !strings.Contains(refBlock, `<file path="src/app.go" lines="2-3" />`) {
		t.Fatalf("expected metadata-only <file path=\"src/app.go\" lines=\"2-3\" />:\n%s", refBlock)
	}
	if strings.Contains(refBlock, "func A()") || strings.Contains(refBlock, "func B()") {
		t.Fatalf("human <referenced_files> duplicated file body:\n%s", refBlock)
	}
	if !strings.Contains(humanEditResult, "Edited src/app.go") {
		t.Fatalf("expected Edit on human-referenced src/app.go to succeed (s.reads populated), got %q", humanEditResult)
	}

	// Verify peer turn prompt parts.
	peerTurnMsg := reqs[2].Messages[len(reqs[2].Messages)-1]
	var pJoined strings.Builder
	for _, part := range peerTurnMsg.Parts {
		pJoined.WriteString(part.Text)
		pJoined.WriteByte('\n')
	}
	pPrompt := pJoined.String()
	if strings.Contains(pPrompt, `Workspace reference "src/peer.go`) {
		t.Fatalf("peer-agent attachment must NOT trigger referenceContext:\n%s", pPrompt)
	}
	if !strings.Contains(pPrompt, `<referenced_files untrusted="true">`) || !strings.Contains(pPrompt, "2: func PeerOne() {}") {
		t.Fatalf("expected peer-agent attachment excerpt in <referenced_files untrusted=\"true\">:\n%s", pPrompt)
	}
	if !peerEditIsErr || !strings.Contains(peerEditResult, "has not been read yet") {
		t.Fatalf("expected Edit on peer-referenced src/peer.go to fail read-before-edit check, got isErr=%v text=%q", peerEditIsErr, peerEditResult)
	}
}

func TestWarmSessionContextMessagesDedup(t *testing.T) {
	m, e, g := groupFixture(t)
	alice := group.Member{}
	bob := group.Member{}
	members, err := e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, mem := range members {
		switch mem.Alias {
		case "alice":
			alice = mem
		case "bob":
			bob = mem
		}
	}

	// Round 1: human root -> alice replies -> bob replies -> human follow-up replying to root.
	root, err := e.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		Body:       "@alice @bob ROOT_QUESTION",
	})
	if err != nil || len(root.Dispatches) != 2 {
		t.Fatalf("root=%+v err=%v", root, err)
	}
	if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: root.Dispatches[0].ID, Body: "ALICE_TURN1_REPLY"}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: root.Dispatches[1].ID, Body: "BOB_UNSEEN_PEER_REPLY"}); err != nil {
		t.Fatal(err)
	}
	followup, err := e.PostMessage(group.PostInput{
		GroupRef:   g.ID,
		SenderType: group.SenderHuman,
		ReplyToRef: root.Message.Code,
		Body:       "@alice follow up question",
	})
	if err != nil {
		t.Fatal(err)
	}

	hasSeq := func(msgs []group.Message, seq int64) bool {
		for _, msg := range msgs {
			if msg.GroupSeq == seq {
				return true
			}
		}
		return false
	}

	// WarmSession=true omits root (already seen in Turn 1) while delivering bob's unseen peer reply.
	warmMsgs, err := e.Store().ContextMessagesWithOptions(g.ID, alice, followup.Message, g.Policy, group.ContextMessagesOptions{WarmSession: true})
	if err != nil {
		t.Fatal(err)
	}
	if hasSeq(warmMsgs, root.Message.GroupSeq) {
		t.Fatalf("expected WarmSession=true to omit round root #%d, got %+v", root.Message.GroupSeq, warmMsgs)
	}
	bobReplySeq := root.Dispatches[1].ReplyMsgSeq
	if bobReplySeq == 0 {
		// Look up bob's reply message seq.
		r, err := e.Store().Round(g.ID, root.Message.Code)
		if err != nil {
			t.Fatal(err)
		}
		for _, msg := range r.Messages {
			if msg.SenderAlias == "bob" {
				bobReplySeq = msg.GroupSeq
			}
		}
	}
	if !hasSeq(warmMsgs, bobReplySeq) {
		t.Fatalf("expected WarmSession=true to still deliver unseen peer reply #%d, got %+v", bobReplySeq, warmMsgs)
	}

	// WarmSession=false (cold / compacted) replays the round root.
	coldMsgs, err := e.Store().ContextMessagesWithOptions(g.ID, alice, followup.Message, g.Policy, group.ContextMessagesOptions{WarmSession: false})
	if err != nil {
		t.Fatal(err)
	}
	if !hasSeq(coldMsgs, root.Message.GroupSeq) {
		t.Fatalf("expected WarmSession=false to replay round root #%d, got %+v", root.Message.GroupSeq, coldMsgs)
	}

	// Sequential mode: earlier peer reply already seen by bob before bob's Turn 1 reply stays omitted when WarmSession=true.
	seqPol := g.Policy
	seqPol.DispatchMode = group.DispatchModeSequential
	gSeq, err := e.Store().CreateGroup("seq-warm", "", 1, seqPol)
	if err != nil {
		t.Fatal(err)
	}
	seqAlice, err := e.Store().AddMember(group.Member{GroupID: gSeq.ID, Alias: "alice", AgentID: "claude", PaneUID: "pn_sa"}, false)
	if err != nil {
		t.Fatal(err)
	}
	seqBob, err := e.Store().AddMember(group.Member{GroupID: gSeq.ID, Alias: "bob", AgentID: "codex", PaneUID: "pn_sb"}, false)
	if err != nil {
		t.Fatal(err)
	}
	seqRoot, err := e.PostMessage(group.PostInput{GroupRef: gSeq.ID, Body: "@alice @bob seq root"})
	if err != nil || len(seqRoot.Dispatches) != 2 {
		t.Fatalf("seqRoot=%+v err=%v", seqRoot, err)
	}
	if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: seqRoot.Dispatches[0].ID, Body: "seq alice first"}); err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: seqRoot.Dispatches[1].ID, Body: "seq bob second"}); err != nil {
		t.Fatal(err)
	}
	seqFollow, err := e.PostMessage(group.PostInput{GroupRef: gSeq.ID, ReplyToRef: seqRoot.Message.Code, Body: "@bob sequential followup"})
	if err != nil {
		t.Fatal(err)
	}
	seqRound, err := e.Store().Round(gSeq.ID, seqRoot.Message.Code)
	if err != nil {
		t.Fatal(err)
	}
	var seqAliceReplySeq int64
	for _, msg := range seqRound.Messages {
		if msg.SenderAlias == seqAlice.Alias {
			seqAliceReplySeq = msg.GroupSeq
		}
	}
	seqWarm, err := e.Store().ContextMessagesWithOptions(gSeq.ID, seqBob, seqFollow.Message, seqPol, group.ContextMessagesOptions{WarmSession: true})
	if err != nil {
		t.Fatal(err)
	}
	if hasSeq(seqWarm, seqRoot.Message.GroupSeq) || hasSeq(seqWarm, seqAliceReplySeq) {
		t.Fatalf("expected sequential warm follow-up to omit root (#%d) and already-seen peer reply (#%d), got %+v",
			seqRoot.Message.GroupSeq, seqAliceReplySeq, seqWarm)
	}
	seqMembers, err := e.Store().ListMembers(gSeq.ID)
	if err != nil {
		t.Fatal(err)
	}
	m.Groups().Dispatcher().RecordSettledSession(gSeq.ID, seqBob.ID, seqBob.PaneUID, "s-seq", "d-seq")
	seqEnv, _, _ := m.Groups().Dispatcher().BuildContextEnvelopeWithOptions(gSeq, seqMembers, seqBob, seqFollow.Message, seqFollow.Dispatches[0], false, false)
	if strings.Contains(seqEnv, "seq alice first") || strings.Contains(seqEnv, "seq root") || strings.Contains(seqEnv, "seq bob second") {
		t.Fatalf("sequential warm envelope unexpectedly replayed prior turn history:\n%s", seqEnv)
	}
	_ = bob
}

func TestInlineEchoMarkerAndAGYNoTriggerLineDuplication(t *testing.T) {
	m, e, g := groupFixture(t)
	wsID := m.ActiveWorkspace().ID
	pane, _ := m.Layouts().newTabIn(wsID, PaneTerminal, false, terminalSpawnOpts{})
	backend := newGroupTestBackend("agy", 7171)
	sess, err := terminal.StartBackendWithOptions(backend, terminal.StartOptions{Width: 100, Height: 30, DirectProgram: true})
	if err != nil {
		t.Fatal(err)
	}
	tab := pane.ActiveTerminal()
	tab.VTMu.Lock()
	tab.Session = sess
	sess.Feed([]byte("\x1b[?2004h\x1b[2J\x1b[H> "))
	tab.VTMu.Unlock()

	mem, err := e.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "agy",
		AgentID: "agy",
		Source:  group.SourceSpawned,
		PaneUID: pane.UID,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	d := m.Groups().Dispatcher()
	d.BindTerminal(mem.ID, grouporch.TerminalBinding{UID: pane.UID, Session: sess})

	bodySecret := "UNIQUE_TRIGGER_BODY_NO_ECHO_REPEAT"
	post, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@agy " + bodySecret})
	if err != nil || len(post.Dispatches) != 1 {
		t.Fatalf("post=%+v err=%v", post, err)
	}
	dsp := post.Dispatches[0]

	// 1. Verify buildInlineEchoMarker omits trigger.Body and extracts PTY reply cleanly.
	marker := groupctx.BuildInlineEchoMarker(g, post.Message, dsp)
	if strings.Contains(marker, bodySecret) {
		t.Fatalf("buildInlineEchoMarker must not repeat trigger.Body: %q", marker)
	}
	if !strings.Contains(marker, g.Name) || !strings.Contains(marker, post.Message.Code) || !strings.Contains(marker, dsp.ID) {
		t.Fatalf("buildInlineEchoMarker missing required identifiers: %q", marker)
	}
	before := ">"
	after := "> <group_context>...</group_context>\n" + marker + "\nConcise PTY answer.\n>"
	if got := ExtractPTYReplyDelta(before, after, marker); got != "Concise PTY answer." {
		t.Fatalf("ExtractPTYReplyDelta with inline echo marker = %q, want %q", got, "Concise PTY answer.")
	}

	// 2. Verify agy non-hook runJob sends envelope without appending triggerLine.
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	done := make(chan struct{})
	go func() {
		defer close(done)
		d.RunJobForTest(grouporch.DispatchJob{Ctx: ctx, Group: g, Trigger: post.Message, Dispatch: dsp})
	}()
	for {
		cur, _ := e.Store().GetDispatch(dsp.ID)
		if cur.Status == group.DispatchWorking {
			break
		}
		if ctx.Err() != nil || group.IsTerminalDispatchStatus(cur.Status) {
			t.Fatalf("agy dispatch failed to start: %+v", cur)
		}
		time.Sleep(10 * time.Millisecond)
	}
	sent := backend.String()
	trigLine := groupctx.BuildCompactTriggerLine(g, post.Message, dsp, mem)
	if !strings.Contains(sent, "BEGIN-"+dsp.ID) {
		t.Fatalf("expected BEGIN marker in agy PTY input:\n%s", sent)
	}
	if strings.Contains(sent, trigLine) {
		t.Fatalf("agy non-hook payload duplicated triggerLine:\n%s", sent)
	}
	if strings.Count(sent, bodySecret) != 1 {
		t.Fatalf("expected trigger.Body exactly once in agy payload, got %d:\n%s", strings.Count(sent, bodySecret), sent)
	}

	tab.VTMu.Lock()
	sess.Feed([]byte("BEGIN-" + dsp.ID + "\r\n\r\nAGY reply ok\r\n\r\nEND-" + dsp.ID + "\r\n> "))
	tab.VTMu.Unlock()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("timed out waiting for agy runJob to settle")
	}
	settled := waitDispatchTerminal(t, e, dsp.ID)
	if settled.Status != group.DispatchReplied {
		t.Fatalf("expected agy dispatch replied, got %+v", settled)
	}
}

type capturingOptionsGroupRunner struct {
	waitingGroupRunner
	ctrl *AgentController
	mu   sync.Mutex
	opts []harness.PromptOptions
}

func (r *capturingOptionsGroupRunner) SendWithOptions(_ context.Context, _ string, opts harness.PromptOptions) error {
	r.mu.Lock()
	r.opts = append(r.opts, opts)
	r.mu.Unlock()
	if r.ctrl != nil {
		r.ctrl.AppendItemForTest(TranscriptItem{Kind: ItemAssistant, Text: "ok", Finished: true})
	}
	return nil
}

func (r *capturingOptionsGroupRunner) Send(_ context.Context, _ string, focusPaths []string) error {
	r.mu.Lock()
	r.opts = append(r.opts, harness.PromptOptions{FocusPaths: focusPaths})
	r.mu.Unlock()
	return nil
}

func TestNativeLifecycleSwitchResumeRewindClearDigest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)

	wsDir := t.TempDir()
	cfg := testNativeConfig("anthropic", "claude-sonnet-4-5")
	cfg.AgentSecrets = map[string]string{"anthropic": "sk-test"}
	noRepo := false
	cfg.NativeAgent.EnableRepoMap = &noRepo

	m := NewWorkspaceManager(ManagerOptions{
		Root:        wsDir,
		Config:      cfg,
		InboxPath:   filepath.Join(wsDir, "inbox.jsonl"),
		SkipTermPTY: true,
	})
	t.Cleanup(m.Close)

	e, err := m.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	g, err := e.Store().CreateGroup("lifecycle", "Track lifecycle invalidation", m.ActiveWorkspace().ID, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}

	ws := m.ActiveWorkspace()
	attachedPane := ws.ActivePane()
	attachedProv := &dedupCaptureProvider{}
	attachedPane.Agent.SetProviderFactory(func(string, config.LLMProviderConfig, string, string) (llm.Provider, error) {
		return attachedProv, nil
	})
	attachedMem, err := m.AddGroupMember(t.Context(), group.AddMemberRequest{
		Group:  g.ID,
		Pane:   attachedPane.UID,
		Alias:  "attached",
		Source: group.SourceAttached,
	})
	if err != nil {
		t.Fatal(err)
	}

	// Turn 1 on attached pane so a persisted session & RewindPoint exist.
	post1, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@attached turn one"})
	if err != nil {
		t.Fatal(err)
	}
	if disp := waitDispatchTerminal(t, e, post1.Dispatches[0].ID); disp.Status != group.DispatchReplied {
		t.Fatalf("attached turn 1 failed: %+v", disp)
	}
	waitPaneIdle(t, attachedPane.Agent)

	d := m.Groups().Dispatcher()
	attachedSessID := attachedPane.Agent.SessionID()
	if attachedSessID == "" {
		t.Fatal("expected non-empty SessionID after Turn 1")
	}

	// 1. RewindToPoint clears group session digest.
	pts := attachedPane.Agent.ListRewindPoints()
	if len(pts) == 0 {
		t.Fatal("expected at least 1 rewind point")
	}
	d.RecordSettledSession(g.ID, attachedMem.ID, attachedPane.UID, "s-rewind", "d-rewind")
	if _, err := attachedPane.Agent.RewindToPoint(t.Context(), pts[0], false); err != nil {
		t.Fatalf("RewindToPoint: %v", err)
	}
	if _, ok := d.SessionDigest(attachedMem.ID, attachedPane.UID); ok {
		t.Fatal("expected RewindToPoint to clear group session digest")
	}

	// 2. ResumeSession clears group session digest.
	d.RecordSettledSession(g.ID, attachedMem.ID, attachedPane.UID, "s-resume", "d-resume")
	if err := attachedPane.Agent.ResumeSession(attachedSessID); err != nil {
		t.Fatalf("ResumeSession: %v", err)
	}
	if _, ok := d.SessionDigest(attachedMem.ID, attachedPane.UID); ok {
		t.Fatal("expected ResumeSession to clear group session digest")
	}

	// 3. SwitchAgent clears group session digest.
	d.RecordSettledSession(g.ID, attachedMem.ID, attachedPane.UID, "s-switch", "d-switch")
	if err := attachedPane.Agent.SwitchAgent(config.NativeAgentID); err != nil {
		t.Fatalf("SwitchAgent: %v", err)
	}
	if _, ok := d.SessionDigest(attachedMem.ID, attachedPane.UID); ok {
		t.Fatal("expected SwitchAgent to clear group session digest")
	}

	// 4. Spawned pane: ResumeSession clears digest WITHOUT wiping saved NativeSessionID, whereas SwitchAgent clears both.
	spawnedPane, _ := m.Layouts().newTabIn(ws.ID, PaneAgent, false, terminalSpawnOpts{})
	spawnedProv := &dedupCaptureProvider{}
	spawnedPane.Agent.SetProviderFactory(func(string, config.LLMProviderConfig, string, string) (llm.Provider, error) {
		return spawnedProv, nil
	})
	spawnedMem, err := e.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "spawned",
		AgentID: config.NativeAgentID,
		Source:  group.SourceSpawned,
		PaneUID: spawnedPane.UID,
	}, false)
	if err != nil {
		t.Fatal(err)
	}
	grouporch.BindGroupSession(e.Store(), d, spawnedMem, spawnedPane.UID, paneKindToGroupOrch(spawnedPane.Kind), spawnedPane.Agent)

	post2, err := e.PostMessage(group.PostInput{GroupRef: g.ID, Body: "@spawned turn one"})
	if err != nil {
		t.Fatal(err)
	}
	if disp := waitDispatchTerminal(t, e, post2.Dispatches[0].ID); disp.Status != group.DispatchReplied {
		t.Fatalf("spawned turn 1 failed: %+v", disp)
	}
	waitPaneIdle(t, spawnedPane.Agent)

	spawnedSessID := spawnedPane.Agent.SessionID()
	if spawnedSessID == "" {
		t.Fatal("expected non-empty spawned SessionID")
	}
	d.RecordSettledSession(g.ID, spawnedMem.ID, spawnedPane.UID, "s-sp-resume", "d-sp-resume")
	if err := spawnedPane.Agent.ResumeSession(spawnedSessID); err != nil {
		t.Fatalf("spawned ResumeSession: %v", err)
	}
	if _, ok := d.SessionDigest(spawnedMem.ID, spawnedPane.UID); ok {
		t.Fatal("expected spawned ResumeSession to clear group session digest")
	}
	memState, err := e.Store().MemberMemory(spawnedMem.ID)
	if err != nil {
		t.Fatal(err)
	}
	if memState.NativeSession != spawnedSessID {
		t.Fatalf("ResumeSession wiped saved NativeSession: got %q, want %q", memState.NativeSession, spawnedSessID)
	}

	d.RecordSettledSession(g.ID, spawnedMem.ID, spawnedPane.UID, "s-sp-switch", "d-sp-switch")
	if err := spawnedPane.Agent.SwitchAgent(config.NativeAgentID); err != nil {
		t.Fatalf("spawned SwitchAgent: %v", err)
	}
	if _, ok := d.SessionDigest(spawnedMem.ID, spawnedPane.UID); ok {
		t.Fatal("expected spawned SwitchAgent to clear group session digest")
	}
	memStateAfterSwitch, err := e.Store().MemberMemory(spawnedMem.ID)
	if err != nil {
		t.Fatal(err)
	}
	if memStateAfterSwitch.NativeSession != "" {
		t.Fatalf("expected SwitchAgent to clear saved NativeSession, still got %q", memStateAfterSwitch.NativeSession)
	}
}

func TestGroupFocusPathsWithRangesEdgeCases(t *testing.T) {
	wsRoot := t.TempDir()
	if err := os.MkdirAll(filepath.Join(wsRoot, "src"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsRoot, "src/app.go"), []byte("package src\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsRoot, "other.go"), []byte("package main\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsRoot, ".env"), []byte("SECRET=1\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wsRoot, ".env:L1"), []byte("decoy\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(wsRoot, "src/app.go"), filepath.Join(wsRoot, "alias_app.go")); err != nil {
		t.Fatal(err)
	}

	got := groupctx.FocusPathsWithRanges(wsRoot, []group.FileRef{
		{Path: "src/app.go", StartLine: 100000001, EndLine: 100000005}, // invalid StartLine > 100000000 -> skipped (NOT whole-file)
		{Path: "src/app.go", StartLine: 10, EndLine: 20},
		{Path: "src/app.go", StartLine: 80, EndLine: 90},
		{Path: "alias_app.go"},                               // whole-file symlink alias after ranged ref -> deduplicated
		{Path: "other.go", StartLine: 5, EndLine: 100000500}, // EndLine > 100000000 -> clamped to 100000000
		{Path: ".env", StartLine: 1, EndLine: 1},
		{Path: ".env:L1", StartLine: 1, EndLine: 1},
		{Path: ".env:L1-L5", StartLine: 1, EndLine: 5},
	})
	want := []string{
		"src/app.go:L10-L20",
		"src/app.go:L80-L90",
		"other.go:L5-L100000000",
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("groupFocusPathsWithRanges mismatch:\ngot:  %#v\nwant: %#v", got, want)
	}
}

func TestRunNativeIntentCallbackSkipsHints(t *testing.T) {
	m := newTestGroupManager(t, t.TempDir())
	orig, d, err := m.Groups().groupEngine()
	if err != nil {
		t.Fatal(err)
	}
	e := group.NewEngine(orig.Store(), nil)
	g, err := e.Store().CreateGroup("cb-hints", "", m.ActiveWorkspace().ID, group.DefaultPolicy())
	if err != nil {
		t.Fatal(err)
	}
	p := m.ActiveWorkspace().ActivePane()
	runner := &capturingOptionsGroupRunner{ctrl: p.Agent}
	p.Agent.SetRunnerForTest(runner, "local", "test")

	if _, err := e.Store().AddMember(group.Member{
		GroupID: g.ID,
		Alias:   "dodo",
		AgentID: config.NativeAgentID,
		Source:  group.SourceAttached,
		PaneUID: p.UID,
	}, false); err != nil {
		t.Fatal(err)
	}
	post, err := e.PostMessage(group.PostInput{
		GroupRef: g.ID,
		Body:     "@dodo Delegated batch completed: fix AlphaTarget",
	})
	if err != nil || len(post.Dispatches) != 1 {
		t.Fatalf("post=%+v err=%v", post, err)
	}
	cbMsg := post.Message
	cbMsg.SenderType = group.SenderSystem
	cbMsg.Intent = group.IntentCallback
	d.RunNativeForTest(t.Context(), p.Agent, grouporch.DispatchJob{
		Ctx:      t.Context(),
		Group:    g,
		Trigger:  cbMsg,
		Dispatch: post.Dispatches[0],
	}, "<group_context/>", 5*time.Second)

	disp := waitDispatchTerminal(t, e, post.Dispatches[0].ID)
	if disp.Status != group.DispatchReplied {
		t.Fatalf("callback dispatch failed: %+v", disp)
	}
	waitPaneIdle(t, p.Agent)

	runner.mu.Lock()
	defer runner.mu.Unlock()
	if len(runner.opts) != 1 {
		t.Fatalf("expected 1 SendWithOptions call, got %d", len(runner.opts))
	}
	got := runner.opts[0]
	if !got.SkipTaskGuide || !got.SkipRelatedFiles {
		t.Fatalf("expected SkipTaskGuide=true and SkipRelatedFiles=true for IntentCallback, got %+v", got)
	}
}
