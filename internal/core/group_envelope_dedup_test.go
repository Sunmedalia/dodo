package core

import (
	"context"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"dodo/internal/core/groupctx"
	"dodo/internal/core/grouporch"
	"dodo/internal/daemon"
	"dodo/internal/group"
	"dodo/internal/terminal"
)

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
		Body:       "@claude kickoff",
	})
	if err != nil || len(root.Dispatches) != 1 {
		t.Fatalf("root post=%+v err=%v", root, err)
	}
	if _, _, _, err := e.SettleReply(group.SettleInput{DispatchID: root.Dispatches[0].ID, Body: "ack"}); err != nil {
		t.Fatal(err)
	}
	latestMsgs, err := e.Store().ListMessages(g.ID, 0, 20)
	if err != nil || len(latestMsgs) == 0 {
		t.Fatalf("ListMessages=%+v err=%v", latestMsgs, err)
	}
	lastSeq := latestMsgs[len(latestMsgs)-1].GroupSeq
	if err := e.Store().UpdateMemberLastSeen(root.Dispatches[0].MemberID, root.Dispatches[0].PaneUID, lastSeq); err != nil {
		t.Fatal(err)
	}
	members, err = e.Store().ListMembers(g.ID)
	if err != nil {
		t.Fatal(err)
	}
	for _, mem := range members {
		if mem.ID == cliMem.ID {
			cliMem = mem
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

	// 2. Policy and admin changes invalidate staticHash and re-emit updated rules.
	polChanged := g.Policy
	polChanged.AllowAgentBroadcast = true
	polChanged.AutoAgentMentions = true
	cliPolChanged, cliS3, _ := d.BuildContextEnvelopeWithOptions(
		group.Group{ID: g.ID, Name: g.Name, Topic: g.Topic, Policy: polChanged},
		members, cliMem, turn2Msg.Message, turn2Msg.Dispatches[0], false, false,
	)
	if cliS3 == cliS1 {
		t.Fatalf("expected policy change to invalidate staticHash (still %q)", cliS3)
	}
	if !strings.Contains(cliPolChanged, "--handoff") {
		t.Fatalf("expected updated policy instructions after policy change:\n%s", cliPolChanged)
	}

	adminMem := cliMem
	adminMem.Admin = true
	cliAdminChanged, cliS4, _ := d.BuildContextEnvelopeWithOptions(g, members, adminMem, turn2Msg.Message, turn2Msg.Dispatches[0], false, false)
	if cliS4 == cliS1 {
		t.Fatalf("expected admin toggle to invalidate staticHash")
	}
	if !strings.Contains(cliAdminChanged, "Group Admin") {
		t.Fatalf("expected updated admin policy note after admin toggle:\n%s", cliAdminChanged)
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
		{Path: "src/app.go", StartLine: 100000001, EndLine: 100000005},
		{Path: "src/app.go", StartLine: 10, EndLine: 20},
		{Path: "src/app.go", StartLine: 80, EndLine: 90},
		{Path: "alias_app.go"},
		{Path: "other.go", StartLine: 5, EndLine: 100000500},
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
