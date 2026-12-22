package tui

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"dodo/internal/core"
	"dodo/internal/group"
)

func TestGroupLiveCardsAndScrollAnchorStability(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 140, 28)
	a.openGroupPane()
	p := a.mgr.ActiveWorkspace().ActivePane()
	v := a.groupView(p.ID)
	e, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	stub := group.NewEngine(e.Store(), nil)
	for _, alias := range []string{"dodo", "claude", "codex"} {
		if _, err := e.Store().AddMember(group.Member{
			GroupID: v.groupID,
			Alias:   alias,
			AgentID: alias,
			PaneUID: "pn_" + alias,
		}, false); err != nil {
			t.Fatal(err)
		}
	}

	// Post a prompt addressing 3 members and put them in working, queued, permission states.
	res, err := stub.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "@all inspect repo"})
	if err != nil || len(res.Dispatches) != 3 {
		t.Fatalf("expected 3 dispatches, got %+v err=%v", res, err)
	}
	_, _, _ = stub.MarkDispatchStatus(res.Dispatches[0].ID, group.DispatchWorking, "")
	_, _, _ = stub.MarkDispatchStatus(res.Dispatches[1].ID, group.DispatchQueued, "")
	_, _, _ = stub.MarkDispatchStatus(res.Dispatches[2].ID, group.DispatchPermission, "Approve Bash command")

	a.animFrame = 1
	a.Draw()
	txt := screenText(scr)
	for _, want := range []string{
		spinnerGlyph(1, a.ascii),
		"@dodo",
		"@claude",
		"@codex",
		"Needs approval",
		"Approve Bash command",
		"Waiting in queue",
		"Click to open @codex",
	} {
		if !strings.Contains(txt, want) {
			t.Fatalf("missing %q in live cards render:\n%s", want, txt)
		}
	}

	// Test rich live body rows directly: thinking truncation (6 lines -> last 4 with ellipsis), tool summary, streaming reply.
	longThinking := "Line one analysis\nLine two inspection\nLine three lock check\nLine four edge case\nLine five verification\nLine six final thought"
	thinkRows := a.buildGroupLiveBodyRows(core.GroupDispatchLive{
		MemberAlias:     "dodo",
		Phase:           "thinking",
		ThinkingPreview: longThinking,
		ToolSummary:     "Read pane_group.go · 2 files",
	}, 60)
	if len(thinkRows) != 5 { // 4 truncated thinking lines + 1 tool summary line
		t.Fatalf("expected 4 thinking lines + 1 tool row = 5, got %d: %+v", len(thinkRows), thinkRows)
	}
	if !strings.HasPrefix(thinkRows[0].text, "… ") && !strings.HasPrefix(thinkRows[0].text, ". ") {
		t.Fatalf("expected ellipsis prefix on truncated thinking line, got %q", thinkRows[0].text)
	}
	if !strings.Contains(thinkRows[3].text, "Line six final thought") {
		t.Fatalf("expected latest thinking line preserved, got %q", thinkRows[3].text)
	}
	if !strings.Contains(thinkRows[4].text, "Read pane_group.go") {
		t.Fatalf("expected tool summary row, got %q", thinkRows[4].text)
	}

	// Streaming reply preview includes optional tool summary header above streamed markdown.
	writeRows := a.buildGroupLiveBodyRows(core.GroupDispatchLive{
		MemberAlias:  "dodo",
		Phase:        "writing",
		ToolSummary:  "2 files, 1 search",
		ReplyPreview: "**Summary** ready",
	}, 60)
	if len(writeRows) < 2 || !strings.Contains(writeRows[0].text, "2 files, 1 search") {
		t.Fatalf("expected tool summary above streamed reply, got %+v", writeRows)
	}

	// Scroll anchor stays pinned when user scrolled up and new live dispatch arrives.
	for i := 1; i <= 25; i++ {
		if _, err := e.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: fmt.Sprintf("scroll-msg-%02d", i)}); err != nil {
			t.Fatal(err)
		}
	}
	a.Draw()
	v.scrollLines = 10
	a.Draw()
	anchorBefore := v.anchorCode
	offsetBefore := v.anchorOffset
	if anchorBefore == "" {
		t.Fatal("expected anchorCode set when scrolled up")
	}
	if _, err := stub.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "@dodo one more live turn"}); err != nil {
		t.Fatal(err)
	}
	a.Draw()
	if v.anchorCode != anchorBefore || v.anchorOffset != offsetBefore {
		t.Fatalf("scroll anchor shifted after new live dispatch: before=(%s,%d) after=(%s,%d)", anchorBefore, offsetBefore, v.anchorCode, v.anchorOffset)
	}
}

func TestGroupFourTierClassificationFiltersAndFolding(t *testing.T) {
	a, scr, _, _ := newTestApp(t, 150, 34)
	a.openGroupPane()
	p := a.mgr.ActiveWorkspace().ActivePane()
	v := a.groupView(p.ID)
	e, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	stub := group.NewEngine(e.Store(), nil)
	for _, alias := range []string{"alice", "bob", "carol"} {
		if _, err := e.Store().AddMember(group.Member{
			GroupID: v.groupID,
			Alias:   alias,
			AgentID: alias,
			PaneUID: "pn_" + alias,
			Admin:   alias == "alice",
		}, false); err != nil {
			t.Fatal(err)
		}
	}

	// Round 1: human prompt, agent reply (with CLI captureSource which must be hidden), summary trigger + summary reply, decision.
	r1, err := stub.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "@all check auth"})
	if err != nil {
		t.Fatal(err)
	}
	// Mark 2 skipped and 1 real failed dispatch to verify folding + [Retry].
	_, _, _ = stub.MarkDispatchStatus(r1.Dispatches[0].ID, group.DispatchSkipped, "already covered")
	_, _, _ = stub.MarkDispatchStatus(r1.Dispatches[1].ID, group.DispatchSkipped, "busy")
	_, _, _ = stub.MarkDispatchStatus(r1.Dispatches[2].ID, group.DispatchFailed, "boom")

	if _, err := stub.PostMessage(group.PostInput{
		GroupRef:      v.groupID,
		SenderType:    group.SenderAgent,
		SenderAlias:   "alice",
		ReplyToRef:    r1.Message.Code,
		CaptureSource: group.CaptureCLIReply,
		Body:          "Auth middleware ok",
	}); err != nil {
		t.Fatal(err)
	}
	sumTrig, err := stub.Summarize(v.groupID, r1.Message.Code, "alice")
	if err != nil {
		t.Fatal(err)
	}
	if _, _, _, err := stub.SettleReply(group.SettleInput{
		DispatchID:    sumTrig.Dispatches[0].ID,
		Body:          "Consensus: token check is solid",
		CaptureSource: group.CaptureHookStop,
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := stub.PostMessage(group.PostInput{
		GroupRef:   v.groupID,
		SenderType: group.SenderHuman,
		ReplyToRef: r1.Message.Code,
		Intent:     "decision",
		Body:       "Keep JWT expiry at 15m",
	}); err != nil {
		t.Fatal(err)
	}

	// Round 2: new round + task system event.
	r2, err := stub.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "Deploy follow-up"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := stub.PostMessage(group.PostInput{
		GroupRef:   v.groupID,
		SenderType: group.SenderSystem,
		ReplyToRef: r2.Message.Code,
		Intent:     "task",
		Body:       "Succeeded · codex · task tsk_1",
	}); err != nil {
		t.Fatal(err)
	}

	round2Label := fmt.Sprintf("Round #%d", r2.Message.GroupSeq)
	a.Draw()
	txt := screenText(scr)
	for _, want := range []string{
		round2Label,
		"summary",
		"Summary requested",
		"decision",
		"Keep JWT expiry at 15m",
		"Passed: @alice, @bob",
		"@carol failed",
		"[Retry]",
		"Succeeded · codex · task tsk_1",
	} {
		if !strings.Contains(txt, want) {
			t.Fatalf("missing %q in 4-tier timeline:\n%s", want, txt)
		}
	}
	// Raw capture source noise must be hidden from default agent header.
	if strings.Contains(txt, "hook stop") || strings.Contains(txt, "  CLI  ") {
		t.Fatalf("expected raw capture source hidden from timeline headers:\n%s", txt)
	}

	// Click cross-round divider to focus Round #2.
	clickGroupText(t, a, scr, round2Label)
	if v.roundRef != r2.Message.Code {
		t.Fatalf("expected clicking %s divider to focus %s, got %s", round2Label, r2.Message.Code, v.roundRef)
	}
	// Return to All messages and test filter cycle via 'f' key.
	v.roundRef = ""
	a.focus = FocusGroupLog
	a.handleGroupKey(nil, "f") // All -> Key
	if v.timelineFilter != groupFilterKey {
		t.Fatalf("expected filter Key, got %v", v.timelineFilter)
	}
	a.Draw()
	keyTxt := screenText(scr)
	if !strings.Contains(keyTxt, "Keep JWT expiry at 15m") || !strings.Contains(keyTxt, "Consensus: token check is solid") {
		t.Fatalf("expected Key filter to show decision & summary:\n%s", keyTxt)
	}
	if strings.Contains(keyTxt, "Succeeded · codex · task tsk_1") {
		t.Fatalf("expected Key filter to hide task strip:\n%s", keyTxt)
	}

	a.handleGroupKey(nil, "f") // Key -> Tasks
	if v.timelineFilter != groupFilterTasks {
		t.Fatalf("expected filter Tasks, got %v", v.timelineFilter)
	}
	a.Draw()
	taskTxt := screenText(scr)
	if !strings.Contains(taskTxt, "Succeeded · codex · task tsk_1") {
		t.Fatalf("expected Tasks filter to show task event:\n%s", taskTxt)
	}
	if strings.Contains(taskTxt, "Keep JWT expiry at 15m") {
		t.Fatalf("expected Tasks filter to hide decision:\n%s", taskTxt)
	}

	// Empty-filter recovery state.
	a.handleGroupSlashCmd(p, v, "/round", r1.Message.Code) // r1 has no tasks
	a.Draw()
	if !strings.Contains(screenText(scr), "No task or council events yet") {
		t.Fatalf("expected empty filter state in round without tasks:\n%s", screenText(scr))
	}
	clickGroupText(t, a, scr, "[Show all messages]")
	if v.timelineFilter != groupFilterAll {
		t.Fatalf("expected Show all messages button to reset filter, got %v", v.timelineFilter)
	}
}

func TestGroupCategorizedSlashMenuAndNoArgModals(t *testing.T) {
	a, _, _, _ := newTestApp(t, 120, 30)
	a.openGroupPane()
	ws := a.mgr.ActiveWorkspace()
	p := ws.ActivePane()
	v := a.groupView(p.ID)
	e, err := a.mgr.GroupEngine()
	if err != nil {
		t.Fatal(err)
	}
	for _, alias := range []string{"alice", "bob"} {
		if _, err := e.Store().AddMember(group.Member{
			GroupID: v.groupID,
			Alias:   alias,
			AgentID: alias,
			PaneUID: "pn_" + alias,
		}, false); err != nil {
			t.Fatal(err)
		}
	}
	_, _ = e.PostMessage(group.PostInput{GroupRef: v.groupID, SenderType: group.SenderHuman, Body: "Round one topic"})

	// Bare "/" renders 4 category section headers, starts acIdx on first command, skips headers on up/down.
	v.input = []rune("/")
	v.cursor = 1
	a.updateGroupAutocomplete(ws, p, v)
	sections := 0
	for _, it := range v.acItems {
		if it.section {
			sections++
		}
	}
	if sections != 4 {
		t.Fatalf("expected 4 category headers on bare '/', got %d: %+v", sections, v.acItems)
	}
	if v.acIdx < 0 || v.acIdx >= len(v.acItems) || v.acItems[v.acIdx].section {
		t.Fatalf("expected initial acIdx on selectable item, got %d (%+v)", v.acIdx, v.acItems)
	}
	a.handleGroupKey(nil, "up")
	if v.acItems[v.acIdx].section {
		t.Fatalf("expected up arrow to skip section headers, landed on %+v", v.acItems[v.acIdx])
	}
	a.handleGroupKey(nil, "down")
	if v.acItems[v.acIdx].section {
		t.Fatalf("expected down arrow to skip section headers, landed on %+v", v.acItems[v.acIdx])
	}

	// Non-empty query returns flat ranked list with NO section headers.
	v.input = []rune("/c")
	v.cursor = len(v.input)
	a.updateGroupAutocomplete(ws, p, v)
	for _, it := range v.acItems {
		if it.section {
			t.Fatalf("expected no section headers for filtered query '/c', got %+v", it)
		}
	}

	// /help opens categorized searchable modal (not toast).
	a.handleGroupSlashCmd(p, v, "/help", "")
	if a.modal == nil || !strings.Contains(a.modal.Title, "Group Commands") {
		t.Fatalf("expected /help modal, got %+v", a.modal)
	}
	a.dismissAllModals()

	// No-arg interactive fallbacks.
	cases := []struct {
		cmd       string
		wantTitle string
		isForm    bool
	}{
		{"/round", "Rounds", false},
		{"/topic", "Edit Topic", false},
		{"/council", "Council", true},
		{"/decision", "Decisions", false},
		{"/summarize", "Summarize", false},
		{"/remove", "Remove Member", false},
		{"/admin", "Group Admins", false},
	}
	for _, tc := range cases {
		a.dismissAllModals()
		a.handleGroupSlashCmd(p, v, tc.cmd, "")
		if tc.isForm {
			if a.formModal == nil || !strings.Contains(a.formModal.Title, tc.wantTitle) {
				t.Fatalf("expected %s to open form modal containing %q, got %+v", tc.cmd, tc.wantTitle, a.formModal)
			}
		} else {
			if a.modal == nil || !strings.Contains(a.modal.Title, tc.wantTitle) {
				t.Fatalf("expected %s to open modal containing %q, got %+v", tc.cmd, tc.wantTitle, a.modal)
			}
		}
	}

	// /filter command directly sets timeline filter.
	a.dismissAllModals()
	a.handleGroupSlashCmd(p, v, "/filter", "key")
	if v.timelineFilter != groupFilterKey {
		t.Fatalf("expected /filter key to set groupFilterKey, got %v", v.timelineFilter)
	}
	a.handleGroupSlashCmd(p, v, "/filter", "all")
	if v.timelineFilter != groupFilterAll {
		t.Fatalf("expected /filter all to reset to groupFilterAll, got %v", v.timelineFilter)
	}

	// Decision modal Ctrl+N opens quick Record Decision input.
	a.handleGroupSlashCmd(p, v, "/decision", "")
	if a.modal == nil || a.modal.OnKey == nil || !a.modal.OnKey(nil, "ctrl+n") {
		t.Fatal("expected Decisions modal Ctrl+N to handle quick recording")
	}
	if a.modal == nil || a.modal.Title != "Record Decision" {
		t.Fatalf("expected Record Decision modal, got %+v", a.modal)
	}
	_ = time.Now()
}
