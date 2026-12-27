package group_test

import (
	"context"
	"os"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"testing"
	"time"

	"dodo/internal/appport"
	"dodo/internal/ui/pane"
	"dodo/internal/ui/panes/group"
	"dodo/internal/ui/runtime"
	"dodo/internal/ui/theme"

	"github.com/gdamore/tcell/v3"
)

// parityMockPort extends wave3bFullPort with round dispatches, clear reset count,
// wake/hide/compact tracking, and create-group tracking.
type wakeCall struct {
	groupRef string
	aliases  []string
	hidden   *bool
}

type parityMockPort struct {
	wave3bFullPort
	roundResp      appport.GroupRound
	roundDecisions []appport.GroupMessageSummary
	clearResets    int
	createdReqs    []appport.GroupCreateRequest
	wakeCalls      []wakeCall
}

func (p *parityMockPort) GetGroupRound(_ context.Context, _ string, _ string) (appport.GroupRound, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if p.roundResp.Root > 0 || len(p.roundResp.Messages) > 0 || len(p.roundResp.Dispatches) > 0 {
		return p.roundResp, nil
	}
	return appport.GroupRound{
		Root:       1,
		Messages:   append([]appport.GroupMessageSummary(nil), p.messages...),
		Dispatches: append([]appport.GroupDispatch(nil), p.dispatches...),
	}, nil
}

func (p *parityMockPort) ListGroupDecisions(_ context.Context, _, _ string, _ int, _ bool) ([]appport.GroupMessageSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.roundDecisions) > 0 {
		return append([]appport.GroupMessageSummary(nil), p.roundDecisions...), nil
	}
	var out []appport.GroupMessageSummary
	for _, msg := range p.messages {
		if msg.Intent == "decision" {
			out = append(out, msg)
		}
	}
	return out, nil
}

func (p *parityMockPort) ClearGroup(_ context.Context, _ string) (int, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.messages = nil
	resets := p.clearResets
	if resets == 0 {
		resets = len(p.members)
	}
	return resets, nil
}

func (p *parityMockPort) CreateGroup(_ context.Context, req appport.GroupCreateRequest) (appport.GroupSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.createdReqs = append(p.createdReqs, req)
	g := appport.GroupSummary{ID: "g-new-" + req.Name, Name: req.Name, Topic: req.Topic}
	p.groups = append(p.groups, g)
	return g, nil
}

func (p *parityMockPort) WakeGroupMembersWithOpts(_ context.Context, groupRef string, aliases []string, hidden *bool) (appport.GroupWakeResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.wakeCalls = append(p.wakeCalls, wakeCall{groupRef: groupRef, aliases: append([]string(nil), aliases...), hidden: hidden})
	return appport.GroupWakeResult{
		Woken:         []appport.GroupMemberSummary{{Alias: "codex"}},
		AlreadyOnline: 1,
	}, nil
}

func newParityHarness(t *testing.T, fp *parityMockPort, w, h int) (*group.Model, *runtime.TestHarness) {
	t.Helper()
	m := group.New("pn-par", 1, fp, fp, fp)
	ad := &grpAdapter{
		m: m,
		ctx: pane.Context{
			PaneUID: "pn-par", WorkspaceID: 1, Focused: true, Width: w, Height: h, Theme: theme.DarkTheme(),
		},
	}
	th := runtime.NewTestHarness(ad, w, h)
	th.DrainCmds(context.Background())
	return m, th
}

func TestP0PrivilegeEffortAndCustomModelCombo(t *testing.T) {
	ctx := context.Background()
	fp := &parityMockPort{
		wave3bFullPort: wave3bFullPort{
			groups: []appport.GroupSummary{{ID: "g1", Name: "arch", MemberCount: 1}},
			cands: []appport.GroupCandidate{
				{Kind: "spawnable", AgentID: "codex", DisplayName: "Codex CLI", SuggestedAlias: "codex1", BinaryPath: "/usr/bin/codex", Hooked: true},
				{Kind: "spawnable", AgentID: "gemini", DisplayName: "Gemini CLI", SuggestedAlias: "gem1", BinaryPath: "/usr/bin/gemini", SupportsHook: true},
				{Kind: "spawnable", AgentID: "opencode", DisplayName: "OpenCode", SuggestedAlias: "oc1", Unavailable: "binary not found in PATH"},
			},
			models: appport.GroupMemberModelsResult{
				Models: []string{"gpt-5.4", "o3"},
			},
		},
	}
	_, th := newParityHarness(t, fp, 120, 36)

	// Open /add Step 1: verify Launch · prefix, hooked/unhooked/unavailable badges, and unavailable toast.
	typeAndEnter(th, "/add")
	th.DrainCmds(ctx)
	th.Draw()
	v1 := th.ViewText()
	for _, want := range []string{"Launch · Codex CLI", "hooked", "Launch · Gemini CLI", "unhooked", "unavailab", "binary not found"} {
		if !strings.Contains(v1, want) {
			t.Fatalf("expected Add Step 1 to contain %q:\n%s", want, v1)
		}
	}

	// Selecting unavailable candidate shows warning toast and does NOT open step 2.
	th.SendKey(tcell.KeyDown, 0, tcell.ModNone)
	th.SendKey(tcell.KeyDown, 0, tcell.ModNone)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	th.Draw()
	if strings.Contains(th.ViewText(), "Configure Member") {
		t.Fatalf("expected unavailable candidate to block Step 2:\n%s", th.ViewText())
	}

	// Open /add again and pick Gemini (no reasoning effort options!).
	typeAndEnter(th, "/add")
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyDown, 0, tcell.ModNone)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	th.Draw()
	vGem := th.ViewText()
	if strings.Contains(vGem, "Reasoning Effort") {
		t.Fatalf("expected Gemini add form to omit unsupported Reasoning Effort field:\n%s", vGem)
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// Open /add and pick Codex: has dynamic privilege modes (full/workspace-write/read-only/default),
	// effort levels (incl. xhigh), and editable FieldCombo model that keeps custom model ID.
	typeAndEnter(th, "/add")
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	th.Draw()
	vCodex := th.ViewText()
	if !strings.Contains(vCodex, "Reasoning Effort") || !strings.Contains(vCodex, "Privilege Mode") {
		t.Fatalf("expected Codex add form to show Reasoning Effort and Privilege Mode:\n%s", vCodex)
	}
	// Tab to model field (sections skipped: alias=0, role=1, model=2, effort=3, privilege=4).
	for i := 0; i < 2; i++ {
		th.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	}
	for _, r := range "custom-codex-v9" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	// Tab to effort -> Right x 5 (Default -> minimal -> low -> medium -> high -> xhigh).
	th.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	for i := 0; i < 5; i++ {
		th.SendKey(tcell.KeyRight, 0, tcell.ModNone)
	}
	// Tab to privilege -> Right once (full -> workspace-write).
	th.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	th.SendKey(tcell.KeyRight, 0, tcell.ModNone)
	th.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	th.DrainCmds(ctx)

	fp.mu.Lock()
	defer fp.mu.Unlock()
	if len(fp.addedMembers) != 1 {
		t.Fatalf("expected 1 added member, got %+v", fp.addedMembers)
	}
	got := fp.addedMembers[0]
	if got.ModelOverride != "custom-codex-v9" {
		t.Fatalf("expected custom model ID preserved, got %q", got.ModelOverride)
	}
	if got.ReasoningEffort != "xhigh" {
		t.Fatalf("expected xhigh effort for codex, got %q", got.ReasoningEffort)
	}
	if got.PrivilegeMode != "workspace-write" {
		t.Fatalf("expected workspace-write privilege mode for codex, got %q", got.PrivilegeMode)
	}
}

func TestP0FocusedRoundFollowUpIntentClassificationAndMultilineSearch(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	fp := &parityMockPort{
		wave3bFullPort: wave3bFullPort{
			groups: []appport.GroupSummary{{ID: "g1", Name: "arch", MemberCount: 2}},
			members: []appport.GroupMemberSummary{
				{ID: "m1", GroupID: "g1", Alias: "claude", AgentID: "claude", Status: "online"},
				{ID: "m2", GroupID: "g1", Alias: "codex", AgentID: "codex", Status: "online"},
			},
			messages: []appport.GroupMessageSummary{
				{Seq: 1, GroupSeq: 1, RoundSeq: 1, Code: "G-1", GroupID: "g1", SenderType: "human", SenderAlias: "you", Body: "Kickoff question\nwith secret-needle-line2", CreatedAt: now},
				{Seq: 2, GroupSeq: 2, RoundSeq: 1, Code: "G-2", GroupID: "g1", SenderType: "human", SenderAlias: "you", Intent: "summary", Body: "Summarize round 1", Mentions: []string{"claude"}, CreatedAt: now},
				{Seq: 3, GroupSeq: 3, RoundSeq: 1, Code: "G-3", GroupID: "g1", SenderType: "agent", SenderAlias: "claude", ReplyToCode: "G-2", Body: "Summary conclusion from claude", CreatedAt: now},
				{Seq: 4, GroupSeq: 4, RoundSeq: 1, Code: "G-4", GroupID: "g1", SenderType: "human", SenderAlias: "you", Intent: "critique", Body: "Critique round 1", CreatedAt: now},
				{Seq: 5, GroupSeq: 5, RoundSeq: 1, Code: "G-5", GroupID: "g1", SenderType: "agent", SenderAlias: "codex", ReplyToCode: "G-4", Body: "Critique feedback from codex", CreatedAt: now},
			},
		},
	}
	_, th := newParityHarness(t, fp, 120, 36)
	th.Draw()
	view := th.ViewText()

	// P0 #4: agent replies to /summarize & /critique classify as summary & critique badges and count in Key.
	if !strings.Contains(view, "◈ summary") || !strings.Contains(view, "⚑ critique") || !strings.Contains(view, "Key 1") {
		t.Fatalf("expected ◈ summary, ⚑ critique, and Key 1 in view:\n%s", view)
	}
	// Switching to Key scope includes BOTH summary (G-3) and its round root (G-1) via isKeyRoot.
	typeAndEnter(th, "/filter key")
	th.DrainCmds(ctx)
	th.Draw()
	vKey := th.ViewText()
	if !strings.Contains(vKey, "Summary conclusion from claude") || !strings.Contains(vKey, "Kickoff question") {
		t.Fatalf("expected Key filter to include summary + isKeyRoot G-1:\n%s", vKey)
	}
	if strings.Contains(vKey, "Critique feedback from codex") {
		t.Fatalf("expected Key filter to exclude critique reply:\n%s", vKey)
	}
	typeAndEnter(th, "/filter all")
	th.DrainCmds(ctx)

	// P0 #5: /search keeps multiline line-2 match visible in picker (Keywords includes full msg.Body).
	typeAndEnter(th, "/search secret-needle-line2")
	th.DrainCmds(ctx)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Kickoff question") {
		t.Fatalf("expected /search to retain multiline line-2 match:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// P0 #3: Focus Round #1 -> placeholder updates -> regular post & /any default ReplyTo="#1", /discuss keeps ReplyTo="".
	typeAndEnter(th, "/round #1")
	th.DrainCmds(ctx)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Follow up in Round #1") {
		t.Fatalf("expected focused round placeholder in composer:\n%s", th.ViewText())
	}
	typeAndEnter(th, "@claude follow up question")
	th.DrainCmds(ctx)
	typeAndEnter(th, "/any @claude @codex quick check")
	th.DrainCmds(ctx)
	typeAndEnter(th, "/discuss @claude @codex brand new topic")
	th.DrainCmds(ctx)

	fp.mu.Lock()
	defer fp.mu.Unlock()
	if len(fp.posts) != 3 {
		t.Fatalf("expected 3 posts, got %+v", fp.posts)
	}
	if fp.posts[0].ReplyTo != "#1" {
		t.Fatalf("regular post ReplyTo=%q, want #1", fp.posts[0].ReplyTo)
	}
	if fp.posts[1].ReplyTo != "#1" || !fp.posts[1].Any {
		t.Fatalf("/any post ReplyTo=%q Any=%v, want #1/true", fp.posts[1].ReplyTo, fp.posts[1].Any)
	}
	if fp.posts[2].ReplyTo != "" || !fp.posts[2].Discuss {
		t.Fatalf("/discuss post ReplyTo=%q Discuss=%v, want empty/true", fp.posts[2].ReplyTo, fp.posts[2].Discuss)
	}
}

func TestP1SlashAutocompletePolicyNarrowModalAndExportClear(t *testing.T) {
	ctx := context.Background()
	wsRoot := t.TempDir()
	fp := &parityMockPort{
		wave3bFullPort: wave3bFullPort{
			groups: []appport.GroupSummary{{
				ID: "g1", Name: "arch", MemberCount: 2,
				Policy: appport.GroupPolicy{
					DispatchMode:      "parallel",
					MaxAgentHops:      4,
					AutoAgentMentions: true,
				},
			}},
			members: []appport.GroupMemberSummary{
				{ID: "m1", GroupID: "g1", Alias: "claude", AgentID: "claude", Status: "online"},
				{ID: "m2", GroupID: "g1", Alias: "codex", AgentID: "codex", Status: "offline"},
			},
			messages: []appport.GroupMessageSummary{
				{Seq: 1, GroupSeq: 1, RoundSeq: 1, Code: "G-1", SenderType: "human", SenderAlias: "you", Body: "hello", CreatedAt: time.Now()},
			},
		},
		clearResets: 2,
	}
	m, th := newParityHarness(t, fp, 120, 36)
	m.SetWorkspaceRoot(wsRoot)

	// P1 #6 & P2 #22: Bare "/" shows 4 category headers; partial "/sto" + Enter completes "/stop " without executing.
	th.SendKey(tcell.KeyRune, '/', tcell.ModNone)
	th.Draw()
	vSlash := th.ViewText()
	for _, cat := range []string{"Chat & Dispatch", "Review & Decisions"} {
		if !strings.Contains(vSlash, cat) {
			t.Fatalf("expected bare / popup category header %q:\n%s", cat, vSlash)
		}
	}
	for _, r := range "sto" {
		th.SendKey(tcell.KeyRune, r, tcell.ModNone)
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	fp.mu.Lock()
	stoppedCount := len(fp.stoppedTargets)
	fp.mu.Unlock()
	if stoppedCount != 0 {
		t.Fatalf("partial /sto + Enter must NOT execute /stop, got stopped=%d", stoppedCount)
	}
	th.Draw()
	if !strings.Contains(th.ViewText(), "/stop") {
		t.Fatalf("expected /sto + Enter to complete /stop in composer:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyCtrlC, 0, tcell.ModCtrl)

	// P1 #7: Policy modal exposes all 6 previously missing fields and submits them.
	typeAndEnter(th, "/policy")
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyCtrlS, 0, tcell.ModCtrl)
	th.DrainCmds(ctx)
	fp.mu.Lock()
	if len(fp.policyPatches) != 1 {
		fp.mu.Unlock()
		t.Fatalf("expected 1 policy patch, got %d", len(fp.policyPatches))
	}
	patch := fp.policyPatches[0]
	fp.mu.Unlock()
	if patch.AutoAgentMentions == nil || patch.AllowAgentBroadcast == nil || patch.AllowAgentPass == nil ||
		patch.ReportBackOnHandoff == nil || patch.MaxReportBackWaves == nil || patch.RoundTimeoutSec == nil {
		t.Fatalf("expected all 6 restored policy fields in patch, got %+v", patch)
	}

	// P1 #13: Relative /export resolves against workspaceRoot and writes with 0o600 permissions.
	typeAndEnter(th, "/export notes/chat.md")
	th.DrainCmds(ctx)
	outPath := filepath.Join(wsRoot, "notes", "chat.md")
	st, err := os.Stat(outPath)
	if err != nil {
		t.Fatalf("expected relative export under workspaceRoot %s: %v", outPath, err)
	}
	if !st.Mode().IsRegular() || st.Size() == 0 {
		t.Fatal("expected a nonempty export file")
	}
	// Windows reports a synthesized mode without Unix owner bits.
	if perm := st.Mode().Perm(); goruntime.GOOS != "windows" && perm != 0o600 {
		t.Fatalf("expected 0600 permissions on exported file, got %04o", perm)
	}

	// P1 #12: /clear resets focused round and reports reset member count.
	typeAndEnter(th, "/round #1")
	th.DrainCmds(ctx)
	typeAndEnter(th, "/clear")
	th.DrainCmds(ctx)
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	th.DrainCmds(ctx)
	th.Draw()
	if strings.Contains(th.ViewText(), "Follow up in Round #1") {
		t.Fatalf("expected /clear to reset focusedRoundRef:\n%s", th.ViewText())
	}
	if !strings.Contains(th.ViewText(), "reset 2 member(s)") {
		t.Fatalf("expected /clear toast to mention reset count:\n%s", th.ViewText())
	}

	// P1 #8: Narrow pane (<56 cols) /members opens Manage Members modal (not Remove-only).
	_, thNarrow := newParityHarness(t, fp, 48, 24)
	typeAndEnter(thNarrow, "/members")
	thNarrow.DrainCmds(ctx)
	thNarrow.Draw()
	vNarrow := thNarrow.ViewText()
	if !strings.Contains(vNarrow, "Manage Members") || strings.Contains(vNarrow, "Remove Member") {
		t.Fatalf("expected narrow /members to open Manage Members modal:\n%s", vNarrow)
	}
}

func TestP1TaskDecisionsRetryFilteringBulkWakeHistoryAndParsers(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	fp := &parityMockPort{
		wave3bFullPort: wave3bFullPort{
			groups: []appport.GroupSummary{{ID: "g1", Name: "arch", MemberCount: 2}},
			members: []appport.GroupMemberSummary{
				{ID: "m1", GroupID: "g1", Alias: "claude", AgentID: "claude", Status: "online", Admin: true},
				{ID: "m2", GroupID: "g1", Alias: "codex", AgentID: "codex", Status: "offline"},
			},
			messages: []appport.GroupMessageSummary{
				{Seq: 1, GroupSeq: 1, RoundSeq: 1, Code: "G-1", SenderType: "human", SenderAlias: "you", Body: "Original human ask", CreatedAt: now},
				{Seq: 2, GroupSeq: 2, RoundSeq: 1, Code: "G-2", SenderType: "agent", SenderAlias: "claude", Body: "Agent handoff", CreatedAt: now},
			},
		},
		roundResp: appport.GroupRound{
			Root: 1,
			Messages: []appport.GroupMessageSummary{
				{Seq: 1, GroupSeq: 1, RoundSeq: 1, Code: "G-1", SenderType: "human", SenderAlias: "you", Body: "Original human ask", CreatedAt: now},
				{Seq: 2, GroupSeq: 2, RoundSeq: 1, Code: "G-2", SenderType: "agent", SenderAlias: "claude", Body: "Agent handoff", CreatedAt: now},
			},
			Dispatches: []appport.GroupDispatch{
				{ID: "d-human-fail", GroupID: "g1", TriggerMsgCode: "G-1", MemberID: "m2", MemberAlias: "codex", Status: "failed", ErrorText: "timeout"},
				{ID: "d-agent-fail", GroupID: "g1", TriggerMsgCode: "G-2", MemberID: "m1", MemberAlias: "claude", Status: "failed", ErrorText: "handoff fail"},
			},
		},
		roundDecisions: []appport.GroupMessageSummary{
			{Seq: 10, GroupSeq: 10, RoundSeq: 1, Code: "G-10", SenderType: "human", Intent: "decision", Body: "Use pure stdlib"},
		},
	}
	m, th := newParityHarness(t, fp, 120, 36)
	histFile := filepath.Join(t.TempDir(), "history.jsonl")
	m.SetHistoryPath(histFile)
	m.SetHistoryScope("ws-test-1")

	// P1 #10: /task with unknown alias is rejected; valid alias shows decision confirmation & sends decision attachment on Ctrl+D.
	typeAndEnter(th, "/task @nobody do thing")
	th.DrainCmds(ctx)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Unknown group member") {
		t.Fatalf("expected unknown member warning on /task:\n%s", th.ViewText())
	}
	typeAndEnter(th, "/task @codex implement parity")
	th.DrainCmds(ctx)
	th.Draw()
	vTask := th.ViewText()
	if !strings.Contains(vTask, "Start a separate worker?") || !strings.Contains(vTask, "Confirmed human /decision") || !strings.Contains(vTask, "Peer messages are never included") {
		t.Fatalf("expected /task confirm modal with decision option and boundary notice:\n%s", vTask)
	}
	th.SendKey(tcell.KeyRune, 'd', tcell.ModNone)
	th.DrainCmds(ctx)
	fp.mu.Lock()
	if len(fp.tasks) != 1 || fp.tasks[0].RequestID == "" || !strings.Contains(fp.tasks[0].Title, "Round #1") || !strings.Contains(fp.tasks[0].Spec, "Use pure stdlib") {
		fp.mu.Unlock()
		t.Fatalf("expected task with RequestID, Round #1 title, and attached decision, got %+v", fp.tasks)
	}
	fp.mu.Unlock()

	// P1 #11: /retry filters out agent handoff (d-agent-fail), leaves 1 human failure (d-human-fail),
	// skips picker and shows original trigger body in confirm modal!
	typeAndEnter(th, "/retry")
	th.DrainCmds(ctx)
	th.Draw()
	vRetry := th.ViewText()
	if !strings.Contains(vRetry, "Retry Dispatch") || !strings.Contains(vRetry, "Original human ask") {
		t.Fatalf("expected single human-triggered retry confirm with original trigger body:\n%s", vRetry)
	}
	th.SendKey(tcell.KeyRune, 'y', tcell.ModNone)
	th.DrainCmds(ctx)
	fp.mu.Lock()
	if len(fp.retried) != 1 || fp.retried[0] != "d-human-fail" {
		fp.mu.Unlock()
		t.Fatalf("expected retry of d-human-fail only, got %+v", fp.retried)
	}
	fp.mu.Unlock()

	// P1 #19: /decision comma-separated --supersede & /admin invalid arg validation.
	typeAndEnter(th, "/decision --supersede #1,#2 Adopt v2 API")
	th.DrainCmds(ctx)
	fp.mu.Lock()
	if len(fp.decisions) != 1 || len(fp.decisions[0].SupersedeRefs) != 2 || fp.decisions[0].Body != "Adopt v2 API" {
		fp.mu.Unlock()
		t.Fatalf("expected 2 supersede refs, got %+v", fp.decisions)
	}
	fp.mu.Unlock()

	typeAndEnter(th, "/admin @codex maybe")
	th.DrainCmds(ctx)
	fp.mu.Lock()
	updCount := len(fp.updatedMembers)
	fp.mu.Unlock()
	if updCount != 0 {
		t.Fatalf("invalid /admin arg 'maybe' must not update member, got %d calls", updCount)
	}

	// P1 #21: Bulk /wake forces hidden=true.
	typeAndEnter(th, "/wake")
	th.DrainCmds(ctx)
	fp.mu.Lock()
	if len(fp.wakeCalls) != 1 || fp.wakeCalls[0].hidden == nil || !*fp.wakeCalls[0].hidden {
		fp.mu.Unlock()
		t.Fatalf("expected bulk /wake to pass hidden=true, got %+v", fp.wakeCalls)
	}
	fp.mu.Unlock()

	// P1 #18: Ctrl+R opens persistent history picker containing submitted entries.
	th.SendKey(tcell.KeyCtrlR, 0, tcell.ModCtrl)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Prompt History") || !strings.Contains(th.ViewText(), "/wake") {
		t.Fatalf("expected Ctrl+R history picker with /wake:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)

	// P1 #18: Tab when popup closed focuses timeline, then g jumps to top.
	th.SendKey(tcell.KeyTab, 0, tcell.ModNone)
	th.SendKey(tcell.KeyRune, 'g', tcell.ModNone)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Original human ask") {
		t.Fatalf("expected Tab->timeline and g->top to display first message:\n%s", th.ViewText())
	}
}

func TestP2AutoCreateDefaultGroupAndPausedRoundsFocus(t *testing.T) {
	ctx := context.Background()
	// 0 groups on initial load auto-creates #general.
	fpEmpty := &parityMockPort{}
	_, _ = newParityHarness(t, fpEmpty, 100, 30)
	fpEmpty.mu.Lock()
	created := append([]appport.GroupCreateRequest(nil), fpEmpty.createdReqs...)
	fpEmpty.mu.Unlock()
	if len(created) != 1 || created[0].Name != "general" {
		t.Fatalf("expected initial 0-group load to auto-create #general, got %+v", created)
	}

	// Paused rounds picker focuses the chosen round instead of immediately calling ContinueGroupRound.
	fpPaused := &parityMockPort{
		wave3bFullPort: wave3bFullPort{
			groups: []appport.GroupSummary{{
				ID: "g1", Name: "arch",
				LoopGuard: appport.GroupLoopGuardState{
					Paused: true,
					Pending: []appport.GroupPendingTrigger{
						{RoundSeq: 1, Reason: "max hops"},
						{RoundSeq: 2, Reason: "max hops"},
					},
				},
			}},
		},
	}
	_, th := newParityHarness(t, fpPaused, 120, 30)
	typeAndEnter(th, "/continue")
	th.DrainCmds(ctx)
	th.Draw()
	if !strings.Contains(th.ViewText(), "Focus Loop-Guard Paused Round") {
		t.Fatalf("expected Paused Rounds picker for multiple paused rounds:\n%s", th.ViewText())
	}
	th.SendKey(tcell.KeyEnter, 0, tcell.ModNone)
	th.DrainCmds(ctx)
	fpPaused.mu.Lock()
	contCount := len(fpPaused.continued)
	fpPaused.mu.Unlock()
	if contCount != 0 {
		t.Fatalf("selecting from Paused Rounds picker should focus round first, not immediately resume (got %d continues)", contCount)
	}
}

type crossBranchGroupPort struct {
	parityMockPort
	searchResp []appport.GroupMessageSummary
	fileReqs   []appport.FilesTreeRequest
}

func (p *crossBranchGroupPort) SearchGroupMessages(_ context.Context, _, _ string, _ int) ([]appport.GroupMessageSummary, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	return append([]appport.GroupMessageSummary(nil), p.searchResp...), nil
}

func (p *crossBranchGroupPort) ListFilesTree(_ context.Context, req appport.FilesTreeRequest) (appport.FilesTreeResult, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.fileReqs = append(p.fileReqs, req)
	return appport.FilesTreeResult{Root: "/repo", Entries: append([]appport.FilesTreeEntry(nil), p.files...)}, nil
}

func TestCrossBranchSearchDisableLocalFilterAndFlatFilesTree(t *testing.T) {
	ctx := context.Background()
	now := time.Now()
	fp := &crossBranchGroupPort{
		parityMockPort: parityMockPort{
			wave3bFullPort: wave3bFullPort{
				groups: []appport.GroupSummary{{ID: "g1", Name: "arch", MemberCount: 1}},
				files: []appport.FilesTreeEntry{
					{Path: "/repo/pkg/deep/file.go", RelPath: "pkg/deep/file.go", Name: "pkg/deep/file.go"},
				},
			},
		},
		// Server returns ranked results whose bodies do NOT locally fuzzy-match the query string
		// (e.g. FTS stemmed/synonym or metadata rank) in specific server-chosen order [G-9, G-2].
		searchResp: []appport.GroupMessageSummary{
			{Seq: 9, GroupSeq: 9, RoundSeq: 2, Code: "G-9", GroupID: "g1", SenderAlias: "codex", Body: "Alpha ranked first by server", CreatedAt: now},
			{Seq: 2, GroupSeq: 2, RoundSeq: 1, Code: "G-2", GroupID: "g1", SenderAlias: "claude", Body: "Beta ranked second by server", CreatedAt: now},
		},
	}
	gm := group.New("pn-cb", 1, fp, fp, fp)
	ad := &grpAdapter{
		m: gm,
		ctx: pane.Context{
			PaneUID: "pn-cb", WorkspaceID: 1, Focused: true, Width: 120, Height: 36, Theme: theme.DarkTheme(),
		},
	}
	th := runtime.NewTestHarness(ad, 120, 36)
	th.DrainCmds(ctx)

	// 1. /search with DisableLocalFilter preserves server-ranked results verbatim even when query doesn't fuzzy-match body text.
	typeAndEnter(th, "/search zzz-server-synonym-query")
	th.DrainCmds(ctx)
	th.Draw()
	v := th.ViewText()
	idxFirst := strings.Index(v, "Alpha ranked first by server")
	idxSecond := strings.Index(v, "Beta ranked second by server")
	if idxFirst < 0 || idxSecond < 0 || idxFirst > idxSecond {
		t.Fatalf("expected DisableLocalFilter to preserve server-ranked results verbatim in order:\n%s", v)
	}
	if !gm.ClaimsCtrlP() {
		t.Fatal("expected Group pane to claim Ctrl+P while search modal is open")
	}
	th.SendKey(tcell.KeyEsc, 0, tcell.ModNone)
	if gm.ClaimsCtrlP() {
		t.Fatal("expected Group pane not to claim Ctrl+P after closing search modal")
	}

	// 2. Bare @ mention calls ListFilesTree with Flat=true for recursive workspace files.
	th.SendKey(tcell.KeyRune, '@', tcell.ModNone)
	th.DrainCmds(ctx)
	fp.mu.Lock()
	var sawFlat bool
	for _, req := range fp.fileReqs {
		if req.Flat {
			sawFlat = true
			break
		}
	}
	reqs := append([]appport.FilesTreeRequest(nil), fp.fileReqs...)
	fp.mu.Unlock()
	if !sawFlat {
		t.Fatalf("expected Group @ trigger to pass Flat=true to ListFilesTree, got %+v", reqs)
	}
	if vp := gm.SelectionViewport(); vp.W <= 0 || vp.H <= 0 || vp.H >= 36 {
		t.Fatalf("expected Group SelectionViewport clipped to timeline area, got %+v", vp)
	}
}

type zeroStopMockPort struct {
	*parityMockPort
}

func (z *zeroStopMockPort) StopGroup(_ context.Context, _ string) (int, error) { return 0, nil }
func (z *zeroStopMockPort) StopGroupDispatches(_ context.Context, _, _, _ string) ([]appport.GroupDispatch, error) {
	return nil, nil
}

func TestStopZeroDispatchesSilentAndInlineNoticeNotEscalated(t *testing.T) {
	ctx := context.Background()
	fp := &zeroStopMockPort{
		parityMockPort: &parityMockPort{
			wave3bFullPort: wave3bFullPort{
				groups: []appport.GroupSummary{{ID: "g1", Name: "test", MemberCount: 1}},
				members: []appport.GroupMemberSummary{
					{ID: "m1", GroupID: "g1", Alias: "pi", AgentID: "pi", Status: "online"},
				},
			},
		},
	}
	var escalated []string
	gm := group.New("pn-stop", 1, fp, fp, fp)
	ad := &grpAdapter{
		m: gm,
		ctx: pane.Context{
			PaneUID: "pn-stop", WorkspaceID: 1, Focused: true, Width: 120, Height: 36, Theme: theme.DarkTheme(),
			Notify: func(kind, text string) {
				escalated = append(escalated, kind+":"+text)
			},
		},
	}
	th := runtime.NewTestHarness(ad, 120, 36)
	th.DrainCmds(ctx)

	// Ctrl+C on empty composer when 0 dispatches are running must NOT show "Stopped 0 dispatch(es)" or escalate.
	th.SendKey(tcell.KeyCtrlC, 0, tcell.ModCtrl)
	th.DrainCmds(ctx)
	th.Draw()
	if strings.Contains(th.ViewText(), "Stopped 0 dispatch") || strings.Contains(th.ViewText(), "No active dispatches") {
		t.Fatalf("expected idle Ctrl+C to remain silent in view:\n%s", th.ViewText())
	}
	if len(escalated) != 0 {
		t.Fatalf("expected 0 escalated global notifications for idle Ctrl+C, got %v", escalated)
	}

	// Timeline filter change is pure in-pane feedback and must NOT escalate to global ctx.Notify.
	typeAndEnter(th, "/filter key")
	th.DrainCmds(ctx)
	if len(escalated) != 0 {
		t.Fatalf("expected in-pane filter notice NOT to escalate to ctx.Notify, got %v", escalated)
	}

	// Explicit /stop when 0 dispatches are running shows inline info notice without escalating.
	typeAndEnter(th, "/stop")
	th.DrainCmds(ctx)
	th.Draw()
	if !strings.Contains(th.ViewText(), "No active dispatches to stop") {
		t.Fatalf("expected explicit /stop when idle to show inline info notice:\n%s", th.ViewText())
	}
	if len(escalated) != 0 {
		t.Fatalf("expected explicit idle /stop notice NOT to escalate to ctx.Notify, got %v", escalated)
	}
}
